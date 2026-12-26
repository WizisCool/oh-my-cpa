package operations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/capability"
	appcrypto "github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/domain"
	"github.com/oh-my-cpa/oh-my-cpa/internal/pricing"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

type candidateFailingPricing struct {
	Pricing
	prices []pricing.ModelPrice
}

func (f candidateFailingPricing) ListPrices(context.Context) ([]pricing.ModelPrice, error) {
	return f.prices, nil
}

func (candidateFailingPricing) ListChannels(context.Context) ([]pricing.ChannelMultiplier, error) {
	return nil, nil
}

func (candidateFailingPricing) Candidates(context.Context, []pricing.ModelPrice) (map[string]pricing.Candidate, error) {
	return nil, errors.New("snapshot unreadable")
}

// pricing_list also backs the pricing_set and pricing_delete previews, so a
// candidate lookup that fails must leave the list readable.
func TestPriceListSurvivesAFailedCandidateLookup(t *testing.T) {
	t.Parallel()
	service := &Service{Pricing: candidateFailingPricing{prices: []pricing.ModelPrice{{Model: "claude-sonnet", Source: pricing.SourceManual}}}}
	page, err := service.ListPrices(context.Background(), PriceQuery{})
	if err != nil {
		t.Fatalf("ListPrices failed with the candidate lookup: %v", err)
	}
	if len(page.Items) != 1 || page.Candidates == nil || len(page.Candidates) != 0 {
		t.Fatalf("page = %+v, want the price with no candidates", page)
	}
}

// bookPricing is a price book small enough to read in a test: two priced
// models, two unpriced ones and a three-model OpenRouter snapshot.
type bookPricing struct {
	Pricing
	prices   []pricing.ModelPrice
	channels []pricing.ChannelMultiplier
	catalog  []pricing.UpstreamModel
	unpriced []string
}

func newBookPricing() bookPricing {
	return bookPricing{
		prices: []pricing.ModelPrice{
			{Model: "deepseek-chat", PromptPricePer1M: 2, CompletionPer1M: 8, PriceMultiplier: 1, Source: pricing.SourceManual, Mode: pricing.ModeCustom, Tiers: []pricing.PriceTier{}},
			{Model: "gpt-5", PromptPricePer1M: 1.25, CompletionPer1M: 10, PriceMultiplier: 1, Source: pricing.SourceOpenRouter, Mode: pricing.ModeAuto, Tiers: []pricing.PriceTier{}},
		},
		channels: []pricing.ChannelMultiplier{{Channel: "relay", Multiplier: 0.5}},
		catalog: []pricing.UpstreamModel{
			{ID: "deepseek/deepseek-chat-v3", Name: "DeepSeek Chat V3", PromptPricePer1M: 0.3, CompletionPer1M: 1.2, EndpointProvider: "DeepSeek", EndpointTag: "deepseek"},
			{ID: "deepseek/deepseek-chat", Name: "DeepSeek Chat", PromptPricePer1M: 0.27, CompletionPer1M: 1.1},
			{ID: "openai/gpt-5", Name: "GPT-5", PromptPricePer1M: 1.25, CompletionPer1M: 10},
		},
		unpriced: []string{"house-model", "qwen-max"},
	}
}

