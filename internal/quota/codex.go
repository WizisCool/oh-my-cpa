package quota

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	FiveHourSeconds = 18000
	DailySeconds    = 86400
	WeeklySeconds   = 604800
	MonthlySeconds  = 2592000

	// maxInt64Exclusive is 2^63, the first value an int64 cannot represent. It is
	// written out because float64(math.MaxInt64) rounds up to it, so a comparison
	// against math.MaxInt64 would let exactly 2^63 through the float64 guard.
	maxInt64Exclusive = 9223372036854775808.0
)

// RawCodexWindow handles both snake_case and camelCase serialization.
type RawCodexWindow struct {
	UsedPercent        any `json:"used_percent"`
	UsedPercentAlt     any `json:"usedPercent"`
	LimitWindowSeconds any `json:"limit_window_seconds"`
	LimitWindowSecAlt  any `json:"limitWindowSeconds"`
	ResetAfterSeconds  any `json:"reset_after_seconds"`
	ResetAfterSecAlt   any `json:"resetAfterSeconds"`
	ResetAt            any `json:"reset_at"`
	ResetAtAlt         any `json:"resetAt"`
}

type RawCodexRateLimit struct {
	Allowed         *bool           `json:"allowed"`
	LimitReached    *bool           `json:"limit_reached"`
	LimitReachedAlt *bool           `json:"limitReached"`
	PrimaryWindow   *RawCodexWindow `json:"primary_window"`
	PrimaryWinAlt   *RawCodexWindow `json:"primaryWindow"`
	SecondaryWindow *RawCodexWindow `json:"secondary_window"`
	SecondaryWinAlt *RawCodexWindow `json:"secondaryWindow"`
}

type RawCodexAdditionalRateLimit struct {
	LimitName      string             `json:"limit_name"`
	LimitNameAlt   string             `json:"limitName"`
	MeteredFeature string             `json:"metered_feature"`
	RateLimit      *RawCodexRateLimit `json:"rate_limit"`
	RateLimitAlt   *RawCodexRateLimit `json:"rateLimit"`
}

type RawCodexResetCredit struct {
	ID           string `json:"id"`
	Status       string `json:"status"`
	ResetType    string `json:"reset_type"`
	ResetTypeAlt string `json:"resetType"`
	GrantedAt    any    `json:"granted_at"`
	GrantedAtAlt any    `json:"grantedAt"`
	ExpiresAt    any    `json:"expires_at"`
	ExpiresAtAlt any    `json:"expiresAt"`
}

type RawCodexResetCreditsSummary struct {
	AvailableCount           any                   `json:"available_count"`
	AvailableCountAlt        any                   `json:"availableCount"`
	ApplicableAvailableCount any                   `json:"applicable_available_count"`
	ApplicableCountAlt       any                   `json:"applicableAvailableCount"`
	Credits                  []RawCodexResetCredit `json:"credits,omitempty"`
}

type RawCodexUsagePayload struct {
	PlanType                string                        `json:"plan_type"`
	PlanTypeAlt             string                        `json:"planType"`
	SubscriptionActiveUntil any                           `json:"subscription_active_until"`
	SubscriptionActiveAlt   any                           `json:"subscriptionActiveUntil"`
	RateLimit               *RawCodexRateLimit            `json:"rate_limit"`
	RateLimitAlt            *RawCodexRateLimit            `json:"rateLimit"`
	CodeReviewRateLimit     *RawCodexRateLimit            `json:"code_review_rate_limit"`
	CodeReviewRateLimitAlt  *RawCodexRateLimit            `json:"codeReviewRateLimit"`
	AdditionalRateLimits    []RawCodexAdditionalRateLimit `json:"additional_rate_limits"`
	AdditionalRateLimitsAlt []RawCodexAdditionalRateLimit `json:"additionalRateLimits"`
	RateLimitResetCredits   *RawCodexResetCreditsSummary  `json:"rate_limit_reset_credits"`
	RateLimitResetCredsAlt  *RawCodexResetCreditsSummary  `json:"rateLimitResetCredits"`
	Credits                 *RawCodexAccountCredits       `json:"credits"`
}

// RawCodexAccountCredits is the account's prepaid credit standing. Upstream
// sends the balance as a number or as a decimal string.
type RawCodexAccountCredits struct {
	Balance   any  `json:"balance"`
	Unlimited bool `json:"unlimited"`
}

