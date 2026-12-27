package management

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/net/http/httpguts"
)

type OAuthAuthURLResponse struct {
	TargetAuthID string `json:"target_auth_id,omitempty"`
	URL          string `json:"url"`
	State        string `json:"state,omitempty"`
	// Flow is CPA's own label for the authorization shape: "device" for the
	// RFC 8628 device-code providers (Kimi, Meta Muse, GitHub Copilot), absent
	// for flows the browser completes through a redirect. The console uses it to
	// decide whether a pasted callback belongs on the card at all.
	Flow string `json:"flow,omitempty"`
	// UserCode is the short code the operator types on the vendor's device
	// page. It is presented to the operator only, never persisted.
	UserCode string `json:"user_code,omitempty"`
	// ExpiresIn is the device grant's lifetime in seconds; zero when CPA did
	// not report one.
	ExpiresIn int `json:"expires_in,omitempty"`
}

// usesLoopbackCallback answers whether CPA should be asked to open its loopback
// callback forwarder for this provider: the registry rows whose redirect targets a
// local listener. The device-code providers answer no, because they have no redirect
// for a forwarder to receive, and a plugin provider answers no because only a
// built-in can declare the flag - its route belongs to the plugin.
func usesLoopbackCallback(provider string) bool {
	registered, ok := LookupOAuthProvider(provider)
	return ok && registered.UsesLoopbackCallback
}

var (
	ErrInvalidOAuthProxy            = errors.New("invalid OAuth proxy URL")
	ErrOAuthProxyUpgradeRequired    = errors.New("session proxy selection requires a CPA upgrade")
	ErrOAuthRecoveryUpgradeRequired = errors.New("targeted credential recovery requires a CPA upgrade")
	ErrInvalidOAuthTarget           = errors.New("invalid OAuth recovery target")
	ErrOAuthStartFailed             = errors.New("CPA OAuth start failed")
)

// NormalizeOAuthProxyURL matches CPA's concrete session-proxy contract, not its
// global direct/inherit settings. Errors deliberately never contain the input.
func NormalizeOAuthProxyURL(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", nil
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return "", ErrInvalidOAuthProxy
	}
	switch parsed.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", ErrInvalidOAuthProxy
	}
	if strings.TrimSpace(parsed.Hostname()) == "" || strings.HasSuffix(parsed.Host, ":") || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") {
		return "", ErrInvalidOAuthProxy
	}
	port := parsed.Port()
	if port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return "", ErrInvalidOAuthProxy
		}
	}
	if (parsed.Scheme == "socks5" || parsed.Scheme == "socks5h") && port == "" {
		return "", ErrInvalidOAuthProxy
	}
	return value, nil
}

type OAuthStartOptions struct {
	ProxyURL  string `json:"proxy_url,omitempty"`
	Name      string `json:"name,omitempty"`
	AuthIndex string `json:"auth_index,omitempty"`
	Verify    bool   `json:"verify"`
}

func (c *Client) OAuthAuthURL(ctx context.Context, provider string, options OAuthStartOptions) (OAuthAuthURLResponse, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	var response OAuthAuthURLResponse
	proxyURL, err := NormalizeOAuthProxyURL(options.ProxyURL)
	if err != nil {
		return response, err
	}
	isTargeted := options.Name != "" || options.AuthIndex != ""
	if options.Verify && !isTargeted {
		return response, ErrInvalidOAuthTarget
	}
	if proxyURL != "" || isTargeted {
		var verify *bool
		if isTargeted {
			verify = &options.Verify
		}
		body := struct {
			Provider  string `json:"provider"`
			ProxyURL  string `json:"proxy_url,omitempty"`
			Name      string `json:"name,omitempty"`
			AuthIndex string `json:"auth_index,omitempty"`
			Verify    *bool  `json:"verify,omitempty"`
			IsWebUI   bool   `json:"is_webui,omitempty"`
		}{loginProviderFor(provider), proxyURL, options.Name, options.AuthIndex, verify, usesLoopbackCallback(provider)}
		if err := c.doJSONBody(ctx, http.MethodPost, "/oauth/auth-url", body, &response); err != nil {
			// CPA and transports can reflect secret-bearing input. Keep status classes,
			// never their free-form bodies or causes, across the adapter boundary.
			if IsMissingCapability(err) {
				if isTargeted {
					return OAuthAuthURLResponse{}, ErrOAuthRecoveryUpgradeRequired
				}
				return OAuthAuthURLResponse{}, ErrOAuthProxyUpgradeRequired
			}
			var upstream *HTTPError
			if errors.As(err, &upstream) {
				return OAuthAuthURLResponse{}, &HTTPError{StatusCode: upstream.StatusCode}
			}
			if errors.Is(err, ErrManagementV8Required) || errors.Is(err, ErrManagementDisabled) {
				return OAuthAuthURLResponse{}, err
			}
			return OAuthAuthURLResponse{}, ErrOAuthStartFailed
		}
		if (isTargeted && strings.TrimSpace(response.State) == "") || (proxyURL != "" && reflectsOAuthProxy(response, proxyURL)) {
			return OAuthAuthURLResponse{}, ErrOAuthStartFailed
		}
		if isTargeted && strings.TrimSpace(response.TargetAuthID) == "" {
			return OAuthAuthURLResponse{}, ErrOAuthRecoveryUpgradeRequired
		}
		return response, nil
	}
	query := url.Values{"provider": []string{loginProviderFor(provider)}}
	if usesLoopbackCallback(provider) {
		query.Set("is_webui", "true")
	}
	endpoint := "/oauth/auth-url?" + query.Encode()
	if err := c.DoJSON(ctx, http.MethodGet, endpoint, &response); err != nil {
		return OAuthAuthURLResponse{}, safeCredentialError(err)
	}
	return response, nil
}

