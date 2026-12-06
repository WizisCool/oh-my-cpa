package pricing

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func loadFixtureCatalog(t *testing.T) Catalog {
	t.Helper()
	body, err := os.ReadFile("testdata/openrouter_models.json")
	if err != nil {
		t.Fatal(err)
	}
	models, err := DecodeOpenRouter(body)
	if err != nil {
		t.Fatal(err)
	}
	return NewCatalog(models, time.Unix(0, 0))
}

func TestDecodeOpenRouter(t *testing.T) {
	t.Parallel()
	catalog := loadFixtureCatalog(t)
	for _, skipped := range []string{"openrouter/auto", "anthropic/claude-opus-5.5:batch", "qwen/qwen3.8-27b:free"} {
		if _, ok := catalog.Lookup(skipped); ok {
			t.Fatalf("%s must be skipped", skipped)
		}
	}
	opus, ok := catalog.Lookup("anthropic/claude-opus-5.5")
	if !ok {
		t.Fatal("opus missing")
	}
	// "0.000004" per token is exactly 4 per 1M.
	if opus.PromptPricePer1M != 4 || opus.CompletionPer1M != 20 || opus.CacheReadPer1M != 0.2 || opus.CacheWritePer1M != 5 {
		t.Fatalf("per-token rates not scaled exactly: %+v", opus)
	}
	if opus.Author != "anthropic" || opus.CanonicalSlug != "anthropic/claude-opus-5.5-20260921" {
		t.Fatalf("identity: %+v", opus)
	}
	// OpenRouter omits cache write for GLM: it is billed at the prompt rate.
	glm, _ := catalog.Lookup("z-ai/glm-5.3")
	if glm.CacheWritePer1M != glm.PromptPricePer1M || glm.CacheReadPer1M != 0.26 {
		t.Fatalf("missing cache write must fall back to the prompt rate: %+v", glm)
	}
	sonnet, _ := catalog.Lookup("anthropic/claude-sonnet-4.5")
	if len(sonnet.Tiers) != 1 || sonnet.Tiers[0].MinPromptTokens != 200_000 || *sonnet.Tiers[0].PromptPricePer1M != 6 {
		t.Fatalf("long-context override: %+v", sonnet.Tiers)
	}
	hy3, _ := catalog.Lookup("tencent/hy3")
	if len(hy3.Tiers) != 2 || !hy3.Tiers[0].HasWindow() || !hy3.Tiers[1].HasWindow() {
		t.Fatalf("time windows: %+v", hy3.Tiers)
	}
	// Tencent publishes no cache write; each window inherits its own prompt rate.
	for _, tier := range hy3.Tiers {
		if tier.CacheWritePer1M == nil || *tier.CacheWritePer1M != *tier.PromptPricePer1M {
			t.Fatalf("tier cache write must follow the tier prompt rate: %+v", tier)
		}
	}
	// The Gemini override lists no cache write while the base does: it inherits.
	gemini, _ := catalog.Lookup("google/gemini-2.5-pro")
	if gemini.Tiers[0].CacheWritePer1M != nil {
		t.Fatalf("an override must not invent a rate the base publishes: %+v", gemini.Tiers[0])
	}
}

func TestOpenRouterClientFetch(t *testing.T) {
	t.Parallel()
	body, err := os.ReadFile("testdata/openrouter_models.json")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("output_modalities") != "all" || r.URL.Query().Get("source") != "test" {
			http.Error(w, "missing all-modality filter or existing query parameter", http.StatusBadRequest)
			return
		}
		_, _ = w.Write(body)
	}))
	defer server.Close()
	catalog, err := NewOpenRouterClientWithTransport(server.Client().Transport, server.URL+"?source=test").Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := catalog.Lookup("xiaomi/mimo-v2.5"); !ok {
		t.Fatal("fetched catalog is not indexed")
	}
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer failing.Close()
	if _, err := NewOpenRouterClientWithTransport(failing.Client().Transport, failing.URL).Fetch(context.Background()); err == nil {
		t.Fatal("HTTP failure accepted")
	}
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer empty.Close()
	if _, err := NewOpenRouterClientWithTransport(empty.Client().Transport, empty.URL).Fetch(context.Background()); err == nil {
		t.Fatal("an empty price list was accepted")
	}
}

