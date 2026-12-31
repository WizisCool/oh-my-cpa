package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
	"github.com/oh-my-cpa/oh-my-cpa/internal/warmup"
)

func TestModelCooldownCaptureAndCorrelation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, _ := testRepository(t)
	_, err := repo.SQL().ExecContext(ctx, `INSERT INTO cpa_instances (id, name, base_url, usage_addr, management_key_ciphertext, management_key_nonce, status, created_at, updated_at) VALUES ('default', 'Default', 'http://127.0.0.1:8317', '127.0.0.1:8317', x'00', x'00', 'unknown', 0, 0)`)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	payload := func(model string, retry time.Time, level int) string {
		return fmt.Sprintf(`{"timestamp":%q,"auth_index":"auth-model","model":%q,"status_code":429,"auth_status":{"quota":{"exceeded":true,"reason":"quota","next_recover_at":%q,"backoff_level":%d},"model":{"name":%q,"next_retry_after":%q,"quota":{"exceeded":true,"reason":"quota","next_recover_at":%q,"backoff_level":%d}}}}`, now.Format(time.RFC3339), model, retry.Format(time.RFC3339), level, model, retry.Format(time.RFC3339), retry.Format(time.RFC3339), level)
	}
	for _, raw := range []string{payload("model-a", now.Add(time.Hour), 6), payload("model-b", now.Add(2*time.Hour), 2)} {
		if err := repo.CaptureErrorEvent(ctx, "default", raw, now); err != nil {
			t.Fatal(err)
		}
	}
	_, err = repo.SQL().ExecContext(ctx, `INSERT INTO error_events (instance_id,event_key,auth_index,quota_exceeded,next_retry_after_ms,timestamp_ms,created_at_ms) VALUES ('default','expired-retry','auth-retry',1,?,?,?)`, now.Add(-time.Second).UnixMilli(), now.Add(-time.Minute).UnixMilli(), now.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	retry, err := repo.BatchCorrelatedCooldowns(ctx, []string{"auth-retry"}, now.UnixMilli())
	if err != nil || retry["auth-retry"].IsActive {
		t.Fatalf("expired retry received a grace period: %+v, %v", retry, err)
	}
	credential, err := repo.BatchCorrelatedCooldowns(ctx, []string{"auth-model"}, now.UnixMilli())
	if err != nil || credential["auth-model"].IsActive {
		t.Fatalf("model cooldown must not block credential: %+v %v", credential, err)
	}
	models, err := repo.BatchModelCooldowns(ctx, []string{"auth-model"}, now.UnixMilli(), nil)
	if err != nil || len(models["auth-model"]) != 2 {
		t.Fatalf("model cooldowns = %+v, %v", models, err)
	}
	byModel := map[string]ActiveCooldownRecord{}
	for _, record := range models["auth-model"] {
		byModel[record.Model] = record
	}
	if got := byModel["model-a"]; !got.IsActive || got.BackoffLevel != 6 || got.RecoverAtMS == nil || *got.RecoverAtMS != now.Add(time.Hour).UnixMilli() || got.RetryAtMS == nil || *got.RetryAtMS != now.Add(time.Hour).UnixMilli() {
		t.Fatalf("model-a = %+v", got)
	}
	models, err = repo.BatchModelCooldowns(ctx, []string{"auth-model"}, now.Add(90*time.Minute).UnixMilli(), nil)
	if err != nil || len(models["auth-model"]) != 1 || models["auth-model"][0].Model != "model-b" {
		t.Fatalf("independent expiry = %+v, %v", models, err)
	}
	// An event can carry both scopes; neither one may overwrite the other.
	both := fmt.Sprintf(`{"timestamp":%q,"auth_index":"auth-both","model":"request-model","auth_status":{"quota":{"exceeded":true,"reason":"global","next_recover_at":%q,"backoff_level":3},"model":{"name":"actual-model","quota":{"exceeded":true,"reason":"model","next_recover_at":%q,"backoff_level":6}}}}`, now.Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339), now.Add(2*time.Hour).Format(time.RFC3339))
	if err := repo.CaptureErrorEvent(ctx, "default", both, now); err != nil {
		t.Fatal(err)
	}
	global, err := repo.BatchCorrelatedCooldowns(ctx, []string{"auth-both"}, now.UnixMilli())
	if err != nil || !global["auth-both"].IsActive || global["auth-both"].BackoffLevel != 3 || *global["auth-both"].RecoverAtMS != now.Add(time.Hour).UnixMilli() {
		t.Fatalf("global cooldown = %+v, %v", global, err)
	}
	modelScope, err := repo.BatchModelCooldowns(ctx, []string{"auth-both"}, now.UnixMilli(), nil)
	if err != nil || len(modelScope["auth-both"]) != 1 || modelScope["auth-both"][0].Model != "actual-model" || modelScope["auth-both"][0].BackoffLevel != 6 {
		t.Fatalf("model scope = %+v, %v", modelScope, err)
	}
	// CPA also mirrors a credential quota onto the reporting model; that mirror
	// must not be presented as an independently model-scoped limit.
	inherited := fmt.Sprintf(`{"timestamp":%q,"auth_index":"auth-global","auth_status":{"quota":{"exceeded":true,"reason":"credential_quota","next_recover_at":%q,"backoff_level":4},"model":{"name":"model-a","next_retry_after":%q,"quota":{"exceeded":true,"reason":"quota","next_recover_at":%q,"backoff_level":4}}}}`, now.Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339))
	if err := repo.CaptureErrorEvent(ctx, "default", inherited, now); err != nil {
		t.Fatal(err)
	}
	global, err = repo.BatchCorrelatedCooldowns(ctx, []string{"auth-global"}, now.UnixMilli())
	if err != nil || !global["auth-global"].IsActive || global["auth-global"].BackoffLevel != 4 {
		t.Fatalf("credential quota = %+v, %v", global, err)
	}
	modelScope, err = repo.BatchModelCooldowns(ctx, []string{"auth-global"}, now.UnixMilli(), nil)
	if err != nil || len(modelScope["auth-global"]) != 0 {
		t.Fatalf("inherited model should not appear independent: %+v, %v", modelScope, err)
	}
	if active, err := repo.HasActiveModelCooldownEvidence(ctx, "auth-global", now.UnixMilli()); err != nil || !active {
		t.Fatalf("reset safety evidence = %v, %v", active, err)
	}
	if err := repo.ClearCooldownEvidence(ctx, "auth-model"); err != nil {
		t.Fatal(err)
	}
	models, err = repo.BatchModelCooldowns(ctx, []string{"auth-model"}, now.UnixMilli(), nil)
	if err != nil || len(models["auth-model"]) != 0 {
		t.Fatalf("clear model evidence = %+v, %v", models, err)
	}
}

func TestClearCredentialCooldownEvidencePreservesModelAndForceCooldowns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, _ := testRepository(t)
	if _, err := repo.SQL().ExecContext(ctx, `INSERT INTO cpa_instances (id, name, base_url, usage_addr, management_key_ciphertext, management_key_nonce, status, created_at, updated_at) VALUES ('default', 'Default', 'http://127.0.0.1:8317', '127.0.0.1:8317', x'00', x'00', 'unknown', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 27, 15, 0, 0, 0, time.UTC)
	recoverAt := now.Add(time.Hour)
	modelRecoverAt := now.Add(2 * time.Hour)

	// 1. Credential quota with inherited model mirror + independent per-model cooldown on separate row.
	inherited := fmt.Sprintf(`{"timestamp":%q,"auth_index":"auth-verify","auth_status":{"quota":{"exceeded":true,"reason":"credential_quota","next_recover_at":%q,"backoff_level":4},"model":{"name":"claude-sonnet-4-6","next_retry_after":%q,"quota":{"exceeded":true,"reason":"quota","next_recover_at":%q,"backoff_level":4}}}}`,
		now.Format(time.RFC3339), recoverAt.Format(time.RFC3339), recoverAt.Format(time.RFC3339), recoverAt.Format(time.RFC3339))
	independentModel := fmt.Sprintf(`{"timestamp":%q,"auth_index":"auth-verify","model":"claude-opus-4-6","status_code":429,"auth_status":{"quota":{"exceeded":true,"reason":"quota","next_recover_at":%q,"backoff_level":3},"model":{"name":"claude-opus-4-6","next_retry_after":%q,"quota":{"exceeded":true,"reason":"quota","next_recover_at":%q,"backoff_level":3}}}}`,
		now.Add(time.Second).Format(time.RFC3339), modelRecoverAt.Format(time.RFC3339), modelRecoverAt.Format(time.RFC3339), modelRecoverAt.Format(time.RFC3339))
	// 2. Combined row carrying both credential quota and an independent (non-inherited) model cooldown.
	combined := fmt.Sprintf(`{"timestamp":%q,"auth_index":"auth-combined","model":"claude-haiku-4-5","auth_status":{"quota":{"exceeded":true,"reason":"credential_quota","next_recover_at":%q,"backoff_level":2},"model":{"name":"claude-haiku-4-5","quota":{"exceeded":true,"reason":"quota","next_recover_at":%q,"backoff_level":5}}}}`,
		now.Format(time.RFC3339), recoverAt.Format(time.RFC3339), modelRecoverAt.Format(time.RFC3339))
	// 3. Force cooldown row that verify must leave untouched.
	forced := fmt.Sprintf(`{"timestamp":%q,"auth_index":"auth-force","code":"force_cooldown","status_code":502,"auth_status":{"quota":{"exceeded":true,"reason":"force_cooldown","next_recover_at":%q,"backoff_level":1}}}`,
		now.Format(time.RFC3339), recoverAt.Format(time.RFC3339))

	for _, raw := range []string{inherited, independentModel, combined, forced} {
		if err := repo.CaptureErrorEvent(ctx, "default", raw, now); err != nil {
			t.Fatal(err)
		}
	}

	for _, authIndex := range []string{"auth-verify", "auth-combined", "auth-force"} {
		if err := repo.ClearCredentialCooldownEvidence(ctx, authIndex); err != nil {
			t.Fatalf("ClearCredentialCooldownEvidence(%s): %v", authIndex, err)
		}
	}

	cooldowns, err := repo.BatchCorrelatedCooldowns(ctx, []string{"auth-verify", "auth-combined", "auth-force"}, now.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if cooldowns["auth-verify"].IsActive {
		t.Fatalf("auth-verify credential cooldown survived: %+v", cooldowns["auth-verify"])
	}
	if cooldowns["auth-combined"].IsActive {
		t.Fatalf("auth-combined credential cooldown survived: %+v", cooldowns["auth-combined"])
	}
	if !cooldowns["auth-force"].IsActive {
		t.Fatalf("auth-force force_cooldown was cleared by verify: %+v", cooldowns["auth-force"])
	}

	// Inherited model mirror on auth-verify was cleared, while independent per-model cooldowns survive.
	models, err := repo.BatchModelCooldowns(ctx, []string{"auth-verify", "auth-combined"}, now.UnixMilli(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(models["auth-verify"]) != 1 || models["auth-verify"][0].Model != "claude-opus-4-6" {
		t.Fatalf("auth-verify independent model cooldowns = %+v, want only claude-opus-4-6", models["auth-verify"])
	}
	if len(models["auth-combined"]) != 1 || models["auth-combined"][0].Model != "claude-haiku-4-5" {
		t.Fatalf("auth-combined independent model cooldowns = %+v, want claude-haiku-4-5", models["auth-combined"])
	}

	// Confirm the inherited mirror row itself no longer counts as active model evidence.
	var inheritedRemaining int
	if err := repo.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM error_events WHERE auth_index = 'auth-verify' AND model_quota_inherited = 1 AND model_quota_exceeded = 1`).Scan(&inheritedRemaining); err != nil {
		t.Fatal(err)
	}
	if inheritedRemaining != 0 {
		t.Fatalf("inherited model mirror rows remaining = %d, want 0", inheritedRemaining)
	}

	// Routing cooldowns also drop cleared credential_quota rows while keeping force_cooldown.
	routingCooldowns, err := repo.activeRoutingCooldowns(ctx, "default", now.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if len(routingCooldowns) != 1 || routingCooldowns[0].AuthIndex != "auth-force" {
		t.Fatalf("routingCooldowns = %+v, want only auth-force", routingCooldowns)
	}

	// HasActiveForceCooldownEvidence reports true for active force_cooldown (even when mixed with quota rows).
	if activeForce, err := repo.HasActiveForceCooldownEvidence(ctx, "auth-force", now.UnixMilli()); err != nil || !activeForce {
		t.Fatalf("HasActiveForceCooldownEvidence(active) = %v, %v, want true", activeForce, err)
	}
	if activeForce, err := repo.HasActiveForceCooldownEvidence(ctx, "auth-force", recoverAt.Add(time.Second).UnixMilli()); err != nil || activeForce {
		t.Fatalf("HasActiveForceCooldownEvidence(expired) = %v, %v, want false", activeForce, err)
	}

	// Expired credential cooldown + still-active model cooldown: BatchExpiredCooldowns vetoes
	// it (protecting credential-wide CPA reset), while BatchExpiredCredentialCooldowns still
	// surfaces it for local CPA reconciliation.
	pastRecover := now.Add(-time.Minute)
	expiredCred := fmt.Sprintf(`{"timestamp":%q,"auth_index":"auth-exp-model","auth_status":{"quota":{"exceeded":true,"reason":"credential_quota","next_recover_at":%q,"backoff_level":2}}}`,
		now.Add(-2*time.Minute).Format(time.RFC3339), pastRecover.Format(time.RFC3339))
	activeModel := fmt.Sprintf(`{"timestamp":%q,"auth_index":"auth-exp-model","model":"gpt-5-pro","status_code":429,"auth_status":{"quota":{"exceeded":true,"reason":"quota","next_recover_at":%q,"backoff_level":2},"model":{"name":"gpt-5-pro","next_retry_after":%q,"quota":{"exceeded":true,"reason":"quota","next_recover_at":%q,"backoff_level":2}}}}`,
		now.Format(time.RFC3339), modelRecoverAt.Format(time.RFC3339), modelRecoverAt.Format(time.RFC3339), modelRecoverAt.Format(time.RFC3339))
	for _, raw := range []string{expiredCred, activeModel} {
		if err := repo.CaptureErrorEvent(ctx, "default", raw, now); err != nil {
			t.Fatal(err)
		}
	}
	resetCands, err := repo.BatchExpiredCooldowns(ctx, []string{"auth-exp-model"}, now.UnixMilli())
	if err != nil || len(resetCands) != 0 {
		t.Fatalf("BatchExpiredCooldowns must veto active model cooldown: %+v, %v", resetCands, err)
	}
	reconcileCands, err := repo.BatchExpiredCredentialCooldowns(ctx, []string{"auth-exp-model"}, now.UnixMilli())
	if err != nil || len(reconcileCands) != 1 {
		t.Fatalf("BatchExpiredCredentialCooldowns must include expired credential despite active model: %+v, %v", reconcileCands, err)
	}

	// Authoritative CPA reconciliation clears force_cooldown too once CPA reports no credential cooldown.
	if err := repo.ClearAuthoritativeCredentialCooldownEvidence(ctx, "auth-force"); err != nil {
		t.Fatal(err)
	}
	cooldownsAfter, err := repo.BatchCorrelatedCooldowns(ctx, []string{"auth-force"}, now.UnixMilli())
	if err != nil || cooldownsAfter["auth-force"].IsActive {
		t.Fatalf("auth-force after authoritative clear = %+v, %v", cooldownsAfter, err)
	}
}