// CPA's DTO remains the response allowlist. This extra guard rejects a
// reflected proxy URL or structured userinfo, including query-encoded forms.
func reflectsOAuthProxy(response OAuthAuthURLResponse, proxyURL string) bool {
	parsed, _ := url.Parse(proxyURL)
	markers := []string{proxyURL}
	if parsed.User != nil {
		userinfo := parsed.User.String() + "@"
		decoded, _ := url.QueryUnescape(userinfo)
		markers = append(markers, userinfo, decoded)
	}
	for _, value := range []string{response.URL, response.State, response.Flow, response.UserCode} {
		decoded, _ := url.QueryUnescape(value)
		for _, marker := range markers {
			if strings.Contains(value, marker) || strings.Contains(decoded, marker) {
				return true
			}
		}
	}
	return false
}

// BindSIWC delegates token exchange and credential preservation entirely to CPA.
func (c *Client) BindSIWC(ctx context.Context, name string) (OAuthAuthURLResponse, error) {
	var response OAuthAuthURLResponse
	err := c.doJSONBody(ctx, http.MethodPost, "/oauth/siwc/bind", map[string]string{"name": name}, &response)
	return response, err
}

// SubmitSIWCCallback preserves CPA's conflicts instead of reconciling them as
// ordinary login's automatic-loopback callback race.
func (c *Client) SubmitSIWCCallback(ctx context.Context, redirectURL string) error {
	if err := c.doJSONBody(ctx, http.MethodPost, "/oauth/callback", map[string]string{"provider": "codex", "redirect_url": redirectURL}, nil); err != nil {
		if writeMayHaveMutatedCPA(err) {
			c.invalidateAuthFilesCache()
		}
		return err
	}
	c.invalidateAuthFilesCache()
	return nil
}

type OAuthStatusResponse struct {
	Status            string `json:"status"`
	Message           string `json:"message,omitempty"`
	Error             string `json:"error,omitempty"`
	AuthID            string `json:"auth_id,omitempty"`
	Saved             *bool  `json:"saved,omitempty"`
	Adopted           *bool  `json:"adopted,omitempty"`
	RecoveryStage     string `json:"recovery_stage,omitempty"`
	RenewalState      string `json:"renewal_state,omitempty"`
	RequiresSignIn    *bool  `json:"requires_sign_in,omitempty"`
	InferenceVerified *bool  `json:"inference_verified,omitempty"`
	RenewalVerified   *bool  `json:"renewal_verified,omitempty"`
	QuotaBlocked      *bool  `json:"quota_blocked,omitempty"`
	AdoptionError     string `json:"adoption_error,omitempty"`
	VerificationError string `json:"verification_error,omitempty"`
}

