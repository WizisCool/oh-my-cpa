package quota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
)

func TestCopilotPremiumQuota(t *testing.T) {
	file := management.AuthFile{Name: "copilot.json", AuthIndex: "fixture", Type: "copilot"}
	credential := `{"type":"copilot","refresh_token":"private-github","access_token":"private-inference"}`
	client := &storedQuotaClient{
		files: []management.AuthFile{file},
		download: func(_ context.Context, name string) ([]byte, management.ResponseMeta, error) {
			if name != file.Name {
				t.Fatal("unexpected credential")
			}
			return []byte(credential), management.ResponseMeta{}, nil
		},
	}
	body := `{"login":"private-user","quota_snapshots":{"premium_interactions":{"percent_remaining":5.7,"quota_remaining":1150.9,"remaining":1150,"entitlement":20000}}}`
	client.apiCallFunc = func(_ context.Context, req management.ApiCallRequest) (management.ApiCallResponse, error) {
		if req.URL != CopilotUsageURL || req.Method != "GET" || req.AuthIndex != file.AuthIndex || req.Header["Authorization"] != "Bearer private-github" || req.Header["User-Agent"] != CopilotUserAgent {
			t.Fatal("unexpected Copilot request")
		}
		if body == "" {
			return management.ApiCallResponse{}, errors.New("private-github")
		}
		return management.ApiCallResponse{StatusCode: 200, Body: json.RawMessage(body)}, nil
	}
	read := func() *NormalizedQuota {
		t.Helper()
		q, err := NewService(client).RefreshCredentialQuota(t.Context(), file, nil)
		if err != nil {
			t.Fatal(err)
		}
		if raw, err := json.Marshal(q); err != nil || strings.Contains(string(raw), "private-") {
			t.Fatal("unsafe Copilot reading")
		}
		return q
	}
	q := read()
	if q.Status != "healthy" || len(q.Windows) != 1 || q.Windows[0].Kind != "monthly" || q.Windows[0].RemainingPercent == nil || *q.Windows[0].RemainingPercent != 5.7 || q.Windows[0].Description != "1150.9 / 20000" {
		t.Fatalf("unexpected Premium reading: %+v", q)
	}
	if HasRestoredCapacity(q, 0) {
		t.Fatal("display-only Copilot Premium must not release cooldowns")
	}
	body = `{"quota_snapshots":{"premium_interactions":{"percent_remaining":0}}}`
	q = read()
	if len(q.Windows) != 1 || q.Windows[0].RemainingPercent == nil || *q.Windows[0].RemainingPercent != 0 || q.Status == "exhausted" || q.Capabilities.AutoPauseSupported {
		t.Fatal("a spent Premium allowance must not exhaust the credential")
	}
	monthlyThreshold := 80
	if EvaluateAutoPause(EffectiveAutoPauseThresholds{MonthlyMaxUsedPercent: &monthlyThreshold}, q.Windows, 1) != nil {
		t.Fatal("display-only Copilot window must not trigger auto-pause")
	}
	body = `{"quota_snapshots":{"premium_interactions":{"unlimited":true}}}`
	if q = read(); len(q.Windows) != 1 || !q.Windows[0].IsUnlimited || q.Windows[0].RemainingPercent != nil {
		t.Fatal("unlimited Premium must not show a finite balance")
	}
	body = `{"quota_snapshots":{}}`
	if read().Status != QuotaStatusUnpublished {
		t.Fatal("missing Premium allowance must not read as zero")
	}
	body = ""
	if read().Status != "error" {
		t.Fatal("missing transport failure")
	}
	credential = `{"type":"copilot","access_token":"private-inference"}`
	client.apiCallFunc = func(context.Context, management.ApiCallRequest) (management.ApiCallResponse, error) {
		t.Fatal("must not send the inference token to GitHub")
		return management.ApiCallResponse{}, nil
	}
	if read().Status != "error" {
		t.Fatal("missing GitHub OAuth token")
	}
}

