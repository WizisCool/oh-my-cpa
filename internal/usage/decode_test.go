package usage

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

// Decoded rows are asserted whole by the golden cases under testdata/golden/; the
// tests here hold the claims a fixed record cannot: classification of control
// traffic and the bounds on generated, oversized input.

func TestClassifyPassesRealUsageRecords(t *testing.T) {
	t.Parallel()
	raw := `{"request_id":"abc","model":"gemini-2.5-pro","tokens":{"total_tokens":7}}`
	if got := Classify(raw); got.IsControl {
		t.Fatalf("real record classified as control: %+v", got)
	}
	// Whitespace and key order must not defeat the fast path.
	if got := Classify(`  { "tokens" : {} , "request_id" : "x" } `); got.IsControl {
		t.Fatalf("spaced real record classified as control: %+v", got)
	}
}

func TestClassifyRecognisesControlMessages(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw            string
		supportRefresh bool
		refresh        bool
	}{
		{`{"support_refresh":true}`, true, false},
		{`{"refresh":true}`, true, true},
		{`  {"refresh" : true }  `, true, true},
	}
	for _, entry := range cases {
		got := Classify(entry.raw)
		if !got.IsControl || got.SupportRefresh != entry.supportRefresh || got.Refresh != entry.refresh {
			t.Fatalf("Classify(%q) = %+v, want control support=%v refresh=%v",
				entry.raw, got, entry.supportRefresh, entry.refresh)
		}
	}
}

func TestClassifyRejectsLooseControlLookalikes(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		`{"refresh":false}`,
		`{"refresh":"true"}`,
		`{"refresh":true,"extra":1}`,
		`{"unknown":true}`,
		`[]`,
		`{"refresh":true} trailing`,
		`not json`,
	} {
		if got := Classify(raw); got.IsControl {
			t.Fatalf("Classify(%q) reported control, want passthrough", raw)
		}
	}
}

func TestDecodePluginMeterKeepsOnlyMatchingExecutionEvidence(t *testing.T) {
	t.Parallel()
	const meter = `{"name":"omc-workbuddy-oauth:credits","unit":"credits","value":0.01}`
	const otherMeter = `{"name":"another-workbuddy:credits","unit":"credits","value":1}`
	const executor = "plugin:omc-workbuddy-oauth"
	for _, tc := range []struct {
		name, executor, field string
		observed, partial     bool
	}{
		{"matching meter", executor, `,"measurements":[` + otherMeter + `,` + meter + `]`, true, false},
		{"wrong unit", executor, `,"measurements":[` + strings.Replace(meter, `"unit":"credits"`, `"unit":"USD"`, 1) + `]`, false, true},
		{"invalid negative", executor, `,"measurements":[` + strings.Replace(meter, "0.01", "-1", 1) + `]`, false, true},
		{"invalid string", executor, `,"measurements":[` + strings.Replace(meter, "0.01", `"0.01"`, 1) + `]`, false, true},
		{"malformed array", executor, `,"measurements":{}`, false, true},
		{"other namespace", executor, `,"measurements":[` + otherMeter + `]`, false, false},
		{"same provider different executor", "plugin:another-workbuddy", `,"measurements":[` + meter + `]`, false, false},
		{"same provider no executor", "", `,"measurements":[` + meter + `]`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := fmt.Sprintf(`{"request_id":"meter","provider":"workbuddy","executor_type":%q,"tokens":{"total_tokens":7},"web_search_requests":2%s}`, tc.executor, tc.field)
			event, err := DecodeEvent(raw, "default", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			detail := event.StructuredUsage
			if detail == nil || detail.IsPartial != tc.partial || detail.WebSearchRequests == nil || *detail.WebSearchRequests != 2 || event.TotalTokens != 7 {
				t.Fatalf("unrelated accounting or observations changed: %+v, tokens=%d", detail, event.TotalTokens)
			}
			measurements := event.PluginMeasurements
			if (len(measurements) != 0) != tc.observed {
				t.Fatalf("measurements=%+v, want observed=%t", measurements, tc.observed)
			}
			if tc.observed && (len(measurements) != 1 || *measurements[0].Value != 0.01) {
				t.Fatalf("wrong observation: %+v", measurements)
			}
		})
	}
}