func (c *Client) OAuthStatus(ctx context.Context, sessionID string) (OAuthStatusResponse, error) {
	var response OAuthStatusResponse
	endpoint := "/oauth/status"
	token := strings.TrimSpace(sessionID)
	if token != "" {
		endpoint += "?state=" + url.QueryEscape(token) + "&session_id=" + url.QueryEscape(token)
	}
	if err := c.DoJSON(ctx, http.MethodGet, endpoint, &response); err != nil {
		return OAuthStatusResponse{}, safeCredentialError(err)
	}
	if isOAuthCompletedStatus(response.Status) {
		c.invalidateAuthFilesCache()
	}
	return response, nil
}

// OAuthCancelResult reports whether CPA actually dropped the pending session.
//
// A session that already completed or expired cannot be cancelled, and CPA
// answers those with `cancelled:false` while the credential may already be
// saved. Reporting plain success there would tell the operator a sign-in was
// abandoned that in fact produced a credential.
type OAuthCancelResult struct {
	Cancelled bool `json:"cancelled"`
}

func (c *Client) CancelOAuthSession(ctx context.Context, sessionID string) (OAuthCancelResult, error) {
	endpoint := "/oauth/session"
	token := strings.TrimSpace(sessionID)
	if token != "" {
		endpoint += "?state=" + url.QueryEscape(token) + "&session_id=" + url.QueryEscape(token)
	}
	var response OAuthCancelResult
	if err := c.DoJSON(ctx, http.MethodDelete, endpoint, &response); err != nil {
		return OAuthCancelResult{}, safeCredentialError(err)
	}
	return response, nil
}

type OAuthCallbackResult struct {
	Completed bool                 `json:"completed"`
	Status    *OAuthStatusResponse `json:"-"`
}

func (c *Client) OAuthCallbackRedirect(ctx context.Context, provider, redirectURL string) (OAuthCallbackResult, error) {
	body := map[string]string{
		"provider":     strings.TrimSpace(provider),
		"redirect_url": strings.TrimSpace(redirectURL),
	}
	if err := c.doJSONBody(ctx, http.MethodPost, "/oauth/callback", body, nil); err != nil {
		// CPA auto-callback (browser redirect to :8317/<provider>/callback) may
		// have completed the flow before this manual submission arrives. In
		// that case CPA answers 409 "already completed" while the credential
		// is already saved. Re-read the session status so the facade can
		// report idempotent success instead of a misleading failure.
		var httpErr *HTTPError
		if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusConflict {
			if state := oauthCallbackState(redirectURL); state != "" {
				if status, statusErr := c.OAuthStatus(ctx, state); statusErr == nil && isOAuthCompletedStatus(status.Status) {
					return OAuthCallbackResult{Completed: true, Status: &status}, nil
				}
			}
		}
		if writeMayHaveMutatedCPA(err) {
			c.invalidateAuthFilesCache()
		}
		return OAuthCallbackResult{}, safeCredentialError(err)
	}
	c.invalidateAuthFilesCache()
	return OAuthCallbackResult{}, nil
}

// oauthCallbackState extracts the OAuth session state from a provider
// redirect URL. CPA binds the session to `state`, so only it can identify
// the session for the completion re-check.
func oauthCallbackState(redirectURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(redirectURL))
	if err != nil || parsed == nil {
		return ""
	}
	return strings.TrimSpace(parsed.Query().Get("state"))
}

// isOAuthCompletedStatus reports whether a CPA get-auth-status response
// means the credential exchange already finished. CPA variants use either
// "ok" (official) or "success" (historical alias); "wait"/"pending" mean
// the flow is still in flight.
func isOAuthCompletedStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ok", "success":
		return true
	default:
		return false
	}
}

// OAuthModelAlias is the non-secret global model mapping CPA applies to
// OAuth/file-backed credentials.
type OAuthModelAlias struct {
	OpenAPI      *bool  `json:"openapi,omitempty"`
	Name         string `json:"name"`
	Alias        string `json:"alias"`
	Fork         bool   `json:"fork,omitempty"`
	DisplayName  string `json:"display-name,omitempty"`
	ForceMapping bool   `json:"force-mapping,omitempty"`
}

// OAUTH_MODEL_ALIAS_PATH is where v8 keeps the OAuth model aliases, one list
// per provider.
var OAUTH_MODEL_ALIAS_PATH = []string{"oauth", "model-alias"}

// OAuthModelAliases reads CPA's global OAuth model alias map as CPA applies
// it: the stored lists pass through the same cleanup CPA runs when it loads
// them (see sanitizeOAuthModelAliases).
func (c *Client) OAuthModelAliases(ctx context.Context) (map[string][]OAuthModelAlias, error) {
	aliases, _, err := c.oauthModelAliasesWithMeta(ctx)
	return aliases, err
}

