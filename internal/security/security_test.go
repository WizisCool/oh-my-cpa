package security

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
)

func TestPublicURLRemovesCredentialsQueryAndFragment(t *testing.T) {
	t.Parallel()
	got := PublicURL("HTTPS://user:pass@example.test/v1/?api_key=fixture#secret")
	if got != "https://example.test/v1" {
		t.Fatalf("public URL = %q", got)
	}
	for _, value := range []string{"ftp://example.test/path", "not a url"} {
		if got := PublicURL(value); got != "" {
			t.Fatalf("PublicURL(%q) = %q, want empty", value, got)
		}
	}
}

func TestFingerprintFailsClosedWithoutFingerprinter(t *testing.T) {
	t.Parallel()
	if got := FingerprintOrRedacted(nil, "test", "fixture-secret"); got != RedactedValue {
		t.Fatalf("fallback fingerprint = %q", got)
	}
	cipher, err := crypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	got := FingerprintOrRedacted(cipher, "test", "fixture-secret")
	if got == "fixture-secret" || !strings.HasPrefix(got, "hmac:") {
		t.Fatalf("fingerprint = %q", got)
	}
	if got != FingerprintOrRedacted(cipher, "test", "fixture-secret") {
		t.Fatal("fingerprint is not stable")
	}
}

func TestRedactJSONAndText(t *testing.T) {
	t.Parallel()
	raw := `{"api_key":"fixture-api-key","headers":{"Authorization":"Bearer fixture-token"},"proxy_url":"https://u:p@example.test?token=fixture-token","message":"Authorization: Bearer fixture-token"}`
	redacted, err := RedactJSON([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	text := string(redacted)
	for _, secret := range []string{"fixture-api-key", "fixture-token", "u:p", "?token="} {
		if strings.Contains(text, secret) {
			t.Fatalf("redacted JSON contains %q: %s", secret, text)
		}
	}
	if !strings.Contains(text, RedactedValue) {
		t.Fatalf("redacted JSON has no marker: %s", text)
	}
	if text := RedactText(`Authorization: Bearer fixture-token https://u:p@example.test/path?token=fixture-token`); strings.Contains(text, "fixture-token") || strings.Contains(text, "u:p") {
		t.Fatalf("redacted text = %s", text)
	}
}

func TestPrivacyProjections(t *testing.T) {
	t.Parallel()
	if got := MaskIP("10.20.30.40"); got == nil || *got != "10.20.30.0/24" {
		t.Fatalf("masked IPv4 = %v", got)
	}
	if got := MaskForwardedFor("bad, 2001:db8::1234"); got == nil || !strings.HasSuffix(*got, "/64") {
		t.Fatalf("masked forwarded-for = %v", got)
	}
	if got := MinimizeUserAgent("codex-cli/0.46 fixture-secret"); got == nil || *got != "codex-cli/0.46" {
		t.Fatalf("minimized user agent = %v", got)
	}
}

// TestMaskIPIsIdempotent pins the property the ingest path depends on: a record
// is masked twice, once by the decoder and again at the persistence boundary.
// A mask that could not be re-masked silently erased every client address,
// because the second pass answered nil for its own output and the column was
// written NULL.
func TestMaskIPIsIdempotent(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		value string
		want  string
	}{
		{"bare IPv4", "10.20.30.40", "10.20.30.0/24"},
		{"already masked IPv4", "10.20.30.0/24", "10.20.30.0/24"},
		{"IPv4 with port", "10.20.30.40:8080", "10.20.30.0/24"},
		{"bare IPv6", "2001:db8::1234", "2001:db8::/64"},
		{"already masked IPv6", "2001:db8::/64", "2001:db8::/64"},
		{"IPv6 with port", "[2001:db8::1234]:443", "2001:db8::/64"},
		// A host route is a single address, so copying the prefix through would
		// defeat the mask entirely; it is re-masked like any other address.
		{"IPv4 host route is narrowed", "10.20.30.40/32", "10.20.30.0/24"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			first := MaskIP(test.value)
			if first == nil || *first != test.want {
				t.Fatalf("MaskIP(%q) = %v, want %q", test.value, first, test.want)
			}
			second := MaskIP(*first)
			if second == nil || *second != *first {
				t.Fatalf("MaskIP is not idempotent on %q: second pass = %v", *first, second)
			}
		})
	}
	// Unusable values stay omitted rather than becoming an empty prefix.
	for _, value := range []string{"", "not-an-ip", "999.1.1.1", "10.20.30.0/999", "10.20.30.0/"} {
		if got := MaskIP(value); got != nil {
			t.Fatalf("MaskIP(%q) = %v, want nil", value, got)
		}
	}
}

