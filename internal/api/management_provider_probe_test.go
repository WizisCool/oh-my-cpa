package api

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type probeCapture struct {
	method string
	path   string
	header http.Header
	body   map[string]any
}

func startProbeUpstream(t *testing.T, status int, response string) (*httptest.Server, *probeCapture) {
	t.Helper()
	captured := &probeCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		captured.method = request.Method
		captured.path = request.URL.Path
		captured.header = request.Header.Clone()
		raw, _ := io.ReadAll(request.Body)
		_ = json.Unmarshal(raw, &captured.body)
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(status)
		_, _ = writer.Write([]byte(response))
	}))
	t.Cleanup(server.Close)
	return server, captured
}

func postProbe(t *testing.T, fixture providerTestFixture, body string) (int, map[string]any) {
	t.Helper()
	resp, payload := doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/probe", body)
	var decoded map[string]any
	if err := json.Unmarshal([]byte(payload), &decoded); err != nil {
		t.Fatalf("decode probe response: %v (%s)", err, payload)
	}
	return resp.StatusCode, decoded
}

const (
	validOpenAIChatResponse     = `{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"Hi"},"finish_reason":"stop"}]}`
	validCodexResponsesResponse = `{"id":"resp-1","object":"response","status":"completed","error":null,"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Hi"}]}]}`
	validClaudeMessageResponse  = `{"id":"msg-1","type":"message","role":"assistant","content":[{"type":"text","text":"Hi"}],"stop_reason":"end_turn"}`
	validGeminiResponse         = `{"candidates":[{"content":{"role":"model","parts":[{"text":"Hi"}]},"finishReason":"STOP"}]}`
	validInteractionsResponse   = `{"id":"inter-1","status":"completed","outputs":[{"type":"text","text":"Hi"}]}`
)

func TestProbeProviderSendsEachFamilyDialect(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	for _, testCase := range []struct {
		family      string
		path        string
		response    string
		checkBody   func(t *testing.T, body map[string]any)
		checkHeader func(t *testing.T, header http.Header)
	}{
		{
			family:   "openai-compatibility",
			path:     "/chat/completions",
			response: validOpenAIChatResponse,
			checkBody: func(t *testing.T, body map[string]any) {
				t.Helper()
				if body["model"] != "probe-model" || body["stream"] != false || body["max_tokens"] != float64(5) {
					t.Fatalf("openai probe body = %v", body)
				}
				messages, _ := body["messages"].([]any)
				if len(messages) != 1 || messages[0].(map[string]any)["content"] != "Hi" {
					t.Fatalf("openai probe messages = %v", messages)
				}
			},
			checkHeader: func(t *testing.T, header http.Header) {
				t.Helper()
				if header.Get("Authorization") != "Bearer sk-probe-1" {
					t.Fatalf("authorization = %q", header.Get("Authorization"))
				}
			},
		},
		{
			family:   "codex",
			path:     "/responses",
			response: validCodexResponsesResponse,
			checkBody: func(t *testing.T, body map[string]any) {
				t.Helper()
				if body["model"] != "probe-model" || body["input"] != "Hi" || body["stream"] != false {
					t.Fatalf("codex probe body = %v", body)
				}
			},
			checkHeader: func(t *testing.T, header http.Header) {
				t.Helper()
				if header.Get("Authorization") != "Bearer sk-probe-1" {
					t.Fatalf("authorization = %q", header.Get("Authorization"))
				}
			},
		},
		{
			family:   "claude",
			path:     "/v1/messages",
			response: validClaudeMessageResponse,
			checkBody: func(t *testing.T, body map[string]any) {
				t.Helper()
				if body["model"] != "probe-model" || body["max_tokens"] != float64(8) {
					t.Fatalf("claude probe body = %v", body)
				}
			},
			checkHeader: func(t *testing.T, header http.Header) {
				t.Helper()
				if header.Get("x-api-key") != "sk-probe-1" || header.Get("anthropic-version") != "2023-06-01" {
					t.Fatalf("claude headers = %v", header)
				}
			},
		},
		{
			family:   "gemini",
			path:     "/v1beta/models/probe-model:generateContent",
			response: validGeminiResponse,
			checkBody: func(t *testing.T, body map[string]any) {
				t.Helper()
				contents, _ := body["contents"].([]any)
				if len(contents) != 1 {
					t.Fatalf("gemini probe body = %v", body)
				}
			},
			checkHeader: func(t *testing.T, header http.Header) {
				t.Helper()
				if header.Get("x-goog-api-key") != "sk-probe-1" {
					t.Fatalf("x-goog-api-key = %q", header.Get("x-goog-api-key"))
				}
			},
		},
		{
			family:   "vertex",
			path:     "/v1/publishers/google/models/probe-model:generateContent",
			response: validGeminiResponse,
			checkBody: func(t *testing.T, body map[string]any) {
				t.Helper()
				contents, _ := body["contents"].([]any)
				if len(contents) != 1 {
					t.Fatalf("vertex probe body = %v", body)
				}
			},
			checkHeader: func(t *testing.T, header http.Header) {
				t.Helper()
				if header.Get("x-goog-api-key") != "sk-probe-1" {
					t.Fatalf("x-goog-api-key = %q", header.Get("x-goog-api-key"))
				}
			},
		},
		{
			family:   "interactions",
			path:     "/v1beta/interactions",
			response: validInteractionsResponse,
			checkBody: func(t *testing.T, body map[string]any) {
				t.Helper()
				if body["model"] != "probe-model" || body["input"] != "Hi" {
					t.Fatalf("interactions probe body = %v", body)
				}
			},
			checkHeader: func(t *testing.T, header http.Header) {
				t.Helper()
				if header.Get("x-goog-api-key") != "sk-probe-1" || header.Get("Api-Revision") != "2026-05-20" {
					t.Fatalf("interactions headers = %v", header)
				}
			},
		},
	} {
		t.Run(testCase.family, func(t *testing.T) {
			upstream, captured := startProbeUpstream(t, http.StatusOK, testCase.response)
			status, decoded := postProbe(t, fixture, `{"family":"`+testCase.family+`","base_url":"`+upstream.URL+`","api_key":"sk-probe-1","model":"probe-model"}`)
			if status != http.StatusOK || decoded["ok"] != true || decoded["status_code"] != float64(200) || decoded["model"] != "probe-model" {
				t.Fatalf("probe = %d %v, want a successful probe", status, decoded)
			}
			if latency, ok := decoded["latency_ms"].(float64); !ok || latency <= 0 {
				t.Fatalf("latency_ms = %v, want positive duration", decoded["latency_ms"])
			}
			if captured.method != http.MethodPost || captured.path != testCase.path {
				t.Fatalf("upstream saw %s %s, want POST %s", captured.method, captured.path, testCase.path)
			}
			testCase.checkBody(t, captured.body)
			testCase.checkHeader(t, captured.header)
		})
	}
}

