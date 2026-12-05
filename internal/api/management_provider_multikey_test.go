package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

func TestAPIConnectionKeepsKeysInOneGroup(t *testing.T) {
	for _, spec := range providerConfigFamilies {
		t.Run(string(spec.Family), func(t *testing.T) {
			fixture := newProviderTestFixture(t)
			fixture.state.mu.Lock()
			fixture.state.storedGroups = make(map[string][]map[string]any)
			fixture.state.mu.Unlock()
			endpoint := fixture.baseURL + providersEndpoint
			const keyOne = "fixture-group-one"
			const keyTwo = "fixture-group-two"
			path := "?connection=true"
			body := fmt.Sprintf(`{"family":%q,"name":"Grouped Relay","base_url":"https://group.test","keys":[{"api_key":%q,"weight":3},{"api_key":%q,"weight":7}]}`, spec.Family, keyOne, keyTwo)
			response, raw := doJSON(t, fixture.client, http.MethodPost, endpoint+path, body)
			if response.StatusCode != http.StatusOK {
				t.Fatalf("create: %d %s", response.StatusCode, raw)
			}
			var result ProviderMutationResponseDTO
			if err := json.Unmarshal(raw, &result); err != nil {
				t.Fatal(err)
			}
			if len(result.IDs) != 2 || strings.Contains(string(raw), keyOne) || strings.Contains(string(raw), keyTwo) {
				t.Fatalf("create did not return only positional credential IDs: %s", raw)
			}
			_, raw = getJSON(t, fixture.client, endpoint+path+"&include_keys=true")
			var list ManagementProviderListResponseDTO
			if err := json.Unmarshal(raw, &list); err != nil {
				t.Fatal(err)
			}
			var connection ProviderItemDTO
			for _, row := range list.Providers {
				if row.ID == result.IDs[1] {
					t.Fatal("second key became an independent API connection")
				}
				if row.ID == result.ID {
					connection = row
				}
			}
			if len(connection.KeyEntries) != 2 || connection.KeyEntries[1].APIKey != keyTwo || connection.KeyEntries[1].Index != 1 {
				t.Fatal("the API connection did not carry both keys")
			}
			_, raw = getJSON(t, fixture.client, endpoint+path)
			if strings.Contains(string(raw), keyOne) || strings.Contains(string(raw), keyTwo) {
				t.Fatal("the ordinary grouped response exposed raw keys")
			}
		})
	}
}

