package api

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

// QuotaWindowUsageDTO projects recorded usage inside one quota cycle or segment.
type QuotaWindowUsageDTO struct {
	FromMS         int64    `json:"from_ms"`
	ToMS           int64    `json:"to_ms"`
	Requests       int64    `json:"requests"`
	PricedRequests int64    `json:"priced_requests"`
	Tokens         int64    `json:"tokens"`
	PromptTokens   int64    `json:"prompt_tokens,omitempty"`
	CachedTokens   int64    `json:"cached_tokens,omitempty"`
	CacheRate      *float64 `json:"cache_rate,omitempty"`
	CostNanos      int64    `json:"cost_nanos"`
}

// QuotaCycleUnitValueDTO projects weighted API-equivalent consumption per 1% of quota.
type QuotaCycleUnitValueDTO struct {
	Requests      float64  `json:"requests"`
	Tokens        float64  `json:"tokens"`
	CostNanos     *float64 `json:"cost_nanos,omitempty"`
	IsPartialCost bool     `json:"is_partial_cost,omitempty"`
}

// QuotaCycleValueTotalsDTO projects full-window (100%) or unused-share value totals.
type QuotaCycleValueTotalsDTO struct {
	Basis         string `json:"basis,omitempty"`
	Requests      int64  `json:"requests"`
	Tokens        int64  `json:"tokens"`
	CostNanos     *int64 `json:"cost_nanos,omitempty"`
	IsPartialCost bool   `json:"is_partial_cost,omitempty"`
}

// QuotaCycleIntervalDTO projects one percentage-interval attribution row.
type QuotaCycleIntervalDTO struct {
	FromMS           int64                   `json:"from_ms"`
	ToMS             int64                   `json:"to_ms"`
	FromPercent      float64                 `json:"from_percent"`
	ToPercent        float64                 `json:"to_percent"`
	DeltaPercent     float64                 `json:"delta_percent"`
	Requests         int64                   `json:"requests"`
	PricedRequests   int64                   `json:"priced_requests"`
	Tokens           int64                   `json:"tokens"`
	CostNanos        int64                   `json:"cost_nanos"`
	PerPercent       *QuotaCycleUnitValueDTO `json:"per_percent,omitempty"`
	IsUnattributed   bool                    `json:"is_unattributed,omitempty"`
	IsCoarseJump     bool                    `json:"is_coarse_jump,omitempty"`
	IsMidCycleReset  bool                    `json:"is_mid_cycle_reset,omitempty"`
	IsFromCycleStart bool                    `json:"is_from_cycle_start,omitempty"`
}

// QuotaCycleLedgerEntryDTO is the API-owned projection of one quota cycle ledger row.
type QuotaCycleLedgerEntryDTO struct {
	FromMS              int64                     `json:"from_ms"`
	ResetAtMS           int64                     `json:"reset_at_ms"`
	PeriodHours         float64                   `json:"period_hours"`
	IsCurrent           bool                      `json:"is_current"`
	PlanType            string                    `json:"plan_type,omitempty"`
	PlanTier            string                    `json:"plan_tier,omitempty"`
	UsedPercent         float64                   `json:"used_percent"`
	UnusedPercent       float64                   `json:"unused_percent"`
	FirstObservedAtMS   int64                     `json:"first_observed_at_ms,omitempty"`
	LastObservedAtMS    int64                     `json:"last_observed_at_ms"`
	SampleCount         int                       `json:"sample_count"`
	Usage               QuotaWindowUsageDTO       `json:"usage"`
	PerPercent          *QuotaCycleUnitValueDTO   `json:"per_percent,omitempty"`
	FullValue           *QuotaCycleValueTotalsDTO `json:"full_value,omitempty"`
	Wasted              *QuotaCycleValueTotalsDTO `json:"wasted,omitempty"`
	Confidence          string                    `json:"confidence"`
	UncertaintyReasons  []string                  `json:"uncertainty_reasons,omitempty"`
	AttributedPercent   float64                   `json:"attributed_percent,omitempty"`
	UnattributedPercent float64                   `json:"unattributed_percent,omitempty"`
	Intervals           []QuotaCycleIntervalDTO   `json:"intervals,omitempty"`
}

