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

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

func TestProviderProtocolChange(t *testing.T) {
	t.Parallel()
	families := []string{openAICompatibilityFamily}
	for _, spec := range providerConfigFamilies {
		families = append(families, string(spec.Family))
	}
	for _, source := range families {
		for _, target := range families {
			if source == target {
				continue
			}
			t.Run(source+"_to_"+target, func(t *testing.T) {
				fixture := newProviderTestFixture(t)
				state := fixture.state
				state.mu.Lock()
				if len(*state.providerList(source)) == 0 {
					*state.providerList(source) = []map[string]any{{"api-key": "move-fixture-key", "auth-index": "move-fixture-index", "base-url": "https://relay.example.test/v1"}}
				}
				(*state.providerList(source))[0]["connection-pool"] = map[string]any{"enabled": false, "idle-conn-timeout": "0s", "max-idle-conns-per-host": float64(0)}
				beforeTarget := len(*state.providerList(target))
				var originalKey any
				if source == openAICompatibilityFamily {
					originalKey = "sk-provider-secret-key-1234"
				} else {
					originalKey = (*state.providerList(source))[0]["api-key"]
				}
				state.mu.Unlock()
				id := idPrefixForFamily(source) + "0"
				body := fmt.Sprintf(`{"family":%q,"name":"Moved provider","base_url":"https://relay.example.test/v1","disabled":true,"prefix":"team","priority":3,"headers":{"x-team":"one"},"runtime_policy":{"cooling":"disabled","request_retry":2},"model_entries":[{"name":"model-one","alias":"alias-one","thinking":{"levels":["high"]}}]}`, target)
				resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+"/omc/api/v1/management/providers/"+id, body)
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("status %d: %s", resp.StatusCode, payload)
				}
				var result struct {
					ID  string   `json:"id"`
					IDs []string `json:"ids"`
				}
				if err := json.Unmarshal(payload, &result); err != nil {
					t.Fatal(err)
				}
				wantID := fmt.Sprintf("%s%d", idPrefixForFamily(target), beforeTarget)
				if result.ID != wantID || !reflect.DeepEqual(result.IDs, []string{wantID}) {
					t.Fatalf("destination = %s", payload)
				}
				if strings.Contains(string(payload), fmt.Sprint(originalKey)) {
					t.Fatal("write response exposed a credential")
				}
				state.mu.Lock()
				defer state.mu.Unlock()
				if len(*state.providerList(source)) != 0 || len(*state.providerList(target)) != beforeTarget+1 {
					t.Fatal("provider was not moved between families")
				}
				moved := (*state.providerList(target))[beforeTarget]
				if target == openAICompatibilityFamily {
					keys := anyList(moved["api-key-entries"])
					if len(keys) != 1 || keys[0].(map[string]any)["api-key"] != originalKey || moved["disabled"] != true {
						t.Fatal("compatibility credential or disabled state lost")
					}
				} else if moved["api-key"] != originalKey || !reflect.DeepEqual(moved["excluded-models"], []any{"*"}) {
					t.Fatal("config credential or disabled state lost")
				}
				if moved["base-url"] != "https://relay.example.test/v1" || moved["prefix"] != "team" || moved["priority"] != float64(3) || moved["disable-cooling"] != true || moved["request-retry"] != float64(2) {
					t.Fatal("shared provider settings lost")
				}
				pool := moved["connection-pool"].(map[string]any)
				if !reflect.DeepEqual(pool, map[string]any{"enabled": false, "idle-conn-timeout": "0s", "max-idle-conns-per-host": float64(0)}) {
					t.Fatalf("protocol move changed pool settings: %#v", pool)
				}
				models := anyList(moved["models"])
				if len(models) != 1 || models[0].(map[string]any)["alias"] != "alias-one" || !reflect.DeepEqual(models[0].(map[string]any)["thinking"], map[string]any{"levels": []any{"high"}}) {
					t.Fatal("model alias or thinking settings lost")
				}
				if !reflect.DeepEqual(moved["headers"], map[string]any{"x-team": "one"}) {
					t.Fatal("provider headers lost")
				}
			})
		}
	}
}

func TestProviderProtocolChangePreservesEveryKeyAndMovesMetadata(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	ctx := context.Background()
	state := fixture.state
	state.mu.Lock()
	state.oaiProviders[0]["api-keys"] = []string{"first-move-key", "second-move-key"}
	state.oaiProviders = append(state.oaiProviders, map[string]any{"name": "next", "base-url": "https://next.example.test", "api-keys": []string{"next-key"}})
	state.mu.Unlock()
	for _, key := range []string{repository.PreferenceProviderNames, repository.PreferenceProviderWebsites, repository.PreferenceProviderTestModels, repository.PreferenceProviderIcons, repository.PreferenceProviderOrder} {
		if err := fixture.handler.repo.PutPreference(ctx, key, `{"openai-compat-0":"original","openai-compat-1":"neighbour","codex-0":"untouched"}`); err != nil {
			t.Fatal(err)
		}
	}
	resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+"/omc/api/v1/management/providers/openai-compat-0", `{"family":"codex","name":"Moved","base_url":"https://relay.example.test","website":"https://site.example.test","keys":[{"api_key":"","proxy_url":"http://proxy.example.test","weight":4},{"api_key":"","weight":7}]}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d: %s", resp.StatusCode, payload)
	}
	for _, key := range []string{repository.PreferenceProviderNames, repository.PreferenceProviderWebsites, repository.PreferenceProviderTestModels, repository.PreferenceProviderIcons, repository.PreferenceProviderOrder} {
		raw, _, err := fixture.handler.repo.GetPreference(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		values := map[string]string{}
		if err := json.Unmarshal([]byte(raw), &values); err != nil {
			t.Fatal(err)
		}
		want := "original"
		if key == repository.PreferenceProviderNames {
			want = "Moved"
		}
		if key == repository.PreferenceProviderWebsites {
			want = "https://site.example.test"
		}
		if values["codex-1"] != want || values["codex-2"] != want || values["openai-compat-0"] != "neighbour" || values["codex-0"] != "untouched" || len(values) != 4 {
			t.Fatalf("wrong metadata after move: %s", raw)
		}
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if len(state.codexProviders) != 3 || state.codexProviders[1]["api-key"] != "first-move-key" || state.codexProviders[2]["api-key"] != "second-move-key" || state.codexProviders[1]["weight"] != float64(4) || state.codexProviders[2]["weight"] != float64(7) || state.codexProviders[1]["proxy-url"] != "http://proxy.example.test" {
		t.Fatal("multi-key move lost credentials or key settings")
	}
}

func TestProviderProtocolChangeRefusesInvalidTargetsAndStaleIdentity(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		body     string
		status   int
		wantCode string
	}{
		{`{"family":"unknown"}`, 400, ""},
		{`{"family":"codex","base_url":""}`, 400, ""},
		{`{"family":"claude","expected_name":"stale"}`, 409, providerStaleIdentityCode},
		{`{"family":"claude","website":"javascript:bad"}`, 400, ""},
		{`{"family":"codex","base_url":"https://relay.test","keys":[{"api_key":"fixture-one"},{"api_key":"fixture-one"}]}`, 400, providerDuplicateKeyCode},
		{`{"family":"codex","base_url":"https://relay.test","keys":[{"api_key":"fixture-one"},{"api_key":" "}]}`, 400, providerKeyRequiredCode},
	} {
		t.Run(test.body, func(t *testing.T) {
			fixture := newProviderTestFixture(t)
			resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+"/omc/api/v1/management/providers/openai-compat-0", test.body)
			if resp.StatusCode != test.status {
				t.Fatalf("status %d: %s", resp.StatusCode, payload)
			}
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
			if fixture.state.putCount != 0 {
				t.Fatal("refused migration wrote to CPA")
			}
		})
	}
}

func TestProviderProtocolChangeRequiresAuditAndReportsPartialMetadataCommit(t *testing.T) {
	t.Parallel()
	t.Run("audit", func(t *testing.T) {
		h := &Handler{}
		_, err := h.moveProviderFamily(context.Background(), nil, "claude-0", "claude", "codex", 0,
			SaveProviderRequest{Family: "codex", BaseURL: "https://relay.test"},
			func(string, string, string, string, map[string]any) error { return errors.New("audit unavailable") })
		var refusal *providerWriteError
		if !errors.As(err, &refusal) || refusal.status != http.StatusInternalServerError {
			t.Fatalf("audit did not abort before contacting CPA: %v", err)
		}
	})
	t.Run("metadata", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		if err := fixture.handler.repo.PutPreference(context.Background(), repository.PreferenceProviderNames, "invalid JSON"); err != nil {
			t.Fatal(err)
		}
		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+"/omc/api/v1/management/providers/claude-0", `{"family":"codex","name":"Moved","base_url":"https://relay.test"}`)
		if resp.StatusCode != http.StatusInternalServerError || !strings.Contains(string(payload), providerPartialCommitCode) {
			t.Fatalf("partial commit = %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		defer fixture.state.mu.Unlock()
		if len(fixture.state.claudeProviders) != 0 || len(fixture.state.codexProviders) != 2 {
			t.Fatal("partial-commit response did not describe an accepted migration")
		}
	})
}

func TestProviderProtocolChangeRefusesDestinationCollision(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+"/omc/api/v1/management/providers/claude-0", `{"family":"codex","base_url":"https://api.openai.com","api_key":"sk-codex-secret-key-9999"}`)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("collision = %d %s", resp.StatusCode, payload)
	}
	fixture.state.mu.Lock()
	defer fixture.state.mu.Unlock()
	if fixture.state.putCount != 0 || len(fixture.state.claudeProviders) != 1 || len(fixture.state.codexProviders) != 1 {
		t.Fatal("collision changed either provider family")
	}
}

func TestProviderProtocolChangePreservesKeyOverrides(t *testing.T) {
	t.Parallel()
	var source management.OpenAICompatibility
	if err := json.Unmarshal([]byte(`{"name":"relay","base-url":"https://relay.test","api-key-entries":[{"api-key":"move-key","headers":{"x-key":"local"},"excluded-models":["*"],"models":[{"name":"key-model","image":true,"use-max-completion-tokens":true}]}]}`), &source); err != nil {
		t.Fatal(err)
	}
	request := SaveProviderRequest{Family: "codex", Name: "Moved", BaseURL: "https://relay.test", Headers: map[string]string{"x-shared": "new"}}
	policy, err := resolveProviderPolicyEdit("codex", request)
	if err != nil {
		t.Fatal(err)
	}
	result, err := (&Handler{}).convertProviderFamily(management.ProviderFamilyEntry{Compatibility: &source}, openAICompatibilityFamily, "codex", request, nil, policy, nil)
	if err != nil {
		t.Fatal(err)
	}
	key := result.Keys[0]
	if key.Headers["x-key"] != "local" || !management.IsExcludedAll(key.ExcludedModels) || len(key.Models) != 1 || key.Models[0].Name != "key-model" || key.Models[0].Image || key.Models[0].UseMaxCompletionTokens {
		t.Fatal("key-level common overrides or target model capabilities lost")
	}
}

func TestProviderProtocolChangePreservesKeyRuntimePolicy(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	fixture.state.mu.Lock()
	fixture.state.oaiProviders = []map[string]any{{
		"name": "policy-relay", "base-url": "https://relay.test/v1", "request-retry": float64(2),
		"api-key-entries": []any{
			map[string]any{"api-key": "explicit-policy-key", "disable-cooling": false, "request-retry": float64(7), "request-scoped-errors": []any{map[string]any{"status": float64(429), "match": []any{"quota"}, "action": "continue"}}},
			map[string]any{"api-key": "inherited-policy-key"},
		},
	}}
	fixture.state.mu.Unlock()
	resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0", `{"family":"codex","name":"Policy Relay","base_url":"https://relay.test/v1","runtime_policy":{"cooling":"disabled","request_retry":3},"behavior":{"alpha_search":true}}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("migration = %d %s", resp.StatusCode, payload)
	}
	fixture.state.mu.Lock()
	defer fixture.state.mu.Unlock()
	explicit := fixture.state.codexProviders[1]
	inherited := fixture.state.codexProviders[2]
	if explicit["request-retry"] != float64(7) || explicit["disable-cooling"] != false || len(anyList(explicit["request-scoped-errors"])) != 1 {
		t.Fatal("the provider-level edit overwrote the key's explicit runtime policy")
	}
	if inherited["request-retry"] != float64(3) || inherited["disable-cooling"] != true {
		t.Fatal("a key without overrides did not receive the edited provider policy")
	}
	if explicit["alpha-search"] != true || inherited["alpha-search"] != true {
		t.Fatal("the target protocol's behavior was lost while applying key overrides")
	}
}

