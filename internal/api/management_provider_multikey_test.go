package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/auth"
	"github.com/oh-my-cpa/oh-my-cpa/internal/config"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/operations"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
)

func TestConfigProviderSavesEveryKey(t *testing.T) {
	t.Parallel()
	for _, spec := range providerConfigFamilies {
		for _, isCreate := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/create=%t", spec.Family, isCreate), func(t *testing.T) {
				fixture := newProviderTestFixture(t)
				family := string(spec.Family)
				fixture.state.mu.Lock()
				fixture.state.storedGroups = map[string][]map[string]any{}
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
	t.Parallel()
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
	t.Parallel()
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
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{}
		fixture.state.mu.Unlock()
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

func TestGroupedNativeConnectionsLifecycleSecurityAndMetadata(t *testing.T) {
	t.Parallel()
	t.Run("grouped_crud_preserves_single_group_and_never_merges_separate_groups", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {
				{"name": "solo-a", "base-url": "https://same.test/v1", "keys": []any{map[string]any{"api-key": "sk-solo-a"}}},
				{"name": "solo-b", "base-url": "https://same.test/v1", "keys": []any{map[string]any{"api-key": "sk-solo-b"}}},
			},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
			{"api-key": "sk-solo-a", "auth-index": "ax-a"},
			{"api-key": "sk-solo-b", "auth-index": "ax-b"},
		})
		fixture.state.mu.Unlock()

		// Two separately stored groups with the same base URL stay two connections.
		resp, body := getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("list status=%d body=%s", resp.StatusCode, body)
		}
		var initial struct {
			Providers []ProviderItemDTO `json:"providers"`
		}
		if err := json.Unmarshal(body, &initial); err != nil {
			t.Fatal(err)
		}
		codexCount := 0
		for _, item := range initial.Providers {
			if item.Family == "codex" {
				codexCount++
			}
		}
		if codexCount != 2 {
			t.Fatalf("separate historical groups merged: got %d codex connections, want 2", codexCount)
		}

		// Create a 2-key Responses (codex) connection -> ONE v8 group, ONE grouped row.
		createBody := `{"family":"codex","name":"Team Responses","base_url":"https://responses.test/v1","headers":{"Authorization":"Bearer top-secret-group-header"},"behavior":{"websockets":true},"keys":[{"api_key":"sk-resp-1","proxy_url":"http://p1.test","weight":2},{"api_key":"sk-resp-2","weight":5}]}`
		resp, body = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint, createBody)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("create status=%d body=%s", resp.StatusCode, body)
		}
		fixture.state.mu.Lock()
		if len(fixture.state.storedGroups["codex"]) != 3 {
			t.Fatalf("stored groups = %d, want 3 (2 solo + 1 new 2-key group)", len(fixture.state.storedGroups["codex"]))
		}
		fixture.state.mu.Unlock()

		// Ordinary !include_keys grouped read omits plaintext keys AND group default headers.
		resp, body = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("sanitized grouped list status=%d body=%s", resp.StatusCode, body)
		}
		if strings.Contains(string(body), "sk-resp-1") || strings.Contains(string(body), "top-secret-group-header") {
			t.Fatalf("sanitized grouped response leaked credentials or group headers: %s", body)
		}
		var grouped struct {
			Providers []ProviderItemDTO `json:"providers"`
		}
		if err := json.Unmarshal(body, &grouped); err != nil {
			t.Fatal(err)
		}
		var created *ProviderItemDTO
		for i := range grouped.Providers {
			if grouped.Providers[i].ID == "codex-2" {
				created = &grouped.Providers[i]
				break
			}
		}
		if created == nil || !reflect.DeepEqual(created.ConnectionMemberIDs, []string{"codex-2", "codex-3"}) || len(created.AuthIndexes) != 2 || created.Headers != nil {
			t.Fatalf("sanitized grouped connection = %+v", created)
		}

		// Seed a balance pin on key 1, plus a neighbour icon on codex-4 after adding a trailing group.
		ctx := context.Background()
		pinsRaw, _ := json.Marshal(map[string]string{"codex-2": "1"})
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderBalancePins, string(pinsRaw)); err != nil {
			t.Fatal(err)
		}

		// Reorder keys (put key 1 first, keep key 0 second, add key 2) -> stays 1 group,
		// remaps balance pin from 1 -> 0, inherits websockets=true on new key 2!
		authJSON, _ := json.Marshal(created.AuthIndexes)
		editBody := fmt.Sprintf(`{"family":"codex","name":"Team Responses","base_url":"https://responses.test/v1","expected_auth_index":%q,"expected_auth_indexes":%s,"keys":[{"source_index":1,"api_key":"","weight":5},{"source_index":0,"api_key":"","proxy_url":"http://p1.test","weight":2},{"api_key":"sk-resp-3","weight":1}]}`, created.AuthIndexes[0], authJSON)
		resp, body = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-2?connection=true", editBody)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("grouped edit status=%d body=%s", resp.StatusCode, body)
		}
		fixture.state.mu.Lock()
		groups := fixture.state.storedGroups["codex"]
		fixture.state.mu.Unlock()
		if len(groups) != 3 {
			t.Fatalf("after grouped edit stored groups = %d, want 3", len(groups))
		}
		rawKeys, _ := groups[2]["keys"].([]any)
		if len(rawKeys) != 3 {
			t.Fatalf("edited group key count = %d, want 3", len(rawKeys))
		}
		newKeyMap := rawKeys[2].(map[string]any)
		if newKeyMap["websockets"] != true {
			t.Fatalf("newly added key did not inherit anchor websockets=true: %#v", newKeyMap)
		}
		if _, hasProxy := newKeyMap["proxy-url"]; hasProxy {
			t.Fatalf("newly added key with blank proxy wrote proxy-url field: %#v", newKeyMap)
		}
		// Server-side balance pin followed source key 1 to new position 0.
		gotPins, err := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderBalancePins)
		if err != nil {
			t.Fatal(err)
		}
		if gotPins["codex-2"] != "0" {
			t.Fatalf("balance pin after reorder = %#v, want codex-2=0", gotPins)
		}
	})

	t.Run("proxy_ownership_and_toggle_preserve_group_defaults", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {{
				"name":            "team",
				"base-url":        "https://relay.test/v1",
				"proxy-url":       "http://group-proxy.test",
				"priority":        float64(5),
				"excluded-models": []any{"legacy-*"},
				"keys": []any{
					map[string]any{"api-key": "k1", "proxy-url": "http://group-proxy.test", "priority": float64(9), "excluded-models": []any{"*"}},
					map[string]any{"api-key": "k2", "proxy-url": "http://custom-proxy.test", "excluded-models": []any{"legacy-*", "*"}},
				},
			}},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
			{"api-key": "k1", "auth-index": "ax-1"},
			{"api-key": "k2", "auth-index": "ax-2"},
		})
		fixture.state.mu.Unlock()

		select {
		case <-fixture.handler.modelSquareRefreshSignal():
		default:
		}

		// Toggle enabled via connection=true: k1 must keep explicit [] (NOT inherit legacy-*),
		// k2 must keep explicit ["legacy-*"], and group priority + proxy stay untouched.
		resp, body := doJSON(t, fixture.client, http.MethodPatch, fixture.baseURL+providersEndpoint+"/status?connection=true",
			`{"family":"codex","index":0,"disabled":false,"expected_auth_index":"ax-1","expected_auth_indexes":["ax-1","ax-2"]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("toggle status=%d body=%s", resp.StatusCode, body)
		}
		// Who serves a model just changed, so Model Square has to hear of it without its own timer.
		select {
		case <-fixture.handler.modelSquareRefreshSignal():
		default:
			t.Fatal("switching a connection must queue a Model Square provenance refresh")
		}
		fixture.state.mu.Lock()
		g := fixture.state.storedGroups["codex"][0]
		keys := g["keys"].([]any)
		k1 := keys[0].(map[string]any)
		k2 := keys[1].(map[string]any)
		fixture.state.mu.Unlock()
		if k1["priority"] != float64(9) || !reflect.DeepEqual(k1["excluded-models"], []any{}) {
			t.Fatalf("k1 after enable = %#v, want priority=9 and explicit empty excluded-models", k1)
		}
		if !reflect.DeepEqual(k2["excluded-models"], []any{"legacy-*"}) {
			t.Fatalf("k2 after enable = %#v, want explicit [legacy-*]", k2)
		}

		// Save with k1 proxy unchanged (equal to group default), k2 switched to match group default,
		// and new k3 blank proxy: k1 keeps own proxy-url, k2 clears own proxy-url to inherit, k3 omits proxy-url.
		editBody := `{"family":"codex","name":"Team","base_url":"https://relay.test/v1","priority":5,"expected_auth_index":"ax-1","expected_auth_indexes":["ax-1","ax-2"],"keys":[{"source_index":0,"api_key":"","proxy_url":"http://group-proxy.test"},{"source_index":1,"api_key":"","proxy_url":"http://group-proxy.test"},{"api_key":"k3","proxy_url":""}]}`
		resp, body = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true", editBody)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("edit status=%d body=%s", resp.StatusCode, body)
		}
		fixture.state.mu.Lock()
		keys = fixture.state.storedGroups["codex"][0]["keys"].([]any)
		k1 = keys[0].(map[string]any)
		k2 = keys[1].(map[string]any)
		k3 := keys[2].(map[string]any)
		fixture.state.mu.Unlock()
		if k1["proxy-url"] != "http://group-proxy.test" {
			t.Fatalf("unchanged equal-to-default k1 lost own proxy-url: %#v", k1)
		}
		if _, has := k2["proxy-url"]; has {
			t.Fatalf("k2 switched to group default did not restore inheritance: %#v", k2)
		}
		if _, has := k3["proxy-url"]; has {
			t.Fatalf("new k3 with blank proxy wrote proxy-url field: %#v", k3)
		}
	})

	t.Run("membership_confirmation_guards_delete_secret_rotation_and_empty_auth_index", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {{
				"name":     "team",
				"base-url": "https://relay.test/v1",
				"keys": []any{
					map[string]any{"api-key": "k1"},
					map[string]any{"api-key": "k2"},
				},
			}},
		}
		fixture.state.codexProviders = []map[string]any{
			{"api-key": "k1", "auth-index": "ax-1", "base-url": "https://relay.test/v1"},
			{"api-key": "k2", "auth-index": "", "base-url": "https://relay.test/v1"},
		}
		fixture.state.mu.Unlock()

		// Missing expected_auth_indexes on connection delete is refused.
		resp, payload := doJSON(t, fixture.client, http.MethodDelete, fixture.baseURL+providersEndpoint+"/codex-0?connection=true", "")
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(payload), providerStaleIdentityCode) {
			t.Fatalf("delete without expected_auth_indexes = %d %s, want 409 %s", resp.StatusCode, payload, providerStaleIdentityCode)
		}
		// Empty AuthIndex on key 2 must NEVER be skipped on delete or secret rotation.
		resp, payload = doJSON(t, fixture.client, http.MethodDelete, fixture.baseURL+providersEndpoint+"/codex-0?connection=true&expected_auth_indexes=ax-1&expected_auth_indexes=", "")
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(payload), providerStaleIdentityCode) {
			t.Fatalf("delete with empty member auth_index = %d %s, want 409", resp.StatusCode, payload)
		}
		resp, payload = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"codex","name":"Team","base_url":"https://relay.test/v1","expected_auth_index":"ax-1","keys":[{"source_index":0,"api_key":"k1-rotated"},{"source_index":1,"api_key":""}]}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(payload), providerStaleIdentityCode) {
			t.Fatalf("secret rotation without full expected_auth_indexes = %d %s, want 409", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		writes := fixture.state.putCount
		fixture.state.mu.Unlock()
		if writes != 0 {
			t.Fatalf("refused requests wrote %d times to CPA", writes)
		}

		// Confirmed connection delete accepts both comma-separated and repeated expected_auth_indexes.
		fixture.state.mu.Lock()
		fixture.state.storedGroups["codex"] = []map[string]any{
			{"name": "g-comma", "base-url": "https://g1.test/v1", "keys": []any{map[string]any{"api-key": "k1"}, map[string]any{"api-key": "k2"}}},
			{"name": "g-repeat", "base-url": "https://g2.test/v1", "keys": []any{map[string]any{"api-key": "k3"}, map[string]any{"api-key": "k4"}}},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
			{"api-key": "k1", "auth-index": "ax-1"},
			{"api-key": "k2", "auth-index": "ax-2"},
			{"api-key": "k3", "auth-index": "ax-3"},
			{"api-key": "k4", "auth-index": "ax-4"},
		})
		fixture.state.mu.Unlock()

		resp, payload = doJSON(t, fixture.client, http.MethodDelete, fixture.baseURL+providersEndpoint+"/codex-0?connection=true&expected_auth_indexes=ax-1,ax-2", "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("comma-separated connection delete = %d %s", resp.StatusCode, payload)
		}
		resp, payload = doJSON(t, fixture.client, http.MethodDelete, fixture.baseURL+providersEndpoint+"/codex-0?connection=true&expected_auth_indexes=ax-3&expected_auth_indexes=ax-4", "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("repeated-param connection delete = %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		remaining := len(fixture.state.codexProviders)
		fixture.state.mu.Unlock()
		if remaining != 0 {
			t.Fatalf("remaining codex keys after deleting both groups = %d, want 0", remaining)
		}
	})

	t.Run("openai_compat_reorders_and_clears_balance_pins_server_side", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.oaiProviders = []map[string]any{{
			"name":     "relay",
			"base-url": "https://api.deepseek.com/v1",
			"api-key-entries": []map[string]any{
				{"api-key": "ds-1", "auth-index": "oai-1"},
				{"api-key": "ds-2", "auth-index": "oai-2"},
			},
		}}
		fixture.state.mu.Unlock()
		ctx := context.Background()
		pinsRaw, _ := json.Marshal(map[string]string{"openai-compat-0": "1"})
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderBalancePins, string(pinsRaw)); err != nil {
			t.Fatal(err)
		}
		// Swap key 1 to position 0 -> pin becomes "0".
		resp, body := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true",
			`{"family":"openai-compatibility","expected_name":"relay","name":"relay","base_url":"https://api.deepseek.com/v1","keys":[{"source_index":1,"api_key":""},{"source_index":0,"api_key":""}]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("compat reorder status=%d body=%s", resp.StatusCode, body)
		}
		gotPins, err := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderBalancePins)
		if err != nil {
			t.Fatal(err)
		}
		if gotPins["openai-compat-0"] != "0" {
			t.Fatalf("compat pin after reorder = %#v, want 0", gotPins)
		}
		// Unconfirmed removal in connection mode must return 409 without touching CPA.
		fixture.state.mu.Lock()
		putsBefore := fixture.state.putCount
		fixture.state.mu.Unlock()
		resp, body = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true",
			`{"family":"openai-compatibility","expected_name":"relay","name":"relay","base_url":"https://api.deepseek.com/v1","keys":[{"source_index":1,"api_key":""}]}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("unconfirmed compat removal status=%d body=%s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		fixture.state.mu.Lock()
		putsAfter := fixture.state.putCount
		fixture.state.mu.Unlock()
		if putsAfter != putsBefore {
			t.Fatalf("unconfirmed compat removal wrote to CPA (%d -> %d)", putsBefore, putsAfter)
		}
		// Remove pinned key 0 with confirmed membership -> pin is cleared.
		resp, body = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true",
			`{"family":"openai-compatibility","expected_name":"relay","expected_auth_indexes":["oai-2","oai-1"],"name":"relay","base_url":"https://api.deepseek.com/v1","keys":[{"source_index":1,"api_key":""}]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("compat remove status=%d body=%s", resp.StatusCode, body)
		}
		gotPins, err = fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderBalancePins)
		if err != nil {
			t.Fatal(err)
		}
		if _, stillPinned := gotPins["openai-compat-0"]; stillPinned {
			t.Fatalf("removed key kept stale balance pin: %#v", gotPins)
		}
	})

	t.Run("transient_readback_failure_records_and_recovers_pending_remap", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {
				{"name": "g1", "base-url": "https://g1.test/v1", "keys": []any{map[string]any{"api-key": "k1"}}},
				{"name": "g2", "base-url": "https://g2.test/v1", "keys": []any{map[string]any{"api-key": "k2"}}},
			},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
			{"api-key": "k1", "auth-index": "ax-1"},
			{"api-key": "k2", "auth-index": "ax-2"},
		})
		fixture.state.mu.Unlock()
		ctx := context.Background()
		iconsRaw, _ := json.Marshal(map[string]string{"codex-0": "OpenAI", "codex-1": "Anthropic"})
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderIcons, string(iconsRaw)); err != nil {
			t.Fatal(err)
		}
		// Fail stored-group reads right after the CPA write commits by tripping groupsReadErrors
		// inside a tiny hook? Simpler: fail only after the first GET by testing via readback failure
		// when groupsReadErrors is toggled on before reconcile. Let's simulate directly via record + GET.
		fixture.handler.recordPendingConnectionRemap(ctx, pendingConnectionRemap{
			Kind:          pendingRemapUpdate,
			TargetFamily:  "codex",
			ExpectedIndex: 0,
			OldSize:       1,
			ExpectedKeys: buildPendingRemapKeysForNative(fixture.handler.cipher, management.ConfigFamilyCodex, []management.ConfigAPIKey{
				{APIKey: "k1", BaseURL: "https://g1.test/v1"},
				{APIKey: "k1b", BaseURL: "https://g1.test/v1"},
			}),
			Positions: map[int]int{0: 0},
			Edit:      persistedMetadataEdit{Name: "Recovered Name"},
		})
		// Expand stored group 0 to 2 keys so readback matches.
		fixture.state.mu.Lock()
		fixture.state.storedGroups["codex"][0]["keys"] = []any{map[string]any{"api-key": "k1"}, map[string]any{"api-key": "k1b"}}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], fixture.state.codexProviders)
		fixture.state.mu.Unlock()

		resp, body := getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("recovery read status=%d body=%s", resp.StatusCode, body)
		}
		if fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("pending remap was not drained after CPA readback succeeded")
		}
		gotIcons, err := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderIcons)
		if err != nil {
			t.Fatal(err)
		}
		if gotIcons["codex-0"] != "OpenAI" || gotIcons["codex-2"] != "Anthropic" {
			t.Fatalf("icons not remapped on pending recovery: %#v", gotIcons)
		}
		gotNames, err := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderNames)
		if err != nil {
			t.Fatal(err)
		}
		if gotNames["codex-0"] != "Recovered Name" || gotNames["codex-1"] != "Recovered Name" {
			t.Fatalf("names not applied on pending recovery: %#v", gotNames)
		}
	})

	t.Run("durable_pending_remap_survives_restart_blocks_same_family_and_recovers_stale_readback", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {
				{"name": "g1", "base-url": "https://g1.test/v1", "keys": []any{map[string]any{"api-key": "k1-secret"}}},
				{"name": "g2", "base-url": "https://g2.test/v1", "keys": []any{map[string]any{"api-key": "k2-secret"}}},
			},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
			{"api-key": "k1-secret", "auth-index": "ax-1"},
			{"api-key": "k2-secret", "auth-index": "ax-2"},
		})
		fixture.state.mu.Unlock()
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderIcons, `{"codex-0":"OpenAI","codex-1":"Anthropic"}`); err != nil {
			t.Fatal(err)
		}

		// Record a pending expansion (simulating CPA committing [k1, k1b], [k2] while readback failed/lagged).
		fixture.handler.recordPendingConnectionRemap(ctx, pendingConnectionRemap{
			Kind:          pendingRemapUpdate,
			TargetFamily:  "codex",
			ExpectedIndex: 0,
			OldSize:       1,
			ExpectedKeys: buildPendingRemapKeysForNative(fixture.handler.cipher, management.ConfigFamilyCodex, []management.ConfigAPIKey{
				{APIKey: "k1-secret", BaseURL: "https://g1.test/v1"},
				{APIKey: "k1b-secret", BaseURL: "https://g1.test/v1"},
			}),
			Positions: map[int]int{0: 0},
			Edit:      persistedMetadataEdit{Name: "Expanded G1"},
		})

		// Verify SQLite persistence contains ZERO plaintext keys.
		rawPending, found, err := fixture.handler.repo.GetPreference(ctx, repository.PreferencePendingProviderRemaps)
		if err != nil || !found || rawPending == "" {
			t.Fatalf("pending remap not persisted in SQLite: found=%t err=%v raw=%q", found, err, rawPending)
		}
		if strings.Contains(rawPending, "k1-secret") || strings.Contains(rawPending, "k1b-secret") || strings.Contains(rawPending, "g1.test") {
			t.Fatalf("persisted pending remap leaked plaintext key or URL: %s", rawPending)
		}

		// Simulate a console restart: brand-new Handler pointing at the same SQLite DB & cipher.
		restartedAuth, err := auth.New("management-secret-value", "/omc", "")
		if err != nil {
			t.Fatal(err)
		}
		restartedHandler := NewHandler(config.Config{BasePath: "/omc", Version: "test"}, fixture.handler.repo, fixture.handler.cipher, nil, restartedAuth)
		restartedServer := httptest.NewServer(restartedHandler.Router())
		t.Cleanup(restartedServer.Close)
		restartedClient := signedInClient(t, restartedServer.URL+"/omc/api/auth/login", "management-secret-value")

		// While CPA still reports the stale pre-resize layout [k1], [k2]:
		// 1. A readable-but-stale GET must NOT drop the pending remap.
		resp, body := getJSON(t, restartedClient, restartedServer.URL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("stale GET status=%d body=%s", resp.StatusCode, body)
		}
		if !restartedHandler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("readable-but-stale readback dropped pending remap prematurely")
		}

		// 2. Same-family append, delete, rename, and icon preference writes must all be blocked (503).
		fixture.state.mu.Lock()
		putsBefore := fixture.state.putCount
		fixture.state.mu.Unlock()
		resp, body = doJSON(t, restartedClient, http.MethodPost, restartedServer.URL+providersEndpoint,
			`{"family":"codex","name":"Blocked Append","base_url":"https://g3.test/v1","api_key":"k3-secret"}`)
		if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("append during pending remap status=%d body=%s, want 503 %s", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		resp, body = doJSON(t, restartedClient, http.MethodDelete, restartedServer.URL+providersEndpoint+"/codex-1?connection=true&expected_auth_indexes=ax-2", "")
		if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("delete during pending remap status=%d body=%s, want 503 %s", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		resp, body = doJSON(t, restartedClient, http.MethodPut, restartedServer.URL+providersEndpoint+"/codex-1/name?connection=true",
			`{"name":"Renamed Too Early","expected_auth_indexes":["ax-2"]}`)
		if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("rename during pending remap status=%d body=%s, want 503 %s", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		resp, body = doJSON(t, restartedClient, http.MethodPut, restartedServer.URL+"/omc/api/v1/preferences/provider_icons",
			`{"codex-0":"OpenAI","codex-2":"Anthropic"}`)
		if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("positional preference write during pending remap status=%d body=%s, want 503 %s", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		fixture.state.mu.Lock()
		putsAfter := fixture.state.putCount
		fixture.state.mu.Unlock()
		if putsAfter != putsBefore {
			t.Fatalf("blocked same-family writes mutated CPA (%d -> %d)", putsBefore, putsAfter)
		}

		// 3. An unrelated family write (claude) is still allowed.
		resp, body = doJSON(t, restartedClient, http.MethodPut, restartedServer.URL+providersEndpoint+"/claude-0/name?connection=true",
			`{"name":"Unrelated Claude","expected_auth_indexes":["ant-1"]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("unrelated family rename blocked: status=%d body=%s", resp.StatusCode, body)
		}

		// 4. Now CPA finishes hot reload and reports [k1, k1b], [k2].
		// The next same-family append reconciles the remap first, clears SQLite pending state atomically, and succeeds!
		fixture.state.mu.Lock()
		fixture.state.storedGroups["codex"][0]["keys"] = []any{map[string]any{"api-key": "k1-secret"}, map[string]any{"api-key": "k1b-secret"}}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], fixture.state.codexProviders)
		fixture.state.mu.Unlock()

		resp, body = doJSON(t, restartedClient, http.MethodPost, restartedServer.URL+providersEndpoint,
			`{"family":"codex","name":"Appended G3","base_url":"https://g3.test/v1","api_key":"k3-secret"}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("append after CPA recovery status=%d body=%s", resp.StatusCode, body)
		}
		var created struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(body, &created); err != nil || created.ID != "codex-3" {
			t.Fatalf("created after recovery = %s, want codex-3", body)
		}
		gotIcons, _ := restartedHandler.loadStringPreference(ctx, repository.PreferenceProviderIcons)
		gotNames, _ := restartedHandler.loadStringPreference(ctx, repository.PreferenceProviderNames)
		if gotIcons["codex-0"] != "OpenAI" || gotIcons["codex-2"] != "Anthropic" || gotIcons["codex-3"] != "" {
			t.Fatalf("icons after recovery + append corrupted: %#v", gotIcons)
		}
		if gotNames["codex-0"] != "Expanded G1" || gotNames["codex-1"] != "Expanded G1" || gotNames["codex-3"] != "Appended G3" {
			t.Fatalf("names after recovery + append corrupted: %#v", gotNames)
		}
		// Persisted pending remap must be cleared so a second restart never double-applies it.
		restartedAgain := NewHandler(config.Config{BasePath: "/omc", Version: "test"}, fixture.handler.repo, fixture.handler.cipher, nil, restartedAuth)
		if restartedAgain.hasPendingConnectionRemaps(ctx) {
			t.Fatal("pending remap still present in SQLite after atomic commit")
		}
	})

	t.Run("create_verifies_runtime_position_and_defers_lagging_readback", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		// Stored config already has g0 (hidden from runtime before reload).
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {
				{"name": "existing-hidden", "base-url": "https://existing.test/v1", "keys": []any{map[string]any{"api-key": "k-existing"}}},
			},
		}
		fixture.state.codexProviders = []map[string]any{} // runtime lags behind stored
		fixture.state.mu.Unlock()
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderNames, `{"codex-0":"Existing Name"}`); err != nil {
			t.Fatal(err)
		}

		// When PATCH commits, fake CPA flattens BOTH stored groups so runtime becomes [k-existing, k-new1, k-new2].
		// Even though pre-write runtime length was 0, create must verify actual position codex-1..codex-2!
		resp, body := doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint,
			`{"family":"codex","name":"Newly Created","base_url":"https://new.test/v1","keys":[{"api_key":"k-new1"},{"api_key":"k-new2"}]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("create with lagging pre-write runtime status=%d body=%s", resp.StatusCode, body)
		}
		var created struct {
			ID  string   `json:"id"`
			IDs []string `json:"ids"`
		}
		if err := json.Unmarshal(body, &created); err != nil {
			t.Fatal(err)
		}
		if created.ID != "codex-1" || !reflect.DeepEqual(created.IDs, []string{"codex-1", "codex-2"}) {
			t.Fatalf("create returned unverified pre-write IDs: %+v, want codex-1 [codex-1 codex-2]", created)
		}
		gotNames, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderNames)
		if gotNames["codex-0"] != "Existing Name" || gotNames["codex-1"] != "Newly Created" || gotNames["codex-2"] != "Newly Created" {
			t.Fatalf("create overwrote existing slot 0 metadata: %#v", gotNames)
		}
	})

	t.Run("balance_key_swap_and_clear_leaves_no_stranded_copy", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {{
				"name":     "openrouter-team",
				"base-url": "https://openrouter.ai/api/v1",
				"keys": []any{
					map[string]any{"api-key": "or-k1"},
					map[string]any{"api-key": "or-k2"},
				},
			}},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
			{"api-key": "or-k1", "auth-index": "or-a1"},
			{"api-key": "or-k2", "auth-index": "or-a2"},
		})
		fixture.state.mu.Unlock()

		// Save initial account balance key.
		resp, body := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"codex","name":"OpenRouter","base_url":"https://openrouter.ai/api/v1","expected_auth_indexes":["or-a1","or-a2"],"balance_key":"mgmt-key-v1","keys":[{"source_index":0,"api_key":""},{"source_index":1,"api_key":""}]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("initial balance_key save = %d %s", resp.StatusCode, body)
		}
		// 1. Swap keys without editing balance_key: must stay ONLY on codex-0, never copied to codex-1.
		resp, body = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"codex","name":"OpenRouter","base_url":"https://openrouter.ai/api/v1","expected_auth_indexes":["or-a1","or-a2"],"keys":[{"source_index":1,"api_key":""},{"source_index":0,"api_key":""}]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("swap unedited balance_key = %d %s", resp.StatusCode, body)
		}
		bKeys, err := fixture.handler.loadProviderBalanceKeys(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if bKeys["codex-0"] != "mgmt-key-v1" || bKeys["codex-1"] != "" {
			t.Fatalf("unedited swap copied balance key to slot 1: %#v", bKeys)
		}

		// 2. Swap keys back AND clear balance_key in the same save: zero balance keys remain on any slot!
		resp, body = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"codex","name":"OpenRouter","base_url":"https://openrouter.ai/api/v1","expected_auth_indexes":["or-a2","or-a1"],"balance_key":"","keys":[{"source_index":1,"api_key":""},{"source_index":0,"api_key":""}]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("swap + clear balance_key = %d %s", resp.StatusCode, body)
		}
		bKeys, err = fixture.handler.loadProviderBalanceKeys(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(bKeys) != 0 {
			t.Fatalf("swap + clear stranded sealed balance key: %#v", bKeys)
		}
	})

	t.Run("unindexed_native_member_membership_tokens_support_edit_and_delete", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {{
				"name":     "partial-idx",
				"base-url": "https://partial.test/v1",
				"keys": []any{
					map[string]any{"api-key": "pk-1"},
					map[string]any{"api-key": "pk-2-secret"},
					map[string]any{"api-key": "pk-3"},
				},
			}},
		}
		fixture.state.codexProviders = []map[string]any{
			{"api-key": "pk-1", "auth-index": "pa-1", "base-url": "https://partial.test/v1"},
			{"api-key": "pk-2-secret", "auth-index": "", "base-url": "https://partial.test/v1"},
			{"api-key": "pk-3", "auth-index": "pa-3", "base-url": "https://partial.test/v1"},
		}
		fixture.state.mu.Unlock()

		resp, body := getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET connection list = %d %s", resp.StatusCode, body)
		}
		if strings.Contains(string(body), "pk-2-secret") {
			t.Fatalf("sanitized connection list leaked raw key in membership_tokens: %s", body)
		}
		var list ManagementProviderListResponseDTO
		if err := json.Unmarshal(body, &list); err != nil {
			t.Fatal(err)
		}
		var conn ProviderItemDTO
		for _, item := range list.Providers {
			if item.ID == "codex-0" {
				conn = item
			}
		}
		if !reflect.DeepEqual(conn.AuthIndexes, []string{"pa-1", "pa-3"}) {
			t.Fatalf("auth_indexes = %#v, want [pa-1 pa-3]", conn.AuthIndexes)
		}
		if len(conn.MembershipTokens) != 3 || conn.MembershipTokens[0] != "pa-1" || !strings.HasPrefix(conn.MembershipTokens[1], "hmac:") || conn.MembershipTokens[2] != "pa-3" {
			t.Fatalf("membership_tokens = %#v, want [pa-1 hmac:... pa-3]", conn.MembershipTokens)
		}

		// Deleting with only auth_indexes (missing member 1) or blank slot still returns 409.
		resp, _ = doJSON(t, fixture.client, http.MethodDelete, fixture.baseURL+providersEndpoint+"/codex-0?connection=true&expected_auth_indexes=pa-1&expected_auth_indexes=pa-3", "")
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("short expected_auth_indexes delete = %d, want 409", resp.StatusCode)
		}

		// Ordinary edit using membership_tokens succeeds.
		tokensJSON, _ := json.Marshal(conn.MembershipTokens)
		resp, body = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			fmt.Sprintf(`{"family":"codex","name":"Partial Edited","base_url":"https://partial.test/v1","expected_auth_index":"pa-1","expected_auth_indexes":%s,"keys":[{"source_index":0,"api_key":""},{"source_index":1,"api_key":""},{"source_index":2,"api_key":""}]}`, tokensJSON))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("edit with unindexed member membership_tokens = %d %s", resp.StatusCode, body)
		}

		// Reset runtime entry 1 back to unindexed so delete tests unindexed confirmation too.
		fixture.state.mu.Lock()
		fixture.state.codexProviders[1]["auth-index"] = ""
		fixture.state.mu.Unlock()
		deleteURL := fmt.Sprintf("%s%s/codex-0?connection=true&expected_auth_index=pa-1&expected_auth_indexes=%s&expected_auth_indexes=%s&expected_auth_indexes=%s",
			fixture.baseURL, providersEndpoint, conn.MembershipTokens[0], conn.MembershipTokens[1], conn.MembershipTokens[2])
		resp, body = doJSON(t, fixture.client, http.MethodDelete, deleteURL, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("delete with unindexed member membership_tokens = %d %s", resp.StatusCode, body)
		}
	})

	t.Run("openai_compat_connection_delete_single_key_replace_and_blank_stale_source_index", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.oaiProviders = []map[string]any{{
			"name":     "relay",
			"base-url": "https://relay.test/v1",
			"api-key-entries": []map[string]any{
				{"api-key": "rk-1", "auth-index": "oa-1"},
				{"api-key": "rk-2", "auth-index": "oa-2"},
			},
		}}
		fixture.state.mu.Unlock()

		// 1. Blank row with out-of-range source_index: 3 must return 409 instead of dropping key 1!
		resp, body := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true",
			`{"family":"openai-compatibility","expected_name":"relay","expected_auth_indexes":["oa-1","oa-2"],"name":"relay","base_url":"https://relay.test/v1","keys":[{"source_index":0,"api_key":""},{"source_index":3,"api_key":""}]}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("stale blank source_index status=%d body=%s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}

		// 2. Single api_key replacement in connection=true mode without expected_auth_indexes must return 409.
		resp, body = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true",
			`{"family":"openai-compatibility","expected_name":"relay","name":"relay","base_url":"https://relay.test/v1","api_key":"rk-replacement"}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("unconfirmed single api_key replace status=%d body=%s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}

		// 3. DELETE ?connection=true on openai-compatibility must enforce expected_auth_indexes and expected_name.
		resp, body = doJSON(t, fixture.client, http.MethodDelete, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true&expected_name=relay", "")
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("unconfirmed compat connection delete status=%d body=%s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		resp, body = doJSON(t, fixture.client, http.MethodDelete, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true&expected_name=relay&expected_auth_indexes=oa-1&expected_auth_indexes=oa-stale", "")
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("stale compat connection delete status=%d body=%s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		// Mismatching expected_auth_index must also be refused even when expected_name and expected_auth_indexes match.
		resp, body = doJSON(t, fixture.client, http.MethodDelete, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true&expected_name=relay&expected_auth_index=oa-wrong&expected_auth_indexes=oa-1&expected_auth_indexes=oa-2", "")
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("mismatched expected_auth_index compat delete status=%d body=%s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		resp, body = doJSON(t, fixture.client, http.MethodDelete, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true&expected_name=relay&expected_auth_index=oa-1&expected_auth_indexes=oa-1&expected_auth_indexes=oa-2", "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("confirmed compat connection delete status=%d body=%s", resp.StatusCode, body)
		}
	})
}

func TestGroupedConnectionsRound1SafetyRegressions(t *testing.T) {
	t.Parallel()
	t.Run("unindexed_native_membership_tokens_scoped_to_endpoint", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {
				{"name": "ep-a", "base-url": "https://a.example.test/v1", "keys": []any{map[string]any{"api-key": "sk-shared"}}},
				{"name": "ep-b", "base-url": "https://b.example.test/v1", "keys": []any{map[string]any{"api-key": "sk-shared"}}},
			},
		}
		fixture.state.codexProviders = []map[string]any{
			{"api-key": "sk-shared", "base-url": "https://a.example.test/v1"},
			{"api-key": "sk-shared", "base-url": "https://b.example.test/v1"},
		}
		fixture.state.mu.Unlock()

		resp, body := getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET connections = %d %s", resp.StatusCode, body)
		}
		var list ManagementProviderListResponseDTO
		if err := json.Unmarshal(body, &list); err != nil {
			t.Fatal(err)
		}
		var conns []ProviderItemDTO
		for _, item := range list.Providers {
			if item.Family == "codex" {
				conns = append(conns, item)
			}
		}
		if len(conns) != 2 || len(conns[0].MembershipTokens) != 1 || len(conns[1].MembershipTokens) != 1 {
			t.Fatalf("expected 2 unindexed codex connections with tokens, got %+v", conns)
		}
		tokA, tokB := conns[0].MembershipTokens[0], conns[1].MembershipTokens[0]
		if !strings.HasPrefix(tokA, "hmac:") || !strings.HasPrefix(tokB, "hmac:") || tokA == tokB {
			t.Fatalf("expected distinct endpoint-scoped hmac tokens, got %q vs %q", tokA, tokB)
		}

		// Delete connection 0 legitimately.
		resp, body = doJSON(t, fixture.client, http.MethodDelete,
			fmt.Sprintf("%s%s/codex-0?connection=true&expected_auth_indexes=%s", fixture.baseURL, providersEndpoint, tokA), "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("delete conn 0 = %d %s", resp.StatusCode, body)
		}
		// Ensure surviving conn 1 (now at codex-0) remains unindexed in runtime.
		fixture.state.mu.Lock()
		fixture.state.codexProviders[0]["auth-index"] = ""
		fixture.state.mu.Unlock()

		// A stale replay of conn 0's token against codex-0 (now conn 1 at ep-b) must return 409 provider_stale_identity.
		resp, body = doJSON(t, fixture.client, http.MethodDelete,
			fmt.Sprintf("%s%s/codex-0?connection=true&expected_auth_indexes=%s", fixture.baseURL, providersEndpoint, tokA), "")
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("cross-endpoint stale token delete = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
	})

	t.Run("unindexed_compat_duplicates_distinguished_by_proxy_and_refused_when_identical", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			openAICompatibilityFamily: {{
				"name":     "disabled-relay",
				"base-url": "https://relay.example.test/v1",
				"disabled": true,
				"keys": []any{
					map[string]any{"api-key": "sk-dup", "proxy-url": "http://proxy-a.test:8080"},
					map[string]any{"api-key": "sk-dup", "proxy-url": "http://proxy-b.test:8080"},
				},
			}},
		}
		fixture.state.oaiProviders = []map[string]any{{
			"name":     "disabled-relay",
			"base-url": "https://relay.example.test/v1",
			"disabled": true,
			"api-key-entries": []map[string]any{
				{"api-key": "sk-dup", "proxy-url": "http://proxy-a.test:8080"},
				{"api-key": "sk-dup", "proxy-url": "http://proxy-b.test:8080"},
			},
		}}
		fixture.state.mu.Unlock()

		resp, body := getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET connections = %d %s", resp.StatusCode, body)
		}
		var list ManagementProviderListResponseDTO
		if err := json.Unmarshal(body, &list); err != nil {
			t.Fatal(err)
		}
		var conn ProviderItemDTO
		for _, item := range list.Providers {
			if item.ID == "openai-compat-0" {
				conn = item
			}
		}
		if len(conn.MembershipTokens) != 2 || conn.MembershipTokens[0] == conn.MembershipTokens[1] {
			t.Fatalf("expected distinct proxy-scoped tokens, got %v", conn.MembershipTokens)
		}

		// Simulate another session swapping the two proxy entries.
		fixture.state.mu.Lock()
		fixture.state.storedGroups[openAICompatibilityFamily][0]["keys"] = []any{
			map[string]any{"api-key": "sk-dup", "proxy-url": "http://proxy-b.test:8080"},
			map[string]any{"api-key": "sk-dup", "proxy-url": "http://proxy-a.test:8080"},
		}
		fixture.state.oaiProviders[0]["api-key-entries"] = []map[string]any{
			{"api-key": "sk-dup", "proxy-url": "http://proxy-b.test:8080"},
			{"api-key": "sk-dup", "proxy-url": "http://proxy-a.test:8080"},
		}
		fixture.state.mu.Unlock()

		tokensJSON, _ := json.Marshal(conn.MembershipTokens)
		resp, body = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true",
			fmt.Sprintf(`{"family":"openai-compatibility","expected_name":"disabled-relay","expected_auth_indexes":%s,"name":"disabled-relay","base_url":"https://relay.example.test/v1","disabled":true,"keys":[{"source_index":0,"api_key":"","proxy_url":"http://proxy-a.test:8080"}]}`, tokensJSON))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("swapped unindexed proxy edit = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}

		// Indistinguishable identical unindexed duplicates must be refused for destructive edits.
		fixture.state.mu.Lock()
		fixture.state.storedGroups[openAICompatibilityFamily][0]["keys"] = []any{
			map[string]any{"api-key": "sk-dup"},
			map[string]any{"api-key": "sk-dup"},
		}
		fixture.state.oaiProviders[0]["api-key-entries"] = []map[string]any{
			{"api-key": "sk-dup"},
			{"api-key": "sk-dup"},
		}
		fixture.state.mu.Unlock()

		resp, body = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET indistinguishable duplicates = %d %s", resp.StatusCode, body)
		}
		if err := json.Unmarshal(body, &list); err != nil {
			t.Fatal(err)
		}
		for _, item := range list.Providers {
			if item.ID == "openai-compat-0" {
				conn = item
			}
		}
		dupTokensJSON, _ := json.Marshal(conn.MembershipTokens)
		resp, body = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true",
			fmt.Sprintf(`{"family":"openai-compatibility","expected_name":"disabled-relay","expected_auth_indexes":%s,"name":"disabled-relay","base_url":"https://relay.example.test/v1","disabled":true,"keys":[{"source_index":0,"api_key":""}]}`, dupTokensJSON))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("indistinguishable duplicate destructive edit = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
	})

	t.Run("implicit_gemini_group_settings_save_allows_distinct_relay_twin_and_conflicts_official", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"gemini": {
				{"name": "gem-official", "keys": []any{map[string]any{"api-key": "sk-gem-shared"}}},
				{"name": "gem-relay", "base-url": "https://relay.test/v1", "keys": []any{map[string]any{"api-key": "sk-gem-shared"}}},
			},
		}
		fixture.state.geminiProviders = []map[string]any{
			{"api-key": "sk-gem-shared", "auth-index": "ga-1", "base-url": "https://generativelanguage.googleapis.com"},
			{"api-key": "sk-gem-shared", "auth-index": "ga-2", "base-url": "https://relay.test/v1"},
		}
		fixture.state.mu.Unlock()

		// Settings-only save of implicit Gemini group must succeed despite sibling relay group using same key.
		resp, body := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/gemini-0?connection=true",
			`{"family":"gemini","name":"Gemini Official","base_url":"https://generativelanguage.googleapis.com","priority":5,"expected_auth_index":"ga-1","expected_auth_indexes":["ga-1"]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("implicit Gemini save with distinct relay sibling = %d %s", resp.StatusCode, body)
		}
		// Creating a new group with explicit official URL and the same key must still conflict (409 provider_credential_exists).
		resp, body = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint,
			`{"family":"gemini","name":"Dup Official","base_url":"https://generativelanguage.googleapis.com/","keys":[{"api_key":"sk-gem-shared"}]}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerCredentialExistsCode) {
			t.Fatalf("explicit official duplicate create = %d %s, want 409 %s", resp.StatusCode, body, providerCredentialExistsCode)
		}
	})

	t.Run("shrink_update_waits_for_runtime_shift_and_commits_immediately_when_fresh", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {
				{"name": "grp-1", "base-url": "https://a.test/v1", "keys": []any{map[string]any{"api-key": "k-a"}, map[string]any{"api-key": "k-b"}}},
				{"name": "grp-2", "base-url": "https://c.test/v1", "keys": []any{map[string]any{"api-key": "k-c"}}},
			},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
			{"api-key": "k-a", "auth-index": "ca-1"},
			{"api-key": "k-b", "auth-index": "cb-2"},
			{"api-key": "k-c", "auth-index": "cc-3"},
		})
		fixture.state.mu.Unlock()
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderIcons, `{"codex-0":"OpenAI","codex-2":"Anthropic"}`); err != nil {
			t.Fatal(err)
		}

		// Simulate CPA persisting shrink [a,b]->[a] while runtime still lags [a,b,c].
		nextSpec := pendingRemapKeySpec{
			KeyFingerprint:      providerKeyFingerprint(fixture.handler.cipher, "codex", "", "k-c"),
			EndpointFingerprint: providerEndpointFingerprint(fixture.handler.cipher, management.ConfigFamilyCodex, "https://c.test/v1"),
		}
		fixture.handler.recordPendingConnectionRemap(ctx, pendingConnectionRemap{
			Kind:            pendingRemapUpdate,
			TargetFamily:    "codex",
			ExpectedIndex:   0,
			OldSize:         2,
			ExpectedNextKey: &nextSpec,
			ExpectedKeys:    buildPendingRemapKeysForNative(fixture.handler.cipher, management.ConfigFamilyCodex, []management.ConfigAPIKey{{APIKey: "k-a", BaseURL: "https://a.test/v1"}}),
			Positions:       map[int]int{0: 0},
			Edit:            persistedMetadataEdit{Name: "Shrunk"},
		})

		// V8 readback still lags at [[a,b],[c]]: must NOT shift c's icon onto b's slot!
		resp, body := getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET while readback lags shrink = %d %s", resp.StatusCode, body)
		}
		if !fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("shrink remap committed prematurely while removed key b still occupied slot 1")
		}
		gotIcons, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderIcons)
		if gotIcons["codex-2"] != "Anthropic" || gotIcons["codex-1"] != "" {
			t.Fatalf("neighbor icon shifted prematurely while readback lagged: %#v", gotIcons)
		}

		// Once v8 readback settles to [[a],[c]], reconciliation shifts c's icon to codex-1 and drains remap.
		fixture.state.mu.Lock()
		fixture.state.storedGroups["codex"][0]["keys"] = []any{map[string]any{"api-key": "k-a"}}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], fixture.state.codexProviders)
		fixture.state.mu.Unlock()

		resp, body = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET after readback settled = %d %s", resp.StatusCode, body)
		}
		if fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("shrink remap did not drain after v8 readback settled to [a,c]")
		}
		gotIcons, _ = fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderIcons)
		if gotIcons["codex-0"] != "OpenAI" || gotIcons["codex-1"] != "Anthropic" || gotIcons["codex-2"] != "" {
			t.Fatalf("neighbor icon after verified shrink = %#v", gotIcons)
		}
	})

	t.Run("grouped_create_rejects_adjacent_singleton_groups", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {
				{"name": "solo-1", "base-url": "https://pair.test/v1", "keys": []any{map[string]any{"api-key": "sk-p1"}}},
				{"name": "solo-2", "base-url": "https://pair.test/v1", "keys": []any{map[string]any{"api-key": "sk-p2"}}},
			},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], nil)
		fixture.state.mu.Unlock()

		fixture.handler.recordPendingConnectionRemap(ctx, pendingConnectionRemap{
			Kind:         pendingRemapCreate,
			TargetFamily: "codex",
			ExpectedKeys: buildPendingRemapKeysForNative(fixture.handler.cipher, management.ConfigFamilyCodex, []management.ConfigAPIKey{
				{APIKey: "sk-p1", BaseURL: "https://pair.test/v1"},
				{APIKey: "sk-p2", BaseURL: "https://pair.test/v1"},
			}),
			Edit: persistedMetadataEdit{Name: "Single Group"},
		})

		_, _ = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if !fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("grouped create reconciliation accepted two adjacent singleton groups as one 2-key group")
		}
	})

	t.Run("write_ahead_intent_pre_patch_failure_post_readback_sqlite_failure_and_refused_discard", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {
				{"name": "grp-1", "base-url": "https://a.test/v1", "keys": []any{map[string]any{"api-key": "k-a"}}},
				{"name": "grp-2", "base-url": "https://b.test/v1", "keys": []any{map[string]any{"api-key": "k-b"}}},
			},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
			{"api-key": "k-a", "auth-index": "ca-1"},
			{"api-key": "k-b", "auth-index": "cb-2"},
		})
		fixture.state.mu.Unlock()
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderIcons, `{"codex-0":"OpenAI","codex-1":"Anthropic"}`); err != nil {
			t.Fatal(err)
		}

		// 1. Pre-PATCH SQLite write failure aborts BEFORE CPA is touched.
		if _, err := fixture.handler.repo.SQL().Exec(`CREATE TRIGGER block_prefs_insert BEFORE INSERT ON ui_preferences BEGIN SELECT RAISE(ABORT, 'blocked'); END; CREATE TRIGGER block_prefs_update BEFORE UPDATE ON ui_preferences BEGIN SELECT RAISE(ABORT, 'blocked'); END;`); err != nil {
			t.Fatal(err)
		}
		resp, body := doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint,
			`{"family":"codex","name":"Blocked","base_url":"https://new.test/v1","keys":[{"api_key":"k-new"}]}`)
		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("pre-PATCH sqlite failure status = %d %s, want 500", resp.StatusCode, body)
		}
		fixture.state.mu.Lock()
		putsBefore := fixture.state.putCount
		fixture.state.mu.Unlock()
		if putsBefore != 0 {
			t.Fatalf("CPA was mutated despite pre-PATCH SQLite failure: putCount=%d", putsBefore)
		}
		if _, err := fixture.handler.repo.SQL().Exec(`DROP TRIGGER block_prefs_insert; DROP TRIGGER block_prefs_update;`); err != nil {
			t.Fatal(err)
		}

		// 2. Post-readback SQLite failure during grouped resize retains durable intent in SQLite + RAM and recovers later.
		triggered := false
		fixture.handler.beforeProviderNamesSave = func() {
			if triggered {
				return
			}
			triggered = true
			_, _ = fixture.handler.repo.SQL().Exec(`CREATE TRIGGER block_prefs_insert BEFORE INSERT ON ui_preferences BEGIN SELECT RAISE(ABORT, 'post-readback failure'); END; CREATE TRIGGER block_prefs_update BEFORE UPDATE ON ui_preferences BEGIN SELECT RAISE(ABORT, 'post-readback failure'); END;`)
		}
		resp, body = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"codex","name":"Expanded","base_url":"https://a.test/v1","expected_auth_index":"ca-1","expected_auth_indexes":["ca-1"],"keys":[{"source_index":0,"api_key":""},{"api_key":"k-a2"}]}`)
		fixture.handler.beforeProviderNamesSave = nil
		if resp.StatusCode != http.StatusInternalServerError || !strings.Contains(string(body), providerPartialCommitCode) {
			t.Fatalf("post-readback sqlite failure status = %d %s, want 500 %s", resp.StatusCode, body, providerPartialCommitCode)
		}
		if !fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("pending remap was lost after post-readback SQLite failure")
		}
		// Unblock SQLite and verify recovery on next GET commits remapped icons and clears intent.
		if _, err := fixture.handler.repo.SQL().Exec(`DROP TRIGGER block_prefs_insert; DROP TRIGGER block_prefs_update;`); err != nil {
			t.Fatal(err)
		}
		resp, body = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("recovery GET = %d %s", resp.StatusCode, body)
		}
		if fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("pending remap did not clear after recovery")
		}
		gotIcons, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderIcons)
		gotNames, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderNames)
		if gotIcons["codex-0"] != "OpenAI" || gotIcons["codex-2"] != "Anthropic" || gotNames["codex-0"] != "Expanded" || gotNames["codex-1"] != "Expanded" {
			t.Fatalf("recovered metadata mismatch: icons=%#v names=%#v", gotIcons, gotNames)
		}

		// 3. Interrupted uncommitted intent (Committed=false) past its in-flight TTL
		//    whose change never landed in CPA is discarded cleanly without mutating overlays.
		refusedIntent := pendingConnectionRemap{
			ID:                     "refused-prepared-1",
			Kind:                   pendingRemapUpdate,
			Committed:              false,
			PreparedAtUnixMS:       fixture.handler.now().UnixMilli() - pendingPreparedInFlightTTL.Milliseconds() - 1000,
			BeforeGroupFingerprint: "hmac:before-fake",
			AfterGroupFingerprint:  "hmac:after-never-written",
			TargetFamily:           "codex",
			ExpectedIndex:          0,
			OldSize:                2,
			ExpectedKeys:           buildPendingRemapKeysForNative(fixture.handler.cipher, management.ConfigFamilyCodex, []management.ConfigAPIKey{{APIKey: "k-never", BaseURL: "https://a.test/v1"}}),
			Positions:              map[int]int{},
			Edit:                   persistedMetadataEdit{Name: "Should Not Apply"},
		}
		if err := fixture.handler.preparePendingConnectionRemap(ctx, &refusedIntent); err != nil {
			t.Fatal(err)
		}
		resp, body = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET after refused prepared intent = %d %s", resp.StatusCode, body)
		}
		if fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("expired uncommitted intent was not discarded on recovery")
		}
		gotNames, _ = fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderNames)
		if gotNames["codex-0"] != "Expanded" {
			t.Fatalf("refused intent mutated overlays: %#v", gotNames)
		}
	})

	t.Run("group_base_url_projected_over_key0_override_and_preserves_implicit_default", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {{
				"name":     "explicit-grp",
				"base-url": "https://group-default.test/v1",
				"keys": []any{
					map[string]any{"api-key": "ck-1", "base-url": "https://key0-override.test/v1"},
					map[string]any{"api-key": "ck-2"},
				},
			}},
			"gemini": {{
				"name": "implicit-grp",
				"keys": []any{
					map[string]any{"api-key": "gk-1", "base-url": "https://key0-gem-relay.test/v1"},
					map[string]any{"api-key": "gk-2"},
				},
			}},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
			{"api-key": "ck-1", "auth-index": "ca-1"},
			{"api-key": "ck-2", "auth-index": "ca-2"},
		})
		fixture.state.geminiProviders = []map[string]any{
			{"api-key": "gk-1", "auth-index": "ga-1", "base-url": "https://key0-gem-relay.test/v1"},
			{"api-key": "gk-2", "auth-index": "ga-2", "base-url": "https://generativelanguage.googleapis.com"},
		}
		fixture.state.mu.Unlock()

		resp, body := getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET connections = %d %s", resp.StatusCode, body)
		}
		var list ManagementProviderListResponseDTO
		if err := json.Unmarshal(body, &list); err != nil {
			t.Fatal(err)
		}
		byID := make(map[string]ProviderItemDTO, len(list.Providers))
		for _, item := range list.Providers {
			byID[item.ID] = item
		}
		if byID["codex-0"].BaseURL != "https://group-default.test/v1" {
			t.Fatalf("codex-0 BaseURL = %q, want group default https://group-default.test/v1", byID["codex-0"].BaseURL)
		}
		if byID["gemini-0"].BaseURL != "https://generativelanguage.googleapis.com" {
			t.Fatalf("gemini-0 BaseURL = %q, want implicit official endpoint", byID["gemini-0"].BaseURL)
		}

		// Saving an unrelated field on gemini-0 must preserve the group's implicit default and key 0's override.
		resp, body = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/gemini-0?connection=true",
			`{"family":"gemini","name":"Gemini Implicit","base_url":"https://generativelanguage.googleapis.com","priority":3,"expected_auth_index":"ga-1","expected_auth_indexes":["ga-1","ga-2"]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("gemini unrelated save = %d %s", resp.StatusCode, body)
		}
		fixture.state.mu.Lock()
		gemGroup := fixture.state.storedGroups["gemini"][0]
		gemKey0 := gemGroup["keys"].([]any)[0].(map[string]any)
		fixture.state.mu.Unlock()
		if _, hasGroupURL := gemGroup["base-url"]; hasGroupURL {
			t.Fatalf("implicit Gemini group gained explicit base-url: %#v", gemGroup["base-url"])
		}
		if gemKey0["base-url"] != "https://key0-gem-relay.test/v1" {
			t.Fatalf("key 0 base-url override lost: %#v", gemKey0["base-url"])
		}
	})

	t.Run("compat_single_api_key_save_preserves_pin_for_unchanged_key_and_clears_for_new_key", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.oaiProviders = []map[string]any{{
			"name":     "ds-single",
			"base-url": "https://api.deepseek.com/v1",
			"api-key-entries": []map[string]any{
				{"api-key": "sk-unchanged", "auth-index": "oa-1"},
			},
		}}
		fixture.state.mu.Unlock()
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderBalancePins, `{"openai-compat-0":"0"}`); err != nil {
			t.Fatal(err)
		}

		// Save with single api_key unchanged -> pin "0" preserved.
		resp, body := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true",
			`{"family":"openai-compatibility","expected_name":"ds-single","expected_auth_indexes":["oa-1"],"name":"ds-single","base_url":"https://api.deepseek.com/v1","api_key":"sk-unchanged"}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("single api_key unchanged save = %d %s", resp.StatusCode, body)
		}
		pins, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderBalancePins)
		if pins["openai-compat-0"] != "0" {
			t.Fatalf("pin dropped on unchanged single api_key save: %#v", pins)
		}

		// Save with genuinely new single api_key -> pin cleared.
		resp, body = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true",
			`{"family":"openai-compatibility","expected_name":"ds-single","expected_auth_indexes":["oa-1"],"name":"ds-single","base_url":"https://api.deepseek.com/v1","api_key":"sk-brand-new"}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("single api_key rotated save = %d %s", resp.StatusCode, body)
		}
		pins, _ = fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderBalancePins)
		if pins["openai-compat-0"] != "" {
			t.Fatalf("pin was not cleared for genuinely new api_key: %#v", pins)
		}
	})

	t.Run("positional_overlay_put_refuses_stale_body_after_reconciliation_shifts_positions", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {
				{"name": "grp-1", "base-url": "https://a.test/v1", "keys": []any{map[string]any{"api-key": "k-1"}, map[string]any{"api-key": "k-2"}}},
				{"name": "grp-2", "base-url": "https://b.test/v1", "keys": []any{map[string]any{"api-key": "k-neighbor"}}},
			},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], nil)
		fixture.state.mu.Unlock()
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderIcons, `{"codex-0":"OpenAI","codex-1":"Anthropic"}`); err != nil {
			t.Fatal(err)
		}
		fixture.handler.recordPendingConnectionRemap(ctx, pendingConnectionRemap{
			Kind:          pendingRemapUpdate,
			TargetFamily:  "codex",
			ExpectedIndex: 0,
			OldSize:       1,
			ExpectedKeys: buildPendingRemapKeysForNative(fixture.handler.cipher, management.ConfigFamilyCodex, []management.ConfigAPIKey{
				{APIKey: "k-1", BaseURL: "https://a.test/v1"},
				{APIKey: "k-2", BaseURL: "https://a.test/v1"},
			}),
			Positions: map[int]int{0: 0},
		})

		// Caller submits pre-reconciliation icon map with neighbor still at codex-1:
		// reconciliation moves Anthropic -> codex-2 and MUST reject the stale PUT with 409!
		resp, body := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+"/omc/api/v1/preferences/provider_icons",
			`{"codex-0":"Google","codex-1":"Anthropic"}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("stale icon PUT after reconciliation = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		gotIcons, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderIcons)
		if gotIcons["codex-0"] != "OpenAI" || gotIcons["codex-2"] != "Anthropic" || gotIcons["codex-1"] != "" {
			t.Fatalf("stale icon PUT overwrote reconciled map: %#v", gotIcons)
		}

		// Subsequent PUT using the reloaded positions succeeds.
		resp, body = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+"/omc/api/v1/preferences/provider_icons",
			`{"codex-0":"Google","codex-2":"Anthropic"}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("reloaded icon PUT = %d %s", resp.StatusCode, body)
		}
	})
}

func TestGroupedConnectionsRound2HardeningRegressions(t *testing.T) {
	t.Parallel()
	t.Run("compat_grouped_key_reorder_recovers_pin_after_sqlite_failure", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			openAICompatibilityFamily: {{
				"name":     "ds-compat",
				"base-url": "https://api.deepseek.com/v1",
				"keys": []any{
					map[string]any{"api-key": "sk-a"},
					map[string]any{"api-key": "sk-b"},
				},
			}},
		}
		fixture.state.oaiProviders = flattenGroups(openAICompatibilityFamily, fixture.state.storedGroups[openAICompatibilityFamily], []map[string]any{
			{"api-key-entries": []map[string]any{{"api-key": "sk-a", "auth-index": "oa-a"}, {"api-key": "sk-b", "auth-index": "oa-b"}}},
		})
		fixture.state.mu.Unlock()
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderBalancePins, `{"openai-compat-0":"1"}`); err != nil {
			t.Fatal(err)
		}

		// Fail SQLite right after CPA accepts the [A,B]->[B,A] reorder and readback succeeds.
		triggered := false
		fixture.handler.beforeProviderNamesSave = func() {
			if triggered {
				return
			}
			triggered = true
			_, _ = fixture.handler.repo.SQL().Exec(`CREATE TRIGGER block_compat_prefs_ins BEFORE INSERT ON ui_preferences BEGIN SELECT RAISE(ABORT, 'compat sqlite fail'); END; CREATE TRIGGER block_compat_prefs_upd BEFORE UPDATE ON ui_preferences BEGIN SELECT RAISE(ABORT, 'compat sqlite fail'); END;`)
		}
		resp, body := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true",
			`{"family":"openai-compatibility","expected_name":"ds-compat","expected_auth_indexes":["oa-a","oa-b"],"name":"ds-compat","base_url":"https://api.deepseek.com/v1","keys":[{"source_index":1,"api_key":""},{"source_index":0,"api_key":""}]}`)
		fixture.handler.beforeProviderNamesSave = nil
		if resp.StatusCode != http.StatusInternalServerError || !strings.Contains(string(body), providerPartialCommitCode) {
			t.Fatalf("compat reorder sqlite failure = %d %s, want 500 %s", resp.StatusCode, body, providerPartialCommitCode)
		}
		if !fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("compat reorder did not retain durable pending remap after SQLite failure")
		}

		// Once SQLite recovers, reload reconciles and moves pin from 1 (old B) -> 0 (new B).
		if _, err := fixture.handler.repo.SQL().Exec(`DROP TRIGGER block_compat_prefs_ins; DROP TRIGGER block_compat_prefs_upd;`); err != nil {
			t.Fatal(err)
		}
		resp, body = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("recovery GET = %d %s", resp.StatusCode, body)
		}
		if fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("compat reorder pending remap did not drain after recovery")
		}
		pins, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderBalancePins)
		if pins["openai-compat-0"] != "0" {
			t.Fatalf("pin after compat reorder recovery = %#v, want 0", pins)
		}
	})

	t.Run("grouped_delete_retains_durable_intent_and_recovers_shift_after_sqlite_failure", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {
				{"name": "del-grp", "base-url": "https://a.test/v1", "keys": []any{map[string]any{"api-key": "k-a1"}, map[string]any{"api-key": "k-a2"}}},
				{"name": "keep-grp", "base-url": "https://b.test/v1", "keys": []any{map[string]any{"api-key": "k-b"}}},
			},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
			{"api-key": "k-a1", "auth-index": "ca-1"},
			{"api-key": "k-a2", "auth-index": "ca-2"},
			{"api-key": "k-b", "auth-index": "cb-1"},
		})
		fixture.state.mu.Unlock()
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderIcons, `{"codex-0":"OldA","codex-2":"KeepB"}`); err != nil {
			t.Fatal(err)
		}

		// Inject a SQLite failure on the post-delete icon shift while allowing the
		// write-ahead intent itself to persist before PATCH.
		if _, err := fixture.handler.repo.SQL().Exec(`
			CREATE TRIGGER fail_delete_icon_shift
			BEFORE INSERT ON ui_preferences
			WHEN NEW.pref_key = 'provider_icons'
			BEGIN
				SELECT RAISE(ABORT, 'delete shift sqlite fail');
			END;
			CREATE TRIGGER fail_delete_icon_shift_upd
			BEFORE UPDATE ON ui_preferences
			WHEN NEW.pref_key = 'provider_icons'
			BEGIN
				SELECT RAISE(ABORT, 'delete shift sqlite fail');
			END;
		`); err != nil {
			t.Fatal(err)
		}
		resp, body := doJSON(t, fixture.client, http.MethodDelete,
			fixture.baseURL+providersEndpoint+"/codex-0?connection=true&expected_auth_index=ca-1&expected_auth_indexes=ca-1&expected_auth_indexes=ca-2", "")
		if resp.StatusCode != http.StatusInternalServerError || !strings.Contains(string(body), providerPartialCommitCode) {
			t.Fatalf("grouped DELETE with SQLite failure = %d %s, want 500 %s", resp.StatusCode, body, providerPartialCommitCode)
		}
		if _, err := fixture.handler.repo.SQL().Exec(`DROP TRIGGER fail_delete_icon_shift; DROP TRIGGER fail_delete_icon_shift_upd;`); err != nil {
			t.Fatal(err)
		}

		// Simulate process restart: clear in-memory queue and reload the durable
		// delete intent from SQLite, then verify recovery shifts KeepB -> codex-0!
		fixture.handler.pendingRemapMu.Lock()
		fixture.handler.pendingRemaps = nil
		fixture.handler.pendingRemapsLoaded = false
		fixture.handler.bootID = "restarted-delete-boot"
		fixture.handler.pendingRemapMu.Unlock()
		fixture.handler.loadPendingConnectionRemapsOnStartup()
		if !fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("restarted handler lost durable delete recovery intent")
		}
		resp, body = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("recovery GET after restart = %d %s", resp.StatusCode, body)
		}
		if fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("delete remap did not clear after restart recovery")
		}
		icons, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderIcons)
		if icons["codex-0"] != "KeepB" || icons["codex-2"] != "" {
			t.Fatalf("icons after delete recovery = %#v, want codex-0=KeepB", icons)
		}
	})

	t.Run("layout_revision_rejects_stale_icon_put_even_after_resize_clears_intent", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {
				{"name": "grp-a", "base-url": "https://a.test/v1", "keys": []any{map[string]any{"api-key": "k-a"}}},
				{"name": "grp-b", "base-url": "https://b.test/v1", "keys": []any{map[string]any{"api-key": "k-b"}}},
			},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
			{"api-key": "k-a", "auth-index": "ca-1"},
			{"api-key": "k-b", "auth-index": "cb-1"},
		})
		fixture.state.mu.Unlock()
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderIcons, `{"codex-0":"OpenAI","codex-1":"Anthropic"}`); err != nil {
			t.Fatal(err)
		}

		// Client reads preferences before resize and captures X-OMC-Provider-Layout-Revision.
		prefResp, _ := getJSON(t, fixture.client, fixture.baseURL+"/omc/api/v1/preferences")
		initialRev := prefResp.Header.Get(providerLayoutRevisionHeader)
		if initialRev == "" {
			t.Fatalf("missing %s header on GET /preferences", providerLayoutRevisionHeader)
		}

		// Resize completes and clears its own intent completely (no pending remaps remain!), shifting Anthropic -> codex-2.
		resp, body := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"codex","name":"Resized","base_url":"https://a.test/v1","expected_auth_index":"ca-1","expected_auth_indexes":["ca-1"],"keys":[{"source_index":0,"api_key":""},{"api_key":"k-a2"}]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("resize = %d %s", resp.StatusCode, body)
		}
		if fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("expected zero pending remaps after clean resize")
		}

		// Stale icon PUT carrying the pre-resize layout revision must STILL be rejected with 409 provider_stale_identity!
		resp, body = doJSON(t, fixture.client, http.MethodPut,
			fixture.baseURL+"/omc/api/v1/preferences/provider_icons?expected_layout_revision="+initialRev,
			`{"codex-0":"Google","codex-1":"Anthropic"}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("stale layout-revision icon PUT = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		icons, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderIcons)
		if icons["codex-2"] != "Anthropic" || icons["codex-1"] != "" {
			t.Fatalf("stale icon PUT clobbered shifted neighbor icon: %#v", icons)
		}

		// Reload preferences -> fresh layout revision succeeds!
		prefResp, _ = getJSON(t, fixture.client, fixture.baseURL+"/omc/api/v1/preferences")
		freshRev := prefResp.Header.Get(providerLayoutRevisionHeader)
		if freshRev == initialRev {
			t.Fatalf("layout revision did not advance after resize: still %q", freshRev)
		}
		resp, body = doJSON(t, fixture.client, http.MethodPut,
			fixture.baseURL+"/omc/api/v1/preferences/provider_icons?expected_layout_revision="+freshRev,
			`{"codex-0":"Google","codex-2":"Anthropic"}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("fresh layout-revision icon PUT = %d %s", resp.StatusCode, body)
		}
	})

	t.Run("gemini_relay_to_implicit_official_readback_checks_effective_endpoint", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		// V8 readback still lags on the old relay endpoint instead of implicit official Gemini!
		fixture.state.storedGroups = map[string][]map[string]any{
			"gemini": {{
				"name":     "gem-grp",
				"base-url": "https://old-relay.example.test/v1",
				"keys":     []any{map[string]any{"api-key": "gk-1", "auth_index": "ga-1"}},
			}},
		}
		fixture.state.geminiProviders = []map[string]any{
			{"api-key": "gk-1", "auth-index": "ga-1", "base-url": "https://old-relay.example.test/v1"},
		}
		fixture.state.mu.Unlock()

		fixture.handler.recordPendingConnectionRemap(ctx, pendingConnectionRemap{
			Kind:          pendingRemapUpdate,
			TargetFamily:  "gemini",
			ExpectedIndex: 0,
			OldSize:       1,
			WasTailGroup:  true,
			ExpectedKeys:  buildPendingRemapKeysForNative(fixture.handler.cipher, management.ConfigFamilyGemini, []management.ConfigAPIKey{{APIKey: "gk-1", BaseURL: ""}}),
			Positions:     map[int]int{0: 0},
			Edit:          persistedMetadataEdit{Name: "Official Now"},
		})

		_, _ = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if !fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("Gemini readback accepted stale relay endpoint as implicit official endpoint")
		}

		// Once v8 readback clears base-url (implicit official Gemini URL), reconciliation commits!
		fixture.state.mu.Lock()
		delete(fixture.state.storedGroups["gemini"][0], "base-url")
		fixture.state.geminiProviders[0]["base-url"] = "https://generativelanguage.googleapis.com"
		fixture.state.mu.Unlock()
		_, _ = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("Gemini readback stayed pending after v8 readback cleared to implicit official endpoint")
		}
	})

	t.Run("incomplete_unrelated_neighbor_group_does_not_wedge_updates", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		// Group 0 is [A]; Group 1 is [B, B] with CPA omitting duplicate B in runtime (so Group 1 is incomplete!).
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {
				{"name": "grp-a", "base-url": "https://a.test/v1", "keys": []any{map[string]any{"api-key": "k-a"}}},
				{"name": "grp-dup-b", "base-url": "https://b.test/v1", "keys": []any{map[string]any{"api-key": "k-b"}, map[string]any{"api-key": "k-b"}}},
			},
		}
		fixture.state.codexProviders = []map[string]any{
			{"api-key": "k-a", "auth-index": "ca-1", "base-url": "https://a.test/v1"},
			{"api-key": "k-b", "auth-index": "cb-1", "base-url": "https://b.test/v1"},
		}
		fixture.state.mu.Unlock()

		// Preserve CPA's duplicate-omission runtime shape AFTER PATCH so readback
		// actually observes the incomplete unrelated neighbor [B] (1 runtime row for 2 stored keys).
		fixture.state.mu.Lock()
		fixture.state.onGroupWrite = func(family string) {
			if family == "codex" && len(fixture.state.codexProviders) == 3 {
				fixture.state.codexProviders = fixture.state.codexProviders[:2]
			}
		}
		fixture.state.mu.Unlock()

		resp, body := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"codex","name":"Edited A","base_url":"https://a.test/v1","priority":2,"expected_auth_index":"ca-1","expected_auth_indexes":["ca-1"]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("update with incomplete unrelated neighbor = %d %s", resp.StatusCode, body)
		}
		fixture.state.mu.Lock()
		runtimeLen := len(fixture.state.codexProviders)
		neighborKeys, _ := fixture.state.storedGroups["codex"][1]["keys"].([]any)
		fixture.state.mu.Unlock()
		if runtimeLen != 2 || len(neighborKeys) != 2 {
			t.Fatalf("expected post-write incomplete neighbor preserved: runtimeLen=%d storedNeighborKeys=%d", runtimeLen, len(neighborKeys))
		}
		names, _ := fixture.handler.loadStringPreference(context.Background(), repository.PreferenceProviderNames)
		if names["codex-0"] != "Edited A" {
			t.Fatalf("metadata name not saved on codex-0: %#v", names)
		}
	})

	t.Run("uncommitted_update_intent_is_kept_while_if_match_patch_can_still_land", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {
				{"name": "grp-a", "base-url": "https://a.test/v1", "keys": []any{map[string]any{"api-key": "k-a"}}},
				{"name": "grp-b", "base-url": "https://b.test/v1", "keys": []any{map[string]any{"api-key": "k-b"}}},
			},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], nil)
		fixture.state.mu.Unlock()
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderIcons, `{"codex-0":"IconA","codex-1":"IconB"}`); err != nil {
			t.Fatal(err)
		}
		nextSpec := pendingRemapKeySpec{
			KeyFingerprint:      providerKeyFingerprint(fixture.handler.cipher, "codex", "", "k-b"),
			EndpointFingerprint: providerEndpointFingerprint(fixture.handler.cipher, management.ConfigFamilyCodex, "https://b.test/v1"),
		}
		beforeGroup := management.StoredConfigKeyGroupFromMap(fixture.state.storedGroups["codex"][0])
		afterGroup := management.StoredConfigKeyGroup{
			RawGroup: map[string]any{"base-url": "https://a.test/v1"},
			RawKeys:  []map[string]any{{"api-key": "k-a"}, {"api-key": "k-a2"}},
		}
		inFlightIntent := pendingConnectionRemap{
			ID:                     "inflight-update-1",
			Kind:                   pendingRemapUpdate,
			Committed:              false,
			BaseConfigVersion:      "v1",
			BeforeGroupFingerprint: storedConfigKeyGroupFingerprint(fixture.handler.cipher, beforeGroup),
			AfterGroupFingerprint:  storedConfigKeyGroupFingerprint(fixture.handler.cipher, afterGroup),
			TargetFamily:           "codex",
			ExpectedIndex:          0,
			OldSize:                1,
			ExpectedNextKey:        &nextSpec,
			ExpectedKeys: buildPendingRemapKeysForNative(fixture.handler.cipher, management.ConfigFamilyCodex, []management.ConfigAPIKey{
				{APIKey: "k-a", BaseURL: "https://a.test/v1"},
				{APIKey: "k-a2", BaseURL: "https://a.test/v1"},
			}),
			Positions: map[int]int{0: 0},
		}
		if err := fixture.handler.preparePendingConnectionRemap(ctx, &inFlightIntent); err != nil {
			t.Fatal(err)
		}

		// 1. Old-group read within the live in-flight window MUST keep the intent pending
		//    (even if BaseConfigVersion differs from current YAML bytes, since a restore could recreate it)!
		_, _ = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if !fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("uncommitted update intent was prematurely discarded while its in-flight PATCH could still land")
		}

		// 2. Now the delayed PATCH lands! Next GET sees AfterGroupFingerprint + runtime and shifts IconB -> codex-2!
		fixture.state.mu.Lock()
		fixture.state.storedGroups["codex"][0]["keys"] = []any{map[string]any{"api-key": "k-a"}, map[string]any{"api-key": "k-a2"}}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], fixture.state.codexProviders)
		fixture.state.mu.Unlock()
		_, _ = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("delayed uncommitted update intent did not apply after PATCH landed")
		}
		icons, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderIcons)
		if icons["codex-2"] != "IconB" || icons["codex-1"] != "" {
			t.Fatalf("delayed PATCH did not shift neighbor icon: %#v", icons)
		}
	})

	t.Run("codex_per_key_only_endpoints_allow_settings_save_and_ordinary_list_sanitizes_group_url", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {
				{
					"name": "per-key-only",
					"keys": []any{
						map[string]any{"api-key": "ck-1", "base-url": "https://k1.example.test/v1"},
						map[string]any{"api-key": "ck-2", "base-url": "https://k2.example.test/v1"},
					},
				},
				{
					"name":     "secret-group-url",
					"base-url": "https://user:secretpass@secret.example.test/v1?token=topsecret",
					"keys": []any{
						map[string]any{"api-key": "ck-3", "base-url": "https://clean-key0.example.test/v1"},
						map[string]any{"api-key": "ck-4"},
					},
				},
			},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
			{"api-key": "ck-1", "auth-index": "ca-1"},
			{"api-key": "ck-2", "auth-index": "ca-2"},
			{"api-key": "ck-3", "auth-index": "ca-3"},
			{"api-key": "ck-4", "auth-index": "ca-4"},
		})
		fixture.state.mu.Unlock()

		// 1. Ordinary GET ?connection=true (no include_keys) must sanitize secret group URL!
		resp, body := getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET ordinary connections = %d %s", resp.StatusCode, body)
		}
		if strings.Contains(string(body), "secretpass") || strings.Contains(string(body), "topsecret") {
			t.Fatalf("ordinary grouped response leaked URL credentials: %s", body)
		}
		var list ManagementProviderListResponseDTO
		if err := json.Unmarshal(body, &list); err != nil {
			t.Fatal(err)
		}
		byID := make(map[string]ProviderItemDTO, len(list.Providers))
		for _, item := range list.Providers {
			byID[item.ID] = item
		}
		if byID["codex-0"].BaseURL != "" {
			t.Fatalf("per-key-only Codex group BaseURL = %q, want empty", byID["codex-0"].BaseURL)
		}
		if byID["codex-2"].BaseURL != "https://secret.example.test/v1" {
			t.Fatalf("sanitized group BaseURL = %q, want https://secret.example.test/v1", byID["codex-2"].BaseURL)
		}

		// 2. Audited GET ?connection=true&include_keys=true keeps the exact stored group URL for editing.
		resp, body = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true&include_keys=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET reveal connections = %d %s", resp.StatusCode, body)
		}
		if !strings.Contains(string(body), "https://user:secretpass@secret.example.test/v1?token=topsecret") {
			t.Fatalf("audited editor projection did not preserve exact stored group URL: %s", body)
		}

		// 3. Settings-only save on per-key-only Codex group (submitting base_url: "") succeeds and keeps per-key overrides!
		resp, body = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"codex","name":"Per-Key Codex","base_url":"","priority":7,"expected_auth_index":"ca-1","expected_auth_indexes":["ca-1","ca-2"]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("per-key-only Codex settings save = %d %s", resp.StatusCode, body)
		}
		fixture.state.mu.Lock()
		grp0 := fixture.state.storedGroups["codex"][0]
		keys0 := grp0["keys"].([]any)
		fixture.state.mu.Unlock()
		if _, hasGroupURL := grp0["base-url"]; hasGroupURL {
			t.Fatalf("per-key-only group gained group base-url: %#v", grp0)
		}
		if keys0[0].(map[string]any)["base-url"] != "https://k1.example.test/v1" || keys0[1].(map[string]any)["base-url"] != "https://k2.example.test/v1" {
			t.Fatalf("per-key base-url overrides lost: %#v", keys0)
		}

		// 4. Adding a new key to per-key-only Codex group without a group base_url must still be refused (400).
		resp, body = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"codex","name":"Per-Key Codex","base_url":"","expected_auth_index":"ca-1","expected_auth_indexes":["ca-1","ca-2"],"keys":[{"source_index":0,"api_key":""},{"source_index":1,"api_key":""},{"api_key":"ck-no-url"}]}`)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("new key without base URL status = %d %s, want 400", resp.StatusCode, body)
		}
	})

	t.Run("unrelated_grouped_save_preserves_unambiguous_legacy_openrouter_key_and_keeps_conflicts_ambiguous", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {
				{
					"name":     "or-single-legacy",
					"base-url": "https://openrouter.ai/api/v1",
					"keys":     []any{map[string]any{"api-key": "k1"}, map[string]any{"api-key": "k2"}},
				},
				{
					"name":     "or-conflict-legacy",
					"base-url": "https://openrouter.ai/api/v1",
					"keys":     []any{map[string]any{"api-key": "k3"}, map[string]any{"api-key": "k4"}, map[string]any{"api-key": "k5"}},
				},
			},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
			{"api-key": "k1", "auth-index": "a1"},
			{"api-key": "k2", "auth-index": "a2"},
			{"api-key": "k3", "auth-index": "a3"},
			{"api-key": "k4", "auth-index": "a4"},
			{"api-key": "k5", "auth-index": "a5"},
		})
		fixture.state.mu.Unlock()
		seal := func(plain string) string {
			s, err := fixture.handler.sealProviderBalanceKey(plain)
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
		doc, _ := json.Marshal(map[string]string{
			"codex-1": seal("sk-or-legacy-kept"),
			"codex-3": seal("sk-or-conflict-a"),
			"codex-4": seal("sk-or-conflict-b"),
		})
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderBalanceKeys, string(doc)); err != nil {
			t.Fatal(err)
		}

		// 1. Unrelated grouped save on codex-0 promotes the unambiguous legacy key onto anchor codex-0!
		resp, body := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"codex","name":"OR Saved","base_url":"https://openrouter.ai/api/v1","priority":2,"expected_auth_index":"a1","expected_auth_indexes":["a1","a2"]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("unrelated save on legacy-key OpenRouter group = %d %s", resp.StatusCode, body)
		}
		opened, err := fixture.handler.loadProviderBalanceKeys(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if opened["codex-0"] != "sk-or-legacy-kept" {
			t.Fatalf("unambiguous legacy OpenRouter key lost after unrelated save: %#v", opened)
		}

		// 2. Unrelated grouped save on codex-2 (conflicting legacy keys on codex-3 & codex-4) must NOT silently pick one!
		resp, body = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-2?connection=true",
			`{"family":"codex","name":"OR Conflict Saved","base_url":"https://openrouter.ai/api/v1","priority":3,"expected_auth_index":"a3","expected_auth_indexes":["a3","a4","a5"]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("unrelated save on conflicting-legacy OpenRouter group = %d %s", resp.StatusCode, body)
		}
		opened, _ = fixture.handler.loadProviderBalanceKeys(ctx)
		if opened["codex-2"] != "" || opened["codex-3"] != "sk-or-conflict-a" || opened["codex-4"] != "sk-or-conflict-b" {
			t.Fatalf("conflicting legacy keys were silently resolved or lost: %#v", opened)
		}
	})
}

func TestGroupedConnectionsRound3HardeningRegressions(t *testing.T) {
	t.Parallel()
	t.Run("compat_delete_readback_distinguishes_same_named_successor_by_credentials", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			openAICompatibilityFamily: {
				{
					"name":     "shared-relay",
					"base-url": "https://first.example.test/v1",
					"keys":     []any{map[string]any{"api-key": "sk-first"}},
				},
				{
					"name":     "shared-relay",
					"base-url": "https://second.example.test/v1",
					"keys":     []any{map[string]any{"api-key": "sk-second"}},
				},
			},
		}
		fixture.state.oaiProviders = flattenGroups(openAICompatibilityFamily, fixture.state.storedGroups[openAICompatibilityFamily], []map[string]any{
			{"name": "shared-relay", "api-key-entries": []map[string]any{{"api-key": "sk-first", "auth-index": "oa-1"}}},
			{"name": "shared-relay", "api-key-entries": []map[string]any{{"api-key": "sk-second", "auth-index": "oa-2"}}},
		})
		preDeleteStored := append([]map[string]any{}, fixture.state.storedGroups[openAICompatibilityFamily]...)
		preDeleteRuntime := append([]map[string]any{}, fixture.state.oaiProviders...)
		var postDeleteStored []map[string]any
		fixture.state.onGroupWrite = func(family string) {
			if family == openAICompatibilityFamily {
				// Simulate lagged CPA v8 readback still serving the pre-delete same-named list.
				postDeleteStored = append([]map[string]any{}, fixture.state.storedGroups[openAICompatibilityFamily]...)
				fixture.state.storedGroups[openAICompatibilityFamily] = preDeleteStored
				fixture.state.oaiProviders = preDeleteRuntime
			}
		}
		fixture.state.mu.Unlock()
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderIcons, `{"openai-compat-0":"OldFirst","openai-compat-1":"KeepSecond"}`); err != nil {
			t.Fatal(err)
		}

		// Delete row 0 while readback still shows pre-delete row 0 ("shared-relay" with sk-first):
		// must NOT treat name equality as proof the delete landed!
		resp, body := doJSON(t, fixture.client, http.MethodDelete,
			fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true&expected_name=shared-relay&expected_auth_indexes=oa-1", "")
		if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("lagged same-name compat DELETE = %d %s, want 502 %s", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		if !fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("delete intent did not stay pending while same-named readback was lagged")
		}
		icons, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderIcons)
		if icons["openai-compat-1"] != "KeepSecond" {
			t.Fatalf("icons shifted prematurely on stale same-name readback: %#v", icons)
		}

		// Once CPA v8 readback shifts row 1 (sk-second) to index 0, recovery commits and shifts KeepSecond -> openai-compat-0.
		fixture.state.mu.Lock()
		fixture.state.storedGroups[openAICompatibilityFamily] = postDeleteStored
		fixture.state.oaiProviders = flattenGroups(openAICompatibilityFamily, fixture.state.storedGroups[openAICompatibilityFamily], fixture.state.oaiProviders)
		fixture.state.mu.Unlock()
		resp, body = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("recovery GET after compat delete = %d %s", resp.StatusCode, body)
		}
		if fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("compat delete intent did not clear after runtime shifted to successor credentials")
		}
		icons, _ = fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderIcons)
		if icons["openai-compat-0"] != "KeepSecond" || icons["openai-compat-1"] != "" {
			t.Fatalf("icons after compat delete recovery = %#v, want openai-compat-0=KeepSecond", icons)
		}
	})

	t.Run("unrelated_grouped_save_refuses_collapsing_conflicting_legacy_openrouter_keys", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {{
				"name":     "or-conflict-3",
				"base-url": "https://openrouter.ai/api/v1",
				"keys": []any{
					map[string]any{"api-key": "sk-0"},
					map[string]any{"api-key": "sk-1"},
					map[string]any{"api-key": "sk-2"},
				},
			}},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
			{"api-key": "sk-0", "auth-index": "a0"},
			{"api-key": "sk-1", "auth-index": "a1"},
			{"api-key": "sk-2", "auth-index": "a2"},
		})
		fixture.state.mu.Unlock()

		sealed1, err := fixture.handler.sealProviderBalanceKey("sk-or-legacy-1")
		if err != nil {
			t.Fatal(err)
		}
		sealed2, err := fixture.handler.sealProviderBalanceKey("sk-or-legacy-2")
		if err != nil {
			t.Fatal(err)
		}
		doc, _ := json.Marshal(map[string]string{"codex-1": sealed1, "codex-2": sealed2})
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderBalanceKeys, string(doc)); err != nil {
			t.Fatal(err)
		}

		// Swapping members 0 and 1 without editing balance_key would drop legacy key 1 onto anchor 0
		// and collapse ambiguity into legacy key 2: must refuse BEFORE touching CPA!
		resp, body := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"codex","name":"OR Swapped","base_url":"https://openrouter.ai/api/v1","expected_auth_index":"a0","expected_auth_indexes":["a0","a1","a2"],"keys":[{"source_index":1,"api_key":""},{"source_index":0,"api_key":""},{"source_index":2,"api_key":""}]}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerBalanceKeyAmbiguousCode) {
			t.Fatalf("swap collapsing conflicting legacy OpenRouter keys = %d %s, want 409 %s", resp.StatusCode, body, providerBalanceKeyAmbiguousCode)
		}
		fixture.state.mu.Lock()
		puts := fixture.state.putCount
		fixture.state.mu.Unlock()
		if puts != 0 {
			t.Fatalf("refused swap wrote to CPA: putCount=%d", puts)
		}
	})

	t.Run("compat_key_reorder_advances_layout_revision_without_existing_balance_pin", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			openAICompatibilityFamily: {{
				"name":     "ds-unpinned",
				"base-url": "https://api.deepseek.com/v1",
				"keys": []any{
					map[string]any{"api-key": "sk-a"},
					map[string]any{"api-key": "sk-b"},
				},
			}},
		}
		fixture.state.oaiProviders = flattenGroups(openAICompatibilityFamily, fixture.state.storedGroups[openAICompatibilityFamily], []map[string]any{
			{"name": "ds-unpinned", "api-key-entries": []map[string]any{
				{"api-key": "sk-a", "auth-index": "oa-a"},
				{"api-key": "sk-b", "auth-index": "oa-b"},
			}},
		})
		fixture.state.mu.Unlock()

		prefResp, _ := getJSON(t, fixture.client, fixture.baseURL+"/omc/api/v1/preferences")
		initialRev := prefResp.Header.Get(providerLayoutRevisionHeader)

		// Reorder [A, B] -> [B, A] with NO stored balance pin: layout revision must still advance!
		resp, body := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true",
			`{"family":"openai-compatibility","expected_name":"ds-unpinned","expected_auth_indexes":["oa-a","oa-b"],"name":"ds-unpinned","base_url":"https://api.deepseek.com/v1","keys":[{"source_index":1,"api_key":""},{"source_index":0,"api_key":""}]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("compat reorder without pin = %d %s", resp.StatusCode, body)
		}

		// A stale client pinning index 0 with the pre-reorder revision must be rejected with 409!
		resp, body = doJSON(t, fixture.client, http.MethodPut,
			fixture.baseURL+"/omc/api/v1/preferences/provider_balance_pins?expected_layout_revision="+initialRev,
			`{"openai-compat-0":"0"}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("stale pin PUT after unpinned compat reorder = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
	})

	t.Run("compat_full_key_replacement_recovery_clears_pin_while_settings_save_keeps_pin", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			openAICompatibilityFamily: {{
				"name":     "ds-replace",
				"base-url": "https://api.deepseek.com/v1",
				"keys":     []any{map[string]any{"api-key": "sk-old"}},
			}},
		}
		fixture.state.oaiProviders = flattenGroups(openAICompatibilityFamily, fixture.state.storedGroups[openAICompatibilityFamily], []map[string]any{
			{"name": "ds-replace", "api-key-entries": []map[string]any{{"api-key": "sk-old", "auth-index": "oa-1"}}},
		})
		fixture.state.mu.Unlock()
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderBalancePins, `{"openai-compat-0":"0"}`); err != nil {
			t.Fatal(err)
		}

		// Fail SQLite pin writes so the write-ahead intent must recover after restart.
		if _, err := fixture.handler.repo.SQL().Exec(`
			CREATE TRIGGER fail_compat_replace_pin
			BEFORE UPDATE ON ui_preferences
			WHEN NEW.pref_key = 'provider_balance_pins'
			BEGIN
				SELECT RAISE(ABORT, 'compat replace pin sqlite fail');
			END;
		`); err != nil {
			t.Fatal(err)
		}
		resp, body := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true",
			`{"family":"openai-compatibility","expected_name":"ds-replace","expected_auth_indexes":["oa-1"],"name":"ds-replace","base_url":"https://api.deepseek.com/v1","keys":[{"api_key":"sk-brand-new"}]}`)
		if resp.StatusCode != http.StatusInternalServerError || !strings.Contains(string(body), providerPartialCommitCode) {
			t.Fatalf("compat full replacement with SQLite failure = %d %s, want 500 %s", resp.StatusCode, body, providerPartialCommitCode)
		}
		if _, err := fixture.handler.repo.SQL().Exec(`DROP TRIGGER fail_compat_replace_pin;`); err != nil {
			t.Fatal(err)
		}

		// Simulate process restart: reload JSON-persisted intent (HasKeyEdits=true,
		// empty Positions dropped by omitempty) and confirm recovery clears the old pin!
		fixture.handler.pendingRemapMu.Lock()
		fixture.handler.pendingRemaps = nil
		fixture.handler.pendingRemapsLoaded = false
		fixture.handler.bootID = "restarted-compat-replace-boot"
		fixture.handler.pendingRemapMu.Unlock()
		fixture.handler.loadPendingConnectionRemapsOnStartup()
		resp, body = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("recovery GET after full replacement = %d %s", resp.StatusCode, body)
		}
		pins, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderBalancePins)
		if _, stillPinned := pins["openai-compat-0"]; stillPinned {
			t.Fatalf("recovered full key replacement kept stale pin on new key: %#v", pins)
		}
	})

	t.Run("compat_key_reorder_does_not_finalize_while_runtime_reports_old_order", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			openAICompatibilityFamily: {{
				"name":     "ds-order",
				"base-url": "https://api.deepseek.com/v1",
				"keys": []any{
					map[string]any{"api-key": "sk-a"},
					map[string]any{"api-key": "sk-b"},
				},
			}},
		}
		fixture.state.oaiProviders = flattenGroups(openAICompatibilityFamily, fixture.state.storedGroups[openAICompatibilityFamily], []map[string]any{
			{"name": "ds-order", "api-key-entries": []map[string]any{
				{"api-key": "sk-a", "auth-index": "oa-a"},
				{"api-key": "sk-b", "auth-index": "oa-b"},
			}},
		})
		staleOrderStored := append([]map[string]any{}, fixture.state.storedGroups[openAICompatibilityFamily]...)
		staleOrderRuntime := []map[string]any{{
			"name":     "ds-order",
			"base-url": "https://api.deepseek.com/v1",
			"api-key-entries": []map[string]any{
				{"api-key": "sk-a", "auth-index": "oa-a"},
				{"api-key": "sk-b", "auth-index": "oa-b"},
			},
		}}
		var reorderedStored []map[string]any
		fixture.state.onGroupWrite = func(family string) {
			if family == openAICompatibilityFamily {
				// Simulate lagged CPA v8 readback still reporting [A, B] after [B, A] PATCH.
				reorderedStored = append([]map[string]any{}, fixture.state.storedGroups[openAICompatibilityFamily]...)
				fixture.state.storedGroups[openAICompatibilityFamily] = staleOrderStored
				fixture.state.oaiProviders = staleOrderRuntime
			}
		}
		fixture.state.mu.Unlock()
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderBalancePins, `{"openai-compat-0":"1"}`); err != nil {
			t.Fatal(err)
		}

		// Save [B, A] while readback lags at [A, B]: must return 502 and keep intent pending!
		resp, body := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true",
			`{"family":"openai-compatibility","expected_name":"ds-order","expected_auth_indexes":["oa-a","oa-b"],"name":"ds-order","base_url":"https://api.deepseek.com/v1","keys":[{"source_index":1,"api_key":""},{"source_index":0,"api_key":""}]}`)
		if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("lagged compat reorder = %d %s, want 502 %s", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		if !fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("compat reorder finalized prematurely on lagged [A,B] readback")
		}
		pins, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderBalancePins)
		if pins["openai-compat-0"] != "1" {
			t.Fatalf("pin mutated while readback still lagged: %#v", pins)
		}

		// Once CPA v8 readback settles to [B, A], recovery commits and remaps pin 1 -> 0!
		fixture.state.mu.Lock()
		fixture.state.storedGroups[openAICompatibilityFamily] = reorderedStored
		fixture.state.oaiProviders = flattenGroups(openAICompatibilityFamily, fixture.state.storedGroups[openAICompatibilityFamily], fixture.state.oaiProviders)
		fixture.state.mu.Unlock()
		resp, body = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("recovery GET after compat reorder = %d %s", resp.StatusCode, body)
		}
		if fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("compat reorder intent did not clear after runtime reloaded [B,A]")
		}
		pins, _ = fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderBalancePins)
		if pins["openai-compat-0"] != "0" {
			t.Fatalf("recovered compat reorder pin = %q, want 0", pins["openai-compat-0"])
		}
	})

	t.Run("preferences_and_providers_emit_consistent_layout_revision_snapshot", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {{"name": "grp-a", "base-url": "https://a.test/v1", "keys": []any{map[string]any{"api-key": "k-a"}}}},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{{"api-key": "k-a", "auth-index": "ca-1"}})
		fixture.state.mu.Unlock()
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderLayoutRevision, "12"); err != nil {
			t.Fatal(err)
		}

		prefResp, prefBody := getJSON(t, fixture.client, fixture.baseURL+"/omc/api/v1/preferences")
		if prefResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /preferences = %d %s", prefResp.StatusCode, prefBody)
		}
		if got := prefResp.Header.Get(providerLayoutRevisionHeader); got != "12" {
			t.Fatalf("GET /preferences %s = %q, want 12", providerLayoutRevisionHeader, got)
		}
		if strings.Contains(string(prefBody), repository.PreferenceProviderLayoutRevision) {
			t.Fatalf("internal revision preference leaked into JSON body: %s", prefBody)
		}

		provResp, provBody := getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if provResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /management/providers = %d %s", provResp.StatusCode, provBody)
		}
		if got := provResp.Header.Get(providerLayoutRevisionHeader); got != "12" {
			t.Fatalf("GET /management/providers %s = %q, want 12", providerLayoutRevisionHeader, got)
		}
	})

	t.Run("distinct_prefix_gemini_siblings_sharing_key_and_auth_index_toggle_edit_and_delete", func(t *testing.T) {
		newGeminiTwinFixture := func(t *testing.T) providerTestFixture {
			t.Helper()
			fixture := newProviderTestFixture(t)
			ctx := context.Background()
			fixture.state.mu.Lock()
			fixture.state.storedGroups = map[string][]map[string]any{
				"gemini": {
					{
						"name":     "gemini-1",
						"base-url": "https://generativelanguage.googleapis.com",
						"prefix":   "aistudio",
						"keys": []any{
							map[string]any{"api-key": "sk-shared-gemini", "auth_index": "shared-idx", "excluded-models": []any{}, "weight": 1},
						},
					},
					{
						"name":     "agy-flash-lite-compat",
						"base-url": "https://generativelanguage.googleapis.com",
						"keys": []any{
							map[string]any{"api-key": "sk-shared-gemini", "auth_index": "shared-idx", "excluded-models": []any{}, "weight": 1},
						},
					},
				},
			}
			fixture.state.geminiProviders = flattenGroups("gemini", fixture.state.storedGroups["gemini"], []map[string]any{
				{"api-key": "sk-shared-gemini", "auth-index": "shared-idx"},
			})
			fixture.state.mu.Unlock()
			if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderNames, `{"gemini-0":"AI Studio","gemini-1":"AI Studio1"}`); err != nil {
				t.Fatal(err)
			}
			if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderIcons, `{"gemini-0":"AiStudio","gemini-1":"Gemini"}`); err != nil {
				t.Fatal(err)
			}
			return fixture
		}

		readGeminiTokens := func(t *testing.T, f providerTestFixture) (string, string) {
			t.Helper()
			resp, body := getJSON(t, f.client, f.baseURL+providersEndpoint+"?connection=true")
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET connections = %d %s", resp.StatusCode, body)
			}
			var list ManagementProviderListResponseDTO
			if err := json.Unmarshal(body, &list); err != nil {
				t.Fatal(err)
			}
			var tok0, tok1 string
			for _, item := range list.Providers {
				switch item.ID {
				case "gemini-0":
					if len(item.MembershipTokens) == 1 {
						tok0 = item.MembershipTokens[0]
					}
				case "gemini-1":
					if len(item.MembershipTokens) == 1 {
						tok1 = item.MembershipTokens[0]
					}
				}
			}
			if !strings.HasPrefix(tok0, "hmac:") || !strings.HasPrefix(tok1, "hmac:") || tok0 == tok1 {
				t.Fatalf("shared-auth_index Gemini siblings must get distinct hmac membership_tokens, got %q vs %q", tok0, tok1)
			}
			return tok0, tok1
		}

		// 1. Disabling, re-enabling, editing, and deleting gemini-1 (AI Studio1) in connection mode
		// requires routing-bound membership tokens (rejecting raw shared auth_index and stale reorders).
		fixture := newGeminiTwinFixture(t)
		ctx := context.Background()
		tok0, tok1 := readGeminiTokens(t, fixture)

		// Raw ambiguous shared auth_index and omitted identity fields must be refused on toggle, edit, rename, and delete.
		writesBefore := countProviderWrites(fixture.state)
		for _, check := range []struct {
			name, method, path, payload string
		}{
			{"toggle omitted tokens", http.MethodPatch, providersEndpoint + "/status?connection=true", `{"family":"gemini","index":1,"disabled":true}`},
			{"toggle raw", http.MethodPatch, providersEndpoint + "/status?connection=true", `{"family":"gemini","index":1,"disabled":true,"expected_auth_index":"shared-idx","expected_auth_indexes":["shared-idx"]}`},
			{"toggle raw auth_index only", http.MethodPatch, providersEndpoint + "/status?connection=true", `{"family":"gemini","index":1,"disabled":true,"expected_auth_index":"shared-idx"}`},
			{"edit omitted tokens", http.MethodPut, providersEndpoint + "/gemini-1?connection=true", `{"family":"gemini","name":"AI Studio1","base_url":"https://generativelanguage.googleapis.com","priority":4}`},
			{"edit raw", http.MethodPut, providersEndpoint + "/gemini-1?connection=true", `{"family":"gemini","name":"AI Studio1","base_url":"https://generativelanguage.googleapis.com","priority":4,"expected_auth_index":"shared-idx","expected_auth_indexes":["shared-idx"]}`},
			{"rename omitted tokens", http.MethodPut, providersEndpoint + "/gemini-1/name?connection=true", `{"name":"Stale Rename"}`},
			{"rename raw", http.MethodPut, providersEndpoint + "/gemini-1/name?connection=true", `{"name":"Stale Rename","expected_auth_index":"shared-idx","expected_auth_indexes":["shared-idx"]}`},
			{"delete raw", http.MethodDelete, providersEndpoint + "/gemini-1?connection=true&expected_auth_index=shared-idx&expected_auth_indexes=shared-idx", ""},
			{"delete mismatched sibling token", http.MethodDelete, providersEndpoint + "/gemini-1?connection=true&expected_auth_index=shared-idx&expected_auth_indexes=" + tok0, ""},
		} {
			resp, body := doJSON(t, fixture.client, check.method, fixture.baseURL+check.path, check.payload)
			if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
				t.Fatalf("%s = %d %s, want 409 %s", check.name, resp.StatusCode, body, providerStaleIdentityCode)
			}
		}
		if after := countProviderWrites(fixture.state); after != writesBefore {
			t.Fatalf("refused ambiguous sibling requests wrote to CPA: before=%d after=%d", writesBefore, after)
		}

		// Disabling gemini-1 with its own routing-bound membership token succeeds without touching gemini-0.
		resp, body := doJSON(t, fixture.client, http.MethodPatch, fixture.baseURL+providersEndpoint+"/status?connection=true",
			fmt.Sprintf(`{"family":"gemini","index":1,"disabled":true,"expected_auth_index":"shared-idx","expected_auth_indexes":[%q]}`, tok1))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("disable gemini-1 = %d %s, want 200", resp.StatusCode, body)
		}
		fixture.state.mu.Lock()
		g0 := fixture.state.storedGroups["gemini"][0]
		g1 := fixture.state.storedGroups["gemini"][1]
		fixture.state.mu.Unlock()
		if g0["excluded-models"] != nil {
			t.Fatalf("disabling gemini-1 mutated gemini-0 group exclusions: %#v", g0)
		}
		if g0Keys := anyList(g0["keys"]); !reflect.DeepEqual(g0Keys[0].(map[string]any)["excluded-models"], []any{}) {
			t.Fatalf("disabling gemini-1 mutated gemini-0 key excluded-models = %#v, want []", g0Keys[0].(map[string]any)["excluded-models"])
		}
		if g1Keys := anyList(g1["keys"]); !reflect.DeepEqual(g1Keys[0].(map[string]any)["excluded-models"], []any{"*"}) {
			t.Fatalf("gemini-1 key excluded-models = %#v, want [*]", g1Keys[0].(map[string]any)["excluded-models"])
		}

		// Excluded-models (including disabled state "*") is bound into the member token, so
		// replaying the pre-disable token fails and a fresh listing supplies the updated token.
		resp, body = doJSON(t, fixture.client, http.MethodPatch, fixture.baseURL+providersEndpoint+"/status?connection=true",
			fmt.Sprintf(`{"family":"gemini","index":1,"disabled":false,"expected_auth_index":"shared-idx","expected_auth_indexes":[%q]}`, tok1))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("re-enable gemini-1 with pre-disable token = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		_, tok1 = readGeminiTokens(t, fixture)

		// Re-enable gemini-1 with its refreshed token and confirm its key exclusions cleared "*" while gemini-0 stayed untouched.
		resp, body = doJSON(t, fixture.client, http.MethodPatch, fixture.baseURL+providersEndpoint+"/status?connection=true",
			fmt.Sprintf(`{"family":"gemini","index":1,"disabled":false,"expected_auth_index":"shared-idx","expected_auth_indexes":[%q]}`, tok1))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("re-enable gemini-1 = %d %s, want 200", resp.StatusCode, body)
		}
		fixture.state.mu.Lock()
		g0AfterEnable := fixture.state.storedGroups["gemini"][0]
		g1AfterEnable := fixture.state.storedGroups["gemini"][1]
		fixture.state.mu.Unlock()
		if g0Keys := anyList(g0AfterEnable["keys"]); !reflect.DeepEqual(g0Keys[0].(map[string]any)["excluded-models"], []any{}) {
			t.Fatalf("re-enabling gemini-1 mutated gemini-0 key excluded-models = %#v, want []", g0Keys[0].(map[string]any)["excluded-models"])
		}
		if g1Keys := anyList(g1AfterEnable["keys"]); !reflect.DeepEqual(g1Keys[0].(map[string]any)["excluded-models"], []any{}) {
			t.Fatalf("re-enabling gemini-1 left excluded-models = %#v, want []", g1Keys[0].(map[string]any)["excluded-models"])
		}
		_, tok1 = readGeminiTokens(t, fixture)

		// Non-colliding settings edit on gemini-1 succeeds and persists priority=4.
		resp, body = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/gemini-1?connection=true",
			fmt.Sprintf(`{"family":"gemini","name":"AI Studio1","base_url":"https://generativelanguage.googleapis.com","priority":4,"expected_auth_index":"shared-idx","expected_auth_indexes":[%q]}`, tok1))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("edit gemini-1 = %d %s, want 200", resp.StatusCode, body)
		}
		fixture.state.mu.Lock()
		gotPriority := fixture.state.storedGroups["gemini"][1]["priority"]
		fixture.state.mu.Unlock()
		if gotPriority != float64(4) {
			t.Fatalf("gemini-1 priority after edit = %#v, want 4", gotPriority)
		}
		// Priority is part of the shared-auth_index member token, so the pre-edit token
		// is now stale and a fresh listing supplies the updated token for gemini-1.
		resp, body = doJSON(t, fixture.client, http.MethodDelete, fixture.baseURL+providersEndpoint+"/gemini-1?connection=true&expected_auth_index=shared-idx&expected_auth_indexes="+tok1, "")
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("pre-edit token delete after priority change = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		tok0, tok1 = readGeminiTokens(t, fixture)

		// Editing gemini-1 to adopt gemini-0's prefix collides and must refuse 409 provider_credential_exists.
		writesBefore = countProviderWrites(fixture.state)
		resp, body = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/gemini-1?connection=true",
			fmt.Sprintf(`{"family":"gemini","name":"AI Studio1","base_url":"https://generativelanguage.googleapis.com","prefix":"aistudio","expected_auth_index":"shared-idx","expected_auth_indexes":[%q]}`, tok1))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerCredentialExistsCode) {
			t.Fatalf("colliding prefix edit on gemini-1 = %d %s, want 409 %s", resp.StatusCode, body, providerCredentialExistsCode)
		}
		if after := countProviderWrites(fixture.state); after != writesBefore {
			t.Fatalf("colliding edit wrote to CPA: before=%d after=%d", writesBefore, after)
		}

		// Delete gemini-1 succeeds and keeps gemini-0 + its overlays intact.
		resp, body = doJSON(t, fixture.client, http.MethodDelete, fixture.baseURL+providersEndpoint+"/gemini-1?connection=true&expected_auth_index=shared-idx&expected_auth_indexes="+tok1, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("delete gemini-1 = %d %s, want 200", resp.StatusCode, body)
		}
		fixture.state.mu.Lock()
		remaining := fixture.state.storedGroups["gemini"]
		fixture.state.mu.Unlock()
		if len(remaining) != 1 || remaining[0]["name"] != "gemini-1" {
			t.Fatalf("remaining gemini groups after deleting gemini-1 = %#v, want only gemini-1", remaining)
		}
		names, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderNames)
		if names["gemini-0"] != "AI Studio" || names["gemini-1"] != "" {
			t.Fatalf("post-delete names = %#v, want gemini-0=AI Studio and gemini-1 cleared", names)
		}
		// After sibling gemini-1 was deleted, gemini-0's previously issued routing-bound token still
		// proves gemini-0's exact identity, while a stale replay of gemini-1's token against gemini-0 fails.
		resp, body = doJSON(t, fixture.client, http.MethodDelete, fixture.baseURL+providersEndpoint+"/gemini-0?connection=true&expected_auth_index=shared-idx&expected_auth_indexes="+tok1, "")
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("stale sibling token replay on gemini-0 = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		resp, body = doJSON(t, fixture.client, http.MethodPatch, fixture.baseURL+providersEndpoint+"/status?connection=true",
			fmt.Sprintf(`{"family":"gemini","index":0,"disabled":true,"expected_auth_index":"shared-idx","expected_auth_indexes":[%q]}`, tok0))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("valid scoped token on surviving gemini-0 = %d %s, want 200", resp.StatusCode, body)
		}

		// 1b. Concurrent reorder [A, B] -> [B, A] refuses stale token for A against index 0 (now B).
		reorderFixture := newGeminiTwinFixture(t)
		rTok0, _ := readGeminiTokens(t, reorderFixture)
		reorderFixture.state.mu.Lock()
		g := reorderFixture.state.storedGroups["gemini"]
		reorderFixture.state.storedGroups["gemini"] = []map[string]any{g[1], g[0]}
		reorderFixture.state.geminiProviders = flattenGroups("gemini", reorderFixture.state.storedGroups["gemini"], []map[string]any{
			{"api-key": "sk-shared-gemini", "auth-index": "shared-idx"},
		})
		reorderFixture.state.mu.Unlock()
		writesBefore = countProviderWrites(reorderFixture.state)
		resp, body = doJSON(t, reorderFixture.client, http.MethodDelete, reorderFixture.baseURL+providersEndpoint+"/gemini-0?connection=true&expected_auth_index=shared-idx&expected_auth_indexes="+rTok0, "")
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("stale delete after sibling reorder = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		resp, body = doJSON(t, reorderFixture.client, http.MethodPut, reorderFixture.baseURL+providersEndpoint+"/gemini-0?connection=true",
			fmt.Sprintf(`{"family":"gemini","name":"Stale Edit","base_url":"https://generativelanguage.googleapis.com","priority":9,"expected_auth_index":"shared-idx","expected_auth_indexes":[%q]}`, rTok0))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("stale edit after sibling reorder = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		if after := countProviderWrites(reorderFixture.state); after != writesBefore {
			t.Fatalf("stale requests after sibling reorder wrote to CPA: before=%d after=%d", writesBefore, after)
		}

		// 2. Deleting gemini-0 shifts gemini-1 down cleanly, and lagged readback does NOT
		// mistake gemini-0 (prefix=aistudio) for gemini-1 (no prefix) despite sharing key & URL.
		shiftFixture := newGeminiTwinFixture(t)
		shiftCtx := context.Background()
		shiftTok0, _ := readGeminiTokens(t, shiftFixture)
		var laggedGroups []map[string]any
		shiftFixture.state.mu.Lock()
		for _, g := range shiftFixture.state.storedGroups["gemini"] {
			laggedGroups = append(laggedGroups, management.DeepCloneJSONMap(g))
		}
		var shiftedStored []map[string]any
		shiftFixture.state.onGroupWrite = func(family string) {
			if family != "gemini" || shiftedStored != nil {
				return
			}
			shiftedStored = shiftFixture.state.storedGroups["gemini"]
			// Simulate lagged readback still returning pre-delete [gemini-0, gemini-1].
			shiftFixture.state.storedGroups["gemini"] = laggedGroups
		}
		shiftFixture.state.mu.Unlock()

		resp, body = doJSON(t, shiftFixture.client, http.MethodDelete, shiftFixture.baseURL+providersEndpoint+"/gemini-0?connection=true&expected_auth_index=shared-idx&expected_auth_indexes="+shiftTok0, "")
		if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("lagged delete gemini-0 = %d %s, want 502 %s (must not confuse prefix=aistudio with no-prefix sibling)", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		// Names must remain unshifted while readback lags.
		names, _ = shiftFixture.handler.loadStringPreference(shiftCtx, repository.PreferenceProviderNames)
		if names["gemini-0"] != "AI Studio" || names["gemini-1"] != "AI Studio1" {
			t.Fatalf("names shifted prematurely while readback lagged: %#v", names)
		}
		// Once CPA readback catches up to [agy-flash-lite-compat], reconciliation shifts overlays cleanly.
		shiftFixture.state.mu.Lock()
		shiftFixture.state.storedGroups["gemini"] = shiftedStored
		shiftFixture.state.geminiProviders = flattenGroups("gemini", shiftedStored, []map[string]any{
			{"api-key": "sk-shared-gemini", "auth-index": "shared-idx"},
		})
		shiftFixture.state.mu.Unlock()
		resp, body = getJSON(t, shiftFixture.client, shiftFixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("recovery GET after deleting gemini-0 = %d %s", resp.StatusCode, body)
		}
		if shiftFixture.handler.hasPendingConnectionRemaps(shiftCtx) {
			t.Fatal("pending delete remap did not reconcile after readback caught up")
		}
		names, _ = shiftFixture.handler.loadStringPreference(shiftCtx, repository.PreferenceProviderNames)
		icons, _ := shiftFixture.handler.loadStringPreference(shiftCtx, repository.PreferenceProviderIcons)
		if names["gemini-0"] != "AI Studio1" || names["gemini-1"] != "" || icons["gemini-0"] != "Gemini" {
			t.Fatalf("reconciled overlays = names:%#v icons:%#v, want gemini-0=AI Studio1/Gemini", names, icons)
		}

		// 3. Non-connection (flat) status toggle under StateCoordinator enforces routing-bound
		// membership tokens when siblings share a runtime auth_index, refusing ambiguous raw
		// auth_index, omitted tokens, and stale reordered tokens, while falling back to sync
		// cleanly when supplied the exact routing-bound token from flat GET /providers.
		coordFixture := newGeminiTwinFixture(t)
		if err := coordFixture.handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
			DebounceWindow:  5 * time.Millisecond,
			MaxBatchWait:    20 * time.Millisecond,
			RefreshInterval: time.Hour,
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { coordFixture.handler.CloseStateCoordinator(context.Background()) })

		readFlatGeminiTokens := func(f providerTestFixture) (string, string) {
			t.Helper()
			r, b := getJSON(t, f.client, f.baseURL+providersEndpoint)
			if r.StatusCode != http.StatusOK {
				t.Fatalf("GET flat providers = %d %s", r.StatusCode, b)
			}
			var list ManagementProviderListResponseDTO
			if err := json.Unmarshal(b, &list); err != nil {
				t.Fatal(err)
			}
			var t0, t1 string
			for _, item := range list.Providers {
				switch item.ID {
				case "gemini-0":
					if len(item.MembershipTokens) == 1 {
						t0 = item.MembershipTokens[0]
					}
				case "gemini-1":
					if len(item.MembershipTokens) == 1 {
						t1 = item.MembershipTokens[0]
					}
				}
			}
			if !strings.HasPrefix(t0, "hmac:") || !strings.HasPrefix(t1, "hmac:") || t0 == t1 {
				t.Fatalf("flat shared-auth_index Gemini siblings must get distinct hmac membership_tokens, got %q vs %q", t0, t1)
			}
			return t0, t1
		}

		flatTok0, flatTok1 := readFlatGeminiTokens(coordFixture)
		coordWritesBefore := countProviderWrites(coordFixture.state)
		for _, check := range []struct {
			name, payload string
		}{
			{"flat toggle omitted tokens", `{"family":"gemini","index":1,"disabled":true}`},
			{"flat toggle raw auth_index only", `{"family":"gemini","index":1,"disabled":true,"expected_auth_index":"shared-idx"}`},
			{"flat toggle raw auth_indexes", `{"family":"gemini","index":1,"disabled":true,"expected_auth_index":"shared-idx","expected_auth_indexes":["shared-idx"]}`},
			{"flat toggle mismatched sibling token", fmt.Sprintf(`{"family":"gemini","index":1,"disabled":true,"expected_auth_index":"shared-idx","expected_auth_indexes":[%q]}`, flatTok0)},
		} {
			resp, body = doJSON(t, coordFixture.client, http.MethodPatch, coordFixture.baseURL+providersEndpoint+"/status", check.payload)
			if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
				t.Fatalf("%s = %d %s, want 409 %s", check.name, resp.StatusCode, body, providerStaleIdentityCode)
			}
		}
		if after := countProviderWrites(coordFixture.state); after != coordWritesBefore {
			t.Fatalf("refused ambiguous flat toggles wrote to CPA: before=%d after=%d", coordWritesBefore, after)
		}

		// Valid flat toggle with routing-bound membership token falls back to sync and disables only gemini-1.
		resp, body = doJSON(t, coordFixture.client, http.MethodPatch, coordFixture.baseURL+providersEndpoint+"/status",
			fmt.Sprintf(`{"family":"gemini","index":1,"disabled":true,"expected_auth_index":"shared-idx","expected_auth_indexes":[%q]}`, flatTok1))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("non-connection disable gemini-1 with membership token under StateCoordinator = %d %s, want 200", resp.StatusCode, body)
		}
		coordFixture.state.mu.Lock()
		coordG0 := coordFixture.state.storedGroups["gemini"][0]
		coordG1 := coordFixture.state.storedGroups["gemini"][1]
		coordFixture.state.mu.Unlock()
		if coordG0["excluded-models"] != nil {
			t.Fatalf("non-connection disable gemini-1 mutated gemini-0 group exclusions: %#v", coordG0)
		}
		if k0 := anyList(coordG0["keys"])[0].(map[string]any); k0["excluded-models"] != nil {
			t.Fatalf("non-connection disable gemini-1 mutated gemini-0 key = %#v, want no excluded-models", k0)
		}
		if k1 := anyList(coordG1["keys"])[0].(map[string]any); !reflect.DeepEqual(k1["excluded-models"], []any{"*"}) {
			t.Fatalf("non-connection disable gemini-1 key = %#v, want excluded-models=[*]", k1)
		}

		// After reordering [gemini-0, gemini-1] -> [gemini-1, gemini-0], flat toggle with pre-reorder
		// token for gemini-0 (or raw auth_index) against index 0 must return 409 (both sync and coordinator).
		flatReorder := newGeminiTwinFixture(t)
		preFlatTok0, _ := readFlatGeminiTokens(flatReorder)
		flatReorder.state.mu.Lock()
		fg := flatReorder.state.storedGroups["gemini"]
		flatReorder.state.storedGroups["gemini"] = []map[string]any{fg[1], fg[0]}
		flatReorder.state.geminiProviders = flattenGroups("gemini", flatReorder.state.storedGroups["gemini"], []map[string]any{
			{"api-key": "sk-shared-gemini", "auth-index": "shared-idx"},
		})
		flatReorder.state.mu.Unlock()
		flatReorderWrites := countProviderWrites(flatReorder.state)
		for _, payload := range []string{
			`{"family":"gemini","index":0,"disabled":true,"expected_auth_index":"shared-idx"}`,
			fmt.Sprintf(`{"family":"gemini","index":0,"disabled":true,"expected_auth_index":"shared-idx","expected_auth_indexes":[%q]}`, preFlatTok0),
		} {
			resp, body = doJSON(t, flatReorder.client, http.MethodPatch, flatReorder.baseURL+providersEndpoint+"/status", payload)
			if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
				t.Fatalf("stale flat toggle after sibling reorder = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
			}
		}
		if after := countProviderWrites(flatReorder.state); after != flatReorderWrites {
			t.Fatalf("stale flat toggle after reorder wrote to CPA: before=%d after=%d", flatReorderWrites, after)
		}
	})

	t.Run("keyless_url_only_siblings_support_edit_delete_and_reconciliation", func(t *testing.T) {
		newKeylessFixture := func(t *testing.T) providerTestFixture {
			t.Helper()
			f := newProviderTestFixture(t)
			f.state.mu.Lock()
			f.state.storedGroups = map[string][]map[string]any{
				"gemini": {
					{
						"name":     "url-only-a",
						"base-url": "https://relay.example.test/v1",
						"prefix":   "edge-a",
						"keys":     []any{map[string]any{"api-key": ""}},
					},
					{
						"name":     "url-only-b",
						"base-url": "https://relay.example.test/v1",
						"prefix":   "edge-b",
						"keys":     []any{map[string]any{"api-key": ""}},
					},
				},
			}
			f.state.geminiProviders = flattenGroups("gemini", f.state.storedGroups["gemini"], nil)
			f.state.mu.Unlock()
			if err := f.handler.repo.PutPreference(context.Background(), repository.PreferenceProviderNames, `{"gemini-0":"Relay A","gemini-1":"Relay B"}`); err != nil {
				t.Fatal(err)
			}
			if err := f.handler.repo.PutPreference(context.Background(), repository.PreferenceProviderIcons, `{"gemini-1":"Gemini"}`); err != nil {
				t.Fatal(err)
			}
			return f
		}

		readFirstToken := func(f providerTestFixture) string {
			t.Helper()
			r, b := getJSON(t, f.client, f.baseURL+providersEndpoint+"?connection=true")
			if r.StatusCode != http.StatusOK {
				t.Fatalf("GET keyless connections = %d %s", r.StatusCode, b)
			}
			var list ManagementProviderListResponseDTO
			if err := json.Unmarshal(b, &list); err != nil {
				t.Fatal(err)
			}
			for _, item := range list.Providers {
				if item.ID == "gemini-0" && len(item.MembershipTokens) == 1 {
					return item.MembershipTokens[0]
				}
			}
			t.Fatalf("missing membership token for keyless gemini-0: %+v", list.Providers)
			return ""
		}

		// 1. Immediate edit and delete of keyless URL-only group succeed and verify readback cleanly.
		fixture := newKeylessFixture(t)
		ctx := context.Background()
		tok0 := readFirstToken(fixture)
		resp, body := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/gemini-0?connection=true",
			fmt.Sprintf(`{"family":"gemini","name":"Relay A","base_url":"https://relay.example.test/v1","prefix":"edge-a","priority":3,"expected_auth_indexes":[%q]}`, tok0))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("edit keyless gemini-0 = %d %s, want 200", resp.StatusCode, body)
		}
		if fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("keyless edit left pending remap after successful readback")
		}
		tok0 = readFirstToken(fixture)
		resp, body = doJSON(t, fixture.client, http.MethodDelete, fixture.baseURL+providersEndpoint+"/gemini-0?connection=true&expected_auth_indexes="+tok0, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("delete keyless gemini-0 = %d %s, want 200", resp.StatusCode, body)
		}
		if fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("keyless delete left pending remap after successful readback")
		}
		names, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderNames)
		icons, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderIcons)
		if names["gemini-0"] != "Relay B" || names["gemini-1"] != "" || icons["gemini-0"] != "Gemini" {
			t.Fatalf("post-delete keyless overlays = names:%#v icons:%#v, want gemini-0=Relay B/Gemini", names, icons)
		}

		// 2. Lagged readback on keyless delete stays pending while CPA lags, then reconciles on catch-up.
		lagFixture := newKeylessFixture(t)
		lagTok0 := readFirstToken(lagFixture)
		var laggedGroups []map[string]any
		lagFixture.state.mu.Lock()
		for _, g := range lagFixture.state.storedGroups["gemini"] {
			laggedGroups = append(laggedGroups, management.DeepCloneJSONMap(g))
		}
		var shiftedStored []map[string]any
		lagFixture.state.onGroupWrite = func(family string) {
			if family != "gemini" || shiftedStored != nil {
				return
			}
			shiftedStored = lagFixture.state.storedGroups["gemini"]
			lagFixture.state.storedGroups["gemini"] = laggedGroups
		}
		lagFixture.state.mu.Unlock()

		resp, body = doJSON(t, lagFixture.client, http.MethodDelete, lagFixture.baseURL+providersEndpoint+"/gemini-0?connection=true&expected_auth_indexes="+lagTok0, "")
		if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("lagged keyless delete = %d %s, want 502 %s", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		lagFixture.state.mu.Lock()
		lagFixture.state.storedGroups["gemini"] = shiftedStored
		lagFixture.state.geminiProviders = flattenGroups("gemini", shiftedStored, nil)
		lagFixture.state.mu.Unlock()
		resp, body = getJSON(t, lagFixture.client, lagFixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("recovery GET for keyless delete = %d %s", resp.StatusCode, body)
		}
		if lagFixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("pending keyless delete remap did not reconcile once CPA caught up")
		}
		names, _ = lagFixture.handler.loadStringPreference(ctx, repository.PreferenceProviderNames)
		if names["gemini-0"] != "Relay B" || names["gemini-1"] != "" {
			t.Fatalf("reconciled keyless overlays = %#v, want gemini-0=Relay B", names)
		}

		// 3. Keyless Claude siblings sharing identical routing fields (base-url + headers)
		// but differing only in priority must NOT confuse lagged [A, B] for successor B
		// before CPA reflects the deletion, and must reconcile once [B] arrives.
		prioLagFixture := newProviderTestFixture(t)
		prioLagFixture.state.mu.Lock()
		prioLagFixture.state.storedGroups = map[string][]map[string]any{
			"claude": {
				{
					"name":     "claude-keyless-a",
					"base-url": "https://relay.example.test/v1",
					"headers":  map[string]any{"X-Relay": "shared"},
					"priority": 1,
					"keys":     []any{map[string]any{"api-key": ""}},
				},
				{
					"name":     "claude-keyless-b",
					"base-url": "https://relay.example.test/v1",
					"headers":  map[string]any{"X-Relay": "shared"},
					"priority": 5,
					"keys":     []any{map[string]any{"api-key": ""}},
				},
			},
		}
		prioLagFixture.state.claudeProviders = flattenGroups("claude", prioLagFixture.state.storedGroups["claude"], nil)
		prioLagFixture.state.mu.Unlock()
		if err := prioLagFixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderNames, `{"claude-0":"Claude P1","claude-1":"Claude P5"}`); err != nil {
			t.Fatal(err)
		}
		resp, body = getJSON(t, prioLagFixture.client, prioLagFixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET keyless claude connections = %d %s", resp.StatusCode, body)
		}
		var claudePrioList ManagementProviderListResponseDTO
		if err := json.Unmarshal(body, &claudePrioList); err != nil {
			t.Fatal(err)
		}
		var claudeTok0 string
		for _, item := range claudePrioList.Providers {
			if item.ID == "claude-0" && len(item.MembershipTokens) == 1 {
				claudeTok0 = item.MembershipTokens[0]
			}
		}
		if !strings.HasPrefix(claudeTok0, "hmac:") {
			t.Fatalf("expected hmac membership token for keyless claude-0, got %q", claudeTok0)
		}
		var claudeLagged []map[string]any
		prioLagFixture.state.mu.Lock()
		for _, g := range prioLagFixture.state.storedGroups["claude"] {
			claudeLagged = append(claudeLagged, management.DeepCloneJSONMap(g))
		}
		var claudeShifted []map[string]any
		prioLagFixture.state.onGroupWrite = func(family string) {
			if family != "claude" || claudeShifted != nil {
				return
			}
			claudeShifted = prioLagFixture.state.storedGroups["claude"]
			prioLagFixture.state.storedGroups["claude"] = claudeLagged
		}
		prioLagFixture.state.mu.Unlock()

		resp, body = doJSON(t, prioLagFixture.client, http.MethodDelete, prioLagFixture.baseURL+providersEndpoint+"/claude-0?connection=true&expected_auth_indexes="+claudeTok0, "")
		if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("lagged keyless claude priority-distinct delete = %d %s, want 502 %s", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		names, _ = prioLagFixture.handler.loadStringPreference(ctx, repository.PreferenceProviderNames)
		if names["claude-0"] != "Claude P1" || names["claude-1"] != "Claude P5" {
			t.Fatalf("names shifted prematurely while keyless claude readback lagged: %#v", names)
		}
		prioLagFixture.state.mu.Lock()
		prioLagFixture.state.storedGroups["claude"] = claudeShifted
		prioLagFixture.state.claudeProviders = flattenGroups("claude", claudeShifted, nil)
		prioLagFixture.state.mu.Unlock()
		resp, body = getJSON(t, prioLagFixture.client, prioLagFixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("recovery GET for keyless claude delete = %d %s", resp.StatusCode, body)
		}
		if prioLagFixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("pending keyless claude delete remap did not reconcile once CPA caught up")
		}
		names, _ = prioLagFixture.handler.loadStringPreference(ctx, repository.PreferenceProviderNames)
		if names["claude-0"] != "Claude P5" || names["claude-1"] != "" {
			t.Fatalf("reconciled keyless claude overlays = %#v, want claude-0=Claude P5", names)
		}
	})

	t.Run("shared_auth_index_trailing_slash_and_priority_model_siblings_get_distinct_tokens", func(t *testing.T) {
		// 1. Gemini siblings differing only by trailing slash keep distinct membership tokens
		// and refuse stale delete after reorder [G1, G2] -> [G2, G1].
		slashFixture := newProviderTestFixture(t)
		slashFixture.state.mu.Lock()
		slashFixture.state.storedGroups = map[string][]map[string]any{
			"gemini": {
				{"name": "no-slash", "base-url": "https://relay.test/v1", "keys": []any{map[string]any{"api-key": "sk-slash", "auth_index": "shared-slash"}}},
				{"name": "with-slash", "base-url": "https://relay.test/v1/", "keys": []any{map[string]any{"api-key": "sk-slash", "auth_index": "shared-slash"}}},
			},
		}
		slashFixture.state.geminiProviders = flattenGroups("gemini", slashFixture.state.storedGroups["gemini"], []map[string]any{
			{"api-key": "sk-slash", "auth-index": "shared-slash"},
		})
		slashFixture.state.mu.Unlock()

		resp, body := getJSON(t, slashFixture.client, slashFixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET slash connections = %d %s", resp.StatusCode, body)
		}
		var slashList ManagementProviderListResponseDTO
		if err := json.Unmarshal(body, &slashList); err != nil {
			t.Fatal(err)
		}
		var sTok0, sTok1 string
		for _, item := range slashList.Providers {
			switch item.ID {
			case "gemini-0":
				if len(item.MembershipTokens) == 1 {
					sTok0 = item.MembershipTokens[0]
				}
			case "gemini-1":
				if len(item.MembershipTokens) == 1 {
					sTok1 = item.MembershipTokens[0]
				}
			}
		}
		if !strings.HasPrefix(sTok0, "hmac:") || !strings.HasPrefix(sTok1, "hmac:") || sTok0 == sTok1 {
			t.Fatalf("trailing-slash siblings must get distinct hmac tokens, got %q vs %q", sTok0, sTok1)
		}
		slashFixture.state.mu.Lock()
		sg := slashFixture.state.storedGroups["gemini"]
		slashFixture.state.storedGroups["gemini"] = []map[string]any{sg[1], sg[0]}
		slashFixture.state.geminiProviders = flattenGroups("gemini", slashFixture.state.storedGroups["gemini"], []map[string]any{
			{"api-key": "sk-slash", "auth-index": "shared-slash"},
		})
		slashFixture.state.mu.Unlock()
		writesBefore := countProviderWrites(slashFixture.state)
		resp, body = doJSON(t, slashFixture.client, http.MethodDelete, slashFixture.baseURL+providersEndpoint+"/gemini-0?connection=true&expected_auth_index=shared-slash&expected_auth_indexes="+sTok0, "")
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("stale delete after trailing-slash reorder = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		if after := countProviderWrites(slashFixture.state); after != writesBefore {
			t.Fatalf("refused trailing-slash stale delete wrote to CPA: before=%d after=%d", writesBefore, after)
		}

		// 2. Claude siblings sharing identical credential & routing fields but differing in
		// priority/models keep distinct membership tokens and refuse stale delete after reorder.
		claudeFixture := newProviderTestFixture(t)
		claudeFixture.state.mu.Lock()
		claudeFixture.state.storedGroups = map[string][]map[string]any{
			"claude": {
				{
					"name":     "claude-primary",
					"base-url": "https://api.anthropic.com",
					"priority": 1,
					"models":   []any{map[string]any{"name": "claude-sonnet-4"}},
					"keys":     []any{map[string]any{"api-key": "sk-ant-shared", "auth_index": "shared-claude"}},
				},
				{
					"name":     "claude-backup",
					"base-url": "https://api.anthropic.com",
					"priority": 5,
					"models":   []any{map[string]any{"name": "claude-opus-4"}},
					"keys":     []any{map[string]any{"api-key": "sk-ant-shared", "auth_index": "shared-claude"}},
				},
			},
		}
		claudeFixture.state.claudeProviders = flattenGroups("claude", claudeFixture.state.storedGroups["claude"], []map[string]any{
			{"api-key": "sk-ant-shared", "auth-index": "shared-claude"},
		})
		claudeFixture.state.mu.Unlock()

		resp, body = getJSON(t, claudeFixture.client, claudeFixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET claude connections = %d %s", resp.StatusCode, body)
		}
		var claudeList ManagementProviderListResponseDTO
		if err := json.Unmarshal(body, &claudeList); err != nil {
			t.Fatal(err)
		}
		var cTok0, cTok1 string
		for _, item := range claudeList.Providers {
			switch item.ID {
			case "claude-0":
				if len(item.MembershipTokens) == 1 {
					cTok0 = item.MembershipTokens[0]
				}
			case "claude-1":
				if len(item.MembershipTokens) == 1 {
					cTok1 = item.MembershipTokens[0]
				}
			}
		}
		if !strings.HasPrefix(cTok0, "hmac:") || !strings.HasPrefix(cTok1, "hmac:") || cTok0 == cTok1 {
			t.Fatalf("priority/model-distinct claude siblings must get distinct hmac tokens, got %q vs %q", cTok0, cTok1)
		}
		claudeFixture.state.mu.Lock()
		cg := claudeFixture.state.storedGroups["claude"]
		claudeFixture.state.storedGroups["claude"] = []map[string]any{cg[1], cg[0]}
		claudeFixture.state.claudeProviders = flattenGroups("claude", claudeFixture.state.storedGroups["claude"], []map[string]any{
			{"api-key": "sk-ant-shared", "auth-index": "shared-claude"},
		})
		claudeFixture.state.mu.Unlock()
		claudeWritesBefore := countProviderWrites(claudeFixture.state)
		resp, body = doJSON(t, claudeFixture.client, http.MethodDelete, claudeFixture.baseURL+providersEndpoint+"/claude-0?connection=true&expected_auth_index=shared-claude&expected_auth_indexes="+cTok0, "")
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("stale delete after claude sibling reorder = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		if after := countProviderWrites(claudeFixture.state); after != claudeWritesBefore {
			t.Fatalf("refused claude stale delete wrote to CPA: before=%d after=%d", claudeWritesBefore, after)
		}

		// 3. Claude siblings differing only in model thinking config or excluded-models also
		// receive distinct membership tokens and reject stale delete after reorder.
		thinkingFixture := newProviderTestFixture(t)
		thinkingFixture.state.mu.Lock()
		thinkingFixture.state.storedGroups = map[string][]map[string]any{
			"claude": {
				{
					"name":            "claude-thinking-low",
					"base-url":        "https://api.anthropic.com",
					"excluded-models": []any{"claude-haiku-3"},
					"models":          []any{map[string]any{"name": "claude-sonnet-4", "thinking": map[string]any{"levels": []any{"low"}}}},
					"keys":            []any{map[string]any{"api-key": "sk-ant-think", "auth_index": "shared-think"}},
				},
				{
					"name":     "claude-thinking-high",
					"base-url": "https://api.anthropic.com",
					"models":   []any{map[string]any{"name": "claude-sonnet-4", "thinking": map[string]any{"levels": []any{"high"}}}},
					"keys":     []any{map[string]any{"api-key": "sk-ant-think", "auth_index": "shared-think"}},
				},
			},
		}
		thinkingFixture.state.claudeProviders = flattenGroups("claude", thinkingFixture.state.storedGroups["claude"], []map[string]any{
			{"api-key": "sk-ant-think", "auth-index": "shared-think"},
		})
		thinkingFixture.state.mu.Unlock()
		resp, body = getJSON(t, thinkingFixture.client, thinkingFixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET thinking claude connections = %d %s", resp.StatusCode, body)
		}
		var thinkList ManagementProviderListResponseDTO
		if err := json.Unmarshal(body, &thinkList); err != nil {
			t.Fatal(err)
		}
		var tTok0, tTok1 string
		for _, item := range thinkList.Providers {
			switch item.ID {
			case "claude-0":
				if len(item.MembershipTokens) == 1 {
					tTok0 = item.MembershipTokens[0]
				}
			case "claude-1":
				if len(item.MembershipTokens) == 1 {
					tTok1 = item.MembershipTokens[0]
				}
			}
		}
		if !strings.HasPrefix(tTok0, "hmac:") || !strings.HasPrefix(tTok1, "hmac:") || tTok0 == tTok1 {
			t.Fatalf("thinking/exclusion-distinct claude siblings must get distinct hmac tokens, got %q vs %q", tTok0, tTok1)
		}

		// 4. Completely identical visible Claude siblings (identical credentials and settings)
		// cannot be unambiguously distinguished by token or lagged readback, so delete/edit/toggle
		// fail closed with 409 provider_stale_identity before touching CPA.
		dupClaude := newProviderTestFixture(t)
		dupClaude.state.mu.Lock()
		dupClaude.state.storedGroups = map[string][]map[string]any{
			"claude": {
				{"name": "claude-dup-a", "base-url": "https://api.anthropic.com", "keys": []any{map[string]any{"api-key": "sk-ant-dup", "auth_index": "shared-dup"}}},
				{"name": "claude-dup-b", "base-url": "https://api.anthropic.com", "keys": []any{map[string]any{"api-key": "sk-ant-dup", "auth_index": "shared-dup"}}},
			},
		}
		dupClaude.state.claudeProviders = flattenGroups("claude", dupClaude.state.storedGroups["claude"], []map[string]any{
			{"api-key": "sk-ant-dup", "auth-index": "shared-dup"},
		})
		dupClaude.state.mu.Unlock()
		resp, body = getJSON(t, dupClaude.client, dupClaude.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET dup claude connections = %d %s", resp.StatusCode, body)
		}
		var dupList ManagementProviderListResponseDTO
		if err := json.Unmarshal(body, &dupList); err != nil {
			t.Fatal(err)
		}
		var dupTok string
		for _, item := range dupList.Providers {
			if item.ID == "claude-0" || item.ID == "claude-1" {
				if len(item.MembershipTokens) != 1 || item.MembershipTokens[0] != "" {
					t.Fatalf("identical visible sibling %s must not receive a reusable membership token, got %#v", item.ID, item.MembershipTokens)
				}
				dupTok = item.MembershipTokens[0]
			}
		}
		dupWritesBefore := countProviderWrites(dupClaude.state)
		for _, check := range []struct {
			name, method, path, payload string
		}{
			{"delete indistinguishable claude twin", http.MethodDelete, providersEndpoint + "/claude-0?connection=true&expected_auth_index=shared-dup&expected_auth_indexes=" + dupTok, ""},
			{"edit indistinguishable claude twin", http.MethodPut, providersEndpoint + "/claude-0?connection=true", fmt.Sprintf(`{"family":"claude","name":"Dup","base_url":"https://api.anthropic.com","priority":2,"expected_auth_index":"shared-dup","expected_auth_indexes":[%q]}`, dupTok)},
			{"toggle indistinguishable claude twin", http.MethodPatch, providersEndpoint + "/status?connection=true", fmt.Sprintf(`{"family":"claude","index":0,"disabled":true,"expected_auth_index":"shared-dup","expected_auth_indexes":[%q]}`, dupTok)},
			{"flat toggle indistinguishable claude twin", http.MethodPatch, providersEndpoint + "/status", fmt.Sprintf(`{"family":"claude","index":0,"disabled":true,"expected_auth_index":"shared-dup","expected_auth_indexes":[%q]}`, dupTok)},
		} {
			resp, body = doJSON(t, dupClaude.client, check.method, dupClaude.baseURL+check.path, check.payload)
			if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
				t.Fatalf("%s = %d %s, want 409 %s", check.name, resp.StatusCode, body, providerStaleIdentityCode)
			}
		}
		// Even after one sibling is disambiguated and reordered, the pre-edit empty token still cannot delete the other sibling.
		dupClaude.state.mu.Lock()
		dupClaude.state.storedGroups["claude"] = []map[string]any{
			{"name": "claude-dup-b", "base-url": "https://api.anthropic.com", "keys": []any{map[string]any{"api-key": "sk-ant-dup", "auth_index": "shared-dup"}}},
			{"name": "claude-dup-a", "base-url": "https://api.anthropic.com", "priority": 7, "keys": []any{map[string]any{"api-key": "sk-ant-dup", "auth_index": "shared-dup"}}},
		}
		dupClaude.state.claudeProviders = flattenGroups("claude", dupClaude.state.storedGroups["claude"], []map[string]any{
			{"api-key": "sk-ant-dup", "auth-index": "shared-dup"},
		})
		dupClaude.state.mu.Unlock()
		resp, body = doJSON(t, dupClaude.client, http.MethodDelete, dupClaude.baseURL+providersEndpoint+"/claude-0?connection=true&expected_auth_index=shared-dup&expected_auth_indexes="+dupTok, "")
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("stale pre-disambiguation token delete = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		if after := countProviderWrites(dupClaude.state); after != dupWritesBefore {
			t.Fatalf("refused indistinguishable sibling mutations wrote to CPA: before=%d after=%d", dupWritesBefore, after)
		}

		// 5. Two visible Claude siblings identical except enabled vs disabled: disabling the
		// active sibling would make both indistinguishable and lock out re-enable, so both
		// connection-mode and flat (sync + StateCoordinator) status toggles refuse with 409.
		toggleTwin := newProviderTestFixture(t)
		toggleTwin.state.mu.Lock()
		toggleTwin.state.storedGroups = map[string][]map[string]any{
			"claude": {
				{"name": "claude-active", "base-url": "https://api.anthropic.com", "keys": []any{map[string]any{"api-key": "sk-ant-tog", "auth_index": "shared-tog"}}},
				{"name": "claude-disabled", "base-url": "https://api.anthropic.com", "excluded-models": []any{"*"}, "keys": []any{map[string]any{"api-key": "sk-ant-tog", "auth_index": "shared-tog"}}},
			},
		}
		toggleTwin.state.claudeProviders = flattenGroups("claude", toggleTwin.state.storedGroups["claude"], []map[string]any{
			{"api-key": "sk-ant-tog", "auth-index": "shared-tog"},
		})
		toggleTwin.state.mu.Unlock()
		resp, body = getJSON(t, toggleTwin.client, toggleTwin.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET toggleTwin connections = %d %s", resp.StatusCode, body)
		}
		var togList ManagementProviderListResponseDTO
		if err := json.Unmarshal(body, &togList); err != nil {
			t.Fatal(err)
		}
		var activeTok string
		for _, item := range togList.Providers {
			if item.ID == "claude-0" && len(item.MembershipTokens) == 1 {
				activeTok = item.MembershipTokens[0]
			}
		}
		if !strings.HasPrefix(activeTok, "hmac:") {
			t.Fatalf("expected hmac token for enabled claude-0 sibling, got %q", activeTok)
		}
		togWritesBefore := countProviderWrites(toggleTwin.state)
		for _, path := range []string{providersEndpoint + "/status?connection=true", providersEndpoint + "/status"} {
			resp, body = doJSON(t, toggleTwin.client, http.MethodPatch, toggleTwin.baseURL+path,
				fmt.Sprintf(`{"family":"claude","index":0,"disabled":true,"expected_auth_index":"shared-tog","expected_auth_indexes":[%q]}`, activeTok))
			if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
				t.Fatalf("disable creating indistinguishable twin (%s) = %d %s, want 409 %s", path, resp.StatusCode, body, providerStaleIdentityCode)
			}
		}
		// Same refusal under StateCoordinator optimistic toggle path.
		if err := toggleTwin.handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
			DebounceWindow:  5 * time.Millisecond,
			MaxBatchWait:    20 * time.Millisecond,
			RefreshInterval: time.Hour,
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { toggleTwin.handler.CloseStateCoordinator(context.Background()) })
		resp, body = doJSON(t, toggleTwin.client, http.MethodPatch, toggleTwin.baseURL+providersEndpoint+"/status",
			fmt.Sprintf(`{"family":"claude","index":0,"disabled":true,"expected_auth_index":"shared-tog","expected_auth_indexes":[%q]}`, activeTok))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("coordinator disable creating indistinguishable twin = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		if after := countProviderWrites(toggleTwin.state); after != togWritesBefore {
			t.Fatalf("refused twin-creating toggles wrote to CPA: before=%d after=%d", togWritesBefore, after)
		}

		// 6. Deferred coordinator familyToggleTarget must NOT match a surviving Claude sibling
		// sharing (APIKey, BaseURL, Prefix) when its priority/models differ after deletion.
		p1, p5 := 1, 5
		prevEntries := []management.ConfigAPIKey{
			{AuthIndex: "auth-a", APIKey: "sk-ant-same", BaseURL: "https://api.anthropic.com", Priority: &p1, Models: []management.ModelAlias{{Name: "claude-sonnet-4"}}},
			{AuthIndex: "auth-b", APIKey: "sk-ant-same", BaseURL: "https://api.anthropic.com", Priority: &p5, Models: []management.ModelAlias{{Name: "claude-opus-4"}}},
		}
		survivingOnlyB := []management.ConfigAPIKey{prevEntries[1]}
		if idx, ok := familyToggleTarget(management.ConfigFamilyClaude, prevEntries, survivingOnlyB, "auth:auth-a", ""); ok {
			t.Fatalf("familyToggleTarget matched surviving sibling at index %d instead of refusing deleted target", idx)
		}
		// Matching the surviving sibling itself still succeeds even if its auth_index regenerated or disabled marker changed.
		survivingBReindexed := []management.ConfigAPIKey{prevEntries[1].Clone()}
		survivingBReindexed[0].AuthIndex = "auth-b-new"
		survivingBReindexed[0].ExcludedModels = []string{"*"}
		if idx, ok := familyToggleTarget(management.ConfigFamilyClaude, prevEntries, survivingBReindexed, "auth:auth-b", ""); !ok || idx != 0 {
			t.Fatalf("familyToggleTarget failed to follow surviving sibling across reindex: idx=%d ok=%v", idx, ok)
		}
		// Replacing A with B at a different priority (or a trailing-slash / whitespace-padded raw endpoint)
		// must fail closed with no match so a queued toggle never disables a replacement credential.
		p9 := 9
		uniquePrev := []management.ConfigAPIKey{
			{AuthIndex: "auth-uniq", APIKey: "sk-unique-key", BaseURL: "https://api.anthropic.com", Priority: &p1, Models: []management.ModelAlias{{Name: "claude-sonnet-4"}}},
			{AuthIndex: "auth-other", APIKey: "sk-other-key", BaseURL: "https://api.anthropic.com", Priority: &p5},
		}
		uniqMemberScope := familyToggleMemberScope(management.ConfigFamilyClaude, uniquePrev[0])
		for _, candidate := range []struct {
			name    string
			replace management.ConfigAPIKey
		}{
			{"different priority replacement", management.ConfigAPIKey{AuthIndex: "auth-repl-prio", APIKey: "sk-unique-key", BaseURL: "https://api.anthropic.com", Priority: &p9, Models: []management.ModelAlias{{Name: "claude-sonnet-4"}}}},
			{"trailing-slash raw endpoint", management.ConfigAPIKey{AuthIndex: "auth-repl-slash", APIKey: "sk-unique-key", BaseURL: "https://api.anthropic.com/", Priority: &p1, Models: []management.ModelAlias{{Name: "claude-sonnet-4"}}}},
			{"whitespace-padded raw endpoint", management.ConfigAPIKey{AuthIndex: "auth-repl-ws", APIKey: "sk-unique-key", BaseURL: " https://api.anthropic.com ", Priority: &p1, Models: []management.ModelAlias{{Name: "claude-sonnet-4"}}}},
			{"different model list", management.ConfigAPIKey{AuthIndex: "auth-repl-model", APIKey: "sk-unique-key", BaseURL: "https://api.anthropic.com", Priority: &p1, Models: []management.ModelAlias{{Name: "claude-opus-4"}}}},
		} {
			if idx, ok := familyToggleTarget(management.ConfigFamilyClaude, uniquePrev, []management.ConfigAPIKey{candidate.replace, uniquePrev[1]}, "auth:auth-uniq", uniqMemberScope); ok {
				t.Fatalf("familyToggleTarget matched %s at index %d instead of refusing replacement", candidate.name, idx)
			}
		}
		// End-to-end StateCoordinator flush: replacing A(p1) with B(p9) between admission and flush
		// returns ErrConfigChanged and makes zero writes to CPA.
		replCoord := newProviderTestFixture(t)
		replCoord.state.mu.Lock()
		replCoord.state.storedGroups = map[string][]map[string]any{
			"claude": {{
				"name":     "claude-a",
				"base-url": "https://api.anthropic.com",
				"priority": 1,
				"keys":     []any{map[string]any{"api-key": "sk-repl-coord", "auth_index": "auth-repl-a"}},
			}},
		}
		replCoord.state.claudeProviders = flattenGroups("claude", replCoord.state.storedGroups["claude"], []map[string]any{
			{"api-key": "sk-repl-coord", "auth-index": "auth-repl-a"},
		})
		replCoord.state.mu.Unlock()
		if err := replCoord.handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
			DebounceWindow:  time.Hour,
			MaxBatchWait:    time.Hour,
			RefreshInterval: time.Hour,
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { replCoord.handler.CloseStateCoordinator(context.Background()) })
		resp, body = doJSON(t, replCoord.client, http.MethodPatch, replCoord.baseURL+providersEndpoint+"/status",
			`{"family":"claude","index":0,"disabled":true}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("admit coordinator toggle before replacement = %d %s, want 200", resp.StatusCode, body)
		}
		replWritesBefore := countProviderWrites(replCoord.state)
		// Externally replace A(priority 1) with B(priority 9) before flush.
		replCoord.state.mu.Lock()
		replCoord.state.storedGroups["claude"][0]["priority"] = 9
		replCoord.state.claudeProviders = flattenGroups("claude", replCoord.state.storedGroups["claude"], []map[string]any{
			{"api-key": "sk-repl-coord", "auth-index": "auth-repl-b"},
		})
		replCoord.state.mu.Unlock()
		if err := replCoord.handler.stateCoord.FlushNow(t.Context()); !errors.Is(err, management.ErrConfigChanged) {
			t.Fatalf("coordinator FlushNow after replacing A with B(p9) = %v, want ErrConfigChanged", err)
		}
		if after := countProviderWrites(replCoord.state); after != replWritesBefore {
			t.Fatalf("refused coordinator flush after replacement wrote to CPA: before=%d after=%d", replWritesBefore, after)
		}
		// Keyless URL-only siblings A/B using positional "idx:0": removing A before rebase must
		// retain A's ExpectedMemberScope so a later flush NEVER disables B at index 0.
		keylessA := management.ConfigAPIKey{BaseURL: "https://url-a.example.test/v1"}
		keylessB := management.ConfigAPIKey{BaseURL: "https://url-b.example.test/v1"}
		pendingKeyless := projectedConfigState{
			ConfigFamilies: map[management.ConfigKeyFamily][]management.ConfigAPIKey{
				management.ConfigFamilyGemini: {keylessA, keylessB},
			},
			PendingFamilyToggles: map[management.ConfigKeyFamily]map[string]pendingProviderToggle{
				management.ConfigFamilyGemini: {
					"idx:0": {
						Disabled:            true,
						Seq:                 1,
						ExpectedMemberScope: familyToggleMemberScope(management.ConfigFamilyGemini, keylessA),
					},
				},
			},
		}
		freshOnlyB := projectedConfigState{
			ConfigFamilies: map[management.ConfigKeyFamily][]management.ConfigAPIKey{
				management.ConfigFamilyGemini: {keylessB},
			},
		}
		rebasedKeyless := rebaseProjectedConfigState(freshOnlyB, pendingKeyless, []statecoord.DomainKey{
			statecoord.DomainKey(stateDomainProviderFamilyPrefix + string(management.ConfigFamilyGemini)),
		})
		rebasedToggle := rebasedKeyless.PendingFamilyToggles[management.ConfigFamilyGemini]["idx:0"]
		if idx, ok := familyToggleTarget(management.ConfigFamilyGemini, rebasedKeyless.ConfigFamilies[management.ConfigFamilyGemini], []management.ConfigAPIKey{keylessB}, "idx:0", rebasedToggle.ExpectedMemberScope); ok {
			t.Fatalf("keyless toggle rebound from deleted A to surviving B at index %d after rebase", idx)
		}

		// 7. Keyless URL-only flat status toggle under StateCoordinator flushes to CPA cleanly.
		keylessCoord := newProviderTestFixture(t)
		keylessCoord.state.mu.Lock()
		keylessCoord.state.storedGroups = map[string][]map[string]any{
			"gemini": {{
				"name":     "url-only-coord",
				"base-url": "https://url-only.example.test/v1",
				"keys":     []any{map[string]any{"api-key": ""}},
			}},
		}
		keylessCoord.state.geminiProviders = flattenGroups("gemini", keylessCoord.state.storedGroups["gemini"], nil)
		keylessCoord.state.mu.Unlock()
		if err := keylessCoord.handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
			DebounceWindow:  5 * time.Millisecond,
			MaxBatchWait:    20 * time.Millisecond,
			RefreshInterval: time.Hour,
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { keylessCoord.handler.CloseStateCoordinator(context.Background()) })
		resp, body = doJSON(t, keylessCoord.client, http.MethodPatch, keylessCoord.baseURL+providersEndpoint+"/status",
			`{"family":"gemini","index":0,"disabled":true}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("optimistic keyless flat toggle = %d %s, want 200", resp.StatusCode, body)
		}
		if err := keylessCoord.handler.stateCoord.FlushNow(t.Context()); err != nil {
			t.Fatalf("flush keyless flat toggle failed: %v", err)
		}
		keylessCoord.state.mu.Lock()
		keylessGroup := keylessCoord.state.storedGroups["gemini"][0]
		keylessKeyExcl := anyList(keylessGroup["keys"])[0].(map[string]any)["excluded-models"]
		keylessCoord.state.mu.Unlock()
		if !reflect.DeepEqual(keylessGroup["excluded-models"], []any{"*"}) && !reflect.DeepEqual(keylessKeyExcl, []any{"*"}) {
			t.Fatalf("keyless group after coordinator flush was not disabled: group=%#v key_excl=%#v", keylessGroup, keylessKeyExcl)
		}

		// 8. Agent SetProviderStatus binds full memberScope into Revision so deleting a Claude
		// sibling differing only in non-wildcard excluded-models fails closed with resource_conflict
		// instead of toggling the surviving sibling that shifted into index 0.
		agentFixture := newProviderTestFixture(t)
		agentFixture.state.mu.Lock()
		agentFixture.state.storedGroups = map[string][]map[string]any{
			"claude": {
				{
					"name":            "claude-excl-a",
					"base-url":        "https://api.anthropic.com",
					"excluded-models": []any{"claude-haiku-3"},
					"keys":            []any{map[string]any{"api-key": "sk-ant-agent", "auth_index": "shared-agent"}},
				},
				{
					"name":            "claude-excl-b",
					"base-url":        "https://api.anthropic.com",
					"excluded-models": []any{"claude-opus-3"},
					"keys":            []any{map[string]any{"api-key": "sk-ant-agent", "auth_index": "shared-agent"}},
				},
			},
		}
		agentFixture.state.claudeProviders = flattenGroups("claude", agentFixture.state.storedGroups["claude"], []map[string]any{
			{"api-key": "sk-ant-agent", "auth-index": "shared-agent"},
		})
		agentFixture.state.mu.Unlock()
		ops := agentFixture.handler.operationsService()
		preview, err := ops.FindProvider(context.Background(), "claude-0")
		if err != nil {
			t.Fatalf("agent FindProvider(claude-0) failed: %v", err)
		}
		// Delete claude-0 so claude-1 (different non-wildcard exclusions, same DTO fields) shifts into claude-0.
		agentFixture.state.mu.Lock()
		agentFixture.state.storedGroups["claude"] = agentFixture.state.storedGroups["claude"][1:]
		agentFixture.state.claudeProviders = flattenGroups("claude", agentFixture.state.storedGroups["claude"], []map[string]any{
			{"api-key": "sk-ant-agent", "auth-index": "shared-agent"},
		})
		agentFixture.state.mu.Unlock()
		agentWritesBefore := countProviderWrites(agentFixture.state)
		if err := ops.SetProviderStatus(context.Background(), operations.ProviderStatus{ID: "claude-0", IsDisabled: true}, preview.Revision); err == nil || err.Error() != "resource_conflict" {
			t.Fatalf("agent SetProviderStatus after sibling shift = %v, want resource_conflict", err)
		}
		if after := countProviderWrites(agentFixture.state); after != agentWritesBefore {
			t.Fatalf("refused stale agent SetProviderStatus wrote to CPA: before=%d after=%d", agentWritesBefore, after)
		}

		// 9. Flat native DELETE, EDIT, and RENAME enforce routing-bound member tokens:
		// after deleting gemini-0 so gemini-1 (same shared auth_index) shifts into gemini-0,
		// stale flat requests carrying gemini-0's token must return 409 provider_stale_identity.
		flatShift := newProviderTestFixture(t)
		flatShift.state.mu.Lock()
		flatShift.state.storedGroups = map[string][]map[string]any{
			"gemini": {
				{"name": "gem-a", "base-url": "https://generativelanguage.googleapis.com", "prefix": "aistudio", "keys": []any{map[string]any{"api-key": "sk-flat-shift", "auth_index": "shared-flat"}}},
				{"name": "gem-b", "base-url": "https://generativelanguage.googleapis.com", "keys": []any{map[string]any{"api-key": "sk-flat-shift", "auth_index": "shared-flat"}}},
			},
		}
		flatShift.state.geminiProviders = flattenGroups("gemini", flatShift.state.storedGroups["gemini"], []map[string]any{
			{"api-key": "sk-flat-shift", "auth-index": "shared-flat"},
		})
		flatShift.state.mu.Unlock()
		resp, body = getJSON(t, flatShift.client, flatShift.baseURL+providersEndpoint)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET flat providers = %d %s", resp.StatusCode, body)
		}
		var flatList ManagementProviderListResponseDTO
		if err := json.Unmarshal(body, &flatList); err != nil {
			t.Fatal(err)
		}
		var staleGem0Tok string
		for _, item := range flatList.Providers {
			if item.ID == "gemini-0" && len(item.MembershipTokens) == 1 {
				staleGem0Tok = item.MembershipTokens[0]
			}
		}
		if !strings.HasPrefix(staleGem0Tok, "hmac:") {
			t.Fatalf("expected hmac token for flat gemini-0, got %q", staleGem0Tok)
		}
		// Delete gemini-0 in connection mode so gemini-1 shifts into gemini-0 with the same shared auth_index.
		resp, body = doJSON(t, flatShift.client, http.MethodDelete, flatShift.baseURL+providersEndpoint+"/gemini-0?connection=true&expected_auth_index=shared-flat&expected_auth_indexes="+staleGem0Tok, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("grouped delete gemini-0 = %d %s, want 200", resp.StatusCode, body)
		}
		flatShiftWrites := countProviderWrites(flatShift.state)
		for _, check := range []struct {
			name, method, path, payload string
		}{
			{"stale flat delete", http.MethodDelete, providersEndpoint + "/gemini-0?expected_auth_index=shared-flat&expected_auth_indexes=" + staleGem0Tok, ""},
			{"stale flat edit", http.MethodPut, providersEndpoint + "/gemini-0", fmt.Sprintf(`{"family":"gemini","name":"Wrong","base_url":"https://generativelanguage.googleapis.com","priority":9,"expected_auth_index":"shared-flat","expected_auth_indexes":[%q]}`, staleGem0Tok)},
			{"stale flat rename", http.MethodPut, providersEndpoint + "/gemini-0/name", fmt.Sprintf(`{"name":"Wrong Name","expected_auth_index":"shared-flat","expected_auth_indexes":[%q]}`, staleGem0Tok)},
			{"raw-only flat delete after sibling delete", http.MethodDelete, providersEndpoint + "/gemini-0?expected_auth_index=shared-flat", ""},
			{"raw-only flat edit after sibling delete", http.MethodPut, providersEndpoint + "/gemini-0", `{"family":"gemini","name":"Wrong","base_url":"https://generativelanguage.googleapis.com","priority":9,"expected_auth_index":"shared-flat"}`},
			{"raw-only flat cross-family move after sibling delete", http.MethodPut, providersEndpoint + "/gemini-0", `{"family":"interactions","name":"Wrong Move","base_url":"https://generativelanguage.googleapis.com","expected_auth_index":"shared-flat"}`},
			{"raw-only flat rename after sibling delete", http.MethodPut, providersEndpoint + "/gemini-0/name", `{"name":"Wrong Name","expected_auth_index":"shared-flat"}`},
			{"raw-only flat status after sibling delete", http.MethodPatch, providersEndpoint + "/status", `{"family":"gemini","index":0,"disabled":true,"expected_auth_index":"shared-flat"}`},
			{"raw-only connection status after sibling delete", http.MethodPatch, providersEndpoint + "/status?connection=true", `{"family":"gemini","index":0,"disabled":true,"expected_auth_index":"shared-flat"}`},
		} {
			resp, body = doJSON(t, flatShift.client, check.method, flatShift.baseURL+check.path, check.payload)
			if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
				t.Fatalf("%s = %d %s, want 409 %s", check.name, resp.StatusCode, body, providerStaleIdentityCode)
			}
		}
		if after := countProviderWrites(flatShift.state); after != flatShiftWrites {
			t.Fatalf("stale flat mutations after sibling shift wrote to CPA: before=%d after=%d", flatShiftWrites, after)
		}
		// Even across a handler restart sharing the same SQLite repository, the previously shared
		// auth_index still rejects raw-only confirmation while accepting the surviving sibling's scoped token.
		restartedAuth, err := auth.New("management-secret-value", "/omc", "")
		if err != nil {
			t.Fatal(err)
		}
		restarted := NewHandler(flatShift.handler.cfg, flatShift.handler.repo, flatShift.handler.cipher, nil, restartedAuth)
		restartedSrv := httptest.NewServer(restarted.Router())
		t.Cleanup(restartedSrv.Close)
		restartedClient := signedInClient(t, restartedSrv.URL+"/omc/api/auth/login", "management-secret-value")
		resp, body = doJSON(t, restartedClient, http.MethodDelete, restartedSrv.URL+providersEndpoint+"/gemini-0?expected_auth_index=shared-flat", "")
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("post-restart raw-only flat delete = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		resp, body = getJSON(t, restartedClient, restartedSrv.URL+providersEndpoint)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("post-restart GET flat providers = %d %s", resp.StatusCode, body)
		}
		var restartedList ManagementProviderListResponseDTO
		if err := json.Unmarshal(body, &restartedList); err != nil {
			t.Fatal(err)
		}
		var restartedGem0Tok string
		for _, item := range restartedList.Providers {
			if item.ID == "gemini-0" && len(item.MembershipTokens) == 1 {
				restartedGem0Tok = item.MembershipTokens[0]
			}
		}
		if !strings.HasPrefix(restartedGem0Tok, "hmac:") {
			t.Fatalf("expected surviving gemini-0 after restart to emit scoped hmac token, got %q", restartedGem0Tok)
		}
		resp, prefBody := getJSON(t, restartedClient, restartedSrv.URL+"/omc/api/v1/preferences")
		if resp.StatusCode != http.StatusOK || strings.Contains(string(prefBody), repository.PreferenceSharedProviderAuthIndexes) {
			t.Fatalf("preferences endpoint leaked internal shared auth index tracker: status=%d body=%s", resp.StatusCode, prefBody)
		}
		resp, body = doJSON(t, restartedClient, http.MethodPatch, restartedSrv.URL+providersEndpoint+"/status",
			fmt.Sprintf(`{"family":"gemini","index":0,"disabled":true,"expected_auth_index":"shared-flat","expected_auth_indexes":[%q]}`, restartedGem0Tok))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("post-restart scoped flat status toggle = %d %s, want 200", resp.StatusCode, body)
		}

		// 10. Rebasing two pending toggles onto siblings sharing one auth_index preserves both toggles,
		// removes stale old selectors, and applies disabled state to both rebased Gemini entries.
		sibA := management.ConfigAPIKey{AuthIndex: "old-a", APIKey: "sk-rebase-secret", BaseURL: "https://generativelanguage.googleapis.com", Prefix: "a"}
		sibB := management.ConfigAPIKey{AuthIndex: "old-b", APIKey: "sk-rebase-secret", BaseURL: "https://generativelanguage.googleapis.com", Prefix: "b"}
		sibAFresh := sibA.Clone()
		sibBFresh := sibB.Clone()
		sibAFresh.AuthIndex = "shared-rebased"
		sibBFresh.AuthIndex = "shared-rebased"
		scopeA := familyToggleMemberScope(management.ConfigFamilyGemini, sibA)
		scopeB := familyToggleMemberScope(management.ConfigFamilyGemini, sibB)
		pendingShared := projectedConfigState{
			ConfigFamilies: map[management.ConfigKeyFamily][]management.ConfigAPIKey{
				management.ConfigFamilyGemini: {sibA, sibB},
			},
			PendingFamilyToggles: map[management.ConfigKeyFamily]map[string]pendingProviderToggle{
				management.ConfigFamilyGemini: {
					"auth:old-a": {Disabled: true, Seq: 1, ExpectedMemberScope: scopeA},
					"auth:old-b": {Disabled: true, Seq: 2, ExpectedMemberScope: scopeB},
				},
			},
		}
		freshShared := projectedConfigState{
			ConfigFamilies: map[management.ConfigKeyFamily][]management.ConfigAPIKey{
				management.ConfigFamilyGemini: {sibAFresh, sibBFresh},
			},
		}
		rebasedShared := rebaseProjectedConfigState(freshShared, pendingShared, []statecoord.DomainKey{
			statecoord.DomainKey(stateDomainProviderFamilyPrefix + string(management.ConfigFamilyGemini)),
		})
		rebasedPending := rebasedShared.PendingFamilyToggles[management.ConfigFamilyGemini]
		if got := len(rebasedPending); got != 2 {
			t.Fatalf("rebasing two pending toggles onto shared auth_index retained %d entries, want 2: %#v", got, rebasedPending)
		}
		if _, staleA := rebasedPending["auth:old-a"]; staleA {
			t.Fatalf("stale selector auth:old-a survived rebase: %#v", rebasedPending)
		}
		if _, staleB := rebasedPending["auth:old-b"]; staleB {
			t.Fatalf("stale selector auth:old-b survived rebase: %#v", rebasedPending)
		}
		seenScopes := make(map[string]bool, 2)
		for mapKey, toggle := range rebasedPending {
			if strings.Contains(mapKey, "sk-rebase-secret") {
				t.Fatalf("rebased toggle map key leaked raw API key: %q", mapKey)
			}
			if !toggle.Disabled {
				t.Fatalf("rebased toggle %q lost Disabled=true", mapKey)
			}
			seenScopes[toggle.ExpectedMemberScope] = true
		}
		if !seenScopes[scopeA] || !seenScopes[scopeB] {
			t.Fatalf("rebased pending toggles did not cover both sibling scopes: got=%#v", seenScopes)
		}
		rebasedEntries := rebasedShared.ConfigFamilies[management.ConfigFamilyGemini]
		if len(rebasedEntries) != 2 || !management.IsExcludedAll(rebasedEntries[0].ExcludedModels) || !management.IsExcludedAll(rebasedEntries[1].ExcludedModels) {
			t.Fatalf("rebased Gemini entries did not both receive excluded-models [*]: %#v", rebasedEntries)
		}

		// 11. Successor readback expectation pins MemberIdentityFingerprint when either the mutated
		// group OR another surviving sibling shares (APIKey, ConfigKeyReadbackScope) with the
		// successor, while keeping the relaxed match for a truly unique successor.
		distinctDeleted := management.ConfigAPIKey{APIKey: "sk-succ", BaseURL: "https://generativelanguage.googleapis.com", Prefix: "aistudio", Priority: &p1}
		distinctNext := management.ConfigAPIKey{APIKey: "sk-succ", BaseURL: "https://generativelanguage.googleapis.com", Prefix: "", Priority: &p1}
		distinctOther := management.ConfigAPIKey{APIKey: "sk-unrelated", BaseURL: "https://generativelanguage.googleapis.com", Prefix: "", Priority: &p5}
		distinctNextSpec := buildPendingRemapNextKeySpecForNative(flatShift.handler.cipher, management.ConfigFamilyGemini, distinctNext, []management.ConfigAPIKey{distinctDeleted}, []management.ConfigAPIKey{distinctOther})
		if distinctNextSpec.MemberIdentityFingerprint != "" {
			t.Fatalf("expected empty MemberIdentityFingerprint for unique successor, got %q", distinctNextSpec.MemberIdentityFingerprint)
		}
		distinctNextPriorityChanged := distinctNext.Clone()
		distinctNextPriorityChanged.Priority = &p9
		if !matchesPendingKeySpec(flatShift.handler.cipher, management.ConfigFamilyGemini, distinctNextPriorityChanged, distinctNextSpec) {
			t.Fatal("unique successor failed readback match after external priority-only edit")
		}
		// Claude A, B(p1), C(p5): deleting A while surviving C shares (APIKey, ReadbackScope) with B
		// must pin B's MemberIdentityFingerprint so deleting B externally never lets C match B.
		claudeA := management.ConfigAPIKey{APIKey: "sk-a", BaseURL: "https://api.anthropic.com", Priority: &p1}
		claudeB := management.ConfigAPIKey{APIKey: "sk-bc", BaseURL: "https://api.anthropic.com", Priority: &p1}
		claudeC := management.ConfigAPIKey{APIKey: "sk-bc", BaseURL: "https://api.anthropic.com", Priority: &p5}
		claudeBSpec := buildPendingRemapNextKeySpecForNative(flatShift.handler.cipher, management.ConfigFamilyClaude, claudeB, []management.ConfigAPIKey{claudeA}, survivorsExcludingSuccessor([]management.ConfigAPIKey{claudeB, claudeC}, 0))
		if claudeBSpec.MemberIdentityFingerprint == "" {
			t.Fatal("expected MemberIdentityFingerprint when surviving sibling C shares successor B's routing identity")
		}
		if matchesPendingKeySpec(flatShift.handler.cipher, management.ConfigFamilyClaude, claudeC, claudeBSpec) {
			t.Fatal("surviving sibling C falsely matched successor B's pinned readback expectation")
		}
		if !matchesPendingKeySpec(flatShift.handler.cipher, management.ConfigFamilyClaude, claudeB, claudeBSpec) {
			t.Fatal("actual successor B failed to match its pinned readback expectation")
		}
		sameRoutingDeleted := management.ConfigAPIKey{BaseURL: "https://relay.example.test/v1", Priority: &p1}
		sameRoutingNext := management.ConfigAPIKey{BaseURL: "https://relay.example.test/v1", Priority: &p5}
		sameRoutingNextSpec := buildPendingRemapNextKeySpecForNative(flatShift.handler.cipher, management.ConfigFamilyClaude, sameRoutingNext, []management.ConfigAPIKey{sameRoutingDeleted}, nil)
		if sameRoutingNextSpec.MemberIdentityFingerprint == "" {
			t.Fatal("expected MemberIdentityFingerprint for keyless same-routing successor")
		}
		if matchesPendingKeySpec(flatShift.handler.cipher, management.ConfigFamilyClaude, sameRoutingDeleted, sameRoutingNextSpec) {
			t.Fatal("keyless same-routing successor spec falsely matched the deleted group")
		}
		if !matchesPendingKeySpec(flatShift.handler.cipher, management.ConfigFamilyClaude, sameRoutingNext, sameRoutingNextSpec) {
			t.Fatal("keyless same-routing successor spec failed to match actual successor")
		}

		// 12. Interrupted prepared delete recovery:
		// (a) Unapplied expired delete whose exact source is still present discards cleanly.
		// (b) Source-absent delete whose family did not shrink (ambiguous between an unapplied
		//     delete + external in-place edit AND an applied delete + external tail append) MUST
		//     stay remapKeepPending even after expiry — never shifting overlays onto an undeleted
		//     source and never dropping an owed metadata shift.
		// (c) Same rule applies when A and B originally had distinct prefixes and A's prefix was
		//     externally edited to match B without shrinking the family.
		// (d) Committed non-tail delete still verifies readback after a concurrent tail append.
		ctx := context.Background()
		interruptedDel := newProviderTestFixture(t)
		interruptedDel.state.mu.Lock()
		interruptedDel.state.storedGroups = map[string][]map[string]any{
			"claude": {
				{"name": "c-a", "base-url": "https://api.anthropic.com", "priority": 1, "keys": []any{map[string]any{"api-key": "sk-int-del"}}},
				{"name": "c-b", "base-url": "https://api.anthropic.com", "priority": 5, "keys": []any{map[string]any{"api-key": "sk-int-del"}}},
			},
		}
		interruptedDel.state.claudeProviders = flattenGroups("claude", interruptedDel.state.storedGroups["claude"], nil)
		interruptedDel.state.mu.Unlock()
		if err := interruptedDel.handler.repo.PutPreference(ctx, repository.PreferenceProviderNames, `{"claude-0":"Source A","claude-1":"Successor B"}`); err != nil {
			t.Fatal(err)
		}
		origA := management.ConfigAPIKey{APIKey: "sk-int-del", BaseURL: "https://api.anthropic.com", Priority: &p1}
		origB := management.ConfigAPIKey{APIKey: "sk-int-del", BaseURL: "https://api.anthropic.com", Priority: &p5}
		origAGroup := management.StoredConfigKeyGroupFromMap(interruptedDel.state.storedGroups["claude"][0])
		nextBSpec := buildPendingRemapNextKeySpecForNative(interruptedDel.handler.cipher, management.ConfigFamilyClaude, origB, []management.ConfigAPIKey{origA}, nil)
		wantLenAfter := 1
		inFlightDel := pendingConnectionRemap{
			ID:                     "interrupted-claude-del-inflight",
			Kind:                   pendingRemapDelete,
			Committed:              false,
			BootID:                 interruptedDel.handler.instanceBootID(),
			PreparedAtUnixMS:       time.Now().UnixMilli(),
			BeforeGroupFingerprint: storedConfigKeyGroupFingerprint(interruptedDel.handler.cipher, origAGroup),
			TargetFamily:           string(management.ConfigFamilyClaude),
			ExpectedIndex:          0,
			OldSize:                1,
			ExpectedFamilyLen:      &wantLenAfter,
			ExpectedNextKey:        &nextBSpec,
			ExpectedKeys:           buildPendingRemapExactKeysForNative(interruptedDel.handler.cipher, management.ConfigFamilyClaude, []management.ConfigAPIKey{origA}),
		}
		intClient, err := interruptedDel.handler.capabilityClient(ctx)
		if err != nil {
			t.Fatal(err)
		}
		// (a) Expired unapplied delete whose exact source is still present discards cleanly.
		interruptedDel.handler.startTime = time.Now().Add(-time.Minute)
		expiredUnchangedDel := inFlightDel
		expiredUnchangedDel.ID = "interrupted-claude-del-expired-unchanged"
		expiredUnchangedDel.BootID = "crashed-boot"
		expiredUnchangedDel.PreparedAtUnixMS = time.Now().Add(-time.Minute).UnixMilli()
		if outcome, err := interruptedDel.handler.tryCommitPendingRemap(ctx, intClient, expiredUnchangedDel, nil); err != nil || outcome != remapDiscarded {
			t.Fatalf("expired unapplied delete with unchanged source: outcome=%v err=%v, want remapDiscarded", outcome, err)
		}
		// (b1) CPA never applied the delete while an external editor changed A's priority 1 -> 5 (list stays len 2):
		// must stay pending both in-flight and after expiry, never shifting or dropping overlays.
		interruptedDel.state.mu.Lock()
		interruptedDel.state.storedGroups["claude"][0]["priority"] = 5
		interruptedDel.state.claudeProviders = flattenGroups("claude", interruptedDel.state.storedGroups["claude"], nil)
		interruptedDel.state.mu.Unlock()
		if outcome, err := interruptedDel.handler.tryCommitPendingRemap(ctx, intClient, inFlightDel, nil); err != nil || outcome != remapKeepPending {
			t.Fatalf("in-flight unapplied delete whose source matched successor: outcome=%v err=%v, want remapKeepPending", outcome, err)
		}
		expiredAmbiguousDel := inFlightDel
		expiredAmbiguousDel.ID = "interrupted-claude-del-expired-ambiguous"
		expiredAmbiguousDel.BootID = "crashed-boot"
		expiredAmbiguousDel.PreparedAtUnixMS = time.Now().Add(-time.Minute).UnixMilli()
		if outcome, err := interruptedDel.handler.tryCommitPendingRemap(ctx, intClient, expiredAmbiguousDel, nil); err != nil || outcome != remapKeepPending {
			t.Fatalf("expired source-absent oversized delete (in-place edit): outcome=%v err=%v, want remapKeepPending", outcome, err)
		}
		// (b2) CPA DID apply the delete of A (with Committed:false) and an external writer appended C -> [B, C] (len 2):
		// even after expiry, recovery must keep the pending record rather than discarding the owed metadata shift.
		interruptedDel.state.mu.Lock()
		interruptedDel.state.storedGroups["claude"] = []map[string]any{
			{"name": "c-b", "base-url": "https://api.anthropic.com", "priority": 5, "keys": []any{map[string]any{"api-key": "sk-int-del"}}},
			{"name": "c-tail", "base-url": "https://api.anthropic.com", "priority": 9, "keys": []any{map[string]any{"api-key": "sk-int-tail"}}},
		}
		interruptedDel.state.claudeProviders = flattenGroups("claude", interruptedDel.state.storedGroups["claude"], nil)
		interruptedDel.state.mu.Unlock()
		if outcome, err := interruptedDel.handler.tryCommitPendingRemap(ctx, intClient, expiredAmbiguousDel, nil); err != nil || outcome != remapKeepPending {
			t.Fatalf("expired applied delete + tail append with Committed:false: outcome=%v err=%v, want remapKeepPending", outcome, err)
		}
		namesAfterInt := interruptedDel.handler.loadProviderNames(ctx)
		if namesAfterInt["claude-0"] != "Source A" || namesAfterInt["claude-1"] != "Successor B" {
			t.Fatalf("ambiguous delete mutated local overlays: %#v", namesAfterInt)
		}
		// (c) Distinct-prefix Claude A(prefix:a, p1) + B(prefix:b, p5): CPA never applied delete, external editor
		// changed A's prefix a -> b (len stays 2). Always-populated ExpectedFamilyLen prevents shifting B onto A.
		prefixShiftDel := newProviderTestFixture(t)
		prefixShiftDel.state.mu.Lock()
		prefixShiftDel.state.storedGroups = map[string][]map[string]any{
			"claude": {
				{"name": "c-pa", "base-url": "https://api.anthropic.com", "prefix": "a", "priority": 1, "keys": []any{map[string]any{"api-key": "sk-pfx"}}},
				{"name": "c-pb", "base-url": "https://api.anthropic.com", "prefix": "b", "priority": 5, "keys": []any{map[string]any{"api-key": "sk-pfx"}}},
			},
		}
		prefixShiftDel.state.claudeProviders = flattenGroups("claude", prefixShiftDel.state.storedGroups["claude"], nil)
		prefixShiftDel.state.mu.Unlock()
		if err := prefixShiftDel.handler.repo.PutPreference(ctx, repository.PreferenceProviderNames, `{"claude-0":"Prefix A","claude-1":"Prefix B"}`); err != nil {
			t.Fatal(err)
		}
		pfxA := management.ConfigAPIKey{APIKey: "sk-pfx", BaseURL: "https://api.anthropic.com", Prefix: "a", Priority: &p1}
		pfxB := management.ConfigAPIKey{APIKey: "sk-pfx", BaseURL: "https://api.anthropic.com", Prefix: "b", Priority: &p5}
		pfxAGroup := management.StoredConfigKeyGroupFromMap(prefixShiftDel.state.storedGroups["claude"][0])
		pfxNextSpec := buildPendingRemapNextKeySpecForNative(prefixShiftDel.handler.cipher, management.ConfigFamilyClaude, pfxB, []management.ConfigAPIKey{pfxA}, nil)
		pfxIntent := pendingConnectionRemap{
			ID:                     "interrupted-prefix-shift",
			Kind:                   pendingRemapDelete,
			Committed:              false,
			BootID:                 "crashed-boot",
			PreparedAtUnixMS:       time.Now().Add(-time.Minute).UnixMilli(),
			BeforeGroupFingerprint: storedConfigKeyGroupFingerprint(prefixShiftDel.handler.cipher, pfxAGroup),
			TargetFamily:           string(management.ConfigFamilyClaude),
			ExpectedIndex:          0,
			OldSize:                1,
			ExpectedFamilyLen:      &wantLenAfter,
			ExpectedNextKey:        &pfxNextSpec,
			ExpectedKeys:           buildPendingRemapExactKeysForNative(prefixShiftDel.handler.cipher, management.ConfigFamilyClaude, []management.ConfigAPIKey{pfxA}),
		}
		prefixShiftDel.state.mu.Lock()
		prefixShiftDel.state.storedGroups["claude"][0]["prefix"] = "b"
		prefixShiftDel.state.claudeProviders = flattenGroups("claude", prefixShiftDel.state.storedGroups["claude"], nil)
		prefixShiftDel.state.mu.Unlock()
		pfxClient, err := prefixShiftDel.handler.capabilityClient(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if outcome, err := prefixShiftDel.handler.tryCommitPendingRemap(ctx, pfxClient, pfxIntent, nil); err != nil || outcome != remapKeepPending {
			t.Fatalf("unapplied distinct-prefix delete after external prefix edit: outcome=%v err=%v, want remapKeepPending", outcome, err)
		}
		pfxNames := prefixShiftDel.handler.loadProviderNames(ctx)
		if pfxNames["claude-0"] != "Prefix A" || pfxNames["claude-1"] != "Prefix B" {
			t.Fatalf("unapplied distinct-prefix delete shifted local overlays: %#v", pfxNames)
		}
		// (d) Committed non-tail delete still verifies readback even if an external writer appended
		// a new credential at the tail before readback.
		distinctTailFixture := newProviderTestFixture(t)
		distinctTailFixture.state.mu.Lock()
		distinctTailFixture.state.storedGroups = map[string][]map[string]any{
			"gemini": {
				{"name": "g-b", "base-url": "https://generativelanguage.googleapis.com", "keys": []any{map[string]any{"api-key": "sk-b"}}},
				{"name": "g-tail", "base-url": "https://generativelanguage.googleapis.com", "keys": []any{map[string]any{"api-key": "sk-tail"}}},
			},
		}
		distinctTailFixture.state.geminiProviders = flattenGroups("gemini", distinctTailFixture.state.storedGroups["gemini"], nil)
		distinctTailFixture.state.mu.Unlock()
		tailClient, err := distinctTailFixture.handler.capabilityClient(ctx)
		if err != nil {
			t.Fatal(err)
		}
		distinctBSpec := buildPendingRemapNextKeySpecForNative(distinctTailFixture.handler.cipher, management.ConfigFamilyGemini, management.ConfigAPIKey{APIKey: "sk-b", BaseURL: "https://generativelanguage.googleapis.com"}, []management.ConfigAPIKey{{APIKey: "sk-a", BaseURL: "https://generativelanguage.googleapis.com"}}, nil)
		geminiSpec, _ := lookupProviderConfigFamily("gemini")
		if _, matched := distinctTailFixture.handler.verifyDeleteConnectionReadback(ctx, tailClient, geminiSpec, 0, nil, []pendingRemapKeySpec{distinctBSpec}, &distinctBSpec, false); !matched {
			t.Fatal("committed non-tail delete readback failed after concurrent tail append")
		}

		// (e) Prefix verification on [X, A, B]: deleting A (index 1) records ExpectedBeforeKeys=[X].
		// If CPA never applies the delete while an external writer deletes X and edits A -> A'
		// (producing [A', B] of length 2 with B at index 1 and A's original fingerprint absent),
		// recovery MUST hold remapKeepPending instead of shifting overlays at index 1.
		prefixDelFixture := newProviderTestFixture(t)
		prefixDelFixture.handler.startTime = time.Now().Add(-time.Minute)
		prefixDelFixture.state.mu.Lock()
		prefixDelFixture.state.storedGroups = map[string][]map[string]any{
			"claude": {
				{"name": "c-x", "base-url": "https://x.example.test/v1", "priority": 1, "keys": []any{map[string]any{"api-key": "sk-x"}}},
				{"name": "c-a", "base-url": "https://api.anthropic.com", "priority": 1, "keys": []any{map[string]any{"api-key": "sk-ab"}}},
				{"name": "c-b", "base-url": "https://api.anthropic.com", "priority": 5, "keys": []any{map[string]any{"api-key": "sk-ab"}}},
			},
		}
		prefixDelFixture.state.claudeProviders = flattenGroups("claude", prefixDelFixture.state.storedGroups["claude"], nil)
		prefixDelFixture.state.mu.Unlock()
		if err := prefixDelFixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderNames, `{"claude-0":"Prefix X","claude-1":"Target A","claude-2":"Successor B"}`); err != nil {
			t.Fatal(err)
		}
		entryX := management.ConfigAPIKey{APIKey: "sk-x", BaseURL: "https://x.example.test/v1", Priority: &p1}
		entryA := management.ConfigAPIKey{APIKey: "sk-ab", BaseURL: "https://api.anthropic.com", Priority: &p1}
		entryB := management.ConfigAPIKey{APIKey: "sk-ab", BaseURL: "https://api.anthropic.com", Priority: &p5}
		groupA := management.StoredConfigKeyGroupFromMap(prefixDelFixture.state.storedGroups["claude"][1])
		beforeXSpec := buildPendingRemapNextKeySpecForNative(prefixDelFixture.handler.cipher, management.ConfigFamilyClaude, entryX, []management.ConfigAPIKey{entryA}, []management.ConfigAPIKey{entryB})
		nextSpecB := buildPendingRemapNextKeySpecForNative(prefixDelFixture.handler.cipher, management.ConfigFamilyClaude, entryB, []management.ConfigAPIKey{entryA}, []management.ConfigAPIKey{entryX})
		wantLenTwo := 2
		prefixIntent := pendingConnectionRemap{
			ID:                     "prefix-shift-delete",
			Kind:                   pendingRemapDelete,
			Committed:              false,
			BootID:                 "crashed-boot",
			PreparedAtUnixMS:       time.Now().Add(-time.Minute).UnixMilli(),
			BeforeGroupFingerprint: storedConfigKeyGroupFingerprint(prefixDelFixture.handler.cipher, groupA),
			TargetFamily:           string(management.ConfigFamilyClaude),
			ExpectedIndex:          1,
			OldSize:                1,
			ExpectedFamilyLen:      &wantLenTwo,
			ExpectedBeforeKeys:     []pendingRemapKeySpec{beforeXSpec},
			ExpectedNextKey:        &nextSpecB,
			ExpectedKeys:           buildPendingRemapExactKeysForNative(prefixDelFixture.handler.cipher, management.ConfigFamilyClaude, []management.ConfigAPIKey{entryA}),
		}
		if err := prefixDelFixture.handler.preparePendingConnectionRemap(ctx, &prefixIntent); err != nil {
			t.Fatal(err)
		}
		// External writer deletes X and edits A's priority 1 -> 9 (leaving [A', B], len 2, B at index 1).
		prefixDelFixture.state.mu.Lock()
		prefixDelFixture.state.storedGroups["claude"] = []map[string]any{
			{"name": "c-a", "base-url": "https://api.anthropic.com", "priority": 9, "keys": []any{map[string]any{"api-key": "sk-ab"}}},
			{"name": "c-b", "base-url": "https://api.anthropic.com", "priority": 5, "keys": []any{map[string]any{"api-key": "sk-ab"}}},
		}
		prefixDelFixture.state.claudeProviders = flattenGroups("claude", prefixDelFixture.state.storedGroups["claude"], nil)
		prefixDelFixture.state.mu.Unlock()
		prefixClient, err := prefixDelFixture.handler.capabilityClient(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if outcome, err := prefixDelFixture.handler.tryCommitPendingRemap(ctx, prefixClient, prefixIntent, nil); err != nil || outcome != remapKeepPending {
			t.Fatalf("unapplied delete after external removal of X and edit of A: outcome=%v err=%v, want remapKeepPending", outcome, err)
		}
		prefixNames := prefixDelFixture.handler.loadProviderNames(ctx)
		if prefixNames["claude-0"] != "Prefix X" || prefixNames["claude-1"] != "Target A" || prefixNames["claude-2"] != "Successor B" {
			t.Fatalf("prefix-mismatch delete mutated local overlays: %#v", prefixNames)
		}

		// 14. Audited operator pending-remap inspection & resolution API:
		// Inspect the ambiguous delete via GET /providers/pending-remaps (verifying secret-free diagnostics),
		// verify reconcile/missing-confirmation/stale-token rejections, resolve with discard and apply_shift,
		// and verify FIFO ordering and audit records.
		pendingRemapsURL := prefixDelFixture.baseURL + providersEndpoint + "/pending-remaps"
		resp, body = getJSON(t, prefixDelFixture.client, pendingRemapsURL)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET pending-remaps = %d %s", resp.StatusCode, body)
		}
		if strings.Contains(string(body), "sk-ab") || strings.Contains(string(body), "sk-x") {
			t.Fatalf("GET pending-remaps leaked raw secret: %s", body)
		}
		var pendingList PendingProviderRemapListResponseDTO
		if err := json.Unmarshal(body, &pendingList); err != nil {
			t.Fatal(err)
		}
		if pendingList.Total != 1 || len(pendingList.Remaps) != 1 {
			t.Fatalf("expected 1 pending remap, got %#v", pendingList)
		}
		rem0 := pendingList.Remaps[0]
		if rem0.ID != "prefix-shift-delete" || rem0.Status != pendingRemapStatusAmbiguousDelete ||
			rem0.SourcePresent == nil || *rem0.SourcePresent ||
			rem0.PrefixMatches == nil || *rem0.PrefixMatches ||
			rem0.NextMatches == nil || !*rem0.NextMatches ||
			len(rem0.LiveMembershipTokens) != 2 {
			t.Fatalf("unexpected pending remap diagnostics: %#v", rem0)
		}
		// Add a second pending remap in the same family to verify FIFO refusal.
		secondIntent := prefixIntent
		secondIntent.ID = "prefix-shift-delete-second"
		if err := prefixDelFixture.handler.preparePendingConnectionRemap(ctx, &secondIntent); err != nil {
			t.Fatal(err)
		}
		resp, body = doJSON(t, prefixDelFixture.client, http.MethodPost, pendingRemapsURL+"/"+secondIntent.ID+"/resolve", `{"action":"discard"}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("out-of-order resolve = %d %s, want 409 %s", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		// Automatic reconcile still fails with 409 provider_metadata_unverified.
		resp, body = doJSON(t, prefixDelFixture.client, http.MethodPost, pendingRemapsURL+"/"+rem0.ID+"/resolve", `{"action":"reconcile"}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("reconcile on ambiguous delete = %d %s, want 409 %s", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		// Discard without live membership confirmation must fail with 409 provider_stale_identity.
		resp, body = doJSON(t, prefixDelFixture.client, http.MethodPost, pendingRemapsURL+"/"+rem0.ID+"/resolve", `{"action":"discard"}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("discard without confirmation = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		// Discard with wrong membership tokens must fail with 409 provider_stale_identity.
		resp, body = doJSON(t, prefixDelFixture.client, http.MethodPost, pendingRemapsURL+"/"+rem0.ID+"/resolve", `{"action":"discard","expected_membership_tokens":["wrong-tok-1","wrong-tok-2"]}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("discard with wrong tokens = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		tokJSON, err := json.Marshal(rem0.LiveMembershipTokens)
		if err != nil {
			t.Fatal(err)
		}
		// apply_shift must reject an uncommitted delete intent (409 provider_metadata_unverified),
		// and even when committed must reject when preceding prefix positions no longer match
		// (409 provider_stale_identity).
		resp, body = doJSON(t, prefixDelFixture.client, http.MethodPost, pendingRemapsURL+"/"+rem0.ID+"/resolve",
			fmt.Sprintf(`{"action":"apply_shift","expected_config_version":%q,"expected_membership_tokens":%s}`, rem0.ConfigVersion, tokJSON))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("apply_shift on uncommitted delete = %d %s, want 409 %s", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		prefixDelFixture.handler.pendingRemapMu.Lock()
		prefixDelFixture.handler.pendingRemaps[0].Committed = true
		prefixDelFixture.handler.pendingRemapMu.Unlock()
		resp, body = doJSON(t, prefixDelFixture.client, http.MethodPost, pendingRemapsURL+"/"+rem0.ID+"/resolve",
			fmt.Sprintf(`{"action":"apply_shift","expected_config_version":%q,"expected_membership_tokens":%s}`, rem0.ConfigVersion, tokJSON))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("apply_shift with changed preceding prefix = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		prefixDelFixture.handler.pendingRemapMu.Lock()
		prefixDelFixture.handler.pendingRemaps[0].Committed = false
		prefixDelFixture.handler.pendingRemapMu.Unlock()
		prefixNamesAfterRejectedShift := prefixDelFixture.handler.loadProviderNames(ctx)
		if prefixNamesAfterRejectedShift["claude-0"] != "Prefix X" || prefixNamesAfterRejectedShift["claude-1"] != "Target A" || prefixNamesAfterRejectedShift["claude-2"] != "Successor B" {
			t.Fatalf("rejected apply_shift mutated overlays: %#v", prefixNamesAfterRejectedShift)
		}
		// Discard with live membership tokens + config_version succeeds and preserves overlays.
		resp, body = doJSON(t, prefixDelFixture.client, http.MethodPost, pendingRemapsURL+"/"+rem0.ID+"/resolve",
			fmt.Sprintf(`{"action":"discard","expected_config_version":%q,"expected_membership_tokens":%s}`, rem0.ConfigVersion, tokJSON))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("confirmed discard = %d %s, want 200", resp.StatusCode, body)
		}
		var discardRes ResolvePendingProviderRemapResponseDTO
		if err := json.Unmarshal(body, &discardRes); err != nil {
			t.Fatal(err)
		}
		if discardRes.Outcome != "discarded" || discardRes.Remaining != 1 {
			t.Fatalf("discard response = %#v, want outcome=discarded remaining=1", discardRes)
		}
		// Now resolve the second delete intent via apply_shift on an applied-delete + tail-append layout ([B, C]).
		applyFixture := newProviderTestFixture(t)
		applyFixture.handler.startTime = time.Now().Add(-time.Minute)
		applyFixture.state.mu.Lock()
		applyFixture.state.storedGroups = map[string][]map[string]any{
			"claude": {
				{"name": "c-b", "base-url": "https://api.anthropic.com", "priority": 5, "keys": []any{map[string]any{"api-key": "sk-apply-ab"}}},
				{"name": "c-tail", "base-url": "https://tail.example.test/v1", "priority": 9, "keys": []any{map[string]any{"api-key": "sk-apply-tail"}}},
			},
		}
		applyFixture.state.claudeProviders = flattenGroups("claude", applyFixture.state.storedGroups["claude"], nil)
		applyFixture.state.mu.Unlock()
		if err := applyFixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderNames, `{"claude-0":"Deleted A","claude-1":"Survived B"}`); err != nil {
			t.Fatal(err)
		}
		applyA := management.ConfigAPIKey{APIKey: "sk-apply-ab", BaseURL: "https://api.anthropic.com", Priority: &p1}
		applyB := management.ConfigAPIKey{APIKey: "sk-apply-ab", BaseURL: "https://api.anthropic.com", Priority: &p5}
		applyBSpec := buildPendingRemapNextKeySpecForNative(applyFixture.handler.cipher, management.ConfigFamilyClaude, applyB, []management.ConfigAPIKey{applyA}, nil)
		wantApplyLen := 1
		applyIntent := pendingConnectionRemap{
			ID:                "apply-shift-delete",
			Kind:              pendingRemapDelete,
			Committed:         false,
			BootID:            "crashed-boot",
			PreparedAtUnixMS:  time.Now().Add(-time.Minute).UnixMilli(),
			TargetFamily:      string(management.ConfigFamilyClaude),
			ExpectedIndex:     0,
			OldSize:           1,
			ExpectedFamilyLen: &wantApplyLen,
			ExpectedAfterKeys: []pendingRemapKeySpec{applyBSpec},
			ExpectedNextKey:   &applyBSpec,
			ExpectedKeys:      buildPendingRemapExactKeysForNative(applyFixture.handler.cipher, management.ConfigFamilyClaude, []management.ConfigAPIKey{applyA}),
		}
		if err := applyFixture.handler.preparePendingConnectionRemap(ctx, &applyIntent); err != nil {
			t.Fatal(err)
		}
		applyRemapsURL := applyFixture.baseURL + providersEndpoint + "/pending-remaps"
		resp, body = getJSON(t, applyFixture.client, applyRemapsURL)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET apply pending-remaps = %d %s", resp.StatusCode, body)
		}
		var applyPending PendingProviderRemapListResponseDTO
		if err := json.Unmarshal(body, &applyPending); err != nil {
			t.Fatal(err)
		}
		if applyPending.Total != 1 || len(applyPending.Remaps[0].LiveMembershipTokens) != 2 {
			t.Fatalf("unexpected apply pending-remaps: %#v", applyPending)
		}
		applyTokJSON, err := json.Marshal(applyPending.Remaps[0].LiveMembershipTokens)
		if err != nil {
			t.Fatal(err)
		}
		// Uncommitted delete intent MUST refuse apply_shift (409 provider_metadata_unverified) even
		// with confirmed live layout because CPA never acknowledged the delete.
		resp, body = doJSON(t, applyFixture.client, http.MethodPost, applyRemapsURL+"/apply-shift-delete/resolve",
			fmt.Sprintf(`{"action":"apply_shift","expected_config_version":%q,"expected_membership_tokens":%s}`, applyPending.Remaps[0].ConfigVersion, applyTokJSON))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("uncommitted apply_shift = %d %s, want 409 %s", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		// Once the delete intent is CPA-acknowledged (Committed=true), confirmed apply_shift on
		// verified suffix [B] (even with external tail append [B, C]) shifts overlays and logs audit.
		applyFixture.handler.pendingRemapMu.Lock()
		applyFixture.handler.pendingRemaps[0].Committed = true
		applyFixture.handler.pendingRemapMu.Unlock()
		resp, body = doJSON(t, applyFixture.client, http.MethodPost, applyRemapsURL+"/apply-shift-delete/resolve",
			fmt.Sprintf(`{"action":"apply_shift","expected_config_version":%q,"expected_membership_tokens":%s}`, applyPending.Remaps[0].ConfigVersion, applyTokJSON))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("confirmed committed apply_shift = %d %s, want 200", resp.StatusCode, body)
		}
		applyNames := applyFixture.handler.loadProviderNames(ctx)
		if applyNames["claude-0"] != "Survived B" || applyNames["claude-1"] != "" {
			t.Fatalf("apply_shift did not shift overlays cleanly: %#v", applyNames)
		}
		if applyFixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("apply_shift left pending remap behind")
		}
		// Verify audit events were recorded for the operator resolution.
		auditEvents, err := applyFixture.handler.repo.ListAuditEvents(ctx, 20)
		if err != nil {
			t.Fatal(err)
		}
		foundResolveAudit := false
		for _, ev := range auditEvents {
			if ev.Action == "provider.pending_remap.resolve" && ev.TargetID == "apply-shift-delete" && ev.Result == "success" {
				foundResolveAudit = true
				break
			}
		}
		if !foundResolveAudit {
			t.Fatalf("expected success audit event for provider.pending_remap.resolve, got %#v", auditEvents)
		}
		// Keyless openai-compatibility siblings [B(keyed), C(keyless), D(keyless)]: swapping C and D
		// changes live_membership_tokens so pre-swap apply_shift confirmation is rejected with 409.
		compatKeyless := newProviderTestFixture(t)
		compatKeyless.state.mu.Lock()
		compatKeyless.state.storedGroups = map[string][]map[string]any{
			openAICompatibilityFamily: {
				{"name": "compat-b", "base-url": "https://b.example.test/v1", "keys": []any{map[string]any{"api-key": "sk-cb"}}},
				{"name": "compat-c", "base-url": "https://c.example.test/v1", "keys": []any{}},
				{"name": "compat-d", "base-url": "https://d.example.test/v1", "keys": []any{}},
			},
		}
		compatKeyless.state.oaiProviders = []map[string]any{
			{"name": "compat-b", "base-url": "https://b.example.test/v1", "api-key-entries": []any{map[string]any{"api-key": "sk-cb"}}},
			{"name": "compat-c", "base-url": "https://c.example.test/v1"},
			{"name": "compat-d", "base-url": "https://d.example.test/v1"},
		}
		compatKeyless.state.mu.Unlock()
		compatDelIntent := pendingConnectionRemap{
			ID:                 "compat-keyless-del",
			Kind:               pendingRemapDelete,
			Committed:          true,
			TargetFamily:       openAICompatibilityFamily,
			ExpectedIndex:      0,
			OldSize:            1,
			ExpectedCompatName: "compat-deleted",
		}
		if err := compatKeyless.handler.preparePendingConnectionRemap(ctx, &compatDelIntent); err != nil {
			t.Fatal(err)
		}
		compatRemapsURL := compatKeyless.baseURL + providersEndpoint + "/pending-remaps"
		resp, body = getJSON(t, compatKeyless.client, compatRemapsURL)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET compat pending-remaps = %d %s", resp.StatusCode, body)
		}
		var compatPending PendingProviderRemapListResponseDTO
		if err := json.Unmarshal(body, &compatPending); err != nil {
			t.Fatal(err)
		}
		if compatPending.Total != 1 || len(compatPending.Remaps[0].LiveMembershipTokens) != 3 {
			t.Fatalf("expected 3 membership tokens (including keyless compat C and D), got %#v", compatPending)
		}
		preSwapCompatTokJSON, err := json.Marshal(compatPending.Remaps[0].LiveMembershipTokens)
		if err != nil {
			t.Fatal(err)
		}
		// Swap keyless C and D before submitting pre-swap tokens -> must fail with 409 provider_stale_identity.
		compatKeyless.state.mu.Lock()
		compatKeyless.state.storedGroups[openAICompatibilityFamily][1], compatKeyless.state.storedGroups[openAICompatibilityFamily][2] =
			compatKeyless.state.storedGroups[openAICompatibilityFamily][2], compatKeyless.state.storedGroups[openAICompatibilityFamily][1]
		compatKeyless.state.mu.Unlock()
		resp, body = doJSON(t, compatKeyless.client, http.MethodPost, compatRemapsURL+"/compat-keyless-del/resolve",
			fmt.Sprintf(`{"action":"apply_shift","expected_membership_tokens":%s}`, preSwapCompatTokJSON))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("pre-swap keyless compat apply_shift = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}

		// 14b. Keyed openai-compatibility siblings sharing name, API key, proxy, and weight
		// with different endpoints must produce distinct group-bound confirmation tokens:
		// swapping them rejects stale tokens with 409, while unchanged layout passes;
		// indistinguishable compat siblings require expected_config_version confirmation.
		compatKeyed := newProviderTestFixture(t)
		compatKeyed.state.mu.Lock()
		compatKeyed.state.storedGroups = map[string][]map[string]any{
			openAICompatibilityFamily: {
				{"name": "shared-relay", "base-url": "https://one.example.test/v1", "keys": []any{map[string]any{"api-key": "sk-shared-compat", "proxy-url": "http://proxy.test:8080", "weight": 2}}},
				{"name": "shared-relay", "base-url": "https://two.example.test/v1", "keys": []any{map[string]any{"api-key": "sk-shared-compat", "proxy-url": "http://proxy.test:8080", "weight": 2}}},
			},
		}
		compatKeyed.state.oaiProviders = []map[string]any{
			{"name": "shared-relay", "base-url": "https://one.example.test/v1", "api-key-entries": []any{map[string]any{"api-key": "sk-shared-compat", "proxy-url": "http://proxy.test:8080", "weight": 2}}},
			{"name": "shared-relay", "base-url": "https://two.example.test/v1", "api-key-entries": []any{map[string]any{"api-key": "sk-shared-compat", "proxy-url": "http://proxy.test:8080", "weight": 2}}},
		}
		compatKeyed.state.mu.Unlock()
		w2 := 2
		compatKeyedOne := management.OpenAICompatibility{Name: "shared-relay", BaseURL: "https://one.example.test/v1", APIKeyEntries: []management.APIKeyEntry{{APIKey: "sk-shared-compat", ProxyURL: "http://proxy.test:8080", Weight: &w2}}}
		compatKeyedTwo := management.OpenAICompatibility{Name: "shared-relay", BaseURL: "https://two.example.test/v1", APIKeyEntries: []management.APIKeyEntry{{APIKey: "sk-shared-compat", ProxyURL: "http://proxy.test:8080", Weight: &w2}}}
		compatKeyedIntent := pendingConnectionRemap{
			ID:                 "compat-keyed-del",
			Kind:               pendingRemapDelete,
			Committed:          true,
			TargetFamily:       openAICompatibilityFamily,
			ExpectedIndex:      0,
			OldSize:            1,
			ExpectedCompatName: "compat-deleted",
			ExpectedAfterCompat: []pendingCompatExpectation{
				{
					Name:                compatKeyedOne.Name,
					EndpointFingerprint: providerEndpointFingerprint(compatKeyed.handler.cipher, management.ConfigKeyFamily(openAICompatibilityFamily), compatKeyedOne.BaseURL),
					GroupFingerprint:    openAICompatPendingRemapGroupToken(compatKeyed.handler.cipher, compatKeyedOne),
					Keys:                buildPendingRemapKeysForCompat(compatKeyed.handler.cipher, compatKeyedOne.Name, compatKeyedOne),
				},
				{
					Name:                compatKeyedTwo.Name,
					EndpointFingerprint: providerEndpointFingerprint(compatKeyed.handler.cipher, management.ConfigKeyFamily(openAICompatibilityFamily), compatKeyedTwo.BaseURL),
					GroupFingerprint:    openAICompatPendingRemapGroupToken(compatKeyed.handler.cipher, compatKeyedTwo),
					Keys:                buildPendingRemapKeysForCompat(compatKeyed.handler.cipher, compatKeyedTwo.Name, compatKeyedTwo),
				},
			},
		}
		if err := compatKeyed.handler.preparePendingConnectionRemap(ctx, &compatKeyedIntent); err != nil {
			t.Fatal(err)
		}
		compatKeyedURL := compatKeyed.baseURL + providersEndpoint + "/pending-remaps"
		resp, body = getJSON(t, compatKeyed.client, compatKeyedURL)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET keyed compat pending-remaps = %d %s", resp.StatusCode, body)
		}
		var compatKeyedPending PendingProviderRemapListResponseDTO
		if err := json.Unmarshal(body, &compatKeyedPending); err != nil {
			t.Fatal(err)
		}
		if compatKeyedPending.Total != 1 || len(compatKeyedPending.Remaps[0].LiveMembershipTokens) != 2 {
			t.Fatalf("unexpected keyed compat pending-remaps: %#v", compatKeyedPending)
		}
		ktoks := compatKeyedPending.Remaps[0].LiveMembershipTokens
		if ktoks[0] == "" || ktoks[1] == "" || ktoks[0] == ktoks[1] {
			t.Fatalf("expected distinct non-empty group-bound compat tokens for different endpoints, got %#v", ktoks)
		}
		preSwapKeyedTokJSON, err := json.Marshal(ktoks)
		if err != nil {
			t.Fatal(err)
		}
		// Reorder the two same-name/same-key compat groups -> pre-swap tokens must fail with 409.
		compatKeyed.state.mu.Lock()
		compatKeyed.state.storedGroups[openAICompatibilityFamily][0], compatKeyed.state.storedGroups[openAICompatibilityFamily][1] =
			compatKeyed.state.storedGroups[openAICompatibilityFamily][1], compatKeyed.state.storedGroups[openAICompatibilityFamily][0]
		compatKeyed.state.mu.Unlock()
		resp, body = doJSON(t, compatKeyed.client, http.MethodPost, compatKeyedURL+"/compat-keyed-del/resolve",
			fmt.Sprintf(`{"action":"apply_shift","expected_membership_tokens":%s}`, preSwapKeyedTokJSON))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("reordered keyed compat apply_shift = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		// Restore the expected suffix order and submit its current tokens -> succeeds with 200.
		compatKeyed.state.mu.Lock()
		compatKeyed.state.storedGroups[openAICompatibilityFamily][0], compatKeyed.state.storedGroups[openAICompatibilityFamily][1] =
			compatKeyed.state.storedGroups[openAICompatibilityFamily][1], compatKeyed.state.storedGroups[openAICompatibilityFamily][0]
		compatKeyed.state.mu.Unlock()
		resp, body = doJSON(t, compatKeyed.client, http.MethodPost, compatKeyedURL+"/compat-keyed-del/resolve",
			fmt.Sprintf(`{"action":"apply_shift","expected_membership_tokens":%s}`, preSwapKeyedTokJSON))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("unchanged keyed compat apply_shift = %d %s, want 200", resp.StatusCode, body)
		}
		// Indistinguishable compat groups must emit blank tokens and require expected_config_version.
		compatTwinEntry := management.OpenAICompatibility{Name: "twin-relay", BaseURL: "https://twin.example.test/v1", APIKeyEntries: []management.APIKeyEntry{{APIKey: "sk-twin"}}}
		compatTwinExp := pendingCompatExpectation{
			Name:                compatTwinEntry.Name,
			EndpointFingerprint: providerEndpointFingerprint(compatKeyed.handler.cipher, management.ConfigKeyFamily(openAICompatibilityFamily), compatTwinEntry.BaseURL),
			GroupFingerprint:    openAICompatPendingRemapGroupToken(compatKeyed.handler.cipher, compatTwinEntry),
			Keys:                buildPendingRemapKeysForCompat(compatKeyed.handler.cipher, compatTwinEntry.Name, compatTwinEntry),
		}
		compatDupIntent := compatKeyedIntent
		compatDupIntent.ID = "compat-indistinguishable-del"
		compatDupIntent.ExpectedAfterCompat = []pendingCompatExpectation{compatTwinExp, compatTwinExp}
		compatKeyed.state.mu.Lock()
		compatKeyed.state.storedGroups[openAICompatibilityFamily] = []map[string]any{
			{"name": "twin-relay", "base-url": "https://twin.example.test/v1", "keys": []any{map[string]any{"api-key": "sk-twin"}}},
			{"name": "twin-relay", "base-url": "https://twin.example.test/v1", "keys": []any{map[string]any{"api-key": "sk-twin"}}},
		}
		compatKeyed.state.mu.Unlock()
		if err := compatKeyed.handler.preparePendingConnectionRemap(ctx, &compatDupIntent); err != nil {
			t.Fatal(err)
		}
		resp, body = getJSON(t, compatKeyed.client, compatKeyedURL)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET indistinguishable compat pending-remaps = %d %s", resp.StatusCode, body)
		}
		if err := json.Unmarshal(body, &compatKeyedPending); err != nil {
			t.Fatal(err)
		}
		if len(compatKeyedPending.Remaps) != 1 || len(compatKeyedPending.Remaps[0].LiveMembershipTokens) != 2 ||
			compatKeyedPending.Remaps[0].LiveMembershipTokens[0] != "" || compatKeyedPending.Remaps[0].LiveMembershipTokens[1] != "" {
			t.Fatalf("expected blank tokens for indistinguishable compat groups, got %#v", compatKeyedPending.Remaps)
		}
		resp, body = doJSON(t, compatKeyed.client, http.MethodPost, compatKeyedURL+"/compat-indistinguishable-del/resolve",
			`{"action":"apply_shift","expected_membership_tokens":["",""]}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("token-only apply_shift on indistinguishable compat groups = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		resp, body = doJSON(t, compatKeyed.client, http.MethodPost, compatKeyedURL+"/compat-indistinguishable-del/resolve",
			fmt.Sprintf(`{"action":"apply_shift","expected_config_version":%q}`, compatKeyedPending.Remaps[0].ConfigVersion))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("config-version-confirmed apply_shift on indistinguishable compat groups = %d %s, want 200", resp.StatusCode, body)
		}
		// Deleting a later compat connection preceded by a blank-key compat predecessor
		// (keys:[{"api-key":""}]) must verify prefix readback cleanly instead of failing with 502.
		compatBlankPrefix := newProviderTestFixture(t)
		compatBlankPrefix.state.mu.Lock()
		compatBlankPrefix.state.storedGroups = map[string][]map[string]any{
			openAICompatibilityFamily: {
				{"name": "local-ollama", "base-url": "http://127.0.0.1:11434/v1", "keys": []any{map[string]any{"api-key": ""}}},
				{"name": "tail-relay", "base-url": "https://tail.example.test/v1", "keys": []any{map[string]any{"api-key": "sk-tail-compat", "auth_index": "idx-tail-c"}}},
			},
		}
		compatBlankPrefix.state.oaiProviders = []map[string]any{
			{"name": "local-ollama", "base-url": "http://127.0.0.1:11434/v1", "api-key-entries": []any{map[string]any{"api-key": ""}}},
			{"name": "tail-relay", "base-url": "https://tail.example.test/v1", "api-key-entries": []any{map[string]any{"api-key": "sk-tail-compat", "auth-index": "idx-tail-c"}}},
		}
		compatBlankPrefix.state.mu.Unlock()
		resp, body = doJSON(t, compatBlankPrefix.client, http.MethodDelete, compatBlankPrefix.baseURL+providersEndpoint+"/openai-compat-1?connection=true&expected_auth_index=idx-tail-c&expected_auth_indexes=idx-tail-c", "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("delete compat tail after blank-key predecessor = %d %s, want 200", resp.StatusCode, body)
		}
		if compatBlankPrefix.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("delete compat tail after blank-key predecessor left pending remap behind")
		}

		// 14c. Manual discard/apply_shift MUST refuse uncommitted intents while the original
		// gateway PATCH may still be in flight, and succeed once the in-flight window elapses.
		inFlightManual := newProviderTestFixture(t)
		nowTime := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		inFlightManual.handler.nowFn = func() time.Time { return nowTime }
		inFlightManual.state.mu.Lock()
		inFlightManual.state.storedGroups = map[string][]map[string]any{
			"claude": {
				{"name": "c-live", "base-url": "https://api.anthropic.com", "priority": 1, "keys": []any{map[string]any{"api-key": "sk-inflight"}}},
			},
		}
		inFlightManual.state.claudeProviders = flattenGroups("claude", inFlightManual.state.storedGroups["claude"], nil)
		inFlightManual.state.mu.Unlock()
		inFlightManualIntent := pendingConnectionRemap{
			ID:               "manual-inflight-guard",
			Kind:             pendingRemapDelete,
			Committed:        false,
			BootID:           inFlightManual.handler.instanceBootID(),
			PreparedAtUnixMS: nowTime.UnixMilli(),
			TargetFamily:     string(management.ConfigFamilyClaude),
			ExpectedIndex:    0,
			OldSize:          1,
			ExpectedKeys:     buildPendingRemapExactKeysForNative(inFlightManual.handler.cipher, management.ConfigFamilyClaude, []management.ConfigAPIKey{{APIKey: "sk-other-gone", BaseURL: "https://api.anthropic.com", Priority: &p1}}),
		}
		if err := inFlightManual.handler.preparePendingConnectionRemap(ctx, &inFlightManualIntent); err != nil {
			t.Fatal(err)
		}
		inFlightURL := inFlightManual.baseURL + providersEndpoint + "/pending-remaps"
		resp, body = getJSON(t, inFlightManual.client, inFlightURL)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET in-flight pending-remaps = %d %s", resp.StatusCode, body)
		}
		var inFlightList PendingProviderRemapListResponseDTO
		if err := json.Unmarshal(body, &inFlightList); err != nil {
			t.Fatal(err)
		}
		if len(inFlightList.Remaps) != 1 || inFlightList.Remaps[0].ManualResolutionReady || inFlightList.Remaps[0].ManualResolutionAllowedAtUnixMS <= nowTime.UnixMilli() {
			t.Fatalf("expected manual_resolution_ready=false while in flight, got %#v", inFlightList.Remaps)
		}
		inFlightTokJSON, err := json.Marshal(inFlightList.Remaps[0].LiveMembershipTokens)
		if err != nil {
			t.Fatal(err)
		}
		// Both discard and apply_shift must reject with 409 provider_metadata_unverified while in flight.
		resp, body = doJSON(t, inFlightManual.client, http.MethodPost, inFlightURL+"/manual-inflight-guard/resolve",
			fmt.Sprintf(`{"action":"discard","expected_config_version":%q,"expected_membership_tokens":%s}`, inFlightList.Remaps[0].ConfigVersion, inFlightTokJSON))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("in-flight manual discard = %d %s, want 409 %s", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		resp, body = doJSON(t, inFlightManual.client, http.MethodPost, inFlightURL+"/manual-inflight-guard/resolve",
			fmt.Sprintf(`{"action":"apply_shift","expected_config_version":%q,"expected_membership_tokens":%s}`, inFlightList.Remaps[0].ConfigVersion, inFlightTokJSON))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("in-flight manual apply_shift = %d %s, want 409 %s", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		if !inFlightManual.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("in-flight manual resolve unexpectedly removed pending remap")
		}
		// Advance clock past the in-flight window -> manual_resolution_ready becomes true and discard succeeds.
		nowTime = nowTime.Add(inFlightManual.handler.pendingPreparedInFlightWindow() + time.Second)
		resp, body = getJSON(t, inFlightManual.client, inFlightURL)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET expired in-flight pending-remaps = %d %s", resp.StatusCode, body)
		}
		if err := json.Unmarshal(body, &inFlightList); err != nil {
			t.Fatal(err)
		}
		if len(inFlightList.Remaps) != 1 || !inFlightList.Remaps[0].ManualResolutionReady {
			t.Fatalf("expected manual_resolution_ready=true after in-flight window, got %#v", inFlightList.Remaps)
		}
		resp, body = doJSON(t, inFlightManual.client, http.MethodPost, inFlightURL+"/manual-inflight-guard/resolve",
			fmt.Sprintf(`{"action":"discard","expected_config_version":%q,"expected_membership_tokens":%s}`, inFlightList.Remaps[0].ConfigVersion, inFlightTokJSON))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("post-window manual discard = %d %s, want 200", resp.StatusCode, body)
		}

		// 14d. Newly admitted same-key uncommitted delete: even if an external editor removes
		// predecessor P and edits surviving target S to match P's exact saved configuration
		// (so source S is absent, count matches, prefix P matches, and successor N matches),
		// automatic recovery MUST hold pending (never auto-shifting overlays) until an operator
		// explicitly resolves it after the in-flight window.
		sameKeyShift := newProviderTestFixture(t)
		sameKeyShift.state.mu.Lock()
		sameKeyShift.state.storedGroups = map[string][]map[string]any{
			"claude": {
				{"name": "c-p", "base-url": "https://api.anthropic.com", "priority": 1, "keys": []any{map[string]any{"api-key": "sk-same-rec", "auth_index": "idx-same"}}},
				{"name": "c-s", "base-url": "https://api.anthropic.com", "priority": 2, "keys": []any{map[string]any{"api-key": "sk-same-rec", "auth_index": "idx-same"}}},
				{"name": "c-n", "base-url": "https://other.example.test/v1", "priority": 5, "keys": []any{map[string]any{"api-key": "sk-next-rec", "auth_index": "idx-next"}}},
			},
		}
		sameKeyShift.state.claudeProviders = flattenGroups("claude", sameKeyShift.state.storedGroups["claude"], []map[string]any{
			{"api-key": "sk-same-rec", "auth-index": "idx-same"},
			{"api-key": "sk-same-rec", "auth-index": "idx-same"},
			{"api-key": "sk-next-rec", "auth-index": "idx-next"},
		})
		sameKeyShift.state.mu.Unlock()
		if err := sameKeyShift.handler.repo.PutPreference(ctx, repository.PreferenceProviderNames, `{"claude-0":"Pred P","claude-1":"Target S","claude-2":"Succ N"}`); err != nil {
			t.Fatal(err)
		}
		// Read scoped token for claude-1 and inject a 502 on the PATCH so deleteConfigKeyConnection
		// persists an uncommitted write-ahead delete intent with RequireManualUncommittedDeleteConfirm=true.
		resp, body = getJSON(t, sameKeyShift.client, sameKeyShift.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET same-key providers = %d %s", resp.StatusCode, body)
		}
		var sameKeyList ManagementProviderListResponseDTO
		if err := json.Unmarshal(body, &sameKeyList); err != nil {
			t.Fatal(err)
		}
		var targetSToken string
		for _, item := range sameKeyList.Providers {
			if item.ID == "claude-1" && len(item.MembershipTokens) == 1 {
				targetSToken = item.MembershipTokens[0]
				break
			}
		}
		if targetSToken == "" {
			t.Fatalf("missing membership token for claude-1: %#v", sameKeyList.Providers)
		}
		sameKeyShift.state.mu.Lock()
		sameKeyShift.state.patchStatusOverride = http.StatusBadGateway
		sameKeyShift.state.mu.Unlock()
		resp, body = doJSON(t, sameKeyShift.client, http.MethodDelete, sameKeyShift.baseURL+providersEndpoint+"/claude-1?connection=true&expected_auth_index=idx-same&expected_auth_indexes="+targetSToken, "")
		if resp.StatusCode != http.StatusBadGateway {
			t.Fatalf("ambiguous same-key delete = %d %s, want 502", resp.StatusCode, body)
		}
		sameKeyShift.state.mu.Lock()
		sameKeyShift.state.patchStatusOverride = 0
		// External CPA writer deletes predecessor P and edits surviving S's priority 2 -> 1
		// so the remaining layout [P-copy, N] matches ExpectedBeforeKeys=[P], ExpectedNextKey=N,
		// ExpectedFamilyLen=2, with S absent!
		sameKeyShift.state.storedGroups["claude"] = []map[string]any{
			{"name": "c-p", "base-url": "https://api.anthropic.com", "priority": 1, "keys": []any{map[string]any{"api-key": "sk-same-rec", "auth_index": "idx-same"}}},
			{"name": "c-n", "base-url": "https://other.example.test/v1", "priority": 5, "keys": []any{map[string]any{"api-key": "sk-next-rec", "auth_index": "idx-next"}}},
		}
		sameKeyShift.state.claudeProviders = flattenGroups("claude", sameKeyShift.state.storedGroups["claude"], []map[string]any{
			{"api-key": "sk-same-rec", "auth-index": "idx-same"},
			{"api-key": "sk-next-rec", "auth-index": "idx-next"},
		})
		sameKeyShift.state.configETagOverride = `"1111111111111111111111111111111111111111111111111111111111111111"`
		sameKeyShift.state.mu.Unlock()
		sameKeyShift.handler.startTime = time.Now().Add(-time.Minute)
		sameKeyShift.handler.pendingRemapMu.Lock()
		if len(sameKeyShift.handler.pendingRemaps) != 1 || !sameKeyShift.handler.pendingRemaps[0].RequireManualUncommittedDeleteConfirm {
			t.Fatalf("expected persisted same-key delete intent with RequireManualUncommittedDeleteConfirm=true, got %#v", sameKeyShift.handler.pendingRemaps)
		}
		sameKeyShift.handler.pendingRemaps[0].BootID = "crashed-boot"
		sameKeyShift.handler.pendingRemaps[0].PreparedAtUnixMS = time.Now().Add(-time.Minute).UnixMilli()
		sameKeyShift.handler.pendingRemapMu.Unlock()
		sameKeyClient, err := sameKeyShift.handler.capabilityClient(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if sameKeyShift.handler.reconcilePendingConnectionRemapsWithClient(ctx, sameKeyClient) {
			t.Fatal("automatic recovery unexpectedly shifted overlays for uncommitted same-key delete")
		}
		if !sameKeyShift.handler.hasPendingConnectionRemapsFor(ctx, "claude") {
			t.Fatal("automatic recovery unexpectedly cleared uncommitted same-key delete intent")
		}
		sameKeyNames := sameKeyShift.handler.loadProviderNames(ctx)
		if sameKeyNames["claude-0"] != "Pred P" || sameKeyNames["claude-1"] != "Target S" || sameKeyNames["claude-2"] != "Succ N" {
			t.Fatalf("uncommitted same-key delete recovery mutated overlays: %#v", sameKeyNames)
		}
		resp, body = getJSON(t, sameKeyShift.client, sameKeyShift.baseURL+providersEndpoint+"/pending-remaps")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET same-key pending-remaps = %d %s", resp.StatusCode, body)
		}
		var sameKeyRemaps PendingProviderRemapListResponseDTO
		if err := json.Unmarshal(body, &sameKeyRemaps); err != nil {
			t.Fatal(err)
		}
		if len(sameKeyRemaps.Remaps) != 1 || sameKeyRemaps.Remaps[0].Status != pendingRemapStatusAmbiguousDelete || !sameKeyRemaps.Remaps[0].ManualResolutionReady {
			t.Fatalf("expected ambiguous_delete with manual_resolution_ready=true, got %#v", sameKeyRemaps.Remaps)
		}

		// 14e. OpenAI-compatibility distinct-prefix siblings with blank keys (keys:[{"api-key":""}]):
		// exercise the real DELETE handler with an injected ambiguous PATCH failure so we verify
		// deleteProviderWithGuard records ExpectedCompatGroupFingerprint, ExpectedAfterCompat, and
		// RequireManualUncommittedDeleteConfirm=true. If CPA applied the delete of [0] (prefix:"a"),
		// surviving sibling [1] (prefix:"b") MUST NOT match the deleted source and discard the owed
		// overlay shift; it must stay pending for audited operator apply_shift.
		compatPrefixDel := newProviderTestFixture(t)
		compatPrefixDel.handler.startTime = time.Now().Add(-time.Minute)
		compatPrefixDel.state.mu.Lock()
		compatPrefixDel.state.storedGroups = map[string][]map[string]any{
			openAICompatibilityFamily: {
				{"name": "local-relay", "base-url": "http://127.0.0.1:11434/v1", "prefix": "a", "keys": []any{map[string]any{"api-key": "", "auth_index": "compat-blank-a"}}},
				{"name": "local-relay", "base-url": "http://127.0.0.1:11434/v1", "prefix": "b", "keys": []any{map[string]any{"api-key": "", "auth_index": "compat-blank-b"}}},
				{"name": "tail-relay", "base-url": "https://tail.example.test/v1", "keys": []any{map[string]any{"api-key": "sk-tail-c", "auth_index": "compat-tail-c"}}},
			},
		}
		compatPrefixDel.state.oaiProviders = []map[string]any{
			{"name": "local-relay", "base-url": "http://127.0.0.1:11434/v1", "prefix": "a", "api-key-entries": []any{map[string]any{"api-key": "", "auth-index": "compat-blank-a"}}},
			{"name": "local-relay", "base-url": "http://127.0.0.1:11434/v1", "prefix": "b", "api-key-entries": []any{map[string]any{"api-key": "", "auth-index": "compat-blank-b"}}},
			{"name": "tail-relay", "base-url": "https://tail.example.test/v1", "api-key-entries": []any{map[string]any{"api-key": "sk-tail-c", "auth-index": "compat-tail-c"}}},
		}
		compatPrefixDel.state.mu.Unlock()
		if err := compatPrefixDel.handler.repo.PutPreference(ctx, repository.PreferenceProviderNames, `{"openai-compat-0":"Prefix A","openai-compat-1":"Prefix B","openai-compat-2":"Tail C"}`); err != nil {
			t.Fatal(err)
		}
		// Inject a 502 on the PATCH so deleteProviderWithGuard prepares the uncommitted intent.
		compatPrefixDel.state.mu.Lock()
		compatPrefixDel.state.patchStatusOverride = http.StatusBadGateway
		compatPrefixDel.state.mu.Unlock()
		resp, body = doJSON(t, compatPrefixDel.client, http.MethodDelete, compatPrefixDel.baseURL+providersEndpoint+"/openai-compat-0?connection=true&expected_auth_index=compat-blank-a&expected_auth_indexes=compat-blank-a", "")
		if resp.StatusCode != http.StatusBadGateway {
			t.Fatalf("ambiguous blank-key compat delete = %d %s, want 502", resp.StatusCode, body)
		}
		compatPrefixDel.handler.pendingRemapMu.Lock()
		if len(compatPrefixDel.handler.pendingRemaps) != 1 ||
			compatPrefixDel.handler.pendingRemaps[0].ExpectedCompatGroupFingerprint == "" ||
			!compatPrefixDel.handler.pendingRemaps[0].RequireManualUncommittedDeleteConfirm ||
			len(compatPrefixDel.handler.pendingRemaps[0].ExpectedAfterCompat) != 2 {
			t.Fatalf("deleteProviderWithGuard did not record full compat delete expectations: %#v", compatPrefixDel.handler.pendingRemaps)
		}
		compatPrefixIntentID := compatPrefixDel.handler.pendingRemaps[0].ID
		compatPrefixDel.handler.pendingRemaps[0].BootID = "crashed-boot"
		compatPrefixDel.handler.pendingRemaps[0].PreparedAtUnixMS = time.Now().Add(-time.Minute).UnixMilli()
		compatPrefixDel.handler.pendingRemapMu.Unlock()
		// Simulate CPA applying the delete of prefix:"a" (advancing ETag) while OMC missed the response.
		compatPrefixDel.state.mu.Lock()
		compatPrefixDel.state.patchStatusOverride = 0
		compatPrefixDel.state.storedGroups[openAICompatibilityFamily] = compatPrefixDel.state.storedGroups[openAICompatibilityFamily][1:]
		compatPrefixDel.state.oaiProviders = compatPrefixDel.state.oaiProviders[1:]
		compatPrefixDel.state.configETagOverride = `"3333333333333333333333333333333333333333333333333333333333333333"`
		compatPrefixDel.state.mu.Unlock()
		compatPrefixClient, err := compatPrefixDel.handler.capabilityClient(ctx)
		if err != nil {
			t.Fatal(err)
		}
		// Recovery must keep pending rather than matching prefix:"b" as source and discarding the owed remap!
		if compatPrefixDel.handler.reconcilePendingConnectionRemapsWithClient(ctx, compatPrefixClient) {
			t.Fatal("automatic recovery unexpectedly applied uncommitted blank-key compat sibling delete")
		}
		if !compatPrefixDel.handler.hasPendingConnectionRemapsFor(ctx, openAICompatibilityFamily) {
			t.Fatal("automatic recovery erroneously discarded owed blank-key compat delete remap")
		}
		compatPrefixURL := compatPrefixDel.baseURL + providersEndpoint + "/pending-remaps"
		resp, body = getJSON(t, compatPrefixDel.client, compatPrefixURL)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET compat prefix pending-remaps = %d %s", resp.StatusCode, body)
		}
		var compatPrefixList PendingProviderRemapListResponseDTO
		if err := json.Unmarshal(body, &compatPrefixList); err != nil {
			t.Fatal(err)
		}
		if len(compatPrefixList.Remaps) != 1 || compatPrefixList.Remaps[0].Status != pendingRemapStatusAmbiguousDelete ||
			compatPrefixList.Remaps[0].SourcePresent == nil || *compatPrefixList.Remaps[0].SourcePresent ||
			compatPrefixList.Remaps[0].NextMatches == nil || !*compatPrefixList.Remaps[0].NextMatches ||
			!compatPrefixList.Remaps[0].ManualResolutionReady {
			t.Fatalf("unexpected compat prefix pending remap diagnostics: %#v", compatPrefixList.Remaps)
		}
		compatPrefixTokJSON, err := json.Marshal(compatPrefixList.Remaps[0].LiveMembershipTokens)
		if err != nil {
			t.Fatal(err)
		}
		// Because the blank-key compat delete was never acknowledged by CPA (Committed=false),
		// apply_shift must refuse with 409 provider_metadata_unverified; once committed (or if
		// operator verifies overlays and uses discard), resolution succeeds cleanly.
		resp, body = doJSON(t, compatPrefixDel.client, http.MethodPost, compatPrefixURL+"/"+compatPrefixIntentID+"/resolve",
			fmt.Sprintf(`{"action":"apply_shift","expected_membership_tokens":%s}`, compatPrefixTokJSON))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("uncommitted blank-key compat apply_shift = %d %s, want 409 %s", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		compatPrefixDel.handler.pendingRemapMu.Lock()
		compatPrefixDel.handler.pendingRemaps[0].Committed = true
		compatPrefixDel.handler.pendingRemapMu.Unlock()
		resp, body = doJSON(t, compatPrefixDel.client, http.MethodPost, compatPrefixURL+"/"+compatPrefixIntentID+"/resolve",
			fmt.Sprintf(`{"action":"apply_shift","expected_membership_tokens":%s}`, compatPrefixTokJSON))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("confirmed committed apply_shift for blank-key compat sibling delete = %d %s, want 200", resp.StatusCode, body)
		}
		compatPrefixNames := compatPrefixDel.handler.loadProviderNames(ctx)
		if compatPrefixNames["openai-compat-0"] != "Prefix B" || compatPrefixNames["openai-compat-1"] != "Tail C" || compatPrefixNames["openai-compat-2"] != "" {
			t.Fatalf("blank-key compat apply_shift did not shift overlays cleanly: %#v", compatPrefixNames)
		}

		// 14f. Post-restart grace measured from process startup AND CPA-side BaseConfigVersion fencing:
		// (1) An intent prepared 5 minutes ago on a crashed process must still wait a full
		//     pendingPreparedRestartGrace after the new process starts.
		// (2) Even after the grace window elapses, manual discard MUST refuse while CPA's live
		//     strong ETag still matches the intent's BaseConfigVersion If-Match precondition.
		// (3) Once CPA's config revision moves on, manual discard succeeds.
		fenceFixture := newProviderTestFixture(t)
		fenceNow := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
		fenceFixture.handler.startTime = fenceNow.Add(-time.Second)
		fenceFixture.handler.nowFn = func() time.Time { return fenceNow }
		fenceFixture.state.mu.Lock()
		fenceFixture.state.storedGroups = map[string][]map[string]any{
			"claude": {
				{"name": "c-fence", "base-url": "https://api.anthropic.com", "priority": 1, "keys": []any{map[string]any{"api-key": "sk-fence"}}},
			},
		}
		fenceFixture.state.claudeProviders = flattenGroups("claude", fenceFixture.state.storedGroups["claude"], nil)
		fenceFixture.state.mu.Unlock()
		fenceClient, err := fenceFixture.handler.capabilityClient(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, liveFenceETag, err := fenceClient.StoredKeyGroupsWithETag(ctx, management.ConfigFamilyClaude)
		if err != nil || liveFenceETag == "" {
			t.Fatalf("read initial fence ETag: etag=%q err=%v", liveFenceETag, err)
		}
		fenceIntent := pendingConnectionRemap{
			ID:                "fence-discard-guard",
			Kind:              pendingRemapDelete,
			Committed:         false,
			BootID:            "crashed-boot",
			BaseConfigVersion: liveFenceETag,
			PreparedAtUnixMS:  fenceNow.Add(-5 * time.Minute).UnixMilli(),
			TargetFamily:      string(management.ConfigFamilyClaude),
			ExpectedIndex:     0,
			OldSize:           1,
			ExpectedKeys:      buildPendingRemapExactKeysForNative(fenceFixture.handler.cipher, management.ConfigFamilyClaude, []management.ConfigAPIKey{{APIKey: "sk-fence", BaseURL: "https://api.anthropic.com", Priority: &p1}}),
		}
		if err := fenceFixture.handler.preparePendingConnectionRemap(ctx, &fenceIntent); err != nil {
			t.Fatal(err)
		}
		fenceURL := fenceFixture.baseURL + providersEndpoint + "/pending-remaps"
		resp, body = getJSON(t, fenceFixture.client, fenceURL)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET fence pending-remaps = %d %s", resp.StatusCode, body)
		}
		var fenceList PendingProviderRemapListResponseDTO
		if err := json.Unmarshal(body, &fenceList); err != nil {
			t.Fatal(err)
		}
		if len(fenceList.Remaps) != 1 || fenceList.Remaps[0].ManualResolutionReady {
			t.Fatalf("expected manual_resolution_ready=false within post-restart boot grace, got %#v", fenceList.Remaps)
		}
		fenceTokJSON, err := json.Marshal(fenceList.Remaps[0].LiveMembershipTokens)
		if err != nil {
			t.Fatal(err)
		}
		// (1) Still within post-boot restart grace -> 409 provider_metadata_unverified.
		resp, body = doJSON(t, fenceFixture.client, http.MethodPost, fenceURL+"/fence-discard-guard/resolve",
			fmt.Sprintf(`{"action":"discard","expected_config_version":%q,"expected_membership_tokens":%s}`, fenceList.Remaps[0].ConfigVersion, fenceTokJSON))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("discard inside post-boot restart grace = %d %s, want 409 %s", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		// (2) Advance past post-boot restart grace while CPA ETag STILL equals BaseConfigVersion -> still 409!
		fenceNow = fenceNow.Add(pendingPreparedRestartGrace + time.Second)
		resp, body = getJSON(t, fenceFixture.client, fenceURL)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET fence pending-remaps after grace = %d %s", resp.StatusCode, body)
		}
		if err := json.Unmarshal(body, &fenceList); err != nil {
			t.Fatal(err)
		}
		if len(fenceList.Remaps) != 1 || fenceList.Remaps[0].ManualResolutionReady {
			t.Fatalf("expected manual_resolution_ready=false while CPA ETag still equals BaseConfigVersion, got %#v", fenceList.Remaps)
		}
		resp, body = doJSON(t, fenceFixture.client, http.MethodPost, fenceURL+"/fence-discard-guard/resolve",
			fmt.Sprintf(`{"action":"discard","expected_config_version":%q,"expected_membership_tokens":%s}`, fenceList.Remaps[0].ConfigVersion, fenceTokJSON))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("discard while CPA ETag equals BaseConfigVersion = %d %s, want 409 %s", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		// (3) External edit advances CPA's config revision (fencing BaseConfigVersion) -> discard now succeeds.
		fenceFixture.state.mu.Lock()
		fenceFixture.state.storedGroups["claude"][0]["priority"] = 3
		fenceFixture.state.claudeProviders = flattenGroups("claude", fenceFixture.state.storedGroups["claude"], nil)
		fenceFixture.state.configETagOverride = `"2222222222222222222222222222222222222222222222222222222222222222"`
		fenceFixture.state.mu.Unlock()
		resp, body = getJSON(t, fenceFixture.client, fenceURL)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET fence pending-remaps after external edit = %d %s", resp.StatusCode, body)
		}
		if err := json.Unmarshal(body, &fenceList); err != nil {
			t.Fatal(err)
		}
		if len(fenceList.Remaps) != 1 || !fenceList.Remaps[0].ManualResolutionReady {
			t.Fatalf("expected manual_resolution_ready=true after CPA ETag advanced, got %#v", fenceList.Remaps)
		}
		fenceTokJSON, err = json.Marshal(fenceList.Remaps[0].LiveMembershipTokens)
		if err != nil {
			t.Fatal(err)
		}
		resp, body = doJSON(t, fenceFixture.client, http.MethodPost, fenceURL+"/fence-discard-guard/resolve",
			fmt.Sprintf(`{"action":"discard","expected_config_version":%q,"expected_membership_tokens":%s}`, fenceList.Remaps[0].ConfigVersion, fenceTokJSON))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("fenced manual discard = %d %s, want 200", resp.StatusCode, body)
		}

		// 14g. apply_shift MUST reject when an external in-place edit changed the surviving source's
		// priority so its saved exact fingerprint disappeared while the expected successor does NOT
		// occupy the delete index (next_matches=false), preserving overlays until operator uses discard.
		inPlaceEditFixture := newProviderTestFixture(t)
		inPlaceEditFixture.handler.startTime = time.Now().Add(-time.Minute)
		inPlaceEditFixture.state.mu.Lock()
		inPlaceEditFixture.state.storedGroups = map[string][]map[string]any{
			"claude": {
				{"name": "c-a", "base-url": "https://api.anthropic.com", "priority": 3, "keys": []any{map[string]any{"api-key": "sk-inplace-ab"}}},
				{"name": "c-b", "base-url": "https://api.anthropic.com", "priority": 5, "keys": []any{map[string]any{"api-key": "sk-inplace-ab"}}},
			},
		}
		inPlaceEditFixture.state.claudeProviders = flattenGroups("claude", inPlaceEditFixture.state.storedGroups["claude"], nil)
		inPlaceEditFixture.state.mu.Unlock()
		if err := inPlaceEditFixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderNames, `{"claude-0":"Source A","claude-1":"Successor B"}`); err != nil {
			t.Fatal(err)
		}
		inPlaceA := management.ConfigAPIKey{APIKey: "sk-inplace-ab", BaseURL: "https://api.anthropic.com", Priority: &p1}
		inPlaceB := management.ConfigAPIKey{APIKey: "sk-inplace-ab", BaseURL: "https://api.anthropic.com", Priority: &p5}
		inPlaceBSpec := buildPendingRemapNextKeySpecForNative(inPlaceEditFixture.handler.cipher, management.ConfigFamilyClaude, inPlaceB, []management.ConfigAPIKey{inPlaceA}, nil)
		inPlaceWantLen := 1
		inPlaceIntent := pendingConnectionRemap{
			ID:                                    "inplace-priority-edit-guard",
			Kind:                                  pendingRemapDelete,
			Committed:                             false,
			BootID:                                "crashed-boot",
			BaseConfigVersion:                     "\"old-inplace-etag\"",
			PreparedAtUnixMS:                      time.Now().Add(-time.Minute).UnixMilli(),
			TargetFamily:                          string(management.ConfigFamilyClaude),
			ExpectedIndex:                         0,
			OldSize:                               1,
			ExpectedFamilyLen:                     &inPlaceWantLen,
			ExpectedNextKey:                       &inPlaceBSpec,
			RequireManualUncommittedDeleteConfirm: true,
			ExpectedKeys:                          buildPendingRemapExactKeysForNative(inPlaceEditFixture.handler.cipher, management.ConfigFamilyClaude, []management.ConfigAPIKey{inPlaceA}),
		}
		if err := inPlaceEditFixture.handler.preparePendingConnectionRemap(ctx, &inPlaceIntent); err != nil {
			t.Fatal(err)
		}
		inPlaceURL := inPlaceEditFixture.baseURL + providersEndpoint + "/pending-remaps"
		resp, body = getJSON(t, inPlaceEditFixture.client, inPlaceURL)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET in-place edit pending-remaps = %d %s", resp.StatusCode, body)
		}
		var inPlaceList PendingProviderRemapListResponseDTO
		if err := json.Unmarshal(body, &inPlaceList); err != nil {
			t.Fatal(err)
		}
		if len(inPlaceList.Remaps) != 1 || inPlaceList.Remaps[0].NextMatches == nil || *inPlaceList.Remaps[0].NextMatches {
			t.Fatalf("expected next_matches=false for in-place priority edit, got %#v", inPlaceList.Remaps)
		}
		inPlaceTokJSON, err := json.Marshal(inPlaceList.Remaps[0].LiveMembershipTokens)
		if err != nil {
			t.Fatal(err)
		}
		// Uncommitted in-place edit refuses apply_shift with 409 provider_metadata_unverified;
		// for a committed delete on a 1-entry layout [A'(p3)] where len==index+1 passes and the
		// original source A(p1) is absent, successor identity alone refuses with 409 provider_stale_identity.
		resp, body = doJSON(t, inPlaceEditFixture.client, http.MethodPost, inPlaceURL+"/inplace-priority-edit-guard/resolve",
			fmt.Sprintf(`{"action":"apply_shift","expected_config_version":%q,"expected_membership_tokens":%s}`, inPlaceList.Remaps[0].ConfigVersion, inPlaceTokJSON))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("uncommitted apply_shift on in-place edited source = %d %s, want 409 %s", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		inPlaceEditFixture.state.mu.Lock()
		savedInPlaceGroups := append([]map[string]any(nil), inPlaceEditFixture.state.storedGroups["claude"]...)
		inPlaceEditFixture.state.storedGroups["claude"] = savedInPlaceGroups[:1]
		inPlaceEditFixture.state.claudeProviders = flattenGroups("claude", inPlaceEditFixture.state.storedGroups["claude"], nil)
		inPlaceEditFixture.state.mu.Unlock()
		resp, body = getJSON(t, inPlaceEditFixture.client, inPlaceURL)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET single-entry mismatched successor pending-remaps = %d %s", resp.StatusCode, body)
		}
		var singleMismatchList PendingProviderRemapListResponseDTO
		if err := json.Unmarshal(body, &singleMismatchList); err != nil {
			t.Fatal(err)
		}
		if len(singleMismatchList.Remaps) != 1 || singleMismatchList.Remaps[0].SourcePresent == nil || *singleMismatchList.Remaps[0].SourcePresent ||
			singleMismatchList.Remaps[0].NextMatches == nil || *singleMismatchList.Remaps[0].NextMatches {
			t.Fatalf("expected source_present=false next_matches=false on single-entry priority mismatch, got %#v", singleMismatchList.Remaps)
		}
		singleMismatchTokJSON, err := json.Marshal(singleMismatchList.Remaps[0].LiveMembershipTokens)
		if err != nil {
			t.Fatal(err)
		}
		inPlaceEditFixture.handler.pendingRemapMu.Lock()
		inPlaceEditFixture.handler.pendingRemaps[0].Committed = true
		inPlaceEditFixture.handler.pendingRemapMu.Unlock()
		resp, body = doJSON(t, inPlaceEditFixture.client, http.MethodPost, inPlaceURL+"/inplace-priority-edit-guard/resolve",
			fmt.Sprintf(`{"action":"apply_shift","expected_config_version":%q,"expected_membership_tokens":%s}`, singleMismatchList.Remaps[0].ConfigVersion, singleMismatchTokJSON))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("committed apply_shift on mismatched successor identity = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		inPlaceEditFixture.state.mu.Lock()
		inPlaceEditFixture.state.storedGroups["claude"] = savedInPlaceGroups
		inPlaceEditFixture.state.claudeProviders = flattenGroups("claude", inPlaceEditFixture.state.storedGroups["claude"], nil)
		inPlaceEditFixture.state.mu.Unlock()
		inPlaceEditFixture.handler.pendingRemapMu.Lock()
		inPlaceEditFixture.handler.pendingRemaps[0].Committed = false
		inPlaceEditFixture.handler.pendingRemapMu.Unlock()
		inPlaceNames := inPlaceEditFixture.handler.loadProviderNames(ctx)
		if inPlaceNames["claude-0"] != "Source A" || inPlaceNames["claude-1"] != "Successor B" {
			t.Fatalf("rejected apply_shift mutated overlays: %#v", inPlaceNames)
		}
		// Operator confirms no shift is owed and discards cleanly.
		resp, body = doJSON(t, inPlaceEditFixture.client, http.MethodPost, inPlaceURL+"/inplace-priority-edit-guard/resolve",
			fmt.Sprintf(`{"action":"discard","expected_config_version":%q,"expected_membership_tokens":%s}`, inPlaceList.Remaps[0].ConfigVersion, inPlaceTokJSON))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("confirmed discard after in-place edit = %d %s, want 200", resp.StatusCode, body)
		}

		// 14h. Full-suffix verification on delete remaps: on [S, B, C, D], deleting S records
		// ExpectedAfterKeys=[B, C, D]. Committed apply_shift rejects reordered survivors [B, D, C]
		// (409 provider_stale_identity, next_matches=false), uncommitted apply_shift is refused even
		// on exact shrunk [B, C, D] (409 provider_metadata_unverified), and committed apply_shift
		// succeeds once the exact suffix order [B, C, D] matches.
		suffixFixture := newProviderTestFixture(t)
		suffixFixture.handler.startTime = time.Now().Add(-time.Minute)
		suffixFixture.state.mu.Lock()
		suffixFixture.state.storedGroups = map[string][]map[string]any{
			"claude": {
				{"name": "c-s", "base-url": "https://api.anthropic.com", "priority": 1, "keys": []any{map[string]any{"api-key": "sk-suf-sb", "auth_index": "idx-suf-sb"}}},
				{"name": "c-b", "base-url": "https://api.anthropic.com", "priority": 5, "keys": []any{map[string]any{"api-key": "sk-suf-sb", "auth_index": "idx-suf-sb"}}},
				{"name": "c-c", "base-url": "https://c.example.test/v1", "priority": 1, "keys": []any{map[string]any{"api-key": "sk-suf-c", "auth_index": "idx-suf-c"}}},
				{"name": "c-d", "base-url": "https://d.example.test/v1", "priority": 1, "keys": []any{map[string]any{"api-key": "sk-suf-d", "auth_index": "idx-suf-d"}}},
			},
		}
		suffixFixture.state.claudeProviders = flattenGroups("claude", suffixFixture.state.storedGroups["claude"], []map[string]any{
			{"api-key": "sk-suf-sb", "auth-index": "idx-suf-sb"},
			{"api-key": "sk-suf-sb", "auth-index": "idx-suf-sb"},
			{"api-key": "sk-suf-c", "auth-index": "idx-suf-c"},
			{"api-key": "sk-suf-d", "auth-index": "idx-suf-d"},
		})
		suffixFixture.state.mu.Unlock()
		if err := suffixFixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderNames, `{"claude-0":"Source S","claude-1":"Succ B","claude-2":"Later C","claude-3":"Later D"}`); err != nil {
			t.Fatal(err)
		}
		resp, body = getJSON(t, suffixFixture.client, suffixFixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET suffix providers = %d %s", resp.StatusCode, body)
		}
		var suffixList ManagementProviderListResponseDTO
		if err := json.Unmarshal(body, &suffixList); err != nil {
			t.Fatal(err)
		}
		var suffixTokS string
		for _, item := range suffixList.Providers {
			if item.ID == "claude-0" && len(item.MembershipTokens) == 1 {
				suffixTokS = item.MembershipTokens[0]
				break
			}
		}
		if suffixTokS == "" {
			t.Fatalf("missing membership token for claude-0 in suffix test: %#v", suffixList.Providers)
		}
		suffixFixture.state.mu.Lock()
		suffixFixture.state.patchStatusOverride = http.StatusBadGateway
		suffixFixture.state.mu.Unlock()
		resp, body = doJSON(t, suffixFixture.client, http.MethodDelete, suffixFixture.baseURL+providersEndpoint+"/claude-0?connection=true&expected_auth_index=idx-suf-sb&expected_auth_indexes="+suffixTokS, "")
		if resp.StatusCode != http.StatusBadGateway {
			t.Fatalf("ambiguous suffix delete = %d %s, want 502", resp.StatusCode, body)
		}
		suffixFixture.handler.pendingRemapMu.Lock()
		if len(suffixFixture.handler.pendingRemaps) != 1 || len(suffixFixture.handler.pendingRemaps[0].ExpectedAfterKeys) != 3 {
			t.Fatalf("expected delete intent with 3 ExpectedAfterKeys, got %#v", suffixFixture.handler.pendingRemaps)
		}
		suffixIntentID := suffixFixture.handler.pendingRemaps[0].ID
		suffixFixture.handler.pendingRemaps[0].BootID = "crashed-boot"
		suffixFixture.handler.pendingRemaps[0].PreparedAtUnixMS = time.Now().Add(-time.Minute).UnixMilli()
		suffixFixture.handler.pendingRemapMu.Unlock()
		// CPA deletes S and external writer swaps C and D -> [B, D, C] (same count 3, B still at slot 0!).
		suffixFixture.state.mu.Lock()
		suffixFixture.state.patchStatusOverride = 0
		suffixFixture.state.storedGroups["claude"] = []map[string]any{
			{"name": "c-b", "base-url": "https://api.anthropic.com", "priority": 5, "keys": []any{map[string]any{"api-key": "sk-suf-sb", "auth_index": "idx-suf-sb"}}},
			{"name": "c-d", "base-url": "https://d.example.test/v1", "priority": 1, "keys": []any{map[string]any{"api-key": "sk-suf-d", "auth_index": "idx-suf-d"}}},
			{"name": "c-c", "base-url": "https://c.example.test/v1", "priority": 1, "keys": []any{map[string]any{"api-key": "sk-suf-c", "auth_index": "idx-suf-c"}}},
		}
		suffixFixture.state.claudeProviders = flattenGroups("claude", suffixFixture.state.storedGroups["claude"], []map[string]any{
			{"api-key": "sk-suf-sb", "auth-index": "idx-suf-sb"},
			{"api-key": "sk-suf-d", "auth-index": "idx-suf-d"},
			{"api-key": "sk-suf-c", "auth-index": "idx-suf-c"},
		})
		suffixFixture.state.configETagOverride = `"4444444444444444444444444444444444444444444444444444444444444444"`
		suffixFixture.state.mu.Unlock()
		suffixRemapsURL := suffixFixture.baseURL + providersEndpoint + "/pending-remaps"
		resp, body = getJSON(t, suffixFixture.client, suffixRemapsURL)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET suffix pending-remaps = %d %s", resp.StatusCode, body)
		}
		var suffixPending PendingProviderRemapListResponseDTO
		if err := json.Unmarshal(body, &suffixPending); err != nil {
			t.Fatal(err)
		}
		if len(suffixPending.Remaps) != 1 || suffixPending.Remaps[0].NextMatches == nil || *suffixPending.Remaps[0].NextMatches {
			t.Fatalf("expected next_matches=false when later survivors C/D reordered, got %#v", suffixPending.Remaps)
		}
		swappedTokJSON, err := json.Marshal(suffixPending.Remaps[0].LiveMembershipTokens)
		if err != nil {
			t.Fatal(err)
		}
		// Uncommitted delete refuses apply_shift even on exact shrunk layout [B, C, D];
		// committed delete rejects reordered [B, D, C] (409 provider_stale_identity) and succeeds on [B, C, D].
		suffixFixture.handler.pendingRemapMu.Lock()
		suffixFixture.handler.pendingRemaps[0].Committed = true
		suffixFixture.handler.pendingRemapMu.Unlock()
		resp, body = doJSON(t, suffixFixture.client, http.MethodPost, suffixRemapsURL+"/"+suffixIntentID+"/resolve",
			fmt.Sprintf(`{"action":"apply_shift","expected_config_version":%q,"expected_membership_tokens":%s}`, suffixPending.Remaps[0].ConfigVersion, swappedTokJSON))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("committed apply_shift on reordered suffix [B,D,C] = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		suffixNames := suffixFixture.handler.loadProviderNames(ctx)
		if suffixNames["claude-0"] != "Source S" || suffixNames["claude-1"] != "Succ B" || suffixNames["claude-2"] != "Later C" || suffixNames["claude-3"] != "Later D" {
			t.Fatalf("rejected suffix-reorder apply_shift mutated overlays: %#v", suffixNames)
		}
		// Exact shrunk layout [B, C, D] while still uncommitted (Committed=false) MUST refuse apply_shift
		// because CPA never acknowledged the delete (cannot distinguish from sibling removal + edit).
		suffixFixture.state.mu.Lock()
		suffixFixture.state.storedGroups["claude"] = []map[string]any{
			{"name": "c-b", "base-url": "https://api.anthropic.com", "priority": 5, "keys": []any{map[string]any{"api-key": "sk-suf-sb", "auth_index": "idx-suf-sb"}}},
			{"name": "c-c", "base-url": "https://c.example.test/v1", "priority": 1, "keys": []any{map[string]any{"api-key": "sk-suf-c", "auth_index": "idx-suf-c"}}},
			{"name": "c-d", "base-url": "https://d.example.test/v1", "priority": 1, "keys": []any{map[string]any{"api-key": "sk-suf-d", "auth_index": "idx-suf-d"}}},
		}
		suffixFixture.state.claudeProviders = flattenGroups("claude", suffixFixture.state.storedGroups["claude"], []map[string]any{
			{"api-key": "sk-suf-sb", "auth-index": "idx-suf-sb"},
			{"api-key": "sk-suf-c", "auth-index": "idx-suf-c"},
			{"api-key": "sk-suf-d", "auth-index": "idx-suf-d"},
		})
		suffixFixture.state.configETagOverride = `"6666666666666666666666666666666666666666666666666666666666666666"`
		suffixFixture.state.mu.Unlock()
		suffixFixture.handler.pendingRemapMu.Lock()
		suffixFixture.handler.pendingRemaps[0].Committed = false
		suffixFixture.handler.pendingRemapMu.Unlock()
		resp, body = getJSON(t, suffixFixture.client, suffixRemapsURL)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET restored suffix pending-remaps = %d %s", resp.StatusCode, body)
		}
		if err := json.Unmarshal(body, &suffixPending); err != nil {
			t.Fatal(err)
		}
		if len(suffixPending.Remaps) != 1 || suffixPending.Remaps[0].NextMatches == nil || !*suffixPending.Remaps[0].NextMatches {
			t.Fatalf("expected next_matches=true for exact suffix [B, C, D], got %#v", suffixPending.Remaps)
		}
		restoredTokJSON, err := json.Marshal(suffixPending.Remaps[0].LiveMembershipTokens)
		if err != nil {
			t.Fatal(err)
		}
		resp, body = doJSON(t, suffixFixture.client, http.MethodPost, suffixRemapsURL+"/"+suffixIntentID+"/resolve",
			fmt.Sprintf(`{"action":"apply_shift","expected_config_version":%q,"expected_membership_tokens":%s}`, suffixPending.Remaps[0].ConfigVersion, restoredTokJSON))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("uncommitted apply_shift on exact suffix [B, C, D] = %d %s, want 409 %s", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		// Once CPA-acknowledged (Committed=true), confirmed apply_shift on exact suffix [B, C, D] succeeds!
		suffixFixture.handler.pendingRemapMu.Lock()
		suffixFixture.handler.pendingRemaps[0].Committed = true
		suffixFixture.handler.pendingRemapMu.Unlock()
		resp, body = doJSON(t, suffixFixture.client, http.MethodPost, suffixRemapsURL+"/"+suffixIntentID+"/resolve",
			fmt.Sprintf(`{"action":"apply_shift","expected_config_version":%q,"expected_membership_tokens":%s}`, suffixPending.Remaps[0].ConfigVersion, restoredTokJSON))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("committed apply_shift on exact suffix [B, C, D] = %d %s, want 200", resp.StatusCode, body)
		}
		suffixNames = suffixFixture.handler.loadProviderNames(ctx)
		if suffixNames["claude-0"] != "Succ B" || suffixNames["claude-1"] != "Later C" || suffixNames["claude-2"] != "Later D" || suffixNames["claude-3"] != "" {
			t.Fatalf("suffix apply_shift did not shift overlays cleanly: %#v", suffixNames)
		}

		// Automatic recovery suffix guard for distinct-key native and compat uncommitted deletes
		// (RequireManualUncommittedDeleteConfirm=false) plus legacy pre-suffix apply_shift refusal:
		autoNative := newProviderTestFixture(t)
		autoNative.handler.startTime = time.Now().Add(-time.Minute)
		autoNative.state.mu.Lock()
		autoNative.state.storedGroups = map[string][]map[string]any{
			"claude": {
				{"name": "c-b", "base-url": "https://b.example.test/v1", "keys": []any{map[string]any{"api-key": "sk-auto-b"}}},
				{"name": "c-d", "base-url": "https://d.example.test/v1", "keys": []any{map[string]any{"api-key": "sk-auto-d"}}},
				{"name": "c-c", "base-url": "https://c.example.test/v1", "keys": []any{map[string]any{"api-key": "sk-auto-c"}}},
			},
		}
		autoNative.state.claudeProviders = flattenGroups("claude", autoNative.state.storedGroups["claude"], nil)
		autoNative.state.mu.Unlock()
		if err := autoNative.handler.repo.PutPreference(ctx, repository.PreferenceProviderNames, `{"claude-0":"Del S","claude-1":"Keep B","claude-2":"Keep C","claude-3":"Keep D"}`); err != nil {
			t.Fatal(err)
		}
		autoS := management.ConfigAPIKey{APIKey: "sk-auto-s", BaseURL: "https://s.example.test/v1"}
		autoB := management.ConfigAPIKey{APIKey: "sk-auto-b", BaseURL: "https://b.example.test/v1"}
		autoC := management.ConfigAPIKey{APIKey: "sk-auto-c", BaseURL: "https://c.example.test/v1"}
		autoD := management.ConfigAPIKey{APIKey: "sk-auto-d", BaseURL: "https://d.example.test/v1"}
		autoWantLen := 3
		autoBSpec := buildPendingRemapNextKeySpecForNative(autoNative.handler.cipher, management.ConfigFamilyClaude, autoB, []management.ConfigAPIKey{autoS}, []management.ConfigAPIKey{autoC, autoD})
		autoCSpec := buildPendingRemapNextKeySpecForNative(autoNative.handler.cipher, management.ConfigFamilyClaude, autoC, []management.ConfigAPIKey{autoS}, []management.ConfigAPIKey{autoB, autoD})
		autoDSpec := buildPendingRemapNextKeySpecForNative(autoNative.handler.cipher, management.ConfigFamilyClaude, autoD, []management.ConfigAPIKey{autoS}, []management.ConfigAPIKey{autoB, autoC})
		autoNativeIntent := pendingConnectionRemap{
			ID:                "auto-native-suffix",
			Kind:              pendingRemapDelete,
			Committed:         false,
			BootID:            "crashed-boot",
			PreparedAtUnixMS:  time.Now().Add(-time.Minute).UnixMilli(),
			TargetFamily:      string(management.ConfigFamilyClaude),
			ExpectedIndex:     0,
			OldSize:           1,
			ExpectedFamilyLen: &autoWantLen,
			ExpectedAfterKeys: []pendingRemapKeySpec{autoBSpec, autoCSpec, autoDSpec},
			ExpectedNextKey:   &autoBSpec,
			ExpectedKeys:      buildPendingRemapExactKeysForNative(autoNative.handler.cipher, management.ConfigFamilyClaude, []management.ConfigAPIKey{autoS}),
		}
		autoNativeClient, err := autoNative.handler.capabilityClient(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if outcome, err := autoNative.handler.tryCommitPendingRemap(ctx, autoNativeClient, autoNativeIntent, nil); err != nil || outcome != remapKeepPending {
			t.Fatalf("distinct-key native auto recovery on [B,D,C] = (%v, %v), want remapKeepPending", outcome, err)
		}
		if got := autoNative.handler.loadProviderNames(ctx); got["claude-0"] != "Del S" || got["claude-2"] != "Keep C" {
			t.Fatalf("rejected auto native recovery mutated overlays: %#v", got)
		}
		// Legacy pre-suffix intent (only ExpectedNextKey, no ExpectedAfterKeys) with 3 live survivors [B,D,C]:
		// BOTH automatic reconciliation (tryCommitPendingRemap / action:"reconcile") and apply_shift MUST
		// refuse committed AND uncommitted legacy intents when later survivors or preceding positions lack coverage.
		legacyIntent := autoNativeIntent
		legacyIntent.ID = "legacy-pre-suffix-del"
		legacyIntent.Committed = true
		legacyIntent.ExpectedAfterKeys = nil
		if outcome, err := autoNative.handler.tryCommitPendingRemap(ctx, autoNativeClient, legacyIntent, nil); err != nil || outcome != remapKeepPending {
			t.Fatalf("committed legacy native auto recovery on [B,D,C] = (%v, %v), want remapKeepPending", outcome, err)
		}
		legacyPrepared := legacyIntent
		legacyPrepared.Committed = false
		legacyPrepared.ExpectedFamilyLen = nil
		if outcome, err := autoNative.handler.tryCommitPendingRemap(ctx, autoNativeClient, legacyPrepared, nil); err != nil || outcome != remapKeepPending {
			t.Fatalf("prepared legacy native auto recovery on [B,D,C] = (%v, %v), want remapKeepPending", outcome, err)
		}
		// Legacy intent at ExpectedIndex=1 missing ExpectedBeforeKeys with a matching full suffix
		// [autoDSpec, autoCSpec] must stay pending solely because the preceding prefix is missing.
		legacyMissingPrefix := legacyIntent
		legacyMissingPrefix.ExpectedIndex = 1
		legacyMissingPrefix.ExpectedBeforeKeys = nil
		legacyMissingPrefix.ExpectedAfterKeys = []pendingRemapKeySpec{autoDSpec, autoCSpec}
		legacyMissingPrefix.ExpectedNextKey = &autoDSpec
		if outcome, err := autoNative.handler.tryCommitPendingRemap(ctx, autoNativeClient, legacyMissingPrefix, nil); err != nil || outcome != remapKeepPending {
			t.Fatalf("legacy native delete missing ExpectedBeforeKeys = (%v, %v), want remapKeepPending", outcome, err)
		}
		if err := autoNative.handler.preparePendingConnectionRemap(ctx, &legacyIntent); err != nil {
			t.Fatal(err)
		}
		autoNativeRemapsURL := autoNative.baseURL + providersEndpoint + "/pending-remaps"
		resp, body = getJSON(t, autoNative.client, autoNativeRemapsURL)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET legacy pending-remaps = %d %s", resp.StatusCode, body)
		}
		var legacyList PendingProviderRemapListResponseDTO
		if err := json.Unmarshal(body, &legacyList); err != nil {
			t.Fatal(err)
		}
		if len(legacyList.Remaps) != 1 || legacyList.Remaps[0].NextMatches == nil || *legacyList.Remaps[0].NextMatches {
			t.Fatalf("expected next_matches=false for incomplete legacy delete with multiple survivors, got %#v", legacyList.Remaps)
		}
		// action:"reconcile" MUST also refuse the incomplete legacy delete intent.
		resp, body = doJSON(t, autoNative.client, http.MethodPost, autoNativeRemapsURL+"/legacy-pre-suffix-del/resolve", `{"action":"reconcile"}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerMetadataUnverifiedCode) {
			t.Fatalf("legacy pre-suffix reconcile with multiple survivors = %d %s, want 409 %s", resp.StatusCode, body, providerMetadataUnverifiedCode)
		}
		legacyTokJSON, err := json.Marshal(legacyList.Remaps[0].LiveMembershipTokens)
		if err != nil {
			t.Fatal(err)
		}
		resp, body = doJSON(t, autoNative.client, http.MethodPost, autoNativeRemapsURL+"/legacy-pre-suffix-del/resolve",
			fmt.Sprintf(`{"action":"apply_shift","expected_membership_tokens":%s}`, legacyTokJSON))
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerStaleIdentityCode) {
			t.Fatalf("legacy pre-suffix apply_shift with multiple survivors = %d %s, want 409 %s", resp.StatusCode, body, providerStaleIdentityCode)
		}
		autoNative.handler.removePendingConnectionRemapInMemory("legacy-pre-suffix-del")
		// Restore [B, C, D] -> distinct-key native automatic recovery applies cleanly!
		autoNative.state.mu.Lock()
		autoNative.state.storedGroups["claude"][1], autoNative.state.storedGroups["claude"][2] =
			autoNative.state.storedGroups["claude"][2], autoNative.state.storedGroups["claude"][1]
		autoNative.state.claudeProviders = flattenGroups("claude", autoNative.state.storedGroups["claude"], nil)
		autoNative.state.mu.Unlock()
		if outcome, err := autoNative.handler.tryCommitPendingRemap(ctx, autoNativeClient, autoNativeIntent, nil); err != nil || outcome != remapApplied {
			t.Fatalf("distinct-key native auto recovery on [B,C,D] = (%v, %v), want remapApplied", outcome, err)
		}
		if got := autoNative.handler.loadProviderNames(ctx); got["claude-0"] != "Keep B" || got["claude-1"] != "Keep C" || got["claude-2"] != "Keep D" || got["claude-3"] != "" {
			t.Fatalf("applied auto native recovery overlays mismatch: %#v", got)
		}

		// Equivalent automatic recovery suffix check for distinct-key openai-compatibility delete:
		autoCompat := newProviderTestFixture(t)
		autoCompat.handler.startTime = time.Now().Add(-time.Minute)
		autoCompat.state.mu.Lock()
		autoCompat.state.storedGroups = map[string][]map[string]any{
			openAICompatibilityFamily: {
				{"name": "ac-b", "base-url": "https://b.example.test/v1", "keys": []any{map[string]any{"api-key": "sk-ac-b"}}},
				{"name": "ac-d", "base-url": "https://d.example.test/v1", "keys": []any{map[string]any{"api-key": "sk-ac-d"}}},
				{"name": "ac-c", "base-url": "https://c.example.test/v1", "keys": []any{map[string]any{"api-key": "sk-ac-c"}}},
			},
		}
		autoCompat.state.oaiProviders = []map[string]any{
			{"name": "ac-b", "base-url": "https://b.example.test/v1", "api-key-entries": []any{map[string]any{"api-key": "sk-ac-b"}}},
			{"name": "ac-d", "base-url": "https://d.example.test/v1", "api-key-entries": []any{map[string]any{"api-key": "sk-ac-d"}}},
			{"name": "ac-c", "base-url": "https://c.example.test/v1", "api-key-entries": []any{map[string]any{"api-key": "sk-ac-c"}}},
		}
		autoCompat.state.mu.Unlock()
		if err := autoCompat.handler.repo.PutPreference(ctx, repository.PreferenceProviderNames, `{"openai-compat-0":"Del S","openai-compat-1":"Keep B","openai-compat-2":"Keep C","openai-compat-3":"Keep D"}`); err != nil {
			t.Fatal(err)
		}
		makeCompatExp := func(name, url, key string) pendingCompatExpectation {
			e := management.OpenAICompatibility{Name: name, BaseURL: url, APIKeyEntries: []management.APIKeyEntry{{APIKey: key}}}
			return pendingCompatExpectation{
				Name:                name,
				EndpointFingerprint: providerEndpointFingerprint(autoCompat.handler.cipher, management.ConfigKeyFamily(openAICompatibilityFamily), url),
				GroupFingerprint:    openAICompatPendingRemapGroupToken(autoCompat.handler.cipher, e),
				Keys:                buildPendingRemapKeysForCompat(autoCompat.handler.cipher, name, e),
			}
		}
		acBExp := makeCompatExp("ac-b", "https://b.example.test/v1", "sk-ac-b")
		acCExp := makeCompatExp("ac-c", "https://c.example.test/v1", "sk-ac-c")
		acDExp := makeCompatExp("ac-d", "https://d.example.test/v1", "sk-ac-d")
		autoCompatIntent := pendingConnectionRemap{
			ID:                  "auto-compat-suffix",
			Kind:                pendingRemapDelete,
			Committed:           false,
			BootID:              "crashed-boot",
			PreparedAtUnixMS:    time.Now().Add(-time.Minute).UnixMilli(),
			TargetFamily:        openAICompatibilityFamily,
			ExpectedIndex:       0,
			OldSize:             1,
			ExpectedFamilyLen:   &autoWantLen,
			ExpectedCompatName:  "ac-s",
			ExpectedAfterCompat: []pendingCompatExpectation{acBExp, acCExp, acDExp},
			ExpectedNextCompat:  &acBExp,
			ExpectedKeys:        []pendingRemapKeySpec{{KeyFingerprint: providerCompatStoredKeyFingerprint(autoCompat.handler.cipher, "ac-s", "sk-ac-s", "", nil)}},
		}
		autoCompatClient, err := autoCompat.handler.capabilityClient(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if outcome, err := autoCompat.handler.tryCommitPendingRemap(ctx, autoCompatClient, autoCompatIntent, nil); err != nil || outcome != remapKeepPending {
			t.Fatalf("distinct-key compat auto recovery on [B,D,C] = (%v, %v), want remapKeepPending", outcome, err)
		}
		// Legacy compat delete intent without ExpectedAfterCompat on [B,D,C] must also stay pending.
		legacyCompatCommitted := autoCompatIntent
		legacyCompatCommitted.Committed = true
		legacyCompatCommitted.ExpectedAfterCompat = nil
		if outcome, err := autoCompat.handler.tryCommitPendingRemap(ctx, autoCompatClient, legacyCompatCommitted, nil); err != nil || outcome != remapKeepPending {
			t.Fatalf("committed legacy compat auto recovery on [B,D,C] = (%v, %v), want remapKeepPending", outcome, err)
		}
		legacyCompatPrepared := legacyCompatCommitted
		legacyCompatPrepared.Committed = false
		legacyCompatPrepared.ExpectedFamilyLen = nil
		if outcome, err := autoCompat.handler.tryCommitPendingRemap(ctx, autoCompatClient, legacyCompatPrepared, nil); err != nil || outcome != remapKeepPending {
			t.Fatalf("prepared legacy compat auto recovery on [B,D,C] = (%v, %v), want remapKeepPending", outcome, err)
		}
		autoCompat.state.mu.Lock()
		autoCompat.state.storedGroups[openAICompatibilityFamily][1], autoCompat.state.storedGroups[openAICompatibilityFamily][2] =
			autoCompat.state.storedGroups[openAICompatibilityFamily][2], autoCompat.state.storedGroups[openAICompatibilityFamily][1]
		autoCompat.state.oaiProviders[1], autoCompat.state.oaiProviders[2] =
			autoCompat.state.oaiProviders[2], autoCompat.state.oaiProviders[1]
		autoCompat.state.mu.Unlock()
		if outcome, err := autoCompat.handler.tryCommitPendingRemap(ctx, autoCompatClient, autoCompatIntent, nil); err != nil || outcome != remapApplied {
			t.Fatalf("distinct-key compat auto recovery on [B,C,D] = (%v, %v), want remapApplied", outcome, err)
		}
		if got := autoCompat.handler.loadProviderNames(ctx); got["openai-compat-0"] != "Keep B" || got["openai-compat-1"] != "Keep C" || got["openai-compat-2"] != "Keep D" || got["openai-compat-3"] != "" {
			t.Fatalf("applied auto compat recovery overlays mismatch: %#v", got)
		}

		// 14i. Editing a Gemini group containing a retained keyless URL-only member alongside a keyed
		// member via explicit keys (source_index) MUST retain the keyless member rather than silently dropping it.
		keylessEditFixture := newProviderTestFixture(t)
		keylessEditFixture.state.mu.Lock()
		keylessEditFixture.state.storedGroups = map[string][]map[string]any{
			"gemini": {{
				"name":     "mixed-keyless-group",
				"base-url": "https://keyless-mixed.example.test/v1",
				"keys": []any{
					map[string]any{"api-key": "", "weight": 1},
					map[string]any{"api-key": "sk-mixed-keyed", "weight": 2},
				},
			}},
		}
		keylessEditFixture.state.geminiProviders = flattenGroups("gemini", keylessEditFixture.state.storedGroups["gemini"], nil)
		keylessEditFixture.state.mu.Unlock()
		resp, body = getJSON(t, keylessEditFixture.client, keylessEditFixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET mixed keyless group = %d %s", resp.StatusCode, body)
		}
		var keylessEditList ManagementProviderListResponseDTO
		if err := json.Unmarshal(body, &keylessEditList); err != nil {
			t.Fatal(err)
		}
		var mixedTokens []string
		for _, item := range keylessEditList.Providers {
			if item.ID == "gemini-0" {
				mixedTokens = item.MembershipTokens
				break
			}
		}
		if len(mixedTokens) != 2 {
			t.Fatalf("expected 2 membership tokens for mixed keyless group, got %#v", mixedTokens)
		}
		mixedTokJSON, err := json.Marshal(mixedTokens)
		if err != nil {
			t.Fatal(err)
		}
		resp, body = doJSON(t, keylessEditFixture.client, http.MethodPut, keylessEditFixture.baseURL+providersEndpoint+"/gemini-0?connection=true",
			fmt.Sprintf(`{"family":"gemini","base_url":"https://keyless-mixed.example.test/v1","expected_auth_indexes":%s,"keys":[{"source_index":0,"api_key":"","weight":4},{"source_index":1,"api_key":"","weight":5}]}`, mixedTokJSON))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT retaining keyless member = %d %s, want 200", resp.StatusCode, body)
		}
		keylessEditFixture.state.mu.Lock()
		savedMixedKeys := anyList(keylessEditFixture.state.storedGroups["gemini"][0]["keys"])
		keylessEditFixture.state.mu.Unlock()
		if len(savedMixedKeys) != 2 {
			t.Fatalf("PUT dropped retained keyless member: saved keys = %#v", savedMixedKeys)
		}
		k0, _ := savedMixedKeys[0].(map[string]any)
		k1, _ := savedMixedKeys[1].(map[string]any)
		if strings.TrimSpace(fmt.Sprint(k0["api-key"])) != "" || k0["weight"] != float64(4) || k1["api-key"] != "sk-mixed-keyed" || k1["weight"] != float64(5) {
			t.Fatalf("retained keyless/keyed weights mismatch: k0=%#v k1=%#v", k0, k1)
		}

		// 15. Per-member StateCoordinator partial flush: when two codex toggles are batched and
		// an external CPA edit mutates codex-0 between BeforeFlush and EditableConfigAPIKeys,
		// FlushNow persists codex-1's disable to CPA, leaves codex-0 untouched, returns ErrConfigChanged,
		// and writes accurate per-member audit outcomes (codex-1 success, codex-0 failure).
		partialCoord := newProviderTestFixture(t)
		partialCoord.state.mu.Lock()
		partialCoord.state.storedGroups = map[string][]map[string]any{
			"codex": {
				{"name": "cx-0", "base-url": "https://api.openai.com", "models": []any{map[string]any{"name": "gpt-5"}}, "keys": []any{map[string]any{"api-key": "sk-cx-0", "auth_index": "cx-auth-0"}}},
				{"name": "cx-1", "base-url": "https://api.openai.com", "models": []any{map[string]any{"name": "gpt-5-mini"}}, "keys": []any{map[string]any{"api-key": "sk-cx-1", "auth_index": "cx-auth-1"}}},
			},
		}
		partialCoord.state.codexProviders = flattenGroups("codex", partialCoord.state.storedGroups["codex"], []map[string]any{
			{"api-key": "sk-cx-0", "auth-index": "cx-auth-0"},
			{"api-key": "sk-cx-1", "auth-index": "cx-auth-1"},
		})
		partialCoord.state.mu.Unlock()
		if err := partialCoord.handler.EnableStateCoordinator(t.Context(), StateCoordinatorOptions{
			DebounceWindow:  time.Hour,
			MaxBatchWait:    time.Hour,
			RefreshInterval: time.Hour,
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { partialCoord.handler.CloseStateCoordinator(context.Background()) })
		resp, body = doJSON(t, partialCoord.client, http.MethodPatch, partialCoord.baseURL+providersEndpoint+"/status",
			`{"family":"codex","index":0,"disabled":true}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("admit codex-0 toggle = %d %s", resp.StatusCode, body)
		}
		resp, body = doJSON(t, partialCoord.client, http.MethodPatch, partialCoord.baseURL+providersEndpoint+"/status",
			`{"family":"codex","index":1,"disabled":true}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("admit codex-1 toggle = %d %s", resp.StatusCode, body)
		}
		// Inject an external model edit on codex-0 strictly inside the window between
		// BeforeFlush (ConfigYAML revision check) and EditableConfigAPIKeys.
		var mutatedOnce sync.Once
		partialCoord.state.setBeforeCodexRead(func() {
			mutatedOnce.Do(func() {
				partialCoord.state.mu.Lock()
				partialCoord.state.storedGroups["codex"][0]["models"] = []any{map[string]any{"name": "gpt-5-changed"}}
				partialCoord.state.codexProviders = flattenGroups("codex", partialCoord.state.storedGroups["codex"], []map[string]any{
					{"api-key": "sk-cx-0", "auth-index": "cx-auth-0"},
					{"api-key": "sk-cx-1", "auth-index": "cx-auth-1"},
				})
				partialCoord.state.mu.Unlock()
			})
		})
		if err := partialCoord.handler.stateCoord.FlushNow(t.Context()); !errors.Is(err, management.ErrConfigChanged) {
			t.Fatalf("partial coordinator FlushNow = %v, want ErrConfigChanged", err)
		}
		partialCoord.state.mu.Lock()
		cx0Group := partialCoord.state.storedGroups["codex"][0]
		cx1Group := partialCoord.state.storedGroups["codex"][1]
		cx0KeyExcl := anyList(cx0Group["keys"])[0].(map[string]any)["excluded-models"]
		cx1KeyExcl := anyList(cx1Group["keys"])[0].(map[string]any)["excluded-models"]
		partialCoord.state.mu.Unlock()
		if reflect.DeepEqual(cx0Group["excluded-models"], []any{"*"}) || reflect.DeepEqual(cx0KeyExcl, []any{"*"}) {
			t.Fatalf("stale codex-0 was unexpectedly disabled: group=%#v key_excl=%#v", cx0Group, cx0KeyExcl)
		}
		if !reflect.DeepEqual(cx1Group["excluded-models"], []any{"*"}) && !reflect.DeepEqual(cx1KeyExcl, []any{"*"}) {
			t.Fatalf("unchanged codex-1 disable was lost when codex-0 was stale: group=%#v key_excl=%#v", cx1Group, cx1KeyExcl)
		}
		// Verify per-member deferred audit outcomes in SQLite: codex-1=success, codex-0=failure.
		partialAudits, err := partialCoord.handler.repo.ListAuditEvents(ctx, 20)
		if err != nil {
			t.Fatal(err)
		}
		var gotCx0Result, gotCx1Result string
		for _, ev := range partialAudits {
			if ev.Action != "provider.toggle_status" {
				continue
			}
			if ev.TargetID == "codex-0" && gotCx0Result == "" {
				gotCx0Result = ev.Result
			}
			if ev.TargetID == "codex-1" && gotCx1Result == "" {
				gotCx1Result = ev.Result
			}
		}
		if gotCx0Result != "failure" || gotCx1Result != "success" {
			t.Fatalf("per-member deferred audits = (codex-0:%q, codex-1:%q), want (failure, success)", gotCx0Result, gotCx1Result)
		}

		// 13. When persisted shared-index history cannot be restored on a read, attachProviderMembershipTokens
		// falls back to routing-scoped HMAC tokens instead of issuing raw auth_indexes from empty history.
		corruptHist := newProviderTestFixture(t)
		if err := corruptHist.handler.repo.PutPreference(ctx, repository.PreferenceSharedProviderAuthIndexes, "{not-valid-json"); err != nil {
			t.Fatal(err)
		}
		corruptAuth, err := auth.New("management-secret-value", "/omc", "")
		if err != nil {
			t.Fatal(err)
		}
		corruptHandler := NewHandler(corruptHist.handler.cfg, corruptHist.handler.repo, corruptHist.handler.cipher, nil, corruptAuth)
		corruptSrv := httptest.NewServer(corruptHandler.Router())
		t.Cleanup(corruptSrv.Close)
		corruptClient := signedInClient(t, corruptSrv.URL+"/omc/api/auth/login", "management-secret-value")
		resp, body = getJSON(t, corruptClient, corruptSrv.URL+providersEndpoint)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET providers with unreadable shared-index history = %d %s", resp.StatusCode, body)
		}
		var corruptList ManagementProviderListResponseDTO
		if err := json.Unmarshal(body, &corruptList); err != nil {
			t.Fatal(err)
		}
		var codexDegradedTok string
		for _, item := range corruptList.Providers {
			if item.Family == openAICompatibilityFamily || len(item.MembershipTokens) == 0 {
				continue
			}
			if !strings.HasPrefix(item.MembershipTokens[0], "hmac:") {
				t.Fatalf("provider %s leaked raw auth_index %q while shared-index history was unloaded", item.ID, item.MembershipTokens[0])
			}
			if item.ID == "codex-0" {
				codexDegradedTok = item.MembershipTokens[0]
			}
		}
		if codexDegradedTok == "" {
			t.Fatal("expected scoped hmac token for codex-0 during history outage")
		}
		// Once storage recovers (even with codex's c-1 absent from or present in shared history),
		// the scoped hmac token issued during the outage still authorizes toggling codex-0 cleanly.
		if err := corruptHist.handler.repo.PutPreference(ctx, repository.PreferenceSharedProviderAuthIndexes, `{"codex":["c-1"]}`); err != nil {
			t.Fatal(err)
		}
		resp, body = doJSON(t, corruptClient, http.MethodPatch, corruptSrv.URL+providersEndpoint+"/status",
			fmt.Sprintf(`{"family":"codex","index":0,"disabled":true,"expected_auth_index":"c-1","expected_auth_indexes":[%q]}`, codexDegradedTok))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("toggle with scoped token issued during history outage failed after storage recovery: %d %s", resp.StatusCode, body)
		}
	})

	t.Run("connection_mode_refuses_hidden_duplicate_resurrection_with_actionable_code_and_allows_status_toggle", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"gemini": {
				{"name": "g-1", "base-url": "https://generativelanguage.googleapis.com", "keys": []any{map[string]any{"api-key": "dup", "auth_index": "idx-dup"}}},
				{"name": "g-2", "base-url": "https://generativelanguage.googleapis.com", "keys": []any{map[string]any{"api-key": "dup", "auth_index": "idx-dup"}}},
				{"name": "g-3", "base-url": "https://generativelanguage.googleapis.com", "keys": []any{map[string]any{"api-key": "other", "auth_index": "idx-other"}}},
			},
		}
		fixture.state.geminiProviders = flattenGroups("gemini", fixture.state.storedGroups["gemini"], []map[string]any{
			{"api-key": "dup", "auth-index": "idx-dup"},
			{"api-key": "other", "auth-index": "idx-other"},
		})
		fixture.state.mu.Unlock()
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderNames, `{"gemini-0":"Primary","gemini-1":"Other"}`); err != nil {
			t.Fatal(err)
		}

		// Status toggle keeps hidden g-2 shadowed and writes the wildcard at group level.
		resp, body := doJSON(t, fixture.client, http.MethodPatch, fixture.baseURL+providersEndpoint+"/status?connection=true",
			`{"family":"gemini","index":0,"disabled":true,"expected_auth_index":"idx-dup","expected_auth_indexes":["idx-dup"]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("connection status toggle with hidden twin = %d %s, want 200", resp.StatusCode, body)
		}
		fixture.state.mu.Lock()
		toggledG0 := fixture.state.storedGroups["gemini"][0]
		toggledKey0 := anyList(toggledG0["keys"])[0].(map[string]any)
		fixture.state.mu.Unlock()
		if !reflect.DeepEqual(toggledG0["excluded-models"], []any{"*"}) {
			t.Fatalf("hidden-twin toggle group excluded-models = %#v, want [*]", toggledG0["excluded-models"])
		}
		if _, hasKeyExcl := toggledKey0["excluded-models"]; hasKeyExcl {
			t.Fatalf("hidden-twin toggle unexpectedly wrote key-level excluded-models: %#v", toggledKey0)
		}

		// Deleting gemini-0 would resurrect hidden g-2 -> must refuse with provider_hidden_duplicate_conflict (never stale_identity).
		writesBefore := countProviderWrites(fixture.state)
		resp, body = doJSON(t, fixture.client, http.MethodDelete, fixture.baseURL+providersEndpoint+"/gemini-0?connection=true&expected_auth_index=idx-dup&expected_auth_indexes=idx-dup", "")
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerHiddenDuplicateConflictCode) {
			t.Fatalf("DELETE gemini-0 with hidden twin = %d %s, want 409 %s", resp.StatusCode, body, providerHiddenDuplicateConflictCode)
		}
		if after := countProviderWrites(fixture.state); after != writesBefore {
			t.Fatalf("refused hidden-twin delete wrote to CPA: before=%d after=%d", writesBefore, after)
		}
		if fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("refused hidden-twin delete leaked pending remap intent")
		}

		// Rotating gemini-0's API key would resurrect hidden g-2 -> must refuse with provider_hidden_duplicate_conflict.
		resp, body = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/gemini-0?connection=true",
			`{"family":"gemini","name":"Primary","base_url":"https://generativelanguage.googleapis.com","expected_auth_index":"idx-dup","expected_auth_indexes":["idx-dup"],"keys":[{"source_index":0,"api_key":"fresh-key"}]}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), providerHiddenDuplicateConflictCode) {
			t.Fatalf("PUT rotating gemini-0 with hidden twin = %d %s, want 409 %s", resp.StatusCode, body, providerHiddenDuplicateConflictCode)
		}
		if after := countProviderWrites(fixture.state); after != writesBefore {
			t.Fatalf("refused hidden-twin rotation wrote to CPA: before=%d after=%d", writesBefore, after)
		}
		if fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("refused hidden-twin rotation leaked pending remap intent")
		}
	})
}
