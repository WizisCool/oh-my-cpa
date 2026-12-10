package api

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/operations"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

type quotaPriorityBoostState struct {
	mu sync.Mutex
}

func (h *Handler) loadPriorityBoostSettings(ctx context.Context) (quota.PriorityBoostSettings, error) {
	raw, isStored, err := h.repo.GetPreference(ctx, repository.PreferenceQuotaPriorityBoost)
	if err != nil {
		return quota.PriorityBoostSettings{}, err
	}
	return quota.ResolvePriorityBoostSettings(raw, isStored), nil
}

func matchesPriorityBoostIdentity(file management.AuthFile, rec repository.QuotaPriorityBoostRecord) bool {
	provider, accountID := credentialAutoPauseIdentity(file)
	if strings.TrimSpace(file.Name) != rec.FileName || strings.TrimSpace(file.AuthIndex) != rec.AuthIndex {
		return false
	}
	if provider != rec.Provider {
		return false
	}
	return rec.AccountID == "" || accountID == rec.AccountID
}

func projectRoutingPriorityBoost(file management.AuthFile, rec repository.QuotaPriorityBoostRecord, hasRec bool) *operations.RoutingPriorityBoost {
	if !hasRec || !rec.IsActiveBoost() || !matchesPriorityBoostIdentity(file, rec) || file.Priority != rec.BoostedPriority {
		return nil
	}
	return &operations.RoutingPriorityBoost{
		OriginalPriority: rec.OriginalPriority,
		BoostedPriority:  rec.BoostedPriority,
		ResetAtMS:        rec.ResetAtMS,
		BoostedAtMS:      *rec.BoostedAtMS,
	}
}

// yieldPriorityBoost hands a manually edited priority to the operator until the weekly reset.
func (h *Handler) yieldPriorityBoost(ctx context.Context, authIndex string) {
	if err := h.repo.SuppressActiveQuotaPriorityBoost(ctx, authIndex, h.now().UnixMilli()); err != nil {
		h.logger.Warn("failed to suppress quota priority boost after manual edit", "auth_index", authIndex, "error", err.Error())
	}
}

func priorityBoostResetAt(file management.AuthFile, snapshots map[string]repository.QuotaSnapshotRecord, settings quota.PriorityBoostSettings, nowMS int64) (int64, bool) {
	if file.Disabled || file.Unavailable || file.RuntimeOnly || !quota.CapabilitiesForFile(file).AutoPauseSupported {
		return 0, false
	}
	authIndex := strings.TrimSpace(file.AuthIndex)
	snapshot, hasSnapshot := snapshots[authIndex]
	if !hasSnapshot || (snapshot.OwnerFingerprint != "" && snapshot.OwnerFingerprint != headerCredentialIdentity(file)) {
		return 0, false
	}
	return quota.PriorityBoostResetAt(settings, normalizedQuotaFromSnapshot(authIndex, snapshot).Windows, nowMS)
}

