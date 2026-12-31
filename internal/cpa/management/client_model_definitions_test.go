package management

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStaticModelDefinitionsAllowsOnlyFixedChannels(t *testing.T) {
	t.Parallel()
	calls := 0
	server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls++
		if request.URL.Path != "/v8/management/routing/model-definitions/codex" {
			t.Errorf("unexpected path: %s", request.URL.Path)
		}
		io.WriteString(writer, `{"models":[{"id":"gpt-5","name":"GPT-5","secret":"discarded"}]}`)
	}))
	defer server.Close()
	client, err := NewClient(server.URL, "management-fixture", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	models, err := client.StaticModelDefinitions(context.Background(), "codex")
	if err != nil || len(models) != 1 || models[0].ID != "gpt-5" {
		t.Fatalf("models=%#v err=%v", models, err)
	}
	for _, channel := range []string{"unknown", "../config", "https://example.test", "codex?secret=1", "codex/../../config"} {
		if _, err := client.StaticModelDefinitions(context.Background(), channel); err == nil {
			t.Errorf("accepted channel %q", channel)
		}
	}
	if calls != 1 {
		t.Fatalf("invalid channels reached CPA: %d", calls)
	}
}

func TestRefreshPluginModels(t *testing.T) {
	t.Parallel()
	var (
		status      atomic.Int32
		response    atomic.Value
		configReads atomic.Int32
		modelReads  atomic.Int32
	)
	status.Store(http.StatusOK)
	response.Store(`{"status":"ok","plugin_id":"workbuddy","refreshed_auths":2,"registered_models":15}`)

	server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case request.URL.Path == "/v8/management/config.yaml":
			configReads.Add(1)
			writer.WriteHeader(http.StatusInternalServerError)
		case request.URL.Path == "/v8/management/credentials/models":
			modelReads.Add(1)
			io.WriteString(writer, `{"models":[{"id":"model-a"}]}`)
		case request.Method == http.MethodPost && request.URL.Path == "/v8/management/plugins/workbuddy/models/refresh":
			body, _ := io.ReadAll(request.Body)
			if len(body) != 0 {
				t.Errorf("expected empty body for per-plugin refresh, got %q", string(body))
			}
			writer.WriteHeader(int(status.Load()))
			io.WriteString(writer, response.Load().(string))
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	client, err := NewClient(server.URL, "management-fixture", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	// Populate the per-credential model cache, then verify RefreshPluginModels invalidates it
	// without touching config.yaml.
	authFile := AuthFile{Name: "acct.json", ModTime: json.RawMessage(`"2026-01-01T00:00:00Z"`)}
	if _, err := client.AuthFileModelsForFile(context.Background(), authFile); err != nil {
		t.Fatal(err)
	}
	if _, err := client.AuthFileModelsForFile(context.Background(), authFile); err != nil {
		t.Fatal(err)
	}
	if modelReads.Load() != 1 {
		t.Fatalf("expected cached model read count 1, got %d", modelReads.Load())
	}

	got, err := client.RefreshPluginModels(context.Background(), "workbuddy")
	if err != nil {
		t.Fatalf("RefreshPluginModels failed: %v", err)
	}
	if got.PluginID != "workbuddy" || got.RefreshedAuths != 2 || got.RegisteredModels != 15 {
		t.Fatalf("got = %#v", got)
	}
	if configReads.Load() != 0 {
		t.Fatalf("runtime refresh must not read/backup config.yaml; reads=%d", configReads.Load())
	}
	if _, err := client.AuthFileModelsForFile(context.Background(), authFile); err != nil {
		t.Fatal(err)
	}
	if modelReads.Load() != 2 {
		t.Fatalf("expected model cache invalidation after refresh, reads=%d", modelReads.Load())
	}

	// Structured CPA v8.1.42 errors keep their status and error body, and even
	// 4xx failures (such as 409 plugin_fused or a plugin-supplied 429) invalidate
	// cached per-credential model lists because partial registrations may have run.
	for _, tc := range []struct {
		code int
		body string
	}{
		{http.StatusNotFound, `{"error":"plugin_not_found","message":"plugin not found or disabled"}`},
		{http.StatusConflict, `{"error":"plugin_fused","message":"plugin is fused"}`},
		{http.StatusTooManyRequests, `{"error":"plugin_model_refresh_failed","message":"rate limited"}`},
		{http.StatusServiceUnavailable, `{"error":"plugin_model_refresh_unavailable","message":"plugin model refresh is unavailable"}`},
		{http.StatusBadGateway, `{"error":"plugin_model_refresh_failed","message":"plugin failed"}`},
	} {
		// Prime the per-credential model cache before each failure and assert the
		// next read refetches rather than returning stale cached models.
		readsBefore := modelReads.Load()
		if _, err := client.AuthFileModelsForFile(context.Background(), authFile); err != nil {
			t.Fatal(err)
		}
		if _, err := client.AuthFileModelsForFile(context.Background(), authFile); err != nil {
			t.Fatal(err)
		}
		primedReads := modelReads.Load()
		if primedReads > readsBefore+1 {
			t.Fatalf("status %d: expected primed cache hit, reads=%d->%d", tc.code, readsBefore, primedReads)
		}
		status.Store(int32(tc.code))
		response.Store(tc.body)
		_, err := client.RefreshPluginModels(context.Background(), "workbuddy")
		var httpErr *HTTPError
		if !errors.As(err, &httpErr) || httpErr.StatusCode != tc.code || !strings.Contains(httpErr.Body, tc.body) {
			t.Fatalf("status %d: err = %v", tc.code, err)
		}
		if _, err := client.AuthFileModelsForFile(context.Background(), authFile); err != nil {
			t.Fatal(err)
		}
		if modelReads.Load() != primedReads+1 {
			t.Fatalf("status %d: expected model cache invalidation on error, reads=%d want %d", tc.code, modelReads.Load(), primedReads+1)
		}
	}

	// Gateways below v8.1.42 answer 404/405/501 without a plugin error code (IsMissingCapability).
	for _, code := range []int{http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented} {
		status.Store(int32(code))
		response.Store("404 page not found")
		_, err := client.RefreshPluginModels(context.Background(), "workbuddy")
		if !IsMissingCapability(err) {
			t.Fatalf("status %d: want IsMissingCapability=true, got %v", code, err)
		}
	}

	if _, err := client.RefreshPluginModels(context.Background(), "   "); err == nil {
		t.Fatal("expected error for blank plugin id")
	}
}

func TestRefreshModelCatalogsPluginOptions(t *testing.T) {
	t.Parallel()
	var (
		lastBody        atomic.Value
		lastContentType atomic.Value
		status          atomic.Int32
		response        atomic.Value
	)
	lastBody.Store("")
	lastContentType.Store("")
	status.Store(http.StatusOK)
	response.Store(`{"ok":true,"catalogs":{"catalog":{"refreshed":true},"codex-catalog":{"refreshed":true},"devin-catalog":{"skipped":true}},"plugins":[{"plugin_id":"workbuddy","refreshed_auths":2,"registered_models":9}]}`)

	server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/v8/management/routing/model-definitions/refresh" {
			http.NotFound(writer, request)
			return
		}
		raw, _ := io.ReadAll(request.Body)
		lastBody.Store(string(raw))
		lastContentType.Store(request.Header.Get("Content-Type"))
		writer.WriteHeader(int(status.Load()))
		io.WriteString(writer, response.Load().(string))
	}))
	defer server.Close()

	client, err := NewClient(server.URL, "management-fixture", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}

	// Default call without options sends empty body.
	status.Store(http.StatusOK)
	response.Store(`{"ok":true,"error":"https://secret.invalid?token=raw","catalogs":{"catalog":{"refreshed":true},"codex-catalog":{"refreshed":true},"devin-catalog":{"skipped":true}}}`)
	res, _, err := client.RefreshModelCatalogs(context.Background())
	if err != nil {
		t.Fatalf("default RefreshModelCatalogs failed: %v", err)
	}
	if lastBody.Load().(string) != "" || lastContentType.Load().(string) != "" {
		t.Fatalf("default call sent unexpected body=%q contentType=%q", lastBody.Load(), lastContentType.Load())
	}
	if res.Plugins != nil || res.Error != "" {
		t.Fatalf("legacy response should have nil Plugins and scrubbed Error, got %#v", res)
	}

	// IncludePlugins sends JSON body and decodes plugins array on CPA v8.1.42+.
	response.Store(`{"ok":true,"catalogs":{"catalog":{"refreshed":true},"codex-catalog":{"refreshed":true},"devin-catalog":{"skipped":true}},"plugins":[{"plugin_id":"workbuddy","refreshed_auths":2,"registered_models":9}]}`)
	res, _, err = client.RefreshModelCatalogs(context.Background(), ModelCatalogRefreshRequest{IncludePlugins: true})
	if err != nil {
		t.Fatalf("IncludePlugins failed: %v", err)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(lastBody.Load().(string)), &sent); err != nil || sent["include_plugins"] != true {
		t.Fatalf("sent body = %q", lastBody.Load())
	}
	if res.Plugins == nil || len(*res.Plugins) != 1 || (*res.Plugins)[0] != (PluginModelRefreshResult{PluginID: "workbuddy", RefreshedAuths: 2, RegisteredModels: 9}) {
		t.Fatalf("decoded plugins = %#v", res.Plugins)
	}

	// Gateway below v8.1.42 ignores body and omits plugins; refresh succeeds unchanged.
	response.Store(`{"ok":true,"catalogs":{"catalog":{"refreshed":true},"codex-catalog":{"refreshed":true},"devin-catalog":{"skipped":true}}}`)
	res, _, err = client.RefreshModelCatalogs(context.Background(), ModelCatalogRefreshRequest{IncludePlugins: true})
	if err != nil || res.Plugins != nil {
		t.Fatalf("legacy gateway with include_plugins: res=%#v err=%v", res, err)
	}

	// Partial 502 plugin failure preserves allowlisted error code and successful plugins while scrubbing prose.
	status.Store(http.StatusBadGateway)
	response.Store(`{"ok":false,"error":"plugin_model_refresh_failed","message":"secret-upstream-detail","catalogs":{"catalog":{"refreshed":true},"codex-catalog":{"refreshed":true},"devin-catalog":{"skipped":true}},"plugins":[{"plugin_id":"alpha","refreshed_auths":1,"registered_models":4}]}`)
	res, meta, err := client.RefreshModelCatalogs(context.Background(), ModelCatalogRefreshRequest{IncludePlugins: true})
	if err != nil || meta.StatusCode != http.StatusBadGateway || res.Error != "plugin_model_refresh_failed" || res.Plugins == nil || len(*res.Plugins) != 1 {
		t.Fatalf("502 plugin failure: res=%#v meta=%#v err=%v", res, meta, err)
	}

	// Non-502 partial failures (such as 504 on a plugin deadline, or 403 from an expired
	// plugin credential) preserve catalogs and plugins even when the JSON payload exceeds
	// the 16 KiB generic error-body cap.
	for _, partialCode := range []int32{http.StatusGatewayTimeout, http.StatusForbidden} {
		status.Store(partialCode)
		response.Store(strings.Repeat(" ", 20*1024) + `{"ok":false,"error":"plugin_model_refresh_failed","message":"secret-timeout-detail","catalogs":{"catalog":{"refreshed":true},"codex-catalog":{"refreshed":true},"devin-catalog":{"skipped":true}},"plugins":[{"plugin_id":"alpha","refreshed_auths":1,"registered_models":4}]}`)
		res, meta, err = client.RefreshModelCatalogs(context.Background(), ModelCatalogRefreshRequest{IncludePlugins: true})
		if err != nil || meta.StatusCode != int(partialCode) || res.Error != "plugin_model_refresh_failed" || len(res.Catalogs) != 3 || res.Plugins == nil || len(*res.Plugins) != 1 || (*res.Plugins)[0].PluginID != "alpha" {
			t.Fatalf("%d partial plugin failure: res=%#v meta=%#v err=%v", partialCode, res, meta, err)
		}
	}

	// Genuine management 401/403 without catalogs stays a sanitized error.
	status.Store(http.StatusForbidden)
	response.Store(`{"error":"forbidden","message":"management key rejected"}`)
	_, _, err = client.RefreshModelCatalogs(context.Background(), ModelCatalogRefreshRequest{IncludePlugins: true})
	var authErr *HTTPError
	if !errors.As(err, &authErr) || authErr.StatusCode != http.StatusForbidden || authErr.Body != "" {
		t.Fatalf("403 without catalogs: err=%v", err)
	}

	// Non-502 structured plugin error without catalogs preserves only the allowlisted code without raw message prose.
	status.Store(http.StatusConflict)
	response.Store(`{"ok":false,"error":"plugin_fused","message":"raw-secret-message"}`)
	_, _, err = client.RefreshModelCatalogs(context.Background(), ModelCatalogRefreshRequest{PluginID: "workbuddy"})
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusConflict || httpErr.Body != `{"error":"plugin_fused"}` {
		t.Fatalf("409 plugin_fused: err=%v", err)
	}

	// Non-allowlisted error body stays stripped.
	status.Store(http.StatusBadRequest)
	response.Store(`{"error":"https://catalog-fixture.invalid/models?token=secret"}`)
	_, _, err = client.RefreshModelCatalogs(context.Background(), ModelCatalogRefreshRequest{IncludePlugins: true})
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusBadRequest || httpErr.Body != "" {
		t.Fatalf("400 non-allowlisted error leaked body: %v", err)
	}
}
