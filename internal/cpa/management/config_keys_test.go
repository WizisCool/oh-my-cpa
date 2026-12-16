package management

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestEditableConfigAPIKeysReadsEachV8FamilySection(t *testing.T) {
	t.Parallel()
	server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v8/management/config/api-keys/meta":
			_, _ = writer.Write([]byte(`[{"name":"meta-1","base-url":"https://api.meta.ai/v1","keys":[{"api-key":"meta-key","auth_index":"m1"}]}]`))
		case "/v8/management/config/api-keys/claude":
			_, _ = writer.Write([]byte(`null`))
		case "/v8/management/config/api-keys/gemini":
			_, _ = writer.Write([]byte(`[]`))
		case "/v8/management/config/api-keys/codex":
			// CPA v8 reports an unset family as 404 {"error":"not_found"}; that is
			// not an error and normalizes to an empty slice.
			writer.WriteHeader(http.StatusNotFound)
			_, _ = writer.Write([]byte(`{"error":"not_found"}`))
		default:
			writer.WriteHeader(http.StatusNotFound)
			_, _ = writer.Write([]byte(`{"error":"unknown_route"}`))
		}
	}))
	defer server.Close()

	client, err := NewClient(server.URL, "management-secret", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	entries, err := client.EditableConfigAPIKeys(ctx, ConfigFamilyMeta)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].APIKey != "meta-key" || entries[0].AuthIndex != "m1" {
		t.Fatalf("meta entries = %#v", entries)
	}
	// Ensure injected auth_index never leaks into unmodelled extras on round-trip.
	encoded, err := json.Marshal(entries[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), `"auth_index"`) {
		t.Fatalf("auth_index leaked into ConfigAPIKey wire extras: %s", encoded)
	}

	// Null, empty array, and v8 not_found all normalize to an empty non-nil slice.
	for _, family := range []ConfigKeyFamily{ConfigFamilyClaude, ConfigFamilyGemini, ConfigFamilyCodex} {
		entries, err := client.EditableConfigAPIKeys(ctx, family)
		if err != nil {
			t.Fatalf("%s: %v", family, err)
		}
		if entries == nil || len(entries) != 0 {
			t.Fatalf("%s entries = %#v, want an empty list", family, entries)
		}
	}

	if family := ConfigFamilyMeta.ConfigSection(); family != "meta-api-key" {
		t.Fatalf("meta section = %q", family)
	}
}

func TestEditableConfigAPIKeysReportsAMissingFamilyAsAMissingCapability(t *testing.T) {
	t.Parallel()
	server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		// A plain 404 (not CPA's {"error":"not_found"} unset-path marker) indicates
		// a missing endpoint/capability rather than an empty configured family.
		writer.WriteHeader(http.StatusNotFound)
		_, _ = writer.Write([]byte(`{"error":"route missing"}`))
	}))
	defer server.Close()

	client, err := NewClient(server.URL, "management-secret", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.EditableConfigAPIKeys(context.Background(), ConfigFamilyMeta)
	if err == nil {
		t.Fatal("expected an error for a missing family")
	}
	if !IsMissingCapability(err) {
		t.Fatalf("expected a missing-capability error, got %v", err)
	}

	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("expected an HTTPError, got %T", err)
	}
	if httpErr.Body == "" || strings.Contains(httpErr.Body, "management-secret") {
		t.Fatalf("error body must be kept but never contain the key: %q", httpErr.Body)
	}

	// A real gateway failure is not a missing capability.
	if IsMissingCapability(errors.New("connection refused")) {
		t.Fatal("a transport failure must not be reported as a missing capability")
	}
}

