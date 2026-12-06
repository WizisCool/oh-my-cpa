package repository

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/domain"
	"github.com/oh-my-cpa/oh-my-cpa/internal/pricing"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

var pbtRepoCounter atomic.Int64

func openPBTRepo(t *testing.T) *Repository {
	t.Helper()
	dsn := fmt.Sprintf("file:omc_repo_pbt_%d?mode=memory&cache=shared", pbtRepoCounter.Add(1))
	db, err := Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("Open(%s): %v", dsn, err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repo := New(db)
	now := time.Now().UTC()
	for _, id := range []string{"inst-1", "inst-pbt"} {
		if err := repo.UpsertInstance(context.Background(), domain.CPAInstance{
			ID: id, Name: id, BaseURL: "http://127.0.0.1:8317",
			ManagementKeyCiphertext: []byte("c"), ManagementKeyNonce: []byte("n"),
			CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("UpsertInstance(%s): %v", id, err)
		}
	}
	return repo
}

// TestCounterexampleResponseHeaderSanitizationBypass reproduces
// SEC-RESP-HEADER-SANITIZATION-BYPASS: a crafted ResponseHeaders string starting
// with the Cloudflare prefix must NEVER bypass allowlist sanitization.
func TestCounterexampleResponseHeaderSanitizationBypass(t *testing.T) {
	t.Parallel()
	repo := openPBTRepo(t)
	ctx := context.Background()
	canary := "topsecret_cookie_canary_998877"
	crafted := fmt.Sprintf(`{"cf-cache-status":"DYNAMIC","cf-ray":"12345-SJC","set-cookie":"%s","authorization":"Bearer %s"}`, canary, canary)

	ev := usage.Event{
		EventKey:        "hdr-bypass-1",
		InstanceID:      "inst-1",
		RequestID:       "req-hdr-bypass-1",
		TimestampMS:     time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC).UnixMilli(),
		Provider:        "codex",
		Model:           "gpt-5",
		InputTokens:     100,
		OutputTokens:    50,
		TotalTokens:     150,
		ResponseHeaders: crafted,
	}
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{ev}); err != nil {
		t.Fatalf("InsertUsageEvents: %v", err)
	}
	var stored string
	if err := repo.SQL().QueryRowContext(ctx, `SELECT response_headers FROM usage_events WHERE event_key = ?`, ev.EventKey).Scan(&stored); err != nil {
		t.Fatalf("query response_headers: %v", err)
	}
	if strings.Contains(stored, canary) || strings.Contains(strings.ToLower(stored), "set-cookie") || strings.Contains(strings.ToLower(stored), "authorization") {
		t.Fatalf("SEC-RESP-HEADER-SANITIZATION-BYPASS: disallowed headers persisted verbatim: %s", stored)
	}
}

