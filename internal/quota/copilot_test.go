package quota

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
)

func TestCopilotPremiumQuota(t *testing.T) {
	file := management.AuthFile{Name: "copilot.json", AuthIndex: "fixture", Type: "copilot"}
	credential := `{"type":"copilot","refresh_token":"private-github","access_token":"private-inference"}`
	client := &storedQuotaClient{download: func(_ context.Context, name string) ([]byte, management.ResponseMeta, error) {
		if name != file.Name {
			t.Fatal("unexpected credential")
		}
		return []byte(credential), management.ResponseMeta{}, nil
	}}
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
		client := &storedQuotaClient{download: func(context.Context, string) ([]byte, management.ResponseMeta, error) {
			return []byte(`{"type":"copilot","email":"bob@example.test","refresh_token":"private-bob"}`), management.ResponseMeta{}, nil
		}}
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

	t.Run("invalid payloads, percentages, HTTP errors, and negative zero", func(t *testing.T) {
		file := management.AuthFile{Name: "copilot.json", AuthIndex: "idx", Type: "copilot", Email: "Alice@Example.Test"}
		newClient := func(status int, body string) *storedQuotaClient {
			c := &storedQuotaClient{download: func(context.Context, string) ([]byte, management.ResponseMeta, error) {
				return []byte(`{"type":"copilot","email":"alice@example.test","refresh_token":"private-token"}`), management.ResponseMeta{}, nil
			}}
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