func (c *Client) oauthModelAliasesWithMeta(ctx context.Context) (map[string][]OAuthModelAlias, ResponseMeta, error) {
	readSeq := c.configReadSeq()
	var stored map[string][]OAuthModelAlias
	_, meta, err := c.configValueAtWithMeta(ctx, OAUTH_MODEL_ALIAS_PATH, &stored)
	if err != nil {
		return nil, meta, err
	}
	aliases := sanitizeOAuthModelAliases(stored)
	c.observeConfigETagIfSeq(meta.Header.Get("ETag"), readSeq)
	return aliases, meta, nil
}

// ResolveOAuthModelAlias returns the upstream model a credential's call point reaches. Rules are
// ordered as CPA resolves them: the credential's own before its provider's, first match wins.
// A call point no rule renames is its own upstream.
func ResolveOAuthModelAlias(callPoint string, rules []OAuthModelAlias) string {
	for _, rule := range rules {
		if strings.EqualFold(rule.Alias, callPoint) {
			return rule.Name
		}
	}
	return callPoint
}

// StripModelPrefix removes a configured credential prefix ("team/model" -> "model")
// matching CPA's case-insensitive prefix stripping before alias resolution.
func StripModelPrefix(modelID, prefix string) (string, bool) {
	modelID = strings.TrimSpace(modelID)
	prefix = strings.Trim(strings.TrimSpace(prefix), "/")
	if prefix == "" || len(modelID) <= len(prefix)+1 {
		return modelID, false
	}
	if !strings.EqualFold(modelID[:len(prefix)], prefix) || modelID[len(prefix)] != '/' {
		return modelID, false
	}
	stripped := strings.TrimSpace(modelID[len(prefix)+1:])
	if stripped == "" {
		return modelID, false
	}
	return stripped, true
}

// sanitizeOAuthModelAliases mirrors CPA's SanitizeOAuthModelAlias: providers
// are lower-cased, and an alias without a name, equal to its model verbatim or
// repeated within a provider is ignored. The stored document is what the operator
// wrote; this is what the gateway uses.
func sanitizeOAuthModelAliases(stored map[string][]OAuthModelAlias) map[string][]OAuthModelAlias {
	providers := make([]string, 0, len(stored))
	for provider := range stored {
		providers = append(providers, provider)
	}
	sort.Strings(providers)
	out := map[string][]OAuthModelAlias{}
	for _, rawProvider := range providers {
		provider := strings.ToLower(strings.TrimSpace(rawProvider))
		if provider == "" || out[provider] != nil {
			continue
		}
		if clean := sanitizeOAuthModelAliasList(stored[rawProvider]); len(clean) > 0 {
			out[provider] = clean
		}
	}
	return out
}

// sanitizeOAuthModelAliasList applies that same cleanup to one alias list, which
// is the shape a single credential stores.
func sanitizeOAuthModelAliasList(entries []OAuthModelAlias) []OAuthModelAlias {
	seen := map[string]bool{}
	var clean []OAuthModelAlias
	for _, entry := range entries {
		name, alias := strings.TrimSpace(entry.Name), strings.TrimSpace(entry.Alias)
		if name == "" || alias == "" || name == alias || seen[strings.ToLower(alias)] {
			continue
		}
		seen[strings.ToLower(alias)] = true
		clean = append(clean, OAuthModelAlias{
			Name:         name,
			Alias:        alias,
			Fork:         entry.Fork,
			DisplayName:  strings.TrimSpace(entry.DisplayName),
			ForceMapping: entry.ForceMapping, OpenAPI: entry.OpenAPI,
		})
	}
	return clean
}

// CredentialModelAliases reads the aliases CPA resolves for one credential
// before its provider's rules. They exist only in the credential file: the
// management list does not project them, and no endpoint answers for them. The
// file is downloaded for this read alone, so only the alias metadata is decoded
// and the credential's own material is dropped with the buffer.
func (c *Client) CredentialModelAliases(ctx context.Context, name string) ([]OAuthModelAlias, error) {
	meta, err := c.credentialCatalogMeta(ctx, name)
	return meta.aliases, err
}

const maxCredentialUserAgentRunes = 4096

