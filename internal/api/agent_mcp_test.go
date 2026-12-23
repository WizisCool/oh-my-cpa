package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oh-my-cpa/oh-my-cpa/internal/config"
	"github.com/oh-my-cpa/oh-my-cpa/internal/mcpbridge"
)

type bearerTransport struct{ key string }

func (transport bearerTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	request.Header.Set("Authorization", "Bearer "+transport.key)
	// A caller cannot choose where its approval link points.
	request.Header.Set(MCP_CONSOLE_URL_HEADER, "https://attacker.example")
	return http.DefaultTransport.RoundTrip(request)
}

func TestRemoteMCPServesTheRegistryToAManagementKeyHolder(t *testing.T) {
	fixture := newProviderTestFixture(t)
	endpoint := fixture.baseURL + "/omc/api/mcp"
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	initialize := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
	post := func(client *http.Client, authorization string) (int, string) {
		request, _ := http.NewRequestWithContext(ctx, "POST", endpoint, strings.NewReader(initialize))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		if authorization != "" {
			request.Header.Set("Authorization", authorization)
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(body)
	}
	// fixture.client carries a signed-in console session: a cookie is not an MCP credential.
	if status, body := post(fixture.client, ""); status != 401 {
		t.Fatalf("session cookie accepted: %d %s", status, body)
	}
	if status, _ := post(&http.Client{}, "Bearer incorrect"); status != 401 {
		t.Fatalf("wrong key accepted: %d", status)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: &http.Client{Transport: bearerTransport{key: "management-secret-value"}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if info := session.InitializeResult(); info.ServerInfo.Version != fixture.handler.cfg.Version || info.Instructions == "" {
		t.Fatalf("server identity: %+v", info)
	}
	names := map[string]*mcp.Tool{}
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		names[tool.Name] = tool
	}
	if names["inventory_read"] == nil || !names["inventory_read"].Annotations.ReadOnlyHint || names[mcpbridge.OPERATION_STATUS_TOOL] == nil {
		t.Fatalf("catalog: %d tools", len(names))
	}
	if destructive := names["resource_delete"]; destructive == nil || destructive.Annotations.DestructiveHint == nil || !*destructive.Annotations.DestructiveHint {
		t.Fatal("destructive capability is not annotated")
	}
	for _, agentOnly := range []string{"ask_question", "database_query", "database_schema"} {
		if names[agentOnly] != nil {
			t.Fatalf("%s offered over MCP", agentOnly)
		}
	}

	read, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "inventory_read", Arguments: map[string]any{"resource": "client_keys"}})
	if err != nil || read.IsError || !strings.Contains(read.Content[0].(*mcp.TextContent).Text, `"status":"success"`) {
		t.Fatalf("read: %+v %v", read, err)
	}
	prepared, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "secret_provision", Arguments: map[string]any{"target": "client_key"}})
	if err != nil || prepared.IsError || len(prepared.Content) != 2 {
		t.Fatalf("prepare: %+v %v", prepared, err)
	}
	link := prepared.Content[1].(*mcp.TextContent).Text
	if !strings.HasPrefix(link, "Operator approval: "+fixture.baseURL+"/omc/authorize/") {
		t.Fatalf("approval link: %s", link)
	}
	if structured, _ := json.Marshal(prepared.StructuredContent); !strings.Contains(string(structured), `"approval_url":"`+strings.TrimPrefix(link, "Operator approval: ")+`"`) {
		t.Fatalf("structured result lacks the approval link: %s", structured)
	}
	operationID := link[strings.LastIndex(link, "/")+1:]
	status, err := session.CallTool(ctx, &mcp.CallToolParams{Name: mcpbridge.OPERATION_STATUS_TOOL, Arguments: map[string]any{"operation_id": operationID}})
	if err != nil || status.IsError || !strings.Contains(status.Content[0].(*mcp.TextContent).Text, `"status":"pending"`) {
		t.Fatalf("status: %+v %v", status, err)
	}
	refused, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "requests_inspect", Arguments: map[string]any{"unknown": true}})
	if err != nil || !refused.IsError || refused.Content[0].(*mcp.TextContent).Text != "invalid_tool_arguments" {
		t.Fatalf("refusal: %+v %v", refused, err)
	}
}

// An agent on the server often reaches OMC by an address the operator's browser cannot open
// (loopback, a container name), so a configured public address is the one the link names.
func TestApprovalLinkPrefersThePublicAddress(t *testing.T) {
	request, _ := http.NewRequest("POST", "http://127.0.0.1:8080/omc/api/mcp", nil)
	h := &Handler{cfg: config.Config{BasePath: "/omc/"}}
	if got := h.consoleURL(request); got != "http://127.0.0.1:8080/omc" {
		t.Fatalf("request address: %s", got)
	}
	h.cfg.PublicURL = "https://omc.example.com/ignored"
	if got := h.consoleURL(request); got != "https://omc.example.com/omc" {
		t.Fatalf("public address: %s", got)
	}
	h.cfg.PublicURL = "omc.example.com"
	if got := h.consoleURL(request); got != "http://127.0.0.1:8080/omc" {
		t.Fatalf("an address without a scheme was used: %s", got)
	}
}

