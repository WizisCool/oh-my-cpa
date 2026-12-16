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

type storedQuotaClient struct {
	mockCPAClient
	files    []management.AuthFile
	download func(context.Context, string) ([]byte, management.ResponseMeta, error)
}

func (client *storedQuotaClient) AuthFiles(ctx context.Context) (management.AuthFilesResponse, error) {
	if client.authFilesFunc != nil {
		return client.authFilesFunc(ctx)
	}
	return management.AuthFilesResponse{Files: client.files}, nil
}

func (client *storedQuotaClient) DownloadAuthFile(ctx context.Context, name string) ([]byte, management.ResponseMeta, error) {
	return client.download(ctx, name)
}

func TestMetaQuotaUsesOnlyPersistedDcaAndRedactsFailures(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"success", "missing-dca", "invalid-token", "email-mismatch", "download-error", "request-error", "http-error", "parse-error", "runtime-only", "disabled"} {
		t.Run(scenario, func(t *testing.T) {
			downloadCount, requestCount := 0, 0
			client := &storedQuotaClient{download: func(ctx context.Context, name string) ([]byte, management.ResponseMeta, error) {
				downloadCount++
				if name != "meta-fixture.json" {
					t.Fatalf("unexpected filename: %q", name)
				}
				if scenario == "download-error" {
					return nil, management.ResponseMeta{}, errors.New("synthetic-private-key")
				}
				raw := `{"type":"meta","email":"owner@example.test","dca_token":"dca:quota-fixture","access_token":"LLM|synthetic-private-key"}`
				if scenario == "missing-dca" {
					raw = `{"access_token":"dca:wrong-source"}`
				}
				if scenario == "invalid-token" {
					raw = `{"dca_token":"dca:bad token"}`
				}
				if scenario == "email-mismatch" {
					raw = `{"type":"meta","email":"other@example.test","dca_token":"dca:quota-fixture"}`
				}
				return []byte(raw), management.ResponseMeta{}, nil
			}}
			client.apiCallFunc = func(ctx context.Context, request management.ApiCallRequest) (management.ApiCallResponse, error) {
				requestCount++
				if request.URL != MetaUsageURL || request.Method != "POST" || request.Data != "{}" || request.Header["Authorization"] != "Bearer dca:quota-fixture" || request.Header["x-api-version"] != "1.0.0" || request.AuthIndex != "meta-fixture" {
					t.Fatalf("unsafe Meta request: %+v", request)
				}
				if scenario == "request-error" {
					return management.ApiCallResponse{}, errors.New("Bearer dca:quota-fixture synthetic-private-key")
				}
				if scenario == "http-error" {
					return management.ApiCallResponse{StatusCode: 401, Body: json.RawMessage(`{"message":"synthetic-private-key"}`)}, nil
				}
				if scenario == "parse-error" {
					return management.ApiCallResponse{StatusCode: 200, Body: json.RawMessage(`{"subs_tier_name":123,"api_key":"synthetic-private-key"}`)}, nil
				}
				return management.ApiCallResponse{StatusCode: 200, Body: json.RawMessage(`{"api_key":"synthetic-private-key","subs_usage":{"window":{"used_percent":10}}}`)}, nil
			}
			file := management.AuthFile{Name: "meta-fixture.json", AuthIndex: "meta-fixture", Type: "meta", Email: "owner@example.test", RuntimeOnly: scenario == "runtime-only", Disabled: scenario == "disabled"}
			client.files = []management.AuthFile{file}
			result, err := NewService(client).RefreshCredentialQuota(context.Background(), file, nil)
			if err != nil {
				t.Fatal(err)
			}
			encoded, _ := json.Marshal(result)
			for _, secret := range []string{"dca:quota-fixture", "synthetic-private-key", "wrong-source", "other@example.test"} {
				if strings.Contains(string(encoded), secret) {
					t.Fatalf("secret leaked: %s", encoded)
				}
			}
			if scenario == "success" && (len(result.Windows) != 2 || !result.Capabilities.RefreshSupported || result.Error != "") {
				t.Fatalf("Meta observation not supported: %+v", result)
			}
			if scenario != "success" && scenario != "disabled" && result.Error == "" {
				t.Fatalf("failure reported as success: %+v", result)
			}
			if (scenario == "runtime-only" || scenario == "disabled") && downloadCount != 0 {
				t.Fatal("downloaded unavailable or disabled credential")
			}
			if (scenario == "missing-dca" || scenario == "invalid-token" || scenario == "email-mismatch" || scenario == "download-error" || scenario == "runtime-only" || scenario == "disabled") && requestCount != 0 {
				t.Fatal("called Meta without verified DCA")
			}
		})
	}
}

