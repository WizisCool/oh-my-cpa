package quota

import (
	"math"
	"slices"
	"time"
)

// Confidence levels summarize how well-supported a cycle's valuation is.
const (
	CycleConfidenceHigh        = "high"
	CycleConfidenceMedium      = "medium"
	CycleConfidenceLow         = "low"
	CycleConfidenceUnavailable = "unavailable"
)

// Uncertainty reason codes explain why a cycle valuation is qualified or unavailable.
const (
	CycleUncertaintyLowSample             = "low_sample"
	CycleUncertaintyUnattributedJump      = "unattributed_jump"
	CycleUncertaintyPartialPricing        = "partial_pricing"
	CycleUncertaintyUnpriced              = "unpriced"
	CycleUncertaintyMidCycleReset         = "mid_cycle_reset"
	CycleUncertaintyIncompleteObservation = "incomplete_observation"
	CycleUncertaintyPriorCycleBasis       = "prior_cycle_basis"
	CycleUncertaintyNoTraffic             = "no_traffic"
	CycleUncertaintyUsageUnavailable      = "usage_unavailable"
)

const (
	ledgerCoarseJumpThresholdPercent = 25.0
	ledgerLowSampleMinPercent        = 5.0
	ledgerLowSampleMinRequests       = 3
	ledgerIncompleteMinGapMS         = int64(15 * time.Minute / time.Millisecond)
	ledgerIncompleteMaxSpanShare     = 0.15
)

// CycleUnitValue is the weighted API-equivalent consumption attributable to each 1% of a quota window.
type CycleUnitValue struct {
	Requests      float64  `json:"requests"`
	Tokens        float64  `json:"tokens"`
	CostNanos     *float64 `json:"cost_nanos,omitempty"`
	IsPartialCost bool     `json:"is_partial_cost,omitempty"`
}

// CycleValueTotals is a whole-window (100%) or unused-share valuation in requests,
// tokens, and API-equivalent cost.
type CycleValueTotals struct {
	Basis         string `json:"basis,omitempty"`
	Requests      int64  `json:"requests"`
	Tokens        int64  `json:"tokens"`
	CostNanos     *int64 `json:"cost_nanos,omitempty"`
	IsPartialCost bool   `json:"is_partial_cost,omitempty"`
}

// CycleIntervalAttribution records the attributed usage delta between two consecutive
// quota readings inside a cycle so every summary figure can be recomputed from samples.
type CycleIntervalAttribution struct {
	FromMS           int64           `json:"from_ms"`
	ToMS             int64           `json:"to_ms"`
	FromPercent      float64         `json:"from_percent"`
	ToPercent        float64         `json:"to_percent"`
	DeltaPercent     float64         `json:"delta_percent"`
	Requests         int64           `json:"requests"`
	PricedRequests   int64           `json:"priced_requests"`
	Tokens           int64           `json:"tokens"`
	CostNanos        int64           `json:"cost_nanos"`
	PerPercent       *CycleUnitValue `json:"per_percent,omitempty"`
	IsUnattributed   bool            `json:"is_unattributed,omitempty"`
	IsCoarseJump     bool            `json:"is_coarse_jump,omitempty"`
	IsMidCycleReset  bool            `json:"is_mid_cycle_reset,omitempty"`
	IsFromCycleStart bool            `json:"is_from_cycle_start,omitempty"`
}

