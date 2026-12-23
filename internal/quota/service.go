package quota

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
	"github.com/oh-my-cpa/oh-my-cpa/internal/warmup"
)

// Official Upstream URLs
const (
	CodexUsageURL              = "https://chatgpt.com/backend-api/wham/usage"
	CodexSubscriptionURL       = "https://chatgpt.com/backend-api/subscriptions"
	CodexRedeemCreditURL       = "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits/consume"
	CodexResetCreditsURL       = "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits"
	ClaudeProfileURL           = "https://api.anthropic.com/api/oauth/profile"
	ClaudeUsageURL             = "https://api.anthropic.com/api/oauth/usage"
	AntigravityQuotaURLDaily   = "https://daily-cloudcode-pa.googleapis.com/v1internal:retrieveUserQuotaSummary"
	AntigravityQuotaURLSandbox = "https://daily-cloudcode-pa.sandbox.googleapis.com/v1internal:retrieveUserQuotaSummary"
	AntigravityQuotaURLCloud   = "https://cloudcode-pa.googleapis.com/v1internal:retrieveUserQuotaSummary"
	AntigravitySubscriptionURL = "https://daily-cloudcode-pa.googleapis.com/v1internal:loadCodeAssist"
	MetaUsageURL               = "https://api.meta.ai/muse-code/key"
	CopilotUsageURL            = "https://api.github.com/copilot_internal/user"
	XaiSubscriptionURL         = "https://cli-chat-proxy.grok.com/v1/user?include=subscription"
	XaiSettingsURL             = "https://cli-chat-proxy.grok.com/v1/settings"
	KimiUsageURL               = "https://api.kimi.com/coding/v1/usages"
	KimiInternationalUsageURL  = "https://api.kimi.ai/coding/v1/usages"
	XaiBillingMonthlyURL       = "https://cli-chat-proxy.grok.com/v1/billing"
	XaiBillingWeeklyURL        = "https://cli-chat-proxy.grok.com/v1/billing?format=credits"
	XaiApiMeURL                = "https://api.x.ai/v1/me"
	XaiApiChatURL              = "https://api.x.ai/v1/chat/completions"

	KimiProfileURL              = "https://api.kimi.com/coding/v1/me"
	KimiInternationalProfileURL = "https://api.kimi.ai/coding/v1/me"
)

// Official upstream headers, plus the model id the xAI paid-account health probe
// sends. The user-agent strings impersonate each vendor's official client because
// the quota endpoints reject anything else, and both vendors also refuse clients
// below a version floor: Cloud Code withholds newer models from Antigravity Hub
// builds older than 2.23.0, and Grok rejects CLI versions older than 1.0.13. The
// versions follow the stable fallbacks CPA itself sends when it cannot reach the
// vendors' update channels, so they move with each CPA baseline.
const (
	CodexUserAgent = "codex-tui/0.178.0 (Mac OS 26.5.2; arm64) iTerm.app/3.6.11 (codex-tui; 0.178.0)"
	// Anthropic's reset-grant program answers by client: a request without a
	// Claude Code identity gets eligible=false ("surface"), and one below the
	// version floor gets "cli_version", each with an empty grant list. Keep this
	// at or above the current Claude Code release.
	ClaudeCLIUserAgent = "claude-cli/2.1.308 (external, cli)"
	// The changelist was verified for Hub 2.24.0; update the release and CL together.
	AntigravityUserAgent = "antigravity/hub/2.24.0 (aidev_client; os_type=darwin; arch=arm64; cl=1000335682)"
	XaiGrokClientVersion = "1.0.46"
	XaiGrokUserAgent     = "grok-pager/" + XaiGrokClientVersion + " grok-shell/" + XaiGrokClientVersion + " (macos; aarch64)"
	XaiPaidHealthModel   = "grok-4.5"
	CopilotUserAgent     = "copilot/1.0.114"
)

// AllowedURLPrefixes strictly limits which upstream domains and endpoints may be called via CPA api-call.
var AllowedURLPrefixes = []string{
	"https://chatgpt.com/backend-api/wham/",
	CodexSubscriptionURL,
	"https://api.anthropic.com/api/oauth/",
	"https://daily-cloudcode-pa.googleapis.com/v1internal:retrieveUserQuotaSummary",
	"https://daily-cloudcode-pa.sandbox.googleapis.com/v1internal:retrieveUserQuotaSummary",
	"https://cloudcode-pa.googleapis.com/v1internal:retrieveUserQuotaSummary",
	"https://api.kimi.com/coding/v1/",
	KimiInternationalUsageURL,
	KimiInternationalProfileURL,
	"https://cli-chat-proxy.grok.com/v1/billing",
	"https://api.x.ai/v1/",
	DevinSeatStatusURL,
	MetaUsageURL,
	CopilotUsageURL,
	AntigravitySubscriptionURL,
	"https://cli-chat-proxy.grok.com/v1/user",
	XaiSettingsURL,
	GoogleUltraUsageURL,
}

// IsAllowedQuotaURL verifies that a target URL is in the strict quota allowlist.
//
// An entry ending in "/" names a family and matches by prefix; any other entry names
// one endpoint and must end at a path boundary, so ".../usages" cannot admit
// ".../usages-extra". Queries and fragments are generally allowed (for example, the
// Codex subscription read is scoped by query parameter), except for
// `generativelanguage.googleapis.com`, which must match `GoogleUltraUsageURL`
// verbatim with no query or fragment. Traversal segments are refused outright: a
// request is normalized before it is sent, so "allowed/../other" would otherwise
// walk an allowed prefix onto a different endpoint.
func IsAllowedQuotaURL(targetURL string) bool {
	trimmed := strings.TrimSpace(targetURL)
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme != "https" {
		return false
	}
	for _, segment := range strings.Split(parsed.Path, "/") {
		if segment == ".." || segment == "." {
			return false
		}
	}
	// Restrict generativelanguage.googleapis.com strictly to the account-level
	// :getUsagePerUserQuota read so generation endpoints or query-carried secrets
	// on the same host are never admitted.
	if strings.EqualFold(parsed.Host, "generativelanguage.googleapis.com") {
		return trimmed == GoogleUltraUsageURL
	}
	for _, prefix := range AllowedURLPrefixes {
		if !strings.HasPrefix(trimmed, prefix) {
			continue
		}
		if strings.HasSuffix(prefix, "/") {
			return true
		}
		remainder := strings.TrimPrefix(trimmed, prefix)
		// A query or fragment may follow a single-endpoint entry; a further path
		// segment may not, which is what keeps ".../subscriptions" from admitting
		// ".../subscriptions/extra".
		if remainder == "" || strings.HasPrefix(remainder, "?") || strings.HasPrefix(remainder, "#") {
			return true
		}
	}
	return false
}

// CPAClient defines the subset of CPA management client functions needed by quota service.
type CPAClient interface {
	ApiCall(ctx context.Context, req management.ApiCallRequest) (management.ApiCallResponse, error)
	ResetQuota(ctx context.Context, authIndex string) error
	AuthFiles(ctx context.Context) (management.AuthFilesResponse, error)
	Plugins(ctx context.Context) ([]management.PluginItem, error)
	FetchPluginQuota(ctx context.Context, pluginID, authIndex string) (json.RawMessage, error)
	ConfigView(ctx context.Context) (map[string]any, management.ResponseMeta, error)
}

type credentialDownloader interface {
	DownloadAuthFile(context.Context, string) ([]byte, management.ResponseMeta, error)
}

type credentialUserAgentReader interface {
	CredentialUserAgentForFile(context.Context, management.AuthFile) (string, error)
}

func hasStoredQuotaCredential(file management.AuthFile) bool {
	return !file.RuntimeOnly && strings.TrimSpace(file.Name) != "" && strings.TrimSpace(file.AuthIndex) != ""
}

func normalizeOptionalJSONRaw(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	return string(trimmed)
}

func jsonStringOrInt(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var text string
	if json.Unmarshal(trimmed, &text) == nil {
		return strings.TrimSpace(text)
	}
	var number int64
	if json.Unmarshal(trimmed, &number) == nil {
		return strconv.FormatInt(number, 10)
	}
	return ""
}

