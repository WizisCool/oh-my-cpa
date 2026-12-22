package management

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// groupsGateway serves one family's stored groups on the v8 configuration
// route (returning 404 for any non-plugin /v0/management request) and records
// what a write sends back.
type groupsGateway struct {
	mu      sync.Mutex
	family  string
	stored  string
	written []map[string]any
	removed bool
}

func (g *groupsGateway) handler() http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		writer.Header().Set("Content-Type", "application/json")
		switch {
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml" && request.URL.Query().Get("raw") == "true":
			const rawYAML = "config-version: 8\n"
			writer.Header().Set("Content-Type", "application/yaml")
			writer.Header().Set("ETag", storedConfigVersion(rawYAML))
			_, _ = writer.Write([]byte(rawYAML))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/api-keys/"+g.family:
			if g.stored == "" {
				writer.WriteHeader(http.StatusNotFound)
				_, _ = writer.Write([]byte(`{"error":"not_found"}`))
				return
			}
			writer.Header().Set("ETag", storedConfigVersion("config-version: 8\n"))
			_, _ = writer.Write([]byte(g.stored))
		case request.Method == http.MethodPatch && request.URL.Path == "/v8/management/config":
			body, _ := io.ReadAll(request.Body)
			var merge struct {
				APIKeys map[string][]map[string]any `json:"api-keys"`
			}
			_ = json.Unmarshal(body, &merge)
			g.written = merge.APIKeys[g.family]
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
		case request.Method == http.MethodDelete && request.URL.Path == "/v8/management/config/api-keys/"+g.family:
			g.removed = true
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
		default:
			writer.WriteHeader(http.StatusNotFound)
			_, _ = writer.Write([]byte(`{"error":"unexpected ` + request.Method + " " + request.URL.Path + `"}`))
		}
	})
}