// reconcilePriorityBoostsInRound restores, adjusts or applies weekly-expiry boosts.
// A live priority that differs from the one OMC wrote is an operator's edit: OMC
// yields to it until the weekly window resets.
func (h *Handler) reconcilePriorityBoostsInRound(
	ctx context.Context,
	client *management.Client,
	filesByIndex map[string]management.AuthFile,
	claims map[string]int,
	snapshots map[string]repository.QuotaSnapshotRecord,
	settings quota.PriorityBoostSettings,
	nowMS int64,
) (boosted, restored int) {
	if h.repo == nil || client == nil || h.cfg.IsDemoMode {
		return 0, 0
	}
	h.quotaPriorityBoost.mu.Lock()
	defer h.quotaPriorityBoost.mu.Unlock()

	if err := h.repo.PruneExpiredQuotaPriorityBoostSuppressions(ctx, nowMS); err != nil {
		h.logger.Warn("failed to prune expired priority boost suppressions", "error", err.Error())
	}
	existing, err := h.repo.ListQuotaPriorityBoosts(ctx)
	if err != nil {
		h.logger.Warn("failed to list quota priority boosts", "error", err.Error())
		return 0, 0
	}
	recordsByIndex := make(map[string]repository.QuotaPriorityBoostRecord, len(existing))
	for _, rec := range existing {
		recordsByIndex[rec.AuthIndex] = rec
	}

	for _, rec := range existing {
		if ctx.Err() != nil {
			break
		}
		if !rec.IsActiveBoost() {
			continue
		}
		file, exists := filesByIndex[rec.AuthIndex]
		if !exists {
			_ = h.repo.DeleteQuotaPriorityBoost(ctx, rec.AuthIndex)
			delete(recordsByIndex, rec.AuthIndex)
			continue
		}
		if claims[rec.AuthIndex] != 1 {
			continue
		}
		isSameCredential := matchesPriorityBoostIdentity(file, rec)
		if !isSameCredential {
			if err := h.recordBackgroundAuditStrict(ctx, "quota.priority_boost.identity_mismatch", "auth_file", rec.AuthIndex, "failure", map[string]any{
				"file_name":         rec.FileName,
				"provider":          rec.Provider,
				"original_priority": rec.OriginalPriority,
				"boosted_priority":  rec.BoostedPriority,
			}); err != nil {
				continue
			}
		}
		if !isSameCredential || file.RuntimeOnly {
			_ = h.repo.DeleteQuotaPriorityBoost(ctx, rec.AuthIndex)
			delete(recordsByIndex, rec.AuthIndex)
			continue
		}
		if file.Priority != rec.BoostedPriority {
			h.yieldPriorityBoost(ctx, rec.AuthIndex)
			continue
		}

		resetAtMS, isEligible := priorityBoostResetAt(file, snapshots, settings, nowMS)
		if !isEligible {
			if h.restorePriorityBoost(ctx, client, file, rec) {
				delete(recordsByIndex, rec.AuthIndex)
				restored++
			}
			continue
		}
		desiredPriority := quota.ComputeBoostedPriority(rec.OriginalPriority, settings.PriorityDelta)
		if desiredPriority != rec.BoostedPriority {
			updated := rec
			updated.BoostedPriority = desiredPriority
			updated.ResetAtMS = resetAtMS
			updated.UpdatedAtMS = nowMS
			if h.applyPriorityBoost(ctx, client, file, updated, &rec) {
				recordsByIndex[rec.AuthIndex] = updated
				boosted++
			}
		} else if resetAtMS != rec.ResetAtMS {
			rec.ResetAtMS = resetAtMS
			rec.UpdatedAtMS = nowMS
			if err := h.repo.SaveQuotaPriorityBoost(ctx, rec); err == nil {
				recordsByIndex[rec.AuthIndex] = rec
			}
		}
	}

	if settings.Enabled {
		authIndexes := make([]string, 0, len(filesByIndex))
		for authIndex := range filesByIndex {
			authIndexes = append(authIndexes, authIndex)
		}
		slices.Sort(authIndexes)
		for _, authIndex := range authIndexes {
			if ctx.Err() != nil {
				break
			}
			if claims[authIndex] != 1 {
				continue
			}
			if _, hasRecord := recordsByIndex[authIndex]; hasRecord {
				continue
			}
			file := filesByIndex[authIndex]
			resetAtMS, isEligible := priorityBoostResetAt(file, snapshots, settings, nowMS)
			if !isEligible {
				continue
			}
			desiredPriority := quota.ComputeBoostedPriority(file.Priority, settings.PriorityDelta)
			if desiredPriority == file.Priority {
				continue
			}
			provider, accountID := credentialAutoPauseIdentity(file)
			boostedAtMS := nowMS
			rec := repository.QuotaPriorityBoostRecord{
				AuthIndex:        authIndex,
				FileName:         strings.TrimSpace(file.Name),
				Provider:         provider,
				AccountID:        accountID,
				OriginalPriority: file.Priority,
				BoostedPriority:  desiredPriority,
				ResetAtMS:        resetAtMS,
				BoostedAtMS:      &boostedAtMS,
				UpdatedAtMS:      nowMS,
			}
			if h.applyPriorityBoost(ctx, client, file, rec, nil) {
				boosted++
			}
		}
	}

	if boosted > 0 || restored > 0 {
		h.publishStateSync("management-routing", "management-auth-files", "management-quota")
	}
	return boosted, restored
}