func toFloat(value any) (float64, bool) {
	if value == nil {
		return 0, false
	}
	switch v := value.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return v, true
	case float32:
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		if f, err := v.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, true
		}
	case string:
		v = strings.TrimSpace(v)
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			if math.IsNaN(f) || math.IsInf(f, 0) {
				return 0, false
			}
			return f, true
		}
	}
	return 0, false
}

// maxResetAfterSeconds bounds relative reset durations to 10 years so an
// upstream float like 1e20 cannot wrap int64(seconds*1000) into negative ms.
const maxResetAfterSeconds = 10 * 365 * 24 * 3600.0

func addResetAfterSeconds(nowMS int64, seconds float64) (int64, bool) {
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds <= 0 || seconds > maxResetAfterSeconds {
		return 0, false
	}
	deltaMS := int64(seconds * 1000)
	if deltaMS <= 0 || nowMS > math.MaxInt64-deltaMS {
		return 0, false
	}
	return nowMS + deltaMS, true
}

func toInt64(value any) (int64, bool) {
	if value == nil {
		return 0, false
	}
	switch v := value.(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case float64:
		// float64(math.MaxInt64) rounds up to 2^63, so the upper bound must be
		// inclusive: a value of exactly 2^63 would otherwise pass the guard and
		// convert to a negative int64.
		if math.IsNaN(v) || math.IsInf(v, 0) || v < math.MinInt64 || v >= maxInt64Exclusive {
			return 0, false
		}
		return int64(v), true
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i, true
		}
	case string:
		v = strings.TrimSpace(v)
		if i, err := strconv.ParseInt(v, 10, 64); err == nil {
			return i, true
		}
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return t.UnixMilli(), true
		}
		if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
			return t.UnixMilli(), true
		}
	}
	return 0, false
}

func clamp(value, min, max float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return min
	}
	if value < min {
		return min
	}
	if value > max {
		return max
	}
	return value
}

func parseWindowDurationHours(seconds float64) float64 {
	if seconds <= 0 {
		return 0
	}
	return seconds / 3600.0
}

func formatWindowDurationHours(seconds float64) float64 {
	if seconds <= 0 {
		return 0
	}
	return math.Round((seconds/3600.0)*10) / 10
}

// standardWindowIdentity names the credential's own limit from the duration upstream metered.
//
// Every period the console can localize is recognized here, so a plan whose window is not the
// usual five-hour one is described by the limit it actually has rather than by the slot the
// payload delivered it in. The id follows the period for the same reason: it keys the cycle
// calculations, and a monthly window filed under the five-hour id would have its cycles read as
// five-hour cycles. An unrecognised positive duration uses a period-keyed custom id, while an
// absent duration keeps the slot's own name.
func standardWindowIdentity(winSec float64, slotID, slotLabel string) (id, label, kind string) {
	switch {
	case winSec >= FiveHourSeconds-600 && winSec <= FiveHourSeconds+600:
		return "five_hour", "5小时用量上限 (5-Hour)", "five_hour"
	case winSec >= DailySeconds-3600 && winSec <= DailySeconds+3600:
		return "daily", "每日用量上限 (Daily)", "daily"
	case winSec >= WeeklySeconds-3600 && winSec <= WeeklySeconds+3600:
		return "weekly", "每周用量上限 (Weekly)", "weekly"
	case winSec >= MonthlySeconds-86400 && winSec <= MonthlySeconds+86400:
		return "monthly", "月度用量上限 (Monthly)", "monthly"
	case winSec > 0:
		period := windowPeriodName(winSec)
		hours := formatWindowDurationHours(winSec)
		return fmt.Sprintf("custom_%gh", hours), fmt.Sprintf("%s用量上限 (%gh)", period, hours), "custom"
	default:
		return slotID, slotLabel, "custom"
	}
}

// windowPeriodName names a window from the period it covers. A provider may move the same
// metered limit to a different window - Codex reports its reserve limit with a weekly
// primary window - so a label that hardcodes the slot would describe a period the payload
// contradicts.
func windowPeriodName(seconds float64) string {
	switch {
	case seconds <= 0:
		return ""
	case seconds >= FiveHourSeconds-600 && seconds <= FiveHourSeconds+600:
		return "5小时"
	case seconds >= DailySeconds-3600 && seconds <= DailySeconds+3600:
		return "每日"
	case seconds >= WeeklySeconds-3600 && seconds <= WeeklySeconds+3600:
		return "每周"
	case seconds >= MonthlySeconds-86400 && seconds <= MonthlySeconds+86400:
		return "每月"
	case seconds < 3600:
		// Below an hour the hour figure rounds to zero, and "0小时" is not a period: a
		// provider that meters a short window would have it described as no window at all.
		return fmt.Sprintf("%g分钟", math.Round(seconds/60))
	default:
		return fmt.Sprintf("%g小时", formatWindowDurationHours(seconds))
	}
}

