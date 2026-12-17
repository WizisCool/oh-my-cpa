package management

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPluginResourcePathAcceptsOnlyAPluginsOwnTree(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw      string
		pluginID string
		ok       bool
	}{
		{"/v0/resource/plugins/logger/console", "logger", true},
		{"/v0/resource/plugins/logger/assets/app.js", "logger", true},
		{"/v0/resource/plugins/logger", "", false},
		{"/v0/resource/plugins//console", "", false},
		{"/v0/resource/plugins/logger/../other/console", "", false},
		{"/v0/resource/plugins/logger/a\\b", "", false},
		{"/v0/resource/plugins/logger/a\x00b", "", false},
		{"/v0/management/config", "", false},
		{"v0/resource/plugins/logger/console", "", false},
		{"https://elsewhere.example/v0/resource/plugins/logger/console", "", false},
	}
	for _, tc := range cases {
		_, pluginID, ok := PluginResourcePath(tc.raw)
		if ok != tc.ok || (ok && pluginID != tc.pluginID) {
			t.Errorf("PluginResourcePath(%q) = (%q, %v), want (%q, %v)", tc.raw, pluginID, ok, tc.pluginID, tc.ok)
		}
	}
}

func TestPluginRoutePathPermitsNativeTreesButRefusesArbitraryTargets(t *testing.T) {
	t.Parallel()
	allowed := []string{
		"/v0/management/config",
		"/v0/management/auth-files/models",
		"/v0/management/plugins/example/state",
		"/v8/management/config/api-keys",
		"/v8/management/credentials",
		"/v0/management/clinepassbridge",
		"/v0/management/clinepassbridge/accounts/1",
		"/v0/management/logger/status",
	}
	for _, raw := range allowed {
		if _, ok := PluginRoutePath(raw); !ok {
			t.Errorf("PluginRoutePath(%q) refused a plugin route", raw)
		}
	}
	refused := []string{
		"/v8/management/requests/api-call",
		"/v8/management/REQUESTS/API-CALL/nested",
		"/v0/management/API-CALL/anything",
		"/v1/models",
		"https://outside.example/v0/management/config",
		"/v8/management/config/../requests/api-call",
		"/v8/management/config/a\tb",
		"/v0/management/api-call",
		"/v0/management/",
		"/v0/management/logger/../config",
		"/v0/management/logger//status",
		"/v0/resource/plugins/logger/console",
	}
	for _, raw := range refused {
		if routePath, ok := PluginRoutePath(raw); ok {
			t.Errorf("PluginRoutePath(%q) = %q, want it refused", raw, routePath)
		}
	}
}

func TestPluginHostNativeWriteClassification(t *testing.T) {
	t.Parallel()
	for _, route := range []string{"/v0/management/config.yaml", "/v0/management/api-keys", "/v0/management/auth-files/status", "/v0/management/plugins/example", "/v0/management/plugins/example/config", "/v0/management/plugins/example/enabled", "/v0/management/plugins/store/example/install", "/v8/management/config/api-keys", "/v8/management/credentials/status"} {
		if !IsPluginHostNativeWrite("PATCH", route) {
			t.Errorf("native write not classified: %s", route)
		}
		if IsPluginHostNativeWrite("GET", route) || IsPluginHostNativeWrite("HEAD", route) {
			t.Errorf("read classified as write: %s", route)
		}
	}
	for _, route := range []string{"/v0/management/plugins/example/credentials/sync", "/v0/management/plugins/example/run", "/v0/management/example/run"} {
		if IsPluginHostNativeWrite("POST", route) {
			t.Errorf("plugin action classified as native config write: %s", route)
		}
	}
}