// CycleLedgerEntry is the complete, recomputable value & unused-quota ledger for one cycle.
type CycleLedgerEntry struct {
	FromMS              int64                      `json:"from_ms"`
	ResetAtMS           int64                      `json:"reset_at_ms"`
	PeriodHours         float64                    `json:"period_hours"`
	IsCurrent           bool                       `json:"is_current"`
	PlanType            string                     `json:"plan_type,omitempty"`
	PlanTier            string                     `json:"plan_tier,omitempty"`
	UsedPercent         float64                    `json:"used_percent"`
	UnusedPercent       float64                    `json:"unused_percent"`
	FirstObservedAtMS   int64                      `json:"first_observed_at_ms,omitempty"`
	LastObservedAtMS    int64                      `json:"last_observed_at_ms"`
	SampleCount         int                        `json:"sample_count"`
	Usage               WindowUsage                `json:"usage"`
	PerPercent          *CycleUnitValue            `json:"per_percent,omitempty"`
	FullValue           *CycleValueTotals          `json:"full_value,omitempty"`
	Wasted              *CycleValueTotals          `json:"wasted,omitempty"`
	Confidence          string                     `json:"confidence"`
	UncertaintyReasons  []string                   `json:"uncertainty_reasons,omitempty"`
	AttributedPercent   float64                    `json:"attributed_percent,omitempty"`
	UnattributedPercent float64                    `json:"unattributed_percent,omitempty"`
	Intervals           []CycleIntervalAttribution `json:"intervals,omitempty"`
}

// CycleHistorySummary aggregates utilization, used value, and unused value across
// retained completed cycles.
type CycleHistorySummary struct {
	CompletedCycles      int      `json:"completed_cycles"`
	EstimableCycles      int      `json:"estimable_cycles"`
	AvgUsedPercent       *float64 `json:"avg_used_percent,omitempty"`
	AvgUnusedPercent     *float64 `json:"avg_unused_percent,omitempty"`
	TotalUsedRequests    int64    `json:"total_used_requests"`
	TotalUsedTokens      int64    `json:"total_used_tokens"`
	TotalUsedCostNanos   *int64   `json:"total_used_cost_nanos,omitempty"`
	TotalFullCostNanos   *int64   `json:"total_full_cost_nanos,omitempty"`
	TotalWastedCostNanos *int64   `json:"total_wasted_cost_nanos,omitempty"`
	TotalWastedTokens    *int64   `json:"total_wasted_tokens,omitempty"`
	HasPartialCost       bool     `json:"has_partial_cost,omitempty"`
}

// CycleLiveState supplies the live reading for the active cycle when it has not
// yet created a persisted calibration point (for example, a 0% fresh window or
// usage accumulated since the last persisted step).
type CycleLiveState struct {
	FromMS           int64
	ResetAtMS        int64
	PeriodHours      float64
	ResetAccuracy    string
	PlanType         string
	PlanTier         string
	UsedPercent      float64
	ObservedAtMS     int64
	Usage            *WindowUsage
	UsageUnavailable bool
}

// cycleValueBasis holds a calibrated per-1% / full-window valuation carried from
// a previous same-plan completed cycle onto an untouched cycle.
type cycleValueBasis struct {
	planType   string
	planTier   string
	perPercent CycleUnitValue
	fullValue  CycleValueTotals
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func safeScaledInt64(value float64) (int64, bool) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value >= maxInt64Exclusive {
		return 0, false
	}
	return int64(math.Round(value)), true
}

func buildUnitValue(deltaPercent float64, reqs, pricedReqs, tokens, costNanos int64) *CycleUnitValue {
	if math.IsNaN(deltaPercent) || math.IsInf(deltaPercent, 0) || deltaPercent < minEstimableUsedPercent || reqs <= 0 || tokens <= 0 {
		return nil
	}
	unit := &CycleUnitValue{
		Requests: round2(float64(reqs) / deltaPercent),
		Tokens:   math.Round(float64(tokens) / deltaPercent),
	}
	if pricedReqs == reqs || (pricedReqs > 0 && costNanos > 0) {
		c := math.Round(float64(costNanos) / deltaPercent)
		unit.CostNanos = &c
		unit.IsPartialCost = pricedReqs < reqs
	}
	return unit
}