func copilotFilenameAccountID(name string) (string, bool) {
	base := strings.TrimSpace(name)
	if idx := strings.LastIndexAny(base, "/\\"); idx >= 0 {
		base = base[idx+1:]
	}
	lower := strings.ToLower(base)
	if !strings.HasPrefix(lower, "copilot-") || !strings.HasSuffix(lower, ".json") {
		return "", false
	}
	digits := base[len("copilot-") : len(base)-len(".json")]
	if digits == "" {
		return "", false
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	return digits, true
}

func sameQuotaCredentialInstance(expected, live management.AuthFile) bool {
	if live.Disabled || live.RuntimeOnly {
		return false
	}
	if strings.TrimSpace(live.AuthIndex) != strings.TrimSpace(expected.AuthIndex) ||
		strings.TrimSpace(live.Name) != strings.TrimSpace(expected.Name) ||
		strings.TrimSpace(live.ID) != strings.TrimSpace(expected.ID) ||
		DetectProvider(live.Type, live.Provider) != DetectProvider(expected.Type, expected.Provider) ||
		!strings.EqualFold(strings.TrimSpace(live.Email), strings.TrimSpace(expected.Email)) ||
		strings.TrimSpace(live.Account) != strings.TrimSpace(expected.Account) ||
		strings.TrimSpace(live.Label) != strings.TrimSpace(expected.Label) {
		return false
	}
	return normalizeOptionalJSONRaw(live.CreatedAt) == normalizeOptionalJSONRaw(expected.CreatedAt) &&
		normalizeOptionalJSONRaw(live.UpdatedAt) == normalizeOptionalJSONRaw(expected.UpdatedAt) &&
		normalizeOptionalJSONRaw(live.ModTime) == normalizeOptionalJSONRaw(expected.ModTime)
}

// sanitizedCauseError keeps the underlying cause inspectable via errors.Is /
// errors.As (such as context.Canceled) while ensuring Error() only returns the
// sanitized public message so applyReadFailure never leaks raw upstream text.
type sanitizedCauseError struct {
	message string
	cause   error
}

func (e sanitizedCauseError) Error() string { return e.message }
func (e sanitizedCauseError) Unwrap() error { return e.cause }

// SameLivePluginQuotaCredential reports whether live still refers to the same
// active plugin-hosted credential identity as expected. Cooled-down credentials
// report Unavailable == true in CPA's listing and remain valid for quota reads;
// callers that must exclude cooled-down credentials (such as warmup dispatch)
// check live.Unavailable explicitly.
func SameLivePluginQuotaCredential(expected, live management.AuthFile) bool {
	if live.Disabled || live.RuntimeOnly != expected.RuntimeOnly {
		return false
	}
	if !IsPluginQuotaFile(live) {
		return false
	}
	if strings.TrimSpace(live.AuthIndex) != strings.TrimSpace(expected.AuthIndex) ||
		strings.TrimSpace(live.Name) != strings.TrimSpace(expected.Name) ||
		strings.TrimSpace(live.ID) != strings.TrimSpace(expected.ID) ||
		DetectProvider(live.Type, live.Provider) != DetectProvider(expected.Type, expected.Provider) ||
		!strings.EqualFold(strings.TrimSpace(live.Email), strings.TrimSpace(expected.Email)) ||
		strings.TrimSpace(live.Account) != strings.TrimSpace(expected.Account) ||
		strings.TrimSpace(live.Label) != strings.TrimSpace(expected.Label) ||
		strings.TrimSpace(live.CodexChatgptAccountID()) != strings.TrimSpace(expected.CodexChatgptAccountID()) ||
		strings.TrimSpace(live.QuotaPluginID) != strings.TrimSpace(expected.QuotaPluginID) ||
		strings.TrimSpace(live.QuotaProvider) != strings.TrimSpace(expected.QuotaProvider) ||
		normalizeOptionalJSONRaw(live.QuotaProbe) != normalizeOptionalJSONRaw(expected.QuotaProbe) {
		return false
	}
	return normalizeOptionalJSONRaw(live.CreatedAt) == normalizeOptionalJSONRaw(expected.CreatedAt) &&
		normalizeOptionalJSONRaw(live.UpdatedAt) == normalizeOptionalJSONRaw(expected.UpdatedAt) &&
		normalizeOptionalJSONRaw(live.ModTime) == normalizeOptionalJSONRaw(expected.ModTime)
}

// VerifyLivePluginQuotaCredential re-fetches CPA's live credential listing and
// confirms that expected is still the unique, active, unmodified plugin-hosted
// credential at its auth_index.
func VerifyLivePluginQuotaCredential(ctx context.Context, list func(context.Context) (management.AuthFilesResponse, error), expected management.AuthFile) (*management.AuthFile, error) {
	targetIndex := strings.TrimSpace(expected.AuthIndex)
	if targetIndex == "" || list == nil {
		return nil, errors.New("plugin quota credential changed during refresh")
	}
	filesResp, err := list(ctx)
	if err != nil {
		return nil, sanitizedCauseError{
			message: "plugin quota credential verification failed",
			cause:   err,
		}
	}
	var matched *management.AuthFile
	matches := 0
	for i := range filesResp.Files {
		candidate := filesResp.Files[i]
		if strings.TrimSpace(candidate.AuthIndex) != targetIndex {
			continue
		}
		matches++
		if matches == 1 {
			c := candidate
			matched = &c
		}
	}
	if matches != 1 || matched == nil || !SameLivePluginQuotaCredential(expected, *matched) {
		return nil, errors.New("plugin quota credential changed during refresh")
	}
	return matched, nil
}

func (s *Service) verifyLiveQuotaCredential(ctx context.Context, file management.AuthFile, provider string) error {
	targetIndex := strings.TrimSpace(file.AuthIndex)
	if targetIndex == "" || s.client == nil {
		return fmt.Errorf("%s quota credential changed during refresh", provider)
	}
	filesResp, err := s.client.AuthFiles(management.WithFreshAuthFiles(ctx))
	if err != nil {
		return sanitizedCauseError{
			message: fmt.Sprintf("%s quota credential verification failed", provider),
			cause:   err,
		}
	}
	var matched *management.AuthFile
	matches := 0
	for i := range filesResp.Files {
		candidate := filesResp.Files[i]
		if strings.TrimSpace(candidate.AuthIndex) != targetIndex {
			continue
		}
		matches++
		if matches == 1 {
			c := candidate
			matched = &c
		}
	}
	if matches != 1 || matched == nil || !sameQuotaCredentialInstance(file, *matched) {
		return fmt.Errorf("%s quota credential changed during refresh", provider)
	}
	return nil
}

// Meta and built-in Copilot require a stored token distinct from CPA's inference
// token. CPA's /v8/management/credentials/download addresses files only by name
// (not by runtime auth_index or an immutable revision/ETag), and stored auth JSON
// files do not embed runtime auth_index. Re-verify the live CPA listing entry
// after download, bind downloaded type/email/Copilot identity fields against the
// listing, decode only the requested fields, and keep sensitive errors out of
// snapshots.
func (s *Service) readQuotaCredential(ctx context.Context, file management.AuthFile, provider string, dst any) error {
	if !hasStoredQuotaCredential(file) {
		return fmt.Errorf("%s quota requires a stored credential file and auth index", provider)
	}
	downloader, ok := s.client.(credentialDownloader)
	if !ok {
		return fmt.Errorf("%s quota credential download is unavailable", provider)
	}
	raw, _, err := downloader.DownloadAuthFile(ctx, file.Name)
	if err != nil {
		return sanitizedCauseError{
			message: fmt.Sprintf("%s quota credential download failed", provider),
			cause:   err,
		}
	}
	defer clear(raw)
	if err := s.verifyLiveQuotaCredential(ctx, file, provider); err != nil {
		return err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return fmt.Errorf("invalid %s quota credential file", provider)
	}
	var meta struct {
		Type      string          `json:"type"`
		Email     string          `json:"email"`
		Username  string          `json:"username"`
		AccountID json.RawMessage `json:"account_id"`
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	if err := decoder.Decode(&meta); err != nil {
		return fmt.Errorf("invalid %s quota credential file", provider)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return fmt.Errorf("invalid %s quota credential file", provider)
	}
	expectedProvider := DetectProvider(provider, "")
	if strings.TrimSpace(meta.Type) == "" || DetectProvider(meta.Type, "") != expectedProvider {
		return fmt.Errorf("%s quota credential type mismatch", provider)
	}
	fileEmail := strings.TrimSpace(file.Email)
	downloadedEmail := strings.TrimSpace(meta.Email)
	if fileEmail != "" && downloadedEmail != "" && !strings.EqualFold(fileEmail, downloadedEmail) {
		return fmt.Errorf("%s quota credential identity mismatch", provider)
	}
	if fileEmail == "" && downloadedEmail != "" {
		if fileAccount := strings.TrimSpace(file.Account); strings.Contains(fileAccount, "@") && !strings.EqualFold(fileAccount, downloadedEmail) {
			return fmt.Errorf("%s quota credential identity mismatch", provider)
		}
	}
	if expectedProvider == "copilot" {
		// Label is not user-editable in OMC (management_auth_file_fields.go); CPA
		// projects Copilot's stored username onto file.Label.
		if fileLabel := strings.TrimSpace(file.Label); fileLabel != "" {
			if downloadedUsername := strings.TrimSpace(meta.Username); downloadedUsername != "" && !strings.EqualFold(fileLabel, downloadedUsername) {
				return fmt.Errorf("%s quota credential identity mismatch", provider)
			}
		}
		if downloadedAccountID := jsonStringOrInt(meta.AccountID); downloadedAccountID != "" {
			if expectedID, ok := copilotFilenameAccountID(file.Name); ok && expectedID != downloadedAccountID {
				return fmt.Errorf("%s quota credential identity mismatch", provider)
			}
		}
	}
	if json.Unmarshal(trimmed, dst) != nil {
		return fmt.Errorf("invalid %s quota credential file", provider)
	}
	return nil
}

// DefaultClaudeResetGrantsDelay spaces the supplementary Claude reset-grants
// listing after the primary usage read so Anthropic does not answer the pair as
// a burst 429 (matching CPAMC's 2-second grant read delay).
const DefaultClaudeResetGrantsDelay = 2 * time.Second

// Service manages live upstream quota fetching, normalization, and actions.
type Service struct {
	client                CPAClient
	now                   func() time.Time
	warmupEvidence        *warmup.Observation
	claudeProfileObserved bool
	claudeGrantsDelay     time.Duration
}

// NewService creates a quota service bound to a CPA management client.
func NewService(client CPAClient) *Service {
	return &Service{client: client, now: time.Now, claudeGrantsDelay: DefaultClaudeResetGrantsDelay}
}

func NewServiceWithClock(client CPAClient, clock func() time.Time) *Service {
	service := NewService(client)
	if clock != nil {
		service.now = clock
	}
	return service
}

// WithClaudeResetGrantsDelay overrides the spacing before Claude's supplementary
// reset-grants request. Negative values disable the wait.
func (s *Service) WithClaudeResetGrantsDelay(delay time.Duration) *Service {
	if s == nil {
		return nil
	}
	if delay < 0 {
		delay = 0
	}
	s.claudeGrantsDelay = delay
	return s
}

// Now is the instant this service stamps a read with.
//
// A caller that records the attempt beside the reading asks for it here rather than using its own
// clock: the attempt and the observation must be orderable by the same time base, or a page can
// decide the failure predates the reading it in fact followed.
func (s *Service) Now() time.Time {
	if s == nil || s.now == nil {
		return time.Now()
	}
	return s.now()
}

// DetectProvider maps file Type and Provider to a standard quota provider key.
// Note: generic gemini is NOT classified as antigravity!
func DetectProvider(fileType, provider string) string {
	t := strings.ToLower(strings.TrimSpace(fileType))
	p := strings.ToLower(strings.TrimSpace(provider))

	switch {
	case t == "antigravity" || p == "antigravity":
		return "antigravity"
	case t == "copilot" || p == "copilot":
		return "copilot"
	case strings.Contains(t, "codex") || strings.Contains(p, "codex") || strings.Contains(t, "chatgpt"):
		return "codex"
	case strings.Contains(t, "claude") || strings.Contains(p, "claude") || strings.Contains(t, "anthropic") || strings.Contains(p, "anthropic"):
		return "claude"
	case strings.Contains(t, "kimi") || strings.Contains(p, "kimi") || strings.Contains(t, "moonshot") || strings.Contains(p, "moonshot"):
		return "kimi"
	case strings.Contains(t, "xai") || strings.Contains(p, "xai") || strings.Contains(t, "grok") || strings.Contains(p, "grok"):
		return "xai"
	case t == "meta" || p == "meta" || t == "meta-muse" || p == "meta-muse" || t == "meta_muse" || p == "meta_muse":
		return "meta"
	case strings.Contains(t, "devin") || strings.Contains(p, "devin"):
		return "devin"
	case t == "google-ultra" || p == "google-ultra" || t == "google_ultra" || p == "google_ultra" || t == "google-ai-ultra" || p == "google-ai-ultra":
		return "google-ultra"
	default:
		if t != "" {
			return t
		}
		if p != "" {
			return p
		}
		return "unknown"
	}
}

// CapabilitiesForFile returns supported operations for a credential: a file
// whose quota comes from a plugin resolves through its plugin reader, so
// the overview and detail views advertise the same refresh the refresh path
// serves. Everything else uses the built-in provider table.
//
// A plugin whose provider key is spelled like a built-in ("claude-proxy") is
// folded onto that built-in everywhere in OMC, including here, so this function
// cannot tell them apart either. That trade-off is pre-existing quota-detection
// behaviour, not something the auto-pause capability should out-guess.
func CapabilitiesForFile(file management.AuthFile) QuotaCapabilities {
	if IsPluginQuotaFile(file) {
		return pluginQuotaCapabilities()
	}
	provider := DetectProvider(file.Type, file.Provider)
	caps := CapabilitiesForProvider(provider)
	if provider == "copilot" {
		caps.RefreshSupported = hasStoredQuotaCredential(file)
	}
	return caps
}

// CapabilitiesForProvider returns supported operations for a provider.
//
// Auto-pause is offered to every provider whose quota is read as an account-wide
// five-hour, weekly, or monthly window, because then disabling the credential is a
// faithful expression of that window: Codex, Claude, Kimi, xAI, Devin, Meta, and
// Google AI Ultra all publish one, and EvaluateAutoPause decides per reading which
// of their windows gates -- by the kind the provider declares, or by the stated
// length when it declares only a duration.
// Antigravity is excluded: it publishes one pool per model group, so a threshold reached
// by one pool says nothing about the models another pool still serves, and CPA offers no
// per-model or per-pool scheduling write (its provider-wide `oauth.excluded-models` list
// would hit every credential of the provider). Plugin quotas are pools in the same shape
// and stay excluded too.
func CapabilitiesForProvider(provider string) QuotaCapabilities {
	p := strings.ToLower(provider)
	switch p {
	case "codex":
		return QuotaCapabilities{
			RefreshSupported:       true,
			ClearCooldownSupported: true,
			ResetCreditSupported:   true,
			AutoPauseSupported:     true,
		}
	case "claude", "kimi", "xai", "devin", "meta", "google-ultra":
		return QuotaCapabilities{
			RefreshSupported:       true,
			ClearCooldownSupported: true,
			ResetCreditSupported:   false,
			AutoPauseSupported:     true,
		}
	case "antigravity", "copilot":
		return QuotaCapabilities{
			RefreshSupported:       true,
			ClearCooldownSupported: true,
			ResetCreditSupported:   false,
		}
	default:
		return QuotaCapabilities{
			RefreshSupported:       false,
			ClearCooldownSupported: true,
			ResetCreditSupported:   false,
		}
	}
}

// SafeApiCall wraps CPA ApiCall with SSRF check and error handling.
func (s *Service) SafeApiCall(ctx context.Context, authIndex, method, targetURL string, headers map[string]string, data string) (management.ApiCallResponse, error) {
	if s.client == nil {
		return management.ApiCallResponse{}, errors.New("CPA client is not configured")
	}
	if !IsAllowedQuotaURL(targetURL) {
		return management.ApiCallResponse{}, fmt.Errorf("target URL %q is not in the quota allowlist", targetURL)
	}

	req := management.ApiCallRequest{
		AuthIndex: authIndex,
		Method:    method,
		URL:       targetURL,
		Header:    headers,
		Data:      data,
	}

	return s.client.ApiCall(ctx, req)
}

// sanitizeError keeps the operator-facing text short. CPA error bodies are not a
// stable contract, so the JSON `message` is preferred and the bare status is the
// fallback.
func sanitizeError(statusCode int, rawBody []byte) string {
	if statusCode == 0 {
		return "request failed"
	}
	bodyStr := string(rawBody)
	if strings.Contains(bodyStr, "message") {
		var errObj struct {
			Message string `json:"message"`
			Error   any    `json:"error"`
		}
		if err := json.Unmarshal(rawBody, &errObj); err == nil {
			if errObj.Message != "" {
				return fmt.Sprintf("HTTP %d: %s", statusCode, errObj.Message)
			}
			if msgStr, ok := errObj.Error.(string); ok && msgStr != "" {
				return fmt.Sprintf("HTTP %d: %s", statusCode, msgStr)
			}
		}
	}
	return fmt.Sprintf("HTTP %d", statusCode)
}

func resolveAntigravityProjectID(file management.AuthFile) string {
	if pid := strings.TrimSpace(file.ProjectID); pid != "" {
		return pid
	}
	if file.Quota != nil {
		if pid, ok := file.Quota["project_id"].(string); ok && strings.TrimSpace(pid) != "" {
			return strings.TrimSpace(pid)
		}
	}
	return ""
}

func resolveCodexAccountID(file management.AuthFile) string {
	// Prefer the ChatGPT account id from CPA-projected id_token claims. The
	// auth-file Account column usually holds the login email, which must not be
	// sent as Chatgpt-Account-Id; non-email account identifiers remain accepted
	// as a fallback.
	if accountID := file.CodexChatgptAccountID(); accountID != "" {
		return accountID
	}
	if acc := strings.TrimSpace(file.Account); acc != "" && !strings.Contains(acc, "@") {
		return acc
	}
	if file.Quota != nil {
		if aid, ok := file.Quota["account_id"].(string); ok && strings.TrimSpace(aid) != "" {
			return strings.TrimSpace(aid)
		}
	}
	return ""
}

// RefreshCredentialQuota performs a live upstream query using full AuthFile metadata.
// newReading starts a reading of file from what the prior one carried forward.
func newReading(file management.AuthFile, prior *NormalizedQuota, nowMS int64) *NormalizedQuota {
	result := &NormalizedQuota{
		AuthIndex:    strings.TrimSpace(file.AuthIndex),
		Name:         file.Name,
		Type:         file.Type,
		Provider:     DetectProvider(file.Type, file.Provider),
		Disabled:     file.Disabled,
		ObservedAtMS: nowMS,
		Capabilities: CapabilitiesForFile(file),
	}
	if prior != nil {
		result.RawSignals = prior.RawSignals
		result.ActiveCooldown = prior.ActiveCooldown
		result.Plan = prior.Plan
		result.Windows = prior.Windows
		result.ResetCredits = prior.ResetCredits
		result.ResetGrants = prior.ResetGrants
		result.ResetGrantsObserved = prior.ResetGrantsObserved
		result.ResetGrantsError = prior.ResetGrantsError
	}
	return result
}

// applyReadFailure turns a reading whose read failed into the previous numbers marked stale,
// or an error when there are none to show.
func applyReadFailure(result, prior *NormalizedQuota, readErr error) {
	// The text is a provider's own, relayed through CPA, which substitutes the
	// credential into the request: an upstream that echoes its input would
	// otherwise put that token in a stored and displayed reading.
	result.Error = security.RedactText(readErr.Error())
	result.RateLimit = RateLimitOfError(readErr)
	if prior != nil && len(prior.Windows) > 0 {
		result.Status = "stale"
		result.ObservedAtMS = prior.ObservedAtMS
		result.Windows = prior.Windows
		result.Plan = prior.Plan
		result.ResetCredits = prior.ResetCredits
		result.ResetGrants = prior.ResetGrants
		result.ResetGrantsObserved = prior.ResetGrantsObserved
		result.ResetGrantsError = prior.ResetGrantsError
	} else {
		result.Status = "error"
	}
}

func (s *Service) RefreshCredentialQuota(ctx context.Context, file management.AuthFile, prior *NormalizedQuota) (*NormalizedQuota, error) {
	return s.RefreshCredentialQuotaWith(ctx, file, prior, ReadOptions{})
}

// RefreshCredentialQuotaWith is RefreshCredentialQuota with the supplementary reads the caller
// already holds fresh answers for left out.
func (s *Service) RefreshCredentialQuotaWith(ctx context.Context, file management.AuthFile, prior *NormalizedQuota, options ReadOptions) (*NormalizedQuota, error) {
	// A service is shared by concurrent batch reads; evidence belongs to one reading.
	s = &Service{client: s.client, now: s.now, claudeGrantsDelay: s.claudeGrantsDelay}
	if s.now == nil {
		s.now = time.Now
	}
	nowMS := s.now().UnixMilli()
	s.warmupEvidence = nil
	s.claudeProfileObserved = false
	result := newReading(file, prior, nowMS)
	authIndex := result.AuthIndex
	stdProvider := result.Provider

	if file.Disabled {
		if prior != nil {
			result.ObservedAtMS = prior.ObservedAtMS
		}
		result.Status = "idle"
		EvaluateStatusAndRecommendation(result, nowMS)
		return result, nil
	}

	var fetchErr error
	var claudePlanOnFailure *QuotaPlan

	// Plugin-provided credentials resolve through the installed plugin list
	// rather than the built-in readers below; built-ins listed in
	// builtInQuotaProviders win even when a plugin also advertises quota.
	var route PluginQuotaRoute
	if options.ResolvedPluginRoute != nil {
		route = *options.ResolvedPluginRoute
	} else {
		var listPlugins func(context.Context) ([]management.PluginItem, error)
		if s.client != nil {
			listPlugins = s.client.Plugins
		}
		route = ResolvePluginQuotaRoute(ctx, listPlugins, file)
	}
	if route.IsPlugin {
		if route.Err != nil {
			fetchErr = route.Err
		} else if pluginID := strings.TrimSpace(route.PluginID); pluginID == "" {
			fetchErr = errors.New("credential does not resolve to an enabled quota plugin")
		} else if windows, plan, err := s.fetchPluginQuota(ctx, pluginID, authIndex, nowMS); err != nil {
			fetchErr = err
		} else if _, err := VerifyLivePluginQuotaCredential(management.WithFreshAuthFiles(ctx), s.client.AuthFiles, file); err != nil {
			fetchErr = err
			prior = nil
			result.Plan = nil
			result.Windows = nil
		} else {
			result.Windows = windows
			result.Plan = plan
		}
	} else {
		if stdProvider == "copilot" {
			result.Capabilities.RefreshSupported = hasStoredQuotaCredential(file)
		}
		switch stdProvider {
		case "codex":
			plan, windows, credits, err := s.fetchCodexQuota(ctx, file, nowMS)
			if err != nil {
				fetchErr = err
			} else {
				result.Plan = plan
				result.Windows = windows
				result.ResetCredits = credits
			}

		case "claude":
			var freshPlan *QuotaPlan
			fallbackPlan := CloneClaudeProfilePlan(options.ClaudeProfilePlan)
			if options.IsClaudeProfileFresh {
				freshPlan = fallbackPlan
				if freshPlan == nil && !options.SuppressPriorClaudeProfile && prior != nil {
					freshPlan = CloneClaudeProfilePlan(prior.Plan)
				}
			}
			plan, windows, extraUsage, err := s.fetchClaudeQuota(ctx, file, nowMS, freshPlan, fallbackPlan)
			if err != nil {
				fetchErr = err
				claudePlanOnFailure = plan
				if claudePlanOnFailure == nil {
					claudePlanOnFailure = fallbackPlan
				}
			} else {
				if plan != nil {
					plan.ExtraUsage = extraUsage
				}
				result.Plan = plan
				result.ClaudeProfileObserved = s.claudeProfileObserved
				result.Windows = windows
				// Grant listing is supplementary: a failed, refused or malformed
				// grants read preserves prior grants and records a short error
				// code without failing the quota reading itself.
				if options.IsClaudeResetGrantsFresh && options.ClaudeResetGrants != nil {
					result.ResetGrants = CloneClaudeResetGrants(options.ClaudeResetGrants.Grants)
					result.ResetGrantsObserved = options.ClaudeResetGrants.Observed
					result.ResetGrantsError = options.ClaudeResetGrants.Error
				} else if options.IsClaudeResetGrantsFresh && prior != nil {
					result.ResetGrants = CloneClaudeResetGrants(prior.ResetGrants)
					result.ResetGrantsObserved = prior.ResetGrantsObserved
					result.ResetGrantsError = prior.ResetGrantsError
				} else {
					grants, grantsErr := s.fetchClaudeResetGrants(ctx, file)
					if grantsErr != "" {
						if options.ClaudeResetGrants != nil && options.ClaudeResetGrants.Observed {
							result.ResetGrants = CloneClaudeResetGrants(options.ClaudeResetGrants.Grants)
							result.ResetGrantsObserved = true
						} else if prior != nil {
							result.ResetGrants = CloneClaudeResetGrants(prior.ResetGrants)
							result.ResetGrantsObserved = prior.ResetGrantsObserved
						}
						result.ResetGrantsError = grantsErr
					} else {
						result.ResetGrants = grants
						result.ResetGrantsObserved = true
						result.ResetGrantsError = ""
					}
				}
			}

		case "antigravity":
			windows, err := s.fetchAntigravityQuota(ctx, file, nowMS)
			if err != nil {
				fetchErr = err
			} else {
				result.Windows = windows
				result.Plan = s.fetchAntigravitySubscription(ctx, file)
			}

		case "kimi":
			plan, windows, err := s.fetchKimiQuota(ctx, file, nowMS)
			if err != nil {
				fetchErr = err
			} else {
				result.Plan = plan
				result.Windows = windows
			}

		case "xai":
			plan, windows, err := s.fetchXaiQuota(ctx, file, nowMS)
			if err != nil {
				fetchErr = err
			} else {
				result.Plan = plan
				result.Windows = windows
			}

		case "copilot":
			result.Windows, fetchErr = s.fetchCopilotQuota(ctx, file)

		case "meta":
			plan, windows, err := s.fetchMetaQuota(ctx, file, nowMS)
			if err != nil {
				fetchErr = err
			} else {
				result.Plan = plan
				result.Windows = windows
			}

		case "devin":
			plan, windows, err := s.fetchDevinQuota(ctx, file, nowMS)
			if err != nil {
				fetchErr = err
			} else {
				result.Plan = plan
				result.Windows = windows
			}

		case "google-ultra":
			plan, windows, err := s.fetchGoogleUltraQuota(ctx, file, nowMS)
			if err != nil {
				fetchErr = err
			} else {
				result.Plan = plan
				result.Windows = windows
			}

		default:
			fetchErr = fmt.Errorf("provider %q does not support live quota refresh", stdProvider)
		}
	}

	if fetchErr != nil {
		failurePrior := prior
		if stdProvider == "claude" && options.SuppressPriorClaudeProfile {
			failurePrior = nil
			result.Plan = nil
			result.Windows = nil
			result.ResetCredits = nil
			result.ResetGrants = nil
			result.ResetGrantsObserved = false
			result.ResetGrantsError = ""
		}
		applyReadFailure(result, failurePrior, fetchErr)
		if stdProvider == "claude" {
			result.Plan = ApplyClaudeProfileIdentity(result.Plan, claudePlanOnFailure)
			result.Plan = withClaudeSnapshotPlan(result.Plan, file)
			result.ClaudeProfileObserved = s.claudeProfileObserved
			if options.ClaudeResetGrants != nil {
				// Keep grants, observed status, and error paired with the gate's last
				// authoritative observation (even past its fetch TTL) or active failure
				// cooldown, while preserving stale status and the prior reading's observation time.
				if options.ClaudeResetGrants.Observed {
					result.ResetGrants = CloneClaudeResetGrants(options.ClaudeResetGrants.Grants)
					result.ResetGrantsObserved = true
					result.ResetGrantsError = options.ClaudeResetGrants.Error
				} else if options.IsClaudeResetGrantsFresh {
					result.ResetGrantsError = options.ClaudeResetGrants.Error
				}
			}
		}
	} else if len(result.Windows) == 0 {
		// The read succeeded and the provider published no window. Recording that separately is
		// what keeps the console from reporting the credential as one nobody has read and asking
		// for the read that just came back empty; see QuotaStatusUnpublished.
		result.Status = QuotaStatusUnpublished
	}

	if fetchErr == nil {
		result.WarmupEvidence = s.warmupEvidence
	}
	EvaluateStatusAndRecommendation(result, nowMS)
	return result, nil
}

// resolveCodexUserAgent returns the credential's configured User-Agent header
// override when present, falling back to CodexUserAgent otherwise. Unlike Meta
// and built-in Copilot, Codex authenticates through CPA's server-side $TOKEN$
// placeholder and never reads or transmits secret tokens from the file; it
// reuses the non-secret watermark-cached catalog metadata projection (the same
// path model-alias discovery uses) and zeroes downloaded bytes immediately.
// Only caller context cancellation aborts the read; non-context download
// failures (such as demo mode 403 or missing mock routes) degrade to
// CodexUserAgent without caching the failure.
func (s *Service) resolveCodexUserAgent(ctx context.Context, file management.AuthFile) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if s.client == nil || file.RuntimeOnly || strings.TrimSpace(file.Name) == "" {
		return CodexUserAgent, nil
	}
	var (
		ua  string
		err error
	)
	switch client := s.client.(type) {
	case credentialUserAgentReader:
		ua, err = client.CredentialUserAgentForFile(ctx, file)
	case credentialDownloader:
		var raw []byte
		raw, _, err = client.DownloadAuthFile(ctx, file.Name)
		defer clear(raw)
		if err == nil {
			ua = management.ExtractAuthFileUserAgent(raw)
		}
	default:
		return CodexUserAgent, nil
	}
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		return CodexUserAgent, nil
	}
	if ua = strings.TrimSpace(ua); ua != "" {
		return ua, nil
	}
	return CodexUserAgent, nil
}

