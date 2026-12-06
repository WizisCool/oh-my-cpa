package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// A plugin page written for CPAMC reads the management credential from browser
// storage. The console can only mirror it there if it can read it, so this read
// exists; it is a credential reveal and answers only when its audit was written.
func TestCPACredentialRevealServesTheStoredKeyAndAuditsIt(t *testing.T) {
	t.Parallel()
	client, baseURL, repo, _ := startPluginTestServer(t)

	response, body := doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/management/cpa-credential", "")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("cpa credential status = %d body %s", response.StatusCode, body)
	}
	if cache := response.Header.Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("cpa credential cache-control = %q, want no-store", cache)
	}
	var payload map[string]string
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("cpa credential body: %v (%s)", err, body)
	}
	if payload["management_key"] != "cpa-secret-key" {
		t.Fatalf("cpa credential = %#v, want the stored gateway key", payload)
	}

	events, err := repo.ListAuditEvents(context.Background(), 100)
	if err != nil {
		t.Fatalf("list audit events: %v", err)
	}
	audited := false
	for _, event := range events {
		if event.Action != "cpa_credential.reveal" {
			continue
		}
		audited = true
		if event.TargetType != "cpa_instance" || event.TargetID != "default" || event.Result != "success" {
			t.Fatalf("cpa credential audit = %#v, want the default instance as a successful reveal", event)
		}
	}
	if !audited {
		t.Fatalf("cpa credential reveal recorded no audit event")
	}

	// The console session is the only caller this read is for.
	anonymous := &http.Client{}
	refused, refusedBody := doJSON(t, anonymous, http.MethodGet, baseURL+"/omc/api/v1/management/cpa-credential", "")
	if refused.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated cpa credential status = %d body %s", refused.StatusCode, refusedBody)
	}
}

// The reveal is a credential read: an audit store that cannot record it withholds the key.
func TestCPACredentialRevealWithholdsTheKeyWhenTheAuditFails(t *testing.T) {
	t.Parallel()
	client, baseURL, repo, _ := startPluginTestServer(t)

	if _, err := repo.SQL().Exec("DROP TABLE audit_events"); err != nil {
		t.Fatalf("drop audit_events: %v", err)
	}
	response, body := doJSON(t, client, http.MethodGet, baseURL+"/omc/api/v1/management/cpa-credential", "")
	if response.StatusCode != http.StatusInternalServerError {
		t.Fatalf("cpa credential with an unhealthy audit store status = %d body %s", response.StatusCode, body)
	}
	var refusal struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(body, &refusal); err != nil {
		t.Fatalf("cpa credential refusal is not JSON: %v (%s)", err, body)
	}
	if refusal.Code != auditWriteFailedCode || !strings.Contains(refusal.Error, "audit") {
		t.Fatalf("cpa credential refusal = %#v, want an audit error with code %q", refusal, auditWriteFailedCode)
	}
	if strings.Contains(string(body), "cpa-secret-key") {
		t.Fatalf("cpa credential leaked the stored key while the audit write failed: %s", body)
	}
}