func newGroupsClient(t *testing.T, gateway *groupsGateway) *Client {
	t.Helper()
	server := newV8Server(gateway.handler())
	t.Cleanup(server.Close)
	client, err := NewClient(server.URL, "management-secret", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func decodeGroups(t *testing.T, document string) []map[string]any {
	t.Helper()
	var groups []map[string]any
	if err := json.Unmarshal([]byte(document), &groups); err != nil {
		t.Fatal(err)
	}
	return groups
}

func groupNames(groups []map[string]any) []string {
	names := make([]string, len(groups))
	for i, group := range groups {
		names[i], _ = group["name"].(string)
	}
	return names
}

func groupKeys(group map[string]any) []map[string]any {
	var keys []map[string]any
	for _, key := range group["keys"].([]any) {
		keys = append(keys, key.(map[string]any))
	}
	return keys
}

func TestUpdateConfigAPIKeysRemovesAnEmptiedFamily(t *testing.T) {
	t.Parallel()
	gateway := &groupsGateway{family: "meta"}
	if err := newGroupsClient(t, gateway).UpdateConfigAPIKeys(context.Background(), ConfigFamilyMeta, nil); err != nil {
		t.Fatal(err)
	}
	if !gateway.removed {
		t.Fatal("an emptied family must be removed, not written as a list")
	}
}

func TestUpdateOpenAICompatibilityKeepsUnmodelledSettings(t *testing.T) {
	t.Parallel()
	gateway := &groupsGateway{
		family: "openai-compatibility",
		stored: `[{"name":"relay","base-url":"https://r.test","request-retry":0,"support-prompt-cache-key":true,"connection-pool":{"enabled":true,"idle-conn-timeout":"300s"},
		  "models":[{"name":"m","alias":"a","input-modalities":["text","image"]}],"keys":[{"api-key":"o1","auth_index":"x1","connection-pool":{}},{"api-key":"o2","auth_index":"x2","connection-pool":{"enabled":null,"idle-conn-timeout":null,"max-idle-conns-per-host":null}}]}]`,
	}
	client := newGroupsClient(t, gateway)
	entries, err := client.EditableOpenAICompatibility(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if entries[0].APIKeyEntries[0].AuthIndex != "x1" || entries[0].APIKeyEntries[1].AuthIndex != "x2" {
		t.Fatalf("key auth indexes = %#v", entries[0].APIKeyEntries)
	}
	entries[0].Disabled = true
	if err := client.UpdateOpenAICompatibility(context.Background(), entries); err != nil {
		t.Fatal(err)
	}
	want := decodeGroups(t, `[{"name":"relay","base-url":"https://r.test","request-retry":0,"support-prompt-cache-key":true,"connection-pool":{"enabled":true,"idle-conn-timeout":"300s"},"disabled":true,
	  "models":[{"name":"m","alias":"a","input-modalities":["text","image"]}],"keys":[{"api-key":"o1","connection-pool":{}},{"api-key":"o2","connection-pool":{"enabled":null,"idle-conn-timeout":null,"max-idle-conns-per-host":null}}]}]`)
	if !reflect.DeepEqual(gateway.written, want) {
		t.Fatalf("groups = %#v\nwant %#v", gateway.written, want)
	}
}

func TestEditableOpenAICompatibilityReadsV8AuthIndexesIncludingKeylessGroups(t *testing.T) {
	t.Parallel()
	gateway := &groupsGateway{
		family: "openai-compatibility",
		stored: `[
			{"name":"dup","base-url":"https://dup.test","keys":[{"api-key":"same-key","auth_index":"auth-first"},{"api-key":"same-key","auth_index":"auth-second"}]},
			{"name":"local-ollama","base-url":"http://127.0.0.1:11434/v1","auth_index":"auth-keyless"}
		]`,
	}
	client := newGroupsClient(t, gateway)
	entries, err := client.EditableOpenAICompatibility(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %#v", entries)
	}
	if entries[0].APIKeyEntries[0].AuthIndex != "auth-first" || entries[0].APIKeyEntries[1].AuthIndex != "auth-second" {
		t.Fatalf("duplicate key auth indexes = %#v", entries[0].APIKeyEntries)
	}
	if entries[1].AuthIndex != "auth-keyless" || len(entries[1].APIKeyEntries) != 0 {
		t.Fatalf("keyless group = %#v", entries[1])
	}
	// Writing back must strip injected auth_index from both groups and keys.
	if err := client.UpdateOpenAICompatibility(context.Background(), entries); err != nil {
		t.Fatal(err)
	}
	want := decodeGroups(t, `[
		{"name":"dup","base-url":"https://dup.test","keys":[{"api-key":"same-key"},{"api-key":"same-key"}]},
		{"name":"local-ollama","base-url":"http://127.0.0.1:11434/v1","keys":[]}
	]`)
	if !reflect.DeepEqual(gateway.written, want) {
		t.Fatalf("written = %#v\nwant %#v", gateway.written, want)
	}
}

func TestOAuthModelAliasesReadAsCPAAppliesThem(t *testing.T) {
	t.Parallel()
	gateway := &configGateway{answer: func(method, path string) (int, string) {
		if method == http.MethodGet && path == "/v8/management/config/oauth/model-alias" {
			return http.StatusOK, `{"Codex":[{"name":" gpt-5 ","alias":"fast"},{"name":"gpt-5.1","alias":"FAST"},{"name":"glm-5","alias":"GLM-5"},{"name":"same","alias":"same"}],"empty":[]}`
		}
		return 0, ""
	}}
	aliases, err := newConfigClient(t, gateway).OAuthModelAliases(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]OAuthModelAlias{"codex": {{Name: "gpt-5", Alias: "fast"}, {Name: "glm-5", Alias: "GLM-5"}}}
	if !reflect.DeepEqual(aliases, want) {
		t.Fatalf("aliases = %#v, want %#v", aliases, want)
	}
}

func TestPatchOAuthModelAliasesReplacesEverySpellingOfTheProvider(t *testing.T) {
	t.Parallel()
	gateway := &configGateway{stored: "config-version: 8\n", answer: func(method, path string) (int, string) {
		if method == http.MethodGet && path == "/v8/management/config/oauth/model-alias" {
			return http.StatusOK, `{"Codex":[{"name":"a","alias":"b"}],"claude":[{"name":"c","alias":"d"}]}`
		}
		return 0, ""
	}}
	client := newConfigClient(t, gateway)
	if err := client.PatchOAuthModelAliases(context.Background(), "codex", []OAuthModelAlias{{Name: "gpt-5", Alias: "fast"}}); err != nil {
		t.Fatal(err)
	}
	sent := strings.Join(gateway.sent(), "\n")
	if !strings.Contains(sent, "PATCH /v8/management/config") || !strings.Contains(sent, "DELETE /v8/management/config/oauth/model-alias/Codex") {
		t.Fatalf("requests = %s", sent)
	}
	if strings.Contains(sent, "model-alias/claude") {
		t.Fatalf("another provider was touched: %s", sent)
	}
}

func TestPatchOAuthExcludedModelsReplacesEverySpellingOfTheProvider(t *testing.T) {
	t.Parallel()
	gateway := &configGateway{stored: "config-version: 8\n", answer: func(method, path string) (int, string) {
		if method == http.MethodGet && path == "/v8/management/config/oauth/excluded-models" {
			return http.StatusOK, `{"Codex":["gpt-5-mini"],"claude":["claude-3-haiku"]}`
		}
		return 0, ""
	}}
	client := newConfigClient(t, gateway)
	if err := client.PatchOAuthExcludedModels(context.Background(), "codex", []string{"gpt-5-*"}); err != nil {
		t.Fatal(err)
	}
	sent := strings.Join(gateway.sent(), "\n")
	if !strings.Contains(sent, "PATCH /v8/management/config") || !strings.Contains(sent, "DELETE /v8/management/config/oauth/excluded-models/Codex") {
		t.Fatalf("requests = %s", sent)
	}
	if strings.Contains(sent, "excluded-models/claude") {
		t.Fatalf("another provider was touched: %s", sent)
	}
}

func TestPatchOAuthRulesClearCanonicalAliasKeys(t *testing.T) {
	t.Parallel()

	t.Run("clearing google-ultra aliases removes stored google-ai-ultra key", func(t *testing.T) {
		gateway := &configGateway{stored: "config-version: 8\n", answer: func(method, path string) (int, string) {
			if method == http.MethodGet && path == "/v8/management/config/oauth/model-alias" {
				return http.StatusOK, `{"google-ai-ultra":[{"name":"gemini-4-hydrogen","alias":"ultra"}],"claude":[{"name":"c","alias":"d"}]}`
			}
			return 0, ""
		}}
		client := newConfigClient(t, gateway)
		if err := client.PatchOAuthModelAliases(context.Background(), "google-ultra", nil); err != nil {
			t.Fatal(err)
		}
		sent := strings.Join(gateway.sent(), "\n")
		if !strings.Contains(sent, "DELETE /v8/management/config/oauth/model-alias/google-ai-ultra") {
			t.Fatalf("expected alias spelling removal, requests = %s", sent)
		}
		if strings.Contains(sent, "model-alias/claude") {
			t.Fatalf("another provider was touched: %s", sent)
		}
	})

	t.Run("clearing google-ultra exclusions removes stored google-ai-ultra key", func(t *testing.T) {
		gateway := &configGateway{stored: "config-version: 8\n", answer: func(method, path string) (int, string) {
			if method == http.MethodGet && path == "/v8/management/config/oauth/excluded-models" {
				return http.StatusOK, `{"google-ai-ultra":["gemini-4-carbon"],"claude":["claude-3-haiku"]}`
			}
			return 0, ""
		}}
		client := newConfigClient(t, gateway)
		if err := client.PatchOAuthExcludedModels(context.Background(), "google-ultra", nil); err != nil {
			t.Fatal(err)
		}
		sent := strings.Join(gateway.sent(), "\n")
		if !strings.Contains(sent, "DELETE /v8/management/config/oauth/excluded-models/google-ai-ultra") {
			t.Fatalf("expected alias spelling removal, requests = %s", sent)
		}
		if strings.Contains(sent, "excluded-models/claude") {
			t.Fatalf("another provider was touched: %s", sent)
		}
	})
}

func TestPatchOAuthExcludedModelsWritesNothingForAProviderWithoutRules(t *testing.T) {
	t.Parallel()
	gateway := &configGateway{stored: "config-version: 8\n", answer: func(method, path string) (int, string) {
		if method == http.MethodGet && path == "/v8/management/config/oauth/excluded-models" {
			return http.StatusOK, `{"claude":["claude-3-haiku"]}`
		}
		return 0, ""
	}}
	client := newConfigClient(t, gateway)
	if err := client.PatchOAuthExcludedModels(context.Background(), "codex", nil); err != nil {
		t.Fatal(err)
	}
	for _, request := range gateway.sent() {
		if !strings.HasPrefix(request, http.MethodGet) {
			t.Fatalf("clearing a provider that stores no rules wrote to CPA: %s", request)
		}
	}
}

func TestOAuthExcludedModelsAreReadAsCPAAppliesThem(t *testing.T) {
	t.Parallel()
	got := sanitizeOAuthExcludedModels(map[string][]string{
		"Codex": {" GPT-5 ", "gpt-5", "", "o3-*"},
		"codex": {"ignored-second-spelling"},
		" ":     {"orphan"},
		"empty": {"  "},
	})
	if len(got) != 1 || strings.Join(got["codex"], ",") != "gpt-5,o3-*" {
		t.Fatalf("sanitized = %#v", got)
	}
}

func TestOAuthChannelModelDefinitionsNormalizesCopilotPrefix(t *testing.T) {
	t.Parallel()
	gateway := &configGateway{answer: func(method, path string) (int, string) {
		switch {
		case method == http.MethodGet && path == "/v8/management/routing/model-definitions/copilot":
			return http.StatusOK, `{"channel":"copilot","models":[{"id":"claude-sonnet-5"},{"id":"copilot/gpt-5.4"},{"id":"Copilot/mai-code-1"}]}`
		case method == http.MethodGet && path == "/v8/management/routing/model-definitions/codex":
			return http.StatusOK, `{"channel":"codex","models":[{"id":"gpt-5.4"}]}`
		}
		return 0, ""
	}}
	client := newConfigClient(t, gateway)
	copilotModels, available, err := client.OAuthChannelModelDefinitions(context.Background(), "copilot")
	if err != nil || !available {
		t.Fatalf("copilot definitions = %#v, %v, %v", copilotModels, available, err)
	}
	wantCopilot := []string{"copilot/claude-sonnet-5", "copilot/gpt-5.4", "Copilot/mai-code-1"}
	gotCopilot := make([]string, len(copilotModels))
	for i, model := range copilotModels {
		gotCopilot[i] = model.ID
	}
	if !reflect.DeepEqual(gotCopilot, wantCopilot) {
		t.Fatalf("copilot model ids = %v, want %v", gotCopilot, wantCopilot)
	}

	codexModels, available, err := client.OAuthChannelModelDefinitions(context.Background(), "codex")
	if err != nil || !available || len(codexModels) != 1 || codexModels[0].ID != "gpt-5.4" {
		t.Fatalf("codex definitions = %#v, %v, %v", codexModels, available, err)
	}
}

func TestOAuthRequestScopedErrorsAreReadAsCPAAppliesThem(t *testing.T) {
	t.Parallel()
	var raw map[string][]RequestScopedErrorRule
	if err := json.Unmarshal([]byte(`{
		"Copilot": [
			{"status": 429, "match": ["  rate_limit  ", " "], "match-regexr": [" ^quota_.*$ ", ""], "action": " STOP-AND-COOLDOWN ", "future-field": true},
			{"status": 0, "match": ["ignored"], "action": "stop"},
			{"status": 400, "match": ["  "], "action": "stop"}
		],
		"copilot": [{"status": 500, "match": ["ignored-second-spelling"], "action": "continue"}],
		" ": [{"status": 400, "match": ["orphan"], "action": "stop"}]
	}`), &raw); err != nil {
		t.Fatal(err)
	}
	got := sanitizeOAuthRequestScopedErrors(raw)
	if len(got) != 1 || len(got["copilot"]) != 1 {
		t.Fatalf("sanitized = %#v", got)
	}
	rule := got["copilot"][0]
	if rule.Status != 429 || rule.Action != "stop-and-cooldown" || !reflect.DeepEqual(rule.Match, []string{"rate_limit"}) || !reflect.DeepEqual(rule.MatchRegex, []string{"^quota_.*$"}) {
		t.Fatalf("rule = %#v", rule)
	}
	encoded, err := json.Marshal(rule)
	if err != nil || !strings.Contains(string(encoded), `"future-field":true`) {
		t.Fatalf("expected extra field preserved, got %s (%v)", encoded, err)
	}
}

func TestPatchOAuthRequestScopedErrorsReplacesEverySpellingAndPreservesExtras(t *testing.T) {
	t.Parallel()
	var capturedBody string
	gateway := &configGateway{stored: "config-version: 8\n", answer: func(method, path string) (int, string) {
		if method == http.MethodGet && path == "/v8/management/config/oauth/request-scoped-errors" {
			return http.StatusOK, `{"Copilot":[{"status":400,"match":["context_length"],"action":"stop","future-flag":1}],"claude":[{"status":500,"match":["overloaded"],"action":"continue"}]}`
		}
		return 0, ""
	}}
	backup := &recordingBackup{}
	client := newConfigClient(t, gateway).WithConfigBackup(backup)
	rules := []RequestScopedErrorRule{
		{Status: 400, Match: []string{"context_length"}, Action: "stop"},
		{Status: 429, MatchRegex: []string{"^rate_limit"}, Action: "continue-and-cooldown"},
	}
	if err := client.PatchOAuthRequestScopedErrors(context.Background(), "copilot", rules); err != nil {
		t.Fatal(err)
	}
	sentList := gateway.sent()
	sent := strings.Join(sentList, "\n")
	patchIdx := -1
	deleteIdx := -1
	for i, req := range sentList {
		if req == "PATCH /v8/management/config" {
			patchIdx = i
		}
		if req == "DELETE /v8/management/config/oauth/request-scoped-errors/Copilot" {
			deleteIdx = i
		}
	}
	if patchIdx < 0 || deleteIdx < 0 || patchIdx > deleteIdx {
		t.Fatalf("expected PATCH before DELETE so failed PATCH never drops old spelling; requests = %s", sent)
	}
	if strings.Contains(sent, "request-scoped-errors/claude") {
		t.Fatalf("another provider was touched: %s", sent)
	}
	capturedBody = gateway.bodies["PATCH /v8/management/config"]
	if !strings.Contains(capturedBody, `"future-flag":1`) || !strings.Contains(capturedBody, `"match-regexr":["^rate_limit"]`) {
		t.Fatalf("expected preserved extra field and CPA match-regexr wire key, got %s", capturedBody)
	}
	if len(backup.snapshots) != 1 || backup.snapshots[0].Reason != BackupReasonOAuthErrorRules {
		t.Fatalf("backup snapshots = %+v, want single snapshot with reason %q", backup.snapshots, BackupReasonOAuthErrorRules)
	}
}

func TestPatchOAuthRequestScopedErrorsWritesNothingForAProviderWithoutRules(t *testing.T) {
	t.Parallel()
	gateway := &configGateway{stored: "config-version: 8\n", answer: func(method, path string) (int, string) {
		if method == http.MethodGet && path == "/v8/management/config/oauth/request-scoped-errors" {
			return http.StatusOK, `{"claude":[{"status":400,"match":["prompt is too long"],"action":"stop"}]}`
		}
		return 0, ""
	}}
	client := newConfigClient(t, gateway)
	if err := client.PatchOAuthRequestScopedErrors(context.Background(), "copilot", nil); err != nil {
		t.Fatal(err)
	}
	for _, request := range gateway.sent() {
		if !strings.HasPrefix(request, http.MethodGet) {
			t.Fatalf("clearing a provider that stores no rules wrote to CPA: %s", request)
		}
	}
}

func TestPluginConfigTellsAnUnconfiguredPluginFromAnUnknownOne(t *testing.T) {
	t.Parallel()
	gateway := &configGateway{answer: func(method, path string) (int, string) {
		switch {
		case strings.HasPrefix(path, "/v8/management/config/plugins/configs/"):
			return http.StatusNotFound, `{"error":"not_found"}`
		case path == "/v8/management/plugins":
			return http.StatusOK, `{"plugins":[{"id":"installed","enabled":false}]}`
		}
		return 0, ""
	}}
	client := newConfigClient(t, gateway)
	config, err := client.PluginConfig(context.Background(), "installed")
	if err != nil || len(config) != 0 {
		t.Fatalf("installed plugin config = %#v, %v; want an empty object", config, err)
	}
	var httpErr *HTTPError
	if _, err := client.PluginConfig(context.Background(), "ghost"); err == nil || !errors.As(err, &httpErr) || !strings.Contains(httpErr.Body, "plugin_not_found") {
		t.Fatalf("unknown plugin err = %v, want plugin_not_found", err)
	}
}

func TestUpdateConfigAPIKeysKeepsAnImplicitDefaultBaseURLImplicit(t *testing.T) {
	t.Parallel()
	// The file states no endpoint; the effective runtime view reports the family
	// default, and the edit form sends back what it showed.
	gateway := &groupsGateway{
		family: "claude",
		stored: `[{"name":"team","priority":3,"keys":[{"api-key":"k1","auth_index":"i1"},{"api-key":"k2","auth_index":"i2"}]}]`,
	}
	client := newGroupsClient(t, gateway)
	entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyClaude)
	if err != nil {
		t.Fatal(err)
	}
	if view := entries[1].ProviderRuntimeView(); view.BaseURL != "https://api.anthropic.com" || view.AuthIndex != "i2" {
		t.Fatalf("provider read lost default URL or v8 auth_index: %+v", view)
	}
	weight := 5
	entries[1].BaseURL = entries[1].SubmittedBaseURL("https://api.anthropic.com")
	entries[1].Weight = &weight
	if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyClaude, entries); err != nil {
		t.Fatal(err)
	}
	gateway.mu.Lock()
	defer gateway.mu.Unlock()
	if got := groupNames(gateway.written); !reflect.DeepEqual(got, []string{"team"}) {
		t.Fatalf("groups = %v, want the key to stay in its group", got)
	}
	if _, has := gateway.written[0]["base-url"]; has {
		t.Fatalf("group = %#v, want the default endpoint left implicit", gateway.written[0])
	}
	if keys := groupKeys(gateway.written[0]); keys[1]["weight"] != float64(5) || keys[1]["auth_index"] != nil {
		t.Fatalf("keys = %#v, want the edited weight without auth_index", keys)
	}
	// A different endpoint is still the operator's edit.
	if got := entries[1].SubmittedBaseURL("https://other.test"); got != "https://other.test" {
		t.Fatalf("SubmittedBaseURL = %q", got)
	}
}

func TestApplyConfigChangesScrubsSecretsFromARefusal(t *testing.T) {
	t.Parallel()
	server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch {
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config.yaml" && request.URL.Query().Get("raw") == "true":
			const rawYAML = "config-version: 8\napi-keys:\n  gemini:\n    - name: g\n      keys:\n        - api-key: stored-gemini-secret\n"
			writer.Header().Set("ETag", storedConfigVersion(rawYAML))
			_, _ = writer.Write([]byte(rawYAML))
		case request.Method == http.MethodPatch && request.URL.Path == "/v8/management/config":
			writer.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = writer.Write([]byte(`{"error":"invalid_config","message":"key new-claude-secret conflicts with stored-gemini-secret"}`))
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	client, err := NewClient(server.URL, "management-secret", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	groups := []map[string]any{{"name": "c", "keys": []any{map[string]any{"api-key": "new-claude-secret"}}}}
	err = client.ApplyConfigChanges(context.Background(), []ConfigChange{{Path: ConfigFamilyClaude.GroupsPath(), Value: groups}})
	reason, rejected := IsConfigRejected(err)
	if !rejected {
		t.Fatalf("err = %v, want the refusal kept", err)
	}
	for _, secret := range []string{"new-claude-secret", "stored-gemini-secret"} {
		if strings.Contains(reason, secret) || strings.Contains(err.Error(), secret) {
			t.Fatalf("refusal %q (%v) quotes %s", reason, err, secret)
		}
	}
}

func TestUpdateConfigAPIKeysPreservesConnectionPoolInheritance(t *testing.T) {
	t.Parallel()
	stored := `[{"name":"team","base-url":"https://relay.test","connection-pool":{"enabled":false,"idle-conn-timeout":"300s","max-idle-conns-per-host":2},"keys":[{"api-key":"one","connection-pool":{"idle-conn-timeout":"60s"}},{"api-key":"two","connection-pool":{}},{"api-key":"three","connection-pool":{"enabled":false,"max-idle-conns-per-host":0}},{"api-key":"four","connection-pool":{"enabled":null}},{"api-key":"five"}]}]`
	gateway := &groupsGateway{family: "codex", stored: stored}
	client := newGroupsClient(t, gateway)
	entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyCodex)
	if err != nil {
		t.Fatal(err)
	}
	for index, entry := range entries {
		fields, err := wireObject(entry)
		if err != nil {
			t.Fatal(err)
		}
		pool := fields["connection-pool"].(map[string]any)
		if pool["enabled"] != false || pool["idle-conn-timeout"] == nil || pool["max-idle-conns-per-host"] == nil {
			t.Fatalf("key %d lost inherited pool fields: %+v", index, pool)
		}
	}
	entries[0].Headers = map[string]string{"X-Route": "edited"}
	if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyCodex, entries); err != nil {
		t.Fatal(err)
	}
	want := decodeGroups(t, stored)
	groupKeys(want[0])[0]["headers"] = map[string]any{"X-Route": "edited"}
	if !reflect.DeepEqual(gateway.written, want) {
		t.Fatalf("unrelated edit changed pool ownership or sibling keys:\n got: %#v\nwant: %#v", gateway.written, want)
	}
}

func TestUpdateConfigAPIKeysEditsOnlyRequestedPoolLayer(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		isGroup bool
		value   string
	}{
		{"empty-key", false, `{}`},
		{"explicit-enabled-key", false, `{"enabled":true}`},
		{"explicit-disabled-key", false, `{"enabled":false,"idle-conn-timeout":"0s","max-idle-conns-per-host":0}`},
		{"inherit-key", false, `null`},
		{"group-default", true, `{"idle-conn-timeout":"30s"}`},
		{"empty-group", true, `{}`},
		{"remove-group", true, `null`},
	} {
		for _, isSingleKey := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/single=%t", test.name, isSingleKey), func(t *testing.T) {
				stored := decodeGroups(t, `[{"name":"team","base-url":"https://relay.test","connection-pool":{"enabled":true,"idle-conn-timeout":"300s","future-limit":7},"keys":[{"api-key":"one","connection-pool":{"idle-conn-timeout":"60s"}},{"api-key":"two","connection-pool":{}},{"api-key":"three","connection-pool":{"enabled":null}}]}]`)
				if isSingleKey {
					stored[0]["keys"] = stored[0]["keys"].([]any)[:1]
				}
				storedJSON, _ := json.Marshal(stored)
				gateway := &groupsGateway{family: "codex", stored: string(storedJSON)}
				client := newGroupsClient(t, gateway)
				entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyCodex)
				if err != nil {
					t.Fatal(err)
				}
				var value *ConnectionPoolConfig
				if err := json.Unmarshal([]byte(test.value), &value); err != nil {
					t.Fatal(err)
				}
				if err := entries[0].EditConnectionPool(test.isGroup, value); err != nil {
					t.Fatal(err)
				}
				if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyCodex, entries); err != nil {
					t.Fatal(err)
				}
				want := decodeGroups(t, string(storedJSON))
				target := groupKeys(want[0])[0]
				if test.isGroup {
					target = want[0]
				}
				if test.value == "null" {
					delete(target, "connection-pool")
				} else {
					var pool map[string]any
					if err := json.Unmarshal([]byte(test.value), &pool); err != nil {
						t.Fatal(err)
					}
					if test.isGroup {
						pool["future-limit"] = float64(7)
					}
					target["connection-pool"] = pool
				}
				if !reflect.DeepEqual(gateway.written, want) {
					t.Fatalf("pool edit changed an unowned setting:\n got: %#v\nwant: %#v", gateway.written, want)
				}
			})
		}
	}
}

