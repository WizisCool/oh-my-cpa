package operations

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/oh-my-cpa/oh-my-cpa/internal/capability"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	appcrypto "github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/warmup"
)

func TestScalarIntegersRejectTruncation(t *testing.T) {
	t.Parallel()
	for _, value := range []float64{1.5, -1, math.NaN(), math.Inf(1), 1e30} {
		if _, err := ValidateScalarValue("request_retry", value); err == nil {
			t.Fatalf("accepted %v", value)
		}
	}
}
func TestRoutingStrategyAcceptsOnlyWhatCPARuns(t *testing.T) {
	t.Parallel()
	for input, want := range map[string]string{"round-robin": "round-robin", "WRR": "weighted-round-robin", "fill-first": "fill-first", " ff ": "fill-first"} {
		got, err := ValidateScalarValue("routing_strategy", input)
		if err != nil || got != want {
			t.Fatalf("%q: got %v %v, want %q", input, got, err, want)
		}
	}
	for _, input := range []string{"least-load", "random", ""} {
		if _, err := ValidateScalarValue("routing_strategy", input); err == nil {
			t.Fatalf("accepted %q, which CPA does not run", input)
		}
	}
}
func TestAnalysisUsesFixedHalfOpenWindow(t *testing.T) {
	t.Parallel()
	ctx := capability.WithAnchor(context.Background(), 1000000000)
	first, err := (UsageInput{}).filter(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second, err := (UsageInput{}).filter(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if first.ToMS != 999999999 || first.ToMS != second.ToMS {
		t.Fatal("analysis drifted")
	}
	boundary, err := (UsageInput{FromMS: 100, ToMS: 101}).filter(ctx)
	if err != nil || boundary.ToMS != 100 {
		t.Fatalf("millisecond window %+v %v", boundary, err)
	}
	if _, err = (UsageInput{FromMS: 200, ToMS: 100}).filter(ctx); err == nil {
		t.Fatal("negative window")
	}
}
func TestUsageInputCarriesPatternAndSearchIntoTheFilter(t *testing.T) {
	t.Parallel()
	ctx := capability.WithAnchor(context.Background(), 1000000000)
	filter, err := (UsageInput{Search: "codex", RegexField: "model", Regex: "^claude-", MinLatency: 5000}).filter(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if filter.Search != "codex" || filter.RegexField != "model" || filter.RegexPattern != "^claude-" ||
		filter.MinLatencyMS == nil || *filter.MinLatencyMS != 5000 {
		t.Fatalf("filter = %+v", filter)
	}
	for name, input := range map[string]UsageInput{
		"pattern without a field": {Regex: "x"},
		"unknown field":           {RegexField: "client_ip", Regex: "x"},
		"not RE2":                 {RegexField: "model", Regex: "(?<=a)b"},
	} {
		if _, err := input.filter(ctx); err == nil || !strings.HasPrefix(err.Error(), "invalid_regex: ") {
			t.Fatalf("%s: want invalid_regex, got %v", name, err)
		}
	}
	if _, err := (UsageInput{MinLatency: -1}).filter(ctx); err == nil {
		t.Fatal("a negative latency bound was accepted")
	}
}
func TestProviderEndpointCannotCarryCredentials(t *testing.T) {
	t.Parallel()
	name := "test"
	for _, address := range []string{"file:///etc/passwd", "https://user:pass@example.org", "https://example.org?api_key=secret", "//example.org"} {
		input := ProviderMutation{Name: &name, BaseURL: &address}
		if input.Validate(true) == nil {
			t.Fatalf("accepted %s", address)
		}
	}
}

func TestOAuthModelAliasCapabilityUsesSharedNormalizationAndRevision(t *testing.T) {
	t.Parallel()
	registry := capability.NewRegistry()
	aliases := map[string][]OAuthModelAlias{}
	revision := "r1"
	service := &Service{
		OAuthModelAliases: func(context.Context) (map[string][]OAuthModelAlias, string, error) { return aliases, revision, nil },
		NormalizeOAuthModelAliases: func(provider string, entries []OAuthModelAlias) (string, []OAuthModelAlias, error) {
			if provider == "unknown provider" {
				return "", nil, errors.New("invalid_parameters")
			}
			return provider, entries, nil
		},
		SetOAuthModelAliases: func(_ context.Context, provider string, entries []OAuthModelAlias, expected string) error {
			if expected != revision {
				return errors.New("resource_conflict")
			}
			aliases = map[string][]OAuthModelAlias{provider: entries}
			revision = "r2"
			return nil
		},
	}
	if err := service.registerCredentialsMutate(registry); err != nil {
		t.Fatal(err)
	}
	definition, err := registry.Lookup("credentials_mutate", capability.Principal{Adapter: "agent", IsAdmin: true})
	if err != nil || definition.Permission != "write" || definition.Risk != "high" || definition.Prepare == nil {
		t.Fatalf("definition: %+v %v", definition, err)
	}
	arguments := json.RawMessage(`{"action":"oauth_set_aliases","provider":"codex","aliases":[{"name":"gpt-5","alias":"fast"}]}`)
	preview, err := definition.Prepare(context.Background(), arguments)
	if err != nil || preview.Target != "codex" || preview.Revision != "r1" {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	if _, err := definition.Execute(context.Background(), arguments, "stale", ""); err == nil || err.Error() != "resource_conflict" {
		t.Fatalf("stale revision accepted: %v", err)
	}
	if _, err := definition.Execute(context.Background(), arguments, preview.Revision, ""); err != nil {
		t.Fatal(err)
	}
	if len(aliases["codex"]) != 1 || aliases["codex"][0].Alias != "fast" {
		t.Fatalf("aliases: %+v", aliases)
	}
}

// The Agent's preview checks the task the console's save would store, so an input the save accepts
// is not refused before it reaches confirmation, and the confirmation names the zone it will run in.
func TestWarmupTaskCapabilityPreviewsWhatTheSaveStores(t *testing.T) {
	t.Parallel()
	cipher, err := appcrypto.New(strings.Repeat("t", 32))
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{
		Cipher: cipher,
		NormalizeWarmupTask: func(input warmup.TaskInput) warmup.TaskInput {
			if input.Trigger.Kind == "daily" && input.Trigger.TimeZone == "" {
				input.Trigger.TimeZone = "Asia/Shanghai"
			}
			return input
		},
	}
	registry := capability.NewRegistry()
	if err := service.registerQuotaMutate(registry); err != nil {
		t.Fatal(err)
	}
	definition, err := registry.Lookup("quota_mutate", capability.Principal{Adapter: "agent", IsAdmin: true})
	if err != nil || definition.Prepare == nil {
		t.Fatalf("definition: %+v %v", definition, err)
	}
	preview, err := definition.Prepare(context.Background(), json.RawMessage(`{"action":"warmup_save","warmup_task":{"name":"","enabled":true,"provider":"claude","auth_index":"exact-claude","account":"","model":"","trigger":{"kind":"daily","time":"08:55"}}}`))
	if err != nil {
		t.Fatalf("a daily task without a zone was refused: %v", err)
	}
	if raw, _ := json.Marshal(preview.Changes); !strings.Contains(string(raw), `"time_zone":"Asia/Shanghai"`) {
		t.Fatalf("preview changes = %s", raw)
	}
	if _, err := definition.Prepare(context.Background(), json.RawMessage(`{"action":"warmup_save","warmup_task":{"name":"","enabled":true,"provider":"claude","auth_index":"exact-claude","account":"","model":"","trigger":{"kind":"daily","time":"08:55","time_zone":"Mars/Olympus"}}}`)); err == nil || err.Error() != "invalid_parameters" {
		t.Fatalf("an unknown zone was accepted: %v", err)
	}
}

func TestOAuthExcludedModelsCapabilityIsConfirmedAndRevisioned(t *testing.T) {
	t.Parallel()
	registry := capability.NewRegistry()
	excluded := map[string][]string{"codex": {"gpt-5-mini"}}
	revision := "r1"
	service := &Service{
		OAuthExcludedModels: func(context.Context) (map[string][]string, string, error) {
			return excluded, revision, nil
		},
		NormalizeOAuthExclusions: func(provider string, rules []string) (string, []string, error) {
			if provider == "" {
				return "", nil, errors.New("invalid")
			}
			return provider, rules, nil
		},
		SetOAuthExcludedModels: func(_ context.Context, provider string, rules []string, expected string) error {
			if expected != revision {
				return errors.New("resource_conflict")
			}
			excluded = map[string][]string{provider: rules}
			revision = "r2"
			return nil
		},
	}
	if err := service.registerInventory(registry); err != nil {
		t.Fatal(err)
	}
	if err := service.registerCredentialsMutate(registry); err != nil {
		t.Fatal(err)
	}
	principal := capability.Principal{Adapter: "agent", IsAdmin: true}
	if definition, err := registry.Lookup("inventory_read", principal); err != nil || definition.Permission != "read" {
		t.Fatalf("list definition: %+v %v", definition, err)
	}
	definition, err := registry.Lookup("credentials_mutate", principal)
	if err != nil || definition.Permission != "write" || definition.Risk != "high" || definition.Prepare == nil {
		t.Fatalf("definition: %+v %v", definition, err)
	}
	arguments := json.RawMessage(`{"action":"oauth_set_exclusions","provider":"codex","models":["gpt-5-*"]}`)
	preview, err := definition.Prepare(context.Background(), arguments)
	if err != nil || preview.Target != "codex" || preview.Revision != "r1" {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	if _, err := definition.Prepare(context.Background(), json.RawMessage(`{"action":"oauth_set_exclusions","provider":"","models":[]}`)); err == nil || err.Error() != "invalid_parameters" {
		t.Fatalf("invalid provider accepted: %v", err)
	}
	if _, err := definition.Execute(context.Background(), arguments, "stale", ""); err == nil || err.Error() != "resource_conflict" {
		t.Fatalf("stale revision accepted: %v", err)
	}
	if _, err := definition.Execute(context.Background(), arguments, preview.Revision, ""); err != nil {
		t.Fatal(err)
	}
	if len(excluded["codex"]) != 1 || excluded["codex"][0] != "gpt-5-*" {
		t.Fatalf("excluded: %+v", excluded)
	}
}

func TestAgentCredentialFieldsRefuseSecretBearingKeys(t *testing.T) {
	t.Parallel()
	registry := capability.NewRegistry()
	service := &Service{NormalizeCredentialFields: func(fields map[string]any) (map[string]any, error) { return fields, nil }}
	if err := service.registerCredentialsMutate(registry); err != nil {
		t.Fatal(err)
	}
	definition, err := registry.Lookup("credentials_mutate", capability.Principal{ID: "administrator", Adapter: "agent", IsAdmin: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"action":"oauth_set_fields","name":"a.json","auth_index":"0","fields":{"headers":{"Authorization":"Bearer secret-value"}}}`,
		`{"action":"oauth_set_fields","name":"a.json","auth_index":"0","fields":{"proxy_url":"http://user:pass@example.org"}}`,
		`{"action":"oauth_set_fields","name":"a.json","auth_index":"0","fields":{}}`,
	} {
		if _, err := definition.Prepare(context.Background(), json.RawMessage(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	if _, err := service.normalizeAgentCredentialFields(map[string]any{"priority": 3, "note": "primary"}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.normalizeAgentCredentialFields(map[string]any{"headers": map[string]any{"Authorization": "Bearer secret-value"}}); err == nil {
		t.Fatal("headers reached the agent-facing allowlist")
	}
}

func TestAgentVertexOpenAPIFieldsPreviewOnlyForVertexServiceAccounts(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/v8/management"+management.MANAGEMENT_V8_PROBE_ENDPOINT {
			_, _ = writer.Write([]byte("8"))
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"files":[{"name":"vertex.json","auth_index":"v","provider":"vertex","type":"vertex"},{"name":"codex.json","auth_index":"c","provider":"codex","type":"codex"}]}`))
	}))
	defer server.Close()
	client, err := management.NewClient(server.URL, "management-key", 5*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{
		Client:                    func(context.Context) (*management.Client, error) { return client, nil },
		NormalizeCredentialFields: func(fields map[string]any) (map[string]any, error) { return fields, nil },
	}
	registry := capability.NewRegistry()
	if err := service.registerCredentialsMutate(registry); err != nil {
		t.Fatal(err)
	}
	definition, err := registry.Lookup("credentials_mutate", capability.Principal{ID: "administrator", Adapter: "agent", IsAdmin: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := definition.Prepare(context.Background(), json.RawMessage(`{"action":"oauth_set_fields","name":"vertex.json","auth_index":"v","fields":{"openapi":true,"openapi_location":"global","openapi_models":["meta/llama-3.3-70b-instruct-maas"]}}`)); err != nil {
		t.Fatalf("vertex overrides refused: %v", err)
	}
	if _, err := definition.Prepare(context.Background(), json.RawMessage(`{"action":"oauth_set_fields","name":"codex.json","auth_index":"c","fields":{"openapi":true}}`)); err == nil || !strings.Contains(err.Error(), "invalid_parameters") {
		t.Fatalf("codex override preview = %v, want invalid_parameters", err)
	}
}
