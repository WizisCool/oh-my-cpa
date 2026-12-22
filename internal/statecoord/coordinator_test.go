package statecoord

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type fakeConfigState struct {
	Debug   bool
	Keys    []string
	Toggles map[string]bool
	Secret  string
}

func cloneFakeConfigState(src fakeConfigState) fakeConfigState {
	return fakeConfigState{
		Debug:   src.Debug,
		Keys:    slices.Clone(src.Keys),
		Toggles: maps.Clone(src.Toggles),
		Secret:  src.Secret,
	}
}

func TestBootstrapAndSubMillisecondReadAndDebounceCoalesce(t *testing.T) {
	var upstreamMu sync.Mutex
	upstream := fakeConfigState{
		Debug:   false,
		Keys:    []string{"sk-init-1"},
		Toggles: map[string]bool{"codex-0": false},
		Secret:  "top-secret-never-in-sse",
	}
	var flushCount atomic.Int32
	flushedCh := make(chan fakeConfigState, 4)

	var loadCount atomic.Int32
	coord := New(Options[fakeConfigState]{
		DebounceWindow: 35 * time.Millisecond,
		Load: func(_ context.Context) (fakeConfigState, error) {
			loadCount.Add(1)
			upstreamMu.Lock()
			defer upstreamMu.Unlock()
			return cloneFakeConfigState(upstream), nil
		},
		Clone: cloneFakeConfigState,
		ProjectSafe: func(state fakeConfigState, version uint64) any {
			return map[string]any{
				"version": version,
				"debug":   state.Debug,
				"toggles": maps.Clone(state.Toggles),
			}
		},
	})

	coord.RegisterDomain("toggles", DomainSpec[fakeConfigState]{
		Order:  1,
		Scopes: []string{"management-providers"},
		Flush: func(_ context.Context, _ DomainKey, snapshot fakeConfigState) error {
			flushCount.Add(1)
			upstreamMu.Lock()
			upstream.Toggles = maps.Clone(snapshot.Toggles)
			saved := cloneFakeConfigState(upstream)
			upstreamMu.Unlock()
			flushedCh <- saved
			return nil
		},
	})

	if err := coord.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap failed: %v", err)
	}
	coord.Start()
	t.Cleanup(func() { _ = coord.Close(context.Background()) })

	if got := coord.Version(); got != 1 {
		t.Fatalf("bootstrap version = %d, want 1", got)
	}
	if gotLoads := loadCount.Load(); gotLoads != 1 {
		t.Fatalf("bootstrap load count = %d, want 1", gotLoads)
	}

	env, err := coord.Read(context.Background())
	if err != nil {
		t.Fatalf("read failed: %v", err)
	}
	if gotLoads := loadCount.Load(); gotLoads != 1 {
		t.Fatalf("in-memory Read triggered upstream Load (count = %d, want 1)", gotLoads)
	}
	if env.Version != 1 || len(env.Data.Keys) != 1 {
		t.Fatalf("unexpected initial envelope: %+v", env)
	}

	// Burst 15 rapid toggles inside the debounce window; only the final state (true)
	// should be flushed once to upstream.
	for i := range 15 {
		desired := i%2 == 0 // ends at i=14 -> true
		version, err := coord.Mutate(context.Background(), "toggles", func(state *fakeConfigState) error {
			state.Toggles["codex-0"] = desired
			return nil
		})
		if err != nil {
			t.Fatalf("mutate %d failed: %v", i, err)
		}
		if want := uint64(i + 2); version != want {
			t.Fatalf("mutate %d version = %d, want %d", i, version, want)
		}
	}

	select {
	case persisted := <-flushedCh:
		if !persisted.Toggles["codex-0"] {
			t.Fatalf("persisted toggle = false, want final coalesced state true")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for debounced write-behind flush")
	}

	if calls := flushCount.Load(); calls != 1 {
		t.Fatalf("expected 1 coalesced upstream flush, got %d", calls)
	}
}

func TestSingleflightPreventsColdCacheStampede(t *testing.T) {
	var loadCalls atomic.Int32
	loadEntered := make(chan struct{})
	releaseLoad := make(chan struct{})

	coord := New(Options[fakeConfigState]{
		Load: func(_ context.Context) (fakeConfigState, error) {
			if loadCalls.Add(1) == 1 {
				close(loadEntered)
			}
			<-releaseLoad
			return fakeConfigState{Debug: true, Toggles: map[string]bool{}}, nil
		},
		Clone: cloneFakeConfigState,
	})

	const readers = 32
	var wg sync.WaitGroup
	errs := make(chan error, readers)
	for range readers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			env, err := coord.Read(context.Background())
			if err != nil {
				errs <- err
				return
			}
			if env.Version != 1 || !env.Data.Debug {
				errs <- errors.New("unexpected cold-load envelope")
			}
		}()
	}

	<-loadEntered
	close(releaseLoad)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent reader failed: %v", err)
	}
	if calls := loadCalls.Load(); calls != 1 {
		t.Fatalf("singleflight load calls = %d, want 1", calls)
	}
}