func TestUpdateConfigAPIKeysAllowVertexSignaturesGroupSemantics(t *testing.T) {
	t.Parallel()
	for _, family := range []ConfigKeyFamily{ConfigFamilyGemini, ConfigFamilyInteractions} {
		t.Run(string(family), func(t *testing.T) {
			stored := `[{"name":"vertex-relay","base-url":"https://relay.test/v1","allow-vertex-signatures":true,"keys":[{"api-key":"k1","auth_index":"a1"},{"api-key":"k2","auth_index":"a2"},{"api-key":"k3","auth_index":"a3","allow-vertex-signatures":false}]}]`
			gateway := &groupsGateway{family: string(family), stored: stored}
			client := newGroupsClient(t, gateway)

			entries, err := client.EditableConfigAPIKeys(context.Background(), family)
			if err != nil {
				t.Fatal(err)
			}
			if !entries[0].AllowVertexSignatures || !entries[1].AllowVertexSignatures || entries[2].AllowVertexSignatures {
				t.Fatalf("flattened allow-vertex-signatures = [%v, %v, %v], want [true, true, false]",
					entries[0].AllowVertexSignatures, entries[1].AllowVertexSignatures, entries[2].AllowVertexSignatures)
			}

			// Editing k1 to false keeps it in the group with an explicit false override instead of dropping it and re-inheriting true.
			entries[0].AllowVertexSignatures = false
			if err := client.UpdateConfigAPIKeys(context.Background(), family, entries); err != nil {
				t.Fatal(err)
			}
			wantOverride := decodeGroups(t, `[{"name":"vertex-relay","base-url":"https://relay.test/v1","allow-vertex-signatures":true,"keys":[{"api-key":"k1","allow-vertex-signatures":false},{"api-key":"k2"},{"api-key":"k3","allow-vertex-signatures":false}]}]`)
			if !reflect.DeepEqual(gateway.written, wantOverride) {
				t.Fatalf("per-key false override:\n got: %#v\nwant: %#v", gateway.written, wantOverride)
			}

			// Turning off the last remaining true key drops allow-vertex-signatures from the group and
			// inherited keys while keeping k3's explicit per-key false pin intact.
			entries[1].AllowVertexSignatures = false
			if err := client.UpdateConfigAPIKeys(context.Background(), family, entries); err != nil {
				t.Fatal(err)
			}
			wantCleared := decodeGroups(t, `[{"name":"vertex-relay","base-url":"https://relay.test/v1","keys":[{"api-key":"k1"},{"api-key":"k2"},{"api-key":"k3","allow-vertex-signatures":false}]}]`)
			if !reflect.DeepEqual(gateway.written, wantCleared) {
				t.Fatalf("all keys false:\n got: %#v\nwant: %#v", gateway.written, wantCleared)
			}
		})
	}

	t.Run("explicit_false_key_survives_unrelated_write_and_subsequent_group_enable", func(t *testing.T) {
		stored := `[{"name":"relay","base-url":"https://relay.test/v1","allow-vertex-signatures":false,"keys":[{"api-key":"k1","auth_index":"a1","allow-vertex-signatures":false},{"api-key":"k2","auth_index":"a2"}]}]`
		gateway := &groupsGateway{family: "gemini", stored: stored}
		client := newGroupsClient(t, gateway)

		entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyGemini)
		if err != nil {
			t.Fatal(err)
		}
		// Unrelated edit triggers regrouping while both group and key are false.
		entries[1].Headers = map[string]string{"X-Route": "unrelated"}
		if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyGemini, entries); err != nil {
			t.Fatal(err)
		}
		wantAfterUnrelated := decodeGroups(t, `[{"name":"relay","base-url":"https://relay.test/v1","keys":[{"api-key":"k1","allow-vertex-signatures":false},{"api-key":"k2","headers":{"X-Route":"unrelated"}}]}]`)
		if !reflect.DeepEqual(gateway.written, wantAfterUnrelated) {
			t.Fatalf("unrelated write dropped explicit false pin:\n got: %#v\nwant: %#v", gateway.written, wantAfterUnrelated)
		}

		// Later changing the group default to true must NOT enable signatures for k1.
		gateway.written[0]["allow-vertex-signatures"] = true
		promoted, err := json.Marshal(gateway.written)
		if err != nil {
			t.Fatal(err)
		}
		gateway.stored = string(promoted)
		reloaded, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyGemini)
		if err != nil {
			t.Fatal(err)
		}
		if reloaded[0].AllowVertexSignatures {
			t.Fatalf("k1 unexpectedly inherited group allow-vertex-signatures=true after unrelated write")
		}
		if !reloaded[1].AllowVertexSignatures {
			t.Fatalf("k2 failed to inherit group allow-vertex-signatures=true")
		}
	})

	t.Run("explicit_false_group_with_true_key_override", func(t *testing.T) {
		stored := `[{"name":"relay","base-url":"https://relay.test/v1","allow-vertex-signatures":false,"keys":[{"api-key":"k1","auth_index":"a1"},{"api-key":"k2","auth_index":"a2"}]}]`
		gateway := &groupsGateway{family: "gemini", stored: stored}
		client := newGroupsClient(t, gateway)

		entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyGemini)
		if err != nil {
			t.Fatal(err)
		}
		entries[0].AllowVertexSignatures = true
		if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyGemini, entries); err != nil {
			t.Fatal(err)
		}
		want := decodeGroups(t, `[{"name":"relay","base-url":"https://relay.test/v1","allow-vertex-signatures":false,"keys":[{"api-key":"k1","allow-vertex-signatures":true},{"api-key":"k2"}]}]`)
		if !reflect.DeepEqual(gateway.written, want) {
			t.Fatalf("explicit false group + true override:\n got: %#v\nwant: %#v", gateway.written, want)
		}
	})
}

func TestUpdateConfigAPIKeysStreamFunctionCallArgumentsGroupSemantics(t *testing.T) {
	t.Parallel()
	t.Run("vertex_group_inheritance_and_per_key_false_override", func(t *testing.T) {
		stored := `[{"name":"vertex-stream","base-url":"https://vertex.test/v1","stream-function-call-arguments":true,"keys":[{"api-key":"k1","auth_index":"a1"},{"api-key":"k2","auth_index":"a2"},{"api-key":"k3","auth_index":"a3","stream-function-call-arguments":false}]}]`
		gateway := &groupsGateway{family: string(ConfigFamilyVertex), stored: stored}
		client := newGroupsClient(t, gateway)

		entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyVertex)
		if err != nil {
			t.Fatal(err)
		}
		if !entries[0].StreamFunctionCallArguments || !entries[1].StreamFunctionCallArguments || entries[2].StreamFunctionCallArguments {
			t.Fatalf("flattened stream-function-call-arguments = [%v, %v, %v], want [true, true, false]",
				entries[0].StreamFunctionCallArguments, entries[1].StreamFunctionCallArguments, entries[2].StreamFunctionCallArguments)
		}

		// Editing k1 to false writes an explicit per-key false override inside the true group.
		entries[0].StreamFunctionCallArguments = false
		if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyVertex, entries); err != nil {
			t.Fatal(err)
		}
		wantOverride := decodeGroups(t, `[{"name":"vertex-stream","base-url":"https://vertex.test/v1","stream-function-call-arguments":true,"keys":[{"api-key":"k1","stream-function-call-arguments":false},{"api-key":"k2"},{"api-key":"k3","stream-function-call-arguments":false}]}]`)
		if !reflect.DeepEqual(gateway.written, wantOverride) {
			t.Fatalf("per-key false override:\n got: %#v\nwant: %#v", gateway.written, wantOverride)
		}

		// Turning off the last true key drops the group setting while keeping k3's explicit false pin.
		entries[1].StreamFunctionCallArguments = false
		if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyVertex, entries); err != nil {
			t.Fatal(err)
		}
		wantCleared := decodeGroups(t, `[{"name":"vertex-stream","base-url":"https://vertex.test/v1","keys":[{"api-key":"k1"},{"api-key":"k2"},{"api-key":"k3","stream-function-call-arguments":false}]}]`)
		if !reflect.DeepEqual(gateway.written, wantCleared) {
			t.Fatalf("all keys false:\n got: %#v\nwant: %#v", gateway.written, wantCleared)
		}
	})

	t.Run("explicit_false_key_survives_unrelated_write_and_subsequent_group_enable", func(t *testing.T) {
		stored := `[{"name":"vertex-stream","base-url":"https://vertex.test/v1","stream-function-call-arguments":false,"keys":[{"api-key":"k1","auth_index":"a1","stream-function-call-arguments":false},{"api-key":"k2","auth_index":"a2"}]}]`
		gateway := &groupsGateway{family: string(ConfigFamilyVertex), stored: stored}
		client := newGroupsClient(t, gateway)

		entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyVertex)
		if err != nil {
			t.Fatal(err)
		}
		entries[1].Headers = map[string]string{"X-Route": "unrelated"}
		if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyVertex, entries); err != nil {
			t.Fatal(err)
		}
		wantAfterUnrelated := decodeGroups(t, `[{"name":"vertex-stream","base-url":"https://vertex.test/v1","keys":[{"api-key":"k1","stream-function-call-arguments":false},{"api-key":"k2","headers":{"X-Route":"unrelated"}}]}]`)
		if !reflect.DeepEqual(gateway.written, wantAfterUnrelated) {
			t.Fatalf("unrelated write dropped explicit false pin:\n got: %#v\nwant: %#v", gateway.written, wantAfterUnrelated)
		}

		gateway.written[0]["stream-function-call-arguments"] = true
		promoted, err := json.Marshal(gateway.written)
		if err != nil {
			t.Fatal(err)
		}
		gateway.stored = string(promoted)
		reloaded, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyVertex)
		if err != nil {
			t.Fatal(err)
		}
		if reloaded[0].StreamFunctionCallArguments {
			t.Fatalf("k1 unexpectedly inherited group stream-function-call-arguments=true after unrelated write")
		}
		if !reloaded[1].StreamFunctionCallArguments {
			t.Fatalf("k2 failed to inherit group stream-function-call-arguments=true")
		}
	})

	t.Run("explicit_false_group_with_true_key_override", func(t *testing.T) {
		stored := `[{"name":"vertex-stream","base-url":"https://vertex.test/v1","stream-function-call-arguments":false,"keys":[{"api-key":"k1","auth_index":"a1"},{"api-key":"k2","auth_index":"a2"}]}]`
		gateway := &groupsGateway{family: string(ConfigFamilyVertex), stored: stored}
		client := newGroupsClient(t, gateway)

		entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyVertex)
		if err != nil {
			t.Fatal(err)
		}
		entries[0].StreamFunctionCallArguments = true
		if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyVertex, entries); err != nil {
			t.Fatal(err)
		}
		want := decodeGroups(t, `[{"name":"vertex-stream","base-url":"https://vertex.test/v1","stream-function-call-arguments":false,"keys":[{"api-key":"k1","stream-function-call-arguments":true},{"api-key":"k2"}]}]`)
		if !reflect.DeepEqual(gateway.written, want) {
			t.Fatalf("explicit false group + true override:\n got: %#v\nwant: %#v", gateway.written, want)
		}
	})

	t.Run("explicit_false_key_preserved_on_standalone_group_split", func(t *testing.T) {
		stored := `[{"name":"vertex-stream","base-url":"https://vertex.test/v1","stream-function-call-arguments":true,"keys":[{"api-key":"k1","auth_index":"a1","stream-function-call-arguments":false},{"api-key":"k2","auth_index":"a2"}]}]`
		gateway := &groupsGateway{family: string(ConfigFamilyVertex), stored: stored}
		client := newGroupsClient(t, gateway)

		entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyVertex)
		if err != nil {
			t.Fatal(err)
		}
		// Editing k1's base URL splits it out of the group into a standalone group.
		// Its explicit per-key false pin must stay on the key itself, not on the new group.
		entries[0].BaseURL = "https://vertex-split.test/v1"
		if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyVertex, entries); err != nil {
			t.Fatal(err)
		}
		want := decodeGroups(t, `[
			{"name":"vertex-stream-2","base-url":"https://vertex-split.test/v1","keys":[{"api-key":"k1","stream-function-call-arguments":false}]},
			{"name":"vertex-stream","base-url":"https://vertex.test/v1","stream-function-call-arguments":true,"keys":[{"api-key":"k2"}]}
		]`)
		if !reflect.DeepEqual(gateway.written, want) {
			t.Fatalf("standalone split dropped explicit false pin:\n got: %#v\nwant: %#v", gateway.written, want)
		}
	})
}

