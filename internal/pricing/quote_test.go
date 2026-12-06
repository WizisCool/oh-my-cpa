package pricing

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"testing"
	"time"
)

// legacyCostNanos is the formula every request was priced with before tiers and
// channel multipliers existed, kept verbatim as the parity reference.
func legacyCostNanos(p ModelPrice, input, output, cacheRead, cacheWrite int64) (int64, error) {
	uncached := clampTokens(input)
	uncached -= min(uncached, clampTokens(cacheRead))
	uncached -= min(uncached, clampTokens(cacheWrite))
	total := new(big.Rat)
	for _, bucket := range []struct {
		tokens int64
		rate   float64
	}{
		{uncached, p.PromptPricePer1M}, {clampTokens(output), p.CompletionPer1M},
		{clampTokens(cacheRead), p.CacheReadPer1M}, {clampTokens(cacheWrite), p.CacheWritePer1M},
	} {
		rate, ok := new(big.Rat).SetString(strconv.FormatFloat(bucket.rate, 'g', -1, 64))
		if !ok {
			return 0, fmt.Errorf("invalid decimal rate")
		}
		total.Add(total, rate.Mul(rate, new(big.Rat).SetInt64(bucket.tokens)))
	}
	multiplier, _ := new(big.Rat).SetString(strconv.FormatFloat(p.PriceMultiplier, 'g', -1, 64))
	total.Mul(total, multiplier)
	total.Mul(total, big.NewRat(1000, 1))
	rounded, remainder := new(big.Int), new(big.Int)
	rounded.QuoRem(total.Num(), total.Denom(), remainder)
	if remainder.Lsh(remainder, 1).Cmp(total.Denom()) >= 0 {
		rounded.Add(rounded, big.NewInt(1))
	}
	if !rounded.IsInt64() {
		return 0, fmt.Errorf("overflow")
	}
	return rounded.Int64(), nil
}

func TestCostNanosExactRoundingAndOverflow(t *testing.T) {
	t.Parallel()
	p := ModelPrice{Model: "m", PromptPricePer1M: 0.0005, PriceMultiplier: 1}
	n, err := p.CostNanos(1, 0, 0, 0)
	if err != nil || n != 1 {
		t.Fatalf("half nano: %d %v", n, err)
	}
	p.PromptPricePer1M = 0.01
	n, err = p.CostNanos(1_000_000, 0, 0, 0)
	if err != nil || n != 10_000_000 {
		t.Fatalf("decimal: %d %v", n, err)
	}
	p.PromptPricePer1M = math.MaxFloat64
	if _, err = p.CostNanos(math.MaxInt64, 0, 0, 0); err == nil {
		t.Fatal("overflow accepted")
	}
	p.PromptPricePer1M = 1
	n, err = p.CostNanos(math.MaxInt64, 0, math.MaxInt64, math.MaxInt64)
	if err != nil || n != 0 {
		t.Fatalf("token subtraction overflow: %d %v", n, err)
	}
}

// A request with no tiers and a 1x channel must cost exactly what it cost before
// tiers existed, or historical and new totals would disagree.
func FuzzQuoteLegacyParity(f *testing.F) {
	f.Add(3.0, 15.0, 0.3, 3.75, 1.2, int64(120_000), int64(4_000), int64(80_000), int64(10_000))
	f.Add(0.0005, 0.0, 0.0, 0.0, 1.0, int64(1), int64(0), int64(0), int64(0))
	f.Add(0.0416666666666667, 0.1, 0.01, 0.0, 0.7, int64(-5), int64(99), int64(1_000), int64(0))
	f.Fuzz(func(t *testing.T, prompt, completion, cacheRead, cacheWrite, multiplier float64, input, output, read, write int64) {
		price := ModelPrice{Model: "m", PromptPricePer1M: prompt, CompletionPer1M: completion,
			CacheReadPer1M: cacheRead, CacheWritePer1M: cacheWrite, PriceMultiplier: multiplier}
		if price.ValidateRates() != nil {
			return
		}
		want, wantErr := legacyCostNanos(price, input, output, read, write)
		got, err := Quote(price, 1, Tokens{Input: input, Output: output, CacheRead: read, CacheWrite: write}, 0, "")
		if (wantErr != nil) != (err != nil) {
			t.Fatalf("error mismatch: legacy=%v quote=%v", wantErr, err)
		}
		if err == nil && got.TotalNanos != want {
			t.Fatalf("quote %d != legacy %d", got.TotalNanos, want)
		}
	})
}