// TestCounterexampleTrendsAndCapacityCountZeroTotalWithComponentTokens reproduces
// TRENDS-QUOTA-CAPACITY-ZERO-TOTAL-FILTER: events with total_tokens=0 and positive
// component tokens must be counted by quota capacity and trends stream queries.
func TestCounterexampleTrendsAndCapacityCountZeroTotalWithComponentTokens(t *testing.T) {
	t.Parallel()
	repo := openPBTRepo(t)
	ctx := context.Background()

	cycleStart := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC).UnixMilli()
	cycleEnd := cycleStart + 5*HourBucketMS
	ev := usage.Event{
		EventKey:     "zero-total-1",
		InstanceID:   "inst-1",
		RequestID:    "req-zero-total-1",
		TimestampMS:  cycleStart + 60_000,
		LatencyMS:    500,
		Provider:     "codex",
		AuthIndex:    "auth-zero-total",
		Model:        "gpt-5",
		InputTokens:  1200,
		OutputTokens: 300,
		TotalTokens:  0, // upstream omitted total_tokens
	}
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{ev}); err != nil {
		t.Fatalf("InsertUsageEvents: %v", err)
	}

	window := quota.QuotaWindow{ID: "5h", Kind: "5h", Scope: "standard"}
	capUsage, _, reason, err := queryCapacityUsageBounded(ctx, repo.SQL(), ev.AuthIndex, window, cycleStart, cycleStart, cycleEnd, 0)
	if err != nil || reason != "" {
		t.Fatalf("queryCapacityUsageBounded: err=%v reason=%q", err, reason)
	}
	if capUsage.Requests != 1 || capUsage.Tokens != 1500 {
		t.Fatalf("TRENDS-QUOTA-CAPACITY-ZERO-TOTAL-FILTER: capacity bounded got requests=%d tokens=%d, want requests=1 tokens=1500",
			capUsage.Requests, capUsage.Tokens)
	}

	var maxID int64
	if err := repo.SQL().QueryRowContext(ctx, `SELECT MAX(id) FROM usage_events`).Scan(&maxID); err != nil {
		t.Fatal(err)
	}
	late, lateReason, err := queryLateCapacityEntries(ctx, repo.SQL(), ev.AuthIndex, window, cycleStart, cycleEnd, 0, maxID)
	if err != nil || lateReason != "" {
		t.Fatalf("queryLateCapacityEntries: err=%v reason=%q", err, lateReason)
	}
	if len(late) != 1 || late[0].usage.Tokens != 1500 {
		t.Fatalf("TRENDS-QUOTA-CAPACITY-ZERO-TOTAL-FILTER: late capacity entries=%+v, want 1 entry with tokens=1500", late)
	}

	// Verify ReadQuotaTrendBatch also flags HasCapacityTokens for this event.
	var trendSawCapacity bool
	var trendTokens int64
	_, err = repo.ReadQuotaTrendBatch(ctx, ev.InstanceID, []QuotaTrendCredentialSpan{{
		AuthIndex:     ev.AuthIndex,
		FromMS:        cycleStart,
		ToMS:          cycleEnd,
		NeedCapFromMS: cycleStart,
		NeedCapToMS:   cycleEnd,
	}}, func(_ string, _ int64, e QuotaTrendStreamEvent) {
		if e.HasCapacityTokens {
			trendSawCapacity = true
			trendTokens += e.CapacityUsage.Tokens
		}
	})
	if err != nil {
		t.Fatalf("ReadQuotaTrendBatch: %v", err)
	}
	if !trendSawCapacity || trendTokens != 1500 {
		t.Fatalf("TRENDS-QUOTA-CAPACITY-ZERO-TOTAL-FILTER: trend stream sawCapacity=%v tokens=%d, want true/1500", trendSawCapacity, trendTokens)
	}

	// Verify cache-read aliases (cached_tokens and cache_read_tokens) are not double-counted
	// when total/input/output are all zero, across both SQL and Go streamed capacity paths.
	cacheOnly := usage.Event{
		EventKey:            "ce-cache-alias-only-1",
		InstanceID:          "inst-pbt",
		RequestID:           "req-cache-alias-only-1",
		TimestampMS:         cycleStart + 2*60_000,
		AuthIndex:           "auth-zero-total-cache-only",
		Provider:            "claude",
		Model:               "claude-sonnet-4-5",
		CachedTokens:        100,
		CacheReadTokens:     100,
		CacheCreationTokens: 25,
		TotalTokens:         0,
	}
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{cacheOnly}); err != nil {
		t.Fatalf("InsertUsageEvents(cacheOnly): %v", err)
	}
	cacheBounded, _, reason, err := queryCapacityUsageBounded(ctx, repo.SQL(), cacheOnly.AuthIndex, window, cycleStart, cycleStart, cycleEnd, 0)
	if err != nil || reason != "" {
		t.Fatalf("queryCapacityUsageBounded(cacheOnly): err=%v reason=%q", err, reason)
	}
	if cacheBounded.Requests != 1 || cacheBounded.Tokens != 125 {
		t.Fatalf("cache-read alias double-count in SQL path: requests=%d tokens=%d, want 1/125", cacheBounded.Requests, cacheBounded.Tokens)
	}
	if err := repo.SQL().QueryRowContext(ctx, `SELECT MAX(id) FROM usage_events`).Scan(&maxID); err != nil {
		t.Fatal(err)
	}
	cacheLate, lateReason, err := queryLateCapacityEntries(ctx, repo.SQL(), cacheOnly.AuthIndex, window, cycleStart, cycleEnd, 0, maxID)
	if err != nil || lateReason != "" {
		t.Fatalf("queryLateCapacityEntries(cacheOnly): err=%v reason=%q", err, lateReason)
	}
	if len(cacheLate) != 1 || cacheLate[0].usage.Tokens != 125 {
		t.Fatalf("cache-read alias double-count in streamed path: entries=%+v, want 1 entry with tokens=125", cacheLate)
	}
}