// TestMetaWindowGatesAutoPauseByItsStatedLength covers Meta's quota shape, which
// reports how long its usage window is instead of naming a window kind. The 300-minute
// window is the 5-hour window an operator configures a threshold against, so it must
// gate; a window of some other length says nothing about the credential's schedule.
func TestMetaWindowGatesAutoPauseByItsStatedLength(t *testing.T) {
	t.Parallel()
	const nowMS = int64(1_700_000_000_000)
	resetAt := (nowMS + 3*60*60*1000) / 1000
	weeklyResetAt := (nowMS + 4*24*60*60*1000) / 1000
	thresholds := EffectiveAutoPauseThresholds{
		FiveHourMaxUsedPercent: intPtr(90),
		WeeklyMaxUsedPercent:   intPtr(90),
	}

	for _, tc := range []struct {
		name         string
		durationMins int
		wantWindow   string
	}{
		{"five-hour window", 300, "five_hour"},
		{"seven-day window", 10080, "weekly"},
		{"three-hour window", 180, ""},
		{"daily window", 1440, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := fmt.Sprintf(`{"subs_tier_name":"Muse Pro","is_subs_active":true,"subs_usage":{"window":{"used_percent":95,"window_duration_mins":%d,"resets_at":%d},"weekly":{"used_percent":10,"resets_at":%d}}}`,
				tc.durationMins, resetAt, weeklyResetAt)
			plan, windows, err := ParseMetaUsage([]byte(raw), nowMS)
			if err != nil || plan == nil || len(windows) != 2 {
				t.Fatalf("ParseMetaUsage = %+v, %v, windows=%d", plan, err, len(windows))
			}
			breach := EvaluateAutoPause(thresholds, windows[:1], nowMS)
			switch {
			case tc.wantWindow == "":
				if breach != nil {
					t.Fatalf("a %d-minute window must not gate, got %+v", tc.durationMins, breach)
				}
			case breach == nil:
				t.Fatalf("%d-minute window should gate as %s", tc.durationMins, tc.wantWindow)
			case breach.WindowID != tc.wantWindow:
				t.Fatalf("breach window = %q, want %q", breach.WindowID, tc.wantWindow)
			}
		})
	}
}

