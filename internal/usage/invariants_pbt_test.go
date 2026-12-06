package usage

import (
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"strings"
	"testing"
)

// TestCounterexampleQuotaHeaderInstantOverflow reproduces
// USAGE-QUOTA-SIGNAL-INT64-OVERFLOW: huge numeric timestamps in quota headers
// must never wrap negative or overflow downstream grace additions.
func TestCounterexampleQuotaHeaderInstantOverflow(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"1e20", "9223372036854775807", "9999999999999999999", "9999999999999999"} {
		ms := parseHeaderInstantMS(raw)
		if ms < 0 {
			t.Errorf("parseHeaderInstantMS(%q) wrapped negative: %d", raw, ms)
		}
		if ms > maxHeaderInstantMS {
			t.Errorf("parseHeaderInstantMS(%q) = %d exceeds safe upper bound %d", raw, ms, maxHeaderInstantMS)
		}
	}
}

const maxHeaderInstantMS = 1_000_000_000_000_000

// TestPBTResponseHeadersAllowlistNeverLeaksSecrets verifies A2/A4 header
// sanitization drops arbitrary secret headers regardless of key ordering or case.
func TestPBTResponseHeadersAllowlistNeverLeaksSecrets(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(0xA201, 0x5EC2))
	canaries := []string{
		"sk-canary-secret-token-99887766",
		"Bearer eyJhbGciOiJIUzI1NiJ9.secret.sig",
		"session_id=topsecret_cookie_value",
		"ghp_canarygithubtoken1234567890",
	}
	secretHeaders := []string{"Authorization", "Set-Cookie", "Cookie", "X-Api-Key", "X-Management-Key", "Proxy-Authorization"}
	safeHeaders := []string{"cf-cache-status", "cf-ray", "x-ratelimit-remaining-requests", "anthropic-ratelimit-unified-5h-utilization"}

	for trial := 0; trial < 150; trial++ {
		hdr := make(http.Header)
		hdr.Set(safeHeaders[rng.IntN(len(safeHeaders))], "DYNAMIC")
		for _, k := range secretHeaders {
			hdr.Set(k, canaries[rng.IntN(len(canaries))])
		}
		raw, err := json.Marshal(hdr)
		if err != nil {
			t.Fatal(err)
		}
		sanitized := EncodeResponseHeaders(DecodeResponseHeaders(string(raw)))
		for _, canary := range canaries {
			if strings.Contains(sanitized, canary) {
				t.Fatalf("trial %d: sanitized response headers leaked canary %q in %s", trial, canary, sanitized)
			}
		}
		// Idempotence: sanitizing twice yields the identical string.
		if again := EncodeResponseHeaders(DecodeResponseHeaders(sanitized)); again != sanitized {
			t.Fatalf("trial %d: header sanitization not idempotent: %q != %q", trial, again, sanitized)
		}
	}
}
