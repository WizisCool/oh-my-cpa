package api

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/configyaml"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

func TestStateCoordinatorHTTPProviderAndKeyWriteBehindCoalescing(t *testing.T) {
	fixture := newProviderTestFixture(t)
	if err := fixture.handler.EnableStateCoordinator(context.Background(), StateCoordinatorOptions{
		DebounceWindow: 40 * time.Millisecond,
		MaxBatchWait:   500 * time.Millisecond,
	}); err != nil {
		t.Fatalf("EnableStateCoordinator failed: %v", err)
	}
	t.Cleanup(func() { fixture.handler.CloseStateCoordinator(context.Background()) })

	// 1. Verify /management/state returns { version: 1, data: ... } with zero secret leakage.
	resp, rawState := getJSON(t, fixture.client, fixture.baseURL+"/omc/api/v1/management/state")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /management/state status = %d body = %s", resp.StatusCode, rawState)
	}
	if strings.Contains(string(rawState), "sk-codex-secret-key-9999") || strings.Contains(string(rawState), "sk-original-key-1") {
		t.Fatalf("GET /management/state leaked secret material: %s", rawState)
	}
	var stateEnv struct {
		Version uint64                `json:"version"`
		Data    SafeProjectedStateDTO `json:"data"`
	}
	if err := json.Unmarshal(rawState, &stateEnv); err != nil {
		t.Fatalf("decode state envelope: %v", err)
	}
	if stateEnv.Version != 1 {
		t.Fatalf("bootstrap version = %d, want 1", stateEnv.Version)
	}

	// 2. Open SSE /api/events stream and verify initial `ready` frame.
	sseCtx, cancelSSE := context.WithCancel(context.Background())
	defer cancelSSE()
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, fixture.baseURL+"/omc/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	sseResp, err := fixture.client.Do(sseReq)
	if err != nil {
		t.Fatalf("open /api/events: %v", err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("/api/events status = %d, want 200", sseResp.StatusCode)
	}

	frames := readSSEFrames(sseResp)
	select {
	case first := <-frames:
		if first.event != "ready" {
			t.Fatalf("first SSE event = %q, want ready", first.event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SSE ready frame")
	}

	// 3. Burst 5 rapid codex toggles inside 40ms debounce window; verify immediate HTTP 200
	// and coalescing into 1 upstream CPA write.
	fixture.state.mu.Lock()
	putsBefore := fixture.state.putCount
	fixture.state.mu.Unlock()

	for i := range 5 {
		disabled := i%2 == 0 // i=0:true, 1:false, 2:true, 3:false, 4:true
		body := fmt.Sprintf(`{"family":"codex","index":0,"disabled":%t}`, disabled)
		r, p := doJSON(t, fixture.client, http.MethodPatch, fixture.baseURL+"/omc/api/v1/management/providers/status", body)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("toggle %d status = %d body = %s", i, r.StatusCode, p)
		}
	}

	select {
	case synced := <-frames:
		if synced.event != "state_sync" {
			t.Fatalf("expected state_sync SSE frame, got %+v", synced)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for coalesced state_sync SSE frame")
	}

	fixture.state.mu.Lock()
	putsDelta := fixture.state.putCount - putsBefore
	codexExcluded := fixture.state.codexProviders[0]["excluded-models"]
	fixture.state.mu.Unlock()
	if putsDelta != 1 {
		t.Fatalf("expected 5 rapid toggles to coalesce into 1 CPA write, got %d", putsDelta)
	}
	if !strings.Contains(fmt.Sprintf("%v", codexExcluded), "*") {
		t.Fatalf("expected codex-0 excluded-models to contain *, got %#v", codexExcluded)
	}

	// 4. Verify client API key create + in-place update + delete over Write-Behind.
	rCreate, pCreate := doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+"/omc/api/v1/management/api-keys", `{"key":"sk-wb-key-alpha"}`)
	if rCreate.StatusCode != http.StatusOK || strings.Contains(string(pCreate), "sk-wb-key-alpha") {
		t.Fatalf("create key failed or leaked raw key: %d %s", rCreate.StatusCode, pCreate)
	}
	rUpdate, pUpdate := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+"/omc/api/v1/management/api-keys/2", `{"key":"sk-wb-key-beta"}`)
	if rUpdate.StatusCode != http.StatusOK || strings.Contains(string(pUpdate), "sk-wb-key-beta") {
		t.Fatalf("update key failed or leaked raw key: %d %s", rUpdate.StatusCode, pUpdate)
	}

	select {
	case synced := <-frames:
		if synced.event != "state_sync" {
			t.Fatalf("expected state_sync for client keys batch, got %+v", synced)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for client keys state_sync frame")
	}

	fixture.state.mu.Lock()
	clientKeysSnapshot := append([]string(nil), fixture.state.clientKeys...)
	fixture.state.mu.Unlock()
	if len(clientKeysSnapshot) != 3 || clientKeysSnapshot[2] != "sk-wb-key-beta" {
		t.Fatalf("coalesced client keys in CPA = %#v, want 3 keys ending in sk-wb-key-beta", clientKeysSnapshot)
	}
}

func TestStateCoordinatorSSESyncErrorRollbackAndSecretRedaction(t *testing.T) {
	fixture := &configFixtureCPA{}
	var capturedHandler *Handler
	client, baseURL, _ := startDashboardTestServer(t, fixture.serve, func(h *Handler) {
		capturedHandler = h
	})
	if err := capturedHandler.EnableStateCoordinator(context.Background(), StateCoordinatorOptions{
		DebounceWindow: 35 * time.Millisecond,
		MaxBatchWait:   500 * time.Millisecond,
	}); err != nil {
		t.Fatalf("EnableStateCoordinator failed: %v", err)
	}
	t.Cleanup(func() { capturedHandler.CloseStateCoordinator(context.Background()) })

	sseCtx, cancelSSE := context.WithCancel(context.Background())
	defer cancelSSE()
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, baseURL+"/omc/api/v1/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	sseResp, err := client.Do(sseReq)
	if err != nil {
		t.Fatalf("open /api/v1/events: %v", err)
	}
	defer sseResp.Body.Close()

	frames := readSSEFrames(sseResp)
	select {
	case first := <-frames:
		if first.event != "ready" {
			t.Fatalf("first SSE event = %q, want ready", first.event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SSE ready frame")
	}

	// Make upstream CPA reject writes while quoting secrets from the stored document.
	fixture.mu.Lock()
	fixture.yamlData = configFixtureYAML + "api-keys:\n    codex:\n        - api-key: secret-codex-key\n"
	fixture.rejectWrites = true
	fixture.rejectMessage = "invalid debug flag near top-secret-management-key and secret-codex-key"
	fixture.mu.Unlock()
	if err := capturedHandler.stateCoord.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Optimistic PUT returns HTTP 200 immediately with debug=true in memory.
	putResp, putPayload := doJSON(t, client, http.MethodPut, baseURL+"/omc/api/v1/management/config/debug", `{"value":true}`)
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /management/config/debug status = %d body = %s", putResp.StatusCode, putPayload)
	}

	// Background flush fails -> coordinator reloads authoritative debug=false from CPA
	// and broadcasts sanitized sync_error over SSE.
	select {
	case errFrame := <-frames:
		if errFrame.event != "sync_error" {
			t.Fatalf("expected sync_error SSE frame, got %+v", errFrame)
		}
		for _, secret := range []string{"top-secret-management-key", "secret-codex-key", "secret-gemini-key"} {
			if strings.Contains(errFrame.data, secret) {
				t.Fatalf("SSE sync_error leaked stored secret %q: %s", secret, errFrame.data)
			}
		}
		var payload struct {
			Type    string                `json:"type"`
			Version uint64                `json:"version"`
			Code    string                `json:"code"`
			Scopes  []string              `json:"scopes"`
			Data    SafeProjectedStateDTO `json:"data"`
		}
		if err := json.Unmarshal([]byte(errFrame.data), &payload); err != nil {
			t.Fatalf("decode sync_error payload: %v (%s)", err, errFrame.data)
		}
		if payload.Code != "config_rejected" {
			t.Fatalf("sync_error code = %q, want config_rejected", payload.Code)
		}
		if payload.Data.Scalars.Debug {
			t.Fatal("sync_error snapshot did not roll back debug to authoritative false")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SSE sync_error frame")
	}

	// Subsequent <1ms GET /management/config must return rolled-back debug=false.
	_, cfgRaw := getJSON(t, client, baseURL+"/omc/api/v1/management/config")
	var cfgRes struct {
		Scalars struct {
			Debug bool `json:"debug"`
		} `json:"scalars"`
	}
	if err := json.Unmarshal(cfgRaw, &cfgRes); err != nil {
		t.Fatal(err)
	}
	if cfgRes.Scalars.Debug {
		t.Fatal("GET /management/config still reports optimistic debug=true after rollback")
	}
}

func TestStateCoordinatorAuthFileStatusWriteBehindCoalescing(t *testing.T) {
	var (
		mu          sync.Mutex
		patchCount  int
		curDisabled = map[string]bool{"codex-a.json": false, "claude-b.json": false}
		appHandler  *Handler
	)
	client, baseURL, _ := startDashboardTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch {
		case request.URL.Path == "/v8/management/config/config-version":
			_, _ = writer.Write([]byte(`8`))
		case request.URL.Path == "/v8/management/config.yaml":
			const rawYAML = "observability:\n  logs:\n    debug: false\n"
			writer.Header().Set("Content-Type", "application/yaml")
			writer.Header().Set("ETag", rawConfigYAMLTag(rawYAML))
			_, _ = writer.Write([]byte(rawYAML))
		case request.URL.Path == "/v8/management/config":
			_, _ = writer.Write([]byte(`{"observability":{"logs":{"debug":false}}}`))
		case request.URL.Path == "/v8/management/credentials" && request.Method == http.MethodGet:
			mu.Lock()
			dA, dB := curDisabled["codex-a.json"], curDisabled["claude-b.json"]
			mu.Unlock()
			_, _ = fmt.Fprintf(writer, `{"files":[{"name":"codex-a.json","auth_index":"idx-a","provider":"codex","disabled":%t},{"name":"claude-b.json","auth_index":"idx-b","provider":"claude","disabled":%t}]}`, dA, dB)
		case request.URL.Path == "/v8/management/credentials/status" && request.Method == http.MethodPatch:
			var body struct {
				Name     string `json:"name"`
				Disabled bool   `json:"disabled"`
			}
			_ = json.NewDecoder(request.Body).Decode(&body)
			mu.Lock()
			patchCount++
			curDisabled[body.Name] = body.Disabled
			mu.Unlock()
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
		default:
			_, _ = writer.Write([]byte(`{}`))
		}
	}, func(h *Handler) {
		appHandler = h
	})
	if err := appHandler.EnableStateCoordinator(context.Background(), StateCoordinatorOptions{
		DebounceWindow: 40 * time.Millisecond,
		MaxBatchWait:   500 * time.Millisecond,
	}); err != nil {
		t.Fatalf("EnableStateCoordinator failed: %v", err)
	}
	t.Cleanup(func() { appHandler.CloseStateCoordinator(context.Background()) })

	sseCtx, cancelSSE := context.WithCancel(context.Background())
	defer cancelSSE()
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, baseURL+"/omc/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	sseResp, err := client.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	frames := readSSEFrames(sseResp)
	<-frames // ready

	// Burst 4 rapid toggles on codex-a.json (ending disabled=true) + 1 toggle on claude-b.json (disabled=true).
	for _, step := range []struct {
		name     string
		index    string
		disabled bool
	}{
		{"codex-a.json", "idx-a", true},
		{"codex-a.json", "idx-a", false},
		{"codex-a.json", "idx-a", true},
		{"claude-b.json", "idx-b", true},
	} {
		body := fmt.Sprintf(`{"name":%q,"auth_index":%q,"disabled":%t}`, step.name, step.index, step.disabled)
		r, p := doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/management/auth-files/status", body)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("PATCH /management/auth-files/status failed: %d %s", r.StatusCode, p)
		}
	}

	// Immediate <1ms read before flush reflects both disabled=true in memory!
	_, listRaw := getJSON(t, client, baseURL+"/omc/api/v1/management/auth-files")
	var listRes struct {
		Files []struct {
			Name     string `json:"name"`
			Disabled bool   `json:"disabled"`
		} `json:"files"`
	}
	if err := json.Unmarshal(listRaw, &listRes); err != nil {
		t.Fatal(err)
	}
	if len(listRes.Files) != 2 || !listRes.Files[0].Disabled || !listRes.Files[1].Disabled {
		t.Fatalf("projected auth-files read did not reflect immediate optimistic toggle: %+v", listRes.Files)
	}

	select {
	case synced := <-frames:
		if synced.event != "state_sync" {
			t.Fatalf("expected state_sync SSE frame, got %+v", synced)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for auth-file state_sync frame")
	}

	mu.Lock()
	gotPatches := patchCount
	dA, dB := curDisabled["codex-a.json"], curDisabled["claude-b.json"]
	mu.Unlock()
	if gotPatches != 2 {
		t.Fatalf("expected 4 rapid toggles across 2 credentials to coalesce into 2 CPA writes, got %d", gotPatches)
	}
	if !dA || !dB {
		t.Fatalf("upstream CPA disabled state = (%t, %t), want (true, true)", dA, dB)
	}
}

func TestStateCoordinatorBaselineRefreshReplacesConfigurationSlices(t *testing.T) {
	upstream := &configFixtureCPA{}
	var handler *Handler
	_, _, _ = startDashboardTestServer(t, upstream.serve, func(h *Handler) { handler = h })
	if err := handler.EnableStateCoordinator(context.Background(), StateCoordinatorOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

	upstream.mu.Lock()
	upstream.yamlData = strings.ReplaceAll(upstream.yamlData, "debug: false", "debug: true")
	upstream.configData["observability"].(map[string]any)["logs"].(map[string]any)["debug"] = true
	wantRevision := configyaml.ComputeRevision(upstream.yamlData)
	upstream.mu.Unlock()

	handler.refreshCoordinatorBaseline(context.Background())
	env, err := handler.stateCoord.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if env.Data.Revision != wantRevision || !env.Data.Scalars.Debug {
		t.Fatalf("revision and scalar snapshot diverged: revision=%s debug=%t", env.Data.Revision, env.Data.Scalars.Debug)
	}
}

func TestStateCoordinatorExternalChangeRejectsPendingBatchBeforeAnyWrite(t *testing.T) {
	upstream := &configFixtureCPA{}
	var handler *Handler
	_, _, _ = startDashboardTestServer(t, upstream.serve, func(h *Handler) { handler = h })
	if err := handler.EnableStateCoordinator(context.Background(), StateCoordinatorOptions{
		DebounceWindow: time.Hour,
		MaxBatchWait:   time.Hour,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })
	frames, unsubscribe, err := handler.stateCoord.Broker().Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()
	_, err = handler.stateCoord.MutateWithAudit(context.Background(), stateDomainScalars, &statecoord.PendingAuditRecord{
		Action: "config.update", TargetType: "config", TargetID: "debug",
	}, func(state *projectedConfigState) error {
		state.Scalars.Debug = true
		state.ScalarSeq++
		state.PendingScalars["debug"] = pendingScalarEntry{Value: true, Seq: state.ScalarSeq}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = handler.stateCoord.MutateWithAudit(context.Background(), stateDomainClientKeys, &statecoord.PendingAuditRecord{
		Action: "client_key.create", TargetType: "client_key", TargetID: "pending",
	}, func(state *projectedConfigState) error {
		state.ClientKeys = append(state.ClientKeys, "pending-secret-key")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	handler.agent.catalogMu.Lock()
	handler.agent.catalog = &clientKeyCatalog{keys: map[string]string{"old-fingerprint": "old-test-key"}}
	handler.agent.catalogMu.Unlock()
	upstream.mu.Lock()
	upstream.yamlData += "# changed outside OMC\n"
	wantYAML := upstream.yamlData
	upstream.mu.Unlock()
	if err := handler.stateCoord.FlushNow(context.Background()); !errors.Is(err, management.ErrConfigChanged) {
		t.Fatalf("flush error=%v, want config conflict", err)
	}
	writes, _ := upstream.recordedWrites()
	if len(writes) != 0 {
		t.Fatalf("stale pending batch wrote to CPA: %v", writes)
	}
	env, err := handler.stateCoord.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if env.Data.Scalars.Debug || env.Data.ViewYAML != wantYAML || handler.stateCoord.IsDirty() {
		t.Fatalf("conflicting optimistic state was not reconciled: debug=%t dirty=%t", env.Data.Scalars.Debug, handler.stateCoord.IsDirty())
	}
	handler.agent.catalogMu.Lock()
	hasStaleCatalog := handler.agent.catalog != nil
	handler.agent.catalogMu.Unlock()
	if hasStaleCatalog {
		t.Fatal("authoritative conflict recovery retained the old client-key catalog")
	}
	audits, err := handler.repo.ListAuditEvents(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"config.update", "client_key.create"} {
		if !slices.ContainsFunc(audits, func(event repository.AuditEvent) bool {
			return event.Action == action && event.Result == "failure"
		}) {
			t.Fatalf("missing terminal failure audit for %s", action)
		}
	}

	select {
	case event := <-frames:
		if event.Type != statecoord.EventSyncError || event.Code != "config_conflict" {
			t.Fatalf("unexpected conflict event: %+v", event)
		}
	default:
		t.Fatal("missing conflict notification")
	}
}

func TestStateCoordinatorExternalRefreshUpdatesHTTPAndSSE(t *testing.T) {
	upstream := &configFixtureCPA{}
	var handler *Handler
	client, baseURL, _ := startDashboardTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/v8/management/config" || request.URL.Path == "/v8/management/config.yaml" {
			upstream.serve(writer, request)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/") {
			_, _ = writer.Write([]byte(`[]`))
			return
		}
		_, _ = writer.Write([]byte(`{}`))
	}, func(h *Handler) { handler = h })
	if err := handler.EnableStateCoordinator(context.Background(), StateCoordinatorOptions{RefreshInterval: time.Hour}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/omc/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	frames := readSSEFrames(stream)
	<-frames // ready

	initialVersion := handler.stateCoord.Version()
	if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
		t.Fatal(err)
	}
	if handler.stateCoord.Version() != initialVersion {
		t.Fatal("unchanged CPA configuration triggered a state notification")
	}
	upstream.mu.Lock()
	upstream.yamlData = strings.ReplaceAll(upstream.yamlData, "debug: false", "debug: true")
	upstream.configData["observability"].(map[string]any)["logs"].(map[string]any)["debug"] = true
	upstream.configData["access"] = map[string]any{"api-keys": []any{"external-client-secret"}}
	wantRevision := configyaml.ComputeRevision(upstream.yamlData)
	upstream.mu.Unlock()

	if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case frame := <-frames:
		if frame.event != statecoord.EventStateSync || !strings.Contains(frame.data, "management-config") ||
			!strings.Contains(frame.data, "management-identity-directory") || strings.Contains(frame.data, "secret") {
			t.Fatalf("unexpected external-change notification: %+v", frame)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("external change was not delivered over SSE")
	}
	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/config")
	var config ManagementConfigResponseDTO
	if err := json.Unmarshal(payload, &config); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || !config.Scalars.Debug || config.Revision != wantRevision || response.Header.Get("ETag") != `"`+wantRevision+`"` {
		t.Fatalf("HTTP view did not adopt the external config: status=%d payload=%s", response.StatusCode, payload)
	}
	_, payload = getJSON(t, client, baseURL+"/omc/api/v1/management/state")
	var envelope struct {
		Data SafeProjectedStateDTO `json:"data"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Data.ClientKeysTotal != 1 || strings.Contains(string(payload), "external-client-secret") {
		t.Fatalf("external caller keys were not safely reconciled: %s", payload)
	}
	version := handler.stateCoord.Version()
	if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
		t.Fatal(err)
	}
	if handler.stateCoord.Version() != version {
		t.Fatal("already synchronized external change was published again")
	}
}

func TestStateCoordinatorBaselineRefreshRetainsNewerPendingIntents(t *testing.T) {
	upstream := &configFixtureCPA{}
	var handler *Handler
	_, _, _ = startDashboardTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("ETag", `"preceding-save"`)
		upstream.serve(writer, request)
	}, func(h *Handler) { handler = h })
	if err := handler.EnableStateCoordinator(context.Background(), StateCoordinatorOptions{
		DebounceWindow: time.Hour, MaxBatchWait: time.Hour, RefreshInterval: time.Hour,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })
	_, err := handler.stateCoord.Mutate(t.Context(), stateDomainScalars, func(state *projectedConfigState) error {
		state.ScalarSeq++
		state.PendingScalars["debug"] = pendingScalarEntry{Value: true, Seq: state.ScalarSeq}
		state.Scalars.Debug = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	upstream.mu.Lock()
	upstream.yamlData += "# preceding write completed\n"
	upstream.configData["routing"].(map[string]any)["retry"].(map[string]any)["request-retry"] = 7
	wantRevision := configyaml.ComputeRevision(upstream.yamlData)
	upstream.mu.Unlock()
	handler.stateCoord.UpdateBaseline(func(state *projectedConfigState, _ []statecoord.DomainKey) {
		state.CommittedETag = `"preceding-save"`
	})
	handler.refreshCoordinatorBaseline(t.Context())
	env, err := handler.stateCoord.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !handler.stateCoord.IsDirty() || !env.Data.Scalars.Debug || len(env.Data.PendingScalars) != 1 ||
		env.Data.Scalars.RequestRetry != 7 || env.Data.Revision != wantRevision {
		t.Fatalf("newer intent or clean baseline fields lost during refresh: %+v", env.Data.Scalars)
	}
}

type testSSEFrame struct {
	event string
	data  string
}

func readSSEFrames(resp *http.Response) <-chan testSSEFrame {
	frames := make(chan testSSEFrame, 16)
	go func() {
		scanner := bufio.NewScanner(resp.Body)
		var cur testSSEFrame
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				if cur.event != "" || cur.data != "" {
					frames <- cur
					cur = testSSEFrame{}
				}
				continue
			}
			if after, ok := strings.CutPrefix(line, "event: "); ok {
				cur.event = after
			} else if after, ok := strings.CutPrefix(line, "data: "); ok {
				cur.data = after
			}
		}
	}()
	return frames
}

func TestStateCoordinatorRefreshRejectsMixedRevisionLoad(t *testing.T) {
	upstream := &configFixtureCPA{}
	var handler *Handler
	var changeDuringLoad atomic.Bool
	_, _, _ = startDashboardTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/v8/management/config" && changeDuringLoad.CompareAndSwap(true, false) {
			upstream.mu.Lock()
			upstream.yamlData = strings.ReplaceAll(upstream.yamlData, "debug: false", "debug: true")
			upstream.configData["observability"].(map[string]any)["logs"].(map[string]any)["debug"] = true
			upstream.mu.Unlock()
		}
		upstream.serve(writer, request)
	}, func(h *Handler) { handler = h })
	if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{RefreshInterval: time.Hour}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })
	upstream.mu.Lock()
	upstream.yamlData += "# externally changed before refresh\n"
	upstream.mu.Unlock()
	changeDuringLoad.Store(true)
	if err := handler.stateCoord.RefreshNow(t.Context()); !errors.Is(err, management.ErrConfigChanged) {
		t.Fatalf("mixed-version reload error=%v, want conflict", err)
	}
	env, err := handler.stateCoord.Read(t.Context())
	if err != nil || env.Data.Scalars.Debug || env.Version != 1 {
		t.Fatalf("mixed-version reload replaced the last good baseline: %+v %v", env.Data.Scalars, err)
	}
	if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
		t.Fatal(err)
	}
	env, err = handler.stateCoord.Read(t.Context())
	if err != nil || !env.Data.Scalars.Debug || env.Version != 2 {
		t.Fatalf("stable retry did not adopt external configuration: %+v %v", env.Data.Scalars, err)
	}
}

func TestStateCoordinatorRebaseProviderTogglesKeepsFreshProviderMetadata(t *testing.T) {
	fresh := projectedConfigState{
		Revision:     "new-baseline",
		OpenAICompat: []management.OpenAICompatibility{{Name: "relay", BaseURL: "https://new.example.test"}},
		ConfigFamilies: map[management.ConfigKeyFamily][]management.ConfigAPIKey{
			management.ConfigFamilyCodex: {{AuthIndex: "auth-1", APIKey: "provider-test-key", BaseURL: "https://new.example.test", ExcludedModels: []string{"hidden-model"}}},
		},
	}
	pending := cloneProjectedConfigState(fresh)
	pending.OpenAICompat[0].BaseURL = "https://old.example.test"
	pending.ConfigFamilies[management.ConfigFamilyCodex][0].AuthIndex = "auth-old"
	pending.PendingOpenAIToggles = map[string]pendingProviderToggle{"name:relay": {Disabled: true, Seq: 1}}
	pending.PendingFamilyToggles = map[management.ConfigKeyFamily]map[string]pendingProviderToggle{
		management.ConfigFamilyCodex: {"auth:auth-old": {Disabled: true, Seq: 2}},
	}
	rebased := rebaseProjectedConfigState(fresh, pending, []statecoord.DomainKey{
		stateDomainOpenAICompat, statecoord.DomainKey(stateDomainProviderFamilyPrefix + string(management.ConfigFamilyCodex)),
	})
	provider := rebased.ConfigFamilies[management.ConfigFamilyCodex][0]
	if !rebased.OpenAICompat[0].Disabled || rebased.OpenAICompat[0].BaseURL != "https://new.example.test" ||
		provider.BaseURL != "https://new.example.test" || !slices.Contains(provider.ExcludedModels, "*") || !slices.Contains(provider.ExcludedModels, "hidden-model") {
		t.Fatalf("rebasing resurrected stale provider fields or lost a pending toggle: %+v %+v", rebased.OpenAICompat[0], provider)
	}
}

func TestStateCoordinatorRecoversCommittedBaselineBeforeNextBatch(t *testing.T) {
	for _, externalChange := range []bool{false, true} {
		t.Run(fmt.Sprintf("external_change_%t", externalChange), func(t *testing.T) {
			upstream := &configFixtureCPA{}
			var handler *Handler
			var writes atomic.Int32
			var failReadOnce atomic.Bool
			var externalGeneration atomic.Int32
			_, _, _ = startDashboardTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
				isRaw := request.URL.Query().Get("raw") == "true" || request.URL.Query().Get("raw") == "1"
				if request.URL.Path == "/v8/management/config.yaml" && !isRaw && failReadOnce.CompareAndSwap(true, false) {
					writer.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				if request.Method == http.MethodPatch && request.URL.Path == "/v8/management/config" {
					count := writes.Add(1)
					writer.Header().Set("ETag", rawConfigYAMLTag(fmt.Sprintf("saved-%d-external-0", count)))
					if count == 1 {
						_, err := handler.stateCoord.Mutate(t.Context(), stateDomainScalars, func(state *projectedConfigState) error {
							state.ScalarSeq++
							state.PendingScalars["request_retry"] = pendingScalarEntry{Value: int64(11), Seq: state.ScalarSeq}
							state.Scalars.RequestRetry = 11
							return nil
						})
						if err != nil {
							t.Error(err)
						}
						failReadOnce.Store(true)
					}
				}
				// Only non-raw config.yaml reads use the synthetic generation ETag
				// so ?raw=true always carries a SHA-256 ETag matching its body bytes.
				if request.URL.Path == "/v8/management/config.yaml" && !isRaw {
					writer.Header().Set("ETag", rawConfigYAMLTag(fmt.Sprintf("saved-%d-external-%d", writes.Load(), externalGeneration.Load())))
				}
				upstream.serve(writer, request)
			}, func(h *Handler) { handler = h })
			if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
				DebounceWindow: time.Hour, MaxBatchWait: time.Hour, RefreshInterval: time.Hour,
			}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })
			_, err := handler.stateCoord.Mutate(t.Context(), stateDomainScalars, func(state *projectedConfigState) error {
				state.ScalarSeq++
				state.PendingScalars["debug"] = pendingScalarEntry{Value: true, Seq: state.ScalarSeq}
				state.Scalars.Debug = true
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := handler.stateCoord.FlushNow(t.Context()); err != nil {
				t.Fatal(err)
			}
			env, err := handler.stateCoord.Read(t.Context())
			if err != nil || !env.Data.IsBaselineUnknown || !handler.stateCoord.IsDirty() {
				t.Fatalf("failed readback did not preserve the next batch for recovery: %+v %v", env.Data.Scalars, err)
			}
			if externalChange {
				externalGeneration.Store(1)
				upstream.mu.Lock()
				upstream.yamlData += "# external writer after committed batch\n"
				upstream.mu.Unlock()
				err := handler.stateCoord.FlushNow(t.Context())
				if !errors.Is(err, management.ErrConfigChanged) || writes.Load() != 1 {
					t.Fatalf("external edit was overwritten during baseline recovery: writes=%d error=%v", writes.Load(), err)
				}
				return
			}
			if err := handler.stateCoord.FlushNow(t.Context()); err != nil {
				t.Fatalf("own accepted write was misclassified as external drift: %v", err)
			}
			_, bodies := upstream.recordedWrites()
			if writes.Load() != 2 || len(bodies) != 2 || !strings.Contains(bodies[1], `"request-retry":11`) || handler.stateCoord.IsDirty() {
				t.Fatalf("newer intent was not persisted after recovery: writes=%d bodies=%v", writes.Load(), bodies)
			}
		})
	}
}

func TestStateCoordinatorRetriesFailedProviderSliceRead(t *testing.T) {
	fixture := newProviderTestFixture(t)
	fixture.state.mu.Lock()
	fixture.state.groupsReadErrors = map[string]int{"codex": http.StatusServiceUnavailable}
	fixture.state.mu.Unlock()
	if err := fixture.handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{RefreshInterval: time.Hour}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fixture.handler.CloseStateCoordinator(context.Background()) })
	initial, err := fixture.handler.stateCoord.Read(t.Context())
	if err != nil || !initial.Data.ProviderSliceFailed || !initial.Data.FailedProviderFamilies[management.ConfigFamilyCodex] {
		t.Fatalf("transient v8 family read failure was not marked for retry: %v", err)
	}
	client, err := fixture.handler.capabilityClient(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fixture.handler.readProviderItemsWithVersion(t.Context(), client)
	stillDegraded, err := fixture.handler.stateCoord.Read(t.Context())
	if err != nil || !stillDegraded.Data.FailedProviderFamilies[management.ConfigFamilyCodex] {
		t.Fatalf("failed retry cleared the provider slice retry marker: %v", err)
	}
	fixture.state.mu.Lock()
	delete(fixture.state.groupsReadErrors, "codex")
	fixture.state.mu.Unlock()
	if err := fixture.handler.stateCoord.RefreshNow(t.Context()); err != nil {
		t.Fatal(err)
	}
	recovered, err := fixture.handler.stateCoord.Read(t.Context())
	if err != nil || recovered.Data.ProviderSliceFailed || recovered.Data.FailedProviderFamilies[management.ConfigFamilyCodex] {
		t.Fatalf("recovered v8 family endpoint left a degraded projection cached: %v", err)
	}
	if len(recovered.Data.ConfigFamilies[management.ConfigFamilyCodex]) == 0 {
		t.Fatal("recovered codex family slice is empty")
	}
}

func TestStateCoordinatorPendingFamilyToggleSurvivesRuntimeReindex(t *testing.T) {
	fixture := newProviderTestFixture(t)
	handler := fixture.handler
	if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
		DebounceWindow: time.Hour, MaxBatchWait: time.Hour, RefreshInterval: time.Hour,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })
	domain := statecoord.DomainKey(stateDomainProviderFamilyPrefix + string(management.ConfigFamilyCodex))
	mutate := func(disabled bool) error {
		_, err := handler.stateCoord.Mutate(t.Context(), domain, func(state *projectedConfigState) error {
			entry := &state.ConfigFamilies[management.ConfigFamilyCodex][0]
			entry.ExcludedModels = management.SetExcludedAll(entry.ExcludedModels, disabled)
			state.ProviderToggleSeq++
			if state.PendingFamilyToggles == nil {
				state.PendingFamilyToggles = make(map[management.ConfigKeyFamily]map[string]pendingProviderToggle)
			}
			if state.PendingFamilyToggles[management.ConfigFamilyCodex] == nil {
				state.PendingFamilyToggles[management.ConfigFamilyCodex] = make(map[string]pendingProviderToggle)
			}
			selector := familyToggleSelector(0, entry.AuthIndex, entry.APIKey)
			state.PendingFamilyToggles[management.ConfigFamilyCodex][selector] = pendingProviderToggle{Disabled: disabled, Seq: state.ProviderToggleSeq}
			return nil
		})
		return err
	}
	if err := mutate(true); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	fixture.state.hooksMu.Lock()
	fixture.state.beforeCodexRead = func() {
		once.Do(func() {
			if err := mutate(false); err != nil {
				t.Error(err)
			}
			fixture.state.mu.Lock()
			fixture.state.codexProviders[0]["auth-index"] = "regenerated-index"
			fixture.state.mu.Unlock()
		})
	}
	fixture.state.hooksMu.Unlock()
	if err := handler.stateCoord.FlushNow(t.Context()); err != nil {
		t.Fatal(err)
	}
	env, err := handler.stateCoord.Read(t.Context())
	if err != nil || !handler.stateCoord.IsDirty() || env.Data.ConfigFamilies[management.ConfigFamilyCodex][0].AuthIndex != "regenerated-index" {
		t.Fatalf("reload lost the new runtime identity or queued intent: %v", err)
	}
	if _, exists := env.Data.PendingFamilyToggles[management.ConfigFamilyCodex]["auth:regenerated-index"]; !exists {
		t.Fatal("pending toggle did not follow the credential's regenerated auth index")
	}
	if err := handler.stateCoord.FlushNow(t.Context()); err != nil {
		t.Fatalf("reindexed credential rejected the next batch: %v", err)
	}
	if handler.stateCoord.IsDirty() {
		t.Fatal("pending toggle did not persist after runtime reindex")
	}
	response, payload := getJSON(t, fixture.client, fixture.baseURL+"/omc/api/v1/management/providers")
	var providers ManagementProviderListResponseDTO
	if err := json.Unmarshal(payload, &providers); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || !slices.ContainsFunc(providers.Providers, func(item ProviderItemDTO) bool {
		return item.Family == "codex" && item.AuthIndex == "regenerated-index" && !item.Disabled
	}) {
		t.Fatalf("persisted provider did not retain the newer enable intent: %d %s", response.StatusCode, payload)
	}
	fixture.state.mu.Lock()
	isPersistedDisabled := strings.Contains(fmt.Sprint(fixture.state.codexProviders[0]["excluded-models"]), "*")
	fixture.state.mu.Unlock()
	if isPersistedDisabled {
		t.Fatal("CPA still holds the older disabled state after the second batch")
	}
}

func TestStateCoordinatorProviderRecoveryRejectsOlderGeneration(t *testing.T) {
	for _, mode := range []string{"refresh", "write-readback"} {
		for _, family := range []string{"codex", "openai-compatibility"} {
			t.Run(mode+"/"+family, func(t *testing.T) {
				upstream := &configFixtureCPA{}
				var handler *Handler
				var generation, groupStatus atomic.Int32
				generation.Store(1)
				groupStatus.Store(http.StatusServiceUnavailable)
				var shouldBlock atomic.Bool
				started, release := make(chan struct{}), make(chan struct{})
				var releaseOnce sync.Once
				unblock := func() { releaseOnce.Do(func() { close(release) }) }
				defer unblock()
				_, _, _ = startDashboardTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
					switch request.URL.Path {
					case "/v8/management/config", "/v8/management/config.yaml":
						upstream.serve(writer, request)
					case "/v8/management/config/api-keys/" + family:
						if status := groupStatus.Load(); status != 0 {
							writer.WriteHeader(int(status))
							return
						}
						captured := generation.Load()
						if shouldBlock.CompareAndSwap(true, false) {
							close(started)
							<-release
						}
						writer.Header().Set("Content-Type", "application/json")
						if family == "codex" {
							_, _ = fmt.Fprintf(writer, `[{"name":"codex-gen","base-url":"https://codex.example.test/v1","keys":[{"api-key":"recovery-test-key","prefix":"generation-%d","auth_index":"idx-%d"}]}]`, captured, captured)
						} else {
							_, _ = fmt.Fprintf(writer, `[{"name":"generation-%d","base-url":"https://oai.example.test/v1","keys":[{"api-key":"oai-key","auth_index":"idx-%d"}]}]`, captured, captured)
						}
					default:
						if strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/") {
							_, _ = writer.Write([]byte(`[]`))
						} else {
							_, _ = writer.Write([]byte(`{}`))
						}
					}
				}, func(h *Handler) { handler = h })
				if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{RefreshInterval: time.Hour}); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })
				client, err := handler.capabilityClient(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				groupStatus.Store(0)
				shouldBlock.Store(true)
				result := make(chan []ProviderItemDTO, 1)
				go func() { items, _ := handler.readProviderItemsWithVersion(t.Context(), client); result <- items }()
				select {
				case <-started:
				case <-time.After(2 * time.Second):
					t.Fatal("provider recovery did not start")
				}
				generation.Store(2)
				upstream.mu.Lock()
				upstream.yamlData += "# generation 2\n"
				upstream.mu.Unlock()
				if mode == "write-readback" {
					handler.refreshCoordinatorBaseline(t.Context())
				} else if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
					t.Fatal(err)
				}
				unblock()
				select {
				case items := <-result:
					for _, item := range items {
						if item.Family == family && (item.Prefix == "generation-1" || item.Name == "generation-1") {
							t.Errorf("recovery response used the older generation: prefix=%s name=%s", item.Prefix, item.Name)
						}
					}
				case <-time.After(2 * time.Second):
					t.Fatal("provider recovery did not finish")
				}
				env, err := handler.stateCoord.Read(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if family == "codex" {
					if got := env.Data.ConfigFamilies[management.ConfigFamilyCodex][0].Prefix; got != "generation-2" {
						t.Fatalf("old recovery overwrote the current provider generation: %s", got)
					}
				} else if got := env.Data.OpenAICompat[0].Name; got != "generation-2" {
					t.Fatalf("old recovery overwrote the current OpenAI generation: %s", got)
				}
			})
		}
	}
}

func TestStateCoordinatorPendingBatchRejectsUncertifiedReadback(t *testing.T) {
	upstream := &configFixtureCPA{}
	var handler *Handler
	var writes atomic.Int32
	_, _, _ = startDashboardTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodPatch && request.URL.Path == "/v8/management/config" && writes.Add(1) == 1 {
			_, err := handler.stateCoord.Mutate(t.Context(), stateDomainScalars, func(state *projectedConfigState) error {
				state.ScalarSeq++
				state.PendingScalars["request_retry"] = pendingScalarEntry{Value: int64(11), Seq: state.ScalarSeq}
				state.Scalars.RequestRetry = 11
				return nil
			})
			if err != nil {
				t.Error(err)
			}
			upstream.serve(writer, request)
			upstream.mu.Lock()
			upstream.yamlData += "# external writer after accepted save\n"
			upstream.configData["routing"] = map[string]any{"retry": map[string]any{"request-retry": 7}}
			upstream.mu.Unlock()
			return
		}
		upstream.serve(writer, request)
	}, func(h *Handler) { handler = h })
	if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
		DebounceWindow: time.Hour, MaxBatchWait: time.Hour, RefreshInterval: time.Hour,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })
	_, err := handler.stateCoord.Mutate(t.Context(), stateDomainScalars, func(state *projectedConfigState) error {
		state.ScalarSeq++
		state.PendingScalars["debug"] = pendingScalarEntry{Value: true, Seq: state.ScalarSeq}
		state.Scalars.Debug = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := handler.stateCoord.FlushNow(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := handler.stateCoord.FlushNow(t.Context()); !errors.Is(err, management.ErrConfigChanged) || writes.Load() != 1 {
		t.Fatalf("uncertified readback hid an external write: writes=%d error=%v", writes.Load(), err)
	}
	env, err := handler.stateCoord.Read(t.Context())
	if err != nil || env.Data.Scalars.RequestRetry != 7 || handler.stateCoord.IsDirty() {
		t.Fatalf("conflict did not restore the external value: retry=%d error=%v", env.Data.Scalars.RequestRetry, err)
	}
}

func TestStateCoordinatorRetriesFailedProviderSlicesOnUnchangedRevision(t *testing.T) {
	for _, family := range []string{"codex", "openai-compatibility"} {
		t.Run(family, func(t *testing.T) {
			upstream := &configFixtureCPA{}
			var handler *Handler
			var isDegraded atomic.Bool
			isDegraded.Store(true)
			_, _, _ = startDashboardTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
				switch request.URL.Path {
				case "/v8/management/config", "/v8/management/config.yaml":
					upstream.serve(writer, request)
				case "/v8/management/config/api-keys/" + family:
					if isDegraded.Load() {
						writer.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					writer.Header().Set("Content-Type", "application/json")
					if family == "codex" {
						_, _ = writer.Write([]byte(`[{"name":"codex-1","base-url":"https://codex.example.test/v1","keys":[{"api-key":"v8-recovery-test-key","auth_index":"idx-1"}]}]`))
					} else {
						_, _ = writer.Write([]byte(`[{"name":"v8-recovered","base-url":"https://oai.example.test/v1","keys":[{"api-key":"oai-key","auth_index":"idx-2"}]}]`))
					}
				default:
					if strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/") {
						_, _ = writer.Write([]byte(`[]`))
					} else {
						_, _ = writer.Write([]byte(`{}`))
					}
				}
			}, func(h *Handler) { handler = h })
			if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{RefreshInterval: time.Hour}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })
			initial, err := handler.stateCoord.Read(t.Context())
			if err != nil || !initial.Data.ProviderSliceFailed {
				t.Fatalf("failed v8 provider slice was not retained for retry: %v", err)
			}
			isDegraded.Store(false)
			if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
				t.Fatal(err)
			}
			recovered, err := handler.stateCoord.Read(t.Context())
			if err != nil || recovered.Data.ProviderSliceFailed || recovered.Data.Revision != initial.Data.Revision {
				t.Fatalf("provider slice did not recover on unchanged configuration: %v", err)
			}
			if family == "codex" {
				if len(recovered.Data.ConfigFamilies[management.ConfigFamilyCodex]) != 1 {
					t.Fatal("codex provider slice did not recover")
				}
			} else if len(recovered.Data.OpenAICompat) != 1 {
				t.Fatal("OpenAI provider slice did not recover")
			}
		})
	}
}

type conditionalCPAFixture struct {
	mu                  sync.Mutex
	yamlData            string
	debug               bool
	authFilesError      int
	configVersionMode   string // "strong" (default), "304", "missing_etag", "weak_etag", "404_conditional", "405_conditional", "501_conditional", "503_conditional"
	onConfigVersionHook func()
	onCredentialsHook   func()
	onConfigYAMLHook    func(isRaw bool)

	counting          atomic.Bool
	totalGetReqs      atomic.Int64
	configVersionReqs atomic.Int64
	configYAMLReqs    atomic.Int64
	configYAMLBytes   atomic.Int64
	lastIfNoneMatch   string
}

func newConditionalCPAFixture(t *testing.T) (*conditionalCPAFixture, *Handler, *http.Client, string) {
	t.Helper()
	f := &conditionalCPAFixture{
		yamlData:          configFixtureYAML,
		configVersionMode: "strong",
	}
	cpaServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer management-secret-value" {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}

		f.mu.Lock()
		doc := f.yamlData
		debug := f.debug
		authErr := f.authFilesError
		mode := f.configVersionMode
		hook := f.onConfigVersionHook
		credHook := f.onCredentialsHook
		yamlHook := f.onConfigYAMLHook
		sum := sha256.Sum256([]byte(doc))
		etag := `"` + hex.EncodeToString(sum[:]) + `"`
		f.mu.Unlock()

		isCounting := f.counting.Load()
		if isCounting && request.Method == http.MethodGet {
			f.totalGetReqs.Add(1)
		}

		switch {
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/config-version":
			if hook != nil {
				hook()
			}
			f.mu.Lock()
			f.lastIfNoneMatch = request.Header.Get("If-None-Match")
			f.mu.Unlock()
			if isCounting {
				f.configVersionReqs.Add(1)
			}
			switch mode {
			case "missing_etag":
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte("8"))
			case "weak_etag":
				writer.Header().Set("ETag", "W/"+etag)
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte("8"))
			case "404_conditional":
				if request.Header.Get("If-None-Match") != "" {
					writer.Header().Set("Content-Type", "application/json")
					writer.WriteHeader(http.StatusNotFound)
					_, _ = writer.Write([]byte(`{"error":"not_found"}`))
					return
				}
				writer.Header().Set("ETag", etag)
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte("8"))
			case "405_conditional":
				if request.Header.Get("If-None-Match") != "" {
					writer.Header().Set("Content-Type", "application/json")
					writer.WriteHeader(http.StatusMethodNotAllowed)
					_, _ = writer.Write([]byte(`{"error":"method_not_allowed"}`))
					return
				}
				writer.Header().Set("ETag", etag)
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte("8"))
			case "501_conditional":
				if request.Header.Get("If-None-Match") != "" {
					writer.Header().Set("Content-Type", "application/json")
					writer.WriteHeader(http.StatusNotImplemented)
					_, _ = writer.Write([]byte(`{"error":"not_implemented"}`))
					return
				}
				writer.Header().Set("ETag", etag)
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte("8"))
			case "503_conditional":
				if request.Header.Get("If-None-Match") != "" {
					writer.Header().Set("Content-Type", "application/json")
					writer.WriteHeader(http.StatusServiceUnavailable)
					_, _ = writer.Write([]byte(`{"error":"unavailable"}`))
					return
				}
				writer.Header().Set("ETag", etag)
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte("8"))
			case "304":
				if request.Header.Get("If-None-Match") == etag {
					writer.Header().Set("ETag", etag)
					writer.WriteHeader(http.StatusNotModified)
					return
				}
				writer.Header().Set("ETag", etag)
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte("8"))
			default:
				writer.Header().Set("ETag", etag)
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte("8"))
			}
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml":
			isRaw := request.URL.Query().Get("raw") == "true" || request.URL.Query().Get("raw") == "1"
			if yamlHook != nil {
				yamlHook(isRaw)
			}
			if isCounting {
				f.configYAMLReqs.Add(1)
				f.configYAMLBytes.Add(int64(len(doc)))
			}
			writer.Header().Set("ETag", etag)
			writer.Header().Set("Content-Type", "application/yaml")
			_, _ = writer.Write([]byte(doc))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config":
			writer.Header().Set("ETag", etag)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(writer, `{"observability":{"logs":{"debug":%t}}}`, debug)
		case request.Method == http.MethodPatch && request.URL.Path == "/v8/management/config":
			body, _ := io.ReadAll(request.Body)
			f.mu.Lock()
			if strings.Contains(string(body), `"debug":true`) {
				f.debug = true
				f.yamlData = strings.ReplaceAll(f.yamlData, "debug: false", "debug: true")
			} else if strings.Contains(string(body), `"debug":false`) {
				f.debug = false
				f.yamlData = strings.ReplaceAll(f.yamlData, "debug: true", "debug: false")
			}
			f.yamlData += "# patched\n"
			newSum := sha256.Sum256([]byte(f.yamlData))
			newETag := `"` + hex.EncodeToString(newSum[:]) + `"`
			f.mu.Unlock()
			writer.Header().Set("ETag", newETag)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"status":"ok","config-version":8}`))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/credentials":
			if credHook != nil {
				credHook()
			}
			if authErr != 0 {
				writer.WriteHeader(authErr)
				return
			}
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"files":[]}`))
		case strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/"):
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`[]`))
		case strings.HasPrefix(request.URL.Path, "/v0/management/"):
			http.NotFound(writer, request)
		default:
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(cpaServer.Close)

	var handler *Handler
	client, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) { handler = h })
	inst, err := repo.GetInstance(context.Background(), "default")
	if err != nil {
		t.Fatal(err)
	}
	inst.BaseURL = cpaServer.URL
	inst.UpdatedAt = time.Now().UTC()
	if err := repo.UpsertInstance(context.Background(), inst); err != nil {
		t.Fatal(err)
	}
	return f, handler, client, baseURL
}

func (f *conditionalCPAFixture) resetCounters() {
	f.totalGetReqs.Store(0)
	f.configVersionReqs.Store(0)
	f.configYAMLReqs.Store(0)
	f.configYAMLBytes.Store(0)
}

func TestStateCoordinatorConditionalRefreshSteadyStateAndExternalDiscovery(t *testing.T) {
	t.Run("steady state sends one cheap ETag request and zero YAML bytes", func(t *testing.T) {
		t.Setenv(envStateConditionalRefresh, "true")
		for _, mode := range []string{"strong", "304"} {
			t.Run(mode, func(t *testing.T) {
				f, handler, _, _ := newConditionalCPAFixture(t)
				f.mu.Lock()
				f.configVersionMode = mode
				f.mu.Unlock()
				var clockMu sync.Mutex
				now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
				nowFn := func() time.Time {
					clockMu.Lock()
					defer clockMu.Unlock()
					return now
				}
				if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
					RefreshInterval: time.Hour,
					Now:             nowFn,
				}); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

				// Advance past the bounded 30s startup reload-catchup grace window
				// and run its single closing check so subsequent ticks reflect steady state.
				clockMu.Lock()
				now = now.Add(defaultStateReloadGrace + time.Second)
				clockMu.Unlock()
				if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
					t.Fatalf("closing grace RefreshNow failed: %v", err)
				}

				f.resetCounters()
				f.counting.Store(true)
				const ticks = 5
				for range ticks {
					if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
						t.Fatalf("RefreshNow failed: %v", err)
					}
				}
				f.counting.Store(false)

				if got := f.totalGetReqs.Load(); got != ticks {
					t.Fatalf("total CPA GETs = %d over %d ticks, want %d (<=1/tick)", got, ticks, ticks)
				}
				if got := f.configVersionReqs.Load(); got != ticks {
					t.Fatalf("config-version reqs = %d, want %d", got, ticks)
				}
				if got := f.configYAMLReqs.Load(); got != 0 {
					t.Fatalf("config.yaml reqs = %d, want 0", got)
				}
				if got := f.configYAMLBytes.Load(); got != 0 {
					t.Fatalf("YAML bytes transferred = %d, want 0", got)
				}
				f.mu.Lock()
				inm := f.lastIfNoneMatch
				f.mu.Unlock()
				if !management.IsStrongETag(inm) {
					t.Fatalf("expected strong If-None-Match header, got %q", inm)
				}
			})
		}
	})

	t.Run("external config edit discovered promptly by background refresh loop", func(t *testing.T) {
		t.Setenv(envStateConditionalRefresh, "true")
		f, handler, client, baseURL := newConditionalCPAFixture(t)
		refreshInterval := 50 * time.Millisecond
		maxWait := 2 * time.Second
		if !testing.Short() {
			// Verify the production 5s tick interval discovers external drift well within 10s.
			refreshInterval = statecoord.DefaultRefreshInterval
			maxWait = 10 * time.Second
		}
		if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
			RefreshInterval: refreshInterval,
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

		sseCtx, cancelSSE := context.WithCancel(t.Context())
		defer cancelSSE()
		sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, baseURL+"/omc/api/events", nil)
		if err != nil {
			t.Fatal(err)
		}
		sseResp, err := client.Do(sseReq)
		if err != nil {
			t.Fatalf("open /omc/api/events: %v", err)
		}
		defer sseResp.Body.Close()
		if sseResp.StatusCode != http.StatusOK {
			t.Fatalf("/omc/api/events status = %d, want 200", sseResp.StatusCode)
		}
		frames := readSSEFrames(sseResp)
		select {
		case ready := <-frames:
			if ready.event != statecoord.EventReady {
				t.Fatalf("first SSE event = %q, want %q", ready.event, statecoord.EventReady)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for SSE ready frame")
		}

		changedAt := time.Now()
		f.mu.Lock()
		f.debug = true
		f.yamlData = strings.ReplaceAll(f.yamlData, "debug: false", "debug: true")
		f.mu.Unlock()

		select {
		case frame := <-frames:
			if frame.event != statecoord.EventStateSync {
				t.Fatalf("unexpected SSE event: %+v", frame)
			}
			elapsed := time.Since(changedAt)
			t.Logf("external config edit discovered in %v (interval=%v)", elapsed, refreshInterval)
		case <-time.After(maxWait):
			t.Fatalf("external config edit not discovered within %v", maxWait)
		}

		resp, rawState := getJSON(t, client, baseURL+"/omc/api/v1/management/state")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /management/state status = %d body = %s", resp.StatusCode, rawState)
		}
		var stateEnv struct {
			Version uint64                `json:"version"`
			Data    SafeProjectedStateDTO `json:"data"`
		}
		if err := json.Unmarshal(rawState, &stateEnv); err != nil {
			t.Fatalf("decode /management/state: %v (%s)", err, rawState)
		}
		if !stateEnv.Data.Scalars.Debug || stateEnv.Version < 2 {
			t.Fatalf("wire /management/state did not adopt external change: version=%d debug=%t", stateEnv.Version, stateEnv.Data.Scalars.Debug)
		}
	})
}

func TestStateCoordinatorConditionalRefreshFallbacksAndRollbackSwitch(t *testing.T) {
	t.Run("missing ETag on config-version falls back to v8 ConfigYAML check", func(t *testing.T) {
		t.Setenv(envStateConditionalRefresh, "true")
		f, handler, _, _ := newConditionalCPAFixture(t)
		f.mu.Lock()
		f.configVersionMode = "missing_etag"
		f.mu.Unlock()
		if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{RefreshInterval: time.Hour}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

		f.resetCounters()
		f.counting.Store(true)
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatal(err)
		}
		f.counting.Store(false)
		if f.configYAMLReqs.Load() != 1 {
			t.Fatalf("missing ETag did not fall back to v8 ConfigYAML: yaml=%d", f.configYAMLReqs.Load())
		}

		f.mu.Lock()
		f.debug = true
		f.yamlData = strings.ReplaceAll(f.yamlData, "debug: false", "debug: true")
		f.mu.Unlock()
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatal(err)
		}
		env, err := handler.stateCoord.Read(t.Context())
		if err != nil || !env.Data.Scalars.Debug {
			t.Fatalf("fallback did not adopt external change: debug=%t err=%v", env.Data.Scalars.Debug, err)
		}
	})

	t.Run("weak ETag on config-version falls back to v8 ConfigYAML check", func(t *testing.T) {
		t.Setenv(envStateConditionalRefresh, "true")
		f, handler, _, _ := newConditionalCPAFixture(t)
		f.mu.Lock()
		f.configVersionMode = "weak_etag"
		f.mu.Unlock()
		if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{RefreshInterval: time.Hour}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

		f.resetCounters()
		f.counting.Store(true)
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatal(err)
		}
		f.counting.Store(false)
		if f.configYAMLReqs.Load() != 1 {
			t.Fatalf("weak ETag did not fall back to v8 ConfigYAML: yaml=%d", f.configYAMLReqs.Load())
		}
	})

	for _, tc := range []struct {
		name string
		mode string
	}{
		{name: "HTTP 404 on conditional probe falls back to v8 ConfigYAML check and adopts external edit", mode: "404_conditional"},
		{name: "HTTP 405 on conditional probe falls back to v8 ConfigYAML check and adopts external edit", mode: "405_conditional"},
		{name: "HTTP 501 on conditional probe falls back to v8 ConfigYAML check and adopts external edit", mode: "501_conditional"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envStateConditionalRefresh, "true")
			f, handler, _, _ := newConditionalCPAFixture(t)
			f.mu.Lock()
			f.configVersionMode = tc.mode
			f.mu.Unlock()
			if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{RefreshInterval: time.Hour}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

			f.mu.Lock()
			f.debug = true
			f.yamlData = strings.ReplaceAll(f.yamlData, "debug: false", "debug: true")
			f.mu.Unlock()

			f.resetCounters()
			f.counting.Store(true)
			if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
				t.Fatalf("RefreshNow failed on %s fallback: %v", tc.mode, err)
			}
			f.counting.Store(false)
			if f.configYAMLReqs.Load() < 1 {
				t.Fatalf("%s did not fall back to v8 ConfigYAML: yaml=%d", tc.mode, f.configYAMLReqs.Load())
			}
			env, err := handler.stateCoord.Read(t.Context())
			if err != nil || !env.Data.Scalars.Debug {
				t.Fatalf("%s fallback did not adopt external edit: debug=%t err=%v", tc.mode, env.Data.Scalars.Debug, err)
			}
		})
	}

	t.Run("HTTP 503 on conditional probe propagates error without falling back", func(t *testing.T) {
		t.Setenv(envStateConditionalRefresh, "true")
		f, handler, _, _ := newConditionalCPAFixture(t)
		f.mu.Lock()
		f.configVersionMode = "503_conditional"
		f.mu.Unlock()
		if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{RefreshInterval: time.Hour}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

		f.resetCounters()
		f.counting.Store(true)
		err := handler.stateCoord.RefreshNow(t.Context())
		f.counting.Store(false)
		var httpErr *management.HTTPError
		if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("err = %v, want *management.HTTPError 503", err)
		}
		if f.configYAMLReqs.Load() != 0 {
			t.Fatalf("transient 503 unexpectedly fell back to ConfigYAML: yaml=%d", f.configYAMLReqs.Load())
		}
	})

	t.Run("DisableConditionalRefresh option falls back to single v8 ConfigYAML check", func(t *testing.T) {
		f, handler, _, _ := newConditionalCPAFixture(t)
		var clockMu sync.Mutex
		now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		nowFn := func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		}
		if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
			RefreshInterval:           time.Hour,
			DisableConditionalRefresh: true,
			Now:                       nowFn,
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

		clockMu.Lock()
		now = now.Add(defaultStateReloadGrace + time.Second)
		clockMu.Unlock()
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("closing grace RefreshNow failed: %v", err)
		}

		f.resetCounters()
		f.counting.Store(true)
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatal(err)
		}
		f.counting.Store(false)
		if f.configVersionReqs.Load() != 0 || f.configYAMLReqs.Load() != 1 || f.totalGetReqs.Load() != 1 {
			t.Fatalf("rollback option reqs: total=%d version=%d yaml=%d, want 1/0/1",
				f.totalGetReqs.Load(), f.configVersionReqs.Load(), f.configYAMLReqs.Load())
		}
	})

	t.Run("OMCPA_STATE_CONDITIONAL_REFRESH env falls back to single v8 ConfigYAML check", func(t *testing.T) {
		for _, val := range []string{"false", "0"} {
			t.Run(val, func(t *testing.T) {
				t.Setenv(envStateConditionalRefresh, val)
				f, handler, _, _ := newConditionalCPAFixture(t)
				var clockMu sync.Mutex
				now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
				nowFn := func() time.Time {
					clockMu.Lock()
					defer clockMu.Unlock()
					return now
				}
				if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
					RefreshInterval: time.Hour,
					Now:             nowFn,
				}); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

				clockMu.Lock()
				now = now.Add(defaultStateReloadGrace + time.Second)
				clockMu.Unlock()
				if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
					t.Fatalf("closing grace RefreshNow failed: %v", err)
				}

				f.resetCounters()
				f.counting.Store(true)
				if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
					t.Fatal(err)
				}
				f.counting.Store(false)
				if f.configVersionReqs.Load() != 0 || f.configYAMLReqs.Load() != 1 || f.totalGetReqs.Load() != 1 {
					t.Fatalf("env %s=%q reqs: total=%d version=%d yaml=%d, want 1/0/1",
						envStateConditionalRefresh, val,
						f.totalGetReqs.Load(), f.configVersionReqs.Load(), f.configYAMLReqs.Load())
				}
			})
		}
	})

	t.Run("degraded snapshot triggers immediate reload despite matching strong ETag", func(t *testing.T) {
		t.Setenv(envStateConditionalRefresh, "true")
		f, handler, _, _ := newConditionalCPAFixture(t)
		f.mu.Lock()
		f.authFilesError = http.StatusServiceUnavailable
		f.mu.Unlock()
		if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{RefreshInterval: time.Hour}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

		initial, err := handler.stateCoord.Read(t.Context())
		if err != nil || !initial.Data.AuthFilesUnavailable {
			t.Fatalf("expected degraded AuthFilesUnavailable at bootstrap, got %+v err=%v", initial.Data.AuthFilesUnavailable, err)
		}

		f.mu.Lock()
		f.authFilesError = 0
		f.mu.Unlock()
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatal(err)
		}
		recovered, err := handler.stateCoord.Read(t.Context())
		if err != nil || recovered.Data.AuthFilesUnavailable {
			t.Fatalf("degraded snapshot did not reload and recover: unavailable=%t err=%v", recovered.Data.AuthFilesUnavailable, err)
		}
	})
}

func TestStateCoordinatorRefreshDoesNotBlockConcurrentWriteGate(t *testing.T) {
	t.Setenv(envStateConditionalRefresh, "true")
	f, handler, client, baseURL := newConditionalCPAFixture(t)
	if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
		DebounceWindow:  time.Hour,
		MaxBatchWait:    time.Hour,
		RefreshInterval: time.Hour,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

	probeEntered := make(chan struct{})
	releaseProbe := make(chan struct{})
	var enteredOnce, releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseProbe) }) }
	t.Cleanup(release)
	f.mu.Lock()
	f.onConfigVersionHook = func() {
		enteredOnce.Do(func() {
			close(probeEntered)
			<-releaseProbe
		})
	}
	f.mu.Unlock()

	refreshDone := make(chan error, 1)
	go func() {
		refreshDone <- handler.stateCoord.RefreshNow(t.Context())
	}()

	select {
	case <-probeEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("RefreshNow did not enter config-version probe")
	}

	// While RefreshNow is blocked inside upstream probe I/O, a synchronous config write
	// acquiring providerWrites + configMu + FlushWithinGate must complete immediately.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, baseURL+"/omc/api/v1/management/config/debug", strings.NewReader(`{"value":true}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-OMC-Sync", "1")
	for _, ck := range client.Jar.Cookies(req.URL) {
		if ck.Name == "omc_csrf" {
			req.Header.Set("X-CSRF-Token", ck.Value)
		}
	}
	writeDone := make(chan error, 1)
	go func() {
		resp, doErr := client.Do(req)
		if doErr != nil {
			writeDone <- doErr
			return
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			writeDone <- fmt.Errorf("status=%d body=%s", resp.StatusCode, body)
			return
		}
		writeDone <- nil
	}()

	select {
	case writeErr := <-writeDone:
		if writeErr != nil {
			t.Fatalf("concurrent sync config write failed: %v", writeErr)
		}
	case <-time.After(2 * time.Second):
		release()
		t.Fatal("concurrent sync config write blocked behind in-flight RefreshNow")
	}

	release()
	select {
	case err := <-refreshDone:
		if err != nil {
			t.Fatalf("RefreshNow failed after release: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RefreshNow did not exit after probe release")
	}

	env, err := handler.stateCoord.Read(t.Context())
	if err != nil || !env.Data.Scalars.Debug {
		t.Fatalf("post-write state corrupted after blocked refresh finished: debug=%t err=%v", env.Data.Scalars.Debug, err)
	}

	t.Run("stale refresh Load paused mid-flight cannot overwrite a concurrent write", func(t *testing.T) {
		t.Setenv(envStateConditionalRefresh, "true")
		f2, handler2, client2, baseURL2 := newConditionalCPAFixture(t)
		// Bootstrap with a degraded auth-files slice so RefreshNow enters Load while
		// the stored YAML baseline still matches for the concurrent PUT below.
		f2.mu.Lock()
		f2.authFilesError = http.StatusServiceUnavailable
		f2.mu.Unlock()
		if err := handler2.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
			DebounceWindow:  time.Hour,
			MaxBatchWait:    time.Hour,
			RefreshInterval: time.Hour,
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { handler2.CloseStateCoordinator(context.Background()) })

		loadEntered := make(chan struct{})
		releaseLoad := make(chan struct{})
		var loadEnterOnce, loadReleaseOnce sync.Once
		var yamlCalls atomic.Int32
		releaseStaleLoad := func() { loadReleaseOnce.Do(func() { close(releaseLoad) }) }
		t.Cleanup(releaseStaleLoad)
		f2.mu.Lock()
		f2.authFilesError = 0
		// Pause on the 2nd non-raw ConfigYAMLWithMeta call in loadUpstreamProjectedState
		// AFTER doc/etag have already been captured in the server handler, so the
		// stale load returns (fresh, nil) and directly exercises the coordinator's
		// commit guard rather than failing early with ErrConfigChanged.
		f2.onConfigYAMLHook = func(isRaw bool) {
			if !isRaw && yamlCalls.Add(1) == 2 {
				loadEnterOnce.Do(func() {
					close(loadEntered)
					<-releaseLoad
				})
			}
		}
		f2.mu.Unlock()

		staleRefreshDone := make(chan error, 1)
		go func() { staleRefreshDone <- handler2.stateCoord.RefreshNow(t.Context()) }()
		select {
		case <-loadEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("RefreshNow did not reach post-YAML verification in Load")
		}

		// Clear hook for the write's own baseline refresh, then perform a real HTTP write
		// that flips debug=true while the stale refresh Load (debug=false) is paused.
		f2.mu.Lock()
		f2.onConfigYAMLHook = nil
		f2.mu.Unlock()

		putReq, err := http.NewRequestWithContext(t.Context(), http.MethodPut, baseURL2+"/omc/api/v1/management/config/debug", strings.NewReader(`{"value":true}`))
		if err != nil {
			t.Fatal(err)
		}
		putReq.Header.Set("Content-Type", "application/json")
		putReq.Header.Set("X-OMC-Sync", "1")
		for _, ck := range client2.Jar.Cookies(putReq.URL) {
			if ck.Name == "omc_csrf" {
				putReq.Header.Set("X-CSRF-Token", ck.Value)
			}
		}
		putResp, err := client2.Do(putReq)
		if err != nil {
			t.Fatalf("concurrent PUT failed: %v", err)
		}
		putBody, _ := io.ReadAll(putResp.Body)
		putResp.Body.Close()
		if putResp.StatusCode != http.StatusOK {
			t.Fatalf("concurrent PUT status = %d body = %s", putResp.StatusCode, putBody)
		}

		// Release the paused stale refresh Load: Load succeeds without ErrConfigChanged,
		// and the coordinator's commit guard discards it cleanly (returning nil) while
		// preserving debug=true on the wire API.
		releaseStaleLoad()
		select {
		case err := <-staleRefreshDone:
			if err != nil {
				t.Fatalf("stale RefreshNow err = %v, want nil (commit guard should discard cleanly)", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("stale RefreshNow did not finish after Load release")
		}

		stateResp, stateRaw := getJSON(t, client2, baseURL2+"/omc/api/v1/management/state")
		if stateResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /management/state status = %d body = %s", stateResp.StatusCode, stateRaw)
		}
		var wireState struct {
			Data SafeProjectedStateDTO `json:"data"`
		}
		if err := json.Unmarshal(stateRaw, &wireState); err != nil {
			t.Fatalf("decode /management/state: %v (%s)", err, stateRaw)
		}
		if !wireState.Data.Scalars.Debug {
			t.Fatalf("stale refresh Load overwrote concurrent write on wire /management/state: %s", stateRaw)
		}
	})
}

func openSSEAndWaitReady(t *testing.T, httpClient *http.Client, baseURL string) <-chan testSSEFrame {
	t.Helper()
	sseCtx, cancelSSE := context.WithCancel(t.Context())
	t.Cleanup(cancelSSE)
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, baseURL+"/omc/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	sseResp, err := httpClient.Do(sseReq)
	if err != nil {
		t.Fatalf("open /omc/api/events: %v", err)
	}
	t.Cleanup(func() { _ = sseResp.Body.Close() })
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("/omc/api/events status = %d, want 200", sseResp.StatusCode)
	}
	frames := readSSEFrames(sseResp)
	select {
	case ready := <-frames:
		if ready.event != statecoord.EventReady {
			t.Fatalf("first SSE event = %q, want %q", ready.event, statecoord.EventReady)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SSE ready frame")
	}
	return frames
}

func readHTTPStateProviderAuthIndex(t *testing.T, httpClient *http.Client, baseURL, providerID string) string {
	t.Helper()
	resp, raw := getJSON(t, httpClient, baseURL+"/omc/api/v1/management/state")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /management/state = %d %s", resp.StatusCode, raw)
	}
	var env struct {
		Data SafeProjectedStateDTO `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("decode /management/state: %v", err)
	}
	for _, status := range env.Data.ProviderStatuses {
		if status.ID == providerID {
			return status.AuthIndex
		}
	}
	return ""
}

func expectStateSyncWithScopes(t *testing.T, frames <-chan testSSEFrame, label string) {
	t.Helper()
	select {
	case frame := <-frames:
		if frame.event != statecoord.EventStateSync {
			t.Fatalf("%s SSE event = %+v, want %q", label, frame, statecoord.EventStateSync)
		}
		var payload struct {
			Scopes []string `json:"scopes"`
		}
		if err := json.Unmarshal([]byte(frame.data), &payload); err != nil {
			t.Fatalf("%s SSE data decode failed (%q): %v", label, frame.data, err)
		}
		for _, want := range []string{"management-config", "management-providers", "management-auth-files"} {
			if !slices.Contains(payload.Scopes, want) {
				t.Fatalf("%s SSE scopes = %v, missing exact scope %q", label, payload.Scopes, want)
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s state_sync SSE event", label)
	}
}

func TestStateCoordinatorReloadCatchupGraceConvergesAsyncAuthIndexOn304(t *testing.T) {
	t.Setenv(envStateConditionalRefresh, "true")

	var (
		mu                sync.Mutex
		yamlDoc           = "config-version: 8\nobservability:\n  logs:\n    debug: false\n"
		claudeAuthIndex   = "idx-initial"
		credentialsStatus = http.StatusOK
		clock             = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		counting          atomic.Bool
		configVersionReqs atomic.Int64
		apiKeyReqs        atomic.Int64
		configYAMLReqs    atomic.Int64
	)
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return clock
	}
	advance := func(d time.Duration) {
		mu.Lock()
		clock = clock.Add(d)
		mu.Unlock()
	}

	cpaServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mu.Lock()
		doc := yamlDoc
		authIdx := claudeAuthIndex
		credStatus := credentialsStatus
		mu.Unlock()
		sum := sha256.Sum256([]byte(doc))
		etag := `"` + hex.EncodeToString(sum[:]) + `"`
		isCounting := counting.Load()

		switch {
		case strings.HasPrefix(request.URL.Path, "/v0/management/"):
			t.Errorf("unexpected /v0/management request: %s %s", request.Method, request.URL.Path)
			http.NotFound(writer, request)
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/config-version":
			if isCounting {
				configVersionReqs.Add(1)
			}
			if inm := strings.TrimSpace(request.Header.Get("If-None-Match")); inm != "" && inm == etag {
				writer.Header().Set("ETag", etag)
				writer.WriteHeader(http.StatusNotModified)
				return
			}
			writer.Header().Set("ETag", etag)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte("8"))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml":
			if isCounting {
				configYAMLReqs.Add(1)
			}
			writer.Header().Set("ETag", etag)
			writer.Header().Set("Content-Type", "application/yaml")
			_, _ = writer.Write([]byte(doc))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config":
			writer.Header().Set("ETag", etag)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"observability":{"logs":{"debug":false}}}`))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/api-keys/claude":
			if isCounting {
				apiKeyReqs.Add(1)
			}
			writer.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(writer, `[{"name":"claude-1","base-url":"https://relay.test","keys":[{"api-key":"sk-claude","auth_index":%q}]}]`, authIdx)
		case strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/"):
			if isCounting {
				apiKeyReqs.Add(1)
			}
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`[]`))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/credentials":
			if credStatus != http.StatusOK {
				writer.WriteHeader(credStatus)
				_, _ = writer.Write([]byte(`{"error":"temporary outage"}`))
				return
			}
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"files":[]}`))
		default:
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(cpaServer.Close)

	var handler *Handler
	httpClient, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) { handler = h })
	inst, err := repo.GetInstance(t.Context(), "default")
	if err != nil {
		t.Fatal(err)
	}
	inst.BaseURL = cpaServer.URL
	inst.UpdatedAt = time.Now().UTC()
	if err := repo.UpsertInstance(t.Context(), inst); err != nil {
		t.Fatal(err)
	}

	if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
		RefreshInterval: time.Hour,
		ReloadGrace:     30 * time.Second,
		Now:             nowFn,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

	frames := openSSEAndWaitReady(t, httpClient, baseURL)

	// Step 0: Cold-start catchup — OMC booted while CPA was mid-reload; even with
	// an unchanged ETag (304), startup grace catches the newly settled auth_index.
	if got := readHTTPStateProviderAuthIndex(t, httpClient, baseURL, "claude-0"); got != "idx-initial" {
		t.Fatalf("bootstrap HTTP state auth_index = %q, want idx-initial", got)
	}
	advance(3 * time.Second)
	mu.Lock()
	claudeAuthIndex = "idx-boot-reloaded"
	mu.Unlock()
	if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
		t.Fatalf("cold-start catchup RefreshNow failed: %v", err)
	}
	if got := readHTTPStateProviderAuthIndex(t, httpClient, baseURL, "claude-0"); got != "idx-boot-reloaded" {
		t.Fatalf("cold-start catchup HTTP state auth_index = %q, want idx-boot-reloaded", got)
	}
	expectStateSyncWithScopes(t, frames, "cold-start catchup")

	// Step 1: External edit changes the file ETag, while CPA's async hot reload
	// has not yet regenerated auth_index (still returns idx-boot-reloaded).
	mu.Lock()
	yamlDoc += "# external edit saved before async reload finishes\n"
	mu.Unlock()
	if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
		t.Fatalf("first RefreshNow after external edit failed: %v", err)
	}
	expectStateSyncWithScopes(t, frames, "external edit")

	// Step 2: CPA completes async hot reload — ETag stays identical (304),
	// while /v8/management/config/api-keys/claude now reports idx-reloaded.
	advance(5 * time.Second)
	mu.Lock()
	claudeAuthIndex = "idx-reloaded"
	mu.Unlock()
	versionBeforeCatchup := handler.stateCoord.Version()
	if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
		t.Fatalf("RefreshNow inside grace window failed: %v", err)
	}
	if got := readHTTPStateProviderAuthIndex(t, httpClient, baseURL, "claude-0"); got != "idx-reloaded" {
		t.Fatalf("HTTP /management/state auth_index did not converge: got %q, want idx-reloaded", got)
	}
	if handler.stateCoord.Version() <= versionBeforeCatchup {
		t.Fatalf("expected state version to advance on auth_index convergence: before=%d after=%d", versionBeforeCatchup, handler.stateCoord.Version())
	}
	expectStateSyncWithScopes(t, frames, "catchup")

	// Step 3: Another tick inside the grace window with no further runtime drift
	// must NOT bump version or emit redundant syncs.
	advance(5 * time.Second)
	settledVersion := handler.stateCoord.Version()
	if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
		t.Fatalf("settled RefreshNow inside grace window failed: %v", err)
	}
	if handler.stateCoord.Version() != settledVersion {
		t.Fatalf("settled tick inside grace bumped version: before=%d after=%d", settledVersion, handler.stateCoord.Version())
	}

	// Step 4: Transient 503 during the grace window leaves the closing identity
	// check pending, so even AFTER the 30s grace window expires, recovery still
	// reconciles the updated auth_index before returning to zero-overhead 304.
	advance(5 * time.Second)
	mu.Lock()
	credentialsStatus = http.StatusServiceUnavailable
	claudeAuthIndex = "idx-after-outage"
	mu.Unlock()
	if err := handler.stateCoord.RefreshNow(t.Context()); err == nil {
		t.Fatal("expected RefreshNow to return transient 503 error during grace probe")
	}

	// Advance well past the 30s grace window, then restore /credentials to 200 OK.
	advance(45 * time.Second)
	mu.Lock()
	credentialsStatus = http.StatusOK
	mu.Unlock()
	if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
		t.Fatalf("post-outage reconciliation RefreshNow failed: %v", err)
	}
	if got := readHTTPStateProviderAuthIndex(t, httpClient, baseURL, "claude-0"); got != "idx-after-outage" {
		t.Fatalf("post-outage reconciliation past grace window did not converge: got %q, want idx-after-outage", got)
	}
	expectStateSyncWithScopes(t, frames, "post-outage")

	// Step 5: One post-deadline confirmation tick verifies no further drift and
	// closes grace; subsequent steady-state 304 ticks short-circuit with zero
	// api-keys/config.yaml reads.
	advance(5 * time.Second)
	if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
		t.Fatalf("post-outage closing confirmation RefreshNow failed: %v", err)
	}
	configVersionReqs.Store(0)
	apiKeyReqs.Store(0)
	configYAMLReqs.Store(0)
	counting.Store(true)
	if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
		t.Fatalf("post-grace RefreshNow failed: %v", err)
	}
	counting.Store(false)
	if configVersionReqs.Load() != 1 || apiKeyReqs.Load() != 0 || configYAMLReqs.Load() != 0 {
		t.Fatalf("post-grace 304 did not short-circuit cleanly: configVersion=%d apiKeys=%d yaml=%d",
			configVersionReqs.Load(), apiKeyReqs.Load(), configYAMLReqs.Load())
	}
}

func TestStateCoordinatorGraceClosingPassCatchesLateReloadAndProbeOutage(t *testing.T) {
	t.Run("late_reload_at_29s_caught_by_first_post_deadline_tick_at_31s", func(t *testing.T) {
		t.Setenv(envStateConditionalRefresh, "true")
		var (
			mu                sync.Mutex
			yamlDoc           = "config-version: 8\nobservability:\n  logs:\n    debug: false\n"
			claudeAuthIndex   = "idx-initial"
			clock             = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
			counting          atomic.Bool
			configVersionReqs atomic.Int64
			apiKeyReqs        atomic.Int64
			configYAMLReqs    atomic.Int64
		)
		nowFn := func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return clock
		}
		advance := func(d time.Duration) {
			mu.Lock()
			clock = clock.Add(d)
			mu.Unlock()
		}

		cpaServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			mu.Lock()
			doc := yamlDoc
			authIdx := claudeAuthIndex
			mu.Unlock()
			etag := rawConfigYAMLTag(doc)
			isCounting := counting.Load()

			switch {
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/config-version":
				if isCounting {
					configVersionReqs.Add(1)
				}
				if inm := strings.TrimSpace(request.Header.Get("If-None-Match")); inm != "" && inm == etag {
					writer.Header().Set("ETag", etag)
					writer.WriteHeader(http.StatusNotModified)
					return
				}
				writer.Header().Set("ETag", etag)
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte("8"))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml":
				if isCounting {
					configYAMLReqs.Add(1)
				}
				writer.Header().Set("ETag", etag)
				writer.Header().Set("Content-Type", "application/yaml")
				_, _ = writer.Write([]byte(doc))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config":
				writer.Header().Set("ETag", etag)
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{"observability":{"logs":{"debug":false}}}`))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/api-keys/claude":
				if isCounting {
					apiKeyReqs.Add(1)
				}
				writer.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(writer, `[{"name":"claude-1","base-url":"https://relay.test","keys":[{"api-key":"sk-claude","auth_index":%q}]}]`, authIdx)
			case strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/"):
				if isCounting {
					apiKeyReqs.Add(1)
				}
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`[]`))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/credentials":
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{"files":[]}`))
			default:
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{}`))
			}
		}))
		t.Cleanup(cpaServer.Close)

		var handler *Handler
		httpClient, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) { handler = h })
		inst, err := repo.GetInstance(t.Context(), "default")
		if err != nil {
			t.Fatal(err)
		}
		inst.BaseURL = cpaServer.URL
		inst.UpdatedAt = time.Now().UTC()
		if err := repo.UpsertInstance(t.Context(), inst); err != nil {
			t.Fatal(err)
		}
		if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
			RefreshInterval: time.Hour,
			ReloadGrace:     30 * time.Second,
			Now:             nowFn,
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

		frames := openSSEAndWaitReady(t, httpClient, baseURL)

		// Tick at +26s still sees old auth_index, so the grace window must remain open.
		advance(26 * time.Second)
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("+26s RefreshNow failed: %v", err)
		}

		// CPA finishes hot reload silently at +29s (ETag unchanged -> 304).
		advance(3 * time.Second)
		mu.Lock()
		claudeAuthIndex = "idx-late-29s"
		mu.Unlock()

		// First post-deadline tick at +31s executes the mandatory closing check,
		// adopts idx-late-29s, and publishes full-scope state_sync.
		advance(2 * time.Second)
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("+31s closing RefreshNow failed: %v", err)
		}
		if got := readHTTPStateProviderAuthIndex(t, httpClient, baseURL, "claude-0"); got != "idx-late-29s" {
			t.Fatalf("+31s closing check missed +29s reload on HTTP /management/state: got %q, want idx-late-29s", got)
		}
		expectStateSyncWithScopes(t, frames, "+31s closing pass")

		// Confirmation tick at +35s verifies no further drift and closes grace;
		// subsequent unchanged tick at +40s returns to steady-state 0 extra identity checks.
		advance(4 * time.Second)
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("+35s closing confirmation RefreshNow failed: %v", err)
		}
		advance(5 * time.Second)
		configVersionReqs.Store(0)
		apiKeyReqs.Store(0)
		configYAMLReqs.Store(0)
		counting.Store(true)
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("+40s steady-state RefreshNow failed: %v", err)
		}
		counting.Store(false)
		if configVersionReqs.Load() != 1 || apiKeyReqs.Load() != 0 || configYAMLReqs.Load() != 0 {
			t.Fatalf("+40s tick did not return to steady state: configVersion=%d apiKeys=%d yaml=%d",
				configVersionReqs.Load(), apiKeyReqs.Load(), configYAMLReqs.Load())
		}
	})

	for _, disableConditional := range []bool{false, true} {
		name := "config_version_503_spanning_deadline_still_runs_closing_check"
		if disableConditional {
			name = "disabled_conditional_yaml_503_spanning_deadline_still_runs_closing_check"
		}
		t.Run(name, func(t *testing.T) {
			var (
				mu                sync.Mutex
				yamlDoc           = "config-version: 8\nobservability:\n  logs:\n    debug: false\n"
				claudeAuthIndex   = "idx-initial"
				probeStatus       = http.StatusOK
				clock             = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
				counting          atomic.Bool
				configVersionReqs atomic.Int64
				apiKeyReqs        atomic.Int64
				configYAMLReqs    atomic.Int64
			)
			nowFn := func() time.Time {
				mu.Lock()
				defer mu.Unlock()
				return clock
			}
			advance := func(d time.Duration) {
				mu.Lock()
				clock = clock.Add(d)
				mu.Unlock()
			}

			cpaServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				mu.Lock()
				doc := yamlDoc
				authIdx := claudeAuthIndex
				status := probeStatus
				mu.Unlock()
				etag := rawConfigYAMLTag(doc)
				isCounting := counting.Load()

				switch {
				case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/config-version":
					if isCounting {
						configVersionReqs.Add(1)
					}
					if !disableConditional && status != http.StatusOK && request.Header.Get("If-None-Match") != "" {
						writer.WriteHeader(status)
						_, _ = writer.Write([]byte(`{"error":"probe unavailable"}`))
						return
					}
					if inm := strings.TrimSpace(request.Header.Get("If-None-Match")); inm != "" && inm == etag {
						writer.Header().Set("ETag", etag)
						writer.WriteHeader(http.StatusNotModified)
						return
					}
					writer.Header().Set("ETag", etag)
					writer.Header().Set("Content-Type", "application/json")
					_, _ = writer.Write([]byte("8"))
				case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml":
					if isCounting {
						configYAMLReqs.Add(1)
					}
					if disableConditional && status != http.StatusOK {
						writer.WriteHeader(status)
						_, _ = writer.Write([]byte(`{"error":"yaml unavailable"}`))
						return
					}
					writer.Header().Set("ETag", etag)
					writer.Header().Set("Content-Type", "application/yaml")
					_, _ = writer.Write([]byte(doc))
				case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config":
					writer.Header().Set("ETag", etag)
					writer.Header().Set("Content-Type", "application/json")
					_, _ = writer.Write([]byte(`{"observability":{"logs":{"debug":false}}}`))
				case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/api-keys/claude":
					if isCounting {
						apiKeyReqs.Add(1)
					}
					writer.Header().Set("Content-Type", "application/json")
					_, _ = fmt.Fprintf(writer, `[{"name":"claude-1","base-url":"https://relay.test","keys":[{"api-key":"sk-claude","auth_index":%q}]}]`, authIdx)
				case strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/"):
					if isCounting {
						apiKeyReqs.Add(1)
					}
					writer.Header().Set("Content-Type", "application/json")
					_, _ = writer.Write([]byte(`[]`))
				case request.Method == http.MethodGet && request.URL.Path == "/v8/management/credentials":
					writer.Header().Set("Content-Type", "application/json")
					_, _ = writer.Write([]byte(`{"files":[]}`))
				default:
					writer.Header().Set("Content-Type", "application/json")
					_, _ = writer.Write([]byte(`{}`))
				}
			}))
			t.Cleanup(cpaServer.Close)

			var handler *Handler
			httpClient, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) { handler = h })
			inst, err := repo.GetInstance(t.Context(), "default")
			if err != nil {
				t.Fatal(err)
			}
			inst.BaseURL = cpaServer.URL
			inst.UpdatedAt = time.Now().UTC()
			if err := repo.UpsertInstance(t.Context(), inst); err != nil {
				t.Fatal(err)
			}
			if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
				RefreshInterval:           time.Hour,
				ReloadGrace:               30 * time.Second,
				DisableConditionalRefresh: disableConditional,
				Now:                       nowFn,
			}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

			// Probe returns 503 spanning the +30s deadline while CPA finishes reload.
			mu.Lock()
			probeStatus = http.StatusServiceUnavailable
			claudeAuthIndex = "idx-recovered"
			mu.Unlock()
			advance(26 * time.Second)
			if err := handler.stateCoord.RefreshNow(t.Context()); err == nil {
				t.Fatal("expected +26s probe 503 error")
			}
			advance(5 * time.Second) // +31s
			if err := handler.stateCoord.RefreshNow(t.Context()); err == nil {
				t.Fatal("expected +31s probe 503 error")
			}

			// Probe recovers at +35s: mandatory closing check must still execute
			// and adopt idx-recovered.
			advance(4 * time.Second) // +35s
			mu.Lock()
			probeStatus = http.StatusOK
			mu.Unlock()
			if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
				t.Fatalf("+35s recovery RefreshNow failed: %v", err)
			}
			if got := readHTTPStateProviderAuthIndex(t, httpClient, baseURL, "claude-0"); got != "idx-recovered" {
				t.Fatalf("+35s recovery missed reload on HTTP /management/state: got %q, want idx-recovered", got)
			}

			// Confirmation tick at +40s closes grace; subsequent tick at +45s
			// must be back in zero-extra-identity-check steady state.
			advance(5 * time.Second)
			if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
				t.Fatalf("+40s closing confirmation RefreshNow failed: %v", err)
			}
			advance(5 * time.Second)
			configVersionReqs.Store(0)
			apiKeyReqs.Store(0)
			configYAMLReqs.Store(0)
			counting.Store(true)
			if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
				t.Fatalf("+45s steady-state RefreshNow failed: %v", err)
			}
			counting.Store(false)
			if apiKeyReqs.Load() != 0 {
				t.Fatalf("+45s steady-state tick unexpectedly re-queried api-keys: %d", apiKeyReqs.Load())
			}
			if disableConditional {
				if configYAMLReqs.Load() != 1 || configVersionReqs.Load() != 0 {
					t.Fatalf("disabled-conditional steady-state reqs: yaml=%d version=%d, want 1/0", configYAMLReqs.Load(), configVersionReqs.Load())
				}
			} else if configVersionReqs.Load() != 1 || configYAMLReqs.Load() != 0 {
				t.Fatalf("conditional steady-state reqs: version=%d yaml=%d, want 1/0", configVersionReqs.Load(), configYAMLReqs.Load())
			}
		})
	}

	t.Run("in_flight_load_started_before_deadline_committing_after_deadline_does_not_close_grace", func(t *testing.T) {
		t.Setenv(envStateConditionalRefresh, "true")
		var (
			mu                  sync.Mutex
			yamlDoc             = "config-version: 8\nobservability:\n  logs:\n    debug: false\n"
			claudeAuthIndex     = "idx-initial"
			clock               = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
			pauseNextLoadClaude atomic.Bool
			loadClaudePaused    = make(chan struct{})
			resumeLoadClaude    = make(chan struct{})
			claudeReadsAtMid    atomic.Int32
			counting            atomic.Bool
			configVersionReqs   atomic.Int64
			apiKeyReqs          atomic.Int64
		)
		nowFn := func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return clock
		}
		advance := func(d time.Duration) {
			mu.Lock()
			clock = clock.Add(d)
			mu.Unlock()
		}

		cpaServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			mu.Lock()
			doc := yamlDoc
			authIdx := claudeAuthIndex
			mu.Unlock()
			etag := rawConfigYAMLTag(doc)
			isCounting := counting.Load()

			switch {
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/config-version":
				if isCounting {
					configVersionReqs.Add(1)
				}
				writer.Header().Set("ETag", etag)
				if request.Header.Get("If-None-Match") == etag {
					writer.WriteHeader(http.StatusNotModified)
					return
				}
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte("8"))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml":
				writer.Header().Set("Content-Type", "application/yaml")
				writer.Header().Set("ETag", etag)
				_, _ = writer.Write([]byte(doc))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config":
				writer.Header().Set("Content-Type", "application/json")
				writer.Header().Set("ETag", etag)
				_, _ = writer.Write([]byte(`{"observability":{"logs":{"debug":false}}}`))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/api-keys/claude":
				if isCounting {
					apiKeyReqs.Add(1)
				}
				// Let the 1st read at idx-mid (from checkRuntimeIdentity) return
				// immediately, then capture authIdx=idx-mid on the 2nd read (from
				// Load) and pause before replying so Load commits stale idx-mid
				// at +31s after CPA has switched to idx-final at +29s.
				if pauseNextLoadClaude.Load() && authIdx == "idx-mid" && claudeReadsAtMid.Add(1) == 2 {
					pauseNextLoadClaude.Store(false)
					close(loadClaudePaused)
					select {
					case <-resumeLoadClaude:
					case <-request.Context().Done():
						return
					}
				}
				writer.Header().Set("Content-Type", "application/json")
				writer.Header().Set("ETag", etag)
				_, _ = fmt.Fprintf(writer, `[{"name":"claude-1","base-url":"https://relay.test","keys":[{"api-key":"sk-claude","auth_index":%q}]}]`, authIdx)
			case strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/"):
				if isCounting {
					apiKeyReqs.Add(1)
				}
				writer.Header().Set("Content-Type", "application/json")
				writer.Header().Set("ETag", etag)
				_, _ = writer.Write([]byte(`[]`))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/credentials":
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{"files":[]}`))
			default:
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{}`))
			}
		}))
		t.Cleanup(cpaServer.Close)

		var handler *Handler
		httpClient, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) { handler = h })
		inst, err := repo.GetInstance(t.Context(), "default")
		if err != nil {
			t.Fatal(err)
		}
		inst.BaseURL = cpaServer.URL
		inst.UpdatedAt = time.Now().UTC()
		if err := repo.UpsertInstance(t.Context(), inst); err != nil {
			t.Fatal(err)
		}
		if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
			RefreshInterval: time.Hour,
			ReloadGrace:     30 * time.Second,
			Now:             nowFn,
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

		frames := openSSEAndWaitReady(t, httpClient, baseURL)

		// At +25s, an intermediate auth_index triggers a same-ETag Load that reads
		// idx-mid and then pauses before committing.
		advance(25 * time.Second)
		mu.Lock()
		claudeAuthIndex = "idx-mid"
		mu.Unlock()
		pauseNextLoadClaude.Store(true)
		refreshDone := make(chan error, 1)
		go func() {
			refreshDone <- handler.stateCoord.RefreshNow(t.Context())
		}()
		select {
		case <-loadClaudePaused:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for +25s Load to pause")
		}

		// While the +25s Load is in flight, CPA settles to idx-final at +29s,
		// and the +25s Load finally commits idx-mid at +31s (past the +30s deadline).
		advance(4 * time.Second) // +29s
		mu.Lock()
		claudeAuthIndex = "idx-final"
		mu.Unlock()
		advance(2 * time.Second) // +31s
		close(resumeLoadClaude)
		select {
		case err := <-refreshDone:
			if err != nil {
				t.Fatalf("+25s/+31s Load RefreshNow failed: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for +25s/+31s RefreshNow")
		}
		if got := readHTTPStateProviderAuthIndex(t, httpClient, baseURL, "claude-0"); got != "idx-mid" {
			t.Fatalf("+25s/+31s straddling Load HTTP state = %q, want idx-mid", got)
		}
		expectStateSyncWithScopes(t, frames, "+25s/+31s load commit")

		// Even though OnCommit ran at +31s (now >= deadline), OnCommit must NOT
		// close grace: the next unchanged 304 tick runs the post-deadline closing
		// check and converges to idx-final.
		advance(1 * time.Second) // +32s
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("+32s post-commit closing RefreshNow failed: %v", err)
		}
		if got := readHTTPStateProviderAuthIndex(t, httpClient, baseURL, "claude-0"); got != "idx-final" {
			t.Fatalf("+32s closing check missed idx-final after straddling commit: got %q", got)
		}
		expectStateSyncWithScopes(t, frames, "+32s straddling-commit catchup")

		// One clean post-deadline confirmation tick closes grace; next tick is steady state.
		advance(3 * time.Second) // +35s
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("+35s closing confirmation RefreshNow failed: %v", err)
		}
		advance(5 * time.Second) // +40s
		configVersionReqs.Store(0)
		apiKeyReqs.Store(0)
		counting.Store(true)
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("+40s steady-state RefreshNow failed: %v", err)
		}
		counting.Store(false)
		if configVersionReqs.Load() != 1 || apiKeyReqs.Load() != 0 {
			t.Fatalf("+40s steady-state tick did not short-circuit: configVersion=%d apiKeys=%d",
				configVersionReqs.Load(), apiKeyReqs.Load())
		}
	})

	t.Run("concurrent_commit_during_config_version_probe_preserves_pending_grace", func(t *testing.T) {
		t.Setenv(envStateConditionalRefresh, "true")
		const (
			docV1 = "config-version: 8\nobservability:\n  logs:\n    debug: false\n"
			docV2 = "config-version: 8\nobservability:\n  logs:\n    debug: true\n"
		)
		etagV1 := rawConfigYAMLTag(docV1)
		var (
			mu                sync.Mutex
			yamlDoc           = docV1
			claudeAuthIndex   = "idx-v1"
			clock             = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
			pauseFirstV1Probe atomic.Bool
			v1ProbePaused     = make(chan struct{})
			releaseV1Probe    = make(chan struct{})
			counting          atomic.Bool
			configVersionReqs atomic.Int64
			apiKeyReqs        atomic.Int64
		)
		nowFn := func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return clock
		}
		advance := func(d time.Duration) {
			mu.Lock()
			clock = clock.Add(d)
			mu.Unlock()
		}

		cpaServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/config-version" &&
				request.Header.Get("If-None-Match") == etagV1 && pauseFirstV1Probe.CompareAndSwap(true, false) {
				close(v1ProbePaused)
				select {
				case <-releaseV1Probe:
				case <-request.Context().Done():
					return
				}
				// Answer 304 for the stale v1 probe after v2 has committed.
				writer.Header().Set("ETag", etagV1)
				writer.WriteHeader(http.StatusNotModified)
				return
			}

			mu.Lock()
			doc := yamlDoc
			authIdx := claudeAuthIndex
			mu.Unlock()
			etag := rawConfigYAMLTag(doc)
			isCounting := counting.Load()

			switch {
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/config-version":
				if isCounting {
					configVersionReqs.Add(1)
				}
				writer.Header().Set("ETag", etag)
				if request.Header.Get("If-None-Match") == etag {
					writer.WriteHeader(http.StatusNotModified)
					return
				}
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte("8"))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml":
				writer.Header().Set("Content-Type", "application/yaml")
				writer.Header().Set("ETag", etag)
				_, _ = writer.Write([]byte(doc))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config":
				writer.Header().Set("Content-Type", "application/json")
				writer.Header().Set("ETag", etag)
				if doc == docV2 {
					_, _ = writer.Write([]byte(`{"observability":{"logs":{"debug":true}}}`))
				} else {
					_, _ = writer.Write([]byte(`{"observability":{"logs":{"debug":false}}}`))
				}
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/api-keys/claude":
				if isCounting {
					apiKeyReqs.Add(1)
				}
				writer.Header().Set("Content-Type", "application/json")
				writer.Header().Set("ETag", etag)
				_, _ = fmt.Fprintf(writer, `[{"name":"claude-1","base-url":"https://relay.test","keys":[{"api-key":"sk-claude","auth_index":%q}]}]`, authIdx)
			case strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/"):
				if isCounting {
					apiKeyReqs.Add(1)
				}
				writer.Header().Set("Content-Type", "application/json")
				writer.Header().Set("ETag", etag)
				_, _ = writer.Write([]byte(`[]`))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/credentials":
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{"files":[]}`))
			default:
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{}`))
			}
		}))
		t.Cleanup(cpaServer.Close)

		var handler *Handler
		httpClient, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) { handler = h })
		inst, err := repo.GetInstance(t.Context(), "default")
		if err != nil {
			t.Fatal(err)
		}
		inst.BaseURL = cpaServer.URL
		inst.UpdatedAt = time.Now().UTC()
		if err := repo.UpsertInstance(t.Context(), inst); err != nil {
			t.Fatal(err)
		}
		if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
			RefreshInterval: time.Hour,
			ReloadGrace:     30 * time.Second,
			Now:             nowFn,
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

		frames := openSSEAndWaitReady(t, httpClient, baseURL)

		// Advance past v1's grace deadline, then start a RefreshNow that captures
		// version 1 (probeV1 with idx-v1) in PrepareHasChanged and pauses inside
		// config-version I/O.
		advance(31 * time.Second)
		pauseFirstV1Probe.Store(true)
		staleRefreshDone := make(chan error, 1)
		go func() {
			staleRefreshDone <- handler.stateCoord.RefreshNow(t.Context())
		}()
		select {
		case <-v1ProbePaused:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for v1 config-version probe to pause")
		}

		// While the v1 probe is in flight, a concurrent RefreshNow observes docV2
		// with transitional auth_index idx-v2-old and commits version 2.
		mu.Lock()
		yamlDoc = docV2
		claudeAuthIndex = "idx-v2-old"
		mu.Unlock()
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("concurrent v2 RefreshNow failed: %v", err)
		}
		if got := readHTTPStateProviderAuthIndex(t, httpClient, baseURL, "claude-0"); got != "idx-v2-old" {
			t.Fatalf("v2 commit HTTP state = %q, want idx-v2-old", got)
		}
		expectStateSyncWithScopes(t, frames, "concurrent v2 commit")

		// Advance past v2's grace deadline too (+62s total) and have CPA settle to
		// idx-v1 (matching stale probeV1's digest!). When the stale v1 probe
		// resumes and receives 304, checkRuntimeIdentity must see that
		// preparedVersion (1) != lastBaselineVersion (2) and leave
		// identityCheckPending armed for version 2.
		advance(31 * time.Second)
		mu.Lock()
		claudeAuthIndex = "idx-v1"
		mu.Unlock()
		close(releaseV1Probe)
		select {
		case err := <-staleRefreshDone:
			if err != nil {
				t.Fatalf("stale v1 RefreshNow failed: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for stale v1 RefreshNow")
		}

		// Next tick runs the real closing check for version 2 and adopts idx-v1.
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("post-stale v2 closing RefreshNow failed: %v", err)
		}
		if got := readHTTPStateProviderAuthIndex(t, httpClient, baseURL, "claude-0"); got != "idx-v1" {
			t.Fatalf("stale v1 probe prematurely closed v2 grace: got %q, want idx-v1", got)
		}
		expectStateSyncWithScopes(t, frames, "post-stale v2 catchup")

		// One confirmation tick closes v2 grace; next tick is zero-overhead 304.
		advance(5 * time.Second)
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("v2 closing confirmation RefreshNow failed: %v", err)
		}
		advance(5 * time.Second)
		configVersionReqs.Store(0)
		apiKeyReqs.Store(0)
		counting.Store(true)
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("v2 steady-state RefreshNow failed: %v", err)
		}
		counting.Store(false)
		if configVersionReqs.Load() != 1 || apiKeyReqs.Load() != 0 {
			t.Fatalf("v2 steady-state tick did not short-circuit: configVersion=%d apiKeys=%d",
				configVersionReqs.Load(), apiKeyReqs.Load())
		}
	})

	t.Run("notify_during_grace_does_not_suppress_auth_index_catchup", func(t *testing.T) {
		t.Setenv(envStateConditionalRefresh, "true")
		var (
			mu                sync.Mutex
			yamlDoc           = "config-version: 8\nobservability:\n  logs:\n    debug: false\n"
			claudeAuthIndex   = "idx-before-notify"
			clock             = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
			counting          atomic.Bool
			configVersionReqs atomic.Int64
			apiKeyReqs        atomic.Int64
		)
		nowFn := func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return clock
		}
		advance := func(d time.Duration) {
			mu.Lock()
			clock = clock.Add(d)
			mu.Unlock()
		}

		cpaServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			mu.Lock()
			doc := yamlDoc
			authIdx := claudeAuthIndex
			mu.Unlock()
			etag := rawConfigYAMLTag(doc)
			isCounting := counting.Load()

			switch {
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/config-version":
				if isCounting {
					configVersionReqs.Add(1)
				}
				writer.Header().Set("ETag", etag)
				if request.Header.Get("If-None-Match") == etag {
					writer.WriteHeader(http.StatusNotModified)
					return
				}
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte("8"))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml":
				writer.Header().Set("Content-Type", "application/yaml")
				writer.Header().Set("ETag", etag)
				_, _ = writer.Write([]byte(doc))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config":
				writer.Header().Set("Content-Type", "application/json")
				writer.Header().Set("ETag", etag)
				_, _ = writer.Write([]byte(`{"observability":{"logs":{"debug":false}}}`))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/api-keys/claude":
				if isCounting {
					apiKeyReqs.Add(1)
				}
				writer.Header().Set("Content-Type", "application/json")
				writer.Header().Set("ETag", etag)
				_, _ = fmt.Fprintf(writer, `[{"name":"claude-1","base-url":"https://relay.test","keys":[{"api-key":"sk-claude","auth_index":%q}]}]`, authIdx)
			case strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/"):
				if isCounting {
					apiKeyReqs.Add(1)
				}
				writer.Header().Set("Content-Type", "application/json")
				writer.Header().Set("ETag", etag)
				_, _ = writer.Write([]byte(`[]`))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/credentials":
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{"files":[]}`))
			default:
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{}`))
			}
		}))
		t.Cleanup(cpaServer.Close)

		var handler *Handler
		httpClient, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) { handler = h })
		inst, err := repo.GetInstance(t.Context(), "default")
		if err != nil {
			t.Fatal(err)
		}
		inst.BaseURL = cpaServer.URL
		inst.UpdatedAt = time.Now().UTC()
		if err := repo.UpsertInstance(t.Context(), inst); err != nil {
			t.Fatal(err)
		}
		if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
			RefreshInterval: time.Hour,
			ReloadGrace:     30 * time.Second,
			Now:             nowFn,
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

		frames := openSSEAndWaitReady(t, httpClient, baseURL)

		// Saving a local preference (such as custom model icons) calls Notify,
		// advancing SSE Version without changing BaselineGen.
		versionBefore := handler.stateCoord.Version()
		baselineGenBefore := handler.stateCoord.BaselineGen()
		handler.stateCoord.Notify("preferences")
		if handler.stateCoord.Version() <= versionBefore {
			t.Fatalf("Notify did not advance Version: before=%d after=%d", versionBefore, handler.stateCoord.Version())
		}
		if handler.stateCoord.BaselineGen() != baselineGenBefore {
			t.Fatalf("Notify unexpectedly advanced BaselineGen: before=%d after=%d", baselineGenBefore, handler.stateCoord.BaselineGen())
		}
		// Drain the preferences state_sync frame emitted by Notify.
		select {
		case frame := <-frames:
			if frame.event != statecoord.EventStateSync {
				t.Fatalf("expected preferences state_sync frame, got %+v", frame)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for Notify state_sync frame")
		}

		// CPA finishes async hot reload during the grace window (ETag unchanged -> 304).
		advance(5 * time.Second)
		mu.Lock()
		claudeAuthIndex = "idx-after-notify"
		mu.Unlock()
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("RefreshNow after Notify failed: %v", err)
		}
		if got := readHTTPStateProviderAuthIndex(t, httpClient, baseURL, "claude-0"); got != "idx-after-notify" {
			t.Fatalf("Notify suppressed grace catchup on HTTP /management/state: got %q, want idx-after-notify", got)
		}
		expectStateSyncWithScopes(t, frames, "post-notify catchup")

		// Post-deadline closing pass closes grace and returns to steady-state 304.
		advance(30 * time.Second)
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("post-deadline closing RefreshNow failed: %v", err)
		}
		advance(5 * time.Second)
		configVersionReqs.Store(0)
		apiKeyReqs.Store(0)
		counting.Store(true)
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("steady-state RefreshNow failed: %v", err)
		}
		counting.Store(false)
		if configVersionReqs.Load() != 1 || apiKeyReqs.Load() != 0 {
			t.Fatalf("steady-state tick did not short-circuit after Notify catchup: configVersion=%d apiKeys=%d",
				configVersionReqs.Load(), apiKeyReqs.Load())
		}
	})

	t.Run("periodic_runtime_identity_recheck_converges_after_grace_closes", func(t *testing.T) {
		t.Setenv(envStateConditionalRefresh, "true")
		var (
			mu                sync.Mutex
			yamlDoc           = "config-version: 8\nobservability:\n  logs:\n    debug: false\n"
			claudeAuthIndex   = "idx-steady"
			credentialsStatus = http.StatusOK
			clock             = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
			counting          atomic.Bool
			configVersionReqs atomic.Int64
			apiKeyReqs        atomic.Int64
		)
		nowFn := func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return clock
		}
		advance := func(d time.Duration) {
			mu.Lock()
			clock = clock.Add(d)
			mu.Unlock()
		}

		cpaServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			mu.Lock()
			doc := yamlDoc
			authIdx := claudeAuthIndex
			credStatus := credentialsStatus
			mu.Unlock()
			etag := rawConfigYAMLTag(doc)
			isCounting := counting.Load()

			switch {
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/config-version":
				if isCounting {
					configVersionReqs.Add(1)
				}
				writer.Header().Set("ETag", etag)
				if request.Header.Get("If-None-Match") == etag {
					writer.WriteHeader(http.StatusNotModified)
					return
				}
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte("8"))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml":
				writer.Header().Set("Content-Type", "application/yaml")
				writer.Header().Set("ETag", etag)
				_, _ = writer.Write([]byte(doc))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config":
				writer.Header().Set("Content-Type", "application/json")
				writer.Header().Set("ETag", etag)
				_, _ = writer.Write([]byte(`{"observability":{"logs":{"debug":false}}}`))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/api-keys/claude":
				if isCounting {
					apiKeyReqs.Add(1)
				}
				writer.Header().Set("Content-Type", "application/json")
				writer.Header().Set("ETag", etag)
				_, _ = fmt.Fprintf(writer, `[{"name":"claude-1","base-url":"https://relay.test","keys":[{"api-key":"sk-claude","auth_index":%q}]}]`, authIdx)
			case strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/"):
				if isCounting {
					apiKeyReqs.Add(1)
				}
				writer.Header().Set("Content-Type", "application/json")
				writer.Header().Set("ETag", etag)
				_, _ = writer.Write([]byte(`[]`))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/credentials":
				if credStatus != http.StatusOK {
					writer.WriteHeader(credStatus)
					_, _ = writer.Write([]byte(`{"error":"temporary outage"}`))
					return
				}
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{"files":[]}`))
			default:
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{}`))
			}
		}))
		t.Cleanup(cpaServer.Close)

		var handler *Handler
		httpClient, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) { handler = h })
		inst, err := repo.GetInstance(t.Context(), "default")
		if err != nil {
			t.Fatal(err)
		}
		inst.BaseURL = cpaServer.URL
		inst.UpdatedAt = time.Now().UTC()
		if err := repo.UpsertInstance(t.Context(), inst); err != nil {
			t.Fatal(err)
		}
		if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
			RefreshInterval:                time.Hour,
			ReloadGrace:                    30 * time.Second,
			RuntimeIdentityRecheckInterval: 45 * time.Second,
			Now:                            nowFn,
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

		frames := openSSEAndWaitReady(t, httpClient, baseURL)

		// Close the initial 30s grace window at +31s.
		advance(31 * time.Second)
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("closing grace RefreshNow failed: %v", err)
		}

		// (a) Before the 45s periodic recheck interval elapses (+20s), steady-state
		// 304 must NOT issue any extra family/auth-file reads.
		advance(20 * time.Second)
		configVersionReqs.Store(0)
		apiKeyReqs.Store(0)
		counting.Store(true)
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("pre-interval steady RefreshNow failed: %v", err)
		}
		counting.Store(false)
		if configVersionReqs.Load() != 1 || apiKeyReqs.Load() != 0 {
			t.Fatalf("pre-interval steady tick queried api-keys: version=%d apiKeys=%d, want 1/0",
				configVersionReqs.Load(), apiKeyReqs.Load())
		}

		// (b) CPA finishes an unusually slow hot reload after grace closed while
		// stored ETag stays unchanged. First due recheck hits a transient 503;
		// lastIdentityCheckAt must NOT advance, so the very next tick retries
		// immediately and converges to idx-delayed.
		advance(26 * time.Second) // 46s since closing check >= 45s interval
		mu.Lock()
		claudeAuthIndex = "idx-delayed"
		credentialsStatus = http.StatusServiceUnavailable
		mu.Unlock()
		if err := handler.stateCoord.RefreshNow(t.Context()); err == nil {
			t.Fatal("expected periodic recheck transient 503 error")
		}

		mu.Lock()
		credentialsStatus = http.StatusOK
		mu.Unlock()
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("periodic recheck retry RefreshNow failed: %v", err)
		}
		if got := readHTTPStateProviderAuthIndex(t, httpClient, baseURL, "claude-0"); got != "idx-delayed" {
			t.Fatalf("periodic recheck did not converge HTTP /management/state: got %q, want idx-delayed", got)
		}
		expectStateSyncWithScopes(t, frames, "periodic recheck convergence")

		// Immediately after convergence (10s < 45s), steady-state ticks return to
		// single config-version 304 without extra api-keys reads.
		advance(10 * time.Second)
		configVersionReqs.Store(0)
		apiKeyReqs.Store(0)
		counting.Store(true)
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("post-recheck steady RefreshNow failed: %v", err)
		}
		counting.Store(false)
		if configVersionReqs.Load() != 1 || apiKeyReqs.Load() != 0 {
			t.Fatalf("post-recheck steady tick did not short-circuit: version=%d apiKeys=%d, want 1/0",
				configVersionReqs.Load(), apiKeyReqs.Load())
		}
	})

	t.Run("same_etag_baseline_commit_during_identity_check_does_not_close_grace", func(t *testing.T) {
		t.Setenv(envStateConditionalRefresh, "true")
		var (
			mu                sync.Mutex
			yamlDoc           = "config-version: 8\nobservability:\n  logs:\n    debug: false\n"
			claudeAuthIndex   = "idx-initial"
			clock             = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
			pauseNextCheck    atomic.Bool
			checkPaused       = make(chan struct{})
			resumeCheck       = make(chan struct{})
			counting          atomic.Bool
			configVersionReqs atomic.Int64
			apiKeyReqs        atomic.Int64
		)
		nowFn := func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return clock
		}
		advance := func(d time.Duration) {
			mu.Lock()
			clock = clock.Add(d)
			mu.Unlock()
		}

		cpaServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			mu.Lock()
			doc := yamlDoc
			authIdx := claudeAuthIndex
			mu.Unlock()
			etag := rawConfigYAMLTag(doc)
			isCounting := counting.Load()

			switch {
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/config-version":
				if isCounting {
					configVersionReqs.Add(1)
				}
				writer.Header().Set("ETag", etag)
				if request.Header.Get("If-None-Match") == etag {
					writer.WriteHeader(http.StatusNotModified)
					return
				}
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte("8"))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml":
				writer.Header().Set("Content-Type", "application/yaml")
				writer.Header().Set("ETag", etag)
				_, _ = writer.Write([]byte(doc))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config":
				writer.Header().Set("Content-Type", "application/json")
				writer.Header().Set("ETag", etag)
				_, _ = writer.Write([]byte(`{"observability":{"logs":{"debug":false}}}`))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/api-keys/claude":
				if isCounting {
					apiKeyReqs.Add(1)
				}
				if pauseNextCheck.CompareAndSwap(true, false) {
					close(checkPaused)
					select {
					case <-resumeCheck:
					case <-request.Context().Done():
						return
					}
				}
				writer.Header().Set("Content-Type", "application/json")
				writer.Header().Set("ETag", etag)
				_, _ = fmt.Fprintf(writer, `[{"name":"claude-1","base-url":"https://relay.test","keys":[{"api-key":"sk-claude","auth_index":%q}]}]`, authIdx)
			case strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/"):
				if isCounting {
					apiKeyReqs.Add(1)
				}
				writer.Header().Set("Content-Type", "application/json")
				writer.Header().Set("ETag", etag)
				_, _ = writer.Write([]byte(`[]`))
			case request.Method == http.MethodGet && request.URL.Path == "/v8/management/credentials":
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{"files":[]}`))
			default:
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{}`))
			}
		}))
		t.Cleanup(cpaServer.Close)

		var handler *Handler
		httpClient, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) { handler = h })
		inst, err := repo.GetInstance(t.Context(), "default")
		if err != nil {
			t.Fatal(err)
		}
		inst.BaseURL = cpaServer.URL
		inst.UpdatedAt = time.Now().UTC()
		if err := repo.UpsertInstance(t.Context(), inst); err != nil {
			t.Fatal(err)
		}
		if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
			RefreshInterval:                time.Hour,
			ReloadGrace:                    30 * time.Second,
			RuntimeIdentityRecheckInterval: -1, // disable periodic recheck to isolate grace-closing atomicity
			Now:                            nowFn,
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

		frames := openSSEAndWaitReady(t, httpClient, baseURL)

		// Advance past grace deadline (+31s) and pause a post-deadline identity
		// check inside runtimeIdentityChanged (already captured authIdx=idx-initial).
		advance(31 * time.Second)
		pauseNextCheck.Store(true)
		staleDone := make(chan error, 1)
		go func() {
			staleDone <- handler.stateCoord.RefreshNow(t.Context())
		}()
		select {
		case <-checkPaused:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for post-deadline identity check to pause")
		}

		// Commit an unchanged-ETag baseline generation (e.g. clean slice repair)
		// while the stale gen=1 check is still in flight, and switch CPA's
		// runtime auth_index to idx-after-commit.
		genBefore := handler.stateCoord.BaselineGen()
		if !handler.stateCoord.UpdateBaseline(func(state *projectedConfigState, _ []statecoord.DomainKey) {}) {
			t.Fatal("UpdateBaseline unexpectedly returned false")
		}
		if handler.stateCoord.BaselineGen() != genBefore+1 {
			t.Fatalf("BaselineGen = %d, want %d", handler.stateCoord.BaselineGen(), genBefore+1)
		}
		mu.Lock()
		claudeAuthIndex = "idx-after-commit"
		mu.Unlock()

		// Release the stale gen=1 check (returns changed=false): DoIfBaselineGen
		// must prevent it from clearing identityCheckPending on gen=2.
		close(resumeCheck)
		select {
		case err := <-staleDone:
			if err != nil {
				t.Fatalf("stale post-deadline RefreshNow failed: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for stale post-deadline RefreshNow")
		}

		// Because grace remained open for gen=2 (and periodic recheck is disabled),
		// the next unchanged 304 tick MUST still execute checkRuntimeIdentity and
		// adopt idx-after-commit.
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("gen=2 closing RefreshNow failed: %v", err)
		}
		if got := readHTTPStateProviderAuthIndex(t, httpClient, baseURL, "claude-0"); got != "idx-after-commit" {
			t.Fatalf("stale gen=1 check prematurely closed gen=2 grace: got %q, want idx-after-commit", got)
		}
		expectStateSyncWithScopes(t, frames, "gen=2 grace catchup")

		// One clean post-deadline confirmation tick closes gen=2 grace cleanly.
		advance(5 * time.Second)
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("gen=2 closing confirmation RefreshNow failed: %v", err)
		}
		advance(5 * time.Second)
		configVersionReqs.Store(0)
		apiKeyReqs.Store(0)
		counting.Store(true)
		if err := handler.stateCoord.RefreshNow(t.Context()); err != nil {
			t.Fatalf("post-close steady RefreshNow failed: %v", err)
		}
		counting.Store(false)
		if configVersionReqs.Load() != 1 || apiKeyReqs.Load() != 0 {
			t.Fatalf("post-close steady tick did not short-circuit: version=%d apiKeys=%d",
				configVersionReqs.Load(), apiKeyReqs.Load())
		}
	})
}