// liveBoostFile re-reads CPA inside the provider write gate, since the round's listing
// may predate an operator's edit.
func (h *Handler) liveBoostFile(ctx context.Context, client *management.Client, rec repository.QuotaPriorityBoostRecord) (management.AuthFile, bool) {
	listing, err := client.AuthFiles(ctx)
	if err != nil {
		return management.AuthFile{}, false
	}
	filesByIndex, claims := indexAuthFilesByAuthIndex(listing.Files)
	file, exists := filesByIndex[rec.AuthIndex]
	if !exists || claims[rec.AuthIndex] != 1 || !matchesPriorityBoostIdentity(file, rec) {
		return management.AuthFile{}, false
	}
	return file, true
}

func (h *Handler) livePriorityIs(ctx context.Context, client *management.Client, rec repository.QuotaPriorityBoostRecord, priority int) bool {
	file, exists := h.liveBoostFile(ctx, client, rec)
	return exists && file.Priority == priority
}

// storedBoostIs re-reads the record inside the provider write gate, since an operator's
// edit may have suppressed it while the round waited for the gate.
func (h *Handler) storedBoostIs(ctx context.Context, authIndex string, expected *repository.QuotaPriorityBoostRecord) bool {
	stored, err := h.repo.GetQuotaPriorityBoost(ctx, authIndex)
	if err != nil {
		return false
	}
	if expected == nil {
		return stored == nil
	}
	return stored != nil && stored.IsActiveBoost() &&
		stored.OriginalPriority == expected.OriginalPriority && stored.BoostedPriority == expected.BoostedPriority
}

// writeBoostPriority reports success when CPA holds priority afterwards, even if the
// write itself returned an error.
func (h *Handler) writeBoostPriority(ctx context.Context, client *management.Client, file management.AuthFile, rec repository.QuotaPriorityBoostRecord, priority int) error {
	_, err := h.applyManagementAuthFileFields(ctx, client, file.Name, rec.AuthIndex, map[string]any{"priority": priority})
	if err != nil && h.livePriorityIs(context.WithoutCancel(ctx), client, rec, priority) {
		return nil
	}
	return err
}

