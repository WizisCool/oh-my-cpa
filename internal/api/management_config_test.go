package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/configyaml"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/pluginregistry"
	"github.com/oh-my-cpa/oh-my-cpa/internal/release"
	"gopkg.in/yaml.v3"
)

// configFixtureCPA is a v8 gateway's configuration endpoints: a JSON and a YAML
// view of one document, and the writes sent to them.
type configFixtureCPA struct {
	mu         sync.Mutex
	writes     []string
	bodies     []string
	configData map[string]any
	yamlData   string
	// rejectWrites answers every write the way CPA refuses an invalid document.
	rejectWrites      bool
	ignoreProxyWrites bool
	// keepProxyOnRemove answers a proxy removal successfully without applying it.
	keepProxyOnRemove bool
	// rejectMessage replaces CPA's explanation when writes are refused.
	rejectMessage string
	// failYAMLAfterWrite simulates a transient gateway failure on the readback ConfigYAML after a write lands.
	failYAMLAfterWrite bool
	hasWritten         bool
}

// configFixtureManagedPlugins is the plugins section in the managed steady state: the
// console has already put Oh My CPA's registry into store-sources. A suite about the
// operator's own configuration save starts from it, so its save is the only write it
// observes; the reconciliation's own write, backup and audit are owned by
// management_plugin_source_test.go.
const configFixtureManagedPlugins = `plugins:
    enabled: true
    store-sources:
        - ` + pluginregistry.OMCSourceURL + "\n"

// configFixtureYAML is a gateway's v8 configuration view.
const configFixtureYAML = `server:
    host: 127.0.0.1
    port: 8317
management:
    secret-key: top-secret-management-key
observability:
    logs:
        debug: false
` + configFixtureManagedPlugins + `config-version: 8
`

func (f *configFixtureCPA) serve(writer http.ResponseWriter, request *http.Request) {
	path := strings.TrimPrefix(request.URL.Path, "/v8/management")
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.yamlData == "" {
		f.yamlData = configFixtureYAML
	}

	if request.Method == http.MethodGet {
		switch path {
		case "/config":
			writer.Header().Set("Content-Type", "application/json")
			if f.configData == nil {
				f.configData = map[string]any{
					"requests": map[string]any{"proxy-url": "http://proxy:8080"},
					"observability": map[string]any{
						"logs":  map[string]any{"debug": false, "request-log": true, "logs-max-total-size-mb": 100, "error-logs-max-files": 5},
						"usage": map[string]any{"usage-statistics-enabled": true},
					},
					"routing": map[string]any{
						"strategy": "fill-first",
						"retry":    map[string]any{"request-retry": 3, "max-retry-interval": 30, "max-retry-credentials": 2},
					},
					// Secret and complex fields that must be redacted
					"management": map[string]any{"secret-key": "top-secret-management-key"},
					"access":     map[string]any{"api-keys": []any{"key-1", "key-2"}},
					"api-keys": map[string]any{
						"codex":  []any{map[string]any{"name": "codex-1", "keys": []any{map[string]any{"api-key": "secret-codex-key"}}}},
						"gemini": []any{map[string]any{"name": "gemini-1", "keys": []any{map[string]any{"api-key": "secret-gemini-key"}}}},
					},
				}
			}
			_ = json.NewEncoder(writer).Encode(f.configData)
		case "/config.yaml":
			if f.failYAMLAfterWrite && f.hasWritten {
				writer.WriteHeader(http.StatusBadGateway)
				return
			}
			writer.Header().Set("Content-Type", "application/yaml")
			if writer.Header().Get("ETag") == "" {
				writer.Header().Set("ETag", rawConfigYAMLTag(f.yamlData))
			}
			_, _ = writer.Write([]byte(f.yamlData))
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
		return
	}

	body, _ := io.ReadAll(request.Body)
	f.writes = append(f.writes, request.Method+" "+path)
	f.bodies = append(f.bodies, string(body))
	if f.rejectWrites {
		message := f.rejectMessage
		if message == "" {
			message = "legacy field debug is not accepted by v8; use observability.logs.debug"
		}
		refusal, _ := json.Marshal(map[string]string{"error": "invalid_config", "message": message})
		writer.WriteHeader(http.StatusBadRequest)
		_, _ = writer.Write(refusal)
		return
	}
	switch {
	case request.Method == http.MethodPut && path == "/config.yaml":
		// CPA stores the document in its own rendering.
		f.yamlData = string(body) + "config-version: 8\n"
	case request.Method == http.MethodPatch && path == "/config":
		var patch map[string]any
		if json.Unmarshal(body, &patch) == nil {
			if f.configData == nil {
				f.configData = map[string]any{}
			}
			if requests, ok := patch["requests"]; ok && !f.ignoreProxyWrites {
				f.configData["requests"] = requests
			}
			if server, ok := patch["server"].(map[string]any); ok {
				existing, _ := f.configData["server"].(map[string]any)
				if existing == nil {
					existing = map[string]any{}
				}
				for key, value := range server {
					existing[key] = value
				}
				f.configData["server"] = existing
				if token, ok := server["github-token"].(string); ok {
					f.setYAMLServerGitHubToken(token, false)
				}
			}
		}
		f.yamlData += "# written\n"
		f.hasWritten = true
	case request.Method == http.MethodDelete && path == "/config/requests/proxy-url":
		if !f.keepProxyOnRemove {
			if requests, ok := f.configData["requests"].(map[string]any); ok {
				delete(requests, "proxy-url")
			}
		}
		f.yamlData += "# written\n"
		f.hasWritten = true
	case request.Method == http.MethodDelete && path == "/config/server/github-token":
		if server, ok := f.configData["server"].(map[string]any); ok {
			delete(server, "github-token")
		}
		f.setYAMLServerGitHubToken("", true)
		f.yamlData += "# written\n"
		f.hasWritten = true
	default:
		f.yamlData += "# written\n"
		f.hasWritten = true
	}
	writer.Header().Set("Content-Type", "application/json")
	_, _ = writer.Write([]byte(`{"status":"ok","config-version":8}`))
}

func (f *configFixtureCPA) setYAMLServerGitHubToken(token string, remove bool) {
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(f.yamlData), &doc); err != nil || doc == nil {
		return
	}
	server, _ := doc["server"].(map[string]any)
	if server == nil {
		if remove {
			return
		}
		server = map[string]any{}
		doc["server"] = server
	}
	if remove {
		delete(server, "github-token")
	} else {
		server["github-token"] = token
	}
	if encoded, err := yaml.Marshal(doc); err == nil {
		f.yamlData = string(encoded)
	}
}

func (f *configFixtureCPA) recordedWrites() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.writes...), append([]string(nil), f.bodies...)
}

func TestOutboundProxySettingsSyncCPA(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{}
	client, baseURL, repo := startDashboardTestServer(t, fixture.serve)
	endpoint := baseURL + "/omc/api/v1/management/outbound-proxy"
	response, payload := getJSON(t, client, endpoint)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("read: %d %s", response.StatusCode, payload)
	}
	var initial outboundProxyDTO
	if err := json.Unmarshal(payload, &initial); err != nil || initial.Mode != "environment" || initial.CPARevision == "" || !initial.CPAInSync {
		t.Fatalf("initial: %s %v", payload, err)
	}
	body, _ := json.Marshal(map[string]any{
		"mode": "proxy", "url": "http://fixture-user:fixture-password@proxy.test:8080",
		"no_proxy": ".internal", "revision": initial.Revision, "cpa_revision": initial.CPARevision,
	})
	response, payload = doJSON(t, client, http.MethodPut, endpoint, string(body))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("save: %d %s", response.StatusCode, payload)
	}
	if strings.Contains(string(payload), "fixture-user") || strings.Contains(string(payload), "fixture-password") {
		t.Fatal("proxy credential leaked in DTO")
	}
	var saved outboundProxyDTO
	if err := json.Unmarshal(payload, &saved); err != nil || saved.Mode != "proxy" || !saved.HasCredentials || saved.Revision != 1 {
		t.Fatalf("saved: %s %v", payload, err)
	}
	writes, _ := fixture.recordedWrites()
	if len(writes) == 0 {
		t.Fatal("CPA configuration was not updated")
	}
	var raw []byte
	if err := repo.SQL().QueryRow(`SELECT ciphertext FROM outbound_proxy_settings WHERE id=1`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "fixture-password") {
		t.Fatal("proxy credential was stored in plaintext")
	}
	response, _ = doJSON(t, client, http.MethodPut, endpoint, string(body))
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("stale save = %d", response.StatusCode)
	}
	fixture.mu.Lock()
	fixture.configData["requests"] = map[string]any{"proxy-url": "http://external-proxy:8080"}
	fixture.yamlData += "# changed externally\n"
	fixture.mu.Unlock()
	response, payload = getJSON(t, client, endpoint)
	var drift outboundProxyDTO
	if response.StatusCode != http.StatusOK || json.Unmarshal(payload, &drift) != nil || drift.CPAInSync {
		t.Fatalf("external CPA change was not detected: %d %s", response.StatusCode, payload)
	}
	for _, mode := range []string{"direct", "environment"} {
		body, _ = json.Marshal(map[string]any{"mode": mode, "no_proxy": "", "revision": drift.Revision, "cpa_revision": drift.CPARevision})
		response, payload = doJSON(t, client, http.MethodPut, endpoint, string(body))
		if response.StatusCode != http.StatusOK || json.Unmarshal(payload, &drift) != nil || !drift.CPAInSync || drift.Mode != mode {
			t.Fatalf("save %s route: %d %s", mode, response.StatusCode, payload)
		}
	}
}

