package providerid

import (
	"net/url"
	"slices"
	"strings"
)

// ID identifies a recognized official AI provider whose endpoint carries known
// capabilities (protocol guidance, balance/usage-limit queries, brand identity).
type ID string

const (
	IDOpenCode   ID = "opencode"
	IDDeepSeek   ID = "deepseek"
	IDOpenRouter ID = "openrouter"
)

// Spec describes one official provider recognized from its HTTPS endpoint.
type Spec struct {
	ID              ID
	DisplayName     string
	SuggestedSource string
	Hosts           []string
	PathPrefixes    []string
	SupportsBalance bool
	// BalancePathPrefixes narrows SupportsBalance to the endpoint paths whose account the
	// balance query describes. OpenCode's host serves both the Go subscription and the Zen
	// pay-as-you-go lane, and only Go reports usage limits. Empty means every path.
	BalancePathPrefixes []string
	// RequiresBalanceKey marks a provider whose account balance is read with a separate
	// account-level key (OpenRouter's management key) rather than the API keys that serve
	// requests. Balance stays off for such a provider until the operator stores that key.
	RequiresBalanceKey bool
}

var registry = []Spec{
	{
		ID:              IDOpenCode,
		DisplayName:     "OpenCode",
		SuggestedSource: "OpenCode Go",
		Hosts:           []string{"opencode.ai"},
		SupportsBalance: true,
		// Go is served at /inference/go and, for older clients, /zen/go; plain /zen is Zen.
		BalancePathPrefixes: []string{"/inference/go", "/zen/go"},
	},
	{
		ID:              IDDeepSeek,
		DisplayName:     "DeepSeek",
		SuggestedSource: "DeepSeek",
		Hosts:           []string{"api.deepseek.com"},
		SupportsBalance: true,
	},
	{
		ID:                 IDOpenRouter,
		DisplayName:        "OpenRouter",
		SuggestedSource:    "OpenRouter",
		Hosts:              []string{"openrouter.ai"},
		SupportsBalance:    true,
		RequiresBalanceKey: true,
	},
}

// Specs returns a copy of all registered official provider definitions.
func Specs() []Spec {
	out := make([]Spec, len(registry))
	for i, spec := range registry {
		out[i] = cloneSpec(spec)
	}
	return out
}

// Lookup returns the registered provider spec by ID.
func Lookup(id ID) (Spec, bool) {
	for _, spec := range registry {
		if spec.ID == id {
			return cloneSpec(spec), true
		}
	}
	return Spec{}, false
}

// ParseOfficialHTTPS validates that raw is an HTTPS URL without userinfo and
// without a non-default port, returning the parsed URL on success.
func ParseOfficialHTTPS(raw string) (*url.URL, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.User != nil {
		return nil, false
	}
	if port := parsed.Port(); port != "" && port != "443" {
		return nil, false
	}
	if normalizedHost(parsed.Hostname()) == "" {
		return nil, false
	}
	return parsed, true
}

// RecognizeEndpoint matches raw against registered official HTTPS provider endpoints. The
// returned spec's SupportsBalance describes this endpoint: it is false on a path outside the
// provider's BalancePathPrefixes.
func RecognizeEndpoint(raw string) (Spec, bool) {
	parsed, ok := ParseOfficialHTTPS(raw)
	if !ok {
		return Spec{}, false
	}
	host := normalizedHost(parsed.Hostname())
	path := strings.TrimRight(parsed.Path, "/")
	for _, spec := range registry {
		if !slices.Contains(spec.Hosts, host) {
			continue
		}
		if len(spec.PathPrefixes) > 0 && !matchesAnyPathPrefix(path, spec.PathPrefixes) {
			continue
		}
		matched := cloneSpec(spec)
		if len(spec.BalancePathPrefixes) > 0 && !matchesAnyPathPrefix(path, spec.BalancePathPrefixes) {
			matched.SupportsBalance = false
		}
		return matched, true
	}
	return Spec{}, false
}

func normalizedHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
}

func matchesAnyPathPrefix(path string, prefixes []string) bool {
	for _, prefix := range prefixes {
		clean := strings.TrimRight(prefix, "/")
		if clean == "" {
			return true
		}
		if path == clean || strings.HasPrefix(path, clean+"/") {
			return true
		}
	}
	return false
}

func cloneSpec(spec Spec) Spec {
	spec.Hosts = slices.Clone(spec.Hosts)
	spec.PathPrefixes = slices.Clone(spec.PathPrefixes)
	spec.BalancePathPrefixes = slices.Clone(spec.BalancePathPrefixes)
	return spec
}
