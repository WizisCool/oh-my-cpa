package repository

import (
	"context"
	"testing"
)

func TestQuotaAutoPauseRepositoryLifecycle(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, "file:quota_auto_pause_upgrade?mode=memory&cache=shared", withMigrationsUntil(78))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	pausedAt := int64(1_700_000_000_000)
	resetAt := pausedAt + 3_600_000
	recoverAt := resetAt + 60_000
	if _, err := db.SQL.ExecContext(ctx, `INSERT INTO quota_auto_pauses
		(auth_index, paused_at_ms, reset_at_ms, recover_at_ms, updated_at_ms)
		VALUES ('existing', ?, ?, ?, ?)`, pausedAt, resetAt, recoverAt, pausedAt); err != nil {
		t.Fatal(err)
	}
	db.migrateUntil = 0
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("upgrade quota auto-pause schema: %v", err)
	}
	repo := New(db)
	if existing, err := repo.GetQuotaAutoPause(ctx, "existing"); err != nil || existing == nil ||
		!existing.IsActivePause() || existing.PendingVerify || existing.RecoverAtMS != recoverAt {
		t.Fatalf("migration did not preserve active ownership: %+v, %v", existing, err)
	}
	if err := repo.DeleteQuotaAutoPause(ctx, "existing"); err != nil {
		t.Fatal(err)
	}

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

	// PendingVerify pauses remain tracked until confirmed, and are withheld from due listing.
	tentative := rec
	tentative.PendingVerify = true
	if err := repo.SaveQuotaAutoPause(ctx, tentative); err != nil {
		t.Fatal(err)
	}
	if dueTentative, err := repo.ListDueQuotaAutoPauses(ctx, recoverAt); err != nil || len(dueTentative) != 0 {
		t.Fatalf("pending_verify row must not appear in ListDueQuotaAutoPauses, got %+v err=%v", dueTentative, err)
	}
	if pendingList, err := repo.ListPendingVerifyQuotaAutoPauses(ctx); err != nil || len(pendingList) != 1 {
		t.Fatalf("ListPendingVerifyQuotaAutoPauses = %+v err=%v", pendingList, err)
	}
	if err := repo.ConfirmQuotaAutoPause(ctx, "codex-1", pausedAt, pausedAt+500); err != nil {
		t.Fatal(err)
	}
	if dueConfirmed, err := repo.ListDueQuotaAutoPauses(ctx, recoverAt); err != nil || len(dueConfirmed) != 1 {
		t.Fatalf("confirmed pause should appear in ListDueQuotaAutoPauses, got %+v err=%v", dueConfirmed, err)
	}

	// Durable manual-disable intent removes row from active/due lists and survives failed deletes.
	if changed, err := repo.MarkQuotaAutoPauseManualDisablePending(ctx, "codex-1", pausedAt+1000); err != nil || !changed {
		t.Fatalf("persist manual disable intent: changed=%v err=%v", changed, err)
	}
	if dueAfterIntent, err := repo.ListDueQuotaAutoPauses(ctx, recoverAt); err != nil || len(dueAfterIntent) != 0 {
		t.Fatalf("manual disable intent must exclude row from due resumes, got %+v err=%v", dueAfterIntent, err)
	}
	if got, _ := repo.GetQuotaAutoPause(ctx, "codex-1"); got == nil || got.IsActivePause() || got.ManualDisablePendingAtMS == nil {
		t.Fatalf("expected non-active record with manual_disable_pending_at_ms, got %+v", got)
	}
	if err := repo.ClearQuotaAutoPauseManualDisablePending(ctx, "codex-1", pausedAt+1000); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetQuotaAutoPause(ctx, "codex-1"); got == nil || !got.IsActivePause() || got.ManualDisablePendingAtMS != nil {
		t.Fatalf("expected active pause restored after clearing pending manual disable, got %+v", got)
	}
}