// The deployment default leaves CPA's own proxy alone: saving it withdraws only a
// value OMC wrote earlier, so a route the operator set in CPA survives.
func TestOutboundProxyDefaultRouteKeepsCPAProxy(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{configData: map[string]any{
		"requests": map[string]any{"proxy-url": "http://cpa-own-proxy:8080"},
	}}
	client, baseURL, _ := startDashboardTestServer(t, fixture.serve)
	endpoint := baseURL + "/omc/api/v1/management/outbound-proxy"
	_, payload := getJSON(t, client, endpoint)
	var initial outboundProxyDTO
	if err := json.Unmarshal(payload, &initial); err != nil || initial.Mode != "environment" || initial.Revision != 0 {
		t.Fatalf("initial: %s %v", payload, err)
	}
	body, _ := json.Marshal(map[string]any{"mode": "environment", "no_proxy": "", "revision": 0, "cpa_revision": initial.CPARevision})
	response, payload := doJSON(t, client, http.MethodPut, endpoint, string(body))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("save default route: %d %s", response.StatusCode, payload)
	}
	if writes, _ := fixture.recordedWrites(); len(writes) != 0 {
		t.Fatalf("the default route wrote CPA: %v", writes)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	requests, _ := fixture.configData["requests"].(map[string]any)
	if requests["proxy-url"] != "http://cpa-own-proxy:8080" {
		t.Fatalf("CPA's own proxy was changed: %v", fixture.configData["requests"])
	}
}

func TestOutboundProxyRefusesUnauditedWrite(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{}
	client, baseURL, repo := startDashboardTestServer(t, fixture.serve)
	endpoint := baseURL + "/omc/api/v1/management/outbound-proxy"
	_, payload := getJSON(t, client, endpoint)
	var initial outboundProxyDTO
	if err := json.Unmarshal(payload, &initial); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`CREATE TRIGGER reject_proxy_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT,'audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"mode": "proxy", "url": "http://fixture-user:fixture-password@proxy.test:8080", "no_proxy": "", "revision": 0, "cpa_revision": initial.CPARevision})
	response, payload := doJSON(t, client, http.MethodPut, endpoint, string(body))
	if response.StatusCode != http.StatusInternalServerError || strings.Contains(string(payload), "fixture-password") {
		t.Fatalf("unaudited route: %d %s", response.StatusCode, payload)
	}
	writes, _ := fixture.recordedWrites()
	if len(writes) != 0 {
		t.Fatal("CPA was changed without audit admission")
	}
	var count int
	if err := repo.SQL().QueryRow(`SELECT COUNT(*) FROM outbound_proxy_settings`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("unaudited route was stored: %d %v", count, err)
	}
}

func TestOutboundProxyRefusesUnconfirmedWithdrawal(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{keepProxyOnRemove: true}
	client, baseURL, _ := startDashboardTestServer(t, fixture.serve)
	endpoint := baseURL + "/omc/api/v1/management/outbound-proxy"
	_, payload := getJSON(t, client, endpoint)
	var initial outboundProxyDTO
	if err := json.Unmarshal(payload, &initial); err != nil {
		t.Fatal(err)
	}
	saved, payload := doJSON(t, client, http.MethodPut, endpoint, mustJSON(map[string]any{
		"mode": "proxy", "url": "http://fixture-user:fixture-password@proxy.test:8080",
		"no_proxy": "", "revision": initial.Revision, "cpa_revision": initial.CPARevision,
	}))
	if saved.StatusCode != http.StatusOK {
		t.Fatalf("save proxy: %d %s", saved.StatusCode, payload)
	}
	var stored outboundProxyDTO
	if err := json.Unmarshal(payload, &stored); err != nil {
		t.Fatal(err)
	}
	response, payload := doJSON(t, client, http.MethodPut, endpoint, mustJSON(map[string]any{
		"mode": "environment", "no_proxy": "", "revision": stored.Revision, "cpa_revision": stored.CPARevision,
	}))
	if response.StatusCode != http.StatusConflict || !strings.Contains(string(payload), "outbound_proxy_cpa_mismatch") {
		t.Fatalf("CPA kept the proxy: %d %s", response.StatusCode, payload)
	}
	_, payload = getJSON(t, client, endpoint)
	var after outboundProxyDTO
	if err := json.Unmarshal(payload, &after); err != nil || after.Mode != "proxy" || after.Revision != stored.Revision {
		t.Fatalf("an unconfirmed withdrawal was stored: %s %v", payload, err)
	}
}

func TestOutboundProxyRefusesUnconfirmedCPAWrite(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{ignoreProxyWrites: true}
	client, baseURL, repo := startDashboardTestServer(t, fixture.serve)
	endpoint := baseURL + "/omc/api/v1/management/outbound-proxy"
	_, payload := getJSON(t, client, endpoint)
	var initial outboundProxyDTO
	if err := json.Unmarshal(payload, &initial); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"mode": "direct", "no_proxy": "", "revision": 0, "cpa_revision": initial.CPARevision})
	response, payload := doJSON(t, client, http.MethodPut, endpoint, string(body))
	if response.StatusCode != http.StatusConflict || !strings.Contains(string(payload), "outbound_proxy_cpa_mismatch") {
		t.Fatalf("unconfirmed CPA route: %d %s", response.StatusCode, payload)
	}
	var count int
	if err := repo.SQL().QueryRow(`SELECT COUNT(*) FROM outbound_proxy_settings`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("unconfirmed route was stored: %d %v", count, err)
	}
}

func TestManagementConfigGetRedactsSecrets(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{}
	client, baseURL, _ := startDashboardTestServer(t, fixture.serve)

	base := baseURL + "/omc/api/v1/management/config"
	response, payload := getJSON(t, client, base)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}

	payloadStr := string(payload)
	// Assert secrets never appear in output
	if strings.Contains(payloadStr, "top-secret-management-key") || strings.Contains(payloadStr, "secret-codex-key") || strings.Contains(payloadStr, "secret-gemini-key") {
		t.Fatalf("leaked secret credentials in scalar response: %s", payloadStr)
	}

	var res struct {
		Scalars       management.ConfigScalarsDTO `json:"scalars"`
		SupportedKeys []string                    `json:"supported_keys"`
	}
	if err := json.Unmarshal(payload, &res); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	if res.Scalars.ProxyURL != "http://proxy:8080" {
		t.Errorf("expected proxy_url http://proxy:8080, got %s", res.Scalars.ProxyURL)
	}
	if res.Scalars.RoutingStrategy != "fill-first" {
		t.Errorf("expected routing_strategy fill-first, got %s", res.Scalars.RoutingStrategy)
	}
	if !res.Scalars.RequestLog {
		t.Errorf("expected request_log true")
	}
	if len(res.SupportedKeys) == 0 {
		t.Errorf("expected non-empty supported_keys")
	}
}

func TestManagementConfigPutScalarValidation(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{}
	client, baseURL, _ := startDashboardTestServer(t, fixture.serve)

	// Valid boolean
	resp, payload := doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/config/debug", `{"value":true}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("debug status = %d body %s", resp.StatusCode, payload)
	}

	// Valid int
	resp, payload = doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/config/request_retry", `{"value":5}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("request_retry status = %d body %s", resp.StatusCode, payload)
	}

	// Valid routing strategy
	resp, payload = doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/config/routing_strategy", `{"value":"round-robin"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("routing_strategy status = %d body %s", resp.StatusCode, payload)
	}

	// Invalid type: string for boolean
	resp, _ = doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/config/debug", `{"value":"true"}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 for string boolean, got %d", resp.StatusCode)
	}

	// Invalid type: negative int
	resp, _ = doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/config/request_retry", `{"value":-1}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 for negative int, got %d", resp.StatusCode)
	}

	// Invalid routing strategy
	resp, _ = doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/config/routing_strategy", `{"value":"invalid-strategy"}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 for invalid strategy, got %d", resp.StatusCode)
	}

	// Unknown key
	resp, _ = doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/config/unknown_key", `{"value":123}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 for unknown key, got %d", resp.StatusCode)
	}
}