func TestInFlightMutationDuringFlushIsPreservedByGenerationGuard(t *testing.T) {
	var upstreamMu sync.Mutex
	upstream := fakeConfigState{Toggles: map[string]bool{"claude-0": false}}

	firstFlushStarted := make(chan struct{})
	releaseFirstFlush := make(chan struct{})
	flushedValues := make(chan bool, 4)
	var flushCall atomic.Int32

	coord := New(Options[fakeConfigState]{
		DebounceWindow: 20 * time.Millisecond,
		Load: func(_ context.Context) (fakeConfigState, error) {
			upstreamMu.Lock()
			defer upstreamMu.Unlock()
			return cloneFakeConfigState(upstream), nil
		},
		Clone: cloneFakeConfigState,
	})
	coord.RegisterDomain("toggles", DomainSpec[fakeConfigState]{
		Scopes: []string{"management-providers"},
		Flush: func(_ context.Context, _ DomainKey, snapshot fakeConfigState) error {
			call := flushCall.Add(1)
			if call == 1 {
				close(firstFlushStarted)
				<-releaseFirstFlush
			}
			val := snapshot.Toggles["claude-0"]
			upstreamMu.Lock()
			upstream.Toggles["claude-0"] = val
			upstreamMu.Unlock()
			flushedValues <- val
			return nil
		},
	})

	if err := coord.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	coord.Start()
	t.Cleanup(func() { _ = coord.Close(context.Background()) })

	// Mutation 1 sets claude-0 = true.
	if _, err := coord.Mutate(context.Background(), "toggles", func(s *fakeConfigState) error {
		s.Toggles["claude-0"] = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Wait until Flush 1 is mid-flight over HTTP, then mutate claude-0 back to false.
	<-firstFlushStarted
	if _, err := coord.Mutate(context.Background(), "toggles", func(s *fakeConfigState) error {
		s.Toggles["claude-0"] = false
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	close(releaseFirstFlush)

	firstVal := <-flushedValues
	secondVal := <-flushedValues
	if !firstVal || secondVal {
		t.Fatalf("flush sequence = [%v, %v], want [true, false]", firstVal, secondVal)
	}
}

func TestFlushFailureReloadsUpstreamAndBroadcastsSanitizedSyncError(t *testing.T) {
	upstream := fakeConfigState{
		Debug:   false,
		Keys:    []string{"sk-live-authoritative"},
		Toggles: map[string]bool{"gemini-0": false},
		Secret:  "ultra-secret-token-value",
	}

	coord := New(Options[fakeConfigState]{
		DebounceWindow: 20 * time.Millisecond,
		Load: func(_ context.Context) (fakeConfigState, error) {
			return cloneFakeConfigState(upstream), nil
		},
		Clone: cloneFakeConfigState,
		ProjectSafe: func(state fakeConfigState, version uint64) any {
			return map[string]any{
				"version": version,
				"debug":   state.Debug,
				"toggles": maps.Clone(state.Toggles),
			}
		},
		ScrubError: func(_ error, _ fakeConfigState) (string, string) {
			return "cpa_rejected_request", "upstream rejected configuration update"
		},
	})

	coord.RegisterDomain("scalars", DomainSpec[fakeConfigState]{
		Scopes: []string{"management-config"},
		Flush: func(_ context.Context, _ DomainKey, _ fakeConfigState) error {
			return errors.New("upstream disk full containing ultra-secret-token-value")
		},
	})

	if err := coord.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	events, unsub, err := coord.Broker().Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer unsub()

	coord.Start()
	t.Cleanup(func() { _ = coord.Close(context.Background()) })

	// Optimistically flip Debug = true in memory (Version = 2).
	ver, err := coord.Mutate(context.Background(), "scalars", func(state *fakeConfigState) error {
		state.Debug = true
		return nil
	})
	if err != nil || ver != 2 {
		t.Fatalf("mutate ver=%d err=%v, want 2/nil", ver, err)
	}

	// Wait for SSE sync_error notification after background flush fails.
	select {
	case evt := <-events:
		if evt.Type != EventSyncError {
			t.Fatalf("event type = %q, want %q", evt.Type, EventSyncError)
		}
		if evt.Code != "cpa_rejected_request" || evt.Error != "upstream rejected configuration update" {
			t.Fatalf("unexpected error payload: %+v", evt)
		}
		if evt.Version <= 2 {
			t.Fatalf("expected version to advance past speculative version 2, got %d", evt.Version)
		}
		if !slices.Contains(evt.Scopes, "management-config") {
			t.Fatalf("missing management-config scope in %+v", evt.Scopes)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SSE sync_error event")
	}

	// Verify in-memory state rolled back to upstream's Debug = false.
	rolledBack, err := coord.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rolledBack.Data.Debug {
		t.Fatal("speculative Debug=true was not overwritten by authoritative upstream reload")
	}
}

func TestCoordinatorFlushNowAndFlushWithinGateNoDeadlock(t *testing.T) {
	var externalGate sync.Mutex
	var flushed atomic.Int32

	coord := New(Options[fakeConfigState]{
		DebounceWindow: 15 * time.Millisecond,
		MaxBatchWait:   100 * time.Millisecond,
		Clone:          cloneFakeConfigState,
		Load: func(context.Context) (fakeConfigState, error) {
			return fakeConfigState{}, nil
		},
		ProjectSafe: func(s fakeConfigState, _ uint64) any { return s },
		WithWriteGate: func(ctx context.Context, fn func(context.Context) error) error {
			externalGate.Lock()
			defer externalGate.Unlock()
			return fn(ctx)
		},
	})
	coord.RegisterDomain("scalars", DomainSpec[fakeConfigState]{
		Order:  1,
		Scopes: []string{"management-config"},
		Flush: func(context.Context, DomainKey, fakeConfigState) error {
			flushed.Add(1)
			time.Sleep(2 * time.Millisecond)
			return nil
		},
	})
	if err := coord.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	coord.Start()
	defer func() { _ = coord.Close(context.Background()) }()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Race timer-driven/explicit FlushNow against external-gate-holding FlushWithinGate
	// across 40 iterations; the inverted lock order previously deadlocked immediately.
	var wg sync.WaitGroup
	for i := range 40 {
		if _, err := coord.Mutate(ctx, "scalars", func(s *fakeConfigState) error {
			s.Debug = i%2 == 0
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = coord.FlushNow(ctx)
		}()
		go func() {
			defer wg.Done()
			externalGate.Lock()
			defer externalGate.Unlock()
			// Yield briefly while holding externalGate to maximize overlap with FlushNow.
			time.Sleep(time.Millisecond)
			_ = coord.FlushWithinGate(ctx)
		}()
		wg.Wait()
	}

	if flushed.Load() == 0 {
		t.Fatal("expected at least one domain flush to complete")
	}
}

func TestCoordinatorDeferredInvalidateWhileDirtyAndDefaultScrubError(t *testing.T) {
	var upstreamMu sync.Mutex
	upstream := fakeConfigState{Debug: false, Secret: "sk-sensitive-upstream-secret"}
	var loadCalls atomic.Int32
	blockFlush := make(chan struct{})

	// Omit ScrubError intentionally to verify fail-closed default never echoes raw error text.
	coord := New(Options[fakeConfigState]{
		DebounceWindow: 15 * time.Millisecond,
		Load: func(context.Context) (fakeConfigState, error) {
			loadCalls.Add(1)
			upstreamMu.Lock()
			defer upstreamMu.Unlock()
			return cloneFakeConfigState(upstream), nil
		},
		Clone: cloneFakeConfigState,
	})
	coord.RegisterDomain("toggles", DomainSpec[fakeConfigState]{
		Order:  1,
		Scopes: []string{"management-providers"},
		Flush: func(context.Context, DomainKey, fakeConfigState) error {
			<-blockFlush
			return nil
		},
	})
	if err := coord.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	coord.Start()
	defer func() { _ = coord.Close(context.Background()) }()

	events, unsub, err := coord.Broker().Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer unsub()

	if _, err := coord.Mutate(context.Background(), "toggles", func(s *fakeConfigState) error {
		s.Toggles = map[string]bool{"codex-0": true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Simulate a structural write changing upstream Debug=true and calling Invalidate while "toggles" is dirty.
	upstreamMu.Lock()
	upstream.Debug = true
	upstreamMu.Unlock()
	coord.Invalidate("management-config")

	// Unblock flush so "toggles" drains and applies pendingInvalidation (marking projection unready).
	close(blockFlush)
	deadline := time.Now().Add(2 * time.Second)
	for coord.IsDirty() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	reloaded, err := coord.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.Data.Debug || loadCalls.Load() < 2 {
		t.Fatalf("expected deferred invalidation to reload upstream Debug=true after dirty flush; got Debug=%t loads=%d", reloaded.Data.Debug, loadCalls.Load())
	}

	// Verify default ScrubError fails closed when a flush errors with secret-bearing text.
	coord.RegisterDomain("failing", DomainSpec[fakeConfigState]{
		Order: 2,
		Flush: func(context.Context, DomainKey, fakeConfigState) error {
			return errors.New("dial http://127.0.0.1:8317/v8/management?key=sk-raw-secret: refused")
		},
	})
	_, _ = coord.Mutate(context.Background(), "failing", func(s *fakeConfigState) error {
		s.Debug = false
		return nil
	})
	_ = coord.FlushNow(context.Background())
	for {
		select {
		case evt := <-events:
			if evt.Type == EventSyncError {
				if evt.Error != "upstream configuration sync failed" {
					t.Fatalf("default ScrubError leaked raw error %q", evt.Error)
				}
				return
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for sync_error")
		}
	}
}

func TestCoordinatorIndependentDomainFlushAndSnapshotSecretScrubbing(t *testing.T) {
	upstream := fakeConfigState{
		Debug:  false,
		Keys:   []string{"sk-initial"},
		Secret: "sk-initial",
	}
	var outcomesMu sync.Mutex
	outcomes := make(map[string]bool)

	coord := New(Options[fakeConfigState]{
		DebounceWindow: 20 * time.Millisecond,
		Load: func(context.Context) (fakeConfigState, error) {
			return cloneFakeConfigState(upstream), nil
		},
		Clone: cloneFakeConfigState,
		ScrubError: func(err error, snap fakeConfigState) (string, string) {
			msg := err.Error()
			for _, key := range snap.Keys {
				msg = strings.ReplaceAll(msg, key, "[hidden]")
			}
			return "cpa_rejected_request", msg
		},
		OnDomainOutcome: func(rec PendingAuditRecord, flushErr error, _ fakeConfigState) {
			outcomesMu.Lock()
			outcomes[rec.Action] = flushErr == nil
			outcomesMu.Unlock()
		},
	})

	coord.RegisterDomain("scalars", DomainSpec[fakeConfigState]{
		Order:  1,
		Scopes: []string{"management-config"},
		Flush: func(_ context.Context, _ DomainKey, snap fakeConfigState) error {
			// Echo newly created key in the rejection text to prove snapshot-aware ScrubError hides it.
			return errors.New("rejected while batch carried " + snap.Keys[len(snap.Keys)-1])
		},
	})
	coord.RegisterDomain("keys", DomainSpec[fakeConfigState]{
		Order:  2,
		Scopes: []string{"management-client-keys"},
		Flush: func(_ context.Context, _ DomainKey, snap fakeConfigState) error {
			upstream.Keys = slices.Clone(snap.Keys)
			return nil
		},
	})

	if err := coord.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	events, unsub, err := coord.Broker().Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer unsub()

	_, _ = coord.Mutate(context.Background(), "scalars", func(s *fakeConfigState) error {
		s.Debug = true
		return nil
	})
	coord.QueueDomainAudit("scalars", PendingAuditRecord{Action: "config.save_scalar"})

	_, _ = coord.Mutate(context.Background(), "keys", func(s *fakeConfigState) error {
		s.Keys = append(s.Keys, "synthetic-added-key")
		return nil
	})
	coord.QueueDomainAudit("keys", PendingAuditRecord{Action: "api_key.create"})

	_ = coord.FlushNow(context.Background())

	select {
	case evt := <-events:
		if evt.Type != EventSyncError {
			t.Fatalf("expected sync_error, got %q", evt.Type)
		}
		if strings.Contains(evt.Error, "synthetic-added-key") {
			t.Fatalf("ScrubError leaked newly added secret in sync_error: %q", evt.Error)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for sync_error")
	}

	outcomesMu.Lock()
	scalarOK, hasScalar := outcomes["config.save_scalar"]
	keyOK, hasKey := outcomes["api_key.create"]
	outcomesMu.Unlock()
	if !hasScalar || scalarOK || !hasKey || !keyOK {
		t.Fatalf("expected independent 'keys' flush to succeed and 'scalars' to fail; got scalar=(%t,%t) key=(%t,%t)", hasScalar, scalarOK, hasKey, keyOK)
	}
	reconciled, err := coord.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(reconciled.Data.Keys) != 2 {
		t.Fatalf("expected valid 'keys' mutation to survive scalar failure, got %+v", reconciled.Data.Keys)
	}
}

func TestCoordinatorRefreshOnlyPublishesChangedSuccessfulBaselines(t *testing.T) {
	upstream := fakeConfigState{Secret: "initial-secret"}
	var loads, refreshed int
	var checkErr, loadErr error
	coord := New(Options[fakeConfigState]{
		Load: func(context.Context) (fakeConfigState, error) {
			loads++
			return cloneFakeConfigState(upstream), loadErr
		},
		Clone: cloneFakeConfigState,
		HasChanged: func(_ context.Context, snapshot fakeConfigState) (bool, error) {
			return snapshot.Secret != upstream.Secret, checkErr
		},
		AfterRefresh:  func() { refreshed++ },
		RefreshScopes: []string{"management-config", "management-providers"},
	})
	if err := coord.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = coord.Close(context.Background()) }()
	events, unsubscribe, err := coord.Broker().Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()

	if err := coord.RefreshNow(t.Context()); err != nil {
		t.Fatal(err)
	}
	if loads != 1 || refreshed != 0 || coord.Version() != 1 {
		t.Fatalf("unchanged state caused a reload or notification: loads=%d refreshed=%d version=%d", loads, refreshed, coord.Version())
	}
	upstream.Secret = "external-secret-never-broadcast"
	upstream.Debug = true
	checkErr = errors.New("CPA unavailable")
	if err := coord.RefreshNow(t.Context()); !errors.Is(err, checkErr) {
		t.Fatalf("check error=%v", err)
	}
	checkErr = nil
	loadErr = errors.New("configuration read failed")
	if err := coord.RefreshNow(t.Context()); !errors.Is(err, loadErr) {
		t.Fatalf("load error=%v", err)
	}
	env, err := coord.Read(t.Context())
	if err != nil || env.Data.Debug || env.Version != 1 {
		t.Fatalf("failed refresh replaced the last good baseline: %+v %v", env, err)
	}
	select {
	case event := <-events:
		t.Fatalf("unchanged/failed refresh emitted event: %+v", event)
	default:
	}
	loadErr = nil
	if err := coord.RefreshNow(t.Context()); err != nil {
		t.Fatal(err)
	}
	env, err = coord.Read(t.Context())
	if err != nil || !env.Data.Debug || env.Data.Secret != upstream.Secret || env.Version != 2 {
		t.Fatalf("refresh did not recover authoritative state: %+v %v", env, err)
	}
	event := <-events
	if event.Type != EventStateSync || event.Version != 2 || event.Data != nil || !slices.Equal(event.Scopes, []string{"management-config", "management-providers"}) {
		t.Fatalf("refresh event must invalidate scopes without secret-bearing state: %+v", event)
	}
	if err := coord.RefreshNow(t.Context()); err != nil {
		t.Fatal(err)
	}
	if loads != 3 || refreshed != 1 || coord.Version() != 2 {
		t.Fatalf("same baseline was published repeatedly: loads=%d refreshed=%d version=%d", loads, refreshed, coord.Version())
	}
}

func TestCoordinatorRefreshPreservesMutationArrivingDuringLoad(t *testing.T) {
	loadStarted, releaseLoad := make(chan struct{}), make(chan struct{})
	var loads int
	coord := New(Options[fakeConfigState]{
		Load: func(context.Context) (fakeConfigState, error) {
			loads++
			if loads > 1 {
				close(loadStarted)
				<-releaseLoad
				return fakeConfigState{Debug: true}, nil
			}
			return fakeConfigState{Keys: []string{"initial-key"}}, nil
		},
		Clone:      cloneFakeConfigState,
		HasChanged: func(context.Context, fakeConfigState) (bool, error) { return true, nil },
	})
	coord.RegisterDomain("keys", DomainSpec[fakeConfigState]{
		Flush: func(context.Context, DomainKey, fakeConfigState) error { return nil },
	})
	if err := coord.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = coord.Close(context.Background()) }()
	refreshDone := make(chan error, 1)
	go func() { refreshDone <- coord.RefreshNow(t.Context()) }()
	<-loadStarted
	_, err := coord.Mutate(t.Context(), "keys", func(state *fakeConfigState) error {
		state.Keys = append(state.Keys, "pending-key")
		return nil
	})
	close(releaseLoad)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-refreshDone; err != nil {
		t.Fatal(err)
	}
	env, err := coord.Read(t.Context())
	if err != nil || !coord.IsDirty() || !slices.Equal(env.Data.Keys, []string{"initial-key", "pending-key"}) {
		t.Fatalf("refresh discarded a newer mutation: %+v %v", env, err)
	}
	if env.Data.Debug {
		t.Fatal("background reload replaced a dirty projection")
	}
}

func TestCoordinatorRefreshLoopAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var upstreamMu sync.Mutex
		upstream := fakeConfigState{}
		isBlocking := false
		started := make(chan struct{})
		coord := New(Options[fakeConfigState]{
			Load: func(context.Context) (fakeConfigState, error) {
				upstreamMu.Lock()
				defer upstreamMu.Unlock()
				return upstream, nil
			},
			HasChanged: func(ctx context.Context, snapshot fakeConfigState) (bool, error) {
				upstreamMu.Lock()
				isBlocked, hasChanged := isBlocking, snapshot.Debug != upstream.Debug
				upstreamMu.Unlock()
				if isBlocked {
					close(started)
					<-ctx.Done()
					return false, ctx.Err()
				}
				return hasChanged, nil
			},
		})
		if err := coord.Bootstrap(t.Context()); err != nil {
			t.Fatal(err)
		}
		coord.Start()
		synctest.Wait()
		upstreamMu.Lock()
		upstream.Debug = true
		upstreamMu.Unlock()
		time.Sleep(DefaultRefreshInterval)
		synctest.Wait()
		env, err := coord.Read(t.Context())
		if err != nil || !env.Data.Debug || env.Version != 2 {
			t.Fatalf("background worker did not reconcile external change: %+v %v", env, err)
		}
		upstreamMu.Lock()
		isBlocking = true
		upstreamMu.Unlock()
		time.Sleep(DefaultRefreshInterval)
		synctest.Wait()
		<-started
		if err := coord.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
	})
}

func TestCoordinatorRefreshNonBlockingZeroCloneAndVersionGuard(t *testing.T) {
	t.Run("PrepareHasChanged skips Clone and WriteGate without blocking FlushNow", func(t *testing.T) {
		var cloneCount atomic.Int32
		var gateCount atomic.Int32
		probeStarted := make(chan struct{})
		releaseProbe := make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseProbe) }) }
		t.Cleanup(release)
		var gateMu sync.Mutex

		coord := New(Options[fakeConfigState]{
			Load: func(context.Context) (fakeConfigState, error) {
				return fakeConfigState{Debug: false, Keys: []string{"k1"}}, nil
			},
			Clone: func(s fakeConfigState) fakeConfigState {
				cloneCount.Add(1)
				return cloneFakeConfigState(s)
			},
			WithWriteGate: func(ctx context.Context, fn func(context.Context) error) error {
				gateCount.Add(1)
				gateMu.Lock()
				defer gateMu.Unlock()
				return fn(ctx)
			},
			PrepareHasChanged: func(state fakeConfigState, _ uint64) func(context.Context) (bool, error) {
				debugSnapshot := state.Debug
				return func(context.Context) (bool, error) {
					close(probeStarted)
					<-releaseProbe
					return debugSnapshot, nil
				}
			},
		})
		coord.RegisterDomain("scalars", DomainSpec[fakeConfigState]{
			Order: 1,
			Flush: func(context.Context, DomainKey, fakeConfigState) error { return nil },
		})

		if err := coord.Bootstrap(t.Context()); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = coord.Close(context.Background()) }()

		clonesBefore := cloneCount.Load()
		refreshDone := make(chan error, 1)
		go func() { refreshDone <- coord.RefreshNow(t.Context()) }()
		select {
		case <-probeStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("RefreshNow did not enter PrepareHasChanged probe")
		}

		// PrepareHasChanged must not clone state or enter WithWriteGate.
		if got := cloneCount.Load() - clonesBefore; got != 0 {
			t.Fatalf("PrepareHasChanged cloned state %d times, want 0", got)
		}
		if got := gateCount.Load(); got != 0 {
			t.Fatalf("RefreshNow acquired WithWriteGate %d times, want 0", got)
		}

		// While RefreshNow is stalled in probe I/O, Mutate + FlushNow must proceed immediately.
		writeDone := make(chan error, 1)
		go func() {
			if _, err := coord.Mutate(t.Context(), "scalars", func(s *fakeConfigState) error {
				s.Debug = true
				return nil
			}); err != nil {
				writeDone <- err
				return
			}
			writeDone <- coord.FlushNow(t.Context())
		}()
		select {
		case err := <-writeDone:
			if err != nil {
				t.Fatalf("Mutate/FlushNow failed while RefreshNow was in flight: %v", err)
			}
		case <-time.After(2 * time.Second):
			release()
			t.Fatal("Mutate/FlushNow blocked behind in-flight RefreshNow")
		}

		release()
		select {
		case err := <-refreshDone:
			if err != nil {
				t.Fatalf("RefreshNow returned error: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("RefreshNow did not exit after probe release")
		}
	})

	t.Run("stale Load discarded after Mutate and FlushNow complete cleanly without invoking OnCommit", func(t *testing.T) {
		loadStarted := make(chan struct{})
		releaseLoad := make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseLoad) }) }
		t.Cleanup(release)
		var loadCalls atomic.Int32
		var committedMu sync.Mutex
		var committedKeys [][]string

		coord := New(Options[fakeConfigState]{
			Load: func(context.Context) (fakeConfigState, error) {
				if loadCalls.Add(1) == 1 {
					return fakeConfigState{Debug: false, Keys: []string{"v1"}}, nil
				}
				close(loadStarted)
				<-releaseLoad
				return fakeConfigState{Debug: false, Keys: []string{"stale-load"}}, nil
			},
			Clone: cloneFakeConfigState,
			OnCommit: func(state fakeConfigState, _ uint64) {
				committedMu.Lock()
				committedKeys = append(committedKeys, slices.Clone(state.Keys))
				committedMu.Unlock()
			},
			PrepareHasChanged: func(fakeConfigState, uint64) func(context.Context) (bool, error) {
				return func(context.Context) (bool, error) { return true, nil }
			},
		})
		coord.RegisterDomain("keys", DomainSpec[fakeConfigState]{
			Order: 1,
			Flush: func(context.Context, DomainKey, fakeConfigState) error { return nil },
		})

		if err := coord.Bootstrap(t.Context()); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = coord.Close(context.Background()) }()

		refreshDone := make(chan error, 1)
		go func() { refreshDone <- coord.RefreshNow(t.Context()) }()
		select {
		case <-loadStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("RefreshNow did not enter Load")
		}

		// Mutate and FlushNow BOTH finish while RefreshNow is blocked in Load,
		// so dirtyGen is empty again when RefreshNow attempts to commit.
		// Run in a goroutine with a bounded wait so a regression that holds flushMu
		// during Load fails fast instead of hanging until the package timeout.
		writeDone := make(chan error, 1)
		go func() {
			if _, err := coord.Mutate(t.Context(), "keys", func(s *fakeConfigState) error {
				s.Keys = []string{"v2-flushed"}
				return nil
			}); err != nil {
				writeDone <- err
				return
			}
			writeDone <- coord.FlushNow(t.Context())
		}()
		select {
		case err := <-writeDone:
			if err != nil {
				release()
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			release()
			t.Fatal("Mutate+FlushNow blocked while RefreshNow held Load")
		}
		if coord.IsDirty() {
			t.Fatal("expected FlushNow to clear dirty state")
		}
		versionAfterFlush := coord.Version()

		release()
		select {
		case err := <-refreshDone:
			if err != nil {
				t.Fatalf("RefreshNow failed: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("RefreshNow did not exit after Load release")
		}

		env, err := coord.Read(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if env.Version != versionAfterFlush || !slices.Equal(env.Data.Keys, []string{"v2-flushed"}) {
			t.Fatalf("stale RefreshNow overwrote flushed state: version=%d keys=%v", env.Version, env.Data.Keys)
		}
		committedMu.Lock()
		gotCommitted := slices.Clone(committedKeys)
		committedMu.Unlock()
		for _, keys := range gotCommitted {
			if slices.Contains(keys, "stale-load") {
				t.Fatalf("discarded RefreshNow invoked OnCommit with stale state: %v", gotCommitted)
			}
		}
	})

	t.Run("stale Load discarded after concurrent Invalidate without invoking OnCommit", func(t *testing.T) {
		loadStarted := make(chan struct{})
		releaseLoad := make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseLoad) }) }
		t.Cleanup(release)
		var loadCalls atomic.Int32
		var staleCommitted atomic.Bool

		coord := New(Options[fakeConfigState]{
			Load: func(context.Context) (fakeConfigState, error) {
				switch loadCalls.Add(1) {
				case 1:
					return fakeConfigState{Keys: []string{"v1"}}, nil
				case 2:
					close(loadStarted)
					<-releaseLoad
					return fakeConfigState{Keys: []string{"stale-pre-invalidate"}}, nil
				default:
					return fakeConfigState{Keys: []string{"v2-post-structural-write"}}, nil
				}
			},
			Clone: cloneFakeConfigState,
			OnCommit: func(state fakeConfigState, _ uint64) {
				if slices.Contains(state.Keys, "stale-pre-invalidate") {
					staleCommitted.Store(true)
				}
			},
			PrepareHasChanged: func(fakeConfigState, uint64) func(context.Context) (bool, error) {
				return func(context.Context) (bool, error) { return true, nil }
			},
		})
		if err := coord.Bootstrap(t.Context()); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = coord.Close(context.Background()) }()

		refreshDone := make(chan error, 1)
		go func() { refreshDone <- coord.RefreshNow(t.Context()) }()
		select {
		case <-loadStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("RefreshNow did not enter Load")
		}

		// Simulate a synchronous structural write calling Invalidate while RefreshNow is loading.
		coord.Invalidate("management-config")
		release()
		select {
		case err := <-refreshDone:
			if err != nil {
				t.Fatalf("RefreshNow failed: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("RefreshNow did not exit after Load release")
		}

		if staleCommitted.Load() {
			t.Fatal("discarded RefreshNow invoked OnCommit after Invalidate")
		}
		env, err := coord.Read(t.Context())
		if err != nil || !slices.Equal(env.Data.Keys, []string{"v2-post-structural-write"}) {
			t.Fatalf("expected post-invalidate Read to load fresh state, got %+v err=%v", env.Data.Keys, err)
		}
	})

	t.Run("RefreshNow skips during AfterFlush while isFlushing is active", func(t *testing.T) {
		afterFlushEntered := make(chan struct{})
		releaseAfterFlush := make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseAfterFlush) }) }
		t.Cleanup(release)
		var probeCalls atomic.Int32

		coord := New(Options[fakeConfigState]{
			Load: func(context.Context) (fakeConfigState, error) {
				return fakeConfigState{Debug: false}, nil
			},
			Clone: cloneFakeConfigState,
			PrepareHasChanged: func(fakeConfigState, uint64) func(context.Context) (bool, error) {
				probeCalls.Add(1)
				return func(context.Context) (bool, error) { return true, nil }
			},
			AfterFlush: func(context.Context, []DomainKey) {
				close(afterFlushEntered)
				<-releaseAfterFlush
			},
		})
		coord.RegisterDomain("scalars", DomainSpec[fakeConfigState]{
			Order: 1,
			Flush: func(context.Context, DomainKey, fakeConfigState) error { return nil },
		})
		if err := coord.Bootstrap(t.Context()); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = coord.Close(context.Background()) }()

		if _, err := coord.Mutate(t.Context(), "scalars", func(s *fakeConfigState) error {
			s.Debug = true
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		flushDone := make(chan error, 1)
		go func() { flushDone <- coord.FlushNow(t.Context()) }()
		select {
		case <-afterFlushEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("FlushNow did not enter AfterFlush")
		}

		// dirtyGen is already cleared before AfterFlush, yet RefreshNow must return immediately without blocking.
		refreshDone := make(chan error, 1)
		go func() { refreshDone <- coord.RefreshNow(t.Context()) }()
		select {
		case err := <-refreshDone:
			if err != nil {
				t.Fatalf("RefreshNow during AfterFlush returned error: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("RefreshNow blocked while AfterFlush was active")
		}
		if got := probeCalls.Load(); got != 0 {
			t.Fatalf("RefreshNow probed %d times during active AfterFlush, want 0", got)
		}

		release()
		select {
		case err := <-flushDone:
			if err != nil {
				t.Fatalf("FlushNow failed: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("FlushNow did not finish after AfterFlush release")
		}
	})

	t.Run("IsWriteActive skips entry probe and rejects commit while external write is active", func(t *testing.T) {
		var writeActive atomic.Bool
		var probeCalls atomic.Int32
		loadEntered := make(chan struct{})
		releaseLoad := make(chan struct{})
		var loadReleaseOnce sync.Once
		release := func() { loadReleaseOnce.Do(func() { close(releaseLoad) }) }
		t.Cleanup(release)
		var loadCount atomic.Int32

		coord := New(Options[fakeConfigState]{
			Load: func(context.Context) (fakeConfigState, error) {
				if loadCount.Add(1) == 1 {
					return fakeConfigState{Keys: []string{"v1"}}, nil
				}
				close(loadEntered)
				<-releaseLoad
				return fakeConfigState{Keys: []string{"intermediate-write"}}, nil
			},
			Clone:         cloneFakeConfigState,
			IsWriteActive: func() bool { return writeActive.Load() },
			PrepareHasChanged: func(fakeConfigState, uint64) func(context.Context) (bool, error) {
				probeCalls.Add(1)
				return func(context.Context) (bool, error) { return true, nil }
			},
		})
		if err := coord.Bootstrap(t.Context()); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = coord.Close(context.Background()) }()

		// When an external structural write is already active, RefreshNow skips probing.
		writeActive.Store(true)
		if err := coord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("RefreshNow failed: %v", err)
		}
		if got := probeCalls.Load(); got != 0 {
			t.Fatalf("RefreshNow probed %d times while IsWriteActive=true, want 0", got)
		}

		// When an external write starts while RefreshNow is mid-Load, RefreshNow must not commit.
		writeActive.Store(false)
		refreshDone := make(chan error, 1)
		go func() { refreshDone <- coord.RefreshNow(t.Context()) }()
		select {
		case <-loadEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("RefreshNow did not enter Load")
		}
		writeActive.Store(true)
		release()
		select {
		case err := <-refreshDone:
			if err != nil {
				t.Fatalf("RefreshNow failed: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("RefreshNow did not finish after Load release")
		}

		env, err := coord.Read(t.Context())
		if err != nil || !slices.Equal(env.Data.Keys, []string{"v1"}) || env.Version != 1 {
			t.Fatalf("RefreshNow committed intermediate baseline while external write was active: version=%d keys=%v", env.Version, env.Data.Keys)
		}
	})

	t.Run("RefreshNow aborts commit when context is canceled while waiting on publishMu", func(t *testing.T) {
		afterRefreshEntered := make(chan struct{})
		releaseAfterRefresh := make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseAfterRefresh) }) }
		t.Cleanup(release)

		load2Done := make(chan struct{})
		var loadCalls atomic.Int32
		coord := New(Options[fakeConfigState]{
			Load: func(context.Context) (fakeConfigState, error) {
				switch loadCalls.Add(1) {
				case 1:
					return fakeConfigState{Keys: []string{"v1"}}, nil
				case 2:
					return fakeConfigState{Keys: []string{"v2-first"}}, nil
				default:
					close(load2Done)
					return fakeConfigState{Keys: []string{"v3-canceled"}}, nil
				}
			},
			Clone: cloneFakeConfigState,
			PrepareHasChanged: func(fakeConfigState, uint64) func(context.Context) (bool, error) {
				return func(context.Context) (bool, error) { return true, nil }
			},
			AfterRefresh: func() {
				if loadCalls.Load() == 2 {
					close(afterRefreshEntered)
					<-releaseAfterRefresh
				}
			},
		})
		if err := coord.Bootstrap(t.Context()); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = coord.Close(context.Background()) }()

		// Refresh #1 commits v2 and holds publishMu inside AfterRefresh.
		firstDone := make(chan error, 1)
		go func() { firstDone <- coord.RefreshNow(t.Context()) }()
		select {
		case <-afterRefreshEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("first RefreshNow did not enter AfterRefresh")
		}

		// Refresh #2 observes v2 (since c.mu is unlocked before AfterRefresh), finishes Load #3,
		// passes the pre-publishMu ctx.Err() check cleanly, and parks waiting on publishMu.
		// Signal deterministically on that first nil Err() check, then cancel ctx2 and release publishMu
		// so the post-publishMu cancellation check is strictly exercised.
		ctx2Base, cancel2 := context.WithCancel(t.Context())
		firstNilErrSeen := make(chan struct{})
		ctx2 := &firstNilErrSignalingContext{Context: ctx2Base, onFirstNilErr: firstNilErrSeen}
		secondDone := make(chan error, 1)
		go func() { secondDone <- coord.RefreshNow(ctx2) }()
		select {
		case <-load2Done:
		case <-time.After(2 * time.Second):
			release()
			t.Fatal("second RefreshNow did not finish Load")
		}
		select {
		case <-firstNilErrSeen:
		case <-time.After(2 * time.Second):
			release()
			t.Fatal("second RefreshNow did not reach pre-publishMu ctx.Err() check")
		}
		cancel2()
		release()

		select {
		case err := <-firstDone:
			if err != nil {
				t.Fatalf("first RefreshNow failed: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("first RefreshNow did not finish")
		}
		select {
		case err := <-secondDone:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("second RefreshNow err = %v, want context.Canceled", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("second RefreshNow did not finish")
		}

		env, err := coord.Read(t.Context())
		if err != nil || !slices.Equal(env.Data.Keys, []string{"v2-first"}) {
			t.Fatalf("canceled RefreshNow committed state: version=%d keys=%v", env.Version, env.Data.Keys)
		}
	})
}

// firstNilErrSignalingContext closes onFirstNilErr the first time Err() returns nil,
// letting tests pause deterministically between the pre-lock and post-lock ctx.Err() checks.
type firstNilErrSignalingContext struct {
	context.Context
	once          sync.Once
	onFirstNilErr chan struct{}
}

func (c *firstNilErrSignalingContext) Err() error {
	err := c.Context.Err()
	if err == nil {
		c.once.Do(func() { close(c.onFirstNilErr) })
	}
	return err
}

func TestCoordinatorDoIfBaselineGenGuardsAgainstConcurrentCommit(t *testing.T) {
	coord := New(Options[fakeConfigState]{
		Load: func(context.Context) (fakeConfigState, error) {
			return fakeConfigState{Debug: false}, nil
		},
		Clone: cloneFakeConfigState,
	})
	if err := coord.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = coord.Close(context.Background()) }()

	gen1 := coord.BaselineGen()
	if gen1 == 0 {
		t.Fatal("expected non-zero BaselineGen after Bootstrap")
	}

	// Notify advances Version without advancing BaselineGen, so DoIfBaselineGen
	// still matches gen1.
	coord.Notify("preferences")
	ran := false
	if !coord.DoIfBaselineGen(gen1, func() { ran = true }) || !ran {
		t.Fatalf("DoIfBaselineGen(%d) after Notify = false/ran=%v, want true", gen1, ran)
	}

	// UpdateBaseline advances BaselineGen atomically, rejecting stale gen1 guards.
	if !coord.UpdateBaseline(func(state *fakeConfigState, _ []DomainKey) { state.Debug = true }) {
		t.Fatal("UpdateBaseline unexpectedly returned false")
	}
	gen2 := coord.BaselineGen()
	if gen2 <= gen1 {
		t.Fatalf("BaselineGen after UpdateBaseline = %d, want > %d", gen2, gen1)
	}
	staleRan := false
	if coord.DoIfBaselineGen(gen1, func() { staleRan = true }) || staleRan {
		t.Fatalf("stale DoIfBaselineGen(%d) executed after UpdateBaseline (gen=%d)", gen1, gen2)
	}

	// Closing the coordinator causes DoIfBaselineGen to reject even the latest gen.
	if err := coord.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	closedRan := false
	if coord.DoIfBaselineGen(gen2, func() { closedRan = true }) || closedRan {
		t.Fatalf("DoIfBaselineGen(%d) executed after Close", gen2)
	}
}

