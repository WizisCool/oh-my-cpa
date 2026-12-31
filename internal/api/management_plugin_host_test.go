package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPluginHostRefusesUnparseableScriptOverHTTP(t *testing.T) {
	t.Parallel()
	client, baseURL, _, _ := startPluginTestServer(t)

	response, body := doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/plugin-host/v0/resource/plugins/logger/broken.js", "")
	if response.StatusCode != http.StatusBadGateway || !strings.HasPrefix(response.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("script adaptation refusal: status=%d type=%q body=%s", response.StatusCode, response.Header.Get("Content-Type"), body)
	}
	var refusal map[string]any
	if err := json.Unmarshal(body, &refusal); err != nil {
		t.Fatal(err)
	}
	if len(refusal) != 2 || refusal["code"] != "plugin_adaptation_refused" || refusal["error"] != "plugin page could not be adapted" {
		t.Fatalf("script adaptation refusal body: %s", body)
	}
}

func TestPluginHostServesThePluginPageRebasedOntoTheConsole(t *testing.T) {
	t.Parallel()
	client, baseURL, _, state := startPluginTestServer(t)

	resp, body := doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/plugin-host/v0/resource/plugins/logger/console", "")
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("plugin page: status %d type %q body %s", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	page := string(body)
	// Static browser-fetched asset links are rebased onto the plugin host, while
	// inline JS string literals and non-URL metadata remain intact so runtime
	// route-prefix checks (e.g. startsWith('/v0/management/')) are never corrupted
	// and network calls route through the injected shim.
	for _, want := range []string{
		`href="/omc/api/v1/plugin-host/v0/resource/plugins/logger/app.css"`,
		`<meta name="api" content="/v0/management/logger">`,
		`const API='/v0/management/logger'`,
		`p.startsWith('/v0/management/')`,
		`p.startsWith('/v8/management/')`,
		// A reference to another origin is that origin's, not a path to re-base.
		`"https://cpa.example/v0/management/logger"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("plugin page does not contain %s:\n%s", want, page)
		}
	}
	if strings.Contains(page, `'/omc/api/v1/plugin-host/v0/management/`) || strings.Contains(page, `'/omc/api/v1/plugin-host/v8/management/`) {
		t.Errorf("inline JS string literals were corrupted:\n%s", page)
	}
	// The run-time shim has to be parsed before any script of the page's own.
	shim, script := strings.Index(page, "<script>(function(){var P="), strings.Index(page, "<script>const API")
	if shim < 0 || shim > script || shim < strings.Index(page, "<head>") {
		t.Errorf("shim at %d, page script at %d: the shim must come first, inside the document", shim, script)
	}
	// CPA hands a request's headers to the plugin's handler, and a resource is
	// unauthenticated by contract: the management key must not travel with it.
	if state.resourceAuthorization != "" {
		t.Errorf("resource read carried Authorization %q", state.resourceAuthorization)
	}
	if resp.Header.Get("Set-Cookie") != "" {
		t.Errorf("a plugin set a cookie on the console's origin: %q", resp.Header.Get("Set-Cookie"))
	}
	// Hosted HTML sends same-origin Referer so navigation/form fallback owner binding works,
	// while non-HTML assets retain the global no-referrer policy.
	if got := resp.Header.Get("Referrer-Policy"); got != "same-origin" {
		t.Errorf("hosted HTML Referrer-Policy = %q, want same-origin", got)
	}

	jsResp, jsBody := doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/plugin-host/v0/resource/plugins/logger/console.js", "")
	if jsResp.StatusCode != http.StatusOK {
		t.Fatalf("hosted JS status = %d body=%s", jsResp.StatusCode, jsBody)
	}
	if wantJS := `import '/omc/api/v1/plugin-host/v0/resource/plugins/logger/chunk.js';const isV0=p=>p.startsWith('/v0/management/');const selfPath=location._omcPath;`; string(jsBody) != wantJS {
		t.Errorf("hosted JS = %s, want %s", jsBody, wantJS)
	}
	if !strings.Contains(jsResp.Header.Get("Vary"), "Sec-Fetch-Dest") {
		t.Errorf("hosted JS Vary = %q, want Sec-Fetch-Dest", jsResp.Header.Get("Vary"))
	}

	// Worker script requests receive the runtime shim so fetch/XHR/importScripts
	// stay inside the plugin host without mutating ordinary JS string literals.
	workerReq, _ := http.NewRequest(http.MethodGet, baseURL+"/omc/api/v1/plugin-host/v0/resource/plugins/logger/console.js", nil)
	workerReq.Header.Set("Sec-Fetch-Dest", "worker")
	workerResp, err := client.Do(workerReq)
	if err != nil {
		t.Fatal(err)
	}
	workerBody, _ := io.ReadAll(workerResp.Body)
	workerResp.Body.Close()
	if workerResp.StatusCode != http.StatusOK || !strings.HasPrefix(string(workerBody), `(function(){var P="/omc/api/v1/plugin-host";`) || !strings.HasSuffix(string(workerBody), `import '/omc/api/v1/plugin-host/v0/resource/plugins/logger/chunk.js';const isV0=p=>p.startsWith('/v0/management/');const selfPath=location._omcPath;`) {
		t.Errorf("hosted worker JS = status %d body=%s", workerResp.StatusCode, workerBody)
	}

	// Directive prologue preservation: semicolon-terminated, semicolonless, and
	// trailing-line-comment `"use strict"` directives stay at the top and terminate
	// cleanly on a new line before the shim IIFE's leading semicolon.
	strictWorker := string(prependPluginWorkerShim([]byte("\"use strict\";\npostMessage(1);"), "/omc/api/v1/plugin-host"))
	if !strings.HasPrefix(strictWorker, "\"use strict\";\n;(function(){var P=\"/omc/api/v1/plugin-host\";") || !strings.HasSuffix(strictWorker, "\npostMessage(1);") {
		t.Errorf("strict worker prologue was not preserved: %s", strictWorker)
	}
	semicolonlessStrict := string(prependPluginWorkerShim([]byte("\"use strict\"\npostMessage(1);"), "/omc/api/v1/plugin-host"))
	if !strings.HasPrefix(semicolonlessStrict, "\"use strict\"\n;(function(){var P=\"/omc/api/v1/plugin-host\";") || !strings.HasSuffix(semicolonlessStrict, "\npostMessage(1);") {
		t.Errorf("semicolonless strict worker prologue lacked statement separator: %s", semicolonlessStrict)
	}
	for _, tc := range []struct {
		name   string
		source string
		prefix string
		suffix string
	}{
		{
			name:   "trailing line comment with newline",
			source: "\"use strict\" // comment\npostMessage(1);",
			prefix: "\"use strict\" // comment\n;(function(){var P=\"/omc/api/v1/plugin-host\";",
			suffix: "\npostMessage(1);",
		},
		{
			name:   "trailing line comment at EOF without newline",
			source: "\"use strict\" // comment",
			prefix: "\"use strict\" // comment\n;(function(){var P=\"/omc/api/v1/plugin-host\";",
			suffix: "\n",
		},
		{
			name:   "trailing line comment ending in semicolon",
			source: "\"use strict\" // note;\npostMessage(1);",
			prefix: "\"use strict\" // note;\n;(function(){var P=\"/omc/api/v1/plugin-host\";",
			suffix: "\npostMessage(1);",
		},
	} {
		got := string(prependPluginWorkerShim([]byte(tc.source), "/omc/api/v1/plugin-host"))
		if !strings.HasPrefix(got, tc.prefix) || !strings.HasSuffix(got, tc.suffix) {
			t.Errorf("worker prologue (%s) was not safely separated: %s", tc.name, got)
		}
	}
	nonStrictExpr := string(prependPluginWorkerShim([]byte(`"hello" + "world";`), "/omc/api/v1/plugin-host"))
	if !strings.HasPrefix(nonStrictExpr, `(function(){var P="/omc/api/v1/plugin-host";`) || !strings.HasSuffix(nonStrictExpr, `"hello" + "world";`) {
		t.Errorf("expression starting with string was misclassified as directive prologue: %s", nonStrictExpr)
	}

	noRedirectClient := *client
	noRedirectClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	redirResp, _ := doJSON(t, &noRedirectClient, http.MethodGet, baseURL+"/omc/api/v1/plugin-host/v0/resource/plugins/logger/redirect", "")
	if redirResp.StatusCode != http.StatusFound || redirResp.Header.Get("Location") != "/omc/api/v1/plugin-host/v0/resource/plugins/logger/console" {
		t.Errorf("redirect = %d Location=%q, want 302 rebased Location", redirResp.StatusCode, redirResp.Header.Get("Location"))
	}

	cssResp, css := doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/plugin-host/v0/resource/plugins/logger/app.css", "")
	if got := cssResp.Header.Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("hosted CSS Referrer-Policy = %q, want no-referrer", got)
	}
	if string(css) != `body{background:url(/omc/api/v1/plugin-host/v0/resource/plugins/logger/bg.png)}` {
		t.Errorf("stylesheet = %s, want its reference re-based", css)
	}
	// Bytes that are not text are the plugin's own and pass through untouched.
	_, image := doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/plugin-host/v0/resource/plugins/logger/bg.png", "")
	if string(image) != "/v0/management/raw-bytes" {
		t.Errorf("image body = %q, want it unmodified", image)
	}

	missing, _ := doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/plugin-host/v0/resource/plugins/logger/absent", "")
	if missing.StatusCode != http.StatusNotFound {
		t.Errorf("unknown resource: status %d, want the plugin's 404", missing.StatusCode)
	}
}

func TestPluginHostCallsPluginRoutesWithTheServerSideKey(t *testing.T) {
	t.Parallel()
	client, baseURL, repo, state := startPluginTestServer(t)

	request, _ := http.NewRequest(http.MethodPost, baseURL+"/omc/api/v1/plugin-host/v0/management/logger/credentials?id=7", strings.NewReader(`{"label":"a"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", baseURL)
	// Credential-less pages retain the session bridge; explicit credentials are tested
	// separately and must never be upgraded to the stored server key.
	resp, err := client.Do(request)
	if err != nil {
		t.Fatalf("plugin route: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != `{"plugin":"logger","ok":true}` {
		t.Fatalf("plugin route: status %d body %s", resp.StatusCode, body)
	}
	state.mu.Lock()
	calls := append([]pluginRouteCall(nil), state.routeCalls...)
	state.mu.Unlock()
	if len(calls) != 1 {
		t.Fatalf("route calls = %#v, want one", calls)
	}
	call := calls[0]
	if call.method != http.MethodPost || call.path != "/v0/management/logger/credentials" || call.query != "id=7" || call.body != `{"label":"a"}` || call.contentType != "application/json" {
		t.Errorf("forwarded call = %#v, want the page's method, path, query and body", call)
	}
	if call.authorization != "Bearer cpa-secret-key" || call.managementKey != "" || call.cookie != "" {
		t.Errorf("forwarded credentials = %q / %q / %q, want only this process's key", call.authorization, call.managementKey, call.cookie)
	}

	events, err := repo.ListAuditEvents(context.Background(), 20)
	if err != nil {
		t.Fatalf("list audit events: %v", err)
	}
	outcomes := 0
	for _, event := range events {
		if event.Action == "plugin.route_call" && event.TargetID == "/v0/management/" {
			outcomes++
		}
	}
	if outcomes != 2 {
		t.Errorf("audit rows for the plugin write = %d, want its attempt and its outcome", outcomes)
	}

	// A plugin's own failure is the page's to read, status and body.
	missing, missingBody := doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/plugin-host/v0/management/logger/missing", "")
	if missing.StatusCode != http.StatusNotFound || string(missingBody) != `{"error":"not found"}` {
		t.Errorf("plugin 404: status %d body %s", missing.StatusCode, missingBody)
	}
}

func TestPluginHostRefusesWhatIsNotAPluginRoute(t *testing.T) {
	t.Parallel()
	client, baseURL, _, state := startPluginTestServer(t)

	// Trusting installed pages does not permit arbitrary URLs or outbound API-call
	// bridges. Ordinary facade DTO tests remain separate from this raw surface.
	for _, target := range []string{
		"/v0/management/API-CALL",
		"/v8/management/requests/api-call",
		"/v8/management/requests/api-call/child",
		"/v1/models/child",
		"/v0/management/logger/../config.yaml",
		"/v0/management/",
		"/v0/resource/plugins/logger",
		"/v0/resource/plugins/logger/../../management/config.yaml",
		"/v1/chat/completions",
	} {
		resp, body := doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/plugin-host"+target, "")
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s: status %d body %s, want 404", target, resp.StatusCode, body)
		}
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if len(state.routeCalls) != 0 {
		t.Errorf("refused paths reached CPA: %#v", state.routeCalls)
	}
}

func TestPluginHostRequiresTheConsoleSession(t *testing.T) {
	t.Parallel()
	_, baseURL, _, state := startPluginTestServer(t)

	for _, target := range []string{"/v0/resource/plugins/logger/console", "/v0/management/logger/status", "/v0/management/config", "/v8/management/config/api-keys", "/v1/models"} {
		for _, header := range []http.Header{
			{},
			{"Authorization": {"Bearer cpa-secret-key"}},
			{"X-Management-Key": {"cpa-secret-key"}},
		} {
			request, _ := http.NewRequest(http.MethodGet, baseURL+"/omc/api/v1/plugin-host"+target, nil)
			request.Header = header
			resp, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatalf("GET %s: %v", target, err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("GET %s without a session: status %d, want 401", target, resp.StatusCode)
			}
		}
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if len(state.routeCalls) != 0 {
		t.Errorf("unauthenticated requests reached CPA: %#v", state.routeCalls)
	}
}

// A key mistyped into a plugin page must fail there, without becoming a failed
// CPA authentication from the console's address.
func TestPluginHostRefusesWrongPageCredentialsBeforeCPA(t *testing.T) {
	t.Parallel()
	client, baseURL, _, state := startPluginTestServer(t)
	for _, target := range []string{"/v0/management/plugins/example/state", "/v0/management/config", "/v8/management/config/api-keys"} {
		for _, credential := range []struct{ header, value string }{
			{"Authorization", "Bearer invalid-page-key"},
			{"Authorization", "Bearer"},
			{"Authorization", ""},
			{"X-Management-Key", ""},
			{"X-Management-Key", "invalid-page-key"},
		} {
			want := `{"error":"invalid management key"}`
			if credential.value == "" {
				want = `{"error":"missing management key"}`
			}
			request, _ := http.NewRequest(http.MethodGet, baseURL+"/omc/api/v1/plugin-host"+target, nil)
			request.Header.Set(credential.header, credential.value)
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(response.Body)
			response.Body.Close()
			if response.StatusCode != http.StatusUnauthorized || string(body) != want {
				t.Fatalf("%s using %s: status=%d body=%s", target, credential.header, response.StatusCode, body)
			}
		}
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if len(state.routeCalls) != 0 {
		t.Fatalf("invalid credentials invoked the plugin: %#v", state.routeCalls)
	}
	if state.rejectedManagementCalls != 0 {
		t.Fatalf("wrong page credentials cost %d failed CPA authentications", state.rejectedManagementCalls)
	}
}

func TestPluginHostNativeStartupRequestChain(t *testing.T) {
	t.Parallel()
	client, baseURL, repo, state := startPluginTestServer(t)
	host := baseURL + "/omc/api/v1/plugin-host"
	for _, step := range []struct{ method, target, credential, body, want string }{
		{http.MethodGet, "/v0/management/config", "cpa-secret-key", "", "synthetic-client-key"},
		{http.MethodGet, "/v8/management/config/api-keys", "cpa-secret-key", "", "synthetic-provider-key"},
		{http.MethodGet, "/v1/models", "synthetic-client-key", "", "gpt-plugin-synthetic"},
		{http.MethodPost, "/v0/management/plugins/example/credentials/sync", "cpa-secret-key", `{"credentials":[]}`, `"ok":true`},
		{http.MethodGet, "/v0/management/plugins/example/state", "cpa-secret-key", "", `"ok":true`},
		{http.MethodGet, "/v0/management/auth-files/models?name=fixture.json", "cpa-secret-key", "", "gpt-plugin-synthetic"},
		{http.MethodPatch, "/v0/management/auth-files/status", "cpa-secret-key", `{"name":"fixture.json","disabled":false}`, `"status":"ok"`},
	} {
		request, _ := http.NewRequest(step.method, host+step.target, strings.NewReader(step.body))
		request.Header.Set("Authorization", "Bearer "+step.credential)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Origin", baseURL)
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != http.StatusOK || !strings.Contains(string(body), step.want) || response.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: status=%d body=%s cache=%q", step.method, step.target, response.StatusCode, body, response.Header.Get("Cache-Control"))
		}
	}
	state.mu.Lock()
	writes := state.nativeWrites
	state.mu.Unlock()
	if writes != 1 {
		t.Fatalf("native writes=%d, want one", writes)
	}
	var copies int
	if err := repo.SQL().QueryRow("SELECT COUNT(*) FROM cpa_config_backups").Scan(&copies); err != nil || copies != 1 {
		t.Fatalf("configuration backups=%d err=%v, want one", copies, err)
	}
	events, err := repo.ListAuditEvents(context.Background(), 30)
	if err != nil {
		t.Fatal(err)
	}
	pluginEvents := 0
	for _, event := range events {
		if event.Action == "plugin.route_call" {
			pluginEvents++
		}
	}
	if pluginEvents != 14 {
		t.Fatalf("plugin audit rows=%d, want an attempt/outcome for all seven requests", pluginEvents)
	}
	for _, event := range events {
		encoded, _ := json.Marshal(event)
		for _, secret := range []string{"cpa-secret-key", "synthetic-client-key", "synthetic-provider-key", "fixture.json"} {
			if strings.Contains(string(encoded), secret) {
				t.Fatalf("audit retained request data: %s", encoded)
			}
		}
	}
}

func TestPluginHostModelsNeverSubstituteManagementCredentials(t *testing.T) {
	t.Parallel()
	client, baseURL, _, _ := startPluginTestServer(t)
	for _, credential := range []string{"", "cpa-secret-key", "wrong-client-key"} {
		request, _ := http.NewRequest(http.MethodGet, baseURL+"/omc/api/v1/plugin-host/v1/models", nil)
		if credential != "" {
			request.Header.Set("Authorization", "Bearer "+credential)
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusUnauthorized {
			t.Fatalf("models accepted credential class %q: %d", credential, response.StatusCode)
		}
	}
}

func TestPluginHostAuditsReadsFailClosed(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"attempt", "success"} {
		t.Run(phase, func(t *testing.T) {
			client, baseURL, repo, state := startPluginTestServer(t)
			_, err := repo.SQL().Exec(`CREATE TRIGGER reject_plugin_audit BEFORE INSERT ON audit_events WHEN NEW.action = 'plugin.route_call' AND NEW.result = '` + phase + `' BEGIN SELECT RAISE(FAIL, 'audit unavailable'); END`)
			if err != nil {
				t.Fatal(err)
			}
			response, body := doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/plugin-host/v0/management/config", "")
			if response.StatusCode != http.StatusInternalServerError || !strings.Contains(string(body), auditWriteFailedCode) || strings.Contains(string(body), "synthetic-") {
				t.Fatalf("failed %s audit leaked config: %d %s", phase, response.StatusCode, body)
			}
			if phase == "attempt" {
				state.mu.Lock()
				defer state.mu.Unlock()
				if state.nativeReads != 0 {
					t.Fatalf("failed audit reached CPA: reads=%d", state.nativeReads)
				}
			}
		})
	}
}

func TestPluginHostNativeWriteGateAndCredentialRefusal(t *testing.T) {
	t.Parallel()
	client, baseURL, repo, state := startPluginTestServer(t)
	request, _ := http.NewRequest(http.MethodPatch, baseURL+"/omc/api/v1/plugin-host/v0/management/auth-files/status", strings.NewReader(`{"disabled":true}`))
	request.Header.Set("Origin", baseURL)
	request.Header.Set("Authorization", "Bearer wrong-management-key")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("invalid native-write credential: status=%d", response.StatusCode)
	}
	var copies int
	if err := repo.SQL().QueryRow("SELECT COUNT(*) FROM cpa_config_backups").Scan(&copies); err != nil || copies != 0 {
		t.Fatalf("invalid credential created %d backups: %v", copies, err)
	}

	state.handler.providerWrites.permits <- struct{}{}
	state.handler.providerWrites.acquireTimeout = 10 * time.Millisecond
	t.Cleanup(func() { <-state.handler.providerWrites.permits })
	response, body := doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/plugin-host/v0/management/auth-files/status", `{"disabled":true}`)
	if response.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), `"code":"write_busy"`) {
		t.Fatalf("native write bypassed gate: %d %s", response.StatusCode, body)
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.nativeWrites != 0 || state.rejectedManagementCalls != 0 {
		t.Fatalf("refused native writes=%d, failed CPA authentications=%d", state.nativeWrites, state.rejectedManagementCalls)
	}
}

func TestPluginHostRebasesOnlySupportedURLs(t *testing.T) {
	t.Parallel()
	for _, prefix := range []string{"/omc/api/v1/plugin-host", "/console/custom/api/v1/plugin-host", "/api/v1/plugin-host"} {
		for _, pair := range []struct{ input, want string }{
			{"/v0/resource/plugins/logger/app.css", prefix + "/v0/resource/plugins/logger/app.css"},
			{"/v0/management/config", prefix + "/v0/management/config"},
			{"/v8/management/config/api-keys", prefix + "/v8/management/config/api-keys"},
			{"/v8/management/plugin-routes/gemini-web2api/gemini-web2api/status", prefix + "/v8/management/plugin-routes/gemini-web2api/gemini-web2api/status"},
			{"/v1/models", prefix + "/v1/models"},
			{"/v1/models?kind=a", prefix + "/v1/models?kind=a"},
			{"/v1/models#list", prefix + "/v1/models#list"},
			{prefix + "/v0/management/config", prefix + "/v0/management/config"},
			{"https://other.example/v8/management/config", "https://other.example/v8/management/config"},
			{"//other.example/v0/management/config", "//other.example/v0/management/config"},
			{"/v1/models/extra", "/v1/models/extra"},
			{"/v1/models-extra", "/v1/models-extra"},
			{"/v1/chat/completions", "/v1/chat/completions"},
			{"relative/app.js", "relative/app.js"},
		} {
			got := rebasePluginURL(pair.input, prefix)
			if got != pair.want {
				t.Errorf("prefix=%s rebasePluginURL(%q) = %q, want %q", prefix, pair.input, got, pair.want)
			}
			if strings.Contains(got, prefix+prefix) {
				t.Fatalf("reference rebased twice: %s", got)
			}
		}
	}
}

func TestPluginHostWriteAuditOutcomes(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"attempt", "success"} {
		t.Run(phase, func(t *testing.T) {
			client, baseURL, repo, state := startPluginTestServer(t)
			_, err := repo.SQL().Exec(`CREATE TRIGGER reject_plugin_write_audit BEFORE INSERT ON audit_events WHEN NEW.action = 'plugin.route_call' AND NEW.result = '` + phase + `' BEGIN SELECT RAISE(FAIL, 'audit unavailable'); END`)
			if err != nil {
				t.Fatal(err)
			}
			response, _ := doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/plugin-host/v0/management/plugins/example/run", `{}`)
			state.mu.Lock()
			defer state.mu.Unlock()
			if phase == "attempt" && (response.StatusCode != http.StatusInternalServerError || len(state.routeCalls) != 0) {
				t.Fatalf("unaudited write executed: status=%d calls=%d", response.StatusCode, len(state.routeCalls))
			}
			if phase == "success" && (response.StatusCode != http.StatusOK || len(state.routeCalls) != 1) {
				t.Fatalf("landed write lost its success: status=%d calls=%d", response.StatusCode, len(state.routeCalls))
			}
		})
	}
}

func TestPluginHostNativeWriteFailsClosedOnBackupFailure(t *testing.T) {
	t.Parallel()
	client, baseURL, repo, state := startPluginTestServer(t)
	_, err := repo.SQL().Exec(`CREATE TRIGGER reject_plugin_backup BEFORE INSERT ON cpa_config_backups BEGIN SELECT RAISE(FAIL, 'backup unavailable'); END`)
	if err != nil {
		t.Fatal(err)
	}
	response, body := doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/plugin-host/v8/management/config", `{"observability":{"logs":{"debug":true}}}`)
	if response.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), `"code":"config_backup_failed"`) {
		t.Fatalf("backup failure: %d %s", response.StatusCode, body)
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.configPuts != 0 {
		t.Fatalf("failed backup permitted %d native writes", state.configPuts)
	}
}

func TestPluginHostRejectsCrossOriginWrites(t *testing.T) {
	t.Parallel()
	client, baseURL, _, state := startPluginTestServer(t)
	for _, target := range []string{"/v0/management/plugins/example/run", "/v8/management/config"} {
		request, _ := http.NewRequest(http.MethodPost, baseURL+"/omc/api/v1/plugin-host"+target, strings.NewReader(`{}`))
		request.Header.Set("Origin", "https://other.example")
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusForbidden {
			t.Fatalf("cross-origin write accepted: %s status=%d", target, response.StatusCode)
		}
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if len(state.routeCalls) != 0 || state.configPuts != 0 {
		t.Fatalf("cross-origin write reached CPA")
	}
}

func TestPluginHostAuditOmitsCallerPathsAndQueries(t *testing.T) {
	t.Parallel()
	client, baseURL, repo, _ := startPluginTestServer(t)
	for _, suffix := range []string{
		"/v8/management/config/api-keys/synthetic-path-secret?token=synthetic-query-secret",
		"/v0/management/plugins/example/state?token=synthetic-query-secret",
	} {
		response, _ := doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/plugin-host"+suffix, "")
		if response.StatusCode >= http.StatusInternalServerError {
			t.Fatalf("unexpected host failure: %d", response.StatusCode)
		}
	}
	events, err := repo.ListAuditEvents(context.Background(), 20)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, event := range events {
		if event.Action != "plugin.route_call" {
			continue
		}
		count++
		encoded, _ := json.Marshal(event)
		if strings.Contains(string(encoded), "synthetic-path-secret") || strings.Contains(string(encoded), "synthetic-query-secret") {
			t.Fatalf("caller data persisted in plugin audit: %s", encoded)
		}
	}
	if count != 4 {
		t.Fatalf("plugin audit count=%d, want four", count)
	}
}

func TestPluginHostManagementCredentialPrecedence(t *testing.T) {
	t.Parallel()
	client, baseURL, _, _ := startPluginTestServer(t)
	for _, credential := range []struct {
		authorization string
		status        int
	}{
		{"Bearer invalid-page-key", http.StatusUnauthorized},
		{"", http.StatusOK},
	} {
		request, _ := http.NewRequest(http.MethodGet, baseURL+"/omc/api/v1/plugin-host/v0/management/config", nil)
		request.Header.Set("Authorization", credential.authorization)
		request.Header.Set("X-Management-Key", "cpa-secret-key")
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != credential.status {
			t.Fatalf("CPA credential precedence: got %d, want %d", response.StatusCode, credential.status)
		}
	}
}

func TestPluginHostManagementHEAD(t *testing.T) {
	t.Parallel()
	client, baseURL, repo, _ := startPluginTestServer(t)
	response, body := doJSON(t, client, http.MethodHead, baseURL+"/omc/api/v1/plugin-host/v0/management/config", "")
	if response.StatusCode != http.StatusOK || len(body) != 0 || response.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("native HEAD: status=%d body=%s cache=%s", response.StatusCode, body, response.Header.Get("Cache-Control"))
	}
	events, err := repo.ListAuditEvents(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, event := range events {
		if event.Action == "plugin.route_call" {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("HEAD audit count=%d, want two", count)
	}
}

func TestPluginHostScopedPluginRoutesAndAutomaticV8Upgrade(t *testing.T) {
	t.Parallel()
	client, baseURL, repo, state := startPluginTestServer(t)
	host := baseURL + "/omc/api/v1/plugin-host"
	validSHA := strings.Repeat("e", 64)

	// 1. Direct scoped route calls: valid invocation, write backup, and fixed-surface audit target (no subpath or query leaks).
	const opaquePathToken = "synthetic-opaque-path-token-0123456789"
	scopedReq, _ := http.NewRequest(http.MethodPost, host+"/v8/management/plugin-routes/alpha..beta/tokens/"+opaquePathToken+"?token=query-secret-123", strings.NewReader(`{"hello":"world"}`))
	scopedReq.Header.Set("Origin", baseURL)
	scopedReq.Header.Set("Content-Type", "application/json")
	scopedReq.Header.Set("X-CPA-Plugin-Generation", "9001")
	scopedReq.Header.Set("X-CPA-Plugin-SHA256", strings.ToUpper(validSHA))
	scopedResp, err := client.Do(scopedReq)
	if err != nil {
		t.Fatal(err)
	}
	scopedBody, _ := io.ReadAll(scopedResp.Body)
	scopedResp.Body.Close()
	if scopedResp.StatusCode != http.StatusOK || !strings.Contains(string(scopedBody), `"/v8/management/plugin-routes/alpha..beta/tokens/`+opaquePathToken+`"`) {
		t.Fatalf("scoped POST: status=%d body=%s", scopedResp.StatusCode, scopedBody)
	}

	var backups int
	if err := repo.SQL().QueryRow("SELECT COUNT(*) FROM cpa_config_backups").Scan(&backups); err != nil || backups != 1 {
		t.Fatalf("scoped write backups=%d err=%v, want 1", backups, err)
	}

	state.mu.Lock()
	if len(state.routeCalls) != 1 {
		state.mu.Unlock()
		t.Fatalf("scoped route calls = %#v, want 1", state.routeCalls)
	}
	firstCall := state.routeCalls[0]
	state.mu.Unlock()
	if firstCall.generation != "9001" || firstCall.sha256 != validSHA || firstCall.authorization != "Bearer cpa-secret-key" || firstCall.omcPluginID != "" {
		t.Fatalf("scoped call headers = %#v", firstCall)
	}

	events, err := repo.ListAuditEvents(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	var scopedResults []string
	for _, event := range events {
		if event.Action != "plugin.route_call" {
			continue
		}
		if event.TargetID != "/v8/management/plugin-routes/" {
			t.Fatalf("scoped audit target = %q, want fixed scoped surface", event.TargetID)
		}
		encoded, _ := json.Marshal(event)
		if strings.Contains(string(encoded), "query-secret-123") || strings.Contains(string(encoded), opaquePathToken) {
			t.Fatalf("scoped audit leaked query or subpath secret: %s", encoded)
		}
		if !strings.Contains(string(encoded), `"plugin_id":"alpha..beta"`) {
			t.Fatalf("scoped audit missing plugin_id: %s", encoded)
		}
		scopedResults = append(scopedResults, event.Result)
	}
	// ListAuditEvents returns newest first: outcome ("success") precedes "attempt".
	if len(scopedResults) != 2 || scopedResults[0] != "success" || scopedResults[1] != "attempt" {
		t.Fatalf("scoped audit results (newest-first) = %#v, want [success attempt]", scopedResults)
	}

	assertWireError := func(t *testing.T, label string, resp *http.Response, body []byte, wantStatus int, wantError string) {
		t.Helper()
		var payload struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("%s: decode JSON %q: %v", label, body, err)
		}
		if resp.StatusCode != wantStatus || payload.Error != wantError {
			t.Fatalf("%s: status=%d error=%q body=%s, want %d %q", label, resp.StatusCode, payload.Error, body, wantStatus, wantError)
		}
	}

	// 2. Missing/invalid headers, traversal, percent-encoding, trailing slash, and reserved core/OAuth paths fail closed before CPA or backup.
	for _, rejected := range []struct {
		name    string
		method  string
		path    string
		headers map[string]string
		status  int
		code    string
	}{
		{"missing generation", http.MethodPost, "/v8/management/plugin-routes/alpha/example/status", nil, http.StatusBadRequest, "missing_plugin_generation"},
		{"zero generation", http.MethodPost, "/v8/management/plugin-routes/alpha/example/status", map[string]string{"X-CPA-Plugin-Generation": "0"}, http.StatusBadRequest, "invalid_plugin_generation"},
		{"malformed sha256", http.MethodPost, "/v8/management/plugin-routes/alpha/example/status", map[string]string{"X-CPA-Plugin-Generation": "9", "X-CPA-Plugin-SHA256": "bad"}, http.StatusBadRequest, "invalid_plugin_sha256"},
		{"dotdot plugin id", http.MethodGet, "/v8/management/plugin-routes/../config", map[string]string{"X-CPA-Plugin-Generation": "9"}, http.StatusBadRequest, "invalid_plugin_id"},
		{"subpath traversal", http.MethodGet, "/v8/management/plugin-routes/alpha..beta/dotdot/../secret", map[string]string{"X-CPA-Plugin-Generation": "9"}, http.StatusBadRequest, "invalid_plugin_route_path"},
		{"trailing slash", http.MethodGet, "/v8/management/plugin-routes/alpha/example/status/", map[string]string{"X-CPA-Plugin-Generation": "9"}, http.StatusBadRequest, "invalid_plugin_route_path"},
		{"percent-encoded smuggling", http.MethodGet, "/v8/management/plugin-routes/alpha/ex%61mple/status", map[string]string{"X-CPA-Plugin-Generation": "9"}, http.StatusBadRequest, "invalid_plugin_route_path"},
		{"unicode nbsp", http.MethodGet, "/v8/management/plugin-routes/alpha/example/status%C2%A0", map[string]string{"X-CPA-Plugin-Generation": "9"}, http.StatusBadRequest, "invalid_plugin_route_path"},
		{"reserved core config", http.MethodGet, "/v8/management/plugin-routes/alpha/config", map[string]string{"X-CPA-Plugin-Generation": "9"}, http.StatusNotFound, "plugin_route_not_found"},
		{"reserved plugin config", http.MethodPut, "/v8/management/plugin-routes/alpha/plugins/beta/config", map[string]string{"X-CPA-Plugin-Generation": "9"}, http.StatusNotFound, "plugin_route_not_found"},
		{"reserved plugin delete", http.MethodDelete, "/v8/management/plugin-routes/alpha/plugins/beta", map[string]string{"X-CPA-Plugin-Generation": "9"}, http.StatusNotFound, "plugin_route_not_found"},
		{"reserved auth-url", http.MethodGet, "/v8/management/plugin-routes/alpha/customoauth-auth-url", map[string]string{"X-CPA-Plugin-Generation": "9"}, http.StatusNotFound, "plugin_route_not_found"},
		{"reserved api-call", http.MethodPost, "/v8/management/plugin-routes/alpha/api-call", map[string]string{"X-CPA-Plugin-Generation": "9"}, http.StatusNotFound, "plugin_route_not_found"},
	} {
		req, _ := http.NewRequest(rejected.method, host+rejected.path, strings.NewReader(`{}`))
		req.Header.Set("Origin", baseURL)
		for k, v := range rejected.headers {
			req.Header.Set(k, v)
		}
		resp, doErr := client.Do(req)
		if doErr != nil {
			t.Fatal(doErr)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		assertWireError(t, rejected.name, resp, body, rejected.status, rejected.code)
	}
	if err := repo.SQL().QueryRow("SELECT COUNT(*) FROM cpa_config_backups").Scan(&backups); err != nil || backups != 1 {
		t.Fatalf("rejected calls created backups=%d err=%v, want still 1", backups, err)
	}
	state.mu.Lock()
	if len(state.routeCalls) != 1 {
		state.mu.Unlock()
		t.Fatalf("rejected calls reached CPA: %#v", state.routeCalls)
	}
	state.mu.Unlock()

	// 3. Hosted page / console calling plugin-owned `/v0/management/...` routes prefers v8 scoped dispatch
	// when CPA advertises v8.1.29 runtime identity, catching owner mismatch, fused plugins, and generation drift.
	loggerSHA := strings.Repeat("f", 64)
	state.mu.Lock()
	state.pluginsResponse = `{
		"plugins_enabled": true,
		"plugins_dir": "plugins",
		"plugins": [
			{
				"id": "logger",
				"configured": true,
				"registered": true,
				"enabled": true,
				"effective_enabled": true,
				"priority": 10,
				"fused": false,
				"artifact_sha256": "` + loggerSHA + `",
				"runtime_generation": 777,
				"management_routes": [
					{"method": "GET", "path": "/v0/management/logger/status"},
					{"method": "POST", "path": "/v0/management/plugins/logger/sync"}
				]
			},
			{
				"id": "other-plugin",
				"configured": true,
				"registered": true,
				"enabled": true,
				"effective_enabled": true,
				"priority": 5,
				"fused": false,
				"runtime_generation": 778,
				"management_routes": []
			},
			{
				"id": "fused-logger",
				"configured": true,
				"registered": true,
				"enabled": true,
				"effective_enabled": true,
				"fused": true,
				"runtime_generation": 779,
				"management_routes": []
			}
		]
	}`
	state.mu.Unlock()

	upgradeResp, upgradeBody := doJSON(t, client, http.MethodGet, host+"/v0/management/logger/status", "")
	if upgradeResp.StatusCode != http.StatusOK || !strings.Contains(string(upgradeBody), `"/v8/management/plugin-routes/logger/logger/status"`) {
		t.Fatalf("upgraded GET: status=%d body=%s", upgradeResp.StatusCode, upgradeBody)
	}
	state.mu.Lock()
	lastCall := state.routeCalls[len(state.routeCalls)-1]
	state.mu.Unlock()
	if lastCall.path != "/v8/management/plugin-routes/logger/logger/status" || lastCall.generation != "777" || lastCall.sha256 != loggerSHA || lastCall.omcPluginID != "" {
		t.Fatalf("upgraded call = %#v", lastCall)
	}

	// Owner mismatch: hosted page of `other-plugin` invoking `logger`'s route is rejected with 409 before handler runs.
	mismatchReq, _ := http.NewRequest(http.MethodGet, host+"/v0/management/logger/status", nil)
	mismatchReq.Header.Set(pluginHostOwnerHeader, "other-plugin")
	mismatchResp, err := client.Do(mismatchReq)
	if err != nil {
		t.Fatal(err)
	}
	mismatchBody, _ := io.ReadAll(mismatchResp.Body)
	mismatchResp.Body.Close()
	assertWireError(t, "owner mismatch header", mismatchResp, mismatchBody, http.StatusConflict, "plugin_route_owner_mismatch")

	// Server-side same-origin Referer fallback binds owner even when X-OMC-Plugin-ID is absent.
	refererMismatchReq, _ := http.NewRequest(http.MethodGet, host+"/v0/management/logger/status", nil)
	refererMismatchReq.Header.Set("Referer", host+"/v0/resource/plugins/other-plugin/console")
	refererMismatchResp, err := client.Do(refererMismatchReq)
	if err != nil {
		t.Fatal(err)
	}
	refererMismatchBody, _ := io.ReadAll(refererMismatchResp.Body)
	refererMismatchResp.Body.Close()
	assertWireError(t, "owner mismatch referer fallback", refererMismatchResp, refererMismatchBody, http.StatusConflict, "plugin_route_owner_mismatch")

	// Fused plugin is rejected with 409 plugin_fused before handler runs.
	fusedResp, fusedBody := doJSON(t, client, http.MethodGet, host+"/v0/management/plugins/fused-logger/status", "")
	assertWireError(t, "fused plugin", fusedResp, fusedBody, http.StatusConflict, "plugin_fused")

	// Stale caller generation header is preserved (never silently overwritten) and rejected with 409.
	staleReq, _ := http.NewRequest(http.MethodGet, host+"/v0/management/logger/status", nil)
	staleReq.Header.Set("X-CPA-Plugin-Generation", "776")
	staleResp, err := client.Do(staleReq)
	if err != nil {
		t.Fatal(err)
	}
	staleBody, _ := io.ReadAll(staleResp.Body)
	staleResp.Body.Close()
	assertWireError(t, "stale generation", staleResp, staleBody, http.StatusConflict, "plugin_generation_mismatch")

	// Non-canonical legacy path (e.g., `version..info`) fails closed when explicit assertion headers are set,
	// while continuing legacy passthrough when no assertion headers are present.
	state.mu.Lock()
	callsBeforeNonCanonical := len(state.routeCalls)
	state.mu.Unlock()
	nonCanonAssertReq, _ := http.NewRequest(http.MethodGet, host+"/v0/management/logger/version..info", nil)
	nonCanonAssertReq.Header.Set("X-CPA-Plugin-Generation", "777")
	nonCanonAssertResp, err := client.Do(nonCanonAssertReq)
	if err != nil {
		t.Fatal(err)
	}
	nonCanonAssertBody, _ := io.ReadAll(nonCanonAssertResp.Body)
	nonCanonAssertResp.Body.Close()
	assertWireError(t, "non-canonical path with assertion", nonCanonAssertResp, nonCanonAssertBody, http.StatusBadRequest, "invalid_plugin_route_path")
	state.mu.Lock()
	if len(state.routeCalls) != callsBeforeNonCanonical {
		state.mu.Unlock()
		t.Fatalf("non-canonical path with assertion reached CPA")
	}
	state.mu.Unlock()

	nonCanonLegacyResp, nonCanonLegacyBody := doJSON(t, client, http.MethodGet, host+"/v0/management/logger/version..info", "")
	if nonCanonLegacyResp.StatusCode != http.StatusOK || !strings.Contains(string(nonCanonLegacyBody), `"ok":true`) {
		t.Fatalf("non-canonical legacy passthrough: status=%d body=%s", nonCanonLegacyResp.StatusCode, nonCanonLegacyBody)
	}

	// Auto-upgraded legacy write records resolved scoped surface and plugin_id on the pre-write durable `attempt` row,
	// preserving attribution even if the post-write outcome audit insert fails.
	if _, err := repo.SQL().Exec(`DELETE FROM audit_events WHERE action = 'plugin.route_call'`); err != nil {
		t.Fatal(err)
	}
	upgradedWriteReq, _ := http.NewRequest(http.MethodPost, host+"/v0/management/plugins/logger/sync?token=query-secret-456", strings.NewReader(`{"sync":true}`))
	upgradedWriteReq.Header.Set("Origin", baseURL)
	upgradedWriteReq.Header.Set("Content-Type", "application/json")
	upgradedWriteResp, err := client.Do(upgradedWriteReq)
	if err != nil {
		t.Fatal(err)
	}
	upgradedWriteBody, _ := io.ReadAll(upgradedWriteResp.Body)
	upgradedWriteResp.Body.Close()
	if upgradedWriteResp.StatusCode != http.StatusOK || !strings.Contains(string(upgradedWriteBody), `"/v8/management/plugin-routes/logger/plugins/logger/sync"`) {
		t.Fatalf("auto-upgraded POST: status=%d body=%s", upgradedWriteResp.StatusCode, upgradedWriteBody)
	}
	upgradedAuditEvents, err := repo.ListAuditEvents(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	var upgradedResults []string
	for _, event := range upgradedAuditEvents {
		if event.Action != "plugin.route_call" {
			continue
		}
		if event.TargetID != "/v8/management/plugin-routes/" {
			t.Fatalf("auto-upgraded write audit (%s) target = %q, want fixed scoped surface", event.Result, event.TargetID)
		}
		encoded, _ := json.Marshal(event)
		if !strings.Contains(string(encoded), `"plugin_id":"logger"`) {
			t.Fatalf("auto-upgraded write audit (%s) missing plugin_id: %s", event.Result, encoded)
		}
		if strings.Contains(string(encoded), "query-secret-456") || strings.Contains(string(encoded), "/sync") {
			t.Fatalf("auto-upgraded write audit (%s) leaked subpath or query: %s", event.Result, encoded)
		}
		upgradedResults = append(upgradedResults, event.Result)
	}
	if len(upgradedResults) != 2 || upgradedResults[0] != "success" || upgradedResults[1] != "attempt" {
		t.Fatalf("auto-upgraded write audit results = %#v, want [success attempt]", upgradedResults)
	}

	// Even when the post-write outcome audit fails, the surviving durable `attempt` row keeps the scoped target and plugin_id.
	if _, err := repo.SQL().Exec(`DELETE FROM audit_events WHERE action = 'plugin.route_call'`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SQL().Exec(`CREATE TRIGGER reject_upgraded_write_outcome BEFORE INSERT ON audit_events WHEN NEW.action = 'plugin.route_call' AND NEW.result = 'success' BEGIN SELECT RAISE(FAIL, 'audit outcome unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	upgradedOutcomeFailReq, _ := http.NewRequest(http.MethodPost, host+"/v0/management/plugins/logger/sync?token=query-secret-789", strings.NewReader(`{"sync":true}`))
	upgradedOutcomeFailReq.Header.Set("Origin", baseURL)
	upgradedOutcomeFailReq.Header.Set("Content-Type", "application/json")
	upgradedOutcomeFailResp, err := client.Do(upgradedOutcomeFailReq)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(upgradedOutcomeFailResp.Body)
	upgradedOutcomeFailResp.Body.Close()
	if upgradedOutcomeFailResp.StatusCode != http.StatusOK {
		t.Fatalf("auto-upgraded write with failed outcome audit: status=%d, want 200", upgradedOutcomeFailResp.StatusCode)
	}
	survivingEvents, err := repo.ListAuditEvents(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	attemptCount := 0
	for _, event := range survivingEvents {
		if event.Action != "plugin.route_call" {
			continue
		}
		attemptCount++
		encoded, _ := json.Marshal(event)
		if event.Result != "attempt" || event.TargetID != "/v8/management/plugin-routes/" || !strings.Contains(string(encoded), `"plugin_id":"logger"`) {
			t.Fatalf("surviving pre-write attempt row = %s, want scoped target + plugin_id=logger", encoded)
		}
		if strings.Contains(string(encoded), "query-secret-789") || strings.Contains(string(encoded), "/sync") {
			t.Fatalf("surviving pre-write attempt row leaked subpath or query: %s", encoded)
		}
	}
	if attemptCount != 1 {
		t.Fatalf("surviving attempt rows = %d, want 1", attemptCount)
	}
	if _, err := repo.SQL().Exec(`DROP TRIGGER reject_upgraded_write_outcome`); err != nil {
		t.Fatal(err)
	}

	// Fail-closed pre-write backup on scoped POST aborts before reaching CPA when a new config snapshot cannot be stored.
	state.mu.Lock()
	state.configYAML += "# unsaved revision\n"
	callsBeforeBackupFail := len(state.routeCalls)
	state.mu.Unlock()
	if _, err := repo.SQL().Exec(`CREATE TRIGGER reject_scoped_backup BEFORE INSERT ON cpa_config_backups BEGIN SELECT RAISE(FAIL, 'backup unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	backupFailReq, _ := http.NewRequest(http.MethodPost, host+"/v8/management/plugin-routes/logger/plugins/logger/sync", strings.NewReader(`{}`))
	backupFailReq.Header.Set("Origin", baseURL)
	backupFailReq.Header.Set("X-CPA-Plugin-Generation", "777")
	backupFailResp, err := client.Do(backupFailReq)
	if err != nil {
		t.Fatal(err)
	}
	backupFailBody, _ := io.ReadAll(backupFailResp.Body)
	backupFailResp.Body.Close()
	var backupFailPayload struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(backupFailBody, &backupFailPayload); err != nil {
		t.Fatalf("backup failure JSON %q: %v", backupFailBody, err)
	}
	if backupFailResp.StatusCode != http.StatusServiceUnavailable || backupFailPayload.Code != "config_backup_failed" {
		t.Fatalf("scoped backup failure: status=%d code=%q body=%s", backupFailResp.StatusCode, backupFailPayload.Code, backupFailBody)
	}
	state.mu.Lock()
	if len(state.routeCalls) != callsBeforeBackupFail {
		state.mu.Unlock()
		t.Fatalf("failed backup dispatched scoped write upstream")
	}
	state.mu.Unlock()

	// Fail-closed audit on scoped read withholds response body when audit outcome write fails.
	if _, err := repo.SQL().Exec(`CREATE TRIGGER reject_scoped_read_audit BEFORE INSERT ON audit_events WHEN NEW.action = 'plugin.route_call' AND NEW.result = 'success' BEGIN SELECT RAISE(FAIL, 'audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	auditFailReq, _ := http.NewRequest(http.MethodGet, host+"/v8/management/plugin-routes/logger/logger/status", nil)
	auditFailReq.Header.Set("X-CPA-Plugin-Generation", "777")
	auditFailResp, err := client.Do(auditFailReq)
	if err != nil {
		t.Fatal(err)
	}
	auditFailBody, _ := io.ReadAll(auditFailResp.Body)
	auditFailResp.Body.Close()
	var auditFailPayload struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(auditFailBody, &auditFailPayload); err != nil {
		t.Fatalf("audit failure JSON %q: %v", auditFailBody, err)
	}
	if auditFailResp.StatusCode != http.StatusInternalServerError || auditFailPayload.Code != auditWriteFailedCode || strings.Contains(string(auditFailBody), `"scoped":true`) {
		t.Fatalf("failed scoped audit leaked response: status=%d code=%q body=%s", auditFailResp.StatusCode, auditFailPayload.Code, auditFailBody)
	}
}

func TestPluginHostAssertedReservedRouteAndRedactedPluginAuditAttribution(t *testing.T) {
	t.Parallel()
	client, baseURL, _, state := startPluginTestServer(t)
	host := baseURL + "/omc/api/v1/plugin-host"

	// Reserved core legacy route carrying an explicit plugin generation assertion must fail closed
	// rather than stripping the assertion and forwarding to CPA.
	state.mu.Lock()
	callsBefore := len(state.routeCalls)
	state.mu.Unlock()
	req, _ := http.NewRequest(http.MethodGet, host+"/v0/management/config", nil)
	req.Header.Set("X-CPA-Plugin-Generation", "777")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), `"error":"invalid_plugin_route_path"`) {
		t.Fatalf("asserted reserved legacy route: status=%d body=%s, want 400 invalid_plugin_route_path", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("API error Referrer-Policy = %q, want no-referrer", got)
	}
	state.mu.Lock()
	if len(state.routeCalls) != callsBefore {
		state.mu.Unlock()
		t.Fatalf("asserted reserved legacy route dispatched upstream")
	}
	state.mu.Unlock()

	// Valid plugin IDs whose syntax overlaps credential prefixes stay redacted while retaining
	// distinct collision-resistant attribution in audit details.
	d1 := pluginRouteAuditDetails(http.MethodPost, "sk-plugin-alpha-1234567890", http.StatusOK)
	d2 := pluginRouteAuditDetails(http.MethodPost, "sk-plugin-beta-1234567890", http.StatusOK)
	if d1["plugin_id"] != "[redacted]" || d2["plugin_id"] != "[redacted]" {
		t.Fatalf("expected secret-shaped plugin IDs to redact: d1=%#v d2=%#v", d1, d2)
	}
	h1, _ := d1["plugin_id_sha256"].(string)
	h2, _ := d2["plugin_id_sha256"].(string)
	if len(h1) != 64 || len(h2) != 64 || h1 == h2 {
		t.Fatalf("expected distinct 64-hex plugin_id_sha256 for redacted plugin IDs: h1=%q h2=%q", h1, h2)
	}
	normal := pluginRouteAuditDetails(http.MethodPost, "logger", http.StatusOK)
	if normal["plugin_id"] != "logger" || normal["plugin_id_sha256"] != nil {
		t.Fatalf("ordinary plugin ID audit details = %#v, want plain plugin_id without extra hash", normal)
	}
}