func TestResponsesConnectionMoveEditToggleAndDelete(t *testing.T) {
	fixture := newProviderTestFixture(t)
	fixture.state.mu.Lock()
	fixture.state.storedGroups = make(map[string][]map[string]any)
	fixture.state.oaiProviders[0]["api-keys"] = []string{"fixture-one", "fixture-two"}
	fixture.state.mu.Unlock()
	if err := fixture.handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fixture.handler.CloseStateCoordinator(context.Background()) })
	endpoint := fixture.baseURL + providersEndpoint
	group := "?connection=true"
	call := func(method, path, body string) []byte {
		t.Helper()
		response, raw := doJSON(t, fixture.client, method, endpoint+path, body)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, response.StatusCode, raw)
		}
		return raw
	}
	read := func(id string) ProviderItemDTO {
		t.Helper()
		var list ManagementProviderListResponseDTO
		if err := json.Unmarshal(call(http.MethodGet, group+"&include_keys=true", ""), &list); err != nil {
			t.Fatal(err)
		}
		for _, provider := range list.Providers {
			if provider.ID == id {
				return provider
			}
		}
		t.Fatalf("connection %s missing", id)
		return ProviderItemDTO{}
	}
	call(http.MethodPut, "/openai-compat-0"+group, `{"family":"codex","name":"Moved relay","base_url":"https://relay.test","keys":[{"source_index":0,"proxy_url":"http://proxy.test","weight":3},{"source_index":1,"weight":7}]}`)
	first := read("codex-1")
	if len(first.KeyEntries) != 2 || first.KeyEntries[0].ProxyURL != "http://proxy.test" || first.KeyEntries[1].APIKey != "fixture-two" || len(first.AuthIndexes) != 2 {
		t.Fatal("protocol migration split the connection or lost key settings")
	}
	call(http.MethodPost, "", `{"family":"codex","name":"Separate relay","base_url":"https://relay.test","keys":[{"api_key":"independent"}]}`)
	call(http.MethodPut, "/codex-3"+group, `{"family":"codex","name":"Separate relay","base_url":"https://relay.test","keys":[{"source_index":0},{"api_key":"independent-second"}]}`)
	if single := read("codex-3"); len(single.KeyEntries) != 2 || single.KeyEntries[1].APIKey != "independent-second" {
		t.Fatal("adding a second Responses key did not retain one connection")
	}
	call(http.MethodPut, "/codex-1"+group, `{"family":"codex","name":"Moved relay","base_url":"https://relay.test","keys":[{"source_index":0,"proxy_url":"http://proxy.test","weight":3},{"source_index":1,"weight":7},{"api_key":"fixture-three","weight":4}]}`)
	second := read("codex-1")
	if len(second.KeyEntries) != 3 || second.KeyEntries[2].APIKey != "fixture-three" || !reflect.DeepEqual(second.AuthIndexes[:2], first.AuthIndexes) {
		t.Fatal("adding a key did not preserve the group or its credential identities")
	}
	if next := read("codex-4"); next.Name != "Separate relay" || next.APIKey != "independent" {
		t.Fatal("adding a key mixed neighbouring groups or shifted their metadata")
	}
	call(http.MethodPatch, "/status"+group, `{"family":"codex","index":1,"disabled":true}`)
	if !read("codex-1").Disabled || read("codex-4").Disabled {
		t.Fatal("group status did not apply to all and only the selected connection's keys")
	}
	call(http.MethodPut, "/codex-1"+group, `{"family":"claude","name":"Moved relay","base_url":"https://relay.test","disabled":true,"keys":[{"source_index":0,"proxy_url":"http://proxy.test","weight":3},{"source_index":1,"weight":7},{"source_index":2,"weight":4}]}`)
	if moved := read("claude-1"); len(moved.KeyEntries) != 3 || moved.KeyEntries[2].APIKey != "fixture-three" || !moved.Disabled {
		t.Fatal("switching between native families did not move the full group")
	}
	if next := read("codex-1"); next.Name != "Separate relay" || next.APIKey != "independent" {
		t.Fatal("moving a whole connection lost its neighbour")
	}
	call(http.MethodDelete, "/claude-1"+group, "")
	fixture.state.mu.Lock()
	defer fixture.state.mu.Unlock()
	if len(fixture.state.claudeProviders) != 1 || len(fixture.state.codexProviders) != 3 {
		t.Fatal("group removal left behind keys or removed another connection")
	}
}