func (s *Service) codexRequestHeaders(ctx context.Context, file management.AuthFile) (map[string]string, error) {
	ua, err := s.resolveCodexUserAgent(ctx, file)
	if err != nil {
		return nil, err
	}
	// CPA substitutes "Bearer $TOKEN$" with the stored OAuth access token
	// for auth_index (see management.QuotaTokenPlaceholder). Without the
	// marker CPA forwards the request with no credential and every OAuth
	// refresh fails with 401.
	headers := management.WithQuotaCredential(map[string]string{
		"Content-Type": "application/json",
		"User-Agent":   ua,
		"Accept":       "application/json",
	})
	if accountID := resolveCodexAccountID(file); accountID != "" {
		headers["Chatgpt-Account-Id"] = accountID
	}
	return headers, nil
}

func (s *Service) fetchCodexQuota(ctx context.Context, file management.AuthFile, nowMS int64) (*QuotaPlan, []QuotaWindow, *CodexResetCreditsInfo, error) {
	headers, err := s.codexRequestHeaders(ctx, file)
	if err != nil {
		return nil, nil, nil, err
	}

	resp, err := s.SafeApiCall(ctx, file.AuthIndex, "GET", CodexUsageURL, headers, "")
	if err != nil {
		return nil, nil, nil, err
	}
	normBody, err := resp.NormalizedBody()
	if err != nil {
		return nil, nil, nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, nil, errors.New(sanitizeError(resp.StatusCode, normBody))
	}

	observation := warmup.ParseObservation("codex", normBody, nowMS)
	s.warmupEvidence = &observation
	plan, windows, credits, err := ParseCodexUsage(normBody, nowMS)
	if err != nil {
		return nil, nil, nil, err
	}

	// Prefer the live subscription endpoint: it reports the current billing window,
	// while the credential's id_token only carries the window recorded at its last
	// upstream subscription check. The probe runs even when the usage payload
	// supplied an expiry, because probing only ever replaces a less authoritative
	// value with a fresher one.
	s.applyCodexSubscription(ctx, file, headers, plan)

	credits = s.fetchCodexResetCredits(ctx, file, headers, credits)
	return plan, windows, credits, nil
}