// Both multipliers are exact fractions applied before one rounding: rounding
// after each would be one nano off here.
func TestQuoteRoundsOnceAcrossMultipliers(t *testing.T) {
	t.Parallel()
	price := ModelPrice{Model: "m", PromptPricePer1M: 0.001, PriceMultiplier: 1.5}
	// One token at $0.001/1M is exactly 1 nano. Rounding after each multiplier
	// gives 1.5 → 2, then 2 × 0.3 = 0.6 → 1; one rounding of 1 × 1.5 × 0.3 = 0.45
	// gives 0.
	breakdown, err := Quote(price, 0.3, Tokens{Input: 1}, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if breakdown.TotalNanos != 0 {
		t.Fatalf("total = %d, want 0 (one rounding of 0.45 nanos)", breakdown.TotalNanos)
	}
	breakdown, err = Quote(ModelPrice{Model: "m", PromptPricePer1M: 2, PriceMultiplier: 1}, 0.3, Tokens{Input: 1_000_000}, 0, "")
	if err != nil || breakdown.TotalNanos != 600_000_000 {
		t.Fatalf("channel multiplier: %+v %v", breakdown, err)
	}
	if breakdown.ChannelMultiplier != 0.3 || breakdown.ModelMultiplier != 1 {
		t.Fatalf("multipliers not reported: %+v", breakdown)
	}
}

func ptr[T any](value T) *T { return &value }

func longContextPrice() ModelPrice {
	return ModelPrice{Model: "m", PromptPricePer1M: 3, CompletionPer1M: 15, CacheReadPer1M: 0.3, CacheWritePer1M: 3.75, PriceMultiplier: 1,
		Tiers: []PriceTier{
			{MinPromptTokens: 200_000, PromptPricePer1M: ptr(6.0), CompletionPer1M: ptr(22.5)},
			{MinPromptTokens: 500_000, PromptPricePer1M: ptr(9.0)},
		}}
}

func TestQuoteLongContextBoundary(t *testing.T) {
	t.Parallel()
	price := longContextPrice()
	below, err := Quote(price, 1, Tokens{Input: 199_999, Output: 1_000_000}, 0, "")
	if err != nil || below.TierIndex != nil || below.TotalNanos != (199_999*3+15_000_000)*1000 {
		t.Fatalf("below threshold: %+v %v", below, err)
	}
	at, err := Quote(price, 1, Tokens{Input: 200_000, Output: 1_000_000}, 0, "")
	if err != nil || at.TierIndex == nil || *at.TierIndex != 0 {
		t.Fatalf("threshold not applied: %+v %v", at, err)
	}
	if at.TotalNanos != (200_000*6+22_500_000)*1000 {
		t.Fatalf("tier rates: %d", at.TotalNanos)
	}
	// Cached tokens count toward the threshold: 150k cached + 60k fresh is a
	// 210k-token prompt, billed at the tier's cache rate — inherited here.
	cached, err := Quote(price, 1, Tokens{Input: 210_000, CacheRead: 150_000}, 0, "")
	if err != nil || cached.TierIndex == nil {
		t.Fatalf("cached tokens ignored for the threshold: %+v %v", cached, err)
	}
	if want := int64(60_000*6+150_000*0.3) * 1000; cached.TotalNanos != want {
		t.Fatalf("inherited cache rate: %d want %d", cached.TotalNanos, want)
	}
	// The highest eligible threshold wins; its missing completion rate inherits
	// the base, not the lower tier.
	highest, err := Quote(price, 1, Tokens{Input: 600_000, Output: 1_000_000}, 0, "")
	if err != nil || highest.TierIndex == nil || *highest.TierIndex != 1 {
		t.Fatalf("highest tier not chosen: %+v %v", highest, err)
	}
	if highest.TotalNanos != (600_000*9+15_000_000)*1000 {
		t.Fatalf("tiers stacked or inherited from the wrong tier: %d", highest.TotalNanos)
	}
}

func at(hour, minute int) int64 {
	return time.Date(2026, 9, 28, hour, minute, 0, 0, time.UTC).UnixMilli()
}

func TestQuoteWrappingWindow(t *testing.T) {
	t.Parallel()
	price := ModelPrice{Model: "m", PromptPricePer1M: 1, PriceMultiplier: 1,
		Tiers: []PriceTier{{UTCStart: ptr(1600), UTCEnd: ptr(0), PromptPricePer1M: ptr(0.5)}}}
	cases := []struct {
		hour, minute int
		discounted   bool
	}{{15, 59, false}, {16, 0, true}, {23, 59, true}, {0, 0, false}, {8, 30, false}}
	for _, tc := range cases {
		breakdown, err := Quote(price, 1, Tokens{Input: 1_000_000}, at(tc.hour, tc.minute), "")
		if err != nil {
			t.Fatal(err)
		}
		if (breakdown.TierIndex != nil) != tc.discounted {
			t.Fatalf("%02d:%02d discounted=%v, want %v", tc.hour, tc.minute, breakdown.TierIndex != nil, tc.discounted)
		}
	}
	complement := ModelPrice{Model: "m", PromptPricePer1M: 1, PriceMultiplier: 1,
		Tiers: []PriceTier{{UTCStart: ptr(0), UTCEnd: ptr(1600), PromptPricePer1M: ptr(0.5)}}}
	for _, tc := range cases {
		breakdown, _ := Quote(complement, 1, Tokens{Input: 1}, at(tc.hour, tc.minute), "")
		if (breakdown.TierIndex != nil) == tc.discounted {
			t.Fatalf("0000-1600 is not the complement at %02d:%02d", tc.hour, tc.minute)
		}
	}
	if _, ok := SelectTier([]PriceTier{{UTCStart: ptr(900), UTCEnd: ptr(900)}}, 0, at(9, 0), ""); ok {
		t.Fatal("an empty window applied")
	}
}

// Among tiers that all apply, the highest threshold wins, then a windowed tier
// over an unwindowed one.
func TestSelectTierPicksExactlyOne(t *testing.T) {
	t.Parallel()
	tiers := []PriceTier{
		{MinPromptTokens: 100},
		{UTCStart: ptr(0), UTCEnd: ptr(2359)},
		{MinPromptTokens: 100, UTCStart: ptr(0), UTCEnd: ptr(2359)},
	}
	index, ok := SelectTier(tiers, 500, at(12, 0), "")
	if !ok || index != 2 {
		t.Fatalf("selected %d, want the windowed threshold tier", index)
	}
	index, ok = SelectTier(tiers, 50, at(12, 0), "")
	if !ok || index != 1 {
		t.Fatalf("selected %d, want the window-only tier", index)
	}
}

// A version written under the retired models.dev source stays priceable.
func TestQuoteAcceptsLegacyModelsDevVersion(t *testing.T) {
	t.Parallel()
	legacy := ModelPrice{Model: "m", PromptPricePer1M: 1, PriceMultiplier: 1, Source: SourceModelsDev}
	if _, err := Quote(legacy, 1, Tokens{Input: 10}, 0, ""); err != nil {
		t.Fatalf("legacy version refused: %v", err)
	}
	if err := legacy.ValidateWrite(); err == nil {
		t.Fatal("a new write under the retired source was accepted")
	}
}

func TestTiersJSONCanonical(t *testing.T) {
	t.Parallel()
	first := []PriceTier{
		{UTCStart: ptr(1600), UTCEnd: ptr(0), PromptPricePer1M: ptr(0.0825)},
		{MinPromptTokens: 200_000, PromptPricePer1M: ptr(6.0)},
		{UTCStart: ptr(0), UTCEnd: ptr(1600), PromptPricePer1M: ptr(0.132)},
	}
	second := []PriceTier{first[1], first[2], first[0]}
	a, err := EncodeTiers(first)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := EncodeTiers(second)
	if a != b {
		t.Fatalf("encoding depends on order:\n%s\n%s", a, b)
	}
	decoded, err := DecodeTiers(a)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := EncodeTiers(decoded)
	if again != a {
		t.Fatalf("round trip changed the text:\n%s\n%s", a, again)
	}
	if empty, _ := EncodeTiers(nil); empty != "[]" {
		t.Fatalf("empty tiers = %q", empty)
	}
}

func TestModelPriceValidation(t *testing.T) {
	t.Parallel()
	valid := func() ModelPrice { return ModelPrice{Model: "gpt-x", PriceMultiplier: 1, Source: SourceManual} }
	row := valid()
	if err := row.ValidateWrite(); err != nil {
		t.Fatalf("valid row rejected: %v", err)
	}
	for name, mutate := range map[string]func(*ModelPrice){
		"negative":       func(p *ModelPrice) { p.PromptPricePer1M = -1 },
		"zero multi":     func(p *ModelPrice) { p.PriceMultiplier = 0 },
		"nan":            func(p *ModelPrice) { p.CacheReadPer1M = math.NaN() },
		"unknown source": func(p *ModelPrice) { p.Source = "whatever" },
		"half window":    func(p *ModelPrice) { p.Tiers = []PriceTier{{UTCStart: ptr(100)}} },
		"bad hhmm":       func(p *ModelPrice) { p.Tiers = []PriceTier{{UTCStart: ptr(1260), UTCEnd: ptr(0)}} },
		"no condition":   func(p *ModelPrice) { p.Tiers = []PriceTier{{PromptPricePer1M: ptr(1.0)}} },
		"negative tier":  func(p *ModelPrice) { p.Tiers = []PriceTier{{MinPromptTokens: 5, PromptPricePer1M: ptr(-1.0)}} },
	} {
		row := valid()
		mutate(&row)
		if err := row.ValidateWrite(); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

func utcMS(year int, month time.Month, day, hour, minute int) int64 {
	return time.Date(year, month, day, hour, minute, 0, 0, time.UTC).UnixMilli()
}

// A vendor bills its off-peak hours on its own clock: 00:30–08:30 in Beijing is
// 16:30–00:30 UTC, and reading the same digits as UTC would discount the wrong
// half of the day.
func TestQuoteWindowIsReadInTheTiersOwnZone(t *testing.T) {
	t.Parallel()
	offPeak := PriceTier{UTCStart: ptr(30), UTCEnd: ptr(830), TimeZone: "Asia/Shanghai", PromptPricePer1M: ptr(1.0)}
	price := ModelPrice{Model: "m", PromptPricePer1M: 2, PriceMultiplier: 1, Tiers: []PriceTier{offPeak}}
	for _, test := range []struct {
		name        string
		timestampMS int64
		wantTier    bool
	}{
		{"01:00 in Beijing", utcMS(2026, 10, 6, 17, 0), true},
		{"window start is inclusive", utcMS(2026, 10, 6, 16, 30), true},
		{"window end is exclusive", utcMS(2026, 10, 7, 0, 30), false},
		{"20:00 in Beijing, 01:00 would be UTC", utcMS(2026, 10, 6, 12, 0), false},
		{"01:00 UTC is 09:00 in Beijing", utcMS(2026, 10, 6, 1, 0), false},
	} {
		breakdown, err := Quote(price, 1, Tokens{Input: 1_000_000}, test.timestampMS, "")
		if err != nil || (breakdown.TierIndex != nil) != test.wantTier {
			t.Errorf("%s: tier applied = %v, want %v (%v)", test.name, breakdown.TierIndex != nil, test.wantTier, err)
		}
	}
	// The same digits without a zone stay a UTC window, as every stored tier is.
	price.Tiers[0].TimeZone = ""
	if breakdown, _ := Quote(price, 1, Tokens{Input: 1}, utcMS(2026, 10, 6, 1, 0), ""); breakdown.TierIndex == nil {
		t.Error("a tier without a zone must read its window in UTC")
	}
}

// A named zone follows the vendor's wall clock across daylight saving, which a
// window converted to UTC once cannot.
func TestQuoteZonedWindowFollowsDaylightSaving(t *testing.T) {
	t.Parallel()
	price := ModelPrice{Model: "m", PromptPricePer1M: 2, PriceMultiplier: 1, Tiers: []PriceTier{
		{UTCStart: ptr(900), UTCEnd: ptr(1700), TimeZone: "America/New_York", PromptPricePer1M: ptr(4.0)},
	}}
	for _, test := range []struct {
		name        string
		timestampMS int64
		wantTier    bool
	}{
		{"09:30 EST", utcMS(2026, 1, 15, 14, 30), true},
		{"09:30 EDT", utcMS(2026, 7, 15, 13, 30), true},
		{"08:30 EDT, 09:30 by the winter offset", utcMS(2026, 7, 15, 12, 30), false},
		{"17:30 EDT", utcMS(2026, 7, 15, 21, 30), false},
	} {
		if index, ok := SelectTier(price.Tiers, 1, test.timestampMS, ""); ok != test.wantTier {
			t.Errorf("%s: selected %d %v, want applied=%v", test.name, index, ok, test.wantTier)
		}
	}
}

func TestTierTimeZoneValidationAndEncoding(t *testing.T) {
	t.Parallel()
	window := func(zone string) []PriceTier {
		return []PriceTier{{UTCStart: ptr(30), UTCEnd: ptr(830), TimeZone: zone}}
	}
	for _, zone := range []string{"Mars/Phobos", "Local", "../etc/passwd", "UTC+8"} {
		if err := ValidateTiers(window(zone)); err == nil {
			t.Errorf("time zone %q accepted", zone)
		}
	}
	for _, zone := range []string{"", "UTC", "Asia/Shanghai", "Etc/GMT-8"} {
		if err := ValidateTiers(window(zone)); err != nil {
			t.Errorf("time zone %q refused: %v", zone, err)
		}
	}
	if err := ValidateTiers([]PriceTier{{MinPromptTokens: 200_000, TimeZone: "Asia/Shanghai"}}); err == nil {
		t.Error("a time zone without a window accepted")
	}
	// A tier without a zone keeps its stored spelling, so the version trigger sees
	// no change on rows written before zones existed.
	encoded, err := EncodeTiers(window(""))
	if err != nil || encoded != `[{"utc_start":30,"utc_end":830}]` {
		t.Fatalf("zone-free spelling changed: %s %v", encoded, err)
	}
	encoded, err = EncodeTiers(window("Asia/Shanghai"))
	if err != nil || encoded != `[{"utc_start":30,"utc_end":830,"time_zone":"Asia/Shanghai"}]` {
		t.Fatalf("zoned spelling: %s %v", encoded, err)
	}
	decoded, err := DecodeTiers(encoded)
	if err != nil || len(decoded) != 1 || decoded[0].TimeZone != "Asia/Shanghai" {
		t.Fatalf("round trip: %+v %v", decoded, err)
	}
}

func shanghaiMS(year int, month time.Month, day, hour, minute int) int64 {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		panic(err)
	}
	return time.Date(year, month, day, hour, minute, 0, 0, loc).UnixMilli()
}

// DeepSeek's peak/off-peak schedule in Asia/Shanghai: 09:00-12:00 and
// 14:00-18:00 Mon-Fri excluding Chinese public holidays cost 2x the off-peak
// base rate; all weekend hours (including State Council makeup workdays) and
// public holidays in full stay at 1x.
func TestQuoteWeekdayAndChinaHolidaySchedule(t *testing.T) {
	t.Parallel()
	price := ModelPrice{
		Model:            "deepseek-flash",
		PromptPricePer1M: 0.15,
		CompletionPer1M:  0.60,
		CacheReadPer1M:   0.003,
		CacheWritePer1M:  0.15,
		PriceMultiplier:  1,
		Source:           SourceManual,
		Tiers: []PriceTier{
			{
				UTCStart:         ptr(900),
				UTCEnd:           ptr(1200),
				TimeZone:         "Asia/Shanghai",
				Weekdays:         []int{1, 2, 3, 4, 5},
				HolidayCalendar:  HolidayCalendarCN,
				PromptPricePer1M: ptr(0.30),
				CompletionPer1M:  ptr(1.20),
				CacheReadPer1M:   ptr(0.006),
				CacheWritePer1M:  ptr(0.30),
			},
			{
				UTCStart:         ptr(1400),
				UTCEnd:           ptr(1800),
				TimeZone:         "Asia/Shanghai",
				Weekdays:         []int{1, 2, 3, 4, 5},
				HolidayCalendar:  HolidayCalendarCN,
				PromptPricePer1M: ptr(0.30),
				CompletionPer1M:  ptr(1.20),
				CacheReadPer1M:   ptr(0.006),
				CacheWritePer1M:  ptr(0.30),
			},
		},
	}

	cases := []struct {
		name     string
		atMS     int64
		wantPeak bool
	}{
		{"ordinary Monday 10:00", shanghaiMS(2026, 4, 13, 10, 0), true},
		{"ordinary Monday 13:00", shanghaiMS(2026, 4, 13, 13, 0), false},
		{"ordinary Monday 15:00", shanghaiMS(2026, 4, 13, 15, 0), true},
		{"ordinary Friday 09:00 inclusive", shanghaiMS(2026, 4, 17, 9, 0), true},
		{"ordinary Friday 12:00 exclusive", shanghaiMS(2026, 4, 17, 12, 0), false},
		{"ordinary Saturday 10:00", shanghaiMS(2026, 4, 18, 10, 0), false},
		{"ordinary Sunday 10:00", shanghaiMS(2026, 4, 19, 10, 0), false},
		// State Council weekend makeup workdays remain Sat/Sun -> off-peak (1x).
		{"2026-01-04 Sunday makeup workday 10:00", shanghaiMS(2026, 1, 4, 10, 0), false},
		{"2026-02-14 Saturday makeup workday 10:00", shanghaiMS(2026, 2, 14, 10, 0), false},
		{"2026-05-09 Saturday makeup workday 15:00", shanghaiMS(2026, 5, 9, 15, 0), false},
		{"2026-09-20 Sunday makeup workday 10:00", shanghaiMS(2026, 9, 20, 10, 0), false},
		{"2026-10-10 Saturday makeup workday 10:00", shanghaiMS(2026, 10, 10, 10, 0), false},
		// Chinese public holidays on Mon-Fri -> off-peak (1x) across 2025-2027.
		{"2025-01-01 New Year Wednesday 10:00", shanghaiMS(2025, 1, 1, 10, 0), false},
		{"2025-10-06 National Day Monday 10:00", shanghaiMS(2025, 10, 6, 10, 0), false},
		{"2026-02-16 Spring Festival Monday 10:00", shanghaiMS(2026, 2, 16, 10, 0), false},
		{"2026-04-06 Qingming Monday 10:00", shanghaiMS(2026, 4, 6, 10, 0), false},
		{"2026-05-04 Labor Day Monday 15:00", shanghaiMS(2026, 5, 4, 15, 0), false},
		{"2026-10-05 National Day Monday 10:00", shanghaiMS(2026, 10, 5, 10, 0), false},
		{"2027-02-08 Spring Festival Monday 10:00", shanghaiMS(2027, 2, 8, 10, 0), false},
		{"2027-04-05 Qingming Monday 10:00", shanghaiMS(2027, 4, 5, 10, 0), false},
		{"2027-06-09 Dragon Boat Wednesday 10:00", shanghaiMS(2027, 6, 9, 10, 0), false},
		{"2027-09-15 Mid-Autumn Wednesday 15:00", shanghaiMS(2027, 9, 15, 15, 0), false},
		// First working day right after holiday resumes peak pricing.
		{"2026-04-07 Tuesday after Qingming 10:00", shanghaiMS(2026, 4, 7, 10, 0), true},
		{"2026-10-08 Thursday after National Day 15:00", shanghaiMS(2026, 10, 8, 15, 0), true},
		// Dates outside the bundled 2025-2027 cn table are treated as ordinary calendar days
		// unless supplemented with exclude_dates (so future years keep weekday peak pricing).
		{"2030-01-04 Friday outside bundled years 10:00", shanghaiMS(2030, 1, 4, 10, 0), true},
	}

	for _, tc := range cases {
		breakdown, err := Quote(price, 1, Tokens{Input: 1_000_000}, tc.atMS, "")
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.name, err)
		}
		gotPeak := breakdown.TierIndex != nil
		if gotPeak != tc.wantPeak {
			t.Errorf("%s: peak=%v, want %v (nanos=%d)", tc.name, gotPeak, tc.wantPeak, breakdown.TotalNanos)
		}
		wantNanos := int64(150_000_000)
		if tc.wantPeak {
			wantNanos = 300_000_000
		}
		if breakdown.TotalNanos != wantNanos {
			t.Errorf("%s: nanos=%d, want %d", tc.name, breakdown.TotalNanos, wantNanos)
		}
	}
}

