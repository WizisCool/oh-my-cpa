package pricing

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

// TestPBTQuoteMonotonicityNonNegativityAndMultiplierScaling verifies algebraic
// laws of the A1 pricing engine across seeded random token/rate/multiplier tuples.
func TestPBTQuoteMonotonicityNonNegativityAndMultiplierScaling(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(0xA101, 0xC057))
	rates := []float64{0, 0.0005, 0.01, 0.15, 0.3, 1.25, 3, 15, 75}
	mults := []float64{0.01, 0.25, 0.5, 1, 1.2, 1.5, 2.5}

	for i := 0; i < 300; i++ {
		price := ModelPrice{
			Model:            "pbt-model",
			PromptPricePer1M: rates[rng.IntN(len(rates))],
			CompletionPer1M:  rates[rng.IntN(len(rates))],
			CacheReadPer1M:   rates[rng.IntN(len(rates))],
			CacheWritePer1M:  rates[rng.IntN(len(rates))],
			PriceMultiplier:  mults[rng.IntN(len(mults))],
		}
		chanMult := mults[rng.IntN(len(mults))]
		in := rng.Int64N(500_000) - 500 // include negative clamped inputs
		out := rng.Int64N(200_000) - 200
		cr := rng.Int64N(600_000) - 200 // intentionally allow cr+cw > in
		cw := rng.Int64N(600_000) - 200

		toks := Tokens{Input: in, Output: out, CacheRead: cr, CacheWrite: cw}
		got, err := Quote(price, chanMult, toks, 0, "")
		if err != nil {
			t.Fatalf("iter %d: unexpected Quote error: %v", i, err)
		}
		// Law 1: Non-negativity for every bucket and total.
		if got.TotalNanos < 0 {
			t.Fatalf("iter %d: negative TotalNanos=%d", i, got.TotalNanos)
		}
		for _, b := range got.Buckets {
			if b.Tokens < 0 || b.Nanos < 0 {
				t.Fatalf("iter %d: negative bucket %+v", i, b)
			}
		}

		// Law 2: Output token monotonicity (adding completion tokens never lowers cost).
		deltaOut := rng.Int64N(50_000) + 1
		moreOut := toks
		moreOut.Output = clampTokens(out) + deltaOut
		gotMore, err := Quote(price, chanMult, moreOut, 0, "")
		if err != nil {
			t.Fatalf("iter %d: Quote(+out) error: %v", i, err)
		}
		if gotMore.TotalNanos < got.TotalNanos {
			t.Fatalf("iter %d: output monotonicity violated: %d -> %d", i, got.TotalNanos, gotMore.TotalNanos)
		}

		// Law 3: Multiplier monotonicity (larger channel multiplier never lowers cost).
		biggerChan := chanMult * 1.5
		gotScaled, err := Quote(price, biggerChan, toks, 0, "")
		if err != nil {
			t.Fatalf("iter %d: Quote(biggerChan) error: %v", i, err)
		}
		if gotScaled.TotalNanos < got.TotalNanos {
			t.Fatalf("iter %d: multiplier monotonicity violated: %d -> %d", i, got.TotalNanos, gotScaled.TotalNanos)
		}

		// Law 4: Legacy parity when tiers are absent and channelMultiplier == 1.
		gotUnit, err := Quote(price, 1, toks, 0, "")
		if err != nil {
			t.Fatalf("iter %d: Quote(1x) error: %v", i, err)
		}
		legacy, legacyErr := legacyCostNanos(price, in, out, cr, cw)
		if legacyErr != nil || gotUnit.TotalNanos != legacy {
			t.Fatalf("iter %d: Quote(1x)=%d vs legacy=%d (err=%v)", i, gotUnit.TotalNanos, legacy, legacyErr)
		}
	}
}