func TestProbeProviderRefusesBadRequests(t *testing.T) {
	useProviderDNS(t, map[string][]net.IP{"example.test.": {net.ParseIP("93.184.216.34")}})
	fixture := newProviderTestFixture(t)
	upstream, _ := startProbeUpstream(t, http.StatusOK, `{}`)
	for _, testCase := range []struct {
		name string
		body string
	}{
		{name: "unknown family", body: `{"family":"carrier-pigeon","base_url":"` + upstream.URL + `","api_key":"sk-probe-1","model":"m"}`},
		{name: "missing model", body: `{"family":"codex","base_url":"` + upstream.URL + `","api_key":"sk-probe-1"}`},
		{name: "missing key", body: `{"family":"codex","base_url":"` + upstream.URL + `","model":"m"}`},
		{name: "missing base url", body: `{"family":"codex","api_key":"sk-probe-1","model":"m"}`},
		{name: "public HTTP", body: `{"family":"codex","base_url":"http://example.test","api_key":"sk-probe-1","model":"m"}`},
		{name: "unresolved HTTP hostname", body: `{"family":"codex","base_url":"http://missing-relay","api_key":"sk-probe-1","model":"m"}`},
		{name: "bad scheme", body: `{"family":"codex","base_url":"ftp://example.test","api_key":"sk-probe-1","model":"m"}`},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if status, _ := postProbe(t, fixture, testCase.body); status != http.StatusBadRequest {
				t.Fatalf("probe = %d, want 400", status)
			}
		})
	}
}

func TestProbeProviderRedactsTheKeyFromFailures(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	// A relay that echoes the request back must not hand the stored key to a
	// caller who triggered the probe: the failure names the status, never the secret.
	upstream, _ := startProbeUpstream(t, http.StatusUnauthorized, `{"error":"bad key sk-probe-secret-9"}`)
	status, decoded := postProbe(t, fixture, `{"family":"codex","base_url":"`+upstream.URL+`","api_key":"sk-probe-secret-9","model":"m"}`)
	if status != http.StatusOK || decoded["ok"] != false || decoded["status_code"] != float64(401) {
		t.Fatalf("probe = %d %v, want an unsuccessful probe", status, decoded)
	}
	if payload, _ := json.Marshal(decoded); strings.Contains(string(payload), "sk-probe-secret-9") {
		t.Fatalf("probe failure leaked the key: %v", decoded)
	}
}

func TestProbeProviderReportsLongRedactedErrors(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	message := strings.Repeat("details ", 80) + " end-of-message sk-probe-secret-9"
	body, err := json.Marshal(map[string]any{"error": map[string]string{"message": message}})
	if err != nil {
		t.Fatal(err)
	}
	upstream, _ := startProbeUpstream(t, http.StatusBadRequest, string(body))
	_, decoded := postProbe(t, fixture, `{"family":"codex","base_url":"`+upstream.URL+`","api_key":"sk-probe-secret-9","model":"m"}`)
	reason, _ := decoded["error"].(string)
	if !strings.Contains(reason, "end-of-message") || strings.Contains(reason, "sk-probe-secret-9") {
		t.Fatalf("probe error was truncated or leaked a secret: %q", reason)
	}
}

func TestProbeProviderRedactsEscapedJSONSecrets(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	body := `{"error":{"message":"` + strings.Repeat("details ", 50) + `sk\u002dprobe\u002dsecret\u002d9"}}`
	upstream, _ := startProbeUpstream(t, http.StatusBadRequest, body)
	_, decoded := postProbe(t, fixture, `{"family":"codex","base_url":"`+upstream.URL+`","api_key":"sk-probe-secret-9","model":"m"}`)
	reason, _ := decoded["error"].(string)
	if strings.Contains(reason, `\u002d`) || strings.Contains(reason, "sk-probe-secret-9") || !strings.Contains(reason, "[redacted]") {
		t.Fatalf("escaped secret was not redacted: %q", reason)
	}
}

func TestProbeProviderReturnsPromptlyOnceSSECompletes(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"Hi\"}\n\n")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp-1\",\"status\":\"completed\",\"output\":[{\"type\":\"message\"}]}}\n\n")
		w.(http.Flusher).Flush()
		<-release
	}))
	defer upstream.Close()
	done := make(chan bool, 1)
	go func() {
		resp, err := fixture.client.Post(fixture.baseURL+providersEndpoint+"/probe", "application/json", strings.NewReader(`{"family":"codex","base_url":"`+upstream.URL+`","api_key":"fixture-key","model":"m"}`))
		if err != nil {
			done <- false
			return
		}
		defer resp.Body.Close()
		var result map[string]any
		err = json.NewDecoder(resp.Body).Decode(&result)
		done <- err == nil && resp.StatusCode == http.StatusOK && result["ok"] == true
	}()
	select {
	case ok := <-done:
		close(release)
		if !ok {
			t.Fatal("probe did not return success after terminal SSE event")
		}
	case <-time.After(2 * time.Second):
		close(release)
		<-done
		t.Fatal("SSE probe waited for EOF after receiving terminal completion event")
	}
}