func TestPluginHostTransportKeepsCredentialsOnTheirSurface(t *testing.T) {
	t.Parallel()
	var calls []struct{ path, authorization, managementKey, cookie, query string }
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/v8/management/config/config-version" {
			writer.Write([]byte("8"))
			return
		}
		calls = append(calls, struct{ path, authorization, managementKey, cookie, query string }{request.URL.Path, request.Header.Get("Authorization"), request.Header.Get("X-Management-Key"), request.Header.Get("Cookie"), request.URL.RawQuery})
		writer.Header().Set("Set-Cookie", "upstream=1")
		writer.WriteHeader(http.StatusOK)
		writer.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()
	client, err := NewClient(server.URL, "synthetic-server-key", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	callerHeaders := http.Header{"Authorization": {"Bearer caller-key"}, "X-Management-Key": {"explicit-management-key"}, "Cookie": {"console=session"}}
	if _, err := client.PluginResource(context.Background(), "/v0/resource/plugins/example/ui", "q=one%20two", callerHeaders); err != nil {
		t.Fatal(err)
	}
	// CPA reads Authorization first, so this page's credential is the valid key and
	// the stray X-Management-Key is never consulted.
	managementHeaders := http.Header{"Authorization": {"Bearer synthetic-server-key"}, "X-Management-Key": {"explicit-management-key"}, "Cookie": {"console=session"}}
	if response, err := client.PluginRoute(context.Background(), http.MethodGet, "/v0/management/plugins/example/state", "q=one%20two", managementHeaders, nil); err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("valid page credential: status=%d err=%v", response.StatusCode, err)
	}
	if _, err := client.PluginModels(context.Background(), "q=one%20two", callerHeaders); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 3 {
		t.Fatalf("surface calls=%#v", calls)
	}
	if calls[0].authorization != "" || calls[0].managementKey != "" || calls[0].cookie != "" {
		t.Fatalf("resource leaked credentials: %#v", calls[0])
	}
	if calls[1].authorization != "Bearer synthetic-server-key" || calls[1].managementKey != "" || calls[1].cookie != "" {
		t.Fatalf("management call carried page headers to CPA: %#v", calls[1])
	}
	if calls[2].authorization != "Bearer caller-key" || calls[2].managementKey != "" || calls[2].cookie != "" {
		t.Fatalf("gateway call leaked management credentials: %#v", calls[2])
	}
	for _, call := range calls {
		if call.query != "q=one%20two" {
			t.Fatalf("query changed: %#v", call)
		}
	}
}

// CPA bans a client address after repeated failed management authentications,
// and every hosted page reaches CPA from this process's address.
func TestPluginHostJudgesPageCredentialsWithoutSpendingCPAAttempts(t *testing.T) {
	t.Parallel()
	var managementCalls, rejectedByCPA int
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer synthetic-server-key" || request.Header.Get("X-Management-Key") != "" {
			rejectedByCPA++
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		if request.URL.Path == "/v8/management/config/config-version" {
			writer.Write([]byte("8"))
			return
		}
		managementCalls++
		writer.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()
	client, err := NewClient(server.URL, "synthetic-server-key", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, refused := range []struct {
		header http.Header
		body   string
	}{
		{http.Header{"Authorization": {"Bearer wrong-key"}}, `{"error":"invalid management key"}`},
		{http.Header{"Authorization": {"wrong-key"}}, `{"error":"invalid management key"}`},
		{http.Header{"Authorization": {"Bearer"}}, `{"error":"invalid management key"}`},
		{http.Header{"Authorization": {"Basic synthetic-server-key"}}, `{"error":"invalid management key"}`},
		{http.Header{"X-Management-Key": {"wrong-key"}}, `{"error":"invalid management key"}`},
		{http.Header{"Authorization": {"Bearer wrong-key"}, "X-Management-Key": {"synthetic-server-key"}}, `{"error":"invalid management key"}`},
		{http.Header{"Authorization": {""}}, `{"error":"missing management key"}`},
		{http.Header{"X-Management-Key": {""}}, `{"error":"missing management key"}`},
	} {
		for _, method := range []string{http.MethodGet, http.MethodPut} {
			response, err := client.PluginRoute(context.Background(), method, "/v0/management/config", "", refused.header, nil)
			if err != nil || response.StatusCode != http.StatusUnauthorized || string(response.Body) != refused.body {
				t.Fatalf("%s %#v: status=%d body=%s err=%v", method, refused.header, response.StatusCode, response.Body, err)
			}
		}
	}
	if managementCalls != 0 || rejectedByCPA != 0 {
		t.Fatalf("refused page credentials reached CPA: calls=%d rejected=%d", managementCalls, rejectedByCPA)
	}
	accepted := []http.Header{
		{},
		{"Authorization": {"Bearer synthetic-server-key"}},
		{"Authorization": {"bearer synthetic-server-key"}},
		{"Authorization": {"synthetic-server-key"}},
		{"X-Management-Key": {"synthetic-server-key"}},
		{"Authorization": {""}, "X-Management-Key": {"synthetic-server-key"}},
	}
	for _, header := range accepted {
		response, err := client.PluginRoute(context.Background(), http.MethodGet, "/v0/management/config", "", header, nil)
		if err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("%#v: status=%d err=%v", header, response.StatusCode, err)
		}
	}
	if managementCalls != len(accepted) || rejectedByCPA != 0 {
		t.Fatalf("accepted page credentials: calls=%d rejected=%d", managementCalls, rejectedByCPA)
	}
}