func TestStoredConfigKeyGroupDisableAndRuntimeMembership(t *testing.T) {
	t.Parallel()
	t.Run("enable_key_with_star_only_override_preserves_explicit_empty_over_group_exclusions", func(t *testing.T) {
		raw := map[string]any{
			"name":            "relay",
			"base-url":        "https://relay.test/v1",
			"excluded-models": []any{"legacy-*"},
			"priority":        float64(5),
			"keys": []any{
				map[string]any{"api-key": "k1", "excluded-models": []any{"*"}, "priority": float64(9)},
				map[string]any{"api-key": "k2", "excluded-models": []any{"legacy-*", "*"}},
				map[string]any{"api-key": "k3"},
			},
		}
		group := StoredConfigKeyGroupFromMap(raw)
		ApplyGroupDisabledState(&group, false)
		// Group defaults stay intact (legacy-* kept, priority kept).
		if !reflect.DeepEqual(group.RawGroup["excluded-models"], []any{"legacy-*"}) || group.RawGroup["priority"] != float64(5) {
			t.Fatalf("group defaults altered: %#v", group.RawGroup)
		}
		// k1 had explicit ["*"], so removing "*" MUST keep explicit [] rather than deleting the field
		// and accidentally inheriting the group's ["legacy-*"].
		if got, ok := group.RawKeys[0]["excluded-models"].([]any); !ok || len(got) != 0 {
			t.Fatalf("k1 excluded-models = %#v, want explicit empty []", group.RawKeys[0]["excluded-models"])
		}
		if group.RawKeys[0]["priority"] != float64(9) {
			t.Fatalf("k1 priority lost: %#v", group.RawKeys[0])
		}
		// k2 keeps its explicit ["legacy-*"] override even though it equals the group default.
		if !reflect.DeepEqual(group.RawKeys[1]["excluded-models"], []any{"legacy-*"}) {
			t.Fatalf("k2 excluded-models = %#v, want [legacy-*]", group.RawKeys[1]["excluded-models"])
		}
		// k3 had no override and stays inheriting.
		if _, has := group.RawKeys[2]["excluded-models"]; has {
			t.Fatalf("k3 gained unexpected override: %#v", group.RawKeys[2])
		}
	})

	t.Run("span_bounds_and_runtime_view_preserve_group_membership", func(t *testing.T) {
		stored := `[{"name":"team","base-url":"https://relay.test/v1","keys":[{"api-key":"k1","auth_index":"a1"},{"api-key":"k2","auth_index":"a2"}]},{"name":"solo","base-url":"https://solo.test/v1","keys":[{"api-key":"k3","auth_index":"a3"}]}]`
		gateway := &groupsGateway{family: "codex", stored: stored}
		client := newGroupsClient(t, gateway)

		entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyCodex)
		if err != nil {
			t.Fatal(err)
		}
		// Bounds safety on ConfigKeyGroupSpan.
		if _, _, ok := ConfigKeyGroupSpan(entries, -1); ok {
			t.Fatal("negative index matched a group span")
		}
		if _, _, ok := ConfigKeyGroupSpan(entries, len(entries)); ok {
			t.Fatal("out-of-bounds index matched a group span")
		}
		start, end, ok := ConfigKeyGroupSpan(entries, 1)
		if !ok || start != 0 || end != 2 {
			t.Fatalf("span for index 1 = [%d,%d) ok=%t, want [0,2) true", start, end, ok)
		}
		// Cloning via ProviderRuntimeView + CopyRuntimeMetadataFrom (used by StateCoordinator)
		// must preserve SameConfigKeyGroup membership.
		cloned := make([]ConfigAPIKey, len(entries))
		for i, entry := range entries {
			cloned[i] = entry.ProviderRuntimeView()
			cloned[i].CopyRuntimeMetadataFrom(entry)
		}
		if !SameConfigKeyGroup(cloned[0], cloned[1]) || SameConfigKeyGroup(cloned[1], cloned[2]) {
			t.Fatal("runtime clone lost v8 group membership")
		}
	})

	t.Run("visible_siblings_sharing_key_and_endpoint_mutate_freely_while_hidden_twin_resurrection_refuses", func(t *testing.T) {
		// Group 0 uses implicit Gemini default endpoint; group 1 uses same key on an explicit relay URL.
		stored := `[{"name":"official","keys":[{"api-key":"shared-gem-key","auth_index":"g-off"}]},{"name":"relay","base-url":"https://relay.test/v1","keys":[{"api-key":"shared-gem-key","auth_index":"g-rel"}]}]`
		gateway := &groupsGateway{family: "gemini", stored: stored}
		client := newGroupsClient(t, gateway)

		err := client.MutateConfigKeyGroup(context.Background(), ConfigFamilyGemini, 0, func(_ []ConfigAPIKey, group StoredConfigKeyGroup, _ []ConfigAPIKey, _ *ConfigAPIKey, _ string) (*StoredConfigKeyGroup, error) {
			group.RawGroup["prefix"] = "official"
			return &group, nil
		})
		if err != nil {
			t.Fatalf("implicit default group falsely blocked by explicit relay group: %v", err)
		}

		// Two visible Gemini groups sharing the exact same (api-key, base-url) but
		// distinguished by prefix (like "aistudio" vs "") can each be disabled and deleted.
		storedDistinctPrefix := `[
			{"name":"gemini-1","base-url":"https://generativelanguage.googleapis.com","prefix":"aistudio","keys":[{"api-key":"shared-gem-key","auth_index":"same-idx"}]},
			{"name":"agy-compat","base-url":"https://generativelanguage.googleapis.com","keys":[{"api-key":"shared-gem-key","auth_index":"same-idx"}]}
		]`
		prefixGateway := &groupsGateway{family: "gemini", stored: storedDistinctPrefix}
		prefixClient := newGroupsClient(t, prefixGateway)

		// Disable second group (index 1).
		err = prefixClient.MutateConfigKeyGroup(context.Background(), ConfigFamilyGemini, 1, func(_ []ConfigAPIKey, group StoredConfigKeyGroup, _ []ConfigAPIKey, _ *ConfigAPIKey, _ string) (*StoredConfigKeyGroup, error) {
			ApplyGroupDisabledState(&group, true)
			return &group, nil
		})
		if err != nil {
			t.Fatalf("disabling distinct-prefix sibling failed: %v", err)
		}
		if len(prefixGateway.written) != 2 {
			t.Fatalf("disabling sibling wrote %d groups, want 2", len(prefixGateway.written))
		}

		// Mutating group 1 to adopt group 0's prefix would cause CPA to hide group 1 -> must refuse.
		err = prefixClient.MutateConfigKeyGroup(context.Background(), ConfigFamilyGemini, 1, func(_ []ConfigAPIKey, group StoredConfigKeyGroup, _ []ConfigAPIKey, _ *ConfigAPIKey, _ string) (*StoredConfigKeyGroup, error) {
			group.RawGroup["prefix"] = "aistudio"
			return &group, nil
		})
		if !errors.Is(err, ErrProviderSourceConflict) {
			t.Fatalf("mutating sibling into duplicate dedup key err = %v, want ErrProviderSourceConflict", err)
		}

		// Delete second group (index 1).
		err = prefixClient.MutateConfigKeyGroup(context.Background(), ConfigFamilyGemini, 1, func(_ []ConfigAPIKey, _ StoredConfigKeyGroup, _ []ConfigAPIKey, _ *ConfigAPIKey, _ string) (*StoredConfigKeyGroup, error) {
			return nil, nil
		})
		if err != nil {
			t.Fatalf("deleting distinct-prefix sibling failed: %v", err)
		}
		if len(prefixGateway.written) != 1 || prefixGateway.written[0]["name"] != "gemini-1" {
			t.Fatalf("post-delete groups = %#v, want only gemini-1", prefixGateway.written)
		}

		// True runtime-hidden duplicate twin (same dedup key) allows non-identity
		// status toggles while refusing deletes and identity-changing edits that
		// would resurrect the hidden group.
		storedTwin := `[
			{"name":"official","base-url":"https://generativelanguage.googleapis.com","keys":[{"api-key":"shared-gem-key","auth_index":"g-off"}]},
			{"name":"official-dup","base-url":"https://generativelanguage.googleapis.com","keys":[{"api-key":"shared-gem-key"}]}
		]`
		twinGateway := &groupsGateway{family: "gemini", stored: storedTwin}
		twinClient := newGroupsClient(t, twinGateway)

		err = twinClient.MutateConfigKeyGroup(context.Background(), ConfigFamilyGemini, 0, func(_ []ConfigAPIKey, group StoredConfigKeyGroup, _ []ConfigAPIKey, _ *ConfigAPIKey, _ string) (*StoredConfigKeyGroup, error) {
			ApplyGroupDisabledState(&group, true)
			return &group, nil
		})
		if err != nil {
			t.Fatalf("disabling winner with hidden twin must succeed while twin stays shadowed: %v", err)
		}
		twinGateway.written = nil

		err = twinClient.MutateConfigKeyGroup(context.Background(), ConfigFamilyGemini, 0, func(_ []ConfigAPIKey, _ StoredConfigKeyGroup, _ []ConfigAPIKey, _ *ConfigAPIKey, _ string) (*StoredConfigKeyGroup, error) {
			return nil, nil
		})
		if !errors.Is(err, ErrProviderHiddenDuplicateConflict) {
			t.Fatalf("deleting winner with hidden twin err = %v, want ErrProviderHiddenDuplicateConflict", err)
		}
		if twinGateway.written != nil || twinGateway.removed {
			t.Fatalf("refused twin deletion mutated gateway: written=%#v removed=%v", twinGateway.written, twinGateway.removed)
		}

		err = twinClient.MutateConfigKeyGroup(context.Background(), ConfigFamilyGemini, 0, func(_ []ConfigAPIKey, group StoredConfigKeyGroup, _ []ConfigAPIKey, _ *ConfigAPIKey, _ string) (*StoredConfigKeyGroup, error) {
			group.RawGroup["prefix"] = "changed"
			return &group, nil
		})
		if !errors.Is(err, ErrProviderHiddenDuplicateConflict) {
			t.Fatalf("changing winner dedup identity with hidden twin err = %v, want ErrProviderHiddenDuplicateConflict", err)
		}

		// Keyless URL-only Gemini credentials with distinct prefixes stay distinct,
		// while matching prefixes collide.
		keylessA := ConfigAPIKey{BaseURL: "https://relay.test/v1", Prefix: "one"}
		keylessB := ConfigAPIKey{BaseURL: "https://relay.test/v1", Prefix: "two"}
		keylessACopy := ConfigAPIKey{BaseURL: "https://relay.test/v1/", Prefix: "one"}
		if ConfigKeysCollide(ConfigFamilyGemini, keylessA, keylessB) {
			t.Fatal("keyless Gemini entries with distinct prefixes must not collide")
		}
		if !ConfigKeysCollide(ConfigFamilyGemini, keylessA, keylessACopy) {
			t.Fatal("keyless Gemini entries with matching base-url and prefix must collide")
		}
		// Keyless Claude entries authenticated via distinct headers do not deduplicate in CPA.
		claudeKeylessA := ConfigAPIKey{BaseURL: "https://relay.test/v1", Headers: map[string]string{"Authorization": "Bearer a"}}
		claudeKeylessB := ConfigAPIKey{BaseURL: "https://relay.test/v1", Headers: map[string]string{"Authorization": "Bearer b"}}
		if ConfigKeysCollide(ConfigFamilyClaude, claudeKeylessA, claudeKeylessB) {
			t.Fatal("keyless Claude entries with distinct headers must not collide")
		}
		// Vertex deduplication ignores prefix, so identical (key, endpoint) collides even with distinct prefixes.
		vertexA := ConfigAPIKey{APIKey: "vk-1", BaseURL: "https://vertex.test/v1", Prefix: "a"}
		vertexB := ConfigAPIKey{APIKey: "vk-1", BaseURL: "https://vertex.test/v1", Prefix: "b"}
		if !ConfigKeysCollide(ConfigFamilyVertex, vertexA, vertexB) {
			t.Fatal("Vertex credentials with same key and endpoint must collide regardless of prefix")
		}
		// EffectiveConfigAPIKeyFromRaw inherits group connection-pool defaults for an empty key override {},
		// matching EditableConfigAPIKeys readback and preserving explicit key-level enabled=false.
		rawGroup := map[string]any{
			"name":            "pooled",
			"base-url":        "https://generativelanguage.googleapis.com",
			"connection-pool": map[string]any{"enabled": true},
		}
		effEmptyOverride, err := EffectiveConfigAPIKeyFromRaw(rawGroup, map[string]any{"api-key": "k1", "connection-pool": map[string]any{}})
		if err != nil {
			t.Fatal(err)
		}
		if effEmptyOverride.ConnectionPool == nil || effEmptyOverride.ConnectionPool.Enabled == nil || !*effEmptyOverride.ConnectionPool.Enabled {
			t.Fatalf("empty key pool override did not inherit group enabled=true: %+v", effEmptyOverride.ConnectionPool)
		}
		effFalseOverride, err := EffectiveConfigAPIKeyFromRaw(rawGroup, map[string]any{"api-key": "k2", "connection-pool": map[string]any{"enabled": false}})
		if err != nil {
			t.Fatal(err)
		}
		if effFalseOverride.ConnectionPool == nil || effFalseOverride.ConnectionPool.Enabled == nil || *effFalseOverride.ConnectionPool.Enabled {
			t.Fatalf("explicit key pool enabled=false was not preserved: %+v", effFalseOverride.ConnectionPool)
		}

		// ConfigKeyMemberIdentityScope preserves raw trimmed endpoint distinctions
		// (trailing slash, implicit vs explicit default) as well as priority,
		// weight, and configured models so non-deduplicated or runtime-distinct
		// siblings sharing one auth_index always receive distinct tokens.
		p1, p2 := 1, 2
		w1, w2 := 10, 20
		sNoSlash := ConfigKeyMemberIdentityScope(ConfigFamilyGemini, ConfigAPIKey{APIKey: "k", BaseURL: "https://relay.test/v1"})
		sSlash := ConfigKeyMemberIdentityScope(ConfigFamilyGemini, ConfigAPIKey{APIKey: "k", BaseURL: "https://relay.test/v1/"})
		if sNoSlash == "" || sSlash == "" || sNoSlash == sSlash {
			t.Fatalf("trailing-slash endpoints must yield distinct member scopes: %q vs %q", sNoSlash, sSlash)
		}
		sImplicit := ConfigKeyMemberIdentityScope(ConfigFamilyGemini, ConfigAPIKey{APIKey: "k"})
		sExplicit := ConfigKeyMemberIdentityScope(ConfigFamilyGemini, ConfigAPIKey{APIKey: "k", BaseURL: "https://generativelanguage.googleapis.com"})
		if sImplicit == sExplicit {
			t.Fatalf("implicit and explicit default endpoints must yield distinct member scopes: %q", sImplicit)
		}
		sPrio1 := ConfigKeyMemberIdentityScope(ConfigFamilyClaude, ConfigAPIKey{APIKey: "k", BaseURL: "https://relay.test/v1", Priority: &p1})
		sPrio2 := ConfigKeyMemberIdentityScope(ConfigFamilyClaude, ConfigAPIKey{APIKey: "k", BaseURL: "https://relay.test/v1", Priority: &p2})
		if sPrio1 == sPrio2 {
			t.Fatalf("different priorities must yield distinct member scopes: %q", sPrio1)
		}
		sWeight1 := ConfigKeyMemberIdentityScope(ConfigFamilyCodex, ConfigAPIKey{APIKey: "k", BaseURL: "https://relay.test/v1", Weight: &w1})
		sWeight2 := ConfigKeyMemberIdentityScope(ConfigFamilyCodex, ConfigAPIKey{APIKey: "k", BaseURL: "https://relay.test/v1", Weight: &w2})
		if sWeight1 == sWeight2 {
			t.Fatalf("different weights must yield distinct member scopes: %q", sWeight1)
		}
		sMod1 := ConfigKeyMemberIdentityScope(ConfigFamilyClaude, ConfigAPIKey{APIKey: "k", BaseURL: "https://relay.test/v1", Models: []ModelAlias{{Name: "claude-sonnet-4"}}})
		sMod2 := ConfigKeyMemberIdentityScope(ConfigFamilyClaude, ConfigAPIKey{APIKey: "k", BaseURL: "https://relay.test/v1", Models: []ModelAlias{{Name: "claude-opus-4"}}})
		if sMod1 == sMod2 {
			t.Fatalf("different models must yield distinct member scopes: %q", sMod1)
		}
		sThink1 := ConfigKeyMemberIdentityScope(ConfigFamilyClaude, ConfigAPIKey{APIKey: "k", BaseURL: "https://relay.test/v1", Models: []ModelAlias{{Name: "claude-sonnet-4", Thinking: &ThinkingSupport{Levels: []string{"low"}}}}})
		sThink2 := ConfigKeyMemberIdentityScope(ConfigFamilyClaude, ConfigAPIKey{APIKey: "k", BaseURL: "https://relay.test/v1", Models: []ModelAlias{{Name: "claude-sonnet-4", Thinking: &ThinkingSupport{Levels: []string{"high"}}}}})
		if sThink1 == sThink2 {
			t.Fatalf("different model thinking settings must yield distinct member scopes: %q", sThink1)
		}
		sExcl1 := ConfigKeyMemberIdentityScope(ConfigFamilyClaude, ConfigAPIKey{APIKey: "k", BaseURL: "https://relay.test/v1"})
		sExcl2 := ConfigKeyMemberIdentityScope(ConfigFamilyClaude, ConfigAPIKey{APIKey: "k", BaseURL: "https://relay.test/v1", ExcludedModels: []string{"*"}})
		if sExcl1 == sExcl2 {
			t.Fatalf("different excluded-models must yield distinct member scopes: %q", sExcl1)
		}
		if blank := ConfigKeyMemberIdentityScope(ConfigFamilyCodex, ConfigAPIKey{}); blank != "" {
			t.Fatalf("blank codex entry member scope = %q, want empty", blank)
		}
	})
}