func TestRemoteMCPProfilesSizeBudgetCharsetAndInstantWait(t *testing.T) {
	fixture := newProviderTestFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	endpoint := fixture.baseURL + "/omc/api/mcp"

	// 1. Content-Type: application/json; charset=utf-8 must be accepted (fixing go-sdk 415).
	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(initBody))
	req.Header.Set("Authorization", "Bearer management-secret-value")
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("charset=utf-8 Content-Type rejected with %d", resp.StatusCode)
	}

	// Unknown profile returns 400.
	badReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"?profile=bogus", strings.NewReader(initBody))
	badReq.Header.Set("Authorization", "Bearer management-secret-value")
	badReq.Header.Set("Content-Type", "application/json")
	badReq.Header.Set("Accept", "application/json, text/event-stream")
	badResp, err := (&http.Client{}).Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != 400 {
		t.Fatalf("unknown profile status = %d, want 400", badResp.StatusCode)
	}

	// 2. Measure exact tools/list payload size across all 3 profiles.
	connectProfile := func(profile string) *mcp.ClientSession {
		t.Helper()
		u := endpoint
		if profile != "" {
			u += "?profile=" + profile
		}
		client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
		sess, err := client.Connect(ctx, &mcp.StreamableClientTransport{
			Endpoint:             u,
			HTTPClient:           &http.Client{Transport: bearerTransport{key: "management-secret-value"}},
			DisableStandaloneSSE: true,
		}, nil)
		if err != nil {
			t.Fatalf("connect profile %q: %v", profile, err)
		}
		t.Cleanup(func() { sess.Close() })
		return sess
	}

	stdSess := connectProfile("standard")
	stdTools, err := stdSess.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	stdBytes, _ := json.Marshal(stdTools)
	t.Logf("MCP standard tools/list: %d tools, %d bytes (~%d tokens)", len(stdTools.Tools), len(stdBytes), len(stdBytes)/4)
	if len(stdTools.Tools) != 17 || len(stdBytes) > 28<<10 {
		t.Fatalf("standard profile unexpected: %d tools, %d bytes", len(stdTools.Tools), len(stdBytes))
	}

	coreSess := connectProfile("core")
	coreTools, err := coreSess.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	coreBytes, _ := json.Marshal(coreTools)
	t.Logf("MCP core tools/list: %d tools, %d bytes (~%d tokens)", len(coreTools.Tools), len(coreBytes), len(coreBytes)/4)
	if len(coreTools.Tools) != 11 || len(coreBytes) > 18<<10 {
		t.Fatalf("core profile unexpected: %d tools, %d bytes", len(coreTools.Tools), len(coreBytes))
	}

	roSess := connectProfile("readonly")
	roTools, err := roSess.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	roBytes, _ := json.Marshal(roTools)
	t.Logf("MCP readonly tools/list: %d tools, %d bytes (~%d tokens)", len(roTools.Tools), len(roBytes), len(roBytes)/4)
	if len(roTools.Tools) != 7 || len(roBytes) > 12<<10 {
		t.Fatalf("readonly profile unexpected: %d tools, %d bytes", len(roTools.Tools), len(roBytes))
	}

	// 3. Resources, templates, and prompts work over Streamable HTTP.
	resList, err := stdSess.ListResources(ctx, nil)
	if err != nil || len(resList.Resources) != 5 {
		t.Fatalf("resources: %+v %v", resList, err)
	}
	ov, err := stdSess.ReadResource(ctx, &mcp.ReadResourceParams{URI: "omc://overview"})
	if err != nil || len(ov.Contents) != 1 || !strings.Contains(ov.Contents[0].Text, `"status":"success"`) {
		t.Fatalf("read omc://overview: %+v %v", ov, err)
	}
	tplList, err := stdSess.ListResourceTemplates(ctx, nil)
	if err != nil || len(tplList.ResourceTemplates) != 3 {
		t.Fatalf("resource templates: %+v %v", tplList, err)
	}
	prompts, err := stdSess.ListPrompts(ctx, nil)
	if err != nil || len(prompts.Prompts) != 5 {
		t.Fatalf("prompts: %+v %v", prompts, err)
	}

	// 4. Event-driven omc_operation_status wakes immediately (<1s) on operator decision.
	prepared, err := stdSess.CallTool(ctx, &mcp.CallToolParams{Name: "secret_provision", Arguments: map[string]any{"target": "client_key"}})
	if err != nil || prepared.IsError || len(prepared.Content) < 2 {
		t.Fatalf("prepare: %+v %v", prepared, err)
	}
	link := prepared.Content[1].(*mcp.TextContent).Text
	opID := link[strings.LastIndex(link, "/")+1:]
	go func() {
		time.Sleep(50 * time.Millisecond)
		decReq, _ := http.NewRequest("POST", fixture.baseURL+"/omc/api/v1/agent/operations/"+opID+"/decision", strings.NewReader(`{"approve":true,"secret":"mcp-instant-wakeup-key"}`))
		decReq.Header.Set("Origin", fixture.baseURL)
		decResp, err := fixture.client.Do(decReq)
		if err == nil {
			decResp.Body.Close()
		}
	}()
	start := time.Now()
	waited, err := stdSess.CallTool(ctx, &mcp.CallToolParams{Name: mcpbridge.OPERATION_STATUS_TOOL, Arguments: map[string]any{"operation_id": opID, "wait_seconds": 5}})
	elapsed := time.Since(start)
	if err != nil || waited.IsError || !strings.Contains(waited.Content[0].(*mcp.TextContent).Text, `"status":"success"`) {
		t.Fatalf("waited status: %+v %v", waited, err)
	}
	if elapsed > time.Second {
		t.Fatalf("operation status did not wake immediately: %v", elapsed)
	}
	t.Logf("Event-driven MCP approval wakeup latency: %v", elapsed)
}