func formatDurationShort(duration time.Duration) string {
	if duration <= 0 {
		return "刚刚"
	}
	totalMinutes := int(math.Ceil(duration.Minutes()))
	if totalMinutes < 60 {
		return fmt.Sprintf("%d分钟", totalMinutes)
	}
	hours := totalMinutes / 60
	mins := totalMinutes % 60
	if hours < 24 {
		if mins > 0 {
			return fmt.Sprintf("%d小时%d分", hours, mins)
		}
		return fmt.Sprintf("%d小时", hours)
	}
	days := hours / 24
	remHours := hours % 24
	if remHours > 0 {
		return fmt.Sprintf("%d天%d小时", days, remHours)
	}
	return fmt.Sprintf("%d天", days)
}

func formatResetInstant(resetAtMS int64, nowMS int64) string {
	if resetAtMS <= 0 {
		return ""
	}
	resetTime := time.UnixMilli(resetAtMS)
	diff := time.Duration(resetAtMS-nowMS) * time.Millisecond
	if diff <= 0 {
		return "已恢复"
	}
	rel := formatDurationShort(diff)
	if diff < 24*time.Hour {
		return fmt.Sprintf("%s (%s后恢复)", resetTime.Format("15:04"), rel)
	}
	return fmt.Sprintf("%s (%s后恢复)", resetTime.Format("01-02 15:04"), rel)
}

// RawCodexSubscriptionPayload is the response of the subscription endpoint
// (GET https://chatgpt.com/backend-api/subscriptions?account_id=...). Upstream
// keeps active_start fixed at the original subscription start across renewals
// while advancing active_until by one billing_period each cycle.
type RawCodexSubscriptionPayload struct {
	PlanType      string `json:"plan_type"`
	ActiveStart   string `json:"active_start"`
	ActiveUntil   string `json:"active_until"`
	BillingPeriod string `json:"billing_period"`
	ShouldRenew   *bool  `json:"will_renew"`
}

// CodexSubscription is the parsed subscription state from Codex's live
// subscription endpoint. StartAtMS is omitted when absent or not strictly
// before UntilAtMS; BillingPeriod is normalized to a BillingPeriod constant or
// empty when omitted/unrecognized.
type CodexSubscription struct {
	StartAtMS     *int64
	UntilAtMS     int64
	BillingPeriod string
	ShouldRenew   *bool
}

// ParseCodexSubscription reads the authoritative subscription state. Only
// active_start, active_until, billing_period and will_renew are consumed:
// upstream's separate entitlement payload also carries an expires_at that
// trails the renewal instant, and conflating the two would report a different
// date than the plan's own renewal.
func ParseCodexSubscription(raw []byte) (CodexSubscription, bool) {
	var payload RawCodexSubscriptionPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return CodexSubscription{}, false
	}
	until, parsed := parseCreditInstantToMS(payload.ActiveUntil)
	if !parsed || until <= 0 {
		return CodexSubscription{}, false
	}
	var startAtMS *int64
	if start, ok := parseCreditInstantToMS(payload.ActiveStart); ok && start > 0 && start < until {
		startAtMS = &start
	}
	return CodexSubscription{
		StartAtMS:     startAtMS,
		UntilAtMS:     until,
		BillingPeriod: NormalizeBillingPeriod(payload.BillingPeriod),
		ShouldRenew:   payload.ShouldRenew,
	}, true
}

func resolveCodexPlanTier(planType string) (tier string, label string) {
	norm := strings.ToLower(strings.TrimSpace(planType))
	switch norm {
	case "promax", "pro-max", "pro_max":
		return "elite", "Pro 500"
	case "pro":
		return "elite", "Pro 200"
	case "prolite", "pro-lite", "pro_lite", "premium":
		return "premium", "Pro 100"
	case "self_serve_business_prolite":
		return "premium", "Business Premium"
	case "plus":
		return "standard", "Plus"
	case "team":
		return "standard", "Team"
	case "free":
		return "free", "Free"
	default:
		if norm != "" {
			return "standard", strings.ToUpper(norm[:1]) + norm[1:]
		}
		return "unknown", "未知套餐"
	}
}