// BuildCycleLedger computes per-interval attribution, weighted per-1% value, 100%
// full-window valuation, completed-cycle unused value, and uncertainty evidence
// directly from a cycle's sampled calibration points.
func BuildCycleLedger(
	cycle CycleCalibration,
	live *CycleLiveState,
	nowMS int64,
	priorBasis *cycleValueBasis,
) CycleLedgerEntry {
	fromMS := cycle.CycleStartMS()
	resetAtMS := cycle.CycleResetAtMS
	periodHours := cycle.PeriodHours
	planType, planTier := cycle.PlanType, cycle.PlanTier
	if live != nil {
		fromMS = live.FromMS
		resetAtMS = live.ResetAtMS
		periodHours = live.PeriodHours
		if planType == "" {
			planType = live.PlanType
		}
		if planTier == "" {
			planTier = live.PlanTier
		}
	}
	isCurrent := live != nil && resetAtMS > nowMS
	usageUnavailable := live != nil && live.UsageUnavailable

	// Assemble chronological samples bounded to [fromMS, resetAtMS].
	points := make([]CalibrationPoint, 0, len(cycle.Points)+1)
	for _, pt := range cycle.Points {
		if pt.ObservedAtMS > resetAtMS {
			continue
		}
		points = append(points, pt)
	}
	if live != nil && live.ObservedAtMS > 0 {
		liveAt := min(live.ObservedAtMS, resetAtMS)
		var livePoint CalibrationPoint
		livePoint.ObservedAtMS = liveAt
		livePoint.UsedPercent = clamp(live.UsedPercent, 0, 100)
		if live.Usage != nil {
			livePoint.Requests = live.Usage.Requests
			livePoint.PricedRequests = live.Usage.PricedRequests
			livePoint.Tokens = live.Usage.Tokens
			livePoint.PromptTokens = live.Usage.PromptTokens
			livePoint.CachedTokens = live.Usage.CachedTokens
			livePoint.CostNanos = live.Usage.CostNanos
			livePoint.UnmatchedRequests = live.Usage.UnmatchedRequests
		}
		if len(points) == 0 {
			points = append(points, livePoint)
		} else {
			last := &points[len(points)-1]
			// Carry persisted cumulative totals forward when retention has already
			// pruned older usage_events rows from live.Usage.
			if last.Requests > livePoint.Requests {
				livePoint.Requests = last.Requests
				livePoint.PricedRequests = max(livePoint.PricedRequests, last.PricedRequests)
				livePoint.Tokens = max(livePoint.Tokens, last.Tokens)
				livePoint.PromptTokens = max(livePoint.PromptTokens, last.PromptTokens)
				livePoint.CachedTokens = max(livePoint.CachedTokens, last.CachedTokens)
				livePoint.CostNanos = max(livePoint.CostNanos, last.CostNanos)
				livePoint.UnmatchedRequests = max(livePoint.UnmatchedRequests, last.UnmatchedRequests)
			}
			if liveAt > last.ObservedAtMS {
				isRise := livePoint.UsedPercent > last.UsedPercent+1e-9
				isReset := livePoint.UsedPercent < last.UsedPercent-capacityResetTolerancePercent
				hasNewUsage := livePoint.Requests > last.Requests
				if isRise || isReset || hasNewUsage {
					points = append(points, livePoint)
				}
			} else if liveAt == last.ObservedAtMS && livePoint.Requests > last.Requests {
				*last = livePoint
			}
		}
	}

	var firstObservedAtMS int64
	if len(points) > 0 {
		firstObservedAtMS = points[0].ObservedAtMS
	}
	lastObservedAtMS := cycle.LastObservedAtMS
	if len(points) > 0 && points[len(points)-1].ObservedAtMS > lastObservedAtMS {
		lastObservedAtMS = points[len(points)-1].ObservedAtMS
	}
	if cycle.TerminalPoint != nil && cycle.TerminalPoint.ObservedAtMS <= resetAtMS && cycle.TerminalPoint.ObservedAtMS > lastObservedAtMS {
		lastObservedAtMS = cycle.TerminalPoint.ObservedAtMS
	}
	if live != nil && live.ObservedAtMS > lastObservedAtMS {
		lastObservedAtMS = min(live.ObservedAtMS, resetAtMS)
	}
	if firstObservedAtMS == 0 && lastObservedAtMS > 0 {
		firstObservedAtMS = lastObservedAtMS
	}

	// Walk points, splitting on mid-cycle resets and freezing at the first 100%
	// exhaustion checkpoint so paid overflow traffic cannot distort subscription value.
	var (
		intervals          []CycleIntervalAttribution
		hasMidCycleReset   bool
		exhaustedInSegment bool
		firstExhaustPoint  *CalibrationPoint
		segStartPoint      CalibrationPoint
		hasSegStart        bool
		segLastPoint       CalibrationPoint
		hasSegPoint        bool
		completedSegUsage  WindowUsage
		attrPercent        float64
		unattrPercent      float64
		attrReqs           int64
		attrPricedReqs     int64
		attrTokens         int64
		attrCostNanos      int64
		totalUnmatchedReqs int64
	)

	prev := CalibrationPoint{ObservedAtMS: fromMS, UsedPercent: 0}
	prevIsObserved := false
	for idx := range points {
		pt := points[idx]
		clampedUsed := clamp(pt.UsedPercent, 0, 100)
		isReset := idx > 0 && clampedUsed < clamp(points[idx-1].UsedPercent, 0, 100)-capacityResetTolerancePercent
		if isReset {
			// Fold pre-reset segment usage into whole-cycle recorded totals while
			// preserving any 100% exhaustion cutoff inside that segment.
			var preResetEnd *CalibrationPoint
			if firstExhaustPoint != nil {
				preResetEnd = firstExhaustPoint
			} else if hasSegPoint {
				cp := segLastPoint
				preResetEnd = &cp
			}
			if preResetEnd != nil {
				segEndMS := min(max(fromMS, preResetEnd.ObservedAtMS), resetAtMS)
				segUsage := preResetEnd.windowUsage(fromMS, segEndMS)
				if hasSegStart {
					segUsage = subtractWindowUsage(segUsage, segStartPoint.windowUsage(0, 0))
				}
				completedSegUsage = AddWindowUsage(completedSegUsage, segUsage)
			}
			hasMidCycleReset = true
			exhaustedInSegment = false
			firstExhaustPoint = nil
			segStartPoint = pt
			hasSegStart = true
			segLastPoint = pt
			hasSegPoint = true
			intervals = append(intervals, CycleIntervalAttribution{
				FromMS:          prev.ObservedAtMS,
				ToMS:            pt.ObservedAtMS,
				FromPercent:     round2(clamp(prev.UsedPercent, 0, 100)),
				ToPercent:       round2(clampedUsed),
				DeltaPercent:    0,
				IsMidCycleReset: true,
			})
			prev = pt
			prevIsObserved = true
			continue
		}
		segLastPoint = pt
		hasSegPoint = true
		if exhaustedInSegment {
			// Post-100% overflow traffic is excluded from subscription quota valuation.
			continue
		}
		deltaPct := clampedUsed - clamp(prev.UsedPercent, 0, 100)
		if deltaPct >= minEstimableUsedPercent {
			dReqs := max(pt.Requests-prev.Requests, 0)
			dPriced := max(pt.PricedRequests-prev.PricedRequests, 0)
			dTokens := max(pt.Tokens-prev.Tokens, 0)
			dCost := max(pt.CostNanos-prev.CostNanos, 0)
			dUnmatched := max(pt.UnmatchedRequests-prev.UnmatchedRequests, 0)
			totalUnmatchedReqs += dUnmatched

			interval := CycleIntervalAttribution{
				FromMS:           max(fromMS, prev.ObservedAtMS),
				ToMS:             pt.ObservedAtMS,
				FromPercent:      round2(clamp(prev.UsedPercent, 0, 100)),
				ToPercent:        round2(clampedUsed),
				DeltaPercent:     round2(deltaPct),
				Requests:         dReqs,
				PricedRequests:   dPriced,
				Tokens:           dTokens,
				CostNanos:        dCost,
				IsCoarseJump:     deltaPct >= ledgerCoarseJumpThresholdPercent,
				IsFromCycleStart: !prevIsObserved,
			}
			if dReqs == 0 || dTokens == 0 {
				interval.IsUnattributed = true
				unattrPercent += deltaPct
			} else {
				interval.PerPercent = buildUnitValue(deltaPct, dReqs, dPriced, dTokens, dCost)
				attrPercent += deltaPct
				attrReqs += dReqs
				attrPricedReqs += dPriced
				attrTokens += dTokens
				attrCostNanos += dCost
			}
			intervals = append(intervals, interval)
			prev = pt
			prevIsObserved = true
		} else if pt.ObservedAtMS > prev.ObservedAtMS && pt.Requests >= prev.Requests && clampedUsed >= clamp(prev.UsedPercent, 0, 100) {
			// Same-percent flat checkpoint (for example, initial 0% observation):
			// advance the timestamp anchor only when no usage has accumulated yet.
			if prev.Requests == 0 && pt.Requests == 0 {
				prev = pt
				prevIsObserved = true
			}
		}
		if clampedUsed >= 100 && !exhaustedInSegment {
			exhaustedInSegment = true
			cp := pt
			firstExhaustPoint = &cp
		}
	}

	// Determine effective end point of the active segment for recorded usage & used%.
	var endPoint CalibrationPoint
	if firstExhaustPoint != nil {
		endPoint = *firstExhaustPoint
	} else if hasSegPoint {
		endPoint = segLastPoint
	}
	usedPercent := clamp(endPoint.UsedPercent, 0, 100)
	if live != nil && firstExhaustPoint == nil {
		usedPercent = clamp(live.UsedPercent, 0, 100)
	}
	unusedPercent := clamp(100-usedPercent, 0, 100)

	// Retain terminal flat-observation counters on non-exhausted segments without
	// shifting interval attribution or the 100% exhaustion cutoff.
	usageEndPoint := endPoint
	if firstExhaustPoint == nil && cycle.TerminalPoint != nil &&
		cycle.TerminalPoint.ObservedAtMS <= resetAtMS &&
		(!hasSegStart || cycle.TerminalPoint.ObservedAtMS >= segStartPoint.ObservedAtMS) &&
		cycle.TerminalPoint.Requests > usageEndPoint.Requests {
		usageEndPoint = *cycle.TerminalPoint
	}

	// Recorded usage accumulates across all segments (preserving each segment's
	// 100% cutoff) while used/unused percentages remain relative to the final segment.
	var recorded WindowUsage
	measuredToMS := min(max(fromMS, usageEndPoint.ObservedAtMS), resetAtMS)
	if hasSegStart {
		finalSegUsage := subtractWindowUsage(usageEndPoint.windowUsage(fromMS, measuredToMS), segStartPoint.windowUsage(0, 0))
		recorded = AddWindowUsage(completedSegUsage, finalSegUsage)
		recorded.FromMS = fromMS
		recorded.ToMS = measuredToMS
	} else {
		recorded = usageEndPoint.windowUsage(fromMS, measuredToMS)
		if live != nil && live.Usage != nil && firstExhaustPoint == nil && live.Usage.Requests > recorded.Requests {
			recorded = *live.Usage
		}
	}

	// Compute weighted per-1% and 100% full-window valuation.
	var (
		perPercent *CycleUnitValue
		fullValue  *CycleValueTotals
		basis      string
	)
	if attrPercent >= minEstimableUsedPercent && attrReqs > 0 && attrTokens > 0 {
		basis = CapacityBasisCurrentWindow
		perPercent = buildUnitValue(attrPercent, attrReqs, attrPricedReqs, attrTokens, attrCostNanos)
		fullReqs, okReq := safeScaledInt64(float64(attrReqs) * 100 / attrPercent)
		fullTokens, okTok := safeScaledInt64(float64(attrTokens) * 100 / attrPercent)
		if okReq && okTok && fullReqs > 0 && fullTokens > 0 {
			if unattrPercent == 0 && !hasMidCycleReset {
				fullReqs = max(fullReqs, recorded.Requests)
				fullTokens = max(fullTokens, recorded.Tokens)
			}
			fv := &CycleValueTotals{
				Basis:    basis,
				Requests: fullReqs,
				Tokens:   fullTokens,
			}
			if attrPricedReqs == attrReqs || (attrPricedReqs > 0 && attrCostNanos > 0) {
				if fullCost, okCost := safeScaledInt64(float64(attrCostNanos) * 100 / attrPercent); okCost {
					if unattrPercent == 0 && !hasMidCycleReset {
						fullCost = max(fullCost, recorded.CostNanos)
					}
					fv.CostNanos = &fullCost
					fv.IsPartialCost = attrPricedReqs < attrReqs
				}
			}
			fullValue = fv
		}
	} else if priorBasis != nil && priorBasis.planType == planType && priorBasis.planTier == planTier {
		basis = CapacityBasisPreviousWindow
		unitCopy := priorBasis.perPercent
		if unitCopy.CostNanos != nil {
			c := *unitCopy.CostNanos
			unitCopy.CostNanos = &c
		}
		perPercent = &unitCopy
		fullCopy := priorBasis.fullValue
		fullCopy.Basis = CapacityBasisPreviousWindow
		if fullCopy.CostNanos != nil {
			c := *fullCopy.CostNanos
			fullCopy.CostNanos = &c
		}
		fullValue = &fullCopy
	}

	// Unused value is settled only once a cycle has finished.
	var wasted *CycleValueTotals
	if !isCurrent && fullValue != nil {
		wasted = computeWastedTotals(fullValue, recorded, unusedPercent, unattrPercent == 0 && !hasMidCycleReset && basis == CapacityBasisCurrentWindow)
	}

	// Collect transparent evidence qualifications.
	var reasons []string
	addReason := func(code string) {
		if !slices.Contains(reasons, code) {
			reasons = append(reasons, code)
		}
	}
	if usageUnavailable {
		addReason(CycleUncertaintyUsageUnavailable)
	}
	if basis == CapacityBasisPreviousWindow {
		addReason(CycleUncertaintyPriorCycleBasis)
	}
	if unattrPercent >= 1.0 || totalUnmatchedReqs > 0 {
		addReason(CycleUncertaintyUnattributedJump)
	}
	if !usageUnavailable && usedPercent >= 1.0 && recorded.Requests == 0 {
		addReason(CycleUncertaintyNoTraffic)
	}
	if attrPercent > 0 && (attrPercent < ledgerLowSampleMinPercent || attrReqs < ledgerLowSampleMinRequests) {
		addReason(CycleUncertaintyLowSample)
	}
	if recorded.Requests > 0 {
		if recorded.PricedRequests == 0 {
			addReason(CycleUncertaintyUnpriced)
		} else if recorded.PricedRequests < recorded.Requests {
			addReason(CycleUncertaintyPartialPricing)
		}
	}
	if hasMidCycleReset {
		addReason(CycleUncertaintyMidCycleReset)
	}
	if !isCurrent && usedPercent < 100 && resetAtMS > fromMS {
		spanMS := resetAtMS - fromMS
		maxGap := max(ledgerIncompleteMinGapMS, int64(math.Round(float64(spanMS)*ledgerIncompleteMaxSpanShare)))
		if lastObservedAtMS <= 0 || resetAtMS-lastObservedAtMS > maxGap {
			addReason(CycleUncertaintyIncompleteObservation)
		}
	}

	confidence := gradeCycleConfidence(fullValue, attrPercent, unattrPercent, reasons)

	return CycleLedgerEntry{
		FromMS:              fromMS,
		ResetAtMS:           resetAtMS,
		PeriodHours:         periodHours,
		IsCurrent:           isCurrent,
		PlanType:            planType,
		PlanTier:            planTier,
		UsedPercent:         round2(usedPercent),
		UnusedPercent:       round2(unusedPercent),
		FirstObservedAtMS:   firstObservedAtMS,
		LastObservedAtMS:    lastObservedAtMS,
		SampleCount:         len(points),
		Usage:               recorded,
		PerPercent:          perPercent,
		FullValue:           fullValue,
		Wasted:              wasted,
		Confidence:          confidence,
		UncertaintyReasons:  reasons,
		AttributedPercent:   round2(attrPercent),
		UnattributedPercent: round2(unattrPercent),
		Intervals:           intervals,
	}
}