func TestManagementConfigPutScalarHonoursProviderWriteGate(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{}
	var handler *Handler
	client, baseURL, _ := startDashboardTestServer(t, fixture.serve, func(h *Handler) {
		handler = h
	})

	handler.providerWrites.permits <- struct{}{}
	previousTimeout := handler.providerWrites.acquireTimeout
	handler.providerWrites.acquireTimeout = 50 * time.Millisecond
	t.Cleanup(func() {
		handler.providerWrites.acquireTimeout = previousTimeout
		<-handler.providerWrites.permits
	})

	resp, payload := doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/config/debug", `{"value":true}`)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("a refused config write must answer 503, got %d body %s", resp.StatusCode, payload)
	}
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(payload, &body)
	if body.Code != providerWriteBusyCode {
		t.Fatalf("refusal must carry code %q, got %q (%s)", providerWriteBusyCode, body.Code, payload)
	}

	if writes, _ := fixture.recordedWrites(); len(writes) != 0 {
		t.Fatalf("a refused scalar write reached CPA: %v", writes)
	}
}

func TestManagementConfigSourceGetAndPut(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{}
	client, baseURL, _ := startDashboardTestServer(t, fixture.serve)

	// 1. GET source is served to the authenticated session with no step-up grant.
	// This is the deliberate policy: the management key is the console's only
	// credential, so the session that reaches this route already carries the
	// authority the removed reveal grant re-checked. The reveal is still audited
	// fail-closed server-side.
	resp, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/config/source")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with an authenticated session, got %d body %s", resp.StatusCode, payload)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("raw source must not be cacheable, got Cache-Control %q", resp.Header.Get("Cache-Control"))
	}
	var srcRes struct {
		YAML      string `json:"yaml"`
		SizeBytes int    `json:"size_bytes"`
		Revision  string `json:"revision"`
	}
	if err := json.Unmarshal(payload, &srcRes); err != nil {
		t.Fatalf("decode source response: %v", err)
	}
	if srcRes.Revision == "" || srcRes.YAML == "" {
		t.Fatalf("source response missing yaml or revision: %s", payload)
	}

	// 2. The removed grant endpoint is gone rather than silently ignoring input.
	resp, _ = doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/config/source/grant", `{"password":"management-secret-value"}`)
	if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected the grant endpoint to be removed, got %d", resp.StatusCode)
	}

	// 2b. The remaining boundary is the session, and it is still enforced. The raw
	// source route is covered by the unauthenticated-routes test
	// (TestUnauthenticatedRoutesAreRejected), which now includes it: dropping
	// step-up auth must not have opened the source to anyone who can reach the port.

	// 3. PUT source without revision must return 400 missing_revision
	putNoRev, _ := json.Marshal(map[string]string{"yaml": `host: 0.0.0.0
`})
	resp, payload = doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/config/source", string(putNoRev))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing revision, got %d body %s", resp.StatusCode, payload)
	}

	// 6. PUT source with outdated revision must return 409 config_conflict
	putStale, _ := json.Marshal(map[string]string{"yaml": `host: 0.0.0.0
`, "revision": "outdated-sha256-hex"})
	resp, payload = doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/config/source", string(putStale))
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 config_conflict, got %d body %s", resp.StatusCode, payload)
	}
	var conflictObj map[string]any
	_ = json.Unmarshal(payload, &conflictObj)
	if conflictObj["code"] != "config_conflict" || conflictObj["current_revision"] != srcRes.Revision {
		t.Fatalf("unexpected conflict payload: %#v", conflictObj)
	}

	// 7. PUT source with invalid YAML syntax returns 400 yaml_syntax_error with line & col
	putBadSyntax, _ := json.Marshal(map[string]string{"yaml": `bad: [unclosed
`, "revision": srcRes.Revision})
	resp, payload = doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/config/source", string(putBadSyntax))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for syntax error, got %d body %s", resp.StatusCode, payload)
	}
	var synObj map[string]any
	_ = json.Unmarshal(payload, &synObj)
	if synObj["code"] != "yaml_syntax_error" {
		t.Fatalf("expected yaml_syntax_error, got %#v", synObj)
	}

	// 8. PUT source with matching revision succeeds and returns new revision
	// The document is the managed steady state, so the source save is the only write
	// here; a document that omits the managed section is owned by
	// management_plugin_source_test.go.
	newYAML := `server:
    host: 0.0.0.0
    port: 8317
observability:
    logs:
        debug: true
` + configFixtureManagedPlugins
	putGood, _ := json.Marshal(map[string]string{"yaml": newYAML, "revision": srcRes.Revision})
	resp, payload = doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/config/source", string(putGood))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put source with valid revision failed: %d body %s", resp.StatusCode, payload)
	}
	var putRes struct {
		Status   string `json:"status"`
		Revision string `json:"revision"`
		YAML     string `json:"yaml"`
	}
	_ = json.Unmarshal(payload, &putRes)
	if putRes.Status != "ok" || putRes.Revision == "" || putRes.Revision == srcRes.Revision {
		t.Fatalf("expected new revision, got %#v", putRes)
	}
	// The answer is CPA's rendering of what it stored, which is what the next
	// save is compared against: the submitted text is not assumed to survive.
	resp, payload = getJSON(t, client, baseURL+"/omc/api/v1/management/config/source")
	_ = json.Unmarshal(payload, &srcRes)
	if resp.StatusCode != http.StatusOK || srcRes.Revision != putRes.Revision || srcRes.YAML != putRes.YAML {
		t.Fatalf("saved revision %q does not match the stored one %q", putRes.Revision, srcRes.Revision)
	}
	writes, bodies := fixture.recordedWrites()
	// The client secret-key sentinel is not involved, so the operator's text
	// reaches CPA's v8 source endpoint unchanged.
	if len(writes) != 1 || writes[0] != "PUT /config.yaml" || bodies[0] != newYAML {
		t.Fatalf("writes = %v, bodies = %q", writes, bodies)
	}
}

// CPA refuses a document it would partly ignore (a legacy field name, a wrong
// type); the console reports CPA's reason instead of a generic failure.
func TestManagementConfigSourcePutReportsCPARejection(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{rejectWrites: true}
	client, baseURL, _ := startDashboardTestServer(t, fixture.serve)
	_, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/config/source")
	var source struct {
		Revision string `json:"revision"`
	}
	_ = json.Unmarshal(payload, &source)
	body, _ := json.Marshal(map[string]string{"yaml": "debug: true\n", "revision": source.Revision})
	resp, payload := doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/config/source", string(body))
	var refusal map[string]any
	_ = json.Unmarshal(payload, &refusal)
	if resp.StatusCode != http.StatusUnprocessableEntity || refusal["code"] != "config_rejected" || !strings.Contains(fmt.Sprint(refusal["error"]), "observability.logs.debug") || !strings.Contains(fmt.Sprint(refusal["reason"]), "observability.logs.debug") {
		t.Fatalf("status = %d body %s", resp.StatusCode, payload)
	}
}