// ExtractAuthFileUserAgent extracts a sanitized User-Agent override from a
// stored credential JSON document's top-level "headers" map. Only the
// User-Agent header is read; every other header and secret field is ignored.
func ExtractAuthFileUserAgent(data []byte) string {
	var document struct {
		Headers json.RawMessage `json:"headers"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		return ""
	}
	return extractHeaderUserAgent(document.Headers)
}

func extractHeaderUserAgent(raw json.RawMessage) string {
	trimmedRaw := bytes.TrimSpace(raw)
	if len(trimmedRaw) == 0 || trimmedRaw[0] != '{' {
		return ""
	}
	var headers map[string]any
	if err := json.Unmarshal(trimmedRaw, &headers); err != nil || len(headers) == 0 {
		return ""
	}
	if rawValue, ok := headers["User-Agent"]; ok {
		if ua, valid := sanitizeCredentialUserAgent(rawValue); valid {
			return ua
		}
	}
	var matchingKeys []string
	for key := range headers {
		if key == "User-Agent" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(key), "User-Agent") {
			matchingKeys = append(matchingKeys, key)
		}
	}
	slices.Sort(matchingKeys)
	for _, key := range matchingKeys {
		if ua, valid := sanitizeCredentialUserAgent(headers[key]); valid {
			return ua
		}
	}
	return ""
}

func sanitizeCredentialUserAgent(raw any) (string, bool) {
	text, ok := raw.(string)
	if !ok {
		return "", false
	}
	ua := strings.TrimSpace(text)
	if ua == "" || len([]rune(ua)) > maxCredentialUserAgentRunes || !httpguts.ValidHeaderFieldValue(ua) {
		return "", false
	}
	return ua, true
}

// credentialCatalogMeta reads non-secret credential-local routing metadata
// (model aliases, prefix, and sanitized User-Agent header override) in a single
// download, zeroing the credential bytes before returning.
func (c *Client) credentialCatalogMeta(ctx context.Context, name string) (credentialMetaResult, error) {
	data, _, err := c.DownloadAuthFile(ctx, name)
	defer clear(data)
	if err != nil {
		return credentialMetaResult{}, err
	}
	var document struct {
		ModelAliases       []OAuthModelAlias `json:"model_aliases"`
		LegacyModelAliases []OAuthModelAlias `json:"model-aliases"`
		Prefix             string            `json:"prefix"`
		Headers            json.RawMessage   `json:"headers"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		return credentialMetaResult{}, fmt.Errorf("decode credential model aliases: %w", err)
	}
	rawAliases := document.ModelAliases
	if len(rawAliases) == 0 && len(document.LegacyModelAliases) > 0 {
		rawAliases = document.LegacyModelAliases
	}
	return credentialMetaResult{
		aliases:   sanitizeOAuthModelAliasList(rawAliases),
		prefix:    strings.Trim(strings.TrimSpace(document.Prefix), "/"),
		userAgent: extractHeaderUserAgent(document.Headers),
	}, nil
}

func canonicalOAuthConfigProviderKey(raw string) string {
	provider := strings.ToLower(strings.TrimSpace(raw))
	provider = strings.ReplaceAll(provider, "_", "-")
	switch provider {
	case "anti-gravity":
		return "antigravity"
	case "grok", "x-ai", "x.ai":
		return "xai"
	case "google-ai-ultra":
		return "google-ultra"
	default:
		return provider
	}
}

func equivalentStoredProviderKeys[V any](stored map[string]V, canonical string) []string {
	var stale []string
	for storedProvider := range stored {
		if storedProvider != canonical && canonicalOAuthConfigProviderKey(storedProvider) == canonical {
			stale = append(stale, storedProvider)
		}
	}
	sort.Strings(stale)
	return stale
}

// PatchOAuthModelAliases replaces one provider's alias list, and removes the
// provider when the list is empty. Any stored case variant or canonical alias
// of the same provider (for example `google-ai-ultra` alongside `google-ultra`)
// is removed with it so readback does not see stale alternate spellings.
func (c *Client) PatchOAuthModelAliases(ctx context.Context, provider string, aliases []OAuthModelAlias) error {
	provider = canonicalOAuthConfigProviderKey(provider)
	var stored map[string]any
	if _, err := c.configValueAt(ctx, OAUTH_MODEL_ALIAS_PATH, &stored); err != nil {
		return err
	}
	path := append(append([]string{}, OAUTH_MODEL_ALIAS_PATH...), provider)
	var changes []ConfigChange
	_, isStored := stored[provider]
	for _, storedProvider := range equivalentStoredProviderKeys(stored, provider) {
		changes = append(changes, ConfigChange{Path: append(append([]string{}, OAUTH_MODEL_ALIAS_PATH...), storedProvider), Remove: true})
	}
	if len(aliases) == 0 {
		if isStored || len(changes) == 0 {
			changes = append(changes, ConfigChange{Path: path, Remove: true})
		}
	} else {
		changes = append(changes, ConfigChange{Path: path, Value: aliases})
	}
	return c.ApplyConfigChanges(WithBackupReason(ctx, BackupReasonOAuthAliases), changes)
}