// One upstream model can be stored under several spellings: CPA compared model cooldown keys
// case-insensitively only after the events were written, and an alias recorded before the
// mapping existed kept the name the operator typed. Each one must read as one resting model.
func TestModelCooldownSpellingsCollapse(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, _ := testRepository(t)
	if _, err := repo.SQL().ExecContext(ctx, `INSERT INTO cpa_instances (id, name, base_url, usage_addr, management_key_ciphertext, management_key_nonce, status, created_at, updated_at) VALUES ('default', 'Default', 'http://127.0.0.1:8317', '127.0.0.1:8317', x'00', x'00', 'unknown', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 9, 4, 52, 0, 0, time.UTC)
	insert := func(eventKey, authIndex, model string, recordedAt, recoveringAt time.Time) {
		t.Helper()
		if _, err := repo.SQL().ExecContext(ctx, `INSERT INTO error_events (instance_id,event_key,auth_index,cooldown_model,model_quota_exceeded,model_next_retry_after_ms,model_next_recover_at_ms,model_backoff_level,timestamp_ms,created_at_ms) VALUES ('default',?,?,?,1,?,?,6,?,?)`,
			eventKey, authIndex, model, recoveringAt.UnixMilli(), recoveringAt.UnixMilli(), recordedAt.UnixMilli(), now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	one := func(authIndex string, resolve ModelCooldownKeyResolver) []ActiveCooldownRecord {
		t.Helper()
		records, err := repo.BatchModelCooldowns(ctx, []string{authIndex}, now.UnixMilli(), resolve)
		if err != nil {
			t.Fatal(err)
		}
		return records[authIndex]
	}

	// A mixed-case spelling is the same model, and the newer row may recover sooner than the
	// older one: the countdown must not end early.
	insert("case-old", "auth-case", "DeepSeek-V4.1-flash-sg", now.Add(-10*time.Minute), now.Add(2*time.Hour))
	insert("case-new", "auth-case", "deepseek-v4.1-flash-sg", now, now.Add(10*time.Minute))
	collapsed := one("auth-case", nil)
	if len(collapsed) != 1 {
		t.Fatalf("mixed-case spellings = %+v", collapsed)
	}
	if collapsed[0].Model != "deepseek-v4.1-flash-sg" || !collapsed[0].IsActive || collapsed[0].RecoverAtMS == nil || *collapsed[0].RecoverAtMS != now.Add(2*time.Hour).UnixMilli() || collapsed[0].BackoffLevel != 6 {
		t.Fatalf("merged cooldown = %+v", collapsed[0])
	}

	// The newest spelling may already have recovered while the older one is still resting.
	insert("expired-new", "auth-expired", "model-x", now.Add(-time.Minute), now.Add(-time.Minute))
	insert("resting-old", "auth-expired", "MODEL-X", now.Add(-20*time.Minute), now.Add(time.Hour))
	resting := one("auth-expired", nil)
	if len(resting) != 1 || resting[0].Model != "model-x" || !resting[0].IsActive || resting[0].RecoverAtMS == nil || *resting[0].RecoverAtMS != now.Add(time.Hour).UnixMilli() {
		t.Fatalf("recovered newest spelling = %+v", resting)
	}

	// An alias recorded before CPA resolved it is the upstream model it reaches; without the
	// alias table the two spellings stay apart rather than merging on a guess.
	insert("alias-old", "auth-alias", "DeepSeek V4.1 flash", now.Add(-30*time.Minute), now.Add(time.Hour))
	insert("alias-new", "auth-alias", "deepseek-v4.1-flash-sg", now.Add(-20*time.Minute), now.Add(2*time.Hour))
	if unfolded := one("auth-alias", nil); len(unfolded) != 2 {
		t.Fatalf("alias without rules = %+v", unfolded)
	}
	resolved := one("auth-alias", func(_ string, model string) string {
		if model == "DeepSeek V4.1 flash" {
			return "deepseek-v4.1-flash-sg"
		}
		return model
	})
	if len(resolved) != 1 || resolved[0].Model != "deepseek-v4.1-flash-sg" || resolved[0].RecoverAtMS == nil || *resolved[0].RecoverAtMS != now.Add(2*time.Hour).UnixMilli() {
		t.Fatalf("alias resolved = %+v", resolved)
	}
}

func TestRepositoryQuotaSnapshots(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, _ := testRepository(t)

	nowMS := time.Now().UnixMilli()

	// 1. Save two snapshots for auth-1
	err := repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{
		AuthIndex:    "auth-1",
		Provider:     "codex",
		Status:       "healthy",
		PlanType:     "pro",
		PlanTier:     "elite",
		WindowsJSON:  `[{"id":"five_hour","used_percent":20}]`,
		ObservedAtMS: nowMS - 5000,
	})
	if err != nil {
		t.Fatalf("SaveQuotaSnapshot 1 failed: %v", err)
	}

	err = repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{
		AuthIndex:    "auth-1",
		Provider:     "codex",
		Status:       "warning",
		PlanType:     "pro",
		PlanTier:     "elite",
		WindowsJSON:  `[{"id":"five_hour","used_percent":85}]`,
		ObservedAtMS: nowMS,
	})
	if err != nil {
		t.Fatalf("SaveQuotaSnapshot 2 failed: %v", err)
	}

	// 2. Save snapshot for auth-2
	err = repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{
		AuthIndex:    "auth-2",
		Provider:     "claude",
		Status:       "healthy",
		PlanType:     "max",
		PlanTier:     "elite",
		WindowsJSON:  `[{"id":"five_hour","used_percent":10}]`,
		ObservedAtMS: nowMS,
	})
	if err != nil {
		t.Fatalf("SaveQuotaSnapshot auth-2 failed: %v", err)
	}

	// 3. Batch fetch latest
	latest, err := repo.GetLatestQuotaSnapshots(ctx, []string{"auth-1", "auth-2", "auth-nonexistent"})
	if err != nil {
		t.Fatalf("GetLatestQuotaSnapshots failed: %v", err)
	}

	if len(latest) != 2 {
		t.Fatalf("len(latest) = %d, want 2", len(latest))
	}

	snap1 := latest["auth-1"]
	if snap1.Status != "warning" || snap1.ObservedAtMS != nowMS {
		t.Errorf("snap1 = %+v, want status: warning at nowMS", snap1)
	}

	snap2 := latest["auth-2"]
	if snap2.Provider != "claude" || snap2.Status != "healthy" {
		t.Errorf("snap2 = %+v, want claude/healthy", snap2)
	}

	// 4. History
	hist, err := repo.GetQuotaSnapshotHistory(ctx, "auth-1", 10)
	if err != nil {
		t.Fatalf("GetQuotaSnapshotHistory failed: %v", err)
	}
	if len(hist) != 2 {
		t.Fatalf("len(hist) = %d, want 2", len(hist))
	}
	if hist[0].ObservedAtMS != nowMS || hist[1].ObservedAtMS != nowMS-5000 {
		t.Errorf("history order wrong: %+v", hist)
	}

	t.Run("retention trims readings but calibration outlives them", func(t *testing.T) {
		for index := range 70 {
			resetAtMS := nowMS + 3600000
			observedAtMS := nowMS + int64(index)
			if err := repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{
				ID: fmt.Sprintf("anchor-%d", index), AuthIndex: "auth-anchors", Provider: "codex", Status: "healthy",
				WindowsJSON:  fmt.Sprintf(`[{"id":"five_hour","scope":"standard","used_percent":%d,"reset_at_ms":%d,"period_hours":5,"reset_accuracy":"exact"}]`, index+1, resetAtMS),
				ObservedAtMS: observedAtMS,
			}); err != nil {
				t.Fatal(err)
			}
		}
		records, err := repo.GetQuotaSnapshotHistory(ctx, "auth-anchors", 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(records) != 50 {
			t.Fatalf("retained %d readings, want the recent 50", len(records))
		}
		cycles, err := repo.LoadCapacityCycles(ctx, "auth-anchors")
		points := cycles["codex|five_hour|standard|"]
		if err != nil || len(points) != 1 || len(points[0].Points) != 70 || points[0].Points[0].UsedPercent != 1 {
			t.Fatalf("calibration lost the climb: %+v err %v", cycles, err)
		}
	})
}

func TestQuotaSnapshotsUseInsertionOrderForTimestampTies(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, _ := testRepository(t)
	observedAt := time.Now().UnixMilli()

	for _, status := range []string{"first", "second", "third"} {
		if err := repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{
			AuthIndex:    "auth-tie",
			Provider:     "codex",
			Status:       status,
			WindowsJSON:  "[]",
			ObservedAtMS: observedAt,
			// Pinned as well as the observation time: the writer would otherwise take
			// created_at_ms from the clock, and a millisecond boundary between the
			// three inserts would let created_at_ms decide the order on its own - the
			// test would then pass even with the rowid tie-breaker removed.
			CreatedAtMS: observedAt,
		}); err != nil {
			t.Fatal(err)
		}
	}

	latest, err := repo.GetLatestQuotaSnapshots(ctx, []string{"auth-tie"})
	if err != nil {
		t.Fatal(err)
	}
	if latest["auth-tie"].Status != "third" {
		t.Fatalf("latest tied snapshot = %q, want third", latest["auth-tie"].Status)
	}

	tx, err := repo.SQL().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := trimQuotaSnapshots(ctx, tx, "auth-tie", 1); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var kept string
	if err := repo.SQL().QueryRowContext(ctx, `SELECT status FROM quota_snapshots WHERE auth_index = ?`, "auth-tie").Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != "third" {
		t.Fatalf("trim kept %q, want the newest tied row", kept)
	}
}

func TestRepositoryBatchCorrelatedCooldowns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, _ := testRepository(t)

	// Insert instance for foreign key
	_, err := repo.SQL().ExecContext(ctx, `
		INSERT INTO cpa_instances (id, name, base_url, usage_addr, management_key_ciphertext, management_key_nonce, status, created_at, updated_at)
		VALUES ('default', 'Default', 'http://127.0.0.1:8317', '127.0.0.1:8317', x'00', x'00', 'unknown', 0, 0)
	`)
	if err != nil {
		t.Fatalf("insert instance failed: %v", err)
	}

	nowMS := time.Now().UnixMilli()

	// Insert an active error event with future recover time
	futureRecover := nowMS + 60000
	_, err = repo.SQL().ExecContext(ctx, `
		INSERT INTO error_events (
			instance_id, event_key, provider, model, auth_index, status_code, body,
			retryable, auth_status, auth_disabled, auth_unavailable, quota_exceeded,
			quota_reason, next_recover_at_ms, timestamp_ms, created_at_ms
		) VALUES (
			'default', 'err-1', 'openai', 'gpt-4o', 'auth-cooldown', 429, 'Rate limit reached',
			1, 'active', 0, 0, 1, 'Rate limit exceeded', ?, ?, ?
		)
	`, futureRecover, nowMS-1000, nowMS-1000)
	if err != nil {
		t.Fatalf("insert active error failed: %v", err)
	}

	// Insert an expired error event with past recover time
	pastRecover := nowMS - 10000
	_, err = repo.SQL().ExecContext(ctx, `
		INSERT INTO error_events (
			instance_id, event_key, provider, model, auth_index, status_code, body,
			retryable, auth_status, auth_disabled, auth_unavailable, quota_exceeded,
			quota_reason, next_recover_at_ms, timestamp_ms, created_at_ms
		) VALUES (
			'default', 'err-2', 'openai', 'gpt-4o', 'auth-expired', 429, 'Rate limit reached',
			1, 'active', 0, 0, 1, 'Rate limit exceeded', ?, ?, ?
		)
	`, pastRecover, nowMS-60000, nowMS-60000)
	if err != nil {
		t.Fatalf("insert expired error failed: %v", err)
	}

	// A future retry timestamp is absolute epoch milliseconds, not a duration.
	futureRetry := nowMS + 30000
	_, err = repo.SQL().ExecContext(ctx, `
		INSERT INTO error_events (
			instance_id, event_key, provider, model, auth_index, status_code, body,
			retryable, auth_status, auth_disabled, auth_unavailable, quota_exceeded,
			quota_reason, next_retry_after_ms, timestamp_ms, created_at_ms
		) VALUES (
			'default', 'err-3', 'openai', 'gpt-4o', 'auth-retry', 429, 'Rate limit reached',
			1, 'active', 0, 0, 1, 'Rate limit exceeded', ?, ?, ?
		)
	`, futureRetry, nowMS-10*60*1000, nowMS-10*60*1000)
	if err != nil {
		t.Fatalf("insert future retry error failed: %v", err)
	}

	_, err = repo.SQL().ExecContext(ctx, `
		INSERT INTO error_events (
			instance_id, event_key, provider, model, auth_index, status_code, body,
			retryable, auth_status, auth_disabled, auth_unavailable, quota_exceeded,
			quota_reason, next_retry_after_ms, timestamp_ms, created_at_ms
		) VALUES (
			'default', 'err-4', 'openai', 'gpt-4o', 'auth-retry-expired', 429, 'Rate limit reached',
			1, 'active', 0, 0, 1, 'Rate limit exceeded', ?, ?, ?
		)
	`, nowMS-30000, nowMS-10*60*1000, nowMS-10*60*1000)
	if err != nil {
		t.Fatalf("insert expired retry error failed: %v", err)
	}

	_, err = repo.SQL().ExecContext(ctx, `
		INSERT INTO error_events (
			instance_id, event_key, provider, model, auth_index, status_code, body,
			retryable, auth_status, auth_disabled, auth_unavailable, quota_exceeded,
			quota_reason, next_recover_at_ms, timestamp_ms, created_at_ms
		) VALUES (
			'default', 'err-5', 'openai', 'gpt-4o', 'auth-older-active', 429, 'Rate limit reached',
			1, 'active', 0, 0, 1, 'newest expired', ?, ?, ?
		)
	`, nowMS-10000, nowMS-10*60*1000, nowMS-10*60*1000)
	if err != nil {
		t.Fatalf("insert newest inactive error failed: %v", err)
	}
	_, err = repo.SQL().ExecContext(ctx, `
		INSERT INTO error_events (
			instance_id, event_key, provider, model, auth_index, status_code, body,
			retryable, auth_status, auth_disabled, auth_unavailable, quota_exceeded,
			quota_reason, next_recover_at_ms, timestamp_ms, created_at_ms
		) VALUES (
			'default', 'err-6', 'openai', 'gpt-4o', 'auth-older-active', 429, 'Rate limit reached',
			1, 'active', 0, 0, 1, 'older still active', ?, ?, ?
		)
	`, nowMS+30000, nowMS-20*60*1000, nowMS-20*60*1000)
	if err != nil {
		t.Fatalf("insert older active error failed: %v", err)
	}

	// Batch query cooldowns
	cooldowns, err := repo.BatchCorrelatedCooldowns(ctx, []string{"auth-cooldown", "auth-expired", "auth-retry", "auth-retry-expired", "auth-older-active", "auth-healthy"}, nowMS)
	if err != nil {
		t.Fatalf("BatchCorrelatedCooldowns failed: %v", err)
	}

	cd1, exists1 := cooldowns["auth-cooldown"]
	if !exists1 || !cd1.IsActive {
		t.Errorf("expected auth-cooldown to be active: %+v", cd1)
	}

	cd2, exists2 := cooldowns["auth-expired"]
	if !exists2 || cd2.IsActive {
		t.Errorf("expected auth-expired to be inactive: %+v", cd2)
	}

	cdRetry, existsRetry := cooldowns["auth-retry"]
	if !existsRetry || !cdRetry.IsActive || cdRetry.RetryAfterSeconds == nil || *cdRetry.RetryAfterSeconds != 30 {
		t.Errorf("expected auth-retry to be active for 30 seconds: %+v", cdRetry)
	}

	cdRetryExpired, existsRetryExpired := cooldowns["auth-retry-expired"]
	if !existsRetryExpired || cdRetryExpired.IsActive || cdRetryExpired.RetryAfterSeconds != nil {
		t.Errorf("expected expired retry to be inactive: %+v", cdRetryExpired)
	}

	cdOlderActive, existsOlderActive := cooldowns["auth-older-active"]
	if !existsOlderActive || !cdOlderActive.IsActive || cdOlderActive.Reason != "older still active" {
		t.Errorf("expected an older active recovery row to win over a newer inactive row: %+v", cdOlderActive)
	}

	_, exists3 := cooldowns["auth-healthy"]
	if exists3 {
		t.Errorf("expected auth-healthy to have no cooldown record")
	}
}

// Two active rows for one auth_index can share a timestamp_ms. Ordering by that
// non-unique value alone leaves the winner to SQLite's row order, so the same
// stored data could report a different reason or recovery time between reads.
// The query must add a unique tie-breaker.
func TestBatchCorrelatedCooldownsBreaksTimestampTiesDeterministically(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, _ := testRepository(t)

	_, err := repo.SQL().ExecContext(ctx, `
		INSERT INTO cpa_instances (id, name, base_url, usage_addr, management_key_ciphertext, management_key_nonce, status, created_at, updated_at)
		VALUES ('default', 'Default', 'http://127.0.0.1:8317', '127.0.0.1:8317', x'00', x'00', 'unknown', 0, 0)
	`)
	if err != nil {
		t.Fatalf("insert instance failed: %v", err)
	}

	nowMS := time.Now().UnixMilli()
	tiedTimestamp := nowMS - 60*1000

	// Both rows are active and carry the same timestamp; only the inserted order
	// distinguishes them, and the later row is the one that must win.
	for index, reason := range []string{"earlier tied reason", "later tied reason"} {
		_, err = repo.SQL().ExecContext(ctx, `
			INSERT INTO error_events (
				instance_id, event_key, provider, model, auth_index, status_code, body,
				retryable, auth_status, auth_disabled, auth_unavailable, quota_exceeded,
				quota_reason, next_recover_at_ms, timestamp_ms, created_at_ms
			) VALUES (
				'default', ?, 'openai', 'gpt-4o', 'auth-tied', 429, 'Rate limit reached',
				1, 'active', 0, 0, 1, ?, ?, ?, ?
			)
		`, fmt.Sprintf("tied-%d", index), reason, nowMS+int64(index+1)*60000, tiedTimestamp, tiedTimestamp)
		if err != nil {
			t.Fatalf("insert tied error %d failed: %v", index, err)
		}
	}

	// Repeated reads must agree: the ordering cannot depend on which row SQLite
	// happens to return first.
	for attempt := 0; attempt < 5; attempt++ {
		cooldowns, err := repo.BatchCorrelatedCooldowns(ctx, []string{"auth-tied"}, nowMS)
		if err != nil {
			t.Fatalf("BatchCorrelatedCooldowns failed: %v", err)
		}
		record, ok := cooldowns["auth-tied"]
		if !ok {
			t.Fatalf("attempt %d: no cooldown recorded for auth-tied", attempt)
		}
		if record.Reason != "later tied reason" {
			t.Fatalf("attempt %d: reason = %q, want the most recently inserted tied row", attempt, record.Reason)
		}
	}
}

func TestQueryCapacityUsage(t *testing.T) {
	t.Parallel()
	r := usageTestRepository(t)
	ctx := context.Background()

	insert := func(key, authIndex string, timestampMS, latencyMS, tokens int64, costNanos any) {
		t.Helper()
		if _, err := r.SQL().ExecContext(ctx,
			`INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, timestamp_ms, created_at_ms, latency_ms, total_tokens, cost_nanos)
			 VALUES ('default', ?, 'group', ?, ?, ?, ?, ?, ?)`,
			key, authIndex, timestampMS, timestampMS, latencyMS, tokens, costNanos,
		); err != nil {
			t.Fatal(err)
		}
	}
	insert("before", "auth-1", 999, 0, 1, int64(1))
	insert("at-start", "auth-1", 1000, 0, 100, int64(2_000))
	insert("unpriced", "auth-1", 1500, 0, 50, nil)
	insert("failed", "auth-1", 1500, 0, 0, nil)
	insert("finishes-after", "auth-1", 1900, 200, 9, int64(9))
	insert("other-credential", "auth-2", 1500, 0, 7, int64(7))
	insert("at-end", "auth-1", 2000, 0, 1, int64(1))

	// The range is half-open by finish time: the event at its start counts, one
	// finishing at or after its end belongs to whatever follows the reading, and
	// a request that produced no tokens consumed nothing.
	window := quota.QuotaWindow{ID: "five_hour", Scope: "standard"}
	usage, reason, err := r.QueryCapacityUsage(ctx, "auth-1", window, 1000, 2000)
	if err != nil || reason != "" {
		t.Fatalf("QueryCapacityUsage failed: %v %q", err, reason)
	}
	want := quota.WindowUsage{
		FromMS: 1000, ToMS: 2000, Requests: 2, PricedRequests: 1,
		Tokens: 150, CostNanos: 2_000,
	}
	if usage != want {
		t.Fatalf("usage = %+v, want %+v", usage, want)
	}

	insert("crosses-start", "auth-1", 990, 20, 10, int64(100))
	crossing, _, err := r.QueryCapacityUsage(ctx, "auth-1", window, 1000, 2000)
	if err != nil || crossing.Requests != 3 || crossing.Tokens != 160 {
		t.Fatalf("cross-boundary completion = %+v, %v", crossing, err)
	}
	ending, _, _, err := queryCapacityUsageSince(ctx, r.SQL(), "auth-1", window, 900, 2000, 2200)
	if err != nil || ending.Requests != 2 || ending.Tokens != 10 {
		t.Fatalf("next interval completions = %+v, %v", ending, err)
	}

	// Independent-cache dialect with validated canonical v2 token_accounting
	// (1,000 uncached input + 200 cache_read + 300 output = 1,500 total, where
	// cache_read <= input_tokens) uses the canonical 1,200 prompt denominator
	// (200 / 1,200 = 16.7%) rather than raw 1,000 (20.0%).
	canonicalJSON := `{"version":2,"status":"complete","raw_tokens":{"input_tokens":1000,"output_tokens":300,"cache_read_tokens":200,"total_tokens":1500},"token_breakdown":{"schema_version":2,"quality":"complete","total_tokens":1500,"input":{"total_tokens":1200,"uncached_tokens":1000,"cache_read_tokens":200,"cache_write_tokens":0},"output":{"total_tokens":300,"non_reasoning_tokens":300,"reasoning_tokens":0},"unclassified_tokens":0}}`
	if _, err := r.SQL().ExecContext(ctx,
		`INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, model, timestamp_ms, created_at_ms, input_tokens, output_tokens, cache_read_tokens, total_tokens, cost_nanos, token_accounting)
		 VALUES ('default', 'canonical-indep', 'group', 'auth-canon', 'claude-sonnet-4-6', 1200, 1200, 1000, 300, 200, 1500, 5000, ?)`,
		canonicalJSON,
	); err != nil {
		t.Fatal(err)
	}
	canonUsage, canonReason, err := r.QueryCapacityUsage(ctx, "auth-canon", window, 1000, 2000)
	if err != nil || canonReason != "" {
		t.Fatalf("canonical QueryCapacityUsage failed: %v %q", err, canonReason)
	}
	if canonUsage.PromptTokens != 1200 || canonUsage.CachedTokens != 200 || canonUsage.CacheRate == nil || *canonUsage.CacheRate != 16.7 {
		t.Fatalf("canonical independent-cache usage = %+v, want PromptTokens=1200 CachedTokens=200 CacheRate=16.7", canonUsage)
	}
	empty, _, err := r.QueryCapacityUsage(ctx, "auth-none", window, 1000, 2000)
	if err != nil || empty != (quota.WindowUsage{FromMS: 1000, ToMS: 2000}) {
		t.Fatalf("empty usage = %+v %v, want zero", empty, err)
	}
	for _, repo := range []*Repository{nil, {}} {
		if _, _, err := repo.QueryCapacityUsage(ctx, "auth-1", window, 1, 2); err == nil {
			t.Fatal("uninitialized repository accepted")
		}
	}
}

func TestQueryCapacityUsagePrefersServedIdentity(t *testing.T) {
	t.Parallel()
	repo := usageTestRepository(t)
	ctx := context.Background()
	for _, row := range []struct {
		key, requested, served string
		atMS                   int64
	}{
		{"alias", "fast", "claude-sonnet-4-5", 1000},
		{"substitution", "claude-sonnet-4-5", "claude-opus-4-1", 1500},
		{"unknown-alias", "fast", "", 1500},
		{"outside", "fast", "claude-sonnet-4-5", 2000},
	} {
		if _, err := repo.SQL().ExecContext(ctx, `INSERT INTO usage_events(instance_id,event_key,api_group_key,auth_index,timestamp_ms,created_at_ms,model,response_model,total_tokens,cost_nanos) VALUES('default',?,'group','auth-1',?,?,?, ?,100,1000)`, row.key, row.atMS, row.atMS, row.requested, row.served); err != nil {
			t.Fatal(err)
		}
	}
	window := quota.QuotaWindow{ID: "seven_day_sonnet", Scope: "model", Model: "claude-sonnet-4-5"}
	usage, reason, err := repo.QueryCapacityUsage(ctx, "auth-1", window, 1000, 2000)
	if err != nil || reason != "" || usage.Requests != 1 || usage.Tokens != 100 || usage.UnmatchedRequests != 1 {
		t.Fatalf("scoped usage = %+v %q %v, want the served Sonnet request and one unknown alias", usage, reason, err)
	}
}

func TestRepositoryQuotaRefreshAttempts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, _ := testRepository(t)

	nowMS := time.Now().UnixMilli()
	failed := QuotaRefreshAttemptRecord{
		AuthIndex:     "auth-attempt",
		AttemptedAtMS: nowMS,
		Outcome:       QuotaRefreshAttemptFailed,
		Error:         "HTTP 401: unauthorized",
	}
	if err := repo.SaveQuotaRefreshAttempt(ctx, failed); err != nil {
		t.Fatalf("SaveQuotaRefreshAttempt failed: %v", err)
	}

	attempts, err := repo.GetQuotaRefreshAttempts(ctx, []string{"auth-attempt", "auth-absent", " "})
	if err != nil {
		t.Fatalf("GetQuotaRefreshAttempts failed: %v", err)
	}
	if got := attempts["auth-attempt"]; got.Outcome != QuotaRefreshAttemptFailed || got.Error != failed.Error || got.AttemptedAtMS != nowMS {
		t.Fatalf("attempt = %+v, want the failed read", got)
	}
	if _, ok := attempts["auth-absent"]; ok {
		t.Fatal("a credential nobody tried must not report an attempt")
	}

	// A newer success replaces the failure it followed: the console asks what the last try was.
	if err := repo.SaveQuotaRefreshAttempt(ctx, QuotaRefreshAttemptRecord{
		AuthIndex:     "auth-attempt",
		AttemptedAtMS: nowMS + 1000,
		Outcome:       QuotaRefreshAttemptSucceeded,
	}); err != nil {
		t.Fatalf("SaveQuotaRefreshAttempt (success) failed: %v", err)
	}
	attempts, _ = repo.GetQuotaRefreshAttempts(ctx, []string{"auth-attempt"})
	if got := attempts["auth-attempt"]; got.Outcome != QuotaRefreshAttemptSucceeded || got.Error != "" {
		t.Fatalf("attempt = %+v, want the later success with no reason left over", got)
	}

	// A slow read that finishes after a newer one must not resurrect its own outcome.
	if err := repo.SaveQuotaRefreshAttempt(ctx, QuotaRefreshAttemptRecord{
		AuthIndex:     "auth-attempt",
		AttemptedAtMS: nowMS,
		Outcome:       QuotaRefreshAttemptFailed,
		Error:         "HTTP 500: late arrival",
	}); err != nil {
		t.Fatalf("SaveQuotaRefreshAttempt (late) failed: %v", err)
	}
	attempts, _ = repo.GetQuotaRefreshAttempts(ctx, []string{"auth-attempt"})
	if got := attempts["auth-attempt"]; got.Outcome != QuotaRefreshAttemptSucceeded {
		t.Fatalf("attempt = %+v, want the later success to survive an older write", got)
	}

	if err := repo.SaveQuotaRefreshAttempt(ctx, QuotaRefreshAttemptRecord{AuthIndex: " ", AttemptedAtMS: nowMS, Outcome: QuotaRefreshAttemptFailed}); err == nil {
		t.Fatal("an attempt with no credential must be refused")
	}
	if err := repo.SaveQuotaRefreshAttempt(ctx, QuotaRefreshAttemptRecord{AuthIndex: "auth-attempt", AttemptedAtMS: nowMS, Outcome: "maybe"}); err == nil {
		t.Fatal("an unknown outcome must be refused")
	}
}

func TestBatchExpiredCooldownsReportsOnlyFullyRecoveredEvidence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, _ := testRepository(t)
	if _, err := repo.SQL().ExecContext(ctx, `
		INSERT INTO cpa_instances (id, name, base_url, usage_addr, management_key_ciphertext, management_key_nonce, status, created_at, updated_at)
		VALUES ('default', 'Default', 'http://127.0.0.1:8317', '127.0.0.1:8317', x'00', x'00', 'unknown', 0, 0)
	`); err != nil {
		t.Fatalf("insert instance failed: %v", err)
	}
	nowMS := time.Now().UnixMilli()
	hour := time.Hour.Milliseconds()
	insertWithRetry := func(eventKey, authIndex string, quotaExceeded int, recoverAtMS, retryAtMS any) {
		t.Helper()
		if _, err := repo.SQL().ExecContext(ctx, `
			INSERT INTO error_events (
				instance_id, event_key, provider, model, auth_index, status_code, body,
				retryable, auth_status, auth_disabled, auth_unavailable, quota_exceeded,
				quota_reason, next_recover_at_ms, next_retry_after_ms, timestamp_ms, created_at_ms
			) VALUES (
				'default', ?, 'codex', 'gpt-5', ?, 429, 'usage limit reached',
				1, 'active', 0, 0, ?, 'usage_limit_reached', ?, ?, ?, ?
			)
		`, eventKey, authIndex, quotaExceeded, recoverAtMS, retryAtMS, nowMS-24*hour, nowMS-24*hour); err != nil {
			t.Fatalf("insert %s failed: %v", eventKey, err)
		}
	}
	insert := func(eventKey, authIndex string, quotaExceeded int, recoverAtMS any) {
		t.Helper()
		insertWithRetry(eventKey, authIndex, quotaExceeded, recoverAtMS, nil)
	}
	// Recovered long ago, well past the 6-hour lookback of BatchCorrelatedCooldowns.
	insert("old-1", "auth-old", 1, nowMS-20*hour)
	insert("old-2", "auth-old", 1, nowMS-7*hour)
	insert("cleared", "auth-cleared", 0, nowMS-7*hour)
	insert("future", "auth-future", 1, nowMS+hour)
	insert("mixed-past", "auth-mixed", 1, nowMS-7*hour)
	insert("mixed-future", "auth-mixed", 1, nowMS+hour)
	insert("no-recover", "auth-no-recover", 1, nil)
	insert("retry-recovered", "auth-retry", 1, nowMS-7*hour)
	insertWithRetry("retry-ahead", "auth-retry", 1, nil, nowMS+hour)

	expired, err := repo.BatchExpiredCooldowns(ctx, []string{"auth-old", "auth-cleared", "auth-future", "auth-mixed", "auth-no-recover", "auth-retry", " "}, nowMS)
	if err != nil {
		t.Fatal(err)
	}
	if len(expired) != 1 || expired["auth-old"] != nowMS-7*hour {
		t.Fatalf("expired = %v, want only auth-old with its latest recovery time %d", expired, nowMS-7*hour)
	}
}

func TestQuotaCapacityCycleEvidence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := usageTestRepository(t)
	const hour = int64(3600 * 1000)
	resetAtMS := time.Now().UnixMilli() + hour
	cycleStart := resetAtMS - 5*hour
	key := "codex|five_hour|standard|"

	save := func(observedAtMS int64, percent int, reset int64) {
		t.Helper()
		if err := repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{
			AuthIndex: "auth-1", Provider: "codex", Status: "healthy",
			WindowsJSON:  fmt.Sprintf(`[{"id":"five_hour","scope":"standard","used_percent":%d,"reset_at_ms":%d,"period_hours":5,"reset_accuracy":"exact"}]`, percent, reset),
			ObservedAtMS: observedAtMS,
		}); err != nil {
			t.Fatal(err)
		}
	}
	insert := func(name string, atMS int64) {
		t.Helper()
		if _, err := repo.SQL().ExecContext(ctx,
			`INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, model, timestamp_ms, created_at_ms, total_tokens, cost_nanos)
			 VALUES ('default', ?, 'group', 'auth-1', 'gpt-6.1-sol', ?, ?, 100, 1000)`, name, atMS, atMS); err != nil {
			t.Fatal(err)
		}
	}
	points := func() []quota.CalibrationPoint {
		t.Helper()
		cycles, err := repo.LoadCapacityCycles(ctx, "auth-1")
		if err != nil || len(cycles[key]) == 0 {
			t.Fatalf("cycles = %+v err %v", cycles, err)
		}
		return cycles[key][0].Points
	}

	insert("first", cycleStart+1000)
	save(cycleStart+hour, 20, resetAtMS)
	save(cycleStart+2*hour, 20, resetAtMS)
	// A record that reaches the store after its reading is caught by the next point.
	insert("late", cycleStart+hour-1000)
	insert("second", cycleStart+2*hour)
	save(cycleStart+3*hour, 40, resetAtMS)
	// Records retention removed since the last point are carried by the running sum.
	if _, err := repo.SQL().ExecContext(ctx, `DELETE FROM usage_events WHERE event_key IN ('first', 'late')`); err != nil {
		t.Fatal(err)
	}
	insert("third", cycleStart+3*hour)
	save(cycleStart+4*hour, 60, resetAtMS)
	got := points()
	if len(got) != 3 || got[0].Requests != 2 || got[1].Requests != 3 || got[2].Requests != 4 || got[2].Tokens != 400 {
		t.Fatalf("points = %+v, want 2 (healed late arrival), 3 and 4 recorded requests", got)
	}

	if got[2].CostNanos != 4000 {
		t.Fatalf("cumulative cost was not preserved across retention: %+v", got[2])
	}

	// Later cycles keep the newest CapacityRetainedCycles (24) per window and
	// prune older ones synchronously, while preserving owner & flat observation time.
	for index := range CapacityRetainedCycles + 1 {
		next := resetAtMS + int64(index+1)*5*hour
		save(next-hour, 10, next)
	}
	cycles, err := repo.LoadCapacityCycles(ctx, "auth-1")
	if err != nil || len(cycles[key]) != CapacityRetainedCycles ||
		cycles[key][0].CycleResetAtMS != resetAtMS+int64(CapacityRetainedCycles+1)*5*hour ||
		cycles[key][CapacityRetainedCycles-1].CycleResetAtMS != resetAtMS+2*5*hour {
		t.Fatalf("cycle retention = len %d (err %v), want %d newest cycles", len(cycles[key]), err, CapacityRetainedCycles)
	}
	// Flat observation >= 5 minutes later advances LastObservedAtMS without appending a duplicate point.
	latestReset := cycles[key][0].CycleResetAtMS
	flatObservedAt := latestReset - 30*60*1000
	save(flatObservedAt, 10, latestReset)
	cycles, err = repo.LoadCapacityCycles(ctx, "auth-1")
	if err != nil || len(cycles[key][0].Points) != 1 || cycles[key][0].LastObservedAtMS != flatObservedAt {
		t.Fatalf("flat observation update = points %d lastObserved %d (want 1, %d)", len(cycles[key][0].Points), cycles[key][0].LastObservedAtMS, flatObservedAt)
	}
}

func TestQuotaCapacityHealsLateUsageAndFreezesAtExhaustion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := usageTestRepository(t)
	const hour = int64(3600 * 1000)
	reset := time.Now().UnixMilli() + hour
	start := reset - 5*hour
	key := "codex|five_hour|standard|"
	window := quota.QuotaWindow{ID: "five_hour", Scope: "standard", ResetAtMS: &reset, PeriodHours: new(float64(5)), ResetAccuracy: "exact"}
	save := func(atMS int64, percent float64) {
		t.Helper()
		window.UsedPercent = &percent
		raw, err := json.Marshal([]quota.QuotaWindow{window})
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{AuthIndex: "auth-late", Provider: "codex", Status: "healthy", WindowsJSON: string(raw), ObservedAtMS: atMS}); err != nil {
			t.Fatal(err)
		}
	}
	insert := func(name, model string, atMS int64) {
		t.Helper()
		if _, err := repo.SQL().ExecContext(ctx, `INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, model, timestamp_ms, created_at_ms, total_tokens, cost_nanos)
			VALUES ('default', ?, 'group', 'auth-late', ?, ?, ?, 100, 1000)`, name, model, atMS, atMS); err != nil {
			t.Fatal(err)
		}
	}

	// Snapshot arrives before usage ingestion flushes, then flat refresh heals the stored point.
	save(start+hour, 10)
	insert("late-1", "gpt-6.1-sol", start+hour-2000)
	insert("late-2", "gpt-6.1-terra", start+hour-1000)
	save(start+2*hour, 10)

	cycles, err := repo.LoadCapacityCycles(ctx, "auth-late")
	if err != nil {
		t.Fatal(err)
	}
	window.UsedPercent = new(float64(10))
	got, reason := quota.EstimateWindowCapacity(window, nil, start+2*hour, start+2*hour, nil, cycles[key])
	if reason != "" || got == nil || got.Requests != 20 || got.Tokens != 2000 || got.CostNanos == nil || *got.CostNanos != 20_000 {
		t.Fatalf("late mixed-model healing = %+v, reason = %q", got, reason)
	}

	// Reaching 100% freezes the cycle point against post-exhaustion overflow while still healing pre-100% late arrivals, even after retention deletes older rows.
	save(start+3*hour, 100)
	if _, err := repo.SQL().ExecContext(ctx, `DELETE FROM usage_events WHERE event_key = 'late-1'`); err != nil {
		t.Fatal(err)
	}
	insert("late-before-full", "gpt-6.1-sol", start+3*hour-500)
	insert("overflow", "gpt-6.1-sol", start+3*hour+1000)
	save(start+4*hour, 100)
	cycles, err = repo.LoadCapacityCycles(ctx, "auth-late")
	if err != nil {
		t.Fatal(err)
	}
	pts := cycles[key][0].Points
	firstFullIdx := len(pts) - 2
	if firstFullIdx < 0 || pts[firstFullIdx].ObservedAtMS != start+3*hour || pts[firstFullIdx].Requests != 3 || pts[len(pts)-1].Requests != 4 {
		t.Fatalf("100%% cutoff or post-exhaustion checkpoint mismatch: %+v", pts)
	}

	// Unwatermarked / has_usage_gap legacy cycles refresh earlier reset baselines alongside the latest point so post-reset deltas stay exact.
	legacyJSON := fmt.Sprintf(`[{"at":%d,"used":50,"requests":1,"priced":1,"tokens":100,"cost_nanos":1000},{"at":%d,"used":0,"requests":1,"priced":1,"tokens":100,"cost_nanos":1000},{"at":%d,"used":10,"requests":2,"priced":2,"tokens":200,"cost_nanos":2000,"usage_watermark_id":0,"has_usage_gap":true}]`, start+2*hour, start+3*hour, start+3*hour+1800*1000)
	if _, err := repo.SQL().ExecContext(ctx, `INSERT INTO quota_capacity_cycles (auth_index, window_key, cycle_reset_at_ms, period_hours, plan_type, plan_tier, points_json, updated_at_ms)
		VALUES ('auth-legacy', ?, ?, 5, '', '', ?, ?)`, key, reset, legacyJSON, start+3*hour+1800*1000); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().ExecContext(ctx, `INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, model, timestamp_ms, created_at_ms, total_tokens, cost_nanos)
		VALUES ('default', 'leg-pre-1', 'group', 'auth-legacy', 'gpt-6.1-sol', ?, ?, 100, 1000),
		       ('default', 'leg-pre-2', 'group', 'auth-legacy', 'gpt-6.1-sol', ?, ?, 100, 1000),
		       ('default', 'leg-post', 'group', 'auth-legacy', 'gpt-6.1-sol', ?, ?, 100, 1000)`,
		start+hour, start+hour, start+2*hour+500, start+2*hour+500, start+3*hour+500, start+3*hour+500); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{
		AuthIndex: "auth-legacy", Provider: "codex", Status: "healthy",
		WindowsJSON:  fmt.Sprintf(`[{"id":"five_hour","scope":"standard","used_percent":10,"reset_at_ms":%d,"period_hours":5,"reset_accuracy":"exact"}]`, reset),
		ObservedAtMS: start + 4*hour,
	}); err != nil {
		t.Fatal(err)
	}
	legacyCycles, err := repo.LoadCapacityCycles(ctx, "auth-legacy")
	if err != nil || len(legacyCycles[key]) == 0 {
		t.Fatalf("legacy cycles = %+v (err=%v)", legacyCycles[key], err)
	}
	lpts := legacyCycles[key][0].Points
	if len(lpts) != 3 || lpts[1].Requests != 2 || lpts[2].Requests != 3 || lpts[2].HasUsageGap {
		t.Fatalf("legacy reset baseline was not refreshed alongside final point: %+v", lpts)
	}
	legacyWin := window
	legacyWin.UsedPercent = new(float64(10))
	if capEst, reason := quota.EstimateWindowCapacity(legacyWin, nil, start+4*hour, start+4*hour, nil, legacyCycles[key]); reason != "" || capEst == nil || capEst.Requests != 10 {
		t.Fatalf("legacy post-reset capacity = %+v, reason = %q, want 10 requests", capEst, reason)
	}
}

func TestQuotaCapacityCycleReplacesPlanMetadata(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := usageTestRepository(t)
	const hour = int64(3600 * 1000)
	reset := time.Now().UnixMilli() + hour
	start := reset - 5*hour
	for index, reading := range []struct {
		plan, tier string
		used       int
	}{{"free", "basic", 0}, {"pro", "elite", 0}, {"pro", "elite", 10}, {"pro", "elite", 20}} {
		if err := repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{
			AuthIndex: "auth-plan", Provider: "codex", Status: "healthy", PlanType: reading.plan, PlanTier: reading.tier,
			WindowsJSON:  fmt.Sprintf(`[{"id":"five_hour","scope":"standard","used_percent":%d,"reset_at_ms":%d,"period_hours":5,"reset_accuracy":"exact"}]`, reading.used, reset),
			ObservedAtMS: start + int64(index+1)*hour,
		}); err != nil {
			t.Fatal(err)
		}
	}
	cycles, err := repo.LoadCapacityCycles(ctx, "auth-plan")
	if err != nil {
		t.Fatal(err)
	}
	stored := cycles["codex|five_hour|standard|"]
	if len(stored) != 1 || stored[0].PlanType != "pro" || stored[0].PlanTier != "elite" || len(stored[0].Points) != 3 || stored[0].Points[2].UsedPercent != 20 {
		t.Fatalf("same-reset plan replacement lost metadata or points: %+v", stored)
	}
}

func TestParseCapacityTokenAccountingMatchesJSON(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		raw       string
		wantCanon bool
		wantIn    int64
		wantCache int64
	}{
		{"empty", "", false, 0, 0},
		{"non_complete", `{"version":2,"status":"inconsistent","token_breakdown":{"input":{"total_tokens":1200,"cache_read_tokens":200}}}`, false, 0, 0},
		{"canonical_compact", `{"version":2,"status":"complete","raw_tokens":{"input_tokens":1000,"output_tokens":300,"cache_read_tokens":200,"total_tokens":1500},"token_breakdown":{"schema_version":2,"quality":"complete","total_tokens":1500,"input":{"total_tokens":1200,"uncached_tokens":1000,"cache_read_tokens":200,"cache_write_tokens":0},"output":{"total_tokens":300}}}`, true, 1200, 200},
		{"canonical_whitespace_and_reordered", `{ "token_breakdown" : { "output" : { "total_tokens" : 99 }, "input" : { "cache_read_tokens" : 45 , "total_tokens" : 500 } }, "status" : "complete" }`, true, 500, 45},
		{"canonical_without_breakdown", `{"version":2,"status":"complete"}`, true, 0, 0},
		{"canonical_null_breakdown", `{"version":2,"status":"complete","token_breakdown":null}`, true, 0, 0},
		{"canonical_null_input", `{"version":2,"status":"complete","token_breakdown":{"input":null}}`, true, 0, 0},
		{"wrong_type_breakdown_string", `{"status":"complete","token_breakdown":"bad"}`, false, 0, 0},
		{"wrong_type_breakdown_array", `{"status":"complete","token_breakdown":[]}`, false, 0, 0},
		{"wrong_type_input_string", `{"status":"complete","token_breakdown":{"input":"bad"}}`, false, 0, 0},
		{"wrong_type_input_number", `{"status":"complete","token_breakdown":{"input":123}}`, false, 0, 0},
		{"canonical_with_escapes", `{"status":"complete","note":"escaped \"quote\"","token_breakdown":{"input":{"total_tokens":321,"cache_read_tokens":12}}}`, true, 321, 12},
		{"canonical_nested_complete_only", `{"status":"invalid","token_breakdown":{"quality":"complete","input":{"total_tokens":900,"cache_read_tokens":100}}}`, false, 0, 0},
		{"canonical_array_field", `{"status":"complete","tags":["a",{"input":{"total_tokens":999}}],"token_breakdown":{"input":{"total_tokens":77,"cache_read_tokens":7}}}`, true, 77, 7},
		{"malformed_json", `{"status":"complete","token_breakdown":`, false, 0, 0},
		{"malformed_bare_value", `{"status":"complete","extra":oops}`, false, 0, 0},
		{"malformed_nested_value", `{"status":"complete","extra":{"bad":nope}}`, false, 0, 0},
		{"trailing_garbage", `{"status":"complete","token_breakdown":{"input":{"total_tokens":10}}} extra`, false, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotCanon, gotIn, gotCache := parseCapacityTokenAccounting(tc.raw)
			if gotCanon != tc.wantCanon || gotIn != tc.wantIn || gotCache != tc.wantCache {
				t.Fatalf("parseCapacityTokenAccounting(%q) = (%v, %d, %d), want (%v, %d, %d)",
					tc.raw, gotCanon, gotIn, gotCache, tc.wantCanon, tc.wantIn, tc.wantCache)
			}
		})
	}
}

func TestQuotaSnapshotHistoryAndCyclesBatch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := usageTestRepository(t)
	const hour = int64(3600 * 1000)
	reset := time.Now().UnixMilli() + 2*hour
	start := reset - 5*hour

	for _, auth := range []string{"batch-a", "batch-b"} {
		for step := 1; step <= 4; step++ {
			obs := start + int64(step)*30*60*1000
			if err := repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{
				ID:           fmt.Sprintf("%s-%d", auth, step),
				AuthIndex:    auth,
				Provider:     "codex",
				Status:       "healthy",
				WindowsJSON:  fmt.Sprintf(`[{"id":"five_hour","scope":"standard","used_percent":%d,"reset_at_ms":%d,"period_hours":5,"reset_accuracy":"exact"}]`, step*10, reset),
				ObservedAtMS: obs,
				CreatedAtMS:  obs,
			}); err != nil {
				t.Fatal(err)
			}
		}
	}

	histBatch, err := repo.GetQuotaSnapshotHistoryBatch(ctx, []string{"batch-a", "batch-b", "batch-a", "missing", " "}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(histBatch["batch-a"]) != 2 || histBatch["batch-a"][0].ID != "batch-a-4" || histBatch["batch-a"][1].ID != "batch-a-3" {
		t.Fatalf("batch-a history mismatch: %+v", histBatch["batch-a"])
	}
	if len(histBatch["batch-b"]) != 2 || histBatch["batch-b"][0].ID != "batch-b-4" {
		t.Fatalf("batch-b history mismatch: %+v", histBatch["batch-b"])
	}
	if len(histBatch["missing"]) != 0 {
		t.Fatalf("unexpected history for missing auth: %+v", histBatch["missing"])
	}

	cyclesBatch, err := repo.LoadCapacityCyclesBatch(ctx, []string{"batch-a", "batch-b", "missing"})
	if err != nil {
		t.Fatal(err)
	}
	for _, auth := range []string{"batch-a", "batch-b"} {
		single, err := repo.LoadCapacityCycles(ctx, auth)
		if err != nil {
			t.Fatal(err)
		}
		got := cyclesBatch[auth]["codex|five_hour|standard|"]
		want := single["codex|five_hour|standard|"]
		if len(got) != len(want) || len(got) != 1 || len(got[0].Points) != len(want[0].Points) {
			t.Fatalf("%s batch cycles = %+v, want %+v", auth, got, want)
		}
	}
}

func TestQueryLateCapacityEntriesLargeWatermarkGap(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := usageTestRepository(t)
	const hour = int64(3600 * 1000)
	start := time.Date(2026, 10, 21, 10, 0, 0, 0, time.UTC).UnixMilli()
	obs := start + 2*hour
	reset := start + 5*hour

	if err := repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{
		ID:           "gap-snap",
		AuthIndex:    "auth-gap",
		Provider:     "codex",
		Status:       "healthy",
		WindowsJSON:  fmt.Sprintf(`[{"id":"five_hour","scope":"standard","used_percent":20,"reset_at_ms":%d,"period_hours":5,"reset_accuracy":"exact"}]`, reset),
		ObservedAtMS: obs,
		CreatedAtMS:  obs,
	}); err != nil {
		t.Fatal(err)
	}
	// Insert > lateCapacityPKScanThreshold unrelated events so maxID - watermark
	// exercises the secondary-index path, plus one delayed arrival for auth-gap.
	if _, err := repo.SQL().ExecContext(ctx, `
		WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n < 4200)
		INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, model, timestamp_ms, created_at_ms, total_tokens)
		SELECT 'default', 'other-' || n, 'group', 'auth-other', 'gpt-5', ?, ?, 10 FROM seq`,
		obs+1000, obs+1000,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().ExecContext(ctx, `
		INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, model, timestamp_ms, created_at_ms, input_tokens, output_tokens, total_tokens, cost_nanos)
		VALUES ('default', 'late-gap-ev', 'group', 'auth-gap', 'gpt-5', ?, ?, 80, 20, 100, 500)`,
		start+hour, obs+2000,
	); err != nil {
		t.Fatal(err)
	}

	cycles, err := repo.LoadCapacityCycles(ctx, "auth-gap")
	if err != nil {
		t.Fatal(err)
	}
	period := 5.0
	used := 20.0
	window := quota.QuotaWindow{ID: "five_hour", Scope: "standard", PeriodHours: &period, UsedPercent: &used, ResetAtMS: &reset, ResetAccuracy: "exact"}
	reconciled := repo.ReconcileLiveCycleForRead(ctx, "auth-gap", window, nil, obs, cycles["codex|five_hour|standard|"])
	if len(reconciled) != 1 || len(reconciled[0].Points) != 1 || reconciled[0].Points[0].Requests != 1 || reconciled[0].Points[0].Tokens != 100 {
		t.Fatalf("large-gap late reconciliation failed: %+v", reconciled)
	}
}

func TestSaveQuotaSnapshotDoesNotRecordCarried100PercentWindowAndSupportsCAS(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := usageTestRepository(t)

	const hour = int64(time.Hour / time.Millisecond)
	start := int64(1_800_000_000_000)
	t0 := start + 2*hour
	t2 := start + 3*hour
	reset5h := start + 5*hour
	reset7d := start + 168*hour
	p5, p168 := 5.0, 168.0
	used100, used20 := 100.0, 20.0

	// Insert usage before T0 and additional usage between T0 and T2.
	if _, err := repo.SQL().ExecContext(ctx, `
		INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, model, timestamp_ms, created_at_ms, input_tokens, output_tokens, total_tokens, cost_nanos)
		VALUES
			('default', 'cap-ev-1', 'group', 'auth-carry', 'gpt-5', ?, ?, 80, 20, 100, 500),
			('default', 'cap-ev-2', 'group', 'auth-carry', 'gpt-5', ?, ?, 80, 20, 100, 500)`,
		start+hour, start+hour, t0+30*int64(time.Minute/time.Millisecond), t0+30*int64(time.Minute/time.Millisecond),
	); err != nil {
		t.Fatal(err)
	}

	firstWinRaw, err := json.Marshal([]quota.QuotaWindow{
		{ID: "five_hour", Kind: "five_hour", Scope: "standard", PeriodHours: &p5, UsedPercent: &used100, ResetAtMS: &reset5h, ResetAccuracy: "exact"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{
		ID: "snap-t0", AuthIndex: "auth-carry", Provider: "codex", Status: "exhausted",
		WindowsJSON: string(firstWinRaw), ObservedAtMS: t0, CreatedAtMS: t0,
	}); err != nil {
		t.Fatal(err)
	}

	// Save a partial-header merged snapshot at T2 where five_hour (100%) is carried
	// with ObservedAtMS=t0 while weekly (20%) is newly observed at t2.
	mergedWinRaw, err := json.Marshal([]quota.QuotaWindow{
		{ID: "five_hour", Kind: "five_hour", Scope: "standard", PeriodHours: &p5, UsedPercent: &used100, ResetAtMS: &reset5h, ResetAccuracy: "exact", ObservedAtMS: &t0},
		{ID: "weekly", Kind: "weekly", Scope: "standard", PeriodHours: &p168, UsedPercent: &used20, ResetAtMS: &reset7d, ResetAccuracy: "exact", ObservedAtMS: &t2},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Stale expectedLatestID must be rejected without writing.
	saved, err := repo.SaveQuotaSnapshotIfLatest(ctx, QuotaSnapshotRecord{
		ID: "snap-stale-cas", AuthIndex: "auth-carry", Provider: "codex", Status: "exhausted",
		WindowsJSON: string(mergedWinRaw), ObservedAtMS: t2, CreatedAtMS: t2,
	}, "wrong-id")
	if err != nil || saved {
		t.Fatalf("SaveQuotaSnapshotIfLatest(wrong-id) = (%v, %v), want (false, nil)", saved, err)
	}

	// Matching expectedLatestID succeeds.
	saved, err = repo.SaveQuotaSnapshotIfLatest(ctx, QuotaSnapshotRecord{
		ID: "snap-t2", AuthIndex: "auth-carry", Provider: "codex", Status: "exhausted",
		WindowsJSON: string(mergedWinRaw), ObservedAtMS: t2, CreatedAtMS: t2,
	}, "snap-t0")
	if err != nil || !saved {
		t.Fatalf("SaveQuotaSnapshotIfLatest(snap-t0) = (%v, %v), want (true, nil)", saved, err)
	}

	cycles, err := repo.LoadCapacityCycles(ctx, "auth-carry")
	if err != nil {
		t.Fatal(err)
	}
	c5h := cycles["codex|five_hour|standard|"]
	if len(c5h) != 1 || len(c5h[0].Points) != 1 || c5h[0].Points[0].ObservedAtMS != t0 || c5h[0].Points[0].Requests != 1 {
		t.Fatalf("carried 100%% five_hour fabricated a new capacity measurement: %+v", c5h)
	}
	c7d := cycles["codex|weekly|standard|"]
	if len(c7d) != 1 || len(c7d[0].Points) != 1 || c7d[0].Points[0].ObservedAtMS != t2 || c7d[0].Points[0].Requests != 2 {
		t.Fatalf("newly observed weekly window did not record capacity measurement: %+v", c7d)
	}

	// Late-arriving usage completed before t2 must reconcile into the carried weekly
	// cycle when a subsequent five_hour-only update arrives at t3 without appending a
	// second weekly calibration point.
	if _, err := repo.SQL().ExecContext(ctx, `
		INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, model, timestamp_ms, created_at_ms, input_tokens, output_tokens, total_tokens, cost_nanos)
		VALUES ('default', 'cap-ev-late', 'group', 'auth-carry', 'gpt-5', ?, ?, 80, 20, 100, 500)`,
		t2-10*int64(time.Minute/time.Millisecond), t2+5*int64(time.Minute/time.Millisecond),
	); err != nil {
		t.Fatal(err)
	}
	t3 := t2 + 10*int64(time.Minute/time.Millisecond)
	reset5hNext := reset5h + 5*hour
	used10 := 10.0
	t3WinRaw, err := json.Marshal([]quota.QuotaWindow{
		{ID: "five_hour", Kind: "five_hour", Scope: "standard", PeriodHours: &p5, UsedPercent: &used10, ResetAtMS: &reset5hNext, ResetAccuracy: "exact", ObservedAtMS: &t3},
		{ID: "weekly", Kind: "weekly", Scope: "standard", PeriodHours: &p168, UsedPercent: &used20, ResetAtMS: &reset7d, ResetAccuracy: "exact", ObservedAtMS: &t2},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{
		ID: "snap-t3", AuthIndex: "auth-carry", Provider: "codex", Status: "healthy",
		WindowsJSON: string(t3WinRaw), ObservedAtMS: t3, CreatedAtMS: t3,
	}); err != nil {
		t.Fatal(err)
	}
	cyclesAfterLate, err := repo.LoadCapacityCycles(ctx, "auth-carry")
	if err != nil {
		t.Fatal(err)
	}
	c7dAfterLate := cyclesAfterLate["codex|weekly|standard|"]
	if len(c7dAfterLate) != 1 || len(c7dAfterLate[0].Points) != 1 || c7dAfterLate[0].Points[0].ObservedAtMS != t2 || c7dAfterLate[0].Points[0].Requests != 3 {
		t.Fatalf("carried weekly cycle failed to reconcile late usage without adding point: %+v", c7dAfterLate)
	}
}

func TestWriteWarmupRunRollsBackIntentOnRetentionDeleteFailure(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, _ := testRepository(t)
	if _, err := repo.SQL().ExecContext(ctx, `INSERT INTO cpa_instances (id, name, base_url, usage_addr, management_key_ciphertext, management_key_nonce, status, created_at, updated_at) VALUES ('default', 'Default', 'http://127.0.0.1:8317', '127.0.0.1:8317', x'00', x'00', 'unknown', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 4, 15, 10, 0, 0, 0, time.UTC)
	for i := 0; i < warmup.MAX_RUNS_PER_TASK; i++ {
		if err := repo.WriteWarmupRun(ctx, "default", warmup.Run{
			ID:        fmt.Sprintf("r-ok-%02d", i),
			TaskID:    "task-atomic",
			At:        warmup.FormatISO(base.Add(time.Duration(i) * time.Second)),
			Outcome:   "ok",
			Source:    "schedule",
			Provider:  "codex",
			AuthIndex: "codex-1",
		}); err != nil {
			t.Fatalf("seed run %d: %v", i, err)
		}
	}

	if _, err := repo.SQL().ExecContext(ctx, `CREATE TRIGGER fail_warmup_run_retention BEFORE DELETE ON credential_warmup_runs BEGIN SELECT RAISE(ABORT, 'retention delete failed'); END`); err != nil {
		t.Fatal(err)
	}
	err := repo.WriteWarmupRun(ctx, "default", warmup.Run{
		ID:        "r-orphaned-running",
		TaskID:    "task-atomic",
		At:        warmup.FormatISO(base.Add(time.Hour)),
		Outcome:   "running",
		Source:    "schedule",
		Provider:  "codex",
		AuthIndex: "codex-1",
	})
	if err == nil {
		t.Fatal("expected WriteWarmupRun to fail when retention delete fails")
	}
	if _, dropErr := repo.SQL().ExecContext(ctx, `DROP TRIGGER fail_warmup_run_retention`); dropErr != nil {
		t.Fatal(dropErr)
	}

	runs, err := repo.ListWarmupRuns(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != warmup.MAX_RUNS_PER_TASK {
		t.Fatalf("expected %d seeded runs intact, got %d", warmup.MAX_RUNS_PER_TASK, len(runs))
	}
	for _, r := range runs {
		if r.ID == "r-orphaned-running" || r.Outcome == "running" {
			t.Fatalf("failed retention delete left orphaned running record: %+v", r)
		}
	}
}