func TestProbeProviderRejectsHTTP200FalsePositives(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	for _, testCase := range []struct {
		name        string
		family      string
		contentType string
		body        string
		wantContain string
	}{
		{
			name:        "openai 200 wrapped quota error",
			family:      "openai-compatibility",
			contentType: "application/json",
			body:        `{"error":{"message":"Insufficient balance / 余额不足","type":"insufficient_quota","code":"insufficient_quota"}}`,
			wantContain: "余额不足",
		},
		{
			name:        "openai 200 relay code and msg error",
			family:      "openai-compatibility",
			contentType: "application/json",
			body:        `{"code":402,"msg":"账户余额不足，请充值"}`,
			wantContain: "账户余额不足",
		},
		{
			name:        "openai 200 success false envelope",
			family:      "openai-compatibility",
			contentType: "application/json",
			body:        `{"success":false,"message":"key quota exhausted"}`,
			wantContain: "key quota exhausted",
		},
		{
			name:        "openai 200 empty choices",
			family:      "openai-compatibility",
			contentType: "application/json",
			body:        `{"id":"chatcmpl-empty","choices":[]}`,
			wantContain: "missing chat completion choices",
		},
		{
			name:        "openai 200 per-choice error",
			family:      "openai-compatibility",
			contentType: "application/json",
			body:        `{"choices":[{"index":0,"error":{"message":"Upstream billing disabled","code":402}}]}`,
			wantContain: "Upstream billing disabled",
		},
		{
			name:        "openai 200 generic ok json",
			family:      "openai-compatibility",
			contentType: "application/json",
			body:        `{"ok":true}`,
			wantContain: "missing chat completion choices",
		},
		{
			name:        "openai 200 html portal page",
			family:      "openai-compatibility",
			contentType: "text/html; charset=utf-8",
			body:        `<!DOCTYPE html><html><body>Login</body></html>`,
			wantContain: "HTML page",
		},
		{
			name:        "openai 200 html body with wrong content type",
			family:      "openai-compatibility",
			contentType: "application/json",
			body:        `<!DOCTYPE html><html><body>Gateway</body></html>`,
			wantContain: "HTML page",
		},
		{
			name:        "openai 200 empty body",
			family:      "openai-compatibility",
			contentType: "application/json",
			body:        ``,
			wantContain: "empty response body",
		},
		{
			name:        "openai 200 plain text body",
			family:      "openai-compatibility",
			contentType: "text/plain",
			body:        `OK`,
			wantContain: "non-JSON response",
		},
		{
			name:        "claude 200 anthropic error envelope",
			family:      "claude",
			contentType: "application/json",
			body:        `{"type":"error","error":{"type":"billing_error","message":"Your credit balance is too low"}}`,
			wantContain: "Your credit balance is too low",
		},
		{
			name:        "codex 200 failed response status",
			family:      "codex",
			contentType: "application/json",
			body:        `{"id":"resp-fail","object":"response","status":"failed","error":{"code":"insufficient_quota","message":"Quota exceeded"}}`,
			wantContain: "Quota exceeded",
		},
		{
			name:        "gemini 200 blocked without candidates",
			family:      "gemini",
			contentType: "application/json",
			body:        `{"promptFeedback":{"blockReason":"SAFETY"}}`,
			wantContain: "SAFETY",
		},
		{
			name:        "interactions 200 failed status",
			family:      "interactions",
			contentType: "application/json",
			body:        `{"id":"inter-fail","status":"failed","error":{"message":"billing account disabled"}}`,
			wantContain: "billing account disabled",
		},
		{
			name:        "openai 200 SSE keepalive followed by billing error",
			family:      "openai-compatibility",
			contentType: "text/event-stream",
			body:        ": OPENROUTER PROCESSING\n\ndata: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"\"}}]}\n\ndata: {\"error\":{\"message\":\"Insufficient credits\",\"code\":402}}\n\n",
			wantContain: "Insufficient credits",
		},
		{
			name:        "openai 200 SSE empty role delta then DONE",
			family:      "openai-compatibility",
			contentType: "text/event-stream",
			body:        "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"\"}}]}\n\ndata: [DONE]\n\n",
			wantContain: "without producing model output",
		},
		{
			name:        "codex 200 SSE response.created followed by response.failed",
			family:      "codex",
			contentType: "text/event-stream",
			body:        "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp-1\",\"status\":\"in_progress\"}}\n\nevent: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp-1\",\"status\":\"failed\",\"error\":{\"message\":\"insufficient balance\"}}}\n\n",
			wantContain: "insufficient balance",
		},
		{
			name:        "claude 200 SSE message_start followed by error event",
			family:      "claude",
			contentType: "text/event-stream",
			body:        "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg-1\",\"type\":\"message\"}}\n\nevent: error\ndata: {\"type\":\"error\",\"error\":{\"message\":\"credit balance exhausted\"}}\n\n",
			wantContain: "credit balance exhausted",
		},
		{
			name:        "SSE error without event-stream content type",
			family:      "openai-compatibility",
			contentType: "text/plain",
			body:        "data: {\"error\":{\"message\":\"key has no balance\"}}\n\n",
			wantContain: "key has no balance",
		},
		{
			name:        "openai 200 SSE role delta and finish_reason without content",
			family:      "openai-compatibility",
			contentType: "text/event-stream",
			body:        "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n",
			wantContain: "without producing model output",
		},
		{
			name:        "openai 200 non-streaming empty message with finish_reason length",
			family:      "openai-compatibility",
			contentType: "application/json",
			body:        `{"choices":[{"message":{},"finish_reason":"length"}]}`,
			wantContain: "missing a valid chat completion choice",
		},
		{
			name:        "openai 200 non-streaming finish_reason only choice",
			family:      "openai-compatibility",
			contentType: "application/json",
			body:        `{"choices":[{"finish_reason":"stop"}]}`,
			wantContain: "missing a valid chat completion choice",
		},
		{
			name:        "gemini 200 safety-blocked candidate without output",
			family:      "gemini",
			contentType: "application/json",
			body:        `{"candidates":[{"finishReason":"SAFETY"}]}`,
			wantContain: "SAFETY",
		},
		{
			name:        "gemini 200 SSE safety-blocked candidate without output",
			family:      "gemini",
			contentType: "text/event-stream",
			body:        "data: {\"candidates\":[{\"finishReason\":\"SAFETY\"}]}\n\n",
			wantContain: "SAFETY",
		},
		{
			name:        "gemini 200 array safety-blocked candidate without output",
			family:      "gemini",
			contentType: "application/json",
			body:        `[{"candidates":[{"finishReason":"SAFETY"}]}]`,
			wantContain: "SAFETY",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if testCase.contentType != "" {
					w.Header().Set("Content-Type", testCase.contentType)
				}
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, testCase.body)
			}))
			defer upstream.Close()

			status, decoded := postProbe(t, fixture, `{"family":"`+testCase.family+`","base_url":"`+upstream.URL+`","api_key":"sk-probe-1","model":"probe-model"}`)
			if status != http.StatusOK || decoded["ok"] != false || decoded["status_code"] != float64(200) {
				t.Fatalf("probe = %d %v, want ok=false with status_code=200", status, decoded)
			}
			errText, _ := decoded["error"].(string)
			if !strings.Contains(errText, testCase.wantContain) {
				t.Fatalf("error = %q, want substring %q", errText, testCase.wantContain)
			}
		})
	}
}