func TestProviderProtocolChangeKeepsSharedSettingsEditable(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	fixture.state.mu.Lock()
	fixture.state.claudeProviders[0]["excluded-models"] = []string{"blocked-model"}
	fixture.state.mu.Unlock()
	resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/claude-0", `{"family":"openai-compatibility","name":"Editable Relay","base_url":"https://relay.test/v1","prefix":"before","priority":1,"headers":{"x-team":"before"},"models":["before-model"],"runtime_policy":{"cooling":"disabled","request_retry":2}}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("migration = %d %s", resp.StatusCode, payload)
	}
	var moved struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(payload, &moved); err != nil {
		t.Fatal(err)
	}
	resp, payload = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/"+moved.ID, `{"family":"openai-compatibility","name":"Editable Relay","base_url":"https://relay.test/v1","prefix":"after","priority":3,"headers":{"x-team":"after"},"models":["after-model"],"runtime_policy":{"cooling":"inherit","request_retry":4}}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("subsequent edit = %d %s", resp.StatusCode, payload)
	}
	fixture.state.mu.Lock()
	defer fixture.state.mu.Unlock()
	provider := genericEntries(fixture.state.oaiProviders)[1]
	key := anyList(provider["api-key-entries"])[0].(map[string]any)
	effective := map[string]any{}
	for field, value := range provider {
		effective[field] = value
	}
	for field, value := range key {
		effective[field] = value
	}
	if effective["prefix"] != "after" || effective["priority"] != float64(3) || effective["request-retry"] != float64(4) || effective["disable-cooling"] != nil {
		t.Fatal("the migrated key still overrides edited provider settings")
	}
	if !reflect.DeepEqual(key["excluded-models"], []any{"blocked-model"}) {
		t.Fatal("the migrated key lost its model exclusions")
	}
	if !reflect.DeepEqual(effective["headers"], map[string]any{"x-team": "after"}) {
		t.Fatal("the migrated key still overrides edited provider headers")
	}
	models := anyList(effective["models"])
	if len(models) != 1 || models[0].(map[string]any)["name"] != "after-model" {
		t.Fatal("the migrated key still overrides edited provider models")
	}
}

func TestProviderMoveAdaptsModelOptionsToDestination(t *testing.T) {
	t.Parallel()
	for _, family := range []string{"codex", "claude", "vertex", openAICompatibilityFamily} {
		models := supportedProviderMoveModels([]management.ModelAlias{{Name: "m", Image: true, MaxContextLength: 32000, IsCompat: true, SupportConfigurationUpdate: true, InputModalities: []string{"image"}, UseMaxCompletionTokens: true, DisplayName: "Model", ForceMapping: true}}, family)
		fields := providerModelOptionFieldsFor(family)
		m := models[0]
		if m.DisplayName != "Model" || !m.ForceMapping || m.Image != (family == openAICompatibilityFamily) || (m.MaxContextLength != 0) != fields.hasMaxContextLength || m.IsCompat != fields.hasIsCompat || m.SupportConfigurationUpdate != fields.hasConfigurationUpdate || (len(m.InputModalities) > 0) != fields.hasModalities || m.UseMaxCompletionTokens != fields.hasMaxCompletionTokens {
			t.Fatalf("wrong model conversion for %s", family)
		}
	}
}

func TestProviderProtocolChangeDoesNotCopyPoolOverrideToNewKey(t *testing.T) {
	t.Parallel()
	for _, target := range []string{"claude", openAICompatibilityFamily} {
		t.Run(target, func(t *testing.T) {
			fixture := newProviderTestFixture(t)
			var groups []map[string]any
			if err := json.Unmarshal([]byte(`[{"name":"team","base-url":"https://relay.test","connection-pool":{"enabled":true,"idle-conn-timeout":"300s"},"keys":[{"api-key":"pool-existing","connection-pool":{"enabled":false}},{"api-key":"pool-sibling"}]}]`), &groups); err != nil {
				t.Fatal(err)
			}
			fixture.state.mu.Lock()
			fixture.state.storedGroups = map[string][]map[string]any{"codex": groups}
			fixture.state.codexProviders = flattenGroups("codex", groups, nil)
			fixture.state.mu.Unlock()
			body := fmt.Sprintf(`{"family":%q,"name":"Moved","base_url":"https://relay.test","keys":[{"api_key":""},{"api_key":"pool-new"}]}`, target)
			resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0", body)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("move failed: %d %s", resp.StatusCode, payload)
			}
			fixture.state.mu.Lock()
			defer fixture.state.mu.Unlock()
			isFound := false
			for _, group := range fixture.state.storedGroups[target] {
				for _, raw := range group["keys"].([]any) {
					key := raw.(map[string]any)
					if key["api-key"] != "pool-new" {
						continue
					}
					isFound = true
					if pool, hasPool := key["connection-pool"]; hasPool {
						t.Fatalf("new key copied another key's override: %#v", pool)
					}
					if group["connection-pool"].(map[string]any)["enabled"] != true {
						t.Fatal("new key lost its group default")
					}
				}
			}
			if !isFound {
				t.Fatal("new key missing after move")
			}
		})
	}
}

func TestProviderProtocolChangeKeepsStoredPoolWhenSourceKeyRotates(t *testing.T) {
	t.Parallel()
	for _, target := range []string{"claude", openAICompatibilityFamily} {
		t.Run(target, func(t *testing.T) {
			fixture := newProviderTestFixture(t)
			var groups []map[string]any
			if err := json.Unmarshal([]byte(`[{"name":"team","base-url":"https://relay.test","connection-pool":{"enabled":true,"idle-conn-timeout":"300s"},"keys":[{"api-key":"pool-existing","connection-pool":{"enabled":false}},{"api-key":"pool-sibling"}]}]`), &groups); err != nil {
				t.Fatal(err)
			}
			fixture.state.mu.Lock()
			fixture.state.storedGroups = map[string][]map[string]any{"codex": groups}
			fixture.state.codexProviders = flattenGroups("codex", groups, nil)
			fixture.state.mu.Unlock()
			body := fmt.Sprintf(`{"family":%q,"name":"Moved","base_url":"https://relay.test","keys":[{"api_key":"pool-rotated","source_index":0}]}`, target)
			resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0", body)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("move failed: %d %s", resp.StatusCode, payload)
			}
			fixture.state.mu.Lock()
			defer fixture.state.mu.Unlock()
			isFound := false
			for _, group := range fixture.state.storedGroups[target] {
				for _, raw := range group["keys"].([]any) {
					key := raw.(map[string]any)
					if key["api-key"] != "pool-rotated" {
						continue
					}
					isFound = true
					if !reflect.DeepEqual(key["connection-pool"], map[string]any{"enabled": false}) {
						t.Fatalf("rotated key lost its stored override: %#v", key["connection-pool"])
					}
					if group["connection-pool"].(map[string]any)["enabled"] != true {
						t.Fatal("rotated key lost the source group default")
					}
				}
			}
			if !isFound {
				t.Fatal("rotated key missing after move")
			}
		})
	}
}

func TestCompatibilityMovePreservesRotatedKeyOverrides(t *testing.T) {
	t.Parallel()
	fixture := newProviderTestFixture(t)
	var groups []map[string]any
	if err := json.Unmarshal([]byte(`[{"name":"team","base-url":"https://relay.test","connection-pool":{"enabled":true},"keys":[{"api-key":"pool-existing","connection-pool":{"enabled":false},"headers":{"X-Key":"one"},"models":[{"name":"key-model"}]},{"api-key":"pool-sibling"}]}]`), &groups); err != nil {
		t.Fatal(err)
	}
	fixture.state.mu.Lock()
	fixture.state.storedGroups = map[string][]map[string]any{openAICompatibilityFamily: groups}
	fixture.state.oaiProviders = flattenGroups(openAICompatibilityFamily, groups, nil)
	fixture.state.mu.Unlock()

	body := `{"family":"claude","name":"Moved","base_url":"https://relay.test","keys":[{"api_key":"pool-rotated","source_index":0},{"api_key":"pool-sibling","source_index":1}]}`
	resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0", body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("move failed: %d %s", resp.StatusCode, payload)
	}
	fixture.state.mu.Lock()
	defer fixture.state.mu.Unlock()
	for _, group := range fixture.state.storedGroups["claude"] {
		for _, raw := range group["keys"].([]any) {
			key := raw.(map[string]any)
			if key["api-key"] != "pool-rotated" {
				continue
			}
			if !reflect.DeepEqual(key["connection-pool"], map[string]any{"enabled": false}) {
				t.Fatalf("rotated key lost its pool override: %#v", key)
			}
			effective := map[string]any{}
			for field, value := range group {
				if field != "keys" {
					effective[field] = value
				}
			}
			for field, value := range key {
				if field != "connection-pool" {
					effective[field] = value
				}
			}
			if !reflect.DeepEqual(effective["headers"], map[string]any{"X-Key": "one"}) {
				t.Fatalf("rotated key lost its headers: %#v", effective)
			}
			models := effective["models"].([]any)
			if len(models) != 1 || models[0].(map[string]any)["name"] != "key-model" {
				t.Fatalf("rotated key lost its models: %#v", effective)
			}
			return
		}
	}
	t.Fatal("rotated key missing after move")
}