func (h *Handler) applyPriorityBoost(
	ctx context.Context,
	client *management.Client,
	file management.AuthFile,
	rec repository.QuotaPriorityBoostRecord,
	previous *repository.QuotaPriorityBoostRecord,
) bool {
	if err := h.providerWrites.acquire(ctx); err != nil {
		return false
	}
	defer h.providerWrites.release()
	if err := h.flushCoordinatorUnderProviderGate(ctx); err != nil {
		return false
	}
	livePriority := rec.OriginalPriority
	if previous != nil {
		livePriority = previous.BoostedPriority
	}
	if !h.storedBoostIs(ctx, rec.AuthIndex, previous) {
		return false
	}
	if live, exists := h.liveBoostFile(ctx, client, rec); !exists || live.Priority != livePriority || live.Disabled || live.Unavailable {
		return false
	}

	details := map[string]any{
		"file_name":         rec.FileName,
		"provider":          rec.Provider,
		"original_priority": rec.OriginalPriority,
		"boosted_priority":  rec.BoostedPriority,
		"reset_at_ms":       rec.ResetAtMS,
	}
	if err := h.recordBackgroundAuditStrict(ctx, "quota.priority_boost.apply", "auth_file", rec.AuthIndex, "attempt", details); err != nil {
		return false
	}
	// Saved before the write so a crash after CPA accepts it still knows the original priority.
	if err := h.repo.SaveQuotaPriorityBoost(ctx, rec); err != nil {
		_ = h.recordBackgroundAuditStrict(ctx, "quota.priority_boost.apply", "auth_file", rec.AuthIndex, "failure", map[string]any{
			"error": "state_persistence_failed",
		})
		return false
	}
	if err := h.writeBoostPriority(ctx, client, file, rec, rec.BoostedPriority); err != nil {
		cleanupCtx := context.WithoutCancel(ctx)
		// When CPA's state cannot be read, a new boost keeps its record: skipping one week's
		// boost is safer than stacking a second boost on one that did land.
		if previous != nil {
			_ = h.repo.SaveQuotaPriorityBoost(cleanupCtx, *previous)
		} else if h.livePriorityIs(cleanupCtx, client, rec, rec.OriginalPriority) {
			_ = h.repo.DeleteQuotaPriorityBoost(cleanupCtx, rec.AuthIndex)
		}
		h.recordPriorityBoostWriteFailure(cleanupCtx, "quota.priority_boost.apply", rec, err)
		return false
	}
	_ = h.recordBackgroundAuditStrict(context.WithoutCancel(ctx), "quota.priority_boost.apply", "auth_file", rec.AuthIndex, "success", details)
	return true
}

func (h *Handler) restorePriorityBoost(
	ctx context.Context,
	client *management.Client,
	file management.AuthFile,
	rec repository.QuotaPriorityBoostRecord,
) bool {
	if err := h.providerWrites.acquire(ctx); err != nil {
		return false
	}
	defer h.providerWrites.release()
	if err := h.flushCoordinatorUnderProviderGate(ctx); err != nil {
		return false
	}
	if !h.storedBoostIs(ctx, rec.AuthIndex, &rec) || !h.livePriorityIs(ctx, client, rec, rec.BoostedPriority) {
		return false
	}

	details := map[string]any{
		"file_name":         rec.FileName,
		"provider":          rec.Provider,
		"original_priority": rec.OriginalPriority,
		"boosted_priority":  rec.BoostedPriority,
	}
	if err := h.recordBackgroundAuditStrict(ctx, "quota.priority_boost.restore", "auth_file", rec.AuthIndex, "attempt", details); err != nil {
		return false
	}
	if err := h.writeBoostPriority(ctx, client, file, rec, rec.OriginalPriority); err != nil {
		h.recordPriorityBoostWriteFailure(context.WithoutCancel(ctx), "quota.priority_boost.restore", rec, err)
		return false
	}
	if err := h.repo.DeleteQuotaPriorityBoost(context.WithoutCancel(ctx), rec.AuthIndex); err != nil {
		h.logger.Warn("failed to delete restored quota priority boost record", "auth_index", rec.AuthIndex, "error", err.Error())
	}
	_ = h.recordBackgroundAuditStrict(context.WithoutCancel(ctx), "quota.priority_boost.restore", "auth_file", rec.AuthIndex, "success", details)
	return true
}

func (h *Handler) recordPriorityBoostWriteFailure(ctx context.Context, action string, rec repository.QuotaPriorityBoostRecord, err error) {
	_ = h.recordBackgroundAuditStrict(ctx, action, "auth_file", rec.AuthIndex, "failure", map[string]any{
		"file_name":         rec.FileName,
		"original_priority": rec.OriginalPriority,
		"boosted_priority":  rec.BoostedPriority,
		"status_code":       cpaErrorStatus(err),
	})
	h.logger.Warn(action+" failed", append([]any{"auth_index", rec.AuthIndex}, safeAutoPauseLogAttrs(err)...)...)
}