func TestWriteWarmupTaskMonotonicVersionOnScheduleChange(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, _ := testRepository(t)
	if _, err := repo.SQL().ExecContext(ctx, `INSERT INTO cpa_instances (id, name, base_url, usage_addr, management_key_ciphertext, management_key_nonce, status, created_at, updated_at) VALUES ('default', 'Default', 'http://127.0.0.1:8317', '127.0.0.1:8317', x'00', x'00', 'unknown', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	const ts = int64(1700000000000)
	taskA := warmup.Task{
		ID: "task-gen", Name: "Task A", Enabled: true, Provider: "codex", AuthIndex: "codex-a", Account: "a.json",
		Trigger: warmup.Trigger{Kind: "window", Window: "five_hour"},
	}
	if err := repo.WriteWarmupTask(ctx, "default", taskA, ts); err != nil {
		t.Fatal(err)
	}
	v1, err := repo.ReadWarmupTask(ctx, "default", taskA.ID)
	if err != nil || v1 == nil || v1.Version != ts {
		t.Fatalf("initial task version = %+v err=%v", v1, err)
	}
	// Display-only rename keeps the same schedule generation.
	renamed := *v1
	renamed.Account = "a-renamed.json"
	if err := repo.WriteWarmupTask(ctx, "default", renamed, ts); err != nil {
		t.Fatal(err)
	}
	vRename, err := repo.ReadWarmupTask(ctx, "default", taskA.ID)
	if err != nil || vRename == nil || vRename.Version != v1.Version {
		t.Fatalf("display-only rename must keep schedule generation: before=%d after=%+v err=%v", v1.Version, vRename, err)
	}
	// Pure Enabled toggles (disable -> re-enable, even at later timestamps) keep
	// the same schedule generation so in-flight LastSent and pre-dispatch slot
	// rollbacks still recognize ownership.
	disabled := *vRename
	disabled.Enabled = false
	if err := repo.WriteWarmupTask(ctx, "default", disabled, ts+5000); err != nil {
		t.Fatal(err)
	}
	vDisabled, err := repo.ReadWarmupTask(ctx, "default", taskA.ID)
	if err != nil || vDisabled == nil || vDisabled.Version != v1.Version {
		t.Fatalf("pure disable must keep schedule generation: before=%d after=%+v err=%v", v1.Version, vDisabled, err)
	}
	reenabled := *vDisabled
	reenabled.Enabled = true
	if err := repo.WriteWarmupTask(ctx, "default", reenabled, ts+10000); err != nil {
		t.Fatal(err)
	}
	vReenabled, err := repo.ReadWarmupTask(ctx, "default", taskA.ID)
	if err != nil || vReenabled == nil || vReenabled.Version != v1.Version {
		t.Fatalf("pure re-enable must keep schedule generation: before=%d after=%+v err=%v", v1.Version, vReenabled, err)
	}
	// A -> B -> A at the exact same timestamp strictly advances Version twice.
	taskB := *vRename
	taskB.Provider = "claude"
	taskB.AuthIndex = "claude-b"
	taskB.Account = "b.json"
	if err := repo.WriteWarmupTask(ctx, "default", taskB, ts); err != nil {
		t.Fatal(err)
	}
	vB, err := repo.ReadWarmupTask(ctx, "default", taskA.ID)
	if err != nil || vB == nil || vB.Version <= v1.Version {
		t.Fatalf("retarget A->B must advance version: v1=%d vB=%+v err=%v", v1.Version, vB, err)
	}
	if err := repo.WriteWarmupTask(ctx, "default", taskA, ts); err != nil {
		t.Fatal(err)
	}
	vA2, err := repo.ReadWarmupTask(ctx, "default", taskA.ID)
	if err != nil || vA2 == nil || vA2.Version <= vB.Version {
		t.Fatalf("retarget B->A must strictly advance version beyond B: vB=%d vA2=%+v err=%v", vB.Version, vA2, err)
	}
}

func TestSaveQuotaSnapshotOwnerSwitchMidCycleExcludesPriorOwnerUsage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := usageTestRepository(t)

	const hour = int64(time.Hour / time.Millisecond)
	start := time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC).UnixMilli()
	reset := start + 5*hour
	obsA := start + 1*hour
	obsB := start + 3*hour
	p5 := 5.0
	usedA, usedB := 50.0, 10.0

	// Owner A logs 100 requests before obsA.
	if _, err := repo.SQL().ExecContext(ctx, `
		INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, model, timestamp_ms, created_at_ms, input_tokens, output_tokens, total_tokens, cost_nanos)
		VALUES ('default', 'owner-a-ev', 'group', 'auth-swap', 'gpt-5', ?, ?, 8000, 2000, 10000, 500000)`,
		start+30*int64(time.Minute/time.Millisecond), start+30*int64(time.Minute/time.Millisecond),
	); err != nil {
		t.Fatal(err)
	}
	winA, _ := json.Marshal([]quota.QuotaWindow{
		{ID: "five_hour", Kind: "five_hour", Scope: "standard", PeriodHours: &p5, UsedPercent: &usedA, ResetAtMS: &reset, ResetAccuracy: "exact"},
	})
	if err := repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{
		ID: "snap-owner-a", AuthIndex: "auth-swap", Provider: "codex", Status: "healthy",
		OwnerFingerprint: "owner-a-fp", WindowsJSON: string(winA), ObservedAtMS: obsA, CreatedAtMS: obsA,
	}); err != nil {
		t.Fatal(err)
	}

	// Owner B replaces Owner A on the same auth_index and cycle reset_at_ms, and sends 1 request after obsA.
	if _, err := repo.SQL().ExecContext(ctx, `
		INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, model, timestamp_ms, created_at_ms, input_tokens, output_tokens, total_tokens, cost_nanos)
		VALUES ('default', 'owner-b-ev', 'group', 'auth-swap', 'gpt-5', ?, ?, 800, 200, 1000, 50000)`,
		start+2*hour, start+2*hour,
	); err != nil {
		t.Fatal(err)
	}
	winB, _ := json.Marshal([]quota.QuotaWindow{
		{ID: "five_hour", Kind: "five_hour", Scope: "standard", PeriodHours: &p5, UsedPercent: &usedB, ResetAtMS: &reset, ResetAccuracy: "exact"},
	})
	if err := repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{
		ID: "snap-owner-b", AuthIndex: "auth-swap", Provider: "codex", Status: "healthy",
		OwnerFingerprint: "owner-b-fp", WindowsJSON: string(winB), ObservedAtMS: obsB, CreatedAtMS: obsB,
	}); err != nil {
		t.Fatal(err)
	}

	cycles, err := repo.LoadCapacityCycles(ctx, "auth-swap")
	if err != nil {
		t.Fatal(err)
	}
	list := cycles["codex|five_hour|standard|"]
	if len(list) != 1 || list[0].OwnerFingerprint != "owner-b-fp" || len(list[0].Points) != 1 {
		t.Fatalf("cycles after owner switch = %+v, want 1 cycle owned by owner-b-fp with 1 point", list)
	}
	if list[0].Points[0].Requests != 1 || list[0].Points[0].Tokens != 1000 {
		t.Fatalf("owner B's first calibration point contaminated by owner A: got reqs=%d tokens=%d, want 1 and 1000", list[0].Points[0].Requests, list[0].Points[0].Tokens)
	}

	// Late-arriving usage from Owner A (finished before obsA, inserted after Owner B's
	// watermark) must remain excluded during both read-time and write-time reconciliation.
	if _, err := repo.SQL().ExecContext(ctx, `
		INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, model, timestamp_ms, created_at_ms, input_tokens, output_tokens, total_tokens, cost_nanos)
		VALUES ('default', 'owner-a-late-ev', 'group', 'auth-swap', 'gpt-5', ?, ?, 8000, 2000, 10000, 500000)`,
		start+40*int64(time.Minute/time.Millisecond), obsB+10*int64(time.Minute/time.Millisecond),
	); err != nil {
		t.Fatal(err)
	}
	winBRef := quota.QuotaWindow{ID: "five_hour", Kind: "five_hour", Scope: "standard", PeriodHours: &p5, UsedPercent: &usedB, ResetAtMS: &reset, ResetAccuracy: "exact"}
	reconciled := repo.ReconcileLiveCycleForRead(ctx, "auth-swap", winBRef, nil, obsB, list)
	if len(reconciled) != 1 || reconciled[0].Points[0].Requests != 1 || reconciled[0].Points[0].Tokens != 1000 {
		t.Fatalf("read-time late reconciliation leaked owner A usage into owner B: %+v", reconciled)
	}
	obsB2 := obsB + 15*int64(time.Minute/time.Millisecond)
	if err := repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{
		ID: "snap-owner-b-2", AuthIndex: "auth-swap", Provider: "codex", Status: "healthy",
		OwnerFingerprint: "owner-b-fp", WindowsJSON: string(winB), ObservedAtMS: obsB2, CreatedAtMS: obsB2,
	}); err != nil {
		t.Fatal(err)
	}
	cyclesAfterLate, err := repo.LoadCapacityCycles(ctx, "auth-swap")
	if err != nil {
		t.Fatal(err)
	}
	listAfterLate := cyclesAfterLate["codex|five_hour|standard|"]
	if len(listAfterLate) != 1 || listAfterLate[0].Points[0].Requests != 1 || listAfterLate[0].Points[0].Tokens != 1000 {
		t.Fatalf("write-time late reconciliation leaked owner A usage into owner B: %+v", listAfterLate)
	}

	// After 51 additional owner-B snapshots prune every owner-A snapshot from
	// quota_snapshots, owner B's persisted owner_cutoff_ms must still exclude a
	// newly arriving late usage event from owner A.
	for i := range 51 {
		obs := obsB2 + int64(i+1)*1000
		if err := repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{
			ID: fmt.Sprintf("snap-owner-b-prune-%d", i), AuthIndex: "auth-swap", Provider: "codex", Status: "healthy",
			OwnerFingerprint: "owner-b-fp", WindowsJSON: string(winB), ObservedAtMS: obs, CreatedAtMS: obs,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := repo.SQL().ExecContext(ctx, `
		INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, model, timestamp_ms, created_at_ms, input_tokens, output_tokens, total_tokens, cost_nanos)
		VALUES ('default', 'owner-a-post-prune-late', 'group', 'auth-swap', 'gpt-5', ?, ?, 8000, 2000, 10000, 500000)`,
		start+45*int64(time.Minute/time.Millisecond), obsB2+100_000,
	); err != nil {
		t.Fatal(err)
	}
	cyclesPostPrune, err := repo.LoadCapacityCycles(ctx, "auth-swap")
	if err != nil {
		t.Fatal(err)
	}
	listPostPrune := cyclesPostPrune["codex|five_hour|standard|"]
	if len(listPostPrune) != 1 || listPostPrune[0].OwnerCutoffMS != obsA {
		t.Fatalf("persisted owner_cutoff_ms = %+v, want %d", listPostPrune, obsA)
	}
	reconciledPostPrune := repo.ReconcileLiveCycleForRead(ctx, "auth-swap", winBRef, nil, obsB2+51_000, listPostPrune)
	if len(reconciledPostPrune) != 1 || reconciledPostPrune[0].Points[0].Requests != 1 || reconciledPostPrune[0].Points[0].Tokens != 1000 {
		t.Fatalf("post-prune read reconciliation leaked owner A usage: %+v", reconciledPostPrune)
	}
	if cutoff := repo.OwnerCutoffMS(ctx, "auth-swap", "owner-b-fp", listPostPrune); cutoff != obsA {
		t.Fatalf("OwnerCutoffMS after snapshot pruning = %d, want %d", cutoff, obsA)
	}
}

func TestQuotaCapacityTerminalUsageAndLegacyOwnerProvenance(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := usageTestRepository(t)

	const hour = int64(time.Hour / time.Millisecond)
	start := time.Date(2026, 10, 23, 0, 0, 0, 0, time.UTC).UnixMilli()
	reset := start + 5*hour
	p5 := 5.0
	used20 := 20.0
	winJSON, _ := json.Marshal([]quota.QuotaWindow{
		{ID: "five_hour", Kind: "five_hour", Scope: "standard", PeriodHours: &p5, UsedPercent: &used20, ResetAtMS: &reset, ResetAccuracy: "exact"},
	})

	// 1. Flat observation after additional traffic persists terminal counters without mutating the 20% anchor point.
	if _, err := repo.SQL().ExecContext(ctx, `
		INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, model, timestamp_ms, created_at_ms, total_tokens, cost_nanos)
		VALUES ('default', 'term-1', 'group', 'auth-term', 'gpt-5', ?, ?, 200000, 2000000000)`,
		start+30*int64(time.Minute/time.Millisecond), start+30*int64(time.Minute/time.Millisecond),
	); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{
		ID: "term-snap-1", AuthIndex: "auth-term", Provider: "codex", Status: "healthy",
		OwnerFingerprint: "owner-t", WindowsJSON: string(winJSON), ObservedAtMS: start + hour, CreatedAtMS: start + hour,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().ExecContext(ctx, `
		INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, model, timestamp_ms, created_at_ms, total_tokens, cost_nanos)
		VALUES ('default', 'term-2', 'group', 'auth-term', 'gpt-5', ?, ?, 40000, 400000000)`,
		start+2*hour, start+2*hour,
	); err != nil {
		t.Fatal(err)
	}
	flatObs := reset - 5*int64(time.Minute/time.Millisecond)
	if err := repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{
		ID: "term-snap-2", AuthIndex: "auth-term", Provider: "codex", Status: "healthy",
		OwnerFingerprint: "owner-t", WindowsJSON: string(winJSON), ObservedAtMS: flatObs, CreatedAtMS: flatObs,
	}); err != nil {
		t.Fatal(err)
	}
	cycles, err := repo.LoadCapacityCycles(ctx, "auth-term")
	if err != nil {
		t.Fatal(err)
	}
	termList := cycles["codex|five_hour|standard|"]
	if len(termList) != 1 || len(termList[0].Points) != 1 || termList[0].Points[0].CostNanos != 2_000_000_000 {
		t.Fatalf("anchor point mutated unexpectedly: %+v", termList)
	}
	if termList[0].TerminalPoint == nil || termList[0].TerminalPoint.CostNanos != 2_400_000_000 || termList[0].TerminalPoint.Requests != 2 {
		t.Fatalf("terminal point = %+v, want $2.40 / 2 req", termList[0].TerminalPoint)
	}
	archived := quota.BuildCycleLedger(termList[0], nil, reset+hour, nil)
	if archived.Usage.CostNanos != 2_400_000_000 || archived.Wasted == nil || archived.Wasted.CostNanos == nil || *archived.Wasted.CostNanos != 7_600_000_000 {
		t.Fatalf("archived ledger lost terminal usage: usage=%+v wasted=%+v", archived.Usage, archived.Wasted)
	}

	// 1b. Pruning tail usage_events shorter than the cycle must still extend
	//     terminal counters and subsequent percentage checkpoints incrementally.
	if _, err := repo.SQL().ExecContext(ctx, `DELETE FROM usage_events WHERE event_key = 'term-2'`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().ExecContext(ctx, `
		INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, model, timestamp_ms, created_at_ms, total_tokens, cost_nanos)
		VALUES ('default', 'term-3', 'group', 'auth-term', 'gpt-5', ?, ?, 20000, 200000000)`,
		flatObs+60_000, flatObs+60_000,
	); err != nil {
		t.Fatal(err)
	}
	flatObs2 := flatObs + 2*60_000
	if err := repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{
		ID: "term-snap-3", AuthIndex: "auth-term", Provider: "codex", Status: "healthy",
		OwnerFingerprint: "owner-t", WindowsJSON: string(winJSON), ObservedAtMS: flatObs2, CreatedAtMS: flatObs2,
	}); err != nil {
		t.Fatal(err)
	}
	cyclesExt, err := repo.LoadCapacityCycles(ctx, "auth-term")
	if err != nil {
		t.Fatal(err)
	}
	extList := cyclesExt["codex|five_hour|standard|"]
	if len(extList) != 1 || extList[0].TerminalPoint == nil || extList[0].TerminalPoint.Requests != 3 || extList[0].TerminalPoint.CostNanos != 2_600_000_000 {
		t.Fatalf("incremental terminal extension after pruning = %+v, want 3 req / $2.60", extList)
	}
	// Shared 1% reset threshold: 100% -> 98.5% clears exhaustion.
	if quota.CycleSegmentExhausted([]quota.CalibrationPoint{{UsedPercent: 100}, {UsedPercent: 98.5}}) {
		t.Fatalf("100%% -> 98.5%% drop (>1%%) must clear segment exhaustion")
	}
	// Owner cutoff inside the 15-minute latency lookback excludes a prior-owner
	// request that started before the cutoff and completed after cycleStartMS.
	lookbackStart := start + 5*hour
	lookbackCutoff := lookbackStart - 5*int64(time.Minute/time.Millisecond)
	if _, err := repo.SQL().ExecContext(ctx, `
		INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, model, timestamp_ms, latency_ms, created_at_ms, total_tokens, cost_nanos)
		VALUES ('default', 'pre-cutoff-slow', 'group', 'auth-lookback', 'gpt-5', ?, ?, ?, 1000, 10000),
		       ('default', 'post-cutoff-req', 'group', 'auth-lookback', 'gpt-5', ?, ?, ?, 500, 5000)`,
		lookbackStart-10*int64(time.Minute/time.Millisecond), 11*int64(time.Minute/time.Millisecond), lookbackStart+60_000,
		lookbackStart+2*int64(time.Minute/time.Millisecond), 1000, lookbackStart+2*int64(time.Minute/time.Millisecond),
	); err != nil {
		t.Fatal(err)
	}
	lbWin := quota.QuotaWindow{ID: "five_hour", Scope: "standard"}
	lbUsage, lbReason, err := repo.QueryCapacityUsageWithOwnerCutoff(ctx, "auth-lookback", lbWin, lookbackStart, lookbackStart, lookbackStart+hour, lookbackCutoff)
	if err != nil || lbReason != "" || lbUsage.Requests != 1 || lbUsage.Tokens != 500 {
		t.Fatalf("lookback owner cutoff leaked prior-owner request: usage=%+v reason=%q err=%v", lbUsage, lbReason, err)
	}

	// 2. Legacy pre-migration cycle with empty owner_fingerprint resolves provenance from
	//    retained snapshots (rejecting replacement owner B) while truly unknown rows stay empty.
	legacyResetKnown := start - 5*hour
	legacyResetUnknown := start - 10*hour
	key := "codex|five_hour|standard|"
	for _, row := range []struct {
		resetAt int64
		obsAt   int64
	}{{legacyResetKnown, legacyResetKnown - hour}, {legacyResetUnknown, legacyResetUnknown - hour}} {
		ptsJSON := fmt.Sprintf(`[{"at":%d,"used":40,"requests":4,"priced":4,"tokens":400000,"cost_nanos":4000000000}]`, row.obsAt)
		if _, err := repo.SQL().ExecContext(ctx, `
			INSERT INTO quota_capacity_cycles (auth_index, window_key, cycle_reset_at_ms, period_hours, plan_type, plan_tier, owner_fingerprint, last_observed_at_ms, points_json, updated_at_ms)
			VALUES ('auth-prov', ?, ?, 5, 'pro', 'elite', '', 0, ?, ?)`,
			key, row.resetAt, ptsJSON, row.obsAt,
		); err != nil {
			t.Fatal(err)
		}
	}
	knownWinJSON, _ := json.Marshal([]quota.QuotaWindow{
		{ID: "five_hour", Kind: "five_hour", Scope: "standard", PeriodHours: &p5, UsedPercent: new(float64(40)), ResetAtMS: &legacyResetKnown, ResetAccuracy: "exact"},
	})
	if _, err := repo.SQL().ExecContext(ctx, `
		INSERT INTO quota_snapshots (id, auth_index, provider, status, plan_type, plan_tier, plan_json, windows_json, owner_fingerprint, observed_at_ms, created_at_ms)
		VALUES ('prov-snap-a', 'auth-prov', 'codex', 'healthy', 'pro', 'elite', '', ?, 'owner-a-fp', ?, ?)`,
		string(knownWinJSON), legacyResetKnown-hour, legacyResetKnown-hour,
	); err != nil {
		t.Fatal(err)
	}
	provCycles, err := repo.LoadCapacityCycles(ctx, "auth-prov")
	if err != nil {
		t.Fatal(err)
	}
	provList := provCycles[key]
	if len(provList) != 2 || provList[0].OwnerFingerprint != "owner-a-fp" || provList[1].OwnerFingerprint != "" {
		t.Fatalf("legacy provenance resolution = %+v, want [owner-a-fp, '']", provList)
	}
	if filtered := quota.FilterCyclesByOwner(provList, "owner-b-fp"); len(filtered) != 1 || filtered[0].CycleResetAtMS != legacyResetUnknown {
		t.Fatalf("owner B must exclude owner A's resolved legacy cycle while keeping unknown legacy rows: %+v", filtered)
	}
	// Once owner B writes a new snapshot, owner A's legacy cycle fingerprint is
	// persisted on the row so even deleting A's snapshot keeps owner A isolated.
	if err := repo.SaveQuotaSnapshot(ctx, QuotaSnapshotRecord{
		ID: "prov-snap-b", AuthIndex: "auth-prov", Provider: "codex", Status: "healthy",
		OwnerFingerprint: "owner-b-fp", WindowsJSON: string(winJSON), ObservedAtMS: start + hour, CreatedAtMS: start + hour,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().ExecContext(ctx, `DELETE FROM quota_snapshots WHERE id = 'prov-snap-a'`); err != nil {
		t.Fatal(err)
	}
	provCyclesAfter, err := repo.LoadCapacityCycles(ctx, "auth-prov")
	if err != nil {
		t.Fatal(err)
	}
	if filtered := quota.FilterCyclesByOwner(provCyclesAfter[key], "owner-b-fp"); len(filtered) != 2 || filtered[0].CycleResetAtMS != reset || filtered[1].CycleResetAtMS != legacyResetUnknown {
		t.Fatalf("backfilled legacy owner A cycle leaked after snapshot removal: %+v", filtered)
	}
}