var codexCreditBalancePattern = regexp.MustCompile(`^\d+(\.\d+)?$`)

// parseCodexAccountCredits keeps the balance as the decimal text upstream sent:
// it is a display value, and a float round trip could change its last digit. A
// balance that is not a plain non-negative decimal is dropped rather than shown,
// and a payload stating neither a balance nor unlimited credits yields nil, so
// the absence of a reading is never rendered as a zero balance.
func parseCodexAccountCredits(raw *RawCodexAccountCredits) *QuotaCredits {
	if raw == nil {
		return nil
	}
	var balance string
	switch value := raw.Balance.(type) {
	case string:
		balance = strings.TrimSpace(value)
	case float64:
		balance = strconv.FormatFloat(value, 'f', -1, 64)
	}
	if !codexCreditBalancePattern.MatchString(balance) {
		balance = ""
	}
	if balance == "" && !raw.Unlimited {
		return nil
	}
	return &QuotaCredits{Balance: balance, IsUnlimited: raw.Unlimited}
}

// ParseCodexUsage parses the raw JSON from https://chatgpt.com/backend-api/wham/usage.
func ParseCodexUsage(raw []byte, nowMS int64) (*QuotaPlan, []QuotaWindow, *CodexResetCreditsInfo, error) {
	var payload RawCodexUsagePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, nil, nil, fmt.Errorf("invalid codex payload: %w", err)
	}

	planType := payload.PlanType
	if planType == "" {
		planType = payload.PlanTypeAlt
	}

	tier, planLabel := resolveCodexPlanTier(planType)
	var expiresAtMS *int64
	var expiresLabel string

	rawExpiry := payload.SubscriptionActiveUntil
	if rawExpiry == nil {
		rawExpiry = payload.SubscriptionActiveAlt
	}
	if exp, ok := toInt64(rawExpiry); ok {
		// If it's in seconds instead of ms (< 10^11)
		if exp < 100000000000 {
			exp = exp * 1000
		}
		expiresAtMS = &exp
		// No provenance is recorded here. Only the subscription endpoint may claim a
		// live read, and the service always probes it, so labeling this value would
		// either duplicate that claim or overstate semantics this parser cannot verify.
		diff := time.Duration(exp-nowMS) * time.Millisecond
		if diff > 0 {
			expiresLabel = formatDurationShort(diff) + "后到期"
		} else {
			expiresLabel = "已到期"
		}
	}

	plan := &QuotaPlan{
		PlanType:     planType,
		PlanLabel:    planLabel,
		Tier:         tier,
		ExpiresAtMS:  expiresAtMS,
		ExpiresLabel: expiresLabel,
		Credits:      parseCodexAccountCredits(payload.Credits),
	}

	rateLimit := payload.RateLimit
	if rateLimit == nil {
		rateLimit = payload.RateLimitAlt
	}

	windows := make([]QuotaWindow, 0)

	limitReached := func(rateLimit *RawCodexRateLimit) bool {
		if rateLimit == nil {
			return false
		}
		if rateLimit.Allowed != nil && !*rateLimit.Allowed {
			return true
		}
		return (rateLimit.LimitReached != nil && *rateLimit.LimitReached) ||
			(rateLimit.LimitReachedAlt != nil && *rateLimit.LimitReachedAlt)
	}

	// exhaustedFlags attributes a rate limit's limit_reached / allowed=false to its windows.
	// The flag covers the rate limit as a whole, not a window: when the 5-hour window runs
	// out, upstream still reports the weekly window's real usage beside it, so pinning every
	// window to 100% would claim the weekly quota is spent too. A window is pinned only when
	// it carries no usage of its own; when every window reports usage and none reaches 100
	// (upstream rounds), the most used one is the window that tripped the limit.
	exhaustedFlags := func(rateLimit *RawCodexRateLimit, windows ...*RawCodexWindow) []bool {
		flags := make([]bool, len(windows))
		if !limitReached(rateLimit) {
			return flags
		}
		best, bestUsed, isAnyExhausted := -1, -1.0, false
		for i, w := range windows {
			if w == nil {
				continue
			}
			rawUsed := w.UsedPercent
			if rawUsed == nil {
				rawUsed = w.UsedPercentAlt
			}
			used, ok := toFloat(rawUsed)
			if !ok {
				flags[i] = true
				isAnyExhausted = true
				continue
			}
			if used >= 100 {
				isAnyExhausted = true
			}
			if used > bestUsed {
				best, bestUsed = i, used
			}
		}
		if !isAnyExhausted && best >= 0 {
			flags[best] = true
		}
		return flags
	}

	addWindow := func(w *RawCodexWindow, id, defaultLabel, scope, model string, isExhausted bool) {
		if w == nil {
			return
		}
		rawUsed := w.UsedPercent
		if rawUsed == nil {
			rawUsed = w.UsedPercentAlt
		}
		usedVal, hasUsed := toFloat(rawUsed)
		if isExhausted {
			usedVal = 100
			hasUsed = true
		}

		rawWinSec := w.LimitWindowSeconds
		if rawWinSec == nil {
			rawWinSec = w.LimitWindowSecAlt
		}
		winSec, _ := toFloat(rawWinSec)

		rawResetAfter := w.ResetAfterSeconds
		if rawResetAfter == nil {
			rawResetAfter = w.ResetAfterSecAlt
		}
		resetAfterSec, hasResetAfter := toFloat(rawResetAfter)

		rawResetAt := w.ResetAt
		if rawResetAt == nil {
			rawResetAt = w.ResetAtAlt
		}
		resetAtVal, hasResetAt := toInt64(rawResetAt)

		var resetAtMS *int64
		accuracy := "approximate"
		if hasResetAt && resetAtVal > 0 {
			if resetAtVal < 100000000000 {
				resetAtVal = resetAtVal * 1000
			}
			resetAtMS = &resetAtVal
			accuracy = "exact"
		} else if hasResetAfter && resetAfterSec > 0 {
			if calculated, ok := addResetAfterSeconds(nowMS, resetAfterSec); ok {
				resetAtMS = &calculated
				accuracy = "derived"
			}
		}

		var periodHours *float64
		if winSec > 0 {
			hours := parseWindowDurationHours(winSec)
			periodHours = &hours
		}

		label := defaultLabel
		kind := "custom"
		if scope == "standard" && model == "" {
			// The slot a limit arrived in is not its period. A free plan reports its monthly limit as
			// the primary window, so reading that slot as five-hour described a 30-day limit as
			// "5-Hour" while the window's own reset said otherwise, and it also filed the window
			// under an id that every cycle-keyed calculation then read as a five-hour one. The
			// duration the payload states is authoritative; the slot's own name is only the fallback
			// for a payload that states no duration.
			id, label, kind = standardWindowIdentity(winSec, id, label)
		} else if scope == "model" {
			kind = "model_scoped"
			// The limit is named after the model, and the period comes from what upstream
			// metered: the same model can be limited over five hours or over a week.
			if period := windowPeriodName(winSec); period != "" {
				label = fmt.Sprintf("%s %s配额", defaultLabel, period)
			}
		} else if scope == "code_review" {
			// When the payload omits the window size the period cannot be read, so the slot
			// named by the id is the only description left; the label keeps that wording
			// rather than losing its period entirely.
			if period := windowPeriodName(winSec); period != "" {
				label = fmt.Sprintf("%s %s配额", defaultLabel, period)
			} else if strings.HasSuffix(id, "_5h") {
				label = fmt.Sprintf("%s 5小时配额", defaultLabel)
			} else {
				label = fmt.Sprintf("%s 每周配额", defaultLabel)
			}
		}

		var usedPercent *float64
		var remainingPercent *float64
		if hasUsed {
			clampedUsed := clamp(usedVal, 0, 100)
			usedPercent = &clampedUsed
			clampedRem := clamp(100-clampedUsed, 0, 100)
			remainingPercent = &clampedRem
		}

		var resetLabel string
		if resetAtMS != nil {
			resetLabel = formatResetInstant(*resetAtMS, nowMS)
		}

		windows = append(windows, QuotaWindow{
			ID:               id,
			Label:            label,
			Kind:             kind,
			Scope:            scope,
			Model:            model,
			UsedPercent:      usedPercent,
			RemainingPercent: remainingPercent,
			ResetAtMS:        resetAtMS,
			ResetLabel:       resetLabel,
			PeriodHours:      periodHours,
			ResetAccuracy:    accuracy,
		})
	}

	if rateLimit != nil {
		primary := rateLimit.PrimaryWindow
		if primary == nil {
			primary = rateLimit.PrimaryWinAlt
		}
		secondary := rateLimit.SecondaryWindow
		if secondary == nil {
			secondary = rateLimit.SecondaryWinAlt
		}

		flags := exhaustedFlags(rateLimit, primary, secondary)
		addWindow(primary, "five_hour", "5小时用量上限 (5-Hour)", "standard", "", flags[0])
		addWindow(secondary, "weekly", "每周用量上限 (Weekly)", "standard", "", flags[1])
	}

	codeReview := payload.CodeReviewRateLimit
	if codeReview == nil {
		codeReview = payload.CodeReviewRateLimitAlt
	}
	if codeReview != nil {
		crPrimary := codeReview.PrimaryWindow
		if crPrimary == nil {
			crPrimary = codeReview.PrimaryWinAlt
		}
		crSecondary := codeReview.SecondaryWindow
		if crSecondary == nil {
			crSecondary = codeReview.SecondaryWinAlt
		}
		flags := exhaustedFlags(codeReview, crPrimary, crSecondary)
		addWindow(crPrimary, "code_review_5h", "代码审查", "code_review", "", flags[0])
		addWindow(crSecondary, "code_review_weekly", "代码审查", "code_review", "", flags[1])
	}

	// Additional rate limits (e.g. GPT-5.3-Codex-Spark, o1, etc.)
	addlLimits := payload.AdditionalRateLimits
	if len(addlLimits) == 0 {
		addlLimits = payload.AdditionalRateLimitsAlt
	}
	for i, addl := range addlLimits {
		name := addl.LimitName
		if name == "" {
			name = addl.LimitNameAlt
		}
		if name == "" {
			name = addl.MeteredFeature
		}
		if name == "" {
			name = fmt.Sprintf("Limit-%d", i+1)
		}

		lim := addl.RateLimit
		if lim == nil {
			lim = addl.RateLimitAlt
		}
		if lim != nil {
			p := lim.PrimaryWindow
			if p == nil {
				p = lim.PrimaryWinAlt
			}
			s := lim.SecondaryWindow
			if s == nil {
				s = lim.SecondaryWinAlt
			}
			flags := exhaustedFlags(lim, p, s)
			addWindow(p, fmt.Sprintf("addl_%d_p", i), name, "model", name, flags[0])
			addWindow(s, fmt.Sprintf("addl_%d_s", i), name, "model", name, flags[1])
		}
	}

	resetCreditsRaw := payload.RateLimitResetCredits
	if resetCreditsRaw == nil {
		resetCreditsRaw = payload.RateLimitResetCredsAlt
	}

	var resetCreditsInfo *CodexResetCreditsInfo
	if resetCreditsRaw != nil {
		resetCreditsInfo = parseCodexResetCreditsSummary(resetCreditsRaw)
	}

	return plan, windows, resetCreditsInfo, nil
}