// TestMaskForwardedForIsIdempotent covers the second masking pass for the
// forwarded chain, which has its own hop-selection rule to preserve.
func TestMaskForwardedForIsIdempotent(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		value string
		want  string
	}{
		{"chain uses the first hop", "10.20.30.41, 192.0.2.9", "10.20.30.0/24"},
		{"already masked chain", "10.20.30.0/24", "10.20.30.0/24"},
		{"leading unusable hop is skipped", "unknown, 192.0.2.9", "192.0.2.0/24"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			first := MaskForwardedFor(test.value)
			if first == nil || *first != test.want {
				t.Fatalf("MaskForwardedFor(%q) = %v, want %q", test.value, first, test.want)
			}
			if second := MaskForwardedFor(*first); second == nil || *second != *first {
				t.Fatalf("MaskForwardedFor is not idempotent on %q: second pass = %v", *first, second)
			}
		})
	}
	if got := MaskForwardedFor(""); got != nil {
		t.Fatalf("empty chain = %v, want nil", got)
	}
}

func TestNormalizeClientAddresses(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		value string
		want  string
	}{
		{"IPv4", "192.0.2.44", "192.0.2.44"},
		{"IPv4 with port", "192.0.2.44:43120", "192.0.2.44"},
		{"IPv6", "2001:db8::1234", "2001:db8::1234"},
		{"IPv6 with port", "[2001:db8::1234]:443", "2001:db8::1234"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got := NormalizeClientIP(test.value)
			if got == nil || *got != test.want {
				t.Fatalf("NormalizeClientIP(%q) = %v, want %q", test.value, got, test.want)
			}
		})
	}
	for _, value := range []string{"", "not-an-ip", "192.0.2.0/24", "192.0.2.44:bad"} {
		if got := NormalizeClientIP(value); got != nil {
			t.Fatalf("NormalizeClientIP(%q) = %v, want nil", value, got)
		}
	}

	chain := NormalizeForwardedFor("192.0.2.44, [2001:db8::1234]:443, unknown")
	if chain == nil || *chain != "192.0.2.44, 2001:db8::1234" {
		t.Fatalf("NormalizeForwardedFor() = %v", chain)
	}
	if got := NormalizeForwardedFor("unknown, bad"); got != nil {
		t.Fatalf("invalid forwarded chain = %v, want nil", got)
	}
}

// TestPublicEndpointAcceptsRequestLines covers the label CPA actually
// publishes. It is a method-prefixed request line, not a URL and not a bare
// path, so an endpoint-only extractor dropped it and left the field blank.
func TestPublicEndpointAcceptsRequestLines(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		value string
		want  string
	}{
		{"request line", "POST /v1/chat/completions", "POST /v1/chat/completions"},
		{"request line keeps no query", "POST /v1/chat/completions?api_key=fixture", "POST /v1/chat/completions"},
		{"bare path", "/v1/responses", "/v1/responses"},
		{"full URL", "https://user:pass@example.test/v1?token=fixture#secret", "https://example.test/v1"},
		{"lowercase method is not a request line", "post /v1/chat/completions", ""},
		{"protocol-relative path drops authority", "//user:pass@example.test/v1", "/v1"},
		// A method-prefixed authority-bearing target is refused by PublicURL (it is
		// not absolute after the method is removed), so the whole value is dropped
		// rather than leaking the credentials into the label.
		{"unstructured text", "garbage", ""},
		{"empty", "", ""},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := PublicEndpoint(test.value); got != test.want {
				t.Fatalf("PublicEndpoint(%q) = %q, want %q", test.value, got, test.want)
			}
		})
	}
	// Query data and authority credentials must never survive, whichever shape
	// carried them.
	for _, value := range []string{
		"POST /v1/chat/completions?api_key=fixture-secret",
		"https://user:pass@example.test/v1?token=fixture-secret",
		"//user:pass@example.test/v1?token=fixture-secret",
	} {
		got := PublicEndpoint(value)
		for _, secret := range []string{"fixture-secret", "user:pass", "?", "token="} {
			if strings.Contains(got, secret) {
				t.Fatalf("PublicEndpoint(%q) = %q leaked %q", value, got, secret)
			}
		}
	}
}