func TestPluginHostTransportNeverFollowsRedirects(t *testing.T) {
	t.Parallel()
	var hasFollowed bool
	target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) { hasFollowed = true }))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/v8/management/config/config-version" {
			writer.Write([]byte("8"))
			return
		}
		writer.Header().Set("Location", target.URL+"/capture")
		writer.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	client, err := NewClient(server.URL, "synthetic-server-key", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.PluginRoute(context.Background(), http.MethodGet, "/v8/management/config", "", nil, nil)
	if err != nil || response.StatusCode != http.StatusTemporaryRedirect || hasFollowed {
		t.Fatalf("redirect followed or lost: response=%#v followed=%v err=%v", response, hasFollowed, err)
	}
}

func TestPluginHostNativeWriteRefusesWithoutLegacyBackup(t *testing.T) {
	t.Parallel()
	writes := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case request.URL.Path == "/v8/management/config/config-version":
			writer.Write([]byte("8"))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml" && request.URL.Query().Get("raw") == "true":
			const legacyYAML = "port: 8317\napi-keys: []\n"
			writer.Header().Set("ETag", storedConfigVersion(legacyYAML))
			writer.Write([]byte(legacyYAML))
		default:
			writes++
			writer.Write([]byte(`{"status":"ok"}`))
		}
	}))
	defer server.Close()
	client, err := NewClient(server.URL, "synthetic-server-key", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.PluginRoute(context.Background(), http.MethodPatch, "/v8/management/config", "", nil, []byte(`{"observability":{"logs":{"debug":true}}}`))
	if !errors.Is(err, ErrConfigBackupUnavailable) || writes != 0 {
		t.Fatalf("legacy config written without a backup: writes=%d err=%v", writes, err)
	}
}

func TestPluginHostTransportBoundsResponseBodies(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/v8/management/config/config-version" {
			writer.Write([]byte("8"))
			return
		}
		chunk := strings.Repeat("x", 1024*1024)
		for i := 0; i < 33; i++ {
			if _, err := io.WriteString(writer, chunk); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	client, err := NewClient(server.URL, "synthetic-server-key", time.Second*5, false)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.PluginResource(context.Background(), "/v0/resource/plugins/example/large", "", nil)
	if err == nil || !strings.Contains(err.Error(), "exceeds") || len(response.Body) != 0 {
		t.Fatalf("oversized body returned: bytes=%d err=%v", len(response.Body), err)
	}
}

type noopPluginConfigBackup struct{}

func (noopPluginConfigBackup) KeepConfig(context.Context, ConfigSnapshot) error { return nil }