func TestConnectionEditPreservesGroupAndKeyOverrideOwnership(t *testing.T) {
	fixture := newProviderTestFixture(t)
	state := fixture.state
	state.mu.Lock()
	groups := []map[string]any{{
		"name": "team", "base-url": "https://team.test", "prefix": "team", "priority": float64(3), "allow-vertex-signatures": false,
		"keys": []any{map[string]any{"api-key": "fixture-owner", "prefix": "key", "priority": float64(5), "allow-vertex-signatures": true, "excluded-models": []any{"blocked"}}},
	}}
	state.storedGroups = map[string][]map[string]any{"gemini": groups}
	state.geminiProviders = flattenGroups("gemini", groups, nil)
	state.mu.Unlock()
	endpoint := fixture.baseURL + providersEndpoint
	_, raw := getJSON(t, fixture.client, endpoint+"?connection=true")
	var listed ManagementProviderListResponseDTO
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatal(err)
	}
	var connection *ProviderItemDTO
	for _, row := range listed.Providers {
		if row.ID == "gemini-0" {
			row := row
			connection = &row
		}
	}
	if connection == nil {
		t.Fatal("the grouped list omitted the Gemini connection")
	}
	if connection.Prefix != "team" || connection.Behavior == nil || connection.Behavior.AllowVertexSignatures == nil || *connection.Behavior.AllowVertexSignatures {
		t.Fatal("the connection form received a key override instead of the group defaults")
	}
	response, raw := doJSON(t, fixture.client, http.MethodPut, endpoint+"/gemini-0?connection=true", `{"family":"gemini","name":"Team","base_url":"https://team.test","prefix":"team","priority":5,"disabled":true,"keys":[{"source_index":0},{"api_key":"fixture-inherits"}]}`)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("group edit: %d %s", response.StatusCode, raw)
	}
	state.mu.Lock()
	group := state.storedGroups["gemini"][0]
	firstRuntime := state.geminiProviders[0]
	writes := state.putCount
	state.mu.Unlock()
	keys := anyList(group["keys"])
	first, second := keys[0].(map[string]any), keys[1].(map[string]any)
	if group["priority"] != float64(5) || group["prefix"] != "team" || group["allow-vertex-signatures"] != false || first["priority"] != float64(5) || first["prefix"] != "key" || first["allow-vertex-signatures"] != true || second["prefix"] != nil || second["allow-vertex-signatures"] != nil {
		t.Fatal("group edit rewrote override ownership or copied an override to the new key")
	}
	if !reflect.DeepEqual(firstRuntime["excluded-models"], []any{"blocked", "*"}) && !reflect.DeepEqual(firstRuntime["excluded-models"], []any{"*", "blocked"}) {
		t.Fatal("group disable lost an existing exclusion or its disabled marker")
	}
	response, raw = doJSON(t, fixture.client, http.MethodPut, endpoint+"/gemini-0?connection=true", `{"family":"openai-compatibility","name":"Team","base_url":"https://team.test","disabled":true}`)
	if response.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), providerModelExclusionsCode) {
		t.Fatalf("migration cannot preserve key exclusions: %d %s", response.StatusCode, raw)
	}
	state.mu.Lock()
	if state.putCount != writes {
		state.mu.Unlock()
		t.Fatal("rejected protocol change reached CPA")
	}
	// Both keys now explicitly override the default. Moving the connection must
	// keep the default for credentials that are added after the move.
	second["prefix"] = "key"
	state.geminiProviders = flattenGroups("gemini", state.storedGroups["gemini"], state.geminiProviders)
	state.mu.Unlock()
	response, raw = doJSON(t, fixture.client, http.MethodPut, endpoint+"/gemini-0?connection=true", `{"family":"interactions","name":"Team","base_url":"https://team.test","prefix":"team","disabled":true}`)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("native protocol change: %d %s", response.StatusCode, raw)
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	destination := state.storedGroups["interactions"][0]
	if destination["prefix"] != "team" {
		t.Fatal("protocol change replaced the group default with a key override")
	}
	for _, key := range anyList(destination["keys"]) {
		if key.(map[string]any)["prefix"] != "key" {
			t.Fatal("protocol change lost a key override")
		}
	}
}

func TestConnectionMetadataSaveKeepsGroupProxyInheritance(t *testing.T) {
	fixture := newProviderTestFixture(t)
	state := fixture.state
	state.mu.Lock()
	groups := []map[string]any{{
		"name": "team", "base-url": "https://team.test", "proxy-url": "http://group-proxy.test",
		"keys": []any{map[string]any{"api-key": "fixture-inherits"}},
	}}
	state.storedGroups = map[string][]map[string]any{"codex": groups}
	state.codexProviders = flattenGroups("codex", groups, nil)
	state.mu.Unlock()
	endpoint := fixture.baseURL + providersEndpoint + "/codex-0?connection=true"
	response, raw := doJSON(t, fixture.client, http.MethodPut, endpoint, `{"family":"codex","name":"Renamed","base_url":"https://team.test"}`)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("metadata save: %d %s", response.StatusCode, raw)
	}
	state.mu.Lock()
	key := anyList(state.storedGroups["codex"][0]["keys"])[0].(map[string]any)
	state.mu.Unlock()
	if _, has := key["proxy-url"]; has {
		t.Fatal("a metadata save turned the group proxy into a key override")
	}
}