func TestManagementConfigPatchSendsOnlyTheChangedSettings(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{}
	client, baseURL, _ := startDashboardTestServerStoring(t, configFixtureYAML, fixture.serve)
	_, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/config")
	var loaded struct {
		Revision     string `json:"revision"`
		SafeYAML     string `json:"safe_yaml"`
		StoredLayout string `json:"stored_layout"`
	}
	if err := json.Unmarshal(payload, &loaded); err != nil {
		t.Fatal(err)
	}
	if loaded.StoredLayout != "v8" || strings.Contains(loaded.SafeYAML, "top-secret-management-key") {
		t.Fatalf("loaded = %#v", loaded)
	}
	patch := func(body map[string]any) (*http.Response, []byte) {
		encoded, _ := json.Marshal(body)
		return doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/management/config", string(encoded))
	}

	// Nothing to save and no revision are both refused before CPA is called.
	if resp, _ := patch(map[string]any{"revision": loaded.Revision, "changes": []any{}}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty change set: %d", resp.StatusCode)
	}
	if resp, _ := patch(map[string]any{"changes": []any{map[string]any{"path": []string{"observability", "logs", "debug"}, "value": true}}}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing revision: %d", resp.StatusCode)
	}
	if resp, _ := patch(map[string]any{"revision": "stale", "changes": []any{map[string]any{"path": []string{"observability", "logs", "debug"}, "value": true}}}); resp.StatusCode != http.StatusConflict {
		t.Fatalf("stale revision: %d", resp.StatusCode)
	}
	if writes, _ := fixture.recordedWrites(); len(writes) != 0 {
		t.Fatalf("refused saves reached CPA: %v", writes)
	}

	resp, payload := patch(map[string]any{"revision": loaded.Revision, "changes": []any{
		map[string]any{"path": []string{"observability", "logs", "debug"}, "value": true},
		// A masked secret the operator did not change is put back, not sent masked.
		map[string]any{"path": []string{"management", "secret-key"}, "value": configyaml.UnchangedSentinel},
		map[string]any{"path": []string{"requests", "proxy-url"}, "remove": true},
	}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch status = %d body %s", resp.StatusCode, payload)
	}
	var saved struct {
		Revision string `json:"revision"`
		SafeYAML string `json:"safe_yaml"`
	}
	_ = json.Unmarshal(payload, &saved)
	if saved.Revision == "" || saved.Revision == loaded.Revision || strings.Contains(saved.SafeYAML, "top-secret-management-key") {
		t.Fatalf("saved = %#v", saved)
	}
	writes, bodies := fixture.recordedWrites()
	if strings.Join(writes, "|") != "PATCH /config|DELETE /config/requests/proxy-url" {
		t.Fatalf("writes = %v", writes)
	}
	if bodies[0] != `{"management":{"secret-key":"top-secret-management-key"},"observability":{"logs":{"debug":true}}}` {
		t.Fatalf("PATCH body = %s", bodies[0])
	}
}

func TestManagementConfigCannotRotateTheDeploymentOwnedKey(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{}
	client, baseURL, _ := startDashboardTestServerStoring(t, configFixtureYAML, fixture.serve)

	_, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/config")
	var loaded struct {
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(payload, &loaded); err != nil {
		t.Fatal(err)
	}
	patch, _ := json.Marshal(map[string]any{
		"revision": loaded.Revision,
		"changes": []any{map[string]any{
			"path":  []string{"management", "secret-key"},
			"value": "replacement-management-key",
		}},
	})
	resp, payload := doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/management/config", string(patch))
	var refusal map[string]any
	_ = json.Unmarshal(payload, &refusal)
	if resp.StatusCode != http.StatusConflict || refusal["code"] != "management_key_environment_owned" {
		t.Fatalf("patch status = %d body %s", resp.StatusCode, payload)
	}
	if writes, _ := fixture.recordedWrites(); len(writes) != 0 {
		t.Fatalf("a refused key rotation reached CPA: %v", writes)
	}

	source, _ := json.Marshal(map[string]string{
		"revision": loaded.Revision,
		"yaml":     strings.Replace(configFixtureYAML, "top-secret-management-key", "replacement-management-key", 1),
	})
	resp, payload = doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/config/source", string(source))
	refusal = nil
	_ = json.Unmarshal(payload, &refusal)
	if resp.StatusCode != http.StatusConflict || refusal["code"] != "management_key_environment_owned" {
		t.Fatalf("source status = %d body %s", resp.StatusCode, payload)
	}
	if writes, _ := fixture.recordedWrites(); len(writes) != 0 {
		t.Fatalf("a refused source rotation reached CPA: %v", writes)
	}
}

func TestManagementConfigPatchReportsCPARejection(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{rejectWrites: true}
	client, baseURL, _ := startDashboardTestServer(t, fixture.serve)
	_, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/config")
	var loaded struct {
		Revision string `json:"revision"`
	}
	_ = json.Unmarshal(payload, &loaded)
	body, _ := json.Marshal(map[string]any{"revision": loaded.Revision, "changes": []any{map[string]any{"path": []string{"debug"}, "value": true}}})
	resp, payload := doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/management/config", string(body))
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(payload), "config_rejected") {
		t.Fatalf("status = %d body %s", resp.StatusCode, payload)
	}
}

// CPA's reason can quote the value it refused, and a save puts the stored
// secrets back into what it sends; the reason reaches the console without them.
func TestManagementConfigPatchRejectionDoesNotEchoRestoredSecrets(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{rejectWrites: true, rejectMessage: `management.secret-key: "top-secret-management-key" is too short`}
	client, baseURL, _ := startDashboardTestServerStoring(t, configFixtureYAML, fixture.serve)
	_, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/config")
	var loaded struct {
		Revision string `json:"revision"`
	}
	_ = json.Unmarshal(payload, &loaded)
	body, _ := json.Marshal(map[string]any{"revision": loaded.Revision, "changes": []any{
		map[string]any{"path": []string{"management", "secret-key"}, "value": configyaml.UnchangedSentinel},
	}})
	resp, payload := doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/management/config", string(body))
	if resp.StatusCode != http.StatusUnprocessableEntity || strings.Contains(string(payload), "top-secret-management-key") || !strings.Contains(string(payload), "management.secret-key") {
		t.Fatalf("status = %d body %s", resp.StatusCode, payload)
	}
}

// The first v8 write converts a legacy file irreversibly, so the file as it was
// is kept, encrypted, before anything is sent, and can be read back.
func TestManagementConfigFirstSaveKeepsTheLegacyFile(t *testing.T) {
	t.Parallel()
	legacy := "# operator notes\nport: 8317\ndebug: false\nremote-management:\n  secret-key: legacy-secret\n"
	fixture := &configFixtureCPA{}
	client, baseURL, repo := startDashboardTestServerStoring(t, legacy, fixture.serve)

	_, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/config")
	var loaded struct {
		Revision     string `json:"revision"`
		StoredLayout string `json:"stored_layout"`
	}
	_ = json.Unmarshal(payload, &loaded)
	if loaded.StoredLayout != "legacy" {
		t.Fatalf("stored_layout = %q", loaded.StoredLayout)
	}
	_, payload = getJSON(t, client, baseURL+"/omc/api/v1/management/config/backups")
	if !strings.Contains(string(payload), `"backups":[]`) {
		t.Fatalf("backups before the first save = %s", payload)
	}

	body, _ := json.Marshal(map[string]any{"revision": loaded.Revision, "changes": []any{map[string]any{"path": []string{"observability", "logs", "debug"}, "value": true}}})
	if resp, payload := doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/management/config", string(body)); resp.StatusCode != http.StatusOK {
		t.Fatalf("patch status = %d body %s", resp.StatusCode, payload)
	}

	_, payload = getJSON(t, client, baseURL+"/omc/api/v1/management/config/backups")
	var listed struct {
		Backups []struct {
			ID        int64 `json:"id"`
			SizeBytes int64 `json:"size_bytes"`
		} `json:"backups"`
	}
	_ = json.Unmarshal(payload, &listed)
	if len(listed.Backups) != 1 || listed.Backups[0].SizeBytes != int64(len(legacy)) || strings.Contains(string(payload), "legacy-secret") || strings.Contains(string(payload), "gateway_url") {
		t.Fatalf("backups = %s", payload)
	}
	_, payload = getJSON(t, client, fmt.Sprintf("%s/omc/api/v1/management/config/backups/%d", baseURL, listed.Backups[0].ID))
	var kept struct {
		YAML string `json:"yaml"`
	}
	_ = json.Unmarshal(payload, &kept)
	if kept.YAML != legacy {
		t.Fatalf("kept document = %q", kept.YAML)
	}
	if resp, _ := getJSON(t, client, baseURL+"/omc/api/v1/management/config/backups/999"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing backup status = %d", resp.StatusCode)
	}
	// Revealing a kept file is audited fail-closed: without the audit row the
	// document is not served.
	if _, err := repo.SQL().Exec("DROP TABLE audit_events"); err != nil {
		t.Fatal(err)
	}
	resp, payload := getJSON(t, client, fmt.Sprintf("%s/omc/api/v1/management/config/backups/%d", baseURL, listed.Backups[0].ID))
	if resp.StatusCode != http.StatusInternalServerError || strings.Contains(string(payload), "legacy-secret") {
		t.Fatalf("reveal without audit = %d body %s", resp.StatusCode, payload)
	}
}