func TestDisableImageGenerationWireAndGroupSemantics(t *testing.T) {
	t.Parallel()

	t.Run("json_wire_round_trip", func(t *testing.T) {
		raw := `[
			{"api-key":"k-inherit","base-url":"https://codex.test/v1"},
			{"api-key":"k-false","base-url":"https://codex.test/v1","disable-image-generation":false},
			{"api-key":"k-true","base-url":"https://codex.test/v1","disable-image-generation":true},
			{"api-key":"k-chat","base-url":"https://codex.test/v1","disable-image-generation":" CHAT "},
			{"api-key":"k-pass","base-url":"https://codex.test/v1","disable-image-generation":"passthrough"},
			{"api-key":"k-null","base-url":"https://codex.test/v1","disable-image-generation":null}
		]`
		var keys []ConfigAPIKey
		if err := json.Unmarshal([]byte(raw), &keys); err != nil {
			t.Fatalf("unmarshal keys: %v", err)
		}
		wantModes := []*DisableImageGenerationMode{
			nil,
			ptrDisableImageGenMode(DisableImageGenerationFalse),
			ptrDisableImageGenMode(DisableImageGenerationTrue),
			ptrDisableImageGenMode(DisableImageGenerationChat),
			ptrDisableImageGenMode(DisableImageGenerationPassthrough),
			nil,
		}
		for i, want := range wantModes {
			got := keys[i].DisableImageGeneration
			if want == nil {
				if got != nil {
					t.Fatalf("keys[%d].DisableImageGeneration = %q, want nil", i, *got)
				}
				continue
			}
			if got == nil || *got != *want {
				t.Fatalf("keys[%d].DisableImageGeneration = %v, want %q", i, got, *want)
			}
		}

		encoded, err := json.Marshal(keys)
		if err != nil {
			t.Fatalf("marshal keys: %v", err)
		}
		var wire []map[string]any
		if err := json.Unmarshal(encoded, &wire); err != nil {
			t.Fatalf("decode wire: %v", err)
		}
		if _, has := wire[0]["disable-image-generation"]; has {
			t.Fatalf("wire[0] unexpectedly included disable-image-generation: %#v", wire[0])
		}
		if wire[1]["disable-image-generation"] != false {
			t.Fatalf("wire[1] disable-image-generation = %#v (%T), want bool false", wire[1]["disable-image-generation"], wire[1]["disable-image-generation"])
		}
		if wire[2]["disable-image-generation"] != true {
			t.Fatalf("wire[2] disable-image-generation = %#v (%T), want bool true", wire[2]["disable-image-generation"], wire[2]["disable-image-generation"])
		}
		if wire[3]["disable-image-generation"] != "chat" {
			t.Fatalf("wire[3] disable-image-generation = %#v, want \"chat\"", wire[3]["disable-image-generation"])
		}
		if wire[4]["disable-image-generation"] != "passthrough" {
			t.Fatalf("wire[4] disable-image-generation = %#v, want \"passthrough\"", wire[4]["disable-image-generation"])
		}
		if _, has := wire[5]["disable-image-generation"]; has {
			t.Fatalf("wire[5] unexpectedly included disable-image-generation: %#v", wire[5])
		}
	})

	t.Run("v8_group_preserves_pointer_semantics_and_explicit_false", func(t *testing.T) {
		stored := `[{"name":"azure","base-url":"https://azure.test/v1","disable-image-generation":"chat","keys":[{"api-key":"k1","auth_index":"a1"},{"api-key":"k2","auth_index":"a2","disable-image-generation":null},{"api-key":"k3","auth_index":"a3","disable-image-generation":false}]}]`
		gateway := &groupsGateway{family: "codex", stored: stored}
		client := newGroupsClient(t, gateway)

		entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyCodex)
		if err != nil {
			t.Fatal(err)
		}
		// k2 had explicit null so it inherits the group's "chat"; k3 keeps explicit false.
		if entries[0].DisableImageGeneration == nil || *entries[0].DisableImageGeneration != DisableImageGenerationChat ||
			entries[1].DisableImageGeneration == nil || *entries[1].DisableImageGeneration != DisableImageGenerationChat ||
			entries[2].DisableImageGeneration == nil || *entries[2].DisableImageGeneration != DisableImageGenerationFalse {
			t.Fatalf("flattened modes = [%v, %v, %v], want [chat, chat, false]",
				entries[0].DisableImageGeneration, entries[1].DisableImageGeneration, entries[2].DisableImageGeneration)
		}

		// Setting k1 to explicit false keeps the single group with disable-image-generation="chat".
		entries[0].DisableImageGeneration = ptrDisableImageGenMode(DisableImageGenerationFalse)
		if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyCodex, entries); err != nil {
			t.Fatal(err)
		}
		wantOverride := decodeGroups(t, `[{"name":"azure","base-url":"https://azure.test/v1","disable-image-generation":"chat","keys":[{"api-key":"k1","disable-image-generation":false},{"api-key":"k2"},{"api-key":"k3","disable-image-generation":false}]}]`)
		if !reflect.DeepEqual(gateway.written, wantOverride) {
			t.Fatalf("per-key override:\n got: %#v\nwant: %#v", gateway.written, wantOverride)
		}

		// Clearing k1 back to nil (inherit global) splits k1 into its own group because CPA v8
		// cannot clear a non-nil group default on a single key inside the group.
		entries[0].DisableImageGeneration = nil
		if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyCodex, entries); err != nil {
			t.Fatal(err)
		}
		wantSplit := decodeGroups(t, `[
			{"name":"azure-2","base-url":"https://azure.test/v1","keys":[{"api-key":"k1"}]},
			{"name":"azure","base-url":"https://azure.test/v1","disable-image-generation":"chat","keys":[{"api-key":"k2"},{"api-key":"k3","disable-image-generation":false}]}
		]`)
		if !reflect.DeepEqual(gateway.written, wantSplit) {
			t.Fatalf("clear single key to global inherit:\n got: %#v\nwant: %#v", gateway.written, wantSplit)
		}

		// Clearing every key to nil keeps all keys in one group and drops the group field.
		entries[1].DisableImageGeneration = nil
		entries[2].DisableImageGeneration = nil
		if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyCodex, entries); err != nil {
			t.Fatal(err)
		}
		wantAllCleared := decodeGroups(t, `[{"name":"azure","base-url":"https://azure.test/v1","keys":[{"api-key":"k1"},{"api-key":"k2"},{"api-key":"k3"}]}]`)
		if !reflect.DeepEqual(gateway.written, wantAllCleared) {
			t.Fatalf("all keys cleared:\n got: %#v\nwant: %#v", gateway.written, wantAllCleared)
		}
	})

	t.Run("explicit_false_group_survives_unrelated_edit", func(t *testing.T) {
		stored := `[{"name":"enabled-group","base-url":"https://codex.test/v1","disable-image-generation":false,"keys":[{"api-key":"k1","auth_index":"a1"},{"api-key":"k2","auth_index":"a2"}]}]`
		gateway := &groupsGateway{family: "codex", stored: stored}
		client := newGroupsClient(t, gateway)

		entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyCodex)
		if err != nil {
			t.Fatal(err)
		}
		entries[0].Headers = map[string]string{"X-Test": "1"}
		if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyCodex, entries); err != nil {
			t.Fatal(err)
		}
		want := decodeGroups(t, `[{"name":"enabled-group","base-url":"https://codex.test/v1","disable-image-generation":false,"keys":[{"api-key":"k1","headers":{"X-Test":"1"}},{"api-key":"k2"}]}]`)
		if !reflect.DeepEqual(gateway.written, want) {
			t.Fatalf("explicit false group after unrelated edit:\n got: %#v\nwant: %#v", gateway.written, want)
		}
	})
}

func ptrDisableImageGenMode(m DisableImageGenerationMode) *DisableImageGenerationMode {
	return &m
}

func TestClaudeCloakExtrasPreserveCallerSystemAsReminderAcrossGroupUpdates(t *testing.T) {
	t.Parallel()

	stored := `[{"name":"claude-team","base-url":"https://api.anthropic.com","keys":[` +
		`{"api-key":"k-false","auth_index":"a1","cloak":{"mode":"auto","caller-system-as-reminder":false}},` +
		`{"api-key":"k-true","auth_index":"a2","cloak":{"mode":"always","caller-system-as-reminder":true}},` +
		`{"api-key":"k-inherit","auth_index":"a3","cloak":{"mode":"auto"}},` +
		`{"api-key":"k-none","auth_index":"a4"}` +
		`]}]`
	gateway := &groupsGateway{family: "claude", stored: stored}
	client := newGroupsClient(t, gateway)

	entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyClaude)
	if err != nil {
		t.Fatal(err)
	}

	// Unrelated edit on a sibling key preserves every key's cloak block verbatim,
	// including explicit caller-system-as-reminder: false vs true vs omitted.
	entries[3].Headers = map[string]string{"X-Test": "1"}
	if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyClaude, entries); err != nil {
		t.Fatal(err)
	}
	wantAfterUnrelated := stripAuthIndexesFromGroups(decodeGroups(t, stored))
	groupKeys(wantAfterUnrelated[0])[3]["headers"] = map[string]any{"X-Test": "1"}
	if !reflect.DeepEqual(gateway.written, wantAfterUnrelated) {
		t.Fatalf("unrelated edit altered claude cloak extras:\n got: %#v\nwant: %#v", gateway.written, wantAfterUnrelated)
	}

	// Splitting a key with explicit caller-system-as-reminder: false into its own
	// group via BaseURL edit keeps the cloak block on the key, not promoted to group.
	entries[0].BaseURL = "https://relay.example.com"
	if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyClaude, entries); err != nil {
		t.Fatal(err)
	}
	wantSplit := decodeGroups(t, `[`+
		`{"name":"claude-team-2","base-url":"https://relay.example.com","keys":[{"api-key":"k-false","cloak":{"mode":"auto","caller-system-as-reminder":false}}]},`+
		`{"name":"claude-team","base-url":"https://api.anthropic.com","keys":[`+
		`{"api-key":"k-true","cloak":{"mode":"always","caller-system-as-reminder":true}},`+
		`{"api-key":"k-inherit","cloak":{"mode":"auto"}},`+
		`{"api-key":"k-none","headers":{"X-Test":"1"}}`+
		`]}`+
		`]`)
	if !reflect.DeepEqual(gateway.written, wantSplit) {
		t.Fatalf("group split altered claude cloak extras:\n got: %#v\nwant: %#v", gateway.written, wantSplit)
	}
}

func TestUpdateConfigAPIKeysCodexHTTPToWebsocketsRoundTrip(t *testing.T) {
	t.Parallel()
	stored := `[{"name":"codex-ws","base-url":"https://codex.test/v1","keys":[{"api-key":"k1","auth_index":"a1","websockets":true,"http-to-websockets":true},{"api-key":"k2","auth_index":"a2"}]}]`
	gateway := &groupsGateway{family: string(ConfigFamilyCodex), stored: stored}
	client := newGroupsClient(t, gateway)

	entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyCodex)
	if err != nil {
		t.Fatal(err)
	}
	if !entries[0].HTTPToWebsockets || entries[1].HTTPToWebsockets {
		t.Fatalf("decoded http-to-websockets = [%v, %v], want [true, false]", entries[0].HTTPToWebsockets, entries[1].HTTPToWebsockets)
	}

	// Enabling k2 and disabling k1 writes http-to-websockets=true on k2 and omits it on k1.
	entries[0].HTTPToWebsockets = false
	entries[1].HTTPToWebsockets = true
	if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyCodex, entries); err != nil {
		t.Fatal(err)
	}
	want := decodeGroups(t, `[{"name":"codex-ws","base-url":"https://codex.test/v1","keys":[{"api-key":"k1","websockets":true},{"api-key":"k2","http-to-websockets":true}]}]`)
	if !reflect.DeepEqual(gateway.written, want) {
		t.Fatalf("regrouped http-to-websockets:\n got: %#v\nwant: %#v", gateway.written, want)
	}
}

func TestUpdateConfigAPIKeysCodexHTTPToWebsocketsExplicitFalsePin(t *testing.T) {
	t.Parallel()
	t.Run("preserves_explicit_false_on_untouched_sibling_and_clears_on_explicit_edit", func(t *testing.T) {
		stored := `[{"name":"codex-ws","base-url":"https://codex.test/v1","keys":[{"api-key":"k1","auth_index":"a1","http-to-websockets":false},{"api-key":"k2","auth_index":"a2"}]}]`
		gateway := &groupsGateway{family: string(ConfigFamilyCodex), stored: stored}
		client := newGroupsClient(t, gateway)

		entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyCodex)
		if err != nil {
			t.Fatal(err)
		}
		// Unrelated positional edit on sibling k2 must keep k1's explicit false pin.
		entries[1].Headers = map[string]string{"X-Route": "unrelated"}
		if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyCodex, entries); err != nil {
			t.Fatal(err)
		}
		wantUntouched := decodeGroups(t, `[{"name":"codex-ws","base-url":"https://codex.test/v1","keys":[{"api-key":"k1","http-to-websockets":false},{"api-key":"k2","headers":{"X-Route":"unrelated"}}]}]`)
		if !reflect.DeepEqual(gateway.written, wantUntouched) {
			t.Fatalf("unrelated positional write dropped explicit false pin:\n got: %#v\nwant: %#v", gateway.written, wantUntouched)
		}

		// Explicitly editing k1's http-to-websockets to false clears the marker and omits the key.
		entries[0].SetHTTPToWebsockets(false)
		if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyCodex, entries); err != nil {
			t.Fatal(err)
		}
		wantCleared := decodeGroups(t, `[{"name":"codex-ws","base-url":"https://codex.test/v1","keys":[{"api-key":"k1"},{"api-key":"k2","headers":{"X-Route":"unrelated"}}]}]`)
		if !reflect.DeepEqual(gateway.written, wantCleared) {
			t.Fatalf("explicit false edit kept stale pin:\n got: %#v\nwant: %#v", gateway.written, wantCleared)
		}
	})

	t.Run("preserves_explicit_false_on_standalone_group_split", func(t *testing.T) {
		stored := `[{"name":"codex-ws","base-url":"https://codex.test/v1","keys":[{"api-key":"k1","auth_index":"a1","http-to-websockets":false},{"api-key":"k2","auth_index":"a2"}]}]`
		gateway := &groupsGateway{family: string(ConfigFamilyCodex), stored: stored}
		client := newGroupsClient(t, gateway)

		entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyCodex)
		if err != nil {
			t.Fatal(err)
		}
		entries[0].BaseURL = "https://codex-split.test/v1"
		if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyCodex, entries); err != nil {
			t.Fatal(err)
		}
		wantSplit := decodeGroups(t, `[
			{"name":"codex-ws-2","base-url":"https://codex-split.test/v1","keys":[{"api-key":"k1","http-to-websockets":false}]},
			{"name":"codex-ws","base-url":"https://codex.test/v1","keys":[{"api-key":"k2"}]}
		]`)
		if !reflect.DeepEqual(gateway.written, wantSplit) {
			t.Fatalf("standalone split dropped explicit false pin:\n got: %#v\nwant: %#v", gateway.written, wantSplit)
		}
	})
}