func TestQuoteCustomExcludeDatesAndCrossMidnight(t *testing.T) {
	t.Parallel()
	// Cross-midnight window 22:00-02:00 in Asia/Shanghai, Mon-Fri, excluding 2026-11-11 and 2026-11-16..2026-11-18.
	// Weekday and excluded-date checks read the instant's own civil date in Asia/Shanghai so
	// weekends and excluded dates stay excluded in full (00:00-24:00).
	tiers := []PriceTier{{
		UTCStart:     ptr(2200),
		UTCEnd:       ptr(200),
		TimeZone:     "Asia/Shanghai",
		Weekdays:     []int{1, 2, 3, 4, 5},
		ExcludeDates: []string{"2026-11-11", "2026-11-16..2026-11-18"},
	}}
	for _, tc := range []struct {
		name  string
		atMS  int64
		match bool
	}{
		{"Friday 23:00 applies", shanghaiMS(2026, 11, 6, 23, 0), true},
		{"Saturday 00:30 excluded by Saturday weekday", shanghaiMS(2026, 11, 7, 0, 30), false},
		{"Monday 01:00 applies on Monday civil date", shanghaiMS(2026, 11, 9, 1, 0), true},
		{"excluded single date 2026-11-11 00:30", shanghaiMS(2026, 11, 11, 0, 30), false},
		{"excluded single date 2026-11-11 23:30", shanghaiMS(2026, 11, 11, 23, 30), false},
		{"day after excluded date 2026-11-12 00:30 applies", shanghaiMS(2026, 11, 12, 0, 30), true},
		{"excluded range middle 2026-11-17 22:30", shanghaiMS(2026, 11, 17, 22, 30), false},
		{"excluded range end inclusive 2026-11-18 01:00", shanghaiMS(2026, 11, 18, 1, 0), false},
		{"day after range 2026-11-19 01:00 applies", shanghaiMS(2026, 11, 19, 1, 0), true},
	} {
		if _, ok := SelectTier(tiers, 1, tc.atMS, ""); ok != tc.match {
			t.Errorf("%s: match=%v, want %v", tc.name, ok, tc.match)
		}
	}

	// Fail closed on unvalidated/corrupt stored calendar or date specs in SelectTier.
	if _, ok := SelectTier([]PriceTier{{UTCStart: ptr(0), UTCEnd: ptr(2359), HolidayCalendar: "unknown"}}, 1, shanghaiMS(2026, 4, 13, 10, 0), ""); ok {
		t.Error("unknown stored holiday_calendar must fail closed")
	}
	if _, ok := SelectTier([]PriceTier{{UTCStart: ptr(0), UTCEnd: ptr(2359), Weekdays: []int{}}}, 1, shanghaiMS(2026, 4, 13, 10, 0), ""); ok {
		t.Error("explicit empty weekdays must fail closed")
	}
	if _, ok := SelectTier([]PriceTier{{UTCStart: ptr(0), UTCEnd: ptr(2359), ExcludeDates: []string{"bad-date"}}}, 1, shanghaiMS(2026, 4, 13, 10, 0), ""); ok {
		t.Error("malformed stored exclude_dates must fail closed")
	}
}