func TestManagementConfigSourcePutRejectsOversizedBody(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{}
	client, baseURL, _ := startDashboardTestServer(t, fixture.serve)
	for _, tc := range []struct {
		name string
		size int
	}{
		{name: "exceeds yaml limit", size: management.CONFIG_YAML_LIMIT + 1},
		{name: "exceeds request body limit", size: managementConfigSourceBodyLimit + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			oversized := strings.Repeat("a", tc.size)
			resp, payload := doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/config/source",
				`{"yaml":"`+oversized+`","revision":"some-revision"}`)
			if resp.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(string(payload), requestTooLargeCode) {
				t.Fatalf("oversized source body must be refused with 413 request_too_large, got %d body %s", resp.StatusCode, payload)
			}
		})
	}

	t.Run("config patch enforces CONFIG_YAML_LIMIT", func(t *testing.T) {
		oversizedPatch := `{"revision":"some-revision","changes":[{"path":["access","api-keys"],"value":["` + strings.Repeat("k", management.CONFIG_YAML_LIMIT+64) + `"]}]}`
		resp, payload := doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/management/config", oversizedPatch)
		if resp.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(string(payload), requestTooLargeCode) {
			t.Fatalf("oversized patch body must be refused with 413 request_too_large, got %d body %s", resp.StatusCode, payload)
		}
	})
}

// A restore that cannot prove which stored entry a hidden value belongs to must
// be refused before anything is written upstream, so a reordered list can never
// publish one entry's secret onto another entry.
func TestManagementConfigSourcePutRefusesUnprovableSequenceRestore(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{}
	fixture.yamlData = `servers:
  - name: alpha
    tls:
      key: key-for-alpha
  - name: beta
    tls:
      key: key-for-beta
config-version: 8
`
	client, baseURL, _ := startDashboardTestServer(t, fixture.serve)

	// The console edits the safe view from GET /config, which masks the keys.
	resp, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/config")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("config GET failed: %d body %s", resp.StatusCode, payload)
	}
	var configRes struct {
		SafeYAML string `json:"safe_yaml"`
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(payload, &configRes); err != nil {
		t.Fatalf("decode config response: %v", err)
	}
	if strings.Contains(configRes.SafeYAML, "key-for-alpha") || strings.Contains(configRes.SafeYAML, "key-for-beta") {
		t.Fatalf("safe view leaked a stored key: %s", configRes.SafeYAML)
	}

	// The operator swaps the two entries while both still carry the sentinel.
	swapped := strings.ReplaceAll(configRes.SafeYAML, "name: alpha", "name: __PLACEHOLDER__")
	swapped = strings.ReplaceAll(swapped, "name: beta", "name: alpha")
	swapped = strings.ReplaceAll(swapped, "name: __PLACEHOLDER__", "name: beta")
	if !strings.Contains(swapped, configyaml.UnchangedSentinel) {
		t.Fatalf("safe view did not mask the keys: %s", swapped)
	}
	body, _ := json.Marshal(map[string]string{"yaml": swapped, "revision": configRes.Revision})

	resp, payload = doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/config/source", string(body))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for an unprovable entry restore, got %d body %s", resp.StatusCode, payload)
	}

	_, bodies := fixture.recordedWrites()
	for _, written := range bodies {
		if strings.Contains(written, "key-for-alpha") || strings.Contains(written, "key-for-beta") {
			t.Fatalf("refused save still wrote stored keys upstream: %s", written)
		}
	}
}

func TestManagementConfigSaveAuditFailure(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"changes", "source"} {
		for _, outcome := range []string{"attempt", "success"} {
			t.Run(mode+"/"+outcome, func(t *testing.T) {
				fixture := &configFixtureCPA{}
				client, baseURL, repo := startDashboardTestServer(t, fixture.serve)
				// Refuse only the selected audit phase so the success case reaches CPA.
				_, err := repo.SQL().Exec(`CREATE TRIGGER reject_config_audit BEFORE INSERT ON audit_events
					WHEN NEW.action = 'config.save_` + mode + `' AND NEW.result = '` + outcome + `'
					BEGIN SELECT RAISE(FAIL, 'audit unavailable'); END`)
				if err != nil {
					t.Fatal(err)
				}
				method, path, baselineKey := http.MethodPatch, "/management/config", "safe_yaml"
				body := map[string]any{
					"revision": configyaml.ComputeRevision(configFixtureYAML),
					"changes":  []management.ConfigChange{{Path: []string{"observability", "logs", "debug"}, Value: true}},
				}
				if mode == "source" {
					method, path, baselineKey = http.MethodPut, "/management/config/source", "yaml"
					body = map[string]any{"revision": body["revision"], "yaml": "server:\n  port: 8318\n" + configFixtureManagedPlugins}
				}
				encoded, err := json.Marshal(body)
				if err != nil {
					t.Fatal(err)
				}
				response, payload := doJSON(t, client, method, baseURL+"/omc/api/v1"+path, string(encoded))
				writes, _ := fixture.recordedWrites()
				if outcome == "attempt" {
					if response.StatusCode != http.StatusInternalServerError || len(writes) != 0 {
						t.Fatalf("failed attempt audit: status %d, writes %v, body %s", response.StatusCode, writes, payload)
					}
					return
				}
				if response.StatusCode != http.StatusOK || len(writes) != 1 {
					t.Fatalf("failed success audit: status %d, writes %v, body %s", response.StatusCode, writes, payload)
				}
				var saved map[string]any
				if err := json.Unmarshal(payload, &saved); err != nil {
					t.Fatal(err)
				}
				fixture.mu.Lock()
				storedYAML := fixture.yamlData
				fixture.mu.Unlock()
				wantBaseline := storedYAML
				if mode == "changes" {
					wantBaseline, err = configyaml.SanitizeSafeYAML(storedYAML)
					if err != nil {
						t.Fatal(err)
					}
				}
				wantRevision := configyaml.ComputeRevision(storedYAML)
				if saved["status"] != "ok" || saved["revision"] != wantRevision || saved[baselineKey] != wantBaseline || response.Header.Get("ETag") != fmt.Sprintf("%q", wantRevision) {
					t.Fatalf("saved baseline mismatch: body %s, ETag %q", payload, response.Header.Get("ETag"))
				}
			})
		}
	}
}