func (f bookPricing) ListPrices(context.Context) ([]pricing.ModelPrice, error) { return f.prices, nil }
func (f bookPricing) ListChannels(context.Context) ([]pricing.ChannelMultiplier, error) {
	return f.channels, nil
}
func (f bookPricing) StoredCatalog(context.Context) ([]pricing.UpstreamModel, error) {
	return f.catalog, nil
}
func (f bookPricing) UsedUnpricedModels(context.Context, int) ([]string, error) {
	return append([]string(nil), f.unpriced...), nil
}
func (f bookPricing) Suggestions(_ context.Context, model string, limit int) ([]pricing.UpstreamModel, error) {
	if model != "qwen-max" {
		return nil, nil
	}
	return f.catalog[:min(limit, len(f.catalog))], nil
}
func (bookPricing) AutomaticMatch(context.Context, string) (pricing.Match, bool, error) {
	return pricing.Match{}, false, nil
}
func (bookPricing) Candidates(context.Context, []pricing.ModelPrice) (map[string]pricing.Candidate, error) {
	return nil, nil
}
func (bookPricing) SyncStateView(context.Context) (pricing.SyncState, bool, error) {
	return pricing.SyncState{LastError: "GET https://openrouter.ai: 502 upstream body", AutoSyncIntervalHours: 24}, true, nil
}
func (bookPricing) IsRunning() bool { return false }
func (f bookPricing) PreviewModeChange(_ context.Context, change pricing.ModeChange) (pricing.ModelPrice, error) {
	switch change.Mode {
	case pricing.ModeCustom:
		row := change.Price
		row.Source, row.Mode, row.PriceMultiplier = pricing.SourceManual, change.Mode, max(change.Multiplier, 1)
		return row, nil
	case pricing.ModeLinked:
		for _, upstream := range f.catalog {
			if upstream.ID == change.UpstreamID {
				return upstream.PriceFor(change.Model, pricing.MatchLinked, change.Multiplier, 0), nil
			}
		}
		return pricing.ModelPrice{}, fmt.Errorf("%w: %q", pricing.ErrUpstreamNotFound, change.UpstreamID)
	}
	return pricing.ModelPrice{}, fmt.Errorf("%w: %q", pricing.ErrNoAutomaticMatch, change.Model)
}

