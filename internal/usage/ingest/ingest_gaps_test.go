package ingest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

type failingSinkWithGapRecorder struct {
	mu           sync.Mutex
	recordedGaps []repository.IngestGap
}

func (f *failingSinkWithGapRecorder) AppendUsageInbox(ctx context.Context, instanceID, sourceMode string, payloads []string, poppedAt time.Time) (int, error) {
	return 0, errors.New("simulated database disk error")
}

func (f *failingSinkWithGapRecorder) RecordIngestGap(ctx context.Context, gap repository.IngestGap) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recordedGaps = append(f.recordedGaps, gap)
	return int64(len(f.recordedGaps)), nil
}

func TestRunnerRecordsIngestGapOnAppendFailure(t *testing.T) {
	t.Parallel()
	fakeUpstream := newFakeUpstream()
	sink := &failingSinkWithGapRecorder{}
	cfg := fastConfig(ModeHTTPPull)

	runner, err := NewRunner("default", fakeUpstream, sink, nil, nil, cfg)
	if err != nil {
		t.Fatal(err)
	}

	fakeUpstream.mu.Lock()
	fakeUpstream.httpBatches = append(fakeUpstream.httpBatches, []string{`{"request_id":"req-gap-1"}`, `{"request_id":"req-gap-2"}`})
	fakeUpstream.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Running pull once will pop items and attempt to flush to sink
	go func() {
		_ = runner.runPull(ctx, ModeHTTPPull)
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		sink.mu.Lock()
		count := len(sink.recordedGaps)
		sink.mu.Unlock()
		if count > 0 {
			break
		}
		time.Sleep(1 * time.Millisecond)
	}

	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.recordedGaps) == 0 {
		t.Fatal("expected ingest gap to be recorded on append failure, got 0")
	}
	gap := sink.recordedGaps[0]
	if gap.EstimatedCount != 2 {
		t.Fatalf("expected estimated count 2, got %d", gap.EstimatedCount)
	}
	if gap.ReasonCode != "append_failure" {
		t.Fatalf("expected reason_code append_failure, got %q", gap.ReasonCode)
	}
	if runner.Status().CoverageGaps == 0 {
		t.Fatal("expected runner status coverage_gaps > 0")
	}
}