func TestManagementProviderSliceRepairBroadcastsScopedStateSync(t *testing.T) {
	t.Setenv(envStateConditionalRefresh, "true")
	const doc = "config-version: 8\nobservability:\n  logs:\n    debug: false\n"
	etag := rawConfigYAMLTag(doc)
	var codexDegraded atomic.Bool
	codexDegraded.Store(true)

	cpaServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch {
		case request.URL.Path == "/v8/management/config/config-version":
			writer.Header().Set("ETag", etag)
			_, _ = writer.Write([]byte("8"))
		case request.URL.Path == "/v8/management/config.yaml":
			writer.Header().Set("ETag", etag)
			writer.Header().Set("Content-Type", "application/yaml")
			_, _ = writer.Write([]byte(doc))
		case request.URL.Path == "/v8/management/config":
			writer.Header().Set("ETag", etag)
			_, _ = writer.Write([]byte(`{"observability":{"logs":{"debug":false}}}`))
		case request.URL.Path == "/v8/management/config/api-keys/codex":
			if codexDegraded.Load() {
				writer.WriteHeader(http.StatusServiceUnavailable)
				_, _ = writer.Write([]byte(`{"error":"temporary outage"}`))
				return
			}
			writer.Header().Set("ETag", etag)
			_, _ = writer.Write([]byte(`[{"name":"codex-1","base-url":"https://codex.test/v1","keys":[{"api-key":"sk-codex","auth_index":"idx-codex-ok"}]}]`))
		case strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/"):
			writer.Header().Set("ETag", etag)
			_, _ = writer.Write([]byte(`[]`))
		case request.URL.Path == "/v8/management/credentials":
			_, _ = writer.Write([]byte(`{"files":[]}`))
		default:
			_, _ = writer.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(cpaServer.Close)

	var handler *Handler
	httpClient, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) { handler = h })
	inst, err := repo.GetInstance(t.Context(), "default")
	if err != nil {
		t.Fatal(err)
	}
	inst.BaseURL = cpaServer.URL
	inst.UpdatedAt = time.Now().UTC()
	if err := repo.UpsertInstance(t.Context(), inst); err != nil {
		t.Fatal(err)
	}
	if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{RefreshInterval: time.Hour}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

	frames := openSSEAndWaitReady(t, httpClient, baseURL)
	versionBefore := handler.stateCoord.Version()

	// Restore codex upstream and trigger GET /providers, which repairs the
	// degraded slice via RefreshCleanBaseline and must broadcast scoped state_sync.
	codexDegraded.Store(false)
	resp, raw := getJSON(t, httpClient, baseURL+"/omc/api/v1/management/providers")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /management/providers = %d %s", resp.StatusCode, raw)
	}

	select {
	case frame := <-frames:
		if frame.event != statecoord.EventStateSync {
			t.Fatalf("repair SSE event = %+v, want %q", frame, statecoord.EventStateSync)
		}
		var payload struct {
			Version uint64   `json:"version"`
			Scopes  []string `json:"scopes"`
		}
		if err := json.Unmarshal([]byte(frame.data), &payload); err != nil {
			t.Fatalf("decode repair SSE payload (%q): %v", frame.data, err)
		}
		if payload.Version <= versionBefore {
			t.Fatalf("repair SSE version = %d, want > %d", payload.Version, versionBefore)
		}
		wantScopes := []string{
			"management-identity-directory",
			"management-providers",
			"management-providers-sanitized",
			"management-routing",
		}
		if !slices.Equal(payload.Scopes, wantScopes) {
			t.Fatalf("repair SSE scopes = %v, want %v", payload.Scopes, wantScopes)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for provider slice repair state_sync SSE event")
	}
}