func pricingExecutor(t *testing.T) *capability.Executor {
	t.Helper()
	ctx := context.Background()
	database, err := repository.Open(ctx, filepath.Join(t.TempDir(), "pricing.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	repo := repository.New(database)
	cipher, err := appcrypto.New(strings.Repeat("p", 32))
	if err != nil {
		t.Fatal(err)
	}
	registry := capability.NewRegistry()
	service := &Service{Pricing: newBookPricing(), Repo: repo, Cipher: cipher}
	for _, register := range []func(*capability.Registry) error{service.registerPricingCapabilities, service.registerUsageAnalytics} {
		if err := register(registry); err != nil {
			t.Fatal(err)
		}
	}
	return &capability.Executor{Registry: registry, Store: repository.AgentStore{Repo: repo, Cipher: cipher}}
}

// A refused price is corrected by the agent before the operator is asked, so the
// refusal has to say which field was wrong on both adapters.
func TestPricingSetRefusalsNameWhatToChange(t *testing.T) {
	t.Parallel()
	executor := pricingExecutor(t)
	for _, adapter := range []string{"agent", "mcp"} {
		principal := capability.Principal{ID: "administrator", Adapter: adapter, IsAdmin: true}
		for _, test := range []struct {
			arguments  string
			wantDetail string
		}{
			{`{"action":"set_model","model_price":{"model":"deepseek-chat","mode":"custom","prompt_price_per_1m":2,"tiers":[{"utc_start":30,"utc_end":830,"time_zone":"Beijing"}]}}`, "time_zone"},
			{`{"action":"set_model","model_price":{"model":"deepseek-chat","mode":"custom","prompt_price_per_1m":2,"tiers":[{"utc_start":30}]}}`, "utc_start and utc_end"},
			{`{"action":"set_model","model_price":{"model":"deepseek-chat","mode":"custom","prompt_price_per_1m":2,"tiers":[{"utc_start":900,"utc_end":1200,"weekdays":[]}]}}`, "weekdays"},
			{`{"action":"set_model","model_price":{"model":"deepseek-chat","mode":"custom","prompt_price_per_1m":2,"tiers":[{"utc_start":900,"utc_end":1200,"holiday_calendar":"us"}]}}`, "holiday_calendar"},
			{`{"action":"set_model","model_price":{"model":"deepseek-chat","mode":"custom","prompt_price_per_1m":2,"tiers":[{"utc_start":900,"utc_end":1200,"exclude_dates":["2026-02-30"]}]}}`, "exclude_dates"},
			{`{"action":"set_model","model_price":{"model":"deepseek-chat","mode":"linked"}}`, "upstream_id"},
			{`{"action":"set_model","model_price":{"model":"deepseek-chat","mode":"linked","upstream_id":"deepseek/nope"}}`, "OpenRouter price list"},
			{`{"action":"set_model","model_price":{"model":"house-model","mode":"auto"}}`, "automatically"},
			{`{"action":"set_model","model_price":{"model":"deepseek-chat","mode":"manual"}}`, "auto, linked or custom"},
		} {
			result, err := executor.Invoke(context.Background(), principal, "pricing_mutate", json.RawMessage(test.arguments), "")
			if err != nil || result.Status != "error" || result.Code != "invalid_parameters" || !strings.Contains(result.Detail, test.wantDetail) {
				t.Errorf("%s %s: %+v %v, want invalid_parameters naming %q", adapter, test.arguments, result, err, test.wantDetail)
			}
		}
		result, err := executor.Invoke(context.Background(), principal, "pricing_mutate",
			json.RawMessage(`{"action":"set_model","model_price":{"model":"deepseek-chat","mode":"custom","prompt_price_per_1m":2,"tiers":[{"utc_start":900,"utc_end":1200,"time_zone":"Asia/Shanghai","weekdays":[1,2,3,4,5],"holiday_calendar":"cn","exclude_dates":["2026-12-25"],"prompt_price_per_1m":4}]}}`), "")
		if err != nil || result.Status != "pending" || result.OperationID == "" {
			t.Errorf("%s: a valid zoned weekday/holiday tier was not prepared for approval: %+v %v", adapter, result, err)
		}
	}
}

func TestPricingQuoteDryRunsAProposalOnItsOwnClock(t *testing.T) {
	t.Parallel()
	service := &Service{Pricing: newBookPricing()}
	start, end, rate := 30, 830, 1.0
	proposed := &PriceInput{Model: "deepseek-chat", Mode: pricing.ModeCustom, Prompt: 2, Completion: 8,
		Tiers: []pricing.PriceTier{{UTCStart: &start, UTCEnd: &end, TimeZone: "Asia/Shanghai", PromptPricePer1M: &rate}}}
	at := func(hour int) int64 { return time.Date(2026, 10, 6, hour, 0, 0, 0, time.UTC).UnixMilli() }

	offPeak, err := service.QuotePrice(context.Background(), QuoteInput{Proposed: proposed, InputTokens: 1_000_000, TimestampMS: at(17)})
	if err != nil || offPeak.Breakdown.TierIndex == nil || offPeak.CostUSD != 1 {
		t.Fatalf("01:00 in Beijing: %+v %v, want the off-peak tier at $1", offPeak, err)
	}
	peak, err := service.QuotePrice(context.Background(), QuoteInput{Proposed: proposed, InputTokens: 1_000_000, TimestampMS: at(4), Channel: "relay"})
	if err != nil || peak.Breakdown.TierIndex != nil || peak.CostUSD != 1 || peak.Breakdown.ChannelMultiplier != 0.5 {
		t.Fatalf("12:00 in Beijing through a 0.5x channel: %+v %v, want base $2 halved", peak, err)
	}
	// Weekday and holiday exclusions apply in pricing_quote dry-runs as well.
	peakStart, peakEnd, peakRate := 900, 1200, 4.0
	weekdayProposal := &PriceInput{
		Model: "deepseek-chat", Mode: pricing.ModeCustom, Prompt: 2, Completion: 8,
		Tiers: []pricing.PriceTier{{
			UTCStart: &peakStart, UTCEnd: &peakEnd, TimeZone: "Asia/Shanghai",
			Weekdays: []int{1, 2, 3, 4, 5}, HolidayCalendar: pricing.HolidayCalendarCN,
			PromptPricePer1M: &peakRate,
		}},
	}
	shanghai, _ := time.LoadLocation("Asia/Shanghai")
	weekdayPeak, err := service.QuotePrice(context.Background(), QuoteInput{Proposed: weekdayProposal, InputTokens: 1_000_000, TimestampMS: time.Date(2026, 4, 13, 10, 0, 0, 0, shanghai).UnixMilli()})
	if err != nil || weekdayPeak.Breakdown.TierIndex == nil || weekdayPeak.CostUSD != 4 {
		t.Fatalf("Monday 10:00 Beijing: %+v %v, want peak $4", weekdayPeak, err)
	}
	holidayOffPeak, err := service.QuotePrice(context.Background(), QuoteInput{Proposed: weekdayProposal, InputTokens: 1_000_000, TimestampMS: time.Date(2026, 4, 6, 10, 0, 0, 0, shanghai).UnixMilli()})
	if err != nil || holidayOffPeak.Breakdown.TierIndex != nil || holidayOffPeak.CostUSD != 2 {
		t.Fatalf("Qingming Monday 10:00 Beijing: %+v %v, want off-peak $2", holidayOffPeak, err)
	}
	weekendMakeupOffPeak, err := service.QuotePrice(context.Background(), QuoteInput{Proposed: weekdayProposal, InputTokens: 1_000_000, TimestampMS: time.Date(2026, 5, 9, 10, 0, 0, 0, shanghai).UnixMilli()})
	if err != nil || weekendMakeupOffPeak.Breakdown.TierIndex != nil || weekendMakeupOffPeak.CostUSD != 2 {
		t.Fatalf("Saturday makeup workday 10:00 Beijing: %+v %v, want off-peak $2", weekendMakeupOffPeak, err)
	}
	stored, err := service.QuotePrice(context.Background(), QuoteInput{Model: "gpt-5", InputTokens: 1_000_000, OutputTokens: 1_000_000})
	if err != nil || stored.CostUSD != 11.25 {
		t.Fatalf("stored price: %+v %v", stored, err)
	}
	for name, input := range map[string]QuoteInput{
		"an unpriced model":       {Model: "house-model", InputTokens: 1},
		"neither model nor draft": {InputTokens: 1},
		"negative tokens":         {Model: "gpt-5", InputTokens: -1},
	} {
		if _, err := service.QuotePrice(context.Background(), input); err == nil || err.Error() != "invalid_parameters" || capability.ErrorDetail(err) == "" {
			t.Errorf("%s: err = %v, want invalid_parameters with a detail", name, err)
		}
	}
}

func TestPricingCatalogSearchPutsTheExactIdFirst(t *testing.T) {
	t.Parallel()
	service := &Service{Pricing: newBookPricing()}
	page, err := service.SearchPricingCatalog(context.Background(), CatalogSearchInput{Query: "deepseek chat"})
	if err != nil || page.Total != 2 || page.HasMore || len(page.Items) != 2 || page.Items[0].ID != "deepseek/deepseek-chat" {
		t.Fatalf("page = %+v %v, want both DeepSeek models with the exact id first", page, err)
	}
	if page.Items[0].Tiers == nil {
		t.Fatal("tiers must be a list on the wire")
	}
	if page, err = service.SearchPricingCatalog(context.Background(), CatalogSearchInput{Query: "claude"}); err != nil || page.Total != 0 || len(page.Items) != 0 {
		t.Fatalf("no match: %+v %v", page, err)
	}
	if page, err = service.SearchPricingCatalog(context.Background(), CatalogSearchInput{}); err != nil || page.Total != 3 {
		t.Fatalf("empty query lists the snapshot: %+v %v", page, err)
	}
}

func TestPricingOverviewCountsModesAndWithholdsTheSyncError(t *testing.T) {
	t.Parallel()
	service := &Service{Pricing: newBookPricing()}
	overview, err := service.OverviewPricing(context.Background(), OffsetInput{})
	if err != nil {
		t.Fatal(err)
	}
	if overview.Coverage != (PriceCoverage{Auto: 1, Custom: 1, Unpriced: 2}) {
		t.Fatalf("coverage = %+v", overview.Coverage)
	}
	if !overview.Sync.HasFailed || overview.Sync.UpstreamModels != 3 || overview.Sync.AutoSyncIntervalHours != 24 {
		t.Fatalf("sync = %+v", overview.Sync)
	}
	raw, _ := json.Marshal(overview)
	if strings.Contains(string(raw), "upstream body") {
		t.Fatalf("the stored sync error reached the agent: %s", raw)
	}
	if len(overview.Unpriced) != 2 || overview.Unpriced[1].Model != "qwen-max" || len(overview.Unpriced[1].Suggestions) != 2 || len(overview.Unpriced[0].Suggestions) != 0 {
		t.Fatalf("unpriced = %+v", overview.Unpriced)
	}
}

func TestPricingReadsAreOfferedToBothAdapters(t *testing.T) {
	t.Parallel()
	executor := pricingExecutor(t)
	for _, adapter := range []string{"agent", "mcp"} {
		principal := capability.Principal{ID: "administrator", Adapter: adapter, IsAdmin: true}
		for name, arguments := range map[string]string{
			"overview":       `{"mode":"overview"}`,
			"model":          `{"mode":"model","model":"deepseek-chat"}`,
			"catalog_search": `{"mode":"catalog_search","query":"gpt"}`,
			"quote":          `{"mode":"quote","quote":{"model":"gpt-5","input_tokens":1000}}`,
		} {
			result, err := executor.Invoke(context.Background(), principal, "pricing_inspect", json.RawMessage(arguments), "")
			if err != nil || result.Status != "success" {
				t.Errorf("%s %s: %+v %v", adapter, name, result, err)
			}
		}
		result, err := executor.Invoke(context.Background(), principal, "requests_inspect", json.RawMessage(`{"id":404}`), "")
		if err != nil || result.Status != "error" || result.Code != "resource_missing" {
			t.Errorf("%s: a missing request must be resource_missing: %+v %v", adapter, result, err)
		}
	}
}

// The breakdown is declared from repository types that were shaped for HTTP, so
// its inferred schema has to accept what the repository actually returns.
func TestRequestCostBreakdownResultsPassTheirOwnSchema(t *testing.T) {
	t.Parallel()
	definition, err := pricingExecutor(t).Registry.Lookup("requests_inspect", capability.Principal{Adapter: "mcp", IsAdmin: true})
	if err != nil {
		t.Fatal(err)
	}
	nanos, tier, start, end := int64(1_000_000_000), int64(0), 30, 830
	price := pricing.ModelPrice{Model: "deepseek-chat", PromptPricePer1M: 2, PriceMultiplier: 1, Source: pricing.SourceManual,
		Tiers: []pricing.PriceTier{{UTCStart: &start, UTCEnd: &end, TimeZone: "Asia/Shanghai"}}}
	quote, err := pricing.Quote(price, 1, pricing.Tokens{Input: 1_000_000}, time.Date(2026, 10, 6, 17, 0, 0, 0, time.UTC).UnixMilli(), "")
	if err != nil {
		t.Fatal(err)
	}
	for name, breakdown := range map[string]repository.RequestCostBreakdown{
		"unpriced": {Status: "unpriced"},
		"priced": {Status: "priced", StoredNanos: &nanos, StoredTier: &tier, Quote: &quote, RecomputedMatches: true,
			Version: &repository.PriceVersion{ID: 7, Available: true, Price: repository.VersionPrice{ModelPrice: price}}},
	} {
		bd := breakdown
		if _, err := definition.ValidateOutput(RequestsInspectOutput{Mode: "detail", CostBreakdown: &bd}); err != nil {
			t.Errorf("%s breakdown refused by its schema: %v", name, err)
		}
	}
}

func TestRequestProjectionPreservesCanonicalEvidence(t *testing.T) {
	t.Parallel()
	for _, accounting := range []*usage.TokenAccounting{nil, {Version: 2, Status: "complete", RawTokens: usage.TokenStats{InputTokens: 100, OutputTokens: 30, ReasoningTokens: 10, TotalTokens: 140}}} {
		status := "legacy"
		if accounting != nil {
			status = "complete"
		}
		row := repository.UsageEventRow{ID: 305, Model: "fixture", RequestID: "fixture-request", Accounting: accounting, Tokens: usage.TokenStats{InputTokens: 100, OutputTokens: 40, ReasoningTokens: 10, TotalTokens: 140}}
		want := RequestItem{ID: 305, Model: "fixture", CallPoint: "fixture", RequestID: "fixture-request", AccountingStatus: status, Accounting: accounting, InputTokens: 100, OutputTokens: 40, ReasoningTokens: 10, Tokens: 140}
		if got := projectRequest(row); !reflect.DeepEqual(got, want) {
			t.Fatalf("request accounting projection = %+v, want %+v", got, want)
		}
	}
}

func TestRequestDetailsExposeStructuredEvidenceOnlyOnSingleReads(t *testing.T) {
	t.Parallel()
	executor := pricingExecutor(t)
	store := executor.Store
	if err := store.Repo.UpsertInstance(context.Background(), domain.CPAInstance{ID: "default", Name: "Fixture", BaseURL: "http://127.0.0.1:8317", ManagementKeyCiphertext: []byte{0}, ManagementKeyNonce: []byte{0}, Status: "unknown"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	event, err := usage.DecodeEvent(`{"request_id":"structured-agent","failed":true,"fail":{"status_code":400,"code":"request_scoped","body":"Use the Images API; api_key=sk-fixture-private"},"upstream_endpoint":"POST /v1/responses","upstream_origin":"https://relay.example.com:8443","upstream_transport":"websocket_relay","tokens":{"input_tokens":3,"total_tokens":3,"audio_input_tokens":0},"tool_usage_details":{"web_search_calls":0},"iterations":[{"output_tokens":0}],"cost_details":{"cost":0,"is_byok":false},"image_details":{"size":"1024x1024"}}`, "default", now)
	if err != nil {
		t.Fatal(err)
	}
	codes := map[string]usage.FailureCode{
		"request": usage.FailureRequestScoped, "stream": usage.FailureStreamTruncated,
		"cooldown": usage.FailureForceCooldown,
		"absent":   "", "unknown": "future_classification", "success": usage.FailureRequestScoped,
	}
	var events []usage.Event
	for name, code := range codes {
		copy := event
		copy.EventKey, copy.RequestID, copy.FailCode = name, name, code
		copy.Failed = name != "success"
		if name == "absent" {
			copy.UpstreamEndpoint, copy.UpstreamOrigin, copy.UpstreamTransport = "", "", ""
		}
		events = append(events, copy)
	}
	if _, err := store.Repo.InsertUsageEvents(context.Background(), events); err != nil {
		t.Fatal(err)
	}
	page, err := store.Repo.ListUsageEvents(context.Background(), repository.UsageEventFilter{Limit: 10})
	if err != nil || len(page.Items) != len(events) {
		t.Fatalf("list: %+v %v", page, err)
	}
	for _, adapter := range []string{"agent", "mcp"} {
		principal := capability.Principal{ID: "administrator", Adapter: adapter, IsAdmin: true}
		for _, row := range page.Items {
			result, err := executor.Invoke(context.Background(), principal, "requests_inspect", json.RawMessage(fmt.Sprintf(`{"id":%d}`, row.ID)), "")
			if err != nil || result.Status != "success" {
				t.Fatalf("%s detail: %+v %v", adapter, result, err)
			}
			var out RequestsInspectOutput
			if err := json.Unmarshal(result.Data, &out); err != nil || out.Detail == nil || !reflect.DeepEqual(out.Detail.StructuredUsage, event.StructuredUsage) {
				t.Fatalf("%s structured evidence: %s %v", adapter, result.Data, err)
			}
			detail := *out.Detail
			wantCode, wantStatus := codes[row.RequestID], 400
			if row.RequestID == "unknown" || row.RequestID == "success" {
				wantCode = ""
			}
			if row.RequestID == "success" {
				wantStatus = 0
			}
			if detail.FailCode != wantCode || detail.FailStatusCode != wantStatus || strings.Contains(string(result.Data), "fail_body") || strings.Contains(string(result.Data), "sk-fixture-private") {
				t.Fatalf("%s failure evidence for %s: %s", adapter, row.RequestID, result.Data)
			}
			if row.RequestID == "absent" {
				if detail.UpstreamEndpoint != "" || detail.UpstreamOrigin != "" || detail.UpstreamTransport != "" ||
					strings.Contains(string(result.Data), "upstream_endpoint") ||
					strings.Contains(string(result.Data), "upstream_origin") ||
					strings.Contains(string(result.Data), "upstream_transport") {
					t.Fatalf("%s absent record invented upstream target: %s", adapter, result.Data)
				}
			} else if detail.UpstreamEndpoint != "POST /v1/responses" ||
				detail.UpstreamOrigin != "https://relay.example.com:8443" ||
				detail.UpstreamTransport != usage.UpstreamTransportWebsocketRelay {
				t.Fatalf("%s upstream target for %s: %+v", adapter, row.RequestID, detail)
			}
		}
		result, err := executor.Invoke(context.Background(), principal, "requests_inspect", json.RawMessage(`{"mode":"list"}`), "")
		if err != nil || result.Status != "success" || strings.Contains(string(result.Data), "structured_usage") || strings.Contains(string(result.Data), "fail_code") || strings.Contains(string(result.Data), "fail_body") || strings.Contains(string(result.Data), "fail_status_code") ||
			strings.Contains(string(result.Data), "upstream_endpoint") || strings.Contains(string(result.Data), "upstream_origin") || strings.Contains(string(result.Data), "upstream_transport") {
			t.Fatalf("%s list expanded detail: %+v %v", adapter, result, err)
		}
	}
}

func TestPricingWriteRevisionsCoverHistoricalObservedModels(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database, err := repository.Open(ctx, filepath.Join(t.TempDir(), "historical-pricing.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	repo := repository.New(database)
	if err := repo.UpsertInstance(ctx, domain.CPAInstance{ID: "default", Name: "Fixture", BaseURL: "http://127.0.0.1:8317", ManagementKeyCiphertext: []byte{0}, ManagementKeyNonce: []byte{0}, Status: "unknown"}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ReplacePricingModels(ctx, map[string]string{"active-model": "active-model"}); err != nil {
		t.Fatal(err)
	}
	oldTS := time.Now().Add(-45 * 24 * time.Hour).UnixMilli()
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{{
		InstanceID: "default", EventKey: "hist-1", Provider: "antigravity",
		Model: "legacy-variant", TimestampMS: oldTS, InputTokens: 1_000_000,
	}}); err != nil {
		t.Fatal(err)
	}
	pricingSvc := pricing.NewService(repo, nil, nil)
	if _, err := pricingSvc.SetModelMode(ctx, pricing.ModeChange{
		Model: "legacy-variant", Mode: pricing.ModeCustom,
		Price: pricing.ModelPrice{PromptPricePer1M: 1, CompletionPer1M: 2}, Multiplier: 1,
	}); err != nil {
		t.Fatal(err)
	}
	// Active price-book list still excludes the >30d historical model.
	active, err := pricingSvc.ListPrices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range active {
		if row.Model == "legacy-variant" {
			t.Fatalf("active ListPrices unexpectedly included >30d historical model: %+v", active)
		}
	}

	cipher, err := appcrypto.New(strings.Repeat("p", 32))
	if err != nil {
		t.Fatal(err)
	}
	registry := capability.NewRegistry()
	service := &Service{Pricing: pricingSvc, Repo: repo, Cipher: cipher}
	if err := service.Register(registry); err != nil {
		t.Fatal(err)
	}
	executor := &capability.Executor{Registry: registry, Store: repository.AgentStore{Repo: repo, Cipher: cipher}}
	principal := capability.Principal{ID: "administrator", Adapter: "agent", IsAdmin: true}

	// Prepare a pricing_mutate set_model edit against legacy-variant.
	prepared, err := executor.Invoke(ctx, principal, "pricing_mutate",
		json.RawMessage(`{"action":"set_model","model_price":{"model":"legacy-variant","mode":"custom","prompt_price_per_1m":3,"completion_price_per_1m":6,"price_multiplier":1}}`), "")
	if err != nil || prepared.Status != "pending" || prepared.OperationID == "" {
		t.Fatalf("prepare pricing_mutate = %+v, err=%v", prepared, err)
	}
	// A second writer updates the historical model before approval commits.
	if _, err := pricingSvc.SetModelMode(ctx, pricing.ModeChange{
		Model: "legacy-variant", Mode: pricing.ModeCustom,
		Price: pricing.ModelPrice{PromptPricePer1M: 5, CompletionPer1M: 10}, Multiplier: 1,
	}); err != nil {
		t.Fatal(err)
	}
	// Approving the stale prepared operation must fail with resource_conflict and leave $5/$10 intact.
	operation, err := executor.Decide(ctx, principal, prepared.OperationID, true, "")
	if err != nil {
		t.Fatalf("Decide returned unexpected transport err: %v", err)
	}
	if operation.Status != "error" || operation.Result.Code != "resource_conflict" {
		t.Fatalf("stale historical pricing_mutate was not rejected: %+v", operation)
	}
	stored, found, err := pricingSvc.GetPrice(ctx, "legacy-variant")
	if err != nil || !found || stored.PromptPricePer1M != 5 || stored.CompletionPer1M != 10 {
		t.Fatalf("concurrent price was overwritten: %+v found=%v err=%v", stored, found, err)
	}

	// Verify resource_delete model_price also rejects stale approvals on the historical model.
	delPrepared, err := executor.Invoke(ctx, principal, "resource_delete",
		json.RawMessage(`{"resource_type":"model_price","model":"legacy-variant"}`), "")
	if err != nil || delPrepared.Status != "pending" || delPrepared.OperationID == "" {
		t.Fatalf("prepare resource_delete model_price = %+v, err=%v", delPrepared, err)
	}
	if _, err := pricingSvc.SetModelMode(ctx, pricing.ModeChange{
		Model: "legacy-variant", Mode: pricing.ModeCustom,
		Price: pricing.ModelPrice{PromptPricePer1M: 7, CompletionPer1M: 14}, Multiplier: 1,
	}); err != nil {
		t.Fatal(err)
	}
	delOp, err := executor.Decide(ctx, principal, delPrepared.OperationID, true, "")
	if err != nil {
		t.Fatalf("Decide delete returned unexpected err: %v", err)
	}
	if delOp.Status != "error" || delOp.Result.Code != "resource_conflict" {
		t.Fatalf("stale historical resource_delete was not rejected: %+v", delOp)
	}
	if stored, found, err := pricingSvc.GetPrice(ctx, "legacy-variant"); err != nil || !found || stored.PromptPricePer1M != 7 {
		t.Fatalf("concurrent price was deleted by stale operation: %+v found=%v err=%v", stored, found, err)
	}

	// A fresh pricing_mutate without intervening edits succeeds.
	freshPrepared, err := executor.Invoke(ctx, principal, "pricing_mutate",
		json.RawMessage(`{"action":"set_model","model_price":{"model":"legacy-variant","mode":"custom","prompt_price_per_1m":9,"completion_price_per_1m":18,"price_multiplier":1}}`), "")
	if err != nil || freshPrepared.Status != "pending" {
		t.Fatalf("prepare fresh pricing_mutate = %+v, err=%v", freshPrepared, err)
	}
	freshOp, err := executor.Decide(ctx, principal, freshPrepared.OperationID, true, "")
	if err != nil || freshOp.Status != "success" {
		t.Fatalf("fresh pricing_set failed: %+v, err=%v", freshOp, err)
	}
	if stored, found, err := pricingSvc.GetPrice(ctx, "legacy-variant"); err != nil || !found || stored.PromptPricePer1M != 9 || stored.CompletionPer1M != 18 {
		t.Fatalf("fresh historical price not stored: %+v found=%v err=%v", stored, found, err)
	}
}

func TestPricingOverviewIncludesEndpointProvenanceOnSuggestions(t *testing.T) {
	t.Parallel()
	service := &Service{Pricing: newBookPricing()}
	overview, err := service.OverviewPricing(context.Background(), OffsetInput{})
	if err != nil {
		t.Fatal(err)
	}
	var qwen *UnpricedModel
	for i := range overview.Unpriced {
		if overview.Unpriced[i].Model == "qwen-max" {
			qwen = &overview.Unpriced[i]
			break
		}
	}
	if qwen == nil || len(qwen.Suggestions) == 0 || qwen.Suggestions[0].EndpointProvider != "DeepSeek" || qwen.Suggestions[0].EndpointTag != "deepseek" {
		t.Fatalf("OverviewPricing suggestions missing provenance: %+v", overview.Unpriced)
	}
}