// OAUTH_EXCLUDED_MODELS_PATH is where v8 keeps the models CPA hides from every
// OAuth/file-backed credential of a provider, one rule list per provider.
var OAUTH_EXCLUDED_MODELS_PATH = []string{"oauth", "excluded-models"}

// OAuthExcludedModels reads CPA's global OAuth model exclusions as CPA applies
// them: the stored lists pass through the cleanup CPA runs when it loads them
// (see sanitizeOAuthExcludedModels).
func (c *Client) OAuthExcludedModels(ctx context.Context) (map[string][]string, error) {
	var stored map[string][]string
	if _, err := c.configValueAt(ctx, OAUTH_EXCLUDED_MODELS_PATH, &stored); err != nil {
		return nil, err
	}
	return sanitizeOAuthExcludedModels(stored), nil
}

// NormalizeExcludedModelRules mirrors CPA's NormalizeExcludedModels: rules are
// trimmed and lower-cased, and a blank or repeated rule is dropped. CPA matches
// model IDs case-insensitively, so the lower-cased rule is the one it uses.
func NormalizeExcludedModelRules(rules []string) []string {
	seen := make(map[string]bool, len(rules))
	clean := make([]string, 0, len(rules))
	for _, raw := range rules {
		rule := strings.ToLower(strings.TrimSpace(raw))
		if rule == "" || seen[rule] {
			continue
		}
		seen[rule] = true
		clean = append(clean, rule)
	}
	return clean
}

// CPA normalizes provider keys but gives colliding stored spellings no stable
// winner. Read the first nonempty list in sorted order until a provider write
// removes every alternate spelling, so the console does not fluctuate.
func sanitizeOAuthExcludedModels(stored map[string][]string) map[string][]string {
	providers := make([]string, 0, len(stored))
	for provider := range stored {
		providers = append(providers, provider)
	}
	sort.Strings(providers)
	out := map[string][]string{}
	for _, rawProvider := range providers {
		provider := strings.ToLower(strings.TrimSpace(rawProvider))
		if provider == "" || out[provider] != nil {
			continue
		}
		if clean := NormalizeExcludedModelRules(stored[rawProvider]); len(clean) > 0 {
			out[provider] = clean
		}
	}
	return out
}

// PatchOAuthExcludedModels replaces one provider's exclusion rules, and removes
// the provider when the list is empty. A stored spelling of the same provider
// in another case is removed with it, because CPA would read both as one
// provider and keep either.
func (c *Client) PatchOAuthExcludedModels(ctx context.Context, provider string, rules []string) error {
	provider = canonicalOAuthConfigProviderKey(provider)
	var stored map[string]any
	if _, err := c.configValueAt(ctx, OAUTH_EXCLUDED_MODELS_PATH, &stored); err != nil {
		return err
	}
	path := append(append([]string{}, OAUTH_EXCLUDED_MODELS_PATH...), provider)
	var changes []ConfigChange
	_, isStored := stored[provider]
	for _, storedProvider := range equivalentStoredProviderKeys(stored, provider) {
		changes = append(changes, ConfigChange{Path: append(append([]string{}, OAUTH_EXCLUDED_MODELS_PATH...), storedProvider), Remove: true})
	}
	if len(rules) > 0 {
		changes = append(changes, ConfigChange{Path: path, Value: rules})
	} else if isStored {
		changes = append(changes, ConfigChange{Path: path, Remove: true})
	}
	return c.ApplyConfigChanges(WithBackupReason(ctx, BackupReasonOAuthExclusions), changes)
}

// OAUTH_REQUEST_SCOPED_ERRORS_PATH is where v8 keeps the request-scoped error
// classification rules CPA applies to every OAuth/file-backed credential of a
// provider, one ordered rule list per provider.
var OAUTH_REQUEST_SCOPED_ERRORS_PATH = []string{"oauth", "request-scoped-errors"}