func TestMaskSecretKeepsOnlyRecognisableEdges(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		value string
		want  string
	}{
		{"empty", "", ""},
		{"long key keeps 8+4", "sk-1234567890abcdefghij7890", "sk-12345••••••••7890"},
		{"medium key keeps 4+2", "sk-1234567890ab", "sk-1••••••••ab"},
		// A short key exposes nothing: four of eight characters would give away
		// half the secret while still failing to identify it.
		{"short key is fully hidden", "admin", "••••••••"},
		{"short key is fully hidden", "sk-local", "••••••••"},
		{"boundary 19 runes keeps 4+2", "sk-1234567890123456", "sk-1••••••••56"},
		{"boundary 20 runes keeps 8+4", "sk-12345678901234567", "sk-12345••••••••4567"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := MaskSecret(test.value); got != test.want {
				t.Fatalf("MaskSecret(%q) = %q, want %q", test.value, got, test.want)
			}
		})
	}
	// The mask must never carry the whole secret, whatever its length.
	for _, value := range []string{"admin", "sk-local", "sk-1234567890ab", "sk-1234567890abcdefghij7890"} {
		if masked := MaskSecret(value); masked == value {
			t.Fatalf("MaskSecret(%q) leaked the value unchanged", value)
		}
	}
	// A short secret must not survive in any form, not even a single rune.
	for _, value := range []string{"admin", "root", "k", "a-1"} {
		if masked := MaskSecret(value); masked != maskRun {
			t.Fatalf("MaskSecret(%q) = %q, want a full mask", value, masked)
		}
	}
	// Every mask is recognised as one, and the filler is not a letter run.
	for _, value := range []string{"admin", "sk-1234567890ab", "sk-1234567890abcdefghij7890"} {
		if masked := MaskSecret(value); !IsMask(masked) {
			t.Fatalf("IsMask(%q) = false for a mask", masked)
		}
	}
	// IsMask is a shape check, so it accepts the legacy filler too: rows written
	// before the switch must stay reinsertable. It does not prove a value is not
	// a secret, because a credential may contain the filler itself.
	for _, value := range []string{"••••••••", "sk-12345••••••••7890", "xxxxxxx", "sk-12345xxxxxxx7890"} {
		if !IsMask(value) {
			t.Fatalf("IsMask(%q) = false for a supported mask shape", value)
		}
	}
	for _, raw := range []string{"", "   ", "sk-1234567890abcdefghij7890", "has space••••••••", "tab\t••••••••", "line\n••••••••"} {
		if IsMask(raw) {
			t.Fatalf("IsMask(%q) accepted a non-mask", raw)
		}
	}
	// NormalizeMask converts only the filler and keeps the visible edges; it is
	// a display convenience, never a way to reconstruct a secret.
	for _, test := range []struct{ in, want string }{
		{"", ""},
		{"sk-12345xxxxxxx7890", "sk-12345••••••••7890"},
		{"sk-1xxxxxxxab", "sk-1••••••••ab"},
		{"xxxxxxx", "••••••••"},
		{"sk-12345••••••••7890", "sk-12345••••••••7890"},
		{"sk-raw-secret-value", "sk-raw-secret-value"},
		{"hmac:12345678901234567890", "hmac:12345678901234567890"},
	} {
		if got := NormalizeMask(test.in); got != test.want {
			t.Fatalf("NormalizeMask(%q) = %q, want %q", test.in, got, test.want)
		}
	}
}

