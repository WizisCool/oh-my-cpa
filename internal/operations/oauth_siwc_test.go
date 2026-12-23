package operations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/capability"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
)

func TestAgentCredentialReadProjectsSafeLifecycleSummariesOnly(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ code, wantCode string }{
		{"invalid_grant", "invalid_grant"},
		{"refresh_outcome_unknown", "refresh_outcome_unknown"},
		{"antigravity_terminal_oauth_grant", "antigravity_terminal_oauth_grant"},
		{"tos_violation", "tos_violation"},
		{"validation_required", "validation_required"},
		{"terminal_unauthorized", "terminal_unauthorized"},
		{"new_provider_error", "refresh_failed"},
		{"refresh_outcome_unknown SYNTHETIC-TOKEN", "refresh_failed"},
	} {
		t.Run(test.code, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v8/management/config/config-version" {
					fmt.Fprint(w, "8")
					return
				}
				fmt.Fprintf(w, `{"files":[{"name":"codex.json","provider":"codex","siwc_bind_supported":true,"use_siwc":true,"siwc_status":"invalid","siwc_bound":true,"siwc_expires_at":"2026-10-21T00:00:00Z","requires_sign_in":true,"renewal_state":"sign_in_required","recovery_stage":"loaded","adopted":true,"inference_verified":true,"renewal_verified":false,"refresh_error":{"code":%q,"http_status":502,"message":"SYNTHETIC-TOKEN","receipt":"PRIVATE-RECEIPT","journal":{"access_token":"SYNTHETIC-TOKEN"}},"metadata":{"siwc":{"access_token":"SYNTHETIC-TOKEN"}}}]}`, test.code)
			}))
			defer server.Close()
			client, err := management.NewClient(server.URL, "synthetic-management", time.Second, false)
			if err != nil {
				t.Fatal(err)
			}
			cipher, err := crypto.New("01234567890123456789012345678901")
			if err != nil {
				t.Fatal(err)
			}
			service := &Service{Cipher: cipher, Client: func(context.Context) (*management.Client, error) { return client, nil }}
			registry := capability.NewRegistry()
			if err := service.Register(registry); err != nil {
				t.Fatal(err)
			}
			for _, adapter := range []string{"agent", "mcp"} {
				t.Run(adapter, func(t *testing.T) {
					definition, err := registry.Lookup("inventory_read", capability.Principal{Adapter: adapter, IsAdmin: true})
					if err != nil {
						t.Fatal("inventory_read missing")
					}
					value, err := definition.Execute(context.Background(), json.RawMessage(`{"resource":"oauth_credentials"}`), "", "")
					if err != nil {
						t.Fatal(err)
					}
					result, ok := value.(InventoryOutput)
					if !ok || len(result.Credentials) != 1 || result.Credentials[0].RefreshError == nil || result.Credentials[0].RefreshError.Code != test.wantCode || result.Credentials[0].RefreshError.HTTPStatus != 502 {
						t.Fatalf("refresh error projection: %+v", value)
					}
					body, err := json.Marshal(value)
					if err != nil {
						t.Fatal(err)
					}
					for _, private := range []string{"SYNTHETIC-TOKEN", "PRIVATE-RECEIPT", `"message"`, `"receipt"`, `"journal"`, `"access_token"`} {
						if strings.Contains(string(body), private) {
							t.Fatalf("private diagnostic %s in credential read: %s", private, body)
						}
					}
					for _, field := range []string{`"requires_sign_in":true`, `"renewal_state":"sign_in_required"`, `"recovery_stage":"loaded"`, `"inference_verified":true`, `"renewal_verified":false`, fmt.Sprintf(`"code":%q`, test.wantCode), `"http_status":502`} {
						if !strings.Contains(string(body), field) {
							t.Fatalf("missing lifecycle field %s: %s", field, body)
						}
					}
					if !strings.Contains(string(body), `"siwc_status":"invalid"`) || !strings.Contains(string(body), `"siwc_bind_supported":true`) || !strings.Contains(string(body), `"siwc_bound":true`) || !strings.Contains(string(body), `"use_siwc":true`) || !strings.Contains(string(body), `"siwc_expires_at":"2026-10-21T00:00:00Z"`) || strings.Contains(string(body), "SYNTHETIC-TOKEN") {
						t.Fatalf("credential projection: %s", body)
					}
				})
			}
		})
	}

	t.Run("disabled_renewal_state", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v8/management/config/config-version" {
				fmt.Fprint(w, "8")
				return
			}
			fmt.Fprint(w, `{"files":[{"name":"claude-hold.json","auth_index":"idx-hold","provider":"claude","status":"disabled","disabled":true,"requires_sign_in":false,"renewal_state":"disabled","recovery_stage":"loaded","adopted":true,"inference_verified":false,"renewal_verified":false,"refresh_error":{"code":"account_on_hold","http_status":400,"message":"SYNTHETIC-TOKEN","receipt":"PRIVATE-RECEIPT","journal":{"access_token":"SYNTHETIC-TOKEN"}}}]}`)
		}))
		defer server.Close()
		client, err := management.NewClient(server.URL, "synthetic-management", time.Second, false)
		if err != nil {
			t.Fatal(err)
		}
		cipher, err := crypto.New("01234567890123456789012345678901")
		if err != nil {
			t.Fatal(err)
		}
		service := &Service{Cipher: cipher, Client: func(context.Context) (*management.Client, error) { return client, nil }}
		registry := capability.NewRegistry()
		if err := service.Register(registry); err != nil {
			t.Fatal(err)
		}
		for _, adapter := range []string{"agent", "mcp"} {
			t.Run(adapter, func(t *testing.T) {
				definition, err := registry.Lookup("inventory_read", capability.Principal{Adapter: adapter, IsAdmin: true})
				if err != nil {
					t.Fatal("inventory_read missing")
				}
				value, err := definition.Execute(context.Background(), json.RawMessage(`{"resource":"oauth_credentials"}`), "", "")
				if err != nil {
					t.Fatal(err)
				}
				body, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				for _, private := range []string{"SYNTHETIC-TOKEN", "PRIVATE-RECEIPT", `"message"`, `"receipt"`, `"journal"`, `"access_token"`} {
					if strings.Contains(string(body), private) {
						t.Fatalf("private diagnostic %s in credential read: %s", private, body)
					}
				}
				for _, field := range []string{`"recovery_supported":true`, `"requires_sign_in":false`, `"renewal_state":"disabled"`, `"is_disabled":true`, `"code":"account_on_hold"`, `"http_status":400`} {
					if !strings.Contains(string(body), field) {
						t.Fatalf("missing disabled recovery field %s: %s", field, body)
					}
				}
			})
		}
	})
}

