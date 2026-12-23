package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/agent"
	"github.com/oh-my-cpa/oh-my-cpa/internal/agui"
	"github.com/oh-my-cpa/oh-my-cpa/internal/auth"
	"github.com/oh-my-cpa/oh-my-cpa/internal/capability"
	"github.com/oh-my-cpa/oh-my-cpa/internal/operations"
	"github.com/oh-my-cpa/oh-my-cpa/internal/testkit"
)

func TestAgentHTTPManagementKeyAndCapabilityBoundary(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	response, body := getJSON(t, fixture.client, fixture.baseURL+"/omc/api/v1/capabilities")
	if response.StatusCode != 200 || !strings.Contains(string(body), "usage_analyze") {
		t.Fatalf("catalog %d %s", response.StatusCode, body)
	}
	response, body = getJSON(t, fixture.client, fixture.baseURL+"/omc/api/v1/agent/session")
	if response.StatusCode != 200 || !strings.Contains(string(body), `"turns":[]`) {
		t.Fatalf("session %d %s", response.StatusCode, body)
	}
	// An image is served only while the current conversation references it.
	response, body = getJSON(t, fixture.client, fixture.baseURL+"/omc/api/v1/agent/images/not-referenced")
	if response.StatusCode != 404 || !strings.Contains(string(body), "resource_not_found") {
		t.Fatalf("unreferenced image %d %s", response.StatusCode, body)
	}
	external := &http.Client{}
	call := func(method, path, payload, key string) (int, []byte) {
		request, _ := http.NewRequest(method, fixture.baseURL+"/omc/api/v1"+path, strings.NewReader(payload))
		request.Header.Set("Authorization", "Bearer "+key)
		response, err := external.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		return response.StatusCode, body
	}
	status, _ := call("GET", "/capabilities", "", "incorrect")
	if status != 401 {
		t.Fatal("invalid management key accepted")
	}
	status, body = call("GET", "/capabilities", "", "management-secret-value")
	if status != 200 || !strings.Contains(string(body), "inventory_read") {
		t.Fatalf("catalog %d %s", status, body)
	}
	for _, path := range []string{"/management/client-api-keys", "/agent/session", "/agent/mcp", "/agent/images/any", "/agent/runs/active", "/playground/runs/active", "/agent/runs/private-run", "/playground/runs/private-run"} {
		status, _ = call("GET", path, "", "management-secret-value")
		if status != 401 {
			t.Fatalf("bearer accepted outside capability API: %s %d", path, status)
		}
	}
	status, body = call("POST", "/capabilities/invoke", `{"name":"inventory_read","arguments":{"resource":"client_keys"}}`, "management-secret-value")
	if status != 200 || !strings.Contains(string(body), `"status":"success"`) {
		t.Fatalf("read %d %s", status, body)
	}
	fixture.state.mu.Lock()
	keys := append([]string{}, fixture.state.clientKeys...)
	fixture.state.mu.Unlock()
	for _, key := range append(keys, "management-secret-value") {
		if strings.Contains(string(body), key) {
			t.Fatal("key leaked")
		}
	}
	status, body = call("POST", "/capabilities/invoke", `{"name":"secret_provision","arguments":{"target":"client_key"}}`, "management-secret-value")
	if status != 200 || !strings.Contains(string(body), `"status":"pending"`) {
		t.Fatalf("prepare %d %s", status, body)
	}
	var receipt capability.Result
	if err := json.Unmarshal(body, &receipt); err != nil {
		t.Fatal(err)
	}
	status, _ = call("POST", "/agent/operations/"+receipt.OperationID+"/decision", `{"approve":true,"secret":"not-allowed"}`, "management-secret-value")
	if status != 401 {
		t.Fatal("MCP bearer approved its own operation")
	}
	previousIdentity := fixture.handler.auth.CapabilityIdentity()
	rotated, err := auth.New("rotated-management-value", "/omc", "")
	if err != nil {
		t.Fatal(err)
	}
	fixture.handler.auth = rotated
	status, _ = call("GET", "/capabilities", "", "management-secret-value")
	if status != 401 {
		t.Fatal("old management key accepted")
	}
	if fixture.handler.agent.executor.Authorize(context.Background(), previousIdentity, "secret_provision") {
		t.Fatal("old authority operation survived rotation")
	}
}