// TestCounterexampleChannelModelPriceBumpsAnalyticsMetaRevision reproduces
// PRICING-CHANNEL-MODEL-NO-CACHE-INVALIDATION.
func TestCounterexampleChannelModelPriceBumpsAnalyticsMetaRevision(t *testing.T) {
	t.Parallel()
	repo := openPBTRepo(t)
	ctx := context.Background()

	rev0 := repo.AnalyticsMetaRevision()
	if err := repo.UpsertChannelModelPrice(ctx, pricing.ModelPrice{
		Channel:          "chan-a",
		Model:            "gpt-5",
		PromptPricePer1M: 2.0,
		CompletionPer1M:  6.0,
		PriceMultiplier:  1.0,
		Source:           pricing.SourceManual,
	}); err != nil {
		t.Fatalf("UpsertChannelModelPrice: %v", err)
	}
	rev1 := repo.AnalyticsMetaRevision()
	if rev1 <= rev0 {
		t.Fatalf("UpsertChannelModelPrice did not bump AnalyticsMetaRevision (%d -> %d)", rev0, rev1)
	}
	deleted, err := repo.DeleteChannelModelPrice(ctx, "chan-a", "gpt-5")
	if err != nil || !deleted {
		t.Fatalf("DeleteChannelModelPrice: deleted=%v err=%v", deleted, err)
	}
	rev2 := repo.AnalyticsMetaRevision()
	if rev2 <= rev1 {
		t.Fatalf("DeleteChannelModelPrice did not bump AnalyticsMetaRevision (%d -> %d)", rev1, rev2)
	}
}

// TestCounterexampleHalfHourDSTSpringForwardHourInstant reproduces
// USAGE-CALENDAR-HOUR-DST-COLLISION on Australia/Lord_Howe (02:00 -> 02:30).
func TestCounterexampleHalfHourDSTSpringForwardHourInstant(t *testing.T) {
	t.Parallel()
	loc, err := time.LoadLocation("Australia/Lord_Howe")
	if err != nil {
		t.Skipf("tzdata missing Australia/Lord_Howe: %v", err)
	}
	fromMS := time.Date(2026, 10, 4, 0, 0, 0, 0, loc).UnixMilli()
	toMS := time.Date(2026, 10, 4, 5, 0, 0, 0, loc).UnixMilli()
	grid, err := compileCalendar(UsageCalendar{Location: loc, Unit: UsageCalendarHour}, fromMS, toMS)
	if err != nil {
		t.Fatalf("compileCalendar: %v", err)
	}
	skippedWallMS := time.Date(2026, 10, 4, 2, 0, 0, 0, time.UTC).UnixMilli()
	gotInstant := grid.instant(skippedWallMS)
	gotLocal := time.UnixMilli(gotInstant).In(loc)
	if gotLocal.Hour() != 2 {
		t.Fatalf("USAGE-CALENDAR-HOUR-DST-COLLISION: skipped hour 02:00 resolved backwards to %s instead of staying in local hour 02", gotLocal.Format(time.RFC3339))
	}
}