func TestPluginMeterRegistrySelectsByExecutionID(t *testing.T) {
	t.Parallel()
	meters := map[string]pluginMeter{
		"first":  {name: "credits", unit: "credits"},
		"second": {name: "credits", unit: "credits"},
	}
	first, second := 2.0, 0.0
	measurements := []PluginMeasurement{
		{Name: "first:credits", Unit: "credits", Value: &first},
		{Name: "second:credits", Unit: "credits", Value: &second},
	}
	got := resolvePluginUsage(meters, "plugin:second", measurements)
	if got == nil || got.PluginID != "second" || got.Measurement.Name != "second:credits" || got.Measurement.Value == nil || *got.Measurement.Value != 0 {
		t.Fatalf("second adapter did not select its own meter: %+v", got)
	}
}

func TestDecodeEventFailureClassification(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		failed bool
		code   string
		want   FailureCode
	}{
		{"request scoped", true, "request_scoped", FailureRequestScoped},
		{"stream truncated", true, "stream_truncated", FailureStreamTruncated},
		{"forced cooldown", true, "force_cooldown", FailureForceCooldown},
		{"absent", true, "", ""},
		{"unknown", true, "future_classification", ""},
		{"body is not classification", true, "request_scoped extra", ""},
		{"success", false, "request_scoped", ""},
		{"success with forced cooldown", false, "force_cooldown", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			codeField := ""
			if test.code != "" {
				codeField = fmt.Sprintf(`,"code":%q`, test.code)
			}
			raw := fmt.Sprintf(`{"request_id":"classification","failed":%t,"fail":{"status_code":400,"body":"request_scoped"%s}}`, test.failed, codeField)
			event, err := DecodeEvent(raw, "default", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if event.FailCode != test.want {
				t.Fatalf("failure code = %q, want %q", event.FailCode, test.want)
			}
			if event.Failed != test.failed || (test.failed && (event.FailStatusCode != 400 || event.FailBody != "request_scoped")) {
				t.Fatalf("classification changed request evidence: %+v", event)
			}
		})
	}
}

func TestDecodeEventBoundsFailureBody(t *testing.T) {
	t.Parallel()
	body := strings.Repeat("x", MaxFailBodyRunes+500)
	event, err := DecodeEvent(`{"request_id":"req-big","failed":true,"fail":{"status_code":999,"body":"`+body+`"}}`, "default", time.Now())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got := len([]rune(event.FailBody)); got != MaxFailBodyRunes {
		t.Fatalf("fail body length = %d, want %d", got, MaxFailBodyRunes)
	}
	if event.FailStatusCode != 0 {
		t.Fatalf("out-of-range status kept: %d", event.FailStatusCode)
	}
}

func TestFilterResponseHeadersBoundsTheSnapshot(t *testing.T) {
	t.Parallel()
	crowded := map[string][]string{}
	for index := 0; index < MaxResponseHeaders+20; index++ {
		crowded[fmt.Sprintf("x-diagnostic-%03d", index)] = []string{strings.Repeat("v", MaxResponseHeaderValueRunes+50)}
	}
	bounded := FilterResponseHeaders(crowded)
	if len(bounded) != MaxResponseHeaders || len([]rune(bounded[0].Value)) != MaxResponseHeaderValueRunes {
		t.Fatalf("bounds not applied: %d headers, value %d runes", len(bounded), len([]rune(bounded[0].Value)))
	}
}