func TestWholeFamilyWritesPreserveRuntimeFilteredStoredGroupsAndKeys(t *testing.T) {
	t.Parallel()

	t.Run("gemini_duplicate_preserved_across_edit_routing_delete_and_empty_write", func(t *testing.T) {
		stored := `[
			{"name":"g-1","keys":[{"api-key":"dup","auth_index":"a"}]},
			{"name":"g-2","keys":[{"api-key":"dup","auth_index":"a","operator-note":"keep-me"}]},
			{"name":"g-3","keys":[{"api-key":"other","auth_index":"b"}]}
		]`
		gateway := &groupsGateway{family: string(ConfigFamilyGemini), stored: stored}
		client := newGroupsClient(t, gateway)

		entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyGemini)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 2 || entries[0].APIKey != "dup" || entries[1].APIKey != "other" {
			t.Fatalf("unexpected runtime-aligned gemini entries: %+v", entries)
		}

		// Routing / status edit via ConfigAPIKeysChange must keep g-2 intact.
		cloned := CloneConfigAPIKeys(entries)
		priority := 9
		cloned[1].Priority = &priority
		cloned[1].ExcludedModels = SetExcludedAll(cloned[1].ExcludedModels, true)
		change, err := ConfigAPIKeysChange(ConfigFamilyGemini, cloned)
		if err != nil {
			t.Fatal(err)
		}
		wantRouting := decodeGroups(t, `[
			{"name":"g-1","keys":[{"api-key":"dup"}]},
			{"name":"g-2","keys":[{"api-key":"dup","operator-note":"keep-me"}]},
			{"name":"g-3","keys":[{"api-key":"other","priority":9,"excluded-models":["*"]}]}
		]`)
		if !reflect.DeepEqual(change.Value, wantRouting) {
			t.Fatalf("ConfigAPIKeysChange dropped filtered duplicate:\n got: %#v\nwant: %#v", change.Value, wantRouting)
		}

		// Deleting sibling g-3 must keep g-2 intact.
		if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyGemini, entries[:1]); err != nil {
			t.Fatal(err)
		}
		wantAfterDelete := decodeGroups(t, `[
			{"name":"g-1","keys":[{"api-key":"dup"}]},
			{"name":"g-2","keys":[{"api-key":"dup","operator-note":"keep-me"}]}
		]`)
		if !reflect.DeepEqual(gateway.written, wantAfterDelete) {
			t.Fatalf("deleting sibling dropped filtered duplicate:\n got: %#v\nwant: %#v", gateway.written, wantAfterDelete)
		}

		// Deleting all visible entries must still preserve hidden g-2 instead of removing the family.
		gateway.written = nil
		gateway.removed = false
		if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyGemini, nil); err != nil {
			t.Fatal(err)
		}
		wantOnlyHidden := decodeGroups(t, `[
			{"name":"g-2","keys":[{"api-key":"dup","operator-note":"keep-me"}]}
		]`)
		if gateway.removed || !reflect.DeepEqual(gateway.written, wantOnlyHidden) {
			t.Fatalf("emptying visible list removed hidden duplicate: removed=%v written=%#v want=%#v", gateway.removed, gateway.written, wantOnlyHidden)
		}
	})

	t.Run("claude_stored_only_row_does_not_drift_indices_and_survives_writes", func(t *testing.T) {
		stored := `[
			{"name":"hidden","keys":[{"api-key":"","operator-setting":true}]},
			{"name":"team","base-url":"https://relay.test","priority":3,"keys":[
				{"api-key":"first","auth_index":"a1"},
				{"api-key":"second","auth_index":"a2"}
			]}
		]`
		gateway := &groupsGateway{family: string(ConfigFamilyClaude), stored: stored}
		client := newGroupsClient(t, gateway)

		entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyClaude)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 2 || entries[0].APIKey != "first" || entries[1].APIKey != "second" {
			t.Fatalf("stored-only claude row drifted active indices: %+v", entries)
		}

		entries[1].ExcludedModels = SetExcludedAll(entries[1].ExcludedModels, true)
		if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyClaude, entries); err != nil {
			t.Fatal(err)
		}
		want := decodeGroups(t, `[
			{"name":"hidden","keys":[{"api-key":"","operator-setting":true}]},
			{"name":"team","base-url":"https://relay.test","priority":3,"keys":[
				{"api-key":"first"},
				{"api-key":"second","excluded-models":["*"]}
			]}
		]`)
		if !reflect.DeepEqual(gateway.written, want) {
			t.Fatalf("whole-family claude write dropped stored-only row:\n got: %#v\nwant: %#v", gateway.written, want)
		}

		// Adding a brand-new entry when only the stored-only group exists preserves it too.
		onlyHiddenGateway := &groupsGateway{
			family: string(ConfigFamilyClaude),
			stored: `[{"name":"claude-1","keys":[{"api-key":"","operator-setting":true}]}]`,
		}
		onlyHiddenClient := newGroupsClient(t, onlyHiddenGateway)
		emptyEntries, err := onlyHiddenClient.EditableConfigAPIKeys(context.Background(), ConfigFamilyClaude)
		if err != nil || len(emptyEntries) != 0 {
			t.Fatalf("expected 0 visible entries for stored-only family, got %d err=%v", len(emptyEntries), err)
		}
		if err := onlyHiddenClient.UpdateConfigAPIKeys(context.Background(), ConfigFamilyClaude, []ConfigAPIKey{{APIKey: "fresh-key"}}); err != nil {
			t.Fatal(err)
		}
		wantAppended := decodeGroups(t, `[
			{"name":"claude-1","keys":[{"api-key":"","operator-setting":true}]},
			{"name":"claude-2","keys":[{"api-key":"fresh-key"}]}
		]`)
		if !reflect.DeepEqual(onlyHiddenGateway.written, wantAppended) {
			t.Fatalf("appending onto stored-only family dropped hidden group or collided on name:\n got: %#v\nwant: %#v", onlyHiddenGateway.written, wantAppended)
		}
	})

	t.Run("mixed_group_preserves_hidden_key_settings_on_edit_split_and_delete", func(t *testing.T) {
		stored := `[{
			"name":"team",
			"priority":3,
			"keys":[
				{"api-key":"","operator-note":"placeholder"},
				{"api-key":"live-key","auth_index":"a1"}
			]
		}]`
		gateway := &groupsGateway{family: string(ConfigFamilyClaude), stored: stored}
		client := newGroupsClient(t, gateway)

		entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyClaude)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].APIKey != "live-key" {
			t.Fatalf("unexpected mixed-group editable entries: %+v", entries)
		}

		// Editing visible key priority must keep group priority 3 for the hidden key.
		edited := CloneConfigAPIKeys(entries)
		p := 7
		edited[0].Priority = &p
		if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyClaude, edited); err != nil {
			t.Fatal(err)
		}
		wantEdited := decodeGroups(t, `[{
			"name":"team",
			"priority":3,
			"keys":[
				{"api-key":"","operator-note":"placeholder"},
				{"api-key":"live-key","priority":7}
			]
		}]`)
		if !reflect.DeepEqual(gateway.written, wantEdited) {
			t.Fatalf("mixed-group edit mutated or dropped hidden key:\n got: %#v\nwant: %#v", gateway.written, wantEdited)
		}

		// Moving the visible key out via base-url keeps the original group for the hidden key.
		split := CloneConfigAPIKeys(entries)
		split[0].BaseURL = "https://custom.test"
		if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyClaude, split); err != nil {
			t.Fatal(err)
		}
		wantSplit := decodeGroups(t, `[
			{"name":"team-2","base-url":"https://custom.test","priority":3,"keys":[{"api-key":"live-key"}]},
			{"name":"team","priority":3,"keys":[{"api-key":"","operator-note":"placeholder"}]}
		]`)
		if !reflect.DeepEqual(gateway.written, wantSplit) {
			t.Fatalf("mixed-group split dropped hidden key:\n got: %#v\nwant: %#v", gateway.written, wantSplit)
		}
	})

	t.Run("all_families_filter_cpa_omitted_rows_and_preserve_them_on_write", func(t *testing.T) {
		cases := []struct {
			name        string
			family      ConfigKeyFamily
			stored      string
			wantVisible []string
		}{
			{
				name:   "codex_missing_base_url",
				family: ConfigFamilyCodex,
				stored: `[
					{"name":"incomplete","keys":[{"api-key":"no-url"}]},
					{"name":"active","base-url":"https://codex.test/v1","keys":[{"api-key":"live","auth_index":"c1"}]}
				]`,
				wantVisible: []string{"live"},
			},
			{
				name:   "xai_missing_base_url",
				family: ConfigFamilyXAI,
				stored: `[
					{"name":"incomplete","keys":[{"api-key":"no-url"}]},
					{"name":"active","base-url":"https://xai.test/v1","keys":[{"api-key":"live","auth_index":"x1"}]}
				]`,
				wantVisible: []string{"live"},
			},
			{
				name:   "meta_blank_and_dca_prefix",
				family: ConfigFamilyMeta,
				stored: `[
					{"name":"oauth-token","keys":[{"api-key":"dca:oauth-only"},{"api-key":""}]},
					{"name":"active","keys":[{"api-key":"sk-meta-live","auth_index":"m1"}]}
				]`,
				wantVisible: []string{"sk-meta-live"},
			},
			{
				name:   "vertex_blank_and_duplicate",
				family: ConfigFamilyVertex,
				stored: `[
					{"name":"empty","base-url":"https://vertex.test","keys":[{"api-key":""}]},
					{"name":"first","base-url":"https://vertex.test","keys":[{"api-key":"vk1","auth_index":"v1"}]},
					{"name":"dup","base-url":"https://vertex.test","keys":[{"api-key":"vk1","auth_index":"v1"}]}
				]`,
				wantVisible: []string{"vk1"},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				gateway := &groupsGateway{family: string(tc.family), stored: tc.stored}
				client := newGroupsClient(t, gateway)
				entries, err := client.EditableConfigAPIKeys(context.Background(), tc.family)
				if err != nil {
					t.Fatal(err)
				}
				gotKeys := make([]string, len(entries))
				for i, e := range entries {
					gotKeys[i] = e.APIKey
				}
				if !reflect.DeepEqual(gotKeys, tc.wantVisible) {
					t.Fatalf("visible keys = %v, want %v", gotKeys, tc.wantVisible)
				}
				if err := client.UpdateConfigAPIKeys(context.Background(), tc.family, entries); err != nil {
					t.Fatal(err)
				}
				want := stripAuthIndexesFromGroups(decodeGroups(t, tc.stored))
				if !reflect.DeepEqual(gateway.written, want) {
					t.Fatalf("write did not preserve filtered stored groups:\n got: %#v\nwant: %#v", gateway.written, want)
				}
			})
		}

		// OpenAI-compatibility drops entries missing base-url at runtime and preserves them on write.
		oaiStored := `[
			{"name":"incomplete","keys":[{"api-key":"k0"}]},
			{"name":"active","base-url":"https://oai.test/v1","keys":[{"api-key":"k1","auth_index":"o1"}]}
		]`
		oaiGateway := &groupsGateway{family: "openai-compatibility", stored: oaiStored}
		oaiClient := newGroupsClient(t, oaiGateway)
		oaiEntries, err := oaiClient.EditableOpenAICompatibility(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(oaiEntries) != 1 || oaiEntries[0].Name != "active" {
			t.Fatalf("unexpected openai-compatibility entries: %+v", oaiEntries)
		}
		oaiEntries[0].Disabled = true
		if err := oaiClient.UpdateOpenAICompatibility(context.Background(), oaiEntries); err != nil {
			t.Fatal(err)
		}
		wantOAI := decodeGroups(t, `[
			{"name":"incomplete","keys":[{"api-key":"k0"}]},
			{"name":"active","base-url":"https://oai.test/v1","disabled":true,"keys":[{"api-key":"k1"}]}
		]`)
		if !reflect.DeepEqual(oaiGateway.written, wantOAI) {
			t.Fatalf("openai-compatibility write dropped stored-only group:\n got: %#v\nwant: %#v", oaiGateway.written, wantOAI)
		}
	})
}

