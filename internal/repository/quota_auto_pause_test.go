package repository

import (
	"context"
	"testing"
)

func TestQuotaAutoPauseRepositoryLifecycleAndMigration078(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, "file:mig078_quota_auto_pauses?mode=memory&cache=shared", withMigrationsUntil(77))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	db.migrateUntil = 0
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("Migrate(078) failed: %v", err)
	}

	repo := New(db)
	pausedAt := int64(1_700_000_000_000)
	resetAt := pausedAt + 3_600_000
	recoverAt := resetAt + 60_000

	rec := QuotaAutoPauseRecord{
		AuthIndex:        "codex-1",
		FileName:         "codex-1.json",
		Provider:         "codex",
		AccountID:        "acct-1",
		ReasonWindow:     "five_hour",
		UsedPercent:      92,
		ThresholdPercent: 90,
		PausedAtMS:       &pausedAt,
		ResetAtMS:        resetAt,
		RecoverAtMS:      recoverAt,
		UpdatedAtMS:      pausedAt,
	}
	if err := repo.SaveQuotaAutoPause(ctx, rec); err != nil {
		t.Fatal(err)
	}

	hasActive, err := repo.HasActiveQuotaAutoPauses(ctx)
	if err != nil || !hasActive {
		t.Fatalf("HasActiveQuotaAutoPauses = %v, err=%v", hasActive, err)
	}

	activeMap, err := repo.BatchActiveQuotaAutoPauses(ctx, []string{"codex-1", "missing"})
	if err != nil || len(activeMap) != 1 || !activeMap["codex-1"].IsActivePause() {
		t.Fatalf("BatchActiveQuotaAutoPauses = %+v err=%v", activeMap, err)
	}

	dueBefore, err := repo.ListDueQuotaAutoPauses(ctx, recoverAt-1)
	if err != nil || len(dueBefore) != 0 {
		t.Fatalf("ListDueQuotaAutoPauses before = %+v err=%v", dueBefore, err)
	}
	dueAt, err := repo.ListDueQuotaAutoPauses(ctx, recoverAt)
	if err != nil || len(dueAt) != 1 || dueAt[0].AuthIndex != "codex-1" {
		t.Fatalf("ListDueQuotaAutoPauses at = %+v err=%v", dueAt, err)
	}

	// Suppressing early resume clears paused_at_ms and records suppressed_until_ms = reset_at_ms.
	if err := repo.SuppressActiveQuotaAutoPause(ctx, "codex-1", pausedAt+1000); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetQuotaAutoPause(ctx, "codex-1")
	if err != nil || got == nil || got.IsActivePause() || got.SuppressedUntilMS == nil || *got.SuppressedUntilMS != resetAt {
		t.Fatalf("suppressed record = %+v err=%v", got, err)
	}
	hasActive, err = repo.HasActiveQuotaAutoPauses(ctx)
	if err != nil || hasActive {
		t.Fatalf("expected no active pauses after suppression, got %v err=%v", hasActive, err)
	}

	// Expired suppression prune removes rows whose reset cycle passed.
	if err := repo.PruneExpiredQuotaAutoPauseSuppressions(ctx, resetAt); err != nil {
		t.Fatal(err)
	}
	got, err = repo.GetQuotaAutoPause(ctx, "codex-1")
	if err != nil || got != nil {
		t.Fatalf("expected pruned record nil, got %+v err=%v", got, err)
	}

	// DeleteQuotaAutoPauseIfPausedAt deletes only the exact paused_at_ms row.
	if err := repo.SaveQuotaAutoPause(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteQuotaAutoPauseIfPausedAt(ctx, "codex-1", pausedAt+999); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetQuotaAutoPause(ctx, "codex-1"); got == nil || !got.IsActivePause() {
		t.Fatalf("mismatched paused_at_ms must not delete row, got %+v", got)
	}
	if err := repo.DeleteQuotaAutoPauseIfPausedAt(ctx, "codex-1", pausedAt); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetQuotaAutoPause(ctx, "codex-1"); got != nil {
		t.Fatalf("matching paused_at_ms should delete row, got %+v", got)
	}
}