func TestProviderProtocolChangeCarriesOrStripsAllowVertexSignatures(t *testing.T) {
	t.Parallel()
	t.Run("gemini_to_interactions_carries_and_honors_override", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		*fixture.state.providerList("gemini") = []map[string]any{{
			"api-key": "sk-gem-1", "auth-index": "gm-1", "base-url": "https://relay.test/v1",
			"allow-vertex-signatures": true,
		}}
		fixture.state.mu.Unlock()

		// Without behavior in payload, moving gemini -> interactions preserves allow-vertex-signatures.
		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/gemini-0",
			`{"family":"interactions","name":"Relay","base_url":"https://relay.test/v1"}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("gemini -> interactions failed: %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		moved := (*fixture.state.providerList("interactions"))[0]
		fixture.state.mu.Unlock()
		if moved["allow-vertex-signatures"] != true {
			t.Fatalf("moved interactions key = %#v, want allow-vertex-signatures=true carried", moved)
		}

		// Explicit behavior.allow_vertex_signatures=false overrides while moving back interactions -> gemini.
		resp, payload = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/interactions-0",
			`{"family":"gemini","name":"Relay","base_url":"https://relay.test/v1","behavior":{"allow_vertex_signatures":false}}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("interactions -> gemini failed: %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		movedBack := (*fixture.state.providerList("gemini"))[0]
		fixture.state.mu.Unlock()
		if _, has := movedBack["allow-vertex-signatures"]; has {
			t.Fatalf("moved back gemini key = %#v, want allow-vertex-signatures cleared", movedBack)
		}
	})

	t.Run("gemini_to_claude_strips", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		*fixture.state.providerList("gemini") = []map[string]any{{
			"api-key": "sk-gem-2", "auth-index": "gm-2", "base-url": "https://relay.test/v1",
			"allow-vertex-signatures": true,
		}}
		fixture.state.mu.Unlock()

		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/gemini-0",
			`{"family":"claude","name":"Claude Relay","base_url":"https://relay.test/v1"}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("gemini -> claude failed: %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		claudeEntries := *fixture.state.providerList("claude")
		moved := claudeEntries[len(claudeEntries)-1]
		fixture.state.mu.Unlock()
		if _, has := moved["allow-vertex-signatures"]; has {
			t.Fatalf("moved claude key = %#v, want allow-vertex-signatures stripped", moved)
		}
	})
}

func TestProviderProtocolChangeHandlesVertexStreamArgsAndContextLength(t *testing.T) {
	t.Parallel()
	t.Run("vertex_to_gemini_strips_stream_args_and_keeps_max_context_length", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		*fixture.state.providerList("vertex") = []map[string]any{{
			"api-key":                        "sk-vx-1",
			"auth-index":                     "vx-1",
			"base-url":                       "https://relay.test/v1",
			"stream-function-call-arguments": true,
			"models": []any{map[string]any{
				"name": "gemini-2.5-pro", "alias": "pro", "openapi": true, "max-context-length": float64(400000),
			}},
		}}
		fixture.state.mu.Unlock()

		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/vertex-0",
			`{"family":"gemini","name":"Gemini Relay","base_url":"https://relay.test/v1","model_entries":[{"name":"gemini-2.5-pro","alias":"pro"}]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("vertex -> gemini failed: %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		geminiEntries := *fixture.state.providerList("gemini")
		moved := geminiEntries[len(geminiEntries)-1]
		fixture.state.mu.Unlock()
		if _, has := moved["stream-function-call-arguments"]; has {
			t.Fatalf("moved gemini key = %#v, want stream-function-call-arguments stripped", moved)
		}
		model := storedModel(t, moved, "gemini-2.5-pro")
		if model["max-context-length"] != float64(400000) {
			t.Fatalf("moved model = %#v, want max-context-length preserved", model)
		}
		if _, has := model["openapi"]; has {
			t.Fatalf("moved model = %#v, want vertex-only openapi stripped", model)
		}
	})

	t.Run("grouped_vertex_to_claude_strips_stream_args_and_gemini_to_vertex_sets_it", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"vertex": {{
				"name":                           "vx-team",
				"base-url":                       "https://vx.test/v1",
				"stream-function-call-arguments": true,
				"keys": []any{
					map[string]any{"api-key": "vk-1", "stream-function-call-arguments": true},
					map[string]any{"api-key": "vk-2", "stream-function-call-arguments": false},
				},
			}},
		}
		*fixture.state.providerList("vertex") = flattenGroups("vertex", fixture.state.storedGroups["vertex"], []map[string]any{
			{"api-key": "vk-1", "auth-index": "va-1"},
			{"api-key": "vk-2", "auth-index": "va-2"},
		})
		fixture.state.mu.Unlock()

		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/vertex-0?connection=true",
			`{"family":"claude","name":"Claude Moved","base_url":"https://vx.test/v1","expected_auth_indexes":["va-1","va-2"],"keys":[{"source_index":0,"api_key":""},{"source_index":1,"api_key":""}]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("vertex -> claude grouped move = %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		claudeGroups := fixture.state.storedGroups["claude"]
		fixture.state.mu.Unlock()
		movedGroup := claudeGroups[len(claudeGroups)-1]
		if _, has := movedGroup["stream-function-call-arguments"]; has {
			t.Fatalf("claude group retained stream-function-call-arguments: %#v", movedGroup)
		}
		for idx, rawKey := range anyList(movedGroup["keys"]) {
			if _, has := rawKey.(map[string]any)["stream-function-call-arguments"]; has {
				t.Fatalf("claude key %d retained stream-function-call-arguments: %#v", idx, rawKey)
			}
		}

		// Moving claude -> vertex honors behavior.stream_function_call_arguments=true and keeps max-context-length.
		fixture.state.mu.Lock()
		claudeEntries := *fixture.state.providerList("claude")
		expectedAuths := []string{
			claudeEntries[len(claudeEntries)-2]["auth-index"].(string),
			claudeEntries[len(claudeEntries)-1]["auth-index"].(string),
		}
		fixture.state.mu.Unlock()
		moveBackBody := fmt.Sprintf(
			`{"family":"vertex","name":"Vertex Back","base_url":"https://vx.test/v1","expected_auth_indexes":[%q,%q],"behavior":{"stream_function_call_arguments":true},"model_entries":[{"name":"gemini-2.5-pro","alias":"pro","options":{"max_context_length":400000}}],"keys":[{"source_index":0,"api_key":""}]}`,
			expectedAuths[0], expectedAuths[1],
		)
		resp, payload = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/claude-1?connection=true", moveBackBody)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("claude -> vertex grouped move = %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		vertexGroups := fixture.state.storedGroups["vertex"]
		fixture.state.mu.Unlock()
		vertexGroup := vertexGroups[len(vertexGroups)-1]
		if vertexGroup["stream-function-call-arguments"] != true {
			t.Fatalf("vertex group = %#v, want stream-function-call-arguments=true", vertexGroup)
		}
		if model := storedModel(t, vertexGroup, "gemini-2.5-pro"); model["max-context-length"] != float64(400000) {
			t.Fatalf("vertex model = %#v, want max-context-length=400000", model)
		}
	})
}

func TestGroupedFamilyMovePreservesSingleGroupAndRefusesDataLoss(t *testing.T) {
	t.Parallel()
	t.Run("openai_compat_multi_key_to_codex_stays_one_group_and_checks_auth_indexes", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{}
		fixture.state.oaiProviders = []map[string]any{{
			"name":     "multi-relay",
			"base-url": "https://relay.test/v1",
			"api-key-entries": []map[string]any{
				{"api-key": "sk-oai-1", "auth-index": "oai-ax-1", "proxy-url": "http://p1.test", "weight": float64(2)},
				{"api-key": "sk-oai-2", "auth-index": "oai-ax-2", "weight": float64(5)},
			},
		}}
		fixture.state.mu.Unlock()
		ctx := context.Background()
		for pref, doc := range map[string]string{
			repository.PreferenceProviderIcons:       `{"openai-compat-0":"OpenAI"}`,
			repository.PreferenceProviderBalancePins: `{"openai-compat-0":"1"}`,
		} {
			if err := fixture.handler.repo.PutPreference(ctx, pref, doc); err != nil {
				t.Fatal(err)
			}
		}

		// Stale expected_auth_indexes on compat move is refused before writing.
		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true",
			`{"family":"codex","expected_name":"multi-relay","expected_auth_indexes":["oai-ax-1","wrong"],"name":"Multi Relay","base_url":"https://relay.test/v1","keys":[{"source_index":0,"api_key":""},{"source_index":1,"api_key":""}]}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(payload), providerStaleIdentityCode) {
			t.Fatalf("stale compat move = %d %s, want 409 %s", resp.StatusCode, payload, providerStaleIdentityCode)
		}

		// Valid grouped move: 2 keys -> ONE codex v8 group, balance pin follows key 1 -> 0 when reversed.
		resp, payload = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true",
			`{"family":"codex","expected_name":"multi-relay","expected_auth_indexes":["oai-ax-1","oai-ax-2"],"name":"Multi Relay","base_url":"https://relay.test/v1","keys":[{"source_index":1,"api_key":"","weight":5},{"source_index":0,"api_key":"","proxy_url":"http://p1.test","weight":2}]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("grouped compat->codex move = %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		codexGroups := fixture.state.storedGroups["codex"]
		fixture.state.mu.Unlock()
		if len(codexGroups) != 2 {
			t.Fatalf("codex groups = %d, want 2 (existing solo + 1 moved 2-key group)", len(codexGroups))
		}
		movedKeys := codexGroups[1]["keys"].([]any)
		if len(movedKeys) != 2 {
			t.Fatalf("moved group keys = %d, want 2", len(movedKeys))
		}
		gotIcons, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderIcons)
		gotPins, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderBalancePins)
		if gotIcons["codex-1"] != "OpenAI" {
			t.Fatalf("anchor icon did not move to codex-1: %#v", gotIcons)
		}
		if gotPins["codex-1"] != "0" {
			t.Fatalf("balance pin did not remap to codex-1=0: %#v", gotPins)
		}
	})

	t.Run("native_to_openai_compat_refuses_unsupportable_group_states_before_writing", func(t *testing.T) {
		cases := []struct {
			name     string
			group    map[string]any
			body     string
			wantCode string
		}{
			{
				name: "mixed_enabled_status",
				group: map[string]any{
					"name": "mixed", "base-url": "https://relay.test/v1",
					"keys": []any{
						map[string]any{"api-key": "k1", "excluded-models": []any{"*"}},
						map[string]any{"api-key": "k2"},
					},
				},
				body:     `{"family":"openai-compatibility","name":"Mixed","base_url":"https://relay.test/v1","disabled":false,"expected_auth_indexes":["ax-1","ax-2"],"keys":[{"source_index":0,"api_key":""},{"source_index":1,"api_key":""}]}`,
				wantCode: providerMixedKeyStatusCode,
			},
			{
				name: "model_exclusions",
				group: map[string]any{
					"name": "excl", "base-url": "https://relay.test/v1",
					"excluded-models": []any{"gpt-4-legacy"},
					"keys":            []any{map[string]any{"api-key": "k1"}, map[string]any{"api-key": "k2"}},
				},
				body:     `{"family":"openai-compatibility","name":"Excl","base_url":"https://relay.test/v1","expected_auth_indexes":["ax-1","ax-2"],"keys":[{"source_index":0,"api_key":""},{"source_index":1,"api_key":""}]}`,
				wantCode: providerModelExclusionsCode,
			},
			{
				name: "distinct_per_key_retry_policy_even_when_unified_policy_submitted",
				group: map[string]any{
					"name": "policy", "base-url": "https://relay.test/v1",
					"request-retry": float64(1),
					"keys": []any{
						map[string]any{"api-key": "k1", "request-retry": float64(5)},
						map[string]any{"api-key": "k2"},
					},
				},
				body:     `{"family":"openai-compatibility","name":"Policy","base_url":"https://relay.test/v1","runtime_policy":{"cooling":"inherit","request_retry":2},"expected_auth_indexes":["ax-1","ax-2"],"keys":[{"source_index":0,"api_key":""},{"source_index":1,"api_key":""}]}`,
				wantCode: providerDistinctPolicyCode,
			},
			{
				name: "per_key_header_override",
				group: map[string]any{
					"name": "hdr", "base-url": "https://relay.test/v1",
					"keys": []any{
						map[string]any{"api-key": "k1", "headers": map[string]any{"X-Key": "one"}},
						map[string]any{"api-key": "k2"},
					},
				},
				body:     `{"family":"openai-compatibility","name":"Hdr","base_url":"https://relay.test/v1","expected_auth_indexes":["ax-1","ax-2"],"keys":[{"source_index":0,"api_key":""},{"source_index":1,"api_key":""}]}`,
				wantCode: providerKeyOverridesUnsupportedCode,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fixture := newProviderTestFixture(t)
				fixture.state.mu.Lock()
				fixture.state.storedGroups = map[string][]map[string]any{"codex": {tc.group}}
				fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
					{"api-key": "k1", "auth-index": "ax-1"},
					{"api-key": "k2", "auth-index": "ax-2"},
				})
				fixture.state.mu.Unlock()

				resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true", tc.body)
				if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(payload), tc.wantCode) {
					t.Fatalf("%s: got %d %s, want 400 %s", tc.name, resp.StatusCode, payload, tc.wantCode)
				}
				fixture.state.mu.Lock()
				writes := fixture.state.putCount
				fixture.state.mu.Unlock()
				if writes != 0 {
					t.Fatalf("%s: refused move wrote %d times to CPA", tc.name, writes)
				}
			})
		}
	})

	t.Run("native_grouped_move_preserves_later_key_websites_and_strips_vertex_signatures", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"gemini": {{
				"name":                    "gem-team",
				"base-url":                "https://gem.test/v1",
				"allow-vertex-signatures": true,
				"keys": []any{
					map[string]any{"api-key": "gk-1", "allow-vertex-signatures": true},
					map[string]any{"api-key": "gk-2", "allow-vertex-signatures": true},
				},
			}},
		}
		fixture.state.geminiProviders = flattenGroups("gemini", fixture.state.storedGroups["gemini"], []map[string]any{
			{"api-key": "gk-1", "auth-index": "ga-1"},
			{"api-key": "gk-2", "auth-index": "ga-2"},
		})
		fixture.state.mu.Unlock()
		ctx := context.Background()
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderWebsites, `{"gemini-0":"https://site-0.test","gemini-1":"https://site-1.test"}`); err != nil {
			t.Fatal(err)
		}
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderIcons, `{"gemini-0":"Gemini"}`); err != nil {
			t.Fatal(err)
		}

		// Move gemini -> claude, dropping key 0 and keeping key 1 only:
		// anchor icon lands on newIDs[0] (claude-1), and key 1's website survives onto claude-1.
		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/gemini-0?connection=true",
			`{"family":"claude","name":"Claude Moved","base_url":"https://gem.test/v1","expected_auth_indexes":["ga-1","ga-2"],"keys":[{"source_index":1,"api_key":""}]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("gemini->claude grouped move = %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		claudeGroups := fixture.state.storedGroups["claude"]
		fixture.state.mu.Unlock()
		movedGroup := claudeGroups[len(claudeGroups)-1]
		if _, has := movedGroup["allow-vertex-signatures"]; has {
			t.Fatalf("claude group retained allow-vertex-signatures: %#v", movedGroup)
		}
		movedKey := movedGroup["keys"].([]any)[0].(map[string]any)
		if _, has := movedKey["allow-vertex-signatures"]; has {
			t.Fatalf("claude key retained allow-vertex-signatures: %#v", movedKey)
		}
		gotIcons, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderIcons)
		gotWebsites, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderWebsites)
		if gotIcons["claude-1"] != "Gemini" {
			t.Fatalf("anchor icon lost when key 0 dropped: %#v", gotIcons)
		}
		if gotWebsites["claude-1"] != "https://site-1.test" {
			t.Fatalf("retained key 1 website lost on move: %#v", gotWebsites)
		}
	})

	t.Run("mixed_status_group_drop_enabled_preserves_retained_disabled_in_compat", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {{
				"name":     "mixed-status",
				"base-url": "https://mixed.test/v1",
				"keys": []any{
					map[string]any{"api-key": "mk-disabled", "excluded-models": []any{"*"}},
					map[string]any{"api-key": "mk-enabled"},
				},
			}},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
			{"api-key": "mk-disabled", "auth-index": "ma-1"},
			{"api-key": "mk-enabled", "auth-index": "ma-2"},
		})
		fixture.state.mu.Unlock()

		// Editor opens with disabled=false (group is not all-disabled), drops enabled key 1,
		// and moves retained disabled key 0 to openai-compatibility without toggling disabled.
		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"openai-compatibility","name":"Retained Disabled","base_url":"https://mixed.test/v1","disabled":false,"expected_auth_indexes":["ma-1","ma-2"],"keys":[{"source_index":0,"api_key":""}]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("move retaining disabled key = %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		moved := fixture.state.oaiProviders[len(fixture.state.oaiProviders)-1]
		fixture.state.mu.Unlock()
		if disabled, _ := moved["disabled"].(bool); !disabled {
			t.Fatalf("retained disabled key was silently enabled on compat move: %#v", moved)
		}
	})

	t.Run("compat_to_native_move_with_unindexed_key_still_requires_confirmation", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.oaiProviders = []map[string]any{{
			"name":     "unindexed-relay",
			"base-url": "https://relay.test/v1",
			"api-key-entries": []map[string]any{
				{"api-key": "uk-1", "auth-index": "ua-1"},
				{"api-key": "uk-2", "auth-index": ""},
			},
		}}
		fixture.state.mu.Unlock()

		// Omitting expected_auth_indexes while removing key 1 must be refused (409) even though key 1 has no live auth_index.
		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true",
			`{"family":"codex","expected_name":"unindexed-relay","name":"Moved","base_url":"https://relay.test/v1","keys":[{"source_index":0,"api_key":""}]}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(payload), providerStaleIdentityCode) {
			t.Fatalf("unconfirmed compat->native removal with unindexed key = %d %s, want 409 %s", resp.StatusCode, payload, providerStaleIdentityCode)
		}

		// Reading membership_tokens via GET ?connection=true allows confirmed removal.
		listResp, listBody := getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if listResp.StatusCode != http.StatusOK {
			t.Fatalf("list connection = %d %s", listResp.StatusCode, listBody)
		}
		var list ManagementProviderListResponseDTO
		if err := json.Unmarshal(listBody, &list); err != nil {
			t.Fatal(err)
		}
		var tokens []string
		for _, item := range list.Providers {
			if item.ID == "openai-compat-0" {
				tokens = item.MembershipTokens
			}
		}
		tokensJSON, _ := json.Marshal(tokens)
		resp, payload = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true",
			fmt.Sprintf(`{"family":"codex","expected_name":"unindexed-relay","expected_auth_indexes":%s,"name":"Moved","base_url":"https://relay.test/v1","keys":[{"source_index":0,"api_key":""}]}`, tokensJSON))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("confirmed compat->native removal with membership_tokens = %d %s", resp.StatusCode, payload)
		}
	})

	t.Run("grouped_move_verifies_destination_position_when_runtime_lagged_and_recovers_vertex_readback", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		// Stored codex already has existing group (hidden before reload while codex runtime is empty).
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {
				{"name": "codex-existing", "base-url": "https://existing.test/v1", "keys": []any{map[string]any{"api-key": "existing-k"}}},
			},
			"claude": {
				{"name": "claude-src", "base-url": "https://src.test/v1", "keys": []any{map[string]any{"api-key": "moved-k1"}, map[string]any{"api-key": "moved-k2"}}},
			},
		}
		fixture.state.codexProviders = []map[string]any{} // lagging runtime: len == 0!
		fixture.state.claudeProviders = flattenGroups("claude", fixture.state.storedGroups["claude"], []map[string]any{
			{"api-key": "moved-k1", "auth-index": "cl-1"},
			{"api-key": "moved-k2", "auth-index": "cl-2"},
		})
		fixture.state.mu.Unlock()
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderIcons, `{"codex-0":"ExistingIcon","claude-0":"MovedIcon"}`); err != nil {
			t.Fatal(err)
		}

		// Move claude-0 -> codex: pre-write codex runtime was 0, post-write runtime has [existing-k, moved-k1, moved-k2].
		// Must verify codex-1..codex-2 and preserve codex-0's ExistingIcon!
		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/claude-0?connection=true",
			`{"family":"codex","name":"Moved Codex","base_url":"https://src.test/v1","expected_auth_indexes":["cl-1","cl-2"],"keys":[{"source_index":0,"api_key":""},{"source_index":1,"api_key":""}]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("move with lagging dest runtime = %d %s", resp.StatusCode, payload)
		}
		var result struct {
			ID  string   `json:"id"`
			IDs []string `json:"ids"`
		}
		if err := json.Unmarshal(payload, &result); err != nil {
			t.Fatal(err)
		}
		if result.ID != "codex-1" || !reflect.DeepEqual(result.IDs, []string{"codex-1", "codex-2"}) {
			t.Fatalf("move returned unverified destination IDs: %+v, want codex-1 [codex-1 codex-2]", result)
		}
		gotIcons, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderIcons)
		if gotIcons["codex-0"] != "ExistingIcon" || gotIcons["codex-1"] != "MovedIcon" {
			t.Fatalf("move overwrote existing destination icon: %#v", gotIcons)
		}

		// Now test durable pending move reconciliation on Vertex readback failure!
		fixture.state.mu.Lock()
		fixture.state.storedGroups["gemini"] = []map[string]any{
			{"name": "gem-src", "base-url": "https://gem.test/v1", "keys": []any{map[string]any{"api-key": "vg-k1"}}},
		}
		fixture.state.geminiProviders = flattenGroups("gemini", fixture.state.storedGroups["gemini"], []map[string]any{
			{"api-key": "vg-k1", "auth-index": "vga-1"},
		})
		fixture.state.storedGroups["vertex"] = []map[string]any{}
		*fixture.state.providerList("vertex") = []map[string]any{}
		fixture.state.mu.Unlock()
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderIcons, `{"gemini-0":"VertexMovedIcon"}`); err != nil {
			t.Fatal(err)
		}
		// Record a pending move (simulating CPA committing gemini->vertex while Vertex readback failed).
		isOpenAPI := false
		fixture.handler.recordPendingConnectionRemap(ctx, pendingConnectionRemap{
			Kind:          pendingRemapMove,
			SourceFamily:  "gemini",
			SourceID:      "gemini-0",
			SourceCount:   1,
			TargetFamily:  "vertex",
			IsGroupedMove: true,
			Positions:     map[int]int{0: 0},
			ExpectedKeys:  buildPendingRemapKeysForNative(fixture.handler.cipher, management.ConfigFamilyVertex, []management.ConfigAPIKey{{APIKey: "vg-k1"}}),
			ExpectedVertex: buildPendingVertexExpectations(fixture.handler.cipher, management.ConfigFamilyVertex, []management.ConfigAPIKey{
				{APIKey: "vg-k1", OpenAPI: &isOpenAPI, OpenAPILocation: "global"},
			}),
			Edit: persistedMetadataEdit{Name: "Vertex Recovered"},
		})
		// While Vertex readback still disagrees (empty), writes to gemini or vertex are blocked (503).
		resp, payload = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/gemini-0/name?connection=true",
			`{"name":"Blocked","expected_auth_indexes":["vga-1"]}`)
		if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(payload), providerMetadataUnverifiedCode) {
			t.Fatalf("source family write during pending Vertex move = %d %s, want 503", resp.StatusCode, payload)
		}
		// Once CPA reflects the committed Vertex move with matching OpenAPI settings, GET reconciles once!
		fixture.state.mu.Lock()
		fixture.state.storedGroups["gemini"] = []map[string]any{}
		fixture.state.geminiProviders = []map[string]any{}
		fixture.state.storedGroups["vertex"] = []map[string]any{
			{"name": "vertex-1", "keys": []any{map[string]any{"api-key": "vg-k1", "openapi": false, "openapi-location": "global"}}},
		}
		*fixture.state.providerList("vertex") = flattenGroups("vertex", fixture.state.storedGroups["vertex"], nil)
		fixture.state.mu.Unlock()

		resp, payload = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("recovery GET after Vertex move = %d %s", resp.StatusCode, payload)
		}
		if fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("pending Vertex move remap did not drain after matching readback")
		}
		gotIcons, _ = fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderIcons)
		gotNames, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderNames)
		if gotIcons["vertex-0"] != "VertexMovedIcon" || gotIcons["gemini-0"] != "" || gotNames["vertex-0"] != "Vertex Recovered" {
			t.Fatalf("Vertex move recovery metadata mismatch: icons=%#v names=%#v", gotIcons, gotNames)
		}
	})

	t.Run("compat_move_verifies_v8_row_and_remaps_pin_for_reordered_keys", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		// V8 readback still lags with stale [relay(old)] at index 0!
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {},
			openAICompatibilityFamily: {
				{
					"name":     "relay",
					"base-url": "https://old-relay.test/v1",
					"keys":     []any{map[string]any{"api-key": "k-stale-old", "auth_index": "oa-old"}},
				},
			},
		}
		fixture.state.oaiProviders = []map[string]any{
			{
				"name":     "relay",
				"base-url": "https://old-relay.test/v1",
				"api-key-entries": []map[string]any{
					{"api-key": "k-stale-old", "auth-index": "oa-old"},
				},
			},
		}
		fixture.state.mu.Unlock()
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderBalancePins, `{"codex-0":"0"}`); err != nil {
			t.Fatal(err)
		}
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderIcons, `{"codex-0":"DeepSeek"}`); err != nil {
			t.Fatal(err)
		}

		expectedCompat := management.OpenAICompatibility{
			Name:    "relay",
			BaseURL: "https://new-relay.test/v1",
			APIKeyEntries: []management.APIKeyEntry{
				{APIKey: "k-1"},
				{APIKey: "k-2"},
			},
		}
		fixture.handler.recordPendingConnectionRemap(ctx, pendingConnectionRemap{
			Kind:                              pendingRemapMove,
			SourceFamily:                      "codex",
			SourceID:                          "codex-0",
			SourceCount:                       2,
			TargetFamily:                      openAICompatibilityFamily,
			ExpectedCompatName:                "relay",
			ExpectedCompatEndpointFingerprint: providerEndpointFingerprint(fixture.handler.cipher, management.ConfigKeyFamily(openAICompatibilityFamily), "https://new-relay.test/v1"),
			ExpectedKeys:                      buildPendingRemapKeysForCompat(fixture.handler.cipher, "relay", expectedCompat),
			IsGroupedMove:                     true,
			Positions:                         map[int]int{0: 0, 1: 1},
		})

		// V8 readback still shows stale "relay" at index 0: reconciliation must NOT match openai-compat-0!
		_, _ = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if !fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("compat move matched stale row 0 instead of waiting for new row 1")
		}

		// Now v8 readback settles with "other" at 0 and new "relay" at 1, AND reversed key order [k-2, k-1]!
		fixture.state.mu.Lock()
		fixture.state.storedGroups[openAICompatibilityFamily] = []map[string]any{
			{"name": "other", "base-url": "https://other.test/v1", "keys": []any{map[string]any{"api-key": "k-other", "auth_index": "oa-other"}}},
			{
				"name":     "relay",
				"base-url": "https://new-relay.test/v1",
				"keys": []any{
					map[string]any{"api-key": "k-2", "auth_index": "oa-2"},
					map[string]any{"api-key": "k-1", "auth_index": "oa-1"},
				},
			},
		}
		fixture.state.oaiProviders = []map[string]any{
			{"name": "other", "base-url": "https://other.test/v1", "api-key-entries": []map[string]any{{"api-key": "k-other", "auth-index": "oa-other"}}},
			{
				"name":     "relay",
				"base-url": "https://new-relay.test/v1",
				"api-key-entries": []map[string]any{
					{"api-key": "k-2", "auth-index": "oa-2"},
					{"api-key": "k-1", "auth-index": "oa-1"},
				},
			},
		}
		fixture.state.mu.Unlock()

		resp, payload := getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("recovery GET = %d %s", resp.StatusCode, payload)
		}
		if fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("compat move remap did not drain after v8 readback settled")
		}
		pins, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderBalancePins)
		icons, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderIcons)
		if pins["openai-compat-1"] != "1" || pins["openai-compat-0"] != "" || icons["openai-compat-1"] != "DeepSeek" {
			t.Fatalf("reordered compat move metadata mismatch: pins=%#v icons=%#v", pins, icons)
		}
	})

	t.Run("native_move_preserves_per_key_base_url_and_compat_move_refuses_distinct_per_key_base_url", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {{
				"name":     "codex-mixed-url",
				"base-url": "https://group.test/v1",
				"keys": []any{
					map[string]any{"api-key": "ck-1", "base-url": "https://key0-custom.test/v1"},
					map[string]any{"api-key": "ck-2"},
				},
			}},
			"claude": {},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
			{"api-key": "ck-1", "auth-index": "ca-1"},
			{"api-key": "ck-2", "auth-index": "ca-2"},
		})
		fixture.state.claudeProviders = []map[string]any{}
		fixture.state.mu.Unlock()

		// 1. Moving to openai-compatibility must refuse distinct per-key base-url before touching either family.
		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"openai-compatibility","name":"Should Refuse","base_url":"https://group.test/v1","expected_auth_index":"ca-1","expected_auth_indexes":["ca-1","ca-2"],"keys":[{"source_index":0,"api_key":""},{"source_index":1,"api_key":""}]}`)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(payload), providerKeyOverridesUnsupportedCode) {
			t.Fatalf("native->compat move with per-key base-url = %d %s, want 400 %s", resp.StatusCode, payload, providerKeyOverridesUnsupportedCode)
		}
		fixture.state.mu.Lock()
		putsAfterRefusal := fixture.state.putCount
		fixture.state.mu.Unlock()
		if putsAfterRefusal != 0 {
			t.Fatalf("refused native->compat move wrote to CPA: putCount=%d", putsAfterRefusal)
		}

		// 2. Moving to another native family (claude) must preserve key 0's per-key base-url override
		// while key 1 inherits the submitted group URL.
		resp, payload = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"claude","name":"Moved Native","base_url":"https://moved-group.test/v1","expected_auth_index":"ca-1","expected_auth_indexes":["ca-1","ca-2"],"keys":[{"source_index":0,"api_key":""},{"source_index":1,"api_key":""}]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("native->native move with per-key base-url = %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		claudeGroups := fixture.state.storedGroups["claude"]
		fixture.state.mu.Unlock()
		if len(claudeGroups) != 1 {
			t.Fatalf("expected 1 destination claude group, got %#v", claudeGroups)
		}
		destKeys := claudeGroups[0]["keys"].([]any)
		k0 := destKeys[0].(map[string]any)
		k1 := destKeys[1].(map[string]any)
		if claudeGroups[0]["base-url"] != "https://moved-group.test/v1" {
			t.Fatalf("destination group base-url = %v", claudeGroups[0]["base-url"])
		}
		if k0["base-url"] != "https://key0-custom.test/v1" {
			t.Fatalf("retained key 0 lost per-key base-url override: %#v", k0)
		}
		if _, hasK1URL := k1["base-url"]; hasK1URL {
			t.Fatalf("inheriting key 1 unexpectedly gained explicit base-url: %#v", k1)
		}
	})

	t.Run("refused_move_discards_write_ahead_intent_and_uncommitted_move_recovers_only_if_stored", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {{
				"name":     "src-grp",
				"base-url": "https://src.test/v1",
				"keys":     []any{map[string]any{"api-key": "sk-move"}},
			}},
			openAICompatibilityFamily: {{
				"name":     "existing-relay",
				"base-url": "https://existing.test/v1",
				"keys":     []any{map[string]any{"api-key": "sk-existing"}},
			}},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{{"api-key": "sk-move", "auth-index": "ca-1"}})
		fixture.state.oaiProviders = flattenGroups(openAICompatibilityFamily, fixture.state.storedGroups[openAICompatibilityFamily], nil)
		fixture.state.mu.Unlock()
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderIcons, `{"codex-0":"SourceIcon"}`); err != nil {
			t.Fatal(err)
		}

		// Destination name conflict refuses move and must discard prepared write-ahead intent immediately.
		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"openai-compatibility","name":"existing-relay","base_url":"https://src.test/v1","expected_auth_index":"ca-1","expected_auth_indexes":["ca-1"]}`)
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("destination conflict move = %d %s, want 409", resp.StatusCode, payload)
		}
		if fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("destination-conflict move leaked pending remap intent")
		}

		// Simulated crashed uncommitted move whose target ALREADY existed in CPA while source is STILL present
		// must NEVER falsely commit the move (source removal must also be verified!), and once past its
		// in-flight window it is discarded without touching SourceIcon.
		srcGroup := management.StoredConfigKeyGroupFromMap(fixture.state.storedGroups["codex"][0])
		ghostMove := pendingConnectionRemap{
			ID:                                "ghost-move-1",
			Kind:                              pendingRemapMove,
			Committed:                         false,
			PreparedAtUnixMS:                  fixture.handler.now().UnixMilli() - pendingPreparedInFlightTTL.Milliseconds() - 1000,
			BeforeSourceGroupFingerprint:      storedConfigKeyGroupFingerprint(fixture.handler.cipher, srcGroup),
			SourceFamily:                      "codex",
			SourceID:                          "codex-0",
			SourceCount:                       1,
			TargetFamily:                      openAICompatibilityFamily,
			ExpectedCompatName:                "existing-relay",
			ExpectedCompatEndpointFingerprint: providerEndpointFingerprint(fixture.handler.cipher, management.ConfigKeyFamily(openAICompatibilityFamily), "https://existing.test/v1"),
			ExpectedKeys:                      []pendingRemapKeySpec{{KeyFingerprint: providerCompatStoredKeyFingerprint(fixture.handler.cipher, "existing-relay", "sk-existing", "", nil)}},
			IsGroupedMove:                     true,
			Positions:                         map[int]int{0: 0},
		}
		if err := fixture.handler.preparePendingConnectionRemap(ctx, &ghostMove); err != nil {
			t.Fatal(err)
		}
		_, _ = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if fixture.handler.hasPendingConnectionRemaps(ctx) {
			t.Fatal("expired unapplied prepared move intent was not discarded during recovery")
		}
		icons, _ := fixture.handler.loadStringPreference(ctx, repository.PreferenceProviderIcons)
		if icons["codex-0"] != "SourceIcon" {
			t.Fatalf("discarded move altered source overlays: %#v", icons)
		}
	})

	t.Run("compat_move_compares_explicit_key_base_url_override_against_destination_url", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {{
				"name":     "explicit-repeat",
				"base-url": "https://old.example.test/v1",
				"keys": []any{
					map[string]any{"api-key": "sk-repeat", "base-url": "https://old.example.test/v1"},
				},
			}},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
			{"api-key": "sk-repeat", "auth-index": "ca-1"},
		})
		fixture.state.mu.Unlock()

		// Moving to openai-compatibility with a DIFFERENT destination URL must refuse before writing either family.
		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"openai-compatibility","name":"Changed URL","base_url":"https://new.example.test/v1","expected_auth_index":"ca-1","expected_auth_indexes":["ca-1"]}`)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(payload), providerKeyOverridesUnsupportedCode) {
			t.Fatalf("compat move changing URL of key with explicit override = %d %s, want 400 %s", resp.StatusCode, payload, providerKeyOverridesUnsupportedCode)
		}
		fixture.state.mu.Lock()
		puts := fixture.state.putCount
		fixture.state.mu.Unlock()
		if puts != 0 {
			t.Fatalf("refused compat move wrote to CPA: putCount=%d", puts)
		}

		// Moving with a blank destination URL would drop the key's explicit override -> refuse before PATCH!
		resp, payload = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"openai-compatibility","name":"Blank URL","base_url":"","expected_auth_index":"ca-1","expected_auth_indexes":["ca-1"]}`)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(payload), providerKeyOverridesUnsupportedCode) {
			t.Fatalf("compat move with blank destination URL on explicit key override = %d %s, want 400 %s", resp.StatusCode, payload, providerKeyOverridesUnsupportedCode)
		}
		fixture.state.mu.Lock()
		puts = fixture.state.putCount
		fixture.state.mu.Unlock()
		if puts != 0 {
			t.Fatalf("refused blank-URL compat move wrote to CPA: putCount=%d", puts)
		}

		// Moving with matching destination URL https://old.example.test/v1 succeeds.
		resp, payload = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"openai-compatibility","name":"Same URL","base_url":"https://old.example.test/v1","expected_auth_index":"ca-1","expected_auth_indexes":["ca-1"]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("compat move with matching destination URL = %d %s", resp.StatusCode, payload)
		}
	})

	t.Run("compat_to_codex_move_rejects_blank_base_url_before_patch", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			openAICompatibilityFamily: {{
				"name":     "src-compat",
				"base-url": "https://relay.example.test/v1",
				"keys":     []any{map[string]any{"api-key": "sk-c1"}},
			}},
		}
		fixture.state.oaiProviders = flattenGroups(openAICompatibilityFamily, fixture.state.storedGroups[openAICompatibilityFamily], []map[string]any{
			{"name": "src-compat", "api-key-entries": []map[string]any{{"api-key": "sk-c1", "auth-index": "oa-1"}}},
		})
		fixture.state.mu.Unlock()

		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true",
			`{"family":"codex","name":"Moved Codex","base_url":"","expected_name":"src-compat","expected_auth_indexes":["oa-1"]}`)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("compat->codex move with blank base_url = %d %s, want 400", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		puts := fixture.state.putCount
		fixture.state.mu.Unlock()
		if puts != 0 {
			t.Fatalf("refused compat->codex blank-URL move wrote to CPA: putCount=%d", puts)
		}
	})
}