// TestPBTTierSelectionOrderIndependence verifies INV-PRICE-02: canonical tier
// selection is invariant to permutation of distinct-condition tiers.
func TestPBTTierSelectionOrderIndependence(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(0xA102, 0x71E2))
	u0, u1 := 0, 800
	baseTiers := []PriceTier{
		{MinPromptTokens: 64_000, PromptPricePer1M: ptr(2.0)},
		{MinPromptTokens: 128_000, PromptPricePer1M: ptr(4.0)},
		{UTCStart: &u0, UTCEnd: &u1, PromptPricePer1M: ptr(1.5)},
		{MinPromptTokens: 128_000, UTCStart: &u0, UTCEnd: &u1, PromptPricePer1M: ptr(3.0)},
		{ServiceTiers: []string{"priority"}, PromptPricePer1M: ptr(6.0)},
		{ServiceTiers: []string{"priority"}, MinPromptTokens: 128_000, PromptPricePer1M: ptr(8.0)},
		{Weekdays: []int{1, 2, 3, 4, 5}, TimeZone: "Asia/Shanghai", HolidayCalendar: HolidayCalendarCN, PromptPricePer1M: ptr(2.5)},
	}
	canonical := CanonicalTiers(baseTiers)
	priceRef := ModelPrice{Model: "m", PromptPricePer1M: 1.0, PriceMultiplier: 1.0, Tiers: canonical}

	stamps := []int64{
		time.Date(2026, 4, 15, 2, 0, 0, 0, time.UTC).UnixMilli(),
		time.Date(2026, 4, 15, 14, 0, 0, 0, time.UTC).UnixMilli(),
		time.Date(2026, 10, 1, 4, 0, 0, 0, time.UTC).UnixMilli(), // CN National Day holiday
		time.Date(2026, 4, 18, 4, 0, 0, 0, time.UTC).UnixMilli(), // Saturday
	}
	serviceTiers := []string{"", "priority", "flex"}
	prompts := []int64{1000, 64_000, 128_000, 250_000}

	for trial := 0; trial < 60; trial++ {
		perm := append([]PriceTier(nil), baseTiers...)
		rng.Shuffle(len(perm), func(i, j int) { perm[i], perm[j] = perm[j], perm[i] })
		pricePerm := ModelPrice{Model: "m", PromptPricePer1M: 1.0, PriceMultiplier: 1.0, Tiers: perm}
		for _, ts := range stamps {
			for _, st := range serviceTiers {
				for _, pt := range prompts {
					refQ, err1 := Quote(priceRef, 1, Tokens{Input: pt}, ts, st)
					permQ, err2 := Quote(pricePerm, 1, Tokens{Input: pt}, ts, st)
					if err1 != nil || err2 != nil || refQ.TotalNanos != permQ.TotalNanos {
						t.Fatalf("permutation changed quote for ts=%d st=%q pt=%d: ref=%d(%v) perm=%d(%v)",
							ts, st, pt, refQ.TotalNanos, err1, permQ.TotalNanos, err2)
					}
				}
			}
		}
	}
}

// TestCounterexamplePricingColonTagNeverHijacksBilling reproduces
// PRICING-COLON-TAG-ALIAS-HIJACK: a model with an OpenRouter `:variant` suffix
// must never collapse to the variant tag and match an unrelated catalog entry.
func TestCounterexamplePricingColonTagNeverHijacksBilling(t *testing.T) {
	t.Parallel()
	catalog := NewCatalog([]UpstreamModel{
		{ID: "openai/gpt-5", Author: "openai", PromptPricePer1M: 2.5},
		{ID: "anthropic/claude-opus-4.6", Author: "anthropic", PromptPricePer1M: 15.0},
		{ID: "vendor/online", Author: "vendor", PromptPricePer1M: 0.01},
		{ID: "vendor/free", Author: "vendor", PromptPricePer1M: 0.0},
		{ID: "vendor/thinking", Author: "vendor", PromptPricePer1M: 0.02},
		{ID: "vendor/nitro", Author: "vendor", PromptPricePer1M: 0.03},
	}, time.Now())

	taggedInputs := []string{
		"openai/gpt-5:online",
		"openai/gpt-5:free",
		"anthropic/claude-opus-4-6:thinking",
		"deepseek/deepseek-chat:nitro",
		"gpt-5:online",
		"gpt-5:free",
		"claude-opus-4-6:thinking",
		"deepseek-chat:nitro",
	}
	for _, model := range taggedInputs {
		if stripped := StripProviderPrefix(model); stripped == "online" || stripped == "free" || stripped == "thinking" || stripped == "nitro" {
			t.Errorf("StripProviderPrefix(%q) = %q: collapsed model identity to variant tag", model, stripped)
		}
		if match, ok := catalog.MatchModel(model); ok {
			t.Errorf("MatchModel(%q) hijacked to %q (%s)", model, match.Model.ID, match.Kind)
		}
	}
	// CPA provider:model prefix routing must keep working.
	for _, tc := range []struct {
		input string
		want  string
	}{
		{"openai:gpt-5", "openai/gpt-5"},
		{"relay:online", "vendor/online"},
		{"relay/openai/gpt-5", "openai/gpt-5"},
	} {
		match, ok := catalog.MatchModel(tc.input)
		if !ok || match.Model.ID != tc.want {
			t.Errorf("MatchModel(%q) = (%q, %v), want (%q, true)", tc.input, match.Model.ID, ok, tc.want)
		}
	}
}

