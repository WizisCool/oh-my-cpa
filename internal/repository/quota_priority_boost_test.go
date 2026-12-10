package repository

import (
	"context"
	"testing"
)

func TestQuotaPriorityBoostLifecycle(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, "file:quota_priority_boost_lifecycle?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)

	hasActive, err := repo.HasActiveQuotaPriorityBoosts(ctx)
	if err != nil || hasActive {
		t.Fatalf("initial HasActiveQuotaPriorityBoosts = %v, %v; want false, nil", hasActive, err)
	}

	boostedAt := int64(1_000_000)
	resetAt := int64(2_000_000)
	rec := QuotaPriorityBoostRecord{
		AuthIndex:        "codex-1",
		FileName:         "codex-1.json",
		Provider:         "codex",
		AccountID:        "sha256:abc",
		OriginalPriority: 0,
		BoostedPriority:  10,
		ResetAtMS:        resetAt,
		BoostedAtMS:      &boostedAt,
		UpdatedAtMS:      boostedAt,
	}
	if err := repo.SaveQuotaPriorityBoost(ctx, rec); err != nil {
		t.Fatalf("SaveQuotaPriorityBoost: %v", err)
	}

	got, err := repo.GetQuotaPriorityBoost(ctx, "codex-1")
	if err != nil || got == nil || !got.IsActiveBoost() || got.OriginalPriority != 0 || got.BoostedPriority != 10 {
		t.Fatalf("GetQuotaPriorityBoost = %+v, err=%v", got, err)
	}

	hasActive, err = repo.HasActiveQuotaPriorityBoosts(ctx)
	if err != nil || !hasActive {
		t.Fatalf("HasActiveQuotaPriorityBoosts = %v, %v; want true, nil", hasActive, err)
	}

	batch, err := repo.BatchActiveQuotaPriorityBoosts(ctx, []string{"codex-1", "missing"})
	if err != nil || len(batch) != 1 || batch["codex-1"].BoostedPriority != 10 {
		t.Fatalf("BatchActiveQuotaPriorityBoosts = %+v, err=%v", batch, err)
	}

	// Manual override suppresses re-boosting until resetAt.
	if err := repo.SuppressActiveQuotaPriorityBoost(ctx, "codex-1", boostedAt+500); err != nil {
		t.Fatalf("SuppressActiveQuotaPriorityBoost: %v", err)
	}
	got, err = repo.GetQuotaPriorityBoost(ctx, "codex-1")
	if err != nil || got == nil || got.IsActiveBoost() || !got.IsSuppressedAt(resetAt-1) || got.IsSuppressedAt(resetAt) {
		t.Fatalf("after suppress got = %+v, err=%v", got, err)
	}
	hasActive, err = repo.HasActiveQuotaPriorityBoosts(ctx)
	if err != nil || hasActive {
		t.Fatalf("HasActiveQuotaPriorityBoosts after suppress = %v, %v; want false, nil", hasActive, err)
	}

	// Pruning before reset keeps suppression; pruning at/after reset removes it.
	if err := repo.PruneExpiredQuotaPriorityBoostSuppressions(ctx, resetAt-1); err != nil {
		t.Fatalf("prune before reset: %v", err)
	}
	if got, _ := repo.GetQuotaPriorityBoost(ctx, "codex-1"); got == nil {
		t.Fatal("suppression pruned prematurely")
	}
	if err := repo.PruneExpiredQuotaPriorityBoostSuppressions(ctx, resetAt); err != nil {
		t.Fatalf("prune at reset: %v", err)
	}
	if got, _ := repo.GetQuotaPriorityBoost(ctx, "codex-1"); got != nil {
		t.Fatalf("expected suppression pruned, got %+v", got)
	}
}