// applyCodexSubscription fills in a Codex plan's renewal instant. The live
// subscription endpoint is authoritative and wins whenever it answers; otherwise,
// for a plan with no expiry yet, the credential's id_token claim is used and tagged
// as a snapshot, because a token minted after the window it describes still carries
// the older window. Callers render that tag as a lower bound instead of a verified
// renewal date, and leave an unlabeled value alone rather than claiming a source.
//
// ExpiresLabel is derived text for the instant it was computed from, so it is
// cleared on every reassignment: a label left behind by the usage payload would
// otherwise describe a different expiry than the one this plan now carries.
func (s *Service) applyCodexSubscription(ctx context.Context, file management.AuthFile, headers map[string]string, plan *QuotaPlan) {
	if plan == nil {
		return
	}

	// The endpoint answers 400 without account_id, so an unresolved account id skips
	// the probe rather than issuing a call that cannot succeed.
	if accountID := resolveCodexAccountID(file); accountID != "" {
		target := CodexSubscriptionURL + "?account_id=" + url.QueryEscape(accountID)
		if resp, err := s.SafeApiCall(ctx, file.AuthIndex, "GET", target, headers, ""); err == nil {
			if body, errBody := resp.NormalizedBody(); errBody == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
				if sub, ok := ParseCodexSubscription(body); ok {
					untilMS := sub.UntilAtMS
					plan.StartsAtMS = sub.StartAtMS
					plan.ExpiresAtMS = &untilMS
					plan.BillingPeriod = sub.BillingPeriod
					plan.ExpiresLabel = ""
					plan.ExpiresSource = PlanSourceLiveSubscription
					plan.IsAutoRenewing = sub.ShouldRenew
					return
				}
			}
		}
	}

	// An expiry the usage payload already supplied stays as it is: it carries no
	// verified provenance, and overwriting it with the snapshot would replace one
	// unverified value with another while implying it came from the id_token. Its
	// label still matches, because the instant is untouched.
	if plan.ExpiresAtMS != nil {
		return
	}

	if untilMS, ok := file.CodexSubscriptionActiveUntil(); ok && untilMS > 0 {
		if startMS, hasStart := file.CodexSubscriptionActiveStart(); hasStart && startMS > 0 && startMS < untilMS {
			plan.StartsAtMS = &startMS
		}
		plan.ExpiresAtMS = &untilMS
		plan.ExpiresLabel = ""
		plan.ExpiresSource = PlanSourceCredentialSnapshot
	}
}