func TestAgentSIWCUseSwitchPreviewRejectsOtherFamilies(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v8/management/config/config-version" {
			fmt.Fprint(w, "8")
			return
		}
		fmt.Fprint(w, `{"files":[{"name":"codex.json","auth_index":"cx","provider":"codex","use_siwc":true,"siwc_bound":true,"siwc_status":"valid"},{"name":"vertex.json","auth_index":"vx","provider":"vertex"},{"name":"unbound.json","auth_index":"empty","provider":"codex","siwc_bound":false}]}`)
	}))
	defer server.Close()
	client, err := management.NewClient(server.URL, "synthetic-management", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	cipher, err := crypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{Cipher: cipher, Client: func(context.Context) (*management.Client, error) { return client, nil }, NormalizeCredentialFields: func(fields map[string]any) (map[string]any, error) { return fields, nil }}
	registry := capability.NewRegistry()
	if err := service.Register(registry); err != nil {
		t.Fatal(err)
	}
	definition, err := registry.Lookup("credentials_mutate", capability.Principal{Adapter: "mcp", IsAdmin: true})
	if err != nil || definition.Prepare == nil || definition.Risk != "high" {
		t.Fatalf("confirmed edit missing: %+v %v", definition, err)
	}
	preview, err := definition.Prepare(context.Background(), json.RawMessage(`{"action":"oauth_set_fields","name":"codex.json","auth_index":"cx","fields":{"use_siwc":false}}`))
	if err != nil || preview.Revision == "" {
		t.Fatalf("Codex switch preview: %+v %v", preview, err)
	}
	if _, err = definition.Prepare(context.Background(), json.RawMessage(`{"action":"oauth_set_fields","name":"vertex.json","auth_index":"vx","fields":{"use_siwc":false}}`)); err == nil {
		t.Fatal("non-Codex toggle reached confirmation")
	}
	if _, err = definition.Prepare(context.Background(), json.RawMessage(`{"action":"oauth_set_fields","name":"unbound.json","auth_index":"empty","fields":{"use_siwc":true}}`)); err == nil {
		t.Fatal("unbound activation reached confirmation")
	}
	if _, err = definition.Prepare(context.Background(), json.RawMessage(`{"action":"oauth_set_fields","name":"unbound.json","auth_index":"empty","fields":{"use_siwc":false}}`)); err != nil {
		t.Fatalf("unbound deactivation preview: %v", err)
	}
	if _, err = definition.Prepare(context.Background(), json.RawMessage(`{"action":"oauth_set_fields","name":"codex.json","auth_index":"cx","fields":{"http_to_websockets":true}}`)); err != nil {
		t.Fatalf("Codex http_to_websockets preview: %v", err)
	}
	if _, err = definition.Prepare(context.Background(), json.RawMessage(`{"action":"oauth_set_fields","name":"vertex.json","auth_index":"vx","fields":{"http_to_websockets":true}}`)); err == nil {
		t.Fatal("non-Codex http_to_websockets reached confirmation")
	}

}

