package api

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

type SaveProviderKeyEntry struct {
	ConnectionPool json.RawMessage `json:"connection_pool,omitempty"`
	// DisableImageGeneration is codex-only: per-key override for
	// disable-image-generation ("inherit", "false", "true", "chat", "passthrough").
	// Omit to keep the stored per-key override untouched.
	DisableImageGeneration string `json:"disable_image_generation,omitempty"`
	APIKey                 string `json:"api_key,omitempty"`
	// AccountID sets or clears the per-key account-id (trimmed, max 256 runes, no
	// ASCII control characters). nil preserves the stored value; an empty string
	// clears it. Changing an existing key's account_id while omitting api_key
	// requires membership confirmation (expected_auth_indexes, or
	// expected_auth_index on single-key legacy native updates) or fails with HTTP
	// 409 provider_stale_identity; reload the provider and retry with current
	// membership tokens.
	AccountID *string `json:"account_id,omitempty"`
	ProxyURL  string  `json:"proxy_url,omitempty"`
	// SourceIndex names the row this draft was opened from. It keeps a rotated
	// key tied to its stored settings without sending the old credential back.
	SourceIndex *int `json:"source_index,omitempty"`
	Weight      *int `json:"weight,omitempty"`
}

type SaveProviderModelEntry struct {
	Name     string       `json:"name"`
	Alias    string       `json:"alias,omitempty"`
	Image    bool         `json:"image,omitempty"`
	Thinking *ThinkingDTO `json:"thinking,omitempty"`
	// Options is nil when the client does not edit the advanced settings, which
	// then stay as stored.
	Options *ProviderModelOptionsDTO `json:"options,omitempty"`
}

type SaveProviderRequest struct {
	isConnection        bool
	ConnectionPool      json.RawMessage `json:"connection_pool,omitempty"`
	Family              string          `json:"family"`
	ExpectedAuthIndex   string          `json:"expected_auth_index,omitempty"`
	ExpectedAuthIndexes []string        `json:"expected_auth_indexes,omitempty"`
	ExpectedName        string          `json:"expected_name,omitempty"`
	Name                string          `json:"name"`
	// AccountID is the openai-compatibility provider-level default account-id
	// inherited by keys that omit their own account-id. nil preserves the stored
	// value; a present empty string clears it.
	AccountID      *string                  `json:"account_id,omitempty"`
	BaseURL        string                   `json:"base_url"`
	Prefix         string                   `json:"prefix,omitempty"`
	Priority       *int                     `json:"priority,omitempty"`
	DisableCooling bool                     `json:"disable_cooling"`
	APIKey         string                   `json:"api_key,omitempty"`
	Keys           []SaveProviderKeyEntry   `json:"keys,omitempty"`
	Models         []string                 `json:"models,omitempty"`
	ModelEntries   []SaveProviderModelEntry `json:"model_entries,omitempty"`
	Headers        map[string]string        `json:"headers,omitempty"`
	Disabled       bool                     `json:"disabled"`
	// RuntimePolicy, when present, is authoritative for cooling, the retry count
	// and the error rules, and DisableCooling is ignored. A request without it
	// keeps the single-switch cooling edit and leaves retry and rules as stored,
	// so a client that never carried the policy cannot erase one.
	RuntimePolicy *ProviderRuntimePolicyDTO `json:"runtime_policy,omitempty"`
	// Behavior sets only the switches it names; nil leaves all of them as stored.
	Behavior *ProviderBehaviorDTO `json:"behavior,omitempty"`
	// Website is operator metadata, not a CPA field. nil means "leave the stored
	// value alone"; a present empty string clears it. That distinction is what
	// lets a rename save from a client that never carried a website field avoid
	// erasing one.
	Website *string `json:"website,omitempty"`
	// TestModel is console metadata; nil preserves it, empty selects automatic.
	TestModel *string `json:"test_model,omitempty"`
	// BalanceKey is the account key the provider's balance is read with (OpenRouter's
	// management key), stored sealed by Oh My CPA and never written to CPA. It is
	// write-only: nil keeps the stored key, a present empty string removes it.
	BalanceKey *string `json:"balance_key,omitempty"`
}

// normalizeProviderWebsite accepts only a URL this console may render as a link.
//
// The value ends up in an href, so the scheme is the security boundary: a
// javascript: or data: URL would be script execution with the session's
// authority, and a scheme-relative or relative value would silently point at
// this console instead of the provider. Anything that is not an absolute
// http/https URL with a host is refused rather than repaired.
func normalizeProviderWebsite(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", true
	}
	if len(trimmed) > maxProviderWebsiteLength {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", false
	}
	if parsed.Host == "" {
		return "", false
	}
	return parsed.String(), true
}

// resolveProviderWebsite validates the optional website field of a save request,
// reporting separately whether the field was present and whether it is usable.
// The two questions are independent: an absent field is valid input that leaves
// the stored value alone, while a present but unusable one is an error.
func resolveProviderWebsite(raw *string) (website string, isProvided bool, isValid bool) {
	if raw == nil {
		return "", false, true
	}
	normalized, ok := normalizeProviderWebsite(*raw)
	if !ok {
		return "", true, false
	}
	return normalized, true, true
}

// maxProviderWebsiteLength bounds the stored value well below the preference
// document limit, so one absurd entry cannot consume the whole map's budget.
const maxProviderWebsiteLength = 512

// maxProviderAccountIDLength matches the usage decoder's account_id bound so
// every configured label survives round-tripping through usage attribution.
const maxProviderAccountIDLength = 256

// resolveProviderAccountID trims and validates an optional account-id field.
// nil leaves the stored value untouched; a blank string clears it.
func resolveProviderAccountID(raw *string) (value string, isProvided bool, isValid bool) {
	if raw == nil {
		return "", false, true
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" {
		return "", true, true
	}
	if utf8.RuneCountInString(trimmed) > maxProviderAccountIDLength {
		return "", true, false
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", true, false
		}
	}
	return trimmed, true, true
}

func validateProviderAccountIDs(req SaveProviderRequest) error {
	if _, _, ok := resolveProviderAccountID(req.AccountID); !ok {
		return newProviderWriteError(400, "invalid account ID")
	}
	for _, key := range req.Keys {
		if _, _, ok := resolveProviderAccountID(key.AccountID); !ok {
			return newProviderWriteError(400, "invalid key account ID")
		}
	}
	return nil
}

func optionalString(value string) *string {
	trimmed := strings.TrimSpace(value)
	return &trimmed
}

// The openai-compatibility family is not a config API-key list: its entries are
// whole provider objects with their own credential list, so it keeps constants
// of its own instead of a row in providerConfigFamilies.
const (
	openAICompatibilityFamily = "openai-compatibility"
	openAICompatIDPrefix      = "openai-compat-"
)

// parseProviderID splits a positional provider id such as `meta-2` into its
// family and index. The config API-key prefixes come from the family registry,
// so a new family is addressable without touching this function.
func parseProviderID(id string) (string, int, error) {
	trimmed := strings.TrimSpace(id)
	if strings.HasPrefix(trimmed, openAICompatIDPrefix) {
		idx, err := strconv.Atoi(strings.TrimPrefix(trimmed, openAICompatIDPrefix))
		return openAICompatibilityFamily, idx, err
	}
	for _, spec := range providerConfigFamilies {
		if !strings.HasPrefix(trimmed, spec.IDPrefix) {
			continue
		}
		idx, err := strconv.Atoi(strings.TrimPrefix(trimmed, spec.IDPrefix))
		return string(spec.Family), idx, err
	}
	return "", 0, fmt.Errorf("unknown provider id format: %s", trimmed)
}