func TestProbeProviderAcceptsValidReasoningAndSSEResponses(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	for _, testCase := range []struct {
		name        string
		family      string
		contentType string
		body        string
	}{
		{
			name:        "openai reasoning model empty content with length finish",
			family:      "openai-compatibility",
			contentType: "application/json",
			body:        `{"id":"chatcmpl-r1","choices":[{"index":0,"message":{"role":"assistant","content":"","reasoning_content":"ok"},"finish_reason":"length"}]}`,
		},
		{
			name:        "openai SSE with delta and DONE",
			family:      "openai-compatibility",
			contentType: "text/event-stream",
			body:        ": OPENROUTER PROCESSING\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"Hi\"}}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n",
		},
		{
			name:        "openai SSE without blank lines",
			family:      "openai-compatibility",
			contentType: "text/event-stream",
			body:        "data: {\"choices\":[{\"delta\":{\"content\":\"Hi\"}}]}\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\ndata: [DONE]\n",
		},
		{
			name:        "openai text/plain SSE with leading blank lines",
			family:      "openai-compatibility",
			contentType: "text/plain",
			body:        "\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"Hi\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n",
		},
		{
			name:        "openai SSE with CR-only line endings",
			family:      "openai-compatibility",
			contentType: "text/event-stream",
			body:        "data: {\"choices\":[{\"delta\":{\"content\":\"Hi\"}}]}\r\rdata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\r\rdata: [DONE]\r\r",
		},
		{
			name:        "openai SSE with CRLF split across buffer boundary",
			family:      "openai-compatibility",
			contentType: "text/event-stream",
			body:        ":" + strings.Repeat("a", 4094) + "\r\n\r\ndata: {\"choices\":[{\"delta\":{\"content\":\"Hi\"},\"finish_reason\":\"stop\"}]}\r\n\r\ndata: [DONE]\r\n\r\n",
		},
		{
			name:        "openai SSE with leading UTF-8 BOM and single output event",
			family:      "openai-compatibility",
			contentType: "text/event-stream",
			body:        "\xEF\xBB\xBFdata: {\"choices\":[{\"delta\":{\"content\":\"Hi\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n",
		},
		{
			name:        "openai text/plain SSE with leading UTF-8 BOM and single output event",
			family:      "openai-compatibility",
			contentType: "text/plain",
			body:        "\xEF\xBB\xBFdata: {\"choices\":[{\"delta\":{\"content\":\"Hi\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n",
		},
		{
			name:        "openai multiline JSON SSE event",
			family:      "openai-compatibility",
			contentType: "text/event-stream",
			body:        "data: {\ndata: \"choices\":[{\"delta\":{\"content\":\"Hi\"},\"finish_reason\":\"stop\"}]\ndata: }\n\ndata: [DONE]\n\n",
		},
		{
			name:        "claude SSE message stream",
			family:      "claude",
			contentType: "text/event-stream",
			body:        "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg-1\",\"type\":\"message\"}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"Hi\"}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
		},
		{
			name:        "codex incomplete response without error",
			family:      "codex",
			contentType: "application/json",
			body:        `{"id":"resp-inc","object":"response","status":"incomplete","error":null,"incomplete_details":{"reason":"max_output_tokens"},"output":[]}`,
		},
		{
			name:        "gemini array wrapper response",
			family:      "gemini",
			contentType: "application/json",
			body:        `[{"candidates":[{"content":{"parts":[{"text":"Hi"}]}}]}]`,
		},
		{
			name:        "gemini non-text functionCall candidate output",
			family:      "gemini",
			contentType: "application/json",
			body:        `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"ping","args":{}}}]},"finishReason":"STOP"}]}`,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", testCase.contentType)
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, testCase.body)
			}))
			defer upstream.Close()
			status, decoded := postProbe(t, fixture, `{"family":"`+testCase.family+`","base_url":"`+upstream.URL+`","api_key":"sk-probe-1","model":"probe-model"}`)
			if status != http.StatusOK || decoded["ok"] != true {
				t.Fatalf("probe = %d %v, want ok=true", status, decoded)
			}
		})
	}
}