// Catalogue compactness is a regression assertion, never a limit on a running task.
func TestAgentCatalogueFitsTheSchemaBudget(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	if err := fixture.handler.ensureAgent(); err != nil {
		t.Fatal(err)
	}
	definitions := fixture.handler.agent.executor.Registry.List(agent.PRINCIPAL)
	if len(definitions) < 18 || len(definitions) > 25 {
		t.Fatalf("registry size out of expected consolidated range: %d definitions", len(definitions))
	}
	// The whole catalogue a console-declared run can offer: every capability plus the display tools.
	raw, err := json.Marshal(append(agent.ToolDeclarations(definitions), agent.DisplayToolDeclarations([]string{agent.PRESENT_OPENUI})...))
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 28<<10 {
		t.Fatalf("tool catalogue is %d bytes against a %d budget; trim a description deliberately and say why", len(raw), 28<<10)
	}
}

func TestAgentApprovalRequiresBrowserOrigin(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	response, _ := doJSON(t, fixture.client, "POST", fixture.baseURL+"/omc/api/v1/agent/operations/unknown/decision", `{"approve":true}`)
	if response.StatusCode != 403 {
		t.Fatalf("originless approval: %d", response.StatusCode)
	}
	if err := fixture.handler.ensureAgent(); err != nil {
		t.Fatal(err)
	}
	result, err := fixture.handler.agent.executor.Invoke(context.Background(), capability.Principal{ID: "administrator", Adapter: "agent", IsAdmin: true}, "secret_provision", json.RawMessage(`{"target":"client_key"}`), "")
	if err != nil || result.Status != "pending" {
		t.Fatalf("prepare %v %+v", err, result)
	}
	request, _ := http.NewRequest("POST", fixture.baseURL+"/omc/api/v1/agent/operations/"+result.OperationID+"/decision", strings.NewReader(`{"approve":true,"secret":"agent-private-key-marker"}`))
	request.Header.Set("Origin", fixture.baseURL)
	response, err = fixture.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != 200 || strings.Contains(string(body), "agent-private-key-marker") || !strings.Contains(string(body), `"status":"success"`) {
		t.Fatalf("approval %d %s", response.StatusCode, body)
	}
	events, err := fixture.handler.repo.ListAuditEvents(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(events)
	if strings.Contains(string(raw), "agent-private-key-marker") {
		t.Fatal("audit secret leak")
	}
}

// TestAgentRunSpeaksAGUI covers the run endpoint's two refusals. A malformed request is a plain 400;
// a well-formed one the runtime refuses before persisting anything is an event stream that never
// says RUN_STARTED, which is how the browser knows to hand the message back to the operator.
func TestAgentRunSpeaksAGUI(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	url := fixture.baseURL + "/omc/api/v1/agent/run"
	for _, body := range []string{
		`{"conversation_id":"","revision":0,"message":"hi","model":"m","client_key_fingerprint":"f"}`,
		`{"threadId":"","runId":"r1","protocolVersion":"1.0","messages":[{"id":"m1","role":"user","content":"hi"}],"forwardedProps":{"revision":0,"model":"m","client_key_fingerprint":"f","extra":1}}`,
		`{"threadId":"","runId":"r1","protocolVersion":"1.0","messages":[{"id":"m1","role":"user","content":"hi"}]}`,
		`{"threadId":"","runId":"r1","protocolVersion":"1.0","messages":[{"id":"m1","role":"user","content":"hi"}],"tools":[{"name":"keys_delete","description":"x"}],"forwardedProps":{"revision":0,"model":"m","client_key_fingerprint":"f"}}`,
		// A display tool the server has withdrawn is not one a console may declare.
		`{"threadId":"","runId":"r1","protocolVersion":"1.0","messages":[{"id":"m1","role":"user","content":"hi"}],"tools":[{"name":"render_chart","description":"x"}],"forwardedProps":{"revision":0,"model":"m","client_key_fingerprint":"f"}}`,
		// An image arrives as bytes; a URL would make the server fetch on the model's behalf.
		`{"threadId":"","runId":"r1","protocolVersion":"1.0","messages":[{"id":"m1","role":"user","content":[{"type":"binary","mimeType":"image/png","url":"https://example.test/a.png"}]}],"forwardedProps":{"revision":0,"model":"m","client_key_fingerprint":"f"}}`,
		`{"threadId":"","runId":"r1","protocolVersion":"1.0","messages":[{"id":"m1","role":"user","content":"hi"}],"context":[{"description":"console_page","value":"dashboard"}],"forwardedProps":{"revision":0,"model":"m","client_key_fingerprint":"f"}}`,
	} {
		response, payload := doJSON(t, fixture.client, "POST", url, body)
		if response.StatusCode != 400 || !strings.Contains(string(payload), "invalid_parameters") {
			t.Fatalf("accepted %s: %d %s", body, response.StatusCode, payload)
		}
	}
	response, payload := doJSON(t, fixture.client, "POST", url, `{"threadId":"","runId":"r1","protocolVersion":"1.0","messages":[{"id":"m1","role":"user","content":"hi"}],"tools":[{"name":"present_openui","description":"interactive UI"}],"context":[{"description":"console_language","value":"en"},{"description":"console_token_style","value":"zh"}],"forwardedProps":{"revision":99,"model":"m","client_key_fingerprint":"f"}}`)
	if response.StatusCode != 200 || !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("stale run %d %s", response.StatusCode, payload)
	}
	if strings.Contains(string(payload), "RUN_STARTED") || !strings.Contains(string(payload), `"type":"RUN_ERROR"`) || !strings.Contains(string(payload), `"code":"agent_revision_conflict"`) {
		t.Fatalf("stale run stream %s", payload)
	}
}