func TestConnectionMoveRefusesDistinctRetryPolicies(t *testing.T) {
	fixture := newProviderTestFixture(t)
	state := fixture.state
	state.mu.Lock()
	groups := []map[string]any{{
		"name": "team", "base-url": "https://team.test", "request-retry": float64(2),
		"keys": []any{map[string]any{"api-key": "fixture-fast", "request-retry": float64(5)}, map[string]any{"api-key": "fixture-inherits"}},
	}}
	state.storedGroups = map[string][]map[string]any{"gemini": groups}
	state.geminiProviders = flattenGroups("gemini", groups, nil)
	state.mu.Unlock()
	response, raw := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/gemini-0?connection=true", `{"family":"openai-compatibility","name":"Team","base_url":"https://team.test"}`)
	if response.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), providerDistinctPolicyCode) {
		t.Fatalf("a move that would flatten different retry policies was not refused: %d %s", response.StatusCode, raw)
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.putCount != 0 {
		t.Fatal("refused protocol change reached CPA")
	}
}

func TestConnectionEditRefusesToActivateHiddenDuplicate(t *testing.T) {
	fixture := newProviderTestFixture(t)
	fixture.state.mu.Lock()
	groups := []map[string]any{
		{"name": "main", "base-url": "https://relay.test", "keys": []any{map[string]any{"api-key": "fixture-active"}}},
		{"name": "neighbour", "base-url": "https://relay.test", "keys": []any{map[string]any{"api-key": "fixture-active"}, map[string]any{"api-key": "fixture-neighbour"}}},
	}
	fixture.state.storedGroups = map[string][]map[string]any{"codex": groups}
	runtime := flattenGroups("codex", groups, nil)
	fixture.state.codexProviders = []map[string]any{runtime[0], runtime[2]}
	fixture.state.mu.Unlock()
	endpoint := fixture.baseURL + providersEndpoint + "/codex-0?connection=true"
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		body := ""
		if method == http.MethodPut {
			body = `{"family":"codex","name":"Rotated","base_url":"https://relay.test","keys":[{"source_index":0,"api_key":"fixture-replacement"}]}`
		}
		response, raw := doJSON(t, fixture.client, method, endpoint, body)
		if response.StatusCode != http.StatusConflict || !strings.Contains(string(raw), providerStaleIdentityCode) {
			t.Fatalf("%s allowed a change that could activate a hidden key: %d %s", method, response.StatusCode, raw)
		}
	}
	fixture.state.mu.Lock()
	defer fixture.state.mu.Unlock()
	if fixture.state.putCount != 0 {
		t.Fatal("an ambiguous connection write reached CPA")
	}
}