func TestProbeProviderRedactsSecretsInHTTP200Errors(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)

	t.Run("openai json error with escaped key", func(t *testing.T) {
		upstream, _ := startProbeUpstream(t, http.StatusOK, `{"error":{"message":"Quota exceeded for sk\u002dprobe\u002dsecret\u002d9"}}`)
		status, decoded := postProbe(t, fixture, `{"family":"openai-compatibility","base_url":"`+upstream.URL+`","api_key":"sk-probe-secret-9","model":"m"}`)
		if status != http.StatusOK || decoded["ok"] != false || decoded["status_code"] != float64(200) {
			t.Fatalf("probe = %d %v, want ok=false", status, decoded)
		}
		reason, _ := decoded["error"].(string)
		if strings.Contains(reason, "sk-probe-secret-9") || strings.Contains(reason, `\u002d`) || !strings.Contains(reason, "[redacted]") {
			t.Fatalf("HTTP 200 error leaked or missed secret redaction: %q", reason)
		}
	})

	t.Run("gemini blockReason echoing stored key", func(t *testing.T) {
		upstream, _ := startProbeUpstream(t, http.StatusOK, `{"promptFeedback":{"blockReason":"BLOCKED sk-gemini-secret-7"}}`)
		status, decoded := postProbe(t, fixture, `{"family":"gemini","base_url":"`+upstream.URL+`","api_key":"sk-gemini-secret-7","model":"gemini-2.5-flash"}`)
		if status != http.StatusOK || decoded["ok"] != false || decoded["status_code"] != float64(200) {
			t.Fatalf("probe = %d %v, want ok=false", status, decoded)
		}
		reason, _ := decoded["error"].(string)
		if strings.Contains(reason, "sk-gemini-secret-7") || !strings.Contains(reason, "[redacted]") {
			t.Fatalf("Gemini blockReason leaked secret: %q", reason)
		}
	})

	t.Run("sse error fallbacks withhold encoded secrets", func(t *testing.T) {
		secret := "sk-sse-encoded-secret-8"
		encodedB64 := base64.StdEncoding.EncodeToString([]byte(secret))
		encodedURL := url.QueryEscape(secret)
		for _, tc := range []struct {
			name string
			body string
		}{
			{
				name: "non-json sse error event with base64 and url-encoded secret",
				body: "event: error\ndata: upstream rejected key " + encodedB64 + " " + encodedURL + "\n\n",
			},
			{
				name: "non-object json sse error event with base64 secret",
				body: "event: error\ndata: \"upstream rejected " + encodedB64 + "\"\n\n",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					w.WriteHeader(http.StatusOK)
					_, _ = io.WriteString(w, tc.body)
				}))
				defer upstream.Close()
				status, decoded := postProbe(t, fixture, `{"family":"openai-compatibility","base_url":"`+upstream.URL+`","api_key":"`+secret+`","model":"m"}`)
				if status != http.StatusOK || decoded["ok"] != false || decoded["status_code"] != float64(200) {
					t.Fatalf("probe = %d %v, want ok=false", status, decoded)
				}
				reason, _ := decoded["error"].(string)
				if strings.Contains(reason, secret) || strings.Contains(reason, encodedB64) || strings.Contains(reason, encodedURL) {
					t.Fatalf("SSE error fallback leaked secret or encoded variant: %q", reason)
				}
				if !strings.Contains(reason, "SSE error event") {
					t.Fatalf("error = %q, want generic SSE error event diagnostic", reason)
				}
			})
		}
	})

	t.Run("many unfinished multiline SSE data lines reject in linear time", func(t *testing.T) {
		var sb strings.Builder
		sb.WriteString("data: [\n")
		for i := 0; i < 15000; i++ {
			sb.WriteString("data: 0,\n")
		}
		sb.WriteString("\n")
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, sb.String())
		}))
		defer upstream.Close()
		started := time.Now()
		status, decoded := postProbe(t, fixture, `{"family":"openai-compatibility","base_url":"`+upstream.URL+`","api_key":"sk-probe-1","model":"m"}`)
		if status != http.StatusOK || decoded["ok"] != false {
			t.Fatalf("probe = %d %v, want ok=false", status, decoded)
		}
		if elapsed := time.Since(started); elapsed > 2*time.Second {
			t.Fatalf("multiline SSE validation took %v, expected linear-time rejection", elapsed)
		}
	})
}