func TestStateCoordinatorMissingV8FamilyRouteMarksSliceFailedAndBlocksArchival(t *testing.T) {
	t.Setenv(envStateConditionalRefresh, "true")

	for _, tc := range []struct {
		name       string
		failPath   string
		status     int
		wantFamily management.ConfigKeyFamily
		wantOpenAI bool
	}{
		{name: "claude_plain_404", failPath: "/v8/management/config/api-keys/claude", status: http.StatusNotFound, wantFamily: management.ConfigFamilyClaude},
		{name: "claude_405", failPath: "/v8/management/config/api-keys/claude", status: http.StatusMethodNotAllowed, wantFamily: management.ConfigFamilyClaude},
		{name: "openai_compat_501", failPath: "/v8/management/config/api-keys/openai-compatibility", status: http.StatusNotImplemented, wantOpenAI: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const doc = "config-version: 8\nobservability:\n  logs:\n    debug: false\n"
			sum := sha256.Sum256([]byte(doc))
			etag := `"` + hex.EncodeToString(sum[:]) + `"`

			cpaServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				writer.Header().Set("Content-Type", "application/json")
				switch {
				case request.URL.Path == "/v8/management/config/config-version":
					writer.Header().Set("ETag", etag)
					_, _ = writer.Write([]byte("8"))
				case request.URL.Path == "/v8/management/config.yaml":
					writer.Header().Set("ETag", etag)
					writer.Header().Set("Content-Type", "application/yaml")
					_, _ = writer.Write([]byte(doc))
				case request.URL.Path == "/v8/management/config":
					writer.Header().Set("ETag", etag)
					_, _ = writer.Write([]byte(`{"observability":{"logs":{"debug":false}}}`))
				case request.URL.Path == tc.failPath:
					writer.WriteHeader(tc.status)
					_, _ = writer.Write([]byte(`{"error":"route unavailable"}`))
				case strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/"):
					_, _ = writer.Write([]byte(`[]`))
				case request.URL.Path == "/v8/management/credentials":
					_, _ = writer.Write([]byte(`{"files":[]}`))
				default:
					_, _ = writer.Write([]byte(`{}`))
				}
			}))
			t.Cleanup(cpaServer.Close)

			var handler *Handler
			_, _, repo := startDashboardTestServer(t, nil, func(h *Handler) { handler = h })
			inst, err := repo.GetInstance(t.Context(), "default")
			if err != nil {
				t.Fatal(err)
			}
			inst.BaseURL = cpaServer.URL
			inst.UpdatedAt = time.Now().UTC()
			if err := repo.UpsertInstance(t.Context(), inst); err != nil {
				t.Fatal(err)
			}

			if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{RefreshInterval: time.Hour}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

			env, err := handler.stateCoord.Read(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if !env.Data.ProviderSliceFailed {
				t.Fatalf("expected ProviderSliceFailed=true when %s returned %d", tc.failPath, tc.status)
			}
			if tc.wantFamily != "" && !env.Data.FailedProviderFamilies[tc.wantFamily] {
				t.Fatalf("expected FailedProviderFamilies[%s]=true, got %#v", tc.wantFamily, env.Data.FailedProviderFamilies)
			}
			if tc.wantOpenAI && !env.Data.OpenAISliceFailed {
				t.Fatalf("expected OpenAISliceFailed=true when %s returned %d", tc.failPath, tc.status)
			}

			client, err := handler.capabilityClient(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			_, complete := handler.readProviderItemsWithStatus(t.Context(), client)
			if complete {
				t.Fatalf("readProviderItemsWithStatus reported complete=true despite %s returning %d (would authorize archival)", tc.failPath, tc.status)
			}
		})
	}
}