func TestStructuredUsageBoundsAndInvalidCounters(t *testing.T) {
	t.Parallel()
	counters := map[string]int64{"negative": -1, "image_search_calls": 0, "tool_use_prompt_tokens": 2, "google_maps_chunks": 1}
	for index := 0; index < 25; index++ {
		counters[fmt.Sprintf("tool-%02d", index)] = int64(index)
	}
	counters[strings.Repeat("界", 100)] = 0
	iterations := make([]IterationUsageDetails, MaxStructuredUsageIterations+5)
	negative, zero := int64(-1), int64(0)
	infinity := math.Inf(1)
	source := &StructuredUsageDetails{
		Speed:             strings.Repeat("界", MaxStructuredUsageStringRunes+10),
		WebSearchRequests: &zero,
		ToolUsageDetails:  &ToolUsageDetails{Extra: counters, WebFetchCalls: &negative},
		MediaCounts:       &MediaUsageCounts{AudioSeconds: &infinity},
		Iterations:        iterations,
	}
	got := SanitizeStructuredUsage(source)
	if got == nil || !got.IsPartial || len([]rune(got.Speed)) != MaxStructuredUsageStringRunes ||
		len(got.Iterations) != MaxStructuredUsageIterations || len(got.ToolUsageDetails.Extra) != 3 ||
		got.ToolUsageDetails.WebFetchCalls != nil || got.MediaCounts != nil || got.WebSearchRequests == nil || *got.WebSearchRequests != 0 {
		t.Fatalf("bounded evidence = %+v", got)
	}
	if _, err := json.Marshal(got); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(got)
	again, _ := json.Marshal(SanitizeStructuredUsage(source))
	if string(encoded) != string(again) {
		t.Fatal("bounded counter selection is not deterministic")
	}
	if source.ToolUsageDetails.WebFetchCalls == nil || len(source.ToolUsageDetails.Extra) != len(counters) || source.MediaCounts.AudioSeconds == nil {
		t.Fatal("sanitization mutated the supplied evidence")
	}
	if _, ok := got.ToolUsageDetails.Extra["image_search_calls"]; !ok {
		t.Fatal("lost known zero-valued extra counter")
	}
	large := &StructuredUsageDetails{}
	for index := 0; index < MaxStructuredUsageIterations; index++ {
		text := strings.Repeat("\x00", MaxStructuredUsageStringRunes)
		large.Iterations = append(large.Iterations, IterationUsageDetails{
			Type: text, Model: text,
			CacheCreation: &CacheUsageDetails{Mode: text, TTL: text, Retention: text, ByTTL: map[string]int64{"5m": math.MaxInt64}},
		})
	}
	bounded := SanitizeStructuredUsage(large)
	encoded, err := json.Marshal(bounded)
	if err != nil || len(encoded) > MaxStructuredUsageBytes || !bounded.IsPartial || len(bounded.Iterations) == 0 {
		t.Fatalf("overall capture budget: %d bytes, %+v, %v", len(encoded), bounded, err)
	}
	invalidDuration := -1.0
	withoutDuration := SanitizeStructuredUsage(&StructuredUsageDetails{MediaCounts: &MediaUsageCounts{AudioSeconds: &invalidDuration}})
	if withoutDuration == nil || !withoutDuration.IsPartial || withoutDuration.MediaCounts != nil {
		t.Fatal("retained a negative media duration")
	}
	sensitive := SanitizeStructuredUsage(&StructuredUsageDetails{InferenceGeo: "Bearer abcdefghijklmnopqrstuvwxyz0123456789"})
	if strings.Contains(sensitive.InferenceGeo, "abcdefghijklmnopqrstuvwxyz0123456789") {
		t.Fatal("kept sensitive metadata")
	}
}

// A gateway behind a tunnel connects from loopback and resolves the caller from the
// forwarded headers. The resolved address names who called; the peer only names the
// connector, so it must not be what a record keeps when both are published.
func TestDecodeEventKeepsTheCallerNotTheConnector(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		raw  string
		want string
	}{
		{"resolved wins", `{"request_id":"a","client_ip":"127.0.0.1","resolved_client_ip":"203.0.113.7"}`, "203.0.113.7"},
		{"older gateway publishes only the peer", `{"request_id":"b","client_ip":"198.51.100.9"}`, "198.51.100.9"},
		{"unusable resolved address falls back to the peer", `{"request_id":"c","client_ip":"198.51.100.9","resolved_client_ip":"not an address"}`, "198.51.100.9"},
		{"neither published", `{"request_id":"d"}`, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			event, err := DecodeEvent(test.raw, "default", time.Now())
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if test.want == "" {
				if event.ClientIP != nil {
					t.Fatalf("client IP = %q, want none", *event.ClientIP)
				}
				return
			}
			if event.ClientIP == nil || *event.ClientIP != test.want {
				t.Fatalf("client IP = %v, want %q", event.ClientIP, test.want)
			}
		})
	}
}