func TestPluginListDecodesV8RuntimeIdentityAndOmissions(t *testing.T) {
	t.Parallel()
	const validSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/v8/management/config/config-version":
			_, _ = writer.Write([]byte("8"))
		case "/v8/management/plugins":
			_, _ = writer.Write([]byte(`{
				"plugins_enabled": true,
				"plugins_dir": "plugins",
				"plugins": [
					{
						"id": "alpha",
						"registered": true,
						"enabled": true,
						"effective_enabled": true,
						"priority": 0,
						"fused": false,
						"artifact_sha256": "` + validSHA + `",
						"runtime_generation": 9007199254740993,
						"management_routes": [
							{"method": "GET", "path": "/v0/management/example/status"},
							{"method": "POST", "path": "/v0/management/example/checkin"}
						]
					},
					{
						"id": "fused-plugin",
						"registered": true,
						"enabled": true,
						"effective_enabled": true,
						"priority": -5,
						"fused": true,
						"runtime_generation": "18446744073709551615",
						"management_routes": []
					},
					{
						"id": "unregistered-only",
						"configured": true,
						"registered": false,
						"enabled": true,
						"effective_enabled": false
					}
				]
			}`))
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client, err := NewClient(server.URL, "synthetic-server-key", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	list, err := client.PluginList(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Plugins) != 3 {
		t.Fatalf("plugins len = %d, want 3", len(list.Plugins))
	}

	alpha := list.Plugins[0]
	if alpha.Priority == nil || *alpha.Priority != 0 {
		t.Fatalf("alpha priority = %v, want explicit 0", alpha.Priority)
	}
	if alpha.Fused == nil || *alpha.Fused {
		t.Fatalf("alpha fused = %v, want explicit false", alpha.Fused)
	}
	if alpha.ArtifactSHA256 != validSHA {
		t.Fatalf("alpha sha256 = %q, want %q", alpha.ArtifactSHA256, validSHA)
	}
	if alpha.RuntimeGeneration == nil || *alpha.RuntimeGeneration != 9007199254740993 {
		t.Fatalf("alpha runtime_generation = %v, want 9007199254740993", alpha.RuntimeGeneration)
	}
	if alpha.ManagementRoutes == nil || len(*alpha.ManagementRoutes) != 2 {
		t.Fatalf("alpha management_routes = %#v, want 2 routes", alpha.ManagementRoutes)
	}

	fused := list.Plugins[1]
	if fused.Priority == nil || *fused.Priority != -5 || fused.Fused == nil || !*fused.Fused {
		t.Fatalf("fused plugin priority/fused = %v / %v", fused.Priority, fused.Fused)
	}
	if fused.RuntimeGeneration == nil || *fused.RuntimeGeneration != 18446744073709551615 {
		t.Fatalf("fused runtime_generation = %v, want max uint64 18446744073709551615", fused.RuntimeGeneration)
	}
	if fused.ManagementRoutes == nil || len(*fused.ManagementRoutes) != 0 {
		t.Fatalf("fused management_routes = %#v, want non-nil empty slice", fused.ManagementRoutes)
	}

	unreg := list.Plugins[2]
	if unreg.Priority != nil || unreg.Fused != nil || unreg.ArtifactSHA256 != "" || unreg.RuntimeGeneration != nil || unreg.ManagementRoutes != nil {
		t.Fatalf("unregistered plugin decoded unexpected runtime fields: %#v", unreg)
	}
}

func TestScopedPluginRouteValidationAndHeaderForwarding(t *testing.T) {
	t.Parallel()
	longPluginID := strings.Repeat("a", 128)
	longSubpath := "/" + strings.Repeat("b", 1899)
	for _, valid := range []string{
		"/v8/management/plugin-routes/alpha/example/status",
		"/v8/management/plugin-routes/store/install",
		"/v8/management/plugin-routes/alpha..beta/dotdot/status",
		"/v8/management/plugin-routes/" + longPluginID + longSubpath,
	} {
		if got, ok := PluginRoutePath(valid); !ok || got != valid {
			t.Errorf("PluginRoutePath(%q) = (%q, %v), want (%q, true)", valid, got, ok, valid)
		}
	}
	// Core reservations are keyed by HTTP method when a method is supplied.
	if IsReservedPluginManagementRoute(http.MethodPost, "/v0/management/logs") {
		t.Errorf("POST /v0/management/logs should not be reserved as a core method")
	}
	if !IsReservedPluginManagementRoute(http.MethodGet, "/v0/management/logs") ||
		!IsReservedPluginManagementRoute(http.MethodDelete, "/v0/management/logs") {
		t.Errorf("GET and DELETE /v0/management/logs must remain reserved")
	}
	if IsReservedPluginManagementRoute(http.MethodPost, "/v0/management/plugins/beta/enabled") {
		t.Errorf("POST /v0/management/plugins/beta/enabled should not be reserved (core only reserves PATCH)")
	}
	if !IsReservedPluginManagementRoute(http.MethodPatch, "/v0/management/plugins/beta/enabled") {
		t.Errorf("PATCH /v0/management/plugins/beta/enabled must remain reserved")
	}
	if route, rejection, isScoped := ParseScopedPluginRoute(http.MethodPost, "/v8/management/plugin-routes/alpha/logs", "/v8/management/plugin-routes/alpha/logs"); !isScoped || rejection != nil || route.RoutePath != "/v8/management/plugin-routes/alpha/logs" {
		t.Fatalf("scoped POST /logs = (%#v, %#v, %v), want allowed", route, rejection, isScoped)
	}
	if _, rejection, isScoped := ParseScopedPluginRoute(http.MethodGet, "/v8/management/plugin-routes/alpha/logs", "/v8/management/plugin-routes/alpha/logs"); !isScoped || rejection == nil || rejection.StatusCode != http.StatusNotFound {
		t.Fatalf("scoped GET /logs = (%#v, %v), want 404 reserved", rejection, isScoped)
	}
	for _, invalid := range []string{
		"/v8/management/plugin-routes",
		"/v8/management/plugin-routes/",
		"/v8/management/plugin-routes/alpha",
		"/v8/management/plugin-routes/alpha/",
		"/v8/management/plugin-routes/../config",
		"/v8/management/plugin-routes/./status",
		"/v8/management/plugin-routes/alpha..beta/dotdot/../secret",
		"/v8/management/plugin-routes/alpha/example/status/",
		"/v8/management/plugin-routes/alpha/ex%61mple/status",
		"/v8/management/plugin-routes/alpha/example/status\u00a0",
		"/v8/management/plugin-routes/alpha/config",
		"/v8/management/plugin-routes/alpha/plugins/beta/config",
		"/v8/management/plugin-routes/alpha/anthropic-auth-url",
		"/v8/management/plugin-routes/alpha/customoauth-auth-url",
		"/v8/management/plugin-routes/alpha/api-call",
	} {
		if got, ok := PluginRoutePath(invalid); ok {
			t.Errorf("PluginRoutePath(%q) = %q, want refused", invalid, got)
		}
	}

	const validSHA = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	var forwarded []struct{ path, gen, sha string }
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/v8/management/config/config-version":
			_, _ = writer.Write([]byte("8"))
		case "/v8/management/config.yaml":
			const rawYAML = "config-version: 8\n"
			writer.Header().Set("Content-Type", "application/yaml")
			writer.Header().Set("ETag", storedConfigVersion(rawYAML))
			_, _ = writer.Write([]byte(rawYAML))
		default:
			forwarded = append(forwarded, struct{ path, gen, sha string }{
				path: request.URL.Path,
				gen:  request.Header.Get(PluginHeaderGeneration),
				sha:  request.Header.Get(PluginHeaderSHA256),
			})
			_, _ = writer.Write([]byte(`{"ok":true}`))
		}
	}))
	defer server.Close()

	client, err := NewClient(server.URL, "synthetic-server-key", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	client.WithConfigBackup(noopPluginConfigBackup{})

	for _, bad := range []struct {
		name   string
		header http.Header
		code   string
	}{
		{"missing generation", http.Header{}, "missing_plugin_generation"},
		{"zero generation", http.Header{PluginHeaderGeneration: {"0"}}, "invalid_plugin_generation"},
		{"non-numeric generation", http.Header{PluginHeaderGeneration: {"abc"}}, "invalid_plugin_generation"},
		{"overflow generation", http.Header{PluginHeaderGeneration: {"18446744073709551616"}}, "invalid_plugin_generation"},
		{"duplicate generation", http.Header{PluginHeaderGeneration: {"7", "7"}}, "invalid_plugin_generation"},
		{"empty sha256", http.Header{PluginHeaderGeneration: {"7"}, PluginHeaderSHA256: {""}}, "invalid_plugin_sha256"},
		{"malformed sha256", http.Header{PluginHeaderGeneration: {"7"}, PluginHeaderSHA256: {"not-a-sha"}}, "invalid_plugin_sha256"},
		{"duplicate sha256", http.Header{PluginHeaderGeneration: {"7"}, PluginHeaderSHA256: {validSHA, validSHA}}, "invalid_plugin_sha256"},
	} {
		resp, callErr := client.PluginRoute(context.Background(), http.MethodPost, "/v8/management/plugin-routes/alpha/example/checkin", "", bad.header, []byte(`{}`))
		if callErr != nil || resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(resp.Body), bad.code) {
			t.Fatalf("%s: status=%d body=%s err=%v, want 400 %s", bad.name, resp.StatusCode, resp.Body, callErr, bad.code)
		}
	}
	if len(forwarded) != 0 {
		t.Fatalf("rejected scoped headers reached CPA: %#v", forwarded)
	}

	validHeader := http.Header{
		PluginHeaderGeneration: {" 42 "},
		PluginHeaderSHA256:     {" " + strings.ToUpper(validSHA) + " "},
	}
	resp, err := client.PluginRoute(context.Background(), http.MethodPost, "/v8/management/plugin-routes/alpha/example/checkin", "mode=strict", validHeader, []byte(`{"ok":true}`))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("valid scoped route: status=%d body=%s err=%v", resp.StatusCode, resp.Body, err)
	}
	// Non-scoped surfaces must never leak plugin identity assertion headers.
	if _, err := client.PluginRoute(context.Background(), http.MethodGet, "/v0/management/config", "", validHeader, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := client.PluginResource(context.Background(), "/v0/resource/plugins/alpha/ui", "", validHeader); err != nil {
		t.Fatal(err)
	}
	if len(forwarded) != 3 {
		t.Fatalf("forwarded len = %d, want 3", len(forwarded))
	}
	if forwarded[0].path != "/v8/management/plugin-routes/alpha/example/checkin" || forwarded[0].gen != "42" || forwarded[0].sha != validSHA {
		t.Fatalf("scoped forwarded = %#v", forwarded[0])
	}
	if forwarded[1].gen != "" || forwarded[1].sha != "" || forwarded[2].gen != "" || forwarded[2].sha != "" {
		t.Fatalf("non-scoped calls leaked assertion headers: %#v", forwarded[1:])
	}
}