func TestManagementConfigPatchModelsCatalogRefreshesProvenance(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{
		yamlData: configFixtureYAML,
	}
	var handler *Handler
	client, baseURL, _ := startDashboardTestServer(t, fixture.serve, func(h *Handler) {
		handler = h
	})

	// Drain any startup signal so the assertion reflects only this config save.
	select {
	case <-handler.modelSquareRefreshSignal():
	default:
	}

	catalogURL := "https://mirror.example.test/models.json?ref=main"
	codexPath := "/etc/cpa/codex_client_models.json"
	body, err := json.Marshal(map[string]any{
		"revision": configyaml.ComputeRevision(configFixtureYAML),
		"changes": []management.ConfigChange{
			{
				Path: []string{"models"},
				Value: map[string]any{
					"catalog":       catalogURL,
					"codex-catalog": codexPath,
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	resp, payload := doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/management/config", string(body))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch models catalog failed: %d body %s", resp.StatusCode, payload)
	}

	writes, bodies := fixture.recordedWrites()
	if len(writes) != 1 || writes[0] != "PUT /config/models" {
		t.Fatalf("expected single PUT /config/models write, got %v (bodies=%v)", writes, bodies)
	}
	var sent map[string]string
	if err := json.Unmarshal([]byte(bodies[0]), &sent); err != nil {
		t.Fatalf("decode upstream models payload %q: %v", bodies[0], err)
	}
	if sent["catalog"] != catalogURL || sent["codex-catalog"] != codexPath {
		t.Fatalf("upstream models payload = %v, want catalog=%q codex-catalog=%q", sent, catalogURL, codexPath)
	}

	select {
	case <-handler.modelSquareRefreshSignal():
	default:
		t.Fatalf("expected config save to queue a Model Square provenance refresh")
	}

	// Safe YAML projection must preserve catalog URLs (including query params) and local paths verbatim.
	fixture.mu.Lock()
	fixture.yamlData = configFixtureYAML + fmt.Sprintf("models:\n    catalog: %s\n    codex-catalog: %s\n", catalogURL, codexPath)
	fixture.mu.Unlock()

	resp, payload = getJSON(t, client, baseURL+"/omc/api/v1/management/config")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("config GET failed: %d body %s", resp.StatusCode, payload)
	}
	var configRes struct {
		SafeYAML string `json:"safe_yaml"`
	}
	if err := json.Unmarshal(payload, &configRes); err != nil {
		t.Fatalf("decode config GET: %v", err)
	}
	if !strings.Contains(configRes.SafeYAML, catalogURL) || !strings.Contains(configRes.SafeYAML, codexPath) {
		t.Fatalf("safe_yaml altered model catalog sources:\n%s", configRes.SafeYAML)
	}
}

func TestGitHubTokenManageAndAudit(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{}
	var handler *Handler
	client, baseURL, repo := startDashboardTestServer(t, fixture.serve, func(h *Handler) { handler = h })
	endpoint := baseURL + "/omc/api/v1/management/github-token"

	// Initial state: not configured.
	resp, payload := getJSON(t, client, endpoint)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET github-token = %d %s", resp.StatusCode, payload)
	}
	var initial GitHubTokenStatusDTO
	if err := json.Unmarshal(payload, &initial); err != nil {
		t.Fatal(err)
	}
	if initial.Configured || initial.MaskedToken != "" || initial.CPARevision == "" {
		t.Fatalf("initial status = %+v", initial)
	}

	// Reject whitespace in token.
	badResp, _ := doJSON(t, client, http.MethodPut, endpoint, mustJSON(map[string]any{
		"token": "ghp_bad token", "cpa_revision": initial.CPARevision,
	}))
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("whitespace token status = %d, want 400", badResp.StatusCode)
	}

	// Save a valid token: writes server.github-token, never returns raw token, invalidates releaseToken cache.
	secret := "ghp_fixturetokenvalue1234567890abcd"
	// Prime cache with empty answer before save.
	if got := handler.ReleaseToken(t.Context()); got != "" {
		t.Fatalf("initial cached token = %q, want empty", got)
	}
	saveResp, savePayload := doJSON(t, client, http.MethodPut, endpoint, mustJSON(map[string]any{
		"token": secret, "cpa_revision": initial.CPARevision,
	}))
	if saveResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT github-token = %d %s", saveResp.StatusCode, savePayload)
	}
	if strings.Contains(string(savePayload), secret) {
		t.Fatalf("PUT github-token leaked raw secret: %s", savePayload)
	}
	var saved GitHubTokenStatusDTO
	if err := json.Unmarshal(savePayload, &saved); err != nil {
		t.Fatal(err)
	}
	if !saved.Configured || saved.MaskedToken == "" || saved.CPARevision == "" || saved.CPARevision == initial.CPARevision {
		t.Fatalf("saved status = %+v", saved)
	}
	// Cache must have been invalidated immediately without waiting for TTL.
	if got := handler.ReleaseToken(t.Context()); got != secret {
		t.Fatalf("ReleaseToken after save = %q, want saved token", got)
	}

	// Stale revision must be refused with 409 config_conflict.
	conflictResp, conflictPayload := doJSON(t, client, http.MethodPut, endpoint, mustJSON(map[string]any{
		"token": "ghp_other_token_1234567890", "cpa_revision": initial.CPARevision,
	}))
	if conflictResp.StatusCode != http.StatusConflict || !strings.Contains(string(conflictPayload), "config_conflict") {
		t.Fatalf("stale revision = %d %s", conflictResp.StatusCode, conflictPayload)
	}

	// Clear token with empty string.
	clearResp, clearPayload := doJSON(t, client, http.MethodPut, endpoint, mustJSON(map[string]any{
		"token": "", "cpa_revision": saved.CPARevision,
	}))
	if clearResp.StatusCode != http.StatusOK {
		t.Fatalf("clear github-token = %d %s", clearResp.StatusCode, clearPayload)
	}
	var cleared GitHubTokenStatusDTO
	if err := json.Unmarshal(clearPayload, &cleared); err != nil {
		t.Fatal(err)
	}
	if cleared.Configured || cleared.MaskedToken != "" {
		t.Fatalf("cleared status = %+v", cleared)
	}
	if got := handler.ReleaseToken(t.Context()); got != "" {
		t.Fatalf("ReleaseToken after clear = %q, want empty", got)
	}

	// Audit trail recorded save and clear without leaking secret material.
	var auditCount int
	if err := repo.SQL().QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action IN ('github_token.save','github_token.clear') AND result='success'`).Scan(&auditCount); err != nil || auditCount != 2 {
		t.Fatalf("audit count = %d, err = %v", auditCount, err)
	}
	var leaked int
	if err := repo.SQL().QueryRow(`SELECT COUNT(*) FROM audit_events WHERE details_json LIKE ?`, "%"+secret+"%").Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("secret leaked into audit_events: %d %v", leaked, err)
	}
}

func TestGitHubTokenTestProbe(t *testing.T) {
	t.Parallel()
	githubStub := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/rate_limit" {
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		switch request.Header.Get("Authorization") {
		case "":
			_, _ = writer.Write([]byte(`{"resources":{"core":{"limit":60,"remaining":58,"used":2,"reset":1700003600}}}`))
		case "Bearer ghp_saved_token_1234567890":
			_, _ = writer.Write([]byte(`{"resources":{"core":{"limit":5000,"remaining":4995,"used":5,"reset":1700003600}}}`))
		case "Bearer ghp_draft_token_1234567890":
			_, _ = writer.Write([]byte(`{"resources":{"core":{"limit":5000,"remaining":4800,"used":200,"reset":1700003600}}}`))
		case "Bearer ghp_exhausted_token_1234567890":
			_, _ = writer.Write([]byte(`{"resources":{"core":{"limit":5000,"remaining":0,"used":5000,"reset":1700003600}}}`))
		default:
			writer.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer githubStub.Close()

	fixture := &configFixtureCPA{}
	client, baseURL, _ := startDashboardTestServer(t, fixture.serve, func(h *Handler) {
		h.githubRateLimitURL = githubStub.URL
	})
	testURL := baseURL + "/omc/api/v1/management/github-token/test"

	// Unconfigured -> anonymous quota.
	resp, payload := doJSON(t, client, http.MethodPost, testURL, `{}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("anonymous test = %d %s", resp.StatusCode, payload)
	}
	var anon GitHubTokenTestResponseDTO
	if err := json.Unmarshal(payload, &anon); err != nil || anon.Status != "anonymous" || anon.Authenticated || anon.Limit != 60 || anon.Remaining != 58 {
		t.Fatalf("anonymous probe = %+v %v", anon, err)
	}

	// Candidate draft token tested before saving.
	resp, payload = doJSON(t, client, http.MethodPost, testURL, `{"token":"ghp_draft_token_1234567890"}`)
	if resp.StatusCode != http.StatusOK || strings.Contains(string(payload), "ghp_draft_token_1234567890") {
		t.Fatalf("draft test = %d %s", resp.StatusCode, payload)
	}
	var draft GitHubTokenTestResponseDTO
	if err := json.Unmarshal(payload, &draft); err != nil || draft.Status != "valid" || !draft.Authenticated || draft.Remaining != 4800 {
		t.Fatalf("draft probe = %+v %v", draft, err)
	}

	// Exhausted candidate token preserves `"remaining":0` on the wire so the console shows the zero budget.
	resp, payload = doJSON(t, client, http.MethodPost, testURL, `{"token":"ghp_exhausted_token_1234567890"}`)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(payload), `"remaining":0`) {
		t.Fatalf("exhausted probe = %d %s, want 200 with remaining:0", resp.StatusCode, payload)
	}
	var exhausted GitHubTokenTestResponseDTO
	if err := json.Unmarshal(payload, &exhausted); err != nil || exhausted.Status != "valid" || exhausted.Limit != 5000 || exhausted.Remaining != 0 {
		t.Fatalf("exhausted probe parsed = %+v %v", exhausted, err)
	}

	// Invalid candidate returns HTTP 200 with status=invalid (never session 401).
	resp, payload = doJSON(t, client, http.MethodPost, testURL, `{"token":"ghp_revoked"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("invalid token test = %d %s", resp.StatusCode, payload)
	}
	var invalid GitHubTokenTestResponseDTO
	if err := json.Unmarshal(payload, &invalid); err != nil || invalid.Status != "invalid" || invalid.Authenticated {
		t.Fatalf("invalid probe = %+v %v", invalid, err)
	}

	// Save token and verify empty-body test uses CPA's configured token.
	_, initPayload := getJSON(t, client, baseURL+"/omc/api/v1/management/github-token")
	var initStatus GitHubTokenStatusDTO
	_ = json.Unmarshal(initPayload, &initStatus)
	saveResp, _ := doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/github-token", mustJSON(map[string]any{
		"token": "ghp_saved_token_1234567890", "cpa_revision": initStatus.CPARevision,
	}))
	if saveResp.StatusCode != http.StatusOK {
		t.Fatalf("save token = %d", saveResp.StatusCode)
	}
	resp, payload = doJSON(t, client, http.MethodPost, testURL, `{}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("configured probe status = %d %s", resp.StatusCode, payload)
	}
	var configured GitHubTokenTestResponseDTO
	if err := json.Unmarshal(payload, &configured); err != nil || configured.Status != "valid" || configured.Remaining != 4995 {
		t.Fatalf("configured probe = %+v %v", configured, err)
	}
}

