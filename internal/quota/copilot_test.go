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
		if req.URL != "https://api.github.com/copilot_internal/user" || req.Method != "GET" || req.AuthIndex != file.AuthIndex || req.Header["Authorization"] != "Bearer private-github" {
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
	body = `{"quota_snapshots":{"premium_interactions":{"percent_remaining":0}}}`
	q = read()
	if len(q.Windows) != 1 || q.Windows[0].RemainingPercent == nil || *q.Windows[0].RemainingPercent != 0 || q.Status == "exhausted" || q.Capabilities.AutoPauseSupported {
		t.Fatal("a spent Premium allowance must not exhaust the credential")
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