func TestCloneAndRebaseProjectedConfigStatePreservesRoutingSettings(t *testing.T) {
	want := management.RoutingSettings{
		Strategy:         "fill-first",
		ForceModelPrefix: true,
	}
	src := projectedConfigState{
		Revision:        "rev-1",
		RoutingSettings: want,
	}

	cloned := cloneProjectedConfigState(src)
	if cloned.RoutingSettings != want {
		t.Fatalf("cloneProjectedConfigState dropped RoutingSettings: got %+v, want %+v", cloned.RoutingSettings, want)
	}

	rebased := rebaseProjectedConfigState(src, projectedConfigState{}, nil)
	if rebased.RoutingSettings != want {
		t.Fatalf("rebaseProjectedConfigState dropped RoutingSettings: got %+v, want %+v", rebased.RoutingSettings, want)
	}

	pending := projectedConfigState{
		PendingScalars: map[string]pendingScalarEntry{
			"routing_strategy":   {Value: "round-robin", Seq: 1},
			"force_model_prefix": {Value: false, Seq: 2},
			"request_retry":      {Value: int64(5), Seq: 3},
		},
	}
	rebasedDirty := rebaseProjectedConfigState(src, pending, []statecoord.DomainKey{stateDomainScalars})
	if rebasedDirty.RoutingSettings.Strategy != "round-robin" || rebasedDirty.RoutingSettings.ForceModelPrefix || rebasedDirty.RoutingSettings.RequestRetry != 5 {
		t.Fatalf("rebaseProjectedConfigState did not overlay pending overlapping scalars onto RoutingSettings: got %+v", rebasedDirty.RoutingSettings)
	}
}