func TestConfigProviderSavesEveryKey(t *testing.T) {
	for _, spec := range providerConfigFamilies {
		for _, isCreate := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/create=%t", spec.Family, isCreate), func(t *testing.T) {
				fixture := newProviderTestFixture(t)
				family := string(spec.Family)
				fixture.state.mu.Lock()
				*fixture.state.providerList(family) = []map[string]any{
					{"api-key": "fixture-existing", "auth-index": "fixture-index", "base-url": "https://existing.test", "websockets": true},
					{"api-key": "fixture-neighbour", "auth-index": "neighbour-index", "base-url": "https://neighbour.test"},
				}
				fixture.state.mu.Unlock()
				sourceID, neighbourID := spec.IDPrefix+"0", spec.IDPrefix+"1"
				ctx := context.Background()
				for _, preference := range []string{repository.PreferenceProviderNames, repository.PreferenceProviderWebsites, repository.PreferenceProviderIcons, repository.PreferenceProviderOrder} {
					values, _ := json.Marshal(map[string]string{sourceID: "source-value", neighbourID: "neighbour-value"})
					if err := fixture.handler.repo.PutPreference(ctx, preference, string(values)); err != nil {
						t.Fatal(err)
					}
				}
				method, path := http.MethodPost, providersEndpoint
				ids := []string{spec.IDPrefix + "2", spec.IDPrefix + "3"}
				if !isCreate {
					method, path, ids = http.MethodPut, path+"/"+sourceID, []string{sourceID, spec.IDPrefix + "2"}
				}
				body := fmt.Sprintf(`{"family":%q,"expected_auth_index":"fixture-index","name":"Multi-key relay","website":"https://site.test","test_model":"model-one","base_url":"https://relay.test/v1","connection_pool":{"enabled":true,"idle_conn_timeout":"300s","max_idle_conns_per_host":2},"prefix":"team","priority":4,"disabled":true,"runtime_policy":{"cooling":"enabled","request_retry":2},"headers":{"X-Team":"test"},"model_entries":[{"name":"model-one","alias":"one"}],"keys":[{"api_key":"fixture-first","connection_pool":{"max_idle_conns_per_host":0},"proxy_url":"http://proxy-one.test","weight":3},{"api_key":"fixture-second","connection_pool":{"enabled":false},"proxy_url":"http://proxy-two.test","weight":7}]}`, family)
				response, payload := doJSON(t, fixture.client, method, fixture.baseURL+path, body)
				if response.StatusCode != http.StatusOK {
					t.Fatalf("save status=%d", response.StatusCode)
				}
				var result struct {
					ID  string   `json:"id"`
					IDs []string `json:"ids"`
				}
				if err := json.Unmarshal(payload, &result); err != nil {
					t.Fatal(err)
				}
				if result.ID != ids[0] || !reflect.DeepEqual(result.IDs, ids) {
					t.Errorf("saved ids=%v primary=%s, want %v", result.IDs, result.ID, ids)
				}
				if strings.Contains(string(payload), "fixture-first") || strings.Contains(string(payload), "fixture-second") {
					t.Error("save response contains credentials")
				}
				fixture.state.mu.Lock()
				rows := *fixture.state.providerList(family)
				writes := fixture.state.putCount
				fixture.state.mu.Unlock()
				wantCount := 4
				if !isCreate {
					wantCount = 3
				}
				if len(rows) != wantCount {
					t.Fatalf("stored %d credentials, want %d", len(rows), wantCount)
				}
				if writes != 1 {
					t.Errorf("CPA writes=%d, want one atomic write", writes)
				}
				if rows[1]["api-key"] != "fixture-neighbour" || rows[1]["base-url"] != "https://neighbour.test" {
					t.Error("save changed the neighbouring credential")
				}
				_, listedRaw := getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?include_keys=true")
				var listed struct {
					Providers []ProviderItemDTO `json:"providers"`
				}
				if err := json.Unmarshal(listedRaw, &listed); err != nil {
					t.Fatal(err)
				}
				for position, id := range ids {
					rowIndex := 2 + position
					if !isCreate {
						rowIndex = 0
						if position == 1 {
							rowIndex = 2
						}
					}
					row := rows[rowIndex]
					wantKey, wantProxy, wantWeight := "fixture-first", "http://proxy-one.test", 3
					if position == 1 {
						wantKey, wantProxy, wantWeight = "fixture-second", "http://proxy-two.test", 7
					}
					if row["api-key"] != wantKey || row["proxy-url"] != wantProxy || row["weight"] != float64(wantWeight) {
						t.Errorf("key %d lost its credentials, proxy or weight", position)
					}
					if row["base-url"] != "https://relay.test/v1" || row["prefix"] != "team" || row["priority"] != float64(4) || !reflect.DeepEqual(row["excluded-models"], []any{"*"}) {
						t.Errorf("key %d lost common settings", position)
					}
					if row["request-retry"] != float64(2) || row["disable-cooling"] != false {
						t.Errorf("key %d lost its runtime policy", position)
					}
					if !reflect.DeepEqual(row["headers"], map[string]any{"X-Team": "test"}) {
						t.Errorf("key %d lost its shared headers", position)
					}
					if !isCreate && row["websockets"] != true {
						t.Errorf("key %d lost unmodelled settings", position)
					}
					pool := row["connection-pool"].(map[string]any)
					if pool["idle-conn-timeout"] != "300s" || position == 0 && pool["max-idle-conns-per-host"] != float64(0) || position == 1 && pool["enabled"] != false {
						t.Fatalf("key %d lost pool inheritance or explicit values: %#v", position, pool)
					}
					model := storedModel(t, row, "model-one")
					if model["alias"] != "one" {
						t.Error("model alias was not preserved")
					}
					isFound := false
					for _, provider := range listed.Providers {
						if provider.ID == id {
							isFound = true
							if len(provider.KeyEntries) != 1 || provider.KeyEntries[0].APIKey != wantKey || provider.Name != "Multi-key relay" || provider.Website != "https://site.test" || provider.TestModel != "model-one" {
								t.Errorf("row %s did not round trip its key and metadata", id)
							}
						}
					}
					if !isFound {
						t.Errorf("row %s missing after save", id)
					}
				}
				for _, preference := range []string{repository.PreferenceProviderNames, repository.PreferenceProviderWebsites, repository.PreferenceProviderIcons, repository.PreferenceProviderOrder} {
					raw, _, err := fixture.handler.repo.GetPreference(ctx, preference)
					if err != nil {
						t.Fatal(err)
					}
					values := map[string]string{}
					if err := json.Unmarshal([]byte(raw), &values); err != nil {
						t.Fatal(err)
					}
					if values[neighbourID] != "neighbour-value" {
						t.Errorf("%s moved neighbouring metadata", preference)
					}
					if !isCreate && (preference == repository.PreferenceProviderIcons || preference == repository.PreferenceProviderOrder) {
						for _, id := range ids {
							if values[id] != "source-value" {
								t.Errorf("new row %s did not inherit its %s", id, preference)
							}
						}
					}
				}
			})
		}
	}
}