func TestRunnerShutdownFlushPreservesBufferedItems(t *testing.T) {
	t.Parallel()
	store := newStore(t)
	fakeUpstream := newFakeUpstream()
	// Long flush interval so normal tick doesn't fire before shutdown
	cfg := Config{
		Mode:         ModeSubscribe,
		IdleInterval: 10 * time.Second,
		BatchSize:    100,
	}

	runner, err := NewRunner("default", fakeUpstream, store, nil, nil, cfg)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runner.Run(ctx) }()

	// Wait until subscription is established before pushing into the stream buffer.
	waitForMode(t, runner, ModeSubscribe)

	// Push one payload to the subscription channel and immediately trigger shutdown;
	// runSubscribe must drain already-delivered stream messages before exiting.
	fakeUpstream.push("usage", `{"request_id":"req-shutdown-flush","model":"m"}`)

	// Cancel context to trigger shutdown flush
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	// The payload should be flushed into the store on shutdown!
	var count int
	if err := store.SQL().QueryRow(`SELECT COUNT(1) FROM usage_inboxes WHERE raw_message LIKE '%req-shutdown-flush%'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected 1 inbox item flushed on shutdown, found %d", count)
	}
}

type blockingGapSink struct {
	mu               sync.Mutex
	failAppendFast   bool
	gapDelay         time.Duration
	gapCalls         int
	gapHadDeadline   bool
	gapCtxErr        error
	gapPersisted     int
	appendCtxBlocked bool
}

func (b *blockingGapSink) AppendUsageInbox(ctx context.Context, instanceID, sourceMode string, payloads []string, poppedAt time.Time) (int, error) {
	if b.failAppendFast {
		return 0, errors.New("simulated storage error")
	}
	<-ctx.Done()
	b.mu.Lock()
	b.appendCtxBlocked = true
	b.mu.Unlock()
	return 0, ctx.Err()
}

func (b *blockingGapSink) RecordIngestGap(ctx context.Context, gap repository.IngestGap) (int64, error) {
	_, hasDeadline := ctx.Deadline()
	if b.gapDelay > 0 {
		timer := time.NewTimer(b.gapDelay)
		defer timer.Stop()
		select {
		case <-timer.C:
			b.mu.Lock()
			b.gapCalls++
			b.gapHadDeadline = hasDeadline
			b.gapPersisted++
			b.mu.Unlock()
			return int64(b.gapPersisted), nil
		case <-ctx.Done():
			b.mu.Lock()
			b.gapCalls++
			b.gapHadDeadline = hasDeadline
			b.gapCtxErr = ctx.Err()
			b.mu.Unlock()
			return 0, ctx.Err()
		}
	}
	<-ctx.Done()
	b.mu.Lock()
	b.gapCalls++
	b.gapHadDeadline = hasDeadline
	b.gapCtxErr = ctx.Err()
	b.mu.Unlock()
	return 0, ctx.Err()
}

func TestRunnerShutdownDrainBoundsBlockedGapRecording(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		failAppendFast bool
	}{
		{name: "write lock blocks append and gap recording", failAppendFast: false},
		{name: "append fails immediately while write lock blocks gap recording", failAppendFast: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fakeUpstream := newFakeUpstream()
			sink := &blockingGapSink{failAppendFast: tc.failAppendFast}
			runner, err := NewRunner("default", fakeUpstream, sink, nil, nil, Config{
				Mode:         ModeSubscribe,
				IdleInterval: 10 * time.Second,
				BatchSize:    100,
			})
			if err != nil {
				t.Fatal(err)
			}
			runner.finalFlushTimeout = 100 * time.Millisecond

			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- runner.Run(ctx) }()

			waitForMode(t, runner, ModeSubscribe)
			fakeUpstream.push("usage", `{"request_id":"req-shutdown-blocked","model":"m"}`)

			start := time.Now()
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("runner.Run returned unexpected error: %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("shutdown drain hung indefinitely on blocked gap recording")
			}
			if elapsed := time.Since(start); elapsed > time.Second {
				t.Fatalf("shutdown drain took %v, want bounded near %v", elapsed, runner.finalFlushTimeout)
			}
			sink.mu.Lock()
			gapCalls := sink.gapCalls
			gapCtxErr := sink.gapCtxErr
			sink.mu.Unlock()
			if gapCalls != 1 || (!errors.Is(gapCtxErr, context.DeadlineExceeded) && !errors.Is(gapCtxErr, context.Canceled)) {
				t.Fatalf("unexpected gap recording context behavior: calls=%d err=%v", gapCalls, gapCtxErr)
			}
			if runner.Status().CoverageGaps != 1 {
				t.Fatalf("expected coverage_gaps=1, got %d", runner.Status().CoverageGaps)
			}
		})
	}

	t.Run("normal runtime gap recording waits out transient lock longer than shutdownFlushTimeout", func(t *testing.T) {
		t.Parallel()
		sink := &blockingGapSink{
			failAppendFast: true,
			gapDelay:       150 * time.Millisecond,
		}
		runner, err := NewRunner("default", newFakeUpstream(), sink, nil, nil, fastConfig(ModeRESPPull))
		if err != nil {
			t.Fatal(err)
		}
		runner.finalFlushTimeout = 50 * time.Millisecond

		batch := []string{`{"request_id":"req-transient-lock"}`}
		if err := runner.flush(context.Background(), ModeRESPPull, &batch); err == nil {
			t.Fatal("expected simulated append error")
		}
		sink.mu.Lock()
		gapCalls := sink.gapCalls
		gapHadDeadline := sink.gapHadDeadline
		gapPersisted := sink.gapPersisted
		gapCtxErr := sink.gapCtxErr
		sink.mu.Unlock()
		if gapCalls != 1 || gapHadDeadline || gapPersisted != 1 || gapCtxErr != nil {
			t.Fatalf("normal runtime gap write must not apply short shutdown timeout: calls=%d hasDeadline=%t persisted=%d err=%v", gapCalls, gapHadDeadline, gapPersisted, gapCtxErr)
		}
	})

	t.Run("shutdown drain gap recording stays strictly bounded under write lock", func(t *testing.T) {
		t.Parallel()
		sink := &blockingGapSink{failAppendFast: true}
		runner, err := NewRunner("default", newFakeUpstream(), sink, nil, nil, fastConfig(ModeSubscribe))
		if err != nil {
			t.Fatal(err)
		}
		runner.finalFlushTimeout = 80 * time.Millisecond

		finalCtx, cancel := context.WithTimeout(withShutdownGapTimeout(context.Background(), runner.finalFlushTimeout), runner.finalFlushTimeout)
		defer cancel()
		batch := []string{`{"request_id":"req-shutdown-bounded"}`}
		start := time.Now()
		_ = runner.flush(finalCtx, ModeSubscribe, &batch)
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("shutdown drain gap recording took %v, want bounded near %v", elapsed, runner.finalFlushTimeout)
		}
		sink.mu.Lock()
		gapCalls := sink.gapCalls
		gapHadDeadline := sink.gapHadDeadline
		gapCtxErr := sink.gapCtxErr
		sink.mu.Unlock()
		if gapCalls != 1 || !gapHadDeadline || !errors.Is(gapCtxErr, context.DeadlineExceeded) {
			t.Fatalf("shutdown drain gap recording must enforce deadline: calls=%d hasDeadline=%t err=%v", gapCalls, gapHadDeadline, gapCtxErr)
		}
	})

	t.Run("canceled append context still persists durable gap when storage is responsive", func(t *testing.T) {
		t.Parallel()
		store := newStore(t)
		runner, err := NewRunner("default", newFakeUpstream(), store, nil, nil, fastConfig(ModeRESPPull))
		if err != nil {
			t.Fatal(err)
		}
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()

		batch := []string{`{"request_id":"req-lost-1"}`, `{"request_id":"req-lost-2"}`}
		if err := runner.flush(canceledCtx, ModeRESPPull, &batch); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected append to fail with context.Canceled, got %v", err)
		}
		gaps, err := store.ListIngestGaps(context.Background(), "default", 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(gaps) != 1 || gaps[0].EstimatedCount != 2 || gaps[0].ReasonCode != "append_failure" {
			t.Fatalf("expected 1 durable gap persisted after canceled append, got %+v", gaps)
		}
		if runner.Status().CoverageGaps != 1 {
			t.Fatalf("expected coverage_gaps=1, got %d", runner.Status().CoverageGaps)
		}
	})
}