// Records written before the gateway resolved forwarded headers kept only the connector's
// loopback peer. The caller is then the last valid hop of an untruncated stored chain,
// because each proxy appends the peer it accepted and anything a caller wrote itself sits
// to its left. A chain at security.MaxForwardedForHops may have lost trailing hops at
// ingestion, so it falls back to the stored loopback peer.
func TestClientAddressReadsTheCallerFromTheForwardedChain(t *testing.T) {
	t.Parallel()
	belowCap := make([]string, security.MaxForwardedForHops-1)
	for index := range belowCap {
		belowCap[index] = "198.51.100.9"
	}
	belowCap[len(belowCap)-1] = "203.0.113.7"

	atCap := make([]string, security.MaxForwardedForHops)
	for index := range atCap {
		atCap[index] = "198.51.100.9"
	}

	for _, test := range []struct{ peer, forwardedFor, want string }{
		{"127.0.0.1", "203.0.113.7, 198.51.100.9", "198.51.100.9"},
		{"::1", "203.0.113.7", "203.0.113.7"},
		{"[::1]:8080", "203.0.113.7", "203.0.113.7"},
		{"127.0.0.1", "203.0.113.7, [2001:db8::1]:443", "2001:db8::1"},
		{"127.0.0.1", "", "127.0.0.1"},
		{"127.0.0.1", " , 203.0.113.7 , ", "203.0.113.7"},
		{"127.0.0.1", "203.0.113.7, unknown", "127.0.0.1"},
		{"127.0.0.1", "unknown, 203.0.113.7", "203.0.113.7"},
		{"127.0.0.1", strings.Join(belowCap, ", "), "203.0.113.7"},
		{"127.0.0.1", strings.Join(atCap, ", "), "127.0.0.1"},
		{"198.51.100.9", "203.0.113.7", "198.51.100.9"},
		{"", "", ""},
	} {
		if got := ClientAddress(test.peer, test.forwardedFor); got != test.want {
			t.Fatalf("ClientAddress(%q, %q) = %q, want %q", test.peer, test.forwardedFor, got, test.want)
		}
	}
}

type testStaticFingerprinter struct{}

func (testStaticFingerprinter) Fingerprint(parts ...string) (string, error) {
	return "fp:" + strings.Join(parts, ":"), nil
}

func TestDecodeEventAccountIDAndSourceFingerprint(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()

	// CPA v8.1.34+ record with account_id and source falling back to account_id:
	// account_id is trimmed and retained, while source stays fingerprinted.
	withAccount := `{"request_id":"req-acct-1","provider":"codex","model":"gpt-5","auth_index":"idx-1","account_id":"  team-billing  ","source":"team-billing"}`
	event, err := DecodeEventWithFingerprinter(withAccount, "default", now, testStaticFingerprinter{})
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if event.AccountID != "team-billing" {
		t.Fatalf("AccountID = %q, want %q", event.AccountID, "team-billing")
	}
	if event.Source == "team-billing" || !strings.HasPrefix(event.Source, "fp:") {
		t.Fatalf("Source = %q, want fingerprinted source preserved", event.Source)
	}

	// Pre-v8.1.34 record omitting account_id decodes cleanly as empty.
	withoutAccount := `{"request_id":"req-legacy-1","provider":"codex","model":"gpt-5","auth_index":"idx-1"}`
	legacy, err := DecodeEventWithFingerprinter(withoutAccount, "default", now, testStaticFingerprinter{})
	if err != nil {
		t.Fatalf("decode legacy: %v", err)
	}
	if legacy.AccountID != "" {
		t.Fatalf("legacy AccountID = %q, want empty", legacy.AccountID)
	}

	// Secret-shaped values placed into account_id are still scrubbed.
	secretLike := `{"request_id":"req-secret-1","provider":"codex","model":"gpt-5","account_id":"sk-secret1234567890"}`
	scrubbed, err := DecodeEventWithFingerprinter(secretLike, "default", now, testStaticFingerprinter{})
	if err != nil {
		t.Fatalf("decode secret-like: %v", err)
	}
	if strings.Contains(scrubbed.AccountID, "sk-secret1234567890") {
		t.Fatalf("secret-shaped account_id was not redacted: %q", scrubbed.AccountID)
	}
}