func TestConfigProviderKeyValidationAndBlankRows(t *testing.T) {
	for _, test := range []struct {
		name, method, keys    string
		wantStatus, wantCount int
		wantCode              string
	}{
		{"create skips blank rows", http.MethodPost, `[{"api_key":" "},{"api_key":"fixture-new"},{"api_key":""}]`, http.StatusOK, 2, ""},
		{"edit keeps masked first key and adds another", http.MethodPut, `[{"api_key":""},{"api_key":"fixture-new"},{"api_key":" "}]`, http.StatusOK, 2, ""},
		{"create refuses an empty credential list", http.MethodPost, `[{"api_key":" "}]`, http.StatusBadRequest, 1, providerKeyRequiredCode},
		{"create refuses duplicate keys", http.MethodPost, `[{"api_key":"fixture-new"},{"api_key":" fixture-new "}]`, http.StatusBadRequest, 1, providerDuplicateKeyCode},
		{"edit refuses duplicate keys", http.MethodPut, `[{"api_key":""},{"api_key":"sk-codex-secret-key-9999"}]`, http.StatusBadRequest, 1, providerDuplicateKeyCode},
		{"create refuses an existing identity", http.MethodPost, `[{"api_key":"fixture-new"},{"api_key":"sk-codex-secret-key-9999"}]`, http.StatusConflict, 1, providerCredentialExistsCode},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newProviderTestFixture(t)
			path := providersEndpoint
			if test.method == http.MethodPut {
				path += "/codex-0"
			}
			body := `{"family":"codex","base_url":"https://api.openai.com","keys":` + test.keys + `}`
			response, payload := doJSON(t, fixture.client, test.method, fixture.baseURL+path, body)
			if response.StatusCode != test.wantStatus {
				t.Errorf("status=%d, want %d", response.StatusCode, test.wantStatus)
			}
			// The console translates these refusals, so the code is the contract and
			// the English message is only the fallback.
			var refusal struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(payload, &refusal); err != nil {
				t.Fatalf("decode refusal: %v", err)
			}
			if refusal.Code != test.wantCode {
				t.Errorf("code=%q, want %q", refusal.Code, test.wantCode)
			}
			fixture.state.mu.Lock()
			defer fixture.state.mu.Unlock()
			if len(fixture.state.codexProviders) != test.wantCount {
				t.Errorf("stored rows=%d, want %d", len(fixture.state.codexProviders), test.wantCount)
			}
			if test.wantStatus != http.StatusOK && fixture.state.putCount != 0 {
				t.Error("refused request wrote to CPA")
			}
			if test.wantStatus == http.StatusOK && len(fixture.state.codexProviders) == 2 {
				if fixture.state.codexProviders[0]["api-key"] != "sk-codex-secret-key-9999" || fixture.state.codexProviders[1]["api-key"] != "fixture-new" {
					t.Error("blank rows changed the stored secret or prevented the new key from being saved")
				}
			}
		})
	}
}

