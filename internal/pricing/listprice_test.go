package pricing

import (
	"testing"
)

// A maker's list is only borrowed when it speaks about the same model and never
// when it would lower a rate. The catalog collapses several releases onto one
// newer model, so a name match alone is not identity.
func TestListPriceCorroboratesOnlyTheSameVersion(t *testing.T) {
	t.Parallel()
	body := []byte(`{
		"deepseek": {"models": {
			"deepseek-v4-flash": {"id":"deepseek-v4-flash","canonical_model_id":"deepseek/deepseek-v4.1-flash-1017","cost":{"input":0.15,"output":0.6,"cache_read":0.003}},
			"deepseek-v4.1-flash-1017": {"id":"deepseek-v4.1-flash-1017","cost":{"input":0.15,"output":0.6,"cache_read":0.003}},
			"deepseek-v3.2": {"id":"deepseek-v3.2","canonical_model_id":"deepseek/deepseek-v3.2-20260801","cost":{"input":0.28,"output":1.1,"cache_read":0.03}}
		}},
		"zai": {"models": {
			"glm-5.2": {"id":"glm-5.2","cost":{"input":1.4,"output":4.4,"cache_read":0.14}}
		}},
		"openrouter": {"models": {
			"deepseek/deepseek-v4-flash": {"id":"deepseek/deepseek-v4-flash","cost":{"input":0.09,"output":0.18}}
		}},
		"acme": {"models": {
			"acme-large": {"id":"acme-large","cost":{"input":2,"output":6}}
		}}
	}`)
	catalog, err := DecodeListPrices(body)
	if err != nil {
		t.Fatal(err)
	}

	// The maker lists its v4 Flash alias against the v4.1 canonical, so that record
	// says nothing about v4 Flash: a 4.1 rate answering for v4 would be a silent
	// misprice, and the catalog floor stands instead.
	aliasOnly := UpstreamModel{ID: "deepseek/deepseek-v4-flash", Author: "deepseek", CanonicalSlug: "deepseek/deepseek-v4-flash-20260423", PromptPricePer1M: 0.09, CompletionPer1M: 0.18}
	if price, ok := catalog.Corroborate(aliasOnly); ok {
		t.Fatalf("a self-contradicting alias must not price a model: %+v", price)
	}

	// A record whose canonical agrees on the version is still eligible.
	sameVersion := UpstreamModel{ID: "deepseek/deepseek-v3.2", Author: "deepseek", PromptPricePer1M: 0.2, CompletionPer1M: 0.8}
	price, ok := catalog.Corroborate(sameVersion)
	if !ok || price.Prompt != 0.28 || price.Completion != 1.1 || price.Provider != "deepseek" {
		t.Fatalf("deepseek-v3.2 corroboration = %+v ok=%v", price, ok)
	}

	// Never lower a rate.
	cheaper := UpstreamModel{ID: "deepseek/deepseek-v3.2", Author: "deepseek", PromptPricePer1M: 0.30, CompletionPer1M: 1.20}
	if price, ok := catalog.Corroborate(cheaper); ok {
		t.Fatalf("list price must not undercut the catalog: %+v", price)
	}

	// The catalog's own OpenRouter mirror is not a maker and never speaks.
	mirror := UpstreamModel{ID: "deepseek/deepseek-v4-flash", Author: "deepseek", PromptPricePer1M: 0.05, CompletionPer1M: 0.10}
	if price, _ := catalog.Corroborate(mirror); price.Provider == "openrouter" {
		t.Fatal("the OpenRouter mirror must never corroborate a rate")
	}

	// Tiers are precise endpoint evidence; a flat list price must not erase them.
	tiered := UpstreamModel{
		ID: "deepseek/deepseek-v3.2", Author: "deepseek", PromptPricePer1M: 0.2, CompletionPer1M: 0.8,
		Tiers: []PriceTier{{UTCStart: ptr(100), UTCEnd: ptr(400), PromptPricePer1M: ptr(float64(0.5))}},
	}
	if price, ok := catalog.Corroborate(tiered); ok {
		t.Fatalf("a windowed price must keep its tiers: %+v", price)
	}

	// An author with no family mapping is still identified by its namespace.
	acme := UpstreamModel{ID: "acme/acme-large", Author: "acme", PromptPricePer1M: 1, CompletionPer1M: 3}
	if price, ok := catalog.Corroborate(acme); !ok || price.Prompt != 2 || price.Completion != 6 {
		t.Fatalf("acme-large corroboration = %+v ok=%v", price, ok)
	}
}