func TestProviderProtocolChangeStripsOrAppliesCodexDisableImageGeneration(t *testing.T) {
	t.Parallel()

	t.Run("grouped_codex_to_claude_strips_group_and_key_overrides", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.claudeProviders = nil
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {{
				"name":                     "azure-codex",
				"base-url":                 "https://relay.example.test/v1",
				"disable-image-generation": "chat",
				"keys": []any{
					map[string]any{"api-key": "sk-cx-1", "disable-image-generation": false},
					map[string]any{"api-key": "sk-cx-2", "disable-image-generation": "passthrough"},
				},
			}},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
			{"api-key": "sk-cx-1", "auth-index": "cx-1"},
			{"api-key": "sk-cx-2", "auth-index": "cx-2"},
		})
		fixture.state.mu.Unlock()

		// Submitting disable_image_generation on a move out of codex is rejected before writing.
		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"claude","name":"Moved","base_url":"https://relay.example.test","expected_auth_indexes":["cx-1","cx-2"],"behavior":{"disable_image_generation":"chat"}}`)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("codex->claude with disable_image_generation = %d %s, want 400", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		if fixture.state.putCount != 0 {
			fixture.state.mu.Unlock()
			t.Fatalf("rejected move wrote to CPA: putCount=%d", fixture.state.putCount)
		}
		fixture.state.mu.Unlock()

		// Valid move codex -> claude strips disable-image-generation from group and every key.
		resp, payload = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"claude","name":"Moved Claude","base_url":"https://relay.example.test","expected_auth_indexes":["cx-1","cx-2"],"keys":[{"api_key":"","source_index":0},{"api_key":"","source_index":1}]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("codex->claude move = %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		claudeGroups := fixture.state.storedGroups["claude"]
		fixture.state.mu.Unlock()
		if len(claudeGroups) != 1 {
			t.Fatalf("claudeGroups = %#v, want 1", claudeGroups)
		}
		if _, has := claudeGroups[0]["disable-image-generation"]; has {
			t.Fatalf("claude group retained disable-image-generation: %#v", claudeGroups[0])
		}
		for i, rawKey := range anyList(claudeGroups[0]["keys"]) {
			if _, has := rawKey.(map[string]any)["disable-image-generation"]; has {
				t.Fatalf("claude key %d retained disable-image-generation: %#v", i, rawKey)
			}
		}
	})

	t.Run("grouped_codex_to_openai_compat_strips_overrides_and_back_applies_them", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.oaiProviders = nil
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {{
				"name":                     "azure-codex",
				"base-url":                 "https://relay.example.test/v1",
				"disable-image-generation": true,
				"keys": []any{
					map[string]any{"api-key": "sk-cx-1", "disable-image-generation": false},
					map[string]any{"api-key": "sk-cx-2"},
				},
			}},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
			{"api-key": "sk-cx-1", "auth-index": "cx-1"},
			{"api-key": "sk-cx-2", "auth-index": "cx-2"},
		})
		fixture.state.mu.Unlock()

		// codex -> openai-compatibility strips disable-image-generation cleanly.
		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"openai-compatibility","name":"Moved Compat","base_url":"https://relay.example.test/v1","expected_auth_indexes":["cx-1","cx-2"],"keys":[{"api_key":"","source_index":0},{"api_key":"","source_index":1}]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("codex->compat move = %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		oaiGroups := fixture.state.storedGroups[openAICompatibilityFamily]
		oaiAuth0 := fmt.Sprint(anyList(fixture.state.oaiProviders[0]["api-key-entries"])[0].(map[string]any)["auth-index"])
		oaiAuth1 := fmt.Sprint(anyList(fixture.state.oaiProviders[0]["api-key-entries"])[1].(map[string]any)["auth-index"])
		fixture.state.mu.Unlock()
		if len(oaiGroups) != 1 {
			t.Fatalf("oaiGroups = %#v, want 1", oaiGroups)
		}
		if _, has := oaiGroups[0]["disable-image-generation"]; has {
			t.Fatalf("openai-compatibility group retained disable-image-generation: %#v", oaiGroups[0])
		}
		for i, rawKey := range anyList(oaiGroups[0]["keys"]) {
			if _, has := rawKey.(map[string]any)["disable-image-generation"]; has {
				t.Fatalf("openai-compatibility key %d retained disable-image-generation: %#v", i, rawKey)
			}
		}

		// openai-compatibility -> codex accepts and writes group + per-key disable_image_generation.
		moveBack := fmt.Sprintf(`{
			"family": "codex",
			"name": "Back to Codex",
			"base_url": "https://relay.example.test/v1",
			"expected_name": "Moved Compat",
			"expected_auth_indexes": [%q, %q],
			"behavior": {"disable_image_generation": "false"},
			"keys": [
				{"api_key": "", "source_index": 0, "disable_image_generation": "chat"},
				{"api_key": "", "source_index": 1}
			]
		}`, oaiAuth0, oaiAuth1)
		resp, payload = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true", moveBack)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("compat->codex move = %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		codexGroups := fixture.state.storedGroups["codex"]
		fixture.state.mu.Unlock()
		if len(codexGroups) != 1 || codexGroups[0]["disable-image-generation"] != false {
			t.Fatalf("moved back codex group = %#v, want explicit bool false on group", codexGroups)
		}
		movedKeys := anyList(codexGroups[0]["keys"])
		if movedKeys[0].(map[string]any)["disable-image-generation"] != "chat" {
			t.Fatalf("moved key 0 = %#v, want chat", movedKeys[0])
		}
		if _, has := movedKeys[1].(map[string]any)["disable-image-generation"]; has {
			t.Fatalf("moved key 1 unexpectedly got override: %#v", movedKeys[1])
		}
	})

	t.Run("grouped_codex_to_xai_strips_http_to_websockets", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {{
				"name":               "codex-ws",
				"base-url":           "https://relay.example.test/v1",
				"http-to-websockets": true,
				"keys": []any{
					map[string]any{"api-key": "sk-cx-1", "websockets": true, "http-to-websockets": true},
					map[string]any{"api-key": "sk-cx-2", "http-to-websockets": true},
				},
			}},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], []map[string]any{
			{"api-key": "sk-cx-1", "auth-index": "cx-1"},
			{"api-key": "sk-cx-2", "auth-index": "cx-2"},
		})
		fixture.state.mu.Unlock()

		// Moving codex -> xai with http_to_websockets in request payload must fail 400 before CPA writes.
		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"xai","name":"Moved xAI","base_url":"https://relay.example.test/v1","expected_auth_indexes":["cx-1","cx-2"],"behavior":{"http_to_websockets":true}}`)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("codex->xai with http_to_websockets = %d %s, want 400", resp.StatusCode, payload)
		}

		// Valid move codex -> xai strips http-to-websockets from both group and keys.
		resp, payload = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/codex-0?connection=true",
			`{"family":"xai","name":"Moved xAI","base_url":"https://relay.example.test/v1","expected_auth_indexes":["cx-1","cx-2"],"behavior":{"websockets":true},"keys":[{"api_key":"","source_index":0},{"api_key":"","source_index":1}]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("codex->xai move = %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		xaiGroups := fixture.state.storedGroups["xai"]
		fixture.state.mu.Unlock()
		movedGroup := xaiGroups[len(xaiGroups)-1]
		if _, has := movedGroup["http-to-websockets"]; has {
			t.Fatalf("xai group retained http-to-websockets: %#v", movedGroup)
		}
		for i, rawKey := range anyList(movedGroup["keys"]) {
			if _, has := rawKey.(map[string]any)["http-to-websockets"]; has {
				t.Fatalf("xai key %d retained http-to-websockets: %#v", i, rawKey)
			}
			if rawKey.(map[string]any)["websockets"] != true {
				t.Fatalf("xai key %d = %#v, want websockets=true preserved from target behavior", i, rawKey)
			}
		}
	})

	t.Run("grouped_move_allows_distinct_prefix_gemini_sibling_and_refuses_hidden_duplicate_resurrection", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"gemini": {
				{"name": "gemini-1", "base-url": "https://generativelanguage.googleapis.com", "prefix": "aistudio", "keys": []any{map[string]any{"api-key": "sk-gem-shared", "auth_index": "shared-idx"}}},
				{"name": "agy-compat", "base-url": "https://generativelanguage.googleapis.com", "keys": []any{map[string]any{"api-key": "sk-gem-shared", "auth_index": "shared-idx"}}},
			},
			"interactions": {
				{"name": "inter-aistudio", "base-url": "https://generativelanguage.googleapis.com", "prefix": "aistudio", "keys": []any{map[string]any{"api-key": "sk-gem-shared", "auth_index": "inter-idx"}}},
			},
		}
		fixture.state.geminiProviders = flattenGroups("gemini", fixture.state.storedGroups["gemini"], []map[string]any{
			{"api-key": "sk-gem-shared", "auth-index": "shared-idx"},
		})
		fixture.state.mu.Unlock()

		// Read routing-bound membership tokens for the shared-auth_index Gemini siblings.
		listResp, listBody := getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true")
		if listResp.StatusCode != http.StatusOK {
			t.Fatalf("GET connections = %d %s", listResp.StatusCode, listBody)
		}
		var connList ManagementProviderListResponseDTO
		if err := json.Unmarshal(listBody, &connList); err != nil {
			t.Fatal(err)
		}
		var tok0, tok1 string
		for _, item := range connList.Providers {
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
			t.Fatalf("expected distinct hmac membership_tokens for shared-auth_index siblings, got %q vs %q", tok0, tok1)
		}

		// Omitted tokens, raw shared auth_index, and mismatched sibling tokens must all be refused before any CPA write.
		writesBefore := countProviderWrites(fixture.state)
		for _, check := range []struct {
			name, body string
		}{
			{"omitted tokens", `{"family":"interactions","name":"Moved Gemini1","base_url":"https://generativelanguage.googleapis.com"}`},
			{"raw shared auth_index", `{"family":"interactions","name":"Moved Gemini1","base_url":"https://generativelanguage.googleapis.com","expected_auth_index":"shared-idx","expected_auth_indexes":["shared-idx"]}`},
			{"mismatched sibling token", fmt.Sprintf(`{"family":"interactions","name":"Moved Gemini1","base_url":"https://generativelanguage.googleapis.com","expected_auth_index":"shared-idx","expected_auth_indexes":[%q]}`, tok0)},
		} {
			resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/gemini-1?connection=true", check.body)
			if resp.StatusCode != http.StatusConflict || !strings.Contains(string(payload), providerStaleIdentityCode) {
				t.Fatalf("ambiguous/stale move (%s) = %d %s, want 409 %s", check.name, resp.StatusCode, payload, providerStaleIdentityCode)
			}
		}
		if after := countProviderWrites(fixture.state); after != writesBefore {
			t.Fatalf("refused ambiguous/stale move wrote to CPA: before=%d after=%d", writesBefore, after)
		}

		// Reordering [gemini-0, gemini-1] -> [gemini-1, gemini-0] on the same handler (same HMAC key)
		// rejects both omitted-token and pre-reorder stale-token moves at index 0.
		reorderFixture := newProviderTestFixture(t)
		reorderFixture.state.mu.Lock()
		reorderFixture.state.storedGroups = map[string][]map[string]any{
			"gemini": {
				{"name": "gemini-1", "base-url": "https://generativelanguage.googleapis.com", "prefix": "aistudio", "keys": []any{map[string]any{"api-key": "sk-gem-shared", "auth_index": "shared-idx"}}},
				{"name": "agy-compat", "base-url": "https://generativelanguage.googleapis.com", "keys": []any{map[string]any{"api-key": "sk-gem-shared", "auth_index": "shared-idx"}}},
			},
		}
		reorderFixture.state.geminiProviders = flattenGroups("gemini", reorderFixture.state.storedGroups["gemini"], []map[string]any{
			{"api-key": "sk-gem-shared", "auth-index": "shared-idx"},
		})
		reorderFixture.state.mu.Unlock()
		preResp, preBody := doJSON(t, reorderFixture.client, http.MethodGet, reorderFixture.baseURL+providersEndpoint+"?connection=true", "")
		if preResp.StatusCode != http.StatusOK {
			t.Fatalf("GET pre-reorder connections = %d %s", preResp.StatusCode, preBody)
		}
		var preList ManagementProviderListResponseDTO
		if err := json.Unmarshal(preBody, &preList); err != nil {
			t.Fatal(err)
		}
		var preTok0 string
		for _, item := range preList.Providers {
			if item.ID == "gemini-0" && len(item.MembershipTokens) == 1 {
				preTok0 = item.MembershipTokens[0]
			}
		}
		if !strings.HasPrefix(preTok0, "hmac:") {
			t.Fatalf("expected pre-reorder hmac token for gemini-0, got %q", preTok0)
		}
		reorderFixture.state.mu.Lock()
		reorderFixture.state.storedGroups["gemini"] = []map[string]any{
			reorderFixture.state.storedGroups["gemini"][1],
			reorderFixture.state.storedGroups["gemini"][0],
		}
		reorderFixture.state.geminiProviders = flattenGroups("gemini", reorderFixture.state.storedGroups["gemini"], []map[string]any{
			{"api-key": "sk-gem-shared", "auth-index": "shared-idx"},
		})
		reorderFixture.state.mu.Unlock()
		reorderWritesBefore := countProviderWrites(reorderFixture.state)
		for _, body := range []string{
			`{"family":"interactions","name":"Omitted Move","base_url":"https://generativelanguage.googleapis.com"}`,
			fmt.Sprintf(`{"family":"interactions","name":"Stale Move","base_url":"https://generativelanguage.googleapis.com","expected_auth_index":"shared-idx","expected_auth_indexes":[%q]}`, preTok0),
		} {
			resp, payload := doJSON(t, reorderFixture.client, http.MethodPut, reorderFixture.baseURL+providersEndpoint+"/gemini-0?connection=true", body)
			if resp.StatusCode != http.StatusConflict || !strings.Contains(string(payload), providerStaleIdentityCode) {
				t.Fatalf("reordered move = %d %s, want 409 %s", resp.StatusCode, payload, providerStaleIdentityCode)
			}
		}
		if after := countProviderWrites(reorderFixture.state); after != reorderWritesBefore {
			t.Fatalf("refused reordered move wrote to CPA: before=%d after=%d", reorderWritesBefore, after)
		}

		// Moving gemini-1 (no prefix) into interactions (which has prefix="aistudio" with same key/URL) succeeds with its own token.
		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/gemini-1?connection=true",
			fmt.Sprintf(`{"family":"interactions","name":"Moved Gemini1","base_url":"https://generativelanguage.googleapis.com","expected_auth_index":"shared-idx","expected_auth_indexes":[%q]}`, tok1))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("move distinct-prefix gemini-1 -> interactions = %d %s, want 200", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		geminiRemaining := fixture.state.storedGroups["gemini"]
		interAfter := fixture.state.storedGroups["interactions"]
		fixture.state.mu.Unlock()
		if len(geminiRemaining) != 1 || geminiRemaining[0]["name"] != "gemini-1" {
			t.Fatalf("remaining gemini groups = %#v, want only gemini-1", geminiRemaining)
		}
		if len(interAfter) != 2 {
			t.Fatalf("interactions groups = %#v, want 2", interAfter)
		}

		// Moving a Gemini group that shadows a hidden duplicate twin refuses with provider_hidden_duplicate_conflict.
		hiddenFixture := newProviderTestFixture(t)
		hiddenFixture.state.mu.Lock()
		hiddenFixture.state.storedGroups = map[string][]map[string]any{
			"gemini": {
				{"name": "g-1", "base-url": "https://generativelanguage.googleapis.com", "keys": []any{map[string]any{"api-key": "dup", "auth_index": "idx-dup"}}},
				{"name": "g-2", "base-url": "https://generativelanguage.googleapis.com", "keys": []any{map[string]any{"api-key": "dup", "auth_index": "idx-dup"}}},
			},
		}
		hiddenFixture.state.geminiProviders = flattenGroups("gemini", hiddenFixture.state.storedGroups["gemini"], []map[string]any{
			{"api-key": "dup", "auth-index": "idx-dup"},
		})
		hiddenFixture.state.mu.Unlock()
		writesBefore = countProviderWrites(hiddenFixture.state)

		resp, payload = doJSON(t, hiddenFixture.client, http.MethodPut, hiddenFixture.baseURL+providersEndpoint+"/gemini-0?connection=true",
			`{"family":"interactions","name":"Moved Dup","base_url":"https://generativelanguage.googleapis.com","expected_auth_index":"idx-dup","expected_auth_indexes":["idx-dup"]}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(payload), providerHiddenDuplicateConflictCode) {
			t.Fatalf("move hidden-duplicate gemini-0 = %d %s, want 409 %s", resp.StatusCode, payload, providerHiddenDuplicateConflictCode)
		}
		if after := countProviderWrites(hiddenFixture.state); after != writesBefore {
			t.Fatalf("refused hidden-duplicate move wrote to CPA: before=%d after=%d", writesBefore, after)
		}
	})
}