func TestTierWeekdayAndExcludeDateValidationAndCanonicalEncoding(t *testing.T) {
	t.Parallel()
	// All 7 weekdays normalize to omitted so default all-day windows keep byte-identical tiers_json.
	allDays, err := EncodeTiers([]PriceTier{{UTCStart: ptr(900), UTCEnd: ptr(1200), Weekdays: []int{7, 6, 5, 4, 3, 2, 1}}})
	if err != nil || allDays != `[{"utc_start":900,"utc_end":1200}]` {
		t.Fatalf("all-7 weekdays encoding = %s (%v), want omitted weekdays", allDays, err)
	}

	weekend := []PriceTier{{Weekdays: []int{7, 6}, TimeZone: "Asia/Shanghai", PromptPricePer1M: ptr(0.15)}}
	if err := ValidateTiers(weekend); err != nil {
		t.Fatalf("weekday-only schedule: %v", err)
	}
	encodedWeekend, err := EncodeTiers(weekend)
	if err != nil || encodedWeekend != `[{"time_zone":"Asia/Shanghai","weekdays":[6,7],"prompt_price_per_1m":0.15}]` {
		t.Fatalf("weekday-only encoding = %s (%v)", encodedWeekend, err)
	}
	decodedWeekend, err := DecodeTiers(encodedWeekend)
	if err != nil {
		t.Fatal(err)
	}
	// On the billing clock it is already Saturday at 16:00 UTC on Friday.
	saturday := time.Date(2026, 11, 20, 16, 0, 0, 0, time.UTC).UnixMilli()
	if _, ok := SelectTier(decodedWeekend, 1, saturday, ""); !ok {
		t.Error("stored weekend tier did not apply at the start of the billing Saturday")
	}
	if _, ok := SelectTier(decodedWeekend, 1, saturday-1, ""); ok {
		t.Error("stored weekend tier applied on the billing Friday")
	}

	everyDay := []PriceTier{{Weekdays: []int{7, 6, 5, 4, 3, 2, 1}}}
	if got, err := EncodeTiers(everyDay); err != nil || got != `[{"weekdays":[1,2,3,4,5,6,7]}]` {
		t.Fatalf("all-7 weekdays without a window = %s (%v), want explicit weekday schedule", got, err)
	}

	// A weekday rule is more specific than an equal-threshold fallback, but
	// the existing preference for a time window still holds.
	threshold := PriceTier{MinPromptTokens: 200_000}
	scheduled := PriceTier{MinPromptTokens: 200_000, Weekdays: []int{6, 7}}
	window := PriceTier{MinPromptTokens: 200_000, UTCStart: ptr(0), UTCEnd: ptr(100)}
	utcSaturday := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC).UnixMilli()
	if got, ok := SelectTier([]PriceTier{threshold, scheduled}, 200_000, utcSaturday, ""); !ok || got != 1 {
		t.Errorf("weekday rule should beat an unscheduled threshold, got %d (%v)", got, ok)
	}
	if got, ok := SelectTier([]PriceTier{scheduled, window}, 200_000, utcSaturday, ""); !ok || got != 1 {
		t.Errorf("window should beat a weekday-only rule, got %d (%v)", got, ok)
	}
	offDays := []PriceTier{{Weekdays: []int{1}, HolidayCalendar: HolidayCalendarCN}}
	if err := ValidateTiers(offDays); err != nil {
		t.Fatalf("weekday-only schedule with holiday exclusions: %v", err)
	}
	for _, tc := range []struct {
		at   time.Time
		want bool
	}{
		{time.Date(2026, 4, 6, 10, 0, 0, 0, time.UTC), false}, // Qingming
		{time.Date(2026, 4, 13, 10, 0, 0, 0, time.UTC), true},
	} {
		if _, ok := SelectTier(offDays, 1, tc.at.UnixMilli(), ""); ok != tc.want {
			t.Errorf("weekday schedule with cn calendar at %v = %v, want %v", tc.at, ok, tc.want)
		}
	}

	// Unsorted/duplicate weekdays, mixed-case calendar, and overlapping/adjacent dates canonicalize deterministically.
	encoded, err := EncodeTiers([]PriceTier{{
		UTCStart:        ptr(900),
		UTCEnd:          ptr(1200),
		TimeZone:        "Asia/Shanghai",
		Weekdays:        []int{5, 1, 3, 1, 2, 4},
		HolidayCalendar: " CN ",
		ExcludeDates:    []string{"2026-10-02..2026-10-07", "2026-10-01", "2026-01-31", "2026-02-01", "2026-12-31", "2027-01-01", "2026-05-01..2026-05-01"},
	}})
	want := `[{"utc_start":900,"utc_end":1200,"time_zone":"Asia/Shanghai","weekdays":[1,2,3,4,5],"holiday_calendar":"cn","exclude_dates":["2026-01-31..2026-02-01","2026-05-01","2026-10-01..2026-10-07","2026-12-31..2027-01-01"]}]`
	if err != nil || encoded != want {
		t.Fatalf("canonical encoding =\n%s\nwant\n%s\nerr=%v", encoded, want, err)
	}

	// Overlapping equal-start windows keep their stored order so SelectTier's
	// list-order tie-breaker (and weekday-specific rules ahead of an all-day
	// fallback at the same start hour) never flips on save or round-trip.
	overlapping := []PriceTier{
		{UTCStart: ptr(900), UTCEnd: ptr(1800), TimeZone: "Asia/Shanghai", PromptPricePer1M: ptr(2.0)},
		{UTCStart: ptr(900), UTCEnd: ptr(1200), TimeZone: "Asia/Shanghai", PromptPricePer1M: ptr(3.0)},
	}
	encodedOverlap, err := EncodeTiers(overlapping)
	if err != nil {
		t.Fatal(err)
	}
	decodedOverlap, err := DecodeTiers(encodedOverlap)
	if err != nil {
		t.Fatal(err)
	}
	if len(decodedOverlap) != 2 || *decodedOverlap[0].UTCEnd != 1800 || *decodedOverlap[0].PromptPricePer1M != 2.0 {
		t.Fatalf("equal-start overlapping windows reordered: %s", encodedOverlap)
	}
	if idx, ok := SelectTier(decodedOverlap, 1, shanghaiMS(2026, 4, 13, 10, 0), ""); !ok || idx != 0 {
		t.Fatalf("overlapping equal-start tier selected %d (%v), want stored index 0 ($2)", idx, ok)
	}

	// A weekday-specific tier placed before an all-days fallback with the same window stays first.
	fallback := []PriceTier{
		{UTCStart: ptr(900), UTCEnd: ptr(1200), TimeZone: "Asia/Shanghai", Weekdays: []int{1, 2, 3, 4, 5}, PromptPricePer1M: ptr(4.0)},
		{UTCStart: ptr(900), UTCEnd: ptr(1200), TimeZone: "Asia/Shanghai", PromptPricePer1M: ptr(3.0)},
	}
	encodedFallback, err := EncodeTiers(fallback)
	if err != nil {
		t.Fatal(err)
	}
	decodedFallback, err := DecodeTiers(encodedFallback)
	if err != nil {
		t.Fatal(err)
	}
	if idx, ok := SelectTier(decodedFallback, 1, shanghaiMS(2026, 4, 13, 10, 0), ""); !ok || idx != 0 {
		t.Fatalf("weekday tier shadowed by fallback: selected %d (%v), encoded=%s", idx, ok, encodedFallback)
	}
	if idx, ok := SelectTier(decodedFallback, 1, shanghaiMS(2026, 4, 18, 10, 0), ""); !ok || idx != 1 {
		t.Fatalf("weekend fallback not chosen: selected %d (%v)", idx, ok)
	}

	// Empty exclude_dates slice is harmless and canonicalizes to omitted.
	emptyEx, err := EncodeTiers([]PriceTier{{UTCStart: ptr(900), UTCEnd: ptr(1200), ExcludeDates: []string{}}})
	if err != nil || emptyEx != `[{"utc_start":900,"utc_end":1200}]` {
		t.Fatalf("empty exclude_dates = %s (%v)", emptyEx, err)
	}

	tooManyDates := make([]string, maxExcludeDatesPerTier+1)
	for i := range tooManyDates {
		tooManyDates[i] = fmt.Sprintf("2026-01-%02d", (i%28)+1)
	}

	for name, tiers := range map[string][]PriceTier{
		"empty weekdays slice":              {{UTCStart: ptr(900), UTCEnd: ptr(1200), Weekdays: []int{}}},
		"weekday below 1":                   {{UTCStart: ptr(900), UTCEnd: ptr(1200), Weekdays: []int{0}}},
		"weekday above 7":                   {{UTCStart: ptr(900), UTCEnd: ptr(1200), Weekdays: []int{8}}},
		"more than 7 weekdays":              {{UTCStart: ptr(900), UTCEnd: ptr(1200), Weekdays: []int{1, 1, 2, 3, 4, 5, 6, 7}}},
		"empty weekdays without window":     {{MinPromptTokens: 200_000, Weekdays: []int{}}},
		"invalid weekdays without window":   {{Weekdays: []int{8}}},
		"weekday with half a window":        {{Weekdays: []int{6, 7}, UTCStart: ptr(0)}},
		"holiday_calendar without schedule": {{MinPromptTokens: 200_000, HolidayCalendar: HolidayCalendarCN}},
		"exclude_dates without schedule":    {{MinPromptTokens: 200_000, ExcludeDates: []string{"2026-01-01"}}},
		"unknown holiday_calendar":          {{UTCStart: ptr(900), UTCEnd: ptr(1200), HolidayCalendar: "us"}},
		"nonexistent calendar date":         {{UTCStart: ptr(900), UTCEnd: ptr(1200), ExcludeDates: []string{"2026-02-30"}}},
		"reversed date range":               {{UTCStart: ptr(900), UTCEnd: ptr(1200), ExcludeDates: []string{"2026-10-07..2026-10-01"}}},
		"unpadded date":                     {{UTCStart: ptr(900), UTCEnd: ptr(1200), ExcludeDates: []string{"2026-1-1"}}},
		"triple-dot range":                  {{UTCStart: ptr(900), UTCEnd: ptr(1200), ExcludeDates: []string{"2026-01-01..2026-01-02..2026-01-03"}}},
		"too many exclude_dates":            {{UTCStart: ptr(900), UTCEnd: ptr(1200), ExcludeDates: tooManyDates}},
	} {
		if err := ValidateTiers(tiers); err == nil {
			t.Errorf("%s: expected validation error", name)
		}
		// CanonicalTiers must not silently repair invalid tiers before ValidateTiers runs.
		if err := ValidateTiers(CanonicalTiers(tiers)); err == nil {
			t.Errorf("%s: CanonicalTiers masked invalid tier from ValidateTiers", name)
		}
	}
}