func codexResetCreditsWithError(usageCredits *CodexResetCreditsInfo, errText string) *CodexResetCreditsInfo {
	safeErr := security.RedactText(strings.TrimSpace(errText))
	if safeErr == "" {
		safeErr = "request failed"
	}
	if usageCredits != nil {
		out := *usageCredits
		out.Error = safeErr
		return &out
	}
	return &CodexResetCreditsInfo{Error: safeErr}
}

// fetchCodexResetCredits queries the dedicated rate-limit-reset-credits
// endpoint, which lists individual credit expiries that the usage payload
// omits. CPAMC precedence: dedicated available_count first, usage payload as
// fallback; the richer credits list wins; applicable counts prefer usage.
func (s *Service) fetchCodexResetCredits(ctx context.Context, file management.AuthFile, headers map[string]string, usageCredits *CodexResetCreditsInfo) *CodexResetCreditsInfo {
	creditsHeaders := map[string]string{
		"Content-Type": "application/json",
		"User-Agent":   CodexUserAgent,
		"Accept":       "application/json",
		"OpenAI-Beta":  "codex-1",
		"Originator":   "Codex Desktop",
	}
	for key, value := range headers {
		if strings.EqualFold(key, "Content-Type") {
			continue
		}
		if strings.EqualFold(key, "User-Agent") {
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				creditsHeaders["User-Agent"] = trimmed
			}
			continue
		}
		creditsHeaders[key] = value
	}

	resp, err := s.SafeApiCall(ctx, file.AuthIndex, "GET", CodexResetCreditsURL, creditsHeaders, "")
	if err != nil {
		return codexResetCreditsWithError(usageCredits, err.Error())
	}
	normBody, err := resp.NormalizedBody()
	if err != nil {
		return codexResetCreditsWithError(usageCredits, "invalid_payload")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return codexResetCreditsWithError(usageCredits, sanitizeError(resp.StatusCode, normBody))
	}
	dedicated, err := ParseCodexResetCreditsPayload(normBody)
	if err != nil || dedicated == nil {
		return codexResetCreditsWithError(usageCredits, "invalid_payload")
	}

	if usageCredits == nil {
		return dedicated
	}

	merged := &CodexResetCreditsInfo{
		AvailableCount:           usageCredits.AvailableCount,
		ApplicableAvailableCount: usageCredits.ApplicableAvailableCount,
		Credits:                  usageCredits.Credits,
	}
	// The dedicated endpoint is the authority on the count, so a zero it states
	// replaces a positive figure left over in the usage payload.
	if dedicated.hasAvailableCount {
		merged.AvailableCount = dedicated.AvailableCount
	} else if merged.AvailableCount == 0 && len(dedicated.Credits) > 0 {
		merged.AvailableCount = len(dedicated.Credits)
	}
	if len(dedicated.Credits) > 0 {
		merged.Credits = dedicated.Credits
	}
	if merged.ApplicableAvailableCount == 0 {
		merged.ApplicableAvailableCount = dedicated.ApplicableAvailableCount
	}
	return merged
}