func TestSIWCPolicyTargetRequiresBindingForActivation(t *testing.T) {
	t.Parallel()
	file := management.AuthFile{Provider: "codex"}
	if management.CredentialPolicyFieldsApplicable(file, map[string]any{"use_siwc": true}) {
		t.Fatal("unbound activation is applicable")
	}
	if !management.CredentialPolicyFieldsApplicable(file, map[string]any{"use_siwc": false}) {
		t.Fatal("missing material prevents deactivation")
	}
}

func TestOAuthCapabilitiesExposeCopilot(t *testing.T) {
	t.Parallel()
	service := &Service{}
	registry := capability.NewRegistry()
	if err := service.Register(registry); err != nil {
		t.Fatal(err)
	}
	principal := capability.Principal{Adapter: "agent", IsAdmin: true}

	providersDef, err := registry.Lookup("inventory_read", principal)
	if err != nil {
		t.Fatalf("lookup inventory_read: %v", err)
	}
	listed, err := providersDef.Execute(context.Background(), json.RawMessage(`{"resource":"oauth_policies"}`), "", "")
	if err != nil {
		t.Fatalf("execute oauth_providers: %v", err)
	}
	encoded, err := json.Marshal(listed)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"copilot"`) {
		t.Fatalf("oauth_providers missing copilot: %s", encoded)
	}
	if !strings.Contains(string(encoded), `"google-ultra"`) {
		t.Fatalf("oauth_providers missing google-ultra: %s", encoded)
	}

	connectDef, err := registry.Lookup("oauth_connect", principal)
	if err != nil {
		t.Fatalf("lookup oauth_connect: %v", err)
	}
	preview, err := connectDef.Prepare(context.Background(), json.RawMessage(`{"provider":"copilot"}`))
	if err != nil || preview.Target != "copilot" || preview.Revision != "copilot" {
		t.Fatalf("oauth_connect prepare copilot = (%+v, %v)", preview, err)
	}
	ultraPreview, err := connectDef.Prepare(context.Background(), json.RawMessage(`{"provider":"google-ultra"}`))
	if err != nil || ultraPreview.Target != "google-ultra" || ultraPreview.Revision != "google-ultra" {
		t.Fatalf("oauth_connect prepare google-ultra = (%+v, %v)", ultraPreview, err)
	}
	if !sameOAuthProvider("google-ultra", "google_ultra") || !sameOAuthProvider("google-ultra", "google-ai-ultra") {
		t.Fatal("sameOAuthProvider must canonicalize google_ultra and google-ai-ultra to google-ultra")
	}
	if _, err := connectDef.Prepare(context.Background(), json.RawMessage(`{"provider":"not-a-provider"}`)); err == nil {
		t.Fatal("oauth_connect must reject unregistered providers")
	}
}

func TestStartOAuthCanonicalizesGoogleUltraAliasForRecovery(t *testing.T) {
	t.Parallel()
	var (
		mu           sync.Mutex
		gotProvider  string
		gotIsWebUI   bool
		gotTargetIdx string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v8/management/config/config-version":
			_, _ = w.Write([]byte("8"))
		case "/v8/management/credentials":
			_, _ = w.Write([]byte(`{"files":[{
				"id":"gu-1",
				"name":"google-ultra-user@example.com.json",
				"auth_index":"ultra-rec-1",
				"provider":"google-ultra",
				"type":"google-ultra",
				"requires_sign_in":true,
				"renewal_state":"sign_in_required"
			}]}`))
		case "/v8/management/oauth/auth-url":
			var req struct {
				Provider  string `json:"provider"`
				IsWebUI   bool   `json:"is_webui"`
				AuthIndex string `json:"auth_index"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			gotProvider = req.Provider
			gotIsWebUI = req.IsWebUI
			gotTargetIdx = req.AuthIndex
			mu.Unlock()
			if req.Provider != "google-ultra" {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"provider_not_found"}`))
				return
			}
			_, _ = w.Write([]byte(`{"status":"ok","url":"https://accounts.google.com/o/oauth2/v2/auth?state=st-1","state":"st-1","target_auth_id":"gu-1"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client, err := management.NewClient(server.URL, "synthetic-key", 5*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{
		Client: func(context.Context) (*management.Client, error) { return client, nil },
	}
	resp, err := svc.StartOAuth(context.Background(), "google-ai-ultra", management.OAuthStartOptions{
		Name:      "google-ultra-user@example.com.json",
		AuthIndex: "ultra-rec-1",
	})
	if err != nil {
		t.Fatalf("StartOAuth(google-ai-ultra) failed: %v", err)
	}
	if resp.TargetAuthID != "gu-1" {
		t.Fatalf("TargetAuthID = %q, want gu-1", resp.TargetAuthID)
	}
	mu.Lock()
	p, webUI, idx := gotProvider, gotIsWebUI, gotTargetIdx
	mu.Unlock()
	if p != "google-ultra" || !webUI || idx != "ultra-rec-1" {
		t.Fatalf("CPA received provider=%q is_webui=%v auth_index=%q, want google-ultra/true/ultra-rec-1", p, webUI, idx)
	}
}