// TestAgentEventsTranslateToInterrupts: a turn that stops on the operator ends its run with an
// interrupt naming the operation, the call it belongs to and its kind; a failed turn ends in
// RUN_ERROR after its snapshot, never in a successful finish.
func TestAgentEventsTranslateToInterrupts(t *testing.T) {
	t.Parallel()
	var events []agui.Event
	translator := agui.NewTranslator("run", func(event agui.Event) error {
		events = append(events, event)
		return nil
	})
	pending := &agent.Conversation{ID: "c", Turns: []agent.Turn{{ID: "t", Status: "pending", Usage: &agent.Usage{TotalTokens: 7}}}}
	if err := translateAgentEvent(translator, "m", agent.Event{Type: "finished", Conversation: pending, Interrupts: []agent.Interrupt{{OperationID: "op", TraceID: "call", Reason: "secret", Capability: "provider_key_add", Permission: "write", ExpiresAtMS: 1}}}); err != nil {
		t.Fatal(err)
	}
	finish := events[len(events)-1]
	if finish.Type != agui.RUN_FINISHED || finish.Outcome.Type != "interrupt" || finish.Outcome.Interrupts[0].ID != "op" || finish.Outcome.Interrupts[0].Reason != "secret" || finish.Outcome.Interrupts[0].ToolCallID != "call" || finish.Outcome.Interrupts[0].ExpiresAt == "" || finish.Usage[0].TotalTokens != 7 || finish.Usage[0].Model != "m" {
		t.Fatalf("finish %+v", finish)
	}
	events = nil
	failed := &agent.Conversation{ID: "c", Turns: []agent.Turn{{ID: "t", Status: "error", Code: "budget_exceeded"}}}
	if err := translateAgentEvent(translator, "m", agent.Event{Type: "finished", Conversation: failed}); err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Type != agui.STATE_SNAPSHOT || events[1].Type != agui.RUN_ERROR || events[1].Code != "budget_exceeded" {
		t.Fatalf("failed turn %+v", events)
	}
}