// TestCounterexampleQuoteLowMultiplierPreBucketOverflow reproduces
// PRICING-BUCKET-PRE-MULTIPLIER-OVERFLOW: when PriceMultiplier*channelMultiplier < 1
// keeps TotalNanos safely inside int64, Quote must match legacyCostNanos instead
// of failing on display-only pre-multiplier bucket rounding.
func TestCounterexampleQuoteLowMultiplierPreBucketOverflow(t *testing.T) {
	t.Parallel()
	price := ModelPrice{
		Model:            "m",
		PromptPricePer1M: 1_000_000,
		PriceMultiplier:  0.01,
	}
	toks := Tokens{Input: 10_000_000_000} // unmultiplied nanos = 1e19 > MaxInt64, multiplied = 1e17 <= MaxInt64
	want, legacyErr := legacyCostNanos(price, toks.Input, 0, 0, 0)
	if legacyErr != nil {
		t.Fatalf("legacyCostNanos unexpectedly failed: %v", legacyErr)
	}
	got, err := Quote(price, 1, toks, 0, "")
	if err != nil {
		t.Fatalf("Quote failed on pre-multiplier bucket overflow while TotalNanos=%d fits int64: %v", want, err)
	}
	if got.TotalNanos != want {
		t.Fatalf("Quote TotalNanos = %d, want %d", got.TotalNanos, want)
	}
	// With channelMultiplier = 0.01 as well:
	gotChan, err := Quote(price, 0.01, toks, 0, "")
	if err != nil || gotChan.TotalNanos != 1_000_000_000_000_000 {
		t.Fatalf("Quote(chan=0.01) = (%+v, %v), want TotalNanos=1e15", gotChan, err)
	}
	// Genuine TotalNanos overflow must still error.
	if _, err := Quote(ModelPrice{Model: "m", PromptPricePer1M: 1_000_000, PriceMultiplier: 1}, 1, Tokens{Input: 10_000_000_000}, 0, ""); err == nil {
		t.Fatal("expected overflow error when TotalNanos itself exceeds math.MaxInt64")
	}
	if got.Buckets[0].Nanos != math.MaxInt64 {
		t.Fatalf("invalid saturated display bucket: %+v", got.Buckets[0])
	}
}

// TestPBTEndpointSelectionNeverDowngradesFirstPartyToReseller verifies INV-PRICE-03.
func TestPBTEndpointSelectionNeverDowngradesFirstPartyToReseller(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(0xA103, 0xE2D9))
	for i := 0; i < 100; i++ {
		firstPartyPrice := 1.0 + float64(rng.IntN(50))
		resellerPrice := 0.01 + float64(rng.IntN(100))*0.01 // arbitrarily cheaper reseller
		mkPricing := func(p, c float64) map[string]json.RawMessage {
			return map[string]json.RawMessage{
				"prompt":     json.RawMessage(fmt.Sprintf(`"%g"`, p/1e6)),
				"completion": json.RawMessage(fmt.Sprintf(`"%g"`, c/1e6)),
			}
		}
		endpoints := []OpenRouterEndpoint{
			{ProviderName: fmt.Sprintf("Reseller-%d", i), Tag: "reseller", Status: 0, Pricing: mkPricing(resellerPrice, resellerPrice)},
			{ProviderName: "OpenAI", Tag: "openai", Status: 0, Pricing: mkPricing(firstPartyPrice, firstPartyPrice*3)},
			{ProviderName: "OpenAI", Tag: "openai/disabled", Status: -1, Pricing: mkPricing(0.001, 0.001)},
		}
		rng.Shuffle(len(endpoints), func(a, b int) { endpoints[a], endpoints[b] = endpoints[b], endpoints[a] })
		selected, _, ok := SelectPreferredEndpoint(UpstreamModel{ID: "openai/gpt-5", Author: "openai"}, endpoints)
		if !ok {
			t.Fatalf("iter %d: expected preferred endpoint", i)
		}
		if selected.ProviderName != "OpenAI" || selected.Status < 0 || selected.Tag != "openai" {
			t.Fatalf("iter %d: selected wrong endpoint: %+v (want healthy first-party OpenAI)", i, selected)
		}
	}
}