// QuotaCycleHistorySummaryDTO is the API-owned projection of multi-cycle ledger aggregates.
type QuotaCycleHistorySummaryDTO struct {
	CompletedCycles  int      `json:"completed_cycles"`
	EstimableCycles  int      `json:"estimable_cycles"`
	AvgUsedPercent   *float64 `json:"avg_used_percent,omitempty"`
	AvgUnusedPercent *float64 `json:"avg_unused_percent,omitempty"`
	TotalUsedReqs    int64    `json:"total_used_requests"`
	TotalUsedTokens  int64    `json:"total_used_tokens"`
	TotalUsedCost    *int64   `json:"total_used_cost_nanos,omitempty"`
	TotalFullCost    *int64   `json:"total_full_cost_nanos,omitempty"`
	TotalWastedCost  *int64   `json:"total_wasted_cost_nanos,omitempty"`
	TotalWastedToks  *int64   `json:"total_wasted_tokens,omitempty"`
	HasPartialCost   bool     `json:"has_partial_cost,omitempty"`
}

// QuotaLedgerFleetSummaryDTO aggregates archived completed-cycle totals across
// observable subscription quota windows.
type QuotaLedgerFleetSummaryDTO struct {
	TotalWindows             int    `json:"total_windows"`
	CompletedWastedCostNanos *int64 `json:"completed_wasted_cost_nanos,omitempty"`
	CompletedUsedCostNanos   *int64 `json:"completed_used_cost_nanos,omitempty"`
	HasPartialCost           bool   `json:"has_partial_cost,omitempty"`
}

// QuotaLedgerFleetItemDTO summarizes one credential quota window's current cycle,
// latest completed cycle, and archived history summary for cross-subscription comparison.
type QuotaLedgerFleetItemDTO struct {
	AuthIndex           string                      `json:"auth_index"`
	Provider            string                      `json:"provider"`
	OAuthProvider       string                      `json:"oauth_provider,omitempty"`
	DisplayName         string                      `json:"display_name,omitempty"`
	AccountLabel        string                      `json:"account_label,omitempty"`
	PlanLabel           string                      `json:"plan_label,omitempty"`
	PlanType            string                      `json:"plan_type,omitempty"`
	PlanTier            string                      `json:"plan_tier,omitempty"`
	Disabled            bool                        `json:"disabled,omitempty"`
	WindowID            string                      `json:"window_id"`
	WindowLabel         string                      `json:"window_label,omitempty"`
	WindowKind          string                      `json:"window_kind,omitempty"`
	WindowScope         string                      `json:"window_scope"`
	WindowModel         string                      `json:"window_model,omitempty"`
	WindowModelFamilies []string                    `json:"window_model_families,omitempty"`
	PeriodHours         *float64                    `json:"period_hours,omitempty"`
	Current             *QuotaCycleLedgerEntryDTO   `json:"current,omitempty"`
	LatestCompleted     *QuotaCycleLedgerEntryDTO   `json:"latest_completed,omitempty"`
	HistorySummary      QuotaCycleHistorySummaryDTO `json:"history_summary"`
}

// QuotaLedgerFleetResponseDTO is the fleet-wide subscription quota value & unused-quota comparison response.
type QuotaLedgerFleetResponseDTO struct {
	AsOfMS             int64                      `json:"as_of_ms"`
	RetainedCycleLimit int                        `json:"retained_cycle_limit"`
	Summary            QuotaLedgerFleetSummaryDTO `json:"summary"`
	Items              []QuotaLedgerFleetItemDTO  `json:"items"`
}

func cloneInt64Ptr(v *int64) *int64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func cloneFloat64Ptr(v *float64) *float64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func toQuotaWindowUsageDTO(u quota.WindowUsage) QuotaWindowUsageDTO {
	return QuotaWindowUsageDTO{
		FromMS:         u.FromMS,
		ToMS:           u.ToMS,
		Requests:       u.Requests,
		PricedRequests: u.PricedRequests,
		Tokens:         u.Tokens,
		PromptTokens:   u.PromptTokens,
		CachedTokens:   u.CachedTokens,
		CacheRate:      cloneFloat64Ptr(u.CacheRate),
		CostNanos:      u.CostNanos,
	}
}

