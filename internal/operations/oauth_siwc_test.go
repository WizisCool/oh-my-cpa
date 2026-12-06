package operations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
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
			if err := service.registerOAuth(registry); err != nil {
				t.Fatal(err)
			}
			for _, adapter := range []string{"agent", "mcp"} {
				t.Run(adapter, func(t *testing.T) {
					definition, err := registry.Lookup("oauth_credentials_list", capability.Principal{Adapter: adapter, IsAdmin: true})
					if err != nil {
						t.Fatal("credential read missing")
					}
					value, err := definition.Execute(context.Background(), json.RawMessage(`{}`), "", "")
					if err != nil {
						t.Fatal(err)
					}
					credentials, ok := value.(Credentials)
					if !ok || len(credentials.Items) != 1 || credentials.Items[0].RefreshError == nil || credentials.Items[0].RefreshError.Code != test.wantCode || credentials.Items[0].RefreshError.HTTPStatus != 502 {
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
		if err := service.registerOAuth(registry); err != nil {
			t.Fatal(err)
		}
		for _, adapter := range []string{"agent", "mcp"} {
			t.Run(adapter, func(t *testing.T) {
				definition, err := registry.Lookup("oauth_credentials_list", capability.Principal{Adapter: adapter, IsAdmin: true})
				if err != nil {
					t.Fatal("credential read missing")
				}
				value, err := definition.Execute(context.Background(), json.RawMessage(`{}`), "", "")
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
	if err := service.registerOAuth(registry); err != nil {
		t.Fatal(err)
	}
	definition, err := registry.Lookup("oauth_set_credential_fields", capability.Principal{Adapter: "mcp", IsAdmin: true})
	if err != nil || definition.Prepare == nil || definition.Risk != "high" {
		t.Fatalf("confirmed edit missing: %+v %v", definition, err)
	}
	preview, err := definition.Prepare(context.Background(), json.RawMessage(`{"name":"codex.json","auth_index":"cx","fields":{"use_siwc":false}}`))
	if err != nil || preview.Revision == "" {
		t.Fatalf("Codex switch preview: %+v %v", preview, err)
	}
	if _, err = definition.Prepare(context.Background(), json.RawMessage(`{"name":"vertex.json","auth_index":"vx","fields":{"use_siwc":false}}`)); err == nil {
		t.Fatal("non-Codex toggle reached confirmation")
	}
	if _, err = definition.Prepare(context.Background(), json.RawMessage(`{"name":"unbound.json","auth_index":"empty","fields":{"use_siwc":true}}`)); err == nil {
		t.Fatal("unbound activation reached confirmation")
	}
	if _, err = definition.Prepare(context.Background(), json.RawMessage(`{"name":"unbound.json","auth_index":"empty","fields":{"use_siwc":false}}`)); err != nil {
		t.Fatalf("unbound deactivation preview: %v", err)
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
	if err := service.registerOAuth(registry); err != nil {
		t.Fatal(err)
	}
	principal := capability.Principal{Adapter: "agent", IsAdmin: true}

	providersDef, err := registry.Lookup("oauth_providers", principal)
	if err != nil {
		t.Fatalf("lookup oauth_providers: %v", err)
	}
	listed, err := providersDef.Execute(context.Background(), json.RawMessage(`{}`), "", "")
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

	connectDef, err := registry.Lookup("oauth_connect", principal)
	if err != nil {
		t.Fatalf("lookup oauth_connect: %v", err)
	}
	preview, err := connectDef.Prepare(context.Background(), json.RawMessage(`{"provider":"copilot"}`))
	if err != nil || preview.Target != "copilot" || preview.Revision != "copilot" {
		t.Fatalf("oauth_connect prepare copilot = (%+v, %v)", preview, err)
	}
	if _, err := connectDef.Prepare(context.Background(), json.RawMessage(`{"provider":"not-a-provider"}`)); err == nil {
		t.Fatal("oauth_connect must reject unregistered providers")
	}
}
