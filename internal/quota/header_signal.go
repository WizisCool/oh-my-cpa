package quota

import (
	"math"
	"slices"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

const (
	// HeaderQuotaHeartbeatInterval is the minimum elapsed time before an unchanged
	// live response-header quota reading refreshes observed_at_ms in SQLite.
	// Material changes (percentage ticks, cycle rollovers, status changes, or
	// recovering from a failed refresh attempt) persist immediately.
	HeaderQuotaHeartbeatInterval = 5 * time.Minute

	// headerQuotaResetShiftToleranceMS absorbs derived reset-after-seconds jitter
	// across consecutive requests in the same cycle while still detecting real
	// window rollovers immediately.
	headerQuotaResetShiftToleranceMS = 60_000

	// headerQuotaExactResetUpgradeDeltaMS lets an exact reset timestamp replace an
	// earlier derived/approximate instant when they disagree meaningfully.
	headerQuotaExactResetUpgradeDeltaMS = 5_000
)

// WindowObservedAtMS returns window's own observation instant when present,
// falling back to snapshotObservedAtMS for full-refresh windows.
func WindowObservedAtMS(window QuotaWindow, snapshotObservedAtMS int64) int64 {
	if window.ObservedAtMS != nil && *window.ObservedAtMS > 0 {
		return *window.ObservedAtMS
	}
	return snapshotObservedAtMS
}

// SupportsHeaderQuotaFile reports whether file itself is an enabled Codex or
// Claude OAuth credential eligible for real-time response-header quota updates.
func SupportsHeaderQuotaFile(file management.AuthFile) bool {
	if file.Disabled || isPluginQuotaFile(file) {
		return false
	}
	provider := DetectProvider(file.Type, file.Provider)
	return provider == "codex" || provider == "claude"
}

// HeaderSignalNeedsUpdate checks whether an incoming Codex/Claude response-header
// signal can materially update prior without contacting CPA first.
func HeaderSignalNeedsUpdate(
	prior *NormalizedQuota,
	signal *usage.QuotaSignalSnapshot,
	observedAtMS int64,
	lastAttempt *ReadAttempt,
	nowMS int64,
	isRetry bool,
) bool {
	if signal == nil || len(signal.Windows) == 0 {
		return false
	}
	provider := DetectProvider("", signal.Provider)
	if provider != "codex" && provider != "claude" {
		return false
	}
	if observedAtMS <= 0 {
		observedAtMS = nowMS
	}
	incoming := buildHeaderQuotaWindows(provider, signal.Windows, observedAtMS)
	if len(incoming) == 0 {
		return false
	}
	if prior != nil {
		if isRetry && prior.ObservedAtMS >= observedAtMS {
			return false
		}
		if !isRetry && observedAtMS < prior.ObservedAtMS {
			return false
		}
	}
	if prior == nil || prior.Provider != provider || len(prior.Windows) == 0 {
		return true
	}
	merged := &NormalizedQuota{
		AuthIndex:    prior.AuthIndex,
		Provider:     provider,
		ObservedAtMS: observedAtMS,
		Plan:         prior.Plan,
		Windows:      mergeHeaderQuotaWindows(prior.Windows, incoming, prior.ObservedAtMS),
		ResetCredits: prior.ResetCredits,
		ResetGrants:  prior.ResetGrants,
	}
	EvaluateStatusAndRecommendation(merged, nowMS)
	return ShouldPersistHeaderQuotaUpdate(prior, merged, lastAttempt, nowMS, isRetry)
}

// MergeHeaderQuotaReading builds an updated NormalizedQuota for a Codex or Claude
// OAuth credential from real-time upstream response headers while preserving all
// non-header metadata (plan, subscription expiry, credits, reset grants, warmup
// evidence, and model-scoped or feature windows) from prior.
func MergeHeaderQuotaReading(
	file management.AuthFile,
	prior *NormalizedQuota,
	signal *usage.QuotaSignalSnapshot,
	observedAtMS int64,
	nowMS int64,
) (*NormalizedQuota, bool) {
	if signal == nil || len(signal.Windows) == 0 || !SupportsHeaderQuotaFile(file) {
		return nil, false
	}
	provider := DetectProvider(file.Type, file.Provider)
	if DetectProvider("", signal.Provider) != provider {
		return nil, false
	}
	if observedAtMS <= 0 {
		observedAtMS = nowMS
	}
	incoming := buildHeaderQuotaWindows(provider, signal.Windows, observedAtMS)
	if len(incoming) == 0 {
		return nil, false
	}

	var usablePrior *NormalizedQuota
	if prior != nil && prior.Provider == provider {
		usablePrior = prior
	}

	var priorObservedAtMS int64
	if usablePrior != nil {
		priorObservedAtMS = usablePrior.ObservedAtMS
	}
	result := newReading(file, usablePrior, observedAtMS)
	result.Error = ""
	result.Status = ""
	result.Windows = mergeHeaderQuotaWindows(result.Windows, incoming, priorObservedAtMS)
	if usablePrior != nil {
		result.WarmupEvidence = usablePrior.WarmupEvidence
	}
	switch provider {
	case "claude":
		result.Plan = withClaudeSnapshotPlan(result.Plan, file)
	case "codex":
		if result.Plan == nil {
			result.Plan = codexSnapshotPlan(file)
		}
	}
	EvaluateStatusAndRecommendation(result, nowMS)
	return result, true
}

// ShouldPersistHeaderQuotaUpdate reports whether merged represents a newer,
// materially changed (or heartbeat-due) reading worth persisting to quota_snapshots.
func ShouldPersistHeaderQuotaUpdate(
	prior *NormalizedQuota,
	merged *NormalizedQuota,
	lastAttempt *ReadAttempt,
	nowMS int64,
	isRetry bool,
) bool {
	if merged == nil || len(merged.Windows) == 0 {
		return false
	}
	if prior != nil {
		if isRetry && prior.ObservedAtMS >= merged.ObservedAtMS {
			return false
		}
		if !isRetry && merged.ObservedAtMS < prior.ObservedAtMS {
			return false
		}
	}
	if prior == nil || prior.Provider != merged.Provider || len(prior.Windows) == 0 {
		return true
	}
	if lastAttempt != nil && lastAttempt.IsFailed && prior.ObservedAtMS <= lastAttempt.AttemptedAtMS && merged.ObservedAtMS > lastAttempt.AttemptedAtMS {
		return true
	}
	if prior.Status != merged.Status {
		return true
	}
	if ReadingOutlivedReset(prior, nowMS) && !ReadingOutlivedReset(merged, nowMS) {
		return true
	}
	if headerWindowsChanged(prior.Windows, merged.Windows) {
		return true
	}
	if merged.ObservedAtMS-prior.ObservedAtMS >= HeaderQuotaHeartbeatInterval.Milliseconds() {
		return true
	}
	return headerWindowHeartbeatDue(prior, merged)
}

func headerWindowHeartbeatDue(prior, merged *NormalizedQuota) bool {
	type windowKey struct {
		scope string
		id    string
	}
	oldObs := make(map[windowKey]int64, len(prior.Windows))
	for _, w := range prior.Windows {
		oldObs[windowKey{scope: w.Scope, id: w.ID}] = WindowObservedAtMS(w, prior.ObservedAtMS)
	}
	heartbeatMS := HeaderQuotaHeartbeatInterval.Milliseconds()
	for _, w := range merged.Windows {
		// Only incoming windows observed at merged.ObservedAtMS qualify; carried
		// windows retain their earlier observation timestamps and do not fire.
		if w.ObservedAtMS == nil || *w.ObservedAtMS != merged.ObservedAtMS {
			continue
		}
		if prevObs, ok := oldObs[windowKey{scope: w.Scope, id: w.ID}]; ok && merged.ObservedAtMS-prevObs >= heartbeatMS {
			return true
		}
	}
	return false
}

func codexSnapshotPlan(file management.AuthFile) *QuotaPlan {
	planType := file.CodexPlanType()
	if planType == "" {
		return nil
	}
	tier, label := resolveCodexPlanTier(planType)
	plan := &QuotaPlan{
		PlanType:  planType,
		PlanLabel: label,
		Tier:      tier,
	}
	if untilMS, ok := file.CodexSubscriptionActiveUntil(); ok && untilMS > 0 {
		if startMS, hasStart := file.CodexSubscriptionActiveStart(); hasStart && startMS > 0 && startMS < untilMS {
			plan.StartsAtMS = &startMS
		}
		plan.ExpiresAtMS = &untilMS
		plan.ExpiresSource = PlanSourceCredentialSnapshot
	}
	return plan
}

func buildHeaderQuotaWindows(provider string, rawWindows []usage.QuotaSignalWindow, observedAtMS int64) []QuotaWindow {
	out := make([]QuotaWindow, 0, len(rawWindows))
	seen := make(map[string]struct{}, len(rawWindows))
	for _, raw := range rawWindows {
		if raw.ResetAtMS <= 0 || math.IsNaN(raw.UsedPercent) || math.IsInf(raw.UsedPercent, 0) {
			continue
		}
		id, label, kind, periodHours, ok := mapHeaderWindowSpec(provider, raw)
		if !ok {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}

		used := clamp(raw.UsedPercent, 0, 100)
		rem := clamp(100-used, 0, 100)
		resetAt := raw.ResetAtMS
		period := periodHours
		accuracy := strings.TrimSpace(raw.ResetAccuracy)
		if accuracy != "exact" && accuracy != "derived" {
			accuracy = "exact"
		}
		obsAt := observedAtMS
		w := QuotaWindow{
			ID:               id,
			Label:            label,
			Kind:             kind,
			Scope:            "standard",
			UsedPercent:      &used,
			RemainingPercent: &rem,
			ResetAtMS:        &resetAt,
			ResetLabel:       formatResetInstant(resetAt, observedAtMS),
			PeriodHours:      &period,
			ResetAccuracy:    accuracy,
			ObservedAtMS:     &obsAt,
		}
		w.ModelFamilies = windowModelFamilies(w)
		out = append(out, w)
	}
	return out
}

func mapHeaderWindowSpec(provider string, raw usage.QuotaSignalWindow) (id, label, kind string, periodHours float64, ok bool) {
	resolvedPeriod := func(defaultHours float64) float64 {
		if raw.PeriodHours > 0 && !math.IsNaN(raw.PeriodHours) && !math.IsInf(raw.PeriodHours, 0) {
			return raw.PeriodHours
		}
		return defaultHours
	}
	switch provider {
	case "codex":
		switch raw.ID {
		case "five_hour":
			return "five_hour", "5小时用量上限 (5-Hour)", "five_hour", resolvedPeriod(5), true
		case "daily":
			return "daily", "每日用量上限 (Daily)", "daily", resolvedPeriod(24), true
		case "weekly":
			return "weekly", "每周用量上限 (Weekly)", "weekly", resolvedPeriod(168), true
		case "monthly":
			return "monthly", "月度用量上限 (Monthly)", "monthly", resolvedPeriod(720), true
		default:
			return "", "", "", 0, false
		}
	case "claude":
		switch raw.ID {
		case "five_hour":
			return "five_hour", "5小时滚动用量 (5-Hour)", "", resolvedPeriod(5), true
		case "weekly", "seven_day":
			return "seven_day", "每周总用量上限 (Weekly)", "", resolvedPeriod(168), true
		default:
			return "", "", "", 0, false
		}
	default:
		return "", "", "", 0, false
	}
}

func mergeHeaderQuotaWindows(existing, incoming []QuotaWindow, priorObservedAtMS int64) []QuotaWindow {
	if len(existing) == 0 {
		return slices.Clone(incoming)
	}
	merged := slices.Clone(existing)
	updated := make([]bool, len(merged))
	for _, inc := range incoming {
		matched := false
		for i := range merged {
			if merged[i].Scope == "standard" && merged[i].ID == inc.ID {
				merged[i] = inc
				updated[i] = true
				matched = true
				break
			}
		}
		if !matched {
			merged = append(merged, inc)
			updated = append(updated, true)
		}
	}
	if priorObservedAtMS > 0 {
		for i := range merged {
			if !updated[i] && merged[i].ObservedAtMS == nil {
				obsAt := priorObservedAtMS
				merged[i].ObservedAtMS = &obsAt
			}
		}
	}
	return merged
}

func headerWindowsChanged(oldWindows, newWindows []QuotaWindow) bool {
	if len(newWindows) != len(oldWindows) {
		return true
	}
	type windowKey struct {
		scope string
		id    string
	}
	oldByKey := make(map[windowKey]QuotaWindow, len(oldWindows))
	for _, w := range oldWindows {
		oldByKey[windowKey{scope: w.Scope, id: w.ID}] = w
	}
	for _, newW := range newWindows {
		oldW, ok := oldByKey[windowKey{scope: newW.Scope, id: newW.ID}]
		if !ok {
			return true
		}
		if headerWindowValueChanged(oldW, newW) {
			return true
		}
	}
	return false
}

func headerWindowValueChanged(oldW, newW QuotaWindow) bool {
	oldUsed, hasOldUsed := WindowUsedPercent(oldW)
	newUsed, hasNewUsed := WindowUsedPercent(newW)
	if hasOldUsed != hasNewUsed {
		return true
	}
	if hasOldUsed {
		if math.Round(oldUsed) != math.Round(newUsed) ||
			math.Abs(newUsed-oldUsed) >= 1.0 ||
			(oldUsed == 0) != (newUsed == 0) ||
			(oldUsed >= 100) != (newUsed >= 100) {
			return true
		}
	}
	if (oldW.ResetAtMS == nil) != (newW.ResetAtMS == nil) {
		return true
	}
	if oldW.ResetAtMS != nil && newW.ResetAtMS != nil {
		diff := *newW.ResetAtMS - *oldW.ResetAtMS
		if diff < 0 {
			diff = -diff
		}
		if diff > headerQuotaResetShiftToleranceMS {
			return true
		}
		if oldW.ResetAccuracy != "exact" && newW.ResetAccuracy == "exact" && diff > headerQuotaExactResetUpgradeDeltaMS {
			return true
		}
	}
	return false
}
