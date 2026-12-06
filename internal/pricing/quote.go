package pricing

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Tokens are one request's billable token buckets. Input includes cached and
// cache-creation tokens, which is how CPA reports them.
type Tokens struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
}

// Bucket kinds in a Breakdown.
const (
	BucketPrompt     = "prompt"
	BucketCompletion = "completion"
	BucketCacheRead  = "cache_read"
	BucketCacheWrite = "cache_write"
)

// BreakdownBucket is one priced token bucket. Nanos is that bucket alone at the
// selected rate, before multipliers, rounded for display only; the request total
// is rounded once from the exact sum and can differ from summing the buckets.
type BreakdownBucket struct {
	Kind      string  `json:"kind"`
	Tokens    int64   `json:"tokens"`
	RatePer1M float64 `json:"rate_per_1m"`
	Nanos     int64   `json:"nanos"`
}

// Breakdown explains a request cost with structured fields only: the console
// localises every label, so nothing here is prose.
type Breakdown struct {
	ServiceTier       string            `json:"service_tier,omitempty"`
	TierIndex         *int              `json:"tier_index,omitempty"`
	Tier              *PriceTier        `json:"tier,omitempty"`
	Buckets           []BreakdownBucket `json:"buckets"`
	ModelMultiplier   float64           `json:"model_multiplier"`
	ChannelMultiplier float64           `json:"channel_multiplier"`
	TotalNanos        int64             `json:"total_nanos"`
}

// SelectTier picks the single override that governs a request. A tier applies
// when all of its conditions hold: the billed service tier among its
// service_tiers, min_prompt_tokens against the full input (cached tokens
// included, as the providers count it), and the schedule at the request instant
// on the tier's billing clock (UTC unless it names a zone). Among applicable
// tiers a service-tier tier wins over one without, then the highest threshold,
// then a window over whole weekdays, then a weekday rule over an unscheduled
// one, then list order — exactly one tier, never a stack. Providers
// publish a priority lane as its own rate card, long-context rates included,
// so the lane is matched first and a priority long-context price is one
// explicit tier carrying both conditions.
func SelectTier(tiers []PriceTier, inputTokens, timestampMS int64, serviceTier string) (int, bool) {
	best := -1
	for i, tier := range tiers {
		if !tier.hasCondition() {
			continue
		}
		if !tier.matchesServiceTier(serviceTier) {
			continue
		}
		if tier.MinPromptTokens > 0 && clampTokens(inputTokens) < tier.MinPromptTokens {
			continue
		}
		if (tier.UTCStart == nil) != (tier.UTCEnd == nil) || (tier.hasSchedule() && !tier.scheduleHolds(timestampMS)) {
			continue
		}
		if best < 0 || tierOutranks(tier, tiers[best]) {
			best = i
		}
	}
	return best, best >= 0
}

func tierOutranks(candidate, current PriceTier) bool {
	if candidate.HasServiceTiers() != current.HasServiceTiers() {
		return candidate.HasServiceTiers()
	}
	if candidate.MinPromptTokens != current.MinPromptTokens {
		return candidate.MinPromptTokens > current.MinPromptTokens
	}
	if candidate.HasWindow() != current.HasWindow() {
		return candidate.HasWindow()
	}
	return candidate.hasSchedule() && !current.hasSchedule()
}

// scheduleHolds checks the window (if any), weekdays, and date exclusions on
// the tier's billing clock. An unresolvable zone or calendar never applies.
func (t PriceTier) scheduleHolds(timestampMS int64) bool {
	location, err := t.billingLocation()
	if err != nil {
		return false
	}
	local := time.UnixMilli(timestampMS).In(location)
	if t.HasWindow() && !inWindow(local.Hour()*60+local.Minute(), *t.UTCStart, *t.UTCEnd) {
		return false
	}
	if !matchesWeekday(local.Weekday(), t.Weekdays) {
		return false
	}
	return excludeDatesAllow(local, t.HolidayCalendar, t.ExcludeDates)
}

// inWindow tests a half-open HHMM window; a malformed or empty window never
// applies rather than applying all day.
func inWindow(minute, startHHMM, endHHMM int) bool {
	if !isValidHHMM(startHHMM) || !isValidHHMM(endHHMM) || startHHMM == endHHMM {
		return false
	}
	start := startHHMM/100*60 + startHHMM%100
	end := endHHMM/100*60 + endHHMM%100
	if start < end {
		return minute >= start && minute < end
	}
	return minute >= start || minute < end
}