func TestShortReadCacheIgnoresAbandonedFlightResult(t *testing.T) {
	var cache shortReadCache[string]
	started := make(chan struct{})
	release := make(chan struct{})

	cancelCtx, cancel := context.WithCancel(context.Background())
	callErrCh := make(chan error, 1)
	go func() {
		_, err := cache.GetOrLoad(cancelCtx, "k", 5*time.Second, func(callCtx context.Context) (string, error) {
			close(started)
			<-callCtx.Done()
			<-release
			return "partial-stale", nil
		})
		callErrCh <- err
	}()

	<-started
	cache.mu.Lock()
	var abandonedFlight *cacheFlight[string]
	for _, f := range cache.flights {
		abandonedFlight = f
	}
	cache.mu.Unlock()
	if abandonedFlight == nil {
		t.Fatal("expected in-flight entry while loader is active")
	}

	cancel()
	if err := <-callErrCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from cancelled waiter, got %v", err)
	}

	// Populate the cache with a newer successful flight while the abandoned flight is still unwinding.
	got, err := cache.GetOrLoad(context.Background(), "k", 5*time.Second, func(context.Context) (string, error) {
		return "fresh-value", nil
	})
	if err != nil {
		t.Fatalf("fresh GetOrLoad failed: %v", err)
	}
	if got != "fresh-value" {
		t.Fatalf("expected fresh-value, got %q", got)
	}

	// Let the abandoned flight unwind and wait until its cache admission path finishes.
	close(release)
	<-abandonedFlight.done

	got, err = cache.GetOrLoad(context.Background(), "k", 5*time.Second, func(context.Context) (string, error) {
		return "should-not-run", nil
	})
	if err != nil {
		t.Fatalf("cached GetOrLoad failed: %v", err)
	}
	if got != "fresh-value" {
		t.Fatalf("abandoned flight overwrote cache entry: got %q, want %q", got, "fresh-value")
	}
}