func toQuotaCycleUnitValueDTO(u *quota.CycleUnitValue) *QuotaCycleUnitValueDTO {
	if u == nil {
		return nil
	}
	return &QuotaCycleUnitValueDTO{
		Requests:      u.Requests,
		Tokens:        u.Tokens,
		CostNanos:     cloneFloat64Ptr(u.CostNanos),
		IsPartialCost: u.IsPartialCost,
	}
}

func toQuotaCycleValueTotalsDTO(v *quota.CycleValueTotals) *QuotaCycleValueTotalsDTO {
	if v == nil {
		return nil
	}
	return &QuotaCycleValueTotalsDTO{
		Basis:         v.Basis,
		Requests:      v.Requests,
		Tokens:        v.Tokens,
		CostNanos:     cloneInt64Ptr(v.CostNanos),
		IsPartialCost: v.IsPartialCost,
	}
}

func toQuotaCycleLedgerEntryDTO(e quota.CycleLedgerEntry, includeIntervals bool) QuotaCycleLedgerEntryDTO {
	dto := QuotaCycleLedgerEntryDTO{
		FromMS:              e.FromMS,
		ResetAtMS:           e.ResetAtMS,
		PeriodHours:         e.PeriodHours,
		IsCurrent:           e.IsCurrent,
		PlanType:            e.PlanType,
		PlanTier:            e.PlanTier,
		UsedPercent:         e.UsedPercent,
		UnusedPercent:       e.UnusedPercent,
		FirstObservedAtMS:   e.FirstObservedAtMS,
		LastObservedAtMS:    e.LastObservedAtMS,
		SampleCount:         e.SampleCount,
		Usage:               toQuotaWindowUsageDTO(e.Usage),
		PerPercent:          toQuotaCycleUnitValueDTO(e.PerPercent),
		FullValue:           toQuotaCycleValueTotalsDTO(e.FullValue),
		Wasted:              toQuotaCycleValueTotalsDTO(e.Wasted),
		Confidence:          e.Confidence,
		AttributedPercent:   e.AttributedPercent,
		UnattributedPercent: e.UnattributedPercent,
	}
	if len(e.UncertaintyReasons) > 0 {
		dto.UncertaintyReasons = slices.Clone(e.UncertaintyReasons)
	}
	if includeIntervals && len(e.Intervals) > 0 {
		dto.Intervals = make([]QuotaCycleIntervalDTO, len(e.Intervals))
		for i, iv := range e.Intervals {
			dto.Intervals[i] = QuotaCycleIntervalDTO{
				FromMS:           iv.FromMS,
				ToMS:             iv.ToMS,
				FromPercent:      iv.FromPercent,
				ToPercent:        iv.ToPercent,
				DeltaPercent:     iv.DeltaPercent,
				Requests:         iv.Requests,
				PricedRequests:   iv.PricedRequests,
				Tokens:           iv.Tokens,
				CostNanos:        iv.CostNanos,
				PerPercent:       toQuotaCycleUnitValueDTO(iv.PerPercent),
				IsUnattributed:   iv.IsUnattributed,
				IsCoarseJump:     iv.IsCoarseJump,
				IsMidCycleReset:  iv.IsMidCycleReset,
				IsFromCycleStart: iv.IsFromCycleStart,
			}
		}
	}
	return dto
}

func toQuotaCycleLedgerEntryDTOPtr(e *quota.CycleLedgerEntry, includeIntervals bool) *QuotaCycleLedgerEntryDTO {
	if e == nil {
		return nil
	}
	dto := toQuotaCycleLedgerEntryDTO(*e, includeIntervals)
	return &dto
}

