package repository

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appcrypto "github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/domain"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

func openRankingTestRepo(t *testing.T) (*Repository, *appcrypto.Cipher) {
	t.Helper()
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "ranking.db"))
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	cipher, err := appcrypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatalf("init cipher: %v", err)
	}
	repo := New(db)
	ct, nonce, err := cipher.Encrypt([]byte("cpa-key"))
	if err != nil {
		t.Fatalf("encrypt key: %v", err)
	}
	now := time.Now().UTC()
	if err := repo.UpsertInstance(ctx, domain.CPAInstance{
		ID:                      "default",
		Name:                    "Default",
		BaseURL:                 "http://127.0.0.1:8317",
		ManagementKeyCiphertext: ct,
		ManagementKeyNonce:      nonce,
		CreatedAt:               now,
		UpdatedAt:               now,
	}); err != nil {
		t.Fatalf("upsert default instance: %v", err)
	}
	return repo, cipher
}

func TestRankingConfigLifecycleAndEncryption(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, cipher := openRankingTestRepo(t)

	cfg, err := repo.GetRankingConfig(ctx)
	if err != nil {
		t.Fatalf("GetRankingConfig default: %v", err)
	}
	if cfg.ServiceURL != DefaultRankingServiceURL || cfg.ReportingEnabled || cfg.ParticipationState != RankingStateNotJoined || cfg.HasCredential || cfg.ConfigRevision != 0 {
		t.Fatalf("unexpected default config: %+v", cfg)
	}

	testToken := strings.Repeat("test-token-", 4)
	ct, nonce, err := EncryptRankingSecret(cipher, testToken)
	if err != nil {
		t.Fatalf("EncryptRankingSecret: %v", err)
	}
	cfg.CredentialCiphertext = ct
	cfg.CredentialNonce = nonce
	cfg.BoundServerID = "550e8400-e29b-41d4-a716-446655440000"
	cfg.ParticipationState = RankingStateActive
	cfg.ReportingEnabled = true
	cfg.ClientID = "42"
	cfg.DisplayName = "Alice"
	cfg.AvatarID = "12"

	rev1, err := repo.SaveRankingConfig(ctx, cfg, 0)
	if err != nil || rev1 != 1 {
		t.Fatalf("SaveRankingConfig initial = (%d, %v), want (1, nil)", rev1, err)
	}
	if _, err := repo.SaveRankingConfig(ctx, cfg, 0); !errors.Is(err, ErrRankingConfigConflict) {
		t.Fatalf("stale initial save err = %v, want ErrRankingConfigConflict", err)
	}

	loaded, err := repo.GetRankingConfig(ctx)
	if err != nil {
		t.Fatalf("GetRankingConfig after save: %v", err)
	}
	if !loaded.HasCredential || loaded.ClientID != "42" || loaded.DisplayName != "Alice" || loaded.AvatarID != "12" || !loaded.ReportingEnabled {
		t.Fatalf("unexpected loaded config: %+v", loaded)
	}
	decrypted, err := DecryptRankingSecret(cipher, loaded)
	if err != nil || decrypted != testToken {
		t.Fatalf("DecryptRankingSecret = (%q, %v), want (%q, nil)", decrypted, err, testToken)
	}

	// Add a day state and verify ResetRankingState clears both credential and day states atomically.
	now := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	if err := repo.UpsertRankingDayState(ctx, RankingDayState{
		UTCDay:            "2026-06-10",
		ServiceURL:        DefaultRankingServiceURL,
		ServerID:          cfg.BoundServerID,
		CommittedRevision: 3,
		LastStatus:        RankingDaySynced,
	}, now); err != nil {
		t.Fatalf("UpsertRankingDayState: %v", err)
	}

	resetCfg, err := repo.ResetRankingState(ctx, "https://ranking.custom.test")
	if err != nil {
		t.Fatalf("ResetRankingState: %v", err)
	}
	if resetCfg.ServiceURL != "https://ranking.custom.test" || resetCfg.HasCredential || resetCfg.ReportingEnabled || resetCfg.ParticipationState != RankingStateNotJoined {
		t.Fatalf("unexpected reset config: %+v", resetCfg)
	}
	if _, found, err := repo.GetRankingDayState(ctx, "2026-06-10"); err != nil || found {
		t.Fatalf("day state survived reset: found=%v err=%v", found, err)
	}
	stored, err := repo.GetRankingConfig(ctx)
	if err != nil || stored.HasCredential || len(stored.CredentialCiphertext) != 0 || len(stored.CredentialNonce) != 0 || stored.ClientID != "" {
		t.Fatalf("stored credential survived reset: %+v err=%v", stored, err)
	}
}

