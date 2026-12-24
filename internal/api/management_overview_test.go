package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/auth"
	"github.com/oh-my-cpa/oh-my-cpa/internal/config"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/domain"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

func TestManagementOverviewRequiresAuthentication(t *testing.T) {
	t.Parallel()
	handler := testHandler(t, "/omc")
	server := httptest.NewServer(handler.Router())
	defer server.Close()
	response, err := http.Get(server.URL + "/omc/api/v1/management/overview")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", response.StatusCode)
	}
}

func TestManagementOverviewUnconfiguredReportsNullCounts(t *testing.T) {
	t.Parallel()
	handler := testHandler(t, "/omc")
	server := httptest.NewServer(handler.Router())
	defer server.Close()
	client := signedInClient(t, server.URL+"/omc/api/auth/login", "management-secret")
	response, err := client.Get(server.URL + "/omc/api/v1/management/overview")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", response.StatusCode)
	}
	if response.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("unconfigured overview cache-control = %q", response.Header.Get("Cache-Control"))
	}
	var payload managementOverviewResponse
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if payload.Status != "unconfigured" || payload.CPAConnected {
		t.Fatalf("payload = %#v", payload)
	}
	if payload.Counts.Credentials != nil || payload.Counts.ProviderKeys != nil || payload.Counts.ManagementKeys != nil || payload.Counts.Models != nil {
		t.Fatalf("unconfigured counts must be null, not zero: %#v", payload.Counts)
	}
	if payload.Credentials != nil {
		t.Fatalf("unconfigured credential health must be unknown, not empty: %#v", payload.Credentials)
	}
	if payload.Traffic != nil {
		t.Fatalf("unconfigured traffic must be null: %#v", payload.Traffic)
	}
	if len(payload.Providers) != 0 || payload.Providers == nil {
		t.Fatalf("unconfigured providers = %#v", payload.Providers)
	}
	if len(payload.PartialErrors) == 0 {
		t.Fatal("unconfigured overview must explain the missing instance")
	}
}