// fetchClaudeQuota reads the usage windows, and the profile for the plan unless freshPlan is
// given: the plan changes with a subscription, not between two usage reads, and every request
// spent on it counts against the same host-wide rate limit as the usage read. When a live
// profile read fails while usage succeeds, fallbackPlan supplies the cached profile,
// or the CPA snapshot can fill in the unknown identity.
func (s *Service) fetchClaudeQuota(ctx context.Context, file management.AuthFile, nowMS int64, freshPlan, fallbackPlan *QuotaPlan) (*QuotaPlan, []QuotaWindow, *QuotaExtraUsage, error) {
	headers := management.WithQuotaCredential(map[string]string{
		"Accept":         "application/json",
		"Content-Type":   "application/json",
		"anthropic-beta": "oauth-2025-04-20",
	})

	var plan *QuotaPlan
	if freshPlan != nil {
		// Profile-only copy, because balances and extra usage below are this reading's own.
		plan = CloneClaudeProfilePlan(freshPlan)
	} else {
		profResp, profErr := s.SafeApiCall(ctx, file.AuthIndex, "GET", ClaudeProfileURL, headers, "")
		// A 429 on the profile read means this host is being paced; the usage read sent right
		// after it would most likely draw the same answer and only deepen the limit.
		if profErr == nil {
			if rateLimitedErr := rateLimitedErrorOf(profResp, s.now()); rateLimitedErr != nil {
				return nil, nil, nil, rateLimitedErr
			}
		}
		if profErr == nil && profResp.StatusCode == 200 {
			if normProf, err := profResp.NormalizedBody(); err == nil {
				if parsed, parseErr := parseClaudeProfile(normProf); parseErr == nil && parsed != nil && parsed.PlanType != "" {
					plan = parsed
					s.claudeProfileObserved = true
				}
			}
		}
	}

	usageResp, usageErr := s.SafeApiCall(ctx, file.AuthIndex, "GET", ClaudeUsageURL, headers, "")
	if usageErr != nil {
		return plan, nil, nil, usageErr
	}
	normUsage, err := usageResp.NormalizedBody()
	if err != nil {
		return plan, nil, nil, err
	}
	if rateLimitedErr := rateLimitedErrorOf(usageResp, s.now()); rateLimitedErr != nil {
		return plan, nil, nil, rateLimitedErr
	}
	if usageResp.StatusCode < 200 || usageResp.StatusCode >= 300 {
		return plan, nil, nil, errors.New(sanitizeError(usageResp.StatusCode, normUsage))
	}

	observation := warmup.ParseObservation("claude", normUsage, nowMS)
	s.warmupEvidence = &observation
	windows, extraUsage, err := ParseClaudeUsage(normUsage, nowMS)
	if err != nil {
		return plan, nil, nil, err
	}
	// Balances and extra usage come from this usage read, even with a fallback or unknown plan.
	balances := ParseClaudeBalances(normUsage)
	if plan == nil {
		plan = CloneClaudeProfilePlan(fallbackPlan)
	}
	plan = withClaudeSnapshotPlan(plan, file)
	if plan == nil && (len(balances) > 0 || extraUsage != nil) {
		plan = &QuotaPlan{Tier: "unknown"}
	}
	if plan != nil {
		plan.Balances = balances
	}
	return plan, windows, extraUsage, nil
}