func TestRankingDayStatePersistenceAndPruning(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, _ := openRankingTestRepo(t)

	now := time.Date(2026, 6, 20, 8, 0, 0, 0, time.UTC)
	oldDay := "2026-06-01" // 19 days old -> beyond 14-day bound
	recentDay := "2026-06-19"
	today := "2026-06-20"
	pendingRev := int64(5)
	conflictRev := int64(7)

	if err := repo.UpsertRankingDayState(ctx, RankingDayState{
		UTCDay:            oldDay,
		CommittedRevision: 1,
		LastStatus:        RankingDaySynced,
	}, now.AddDate(0, 0, -19)); err != nil {
		t.Fatalf("insert old day: %v", err)
	}
	if err := repo.UpsertRankingDayState(ctx, RankingDayState{
		UTCDay:                 recentDay,
		PendingRevision:        &pendingRev,
		PendingDigest:          "abc123",
		PendingPayloadJSON:     `{"schema_version":1,"revision":"5","items":[]}`,
		RemoteConflictRevision: &conflictRev,
		CommittedRevision:      4,
		CommittedRequests:      10,
		CommittedTokens:        1000,
		LastStatus:             RankingDayConflict,
	}, now); err != nil {
		t.Fatalf("insert recent day: %v", err)
	}
	if err := repo.UpsertRankingDayState(ctx, RankingDayState{
		UTCDay:            today,
		CommittedRevision: 2,
		LastStatus:        RankingDaySynced,
	}, now); err != nil {
		t.Fatalf("insert today: %v", err)
	}

	if _, found, err := repo.GetRankingDayState(ctx, oldDay); err != nil || found {
		t.Fatalf("old day should be pruned: found=%v err=%v", found, err)
	}
	states, err := repo.ListRankingDayStates(ctx, []string{recentDay, today})
	if err != nil {
		t.Fatalf("ListRankingDayStates: %v", err)
	}
	if len(states) != 2 {
		t.Fatalf("got %d states, want 2", len(states))
	}
	gotRecent := states[recentDay]
	if gotRecent.PendingRevision == nil || *gotRecent.PendingRevision != 5 || gotRecent.RemoteConflictRevision == nil || *gotRecent.RemoteConflictRevision != 7 {
		t.Fatalf("unexpected recent day state: %+v", gotRecent)
	}
}