func TestManagementOverviewAggregatesWithoutSecrets(t *testing.T) {
	t.Parallel()
	const managementKey = "management-secret"
	const apiKey = "provider-secret"
	cpaServer := newFakeCPA(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer "+managementKey {
			t.Fatalf("authorization = %q", request.Header.Get("Authorization"))
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("X-CPA-Version", "7.1.2")
		switch request.URL.Path {
		case "/v8/management/config":
			_, _ = writer.Write([]byte(`{"access":{"api-keys":["management-client"]},"api-keys":{"codex":[{"name":"codex-1","keys":[{"api-key":"` + apiKey + `"}]}],"openai-compatibility":[{"name":"relay","keys":[{"api-key":"other-secret"},{"api-key":"third-secret"}]}]}}`))
		case "/v8/management/credentials":
			_, _ = writer.Write([]byte(`{"files":[{"id":"auth-1","auth_index":"a1","type":"gemini","provider":"gemini","status":"ok","success":100,"failed":40,"recent_requests":[{"time":"now","success":4,"failed":1}],"account_type":"oauth","email":"owner@example.test"},{"id":"auth-2","auth_index":"a2","type":"codex","provider":"codex","status":"ok","disabled":true,"account_type":"oauth"}]}`))
		case "/v8/management/observability/usage/api-keys":
			_, _ = writer.Write([]byte(`{"codex":{"https://provider.test|` + apiKey + `":{"success":2,"failed":0,"recent_requests":[{"time":"now","success":2,"failed":0}]}}}`))
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer cpaServer.Close()

	db, err := repository.Open(context.Background(), apiMemoryDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := repository.New(db)
	cipher, err := crypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, nonce, err := cipher.Encrypt([]byte(managementKey))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := repo.UpsertInstance(context.Background(), domain.CPAInstance{
		ID: "default", Name: "Test CPA", BaseURL: cpaServer.URL, UsageAddr: "",
		ManagementKeyCiphertext: ciphertext, ManagementKeyNonce: nonce,
		Status: "unknown", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	authManager, err := auth.New("management-secret", "/omc", "")
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(config.Config{BasePath: "/omc", Version: "test-version", RequestTimeout: time.Second}, repo, cipher, nil, authManager)
	server := httptest.NewServer(handler.Router())
	defer server.Close()
	client := signedInClient(t, server.URL+"/omc/api/auth/login", "management-secret")
	response, err := client.Get(server.URL + "/omc/api/v1/management/overview")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("overview status = %d", response.StatusCode)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	var payload managementOverviewResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Status != "connected" || !payload.CPAConnected {
		t.Fatalf("connection status = %#v", payload)
	}
	if payload.CPAVersion != "7.1.2" {
		t.Fatalf("cpa_version = %q, want the X-CPA-Version header value", payload.CPAVersion)
	}
	if payload.CPAInstanceID != "default" || payload.CPAInstance != "Test CPA" || payload.CPABaseURL != cpaServer.URL {
		t.Fatalf("instance projection = %#v", payload)
	}
	if payload.OMCVersion != "test-version" {
		t.Fatalf("omc_version = %q", payload.OMCVersion)
	}
	if response.Header.Get("Cache-Control") != "private, no-cache" || response.Header.Get("ETag") == "" {
		t.Fatalf("connected overview cache-control = %q etag = %q, want private, no-cache with ETag", response.Header.Get("Cache-Control"), response.Header.Get("ETag"))
	}
	if payload.Counts.ManagementKeys == nil || *payload.Counts.ManagementKeys != 1 {
		t.Fatalf("management key count = %#v", payload.Counts.ManagementKeys)
	}
	if payload.Counts.ProviderKeys == nil || *payload.Counts.ProviderKeys != 2 {
		t.Fatalf("provider key count = %#v", payload.Counts.ProviderKeys)
	}
	if payload.Counts.Credentials == nil || *payload.Counts.Credentials != 2 {
		t.Fatalf("credential count = %#v", payload.Counts.Credentials)
	}
	// The per-type disabled tally is asserted on the wire rather than only through
	// the handler's own struct: a surface reads the JSON key, so the key is what
	// has to be right.
	var wireOverview struct {
		Credentials *struct {
			Total    int `json:"total"`
			Active   int `json:"active"`
			Disabled int `json:"disabled"`
			ByType   []struct {
				Type     string `json:"type"`
				Count    int    `json:"count"`
				Disabled int    `json:"disabled"`
			} `json:"by_type"`
		} `json:"credentials"`
	}
	if err := json.Unmarshal(body, &wireOverview); err != nil {
		t.Fatal(err)
	}
	if wireOverview.Credentials == nil {
		t.Fatalf("wire credentials = %#v", wireOverview.Credentials)
	}
	if wireOverview.Credentials.Total != 2 || wireOverview.Credentials.Active != 1 || wireOverview.Credentials.Disabled != 1 {
		t.Fatalf("wire credential health = %#v", wireOverview.Credentials)
	}
	if len(wireOverview.Credentials.ByType) != 2 {
		t.Fatalf("wire by_type = %#v", wireOverview.Credentials)
	}
	countByType := map[string]int{}
	disabledByType := map[string]int{}
	for _, entry := range wireOverview.Credentials.ByType {
		countByType[entry.Type] = entry.Count
		disabledByType[entry.Type] = entry.Disabled
	}
	if countByType["gemini"] != 1 || disabledByType["gemini"] != 0 {
		t.Fatalf("gemini wire tally = %d of %d disabled", disabledByType["gemini"], countByType["gemini"])
	}
	if countByType["codex"] != 1 || disabledByType["codex"] != 1 {
		t.Fatalf("codex wire tally = %d of %d disabled", disabledByType["codex"], countByType["codex"])
	}
	if payload.Traffic == nil || payload.Traffic.Total != 7 || payload.Traffic.TotalSuccess != 6 || payload.Traffic.TotalFailure != 1 {
		t.Fatalf("traffic = %#v", payload.Traffic)
	}
	if len(payload.Providers) != 2 {
		t.Fatalf("providers = %#v", payload.Providers)
	}
	serialized, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	text := string(serialized)
	for _, secret := range []string{managementKey, apiKey, "other-secret", "third-secret"} {
		if strings.Contains(text, secret) {
			t.Fatalf("overview contains secret %q: %s", secret, text)
		}
	}
}

func TestManagementOverviewPartialFailureAndNullCounts(t *testing.T) {
	t.Parallel()
	for _, shouldFailCredentials := range []bool{false, true} {
		t.Run(fmt.Sprintf("failed-credentials=%t", shouldFailCredentials), func(t *testing.T) {
			cpaServer := newFakeCPA(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				writer.Header().Set("Content-Type", "application/json")
				switch request.URL.Path {
				case "/v8/management/config":
					if shouldFailCredentials {
						_, _ = writer.Write([]byte(`{}`))
					} else {
						writer.WriteHeader(http.StatusUnauthorized)
						_, _ = writer.Write([]byte(`{"error":"bad management key"}`))
					}
				case "/v8/management/credentials":
					if shouldFailCredentials {
						writer.WriteHeader(http.StatusServiceUnavailable)
					} else {
						_, _ = writer.Write([]byte(`{"files":[]}`))
					}
				case "/v8/management/observability/usage/api-keys":
					writer.WriteHeader(http.StatusNotFound)
				default:
					writer.WriteHeader(http.StatusNotFound)
				}
			}))
			defer cpaServer.Close()

			db, err := repository.Open(context.Background(), apiMemoryDSN())
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			repo := repository.New(db)
			cipher, err := crypto.New("01234567890123456789012345678901")
			if err != nil {
				t.Fatal(err)
			}
			ciphertext, nonce, err := cipher.Encrypt([]byte("key"))
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			if err := repo.UpsertInstance(context.Background(), domain.CPAInstance{ID: "default", Name: "Test", BaseURL: cpaServer.URL, ManagementKeyCiphertext: ciphertext, ManagementKeyNonce: nonce, CreatedAt: now, UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
			authManager, err := auth.New("management-secret", "/omc", "")
			if err != nil {
				t.Fatal(err)
			}
			handler := NewHandler(config.Config{BasePath: "/omc", Version: "test", RequestTimeout: time.Second}, repo, cipher, nil, authManager)
			server := httptest.NewServer(handler.Router())
			defer server.Close()
			client := &http.Client{}
			login, err := client.Post(server.URL+"/omc/api/auth/login", "application/json", bytes.NewBufferString(`{"password":"management-secret"}`))
			if err != nil {
				t.Fatal(err)
			}
			login.Body.Close()
			// Attach the session manually because this test does not use a cookie jar.
			request, err := http.NewRequest(http.MethodGet, server.URL+"/omc/api/v1/management/overview", nil)
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Cookie", login.Header.Get("Set-Cookie"))
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				t.Fatalf("overview status = %d", response.StatusCode)
			}
			var payload managementOverviewResponse
			if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			if payload.Status != "degraded" || !payload.CPAConnected {
				t.Fatalf("status = %#v", payload)
			}
			if shouldFailCredentials {
				if payload.Credentials != nil || payload.Counts.Credentials != nil || payload.Traffic != nil {
					t.Fatalf("failed credentials must be unknown, not empty: %#v", payload)
				}
				if payload.Counts.ManagementKeys == nil || payload.Counts.ProviderKeys == nil {
					t.Fatalf("successful config must remain readable: %#v", payload.Counts)
				}
			} else {
				if payload.Counts.ManagementKeys != nil || payload.Counts.ProviderKeys != nil {
					t.Fatalf("failed config counts should be null: %#v", payload.Counts)
				}
				if payload.Credentials == nil || payload.Credentials.Total != 0 || payload.Counts.Credentials == nil || *payload.Counts.Credentials != 0 {
					t.Fatalf("successful empty credentials must not be unknown: %#v", payload)
				}
			}
			if len(payload.PartialErrors) != 2 {
				t.Fatalf("partial errors = %#v", payload.PartialErrors)
			}
			if response.Header.Get("Cache-Control") != "no-store" {
				t.Fatalf("overview cache-control = %q", response.Header.Get("Cache-Control"))
			}
			if !shouldFailCredentials && payload.Traffic == nil {
				t.Fatal("traffic should remain available from successful auth-files endpoint")
			}
		})
	}
}

// The per-type tally keeps every file it has always counted and adds how many of
// them the gateway reports disabled, which is the only thing that can tell a
// channel switched off wholesale from one whose remaining credentials still serve.
func TestBuildCredentialHealthTallyDisabledPerType(t *testing.T) {
	t.Parallel()
	health := buildCredentialHealth([]management.AuthFile{
		{ID: "a1", Type: "codex", Provider: "codex", AccountType: "oauth"},
		{ID: "a2", Type: "codex", Provider: "codex", AccountType: "oauth", Disabled: true},
		{ID: "a3", Type: "kimi", Provider: "kimi", AccountType: "oauth", Disabled: true},
	})
	if health.Total != 3 || health.Disabled != 2 || health.Active != 1 {
		t.Fatalf("credential totals = %#v", health)
	}
	if len(health.ByType) != 2 {
		t.Fatalf("by_type = %#v", health.ByType)
	}
	if entry := health.ByType[0]; entry.Type != "codex" || entry.Count != 2 || entry.Disabled != 1 {
		t.Fatalf("codex tally = %#v", entry)
	}
	if entry := health.ByType[1]; entry.Type != "kimi" || entry.Count != 1 || entry.Disabled != 1 {
		t.Fatalf("kimi tally = %#v", entry)
	}
}

// CPA lists a runtime entry for every configured API key under the family's own
// type, so the tally reports that share separately: a Codex OAuth channel must not
// count six configured Codex API keys as six of its credentials.
func TestBuildCredentialHealthSeparatesConfiguredAPIKeys(t *testing.T) {
	t.Parallel()
	health := buildCredentialHealth([]management.AuthFile{
		{ID: "o1", Type: "codex", Provider: "codex", AccountType: "oauth"},
		{ID: "k1", Type: "codex", Provider: "codex", AccountType: "api_key", Account: "sk-a"},
		{ID: "k2", Type: "codex", Provider: "codex", AccountType: "API_KEY", Account: "sk-b", Disabled: true},
		{ID: "k3", Type: "claude", Provider: "claude", AccountType: "api_key", Account: "sk-c"},
	})
	if health.Total != 4 {
		t.Fatalf("credential totals = %#v, want every entry counted", health)
	}
	byType := map[string]managementOverviewTypeCount{}
	for _, entry := range health.ByType {
		byType[entry.Type] = entry
	}
	if entry := byType["codex"]; entry.Count != 3 || entry.Disabled != 1 || entry.APIKeys != 2 || entry.APIKeysDisabled != 1 {
		t.Fatalf("codex tally = %#v, want 3 entries of which 2 API keys, one disabled", entry)
	}
	if entry := byType["claude"]; entry.Count != 1 || entry.APIKeys != 1 || entry.APIKeysDisabled != 0 {
		t.Fatalf("claude tally = %#v, want its one API key", entry)
	}
}

func TestBuildCredentialHealthUsesExclusiveStates(t *testing.T) {
	t.Parallel()
	for _, testCase := range []struct {
		name        string
		files       []management.AuthFile
		active      int
		unavailable int
		disabled    int
	}{
		{name: "empty"},
		{name: "active", files: []management.AuthFile{{Type: "codex"}}, active: 1},
		{name: "unavailable", files: []management.AuthFile{{Type: "codex", Unavailable: true}}, unavailable: 1},
		{name: "disabled takes precedence", files: []management.AuthFile{{Type: "codex", Disabled: true, Unavailable: true}}, disabled: 1},
		{name: "mixed", files: []management.AuthFile{{Type: "codex"}, {Type: "codex", Unavailable: true}, {Type: "claude", Disabled: true, Unavailable: true}}, active: 1, unavailable: 1, disabled: 1},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			health := buildCredentialHealth(testCase.files)
			if health.Total != len(testCase.files) || health.Active != testCase.active || health.Unavailable != testCase.unavailable || health.Disabled != testCase.disabled {
				t.Fatalf("health = %#v", health)
			}
			if health.Active+health.Unavailable+health.Disabled != health.Total {
				t.Fatalf("health states do not partition the total: %#v", health)
			}
			if health.ByType == nil {
				t.Fatal("successful empty health must expose an empty type list, not null")
			}
			typeTotal := 0
			for _, entry := range health.ByType {
				typeTotal += entry.Count
			}
			if typeTotal != health.Total {
				t.Fatalf("type total = %d, want %d", typeTotal, health.Total)
			}
		})
	}
}

func TestManagementOverviewPreservesPartialResultsOnUsageTimeout(t *testing.T) {
	t.Parallel()
	const managementKey = "management-secret"
	cpaServer := newFakeCPA(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v8/management/config":
			_, _ = writer.Write([]byte(`{"access":{"api-keys":["k1"]},"api-keys":{"codex":[{"name":"codex-1","keys":[{"api-key":"sk-1"}]}]}}`))
		case "/v8/management/credentials":
			_, _ = writer.Write([]byte(`{"files":[{"id":"auth-1","auth_index":"a1","type":"codex","provider":"codex","status":"ok","account_type":"oauth"}]}`))
		case "/v8/management/observability/usage/api-keys":
			select {
			case <-request.Context().Done():
			case <-time.After(2 * time.Second):
			}
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer cpaServer.Close()

	db, err := repository.Open(context.Background(), apiMemoryDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := repository.New(db)
	cipher, err := crypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, nonce, err := cipher.Encrypt([]byte(managementKey))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := repo.UpsertInstance(context.Background(), domain.CPAInstance{
		ID: "default", Name: "Test CPA", BaseURL: cpaServer.URL,
		ManagementKeyCiphertext: ciphertext, ManagementKeyNonce: nonce,
		Status: "unknown", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	authManager, err := auth.New(managementKey, "/omc", "")
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(config.Config{BasePath: "/omc", Version: "test-version", RequestTimeout: 80 * time.Millisecond}, repo, cipher, nil, authManager)
	server := httptest.NewServer(handler.Router())
	defer server.Close()
	client := signedInClient(t, server.URL+"/omc/api/auth/login", managementKey)
	response, err := client.Get(server.URL + "/omc/api/v1/management/overview")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("overview status = %d, want 200", response.StatusCode)
	}
	var payload managementOverviewResponse
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if payload.Status != "degraded" || !payload.CPAConnected {
		t.Fatalf("expected degraded connected overview on usage timeout, got status=%q connected=%v errors=%v", payload.Status, payload.CPAConnected, payload.PartialErrors)
	}
	if payload.Counts.Credentials == nil || *payload.Counts.Credentials != 1 {
		t.Fatalf("expected preserved credential count 1, got %#v", payload.Counts.Credentials)
	}
	if len(payload.PartialErrors) != 1 || !strings.HasPrefix(payload.PartialErrors[0], "api-key-usage:") {
		t.Fatalf("expected single api-key-usage partial error, got %#v", payload.PartialErrors)
	}
}