func TestConfigProviderMultiKeySaveSafety(t *testing.T) {
	t.Run("audit failure", func(t *testing.T) {
		handler := &Handler{}
		request := SaveProviderRequest{Family: "codex", BaseURL: "https://relay.test", Keys: []SaveProviderKeyEntry{{APIKey: "fixture-one"}, {APIKey: "fixture-two"}}}
		audit := func(string, string, string, string, map[string]any) error { return errors.New("audit unavailable") }
		for _, isCreate := range []bool{true, false} {
			var err error
			if isCreate {
				_, err = handler.createProvider(context.Background(), nil, request, audit)
			} else {
				_, err = handler.updateProvider(context.Background(), nil, "codex-0", request, audit)
			}
			var refusal *providerWriteError
			if !errors.As(err, &refusal) || refusal.status != http.StatusInternalServerError {
				t.Fatalf("audit failure did not abort before contacting CPA: %v", err)
			}
		}
	})
	t.Run("stale identity", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		response, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0", `{"family":"codex","expected_auth_index":"stale-index","base_url":"https://relay.test","keys":[{"api_key":"fixture-one"},{"api_key":"fixture-two"}]}`)
		if response.StatusCode != http.StatusConflict {
			t.Fatalf("stale identity status=%d", response.StatusCode)
		}
		if !strings.Contains(string(payload), providerStaleIdentityCode) {
			t.Fatalf("stale identity refusal lacks %q: %s", providerStaleIdentityCode, payload)
		}
		fixture.state.mu.Lock()
		defer fixture.state.mu.Unlock()
		if fixture.state.putCount != 0 || len(fixture.state.codexProviders) != 1 {
			t.Error("stale identity changed CPA")
		}
	})
	t.Run("metadata failure reports partial commit", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		if err := fixture.handler.repo.PutPreference(context.Background(), repository.PreferenceProviderNames, "invalid JSON"); err != nil {
			t.Fatal(err)
		}
		response, payload := doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint, `{"family":"codex","name":"Relay","base_url":"https://relay.test","keys":[{"api_key":"fixture-one"},{"api_key":"fixture-two"}]}`)
		if response.StatusCode == http.StatusOK || !strings.Contains(string(payload), providerPartialCommitCode) {
			t.Fatalf("metadata failure did not report partial commit, status=%d", response.StatusCode)
		}
		fixture.state.mu.Lock()
		defer fixture.state.mu.Unlock()
		if fixture.state.putCount != 1 || len(fixture.state.codexProviders) != 3 {
			t.Error("CPA did not commit the complete credential batch")
		}
	})
}

func TestConnectionDeleteRequiresConfirmedCredentials(t *testing.T) {
	fixture := newProviderTestFixture(t)
	fixture.state.mu.Lock()
	groups := []map[string]any{{
		"name": "team", "base-url": "https://team.test",
		"keys": []any{map[string]any{"api-key": "fixture-one"}, map[string]any{"api-key": "fixture-two"}},
	}}
	fixture.state.storedGroups = map[string][]map[string]any{"codex": groups}
	fixture.state.codexProviders = flattenGroups("codex", groups, nil)
	fixture.state.mu.Unlock()
	response, raw := doJSON(t, fixture.client, http.MethodDelete, fixture.baseURL+providersEndpoint+"/codex-0?connection=true&expected_auth_indexes=stale-index", "")
	if response.StatusCode != http.StatusConflict || !strings.Contains(string(raw), providerStaleIdentityCode) {
		t.Fatalf("delete accepted an unconfirmed credential list: %d %s", response.StatusCode, raw)
	}
	fixture.state.mu.Lock()
	defer fixture.state.mu.Unlock()
	if fixture.state.putCount != 0 {
		t.Fatal("refused connection delete reached CPA")
	}
}