func TestProviderProtocolMovePreservesAccountIDs(t *testing.T) {
	t.Parallel()

	t.Run("compat_to_native_inherits_provider_default_and_keeps_key_override", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.claudeProviders = nil
		fixture.state.storedGroups = map[string][]map[string]any{
			openAICompatibilityFamily: {{
				"name":       "relay-acct",
				"account-id": "org-default",
				"base-url":   "https://relay.example.test/v1",
				"keys": []any{
					map[string]any{"api-key": "sk-m1"},
					map[string]any{"api-key": "sk-m2", "account-id": "org-special"},
				},
			}},
		}
		fixture.state.oaiProviders = flattenGroups(openAICompatibilityFamily, fixture.state.storedGroups[openAICompatibilityFamily], []map[string]any{
			{"name": "relay-acct", "api-key-entries": []map[string]any{
				{"api-key": "sk-m1", "auth-index": "oa-m1"},
				{"api-key": "sk-m2", "auth-index": "oa-m2"},
			}},
		})
		fixture.state.mu.Unlock()

		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true",
			`{"family":"claude","name":"Moved Claude","base_url":"https://relay.example.test/v1","expected_name":"relay-acct","expected_auth_indexes":["oa-m1","oa-m2"]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("compat->claude move = %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		keys := fixture.state.storedGroups["claude"][0]["keys"].([]any)
		k0 := keys[0].(map[string]any)
		k1 := keys[1].(map[string]any)
		fixture.state.mu.Unlock()
		if k0["account-id"] != "org-default" || k1["account-id"] != "org-special" {
			t.Fatalf("moved claude keys account-id = [%v, %v], want [org-default, org-special]", k0["account-id"], k1["account-id"])
		}
	})

	t.Run("native_to_compat_preserves_per_key_account_ids_and_sets_provider_default", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.oaiProviders = nil
		fixture.state.storedGroups = map[string][]map[string]any{
			"claude": {{
				"name":     "team-claude",
				"base-url": "https://relay.example.test/v1",
				"keys": []any{
					map[string]any{"api-key": "sk-c1", "account-id": "acct-one"},
					map[string]any{"api-key": "sk-c2", "account-id": "acct-two"},
				},
			}},
		}
		fixture.state.claudeProviders = flattenGroups("claude", fixture.state.storedGroups["claude"], []map[string]any{
			{"api-key": "sk-c1", "auth-index": "cl-1"},
			{"api-key": "sk-c2", "auth-index": "cl-2"},
		})
		fixture.state.mu.Unlock()

		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/claude-0?connection=true",
			`{"family":"openai-compatibility","name":"Moved Compat","account_id":"  org-fallback  ","base_url":"https://relay.example.test/v1","expected_auth_indexes":["cl-1","cl-2"]}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("claude->compat move = %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		compatGroup := fixture.state.storedGroups[openAICompatibilityFamily][0]
		keys := compatGroup["keys"].([]any)
		k0 := keys[0].(map[string]any)
		k1 := keys[1].(map[string]any)
		fixture.state.mu.Unlock()
		if compatGroup["account-id"] != "org-fallback" || k0["account-id"] != "acct-one" || k1["account-id"] != "acct-two" {
			t.Fatalf("moved compat group = %#v", compatGroup)
		}
	})

	t.Run("legacy_native_move_does_not_copy_retained_account_id_to_new_key", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.codexProviders = nil
		fixture.state.storedGroups = nil
		fixture.state.claudeProviders = []map[string]any{{
			"api-key":    "sk-c-existing",
			"auth-index": "cl-legacy-1",
			"base-url":   "https://relay.example.test/v1",
			"account-id": "acct-existing",
		}}
		fixture.state.mu.Unlock()

		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/claude-0", `{
			"family":"codex",
			"name":"Moved Codex",
			"base_url":"https://relay.example.test/v1",
			"keys":[
				{"source_index":0,"api_key":""},
				{"api_key":"sk-c-brand-new"}
			]
		}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("legacy claude->codex move = %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		movedCodex := fixture.state.codexProviders
		fixture.state.mu.Unlock()
		if len(movedCodex) != 2 {
			t.Fatalf("moved codex entries = %d, want 2: %#v", len(movedCodex), movedCodex)
		}
		if movedCodex[0]["account-id"] != "acct-existing" {
			t.Fatalf("retained key 0 lost account-id: %#v", movedCodex[0])
		}
		if got, has := movedCodex[1]["account-id"]; has && got != "" {
			t.Fatalf("newly added key 1 inherited key 0 account-id: %#v", movedCodex[1])
		}
	})

	t.Run("compat_to_native_move_default_edit_preserves_live_key_override_and_explicit_new_key_clear", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.claudeProviders = nil
		fixture.state.storedGroups = map[string][]map[string]any{
			openAICompatibilityFamily: {{
				"name":       "relay-concurrent",
				"account-id": "org-default",
				"base-url":   "https://relay.example.test/v1",
				"keys": []any{
					// Key 0 received a newer per-key override in CPA before the move arrived.
					map[string]any{"api-key": "sk-k0", "account-id": "acct-live-override"},
					// Key 1 still inherits the provider default.
					map[string]any{"api-key": "sk-k1"},
				},
			}},
		}
		fixture.state.oaiProviders = flattenGroups(openAICompatibilityFamily, fixture.state.storedGroups[openAICompatibilityFamily], []map[string]any{
			{"name": "relay-concurrent", "api-key-entries": []map[string]any{
				{"api-key": "sk-k0", "auth-index": "oa-c0"},
				{"api-key": "sk-k1", "auth-index": "oa-c1"},
			}},
		})
		fixture.state.mu.Unlock()

		// Operator edited provider default to org-v2, left retained keys omitted (inheriting),
		// and added a new key with an explicit blank account_id clear.
		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0?connection=true", `{
			"family":"claude",
			"name":"Moved Claude",
			"account_id":"org-v2",
			"base_url":"https://relay.example.test/v1",
			"expected_name":"relay-concurrent",
			"expected_auth_indexes":["oa-c0","oa-c1"],
			"keys":[
				{"source_index":0,"api_key":""},
				{"source_index":1,"api_key":""},
				{"api_key":"sk-k2-new","account_id":""}
			]
		}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("compat->claude move with default edit = %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		keys := fixture.state.storedGroups["claude"][0]["keys"].([]any)
		k0 := keys[0].(map[string]any)
		k1 := keys[1].(map[string]any)
		k2 := keys[2].(map[string]any)
		fixture.state.mu.Unlock()
		if k0["account-id"] != "acct-live-override" {
			t.Fatalf("live per-key override on key 0 was overwritten: %#v", k0)
		}
		if k1["account-id"] != "org-v2" {
			t.Fatalf("still-inheriting key 1 did not receive move-time provider default edit: %#v", k1)
		}
		if got, exists := k2["account-id"]; exists && got != "" {
			t.Fatalf("explicitly cleared new key 2 received provider default: %#v", k2)
		}
	})

	t.Run("legacy_compat_multi_key_positional_rotation_without_membership_tokens_uses_default_only", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.claudeProviders = nil
		fixture.state.storedGroups = nil
		fixture.state.oaiProviders = []map[string]any{{
			"name":       "legacy-multi",
			"account-id": "org-default",
			"base-url":   "https://relay.example.test/v1",
			"api-key-entries": []map[string]any{
				{"api-key": "sk-m1", "auth-index": "lm-1", "account-id": "acct-one"},
				{"api-key": "sk-m2", "auth-index": "lm-2", "account-id": "acct-two"},
			},
		}}
		fixture.state.mu.Unlock()

		// Without expected_auth_indexes, rotating key 0 by source_index alone must not copy
		// acct-one onto a different credential; unchanged key 1 still matches by api_key.
		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0", `{
			"family":"claude",
			"name":"Moved Legacy",
			"base_url":"https://relay.example.test/v1",
			"keys":[
				{"source_index":0,"api_key":"sk-m1-rotated"},
				{"source_index":1,"api_key":"sk-m2"}
			]
		}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("legacy compat->claude move = %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		moved := fixture.state.claudeProviders
		fixture.state.mu.Unlock()
		if len(moved) != 2 {
			t.Fatalf("moved claude entries = %#v, want 2", moved)
		}
		if moved[0]["account-id"] != "org-default" {
			t.Fatalf("unconfirmed rotated key 0 account-id = %#v, want org-default", moved[0])
		}
		if moved[1]["account-id"] != "acct-two" {
			t.Fatalf("unchanged key 1 account-id = %#v, want acct-two", moved[1])
		}
	})

	t.Run("legacy_compat_reordered_blank_secrets_resolve_from_source_index_with_matching_account_ids", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.claudeProviders = nil
		fixture.state.storedGroups = nil
		fixture.state.oaiProviders = []map[string]any{{
			"name":     "legacy-reorder",
			"base-url": "https://relay.example.test/v1",
			"api-key-entries": []map[string]any{
				{"api-key": "sk-key-a", "auth-index": "lr-1", "account-id": "acct-a"},
				{"api-key": "sk-key-b", "auth-index": "lr-2", "account-id": "acct-b"},
			},
		}}
		fixture.state.mu.Unlock()

		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0", `{
			"family":"claude",
			"name":"Reordered Legacy",
			"base_url":"https://relay.example.test/v1",
			"expected_name":"legacy-reorder",
			"expected_auth_indexes":["lr-1","lr-2"],
			"keys":[
				{"source_index":1,"api_key":""},
				{"source_index":0,"api_key":""}
			]
		}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("legacy reordered compat->claude move = %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		moved := fixture.state.claudeProviders
		fixture.state.mu.Unlock()
		if len(moved) != 2 {
			t.Fatalf("moved claude entries = %#v, want 2", moved)
		}
		if moved[0]["api-key"] != "sk-key-b" || moved[0]["account-id"] != "acct-b" {
			t.Fatalf("reordered key 0 = %#v, want api-key=sk-key-b account-id=acct-b", moved[0])
		}
		if moved[1]["api-key"] != "sk-key-a" || moved[1]["account-id"] != "acct-a" {
			t.Fatalf("reordered key 1 = %#v, want api-key=sk-key-a account-id=acct-a", moved[1])
		}
	})

	t.Run("legacy_compat_single_key_unconfirmed_rotation_without_tokens_uses_default_only", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.claudeProviders = nil
		fixture.state.storedGroups = nil
		fixture.state.oaiProviders = []map[string]any{{
			"name":       "legacy-sole",
			"account-id": "org-default",
			"base-url":   "https://relay.example.test/v1",
			"api-key-entries": []map[string]any{
				{"api-key": "sk-survivor", "auth-index": "ls-1", "account-id": "acct-survivor"},
			},
		}}
		fixture.state.mu.Unlock()

		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-0", `{
			"family":"claude",
			"name":"Sole Stale Rotation",
			"base_url":"https://relay.example.test/v1",
			"keys":[{"source_index":0,"api_key":"sk-rotated-different"}]
		}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("legacy sole rotation = %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		moved := fixture.state.claudeProviders
		fixture.state.mu.Unlock()
		if len(moved) != 1 || moved[0]["account-id"] != "org-default" {
			t.Fatalf("unconfirmed sole rotated key = %#v, want account-id=org-default", moved)
		}
	})

	t.Run("legacy_native_unconfirmed_positional_rotation_does_not_copy_account_id", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.codexProviders = nil
		fixture.state.storedGroups = nil
		fixture.state.claudeProviders = []map[string]any{{
			"api-key":    "sk-native-existing",
			"auth-index": "cl-nat-1",
			"base-url":   "https://relay.example.test/v1",
			"account-id": "acct-native-existing",
		}}
		fixture.state.mu.Unlock()

		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/claude-0", `{
			"family":"codex",
			"name":"Rotated Native",
			"base_url":"https://relay.example.test/v1",
			"keys":[{"source_index":0,"api_key":"sk-native-replacement"}]
		}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("legacy native unconfirmed rotation = %d %s", resp.StatusCode, payload)
		}
		fixture.state.mu.Lock()
		moved := fixture.state.codexProviders
		fixture.state.mu.Unlock()
		if len(moved) != 1 {
			t.Fatalf("moved codex entries = %#v, want 1", moved)
		}
		if got, exists := moved[0]["account-id"]; exists && got != "" {
			t.Fatalf("unconfirmed legacy native rotation copied account-id: %#v", moved[0])
		}
	})

	t.Run("grouped_moves_require_membership_confirmation_for_secretless_account_id_relabel", func(t *testing.T) {
		assertStaleMoveRefusal := func(label string, resp *http.Response, payload []byte) {
			t.Helper()
			if resp.StatusCode != http.StatusConflict {
				t.Fatalf("%s = %d %s, want 409", label, resp.StatusCode, payload)
			}
			var errBody struct {
				Error string `json:"error"`
				Code  string `json:"code"`
			}
			if err := json.Unmarshal(payload, &errBody); err != nil {
				t.Fatalf("%s decode refusal %q: %v", label, payload, err)
			}
			if errBody.Code != providerStaleIdentityCode || strings.TrimSpace(errBody.Error) == "" {
				t.Fatalf("%s refusal body = %+v, want code=%q and nonempty error", label, errBody, providerStaleIdentityCode)
			}
		}

		// 1. Native -> native grouped move with blank api_key and changed account_id without membership tokens -> 409.
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.codexProviders = nil
		fixture.state.oaiProviders = nil
		fixture.state.storedGroups = map[string][]map[string]any{
			"claude": {{
				"name":     "cl-grp",
				"base-url": "https://relay.example.test/v1",
				"keys":     []any{map[string]any{"api-key": "sk-cl-g1", "account-id": "acct-orig"}},
			}},
		}
		fixture.state.claudeProviders = flattenGroups("claude", fixture.state.storedGroups["claude"], []map[string]any{
			{"api-key": "sk-cl-g1", "auth-index": "cl-g1-ax"},
		})
		fixture.state.mu.Unlock()

		resp, payload := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/claude-0?connection=true", `{
			"family":"codex",
			"name":"Moved Codex",
			"base_url":"https://relay.example.test/v1",
			"keys":[{"source_index":0,"api_key":"","account_id":"acct-changed"}]
		}`)
		assertStaleMoveRefusal("native->native unconfirmed secretless relabel", resp, payload)

		// 2. Native -> compatibility grouped move with blank api_key and changed account_id without membership tokens -> 409.
		resp, payload = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/claude-0?connection=true", `{
			"family":"openai-compatibility",
			"name":"Moved Compat",
			"base_url":"https://relay.example.test/v1",
			"keys":[{"source_index":0,"api_key":"","account_id":"acct-changed"}]
		}`)
		assertStaleMoveRefusal("native->compat unconfirmed secretless relabel", resp, payload)

		// Confirmed native -> compatibility move with expected_auth_indexes succeeds.
		resp, payload = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/claude-0?connection=true", `{
			"family":"openai-compatibility",
			"name":"Moved Compat",
			"expected_auth_indexes":["cl-g1-ax"],
			"base_url":"https://relay.example.test/v1",
			"keys":[{"source_index":0,"api_key":"","account_id":"acct-changed"}]
		}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("confirmed native->compat secretless relabel = %d %s", resp.StatusCode, payload)
		}

		// 3. Compatibility -> native grouped move with blank api_key and changed account_id without membership tokens -> 409.
		fixture2 := newProviderTestFixture(t)
		fixture2.state.mu.Lock()
		fixture2.state.claudeProviders = nil
		fixture2.state.storedGroups = map[string][]map[string]any{
			openAICompatibilityFamily: {{
				"name":       "compat-grp",
				"base-url":   "https://relay.example.test/v1",
				"account-id": "org-default",
				"keys":       []any{map[string]any{"api-key": "sk-oa-g1"}},
			}},
		}
		fixture2.state.oaiProviders = flattenGroups(openAICompatibilityFamily, fixture2.state.storedGroups[openAICompatibilityFamily], []map[string]any{
			{"name": "compat-grp", "api-key-entries": []map[string]any{{"api-key": "sk-oa-g1", "auth-index": "oa-g1-ax"}}},
		})
		fixture2.state.mu.Unlock()

		resp, payload = doJSON(t, fixture2.client, http.MethodPut, fixture2.baseURL+providersEndpoint+"/openai-compat-0?connection=true", `{
			"family":"claude",
			"name":"Moved Claude",
			"expected_name":"compat-grp",
			"base_url":"https://relay.example.test/v1",
			"keys":[{"source_index":0,"api_key":"","account_id":"acct-changed"}]
		}`)
		assertStaleMoveRefusal("compat->native unconfirmed secretless relabel", resp, payload)

		// Unchanged effective label without membership tokens succeeds.
		resp, payload = doJSON(t, fixture2.client, http.MethodPut, fixture2.baseURL+providersEndpoint+"/openai-compat-0?connection=true", `{
			"family":"claude",
			"name":"Moved Claude",
			"expected_name":"compat-grp",
			"base_url":"https://relay.example.test/v1",
			"keys":[{"source_index":0,"api_key":"","account_id":"org-default"}]
		}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("compat->native unchanged secretless label = %d %s", resp.StatusCode, payload)
		}
	})
}