func TestReadRankingDailySnapshotAccountingAndFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, _ := openRankingTestRepo(t)

	day := "2026-06-15"
	dayStart := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)
	ttftZero := int64(0)
	ttft300 := int64(300)
	ttft500 := int64(500)
	ttft40 := int64(40)

	insertEvent := func(ev usage.Event) {
		t.Helper()
		if _, err := repo.InsertUsageEvents(ctx, []usage.Event{ev}); err != nil {
			t.Fatalf("InsertUsageEvents(%s): %v", ev.RequestID, err)
		}
	}

	// 1. Anthropic/Claude legacy independent cache: input=100 (uncached), cache_read=400, cache_write=50, output=80 -> prompt=550, comp=80, total=630.
	insertEvent(usage.Event{
		InstanceID:          "default",
		EventKey:            "req-claude-1",
		APIGroupKey:         "key-1",
		Provider:            "claude",
		ExecutorType:        "ClaudeExecutor",
		Model:               "claude-sonnet-4-5",
		RequestID:           "req-claude-1",
		TimestampMS:         dayStart.Add(2 * time.Hour).UnixMilli(),
		Generate:            true,
		Failed:              false,
		LatencyMS:           1200,
		TTFTMS:              &ttft300,
		InputTokens:         100,
		OutputTokens:        80,
		CacheReadTokens:     400,
		CacheCreationTokens: 50,
		TotalTokens:         630,
	})
	// 2. Claude failed request that measured a fast TTFT and latency -> counts as a request but contributes no timing sample.
	insertEvent(usage.Event{
		InstanceID:   "default",
		EventKey:     "req-claude-2",
		APIGroupKey:  "key-1",
		Provider:     "claude",
		ExecutorType: "ClaudeExecutor",
		Model:        "claude-sonnet-4-5",
		RequestID:    "req-claude-2",
		TimestampMS:  dayStart.Add(3 * time.Hour).UnixMilli(),
		Generate:     true,
		Failed:       true,
		LatencyMS:    80,
		TTFTMS:       &ttft40,
	})
	// 3. Gemini separate reasoning: input=200, cache_read=50, output=100, reasoning=40, total=340 -> prompt=200, comp=140, total=340; 0ms TTFT must be excluded because upstream rejects TTFT means < 1ms.
	insertEvent(usage.Event{
		InstanceID:      "default",
		EventKey:        "req-gemini-1",
		APIGroupKey:     "key-1",
		Provider:        "gemini",
		ExecutorType:    "GeminiExecutor",
		Model:           "gemini-2.5-pro",
		RequestID:       "req-gemini-1",
		TimestampMS:     dayStart.Add(4 * time.Hour).UnixMilli(),
		Generate:        true,
		Failed:          false,
		LatencyMS:       900,
		TTFTMS:          &ttftZero,
		InputTokens:     200,
		OutputTokens:    100,
		ReasoningTokens: 40,
		CachedTokens:    50,
		TotalTokens:     340,
	})
	// 3b. Gemini outlier with > 1 hour TTFT and latency -> tokens/requests count, over-limit timing samples are excluded.
	ttftOutlier := int64(3_600_001)
	insertEvent(usage.Event{
		InstanceID:   "default",
		EventKey:     "req-gemini-outlier",
		APIGroupKey:  "key-1",
		Provider:     "gemini",
		ExecutorType: "GeminiExecutor",
		Model:        "gemini-2.5-pro",
		RequestID:    "req-gemini-outlier",
		TimestampMS:  dayStart.Add(4*time.Hour + time.Minute).UnixMilli(),
		Generate:     true,
		Failed:       false,
		LatencyMS:    3_600_001,
		TTFTMS:       &ttftOutlier,
		InputTokens:  10,
		TotalTokens:  10,
	})
	// 4. OpenAI canonical v2 complete accounting with unclassified tokens (10) -> total=260, input=150, output=100, cache_read=60, reasoning=25.
	insertEvent(usage.Event{
		InstanceID:      "default",
		EventKey:        "req-openai-1",
		APIGroupKey:     "key-1",
		Provider:        "openai",
		ExecutorType:    "OpenAIExecutor",
		Model:           "gpt-5",
		RequestID:       "req-openai-1",
		TimestampMS:     dayStart.Add(5 * time.Hour).UnixMilli(),
		Generate:        true,
		Failed:          false,
		LatencyMS:       1500,
		TTFTMS:          &ttft500,
		InputTokens:     150,
		OutputTokens:    100,
		CacheReadTokens: 60,
		ReasoningTokens: 25,
		TotalTokens:     260,
		Accounting: &usage.TokenAccounting{
			Version: 2,
			Status:  "complete",
			Breakdown: &usage.TokenBreakdown{
				SchemaVersion: 2,
				Quality:       "complete",
				TotalTokens:   260,
				Input: usage.TokenInputBreakdown{
					TotalTokens:      150,
					UncachedTokens:   90,
					CacheReadTokens:  60,
					CacheWriteTokens: 0,
				},
				Output: usage.TokenOutputBreakdown{
					TotalTokens:        100,
					NonReasoningTokens: 75,
					ReasoningTokens:    25,
				},
				UnclassifiedTokens: 0,
			},
		},
	})
	// 5. WebSocket warmup (generate=false, 0 tokens) -> MUST be excluded from usage_events ranking read.
	insertEvent(usage.Event{
		InstanceID:   "default",
		EventKey:     "req-warmup-1",
		APIGroupKey:  "key-1",
		Provider:     "codex",
		ExecutorType: "CodexWebsocketsExecutor",
		Model:        "gpt-5",
		RequestID:    "req-warmup-1",
		TimestampMS:  dayStart.Add(6 * time.Hour).UnixMilli(),
		Generate:     false,
		Failed:       false,
		LatencyMS:    20,
	})
	// 7. Non-generation event carrying only cache reads -> its tokens still count, as everywhere else.
	insertEvent(usage.Event{
		InstanceID:      "default",
		EventKey:        "req-cache-only",
		APIGroupKey:     "key-1",
		Provider:        "claude",
		ExecutorType:    "ClaudeExecutor",
		Model:           "claude-haiku-4-5",
		RequestID:       "req-cache-only",
		TimestampMS:     dayStart.Add(6*time.Hour + time.Minute).UnixMilli(),
		Generate:        false,
		LatencyMS:       40,
		CacheReadTokens: 400,
	})
	// 8. Non-generation event carrying only reasoning tokens -> counted like the cache-only one.
	insertEvent(usage.Event{
		InstanceID:      "default",
		EventKey:        "req-reasoning-only",
		APIGroupKey:     "key-1",
		Provider:        "openai",
		Model:           "o3",
		RequestID:       "req-reasoning-only",
		TimestampMS:     dayStart.Add(6*time.Hour + 2*time.Minute).UnixMilli(),
		Generate:        false,
		LatencyMS:       40,
		ReasoningTokens: 30,
	})
	// 6. Next UTC day event (00:00:00.000 next day) -> MUST NOT bleed into 2026-06-15.
	insertEvent(usage.Event{
		InstanceID:  "default",
		EventKey:    "req-next-day",
		APIGroupKey: "key-1",
		Provider:    "openai",
		Model:       "gpt-5",
		RequestID:   "req-next-day",
		TimestampMS: dayStart.Add(24 * time.Hour).UnixMilli(),
		Generate:    true,
		InputTokens: 999,
		TotalTokens: 999,
	})

	// Add one pending inbox row and one overlapping ingest gap.
	if _, err := repo.AppendUsageInbox(ctx, "default", "http_pull", []string{`{"request_id":"pending-1"}`}, dayStart.Add(7*time.Hour)); err != nil {
		t.Fatalf("AppendUsageInbox: %v", err)
	}
	if _, err := repo.RecordIngestGap(ctx, IngestGap{
		InstanceID:     "default",
		SourceMode:     "http_pull",
		StartedAtMS:    dayStart.Add(time.Hour).UnixMilli(),
		EndedAtMS:      dayStart.Add(2 * time.Hour).UnixMilli(),
		EstimatedCount: 2,
		ReasonCode:     "append_failure",
	}); err != nil {
		t.Fatalf("RecordIngestGap: %v", err)
	}

	snap, err := repo.ReadRankingDailySnapshot(ctx, "default", day)
	if err != nil {
		t.Fatalf("ReadRankingDailySnapshot: %v", err)
	}
	if snap.Source != "usage_events" || !snap.IsDetailRetained || snap.PendingInboxCount != 1 || !snap.HasIngestGap {
		t.Fatalf("unexpected snapshot metadata: %+v", snap)
	}
	byModel := map[string]RankingModelAggregate{}
	for _, m := range snap.Models {
		byModel[m.Model] = m
	}

	claude := byModel["claude-sonnet-4-5"]
	if claude.RequestCount != 2 || claude.SuccessCount != 1 || claude.InputTokens != 550 || claude.OutputTokens != 80 || claude.CacheReadTokens != 400 || claude.CacheWriteTokens != 50 || claude.TotalTokens != 630 || claude.TTFTSamples != 1 || claude.TTFTSumMS != 300 || claude.LatencySamples != 1 || claude.LatencySumMS != 1200 {
		t.Fatalf("unexpected claude aggregate: %+v", claude)
	}
	gemini := byModel["gemini-2.5-pro"]
	if gemini.RequestCount != 2 || gemini.SuccessCount != 2 || gemini.InputTokens != 210 || gemini.OutputTokens != 140 || gemini.ReasoningTokens != 40 || gemini.CacheReadTokens != 50 || gemini.TotalTokens != 350 || gemini.TTFTSamples != 0 || gemini.TTFTSumMS != 0 || gemini.LatencySamples != 1 || gemini.LatencySumMS != 900 {
		t.Fatalf("unexpected gemini aggregate: %+v", gemini)
	}
	gpt5 := byModel["gpt-5"]
	if gpt5.RequestCount != 1 || gpt5.SuccessCount != 1 || gpt5.InputTokens != 150 || gpt5.OutputTokens != 100 || gpt5.CacheReadTokens != 60 || gpt5.ReasoningTokens != 25 || gpt5.TotalTokens != 260 || gpt5.TTFTSamples != 1 || gpt5.TTFTSumMS != 500 || gpt5.LatencySamples != 1 || gpt5.LatencySumMS != 1500 {
		t.Fatalf("unexpected gpt-5 aggregate (warmup or next-day bled in?): %+v", gpt5)
	}

	haiku := byModel["claude-haiku-4-5"]
	if haiku.RequestCount != 1 || haiku.CacheReadTokens != 400 || haiku.TotalTokens != 400 || haiku.LatencySamples != 0 || haiku.LatencySumMS != 0 {
		t.Fatalf("unexpected cache-only aggregate: %+v", haiku)
	}
	if o3 := byModel["o3"]; o3.RequestCount != 1 || o3.ReasoningTokens != 30 {
		t.Fatalf("unexpected reasoning-only aggregate: %+v", o3)
	}

	// Advance lifecycle horizon past dayStart and verify pruned detail days
	// refuse to fall back to warmup-conflated usage_facts.
	if _, err := repo.AggregateUsageFacts(ctx, 1000); err != nil {
		t.Fatalf("AggregateUsageFacts: %v", err)
	}
	if _, err := repo.SQL().ExecContext(ctx, `
		INSERT INTO data_lifecycle_state (policy, horizon_ms, deleted_rows, last_run_at_ms)
		VALUES (?, ?, 0, ?)
		ON CONFLICT(policy) DO UPDATE SET horizon_ms = excluded.horizon_ms`,
		LifecycleUsageDetail, dayStart.Add(24*time.Hour).UnixMilli(), dayStart.Add(48*time.Hour).UnixMilli(),
	); err != nil {
		t.Fatalf("advance horizon: %v", err)
	}
	prunedSnap, err := repo.ReadRankingDailySnapshot(ctx, "default", day)
	if err != nil {
		t.Fatalf("ReadRankingDailySnapshot pruned: %v", err)
	}
	if prunedSnap.Source != "usage_detail_pruned" || prunedSnap.IsDetailRetained || len(prunedSnap.Models) != 0 {
		t.Fatalf("expected pruned empty snapshot without warmup-conflated fallback, got %+v", prunedSnap)
	}
	if _, err := repo.ReadRankingDailySnapshot(ctx, "default", "invalid-day"); err == nil {
		t.Fatal("expected error for invalid UTC day")
	}
}

func TestReadonlyQueryHidesRankingConfigSecretTable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, _ := openRankingTestRepo(t)
	if _, err := repo.ReadOnlyQuery(ctx, fmt.Sprintf("SELECT * FROM %s", "usage_ranking_config"), 10); err == nil {
		t.Fatal("expected usage_ranking_config to be blocked from read-only agent SQL")
	}
}
