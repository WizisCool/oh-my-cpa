package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

func TestVertexAPIKeyAndModelOpenAPIOptionsRoundTrip(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	fixture.state.mu.Lock()
	*fixture.state.providerList("vertex") = []map[string]any{{
		"api-key": "SYNTHETIC-VERTEX", "auth-index": "vx-1", "openapi": false, "openapi-location": "global", "future-key-option": "kept",
		"models": []any{map[string]any{"name": "partner/model", "alias": "first", "openapi": false, "future-model-option": "one"}, map[string]any{"name": "partner/model", "alias": "second", "openapi": true, "future-model-option": "two"}},
	}}
	fixture.state.mu.Unlock()
	row := listedProvider(t, fixture, "vertex-0")
	if row.Behavior == nil || row.Behavior.OpenAPI != "disabled" || row.Behavior.OpenAPILocation == nil || *row.Behavior.OpenAPILocation != "global" || row.ModelEntries[0].Options == nil || row.ModelEntries[0].Options.OpenAPI == nil || *row.ModelEntries[0].Options.OpenAPI || !*row.ModelEntries[1].Options.OpenAPI {
		t.Fatalf("projection: %+v", row)
	}
	body := `{"family":"vertex","name":"Vertex","keys":[{"api_key":""}],"behavior":{"openapi":"enabled","openapi_location":" us-central1 "},"model_entries":[{"name":"partner/model","alias":"first","options":{"openapi":false,"display_name":"Edited"}},{"name":"partner/model","alias":"second","options":{"openapi":true}}]}`
	response, raw := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/vertex-0", body)
	if response.StatusCode != 200 {
		t.Fatalf("save: %d %s", response.StatusCode, raw)
	}
	fixture.state.mu.Lock()
	stored := (*fixture.state.providerList("vertex"))[0]
	models := anyList(stored["models"])
	if stored["openapi"] != true || stored["openapi-location"] != "us-central1" || stored["future-key-option"] != "kept" || models[0].(map[string]any)["openapi"] != false || models[1].(map[string]any)["openapi"] != true || models[0].(map[string]any)["future-model-option"] != "one" || models[1].(map[string]any)["future-model-option"] != "two" {
		t.Errorf("exact stored policy: %#v", stored)
	}
	fixture.state.mu.Unlock()
	body = `{"family":"vertex","name":"Vertex","keys":[{"api_key":""}],"behavior":{"openapi":"inherit","openapi_location":""},"model_entries":[{"name":"partner/model","alias":"first","options":{}},{"name":"partner/model","alias":"second","options":{"openapi":false}}]}`
	response, raw = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/vertex-0", body)
	if response.StatusCode != 200 {
		t.Fatalf("clear: %d %s", response.StatusCode, raw)
	}
	row = listedProvider(t, fixture, "vertex-0")
	if row.Behavior.OpenAPI != "inherit" || *row.Behavior.OpenAPILocation != "" || row.ModelEntries[0].Options != nil || row.ModelEntries[1].Options.OpenAPI == nil || *row.ModelEntries[1].Options.OpenAPI {
		t.Fatalf("inherit/false projection: %+v", row)
	}
	for _, payload := range []string{
		`{"family":"codex","name":"Bad","base_url":"https://codex.test/v1","api_key":"SYNTHETIC","behavior":{"openapi":"disabled"}}`,
		`{"family":"codex","name":"Bad","base_url":"https://codex.test/v1","api_key":"SYNTHETIC","behavior":{"openapi_location":"global"}}`,
		`{"family":"codex","name":"Bad","base_url":"https://codex.test/v1","api_key":"SYNTHETIC","model_entries":[{"name":"m","options":{"openapi":false}}]}`,
		`{"family":"vertex","name":"Bad","api_key":"SYNTHETIC","behavior":{"openapi":"sometimes"}}`,
		`{"family":"vertex","name":"Bad","api_key":"SYNTHETIC","behavior":{"openapi_location":"../global"}}`,
	} {
		response, raw = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint, payload)
		if response.StatusCode != 400 {
			t.Fatalf("invalid policy accepted: %d %s", response.StatusCode, raw)
		}
	}
}