// OAuthRequestScopedErrors reads CPA's global OAuth request-scoped error rules
// as CPA applies them: the stored lists pass through the cleanup CPA runs when
// it loads them (see sanitizeOAuthRequestScopedErrors).
func (c *Client) OAuthRequestScopedErrors(ctx context.Context) (map[string][]RequestScopedErrorRule, error) {
	var stored map[string][]RequestScopedErrorRule
	if _, err := c.configValueAt(ctx, OAUTH_REQUEST_SCOPED_ERRORS_PATH, &stored); err != nil {
		return nil, err
	}
	return sanitizeOAuthRequestScopedErrors(stored), nil
}

// sanitizeOAuthRequestScopedErrors mirrors CPA's SanitizeOAuthRequestScopedErrors:
// providers are lower-cased, patterns and actions are trimmed, and rules missing
// a positive status, any pattern or an action are dropped. On case-colliding
// stored provider spellings, the first nonempty list in sorted order wins so
// reads stay deterministic until a write removes alternate spellings.
func sanitizeOAuthRequestScopedErrors(stored map[string][]RequestScopedErrorRule) map[string][]RequestScopedErrorRule {
	providers := make([]string, 0, len(stored))
	for provider := range stored {
		providers = append(providers, provider)
	}
	sort.Strings(providers)
	out := map[string][]RequestScopedErrorRule{}
	for _, rawProvider := range providers {
		provider := strings.ToLower(strings.TrimSpace(rawProvider))
		if provider == "" || out[provider] != nil {
			continue
		}
		if clean := sanitizeOAuthRequestScopedErrorList(stored[rawProvider]); len(clean) > 0 {
			out[provider] = clean
		}
	}
	return out
}

func sanitizeOAuthRequestScopedErrorList(rules []RequestScopedErrorRule) []RequestScopedErrorRule {
	var clean []RequestScopedErrorRule
	for _, rule := range rules {
		action := strings.ToLower(strings.TrimSpace(rule.Action))
		var match []string
		for _, item := range rule.Match {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				match = append(match, trimmed)
			}
		}
		var matchRegex []string
		for _, item := range rule.MatchRegex {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				matchRegex = append(matchRegex, trimmed)
			}
		}
		if rule.Status <= 0 || (len(match) == 0 && len(matchRegex) == 0) || action == "" {
			continue
		}
		clean = append(clean, RequestScopedErrorRule{
			Status:     rule.Status,
			Match:      match,
			MatchRegex: matchRegex,
			Action:     action,
			extra:      rule.extra,
		})
	}
	return clean
}

// PatchOAuthRequestScopedErrors replaces one provider's global error rules, and
// removes the provider when the list is empty. Unchanged rules at the same
// position retain any wire fields the console does not model, and case-colliding
// spellings of the same provider are removed together.
func (c *Client) PatchOAuthRequestScopedErrors(ctx context.Context, provider string, rules []RequestScopedErrorRule) error {
	provider = strings.ToLower(strings.TrimSpace(provider))
	var stored map[string][]RequestScopedErrorRule
	if _, err := c.configValueAt(ctx, OAUTH_REQUEST_SCOPED_ERRORS_PATH, &stored); err != nil {
		return err
	}
	existing := sanitizeOAuthRequestScopedErrors(stored)[provider]
	merged := make([]RequestScopedErrorRule, len(rules))
	for index, rule := range rules {
		if index < len(existing) && existing[index].IsSameRule(rule) {
			merged[index] = existing[index]
			continue
		}
		merged[index] = rule
	}
	path := append(append([]string{}, OAUTH_REQUEST_SCOPED_ERRORS_PATH...), provider)
	var changes []ConfigChange
	_, isStored := stored[provider]
	for storedProvider := range stored {
		if storedProvider != provider && strings.ToLower(strings.TrimSpace(storedProvider)) == provider {
			changes = append(changes, ConfigChange{Path: append(append([]string{}, OAUTH_REQUEST_SCOPED_ERRORS_PATH...), storedProvider), Remove: true})
		}
	}
	if len(merged) > 0 {
		changes = append(changes, ConfigChange{Path: path, Value: merged})
	} else if isStored {
		changes = append(changes, ConfigChange{Path: path, Remove: true})
	}
	return c.ApplyConfigChanges(WithBackupReason(ctx, BackupReasonOAuthErrorRules), changes)
}