func toQuotaCycleHistorySummaryDTO(s quota.CycleHistorySummary) QuotaCycleHistorySummaryDTO {
	return QuotaCycleHistorySummaryDTO{
		CompletedCycles:  s.CompletedCycles,
		EstimableCycles:  s.EstimableCycles,
		AvgUsedPercent:   cloneFloat64Ptr(s.AvgUsedPercent),
		AvgUnusedPercent: cloneFloat64Ptr(s.AvgUnusedPercent),
		TotalUsedReqs:    s.TotalUsedRequests,
		TotalUsedTokens:  s.TotalUsedTokens,
		TotalUsedCost:    cloneInt64Ptr(s.TotalUsedCostNanos),
		TotalFullCost:    cloneInt64Ptr(s.TotalFullCostNanos),
		TotalWastedCost:  cloneInt64Ptr(s.TotalWastedCostNanos),
		TotalWastedToks:  cloneInt64Ptr(s.TotalWastedTokens),
		HasPartialCost:   s.HasPartialCost,
	}
}

func (h *Handler) buildQuotaLiveCycleState(
	ctx context.Context,
	authIndex string,
	window quota.QuotaWindow,
	plan *quota.QuotaPlan,
	windowObservedAtMS int64,
	nowMS int64,
	reconciledCycles []quota.CycleCalibration,
	ownerCutoffMS int64,
) *quota.CycleLiveState {
	fromMS, toMS, reason := quota.WindowCycleRange(window, windowObservedAtMS, nowMS)
	if reason != "" || window.ResetAtMS == nil || window.PeriodHours == nil {
		return nil
	}
	used, hasReading := quota.WindowUsedPercent(window)
	if !hasReading {
		return nil
	}
	state := &quota.CycleLiveState{
		FromMS:        fromMS,
		ResetAtMS:     *window.ResetAtMS,
		PeriodHours:   *window.PeriodHours,
		ResetAccuracy: window.ResetAccuracy,
		UsedPercent:   used,
		ObservedAtMS:  windowObservedAtMS,
	}
	if plan != nil {
		state.PlanType = plan.PlanType
		state.PlanTier = plan.Tier
	}
	usage, scopeReason, err := h.resolveCurrentCycleUsage(ctx, authIndex, window, plan, windowObservedAtMS, fromMS, toMS, reconciledCycles, ownerCutoffMS)
	if err != nil || scopeReason != "" {
		state.UsageUnavailable = true
	} else {
		state.Usage = &usage
	}
	return state
}

func isComparableCompletedUnusedCost(entry *QuotaCycleLedgerEntryDTO) (int64, bool) {
	if entry == nil || entry.IsCurrent || entry.Wasted == nil || entry.Wasted.CostNanos == nil {
		return 0, false
	}
	if entry.Wasted.IsPartialCost ||
		(entry.FullValue != nil && entry.FullValue.IsPartialCost) ||
		(entry.PerPercent != nil && entry.PerPercent.IsPartialCost) ||
		entry.Usage.Requests > entry.Usage.PricedRequests {
		return 0, false
	}
	for _, reason := range entry.UncertaintyReasons {
		switch reason {
		case quota.CycleUncertaintyUsageUnavailable,
			quota.CycleUncertaintyIncompleteObservation,
			quota.CycleUncertaintyUnpriced,
			quota.CycleUncertaintyPartialPricing:
			return 0, false
		}
	}
	return *entry.Wasted.CostNanos, true
}