func TestInvokeAndResolvePluginScopedRoute(t *testing.T) {
	t.Parallel()
	const alphaSHA = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	var scopedCalls []struct{ path, gen, sha string }
	pluginsPayload := `{
		"plugins_enabled": true,
		"plugins_dir": "plugins",
		"plugins": [
			{
				"id": "alpha",
				"registered": true,
				"enabled": true,
				"effective_enabled": true,
				"priority": 10,
				"fused": false,
				"artifact_sha256": "` + alphaSHA + `",
				"runtime_generation": 501,
				"management_routes": [{"method": "GET", "path": "/v0/management/example/status"}]
			},
			{
				"id": "beta",
				"registered": true,
				"enabled": true,
				"effective_enabled": true,
				"priority": 5,
				"fused": false,
				"runtime_generation": 502,
				"management_routes": [{"method": "GET", "path": "/v0/management/beta/only"}]
			},
			{
				"id": "fused-one",
				"registered": true,
				"enabled": true,
				"effective_enabled": true,
				"fused": true,
				"runtime_generation": 503,
				"management_routes": []
			},
			{
				"id": "disabled-one",
				"registered": true,
				"enabled": false,
				"effective_enabled": false,
				"fused": false,
				"runtime_generation": 504,
				"management_routes": []
			}
		]
	}`
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/v8/management/config/config-version":
			_, _ = writer.Write([]byte("8"))
		case "/v8/management/plugins":
			_, _ = writer.Write([]byte(pluginsPayload))
		default:
			scopedCalls = append(scopedCalls, struct{ path, gen, sha string }{
				path: request.URL.Path,
				gen:  request.Header.Get(PluginHeaderGeneration),
				sha:  request.Header.Get(PluginHeaderSHA256),
			})
			_, _ = writer.Write([]byte(`{"owner":"alpha"}`))
		}
	}))
	defer server.Close()

	client, err := NewClient(server.URL, "synthetic-server-key", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := client.InvokePluginRoute(context.Background(), "alpha", http.MethodGet, "/example/status", "", nil, nil)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("InvokePluginRoute(alpha): status=%d body=%s err=%v", resp.StatusCode, resp.Body, err)
	}
	if len(scopedCalls) != 1 || scopedCalls[0].path != "/v8/management/plugin-routes/alpha/example/status" || scopedCalls[0].gen != "501" || scopedCalls[0].sha != alphaSHA {
		t.Fatalf("InvokePluginRoute forwarded = %#v", scopedCalls)
	}

	// Owner mismatch, fused plugin, disabled plugin, stale generation, and artifact mismatch are caught before dispatch.
	for _, tc := range []struct {
		name     string
		pluginID string
		subpath  string
		header   http.Header
		status   int
		code     string
	}{
		{"owner mismatch", "beta", "/example/status", nil, http.StatusConflict, "plugin_route_owner_mismatch"},
		{"fused plugin", "fused-one", "/fused/status", nil, http.StatusConflict, "plugin_fused"},
		{"disabled plugin", "disabled-one", "/disabled/status", nil, http.StatusNotFound, "plugin_route_not_found"},
		{"stale caller generation", "alpha", "/example/status", http.Header{PluginHeaderGeneration: {"500"}}, http.StatusConflict, "plugin_generation_mismatch"},
		{"mismatched caller sha256", "alpha", "/example/status", http.Header{PluginHeaderSHA256: {strings.Repeat("d", 64)}}, http.StatusConflict, "plugin_artifact_mismatch"},
		{"reserved core path", "alpha", "/config", nil, http.StatusNotFound, "plugin_route_not_found"},
		{"reserved auth-url", "alpha", "/customoauth-auth-url", nil, http.StatusNotFound, "plugin_route_not_found"},
		{"missing target with generation assertion", "missing-plugin", "/missing/status", http.Header{PluginHeaderGeneration: {"501"}}, http.StatusConflict, "plugin_generation_mismatch"},
		{"missing target on v8 gateway", "missing-plugin", "/missing/status", nil, http.StatusNotFound, "plugin_route_not_found"},
		{"non-wire-safe utf8 with generation assertion", "alpha", "/example/café", http.Header{PluginHeaderGeneration: {"501"}}, http.StatusBadRequest, "invalid_plugin_route_path"},
	} {
		before := len(scopedCalls)
		got, callErr := client.InvokePluginRoute(context.Background(), tc.pluginID, http.MethodGet, tc.subpath, "", tc.header, nil)
		if callErr != nil || got.StatusCode != tc.status || !strings.Contains(string(got.Body), `"error":"`+tc.code+`"`) {
			t.Fatalf("%s: status=%d body=%s err=%v, want %d %s", tc.name, got.StatusCode, got.Body, callErr, tc.status, tc.code)
		}
		if len(scopedCalls) != before {
			t.Fatalf("%s dispatched upstream unexpectedly", tc.name)
		}
	}
}