// effectiveRates resolves the base rates with the selected tier laid over them.
func (p ModelPrice) effectiveRates(tier *PriceTier) (prompt, completion, cacheRead, cacheWrite float64) {
	prompt, completion, cacheRead, cacheWrite = p.PromptPricePer1M, p.CompletionPer1M, p.CacheReadPer1M, p.CacheWritePer1M
	if tier == nil {
		return
	}
	if tier.PromptPricePer1M != nil {
		prompt = *tier.PromptPricePer1M
	}
	if tier.CompletionPer1M != nil {
		completion = *tier.CompletionPer1M
	}
	if tier.CacheReadPer1M != nil {
		cacheRead = *tier.CacheReadPer1M
	}
	if tier.CacheWritePer1M != nil {
		cacheWrite = *tier.CacheWritePer1M
	}
	return
}

// Quote prices one request at the given price and channel multiplier, on the
// resolved service tier (empty for none). Decimal
// rates are accumulated exactly, both multipliers are applied as exact fractions,
// and the total is rounded half-up to USD nanos once — so a request with no
// tiers and a 1x channel costs exactly what the pre-tier formula charged.
func Quote(price ModelPrice, channelMultiplier float64, tokens Tokens, timestampMS int64, serviceTier string) (Breakdown, error) {
	if err := price.ValidateRates(); err != nil {
		return Breakdown{}, err
	}
	if math.IsNaN(channelMultiplier) || math.IsInf(channelMultiplier, 0) || channelMultiplier <= 0 {
		return Breakdown{}, errors.New("channel multiplier must be a positive number")
	}
	serviceTier = NormalizeServiceTier(serviceTier)
	breakdown := Breakdown{ServiceTier: serviceTier, ModelMultiplier: price.PriceMultiplier, ChannelMultiplier: channelMultiplier}
	var tier *PriceTier
	if index, ok := SelectTier(price.Tiers, tokens.Input, timestampMS, serviceTier); ok {
		selected := price.Tiers[index]
		tier = &selected
		breakdown.TierIndex = &index
		breakdown.Tier = tier
	}
	prompt, completion, cacheRead, cacheWrite := price.effectiveRates(tier)
	uncached := clampTokens(tokens.Input)
	uncached -= min(uncached, clampTokens(tokens.CacheRead))
	uncached -= min(uncached, clampTokens(tokens.CacheWrite))
	total := new(big.Rat)
	type pendingBucket struct {
		kind   string
		tokens int64
		rate   float64
		amount *big.Rat
	}
	pending := make([]pendingBucket, 0, 4)
	for _, bucket := range []struct {
		kind   string
		tokens int64
		rate   float64
	}{
		{BucketPrompt, uncached, prompt},
		{BucketCompletion, clampTokens(tokens.Output), completion},
		{BucketCacheRead, clampTokens(tokens.CacheRead), cacheRead},
		{BucketCacheWrite, clampTokens(tokens.CacheWrite), cacheWrite},
	} {
		rate, err := exactDecimal(bucket.rate)
		if err != nil {
			return Breakdown{}, err
		}
		amount := rate.Mul(rate, new(big.Rat).SetInt64(bucket.tokens))
		total.Add(total, amount)
		pending = append(pending, pendingBucket{kind: bucket.kind, tokens: bucket.tokens, rate: bucket.rate, amount: amount})
	}
	modelMultiplier, err := exactDecimal(price.PriceMultiplier)
	if err != nil {
		return Breakdown{}, err
	}
	channel, err := exactDecimal(channelMultiplier)
	if err != nil {
		return Breakdown{}, err
	}
	total.Mul(total, modelMultiplier.Mul(modelMultiplier, channel))
	total.Mul(total, big.NewRat(1000, 1)) // nanos/USD divided by tokens/million
	breakdown.TotalNanos, err = roundNanos(total)
	if err != nil {
		return Breakdown{}, err
	}
	for _, bucket := range pending {
		bucketNanos, bErr := roundNanos(new(big.Rat).Mul(bucket.amount, big.NewRat(1000, 1)))
		if bErr != nil {
			// TotalNanos already fit in int64 after applying multipliers < 1; display-only
			// pre-multiplier bucket nanos saturate at math.MaxInt64 instead of failing the quote.
			bucketNanos = math.MaxInt64
		}
		breakdown.Buckets = append(breakdown.Buckets, BreakdownBucket{Kind: bucket.kind, Tokens: bucket.tokens, RatePer1M: bucket.rate, Nanos: bucketNanos})
	}
	return breakdown, nil
}