func TestRefreshCleanBaselinePublishesScopedStateSyncOnlyWhenAccepted(t *testing.T) {
	var onCommitGens []uint64
	coord := New(Options[fakeConfigState]{
		Load: func(context.Context) (fakeConfigState, error) {
			return fakeConfigState{Keys: []string{"initial"}}, nil
		},
		Clone: cloneFakeConfigState,
		OnCommit: func(_ fakeConfigState, baselineGen uint64) {
			onCommitGens = append(onCommitGens, baselineGen)
		},
	})
	if err := coord.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = coord.Close(context.Background()) }()

	events, unsub, err := coord.Broker().Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer unsub()

	initialVersion := coord.Version()
	initialGen := coord.BaselineGen()

	// Rejected repair (mismatched expectedVersion) must NOT publish any event.
	if coord.RefreshCleanBaseline(initialVersion+99, func(state *fakeConfigState) {
		state.Keys = []string{"stale"}
	}, "management-providers", "management-routing") {
		t.Fatal("expected RefreshCleanBaseline with stale expectedVersion to be rejected")
	}
	select {
	case ev := <-events:
		t.Fatalf("rejected RefreshCleanBaseline unexpectedly published event: %+v", ev)
	default:
	}

	// Accepted repair bumps version & baselineGen, runs OnCommit, and publishes
	// a single deduplicated, sorted state_sync event at the committed version.
	if !coord.RefreshCleanBaseline(initialVersion, func(state *fakeConfigState) {
		state.Keys = []string{"repaired"}
	}, "management-routing", "management-providers", "management-providers", "") {
		t.Fatal("expected RefreshCleanBaseline on clean version to succeed")
	}
	committedVersion := coord.Version()
	if committedVersion != initialVersion+1 {
		t.Fatalf("Version after accepted repair = %d, want %d", committedVersion, initialVersion+1)
	}
	if coord.BaselineGen() != initialGen+1 {
		t.Fatalf("BaselineGen after accepted repair = %d, want %d", coord.BaselineGen(), initialGen+1)
	}
	if len(onCommitGens) != 2 || onCommitGens[1] != initialGen+1 {
		t.Fatalf("OnCommit baseline gens = %v, want [%d, %d]", onCommitGens, initialGen, initialGen+1)
	}
	select {
	case ev := <-events:
		wantScopes := []string{"management-providers", "management-routing"}
		if ev.Type != EventStateSync || ev.Version != committedVersion || !slices.Equal(ev.Scopes, wantScopes) {
			t.Fatalf("RefreshCleanBaseline event = %+v, want state_sync v=%d scopes=%v", ev, committedVersion, wantScopes)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for RefreshCleanBaseline state_sync event")
	}

	// Dirty state also rejects RefreshCleanBaseline without emitting any event.
	coord.RegisterDomain("keys", DomainSpec[fakeConfigState]{
		Flush: func(context.Context, DomainKey, fakeConfigState) error { return nil },
	})
	dirtyVersion, err := coord.Mutate(t.Context(), "keys", func(state *fakeConfigState) error {
		state.Keys = []string{"dirty"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if coord.RefreshCleanBaseline(dirtyVersion, func(state *fakeConfigState) {
		state.Keys = []string{"rejected-dirty"}
	}, "management-providers") {
		t.Fatal("expected RefreshCleanBaseline on dirty state to be rejected")
	}
	select {
	case ev := <-events:
		t.Fatalf("rejected dirty RefreshCleanBaseline unexpectedly published event: %+v", ev)
	default:
	}
}

func TestCoordinatorPartialFlushErrorDeliversPerMemberAudits(t *testing.T) {
	upstream := fakeConfigState{Keys: []string{"k-a", "k-b"}}
	var (
		mu             sync.Mutex
		outcomes       = map[string]error{}
		afterFlushKeys []DomainKey
	)
	memberErr := errors.New("stale member")
	coord := New(Options[fakeConfigState]{
		Load: func(context.Context) (fakeConfigState, error) {
			mu.Lock()
			defer mu.Unlock()
			return cloneFakeConfigState(upstream), nil
		},
		Clone: cloneFakeConfigState,
		OnDomainOutcome: func(rec PendingAuditRecord, flushErr error, _ fakeConfigState) {
			mu.Lock()
			outcomes[rec.TargetID] = flushErr
			mu.Unlock()
		},
		AfterFlush: func(_ context.Context, domains []DomainKey) {
			mu.Lock()
			afterFlushKeys = append(afterFlushKeys, domains...)
			mu.Unlock()
		},
	})
	coord.RegisterDomain("provider_family:codex", DomainSpec[fakeConfigState]{
		Order:  35,
		Scopes: []string{"management-providers"},
		Flush: func(_ context.Context, _ DomainKey, _ fakeConfigState) error {
			mu.Lock()
			upstream.Keys = []string{"k-a", "k-b-disabled"}
			mu.Unlock()
			return &PartialFlushError{
				Err:              memberErr,
				SucceededMembers: map[string]bool{"member:b": true},
				FailedMembers:    map[string]error{"member:a": memberErr},
			}
		},
	})
	if err := coord.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = coord.Close(context.Background()) }()

	if _, err := coord.MutateWithAudit(t.Context(), "provider_family:codex", &PendingAuditRecord{
		Action:    "provider.toggle_status",
		TargetID:  "codex-0",
		MemberKey: "member:a",
	}, func(s *fakeConfigState) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := coord.MutateWithAudit(t.Context(), "provider_family:codex", &PendingAuditRecord{
		Action:    "provider.toggle_status",
		TargetID:  "codex-1",
		MemberKey: "member:b",
	}, func(s *fakeConfigState) error { return nil }); err != nil {
		t.Fatal(err)
	}

	if err := coord.FlushNow(t.Context()); !errors.Is(err, memberErr) {
		t.Fatalf("FlushNow = %v, want %v", err, memberErr)
	}
	mu.Lock()
	gotA, hasA := outcomes["codex-0"]
	gotB, hasB := outcomes["codex-1"]
	flushedCopy := slices.Clone(afterFlushKeys)
	mu.Unlock()
	if !hasA || !errors.Is(gotA, memberErr) {
		t.Fatalf("expected codex-0 failure audit with %v, got (%t, %v)", memberErr, hasA, gotA)
	}
	if !hasB || gotB != nil {
		t.Fatalf("expected codex-1 success audit (nil error), got (%t, %v)", hasB, gotB)
	}
	if !slices.Contains(flushedCopy, DomainKey("provider_family:codex")) {
		t.Fatalf("expected AfterFlush to include partially flushed domain, got %v", flushedCopy)
	}
	reconciled, err := coord.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(reconciled.Data.Keys, []string{"k-a", "k-b-disabled"}) {
		t.Fatalf("expected reloaded state to preserve applied member change, got %v", reconciled.Data.Keys)
	}
}

func TestCoordinatorStateEpochSeparatesMutationsFromLocalNotify(t *testing.T) {
	coord := New(Options[fakeConfigState]{
		Load: func(context.Context) (fakeConfigState, error) {
			return fakeConfigState{Debug: false}, nil
		},
		Clone: cloneFakeConfigState,
	})
	coord.RegisterDomain("scalars", DomainSpec[fakeConfigState]{
		Order: 1,
		Flush: func(context.Context, DomainKey, fakeConfigState) error { return nil },
	})
	if err := coord.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = coord.Close(context.Background()) }()

	epochAfterBoot := coord.StateEpoch()
	verAfterBoot := coord.Version()
	if epochAfterBoot == 0 || verAfterBoot == 0 {
		t.Fatalf("expected nonzero epoch/version after bootstrap: epoch=%d version=%d", epochAfterBoot, verAfterBoot)
	}

	// Notify advances SSE Version for local metadata scopes without advancing StateEpoch.
	coord.Notify("management-quota")
	if coord.Version() != verAfterBoot+1 {
		t.Fatalf("Notify version = %d, want %d", coord.Version(), verAfterBoot+1)
	}
	if coord.StateEpoch() != epochAfterBoot {
		t.Fatalf("Notify unexpectedly advanced StateEpoch: got %d, want %d", coord.StateEpoch(), epochAfterBoot)
	}

	// Mutate and Invalidate both advance StateEpoch.
	if _, err := coord.Mutate(t.Context(), "scalars", func(s *fakeConfigState) error {
		s.Debug = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	epochAfterMutate := coord.StateEpoch()
	if epochAfterMutate <= epochAfterBoot {
		t.Fatalf("Mutate did not advance StateEpoch: %d <= %d", epochAfterMutate, epochAfterBoot)
	}

	coord.Invalidate("management-auth-files")
	epochAfterDeferredInvalidate := coord.StateEpoch()
	if epochAfterDeferredInvalidate <= epochAfterMutate {
		t.Fatalf("Invalidate did not advance StateEpoch: %d <= %d", epochAfterDeferredInvalidate, epochAfterMutate)
	}

	// Flushing the dirty domain applies the deferred invalidation (dropping isReady)
	// and must advance StateEpoch again so cached projections from the dirty window
	// cannot be reused after invalidation takes effect.
	if err := coord.FlushNow(t.Context()); err != nil {
		t.Fatal(err)
	}
	if coord.StateEpoch() <= epochAfterDeferredInvalidate {
		t.Fatalf("FlushNow applying deferred invalidation did not advance StateEpoch: %d <= %d", coord.StateEpoch(), epochAfterDeferredInvalidate)
	}
}