func TestGitHubTokenReadbackFailureReportsUnconfirmedAndWakesExchangeRateRefresh(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{failYAMLAfterWrite: true}
	var woken []string
	client, baseURL, _ := startDashboardTestServer(t, fixture.serve, func(h *Handler) {
		h.SetRefreshWaker(func(name string) {
			woken = append(woken, name)
		})
	})

	_, initPayload := getJSON(t, client, baseURL+"/omc/api/v1/management/github-token")
	var initial GitHubTokenStatusDTO
	if err := json.Unmarshal(initPayload, &initial); err != nil {
		t.Fatal(err)
	}
	resp, payload := doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/github-token", mustJSON(map[string]any{
		"token": "ghp_readback_fail_fixture_1234", "cpa_revision": initial.CPARevision,
	}))
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(payload), "github_token_cpa_unconfirmed") {
		t.Fatalf("readback failure = %d %s, want 502 github_token_cpa_unconfirmed", resp.StatusCode, payload)
	}

	// Changing omc_exchange_rate_refresh must immediately wake the exchange_rates worker.
	prefResp, prefPayload := doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/preferences/omc_exchange_rate_refresh", `{"interval_hours":6}`)
	if prefResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT omc_exchange_rate_refresh = %d %s", prefResp.StatusCode, prefPayload)
	}
	if len(woken) != 1 || woken[0] != "exchange_rates" {
		t.Fatalf("woken tasks = %v, want [exchange_rates]", woken)
	}
}