func TestNoProvenanceWholeFamilyWritesGuardHiddenGroupsWithOneRevision(t *testing.T) {
	t.Parallel()

	t.Run("UpdateConfigAPIKeys_rejects_concurrent_hidden_group_change", func(t *testing.T) {
		var (
			mu         sync.Mutex
			currentDoc = "config-version: 8\n# v1\n"
			seenMatch  string
			patchCalls int
		)
		server := newV8Server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config.yaml" && r.URL.Query().Get("raw") == "true":
				w.Header().Set("Content-Type", "application/yaml")
				w.Header().Set("ETag", storedConfigVersion(currentDoc))
				_, _ = w.Write([]byte(currentDoc))
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config/api-keys/claude":
				// Reply at the v1 revision, then simulate a concurrent external
				// write advancing the stored file to v2 before the PATCH lands.
				w.Header().Set("ETag", storedConfigVersion(currentDoc))
				currentDoc = "config-version: 8\n# v2 concurrent hidden edit\n"
				_, _ = w.Write([]byte(`[{"name":"hidden","keys":[{"api-key":"","operator-setting":true}]}]`))
			case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/config":
				patchCalls++
				seenMatch = r.Header.Get("If-Match")
				if seenMatch != storedConfigVersion(currentDoc) {
					w.WriteHeader(http.StatusPreconditionFailed)
					_, _ = w.Write([]byte(`{"error":"config_changed"}`))
					return
				}
				_, _ = w.Write([]byte(`{"status":"ok"}`))
			default:
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(server.Close)

		client, err := NewClient(server.URL, "secret", time.Second, false)
		if err != nil {
			t.Fatal(err)
		}
		err = client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyClaude, []ConfigAPIKey{{APIKey: "fresh-key"}})
		if !errors.Is(err, ErrConfigChanged) {
			t.Fatalf("expected ErrConfigChanged on concurrent hidden-group edit, got %v", err)
		}
		if patchCalls != 1 || seenMatch != storedConfigVersion("config-version: 8\n# v1\n") {
			t.Fatalf("expected single guarded PATCH with initial v1 If-Match, calls=%d ifMatch=%q", patchCalls, seenMatch)
		}
	})

	t.Run("UpdateOpenAICompatibility_rejects_concurrent_hidden_group_change", func(t *testing.T) {
		var (
			mu         sync.Mutex
			currentDoc = "config-version: 8\n# oai-v1\n"
			seenMatch  string
			patchCalls int
		)
		server := newV8Server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config.yaml" && r.URL.Query().Get("raw") == "true":
				w.Header().Set("Content-Type", "application/yaml")
				w.Header().Set("ETag", storedConfigVersion(currentDoc))
				_, _ = w.Write([]byte(currentDoc))
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config/api-keys/openai-compatibility":
				w.Header().Set("ETag", storedConfigVersion(currentDoc))
				currentDoc = "config-version: 8\n# oai-v2 concurrent hidden edit\n"
				_, _ = w.Write([]byte(`[{"name":"hidden-no-url","keys":[{"api-key":"k0"}]}]`))
			case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/config":
				patchCalls++
				seenMatch = r.Header.Get("If-Match")
				if seenMatch != storedConfigVersion(currentDoc) {
					w.WriteHeader(http.StatusPreconditionFailed)
					_, _ = w.Write([]byte(`{"error":"config_changed"}`))
					return
				}
				_, _ = w.Write([]byte(`{"status":"ok"}`))
			default:
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(server.Close)

		client, err := NewClient(server.URL, "secret", time.Second, false)
		if err != nil {
			t.Fatal(err)
		}
		err = client.UpdateOpenAICompatibility(context.Background(), []OpenAICompatibility{{
			Name:    "fresh-relay",
			BaseURL: "https://fresh.test/v1",
			APIKeyEntries: []APIKeyEntry{
				{APIKey: "sk-fresh"},
			},
		}})
		if !errors.Is(err, ErrConfigChanged) {
			t.Fatalf("expected ErrConfigChanged on concurrent hidden-group edit, got %v", err)
		}
		if patchCalls != 1 || seenMatch != storedConfigVersion("config-version: 8\n# oai-v1\n") {
			t.Fatalf("expected single guarded PATCH with initial oai-v1 If-Match, calls=%d ifMatch=%q", patchCalls, seenMatch)
		}
	})
}

func TestHasHiddenDuplicateTwinIdentifiesOnlyResurrectableWinners(t *testing.T) {
	t.Parallel()
	stored := `[
		{"name":"g-1","keys":[{"api-key":"dup","auth_index":"a"}]},
		{"name":"g-2","keys":[{"api-key":"dup","auth_index":"a"}]},
		{"name":"g-3","keys":[{"api-key":"other","auth_index":"b"}]}
	]`
	entries, err := editableConfigAPIKeysFromGroups(ConfigFamilyGemini, decodeGroups(t, stored))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(entries))
	}
	if !HasHiddenDuplicateTwin(ConfigFamilyGemini, entries[0]) {
		t.Fatal("expected winning gemini duplicate to report a hidden duplicate twin")
	}
	if HasHiddenDuplicateTwin(ConfigFamilyGemini, entries[1]) {
		t.Fatal("unrelated sibling must not report a hidden duplicate twin")
	}

	// Non-deduplicating Claude stored-only blank row is not a duplicate twin of active entries.
	claudeStored := `[
		{"name":"hidden","keys":[{"api-key":""}]},
		{"name":"active","keys":[{"api-key":"sk-live","auth_index":"c1"}]}
	]`
	claudeEntries, err := editableConfigAPIKeysFromGroups(ConfigFamilyClaude, decodeGroups(t, claudeStored))
	if err != nil {
		t.Fatal(err)
	}
	if HasHiddenDuplicateTwin(ConfigFamilyClaude, claudeEntries[0]) {
		t.Fatal("unrelated blank claude entry must not report a hidden duplicate twin")
	}

	// Editing a duplicate winner's dedup identity (or blanking it) would reveal
	// the hidden twin, whereas changing priority/models/excluded-models does not.
	rotated := entries[0].Clone()
	rotated.APIKey = "fresh"
	if !WouldRevealHiddenDuplicateTwin(ConfigFamilyGemini, entries[0], rotated) {
		t.Fatal("rotating duplicate winner API key must report WouldRevealHiddenDuplicateTwin=true")
	}
	blanked := entries[0].Clone()
	blanked.APIKey = ""
	blanked.BaseURL = ""
	if !WouldRevealHiddenDuplicateTwin(ConfigFamilyGemini, entries[0], blanked) {
		t.Fatal("blanking duplicate winner must report WouldRevealHiddenDuplicateTwin=true")
	}
	nonIdentity := entries[0].Clone()
	p := 7
	nonIdentity.Priority = &p
	nonIdentity.ExcludedModels = SetExcludedAll(nonIdentity.ExcludedModels, true)
	if WouldRevealHiddenDuplicateTwin(ConfigFamilyGemini, entries[0], nonIdentity) {
		t.Fatal("priority/excluded-models edit must not report WouldRevealHiddenDuplicateTwin=true")
	}

	// Non-empty two-key replacement [new, dup] on [g-1(dup), g-2(hidden dup)]
	// keeps hidden g-2 shadowed behind the appended dup and must be allowed,
	// whereas replacing with [new] alone reveals hidden g-2 and must be refused.
	twoGroupStored := `[
		{"name":"g-1","keys":[{"api-key":"dup","auth_index":"a"}]},
		{"name":"g-2","keys":[{"api-key":"dup","auth_index":"a","operator-note":"keep"}]}
	]`
	twoEntries, err := editableConfigAPIKeysFromGroups(ConfigFamilyGemini, decodeGroups(t, twoGroupStored))
	if err != nil {
		t.Fatal(err)
	}
	firstKey := twoEntries[0]
	firstKey.APIKey = "fresh"
	secondKey := ConfigAPIKey{APIKey: "dup"}
	conflictTwoKeys, err := WouldAlterHiddenDuplicateProjection(ConfigFamilyGemini, twoEntries, 0, []ConfigAPIKey{firstKey, secondKey})
	if err != nil {
		t.Fatal(err)
	}
	if conflictTwoKeys {
		t.Fatal("replacing duplicate winner with [fresh, dup] while hidden g-2 trails must not report conflict")
	}
	conflictSingleKey, err := WouldAlterHiddenDuplicateProjection(ConfigFamilyGemini, twoEntries, 0, []ConfigAPIKey{firstKey})
	if err != nil {
		t.Fatal(err)
	}
	if !conflictSingleKey {
		t.Fatal("replacing duplicate winner with [fresh] alone must report conflict because hidden g-2 resurrects")
	}
	conflictEmpty, err := WouldAlterHiddenDuplicateProjection(ConfigFamilyGemini, twoEntries, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !conflictEmpty {
		t.Fatal("empty replacement on duplicate winner must report conflict")
	}
}