// TestOpenUICapabilityCatalogue keeps the catalogue the OpenUI prompt lists (and the console's tool
// provider admits) equal to the registry a deployment builds. A change here is a change to what a
// rendered interface may call: regenerate with UPDATE_GOLDEN=1, then `pnpm openui:prompt`.
func TestOpenUICapabilityCatalogue(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	if err := fixture.handler.ensureAgent(); err != nil {
		t.Fatal(err)
	}
	listed := fixture.handler.agent.executor.Registry.List(agent.PRINCIPAL)
	testkit.Golden(t, "../agent/openui/capabilities.json", agent.OpenUITools(listed))
	names := make([]string, len(listed))
	for index, definition := range listed {
		names[index] = definition.Metadata.Name
	}
	testkit.Golden(t, "../agent/openui/registered_capabilities.json", names)
}

// TestAgentDataRowsWireFormat pins the contract the OpenUI renderer reads: a reference the
// conversation does not hold is a refusal the interface can display, a malformed request is a
// plain 400, and a management-key bearer is not a console session.
func TestAgentDataRowsWireFormat(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	url := fixture.baseURL + "/omc/api/v1/agent/data-rows"

	response, body := doJSON(t, fixture.client, "POST", url, `{"data_ref":"nope","unexpected":true}`)
	if response.StatusCode != 400 || !strings.Contains(string(body), "invalid_parameters") {
		t.Fatalf("unknown field: %d %s", response.StatusCode, body)
	}

	response, body = doJSON(t, fixture.client, "POST", url, `{"data_ref":"unknown"}`)
	if response.StatusCode != 200 || !strings.Contains(string(body), `"status":"error"`) || !strings.Contains(string(body), `"detail":"`) {
		t.Fatalf("unknown reference: %d %s", response.StatusCode, body)
	}

	request, err := http.NewRequest("POST", url, strings.NewReader(`{"data_ref":"unknown"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer management-secret-value")
	request.Header.Set("Origin", fixture.baseURL)
	// A fresh client: the signed-in one carries the console's cookie, which would answer instead.
	bearer, err := (&http.Client{}).Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer bearer.Body.Close()
	// The console's own cookie is what a rendered interface acts under; a bearer reaches the
	// capability endpoint, not this one.
	if bearer.StatusCode != 401 {
		t.Fatalf("management bearer reached the data-rows endpoint: %d", bearer.StatusCode)
	}
}

func TestAgentMCPOverviewEndpoint(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	resp, body := getJSON(t, fixture.client, fixture.baseURL+"/omc/api/v1/agent/mcp")
	if resp.StatusCode != 200 {
		t.Fatalf("mcp overview: %d %s", resp.StatusCode, body)
	}
	var dto AgentMCPOverviewDTO
	if err := json.Unmarshal(body, &dto); err != nil {
		t.Fatalf("decode overview: %v %s", err, body)
	}
	if !strings.HasSuffix(dto.HTTPEndpoint, "/omc/api/mcp") || dto.AuthScheme != "bearer" || len(dto.Profiles) != 3 {
		t.Fatalf("unexpected overview dto: %+v", dto)
	}
	if dto.Profiles[0].Name != "standard" || dto.Profiles[2].Name != "readonly" || !dto.Profiles[2].ReadOnly {
		t.Fatalf("unexpected profiles: %+v", dto.Profiles)
	}
}

func TestBuildUsageTimeBucketsExpiredDetailOmitsFailures(t *testing.T) {
	t.Parallel()
	day1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	day2 := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC).UnixMilli()
	day3 := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC).UnixMilli()
	trends := []TrendsUsageBucketDTO{
		{StartMS: day1, TrendsUsageGroupMeasuresDTO: TrendsUsageGroupMeasuresDTO{Requests: 100, TotalTokens: 1000}},
		{StartMS: day2, TrendsUsageGroupMeasuresDTO: TrendsUsageGroupMeasuresDTO{Requests: 50, TotalTokens: 500}},
		{StartMS: day3, TrendsUsageGroupMeasuresDTO: TrendsUsageGroupMeasuresDTO{Requests: 0, TotalTokens: 0}},
	}
	tele := &TrendsTelemetryResponseDTO{
		Coverage: TrendsTelemetryCoverageDTO{
			FactRequests:           150,
			RetainedRequests:       50,
			RetentionStartMS:       &day2,
			IsTruncatedByRetention: true,
		},
		Buckets: []TrendsTelemetryBucketDTO{
			{StartMS: day2, TrendsTelemetrySummaryDTO: TrendsTelemetrySummaryDTO{TotalRequests: 50, FailedRequests: 0}},
		},
	}

	buckets := buildUsageTimeBuckets(trends, tele, false, time.UTC)
	if len(buckets) != 3 {
		t.Fatalf("buckets = %d, want 3", len(buckets))
	}
	if buckets[0].Failures != nil || buckets[0].FailureRate != nil {
		t.Fatalf("expired historical bucket must omit unknown failures, got %+v", buckets[0])
	}
	raw0, _ := json.Marshal(buckets[0])
	if strings.Contains(string(raw0), `"failures"`) {
		t.Fatalf("expired historical bucket serialized failures field: %s", raw0)
	}
	if buckets[1].Failures == nil || *buckets[1].Failures != 0 {
		t.Fatalf("retained zero-failure bucket should report explicit 0 failures, got %+v", buckets[1])
	}
	if buckets[2].Failures == nil || *buckets[2].Failures != 0 {
		t.Fatalf("zero-request bucket should report explicit 0 failures, got %+v", buckets[2])
	}
}

func TestCoarsenUsageTimeBucketsPreservesIntervalAndTotals(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var buckets []operations.UsageTimeBucket
	var wantReqs, wantTokens int64
	for i := 0; i < 400; i++ {
		ts := base.Add(time.Duration(i) * 24 * time.Hour)
		f := int64(i % 3)
		r := float64(f) * 100 / 10
		b := operations.UsageTimeBucket{
			StartMS: ts.UnixMilli(), Label: ts.Format("2006-01-02"),
			Requests: 10, Tokens: 100, CostUSD: 0.5, Failures: &f, FailureRate: &r,
		}
		if i == 0 {
			// Unknown failure count in one bucket must not fabricate a merged count.
			b.Failures, b.FailureRate = nil, nil
		}
		buckets = append(buckets, b)
		wantReqs += 10
		wantTokens += 100
	}

	// Small series stays untouched.
	small, smallSpan := coarsenUsageTimeBuckets(buckets[:10], 20000)
	if smallSpan != 1 || len(small) != 10 {
		t.Fatalf("small series altered: span=%d len=%d", smallSpan, len(small))
	}

	// Oversized series coarsens while preserving start, end, and exact totals.
	coarsened, span := coarsenUsageTimeBuckets(buckets, 8000)
	if span <= 1 || len(coarsened) >= len(buckets) {
		t.Fatalf("expected coarsening, got span=%d len=%d", span, len(coarsened))
	}
	if coarsened[0].StartMS != buckets[0].StartMS {
		t.Fatalf("lost start of interval: got %d want %d", coarsened[0].StartMS, buckets[0].StartMS)
	}
	if !strings.HasSuffix(coarsened[len(coarsened)-1].Label, buckets[len(buckets)-1].Label) {
		t.Fatalf("lost end of interval: last label %q want suffix %q", coarsened[len(coarsened)-1].Label, buckets[len(buckets)-1].Label)
	}
	if coarsened[0].Failures != nil {
		t.Fatalf("merged bucket with unknown failure half must remain unknown, got %+v", coarsened[0])
	}
	var gotReqs, gotTokens int64
	for _, b := range coarsened {
		gotReqs += b.Requests
		gotTokens += b.Tokens
	}
	if gotReqs != wantReqs || gotTokens != wantTokens {
		t.Fatalf("totals drifted: reqs=%d/%d tokens=%d/%d", gotReqs, wantReqs, gotTokens, wantTokens)
	}
}