// fetchClaudeResetGrants lists Anthropic reset grants for display. It is a
// read of the same usage endpoint with the grant program's query parameters,
// spaced after the primary usage read so Anthropic does not answer the pair as
// a burst 429. It never claims anything: spending an entitlement is out of
// scope. Failures return a short sanitized error code so callers can preserve
// prior grants and distinguish an outage from zero grants.
func (s *Service) fetchClaudeResetGrants(ctx context.Context, file management.AuthFile) ([]ClaudeResetGrant, string) {
	if s.claudeGrantsDelay > 0 {
		timer := time.NewTimer(s.claudeGrantsDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ClaudeResetGrantsErrorUpstream
		case <-timer.C:
		}
	}
	headers := management.WithQuotaCredential(map[string]string{
		"Accept":         "application/json",
		"Content-Type":   "application/json",
		"anthropic-beta": "oauth-2025-04-20",
		"x-app":          "cli",
		"User-Agent":     ClaudeCLIUserAgent,
	})
	resp, err := s.SafeApiCall(ctx, file.AuthIndex, "GET", ClaudeUsageURL+"?cedar_ember=1&skip_spend=1", headers, "")
	if err != nil {
		return nil, ClaudeResetGrantsErrorUpstream
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, ClaudeResetGrantsErrorRateLimited
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, ClaudeResetGrantsErrorAuth
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, ClaudeResetGrantsErrorUpstream
	}
	normBody, err := resp.NormalizedBody()
	if err != nil {
		return nil, ClaudeResetGrantsErrorInvalidPayload
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(normBody, &envelope); err != nil {
		return nil, ClaudeResetGrantsErrorInvalidPayload
	}
	grants := ParseClaudeResetGrants(normBody)
	if grants == nil {
		if rawBlock, present := envelope["cedar_ember"]; present && strings.TrimSpace(string(rawBlock)) != "null" {
			return nil, ClaudeResetGrantsErrorInvalidPayload
		}
		return nil, ""
	}
	return grants, ""
}

func (s *Service) fetchAntigravityQuota(ctx context.Context, file management.AuthFile, nowMS int64) ([]QuotaWindow, error) {
	projectID := resolveAntigravityProjectID(file)
	if projectID == "" {
		return nil, errors.New("antigravity auth file missing project_id")
	}

	headers := management.WithQuotaCredential(map[string]string{
		"Content-Type": "application/json",
		"Accept":       "application/json",
		"User-Agent":   AntigravityUserAgent,
	})
	reqData := fmt.Sprintf(`{"project":%q}`, projectID)

	urls := []string{
		AntigravityQuotaURLDaily,
		AntigravityQuotaURLSandbox,
		AntigravityQuotaURLCloud,
	}

	var lastErr error
	for _, targetURL := range urls {
		resp, err := s.SafeApiCall(ctx, file.AuthIndex, "POST", targetURL, headers, reqData)
		if err != nil {
			lastErr = err
			continue
		}
		normBody, bErr := resp.NormalizedBody()
		if bErr != nil {
			lastErr = bErr
			continue
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return ParseAntigravityUsage(normBody, nowMS, 0)
		}
		lastErr = errors.New(sanitizeError(resp.StatusCode, normBody))
	}

	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("antigravity quota query failed")
}

// kimiUsageURLFor picks the host a Kimi credential's usage is read from.
//
// kimi.com and kimi.ai are separate account systems: a token of one is refused by
// the other, and sending it there would hand a credential to a host it was not
// issued for. CPA's own login names an international credential "kimi-ai" in its
// type, provider and file name, which is all the credential list exposes; the
// file's `domain` field is not read, because that would mean downloading the token.
func kimiUsageURLFor(file management.AuthFile) string {
	for _, value := range []string{file.Type, file.Provider, file.Name} {
		normalized := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(value)), "_", "-")
		if strings.Contains(normalized, "kimi-ai") || strings.Contains(normalized, "kimi.ai") {
			return KimiInternationalUsageURL
		}
	}
	return KimiUsageURL
}

func (s *Service) fetchKimiQuota(ctx context.Context, file management.AuthFile, nowMS int64) (*QuotaPlan, []QuotaWindow, error) {
	headers := management.WithQuotaCredential(map[string]string{
		"Accept": "application/json",
	})
	usageURL := kimiUsageURLFor(file)
	resp, err := s.SafeApiCall(ctx, file.AuthIndex, "GET", usageURL, headers, "")
	if err != nil {
		return nil, nil, err
	}
	normBody, err := resp.NormalizedBody()
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, errors.New(sanitizeError(resp.StatusCode, normBody))
	}
	windows, err := ParseKimiUsage(normBody, nowMS)
	if err != nil {
		return nil, nil, err
	}

	// The profile is optional metadata, not quota evidence. A failed read must
	// neither discard these windows nor claim the previous plan is still current.
	plan := &QuotaPlan{PlanType: "standard", PlanLabel: "Kimi Coding API", Tier: "standard"}
	profileURL := KimiProfileURL
	if usageURL == KimiInternationalUsageURL {
		profileURL = KimiInternationalProfileURL
	}
	profileCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	profileResp, err := s.SafeApiCall(profileCtx, file.AuthIndex, "GET", profileURL, headers, "")
	if err != nil || profileResp.StatusCode < 200 || profileResp.StatusCode >= 300 {
		return plan, windows, nil
	}
	if profileBody, err := profileResp.NormalizedBody(); err == nil {
		if label := parseKimiPlanName(profileBody); label != "" {
			plan.PlanLabel = label
		}
	}
	return plan, windows, nil
}

// fetchXaiQuota reads the CLI's two billing documents, and falls back to the paid-account health
// probe for credentials neither document recognises.
//
// The credits document carries the subscription's own window while the plain one carries the
// metered ledger, and a subscription account publishes nothing in the ledger. Reading only the
// ledger reported every SuperGrok credential as having no usage at all — the plan label still
// arrived from the subscription endpoints, which is what made the empty reading look like a
// missing one rather than a read that found nothing.
func (s *Service) fetchXaiQuota(ctx context.Context, file management.AuthFile, nowMS int64) (*QuotaPlan, []QuotaWindow, error) {
	headers := management.WithQuotaCredential(map[string]string{
		"x-xai-token-auth":      "xai-grok-cli",
		"x-grok-client-version": XaiGrokClientVersion,
		"user-agent":            XaiGrokUserAgent,
		"Accept":                "*/*",
	})

	creditsResp, creditsErr := s.SafeApiCall(ctx, file.AuthIndex, "GET", XaiBillingWeeklyURL, headers, "")
	var creditsBody []byte
	if creditsErr == nil && creditsResp.StatusCode == 200 {
		creditsBody, _ = creditsResp.NormalizedBody()
	}

	resp, err := s.SafeApiCall(ctx, file.AuthIndex, "GET", XaiBillingMonthlyURL, headers, "")
	var monthlyBody []byte
	if err == nil && resp.StatusCode == 200 {
		monthlyBody, _ = resp.NormalizedBody()
	}

	// A document that is missing or unreadable is not a failure on its own: whichever one the
	// account publishes is the reading. Only a pair that yields no plan at all falls through.
	if plan, windows, parseErr := ParseXaiBillingDocuments(creditsBody, monthlyBody, nowMS); parseErr == nil {
		s.applyXaiSubscription(ctx, file, headers, plan)
		return plan, windows, nil
	}

	paidHeaders := management.WithQuotaCredential(map[string]string{
		"Accept": "application/json",
	})
	meResp, meErr := s.SafeApiCall(ctx, file.AuthIndex, "GET", XaiApiMeURL, paidHeaders, "")
	if meErr == nil && meResp.StatusCode == 200 {
		plan := &QuotaPlan{
			PlanType:  "paid",
			PlanLabel: "xAI API Paid",
			Tier:      "standard",
		}
		return plan, []QuotaWindow{}, nil
	}

	// Neither document carried a plan and the paid probe did not recognise the credential either,
	// so the reason to report is whichever read actually failed. A billing read that answered is
	// not that reason, which is why the status test comes before the transport one.
	if resp.StatusCode != 0 && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		normBody, _ := resp.NormalizedBody()
		return nil, nil, errors.New(sanitizeError(resp.StatusCode, normBody))
	}
	if err != nil {
		return nil, nil, err
	}
	if creditsErr != nil {
		return nil, nil, creditsErr
	}
	return nil, nil, errors.New("xAI quota fetch failed")
}