func TestMatchOpenRouter(t *testing.T) {
	t.Parallel()
	catalog := loadFixtureCatalog(t)
	cases := []struct {
		model, want, kind string
	}{
		{"claude-opus-5.5", "anthropic/claude-opus-5.5", MatchExact},
		{"anthropic/claude-opus-5.5", "anthropic/claude-opus-5.5", MatchExact},
		{"openai:gpt-6-sol", "openai/gpt-6-sol", MatchExact},
		{"gpt-image-2", "openai/gpt-image-2", MatchExact},
		{"gpt-image-2.5-sunburst", "openai/gpt-image-2.5-sunburst", MatchExact},
		{"gpt-image-2.6-flare", "openai/gpt-image-2.6-flare", MatchExact},
		{"claude-opus-5.5-20260921", "anthropic/claude-opus-5.5", MatchCanonical},
		{"claude-opus-5-5", "anthropic/claude-opus-5.5", MatchNormalized},
		// Different word order in the canonical slug: the date-stripped id wins.
		{"claude-sonnet-4-5-20250929", "anthropic/claude-sonnet-4.5", MatchDateStripped},
		// An exact id beats a dated sibling whose canonical slug strips to it.
		{"deepseek-v4-flash", "deepseek/deepseek-v4-flash", MatchExact},
		{"qwen3.8-max", "qwen/qwen3.8-max-0902", MatchDateStripped},
		{"GLM-5.3 Flash", "z-ai/glm-5.3-flash", MatchNormalized},
		{"claude-opus-latest", "~anthropic/claude-opus-latest", MatchAlias},
	}
	for _, tc := range cases {
		match, ok := catalog.MatchModel(tc.model)
		if !ok || match.Model.ID != tc.want || match.Kind != tc.kind {
			t.Fatalf("%s → %+v (%v), want %s/%s", tc.model, match.Model.ID, match.Kind, tc.want, tc.kind)
		}
	}
	for _, unmatched := range []string{"gpt-5.4-mini-high", "free", "batch", "totally-unknown"} {
		if match, ok := catalog.MatchModel(unmatched); ok {
			t.Fatalf("%s must not match, got %s", unmatched, match.Model.ID)
		}
	}
}