// parseCodexResetCreditsSummary normalizes a raw Codex rate-limit reset credits
// summary. Only usable credits survive: CPAMC-parity filtering keeps credits
// whose reset_type (when projected) targets codex_rate_limits and whose status
// is "available", so consumed/expired credits never inflate the reset count.
func parseCodexResetCreditsSummary(resetCreditsRaw *RawCodexResetCreditsSummary) *CodexResetCreditsInfo {
	availVal, hasAvailableCount := toFloat(resetCreditsRaw.AvailableCount)
	if !hasAvailableCount {
		availVal, hasAvailableCount = toFloat(resetCreditsRaw.AvailableCountAlt)
	}

	appVal, hasApplicableCount := toFloat(resetCreditsRaw.ApplicableAvailableCount)
	if !hasApplicableCount {
		appVal, _ = toFloat(resetCreditsRaw.ApplicableCountAlt)
	}

	credits := make([]CodexResetCredit, 0)
	for _, rc := range resetCreditsRaw.Credits {
		if !isRedeemableCodexCredit(rc) {
			continue
		}
		var grantedMS *int64
		if g, ok := parseCreditInstantToMS(creditInstant(rc.GrantedAt, rc.GrantedAtAlt)); ok {
			grantedMS = &g
		}
		var expMS *int64
		if rawExpires := creditInstant(rc.ExpiresAt, rc.ExpiresAtAlt); isPresentCreditInstant(rawExpires) {
			e, ok := parseCreditInstantToMS(rawExpires)
			if !ok {
				// Exclude credits whose supplied expiry cannot be parsed so redemption
				// cannot treat a malformed expiry as an undated, never-expiring credit.
				continue
			}
			expMS = &e
		}
		credits = append(credits, CodexResetCredit{
			ID:          rc.ID,
			Status:      rc.Status,
			GrantedAtMS: grantedMS,
			ExpiresAtMS: expMS,
		})
	}

	clampNonNegativeCount := func(v float64) int {
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			return 0
		}
		if v >= float64(math.MaxInt32) {
			return math.MaxInt32
		}
		return int(v)
	}
	availableCount := clampNonNegativeCount(availVal)
	if !hasAvailableCount && len(credits) > 0 {
		availableCount = len(credits)
	}

	return &CodexResetCreditsInfo{
		AvailableCount:           availableCount,
		ApplicableAvailableCount: clampNonNegativeCount(appVal),
		Credits:                  credits,
		hasAvailableCount:        hasAvailableCount,
	}
}