func TestAuthFileStatusPatchInvalidatesReadCache(t *testing.T) {
	for _, tc := range []struct {
		name        string
		patchStatus int
	}{
		{name: "ok", patchStatus: http.StatusOK},
		{name: "error_after_apply", patchStatus: http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var (
				mu                 sync.Mutex
				curDisabled        = false
				appHandler         *Handler
				patchEntered       = make(chan struct{})
				releasePatch       = make(chan struct{})
				releasePatchOnce   sync.Once
				unlockPatch        = func() { releasePatchOnce.Do(func() { close(releasePatch) }) }
				refreshEntered     = make(chan struct{})
				releaseRefresh     = make(chan struct{})
				releaseRefreshOnce sync.Once
				unlockRefresh      = func() { releaseRefreshOnce.Do(func() { close(releaseRefresh) }) }
				blockPostPatch     = false
				patchEnteredSet    bool
				refreshEnteredSet  bool
			)

			client, baseURL, _ := startDashboardTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
				writer.Header().Set("Content-Type", "application/json")
				switch {
				case request.URL.Path == "/v8/management/config/config-version":
					_, _ = writer.Write([]byte(`8`))
				case request.URL.Path == "/v8/management/config.yaml":
					mu.Lock()
					shouldBlock := blockPostPatch && tc.patchStatus != http.StatusOK
					if shouldBlock && !refreshEnteredSet {
						refreshEnteredSet = true
						close(refreshEntered)
					}
					mu.Unlock()
					if shouldBlock {
						<-releaseRefresh
					}
					const rawYAML = "observability:\n  logs:\n    debug: false\n"
					writer.Header().Set("Content-Type", "application/yaml")
					writer.Header().Set("ETag", rawConfigYAMLTag(rawYAML))
					_, _ = writer.Write([]byte(rawYAML))
				case request.URL.Path == "/v8/management/config":
					_, _ = writer.Write([]byte(`{"observability":{"logs":{"debug":false}}}`))
				case request.URL.Path == "/v8/management/credentials" && request.Method == http.MethodGet:
					mu.Lock()
					shouldBlock := blockPostPatch && tc.patchStatus == http.StatusOK && !refreshEnteredSet
					if shouldBlock {
						refreshEnteredSet = true
						close(refreshEntered)
					}
					disabled := curDisabled
					mu.Unlock()
					if shouldBlock {
						<-releaseRefresh
					}
					_, _ = fmt.Fprintf(writer, `{"files":[{"name":"codex-a.json","auth_index":"idx-a","provider":"codex","disabled":%t}]}`, disabled)
				case request.URL.Path == "/v8/management/credentials/status" && request.Method == http.MethodPatch:
					mu.Lock()
					if !patchEnteredSet {
						patchEnteredSet = true
						close(patchEntered)
					}
					mu.Unlock()
					<-releasePatch
					var body struct {
						Disabled bool `json:"disabled"`
					}
					_ = json.NewDecoder(request.Body).Decode(&body)
					mu.Lock()
					curDisabled = body.Disabled
					blockPostPatch = true
					mu.Unlock()
					if tc.patchStatus != http.StatusOK {
						writer.WriteHeader(tc.patchStatus)
						_, _ = writer.Write([]byte(`{"error":"upstream failed after apply"}`))
						return
					}
					_, _ = writer.Write([]byte(`{"status":"ok"}`))
				default:
					_, _ = writer.Write([]byte(`{}`))
				}
			}, func(h *Handler) {
				appHandler = h
			})
			if err := appHandler.EnableStateCoordinator(context.Background(), StateCoordinatorOptions{
				DebounceWindow:  20 * time.Millisecond,
				MaxBatchWait:    100 * time.Millisecond,
				RefreshInterval: time.Hour,
			}); err != nil {
				t.Fatalf("EnableStateCoordinator failed: %v", err)
			}
			t.Cleanup(func() { appHandler.CloseStateCoordinator(context.Background()) })
			// Register releases last so LIFO cleanup unblocks fake CPA handlers BEFORE
			// CloseStateCoordinator and httptest.Server.Close run if any assertion fails.
			t.Cleanup(unlockPatch)
			t.Cleanup(unlockRefresh)

			// Enqueue the toggle via async write-behind PATCH so state version advances before CPA completes PATCH.
			patchResp, patchRaw := doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/management/auth-files/status", `{"name":"codex-a.json","auth_index":"idx-a","disabled":true}`)
			if patchResp.StatusCode != http.StatusOK {
				t.Fatalf("PATCH /auth-files/status status = %d body = %s", patchResp.StatusCode, patchRaw)
			}

			// Wait until the flush enters CPA PATCH (version already advanced, CPA still reports disabled=false),
			// then warm the 1500ms auth-files read cache with the pre-PATCH CPA snapshot under that new version.
			select {
			case <-patchEntered:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for write-behind flush to reach CPA PATCH")
			}
			versionBeforeRefresh := appHandler.stateCoord.Version()
			cpaClient, err := appHandler.capabilityClient(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			prePatchFiles, err := appHandler.readCachedAuthFiles(context.Background(), cpaClient)
			if err != nil {
				t.Fatal(err)
			}
			if len(prePatchFiles) != 1 || prePatchFiles[0].Disabled {
				t.Fatalf("expected pre-PATCH cached snapshot disabled=false, got %+v", prePatchFiles)
			}

			// Release CPA PATCH and pause the post-PATCH baseline refresh so the coordinator
			// version has NOT advanced yet. Reading /auth-files now must still see disabled=true solely
			// because Flush invalidated the read cache on both success and error outcomes.
			unlockPatch()
			select {
			case <-refreshEntered:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for post-PATCH baseline refresh to start")
			}
			if gotVersion := appHandler.stateCoord.Version(); gotVersion != versionBeforeRefresh {
				t.Fatalf("coordinator version changed before baseline refresh released: got %d, want %d", gotVersion, versionBeforeRefresh)
			}

			// Verify the raw auth-files read cache itself was invalidated (not merely masked by
			// the coordinator's pending optimistic overlay during failure recovery).
			postPatchFiles, err := appHandler.readCachedAuthFiles(context.Background(), cpaClient)
			if err != nil {
				t.Fatal(err)
			}
			if len(postPatchFiles) != 1 || !postPatchFiles[0].Disabled {
				t.Fatalf("readCachedAuthFiles returned stale disabled=%v before baseline refresh, want true", postPatchFiles)
			}

			// Read /auth-files while baseline refresh is blocked (well inside the 1500ms TTL).
			resp, raw := getJSON(t, client, baseURL+"/omc/api/v1/management/auth-files")
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("post-patch GET /auth-files status = %d body = %s", resp.StatusCode, raw)
			}
			var updated managementAuthFilesResponse
			if err := json.Unmarshal(raw, &updated); err != nil {
				t.Fatalf("decode updated auth-files: %v", err)
			}
			if len(updated.Files) != 1 || !updated.Files[0].Disabled {
				t.Fatalf("GET /auth-files returned stale disabled=%v before baseline refresh, want true", updated.Files)
			}
			unlockRefresh()
		})
	}
}