func TestCopilotQuotaEdgeCasesAndIdentityBinding(t *testing.T) {
	t.Parallel()

	t.Run("capabilities require stored credential file and auth index", func(t *testing.T) {
		stored := management.AuthFile{Name: "copilot.json", AuthIndex: "idx", Type: "copilot"}
		if !CapabilitiesForFile(stored).RefreshSupported || CapabilitiesForFile(stored).AutoPauseSupported {
			t.Fatalf("unexpected stored Copilot capabilities: %+v", CapabilitiesForFile(stored))
		}
		for _, unavailable := range []management.AuthFile{
			{Name: "copilot.json", AuthIndex: "idx", Type: "copilot", RuntimeOnly: true},
			{Name: "", AuthIndex: "idx", Type: "copilot"},
			{Name: "copilot.json", AuthIndex: "", Type: "copilot"},
		} {
			if CapabilitiesForFile(unavailable).RefreshSupported {
				t.Fatalf("unavailable Copilot credential should not support refresh: %+v", unavailable)
			}
		}
	})

	t.Run("email mismatch refuses downloaded credential before upstream call", func(t *testing.T) {
		file := management.AuthFile{Name: "copilot.json", AuthIndex: "idx", Type: "copilot", Email: "alice@example.test"}
		client := &storedQuotaClient{
			files: []management.AuthFile{file},
			download: func(context.Context, string) ([]byte, management.ResponseMeta, error) {
				return []byte(`{"type":"copilot","email":"bob@example.test","refresh_token":"private-bob"}`), management.ResponseMeta{}, nil
			},
		}
		client.apiCallFunc = func(context.Context, management.ApiCallRequest) (management.ApiCallResponse, error) {
			t.Fatal("must not call GitHub when downloaded email mismatches listing")
			return management.ApiCallResponse{}, nil
		}
		q, err := NewService(client).RefreshCredentialQuota(t.Context(), file, nil)
		if err != nil {
			t.Fatal(err)
		}
		if q.Status != "error" || strings.Contains(q.Error, "alice") || strings.Contains(q.Error, "bob") || strings.Contains(q.Error, "private-") {
			t.Fatalf("expected sanitized identity mismatch error, got %+v", q)
		}
	})

	t.Run("copilot username label, account_id, live listing stability, and GitHub login binding", func(t *testing.T) {
		baseFile := management.AuthFile{
			ID:        "copilot-id-42",
			Name:      "copilot-42.json",
			AuthIndex: "idx-copilot",
			Type:      "copilot",
			Provider:  "copilot",
			Label:     "OctoAlice",
			CreatedAt: json.RawMessage(`"2026-04-01T00:00:00Z"`),
			UpdatedAt: json.RawMessage(`"2026-04-01T01:00:00Z"`),
			ModTime:   json.RawMessage(`"2026-04-01T01:00:00Z"`),
		}

		// Valid case-insensitive username/login match with numeric or string account_id succeeds.
		for _, credRaw := range []string{
			`{"type":"copilot","account_id":"42","username":"octoalice","refresh_token":"private-alice"}`,
			`{"type":"copilot","account_id":42,"username":"OCTOALICE","refresh_token":"private-alice"}`,
		} {
			client := &storedQuotaClient{
				files: []management.AuthFile{baseFile},
				download: func(context.Context, string) ([]byte, management.ResponseMeta, error) {
					return []byte(credRaw), management.ResponseMeta{}, nil
				},
			}
			client.apiCallFunc = func(context.Context, management.ApiCallRequest) (management.ApiCallResponse, error) {
				return management.ApiCallResponse{
					StatusCode: 200,
					Body:       json.RawMessage(`{"login":"octoAlice","quota_snapshots":{"premium_interactions":{"percent_remaining":80,"quota_remaining":80,"entitlement":100}}}`),
				}, nil
			}
			q, err := NewService(client).RefreshCredentialQuota(t.Context(), baseFile, nil)
			if err != nil || q.Status != "healthy" || len(q.Windows) != 1 {
				t.Fatalf("expected valid Copilot reading, got %+v err=%v", q, err)
			}
			raw, _ := json.Marshal(q)
			if strings.Contains(strings.ToLower(string(raw)), "octoalice") || strings.Contains(string(raw), "private-alice") {
				t.Fatalf("Copilot login or token leaked into reading: %s", raw)
			}
		}

		// Label/username mismatch, account_id mismatch, missing/wrong type, and account-email conflict fail before GitHub call.
		for _, tc := range []struct {
			name string
			file management.AuthFile
			raw  string
		}{
			{
				name: "label username mismatch",
				file: baseFile,
				raw:  `{"type":"copilot","account_id":"42","username":"octobob","refresh_token":"private-bob"}`,
			},
			{
				name: "filename account_id mismatch",
				file: baseFile,
				raw:  `{"type":"copilot","account_id":"99","username":"octoalice","refresh_token":"private-alice"}`,
			},
			{
				name: "numeric account_id mismatch",
				file: baseFile,
				raw:  `{"type":"copilot","account_id":99,"username":"octoalice","refresh_token":"private-alice"}`,
			},
			{
				name: "wrong type",
				file: baseFile,
				raw:  `{"type":"meta","account_id":"42","username":"octoalice","refresh_token":"private-alice"}`,
			},
			{
				name: "account email conflict when listing email empty",
				file: management.AuthFile{Name: "copilot.json", AuthIndex: "idx-copilot", Type: "copilot", Account: "alice@example.test"},
				raw:  `{"type":"copilot","email":"bob@example.test","refresh_token":"private-bob"}`,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				client := &storedQuotaClient{
					files: []management.AuthFile{tc.file},
					download: func(context.Context, string) ([]byte, management.ResponseMeta, error) {
						return []byte(tc.raw), management.ResponseMeta{}, nil
					},
				}
				client.apiCallFunc = func(context.Context, management.ApiCallRequest) (management.ApiCallResponse, error) {
					t.Fatal("must not call GitHub when downloaded credential fails identity binding")
					return management.ApiCallResponse{}, nil
				}
				q, err := NewService(client).RefreshCredentialQuota(t.Context(), tc.file, nil)
				if err != nil || q.Status != "error" || q.Error == "" {
					t.Fatalf("expected error reading, got %+v err=%v", q, err)
				}
				encoded, _ := json.Marshal(q)
				for _, secret := range []string{"octoalice", "octobob", "private-", "alice@example.test", "bob@example.test"} {
					if strings.Contains(strings.ToLower(string(encoded)), secret) {
						t.Fatalf("sensitive value %q leaked: %s", secret, encoded)
					}
				}
			})
		}

		// Live listing mutation after download fails closed before GitHub call.
		for name, mutate := range map[string]func(management.AuthFile) []management.AuthFile{
			"modtime changed": func(f management.AuthFile) []management.AuthFile {
				f.ModTime = json.RawMessage(`"2026-04-01T02:00:00Z"`)
				return []management.AuthFile{f}
			},
			"updated_at changed": func(f management.AuthFile) []management.AuthFile {
				f.UpdatedAt = json.RawMessage(`"2026-04-01T02:00:00Z"`)
				return []management.AuthFile{f}
			},
			"label changed": func(f management.AuthFile) []management.AuthFile {
				f.Label = "OctoBob"
				return []management.AuthFile{f}
			},
			"email changed": func(f management.AuthFile) []management.AuthFile {
				f.Email = "bob@example.test"
				return []management.AuthFile{f}
			},
			"auth_index missing": func(management.AuthFile) []management.AuthFile { return nil },
		} {
			t.Run("post-download "+name, func(t *testing.T) {
				client := &storedQuotaClient{
					files: mutate(baseFile),
					download: func(context.Context, string) ([]byte, management.ResponseMeta, error) {
						return []byte(`{"type":"copilot","account_id":"42","username":"octoalice","refresh_token":"private-alice"}`), management.ResponseMeta{}, nil
					},
				}
				client.apiCallFunc = func(context.Context, management.ApiCallRequest) (management.ApiCallResponse, error) {
					t.Fatal("must not call GitHub when live listing changed during download")
					return management.ApiCallResponse{}, nil
				}
				q, err := NewService(client).RefreshCredentialQuota(t.Context(), baseFile, nil)
				if err != nil || q.Status != "error" || !strings.Contains(q.Error, "Copilot quota credential changed during refresh") {
					t.Fatalf("unexpected result: %+v err=%v", q, err)
				}
				encoded, _ := json.Marshal(q)
				for _, secret := range []string{"octoalice", "octobob", "private-alice", "bob@example.test"} {
					if strings.Contains(strings.ToLower(string(encoded)), secret) {
						t.Fatalf("sensitive value %q leaked: %s", secret, encoded)
					}
				}
			})
		}

		t.Run("verification and download errors preserve wrapped cause without leaking text", func(t *testing.T) {
			client := &storedQuotaClient{
				download: func(context.Context, string) ([]byte, management.ResponseMeta, error) {
					return []byte(`{"type":"copilot","account_id":"42","username":"octoalice","refresh_token":"private-alice"}`), management.ResponseMeta{}, nil
				},
			}
			client.authFilesFunc = func(context.Context) (management.AuthFilesResponse, error) {
				return management.AuthFilesResponse{}, fmt.Errorf("secret-upstream-detail: %w", context.Canceled)
			}
			svc := NewService(client)
			var dst map[string]any
			readErr := svc.readQuotaCredential(t.Context(), baseFile, "Copilot", &dst)
			if !errors.Is(readErr, context.Canceled) {
				t.Fatalf("expected verification error to wrap context.Canceled, got %v", readErr)
			}
			if readErr.Error() != "Copilot quota credential verification failed" {
				t.Fatalf("expected sanitized verification error message, got %q", readErr.Error())
			}
			q, err := svc.RefreshCredentialQuota(t.Context(), baseFile, nil)
			if err != nil || q.Status != "error" || q.Error != "Copilot quota credential verification failed" {
				t.Fatalf("expected sanitized error in reading without raw upstream detail, got %+v err=%v", q, err)
			}

			dlClient := &storedQuotaClient{
				files: []management.AuthFile{baseFile},
				download: func(context.Context, string) ([]byte, management.ResponseMeta, error) {
					return nil, management.ResponseMeta{}, fmt.Errorf("secret-download-detail: %w", context.DeadlineExceeded)
				},
			}
			dlErr := NewService(dlClient).readQuotaCredential(t.Context(), baseFile, "Copilot", &dst)
			if !errors.Is(dlErr, context.DeadlineExceeded) {
				t.Fatalf("expected download error to wrap context.DeadlineExceeded, got %v", dlErr)
			}
			if dlErr.Error() != "Copilot quota credential download failed" {
				t.Fatalf("expected sanitized download error message, got %q", dlErr.Error())
			}
		})

		// GitHub response login mismatching downloaded username or listing label rejects reading without leaking login.
		for _, tc := range []struct {
			name string
			file management.AuthFile
			raw  string
		}{
			{
				name: "login mismatches downloaded username",
				file: management.AuthFile{Name: "copilot.json", AuthIndex: "idx-copilot", Type: "copilot"},
				raw:  `{"type":"copilot","username":"octoalice","refresh_token":"private-alice"}`,
			},
			{
				name: "login mismatches listing label",
				file: management.AuthFile{Name: "copilot.json", AuthIndex: "idx-copilot", Type: "copilot", Label: "octoalice"},
				raw:  `{"type":"copilot","refresh_token":"private-alice"}`,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				client := &storedQuotaClient{
					files: []management.AuthFile{tc.file},
					download: func(context.Context, string) ([]byte, management.ResponseMeta, error) {
						return []byte(tc.raw), management.ResponseMeta{}, nil
					},
				}
				client.apiCallFunc = func(context.Context, management.ApiCallRequest) (management.ApiCallResponse, error) {
					return management.ApiCallResponse{
						StatusCode: 200,
						Body:       json.RawMessage(`{"login":"octocharlie","quota_snapshots":{"premium_interactions":{"percent_remaining":50}}}`),
					}, nil
				}
				q, err := NewService(client).RefreshCredentialQuota(t.Context(), tc.file, nil)
				if err != nil || q.Status != "error" || len(q.Windows) != 0 {
					t.Fatalf("expected login mismatch rejection without windows, got %+v err=%v", q, err)
				}
				encoded, _ := json.Marshal(q)
				for _, secret := range []string{"octoalice", "octocharlie", "private-alice"} {
					if strings.Contains(strings.ToLower(string(encoded)), secret) {
						t.Fatalf("sensitive value %q leaked: %s", secret, encoded)
					}
				}
			})
		}
	})

	t.Run("invalid payloads, percentages, HTTP errors, and negative zero", func(t *testing.T) {
		file := management.AuthFile{Name: "copilot.json", AuthIndex: "idx", Type: "copilot", Email: "Alice@Example.Test"}
		newClient := func(status int, body string) *storedQuotaClient {
			c := &storedQuotaClient{
				files: []management.AuthFile{file},
				download: func(context.Context, string) ([]byte, management.ResponseMeta, error) {
					return []byte(`{"type":"copilot","email":"alice@example.test","refresh_token":"private-token"}`), management.ResponseMeta{}, nil
				},
			}
			c.apiCallFunc = func(context.Context, management.ApiCallRequest) (management.ApiCallResponse, error) {
				return management.ApiCallResponse{StatusCode: status, Body: json.RawMessage(body)}, nil
			}
			return c
		}

		for _, invalidBody := range []string{
			`null`,
			`[]`,
			`{"quota_snapshots":{"premium_interactions":{"percent_remaining":"NaN"}}}`,
			`{"quota_snapshots":{"premium_interactions":{"percent_remaining":"Inf"}}}`,
			`{"quota_snapshots":{"premium_interactions":{"percent_remaining":"-Inf"}}}`,
			`{"quota_snapshots":{"premium_interactions":{"percent_remaining":-1}}}`,
			`{"quota_snapshots":{"premium_interactions":{"percent_remaining":100.1}}}`,
		} {
			q, err := NewService(newClient(200, invalidBody)).RefreshCredentialQuota(t.Context(), file, nil)
			if err != nil || q.Status != "error" {
				t.Fatalf("body %s expected error status, got %+v err=%v", invalidBody, q, err)
			}
		}

		// Non-finite or negative remaining/entitlement omits description without failing the reading;
		// negative zero normalizes cleanly to 0.
		q, err := NewService(newClient(200, `{"quota_snapshots":{"premium_interactions":{"percent_remaining":"-0","quota_remaining":-5,"entitlement":100}}}`)).RefreshCredentialQuota(t.Context(), file, nil)
		if err != nil || q.Status != "healthy" || len(q.Windows) != 1 || q.Windows[0].Description != "" {
			t.Fatalf("unexpected negative-remaining reading: %+v err=%v", q, err)
		}
		if raw, err := json.Marshal(q.Windows[0]); err != nil || strings.Contains(string(raw), `"-0"`) || strings.Contains(string(raw), `:-0`) {
			t.Fatalf("negative zero leaked into JSON: %s err=%v", raw, err)
		}

		// HTTP 401 surfaces reauth recommendation without leaking upstream body.
		authFail, err := NewService(newClient(401, `{"message":"private-upstream-secret"}`)).RefreshCredentialQuota(t.Context(), file, nil)
		if err != nil || authFail.Status != "error" || authFail.Recommendation.Status != "needs_reauth" || strings.Contains(authFail.Error, "private-upstream-secret") {
			t.Fatalf("unexpected 401 reading: %+v err=%v", authFail, err)
		}
	})
}