// isRedeemableCodexCredit mirrors CPAMC's credit filter: the upstream payload
// mixes consumed and expired credits into the same list.
func isRedeemableCodexCredit(rc RawCodexResetCredit) bool {
	if strings.TrimSpace(rc.Status) != "available" {
		return false
	}
	resetType := strings.TrimSpace(rc.ResetType)
	if resetType == "" {
		resetType = strings.TrimSpace(rc.ResetTypeAlt)
	}
	return resetType == "" || resetType == "codex_rate_limits"
}

// creditInstant prefers snake_case (current upstream) and falls back to the
// legacy camelCase spelling; values are ISO-8601 strings or Unix epochs in
// seconds or milliseconds.
func creditInstant(primary, alt any) any {
	if isPresentCreditInstant(primary) {
		return primary
	}
	return alt
}

func isPresentCreditInstant(value any) bool {
	if value == nil {
		return false
	}
	if s, ok := value.(string); ok {
		return strings.TrimSpace(s) != ""
	}
	return true
}

// parseCreditInstantToMS parses a credit timestamp the way CPAMC does: the
// upstream field may be ISO-8601 or a Unix epoch (string or number) in seconds
// or milliseconds, disambiguated by magnitude.
func parseCreditInstantToMS(value any) (int64, bool) {
	if value == nil {
		return 0, false
	}
	switch v := value.(type) {
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return 0, false
		}
		for _, layout := range []string{time.RFC3339, time.RFC3339Nano} {
			if t, err := time.Parse(layout, trimmed); err == nil {
				return t.UnixMilli(), true
			}
		}
		if ms, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			return normalizeEpochToMS(ms)
		}
		if f, err := strconv.ParseFloat(trimmed, 64); err == nil {
			return normalizeFloatEpochToMS(f)
		}
		return 0, false
	case int64:
		return normalizeEpochToMS(v)
	case int:
		return normalizeEpochToMS(int64(v))
	case float64:
		return normalizeFloatEpochToMS(v)
	case float32:
		return normalizeFloatEpochToMS(float64(v))
	case json.Number:
		if ms, err := v.Int64(); err == nil {
			return normalizeEpochToMS(ms)
		}
		if f, err := v.Float64(); err == nil {
			return normalizeFloatEpochToMS(f)
		}
		return 0, false
	default:
		return 0, false
	}
}

func normalizeEpochToMS(ms int64) (int64, bool) {
	if ms <= 0 {
		return 0, false
	}
	if ms < 100000000000 {
		ms *= 1000
	}
	return ms, true
}

func normalizeFloatEpochToMS(value float64) (int64, bool) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
		return 0, false
	}
	if value < 100000000000 {
		value *= 1000
	}
	if value >= maxInt64Exclusive {
		return 0, false
	}
	return int64(math.Round(value)), true
}

// ParseCodexResetCreditsPayload parses the dedicated rate-limit reset credits
// endpoint (GET https://chatgpt.com/backend-api/wham/rate-limit-reset-credits),
// which returns the same summary shape as the usage payload's credits block.
func ParseCodexResetCreditsPayload(raw []byte) (*CodexResetCreditsInfo, error) {
	var summary RawCodexResetCreditsSummary
	if err := json.Unmarshal(raw, &summary); err != nil {
		return nil, fmt.Errorf("invalid codex reset credits payload: %w", err)
	}
	return parseCodexResetCreditsSummary(&summary), nil
}