func TestMetaQuotaRejectsCredentialChangesAndIdentityConflictsBeforeUpstream(t *testing.T) {
	t.Parallel()
	baseFile := management.AuthFile{
		ID:        "meta-id-1",
		Name:      "meta-fixture.json",
		AuthIndex: "meta-fixture",
		Type:      "meta",
		Provider:  "meta",
		Email:     "owner@example.test",
		Account:   "owner@example.test",
		Label:     "owner-label",
		CreatedAt: json.RawMessage(`"2026-04-01T00:00:00Z"`),
		UpdatedAt: json.RawMessage(`"2026-04-01T01:00:00Z"`),
		ModTime:   json.RawMessage(`"2026-04-01T01:00:00Z"`),
	}

	t.Run("listing mutation or disappearance fails closed before Meta call", func(t *testing.T) {
		mutations := map[string]func(management.AuthFile) []management.AuthFile{
			"disappeared": func(management.AuthFile) []management.AuthFile { return nil },
			"disabled":    func(f management.AuthFile) []management.AuthFile { f.Disabled = true; return []management.AuthFile{f} },
			"runtime-only": func(f management.AuthFile) []management.AuthFile {
				f.RuntimeOnly = true
				return []management.AuthFile{f}
			},
			"modtime": func(f management.AuthFile) []management.AuthFile {
				f.ModTime = json.RawMessage(`"2026-04-01T02:00:00Z"`)
				return []management.AuthFile{f}
			},
			"updated-at": func(f management.AuthFile) []management.AuthFile {
				f.UpdatedAt = json.RawMessage(`"2026-04-01T02:00:00Z"`)
				return []management.AuthFile{f}
			},
			"created-at": func(f management.AuthFile) []management.AuthFile {
				f.CreatedAt = json.RawMessage(`"2026-04-02T00:00:00Z"`)
				return []management.AuthFile{f}
			},
			"email": func(f management.AuthFile) []management.AuthFile {
				f.Email = "other@example.test"
				return []management.AuthFile{f}
			},
			"label": func(f management.AuthFile) []management.AuthFile {
				f.Label = "other-label"
				return []management.AuthFile{f}
			},
			"id":        func(f management.AuthFile) []management.AuthFile { f.ID = "meta-id-2"; return []management.AuthFile{f} },
			"duplicate": func(f management.AuthFile) []management.AuthFile { return []management.AuthFile{f, f} },
		}
		for name, mutate := range mutations {
			t.Run(name, func(t *testing.T) {
				client := &storedQuotaClient{
					files: mutate(baseFile),
					download: func(context.Context, string) ([]byte, management.ResponseMeta, error) {
						return []byte(`{"type":"meta","email":"owner@example.test","dca_token":"dca:private-token"}`), management.ResponseMeta{}, nil
					},
				}
				client.apiCallFunc = func(context.Context, management.ApiCallRequest) (management.ApiCallResponse, error) {
					t.Fatal("must not call Meta when live listing changed during refresh")
					return management.ApiCallResponse{}, nil
				}
				result, err := NewService(client).RefreshCredentialQuota(t.Context(), baseFile, nil)
				if err != nil {
					t.Fatal(err)
				}
				if result.Status != "error" || !strings.Contains(result.Error, "Meta quota credential changed during refresh") {
					t.Fatalf("unexpected result: %+v", result)
				}
				encoded, _ := json.Marshal(result)
				for _, secret := range []string{"dca:private-token", "other@example.test", "owner@example.test", "other-label"} {
					if strings.Contains(string(encoded), secret) {
						t.Fatalf("sensitive value %q leaked: %s", secret, encoded)
					}
				}
			})
		}
	})

	t.Run("missing type or conflicting account email rejected before Meta call", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			file management.AuthFile
			raw  string
		}{
			{
				name: "missing type",
				file: baseFile,
				raw:  `{"email":"owner@example.test","dca_token":"dca:private-token"}`,
			},
			{
				name: "wrong type",
				file: baseFile,
				raw:  `{"type":"codex","email":"owner@example.test","dca_token":"dca:private-token"}`,
			},
			{
				name: "account email conflicts when listing email empty",
				file: management.AuthFile{Name: "meta-fixture.json", AuthIndex: "meta-fixture", Type: "meta", Account: "alice@example.test"},
				raw:  `{"type":"meta","email":"bob@example.test","dca_token":"dca:private-token"}`,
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
					t.Fatal("must not call Meta when credential identity validation fails")
					return management.ApiCallResponse{}, nil
				}
				result, err := NewService(client).RefreshCredentialQuota(t.Context(), tc.file, nil)
				if err != nil || result.Status != "error" || result.Error == "" {
					t.Fatalf("expected error result, got %+v err=%v", result, err)
				}
				encoded, _ := json.Marshal(result)
				for _, secret := range []string{"dca:private-token", "alice@example.test", "bob@example.test"} {
					if strings.Contains(string(encoded), secret) {
						t.Fatalf("sensitive value %q leaked: %s", secret, encoded)
					}
				}
			})
		}
	})
}