func TestOriginBackedWholeFamilyWritesRejectExternalHiddenEntryChange(t *testing.T) {
	t.Parallel()

	t.Run("config_api_keys_strong_etag_rejects_external_hidden_removal", func(t *testing.T) {
		var (
			mu         sync.Mutex
			rawYAML    = "config-version: 8\n# rev-1\n"
			storedJSON = `[
				{"name":"g-1","keys":[{"api-key":"dup","auth_index":"a"}]},
				{"name":"g-2","keys":[{"api-key":"dup","auth_index":"a","operator-note":"keep"}]},
				{"name":"g-3","keys":[{"api-key":"other","auth_index":"b"}]}
			]`
			writes int
		)
		backup := &recordingBackup{}
		server := newV8Server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config.yaml" && r.URL.Query().Get("raw") == "true":
				w.Header().Set("Content-Type", "application/yaml")
				w.Header().Set("ETag", storedConfigVersion(rawYAML))
				_, _ = w.Write([]byte(rawYAML))
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config/api-keys/gemini":
				w.Header().Set("ETag", storedConfigVersion(rawYAML))
				_, _ = w.Write([]byte(storedJSON))
			case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/config":
				writes++
				_, _ = w.Write([]byte(`{"status":"ok"}`))
			default:
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(server.Close)

		client, err := NewClient(server.URL, "secret", time.Second, false)
		if err != nil {
			t.Fatal(err)
		}
		client.WithConfigBackup(backup)

		entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyGemini)
		if err != nil {
			t.Fatal(err)
		}

		// External writer removes hidden duplicate g-2 on CPA (rev-2).
		mu.Lock()
		rawYAML = "config-version: 8\n# rev-2 hidden g-2 removed externally\n"
		storedJSON = `[
			{"name":"g-1","keys":[{"api-key":"dup","auth_index":"a"}]},
			{"name":"g-3","keys":[{"api-key":"other","auth_index":"b"}]}
		]`
		mu.Unlock()

		p := 9
		entries[1].Priority = &p
		err = client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyGemini, entries)
		if !errors.Is(err, ErrConfigChanged) {
			t.Fatalf("expected ErrConfigChanged when hidden duplicate was externally removed, got %v", err)
		}
		if writes != 0 || len(backup.documents) != 0 {
			t.Fatalf("stale write reached CPA or saved backup: writes=%d backups=%d", writes, len(backup.documents))
		}
	})

	t.Run("zero_hidden_read_rejects_externally_added_hidden_group_and_succeeds_when_unchanged", func(t *testing.T) {
		for _, family := range []string{"gemini", "openai-compatibility"} {
			t.Run(family, func(t *testing.T) {
				var (
					mu      sync.Mutex
					rawYAML = "config-version: 8\n# clean-rev-1\n"
					writes  int
				)
				backup := &recordingBackup{}
				server := newV8Server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					defer mu.Unlock()
					w.Header().Set("Content-Type", "application/json")
					switch {
					case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config.yaml" && r.URL.Query().Get("raw") == "true":
						w.Header().Set("Content-Type", "application/yaml")
						w.Header().Set("ETag", storedConfigVersion(rawYAML))
						_, _ = w.Write([]byte(rawYAML))
					case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config/api-keys/gemini":
						w.Header().Set("ETag", storedConfigVersion(rawYAML))
						_, _ = w.Write([]byte(`[{"name":"g-1","keys":[{"api-key":"k1","auth_index":"a1"}]}]`))
					case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config/api-keys/openai-compatibility":
						w.Header().Set("ETag", storedConfigVersion(rawYAML))
						_, _ = w.Write([]byte(`[{"name":"active","base-url":"https://active.test/v1","keys":[{"api-key":"k1","auth_index":"o1"}]}]`))
					case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/config":
						writes++
						_, _ = w.Write([]byte(`{"status":"ok"}`))
					default:
						t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
						w.WriteHeader(http.StatusNotFound)
					}
				}))
				t.Cleanup(server.Close)

				client, err := NewClient(server.URL, "secret", time.Second, false)
				if err != nil {
					t.Fatal(err)
				}
				client.WithConfigBackup(backup)

				if family == "gemini" {
					entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyGemini)
					if err != nil {
						t.Fatal(err)
					}
					// External writer adds a hidden group while OMC holds the clean read.
					mu.Lock()
					rawYAML = "config-version: 8\n# rev-2 external hidden group added\n"
					mu.Unlock()
					p := 4
					entries[0].Priority = &p
					if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyGemini, entries); !errors.Is(err, ErrConfigChanged) {
						t.Fatalf("expected ErrConfigChanged after external hidden group addition, got %v", err)
					}
					if writes != 0 || len(backup.documents) != 0 {
						t.Fatalf("stale write mutated CPA or saved backup: writes=%d backups=%d", writes, len(backup.documents))
					}
					// Fresh read with unchanged revision succeeds.
					entries, err = client.EditableConfigAPIKeys(context.Background(), ConfigFamilyGemini)
					if err != nil {
						t.Fatal(err)
					}
					entries[0].Priority = &p
					if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyGemini, entries); err != nil {
						t.Fatalf("expected unchanged revision write to succeed, got %v", err)
					}
					if writes != 1 {
						t.Fatalf("writes = %d, want 1", writes)
					}
					return
				}

				entries, err := client.EditableOpenAICompatibility(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				mu.Lock()
				rawYAML = "config-version: 8\n# oai-rev-2 external hidden group added\n"
				mu.Unlock()
				entries[0].Disabled = true
				if err := client.UpdateOpenAICompatibility(context.Background(), entries); !errors.Is(err, ErrConfigChanged) {
					t.Fatalf("expected ErrConfigChanged after external openai-compat hidden group addition, got %v", err)
				}
				if writes != 0 || len(backup.documents) != 0 {
					t.Fatalf("stale openai-compat write mutated CPA or saved backup: writes=%d backups=%d", writes, len(backup.documents))
				}
				entries, err = client.EditableOpenAICompatibility(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				entries[0].Disabled = true
				if err := client.UpdateOpenAICompatibility(context.Background(), entries); err != nil {
					t.Fatalf("expected unchanged openai-compat write to succeed, got %v", err)
				}
				if writes != 1 {
					t.Fatalf("writes = %d, want 1", writes)
				}
			})
		}
	})

	t.Run("missing_or_weak_family_get_etag_fails_closed", func(t *testing.T) {
		for _, etagVal := range []string{"", `W/"weak-etag"`} {
			etagLabel := "missing"
			if etagVal != "" {
				etagLabel = "weak"
			}
			for _, family := range []string{"gemini", "openai-compatibility"} {
				t.Run(family+"_"+etagLabel, func(t *testing.T) {
					const rawYAML = "config-version: 8\n# rev-1\n"
					writes := 0
					backup := &recordingBackup{}
					server := newV8Server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						w.Header().Set("Content-Type", "application/json")
						switch {
						case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config.yaml" && r.URL.Query().Get("raw") == "true":
							w.Header().Set("Content-Type", "application/yaml")
							w.Header().Set("ETag", storedConfigVersion(rawYAML))
							_, _ = w.Write([]byte(rawYAML))
						case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config/api-keys/gemini":
							if etagVal != "" {
								w.Header().Set("ETag", etagVal)
							}
							_, _ = w.Write([]byte(`[{"name":"g-1","keys":[{"api-key":"k1","auth_index":"a1"}]}]`))
						case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config/api-keys/openai-compatibility":
							if etagVal != "" {
								w.Header().Set("ETag", etagVal)
							}
							_, _ = w.Write([]byte(`[{"name":"active","base-url":"https://active.test/v1","keys":[{"api-key":"k1","auth_index":"o1"}]}]`))
						case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/config":
							writes++
							_, _ = w.Write([]byte(`{"status":"ok"}`))
						default:
							t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
							w.WriteHeader(http.StatusNotFound)
						}
					}))
					t.Cleanup(server.Close)

					client, err := NewClient(server.URL, "secret", time.Second, false)
					if err != nil {
						t.Fatal(err)
					}
					client.WithConfigBackup(backup)

					if family == "gemini" {
						entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyGemini)
						if err != nil {
							t.Fatal(err)
						}
						err = client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyGemini, entries)
						if !errors.Is(err, ErrConfigRevisionProofMissing) || errors.Is(err, ErrManagementV8Required) {
							t.Fatalf("expected ErrConfigRevisionProofMissing (not ErrManagementV8Required) when GET ETag is %s, got %v", etagLabel, err)
						}
					} else {
						entries, err := client.EditableOpenAICompatibility(context.Background())
						if err != nil {
							t.Fatal(err)
						}
						err = client.UpdateOpenAICompatibility(context.Background(), entries)
						if !errors.Is(err, ErrConfigRevisionProofMissing) || errors.Is(err, ErrManagementV8Required) {
							t.Fatalf("expected ErrConfigRevisionProofMissing (not ErrManagementV8Required) when openai-compat GET ETag is %s, got %v", etagLabel, err)
						}
					}
					if writes != 0 || len(backup.documents) != 0 {
						t.Fatalf("fail-closed write still touched CPA or backups: writes=%d backups=%d", writes, len(backup.documents))
					}
				})
			}
		}
	})

	t.Run("empty_slice_delete_uses_read_guard_revision_and_preserves_unrelated_hidden_groups", func(t *testing.T) {
		var (
			mu         sync.Mutex
			rawYAML    = "config-version: 8\n# rev-1\n"
			storedJSON = `[
				{"name":"g-hidden","keys":[{"api-key":"","operator-note":"keep-me"}]},
				{"name":"g-1","keys":[{"api-key":"solo","auth_index":"a1"}]}
			]`
			lastPatch map[string]any
			writes    int
		)
		backup := &recordingBackup{}
		server := newV8Server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config.yaml" && r.URL.Query().Get("raw") == "true":
				w.Header().Set("Content-Type", "application/yaml")
				w.Header().Set("ETag", storedConfigVersion(rawYAML))
				_, _ = w.Write([]byte(rawYAML))
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config/api-keys/gemini":
				w.Header().Set("ETag", storedConfigVersion(rawYAML))
				_, _ = w.Write([]byte(storedJSON))
			case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/config":
				writes++
				_ = json.NewDecoder(r.Body).Decode(&lastPatch)
				_, _ = w.Write([]byte(`{"status":"ok"}`))
			default:
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(server.Close)

		client, err := NewClient(server.URL, "secret", time.Second, false)
		if err != nil {
			t.Fatal(err)
		}
		client.WithConfigBackup(backup)

		entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyGemini)
		if err != nil {
			t.Fatal(err)
		}
		readGuard := ExtractConfigAPIKeyFamilyGuard(ConfigFamilyGemini, entries)

		// Concurrent external writer adds a duplicate g-2 before empty-slice DELETE lands.
		mu.Lock()
		rawYAML = "config-version: 8\n# rev-2 external duplicate g-2 added\n"
		mu.Unlock()
		if err := client.UpdateConfigAPIKeysWithReadGuard(context.Background(), ConfigFamilyGemini, []ConfigAPIKey{}, readGuard); !errors.Is(err, ErrConfigChanged) {
			t.Fatalf("empty-slice delete with stale readGuard = %v, want ErrConfigChanged", err)
		}
		if writes != 0 || len(backup.documents) != 0 {
			t.Fatalf("stale empty-slice delete reached CPA or saved backup: writes=%d backups=%d", writes, len(backup.documents))
		}

		// Re-read at rev-2 (with unchanged revision) and delete last visible g-1:
		// must succeed and preserve unrelated hidden group g-hidden verbatim.
		entries, err = client.EditableConfigAPIKeys(context.Background(), ConfigFamilyGemini)
		if err != nil {
			t.Fatal(err)
		}
		readGuard = ExtractConfigAPIKeyFamilyGuard(ConfigFamilyGemini, entries)
		if err := client.UpdateConfigAPIKeysWithReadGuard(context.Background(), ConfigFamilyGemini, []ConfigAPIKey{}, readGuard); err != nil {
			t.Fatalf("empty-slice delete at unchanged revision failed: %v", err)
		}
		if writes != 1 {
			t.Fatalf("writes = %d, want 1", writes)
		}
		apiKeys, _ := lastPatch["api-keys"].(map[string]any)
		writtenGroups, _ := apiKeys["gemini"].([]any)
		wantWritten := []any{
			map[string]any{
				"name": "g-hidden",
				"keys": []any{
					map[string]any{"api-key": "", "operator-note": "keep-me"},
				},
			},
		}
		if !reflect.DeepEqual(writtenGroups, wantWritten) {
			t.Fatalf("written groups = %#v, want full preserved g-hidden %#v", writtenGroups, wantWritten)
		}
	})

	t.Run("openai_compatibility_strong_etag_rejects_external_hidden_removal", func(t *testing.T) {
		for _, guarded := range []bool{false, true} {
			sub := "update"
			if guarded {
				sub = "update_with_guard"
			}
			t.Run(sub, func(t *testing.T) {
				var (
					mu         sync.Mutex
					rawYAML    = "config-version: 8\n# oai-rev-1\n"
					storedJSON = `[
						{"name":"hidden-incomplete","keys":[{"api-key":"k0"}]},
						{"name":"active-relay","base-url":"https://active.test/v1","keys":[{"api-key":"k1","auth_index":"o1"}]}
					]`
					writes int
				)
				backup := &recordingBackup{}
				server := newV8Server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					defer mu.Unlock()
					w.Header().Set("Content-Type", "application/json")
					switch {
					case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config.yaml" && r.URL.Query().Get("raw") == "true":
						w.Header().Set("Content-Type", "application/yaml")
						w.Header().Set("ETag", storedConfigVersion(rawYAML))
						_, _ = w.Write([]byte(rawYAML))
					case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config/api-keys/openai-compatibility":
						w.Header().Set("ETag", storedConfigVersion(rawYAML))
						_, _ = w.Write([]byte(storedJSON))
					case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/config":
						writes++
						_, _ = w.Write([]byte(`{"status":"ok"}`))
					default:
						t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
						w.WriteHeader(http.StatusNotFound)
					}
				}))
				t.Cleanup(server.Close)

				client, err := NewClient(server.URL, "secret", time.Second, false)
				if err != nil {
					t.Fatal(err)
				}
				client.WithConfigBackup(backup)

				entries, err := client.EditableOpenAICompatibility(context.Background())
				if err != nil {
					t.Fatal(err)
				}

				mu.Lock()
				rawYAML = "config-version: 8\n# oai-rev-2 hidden group removed\n"
				storedJSON = `[{"name":"active-relay","base-url":"https://active.test/v1","keys":[{"api-key":"k1","auth_index":"o1"}]}]`
				mu.Unlock()

				entries[0].Disabled = true
				beforePatchCalled := false
				if guarded {
					err = client.UpdateOpenAICompatibilityWithGuard(context.Background(), entries, func(string) error {
						beforePatchCalled = true
						return nil
					})
				} else {
					err = client.UpdateOpenAICompatibility(context.Background(), entries)
				}
				if !errors.Is(err, ErrConfigChanged) {
					t.Fatalf("expected ErrConfigChanged when hidden openai-compat group changed externally, got %v", err)
				}
				if writes != 0 || beforePatchCalled || len(backup.documents) != 0 {
					t.Fatalf("stale write was not stopped before backup/guard/patch: writes=%d beforePatch=%v backups=%d", writes, beforePatchCalled, len(backup.documents))
				}
			})
		}
	})
}

func TestStoredOpenAICompatibilityGroupIgnoresPrecedingHiddenGroups(t *testing.T) {
	t.Parallel()
	stored := `[
		{"name":"hidden-incomplete","keys":[{"api-key":"k0"}]},
		{"name":"active-relay","base-url":"https://active.test/v1","keys":[{"api-key":"k1","auth_index":"a1"}]}
	]`
	entries, err := editableOpenAICompatibilityFromGroups(decodeGroups(t, stored))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "active-relay" {
		t.Fatalf("entries = %+v, want only active-relay", entries)
	}

	got, err := StoredOpenAICompatibilityGroup(entries[0])
	if err != nil {
		t.Fatal(err)
	}
	wantStandalone, err := StoredOpenAICompatibilityGroup(OpenAICompatibility{
		Name:          "active-relay",
		BaseURL:       "https://active.test/v1",
		APIKeyEntries: []APIKeyEntry{{APIKey: "k1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, wantStandalone) {
		t.Fatalf("StoredOpenAICompatibilityGroup included hidden sibling:\n got: %#v\nwant: %#v", got, wantStandalone)
	}

	// Whole-family serialization must still preserve the preceding hidden group.
	change, err := OpenAICompatibilityChange(entries)
	if err != nil {
		t.Fatal(err)
	}
	wantAll := stripAuthIndexesFromGroups(decodeGroups(t, stored))
	if !reflect.DeepEqual(change.Value, wantAll) {
		t.Fatalf("OpenAICompatibilityChange lost preceding hidden group:\n got: %#v\nwant: %#v", change.Value, wantAll)
	}
}

func TestAccountIDRoundTripAndIdentityInvariance(t *testing.T) {
	t.Parallel()

	t.Run("native_family_identity_scopes_ignore_account_id", func(t *testing.T) {
		base := ConfigAPIKey{APIKey: "sk-same", BaseURL: "https://relay.test/v1", Prefix: "team"}
		withAcctA := base
		withAcctA.AccountID = "acct-alpha"
		withAcctAPadded := base
		withAcctAPadded.AccountID = "  acct-alpha  "
		withAcctB := base
		withAcctB.AccountID = "acct-beta"

		for _, fam := range []ConfigKeyFamily{ConfigFamilyClaude, ConfigFamilyCodex, ConfigFamilyGemini, ConfigFamilyVertex, ConfigFamilyInteractions, ConfigFamilyMeta, ConfigFamilyXAI} {
			if gotA, gotB := ConfigKeyIdentityScope(fam, withAcctA), ConfigKeyIdentityScope(fam, withAcctB); gotA != gotB || gotA != ConfigKeyIdentityScope(fam, base) {
				t.Fatalf("%s ConfigKeyIdentityScope changed with account-id: base=%q a=%q b=%q", fam, ConfigKeyIdentityScope(fam, base), gotA, gotB)
			}
			if gotA, gotB := ConfigKeyReadbackScope(fam, withAcctA), ConfigKeyReadbackScope(fam, withAcctB); gotA != gotB || gotA != ConfigKeyReadbackScope(fam, base) {
				t.Fatalf("%s ConfigKeyReadbackScope changed with account-id: base=%q a=%q b=%q", fam, ConfigKeyReadbackScope(fam, base), gotA, gotB)
			}
			if !ConfigKeysCollide(fam, withAcctA, withAcctB) {
				t.Fatalf("%s ConfigKeysCollide returned false for keys differing only in account-id", fam)
			}
			// Member scope trims account-id and keeps distinct account-labeled sibling groups manageable.
			if gotA, gotPadded := ConfigKeyMemberIdentityScope(fam, withAcctA), ConfigKeyMemberIdentityScope(fam, withAcctAPadded); gotA != gotPadded {
				t.Fatalf("%s ConfigKeyMemberIdentityScope did not trim account-id: %q vs %q", fam, gotA, gotPadded)
			}
			if gotA, gotB := ConfigKeyMemberIdentityScope(fam, withAcctA), ConfigKeyMemberIdentityScope(fam, withAcctB); gotA == gotB {
				t.Fatalf("%s ConfigKeyMemberIdentityScope collapsed distinct account-labeled siblings", fam)
			}
		}
	})

	t.Run("native_family_round_trips_per_key_account_id", func(t *testing.T) {
		stored := `[{"name":"team","base-url":"https://relay.test/v1","keys":[{"api-key":"k1","account-id":"acct-one","auth_index":"a1"},{"api-key":"k2","auth_index":"a2"}]}]`
		gateway := &groupsGateway{family: "claude", stored: stored}
		client := newGroupsClient(t, gateway)

		entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyClaude)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 2 || entries[0].AccountID != "acct-one" || entries[1].AccountID != "" {
			t.Fatalf("entries account-ids = [%q, %q], want [\"acct-one\", \"\"]", entries[0].AccountID, entries[1].AccountID)
		}
		entries[1].AccountID = "acct-two"
		if err := client.UpdateConfigAPIKeys(context.Background(), ConfigFamilyClaude, entries); err != nil {
			t.Fatal(err)
		}
		want := decodeGroups(t, `[{"name":"team","base-url":"https://relay.test/v1","keys":[{"api-key":"k1","account-id":"acct-one"},{"api-key":"k2","account-id":"acct-two"}]}]`)
		if !reflect.DeepEqual(gateway.written, want) {
			t.Fatalf("written = %#v\nwant %#v", gateway.written, want)
		}
	})

	t.Run("openai_compatibility_round_trips_provider_default_and_key_override", func(t *testing.T) {
		stored := `[{"name":"relay","base-url":"https://relay.test/v1","account-id":"org-default","keys":[{"api-key":"k1","auth_index":"o1"},{"api-key":"k2","account-id":"org-override","auth_index":"o2"}]}]`
		gateway := &groupsGateway{family: "openai-compatibility", stored: stored}
		client := newGroupsClient(t, gateway)

		entries, err := client.EditableOpenAICompatibility(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].AccountID != "org-default" {
			t.Fatalf("provider account-id = %+v", entries)
		}
		if entries[0].APIKeyEntries[0].AccountID != "" || entries[0].APIKeyEntries[1].AccountID != "org-override" {
			t.Fatalf("key account-ids = %+v", entries[0].APIKeyEntries)
		}
		entries[0].AccountID = "org-renamed"
		entries[0].APIKeyEntries[1].AccountID = ""
		if err := client.UpdateOpenAICompatibility(context.Background(), entries); err != nil {
			t.Fatal(err)
		}
		want := decodeGroups(t, `[{"name":"relay","base-url":"https://relay.test/v1","account-id":"org-renamed","keys":[{"api-key":"k1"},{"api-key":"k2"}]}]`)
		if !reflect.DeepEqual(gateway.written, want) {
			t.Fatalf("written = %#v\nwant %#v", gateway.written, want)
		}
	})
}