// getQuotaLedger returns the fleet-wide subscription quota cycle value and
// unused-value ledger sorted by latest completed cycle unused monetary value.
//
// @Summary Get subscription quota value ledger
// @Description Return per-credential, per-window cycle valuations (per 1%, full window, used, and archived unused value) for cross-subscription comparison without issuing upstream quota requests.
// @Tags Quota
// @Produce json
// @Security CookieAuth
// @Success 200 {object} QuotaLedgerFleetResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/quota/ledger [get]
func (h *Handler) getQuotaLedger(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	if h.repo == nil {
		writeError(writer, http.StatusServiceUnavailable, "repository is not initialized")
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), h.queryTimeout())
	defer cancel()
	nowMS := h.now().UnixMilli()

	_, rawFiles, _, _, isLive := h.trendsOAuthFiles(ctx)
	files := make(map[string]management.AuthFile, len(rawFiles))
	authIndexes := make([]string, 0, len(rawFiles))
	if isLive {
		// Include disabled OAuth credentials (e.g. paused or auto-paused
		// subscriptions) so completed-cycle fleet totals match offline fallback.
		for _, file := range rawFiles {
			index := strings.TrimSpace(file.AuthIndex)
			if index == "" || isAPIKeyAuthFile(file) {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(file.AccountType), "oauth") || file.OAuthProvider != "" || quota.CapabilitiesForFile(file).RefreshSupported {
				files[index] = file
			}
		}
		for idx := range files {
			authIndexes = append(authIndexes, idx)
		}
	} else {
		// Offline / demo fallback: enumerate credentials that already have stored quota snapshots.
		stored, err := h.repo.ListQuotaSnapshotAuthIndexes(ctx)
		if err != nil {
			writeInternalError(writer, fmt.Errorf("list quota snapshot auth indexes: %w", err))
			return
		}
		authIndexes = append(authIndexes, stored...)
	}
	slices.Sort(authIndexes)

	response := QuotaLedgerFleetResponseDTO{
		AsOfMS:             nowMS,
		RetainedCycleLimit: repository.CapacityRetainedCycles,
		Items:              []QuotaLedgerFleetItemDTO{},
	}
	if len(authIndexes) == 0 {
		writeJSON(writer, http.StatusOK, response)
		return
	}

	snapshots, err := h.repo.GetLatestQuotaSnapshots(ctx, authIndexes)
	if err != nil {
		writeInternalError(writer, fmt.Errorf("load quota ledger snapshots: %w", err))
		return
	}
	cyclesByAuth, err := h.repo.LoadCapacityCyclesBatch(ctx, authIndexes)
	if err != nil {
		writeInternalError(writer, fmt.Errorf("load quota ledger cycles: %w", err))
		return
	}
	names, err := h.repo.ListCredentialDisplayNames(ctx, defaultInstanceID())
	if err != nil {
		writeInternalError(writer, fmt.Errorf("load quota ledger display names: %w", err))
		return
	}
	archived, _, err := h.repo.ListIdentityArchive(ctx, defaultInstanceID())
	if err != nil {
		writeInternalError(writer, fmt.Errorf("load quota ledger identity archive: %w", err))
		return
	}
	archiveByAuth := make(map[string]repository.ArchivedCredential, len(archived))
	for _, entry := range archived {
		archiveByAuth[entry.AuthIndex] = entry
	}

	var (
		compWasteSum int64
		hasCompWaste bool
		compUsedSum  int64
		hasCompUsed  bool
	)

	for _, authIndex := range authIndexes {
		file, hasFile := files[authIndex]
		previous := archiveByAuth[authIndex]
		if !isLive && previous.Kind == "apikey" {
			continue
		}
		snapshot, hasSnap := snapshots[authIndex]
		if !hasSnap {
			continue
		}
		if hasFile && !snapshotMatchesFile(file, snapshot) {
			continue
		}
		var windows []quota.QuotaWindow
		if json.Unmarshal([]byte(snapshot.WindowsJSON), &windows) != nil || len(windows) == 0 {
			continue
		}
		plan := planFromSnapshot(snapshot)
		if previous.Kind != "oauth" || previous.IsAmbiguous {
			previous = repository.ArchivedCredential{}
		}
		if file.Name == "" {
			file.Name = previous.FileName
		}
		displayName := names[file.Name].DisplayName
		if displayName == "" {
			displayName = previous.DisplayName
		}
		oauthProvider := file.OAuthProvider
		if oauthProvider == "" {
			oauthProvider = previous.OAuthProvider
		}
		provider := snapshot.Provider
		if provider == "" {
			provider = quota.DetectProvider(file.Type, file.Provider)
		}

		authCycles := cyclesByAuth[authIndex]
		for _, window := range windows {
			if !quota.SupportsWindowCapacity(provider, window) {
				continue
			}
			windowKey := quota.CapacityWindowKey(provider, window)
			windowObservedAtMS := quota.WindowObservedAtMS(window, snapshot.ObservedAtMS)
			rawWindowCycles := authCycles[windowKey]
			ownerCutoffMS := h.repo.OwnerCutoffMS(ctx, authIndex, snapshot.OwnerFingerprint, rawWindowCycles)
			windowCycles := h.repo.ReconcileLiveCycleForRead(
				ctx, authIndex, window, plan, windowObservedAtMS,
				quota.FilterCyclesByOwner(rawWindowCycles, snapshot.OwnerFingerprint),
			)
			liveState := h.buildQuotaLiveCycleState(ctx, authIndex, window, plan, windowObservedAtMS, nowMS, windowCycles, ownerCutoffMS)
			entries, historySummary := quota.BuildWindowCycleHistory(windowCycles, liveState, nowMS, snapshot.OwnerFingerprint)
			if len(entries) == 0 {
				continue
			}

			var currentEntry *quota.CycleLedgerEntry
			var latestCompleted *quota.CycleLedgerEntry
			for idx := range entries {
				entry := entries[idx]
				if entry.IsCurrent && currentEntry == nil {
					cp := entry
					currentEntry = &cp
				} else if !entry.IsCurrent && latestCompleted == nil {
					cp := entry
					latestCompleted = &cp
				}
			}

			var modelFamilies []string
			if len(window.ModelFamilies) > 0 {
				modelFamilies = make([]string, 0, len(window.ModelFamilies))
				for _, fam := range window.ModelFamilies {
					if clean := trendsQuotaLabel(fam, file); clean != "" {
						modelFamilies = append(modelFamilies, clean)
					}
				}
			}

			item := QuotaLedgerFleetItemDTO{
				AuthIndex:           trendsQuotaLabel(authIndex, file),
				Provider:            trendsQuotaLabel(provider, file),
				OAuthProvider:       trendsQuotaLabel(oauthProvider, file),
				DisplayName:         trendsQuotaLabel(displayName, file),
				AccountLabel:        trendsQuotaAccount(file, previous),
				Disabled:            file.Disabled,
				WindowID:            trendsQuotaLabel(window.ID, file),
				WindowLabel:         trendsQuotaLabel(window.Label, file),
				WindowKind:          trendsQuotaLabel(window.Kind, file),
				WindowScope:         trendsQuotaLabel(window.Scope, file),
				WindowModel:         trendsQuotaLabel(window.Model, file),
				WindowModelFamilies: modelFamilies,
				PeriodHours:         window.PeriodHours,
				Current:             toQuotaCycleLedgerEntryDTOPtr(currentEntry, false),
				LatestCompleted:     toQuotaCycleLedgerEntryDTOPtr(latestCompleted, false),
				HistorySummary:      toQuotaCycleHistorySummaryDTO(historySummary),
			}
			if plan != nil {
				item.PlanLabel = trendsQuotaLabel(plan.PlanLabel, file)
				item.PlanType = trendsQuotaLabel(plan.PlanType, file)
				item.PlanTier = trendsQuotaLabel(plan.Tier, file)
			}

			response.Items = append(response.Items, item)
			response.Summary.TotalWindows++
			if historySummary.TotalWastedCostNanos != nil {
				compWasteSum += *historySummary.TotalWastedCostNanos
				hasCompWaste = true
			}
			if historySummary.TotalUsedCostNanos != nil {
				compUsedSum += *historySummary.TotalUsedCostNanos
				hasCompUsed = true
			}
			if historySummary.HasPartialCost {
				response.Summary.HasPartialCost = true
			}
		}
	}

	slices.SortFunc(response.Items, func(a, b QuotaLedgerFleetItemDTO) int {
		aCost, aComparable := isComparableCompletedUnusedCost(a.LatestCompleted)
		bCost, bComparable := isComparableCompletedUnusedCost(b.LatestCompleted)
		if aComparable != bComparable {
			if aComparable {
				return -1
			}
			return 1
		}
		if aComparable && aCost != bCost {
			return cmp.Compare(bCost, aCost)
		}
		if a.AuthIndex != b.AuthIndex {
			return strings.Compare(a.AuthIndex, b.AuthIndex)
		}
		return strings.Compare(a.WindowID, b.WindowID)
	})
	if hasCompWaste {
		response.Summary.CompletedWastedCostNanos = &compWasteSum
	}
	if hasCompUsed {
		response.Summary.CompletedUsedCostNanos = &compUsedSum
	}

	writeJSON(writer, http.StatusOK, response)
}