func TestOAuthAuthURLSendsTheLoopbackFlagOnlyWhereItApplies(t *testing.T) {
	t.Parallel()
	for _, proxyURL := range []string{"", "https://proxy.example.test"} {
		t.Run(proxyURL, func(t *testing.T) {
			queries := map[string]bool{}
			server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.URL.Path != "/v8/management/oauth/auth-url" {
					t.Error("login must use the shared v8 endpoint")
				}
				provider := request.URL.Query().Get("provider")
				isWebUI := request.URL.Query().Get("is_webui") == "true"
				if proxyURL != "" {
					var body struct {
						Provider string `json:"provider"`
						ProxyURL string `json:"proxy_url"`
						IsWebUI  bool   `json:"is_webui"`
					}
					if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if request.Method != http.MethodPost || request.URL.RawQuery != "" || body.ProxyURL != proxyURL {
						t.Error("proxy must be POST JSON only")
					}
					provider, isWebUI = body.Provider, body.IsWebUI
				} else if request.Method != http.MethodGet {
					t.Error("omission must retain GET")
				}
				queries[provider] = isWebUI
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{"status":"ok","url":"https://auth.example.test/authorize","state":"st-1"}`))
			}))
			defer server.Close()
			client, err := NewClient(server.URL, "management-secret", time.Second, false)
			if err != nil {
				t.Fatal(err)
			}
			for _, provider := range []string{"codex", "anthropic", "antigravity", "xai", "devin", "kimi", "kimi-ai", "meta", "copilot", "google-ultra", "some-plugin"} {
				if _, err := client.OAuthAuthURL(context.Background(), provider, OAuthStartOptions{ProxyURL: proxyURL}); err != nil {
					t.Fatalf("%s: %v", provider, err)
				}
			}
			actual, _ := json.Marshal(queries)
			const expected = `{"antigravity":true,"claude":true,"codex":true,"copilot":false,"devin":true,"google-ultra":true,"kimi":false,"kimi-ai":false,"meta":false,"some-plugin":false,"xai":true}`
			if string(actual) != expected {
				t.Fatalf("provider/loopback mapping = %s, want %s", actual, expected)
			}
		})
	}
}

func TestOAuthProviderRegistryFlagsMatchTheConsoleFlow(t *testing.T) {
	t.Parallel()
	byID := map[string]OAuthProvider{}
	for _, provider := range OAuthProviders {
		byID[provider.ID] = provider
	}
	for _, id := range []string{"kimi", "kimi-ai", "codex", "anthropic", "antigravity", "xai", "devin", "meta", "copilot", "google-ultra"} {
		if _, ok := byID[id]; !ok {
			t.Fatalf("provider %s is missing from the registry", id)
		}
	}
	if byID["devin"].Flow != OAuthFlowRedirect {
		t.Fatalf("devin flow = %q, want redirect", byID["devin"].Flow)
	}
	if !byID["devin"].UsesLoopbackCallback {
		t.Fatal("devin's redirect lands on CPA's own callback route and needs the forwarder")
	}
	if byID["google-ultra"].Flow != OAuthFlowRedirect {
		t.Fatalf("google-ultra flow = %q, want redirect", byID["google-ultra"].Flow)
	}
	if !byID["google-ultra"].UsesLoopbackCallback {
		t.Fatal("google-ultra's redirect lands on CPA's loopback forwarder and needs is_webui=true")
	}
	if byID["meta"].Flow != OAuthFlowDevice || byID["kimi"].Flow != OAuthFlowDevice || byID["copilot"].Flow != OAuthFlowDevice {
		t.Fatal("device-code providers must be declared as device flows")
	}
	if byID["meta"].UsesLoopbackCallback || byID["kimi"].UsesLoopbackCallback || byID["copilot"].UsesLoopbackCallback {
		t.Fatal("a device flow must not request the loopback callback")
	}
	// Plugin providers are not in the registry; the lookup has to say so rather
	// than inventing flags for them.
	if _, ok := LookupOAuthProvider("some-plugin"); ok {
		t.Fatal("an unknown provider must not resolve")
	}
}

func TestConfigAPIKeyRoundTripKeepsUnmodelledFields(t *testing.T) {
	t.Parallel()
	raw := `{"api-key":"k","base-url":"https://api.x.ai/v1","prefix":"old","websockets":true,"request-retry":2,"cloak":{"mode":"auto"}}`
	var entry ConfigAPIKey
	if err := json.Unmarshal([]byte(raw), &entry); err != nil {
		t.Fatal(err)
	}
	if entry.APIKey != "k" || entry.Prefix != "old" {
		t.Fatalf("modelled fields = %#v", entry)
	}

	// Clearing a modelled field must not let the stored copy of it come back.
	entry.Prefix = ""
	entry.APIKey = "k2"
	encoded, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["api-key"] != "k2" || decoded["websockets"] != true || decoded["request-retry"] != float64(2) {
		t.Fatalf("encoded entry = %s", encoded)
	}
	if cloak, _ := decoded["cloak"].(map[string]any); cloak["mode"] != "auto" {
		t.Fatalf("nested unmodelled field lost: %s", encoded)
	}
	if _, hasPrefix := decoded["prefix"]; hasPrefix {
		t.Fatalf("a cleared prefix came back: %s", encoded)
	}

	// An entry built in code, with nothing to replay, encodes as before.
	plain, err := json.Marshal(ConfigAPIKey{APIKey: "fresh"})
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) != `{"api-key":"fresh"}` {
		t.Fatalf("plain entry = %s", plain)
	}
}

func TestConfigKeyFamiliesCoverEveryCPAList(t *testing.T) {
	t.Parallel()
	sections := map[string]bool{}
	for _, family := range ConfigKeyFamilies {
		sections[family.ConfigSection()] = true
	}
	for _, section := range []string{"codex-api-key", "claude-api-key", "gemini-api-key", "meta-api-key", "xai-api-key", "vertex-api-key", "interactions-api-key"} {
		if !sections[section] {
			t.Fatalf("ConfigKeyFamilies is missing %s", section)
		}
	}
}

func TestOAuthProxyResponseBoundary(t *testing.T) {
	t.Parallel()
	const proxyURL = "http://a:https@proxy.example.test:8080"
	for _, scenario := range []struct {
		name, authURL string
		status        int
	}{
		{"authorization", "https://auth.example.test/authorize", 200},
		{"proxy_url", proxyURL, 200},
		{"userinfo", "https://a:https@auth.example.test/authorize", 200},
		{"encoded", "https://auth.example.test/?route=http%3A%2F%2Fa%3Ahttps%40proxy.example.test%3A8080", 200},
		{"rejection", proxyURL, 400},
		{"missing", proxyURL, 404},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			server := newV8Server(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				writer.WriteHeader(scenario.status)
				_ = json.NewEncoder(writer).Encode(OAuthAuthURLResponse{URL: scenario.authURL, State: "state-a"})
			}))
			defer server.Close()
			client, err := NewClient(server.URL, "management-secret", time.Second, false)
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.OAuthAuthURL(context.Background(), "codex", OAuthStartOptions{ProxyURL: proxyURL})
			if (err != nil) != (scenario.name != "authorization") {
				t.Fatalf("response boundary error = %v", err)
			}
			if err != nil && strings.Contains(err.Error(), proxyURL) {
				t.Fatal("adapter errors must not retain reflected proxy input")
			}
		})
	}
}