func TestProbeProviderOpenAIMaxCompletionTokensAndRetry(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)

	t.Run("explicit use_max_completion_tokens sends max_completion_tokens", func(t *testing.T) {
		upstream, captured := startProbeUpstream(t, http.StatusOK, validOpenAIChatResponse)
		status, decoded := postProbe(t, fixture, `{"family":"openai-compatibility","base_url":"`+upstream.URL+`","api_key":"sk-probe-1","model":"custom-model","use_max_completion_tokens":true}`)
		if status != http.StatusOK || decoded["ok"] != true {
			t.Fatalf("probe = %d %v, want ok=true", status, decoded)
		}
		if _, hasOld := captured.body["max_tokens"]; hasOld {
			t.Fatalf("unexpected max_tokens in body: %v", captured.body)
		}
		if captured.body["max_completion_tokens"] != float64(probeMaxCompletionTokensBudget) {
			t.Fatalf("max_completion_tokens = %v, want %d", captured.body["max_completion_tokens"], probeMaxCompletionTokensBudget)
		}
	})

	t.Run("modern gpt-5 model defaults to max_completion_tokens", func(t *testing.T) {
		upstream, captured := startProbeUpstream(t, http.StatusOK, validOpenAIChatResponse)
		status, decoded := postProbe(t, fixture, `{"family":"openai-compatibility","base_url":"`+upstream.URL+`","api_key":"sk-probe-1","model":"openai/gpt-5-mini"}`)
		if status != http.StatusOK || decoded["ok"] != true {
			t.Fatalf("probe = %d %v, want ok=true", status, decoded)
		}
		if _, hasOld := captured.body["max_tokens"]; hasOld {
			t.Fatalf("unexpected max_tokens for gpt-5: %v", captured.body)
		}
		if captured.body["max_completion_tokens"] != float64(probeMaxCompletionTokensBudget) {
			t.Fatalf("max_completion_tokens = %v", captured.body["max_completion_tokens"])
		}
	})

	t.Run("retries once when upstream rejects max_tokens as unsupported parameter", func(t *testing.T) {
		attempts := 0
		var bodies []map[string]any
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts++
			var body map[string]any
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &body)
			bodies = append(bodies, body)
			w.Header().Set("Content-Type", "application/json")
			if _, hasMaxTokens := body["max_tokens"]; hasMaxTokens {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"message":"Unsupported parameter: 'max_tokens' is not supported with this model. Use 'max_completion_tokens' instead.","param":"max_tokens","code":"unsupported_parameter"}}`)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, validOpenAIChatResponse)
		}))
		defer upstream.Close()

		status, decoded := postProbe(t, fixture, `{"family":"openai-compatibility","base_url":"`+upstream.URL+`","api_key":"sk-probe-1","model":"alias-reasoning"}`)
		if status != http.StatusOK || decoded["ok"] != true {
			t.Fatalf("probe = %d %v, want ok=true after single retry", status, decoded)
		}
		if attempts != 2 {
			t.Fatalf("attempts = %d, want 2", attempts)
		}
		if _, ok := bodies[0]["max_tokens"]; !ok {
			t.Fatalf("first attempt = %v, want max_tokens", bodies[0])
		}
		if _, ok := bodies[1]["max_completion_tokens"]; !ok {
			t.Fatalf("second attempt = %v, want max_completion_tokens", bodies[1])
		}
	})

	t.Run("never retries on billing or quota 400 errors", func(t *testing.T) {
		for _, body := range []string{
			`{"error":{"message":"Insufficient quota for max_tokens request","code":"insufficient_quota"}}`,
			`{"error":{"code":"insufficient_quota","message":"Requests with max_tokens are not permitted until credits are added"}}`,
		} {
			attempts := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, body)
			}))
			status, decoded := postProbe(t, fixture, `{"family":"openai-compatibility","base_url":"`+upstream.URL+`","api_key":"sk-probe-1","model":"gpt-4o-mini"}`)
			upstream.Close()
			if status != http.StatusOK || decoded["ok"] != false {
				t.Fatalf("probe = %d %v, want failure for body %s", status, decoded, body)
			}
			if attempts != 1 {
				t.Fatalf("attempts = %d, want 1 (must not retry quota errors for body %s)", attempts, body)
			}
		}
	})
}

func TestProbeProviderDoesNotExposePartialOversizedErrors(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	body := strings.Repeat("x", probeMaxErrorSnippet-4) + "sk-probe-secret-9"
	upstream, _ := startProbeUpstream(t, http.StatusBadRequest, body)
	_, decoded := postProbe(t, fixture, `{"family":"codex","base_url":"`+upstream.URL+`","api_key":"sk-probe-secret-9","model":"m"}`)
	reason, _ := decoded["error"].(string)
	if strings.Contains(reason, "xxxx") || !strings.Contains(reason, "too large") {
		t.Fatalf("oversized response was not withheld: %q", reason)
	}
}

func TestProbeProviderKeepsStoredKeysAtTheirEndpoint(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	fixture.state.mu.Lock()
	fixture.state.codexProviders = []map[string]any{{
		"api-key": "sk-stored-codex-1", "base-url": "https://codex.test/v1",
	}}
	fixture.state.mu.Unlock()
	upstream, captured := startProbeUpstream(t, http.StatusOK, validCodexResponsesResponse)

	// A different typed URL with no retyped key is refused before anything is
	// sent: the stored key never leaves for a caller-chosen host.
	status, decoded := postProbe(t, fixture, `{"provider_id":"codex-0","family":"codex","base_url":"`+upstream.URL+`/v1","model":"m"}`)
	if status != http.StatusBadRequest {
		t.Fatalf("foreign probe = %d %v, want a refusal", status, decoded)
	}
	if captured.method != "" {
		t.Fatalf("upstream saw %s %s, want no request at all", captured.method, captured.path)
	}

	// The configured endpoint probes with the stored key: point the stored
	// entry at a local upstream and assert the wire carries the stored key.
	local, localCaptured := startProbeUpstream(t, http.StatusOK, validCodexResponsesResponse)
	fixture.state.mu.Lock()
	fixture.state.codexProviders = []map[string]any{{
		"api-key": "sk-stored-codex-1", "base-url": local.URL + "/v1",
	}}
	fixture.state.mu.Unlock()
	status, decoded = postProbe(t, fixture, `{"provider_id":"codex-0","family":"codex","model":"m"}`)
	if status != http.StatusOK || decoded["ok"] != true {
		t.Fatalf("configured probe = %d %v, want a successful probe", status, decoded)
	}
	if localCaptured.path != "/v1/responses" || localCaptured.header.Get("Authorization") != "Bearer sk-stored-codex-1" {
		t.Fatalf("upstream saw %s with %q, want the stored key at /v1/responses",
			localCaptured.path, localCaptured.header.Get("Authorization"))
	}
}

func TestProbeProviderAuditsAttemptsAndOutcomes(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	upstream, _ := startProbeUpstream(t, http.StatusOK, validCodexResponsesResponse)
	if status, decoded := postProbe(t, fixture, `{"family":"codex","base_url":"`+upstream.URL+`","api_key":"sk-probe-1","model":"m"}`); status != http.StatusOK || decoded["ok"] != true {
		t.Fatalf("probe = %d %v, want success", status, decoded)
	}
	// The trail folds an attempt into its outcome by default; the unfolded
	// read proves both rows were written.
	resp, payload := doJSON(t, fixture.client, http.MethodGet, fixture.baseURL+"/omc/api/v1/management/audit/events?limit=10&fold=0", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("audit events = %d %s", resp.StatusCode, payload)
	}
	var page struct {
		Events []struct {
			Action string `json:"action"`
			Result string `json:"result"`
		} `json:"events"`
	}
	if err := json.Unmarshal([]byte(payload), &page); err != nil {
		t.Fatalf("decode audit events: %v", err)
	}
	var attempt, success bool
	for _, event := range page.Events {
		if event.Action == "provider.probe" && event.Result == "attempt" {
			attempt = true
		}
		if event.Action == "provider.probe" && event.Result == "success" {
			success = true
		}
	}
	if !attempt || !success {
		t.Fatalf("audit events = %s, want provider.probe attempt and success rows", payload)
	}
	if strings.Contains(string(payload), "sk-probe-1") {
		t.Fatalf("audit events leaked the key: %s", payload)
	}
}

func TestProbeProviderDropsStoredHeadersForForeignURLs(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	fixture.state.mu.Lock()
	fixture.state.codexProviders = []map[string]any{{
		"api-key": "sk-stored-codex-1", "base-url": "https://codex.test/v1",
		"headers": map[string]any{"Authorization": "Bearer stored-header-secret-7"},
	}}
	fixture.state.mu.Unlock()
	upstream, captured := startProbeUpstream(t, http.StatusOK, validCodexResponsesResponse)

	// A retyped key unlocks the foreign URL, but the stored entry's headers
	// stay behind: only the caller's own values travel.
	status, decoded := postProbe(t, fixture, `{"provider_id":"codex-0","family":"codex","base_url":"`+upstream.URL+`/v1","api_key":"sk-typed-1","model":"m"}`)
	if status != http.StatusOK || decoded["ok"] != true {
		t.Fatalf("typed-key probe = %d %v, want success", status, decoded)
	}
	if captured.header.Get("Authorization") != "Bearer sk-typed-1" {
		t.Fatalf("authorization = %q, want the typed key", captured.header.Get("Authorization"))
	}
	if payload, _ := json.Marshal(captured.header); strings.Contains(string(payload), "stored-header-secret-7") {
		t.Fatalf("upstream saw stored headers: %v", captured.header)
	}
}

func TestProbeProviderRefusesAnInvalidProxy(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	upstream, captured := startProbeUpstream(t, http.StatusOK, validCodexResponsesResponse)
	status, _ := postProbe(t, fixture, `{"family":"codex","base_url":"`+upstream.URL+`","api_key":"sk-probe-1","model":"m","proxy_url":"://bad-proxy"}`)
	if status != http.StatusBadRequest {
		t.Fatalf("bad proxy probe = %d, want 400", status)
	}
	if captured.method != "" {
		t.Fatalf("upstream saw %s %s, want no request at all", captured.method, captured.path)
	}
}

func TestProbeProviderBorrowedSecretsStayOffACallerProxy(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	fixture.state.mu.Lock()
	fixture.state.codexProviders = []map[string]any{{
		"api-key": "sk-stored-codex-9", "base-url": "https://codex.test/v1",
	}}
	fixture.state.mu.Unlock()
	proxy, proxyCaptured := startProbeUpstream(t, http.StatusOK, validCodexResponsesResponse)
	upstream, upstreamCaptured := startProbeUpstream(t, http.StatusOK, validCodexResponsesResponse)

	// Borrowing the stored key while naming another proxy is refused: the
	// proxy would see the stored secret in transit.
	status, _ := postProbe(t, fixture, `{"provider_id":"codex-0","family":"codex","base_url":"`+upstream.URL+`","model":"m","proxy_url":"`+proxy.URL+`"}`)
	if status != http.StatusBadRequest {
		t.Fatalf("borrowed-key proxy probe = %d, want 400", status)
	}
	if proxyCaptured.method != "" || upstreamCaptured.method != "" {
		t.Fatalf("request escaped: proxy saw %s, upstream saw %s", proxyCaptured.method, upstreamCaptured.method)
	}

	// A retyped key may use a caller proxy, carrying only typed values.
	status, decoded := postProbe(t, fixture, `{"provider_id":"codex-0","family":"codex","base_url":"`+upstream.URL+`","api_key":"sk-typed-9","model":"m","proxy_url":"`+proxy.URL+`"}`)
	if status != http.StatusOK || decoded["ok"] != true {
		t.Fatalf("typed-key proxy probe = %d %v, want success", status, decoded)
	}
	if proxyCaptured.header.Get("Authorization") != "Bearer sk-typed-9" {
		t.Fatalf("proxy saw %q, want only the typed key", proxyCaptured.header.Get("Authorization"))
	}
}

func TestProbeProviderHidesRedirectDestinations(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	upstream, _ := startProbeUpstream(t, http.StatusFound, ``)
	_ = upstream
	redirecting := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Location", "https://foreign.example.test/failure?echo=sk-probe-secret-4")
		writer.WriteHeader(http.StatusFound)
	}))
	defer redirecting.Close()
	status, decoded := postProbe(t, fixture, `{"family":"codex","base_url":"`+redirecting.URL+`","api_key":"sk-probe-secret-4","model":"m"}`)
	if status != http.StatusOK || decoded["ok"] != false {
		t.Fatalf("probe = %d %v, want an unsuccessful probe", status, decoded)
	}
	if payload, _ := json.Marshal(decoded); strings.Contains(string(payload), "foreign.example.test") || strings.Contains(string(payload), "sk-probe-secret-4") {
		t.Fatalf("redirect refusal leaked destination or key: %v", decoded)
	}
}

func TestProbeProviderRedactsBareTokensFromStoredHeaders(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	upstream, upstreamCaptured := startProbeUpstream(t, http.StatusUnauthorized, `{"error":"opaqueStoredToken42"}`)
	fixture.state.mu.Lock()
	fixture.state.codexProviders = []map[string]any{{
		"api-key": "sk-stored-codex-5", "base-url": upstream.URL,
		"headers": map[string]any{"Authorization": "Bearer opaqueStoredToken42"},
	}}
	fixture.state.mu.Unlock()
	status, decoded := postProbe(t, fixture, `{"provider_id":"codex-0","family":"codex","model":"m"}`)
	if status != http.StatusOK || decoded["ok"] != false {
		t.Fatalf("probe = %d %v, want an unsuccessful probe", status, decoded)
	}
	if upstreamCaptured.header.Get("Authorization") != "Bearer opaqueStoredToken42" {
		t.Fatalf("upstream saw %q, want the stored bearer to travel", upstreamCaptured.header.Get("Authorization"))
	}
	if payload, _ := json.Marshal(decoded); strings.Contains(string(payload), "opaqueStoredToken42") {
		t.Fatalf("stored bearer survived redaction: %v", decoded)
	}
}

func TestProbeEndpointMatchesCPAPrefixSemantics(t *testing.T) {
	t.Parallel()
	for _, testCase := range []struct{ family, base, want string }{
		{"codex", "https://codex.example.test/backend-api/codex", "https://codex.example.test/backend-api/codex/responses"},
		{"codex", "https://codex.example.test/custom/responses", "https://codex.example.test/custom/responses"},
		{"codex", "https://codex.example.test/v1", "https://codex.example.test/v1/responses"},
		{"xai", "https://xai.example.test/custom", "https://xai.example.test/custom/responses"},
		{"vertex", "", "https://aiplatform.googleapis.com/v1/publishers/google/models/m:generateContent"},
		{"vertex", "https://vertex.example.test/custom", "https://vertex.example.test/custom/v1/publishers/google/models/m:generateContent"},
		{"vertex", "https://aiplatform.googleapis.com/v1/publishers/google/models/m:generateContent", "https://aiplatform.googleapis.com/v1/publishers/google/models/m:generateContent"},
		{"vertex", "https://vertex.example.test/v1beta1", "https://vertex.example.test/v1beta1/publishers/google/models/m:generateContent"},
		{"vertex", "https://vertex.example.test/v1/projects/p/locations/l/publishers/google/models", "https://vertex.example.test/v1/projects/p/locations/l/publishers/google/models/m:generateContent"},
		{"vertex", "https://vertex.example.test/version", "https://vertex.example.test/version/v1/publishers/google/models/m:generateContent"},
	} {
		t.Run(testCase.family+"/"+testCase.base, func(t *testing.T) {
			spec, err := probeEndpointForFamily(testCase.family, testCase.base, "m")
			if err != nil {
				t.Fatal(err)
			}
			if spec.target != testCase.want {
				t.Fatalf("target = %s, want %s", spec.target, testCase.want)
			}
		})
	}
}

func TestProbeProviderUsesInteractionsDialectForVertex(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	upstream, captured := startProbeUpstream(t, http.StatusOK, validInteractionsResponse)
	vertexList := []map[string]any{{
		"api-key": "sk-stored-vertex-1", "base-url": upstream.URL, "interactions": true,
	}}
	fixture.state.mu.Lock()
	if fixture.state.familyLists == nil {
		fixture.state.familyLists = map[string]*[]map[string]any{}
	}
	fixture.state.familyLists["vertex"] = &vertexList
	fixture.state.mu.Unlock()

	// The stored entry enables Interactions: the probe speaks that dialect.
	status, decoded := postProbe(t, fixture, `{"provider_id":"vertex-0","family":"vertex","model":"m"}`)
	if status != http.StatusOK || decoded["ok"] != true {
		t.Fatalf("probe = %d %v, want a successful probe", status, decoded)
	}
	if captured.path != "/v1beta/interactions" || captured.header.Get("Api-Revision") == "" {
		t.Fatalf("upstream saw %s %v, want the interactions dialect", captured.path, captured.header)
	}

	// A draft can select the dialect explicitly without a stored entry.
	status, decoded = postProbe(t, fixture, `{"family":"vertex","base_url":"`+upstream.URL+`","api_key":"sk-typed-vertex-1","model":"m","interactions":true}`)
	if status != http.StatusOK || decoded["ok"] != true {
		t.Fatalf("typed probe = %d %v, want a successful probe", status, decoded)
	}
	if captured.path != "/v1beta/interactions" {
		t.Fatalf("upstream saw %s, want the interactions dialect", captured.path)
	}
}