func TestResolvePluginScopedRouteExactMethodOwnerPrecedenceAndFailClosed(t *testing.T) {
	t.Parallel()
	const alphaSHA = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	const betaSHA = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	pluginsStatus := http.StatusOK
	pluginsPayload := `{
		"plugins_enabled": true,
		"plugins_dir": "plugins",
		"plugins": [
			{
				"id": "alpha",
				"registered": true,
				"enabled": true,
				"effective_enabled": true,
				"fused": false,
				"artifact_sha256": "` + alphaSHA + `",
				"runtime_generation": 601,
				"management_routes": [
					{"method": "GET", "path": "/v0/management/example/status"},
					{"method": "POST", "path": "/v0/management/plugins/beta/sync"}
				]
			},
			{
				"id": "beta",
				"registered": true,
				"enabled": true,
				"effective_enabled": true,
				"fused": false,
				"artifact_sha256": "` + betaSHA + `",
				"runtime_generation": 602,
				"management_routes": [
					{"method": "HEAD", "path": "/v0/management/example/status"}
				]
			},
			{
				"id": "no-gen",
				"registered": true,
				"enabled": true,
				"effective_enabled": true,
				"fused": false,
				"management_routes": []
			}
		]
	}`
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/v8/management/config/config-version":
			_, _ = writer.Write([]byte("8"))
		case "/v8/management/plugins":
			writer.WriteHeader(pluginsStatus)
			if pluginsStatus == http.StatusOK {
				_, _ = writer.Write([]byte(pluginsPayload))
			} else {
				_, _ = writer.Write([]byte(`{"error":"unavailable"}`))
			}
		default:
			calls = append(calls, request.Method+" "+request.URL.Path)
			_, _ = writer.Write([]byte(`{"ok":true}`))
		}
	}))
	defer server.Close()

	client, err := NewClient(server.URL, "synthetic-server-key", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}

	// Exact method match: beta's HEAD declaration must not be claimed by alpha's GET.
	resp, err := client.InvokePluginRoute(context.Background(), "beta", http.MethodHead, "/example/status", "", nil, nil)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("HEAD beta /example/status: status=%d body=%s err=%v", resp.StatusCode, resp.Body, err)
	}
	if len(calls) != 1 || calls[0] != "HEAD /v8/management/plugin-routes/beta/example/status" {
		t.Fatalf("HEAD dispatch calls = %#v", calls)
	}

	// Advertised owner takes precedence over `/plugins/<id>` path hint on ownerless calls.
	resolved, resolvedHdr, upgraded, rejection, err := client.ResolvePluginScopedRoute(
		context.Background(), "", http.MethodPost, "/v0/management/plugins/beta/sync", nil,
	)
	if err != nil || rejection != nil || !upgraded || resolved.PluginID != "alpha" || resolved.RoutePath != "/v8/management/plugin-routes/alpha/plugins/beta/sync" || resolvedHdr.Get(PluginHeaderGeneration) != "601" {
		t.Fatalf("owner precedence = (%#v, %#v, %v, %#v, %v)", resolved, resolvedHdr, upgraded, rejection, err)
	}

	// Non-wire-safe UTF-8 path without caller assertions preserves legacy passthrough rather than producing CPA 400.
	_, _, upgraded, rejection, err = client.ResolvePluginScopedRoute(
		context.Background(), "alpha", http.MethodGet, "/v0/management/example/café", nil,
	)
	if err != nil || rejection != nil || upgraded {
		t.Fatalf("utf8 legacy passthrough = (upgraded=%v, rejection=%#v, err=%v), want legacy fallback", upgraded, rejection, err)
	}

	// Reserved core legacy routes fail closed when explicit assertion headers are supplied,
	// while assertion-free calls keep existing legacy passthrough.
	_, _, upgraded, rejection, err = client.ResolvePluginScopedRoute(
		context.Background(), "", http.MethodGet, "/v0/management/config",
		http.Header{PluginHeaderGeneration: {"601"}},
	)
	if err != nil || upgraded || rejection == nil || rejection.StatusCode != http.StatusBadRequest || !strings.Contains(string(rejection.Body), `"error":"invalid_plugin_route_path"`) {
		t.Fatalf("reserved route with assertion = (upgraded=%v, rejection=%#v, err=%v), want 400 invalid_plugin_route_path", upgraded, rejection, err)
	}
	_, _, upgraded, rejection, err = client.ResolvePluginScopedRoute(
		context.Background(), "", http.MethodGet, "/v0/management/config", nil,
	)
	if err != nil || rejection != nil || upgraded {
		t.Fatalf("reserved route without assertion = (upgraded=%v, rejection=%#v, err=%v), want legacy passthrough", upgraded, rejection, err)
	}

	// Non-canonical legacy path (e.g. containing `..` inside a segment) refuses explicit assertion headers
	// instead of silently dropping them, while still passing through legacy calls without assertions.
	_, _, upgraded, rejection, err = client.ResolvePluginScopedRoute(
		context.Background(), "", http.MethodGet, "/v0/management/example/version..info",
		http.Header{PluginHeaderGeneration: {"601"}},
	)
	if err != nil || upgraded || rejection == nil || rejection.StatusCode != http.StatusBadRequest || !strings.Contains(string(rejection.Body), `"error":"invalid_plugin_route_path"`) {
		t.Fatalf("non-canonical with assertion = (upgraded=%v, rejection=%#v, err=%v), want 400 invalid_plugin_route_path", upgraded, rejection, err)
	}
	_, _, upgraded, rejection, err = client.ResolvePluginScopedRoute(
		context.Background(), "", http.MethodGet, "/v0/management/example/version..info", nil,
	)
	if err != nil || rejection != nil || upgraded {
		t.Fatalf("non-canonical without assertion = (upgraded=%v, rejection=%#v, err=%v), want legacy passthrough", upgraded, rejection, err)
	}

	// Completely unattributed, assertion-free legacy call on a v8 gateway passes through unscoped.
	_, _, upgraded, rejection, err = client.ResolvePluginScopedRoute(
		context.Background(), "", http.MethodGet, "/v0/management/unlisted-legacy/status", nil,
	)
	if err != nil || rejection != nil || upgraded {
		t.Fatalf("unattributed assertion-free call = (upgraded=%v, rejection=%#v, err=%v), want legacy passthrough", upgraded, rejection, err)
	}

	// Unresolved runtime_generation on a v8 gateway fails closed instead of falling back to unscoped dispatch.
	before := len(calls)
	noGenResp, err := client.InvokePluginRoute(context.Background(), "no-gen", http.MethodGet, "/no-gen/status", "", nil, nil)
	if err != nil || noGenResp.StatusCode != http.StatusConflict || !strings.Contains(string(noGenResp.Body), `"error":"plugin_generation_mismatch"`) {
		t.Fatalf("no-gen invoke = (status=%d, body=%s, err=%v), want 409 plugin_generation_mismatch", noGenResp.StatusCode, noGenResp.Body, err)
	}
	if len(calls) != before {
		t.Fatalf("no-gen dispatched unscoped upstream: %#v", calls)
	}

	// Transient 503 on /v8/management/plugins fails closed (propagates error rather than downgrading).
	pluginsStatus = http.StatusServiceUnavailable
	_, _, upgraded, rejection, err = client.ResolvePluginScopedRoute(
		context.Background(), "alpha", http.MethodGet, "/v0/management/example/status", nil,
	)
	if err == nil || upgraded || rejection != nil {
		t.Fatalf("503 plugin list = (upgraded=%v, rejection=%#v, err=%v), want error", upgraded, rejection, err)
	}

	// Missing capability (404) on an older gateway falls back when no caller assertion is present,
	// and refuses when the caller supplies an explicit generation assertion.
	pluginsStatus = http.StatusNotFound
	_, _, upgraded, rejection, err = client.ResolvePluginScopedRoute(
		context.Background(), "alpha", http.MethodGet, "/v0/management/example/status", nil,
	)
	if err != nil || rejection != nil || upgraded {
		t.Fatalf("404 without assertion = (upgraded=%v, rejection=%#v, err=%v), want legacy fallback", upgraded, rejection, err)
	}
	_, _, upgraded, rejection, err = client.ResolvePluginScopedRoute(
		context.Background(), "alpha", http.MethodGet, "/v0/management/example/status",
		http.Header{PluginHeaderGeneration: {"601"}},
	)
	if err != nil || upgraded || rejection == nil || rejection.StatusCode != http.StatusConflict || !strings.Contains(string(rejection.Body), `"error":"plugin_generation_mismatch"`) {
		t.Fatalf("404 with assertion = (upgraded=%v, rejection=%#v, err=%v), want 409 plugin_generation_mismatch", upgraded, rejection, err)
	}
}