func computeWastedTotals(full *CycleValueTotals, used WindowUsage, unusedPercent float64, exactComplement bool) *CycleValueTotals {
	if full == nil {
		return nil
	}
	if unusedPercent <= 0 {
		var zeroCost *int64
		if full.CostNanos != nil {
			z := int64(0)
			zeroCost = &z
		}
		return &CycleValueTotals{
			Basis:         full.Basis,
			Requests:      0,
			Tokens:        0,
			CostNanos:     zeroCost,
			IsPartialCost: full.IsPartialCost,
		}
	}
	if exactComplement {
		w := &CycleValueTotals{
			Basis:         full.Basis,
			Requests:      max(full.Requests-used.Requests, 0),
			Tokens:        max(full.Tokens-used.Tokens, 0),
			IsPartialCost: full.IsPartialCost,
		}
		if full.CostNanos != nil {
			c := max(*full.CostNanos-used.CostNanos, 0)
			w.CostNanos = &c
		}
		return w
	}
	ratio := clamp(unusedPercent, 0, 100) / 100.0
	wReqs, _ := safeScaledInt64(float64(full.Requests) * ratio)
	wTokens, _ := safeScaledInt64(float64(full.Tokens) * ratio)
	w := &CycleValueTotals{
		Basis:         full.Basis,
		Requests:      wReqs,
		Tokens:        wTokens,
		IsPartialCost: full.IsPartialCost,
	}
	if full.CostNanos != nil {
		if c, ok := safeScaledInt64(float64(*full.CostNanos) * ratio); ok {
			w.CostNanos = &c
		}
	}
	return w
}

