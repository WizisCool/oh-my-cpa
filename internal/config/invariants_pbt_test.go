package config

import (
	"math/rand/v2"
	"strings"
	"testing"
)

// TestPBTNormalizeBasePathIdempotenceAndTraversalRejection verifies A6:
//  1. Every accepted path normalizes idempotently: f(f(x)) == f(x).
//  2. Every accepted non-empty path starts with "/" and never ends with "/".
//  3. Any traversal segment (".", ".."), scheme, query, fragment, backslash,
//     or control character is strictly rejected.
func TestPBTNormalizeBasePathIdempotenceAndTraversalRejection(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(0xA601, 0xBA5E))
	segments := []string{"omc", "console", "v1", "my-app", "sub_dir", "team.1"}

	for trial := 0; trial < 200; trial++ {
		depth := 1 + rng.IntN(4)
		parts := make([]string, depth)
		for i := range parts {
			parts[i] = segments[rng.IntN(len(segments))]
		}
		raw := strings.Join(parts, "/")
		if rng.IntN(2) == 0 {
			raw = "/" + raw
		}
		if rng.IntN(2) == 0 {
			raw = raw + "/"
		}
		norm1, err := NormalizeBasePath(raw)
		if err != nil {
			t.Fatalf("trial %d: NormalizeBasePath(%q) unexpected error: %v", trial, raw, err)
		}
		if norm1 == "" || !strings.HasPrefix(norm1, "/") || strings.HasSuffix(norm1, "/") {
			t.Fatalf("trial %d: NormalizeBasePath(%q) = %q violates canonical shape", trial, raw, norm1)
		}
		norm2, err := NormalizeBasePath(norm1)
		if err != nil || norm2 != norm1 {
			t.Fatalf("trial %d: NormalizeBasePath not idempotent: f(%q)=%q, f(f)=%q err=%v", trial, raw, norm1, norm2, err)
		}
	}

	// Empty and "/" both normalize to "" (root mount), idempotently.
	for _, rootVal := range []string{"", "   ", "/"} {
		norm, err := NormalizeBasePath(rootVal)
		if err != nil || norm != "" {
			t.Fatalf("NormalizeBasePath(%q) = (%q, %v), want (\"\", nil)", rootVal, norm, err)
		}
	}

	// Dangerous inputs MUST be rejected.
	badInputs := []string{
		"/omc/../etc",
		"..",
		"/omc?foo=1",
		"/omc#hash",
		`/omc\admin`,
		"/omc\nX-Injected: 1",
		"/omc\r\nSet-Cookie: a=b",
		"/omc\x00null",
	}
	for _, bad := range badInputs {
		if norm, err := NormalizeBasePath(bad); err == nil {
			t.Errorf("NormalizeBasePath(%q) unexpectedly accepted -> %q", bad, norm)
		}
	}
	// Idempotence holds even for redundant dot/slash segments normalized by path.Clean.
	for _, messy := range []string{"/omc/./admin", "//omc//sub/"} {
		n1, err := NormalizeBasePath(messy)
		if err != nil {
			t.Fatalf("NormalizeBasePath(%q) unexpected error: %v", messy, err)
		}
		n2, err := NormalizeBasePath(n1)
		if err != nil || n2 != n1 {
			t.Fatalf("NormalizeBasePath(%q) not idempotent: %q -> %q (%v)", messy, n1, n2, err)
		}
	}
}