func TestStripDateSuffixKeepsYearMonthCodes(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"claude-sonnet-4-5-20250929": "claude-sonnet-4-5",
		"gpt-5-2025-08-07":           "gpt-5",
		"command-a-plus-05-2026":     "command-a-plus",
		"qwen3.8-max-0902":           "qwen3.8-max",
		"qwen3-coder-2507":           "qwen3-coder-2507",
		"model-9999":                 "model-9999",
	} {
		if got := stripDateSuffix(in); got != want {
			t.Fatalf("stripDateSuffix(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSuggestResemblingModels(t *testing.T) {
	t.Parallel()
	catalog := loadFixtureCatalog(t)
	suggestions := catalog.Suggest("gpt-5.4-mini-high", 3)
	if len(suggestions) == 0 || suggestions[0].ID != "openai/gpt-5.4-mini" {
		t.Fatalf("suggestions: %+v", suggestions)
	}
	for _, suggestion := range catalog.Suggest("claude-opus-5.5-thinking", 5) {
		if suggestion.Author != "anthropic" {
			t.Fatalf("suggested another family's model: %s", suggestion.ID)
		}
	}
	if got := catalog.Suggest("zz", 3); len(got) != 0 {
		t.Fatalf("a two-letter name must not suggest anything: %+v", got)
	}
}

func TestMatchingKeepsNumericVersionBoundaries(t *testing.T) {
	t.Parallel()
	catalog := NewCatalog([]UpstreamModel{{ID: "openai/gpt-5.1", Author: "openai"}}, time.Now())
	for _, name := range []string{"GPT 5 1", "gpt-5-1", "relay:gpt-5.1"} {
		if matched, ok := catalog.MatchModel(name); !ok || matched.Model.ID != "openai/gpt-5.1" {
			t.Fatalf("%s: %+v, %v", name, matched, ok)
		}
	}
	for _, name := range []string{"gpt-51", "gpt-5.10", "gpt-5.1-high"} {
		if matched, ok := catalog.MatchModel(name); ok {
			t.Fatalf("%s incorrectly matched %+v", name, matched)
		}
	}
}

func TestReasoningSuggestionPrefersResolvedCanonicalBase(t *testing.T) {
	t.Parallel()
	catalog := NewCatalog([]UpstreamModel{
		{ID: "anthropic/claude-sonnet-4.5", CanonicalSlug: "anthropic/claude-4-5-sonnet-20250929", Author: "anthropic"},
		{ID: "anthropic/claude-4-5-sonnet-other", Author: "anthropic"},
	}, time.Now())
	for _, name := range []string{"claude-4-5-sonnet-high", "claude-4-5-sonnet(medium)", "relay/claude-4-5-sonnet-thinking"} {
		suggestions := catalog.Suggest(name, 3)
		if len(suggestions) == 0 || suggestions[0].ID != "anthropic/claude-sonnet-4.5" {
			t.Fatalf("%s: %+v", name, suggestions)
		}
		if matched, ok := catalog.MatchModel(name); ok {
			t.Fatalf("effort must stay a suggestion: %+v", matched)
		}
	}
}

func TestDecodeOpenRouterImageOutput(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, modalities, rates string
		wantOutput              float64
		wantSkipped             bool
	}{
		{"image output rate", `["image"]`, `"completion":"0.000008","image_output":"0.00003"`, 30, false},
		{"image rate without completion", `["image"]`, `"image_output":"0.00003"`, 30, false},
		{"missing image rate", `["image"]`, `"completion":"0.000008"`, 8, false},
		{"explicit zero image rate", `["image"]`, `"completion":"0.000008","image_output":"0"`, 0, false},
		{"invalid image rate", `["image"]`, `"completion":"0.000008","image_output":"-1"`, 8, false},
		{"mixed output retains text rate", `["image","text"]`, `"completion":"0.000015","image_output":"0.00003"`, 15, false},
		{"text output retains completion", `["text"]`, `"completion":"0.000008","image_output":"0.00003"`, 8, false},
		{"legacy modality metadata", `null`, `"completion":"0.000008","image_output":"0.00003"`, 8, false},
		{"unsupported audio output", `["audio"]`, `"completion":"0","audio_output":"0.01"`, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"data":[{"id":"openai/image-model","architecture":{"output_modalities":` + tc.modalities + `},"pricing":{"prompt":"0.000008","input_cache_read":"0.000002",` + tc.rates + `}}]}`)
			models, err := DecodeOpenRouter(body)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantSkipped {
				if len(models) != 0 {
					t.Fatalf("unsupported output received a token price: %+v", models)
				}
				return
			}
			if len(models) != 1 {
				t.Fatalf("want one priced model, got %+v", models)
			}
			model := models[0]
			if model.CompletionPer1M != tc.wantOutput || model.PromptPricePer1M != 8 || model.CacheReadPer1M != 2 {
				t.Fatalf("rates: %+v, want output %v with input 8 and cache read 2", model, tc.wantOutput)
			}
		})
	}
}

func TestDecodeOpenRouterImageOutputTiers(t *testing.T) {
	t.Parallel()
	models, err := DecodeOpenRouter([]byte(`{"data":[{
		"id":"openai/image-model","architecture":{"output_modalities":["image"]},
		"pricing":{"prompt":"0.000008","completion":"0.000008","image_output":"0.00003","overrides":[
			{"min_prompt_tokens":100,"completion":"0.000016","image_output":"0.00006"},
			{"min_prompt_tokens":200,"completion":"0.000024"},
			{"min_prompt_tokens":300,"image_output":"0"}
		]}
	}]}`))
	if err != nil || len(models) != 1 {
		t.Fatalf("decode image tiers: %+v %v", models, err)
	}
	price := models[0].PriceFor("image-model", MatchExact, 1, 0)
	for _, tc := range []struct {
		input int64
		rate  float64
	}{{0, 30}, {100, 60}, {200, 30}, {300, 0}} {
		quote, err := Quote(price, 1, Tokens{Input: tc.input, Output: 1000}, 0, "")
		if err != nil || quote.Buckets[1].RatePer1M != tc.rate {
			t.Fatalf("input %d: quote %+v %v, want output rate %v", tc.input, quote, err, tc.rate)
		}
	}
}

func TestImageModelDoesNotMatchChatImageSibling(t *testing.T) {
	t.Parallel()
	catalog := loadFixtureCatalog(t)
	chat, ok := catalog.Lookup("openai/gpt-5.4-image-2")
	if !ok {
		t.Fatal("chat image model missing from fixture")
	}
	withoutImage := NewCatalog([]UpstreamModel{chat}, time.Now())
	if match, ok := withoutImage.MatchModel("gpt-image-2"); ok {
		t.Fatalf("image generator matched a chat model: %+v", match)
	}
}

func TestDecodeOpenRouterMetadataFields(t *testing.T) {
	t.Parallel()
	body := []byte(`{"data":[
		{
			"id":"deepseek/deepseek-r1",
			"canonical_slug":"deepseek/deepseek-r1-20260101",
			"name":"DeepSeek R1",
			"description":"  Reasoning flagship model  ",
			"context_length":163840,
			"top_provider":{"max_completion_tokens":32768},
			"architecture":{"input_modalities":["text","image","text"," "],"output_modalities":["text"]},
			"supported_parameters":["tools","reasoning","structured_outputs","tools"],
			"reasoning":{"mandatory":true,"default_enabled":true,"supported_efforts":["low","medium","high"],"default_effort":"high"},
			"knowledge_cutoff":" 2025-12 ",
			"hugging_face_id":" deepseek-ai/DeepSeek-R1 ",
			"pricing":{"prompt":"0.000001","completion":"0.000002"}
		},
		{
			"id":"vendor/plain-model",
			"name":"Plain Model",
			"description":null,
			"context_length":8192,
			"top_provider":{"max_completion_tokens":-5},
			"architecture":{"input_modalities":null,"output_modalities":["text"]},
			"supported_parameters":null,
			"reasoning":null,
			"knowledge_cutoff":null,
			"hugging_face_id":"https://evil.example/redirect",
			"pricing":{"prompt":"0.000001","completion":"0.000002"}
		},
		{
			"id":"vendor/empty-reasoning",
			"name":"Empty Reasoning",
			"context_length":4096,
			"reasoning":{"mandatory":false,"default_enabled":false,"supported_efforts":[],"default_effort":null},
			"hugging_face_id":"../etc/passwd",
			"pricing":{"prompt":"0.000001","completion":"0.000002"}
		}
	]}`)
	models, err := DecodeOpenRouter(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 3 {
		t.Fatalf("decoded %d models, want 3", len(models))
	}
	r1 := models[0]
	if r1.Description != "Reasoning flagship model" || r1.ContextLength != 163840 || r1.MaxCompletionTokens != 32768 ||
		r1.KnowledgeCutoff != "2025-12" || r1.HuggingFaceID != "deepseek-ai/DeepSeek-R1" ||
		!reflect.DeepEqual(r1.InputModalities, []string{"text", "image"}) ||
		!reflect.DeepEqual(r1.OutputModalities, []string{"text"}) ||
		!reflect.DeepEqual(r1.SupportedParameters, []string{"tools", "reasoning", "structured_outputs"}) ||
		!reflect.DeepEqual(r1.Reasoning, &UpstreamReasoning{
			Mandatory:        true,
			DefaultEnabled:   true,
			SupportedEfforts: []string{"low", "medium", "high"},
			DefaultEffort:    "high",
		}) {
		t.Fatalf("unexpected decoded metadata: %+v", r1)
	}
	plain := models[1]
	if plain.Description != "" || plain.MaxCompletionTokens != 0 || plain.Reasoning != nil ||
		plain.KnowledgeCutoff != "" || plain.HuggingFaceID != "" ||
		len(plain.InputModalities) != 0 || len(plain.SupportedParameters) != 0 {
		t.Fatalf("null/invalid fields not sanitized: %+v", plain)
	}
	if models[2].HuggingFaceID != "" || !reflect.DeepEqual(models[2].Reasoning, &UpstreamReasoning{
		Mandatory:        false,
		DefaultEnabled:   false,
		SupportedEfforts: []string{},
	}) {
		t.Fatalf("disabled-default reasoning lost or traversal hugging_face_id retained: %+v", models[2])
	}

	encodedNil, err := EncodeReasoning(nil)
	if err != nil || encodedNil != "{}" {
		t.Fatalf("EncodeReasoning(nil) = (%q, %v), want ({}, nil)", encodedNil, err)
	}
	if decodedNil, err := DecodeReasoning(encodedNil); err != nil || decodedNil != nil {
		t.Fatalf("DecodeReasoning({}) = (%+v, %v), want (nil, nil)", decodedNil, err)
	}
	optIn := &UpstreamReasoning{Mandatory: false, DefaultEnabled: false}
	encodedOptIn, err := EncodeReasoning(optIn)
	if err != nil || encodedOptIn == "{}" {
		t.Fatalf("EncodeReasoning(optIn) = (%q, %v), want non-empty JSON object", encodedOptIn, err)
	}
	decodedOptIn, err := DecodeReasoning(encodedOptIn)
	if err != nil || !reflect.DeepEqual(decodedOptIn, &UpstreamReasoning{Mandatory: false, DefaultEnabled: false, SupportedEfforts: []string{}}) {
		t.Fatalf("DecodeReasoning(optIn) = (%+v, %v)", decodedOptIn, err)
	}
}

func TestDecodeOpenRouterWeekdayOnlyOverride(t *testing.T) {
	t.Parallel()
	body := []byte(`{"data":[{"id":"deepseek/deepseek-v4.1-flash-1017","pricing":{
		"prompt":"0.0000003","completion":"0.0000012",
		"overrides":[{"utc_days":["saturday","sunday"],"prompt":"0.00000015","completion":"0.0000006"}]
	}}]}`)
	models, err := DecodeOpenRouter(body)
	if err != nil || len(models) != 1 {
		t.Fatalf("decode failed: %+v %v", models, err)
	}
	tiers := models[0].Tiers
	if len(tiers) != 1 || !reflect.DeepEqual(tiers[0].Weekdays, []int{6, 7}) ||
		tiers[0].UTCStart != nil || tiers[0].UTCEnd != nil || tiers[0].TimeZone != "" ||
		tiers[0].PromptPricePer1M == nil || *tiers[0].PromptPricePer1M != 0.15 ||
		tiers[0].CompletionPer1M == nil || *tiers[0].CompletionPer1M != 0.6 {
		t.Fatalf("expected one UTC weekend override at $0.15/$0.60 per 1M, got %+v", tiers)
	}
	price := models[0].PriceFor("deepseek-v4.1-flash-1017", MatchExact, 1, 0)
	saturday := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
	monday := saturday.AddDate(0, 0, 2)
	for _, tc := range []struct {
		at    time.Time
		nanos int64
	}{
		{saturday.Add(-time.Millisecond), 1_500_000_000},
		{saturday, 750_000_000},
		{monday.Add(-time.Millisecond), 750_000_000},
		{monday, 1_500_000_000},
	} {
		q, err := Quote(price, 1, Tokens{Input: 1_000_000, Output: 1_000_000}, tc.at.UnixMilli(), "")
		if err != nil || q.TotalNanos != tc.nanos {
			t.Errorf("quote at %v = %+v (%v), want %d nanos", tc.at, q, err, tc.nanos)
		}
	}
}

func TestDecodeOpenRouterOverridesUTCDays(t *testing.T) {
	t.Parallel()
	body := []byte(`{"data":[{"id":"deepseek/deepseek-v4.1-flash-1017","pricing":{
		"prompt":"0.00000015","completion":"0.0000006","input_cache_read":"0.000000003",
		"overrides":[
			{"min_prompt_tokens":100,"utc_days":[],"prompt":"0.0000009"},
			{"min_prompt_tokens":100,"utc_days":[""],"prompt":"0.0000009"},
			{"min_prompt_tokens":100,"utc_days":["sunday"],"utc_start":100,"prompt":"0.0000009"},
			{"utc_days":["sunday"],"utc_end":"invalid","prompt":"0.0000009"},
			{"utc_days":["sunday"],"utc_start":100,"utc_end":2460,"prompt":"0.0000009"},
			{"utc_start":100,"utc_end":400,"utc_days":["monday","tuesday","wednesday","thursday","friday"],"prompt":"0.0000003","completion":"0.0000012","input_cache_read":"0.000000006"}
		]
	}}]}`)
	models, err := DecodeOpenRouter(body)
	if err != nil || len(models) != 1 {
		t.Fatalf("decode failed: %+v %v", models, err)
	}
	price := models[0].PriceFor("deepseek-v4.1-flash-1017", MatchExact, 1, 0)
	if len(price.Tiers) != 1 || !reflect.DeepEqual(price.Tiers[0].Weekdays, []int{1, 2, 3, 4, 5}) {
		t.Fatalf("unexpected tiers: %+v", price.Tiers)
	}
	// Monday 02:00 UTC hits peak tier; Saturday 02:00 UTC stays at base rate.
	mondayPeak := time.Date(2026, 11, 16, 2, 0, 0, 0, time.UTC).UnixMilli()
	saturdayOffPeak := time.Date(2026, 11, 21, 2, 0, 0, 0, time.UTC).UnixMilli()
	qMon, err := Quote(price, 1, Tokens{Input: 1_000_000}, mondayPeak, "")
	if err != nil || qMon.TotalNanos != 300_000_000 {
		t.Fatalf("monday peak quote = %+v (%v)", qMon, err)
	}
	qSat, err := Quote(price, 1, Tokens{Input: 1_000_000}, saturdayOffPeak, "")
	if err != nil || qSat.TotalNanos != 150_000_000 {
		t.Fatalf("saturday off-peak quote = %+v (%v)", qSat, err)
	}
}

func TestSelectPreferredEndpointFirstPartyAndServiceTier(t *testing.T) {
	t.Parallel()
	// 1. First-party standard tier beats flex and priority tiers under the same provider.
	_, gptEndpoints, _, err := DecodeOpenRouterEndpoints([]byte(`{"data":{"id":"openai/gpt-5.4","endpoints":[
		{"provider_name":"OpenAI","tag":"openai/flex","service_tier":"flex","context_length":1050000,"status":0,"pricing":{"prompt":"0.00000125","completion":"0.0000075","discount":0}},
		{"provider_name":"Azure","tag":"azure","service_tier":null,"context_length":1050000,"status":0,"pricing":{"prompt":"0.0000025","completion":"0.000015","discount":0}},
		{"provider_name":"OpenAI","tag":"openai","service_tier":null,"context_length":1050000,"status":0,"pricing":{"prompt":"0.0000025","completion":"0.000015","input_cache_read":"0.00000025","discount":0}},
		{"provider_name":"OpenAI","tag":"openai/fast","service_tier":"priority","context_length":1050000,"status":0,"pricing":{"prompt":"0.000005","completion":"0.00003","discount":0}}
	]}}`))
	if err != nil {
		t.Fatal(err)
	}
	ep, rates, ok := SelectPreferredEndpoint(UpstreamModel{ID: "openai/gpt-5.4", Author: "openai", ContextLength: 1050000}, gptEndpoints)
	if !ok || ep.ProviderName != "OpenAI" || ep.Tag != "openai" || rates.prompt != 2.5 || rates.completion != 15 {
		t.Fatalf("openai/gpt-5.4 selected %+v rates=%+v ok=%v", ep, rates, ok)
	}

	// 2. First-party maker beats cheap quantized reseller and priority/cloud markup.
	_, kimiEndpoints, _, err := DecodeOpenRouterEndpoints([]byte(`{"data":{"id":"moonshotai/kimi-k3.1-pro","endpoints":[
		{"provider_name":"Relace","tag":"relace/fp4","quantization":"fp4","context_length":1048576,"status":0,"pricing":{"prompt":"0.0000002403","completion":"0.0000081523","discount":0}},
		{"provider_name":"Moonshot AI","tag":"moonshotai/mxfp4","quantization":"mxfp4","context_length":1048576,"status":0,"pricing":{"prompt":"0.000002","completion":"0.00001","input_cache_read":"0.0000002","discount":0}},
		{"provider_name":"Moonshot AI","tag":"moonshotai/highspeed","service_tier":"priority","quantization":"mxfp4","context_length":1048576,"status":0,"pricing":{"prompt":"0.000004","completion":"0.00002","discount":0}},
		{"provider_name":"Amazon Bedrock","tag":"amazon-bedrock/us-east-2","context_length":1048576,"status":0,"pricing":{"prompt":"0.000004","completion":"0.00002","discount":0}}
	]}}`))
	if err != nil {
		t.Fatal(err)
	}
	ep, rates, ok = SelectPreferredEndpoint(UpstreamModel{ID: "moonshotai/kimi-k3.1-pro", Author: "moonshotai", ContextLength: 1048576}, kimiEndpoints)
	if !ok || ep.ProviderName != "Moonshot AI" || ep.Tag != "moonshotai/mxfp4" || rates.prompt != 2 || rates.completion != 10 {
		t.Fatalf("kimi-k3.1-pro selected %+v rates=%+v ok=%v", ep, rates, ok)
	}

	// 3. First-party Alibaba beats regional variant lacking cache_write for qwen.
	_, qwenEndpoints, _, err := DecodeOpenRouterEndpoints([]byte(`{"data":{"id":"qwen/qwen3.8-max-0902","endpoints":[
		{"provider_name":"Alibaba","tag":"alibaba/us-east-1","context_length":1000000,"status":0,"pricing":{"prompt":"0.000002","completion":"0.000006","input_cache_read":"0.00000025","discount":0}},
		{"provider_name":"Alibaba","tag":"alibaba","context_length":1000000,"status":0,"pricing":{"prompt":"0.000002","completion":"0.000006","input_cache_read":"0.00000025","input_cache_write":"0.0000025","discount":0}}
	]}}`))
	if err != nil {
		t.Fatal(err)
	}
	ep, rates, ok = SelectPreferredEndpoint(UpstreamModel{ID: "qwen/qwen3.8-max-0902", Author: "qwen", ContextLength: 1000000}, qwenEndpoints)
	if !ok || ep.ProviderName != "Alibaba" || ep.Tag != "alibaba" || rates.cacheWrite != 2.5 {
		t.Fatalf("qwen3.8-max-0902 selected %+v rates=%+v ok=%v", ep, rates, ok)
	}

	// 4. First-party Z.AI is picked even when a third-party is cheaper.
	_, glmEndpoints, _, err := DecodeOpenRouterEndpoints([]byte(`{"data":{"id":"z-ai/glm-5.4","endpoints":[
		{"provider_name":"PrimeIntellect","tag":"primeintellect","context_length":1048576,"status":0,"pricing":{"prompt":"0.0000012","completion":"0.000004","discount":0}},
		{"provider_name":"Z.AI","tag":"z-ai/fp8","quantization":"fp8","context_length":1048576,"status":0,"pricing":{"prompt":"0.0000014","completion":"0.0000044","input_cache_read":"0.00000026","discount":0}}
	]}}`))
	if err != nil {
		t.Fatal(err)
	}
	ep, rates, ok = SelectPreferredEndpoint(UpstreamModel{ID: "z-ai/glm-5.4", Author: "z-ai", ContextLength: 1048576}, glmEndpoints)
	if !ok || ep.ProviderName != "Z.AI" || rates.prompt != 1.4 || rates.completion != 4.4 {
		t.Fatalf("glm-5.4 selected %+v rates=%+v ok=%v", ep, rates, ok)
	}
}

func TestSelectPreferredEndpointWithoutOfficialHostKeepsCatalogRate(t *testing.T) {
	t.Parallel()
	// 1. Open-weight model whose maker hosts no endpoint (deepseek-v4.1-flash): every
	// listed provider is a reseller, so no rate replaces the model-level catalog price
	// — not even the 0.30/1.20 rate most resellers happen to share.
	_, dsEndpoints, _, err := DecodeOpenRouterEndpoints([]byte(`{"data":{"id":"deepseek/deepseek-v4.1-flash","endpoints":[
		{"provider_name":"Wafer","tag":"wafer/us","quantization":"mxfp4","context_length":1048576,"status":0,"pricing":{"prompt":"0.000000051","completion":"0.00000048","discount":0}},
		{"provider_name":"DeepInfra","tag":"deepinfra/fp8/flex","service_tier":"flex","quantization":"fp8","context_length":1048576,"status":0,"pricing":{"prompt":"0.000000112","completion":"0.000000336","discount":0.3}},
		{"provider_name":"Together","tag":"together","context_length":1048576,"status":0,"pricing":{"prompt":"0.0000003","completion":"0.0000012","discount":0}},
		{"provider_name":"Fireworks","tag":"fireworks","context_length":1048576,"status":0,"pricing":{"prompt":"0.0000003","completion":"0.0000012","discount":0}},
		{"provider_name":"Modal","tag":"modal","context_length":1048576,"status":0,"pricing":{"prompt":"0.0000003","completion":"0.0000012","discount":0}}
	]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if ep, rates, ok := SelectPreferredEndpoint(UpstreamModel{ID: "deepseek/deepseek-v4.1-flash", Author: "deepseek", ContextLength: 1048576}, dsEndpoints); ok {
		t.Fatalf("a reseller rate must not replace the catalog price: %+v rates=%+v", ep, rates)
	}

	// 2. Closed-model author via authorized cloud host: still official.
	_, claudeEndpoints, _, err := DecodeOpenRouterEndpoints([]byte(`{"data":{"id":"anthropic/claude-sonnet-4.5","endpoints":[
		{"provider_name":"ThirdPartyOne","tag":"tp1","context_length":1000000,"status":0,"pricing":{"prompt":"0.0000015","completion":"0.0000075","discount":0}},
		{"provider_name":"ThirdPartyTwo","tag":"tp2","context_length":1000000,"status":0,"pricing":{"prompt":"0.000002","completion":"0.00001","discount":0}},
		{"provider_name":"Amazon Bedrock","tag":"amazon-bedrock","context_length":1000000,"status":0,"pricing":{"prompt":"0.000003","completion":"0.000015","input_cache_read":"0.0000003","input_cache_write":"0.00000375","discount":0}}
	]}}`))
	if err != nil {
		t.Fatal(err)
	}
	ep, rates, ok := SelectPreferredEndpoint(UpstreamModel{ID: "anthropic/claude-sonnet-4.5", Author: "anthropic", ContextLength: 1000000}, claudeEndpoints)
	if !ok || ep.ProviderName != "Amazon Bedrock" || rates.prompt != 3 || rates.completion != 15 {
		t.Fatalf("claude-sonnet-4.5 selected %+v rates=%+v ok=%v", ep, rates, ok)
	}

	// 3. A maker with no provider mapping is identified by its author namespace.
	_, localEndpoints, _, err := DecodeOpenRouterEndpoints([]byte(`{"data":{"id":"acme/acme-large","endpoints":[
		{"provider_name":"CheapReseller","tag":"cheap","context_length":131072,"status":0,"pricing":{"prompt":"0.0000001","completion":"0.0000003","discount":0}},
		{"provider_name":"Acme","tag":"acme","context_length":131072,"status":0,"pricing":{"prompt":"0.0000009","completion":"0.000003","discount":0}}
	]}}`))
	if err != nil {
		t.Fatal(err)
	}
	ep, rates, ok = SelectPreferredEndpoint(UpstreamModel{ID: "acme/acme-large", Author: "acme", ContextLength: 131072}, localEndpoints)
	if !ok || ep.ProviderName != "Acme" || rates.prompt != 0.9 || rates.completion != 3 {
		t.Fatalf("acme-large selected %+v rates=%+v ok=%v", ep, rates, ok)
	}
}

func TestPreferredEndpointRequiresImageOutputRate(t *testing.T) {
	t.Parallel()
	model := UpstreamModel{ID: "openai/gpt-image-2", Author: "openai", OutputModalities: []string{"image"}, PromptPricePer1M: 8, CompletionPer1M: 30}
	_, endpoints, _, err := DecodeOpenRouterEndpoints([]byte(`{"data":{"id":"openai/gpt-image-2","endpoints":[
		{"provider_name":"OpenAI","tag":"openai","pricing":{"prompt":"0.000008","completion":"0.000008"}}
	]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if ep, rates, ok := SelectPreferredEndpoint(model, endpoints); ok {
		t.Fatalf("pure-image endpoint without image_output must not replace the catalog price: %+v %+v", ep, rates)
	}
	endpoints[0].Pricing["image_output"] = json.RawMessage(`"0.00003"`)
	if _, rates, ok := SelectPreferredEndpoint(model, endpoints); !ok || rates.completion != 30 {
		t.Fatalf("image_output endpoint should be accepted: %+v ok=%v", rates, ok)
	}
	model.OutputModalities = []string{"image", "text"}
	if _, rates, ok := SelectPreferredEndpoint(model, endpoints); !ok || rates.completion != 8 {
		t.Fatalf("mixed output keeps text completion rate: %+v ok=%v", rates, ok)
	}
}

// A reseller-only model keeps the rate OpenRouter publishes for the model. The
// fixture is deepseek/deepseek-v4-flash as OpenRouter served it: thirteen hosts,
// none of them DeepSeek, whose cheapest promoted rates made the console show a
// third-party retailer's price as the model's price.
func TestResellerOnlyModelKeepsCatalogRate(t *testing.T) {
	t.Parallel()
	body, err := os.ReadFile("testdata/deepseek_v4_flash_endpoints.json")
	if err != nil {
		t.Fatal(err)
	}
	id, endpoints, outputs, err := DecodeOpenRouterEndpoints(body)
	if err != nil || id != "deepseek/deepseek-v4-flash" || len(endpoints) != 13 {
		t.Fatalf("decode fixture: id=%q endpoints=%d err=%v", id, len(endpoints), err)
	}
	model := UpstreamModel{ID: id, Author: "deepseek", OutputModalities: outputs, ContextLength: 1048576, PromptPricePer1M: 0.09, CompletionPer1M: 0.18, CacheReadPer1M: 0.018, CacheWritePer1M: 0.09}
	if ep, rates, ok := SelectPreferredEndpoint(model, endpoints); ok {
		t.Fatalf("reseller %q must not price %s: rates=%+v", ep.ProviderName, id, rates)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/models/deepseek/deepseek-v4-flash/endpoints" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	defer server.Close()
	client := NewOpenRouterClientWithTransport(server.Client().Transport, server.URL+"/api/v1/models")
	resolved, ok, err := client.FetchModelEndpoints(context.Background(), model)
	if err != nil || ok {
		t.Fatalf("FetchModelEndpoints = ok=%v err=%v, want the catalog rate", ok, err)
	}
	if resolved.PromptPricePer1M != 0.09 || resolved.CompletionPer1M != 0.18 || resolved.EndpointProvider != "" || resolved.EndpointTag != "" {
		t.Fatalf("catalog rate lost: %+v", resolved)
	}
}

func TestOpenRouterClientFetchModelEndpoints(t *testing.T) {
	t.Parallel()
	tooLongTag := strings.Repeat("t", 129)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/models/z-ai/glm-5.4/endpoints":
			if r.URL.RawQuery != "" {
				http.Error(w, "unexpected query on endpoints", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"data":{"id":"z-ai/glm-5.4","endpoints":[
				{"provider_name":"PrimeIntellect","tag":"primeintellect","context_length":1048576,"status":0,"pricing":{"prompt":"0.0000012","completion":"0.000004"}},
				{"provider_name":"Z.AI","tag":"z-ai/fp8","context_length":1048576,"status":0,"pricing":{"prompt":"0.0000014","completion":"0.0000044","input_cache_read":"0.00000026"}}
			]}}`))
		case "/api/v1/models/google/gemini-2.5-pro/endpoints":
			_, _ = w.Write([]byte(`{"data":{"id":"google/gemini-2.5-pro","endpoints":[]}}`))
		case "/api/v1/models/vendor/redirected/endpoints":
			_, _ = w.Write([]byte(`{"data":{"id":"other/different-model","endpoints":[
				{"provider_name":"Other","tag":"other","pricing":{"prompt":"0.000009","completion":"0.00009"}}
			]}}`))
		case "/api/v1/models/vendor/long-tag/endpoints":
			_, _ = w.Write([]byte(`{"data":{"id":"vendor/long-tag","endpoints":[
				{"provider_name":"Vendor","tag":"` + tooLongTag + `","pricing":{"prompt":"0.000002","completion":"0.000008"}},
				{"provider_name":"Vendor","tag":"vendor","pricing":{"prompt":"0.000003","completion":"0.000009"}}
			]}}`))
		case "/api/v1/models/vendor/inf-rate/endpoints":
			_, _ = w.Write([]byte(`{"data":{"id":"vendor/inf-rate","endpoints":[
				{"provider_name":"Vendor","tag":"bad","pricing":{"prompt":"1e400","completion":"0.000001"}},
				{"provider_name":"Vendor","tag":"good","pricing":{"prompt":"0.000002","completion":"0.000008"}}
			]}}`))
		case "/api/v1/models/vendor/model?preview/endpoints":
			if r.URL.EscapedPath() != "/api/v1/models/vendor/model%3Fpreview/endpoints" {
				t.Errorf("endpoint path escaped incorrectly: %s", r.URL.EscapedPath())
			}
			_, _ = w.Write([]byte(`{"data":{"id":"vendor/model?preview","endpoints":[]}}`))
		case "/api/v1/models/vendor/no-id/endpoints":
			_, _ = w.Write([]byte(`{"data":{"endpoints":[
				{"provider_name":"Vendor","tag":"vendor","pricing":{"prompt":"0.000002","completion":"0.000008"}}
			]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := NewOpenRouterClientWithTransport(server.Client().Transport, server.URL+"/api/v1/models?source=test")

	updated, ok, err := client.FetchModelEndpoints(context.Background(), UpstreamModel{ID: "z-ai/glm-5.4", Author: "z-ai", PromptPricePer1M: 1.2, CompletionPer1M: 4.0})
	if err != nil || !ok || updated.EndpointProvider != "Z.AI" || updated.EndpointTag != "z-ai/fp8" || updated.PromptPricePer1M != 1.4 {
		t.Fatalf("FetchModelEndpoints z-ai/glm-5.4 = %+v ok=%v err=%v", updated, ok, err)
	}
	fallback, ok, err := client.FetchModelEndpoints(context.Background(), UpstreamModel{ID: "google/gemini-2.5-pro", Author: "google", PromptPricePer1M: 1.25, CompletionPer1M: 10})
	if err != nil || ok || fallback.PromptPricePer1M != 1.25 {
		t.Fatalf("empty endpoints must keep model-level price: %+v ok=%v err=%v", fallback, ok, err)
	}
	if _, _, err := client.FetchModelEndpoints(context.Background(), UpstreamModel{ID: "vendor/redirected", Author: "vendor", PromptPricePer1M: 1.0, CompletionPer1M: 2.0}); err == nil {
		t.Fatal("mismatched endpoint model id should return a retryable error")
	}
	if _, _, err := client.FetchModelEndpoints(context.Background(), UpstreamModel{ID: "vendor/no-id", Author: "vendor", PromptPricePer1M: 1.0, CompletionPer1M: 2.0}); err == nil {
		t.Fatal("missing envelope data.id should return a retryable error")
	}
	longTagModel, ok, err := client.FetchModelEndpoints(context.Background(), UpstreamModel{ID: "vendor/long-tag", Author: "vendor", PromptPricePer1M: 1.0, CompletionPer1M: 2.0})
	if err != nil || !ok || longTagModel.EndpointProvider != "Vendor" || longTagModel.EndpointTag != "vendor" || longTagModel.PromptPricePer1M != 3.0 {
		t.Fatalf("oversized tag should be excluded before ranking, keeping the Vendor endpoint: %+v ok=%v err=%v", longTagModel, ok, err)
	}
	infModel, ok, err := client.FetchModelEndpoints(context.Background(), UpstreamModel{ID: "vendor/inf-rate", Author: "vendor", PromptPricePer1M: 1.0, CompletionPer1M: 2.0})
	if err != nil || !ok || infModel.EndpointTag != "good" || infModel.PromptPricePer1M != 2.0 {
		t.Fatalf("infinite rate should be rejected before selection: %+v ok=%v err=%v", infModel, ok, err)
	}
	if _, _, err := client.FetchModelEndpoints(context.Background(), UpstreamModel{ID: "vendor/model?preview", Author: "vendor"}); err != nil {
		t.Fatalf("escaped endpoint path: %v", err)
	}
	for _, id := range []string{"vendor/.", "vendor/..", "./model", "../model"} {
		if _, ok, err := client.FetchModelEndpoints(context.Background(), UpstreamModel{ID: id}); ok || err != nil {
			t.Errorf("dot segment %q must not issue a request: ok=%v err=%v", id, ok, err)
		}
	}
	if _, _, err := client.FetchModelEndpoints(context.Background(), UpstreamModel{ID: "vendor/missing", Author: "vendor"}); err == nil {
		t.Fatal("expected HTTP 404 error for missing endpoints route")
	}
}