// TestPBTRollupBatchSizeAndReplayIdempotence verifies A2: ingesting the same
// sequence of usage events in arbitrary chunk splits and folding repeatedly
// produces identical summary totals to single-batch ingest.
func TestPBTRollupBatchSizeAndReplayIdempotence(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(0xA202, 0xF01D))
	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).UnixMilli()

	events := make([]usage.Event, 48)
	var wantTokens int64
	for i := range events {
		in := 100 + rng.Int64N(2000)
		out := 20 + rng.Int64N(500)
		tot := in + out
		wantTokens += tot
		events[i] = usage.Event{
			EventKey:     fmt.Sprintf("pbt-rollup-%d", i),
			InstanceID:   "inst-pbt",
			RequestID:    fmt.Sprintf("req-pbt-%d", i),
			TimestampMS:  base + int64(i)*15*60_000,
			Provider:     []string{"codex", "claude"}[i%2],
			Model:        []string{"gpt-5", "claude-sonnet-4-5"}[i%2],
			InputTokens:  in,
			OutputTokens: out,
			TotalTokens:  tot,
		}
	}

	// DB 1: single batch, folded once.
	repo1 := openPBTRepo(t)
	ctx := context.Background()
	if _, err := repo1.InsertUsageEvents(ctx, events); err != nil {
		t.Fatal(err)
	}
	if _, err := repo1.AggregateUsageFacts(ctx, 100); err != nil {
		t.Fatal(err)
	}

	// DB 2: random variable chunk sizes + repeated folds at arbitrary batch limits.
	repo2 := openPBTRepo(t)
	for pos := 0; pos < len(events); {
		chunk := 1 + rng.IntN(7)
		end := min(len(events), pos+chunk)
		if _, err := repo2.InsertUsageEvents(ctx, events[pos:end]); err != nil {
			t.Fatal(err)
		}
		if _, err := repo2.AggregateUsageFacts(ctx, 5); err != nil {
			t.Fatal(err)
		}
		// Calling AggregateUsageFacts again when caught up must be a no-op.
		if _, err := repo2.AggregateUsageFacts(ctx, 100); err != nil {
			t.Fatal(err)
		}
		pos = end
	}
	if _, err := repo2.AggregateUsageFacts(ctx, 100); err != nil {
		t.Fatal(err)
	}

	a1, err := repo1.QueryUsageAnalytics(ctx, "inst-pbt", base, base+24*HourBucketMS, HourBucketMS)
	if err != nil {
		t.Fatal(err)
	}
	a2, err := repo2.QueryUsageAnalytics(ctx, "inst-pbt", base, base+24*HourBucketMS, HourBucketMS)
	if err != nil {
		t.Fatal(err)
	}
	if a1.Totals.Requests != int64(len(events)) || a1.Totals.TotalTokens != wantTokens {
		t.Fatalf("repo1 totals=%+v, want req=%d tok=%d", a1.Totals, len(events), wantTokens)
	}
	if a1.Totals.Requests != a2.Totals.Requests || a1.Totals.TotalTokens != a2.Totals.TotalTokens ||
		a1.Totals.InputTokens != a2.Totals.InputTokens || a1.Totals.OutputTokens != a2.Totals.OutputTokens {
		t.Fatalf("rollup conservation violated across batching/replay: repo1=%+v repo2=%+v", a1.Totals, a2.Totals)
	}
	// Bucket sum conservation: sum of bucket requests/tokens equals totals.
	var sumReq, sumTok int64
	for _, b := range a2.Buckets {
		sumReq += b.Requests
		sumTok += b.TotalTokens
	}
	if sumReq != a2.Totals.Requests || sumTok != a2.Totals.TotalTokens {
		t.Fatalf("bucket sum conservation violated: sum=(%d,%d) totals=(%d,%d)",
			sumReq, sumTok, a2.Totals.Requests, a2.Totals.TotalTokens)
	}
}

// TestPBTWriteGateExclusiveMaintenanceAndStatementClassifier verifies A5:
// exclusive maintenance never overlaps any concurrent writer, and statement
// classification fails closed (gates every non-read / multi-statement SQL).
func TestPBTWriteGateExclusiveMaintenanceAndStatementClassifier(t *testing.T) {
	t.Parallel()
	gate := &writeGate{}
	var activeWriters atomic.Int32
	var activeMaint atomic.Int32
	var maintGrants atomic.Int32
	var overlap atomic.Bool
	var wg sync.WaitGroup

	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				if err := gate.enterWrite(context.Background()); err != nil {
					t.Errorf("enterWrite: %v", err)
					return
				}
				activeWriters.Add(1)
				if activeMaint.Load() > 0 {
					overlap.Store(true)
				}
				activeWriters.Add(-1)
				gate.leaveWrite()
			}
		}()
	}
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				err := gate.enterMaintenance(context.Background())
				if errors.Is(err, errMaintenanceInProgress) {
					continue
				}
				if err != nil {
					t.Errorf("enterMaintenance unexpected error: %v", err)
					return
				}
				maintGrants.Add(1)
				if activeMaint.Add(1) != 1 || activeWriters.Load() != 0 {
					overlap.Store(true)
				}
				activeMaint.Add(-1)
				gate.leaveMaintenance()
			}
		}()
	}
	wg.Wait()
	if overlap.Load() {
		t.Fatal("WriteGate violated mutual exclusion between maintenance and writers")
	}
	if maintGrants.Load() == 0 {
		t.Fatal("WriteGate starved all maintenance callers")
	}

	// Classifier soundness: writes, pragmas, CTEs, and stacked statements MUST be gated.
	for _, sqlStmt := range []string{
		"INSERT INTO t VALUES (1)",
		"UPDATE t SET a = 1",
		"DELETE FROM t",
		"PRAGMA wal_checkpoint(TRUNCATE)",
		"WITH x AS (SELECT 1) SELECT * FROM x",
		"SELECT 1; DELETE FROM t",
		"/* comment */ UPDATE t SET a=1",
	} {
		if !classifyStatement(sqlStmt) {
			t.Errorf("classifyStatement(%q) = false, want true (must gate)", sqlStmt)
		}
	}
	for _, readStmt := range []string{"", "   ", "SELECT 1", "VALUES (1)", "EXPLAIN SELECT 1"} {
		if classifyStatement(readStmt) {
			t.Errorf("classifyStatement(%q) = true, want false (pure read)", readStmt)
		}
	}
}