func TestAuthFileTargetedLookupBypassesCacheAndUploadErrorInvalidatesCache(t *testing.T) {
	var (
		mu           sync.Mutex
		files        = []string{"existing.json"}
		failNextList bool
		appHandler   *Handler
	)

	client, baseURL, _ := startDashboardTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch {
		case request.URL.Path == "/v8/management/config/config-version":
			_, _ = writer.Write([]byte(`8`))
		case request.URL.Path == "/v8/management/config.yaml":
			const rawYAML = "observability:\n  logs:\n    debug: false\n"
			writer.Header().Set("Content-Type", "application/yaml")
			writer.Header().Set("ETag", rawConfigYAMLTag(rawYAML))
			_, _ = writer.Write([]byte(rawYAML))
		case request.URL.Path == "/v8/management/config":
			_, _ = writer.Write([]byte(`{"observability":{"logs":{"debug":false}}}`))
		case request.URL.Path == "/v8/management/credentials" && request.Method == http.MethodGet:
			mu.Lock()
			shouldFail := failNextList
			failNextList = false
			current := append([]string(nil), files...)
			mu.Unlock()
			if shouldFail {
				writer.WriteHeader(http.StatusBadGateway)
				_, _ = writer.Write([]byte(`{"error":"upstream unavailable"}`))
				return
			}
			items := make([]map[string]any, 0, len(current))
			for _, name := range current {
				items = append(items, map[string]any{"name": name, "auth_index": "idx-" + name, "provider": "codex", "disabled": false})
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{"files": items})
		case request.URL.Path == "/v8/management/credentials" && request.Method == http.MethodPost:
			// Simulate CPA persisting the uploaded credential before returning an error response.
			name := request.URL.Query().Get("name")
			mu.Lock()
			files = append(files, name)
			mu.Unlock()
			writer.WriteHeader(http.StatusBadGateway)
			_, _ = writer.Write([]byte(`{"error":"upstream failed after store"}`))
		case request.URL.Path == "/v8/management/credentials/status" && request.Method == http.MethodPatch:
			writer.WriteHeader(http.StatusBadGateway)
			_, _ = writer.Write([]byte(`{"error":"upstream failed after status update"}`))
		default:
			_, _ = writer.Write([]byte(`{}`))
		}
	}, func(h *Handler) {
		appHandler = h
	})
	if err := appHandler.EnableStateCoordinator(context.Background(), StateCoordinatorOptions{
		DebounceWindow:  20 * time.Millisecond,
		MaxBatchWait:    100 * time.Millisecond,
		RefreshInterval: time.Hour,
	}); err != nil {
		t.Fatalf("EnableStateCoordinator failed: %v", err)
	}
	t.Cleanup(func() { appHandler.CloseStateCoordinator(context.Background()) })

	// 1. Warm the 1500ms unfiltered auth-files read cache with only existing.json.
	resp, raw := getJSON(t, client, baseURL+"/omc/api/v1/management/auth-files")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("initial GET /auth-files status = %d body = %s", resp.StatusCode, raw)
	}

	// 2. Add an out-of-band file at CPA; a targeted ?name= lookup must bypass the warm cache.
	mu.Lock()
	files = append(files, "out-of-band.json")
	mu.Unlock()
	resp, raw = getJSON(t, client, baseURL+"/omc/api/v1/management/auth-files?name=out-of-band.json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("targeted GET /auth-files?name= status = %d body = %s", resp.StatusCode, raw)
	}
	var targeted managementAuthFilesResponse
	if err := json.Unmarshal(raw, &targeted); err != nil {
		t.Fatalf("decode targeted response: %v", err)
	}
	if len(targeted.Files) != 1 || targeted.Files[0].Name != "out-of-band.json" {
		t.Fatalf("targeted lookup returned stale inventory: %+v", targeted.Files)
	}

	// 3. Targeted lookup must fail closed when CPA is unavailable instead of returning stale coordinator state.
	assertCPAUnavailable := func(label string, r *http.Response, body []byte) {
		t.Helper()
		if r.StatusCode != http.StatusBadGateway {
			t.Fatalf("%s status = %d, want 502; body = %s", label, r.StatusCode, body)
		}
		var errPayload struct {
			Code  string `json:"code"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal(body, &errPayload); err != nil {
			t.Fatalf("%s decode error JSON: %v (body=%s)", label, err, body)
		}
		if errPayload.Code != "cpa_unavailable" || strings.TrimSpace(errPayload.Error) == "" {
			t.Fatalf("%s error payload = %+v, want code=cpa_unavailable and non-empty error", label, errPayload)
		}
	}
	mu.Lock()
	failNextList = true
	mu.Unlock()
	resp, raw = getJSON(t, client, baseURL+"/omc/api/v1/management/auth-files?name=out-of-band.json")
	assertCPAUnavailable("targeted lookup on CPA error", resp, raw)

	// 4. An errored upload that still wrote at CPA must invalidate both read caches and coordinator state.
	resp, raw = doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/auth-files?name=ambiguous.json", `{"type":"codex","email":"a@example.com"}`)
	assertCPAUnavailable("errored upload", resp, raw)
	resp, raw = getJSON(t, client, baseURL+"/omc/api/v1/management/auth-files")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("post-error-upload GET /auth-files status = %d body = %s", resp.StatusCode, raw)
	}
	var afterUpload managementAuthFilesResponse
	if err := json.Unmarshal(raw, &afterUpload); err != nil {
		t.Fatalf("decode afterUpload response: %v", err)
	}
	foundAmbiguous := false
	for _, f := range afterUpload.Files {
		if f.Name == "ambiguous.json" {
			foundAmbiguous = true
			break
		}
	}
	if !foundAmbiguous {
		t.Fatalf("unfiltered GET /auth-files returned stale cache after errored upload: %+v", afterUpload.Files)
	}

	// 5. Fallback status write that fails after applying on CPA must emit management-routing scope too.
	sseCtx, cancelSSE := context.WithCancel(context.Background())
	defer cancelSSE()
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, baseURL+"/omc/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	sseResp, err := client.Do(sseReq)
	if err != nil {
		t.Fatalf("open /api/events: %v", err)
	}
	defer sseResp.Body.Close()
	frames := readSSEFrames(sseResp)
	select {
	case first := <-frames:
		if first.event != "ready" {
			t.Fatalf("first SSE event = %q, want ready", first.event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SSE ready frame")
	}

	// Mark coordinator auth-files unavailable so PATCH /auth-files/status takes the direct fallback path,
	// and inject a 502 on CPA's credentials/status PATCH endpoint.
	appHandler.stateCoord.UpdateBaseline(func(state *projectedConfigState, _ []statecoord.DomainKey) {
		state.AuthFilesUnavailable = true
	})
	resp, raw = doJSON(t, client, http.MethodPatch, baseURL+"/omc/api/v1/management/auth-files/status", `{"name":"existing.json","auth_index":"idx-existing.json","disabled":true}`)
	assertCPAUnavailable("fallback status write error", resp, raw)

	select {
	case synced := <-frames:
		if synced.event != "state_sync" {
			t.Fatalf("expected state_sync SSE frame, got %+v", synced)
		}
		var payload struct {
			Scopes []string `json:"scopes"`
		}
		if err := json.Unmarshal([]byte(synced.data), &payload); err != nil {
			t.Fatalf("decode state_sync payload: %v (data=%s)", err, synced.data)
		}
		for _, want := range []string{"management-auth-files", "management-routing", "management-quota"} {
			if !slices.Contains(payload.Scopes, want) {
				t.Fatalf("fallback status error state_sync scopes = %v, missing %q", payload.Scopes, want)
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for fallback status error state_sync frame")
	}
}

func TestAuthFilesSharedCacheCoalescesQuotaAndConsoleReadsWithoutStaleCooldownClear(t *testing.T) {
	var (
		mu             sync.Mutex
		disabled       bool
		credName       = "codex-1.json"
		includeAdded   bool
		failCredRead   bool
		credReads      atomic.Int64
		cooldownResets atomic.Int64
		blockNextCred  atomic.Bool
		credEntered    = make(chan struct{})
		releaseCred    = make(chan struct{})
		releaseOnce    sync.Once
		credEnterOnce  sync.Once
		appHandler     *Handler
		nowMu          sync.Mutex
		currentNow     = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	)
	unblockCred := func() { releaseOnce.Do(func() { close(releaseCred) }) }
	t.Cleanup(unblockCred)

	client, baseURL, repo := startDashboardTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("X-CPA-Version", "8.1.33")
		switch {
		case request.URL.Path == "/v8/management/config.yaml":
			const rawYAML = "config-version: 8\nobservability:\n  logs:\n    debug: false\n"
			writer.Header().Set("Content-Type", "application/yaml")
			writer.Header().Set("ETag", rawConfigYAMLTag(rawYAML))
			_, _ = writer.Write([]byte(rawYAML))
		case request.URL.Path == "/v8/management/config":
			_, _ = writer.Write([]byte(`{"config-version":8,"observability":{"logs":{"debug":false}}}`))
		case strings.HasPrefix(request.URL.Path, "/v8/management/config/"):
			// Simulate unconfigured optional families / OAuth rule sections returning CPA v8 404 not_found.
			writer.WriteHeader(http.StatusNotFound)
			_, _ = writer.Write([]byte(`{"error":"not_found"}`))
		case request.URL.Path == "/v8/management/plugins":
			_, _ = writer.Write([]byte(`{"plugins":[]}`))
		case request.URL.Path == "/v8/management/observability/usage/api-keys":
			_, _ = writer.Write([]byte(`{}`))
		case request.URL.Path == "/v8/management/credentials" && request.Method == http.MethodGet:
			credReads.Add(1)
			mu.Lock()
			shouldFail := failCredRead
			mu.Unlock()
			if shouldFail {
				writer.WriteHeader(http.StatusBadGateway)
				_, _ = writer.Write([]byte(`{"error":"upstream_down"}`))
				return
			}
			if blockNextCred.CompareAndSwap(true, false) {
				credEnterOnce.Do(func() { close(credEntered) })
				select {
				case <-releaseCred:
				case <-request.Context().Done():
					return
				}
			}
			// Keep a tiny non-zero upstream duration so warm /system cache hits
			// can be verified to preserve gateway latency rather than returning 0ms.
			time.Sleep(5 * time.Millisecond)
			mu.Lock()
			isDisabled := disabled
			curName := credName
			withAdded := includeAdded
			mu.Unlock()
			status := "active"
			if isDisabled {
				status = "disabled"
			}
			files := []map[string]any{{
				"id":           "cred-1",
				"name":         curName,
				"auth_index":   "idx-1",
				"type":         "codex",
				"provider":     "codex",
				"account_type": "oauth",
				"status":       status,
				"disabled":     isDisabled,
				"unavailable":  false,
			}}
			if withAdded {
				files = append(files, map[string]any{
					"id":           "cred-added",
					"name":         "codex-added.json",
					"auth_index":   "idx-added",
					"type":         "codex",
					"provider":     "codex",
					"account_type": "oauth",
					"status":       "active",
					"disabled":     false,
					"unavailable":  false,
				})
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{"files": files})
		case request.URL.Path == "/v8/management/routing/cooldown/reset" && request.Method == http.MethodPost:
			cooldownResets.Add(1)
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
		case request.URL.Path == "/v8/management/credentials/status" && request.Method == http.MethodPatch:
			mu.Lock()
			disabled = true
			mu.Unlock()
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
		default:
			_, _ = writer.Write([]byte(`{}`))
		}
	}, func(h *Handler) {
		appHandler = h
		h.nowFn = func() time.Time {
			nowMu.Lock()
			defer nowMu.Unlock()
			return currentNow
		}
	})

	if err := appHandler.EnableStateCoordinator(context.Background(), StateCoordinatorOptions{
		DebounceWindow:  20 * time.Millisecond,
		MaxBatchWait:    100 * time.Millisecond,
		RefreshInterval: time.Hour,
	}); err != nil {
		t.Fatalf("EnableStateCoordinator failed: %v", err)
	}
	t.Cleanup(func() {
		appHandler.CloseAutoPause()
		appHandler.CloseStateCoordinator(context.Background())
	})

	// Seed an initial error event so maxErrorEventID > 0 on the shared snapshot,
	// and a fresh quota snapshot so idle auto-refresh rounds have 0 due reads.
	seedTime := currentNow.Add(-2 * time.Minute)
	seedRaw := fmt.Sprintf(`{"timestamp":%q,"auth_index":"idx-other","auth_status":{"quota":{"exceeded":true,"reason":"credential_quota","next_recover_at":%q,"backoff_level":1}}}`,
		seedTime.Format(time.RFC3339), seedTime.Add(-time.Minute).Format(time.RFC3339))
	if err := repo.CaptureErrorEvent(context.Background(), "default", seedRaw, seedTime); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveQuotaSnapshot(context.Background(), repository.QuotaSnapshotRecord{
		AuthIndex:    "idx-1",
		Provider:     "codex",
		Status:       "healthy",
		WindowsJSON:  fmt.Sprintf(`[{"id":"five_hour","scope":"standard","used_percent":10,"remaining_percent":90,"reset_at_ms":%d}]`, currentNow.Add(3*time.Hour).UnixMilli()),
		ObservedAtMS: currentNow.UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}

	// Reset counter after coordinator bootstrap so we measure strictly read-path requests.
	credReads.Store(0)
	blockNextCred.Store(true)

	// 1. Concurrent reads across /auth-files, /quota, /identity-directory, /healthz,
	// /overview, and /system must coalesce into ONE GET /v8/management/credentials call.
	endpoints := []string{
		"/omc/api/v1/management/auth-files",
		"/omc/api/v1/management/quota",
		"/omc/api/v1/management/identity-directory",
		"/omc/api/healthz",
		"/omc/api/v1/management/overview",
		"/omc/api/v1/management/system",
	}
	var wg sync.WaitGroup
	errCh := make(chan error, len(endpoints))
	for _, ep := range endpoints {
		wg.Add(1)
		go func(path string) {
			defer wg.Done()
			resp, raw := getJSON(t, client, baseURL+path)
			if resp.StatusCode != http.StatusOK {
				errCh <- fmt.Errorf("%s status = %d body = %s", path, resp.StatusCode, raw)
			}
		}(ep)
	}
	select {
	case <-credEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for coalesced /credentials request")
	}
	// Wait deterministically until all sibling HTTP handlers have joined the
	// shared authFiles singleflight before releasing CPA.
	waitDeadline := time.Now().Add(2 * time.Second)
	for {
		appHandler.readCaches.authFiles.mu.Lock()
		totalWaiters := 0
		for _, flight := range appHandler.readCaches.authFiles.flights {
			totalWaiters += flight.waiters
		}
		appHandler.readCaches.authFiles.mu.Unlock()
		if totalWaiters == len(endpoints) {
			break
		}
		if time.Now().After(waitDeadline) {
			t.Fatalf("timed out waiting for all %d endpoints to join shared authFiles flight (got %d)", len(endpoints), totalWaiters)
		}
		time.Sleep(time.Millisecond)
	}
	unblockCred()
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	if got := credReads.Load(); got != 1 {
		t.Fatalf("concurrent console endpoints triggered %d /v8/management/credentials calls, want 1", got)
	}

	// 2. Subsequent reads within the 1.5s TTL — including quota detail and background
	// auto-refresh — reuse the warm shared snapshot with 0 additional CPA calls.
	detailResp, detailRaw := getJSON(t, client, baseURL+"/omc/api/v1/management/quota/idx-1")
	if detailResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /quota/idx-1 status = %d body = %s", detailResp.StatusCode, detailRaw)
	}
	if _, err := appHandler.runQuotaAutoRefreshRound(context.Background()); err != nil {
		t.Fatalf("runQuotaAutoRefreshRound failed: %v", err)
	}
	if got := credReads.Load(); got != 1 {
		t.Fatalf("warm reads within TTL triggered %d /v8/management/credentials calls, want 1", got)
	}
	// Warm GET /system preserves the upstream round-trip latency from the cached snapshot.
	sysResp, sysRaw := getJSON(t, client, baseURL+"/omc/api/v1/management/system")
	if sysResp.StatusCode != http.StatusOK {
		t.Fatalf("warm GET /system status = %d body = %s", sysResp.StatusCode, sysRaw)
	}
	var sysDTO SystemInfoDTO
	if err := json.Unmarshal(sysRaw, &sysDTO); err != nil {
		t.Fatalf("decode warm GET /system: %v", err)
	}
	if sysDTO.CPA.Status != "connected" || sysDTO.CPA.LatencyMS < 1 {
		t.Fatalf("warm GET /system lost upstream latency measurement: %+v", sysDTO.CPA)
	}
	if got := credReads.Load(); got != 1 {
		t.Fatalf("warm GET /system triggered extra /credentials call: reads = %d, want 1", got)
	}

	// 2b. Fresh fallback error propagation on POST /quota/refresh: if a requested
	// auth_index misses the warm cache and the fresh CPA lookup fails, propagate
	// the gateway error (502) instead of misclassifying it as 404 / omitted 200.
	mu.Lock()
	failCredRead = true
	mu.Unlock()
	singleRefreshReq, _ := http.NewRequest(http.MethodPost, baseURL+"/omc/api/v1/management/quota/refresh", strings.NewReader(`{"auth_index":"idx-new"}`))
	singleRefreshReq.Header.Set("Content-Type", "application/json")
	singleRefreshResp, err := client.Do(singleRefreshReq)
	if err != nil {
		t.Fatal(err)
	}
	singleRefreshBody, _ := io.ReadAll(singleRefreshResp.Body)
	singleRefreshResp.Body.Close()
	if singleRefreshResp.StatusCode != http.StatusBadGateway {
		t.Fatalf("single refresh fallback failure status = %d, want 502 (body=%s)", singleRefreshResp.StatusCode, singleRefreshBody)
	}
	batchRefreshReq, _ := http.NewRequest(http.MethodPost, baseURL+"/omc/api/v1/management/quota/refresh", strings.NewReader(`{"auth_indexes":["idx-new"]}`))
	batchRefreshReq.Header.Set("Content-Type", "application/json")
	batchRefreshResp, err := client.Do(batchRefreshReq)
	if err != nil {
		t.Fatal(err)
	}
	batchRefreshBody, _ := io.ReadAll(batchRefreshResp.Body)
	batchRefreshResp.Body.Close()
	if batchRefreshResp.StatusCode != http.StatusBadGateway {
		t.Fatalf("batch refresh fallback failure status = %d, want 502 (body=%s)", batchRefreshResp.StatusCode, batchRefreshBody)
	}
	mu.Lock()
	failCredRead = false
	mu.Unlock()
	credReads.Store(1)

	// 3. Quota-only notification (e.g. live response header sync) refreshes /quota
	// from SQLite WITHOUT advancing StateEpoch or invalidating the warm authFiles cache.
	epochBefore := appHandler.stateCoord.StateEpoch()
	verBefore := appHandler.stateCoord.Version()
	resetAt := currentNow.Add(3 * time.Hour).UnixMilli()
	if err := repo.SaveQuotaSnapshot(context.Background(), repository.QuotaSnapshotRecord{
		AuthIndex:    "idx-1",
		Provider:     "codex",
		Status:       "healthy",
		WindowsJSON:  fmt.Sprintf(`[{"id":"five_hour","scope":"standard","used_percent":42,"remaining_percent":58,"reset_at_ms":%d}]`, resetAt),
		ObservedAtMS: currentNow.UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	appHandler.publishQuotaHeaderStateSync()
	if gotEpoch := appHandler.stateCoord.StateEpoch(); gotEpoch != epochBefore {
		t.Fatalf("StateEpoch advanced on quota-only Notify: got %d, want %d", gotEpoch, epochBefore)
	}
	if gotVer := appHandler.stateCoord.Version(); gotVer <= verBefore {
		t.Fatalf("Version did not advance on quota-only Notify: got %d, want > %d", gotVer, verBefore)
	}
	quotaResp, quotaRaw := getJSON(t, client, baseURL+"/omc/api/v1/management/quota")
	if quotaResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /quota after header sync status = %d body = %s", quotaResp.StatusCode, quotaRaw)
	}
	if !strings.Contains(string(quotaRaw), `"used_percent":42`) {
		t.Fatalf("GET /quota did not reflect updated SQLite quota snapshot: %s", quotaRaw)
	}
	if got := credReads.Load(); got != 1 {
		t.Fatalf("quota-only sync unnecessarily invalidated authFiles cache: reads = %d, want 1", got)
	}

	// 4. Cooldown watermark safety: an error event ingested AFTER the cached authFiles
	// snapshot started must NOT be cleared by a warm-cache GET /quota read.
	newCooldownRaw := fmt.Sprintf(`{"timestamp":%q,"auth_index":"idx-1","auth_status":{"quota":{"exceeded":true,"reason":"credential_quota","next_recover_at":%q,"backoff_level":2}}}`,
		currentNow.Format(time.RFC3339), currentNow.Add(time.Hour).Format(time.RFC3339))
	if err := repo.CaptureErrorEvent(context.Background(), "default", newCooldownRaw, currentNow); err != nil {
		t.Fatal(err)
	}
	appHandler.publishStateSync("management-quota")
	quotaAfterErrResp, quotaAfterErrRaw := getJSON(t, client, baseURL+"/omc/api/v1/management/quota")
	if quotaAfterErrResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /quota after cooldown event status = %d body = %s", quotaAfterErrResp.StatusCode, quotaAfterErrRaw)
	}
	if !strings.Contains(string(quotaAfterErrRaw), `"status":"cooldown"`) {
		t.Fatalf("warm authFiles cache hid newer cooldown: %s", quotaAfterErrRaw)
	}
	cooldowns, err := repo.BatchCorrelatedCooldowns(context.Background(), []string{"idx-1"}, currentNow.UnixMilli())
	if err != nil || !cooldowns["idx-1"].IsActive {
		t.Fatalf("warm authFiles cache cleared newer cooldown in SQLite: %+v, err=%v", cooldowns, err)
	}
	if got := credReads.Load(); got != 1 {
		t.Fatalf("warm GET /quota after cooldown event triggered extra /credentials call: reads = %d, want 1", got)
	}

	// 5. Mutating a credential immediately invalidates the cache so the next read
	// observes the updated disabled state without waiting for the TTL.
	patchReq, err := http.NewRequest(http.MethodPatch, baseURL+"/omc/api/v1/management/auth-files/status", strings.NewReader(`{"name":"codex-1.json","auth_index":"idx-1","disabled":true}`))
	if err != nil {
		t.Fatal(err)
	}
	patchReq.Header.Set("Content-Type", "application/json")
	patchReq.Header.Set("X-OMC-Sync", "1")
	patchResp, err := client.Do(patchReq)
	if err != nil {
		t.Fatal(err)
	}
	patchBody, _ := io.ReadAll(patchResp.Body)
	patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("sync PATCH /auth-files/status status = %d body = %s", patchResp.StatusCode, patchBody)
	}
	afterMutResp, afterMutRaw := getJSON(t, client, baseURL+"/omc/api/v1/management/auth-files")
	if afterMutResp.StatusCode != http.StatusOK {
		t.Fatalf("post-mutation GET /auth-files status = %d body = %s", afterMutResp.StatusCode, afterMutRaw)
	}
	var afterMut managementAuthFilesResponse
	if err := json.Unmarshal(afterMutRaw, &afterMut); err != nil {
		t.Fatalf("decode post-mutation /auth-files: %v", err)
	}
	if len(afterMut.Files) != 1 || !afterMut.Files[0].Disabled {
		t.Fatalf("post-mutation GET /auth-files returned stale state: %+v", afterMut.Files)
	}

	// 6. Header-signal auto-pause processing confirms both warm-cache misses AND
	// cached disabled matches against live CPA before marking an index ineligible.
	mu.Lock()
	includeAdded = true
	disabled = false // Re-enable idx-1 directly on CPA while warm cache still has disabled=true.
	mu.Unlock()
	appHandler.processAutoPauseSignals(context.Background(), map[string]quotaAutoPauseSignal{
		"idx-added": {
			timestampMS: currentNow.UnixMilli(),
			signal: &usage.QuotaSignalSnapshot{
				Provider: "codex",
				Windows: []usage.QuotaSignalWindow{{
					ID:          "five_hour",
					UsedPercent: 25,
					ResetAtMS:   currentNow.Add(time.Hour).UnixMilli(),
					PeriodHours: 5,
				}},
			},
		},
		"idx-1": {
			timestampMS: currentNow.UnixMilli(),
			signal: &usage.QuotaSignalSnapshot{
				Provider: "codex",
				Windows: []usage.QuotaSignalWindow{{
					ID:          "five_hour",
					UsedPercent: 30,
					ResetAtMS:   currentNow.Add(time.Hour).UnixMilli(),
					PeriodHours: 5,
				}},
			},
		},
	})
	if appHandler.quotaAutoPause.isHeaderIneligible("idx-added", currentNow.UnixMilli()) {
		t.Fatal("newly added CPA credential was falsely marked header-ineligible from warm cache miss")
	}
	if appHandler.quotaAutoPause.isHeaderIneligible("idx-1", currentNow.UnixMilli()) {
		t.Fatal("externally re-enabled CPA credential was falsely marked header-ineligible from warm disabled snapshot")
	}

	// 7. Capacity-restored cooldown clear publishes both management-auth-files
	// and management-quota so open consoles refresh overview & auth-files immediately.
	frames := openSSEAndWaitReady(t, client, baseURL)
	mgmtClient, err := appHandler.capabilityClient(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	svc := appHandler.newQuotaService(mgmtClient)
	usedZero, remFull := 0.0, 100.0
	restoredReading := &quota.NormalizedQuota{
		AuthIndex:    "idx-1",
		Provider:     "codex",
		Type:         "codex",
		Status:       "healthy",
		ObservedAtMS: currentNow.UnixMilli(),
		Windows:      []quota.QuotaWindow{{ID: "five_hour", Scope: "standard", UsedPercent: &usedZero, RemainingPercent: &remFull}},
	}
	appHandler.releaseRestoredCooldown(context.Background(), svc, management.AuthFile{
		Name:      "codex-1.json",
		AuthIndex: "idx-1",
		Type:      "codex",
		Provider:  "codex",
	}, restoredReading)
	select {
	case frame := <-frames:
		var payload struct {
			Scopes []string `json:"scopes"`
		}
		if err := json.Unmarshal([]byte(frame.data), &payload); err != nil {
			t.Fatalf("decode capacity-restored SSE frame (%q): %v", frame.data, err)
		}
		if !slices.Contains(payload.Scopes, "management-auth-files") || !slices.Contains(payload.Scopes, "management-quota") {
			t.Fatalf("capacity-restored cooldown clear scopes = %v, want both management-auth-files and management-quota", payload.Scopes)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for capacity-restored cooldown clear SSE broadcast")
	}

	// 8. Scheduled expired-cooldown clear refuses to clear a replaced credential
	// at the same auth_index when live identity diverges from the warm snapshot.
	nowMu.Lock()
	currentNow = currentNow.Add(10 * time.Second)
	nowMu.Unlock()
	// Prime warm snapshot with enabled codex-1.json at idx-1.
	if resp, raw := getJSON(t, client, baseURL+"/omc/api/v1/management/auth-files"); resp.StatusCode != http.StatusOK {
		t.Fatalf("prime warm /auth-files status = %d body = %s", resp.StatusCode, raw)
	}
	expiredEventRaw := fmt.Sprintf(`{"timestamp":%q,"auth_index":"idx-1","auth_status":{"quota":{"exceeded":true,"reason":"credential_quota","next_recover_at":%q,"backoff_level":1}}}`,
		currentNow.Add(-2*time.Minute).Format(time.RFC3339), currentNow.Add(-time.Minute).Format(time.RFC3339))
	if err := repo.CaptureErrorEvent(context.Background(), "default", expiredEventRaw, currentNow.Add(-2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	// Replace credential at idx-1 directly on CPA while the 1.5s read cache is warm.
	mu.Lock()
	credName = "codex-replacement.json"
	mu.Unlock()
	resetsBefore := cooldownResets.Load()
	if _, err := appHandler.runQuotaAutoRefreshRound(context.Background()); err != nil {
		t.Fatalf("runQuotaAutoRefreshRound with replaced credential failed: %v", err)
	}
	if got := cooldownResets.Load(); got != resetsBefore {
		t.Fatalf("scheduled expired-cooldown clear sent %d CPA resets for replaced credential, want 0", got-resetsBefore)
	}
}

func TestManagementOverviewOfflineWithWarmCoordinator(t *testing.T) {
	var offline atomic.Bool
	doc := "config-version: 8\naccess:\n  api-keys:\n    - sk-client-1\nobservability:\n  logs:\n    debug: false\n"
	etag := rawConfigYAMLTag(doc)
	cpaServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if offline.Load() {
			writer.WriteHeader(http.StatusServiceUnavailable)
			_, _ = writer.Write([]byte(`{"error":"upstream offline"}`))
			return
		}
		switch {
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/config-version":
			writer.Header().Set("ETag", etag)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte("8"))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml":
			writer.Header().Set("ETag", etag)
			writer.Header().Set("Content-Type", "application/yaml")
			_, _ = writer.Write([]byte(doc))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config":
			writer.Header().Set("ETag", etag)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"config-version":8,"access":{"api-keys":["sk-client-1"]},"observability":{"logs":{"debug":false}}}`))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/credentials":
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"files":[]}`))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/observability/usage/api-keys":
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"usage":{"total_requests":0}}`))
		default:
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(cpaServer.Close)

	var handler *Handler
	httpClient, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) { handler = h })
	inst, err := repo.GetInstance(t.Context(), "default")
	if err != nil {
		t.Fatal(err)
	}
	inst.BaseURL = cpaServer.URL
	inst.UpdatedAt = time.Now().UTC()
	if err := repo.UpsertInstance(t.Context(), inst); err != nil {
		t.Fatal(err)
	}
	if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{RefreshInterval: time.Hour}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

	// Warm baseline is loaded; now simulate CPA outage.
	offline.Store(true)
	handler.invalidateReadCachesForScopes()
	resp, raw := getJSON(t, httpClient, baseURL+"/omc/api/v1/management/overview")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview status = %d body = %s", resp.StatusCode, raw)
	}
	var dto managementOverviewResponse
	if err := json.Unmarshal([]byte(raw), &dto); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if dto.CPAConnected || dto.Status != "disconnected" {
		t.Fatalf("offline overview = (connected=%v, status=%q), want (false, disconnected); body=%s", dto.CPAConnected, dto.Status, raw)
	}
	if dto.Counts.ManagementKeys == nil || *dto.Counts.ManagementKeys != 1 {
		t.Fatalf("expected cached management key count 1 to stay visible, got %v", dto.Counts.ManagementKeys)
	}
}