func TestDecodeEventUpstreamTarget(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	longHost := "https://" + strings.Repeat("a", MaxUpstreamHostBytes) + ".example.com"
	longPath := "POST /" + strings.Repeat("a", MaxUpstreamPathBytes)

	for _, tc := range []struct {
		name          string
		raw           string
		wantEndpoint  string
		wantOrigin    string
		wantTransport UpstreamTransport
	}{
		{
			name:          "http hop",
			raw:           `{"request_id":"up-http","endpoint":"POST /v1/chat/completions","upstream_endpoint":"POST /v1/messages","upstream_origin":"https://api.anthropic.com","upstream_transport":"http","tokens":{"total_tokens":12}}`,
			wantEndpoint:  "POST /v1/messages",
			wantOrigin:    "https://api.anthropic.com",
			wantTransport: UpstreamTransportHTTP,
		},
		{
			name:          "websocket handshake",
			raw:           `{"request_id":"up-ws","upstream_endpoint":"/backend-api/codex/responses","upstream_origin":"wss://chatgpt.com","upstream_transport":"websocket"}`,
			wantEndpoint:  "/backend-api/codex/responses",
			wantOrigin:    "wss://chatgpt.com",
			wantTransport: UpstreamTransportWebsocket,
		},
		{
			name:          "websocket relay with port",
			raw:           `{"request_id":"up-relay","upstream_endpoint":"POST /v1/responses","upstream_origin":"https://relay.example.com:8443","upstream_transport":"websocket_relay"}`,
			wantEndpoint:  "POST /v1/responses",
			wantOrigin:    "https://relay.example.com:8443",
			wantTransport: UpstreamTransportWebsocketRelay,
		},
		{
			name:          "ipv6 origin and safe colon/token-count paths",
			raw:           `{"request_id":"up-v6","upstream_endpoint":"POST /v1beta/models/gemini-2.5-pro:streamGenerateContent","upstream_origin":"HTTP://[::1]:8317/","upstream_transport":"http"}`,
			wantEndpoint:  "POST /v1beta/models/gemini-2.5-pro:streamGenerateContent",
			wantOrigin:    "http://[::1]:8317",
			wantTransport: UpstreamTransportHTTP,
		},
		{
			name:          "count_tokens path is not falsely treated as secret",
			raw:           `{"request_id":"up-count","upstream_endpoint":"POST /v1/messages/count_tokens","upstream_origin":"https://api.anthropic.com","upstream_transport":"http"}`,
			wantEndpoint:  "POST /v1/messages/count_tokens",
			wantOrigin:    "https://api.anthropic.com",
			wantTransport: UpstreamTransportHTTP,
		},
		{
			name:          "legacy record without upstream fields stays empty",
			raw:           `{"request_id":"up-legacy","provider":"openai","model":"gpt-5","tokens":{"total_tokens":5}}`,
			wantEndpoint:  "",
			wantOrigin:    "",
			wantTransport: "",
		},
		{
			name:          "query strings and fragments are stripped from endpoint and origin",
			raw:           `{"request_id":"up-query","upstream_endpoint":"POST /v1/messages?beta=true&key=fixture#frag","upstream_origin":"https://api.anthropic.com?mode=test#top","upstream_transport":"http"}`,
			wantEndpoint:  "POST /v1/messages",
			wantOrigin:    "https://api.anthropic.com",
			wantTransport: UpstreamTransportHTTP,
		},
		{
			name:          "unknown transport and unsafe origin/endpoint are omitted",
			raw:           `{"request_id":"up-unsafe","upstream_endpoint":"POST /v1/keys/sk-fixture-secret/messages","upstream_origin":"https://user:pass@api.example.com","upstream_transport":"grpc"}`,
			wantEndpoint:  "",
			wantOrigin:    "",
			wantTransport: "",
		},
		{
			name:          "origin with path or unsupported scheme is omitted",
			raw:           `{"request_id":"up-origin-path","upstream_endpoint":"//evil.example/v1/messages","upstream_origin":"https://api.example.com/v1/messages","upstream_transport":"HTTP"}`,
			wantEndpoint:  "",
			wantOrigin:    "",
			wantTransport: "",
		},
		{
			name:          "oversized host and path are omitted rather than truncated",
			raw:           fmt.Sprintf(`{"request_id":"up-big","upstream_endpoint":%q,"upstream_origin":%q,"upstream_transport":"http"}`, longPath, longHost),
			wantEndpoint:  "",
			wantOrigin:    "",
			wantTransport: UpstreamTransportHTTP,
		},
		{
			name:          "encoded query/delimiter and oauth token paths are omitted",
			raw:           `{"request_id":"up-encoded","upstream_endpoint":"POST /v1/messages%3Fkey%3Dsecret","upstream_origin":"ftp://api.example.com","upstream_transport":"http"}`,
			wantEndpoint:  "",
			wantOrigin:    "",
			wantTransport: UpstreamTransportHTTP,
		},
		{
			name:          "opaque long segment and full URL in endpoint are omitted",
			raw:           fmt.Sprintf(`{"request_id":"up-opaque","upstream_endpoint":"POST /v1/%s","upstream_origin":"https://api.example.com:99999","upstream_transport":"http"}`, strings.Repeat("x", 84)),
			wantEndpoint:  "",
			wantOrigin:    "",
			wantTransport: UpstreamTransportHTTP,
		},
		{
			name:          "invalid method and secret-shaped host omitted",
			raw:           `{"request_id":"up-method","upstream_endpoint":"POST1 /v1/oauth/token","upstream_origin":"https://sk-fixture-secret.example.com","upstream_transport":"websocket"}`,
			wantEndpoint:  "",
			wantOrigin:    "",
			wantTransport: UpstreamTransportWebsocket,
		},
		{
			name:          "malformed non-bracketed multi-colon authority and invalid bracketed host omitted",
			raw:           `{"request_id":"up-bad-host","upstream_endpoint":"/backend-api/codex/responses","upstream_origin":"wss://api.example.com:80:90","upstream_transport":"websocket"}`,
			wantEndpoint:  "/backend-api/codex/responses",
			wantOrigin:    "",
			wantTransport: UpstreamTransportWebsocket,
		},
		{
			name:          "non-ip bracketed authority omitted",
			raw:           `{"request_id":"up-bad-bracket","upstream_endpoint":"POST /v1/messages","upstream_origin":"https://[not-an-ip]:443","upstream_transport":"http"}`,
			wantEndpoint:  "POST /v1/messages",
			wantOrigin:    "",
			wantTransport: UpstreamTransportHTTP,
		},
		{
			name:          "wrong JSON types in optional upstream fields drop only diagnostics without rejecting record",
			raw:           `{"request_id":"up-wrong-type","provider":"openai","model":"gpt-5","tokens":{"total_tokens":42},"upstream_endpoint":123,"upstream_origin":{"host":"api.example.com"},"upstream_transport":["http"]}`,
			wantEndpoint:  "",
			wantOrigin:    "",
			wantTransport: "",
		},
		{
			name:          "partial wrong JSON type keeps valid sibling diagnostic fields",
			raw:           `{"request_id":"up-partial-type","provider":"openai","model":"gpt-5","tokens":{"total_tokens":9},"upstream_endpoint":"POST /v1/responses","upstream_origin":false,"upstream_transport":"http"}`,
			wantEndpoint:  "POST /v1/responses",
			wantOrigin:    "",
			wantTransport: UpstreamTransportHTTP,
		},
		{
			name:          "invalid percent-encoded UTF-8 in origin host and endpoint path are omitted",
			raw:           `{"request_id":"up-bad-utf8","upstream_endpoint":"POST /accounts/%FFalice%40example.com/v1/responses","upstream_origin":"https://a%FFb.example.com","upstream_transport":"http"}`,
			wantEndpoint:  "",
			wantOrigin:    "",
			wantTransport: UpstreamTransportHTTP,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			event, err := DecodeEvent(tc.raw, "default", now)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if tc.name == "wrong JSON types in optional upstream fields drop only diagnostics without rejecting record" && event.TotalTokens != 42 {
				t.Fatalf("TotalTokens = %d, want 42", event.TotalTokens)
			}
			if event.UpstreamEndpoint != tc.wantEndpoint || event.UpstreamOrigin != tc.wantOrigin || event.UpstreamTransport != tc.wantTransport {
				t.Fatalf("upstream target = (%q, %q, %q), want (%q, %q, %q)",
					event.UpstreamEndpoint, event.UpstreamOrigin, event.UpstreamTransport,
					tc.wantEndpoint, tc.wantOrigin, tc.wantTransport)
			}
			// Sanitization is idempotent across decode, persistence and read boundaries.
			if NormalizeUpstreamEndpoint(event.UpstreamEndpoint) != event.UpstreamEndpoint ||
				NormalizeUpstreamOrigin(event.UpstreamOrigin) != event.UpstreamOrigin ||
				NormalizeUpstreamTransport(event.UpstreamTransport) != event.UpstreamTransport {
				t.Fatalf("normalizers are not idempotent for (%q, %q, %q)", event.UpstreamEndpoint, event.UpstreamOrigin, event.UpstreamTransport)
			}
		})
	}
}
