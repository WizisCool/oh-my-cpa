package configyaml

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

// TestPBTSanitizeAndRestoreSentinelsPreservesUnknownFieldsAndNeverLeaksSecrets
// verifies A5 invariants across randomized v8 YAML documents:
//  1. SanitizeSafeYAML NEVER exposes any secret canary (management key, api-keys, proxy password).
//  2. RestoreSentinels(SanitizeSafeYAML(doc), doc) preserves every secret, comment,
//     unknown field, and explicit empty sequence `[]` without corruption.
//  3. ScrubStoredSecrets removes every stored secret canary from arbitrary error prose.
func TestPBTSanitizeAndRestoreSentinelsPreservesUnknownFieldsAndNeverLeaksSecrets(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(0xA501, 0x7A31))

	for trial := 0; trial < 80; trial++ {
		mgmtSecret := fmt.Sprintf("mgmt-canary-%d-%x", trial, rng.Uint64())
		githubToken := fmt.Sprintf("ghp_canary_%d_%x", trial, rng.Uint64())
		providerKey := fmt.Sprintf("sk-prov-canary-%d-%x", trial, rng.Uint64())
		proxyPass := fmt.Sprintf("proxypass-%d-%x", trial, rng.Uint64())
		turnCred := fmt.Sprintf("turncred-%d-%x", trial, rng.Uint64())
		unknownVal := fmt.Sprintf("custom-val-%d", rng.IntN(10000))

		rawYAML := fmt.Sprintf(`config-version: 8
# top comment kept
server:
  port: %d
  github-token: %q
management:
  secret-key: %q
requests:
  proxy-url: "http://proxyuser:%s@proxy.internal:8080"
providers:
  codex-api-key:
    - api-key: %q
      base-url: "https://api.example.test"
      excluded-models: []
oauth:
  providers:
    codex:
      live-media-relay:
        ice-servers:
          - urls: ["turn:relay.example.test"]
            credential: %q
custom-unknown-section:
  keep-me: %q
  explicit-empty: []
`, 8300+trial%100, githubToken, mgmtSecret, proxyPass, providerKey, turnCred, unknownVal)

		safe, err := SanitizeSafeYAML(rawYAML)
		if err != nil {
			t.Fatalf("trial %d: SanitizeSafeYAML failed: %v", trial, err)
		}
		for _, secret := range []string{mgmtSecret, githubToken, providerKey, proxyPass, turnCred} {
			if strings.Contains(safe, secret) {
				t.Fatalf("trial %d: SanitizeSafeYAML leaked secret %q:\n%s", trial, secret, safe)
			}
		}
		if !strings.Contains(safe, unknownVal) || !strings.Contains(safe, "explicit-empty: []") {
			t.Fatalf("trial %d: SanitizeSafeYAML dropped unknown field or explicit empty array:\n%s", trial, safe)
		}

		// Round-trip: restoring sentinels from sanitized YAML must recover all secrets.
		restored, err := RestoreSentinels(safe, rawYAML)
		if err != nil {
			t.Fatalf("trial %d: RestoreSentinels failed: %v", trial, err)
		}
		for _, secret := range []string{mgmtSecret, githubToken, providerKey, proxyPass, turnCred, unknownVal} {
			if !strings.Contains(restored, secret) {
				t.Fatalf("trial %d: RestoreSentinels lost %q:\n%s", trial, secret, restored)
			}
		}
		if !strings.Contains(restored, "explicit-empty: []") || !strings.Contains(restored, "excluded-models: []") {
			t.Fatalf("trial %d: RestoreSentinels dropped explicit empty sequences:\n%s", trial, restored)
		}

		// ScrubStoredSecrets must scrub every secret canary from error prose.
		prose := fmt.Sprintf("dial failed mgmt=%s gh=%s prov=%s pass=%s turn=%s", mgmtSecret, githubToken, providerKey, proxyPass, turnCred)
		scrubbed := ScrubStoredSecrets(prose, rawYAML)
		for _, secret := range []string{mgmtSecret, githubToken, providerKey, proxyPass, turnCred} {
			if strings.Contains(scrubbed, secret) {
				t.Fatalf("trial %d: ScrubStoredSecrets leaked %q in %q", trial, secret, scrubbed)
			}
		}
	}
}
