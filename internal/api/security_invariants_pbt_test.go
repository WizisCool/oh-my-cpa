package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestCounterexamplePricingWritesFailClosedBeforeMutatingOnAuditFailure verifies
// PRICING-AUDIT-ORDER-ASYMMETRY is closed: when audit_events cannot be written,
// all 4 pricing write endpoints return 500 and NEVER invoke the pricing mutator.
func TestCounterexamplePricingWritesFailClosedBeforeMutatingOnAuditFailure(t *testing.T) {
	t.Parallel()
	fake := &fakePricing{}
	client, baseURL, repo := startDashboardTestServer(t, nil, func(handler *Handler) {
		handler.SetPricing(fake)
	})
	if _, err := repo.SQL().Exec(`CREATE TRIGGER deny_audit_insert BEFORE INSERT ON audit_events BEGIN SELECT RAISE(FAIL, 'simulated audit I/O error'); END`); err != nil {
		t.Fatalf("install deny_audit_insert trigger: %v", err)
	}

	cases := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"update model", http.MethodPut, "/omc/api/v1/pricing/models/gpt-5", `{"mode":"custom","prompt_price_per_1m":1,"completion_price_per_1m":2,"price_multiplier":1}`},
		{"delete model", http.MethodDelete, "/omc/api/v1/pricing/models/gpt-5", ""},
		{"update channel", http.MethodPut, "/omc/api/v1/pricing/channels/relay", `{"multiplier":0.5}`},
		{"delete channel", http.MethodDelete, "/omc/api/v1/pricing/channels/relay", ""},
	}
	for _, tc := range cases {
		var bodyReader *strings.Reader
		if tc.body != "" {
			bodyReader = strings.NewReader(tc.body)
		} else {
			bodyReader = strings.NewReader("")
		}
		req, err := http.NewRequest(tc.method, baseURL+tc.path, bodyReader)
		if err != nil {
			t.Fatalf("%s: NewRequest: %v", tc.name, err)
		}
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Origin", baseURL)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s: Do: %v", tc.name, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusInternalServerError {
			t.Errorf("%s: status = %d, want 500 when audit fails", tc.name, resp.StatusCode)
		}
	}
	if len(fake.changes) != 0 || len(fake.deleted) != 0 || len(fake.channelSets) != 0 || len(fake.channelDels) != 0 {
		t.Fatalf("PRICING-AUDIT-ORDER-ASYMMETRY: pricing state mutated despite audit failure: changes=%d deleted=%d channelSets=%d channelDels=%d",
			len(fake.changes), len(fake.deleted), len(fake.channelSets), len(fake.channelDels))
	}
}

// TestPBTDecodeManagementJSONBodyLimitBoundary verifies A8: payloads of exact
// size L succeed while L+1 bytes fail deterministically with 413 Request Entity Too Large.
func TestPBTDecodeManagementJSONBodyLimitBoundary(t *testing.T) {
	t.Parallel()
	type payload struct {
		Note string `json:"note"`
	}
	for _, limit := range []int64{32, 64, 256, 1024} {
		prefix := `{"note":"`
		suffix := `"}`
		exactPad := int(limit) - len(prefix) - len(suffix)
		if exactPad < 0 {
			continue
		}
		exactBody := prefix + strings.Repeat("a", exactPad) + suffix
		overBody := prefix + strings.Repeat("a", exactPad+1) + suffix

		// Exact L bytes: MUST decode cleanly.
		var dst payload
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/test", bytes.NewBufferString(exactBody))
		if err := decodeManagementJSON(rec, req, limit, &dst); err != nil {
			t.Fatalf("limit=%d exact len=%d failed: %v (status=%d)", limit, len(exactBody), err, rec.Code)
		}
		if len(dst.Note) != exactPad {
			t.Fatalf("limit=%d decoded note len=%d, want %d", limit, len(dst.Note), exactPad)
		}

		// Exact L+1 bytes: MUST fail with 413.
		var dstOver payload
		recOver := httptest.NewRecorder()
		reqOver := httptest.NewRequest(http.MethodPost, "/api/test", bytes.NewBufferString(overBody))
		if err := decodeManagementJSON(recOver, reqOver, limit, &dstOver); err == nil {
			t.Fatalf("limit=%d over len=%d unexpectedly succeeded", limit, len(overBody))
		}
		if recOver.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("limit=%d over len=%d status=%d, want 413", limit, len(overBody), recOver.Code)
		}
	}
}