func TestOutboundProxyIgnoresPendingScalarForSyncStatus(t *testing.T) {
	doc := "config-version: 8\nrequests:\n  proxy-url: http://proxy-b.internal:8080\n"
	etag := rawConfigYAMLTag(doc)
	cpaServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/config-version":
			writer.Header().Set("ETag", etag)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte("8"))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml":
			writer.Header().Set("ETag", etag)
			writer.Header().Set("Content-Type", "application/yaml")
			_, _ = writer.Write([]byte(doc))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config":
			writer.Header().Set("ETag", etag)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"config-version":8,"requests":{"proxy-url":"http://proxy-b.internal:8080"}}`))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/credentials":
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"files":[]}`))
		default:
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(cpaServer.Close)

	var handler *Handler
	httpClient, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) { handler = h })
	inst, err := repo.GetInstance(t.Context(), "default")
	if err != nil {
		t.Fatal(err)
	}
	inst.BaseURL = cpaServer.URL
	inst.UpdatedAt = time.Now().UTC()
	if err := repo.UpsertInstance(t.Context(), inst); err != nil {
		t.Fatal(err)
	}
	store := repository.OutboundProxyStore{Repo: repo, Cipher: handler.cipher}
	if _, err := store.Save(t.Context(), 0, repository.OutboundProxySettings{Mode: "proxy", URL: "http://proxy-a.internal:8080"}); err != nil {
		t.Fatal(err)
	}
	if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
		RefreshInterval: time.Hour,
		DebounceWindow:  time.Hour,
		MaxBatchWait:    time.Hour,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

	// Stage both optimistic Scalars.ProxyURL and PendingScalars without flushing to CPA.
	handler.stateCoord.UpdateBaseline(func(state *projectedConfigState, _ []statecoord.DomainKey) {
		state.Scalars.ProxyURL = "http://proxy-a.internal:8080"
		state.PendingScalars["proxy_url"] = pendingScalarEntry{Value: "http://proxy-a.internal:8080", Seq: 1}
	})
	resp, raw := getJSON(t, httpClient, baseURL+"/omc/api/v1/management/outbound-proxy")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("outbound-proxy status = %d body = %s", resp.StatusCode, raw)
	}
	var dto outboundProxyDTO
	if err := json.Unmarshal([]byte(raw), &dto); err != nil {
		t.Fatalf("decode outbound-proxy: %v", err)
	}
	if dto.CPAInSync {
		t.Fatalf("expected cpa_in_sync=false while proxy_url change is still pending, got true (body=%s)", raw)
	}
}

func TestUpdateCoordinatorAuthFilePreservesPendingToggleAndPushStatusRaceFree(t *testing.T) {
	doc := "config-version: 8\nobservability:\n  logs:\n    debug: false\n"
	etag := rawConfigYAMLTag(doc)
	cpaServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/config-version":
			writer.Header().Set("ETag", etag)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte("8"))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml":
			writer.Header().Set("ETag", etag)
			writer.Header().Set("Content-Type", "application/yaml")
			_, _ = writer.Write([]byte(doc))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config":
			writer.Header().Set("ETag", etag)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"config-version":8,"observability":{"logs":{"debug":false}}}`))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/credentials":
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"files":[{"name":"codex-a.json","auth_index":"idx-a","provider":"codex","type":"codex","disabled":false}]}`))
		default:
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(cpaServer.Close)

	var handler *Handler
	_, _, repo := startDashboardTestServer(t, nil, func(h *Handler) { handler = h })
	inst, err := repo.GetInstance(t.Context(), "default")
	if err != nil {
		t.Fatal(err)
	}
	inst.BaseURL = cpaServer.URL
	inst.UpdatedAt = time.Now().UTC()
	if err := repo.UpsertInstance(t.Context(), inst); err != nil {
		t.Fatal(err)
	}
	if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
		RefreshInterval: time.Hour,
		DebounceWindow:  time.Hour,
		MaxBatchWait:    time.Hour,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

	// Concurrent push-refresh status setter + reader must be race-free.
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range 200 {
			active := i%2 == 0
			handler.SetCPAPushRefreshStatus(func() bool { return active })
		}
	})
	wg.Go(func() {
		for range 200 {
			_ = handler.isCPAPushRefreshActive()
		}
	})
	wg.Wait()

	// Stage a pending status disable toggle, then simulate a field update readback
	// returning disabled=false from CPA before flush.
	selector := encodeAuthFileSelector("codex-a.json", "idx-a")
	domain := statecoord.DomainKey(stateDomainAuthFileStatusPrefix + selector)
	if _, err := handler.stateCoord.Mutate(t.Context(), domain, func(state *projectedConfigState) error {
		state.PendingAuthStatus[selector] = pendingAuthFileStatus{Name: "codex-a.json", AuthIndex: "idx-a", Disabled: true}
		for idx := range state.AuthFiles {
			if state.AuthFiles[idx].Name == "codex-a.json" {
				state.AuthFiles[idx].Disabled = true
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	baseGen := handler.stateCoord.BaselineGen()
	handler.updateCoordinatorAuthFile(management.AuthFile{
		Name:      "codex-a.json",
		AuthIndex: "idx-a",
		Provider:  "codex",
		Type:      "codex",
		Note:      "updated note",
		Disabled:  false,
	}, baseGen)

	env, ready, err := statecoord.PeekTyped(handler.stateCoord, func(state projectedConfigState, _ uint64) (management.AuthFile, error) {
		for _, f := range state.AuthFiles {
			if f.Name == "codex-a.json" {
				return f, nil
			}
		}
		return management.AuthFile{}, fmt.Errorf("missing auth file")
	})
	if err != nil || !ready {
		t.Fatalf("peek auth file failed: ready=%v err=%v", ready, err)
	}
	if !env.Data.Disabled || env.Data.Note != "updated note" {
		t.Fatalf("updated auth file = (disabled=%v, note=%q), want (true, 'updated note')", env.Data.Disabled, env.Data.Note)
	}

	// Updating with a stale baseline generation must not overwrite the current baseline.
	handler.updateCoordinatorAuthFile(management.AuthFile{
		Name:      "codex-a.json",
		AuthIndex: "idx-a",
		Provider:  "codex",
		Type:      "codex",
		Note:      "stale note",
		Disabled:  false,
	}, baseGen+99)
	if envStale, readyStale, _ := statecoord.PeekTyped(handler.stateCoord, func(state projectedConfigState, _ uint64) (string, error) {
		for _, f := range state.AuthFiles {
			if f.Name == "codex-a.json" {
				return f.Note, nil
			}
		}
		return "", nil
	}); readyStale && envStale.Data == "stale note" {
		t.Fatal("stale baseline generation unexpectedly overwrote auth file note")
	}

	// Updating the same file name with a changed auth_index must invalidate rather
	// than appending a duplicate entry alongside the old index.
	handler.updateCoordinatorAuthFile(management.AuthFile{
		Name:      "codex-a.json",
		AuthIndex: "idx-b",
		Provider:  "codex",
		Type:      "codex",
	}, baseGen)
	if env2, ready2, _ := statecoord.PeekTyped(handler.stateCoord, func(state projectedConfigState, _ uint64) (int, error) {
		return len(state.AuthFiles), nil
	}); ready2 && env2.Data > 1 {
		t.Fatalf("expected invalidation instead of duplicate same-name auth file entries, got count=%d", env2.Data)
	}
}

func TestBrokerEpochPreventsStaleSelectiveReconnect(t *testing.T) {
	broker := statecoord.NewBroker()
	defer broker.Close()
	if broker.Epoch() == "" {
		t.Fatal("expected non-empty broker epoch")
	}
	broker.Publish(statecoord.Event{Type: statecoord.EventStateSync, Version: 2, Scopes: []string{"management-quota"}})
	broker.Publish(statecoord.Event{Type: statecoord.EventStateSync, Version: 3, Scopes: []string{"management-providers"}})

	// Missing or mismatched epoch (e.g. after OMC restart) must reject selective recovery.
	if _, ok := broker.ScopesSince("", 1, 3); ok {
		t.Fatal("expected empty epoch to fall back to broad reconciliation")
	}
	if _, ok := broker.ScopesSince("other-process-epoch", 1, 3); ok {
		t.Fatal("expected mismatched epoch to fall back to broad reconciliation")
	}
	missed, ok := broker.ScopesSince(broker.Epoch(), 2, 3)
	if !ok || !slices.Equal(missed, []string{"management-providers"}) {
		t.Fatalf("matching epoch ScopesSince = (%v, %v), want ([management-providers], true)", missed, ok)
	}

	// An interior unpublished version gap (e.g. version 4 reloaded silently before
	// version 5 published) must reject selective replay and force broad reconciliation.
	broker.Publish(statecoord.Event{Type: statecoord.EventStateSync, Version: 5, Scopes: []string{"management-quota"}})
	if _, ok := broker.ScopesSince(broker.Epoch(), 3, 5); ok {
		t.Fatal("expected interior version gap (missing version 4) to fall back to broad reconciliation")
	}
}

func TestProviderKeyMaskStoreIfGenerationAvoidsNegativeCacheOnInvalidation(t *testing.T) {
	cache := newProviderKeyMaskCache()
	_, _, genBefore := cache.lookupFresh("default", "http://cpa.test", map[providerKeyMaskNamespace]bool{"codex": true})
	cache.invalidate()
	if cache.storeIfGeneration("default|http://cpa.test|codex", genBefore, map[string]string{"idx-1": "sk-•••1"}) {
		t.Fatal("expected storeIfGeneration to reject obsolete generation")
	}
	_, missed, _ := cache.lookupFresh("default", "http://cpa.test", map[providerKeyMaskNamespace]bool{"codex": true})
	if len(missed) != 1 || missed[0] != "codex" {
		t.Fatalf("obsolete storeIfGeneration left cached/negative entry in new generation: missed=%v", missed)
	}
}

func TestPartialConfigViewWithoutAPIKeysFallsBackToSubpaths(t *testing.T) {
	doc := "config-version: 8\nserver:\n  port: 8317\n"
	etag := rawConfigYAMLTag(doc)
	cpaServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/config-version":
			writer.Header().Set("ETag", etag)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte("8"))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config":
			// Partial gateway: strong ETag + config-version 8 + server, but omits api-keys!
			writer.Header().Set("ETag", etag)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"config-version":8,"server":{"port":8317}}`))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/api-keys":
			// Partial gateway does not serve /config/api-keys root (plain 404 without not_found marker).
			writer.WriteHeader(http.StatusNotFound)
			_, _ = writer.Write([]byte(`not found`))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/api-keys/codex":
			writer.Header().Set("ETag", etag)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`[{"name":"codex-1","base-url":"https://relay.test","keys":[{"api-key":"sk-codex-partial","auth_index":"idx-partial"}]}]`))
		case strings.HasPrefix(request.URL.Path, "/v8/management/config/api-keys/"):
			writer.Header().Set("Content-Type", "application/json")
			writer.WriteHeader(http.StatusNotFound)
			_, _ = writer.Write([]byte(`{"error":"not_found"}`))
		default:
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(cpaServer.Close)

	client, err := management.NewClient(cpaServer.URL, "test-key", 5*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	// Prime strong ETag capability on config-version.
	if _, err := client.ConfigETagCheck(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	var handler *Handler
	_, _, repo := startDashboardTestServer(t, nil, func(h *Handler) { handler = h })
	_ = repo
	items, known := handler.readProviderItemsUpstreamWithStatus(t.Context(), client)
	if !known || len(items) != 1 || items[0].Family != "codex" {
		t.Fatalf("partial gateway fallback providers = (known=%v, items=%+v), want 1 codex provider", known, items)
	}
}

func TestPluginListDeepClonesAcrossSharingBoundaries(t *testing.T) {
	var pluginHits atomic.Int64
	doc := "config-version: 8\nobservability:\n  logs:\n    debug: false\n"
	etag := rawConfigYAMLTag(doc)
	cpaServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v8/management/config/config-version":
			writer.Header().Set("ETag", etag)
			_, _ = writer.Write([]byte("8"))
		case "/v8/management/config.yaml":
			writer.Header().Set("ETag", etag)
			writer.Header().Set("Content-Type", "application/yaml")
			_, _ = writer.Write([]byte(doc))
		case "/v8/management/config":
			writer.Header().Set("ETag", etag)
			_, _ = writer.Write([]byte(`{"config-version":8,"api-keys":{},"oauth":{}}`))
		case "/v8/management/credentials":
			_, _ = writer.Write([]byte(`{"files":[]}`))
		case "/v8/management/plugins":
			pluginHits.Add(1)
			_, _ = writer.Write([]byte(`{"plugins_enabled":true,"plugins":[{"id":"demo","enabled":true,"metadata":{"name":"Original","version":"1.0.0"}}]}`))
		default:
			_, _ = writer.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(cpaServer.Close)

	var handler *Handler
	_, _, repo := startDashboardTestServer(t, nil, func(h *Handler) { handler = h })
	inst, err := repo.GetInstance(t.Context(), "default")
	if err != nil {
		t.Fatal(err)
	}
	inst.BaseURL = cpaServer.URL
	inst.UpdatedAt = time.Now().UTC()
	if err := repo.UpsertInstance(t.Context(), inst); err != nil {
		t.Fatal(err)
	}
	if err := handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{RefreshInterval: time.Hour}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

	client, err := handler.capabilityClient(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	first, err := handler.readCachedPluginList(t.Context(), client)
	if err != nil || len(first.Plugins) != 1 || first.Plugins[0].Metadata == nil {
		t.Fatalf("first readCachedPluginList failed: err=%v list=%+v", err, first)
	}
	first.Plugins[0].Metadata.Name = "MutatedByCaller"
	second, err := handler.readCachedPluginList(t.Context(), client)
	if err != nil || len(second.Plugins) != 1 || second.Plugins[0].Metadata == nil {
		t.Fatalf("second readCachedPluginList failed: err=%v list=%+v", err, second)
	}
	if second.Plugins[0].Metadata.Name != "Original" {
		t.Fatalf("cached plugin metadata mutated across callers: got %q, want Original", second.Plugins[0].Metadata.Name)
	}
	if pluginHits.Load() != 1 {
		t.Fatalf("expected second read to hit rawPlugins cache (1 CPA hit), got %d", pluginHits.Load())
	}
}