func TestManagementConfigPatchValidatesServerIDAndReturnsCPAReadback(t *testing.T) {
	t.Parallel()
	var currentYAML = "config-version: 8\nserver:\n  server-id: 11111111-1111-4111-8111-111111111111\n  port: 8317\n"
	var writeCount int

	cpaHandler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		path := strings.TrimPrefix(request.URL.Path, "/v8/management")
		switch {
		case request.Method == http.MethodGet && path == "/config.yaml":
			writer.Header().Set("Content-Type", "application/yaml")
			writer.Header().Set("ETag", rawConfigYAMLTag(currentYAML))
			_, _ = writer.Write([]byte(currentYAML))
		case request.Method == http.MethodGet && path == "/config":
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"config-version":8,"server":{"server-id":"11111111-1111-4111-8111-111111111111","port":8317}}`))
		case request.Method == http.MethodPatch && path == "/config":
			writeCount++
			var body struct {
				Server struct {
					ServerID string `json:"server-id"`
				} `json:"server"`
			}
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				writer.WriteHeader(http.StatusBadRequest)
				return
			}
			// Simulate CPA merging PATCH fields and lowercasing server.server-id on write.
			savedID := "11111111-1111-4111-8111-111111111111"
			if strings.TrimSpace(body.Server.ServerID) != "" {
				savedID = strings.ToLower(strings.TrimSpace(body.Server.ServerID))
				currentYAML = fmt.Sprintf("config-version: 8\nserver:\n  server-id: %s\n  port: 8317\n", savedID)
			}
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(fmt.Sprintf(`{"status":"ok","config-version":8,"server-id":%q}`, savedID)))
		default:
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
		}
	})

	client, baseURL, _ := startDashboardTestServerStoring(t, currentYAML, cpaHandler)

	_, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/config")
	var loaded struct {
		Revision string `json:"revision"`
		SafeYAML string `json:"safe_yaml"`
	}
	if err := json.Unmarshal(payload, &loaded); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(loaded.SafeYAML, "11111111-1111-4111-8111-111111111111") {
		t.Fatalf("safe_yaml omitted server.server-id: %s", loaded.SafeYAML)
	}

	// Invalid values and removal are rejected before reaching CPA.
	for _, change := range []map[string]any{
		{"path": []string{"server", "server-id"}, "value": "not-a-uuid"},
		{"path": []string{"server", "server-id"}, "value": "00000000-0000-0000-0000-000000000000"},
		{"path": []string{"server", "server-id"}, "remove": true},
	} {
		patchBody, _ := json.Marshal(map[string]any{"revision": loaded.Revision, "changes": []any{change}})
		resp, body := doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/management/config", string(patchBody))
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "config_invalid_change") {
			t.Fatalf("change %v: status = %d body = %s, want 400 config_invalid_change", change, resp.StatusCode, body)
		}
	}
	if writeCount != 0 {
		t.Fatalf("invalid server.server-id writes reached CPA: count=%d", writeCount)
	}

	// Uppercase valid UUID is accepted and response reflects CPA's lowercased readback.
	validUpper := "20FB88E4-73AB-44DB-B5B5-4E7120BA3368"
	validLower := "20fb88e4-73ab-44db-b5b5-4e7120ba3368"
	patchBody, _ := json.Marshal(map[string]any{
		"revision": loaded.Revision,
		"changes":  []any{map[string]any{"path": []string{"server", "server-id"}, "value": validUpper}},
	})
	resp, body := doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/management/config", string(patchBody))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid server.server-id patch status = %d body = %s", resp.StatusCode, body)
	}
	var saved ManagementConfigPatchResponseDTO
	if err := json.Unmarshal(body, &saved); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(saved.SafeYAML, validLower) || strings.Contains(saved.SafeYAML, validUpper) {
		t.Fatalf("safe_yaml must carry CPA's lowercased readback, got:\n%s", saved.SafeYAML)
	}
}

func TestManagementConfigSourceJSONEscapingHeadroomAndYAMLSizeLimit(t *testing.T) {
	t.Parallel()
	initialYAML := "config-version: 8\nserver:\n  port: 8317\n" + configFixtureManagedPlugins
	var currentYAML = initialYAML

	cpaHandler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		path := strings.TrimPrefix(request.URL.Path, "/v8/management")
		switch {
		case request.Method == http.MethodGet && path == "/config.yaml":
			writer.Header().Set("Content-Type", "application/yaml")
			writer.Header().Set("ETag", rawConfigYAMLTag(currentYAML))
			_, _ = writer.Write([]byte(currentYAML))
		case request.Method == http.MethodGet && path == "/config":
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"config-version":8,"server":{"port":8317}}`))
		case request.Method == http.MethodPut && path == "/config.yaml":
			raw, _ := io.ReadAll(request.Body)
			currentYAML = string(raw)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"status":"ok","config-version":8}`))
		default:
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
		}
	})

	client, baseURL, _ := startDashboardTestServerStoring(t, currentYAML, cpaHandler)

	_, srcPayload := getJSON(t, client, baseURL+"/omc/api/v1/management/config/source")
	var src struct {
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(srcPayload, &src); err != nil {
		t.Fatal(err)
	}

	// Construct a valid YAML document slightly under CONFIG_YAML_LIMIT (~1.85 MiB)
	// whose JSON-escaped request body exceeds 2 MiB because every "\n" and "\""
	// expands to two bytes in JSON.
	line := "  - \"k\"\n" // 8 bytes in YAML, 11 bytes in JSON
	linesNeeded := (1850 * 1024) / len(line)
	var yamlBuilder strings.Builder
	yamlBuilder.WriteString("config-version: 8\nserver:\n  port: 8317\naccess:\n  api-keys:\n")
	for range linesNeeded {
		yamlBuilder.WriteString(line)
	}
	yamlBuilder.WriteString(configFixtureManagedPlugins)
	largeYAML := yamlBuilder.String()
	if len(largeYAML) >= management.CONFIG_YAML_LIMIT {
		t.Fatalf("expected test YAML < CONFIG_YAML_LIMIT, got %d", len(largeYAML))
	}
	putBody, err := json.Marshal(map[string]string{"yaml": largeYAML, "revision": src.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if len(putBody) <= management.CONFIG_YAML_LIMIT {
		t.Fatalf("expected JSON-escaped request body > CONFIG_YAML_LIMIT, got %d", len(putBody))
	}

	resp, body := doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/config/source", string(putBody))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("JSON-escaped valid YAML status = %d body %s, want 200", resp.StatusCode, body)
	}

	// Refresh revision and submit a YAML exceeding CONFIG_YAML_LIMIT (but within
	// managementConfigSourceBodyLimit): must return 413 request_too_large instead of 502.
	var saved struct {
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(body, &saved); err != nil {
		t.Fatal(err)
	}
	tooLargeYAML := "config-version: 8\nserver:\n  port: 8317\n  note: \"" + strings.Repeat("a", management.CONFIG_YAML_LIMIT+128) + "\"\n"
	tooLargeBody, _ := json.Marshal(map[string]string{"yaml": tooLargeYAML, "revision": saved.Revision})
	resp, body = doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/config/source", string(tooLargeBody))
	if resp.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(string(body), requestTooLargeCode) {
		t.Fatalf("oversized YAML status = %d body %s, want 413 request_too_large", resp.StatusCode, body)
	}
}

func TestSavingGitHubTokenResetsReleaseCheckFloor(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{}
	feed := newStubFeed()
	feed.fail["router-for-me/CLIProxyAPI"] = fmt.Errorf("release feed refused the configured GitHub token (server.github-token): status 403")

	client, baseURL, _ := startDashboardTestServer(t, fixture.serve, func(h *Handler) {
		releaseService, err := release.New(release.Options{
			Repository:    h.repo,
			OMCRepository: "WizisCool/oh-my-cpa",
			CPARepository: "router-for-me/CLIProxyAPI",
			Client:        feed,
		})
		if err != nil {
			t.Fatalf("build release service: %v", err)
		}
		h.SetRelease(releaseService)
	})

	checkUpdates := func() SystemCheckUpdatesResponseDTO {
		t.Helper()
		resp, payload := doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/system/check-updates", "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("check-updates = %d %s", resp.StatusCode, payload)
		}
		var out SystemCheckUpdatesResponseDTO
		if err := json.Unmarshal(payload, &out); err != nil {
			t.Fatalf("decode check-updates: %v", err)
		}
		return out
	}

	// First check fails for CPA and arms the 15-minute floor.
	first := checkUpdates()
	if first.ServedFromCache || first.CPAVersion.CheckError == "" {
		t.Fatalf("first check = %+v, want live check with CPA failure", first)
	}

	// Immediate retry stays cached inside the floor.
	second := checkUpdates()
	if !second.ServedFromCache || second.CPAVersion.CheckError == "" {
		t.Fatalf("second check = %+v, want cached failure inside floor", second)
	}

	// Updating server.github-token resets the check floor so the next check hits the feed immediately.
	_, initPayload := getJSON(t, client, baseURL+"/omc/api/v1/management/github-token")
	var initial GitHubTokenStatusDTO
	if err := json.Unmarshal(initPayload, &initial); err != nil {
		t.Fatal(err)
	}
	delete(feed.fail, "router-for-me/CLIProxyAPI")
	saveResp, savePayload := doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/github-token", mustJSON(map[string]any{
		"token": "ghp_fixed_token_1234567890", "cpa_revision": initial.CPARevision,
	}))
	if saveResp.StatusCode != http.StatusOK {
		t.Fatalf("save github token = %d %s", saveResp.StatusCode, savePayload)
	}

	third := checkUpdates()
	if third.ServedFromCache || third.CPAVersion.CheckError != "" || third.CPAVersion.LatestVersion != "v7.3.7" {
		t.Fatalf("post-token-save check = %+v, want live recovery to v7.3.7", third)
	}

	// Subsequent click is throttled again by the re-armed floor.
	fourth := checkUpdates()
	if !fourth.ServedFromCache {
		t.Fatalf("fourth check = %+v, want cached after floor re-armed", fourth)
	}

	if !touchesGitHubTokenPath([]string{"server"}) || !touchesGitHubTokenPath([]string{"server.github-token"}) || touchesGitHubTokenPath([]string{"server.port"}) {
		t.Fatal("touchesGitHubTokenPath must match server-map replacements and exact server.github-token only")
	}
}

func TestManagementConfigPatchAndReadMetaConnectionPool(t *testing.T) {
	t.Parallel()
	fixture := &configFixtureCPA{
		yamlData: configFixtureYAML,
	}
	client, baseURL, _ := startDashboardTestServer(t, fixture.serve)

	body, err := json.Marshal(map[string]any{
		"revision": configyaml.ComputeRevision(configFixtureYAML),
		"changes": []management.ConfigChange{
			{Path: []string{"upstream", "meta", "connection-pool", "enabled"}, Value: true},
			{Path: []string{"upstream", "meta", "connection-pool", "idle-conn-timeout"}, Value: "90s"},
			{Path: []string{"upstream", "meta", "connection-pool", "max-idle-conns-per-host"}, Value: 0},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	resp, payload := doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/management/config", string(body))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch meta connection pool failed: %d body %s", resp.StatusCode, payload)
	}

	writes, bodies := fixture.recordedWrites()
	if len(writes) != 1 || writes[0] != "PATCH /config" {
		t.Fatalf("expected single PATCH /config write, got %v (bodies=%v)", writes, bodies)
	}
	var patch struct {
		Upstream struct {
			Meta struct {
				ConnectionPool struct {
					Enabled             *bool  `json:"enabled"`
					IdleConnTimeout     string `json:"idle-conn-timeout"`
					MaxIdleConnsPerHost *int   `json:"max-idle-conns-per-host"`
				} `json:"connection-pool"`
			} `json:"meta"`
		} `json:"upstream"`
	}
	if err := json.Unmarshal([]byte(bodies[0]), &patch); err != nil {
		t.Fatalf("decode upstream patch %q: %v", bodies[0], err)
	}
	cp := patch.Upstream.Meta.ConnectionPool
	if cp.Enabled == nil || !*cp.Enabled || cp.IdleConnTimeout != "90s" || cp.MaxIdleConnsPerHost == nil || *cp.MaxIdleConnsPerHost != 0 {
		t.Fatalf("unexpected upstream meta connection-pool patch = %+v (raw=%s)", cp, bodies[0])
	}

	fixture.mu.Lock()
	fixture.yamlData = configFixtureYAML + "upstream:\n    meta:\n        connection-pool:\n            enabled: true\n            idle-conn-timeout: 90s\n            max-idle-conns-per-host: 0\n"
	fixture.mu.Unlock()

	resp, payload = getJSON(t, client, baseURL+"/omc/api/v1/management/config")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("config GET failed: %d body %s", resp.StatusCode, payload)
	}
	var configRes struct {
		SafeYAML string `json:"safe_yaml"`
	}
	if err := json.Unmarshal(payload, &configRes); err != nil {
		t.Fatalf("decode config GET: %v", err)
	}
	if !strings.Contains(configRes.SafeYAML, "enabled: true") || !strings.Contains(configRes.SafeYAML, "idle-conn-timeout: 90s") || !strings.Contains(configRes.SafeYAML, "max-idle-conns-per-host: 0") {
		t.Fatalf("safe_yaml did not preserve upstream.meta.connection-pool:\n%s", configRes.SafeYAML)
	}
	if strings.Contains(configRes.SafeYAML, "top-secret-management-key") {
		t.Fatalf("safe_yaml leaked management secret-key")
	}

	// Enabling upstream.meta.connection-pool.enabled from an absent upstream section writes PUT /config/upstream.
	absentFixture := &configFixtureCPA{
		yamlData: configFixtureYAML,
	}
	absentClient, absentBaseURL, _ := startDashboardTestServer(t, absentFixture.serve)
	putBody, err := json.Marshal(map[string]any{
		"revision": configyaml.ComputeRevision(configFixtureYAML),
		"changes": []management.ConfigChange{
			{
				Path: []string{"upstream"},
				Value: map[string]any{
					"meta": map[string]any{
						"connection-pool": map[string]any{
							"enabled": true,
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, payload = doJSON(t, absentClient, http.MethodPatch, absentBaseURL+"/omc/api/v1/management/config", string(putBody))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch new upstream map failed: %d body %s", resp.StatusCode, payload)
	}
	writes, bodies = absentFixture.recordedWrites()
	if len(writes) != 1 || writes[0] != "PUT /config/upstream" {
		t.Fatalf("expected single PUT /config/upstream write, got %v (bodies=%v)", writes, bodies)
	}
	var upstreamPatch struct {
		Meta struct {
			ConnectionPool struct {
				Enabled *bool `json:"enabled"`
			} `json:"connection-pool"`
		} `json:"meta"`
	}
	if err := json.Unmarshal([]byte(bodies[0]), &upstreamPatch); err != nil {
		t.Fatalf("decode upstream PUT payload %q: %v", bodies[0], err)
	}
	if upstreamPatch.Meta.ConnectionPool.Enabled == nil || !*upstreamPatch.Meta.ConnectionPool.Enabled {
		t.Fatalf("expected enabled=true in PUT /config/upstream payload, got %s", bodies[0])
	}
}