func TestListPriceDecodeRejectsUnusableRates(t *testing.T) {
	t.Parallel()
	catalog, err := DecodeListPrices([]byte(`{"acme":{"models":{
		"free":{"id":"free","cost":{"input":0,"output":0}},
		"no-output":{"id":"no-output","cost":{"input":1}},
		"negative":{"id":"negative","cost":{"input":-1,"output":2}},
		"missing-cost":{"id":"missing-cost"},
		"good":{"id":"good","cost":{"input":1,"output":2}}
	}}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"free", "no-output", "negative", "missing-cost"} {
		if got, ok := catalog.byName["acme"][NormalizeModelKey(name)]; ok {
			t.Fatalf("%q decoded as a price: %+v", name, got)
		}
	}
	if got, ok := catalog.byName["acme"][NormalizeModelKey("good")]; !ok || got.record.Prompt != 1 || got.record.Completion != 2 || got.record.CacheRead != 1 {
		t.Fatalf("good record = %+v ok=%v", got.record, ok)
	}
}

func TestListPriceProvenanceIsReadAsAList(t *testing.T) {
	t.Parallel()
	model := UpstreamModel{ID: "deepseek/deepseek-v4-flash", Author: "deepseek", PromptPricePer1M: 0.09, CompletionPer1M: 0.18}
	priced := withListPrice(model, ListPrice{Provider: "deepseek", Prompt: 0.15, Completion: 0.6, CacheRead: 0.003, CacheWrite: 0.15})
	if priced.PromptPricePer1M != 0.15 || priced.CompletionPer1M != 0.6 || priced.CacheReadPer1M != 0.003 {
		t.Fatalf("rates = %+v", priced)
	}
	if priced.EndpointProvider != "deepseek" || priced.EndpointTag != ListPriceTag || priced.Tiers != nil {
		t.Fatalf("provenance = %q/%q tiers=%+v", priced.EndpointProvider, priced.EndpointTag, priced.Tiers)
	}
}

// A token list price must never be read onto a per-image or per-audio model.
func TestListPriceIgnoresNonTextOutput(t *testing.T) {
	t.Parallel()
	catalog, err := DecodeListPrices([]byte(`{"acme":{"models":{"acme-image":{"id":"acme-image","cost":{"input":1,"output":40}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	image := UpstreamModel{ID: "acme/acme-image", Author: "acme", OutputModalities: []string{"image"}, PromptPricePer1M: 1, CompletionPer1M: 40}
	if price, ok := catalog.Corroborate(image); ok {
		t.Fatalf("an image generator must not take a token list price: %+v", price)
	}
	image.OutputModalities = []string{"image", "text"}
	if _, ok := catalog.Corroborate(image); ok {
		t.Fatal("a generator that also returns text keeps its own completion rate")
	}
	text := UpstreamModel{ID: "acme/acme-image", Author: "acme", OutputModalities: []string{"text"}, PromptPricePer1M: 0.5, CompletionPer1M: 20}
	if price, ok := catalog.Corroborate(text); !ok || price.Completion != 40 {
		t.Fatalf("a text model corroborates: %+v ok=%v", price, ok)
	}
}

// A list price that agrees with the catalog changes nothing, so the sync records
// no source: the row keeps reading as a plain catalog rate.
func TestListPriceEqualRateRecordsNoSource(t *testing.T) {
	t.Parallel()
	catalog, err := DecodeListPrices([]byte(`{"google":{"models":{"gemini-4-neon":{"id":"gemini-4-neon","cost":{"input":3,"output":15}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	same := UpstreamModel{ID: "google/gemini-4-neon", Author: "google", OutputModalities: []string{"text"}, PromptPricePer1M: 3, CompletionPer1M: 15}
	if price, ok := catalog.Corroborate(same); ok {
		t.Fatalf("an unchanged rate needs no list provenance: %+v", price)
	}
	same.PromptPricePer1M = 2.5
	if price, ok := catalog.Corroborate(same); !ok || price.Prompt != 3 {
		t.Fatalf("a raised rate is corroborated: %+v ok=%v", price, ok)
	}
}

// A maker that sells through two regional platforms publishes two price lists —
// StepFun lists 1.05043/3.00124 on its China platform and 1/2.7 globally — and the
// global one is the comparable offer, because that is the platform OpenRouter
// routes through. The China listing is read only when nothing global exists.
func TestListPricePrefersTheGlobalRegionListing(t *testing.T) {
	t.Parallel()
	body := []byte(`{
		"stepfun":    {"name":"StepFun (China)","models":{"step-5":{"id":"step-5","cost":{"input":1.05043,"output":3.00124}}}},
		"stepfun-ai": {"name":"StepFun (Global)","models":{"step-7":{"id":"step-7","cost":{"input":2,"output":6}}}}
	}`)
	catalog, err := DecodeListPrices(body)
	if err != nil {
		t.Fatal(err)
	}
	if region := catalog.byName["stepfun"][NormalizeModelKey("step-5")].record.Region; region != ListPriceRegionChina {
		t.Fatalf("StepFun (China) classified as %q", region)
	}
	if region := catalog.byName["stepfun-ai"][NormalizeModelKey("step-7")].record.Region; region != ListPriceRegionGlobal {
		t.Fatalf("StepFun (Global) classified as %q", region)
	}

	// A model the maker lists only on its China platform is still corroborated: the
	// regional listing is the only one there is.
	chinaOnly := UpstreamModel{ID: "stepfun/step-5", Author: "stepfun", OutputModalities: []string{"text"}, PromptPricePer1M: 0.8, CompletionPer1M: 2.4}
	price, ok := catalog.Corroborate(chinaOnly)
	if !ok || price.Prompt != 1.05043 || price.Provider != "stepfun" || price.Region != ListPriceRegionChina {
		t.Fatalf("china-only corroboration = %+v ok=%v", price, ok)
	}
}

// Two global listings for one model: the nearer to the catalog rate wins, and a
// listing that merely equals the catalog changes nothing.
func TestListPriceGlobalTieBreakIsNearestToCatalog(t *testing.T) {
	t.Parallel()
	catalog, err := DecodeListPrices([]byte(`{
		"acme":    {"name":"Acme","models":{"acme-large":{"id":"acme-large","cost":{"input":1,"output":3}}}},
		"acme-ai": {"name":"Acme Global","models":{"acme-large":{"id":"acme-large","cost":{"input":2,"output":6}}}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	model := UpstreamModel{ID: "acme/acme-large", Author: "acme", OutputModalities: []string{"text"}, PromptPricePer1M: 0.5, CompletionPer1M: 1.5}
	price, ok := catalog.Corroborate(model)
	if !ok || price.Prompt != 1 || price.Provider != "acme" {
		t.Fatalf("nearest listing = %+v ok=%v, want acme 1/3", price, ok)
	}
	// Equal to the maker's own listing: nothing changes, so no source is recorded
	// and the sync does not climb to the higher listing for a bigger number.
	model.PromptPricePer1M, model.CompletionPer1M = 1, 3
	if price, ok := catalog.Corroborate(model); ok {
		t.Fatalf("a confirming listing must not be recorded as a change: %+v", price)
	}
}

// A maker's global list is the comparable one. When it sits below the catalog rate
// the floor refuses it, and that refusal must not hand the model to a higher
// regional list: the answer is to keep the catalog rate.
func TestListPriceGlobalFloorDoesNotFallThroughToChina(t *testing.T) {
	t.Parallel()
	catalog, err := DecodeListPrices([]byte(`{
		"stepfun":    {"name":"StepFun (China)","models":{"step-5":{"id":"step-5","cost":{"input":1.05043,"output":3.00124}}}},
		"stepfun-ai": {"name":"StepFun (Global)","models":{"step-5":{"id":"step-5","cost":{"input":1,"output":2.7}}}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	// Above both listings: the global one still wins even though China is higher.
	above := UpstreamModel{ID: "stepfun/step-5", Author: "stepfun", OutputModalities: []string{"text"}, PromptPricePer1M: 0.8, CompletionPer1M: 2.2}
	if price, ok := catalog.Corroborate(above); !ok || price.Prompt != 1 || price.Region != ListPriceRegionGlobal {
		t.Fatalf("global listing = %+v", price)
	}
	// Between the two: the global list is below the catalog rate, so nothing raises it.
	between := UpstreamModel{ID: "stepfun/step-5", Author: "stepfun", OutputModalities: []string{"text"}, PromptPricePer1M: 1.02, CompletionPer1M: 2.8}
	if price, ok := catalog.Corroborate(between); ok {
		t.Fatalf("a regional list must not stand in for a global one below the floor: %+v", price)
	}
}

// A model the catalog prices at zero keeps that zero. There is no floor to raise,
// and a paid list price is not evidence against a free rate OpenRouter publishes.
func TestListPriceRefusesZeroCatalogRate(t *testing.T) {
	t.Parallel()
	catalog, err := DecodeListPrices([]byte(`{"acme":{"name":"Acme","models":{"acme-zero":{"id":"acme-zero","cost":{"input":1,"output":10}},"acme-half":{"id":"acme-half","cost":{"input":2,"output":3}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	free := UpstreamModel{ID: "acme/acme-zero", Author: "acme", OutputModalities: []string{"text"}, PromptPricePer1M: 0, CompletionPer1M: 0}
	if price, ok := catalog.Corroborate(free); ok {
		t.Fatalf("a free model must keep its zero price: %+v", price)
	}
	// One free component is the same case: no ratio exists for it, so the pair is
	// not comparable and nothing is inferred.
	halfFree := UpstreamModel{ID: "acme/acme-half", Author: "acme", OutputModalities: []string{"text"}, PromptPricePer1M: 1, CompletionPer1M: 0}
	if price, ok := catalog.Corroborate(halfFree); ok {
		t.Fatalf("a partially free model must keep its zero component: %+v", price)
	}
}

// A listing's cache rate replaces the catalog's, including when it is lower: a
// catalog cache rate is frequently the prompt rate OpenRouter falls back to, not a
// published discount, so the listing is the better evidence for it.
func TestListPriceTakesTheListingCacheRate(t *testing.T) {
	t.Parallel()
	catalog, err := DecodeListPrices([]byte(`{"acme":{"name":"Acme","models":{"acme-large":{"id":"acme-large","cost":{"input":2,"output":6,"cache_read":0.2,"cache_write":2.5}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	model := UpstreamModel{
		ID: "acme/acme-large", Author: "acme", OutputModalities: []string{"text"},
		PromptPricePer1M: 1, CompletionPer1M: 3, CacheReadPer1M: 1, CacheWritePer1M: 1,
	}
	price, ok := catalog.Corroborate(model)
	if !ok || price.CacheRead != 0.2 || price.CacheWrite != 2.5 {
		t.Fatalf("cache rates = %+v ok=%v, want the listing's own", price, ok)
	}
	priced := withListPrice(model, price)
	if priced.CacheReadPer1M != 0.2 || priced.CacheWritePer1M != 2.5 || priced.PromptPricePer1M != 2 || priced.CompletionPer1M != 6 {
		t.Fatalf("applied rates = %+v", priced)
	}
}

// An aggregator lists several resellers' copies of one model under its own provider
// key. The stored snapshot holds one row per provider and normalized key, so copies
// that agree keep one row and copies that disagree are dropped whole rather than
// letting the slower-typed price stand for both.
func TestListPriceCollapsesCopiesUnderOneProviderKey(t *testing.T) {
	t.Parallel()
	catalog, err := DecodeListPrices([]byte(`{"alibaba":{"models":{
		"agreed-a":{"id":"bailian/qwen3.7-plus","cost":{"input":2,"output":6}},
		"agreed-b":{"id":"qwen/qwen3.7-plus","cost":{"input":2,"output":6}},
		"split-a":{"id":"bailian/qwen3.7-max","cost":{"input":3,"output":9}},
		"split-b":{"id":"qwen/qwen3.7-max","cost":{"input":5,"output":15}}
	}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.records()) != 1 {
		t.Fatalf("kept %d rows, want the one agreed copy", len(catalog.records()))
	}
	model := func(id string) UpstreamModel {
		return UpstreamModel{ID: id, Author: "alibaba", OutputModalities: []string{"text"}, PromptPricePer1M: 1, CompletionPer1M: 3}
	}
	if price, ok := catalog.Corroborate(model("alibaba/qwen3.7-plus")); !ok || price.Prompt != 2 || price.Completion != 6 {
		t.Fatalf("agreed copy = %+v ok=%v", price, ok)
	}
	if price, ok := catalog.Corroborate(model("alibaba/qwen3.7-max")); ok {
		t.Fatalf("disagreeing copies must not corroborate anything: %+v", price)
	}
}

// An alias whose own name carries no version cannot show it belongs to the release
// its canonical identity names. models.dev lists `deepseek-chat` against
// `deepseek-v4-flash`, so accepting it would price one release by another's rate.
func TestListPriceDropsVersionlessAliasWithVersionedCanonical(t *testing.T) {
	t.Parallel()
	catalog, err := DecodeListPrices([]byte(`{"acme":{"models":{
		"chat":{"id":"acme/chat","canonical_model_id":"acme/acme-4.1-large","cost":{"input":9,"output":27}},
		"chat-b":{"id":"acme/chat-2","canonical_model_id":"acme/acme-chat","cost":{"input":2,"output":6}}
	}}}`))
	if err != nil {
		t.Fatal(err)
	}
	unversioned := UpstreamModel{ID: "acme/chat", Author: "acme", OutputModalities: []string{"text"}, PromptPricePer1M: 1, CompletionPer1M: 3}
	if price, ok := catalog.Corroborate(unversioned); ok {
		t.Fatalf("a versionless alias borrowed a versioned release's rate: %+v", price)
	}
	// A canonical that names no version at all establishes nothing to disagree with,
	// so that record stays eligible.
	kept := UpstreamModel{ID: "acme/chat-2", Author: "acme", OutputModalities: []string{"text"}, PromptPricePer1M: 1, CompletionPer1M: 3}
	if price, ok := catalog.Corroborate(kept); !ok || price.Prompt != 2 {
		t.Fatalf("an unversioned pair must stay eligible: %+v ok=%v", price, ok)
	}
}

// A record with no identity is not part of a usable download: counting it would let
// an otherwise empty payload pass as a good one.
func TestListPriceRejectsIdentitylessRecords(t *testing.T) {
	t.Parallel()
	catalog, err := DecodeListPrices([]byte(`{"acme":{"models":{"":{"cost":{"input":1,"output":2}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.records()) != 0 {
		t.Fatalf("identityless record survived: %+v", catalog.records())
	}
}