func TestProviderFamilyMoveKeepsOnlySupportedOpenAPIPolicy(t *testing.T) {
	t.Parallel()
	isOpenAPI := false
	source := []management.ModelAlias{{Name: "partner/model", Alias: "one", OpenAPI: &isOpenAPI}}
	vertex := supportedProviderMoveModels(append([]management.ModelAlias{}, source...), "vertex")
	if vertex[0].OpenAPI == nil || *vertex[0].OpenAPI {
		t.Fatal("Vertex move lost explicit false")
	}
	for _, family := range []string{"codex", "claude", "openai-compatibility"} {
		converted := supportedProviderMoveModels(append([]management.ModelAlias{}, source...), family)
		if converted[0].OpenAPI != nil {
			t.Fatalf("%s move retained Vertex-only policy", family)
		}
	}
}

func TestVertexOpenAPIReadbackRefusesDroppedPolicy(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v8/management/config/config-version":
			fmt.Fprint(w, "8")
		case r.URL.Path == "/v8/management/config.yaml" && r.URL.Query().Get("raw") == "true":
			const rawYAML = "config-version: 8\n"
			w.Header().Set("ETag", rawConfigYAMLTag(rawYAML))
			fmt.Fprint(w, rawYAML)
		case r.URL.Path == "/v8/management/config/api-keys/vertex":
			const rawYAML = "config-version: 8\n"
			w.Header().Set("ETag", rawConfigYAMLTag(rawYAML))
			fmt.Fprint(w, `[{"name":"vertex","keys":[{"api-key":"SYNTHETIC-KEY","openapi":true}]}]`)
		case r.URL.Path == "/v8/management/config" && r.Method == http.MethodPatch:
			fmt.Fprint(w, `{"status":"ok"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client, err := management.NewClient(server.URL, "synthetic-management", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	isOpenAPI := false
	err = updateConfigKeysAndVerifyVertexPolicy(context.Background(), client, management.ConfigFamilyVertex, []management.ConfigAPIKey{{APIKey: "SYNTHETIC-KEY", OpenAPI: &isOpenAPI}})
	if err == nil || !strings.Contains(err.Error(), "could not be verified") {
		t.Fatalf("dropped policy was reported saved: %v", err)
	}
}

func TestVertexGroupedUpdateVerifiesSliceWithFollowingNeighborGroup(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	fixture.state.mu.Lock()
	fixture.state.storedGroups = map[string][]map[string]any{
		"vertex": {
			{
				"name": "vx-group-1",
				"keys": []any{
					map[string]any{"api-key": "vx-k1", "openapi": true, "openapi-location": "global"},
					map[string]any{"api-key": "vx-k2", "openapi": true, "openapi-location": "global"},
				},
			},
			{
				"name": "vx-neighbor",
				"keys": []any{
					map[string]any{"api-key": "vx-k3", "openapi": false},
				},
			},
		},
	}
	*fixture.state.providerList("vertex") = flattenGroups("vertex", fixture.state.storedGroups["vertex"], []map[string]any{
		{"api-key": "vx-k1", "auth-index": "va-1"},
		{"api-key": "vx-k2", "auth-index": "va-2"},
		{"api-key": "vx-k3", "auth-index": "va-3"},
	})
	fixture.state.mu.Unlock()

	body := `{"family":"vertex","name":"Vertex Team","expected_auth_index":"va-1","expected_auth_indexes":["va-1","va-2"],"behavior":{"openapi":"disabled","openapi_location":"us-central1"},"keys":[{"source_index":0,"api_key":""},{"source_index":1,"api_key":""}]}`
	resp, raw := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/vertex-0?connection=true", body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("vertex grouped update with neighbor = %d %s", resp.StatusCode, raw)
	}
	fixture.state.mu.Lock()
	rows := *fixture.state.providerList("vertex")
	fixture.state.mu.Unlock()
	if len(rows) != 3 || rows[0]["openapi"] != false || rows[1]["openapi"] != false || rows[2]["api-key"] != "vx-k3" {
		t.Fatalf("unexpected vertex rows after grouped update: %#v", rows)
	}
}

func TestVertexGroupedUpdateReadFailureQueuesAndRecoversOnlyAfterBothChecksPass(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	ctx := context.Background()
	fixture.state.mu.Lock()
	fixture.state.storedGroups = map[string][]map[string]any{
		"vertex": {
			{
				"name": "vx-group-1",
				"keys": []any{
					map[string]any{"api-key": "vx-k1", "openapi": true, "openapi-location": "global"},
				},
			},
			{
				"name": "vx-neighbor",
				"keys": []any{
					map[string]any{"api-key": "vx-k-neighbor", "openapi": false},
				},
			},
		},
	}
	*fixture.state.providerList("vertex") = flattenGroups("vertex", fixture.state.storedGroups["vertex"], []map[string]any{
		{"api-key": "vx-k1", "auth-index": "va-1"},
		{"api-key": "vx-k-neighbor", "auth-index": "va-neighbor"},
	})
	fixture.state.mu.Unlock()
	if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderIcons, `{"vertex-0":"Google","vertex-1":"Anthropic"}`); err != nil {
		t.Fatal(err)
	}

	// Simulate CPA committing resize of vertex-0 (1 -> 2 keys with openapi=false, location=us-central1)
	// while readback transiently failed, leaving a pending Vertex remap.
	isOpenAPI := false
	fixture.handler.recordPendingConnectionRemap(ctx, pendingConnectionRemap{
		Kind:          pendingRemapUpdate,
		TargetFamily:  "vertex",
		ExpectedIndex: 0,
		OldSize:       1,
		ExpectedKeys: buildPendingRemapKeysForNative(fixture.handler.cipher, management.ConfigFamilyVertex, []management.ConfigAPIKey{
			{APIKey: "vx-k1"},
			{APIKey: "vx-k2"},
		}),
		ExpectedVertex: buildPendingVertexExpectations(fixture.handler.cipher, management.ConfigFamilyVertex, []management.ConfigAPIKey{
			{APIKey: "vx-k1", OpenAPI: &isOpenAPI, OpenAPILocation: "us-central1"},
			{APIKey: "vx-k2", OpenAPI: &isOpenAPI, OpenAPILocation: "us-central1"},
		}),
		Positions: map[int]int{0: 0},
		Edit:      persistedMetadataEdit{Name: "Vertex Resized"},
	})

	// If membership matches [vx-k1, vx-k2] but Vertex OpenAPI settings still mismatch (openapi=true),
	// reconciliation must NOT apply the remap yet.
	fixture.state.mu.Lock()
	fixture.state.storedGroups["vertex"][0]["keys"] = []any{
		map[string]any{"api-key": "vx-k1", "openapi": true, "openapi-location": "global"},
		map[string]any{"api-key": "vx-k2", "openapi": true, "openapi-location": "global"},
	}
	*fixture.state.providerList("vertex") = flattenGroups("vertex", fixture.state.storedGroups["vertex"], *fixture.state.providerList("vertex"))
	fixture.state.mu.Unlock()

	resp, raw := getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET with mismatched vertex settings = %d %s", resp.StatusCode, raw)
	}
	if !fixture.handler.hasPendingConnectionRemaps(ctx) {
		t.Fatal("pending Vertex remap applied while OpenAPI settings still mismatched")
	}

	// Once BOTH Vertex settings AND group membership verify, reconciliation applies and shifts neighbor icon!
	fixture.state.mu.Lock()
	fixture.state.storedGroups["vertex"][0]["keys"] = []any{
		map[string]any{"api-key": "vx-k1", "openapi": false, "openapi-location": "us-central1"},
		map[string]any{"api-key": "vx-k2", "openapi": false, "openapi-location": "us-central1"},
	}
	*fixture.state.providerList("vertex") = flattenGroups("vertex", fixture.state.storedGroups["vertex"], *fixture.state.providerList("vertex"))
	fixture.state.mu.Unlock()

	resp, raw = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET after vertex settings verified = %d %s", resp.StatusCode, raw)
	}
	if fixture.handler.hasPendingConnectionRemaps(ctx) {
		t.Fatal("pending Vertex remap did not drain after both checks passed")
	}
	gotIcons, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderIcons)
	gotNames, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderNames)
	if gotIcons["vertex-0"] != "Google" || gotIcons["vertex-2"] != "Anthropic" || gotNames["vertex-0"] != "Vertex Resized" || gotNames["vertex-1"] != "Vertex Resized" {
		t.Fatalf("Vertex remap metadata mismatch: icons=%#v names=%#v", gotIcons, gotNames)
	}
}

func TestVertexGroupedReadbackRequiresOpenAPIMatch(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	ctx := context.Background()
	fixture.state.mu.Lock()
	// V8 readback still lags with openapi=false/global instead of expected openapi=true/us-central1.
	fixture.state.storedGroups = map[string][]map[string]any{
		"vertex": {{
			"name": "vx-group",
			"keys": []any{
				map[string]any{"api-key": "vx-rt-1", "auth_index": "va-1", "openapi": false, "openapi-location": "global"},
			},
		}},
	}
	*fixture.state.providerList("vertex") = []map[string]any{
		{"api-key": "vx-rt-1", "auth-index": "va-1", "openapi": false, "openapi-location": "global"},
	}
	fixture.state.mu.Unlock()

	wantOpenAPI := true
	fixture.handler.recordPendingConnectionRemap(ctx, pendingConnectionRemap{
		Kind:          pendingRemapUpdate,
		TargetFamily:  "vertex",
		ExpectedIndex: 0,
		OldSize:       1,
		ExpectedKeys:  buildPendingRemapKeysForNative(fixture.handler.cipher, management.ConfigFamilyVertex, []management.ConfigAPIKey{{APIKey: "vx-rt-1"}}),
		ExpectedVertex: buildPendingVertexExpectations(fixture.handler.cipher, management.ConfigFamilyVertex, []management.ConfigAPIKey{
			{APIKey: "vx-rt-1", OpenAPI: &wantOpenAPI, OpenAPILocation: "us-central1"},
		}),
		Positions: map[int]int{0: 0},
		Edit:      persistedMetadataEdit{Name: "Vertex Runtime Verified"},
	})

	// While v8 readback disagrees with expected Vertex OpenAPI policy, remap must remain pending.
	resp, raw := getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET while vertex readback disagrees = %d %s", resp.StatusCode, raw)
	}
	if !fixture.handler.hasPendingConnectionRemaps(ctx) {
		t.Fatal("Vertex remap cleared even though v8 OpenAPI policy disagreed")
	}

	// Once v8 readback matches openapi=true/us-central1, reconciliation drains and commits metadata.
	fixture.state.mu.Lock()
	fixture.state.storedGroups["vertex"][0]["keys"] = []any{
		map[string]any{"api-key": "vx-rt-1", "auth_index": "va-1", "openapi": true, "openapi-location": "us-central1"},
	}
	*fixture.state.providerList("vertex") = []map[string]any{
		{"api-key": "vx-rt-1", "auth-index": "va-1", "openapi": true, "openapi-location": "us-central1"},
	}
	fixture.state.mu.Unlock()

	resp, raw = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET after vertex readback matches = %d %s", resp.StatusCode, raw)
	}
	if fixture.handler.hasPendingConnectionRemaps(ctx) {
		t.Fatal("Vertex remap stayed pending after v8 readback matched")
	}
	gotNames, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderNames)
	if gotNames["vertex-0"] != "Vertex Runtime Verified" {
		t.Fatalf("vertex-0 name = %q, want Vertex Runtime Verified", gotNames["vertex-0"])
	}
}