func gradeCycleConfidence(full *CycleValueTotals, attrPercent, unattrPercent float64, reasons []string) string {
	if full == nil {
		return CycleConfidenceUnavailable
	}
	for _, reason := range reasons {
		switch reason {
		case CycleUncertaintyLowSample, CycleUncertaintyPriorCycleBasis, CycleUncertaintyIncompleteObservation, CycleUncertaintyUsageUnavailable:
			return CycleConfidenceLow
		case CycleUncertaintyUnattributedJump:
			if unattrPercent > attrPercent {
				return CycleConfidenceLow
			}
		}
	}
	if len(reasons) > 0 {
		return CycleConfidenceMedium
	}
	return CycleConfidenceHigh
}

// BuildWindowCycleHistory constructs newest-first ledger entries for all retained
// cycles of one credential window plus their completed-cycle summary. Stored
// cycles are newest-first on input; older same-plan cycles provide a fallback
// valuation basis for untouched subsequent cycles.
func BuildWindowCycleHistory(
	cycles []CycleCalibration,
	live *CycleLiveState,
	nowMS int64,
	ownerFingerprint string,
) ([]CycleLedgerEntry, CycleHistorySummary) {
	filtered := FilterCyclesByOwner(cycles, ownerFingerprint)

	// Separate active cycle (if live is present) from archived cycles, keeping
	// chronological order oldest -> newest so priorCycleBasis propagates forward.
	var (
		activeCycle *CycleCalibration
		archivedAsc []CycleCalibration
	)
	for i := len(filtered) - 1; i >= 0; i-- {
		c := filtered[i]
		if live != nil && live.ResetAtMS > nowMS {
			tol := cycleBoundaryTolerance(QuotaWindow{ResetAccuracy: live.ResetAccuracy})
			if diff := c.CycleResetAtMS - live.ResetAtMS; -tol <= diff && diff <= tol && c.PeriodHours == live.PeriodHours {
				cp := c
				activeCycle = &cp
				continue
			}
			// Drop stored cycles whose reset lies after the active live cycle.
			if c.CycleResetAtMS > live.ResetAtMS+tol {
				continue
			}
		}
		archivedAsc = append(archivedAsc, c)
	}

	entriesAsc := make([]CycleLedgerEntry, 0, len(archivedAsc)+1)
	var priorBasis *cycleValueBasis
	updateBasis := func(entry CycleLedgerEntry) {
		if entry.PerPercent != nil && entry.FullValue != nil && entry.FullValue.Basis == CapacityBasisCurrentWindow {
			priorBasis = &cycleValueBasis{
				planType:   entry.PlanType,
				planTier:   entry.PlanTier,
				perPercent: *entry.PerPercent,
				fullValue:  *entry.FullValue,
			}
		} else if priorBasis != nil && (priorBasis.planType != entry.PlanType || priorBasis.planTier != entry.PlanTier) {
			priorBasis = nil
		}
	}

	for _, archived := range archivedAsc {
		if archived.CycleResetAtMS > nowMS {
			// Skip future/in-progress row when caller did not provide live state for it.
			continue
		}
		entry := BuildCycleLedger(archived, nil, nowMS, priorBasis)
		entriesAsc = append(entriesAsc, entry)
		updateBasis(entry)
	}

	if live != nil && live.ResetAtMS > nowMS {
		base := CycleCalibration{
			CycleResetAtMS: live.ResetAtMS,
			PeriodHours:    live.PeriodHours,
			PlanType:       live.PlanType,
			PlanTier:       live.PlanTier,
		}
		if activeCycle != nil {
			base = *activeCycle
		}
		entriesAsc = append(entriesAsc, BuildCycleLedger(base, live, nowMS, priorBasis))
	}

	// Reverse to newest-first for API presentation.
	entries := make([]CycleLedgerEntry, len(entriesAsc))
	for i := range entriesAsc {
		entries[len(entriesAsc)-1-i] = entriesAsc[i]
	}
	summary := SummarizeCycleHistory(entries)
	return entries, summary
}

