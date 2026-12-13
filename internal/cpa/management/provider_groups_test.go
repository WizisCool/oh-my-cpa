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
// route and CPA's runtime list for it on the v0 route, and records what a
// write sends back.
type groupsGateway struct {
	mu      sync.Mutex
	family  string
	stored  string
	runtime string
	written []map[string]any
	removed bool
}

func (g *groupsGateway) handler() http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		writer.Header().Set("Content-Type", "application/json")
		switch {
		case request.Method == http.MethodGet && request.URL.Path == "/v0/management/config.yaml":
			_, _ = writer.Write([]byte("config-version: 8\n"))
		case request.Method == http.MethodGet && request.URL.Path == "/v0/management/"+g.runtimeEndpoint():
			_, _ = writer.Write([]byte(g.runtime))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/config/api-keys/"+g.family:
			if g.stored == "" {
				writer.WriteHeader(http.StatusNotFound)
				_, _ = writer.Write([]byte(`{"error":"not_found"}`))
				return
			}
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

func (g *groupsGateway) runtimeEndpoint() string {
	if g.family == "openai-compatibility" {
		return g.family
	}
	return g.family + "-api-key"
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
		  "models":[{"name":"m","alias":"a","input-modalities":["text","image"]}],"keys":[{"api-key":"o1","connection-pool":{}},{"api-key":"o2","connection-pool":{"enabled":null,"idle-conn-timeout":null,"max-idle-conns-per-host":null}}]}]`,
		runtime: `{"openai-compatibility":[{"name":"relay","base-url":"https://r.test","request-retry":0,"support-prompt-cache-key":true,"connection-pool":{"enabled":true,"idle-conn-timeout":"300s"},
		  "models":[{"name":"m","alias":"a","input-modalities":["text","image"]}],"api-key-entries":[{"api-key":"o1","auth-index":"x1"},{"api-key":"o2","auth-index":"x2"}]}]}`,
	}
	client := newGroupsClient(t, gateway)
	entries, err := client.EditableOpenAICompatibility(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if entries[0].APIKeyEntries[0].AuthIndex != "x1" {
		t.Fatalf("key auth index = %q", entries[0].APIKeyEntries[0].AuthIndex)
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

func TestEditableOpenAICompatibilityVerifiesIdentityOnCaseFoldFallback(t *testing.T) {
	t.Parallel()
	gateway := &groupsGateway{
		family: "openai-compatibility",
		stored: `[
			{"name":"FOO","base-url":"https://right.test/Tenant","keys":[{"api-key":"right-key"}]},
			{"name":"Foo","base-url":"https://RIGHT.test/tenant/","keys":[{"api-key":"right-key"}],"request-retry":2}
		]`,
		runtime: `{"openai-compatibility":[{"name":"foo","base-url":"https://right.test/tenant","api-key-entries":[{"api-key":"right-key","auth-index":"idx-right"}]}]}`,
	}
	client := newGroupsClient(t, gateway)
	entries, err := client.EditableOpenAICompatibility(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].RequestRetry == nil || *entries[0].RequestRetry != 2 {
		t.Fatalf("selected wrong stored group on case-fold fallback (path casing ignored): %#v", entries)
	}
	if entries[0].APIKeyEntries[0].AuthIndex != "idx-right" {
		t.Fatalf("auth index = %q, want idx-right", entries[0].APIKeyEntries[0].AuthIndex)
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
	// The file states no endpoint; the runtime reports the family default, and
	// the edit form sends back what it showed.
	gateway := &groupsGateway{
		family:  "claude",
		stored:  `[{"name":"team","priority":3,"keys":[{"api-key":"k1"},{"api-key":"k2"}]}]`,
		runtime: `{"claude-api-key":[{"api-key":"k1","base-url":"https://api.default.test","priority":3,"auth-index":"i1"},{"api-key":"k2","base-url":"https://api.default.test","priority":3,"auth-index":"i2"}]}`,
	}
	client := newGroupsClient(t, gateway)
	entries, err := client.EditableConfigAPIKeys(context.Background(), ConfigFamilyClaude)
	if err != nil {
		t.Fatal(err)
	}
	if view := entries[1].ProviderRuntimeView(); view.BaseURL != "https://api.default.test" || view.AuthIndex != "i2" {
		t.Fatalf("provider read lost runtime-normalized identity or URL: %+v", view)
	}
	weight := 5
	entries[1].BaseURL = entries[1].SubmittedBaseURL("https://api.default.test")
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
	if keys := groupKeys(gateway.written[0]); keys[1]["weight"] != float64(5) {
		t.Fatalf("keys = %#v, want the edited weight", keys)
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
		case request.Method == http.MethodGet && request.URL.Path == "/v0/management/config.yaml":
			_, _ = writer.Write([]byte("config-version: 8\napi-keys:\n  gemini:\n    - name: g\n      keys:\n        - api-key: stored-gemini-secret\n"))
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
	gateway := &groupsGateway{family: "codex", stored: stored, runtime: `{"codex-api-key":[{"api-key":"one","base-url":"https://relay.test"},{"api-key":"two","base-url":"https://relay.test"},{"api-key":"three","base-url":"https://relay.test"},{"api-key":"four","base-url":"https://relay.test"},{"api-key":"five","base-url":"https://relay.test"}]}`}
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
				var runtime []map[string]any
				for _, key := range groupKeys(stored[0]) {
					runtime = append(runtime, map[string]any{"api-key": key["api-key"], "base-url": "https://relay.test"})
				}
				storedJSON, _ := json.Marshal(stored)
				runtimeJSON, _ := json.Marshal(map[string]any{"codex-api-key": runtime})
				gateway := &groupsGateway{family: "codex", stored: string(storedJSON), runtime: string(runtimeJSON)}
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
			stored := `[{"name":"vertex-relay","base-url":"https://relay.test/v1","allow-vertex-signatures":true,"keys":[{"api-key":"k1"},{"api-key":"k2"},{"api-key":"k3","allow-vertex-signatures":false}]}]`
			runtime := fmt.Sprintf(`{"%s":[{"api-key":"k1","auth-index":"a1","base-url":"https://relay.test/v1","allow-vertex-signatures":true},{"api-key":"k2","auth-index":"a2","base-url":"https://relay.test/v1","allow-vertex-signatures":true},{"api-key":"k3","auth-index":"a3","base-url":"https://relay.test/v1"}]}`, family.ConfigSection())
			gateway := &groupsGateway{family: string(family), stored: stored, runtime: runtime}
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
		stored := `[{"name":"relay","base-url":"https://relay.test/v1","allow-vertex-signatures":false,"keys":[{"api-key":"k1","allow-vertex-signatures":false},{"api-key":"k2"}]}]`
		runtime := `{"gemini-api-key":[{"api-key":"k1","auth-index":"a1","base-url":"https://relay.test/v1"},{"api-key":"k2","auth-index":"a2","base-url":"https://relay.test/v1"}]}`
		gateway := &groupsGateway{family: "gemini", stored: stored, runtime: runtime}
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
		stored := `[{"name":"relay","base-url":"https://relay.test/v1","allow-vertex-signatures":false,"keys":[{"api-key":"k1"},{"api-key":"k2"}]}]`
		runtime := `{"gemini-api-key":[{"api-key":"k1","auth-index":"a1","base-url":"https://relay.test/v1"},{"api-key":"k2","auth-index":"a2","base-url":"https://relay.test/v1"}]}`
		gateway := &groupsGateway{family: "gemini", stored: stored, runtime: runtime}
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
		stored := `[{"name":"vertex-stream","base-url":"https://vertex.test/v1","stream-function-call-arguments":true,"keys":[{"api-key":"k1"},{"api-key":"k2"},{"api-key":"k3","stream-function-call-arguments":false}]}]`
		runtime := `{"vertex-api-key":[{"api-key":"k1","auth-index":"a1","base-url":"https://vertex.test/v1","stream-function-call-arguments":true},{"api-key":"k2","auth-index":"a2","base-url":"https://vertex.test/v1","stream-function-call-arguments":true},{"api-key":"k3","auth-index":"a3","base-url":"https://vertex.test/v1"}]}`
		gateway := &groupsGateway{family: string(ConfigFamilyVertex), stored: stored, runtime: runtime}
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
		stored := `[{"name":"vertex-stream","base-url":"https://vertex.test/v1","stream-function-call-arguments":false,"keys":[{"api-key":"k1","stream-function-call-arguments":false},{"api-key":"k2"}]}]`
		runtime := `{"vertex-api-key":[{"api-key":"k1","auth-index":"a1","base-url":"https://vertex.test/v1"},{"api-key":"k2","auth-index":"a2","base-url":"https://vertex.test/v1"}]}`
		gateway := &groupsGateway{family: string(ConfigFamilyVertex), stored: stored, runtime: runtime}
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
		stored := `[{"name":"vertex-stream","base-url":"https://vertex.test/v1","stream-function-call-arguments":false,"keys":[{"api-key":"k1"},{"api-key":"k2"}]}]`
		runtime := `{"vertex-api-key":[{"api-key":"k1","auth-index":"a1","base-url":"https://vertex.test/v1"},{"api-key":"k2","auth-index":"a2","base-url":"https://vertex.test/v1"}]}`
		gateway := &groupsGateway{family: string(ConfigFamilyVertex), stored: stored, runtime: runtime}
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
		stored := `[{"name":"vertex-stream","base-url":"https://vertex.test/v1","stream-function-call-arguments":true,"keys":[{"api-key":"k1","stream-function-call-arguments":false},{"api-key":"k2"}]}]`
		runtime := `{"vertex-api-key":[{"api-key":"k1","auth-index":"a1","base-url":"https://vertex.test/v1"},{"api-key":"k2","auth-index":"a2","base-url":"https://vertex.test/v1","stream-function-call-arguments":true}]}`
		gateway := &groupsGateway{family: string(ConfigFamilyVertex), stored: stored, runtime: runtime}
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
		stored := `[{"name":"team","base-url":"https://relay.test/v1","keys":[{"api-key":"k1"},{"api-key":"k2"}]},{"name":"solo","base-url":"https://solo.test/v1","keys":[{"api-key":"k3"}]}]`
		runtime := `{"codex-api-key":[{"api-key":"k1","auth-index":"a1","base-url":"https://relay.test/v1"},{"api-key":"k2","auth-index":"a2","base-url":"https://relay.test/v1"},{"api-key":"k3","auth-index":"a3","base-url":"https://solo.test/v1"}]}`
		gateway := &groupsGateway{family: "codex", stored: stored, runtime: runtime}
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

	t.Run("openai_compat_duplicate_keys_keep_distinct_runtime_auth_indexes_in_order", func(t *testing.T) {
		provider := OpenAICompatibility{
			Name: "dup",
			APIKeyEntries: []APIKeyEntry{
				{APIKey: "same-key"},
				{APIKey: "same-key"},
			},
		}
		runtime := OpenAICompatibility{
			Name: "dup",
			APIKeyEntries: []APIKeyEntry{
				{APIKey: "same-key", AuthIndex: "auth-first"},
				{APIKey: "same-key", AuthIndex: "auth-second"},
			},
		}
		attachOpenAICompatRuntimeAuthIndexes(&provider, runtime)
		if provider.APIKeyEntries[0].AuthIndex != "auth-first" || provider.APIKeyEntries[1].AuthIndex != "auth-second" {
			t.Fatalf("duplicate key auth indexes collided: %#v", provider.APIKeyEntries)
		}
	})

	t.Run("twin_check_compares_resolved_endpoints_not_implicit_wildcard", func(t *testing.T) {
		// Group 0 uses implicit Gemini default endpoint; group 1 uses same key on an explicit relay URL.
		stored := `[{"name":"official","keys":[{"api-key":"shared-gem-key"}]},{"name":"relay","base-url":"https://relay.test/v1","keys":[{"api-key":"shared-gem-key"}]}]`
		runtime := `{"gemini-api-key":[{"api-key":"shared-gem-key","auth-index":"g-off","base-url":"https://generativelanguage.googleapis.com"},{"api-key":"shared-gem-key","auth-index":"g-rel","base-url":"https://relay.test/v1"}]}`
		gateway := &groupsGateway{family: "gemini", stored: stored, runtime: runtime}
		client := newGroupsClient(t, gateway)

		err := client.MutateConfigKeyGroup(context.Background(), ConfigFamilyGemini, 0, func(_ []ConfigAPIKey, group StoredConfigKeyGroup, _ []ConfigAPIKey, _ *ConfigAPIKey, _ string) (*StoredConfigKeyGroup, error) {
			group.RawGroup["prefix"] = "official"
			return &group, nil
		})
		if err != nil {
			t.Fatalf("implicit default group falsely blocked by explicit relay group: %v", err)
		}

		// True same-endpoint twin (explicit default URL matching implicit default) must still be refused.
		storedTwin := `[{"name":"official","keys":[{"api-key":"shared-gem-key"}]},{"name":"official-dup","base-url":"https://generativelanguage.googleapis.com/","keys":[{"api-key":"shared-gem-key"}]}]`
		runtimeTwin := `{"gemini-api-key":[{"api-key":"shared-gem-key","auth-index":"g-off","base-url":"https://generativelanguage.googleapis.com"}]}`
		twinGateway := &groupsGateway{family: "gemini", stored: storedTwin, runtime: runtimeTwin}
		twinClient := newGroupsClient(t, twinGateway)

		err = twinClient.MutateConfigKeyGroup(context.Background(), ConfigFamilyGemini, 0, func(_ []ConfigAPIKey, group StoredConfigKeyGroup, _ []ConfigAPIKey, _ *ConfigAPIKey, _ string) (*StoredConfigKeyGroup, error) {
			return &group, nil
		})
		if !errors.Is(err, ErrProviderSourceConflict) {
			t.Fatalf("true same-endpoint twin err = %v, want ErrProviderSourceConflict", err)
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
		stored := `[{"name":"azure","base-url":"https://azure.test/v1","disable-image-generation":"chat","keys":[{"api-key":"k1"},{"api-key":"k2","disable-image-generation":null},{"api-key":"k3","disable-image-generation":false}]}]`
		runtime := `{"codex-api-key":[{"api-key":"k1","auth-index":"a1","base-url":"https://azure.test/v1","disable-image-generation":"chat"},{"api-key":"k2","auth-index":"a2","base-url":"https://azure.test/v1","disable-image-generation":"chat"},{"api-key":"k3","auth-index":"a3","base-url":"https://azure.test/v1","disable-image-generation":false}]}`
		gateway := &groupsGateway{family: "codex", stored: stored, runtime: runtime}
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
		stored := `[{"name":"enabled-group","base-url":"https://codex.test/v1","disable-image-generation":false,"keys":[{"api-key":"k1"},{"api-key":"k2"}]}]`
		runtime := `{"codex-api-key":[{"api-key":"k1","auth-index":"a1","base-url":"https://codex.test/v1","disable-image-generation":false},{"api-key":"k2","auth-index":"a2","base-url":"https://codex.test/v1","disable-image-generation":false}]}`
		gateway := &groupsGateway{family: "codex", stored: stored, runtime: runtime}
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
		`{"api-key":"k-false","cloak":{"mode":"auto","caller-system-as-reminder":false}},` +
		`{"api-key":"k-true","cloak":{"mode":"always","caller-system-as-reminder":true}},` +
		`{"api-key":"k-inherit","cloak":{"mode":"auto"}},` +
		`{"api-key":"k-none"}` +
		`]}]`
	runtime := `{"claude-api-key":[` +
		`{"api-key":"k-false","auth-index":"a1","base-url":"https://api.anthropic.com"},` +
		`{"api-key":"k-true","auth-index":"a2","base-url":"https://api.anthropic.com"},` +
		`{"api-key":"k-inherit","auth-index":"a3","base-url":"https://api.anthropic.com"},` +
		`{"api-key":"k-none","auth-index":"a4","base-url":"https://api.anthropic.com"}` +
		`]}`
	gateway := &groupsGateway{family: "claude", stored: stored, runtime: runtime}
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
	wantAfterUnrelated := decodeGroups(t, stored)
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
	stored := `[{"name":"codex-ws","base-url":"https://codex.test/v1","keys":[{"api-key":"k1","websockets":true,"http-to-websockets":true},{"api-key":"k2"}]}]`
	runtime := `{"codex-api-key":[{"api-key":"k1","auth-index":"a1","base-url":"https://codex.test/v1","websockets":true,"http-to-websockets":true},{"api-key":"k2","auth-index":"a2","base-url":"https://codex.test/v1"}]}`
	gateway := &groupsGateway{family: string(ConfigFamilyCodex), stored: stored, runtime: runtime}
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
		stored := `[{"name":"codex-ws","base-url":"https://codex.test/v1","keys":[{"api-key":"k1","http-to-websockets":false},{"api-key":"k2"}]}]`
		runtime := `{"codex-api-key":[{"api-key":"k1","auth-index":"a1","base-url":"https://codex.test/v1"},{"api-key":"k2","auth-index":"a2","base-url":"https://codex.test/v1"}]}`
		gateway := &groupsGateway{family: string(ConfigFamilyCodex), stored: stored, runtime: runtime}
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
		stored := `[{"name":"codex-ws","base-url":"https://codex.test/v1","keys":[{"api-key":"k1","http-to-websockets":false},{"api-key":"k2"}]}]`
		runtime := `{"codex-api-key":[{"api-key":"k1","auth-index":"a1","base-url":"https://codex.test/v1"},{"api-key":"k2","auth-index":"a2","base-url":"https://codex.test/v1"}]}`
		gateway := &groupsGateway{family: string(ConfigFamilyCodex), stored: stored, runtime: runtime}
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