// CostNanos prices a request at the base rates with a 1x channel. It is the
// tier-free form Quote reduces to; the request lock always calls Quote.
func (p ModelPrice) CostNanos(input, output, cacheRead, cacheWrite int64) (int64, error) {
	price := p
	price.Tiers = nil
	breakdown, err := Quote(price, 1, Tokens{Input: input, Output: output, CacheRead: cacheRead, CacheWrite: cacheWrite}, 0, "")
	return breakdown.TotalNanos, err
}

// exactDecimal reads a float through its shortest decimal spelling, so 0.1 is
// one tenth rather than the binary fraction nearest to it.
func exactDecimal(value float64) (*big.Rat, error) {
	rate, ok := new(big.Rat).SetString(strconv.FormatFloat(value, 'g', -1, 64))
	if !ok {
		return nil, fmt.Errorf("invalid decimal rate")
	}
	return rate, nil
}

func roundNanos(value *big.Rat) (int64, error) {
	rounded, remainder := new(big.Int), new(big.Int)
	rounded.QuoRem(value.Num(), value.Denom(), remainder)
	if remainder.Lsh(remainder, 1).Cmp(value.Denom()) >= 0 {
		rounded.Add(rounded, big.NewInt(1))
	}
	if !rounded.IsInt64() {
		return 0, fmt.Errorf("request cost exceeds USD nanos range")
	}
	return rounded.Int64(), nil
}

func clampTokens(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}

// EncodeTiers is the only spelling tiers are stored in. The version trigger
// compares the stored text, so two spellings of the same tiers would mint a new
// price version on every sync; sorting and a fixed field order make the text a
// function of the tiers alone.
func EncodeTiers(tiers []PriceTier) (string, error) {
	if len(tiers) == 0 {
		return "[]", nil
	}
	encoded, err := json.Marshal(CanonicalTiers(tiers))
	if err != nil {
		return "", fmt.Errorf("encode price tiers: %w", err)
	}
	return string(encoded), nil
}

// CanonicalTiers orders tiers the way they are stored, so a tie between two
// equally ranked tiers resolves the same before and after a round trip. Tiers
// without a service tier keep the order they always had, so a price without
// service-tier rules stores the same text as before they existed.
func CanonicalTiers(tiers []PriceTier) []PriceTier {
	if len(tiers) == 0 {
		return []PriceTier{}
	}
	sorted := make([]PriceTier, len(tiers))
	copy(sorted, tiers)
	for i := range sorted {
		sorted[i].ServiceTiers = canonicalServiceTiers(sorted[i].ServiceTiers)
		sorted[i].Weekdays = canonicalWeekdays(sorted[i].Weekdays, sorted[i].HasWindow())
		sorted[i].HolidayCalendar = NormalizeHolidayCalendar(sorted[i].HolidayCalendar)
		sorted[i].ExcludeDates = canonicalExcludeDates(sorted[i].ExcludeDates)
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		left, right := sorted[i], sorted[j]
		if lane := strings.Compare(strings.Join(left.ServiceTiers, ","), strings.Join(right.ServiceTiers, ",")); lane != 0 {
			return lane < 0
		}
		if left.MinPromptTokens != right.MinPromptTokens {
			return left.MinPromptTokens < right.MinPromptTokens
		}
		if left.HasWindow() != right.HasWindow() {
			return !left.HasWindow()
		}
		if left.HasWindow() && *left.UTCStart != *right.UTCStart {
			return *left.UTCStart < *right.UTCStart
		}
		return false
	})
	return sorted
}

// DecodeTiers reads stored tiers; an empty column is no tiers. The result is
// never nil, so the wire always carries a list.
func DecodeTiers(value string) ([]PriceTier, error) {
	if value == "" || value == "[]" {
		return []PriceTier{}, nil
	}
	var tiers []PriceTier
	if err := json.Unmarshal([]byte(value), &tiers); err != nil {
		return nil, fmt.Errorf("decode price tiers: %w", err)
	}
	return tiers, nil
}