// SummarizeCycleHistory computes aggregate utilization and unused value across
// completed (non-current) cycles.
func SummarizeCycleHistory(entries []CycleLedgerEntry) CycleHistorySummary {
	var (
		summary         CycleHistorySummary
		usedPctSum      float64
		unusedPctSum    float64
		usedCostSum     int64
		fullCostSum     int64
		wastedCostSum   int64
		wastedTokensSum int64
		hasUsedCost     bool
		hasFullCost     bool
		hasWastedCost   bool
		hasWastedTokens bool
	)
	for _, entry := range entries {
		if entry.IsCurrent {
			continue
		}
		summary.CompletedCycles++
		usedPctSum += entry.UsedPercent
		unusedPctSum += entry.UnusedPercent
		summary.TotalUsedRequests += entry.Usage.Requests
		summary.TotalUsedTokens += entry.Usage.Tokens
		if entry.Usage.PricedRequests > 0 {
			usedCostSum += entry.Usage.CostNanos
			hasUsedCost = true
		}
		if entry.Usage.Requests > 0 && entry.Usage.PricedRequests < entry.Usage.Requests {
			summary.HasPartialCost = true
		}
		if entry.FullValue != nil {
			summary.EstimableCycles++
			if entry.FullValue.CostNanos != nil {
				fullCostSum += *entry.FullValue.CostNanos
				hasFullCost = true
			}
			if entry.FullValue.IsPartialCost {
				summary.HasPartialCost = true
			}
		}
		if entry.Wasted != nil {
			wastedTokensSum += entry.Wasted.Tokens
			hasWastedTokens = true
			if entry.Wasted.CostNanos != nil {
				wastedCostSum += *entry.Wasted.CostNanos
				hasWastedCost = true
			}
			if entry.Wasted.IsPartialCost {
				summary.HasPartialCost = true
			}
		}
	}
	if summary.CompletedCycles > 0 {
		avgUsed := round2(usedPctSum / float64(summary.CompletedCycles))
		avgUnused := round2(unusedPctSum / float64(summary.CompletedCycles))
		summary.AvgUsedPercent = &avgUsed
		summary.AvgUnusedPercent = &avgUnused
	}
	if hasUsedCost {
		summary.TotalUsedCostNanos = &usedCostSum
	}
	if hasFullCost {
		summary.TotalFullCostNanos = &fullCostSum
	}
	if hasWastedCost {
		summary.TotalWastedCostNanos = &wastedCostSum
	}
	if hasWastedTokens {
		summary.TotalWastedTokens = &wastedTokensSum
	}
	return summary
}