// fetchDevinQuota reads a Devin credential's seat status.
//
// The request is a POST whose body carries CPA's credential marker: Devin's seat
// API authenticates from the `apiKey` request field rather than a header, so the
// token is substituted inside the payload by CPA and never reaches this process.
func (s *Service) fetchDevinQuota(ctx context.Context, file management.AuthFile, nowMS int64) (*QuotaPlan, []QuotaWindow, error) {
	body, err := BuildDevinQuotaRequestBody()
	if err != nil {
		return nil, nil, err
	}
	headers := map[string]string{
		"Content-Type":             "application/json",
		"Connect-Protocol-Version": DevinConnectProtocolVersion,
	}

	resp, err := s.SafeApiCall(ctx, file.AuthIndex, http.MethodPost, DevinSeatStatusURL, headers, body)
	if err != nil {
		return nil, nil, err
	}
	normBody, err := resp.NormalizedBody()
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, errors.New(sanitizeError(resp.StatusCode, normBody))
	}
	return ParseDevinSeatStatus(normBody, nowMS)
}

// Preflight refusal errors for Codex reset credit redemption. Callers inspect
// these with errors.Is to separate refusals before POST /consume from an
// uncertain consume outcome.
var (
	ErrCodexResetCreditBankUnreadable       = errors.New("could not read available reset credits; no credit redeemed")
	ErrNoEligibleCodexResetCredit           = errors.New("no available unexpired reset credit with an id; no credit redeemed")
	ErrRequestedCodexResetCreditUnavailable = errors.New("selected reset credit is unavailable or expired; no credit redeemed")
)

// RedeemCodexCredit consumes an available rate limit reset credit for a Codex credential
// and returns the redeemed credit ID.
//
// When requestedCreditID is non-empty, only that exact available unexpired credit may be
// redeemed; if it is missing, used, or expired, redemption refuses rather than falling back
// to another card. When requestedCreditID is empty, the earliest-expiring eligible credit
// is selected automatically.
//
// The consume route carries the same ChatGPT account id as the read probes, so spending a
// credit stays scoped to the credential it was read from.
func (s *Service) RedeemCodexCredit(ctx context.Context, file management.AuthFile, requestedCreditID string) (string, error) {
	if s.client == nil {
		return "", errors.New("CPA client is not configured")
	}
	authIndex := strings.TrimSpace(file.AuthIndex)
	if authIndex == "" {
		return "", errors.New("auth_index is required")
	}
	file.AuthIndex = authIndex
	headers, err := s.codexRequestHeaders(ctx, file)
	if err != nil {
		return "", fmt.Errorf("redeem codex credit: %w", err)
	}

	// Without credit_id, upstream may spend a later-expiring credit first.
	// Read the current bank and verify the requested credit or select the soonest-expiring one.
	credits := s.fetchCodexResetCredits(ctx, file, headers, nil)
	if credits == nil || credits.Error != "" {
		return "", ErrCodexResetCreditBankUnreadable
	}
	credit, err := selectCodexResetCredit(credits.Credits, s.Now().UnixMilli(), requestedCreditID)
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(struct {
		CreditID        string `json:"credit_id"`
		RedeemRequestID string `json:"redeem_request_id"`
	}{CreditID: credit.ID, RedeemRequestID: uuid.New().String()})
	if err != nil {
		return "", err
	}

	resp, err := s.SafeApiCall(ctx, authIndex, "POST", CodexRedeemCreditURL, headers, string(body))
	if err != nil {
		return "", fmt.Errorf("redeem codex credit: %w", err)
	}
	normBody, err := resp.NormalizedBody()
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", errors.New(sanitizeError(resp.StatusCode, normBody))
	}
	// A 2xx alone does not spend a credit: only an explicit confirmation does.
	// Anything else is an unknown outcome, so the operator refreshes and decides
	// instead of blindly spending another credit on retry.
	var consumeOutcome struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(normBody, &consumeOutcome); err != nil {
		return "", fmt.Errorf("redeem codex credit: unexpected upstream response: %w", err)
	}
	if consumeOutcome.Code != "reset" && consumeOutcome.Code != "already_redeemed" {
		return "", errors.New("redeem codex credit: upstream did not confirm the reset; refresh the quota before trying again")
	}
	return credit.ID, nil
}

func selectCodexResetCredit(credits []CodexResetCredit, nowMS int64, requestedCreditID string) (CodexResetCredit, error) {
	available := make([]CodexResetCredit, 0, len(credits))
	for _, credit := range credits {
		creditID := strings.TrimSpace(credit.ID)
		if creditID == "" || strings.TrimSpace(credit.Status) != "available" {
			continue
		}
		if credit.ExpiresAtMS != nil && *credit.ExpiresAtMS <= nowMS {
			continue
		}
		credit.ID = creditID
		available = append(available, credit)
	}
	if targetID := strings.TrimSpace(requestedCreditID); targetID != "" {
		for _, credit := range available {
			if credit.ID == targetID {
				return credit, nil
			}
		}
		return CodexResetCredit{}, ErrRequestedCodexResetCreditUnavailable
	}
	sort.Slice(available, func(i, j int) bool {
		left, right := available[i], available[j]
		if order := compareCreditInstant(left.ExpiresAtMS, right.ExpiresAtMS); order != 0 {
			return order < 0
		}
		if order := compareCreditInstant(left.GrantedAtMS, right.GrantedAtMS); order != 0 {
			return order < 0
		}
		return left.ID < right.ID
	})
	if len(available) == 0 {
		return CodexResetCredit{}, ErrNoEligibleCodexResetCredit
	}
	return available[0], nil
}

func compareCreditInstant(left, right *int64) int {
	if left == nil && right == nil {
		return 0
	}
	if left == nil {
		return 1
	}
	if right == nil {
		return -1
	}
	return cmp.Compare(*left, *right)
}

// AuthFiles fetches the live CPA credential listing without caching so callers
// can re-verify credential identity before applying sensitive post-read actions.
func (s *Service) AuthFiles(ctx context.Context) (management.AuthFilesResponse, error) {
	if s.client == nil {
		return management.AuthFilesResponse{}, errors.New("CPA client is not configured")
	}
	return s.client.AuthFiles(ctx)
}

func (s *Service) Plugins(ctx context.Context) ([]management.PluginItem, error) {
	if s.client == nil {
		return nil, errors.New("CPA client is not configured")
	}
	return s.client.Plugins(ctx)
}

// ClearCPACooldown resets the CPA error cooldown for an auth_index.
func (s *Service) ClearCPACooldown(ctx context.Context, authIndex string) error {
	if s.client == nil {
		return errors.New("CPA client is not configured")
	}
	return s.client.ResetQuota(ctx, authIndex)
}