// TestRedactTextCatchesBareVendorPrefixes covers the case where a credential arrives inside a
// message and nothing else marks it as one - no key, no header, no URL.
//
// The pattern matched only a hyphenated separator, so `ghp_...` passed through unredacted. That is
// the shape a GitHub API error would actually carry, and this feature's feed errors are persisted
// and logged, so the gap reached both a database column and a log line. The prefixes alternate now
// because the real ones do: `sk-` for OpenAI and Anthropic, `ghp_`/`gho_`/`ghs_` for GitHub,
// `glpat-` for GitLab, `xoxb-` for Slack.
func TestRedactTextCatchesBareVendorPrefixes(t *testing.T) {
	t.Parallel()
	redacted := []string{
		"upstream refused ghp_ABCDEFGHIJKLMNOPQRST",
		"upstream refused gho_ABCDEFGHIJKLMNOPQRST",
		"upstream refused ghs_ABCDEFGHIJKLMNOPQRST",
		"upstream refused sk-abcdefghijklmnopqrst",
		"upstream refused sk-proj-abcdefghijklmnop",
		"upstream refused glpat-abcdefghijklmnop",
		"upstream refused xoxb-1234567890-abcdef",
		// Fine-grained PATs carry an underscore-bearing payload, which the coarse rule does not
		// cover: the shape GitHub issues today for scoped tokens.
		"upstream refused github_pat_11ABCDEFG0abcdefghij_klmnopqrstuvwxyz1234567890ABCDEF",
	}
	for _, input := range redacted {
		if got := RedactText(input); got == input {
			t.Errorf("RedactText(%q) left the credential in place", input)
		} else if !strings.Contains(got, RedactedValue) {
			t.Errorf("RedactText(%q) = %q, want it to contain %q", input, got, RedactedValue)
		}
	}

	// The negative controls: prose and ordinary URLs must survive untouched, or the pattern would
	// be corrupting diagnostics rather than protecting them.
	untouched := []string{
		"normal prose about a ghp token",
		"see https://example.test/path for details",
		"the request failed after 3 attempts",
	}
	for _, input := range untouched {
		if got := RedactText(input); got != input {
			t.Errorf("RedactText(%q) = %q, want it unchanged", input, got)
		}
	}
}

// RedactText skips a pattern when its input lacks the literal the pattern needs. The
// skip must never change the result, so the output is compared with every pattern
// applied unconditionally, including the case-fold spellings a byte check could miss.
func FuzzRedactTextSkipsOnlyPatternsThatCannotMatch(f *testing.F) {
	for _, value := range []string{
		"x-request-id", "BEARER abc.def", "bEaReR\ttoken", "token=abc", "api_key: \"v\"", "ghp_abcdefghijk",
		"sk-abcdefghijk", "https://user:pass@example.test/?q=1", "Authorization: Basic abc", "ſecret=1", "toKen=1",
		"retry after 3s",
	} {
		f.Add(value)
	}
	f.Fuzz(func(t *testing.T, value string) {
		want := headerSecretPattern.ReplaceAllString(value, `${1}`+RedactedValue)
		want = bearerPattern.ReplaceAllString(want, "Bearer "+RedactedValue)
		want = keyValueSecretPattern.ReplaceAllString(want, `${1}`+RedactedValue)
		want = apiKeyPrefixPattern.ReplaceAllString(want, RedactedValue)
		want = urlTokenPattern.ReplaceAllStringFunc(want, func(raw string) string {
			if safe := PublicURL(raw); safe != "" {
				return safe
			}
			return RedactedValue
		})
		want = stripControl(want)
		if got := RedactText(value); got != want {
			t.Fatalf("RedactText(%q) = %q, want %q", value, got, want)
		}
	})
}

func FuzzPublicURLRemovesAuthoritySecrets(f *testing.F) {
	for _, value := range []string{"HTTPS://user:pass@example.test/v1?token=secret#fragment", "//host/path", "mailto:secret@example.test", "https://example.test/%2F"} {
		f.Add(value)
	}
	f.Fuzz(func(t *testing.T, value string) {
		public := PublicURL(value)
		if public == "" {
			return
		}
		parsed, err := url.Parse(public)
		if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.ForceQuery {
			t.Fatalf("public URL retained request-specific data: %q", public)
		}
		if parsed.Scheme != "http" && parsed.Scheme != "https" {
			t.Fatalf("unexpected public scheme: %q", parsed.Scheme)
		}
	})
}

func FuzzRedactJSONPreservesShapeAndRemovesKnownSecrets(f *testing.F) {
	f.Add("ordinary note")
	f.Add("Authorization: Bearer fixture-secret")
	f.Add("quoted \" text and controls\n")
	f.Fuzz(func(t *testing.T, note string) {
		const secret = "fixture-fuzz-sensitive-value"
		payload, err := json.Marshal(map[string]any{"api_key": secret, "note": note, "nested": []any{map[string]string{"token": secret}}})
		if err != nil {
			t.Fatal(err)
		}
		redacted, err := RedactJSON(payload, secret)
		if err != nil || !json.Valid(redacted) || strings.Contains(string(redacted), secret) {
			t.Fatalf("redaction violated JSON or secret boundary: %v", err)
		}
		var document map[string]any
		if err := json.Unmarshal(redacted, &document); err != nil || len(document) != 3 {
			t.Fatal("redaction changed the document shape")
		}
	})
}
