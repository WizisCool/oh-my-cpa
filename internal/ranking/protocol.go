package ranking

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

const (
	DefaultServiceURL = repository.DefaultRankingServiceURL

	// BoardCost ranks estimated reference spend in USD, a decimal string with two places.
	BoardCost    = "cost"
	BoardUsage   = "usage"
	BoardCache   = "cache"
	BoardSuccess = "success"
	BoardTTFT    = "ttft"

	PeriodToday     = "today"
	PeriodYesterday = "yesterday"
	PeriodWeek      = "week"
	PeriodMonth     = "month"
	PeriodYear      = "year"
	PeriodAll       = "all"

	SchemaVersion  = 1
	MaxReportItems = 1024
	MaxReportBytes = 512 * 1024

	// ReportingClient is the public product slug every report names, so a seat's standing
	// says which management panel reported it.
	ReportingClient = "oh-my-cpa"
	// maxReportingClients bounds the panels kept per seat; a seat has one per writer.
	maxReportingClients = 8

	maxLeaderboardResponseBytes = 2 * 1024 * 1024
	maxCatalogResponseBytes     = 256 * 1024
	maxAvatarImageBytes         = 256 * 1024
	maxControlResponseBytes     = 64 * 1024
	gzipThresholdBytes          = 1024
)

var (
	AllBoards  = []string{BoardUsage, BoardCost, BoardCache, BoardSuccess, BoardTTFT}
	AllPeriods = []string{PeriodToday, PeriodYesterday, PeriodWeek, PeriodMonth, PeriodYear, PeriodAll}

	ErrUpstreamRequestFailed = errors.New("ranking service request failed")
	ErrUpstreamProtocol      = errors.New("invalid response from ranking service")

	avatarRelPathPattern = regexp.MustCompile(`^images/[a-zA-Z0-9_./-]+$`)

	githubUserIDPattern      = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)
	githubAvatarVersionMatch = regexp.MustCompile(`^[0-9]{1,6}$`)
)

// GitHubAvatarOrigin is the one host GitHub serves account avatars from.
const GitHubAvatarOrigin = "https://avatars.githubusercontent.com"

// githubAvatarFetchSize is the edge GitHub scales an avatar to: twice the largest place the console
// draws one, so it stays sharp on a dense screen.
const githubAvatarFetchSize = "112"

const maxGitHubAvatarDimension = 1024

func IsValidBoard(board string) bool {
	switch board {
	case BoardCost, BoardUsage, BoardCache, BoardSuccess, BoardTTFT:
		return true
	default:
		return false
	}
}

func IsValidPeriod(period string) bool {
	switch period {
	case PeriodToday, PeriodYesterday, PeriodWeek, PeriodMonth, PeriodYear, PeriodAll:
		return true
	default:
		return false
	}
}

// GenerateCredential creates a 32-byte cryptographically random writer secret
// encoded as a 43-character unpadded base64url token per upstream protocol.
func GenerateCredential() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate ranking credential: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

// UpstreamError represents a structured error response from a Ranking server.
type UpstreamError struct {
	StatusCode        int
	Code              string
	Message           string
	RetryAfterSeconds int
	ConflictRevision  *int64
}

func (e *UpstreamError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != "" {
		return fmt.Sprintf("ranking upstream error (%d %s): %s", e.StatusCode, e.Code, e.Message)
	}
	return fmt.Sprintf("ranking upstream HTTP %d: %s", e.StatusCode, e.Message)
}

// RegisterStartResult is returned by POST /v1/clients/register/start.
type RegisterStartResult struct {
	RequestID    string `json:"request_id"`
	AuthorizeURL string `json:"authorize_url"`
}

// RegisterCompleteResult is returned by POST /v1/clients/register/complete.
type RegisterCompleteResult struct {
	Pending           bool
	RetryAfterSeconds int
	Created           bool
	ClientID          string  `json:"client_id"`
	DisplayName       string  `json:"display_name"`
	AvatarID          string  `json:"avatar_id"`
	AvatarURL         *string `json:"avatar_url"`
}

// LeaderboardEntry is one public row from GET /v1/leaderboards/{board}/{period}.
type LeaderboardEntry struct {
	Rank        int    `json:"rank"`
	ClientID    string `json:"client_id"`
	DisplayName string `json:"display_name"`
	AvatarID    string `json:"avatar_id"`
	// AvatarURL is the seat's GitHub avatar in its canonical form, or nil when the seat has none;
	// the catalog avatar named by AvatarID stands in for it.
	AvatarURL *string `json:"avatar_url"`
	// ReportingClients are the public product slugs of the panels that report for the seat,
	// in the service's lexical order; empty when none named itself.
	ReportingClients []string `json:"reporting_clients"`
	Metric           string   `json:"metric"`
}

// LeaderboardResponse is the upstream public leaderboard payload.
type LeaderboardResponse struct {
	Board       string             `json:"board"`
	Period      string             `json:"period"`
	Start       string             `json:"start"`
	End         *string            `json:"end"`
	GeneratedAt string             `json:"generated_at"`
	Entries     []LeaderboardEntry `json:"entries"`
	ETag        string             `json:"-"`
	NotModified bool               `json:"-"`
}

// AvatarCatalogItem is one entry from /avatars/catalog.json.
type AvatarCatalogItem struct {
	AvatarID int64  `json:"avatar_id"`
	Path     string `json:"path"`
}

// AvatarCatalog is the validated avatar catalog from /avatars/catalog.json.
type AvatarCatalog struct {
	DefaultAvatarID int64               `json:"default_avatar_id"`
	Avatars         []AvatarCatalogItem `json:"avatars"`
	ETag            string              `json:"-"`
}

// AvatarImage holds a validated avatar binary fetched from /avatars/{path}.
type AvatarImage struct {
	Data        []byte
	ContentType string
	ETag        string
}

// ReportItem matches the 13-field upstream daily snapshot schema.
type ReportItem struct {
	Model            string   `json:"model"`
	TotalTokens      string   `json:"total_tokens"`
	InputTokens      string   `json:"input_tokens"`
	OutputTokens     string   `json:"output_tokens"`
	CacheReadTokens  string   `json:"cache_read_tokens"`
	CacheWriteTokens string   `json:"cache_write_tokens"`
	ReasoningTokens  string   `json:"reasoning_tokens"`
	RequestCount     string   `json:"request_count"`
	SuccessCount     string   `json:"success_count"`
	TTFTAvgMS        *float64 `json:"ttft_avg_ms"`
	TTFTSamples      string   `json:"ttft_samples"`
	LatencyAvgMS     *float64 `json:"latency_avg_ms"`
	LatencySamples   string   `json:"latency_samples"`
}

// ReportPayload is the top-level PUT /v1/clients/report/{utc_day} JSON body.
type ReportPayload struct {
	SchemaVersion   int          `json:"schema_version"`
	Revision        string       `json:"revision"`
	ReportingClient string       `json:"reporting_client"`
	Items           []ReportItem `json:"items"`
}

// Client speaks the CPA Usage Ranking HTTP JSON protocol.
type Client struct {
	transport http.RoundTripper
	timeout   time.Duration
	// githubAvatarOrigin is GitHubAvatarOrigin, replaced only by tests.
	githubAvatarOrigin string

	clientMu sync.RWMutex
	httpPool map[scopedClientKey]*http.Client
}

type scopedClientKey struct {
	origin                   string
	allowSameOriginRedirects bool
}

func NewClient(transport http.RoundTripper, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = defaultHTTPTimeout
	}
	return &Client{
		transport:          transport,
		timeout:            timeout,
		githubAvatarOrigin: GitHubAvatarOrigin,
		httpPool:           make(map[scopedClientKey]*http.Client),
	}
}

// scopedClient returns a pooled SSRF-guarded keep-alive HTTP client for HTTPS or
// literal-IP endpoints so bursts (e.g., 5 boards + avatars) reuse TCP/TLS/HTTP2
// connections. Plaintext HTTP hostnames require per-call DNS pinning and use a
// fresh one-shot client.
func (c *Client) scopedClient(ctx context.Context, serviceURL string, allowSameOriginRedirects bool) (*http.Client, error) {
	normalized, err := ValidateAndNormalizeServiceURL(serviceURL)
	if err != nil {
		return nil, err
	}
	parsed, err := url.Parse(normalized)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidServiceURL, err)
	}
	if parsed.Scheme == "http" && !parseHostIP(parsed.Hostname()).IsValid() {
		return buildScopedHTTPClient(ctx, c.transport, normalized, allowSameOriginRedirects, c.timeout)
	}
	origin, err := originOf(normalized)
	if err != nil {
		return buildScopedHTTPClient(ctx, c.transport, normalized, allowSameOriginRedirects, c.timeout)
	}
	key := scopedClientKey{origin: origin, allowSameOriginRedirects: allowSameOriginRedirects}
	c.clientMu.RLock()
	pooled := c.httpPool[key]
	c.clientMu.RUnlock()
	if pooled != nil {
		return pooled, nil
	}
	built, err := buildScopedHTTPClientWithPooling(ctx, c.transport, normalized, allowSameOriginRedirects, c.timeout, true)
	if err != nil {
		return nil, err
	}
	c.clientMu.Lock()
	if existing := c.httpPool[key]; existing != nil {
		c.clientMu.Unlock()
		return existing, nil
	}
	if len(c.httpPool) >= 16 {
		clear(c.httpPool)
	}
	c.httpPool[key] = built
	c.clientMu.Unlock()
	return built, nil
}

// StartRegistration calls POST /v1/clients/register/start. It omits return_to so the ranking
// service shows its built-in completion page while the console settles via register/complete
// polling, and omits avatar_id so the seat shows its GitHub avatar with the catalog default fallback.
func (c *Client) StartRegistration(ctx context.Context, serviceURL, secret, serverID string) (RegisterStartResult, error) {
	httpClient, err := c.scopedClient(ctx, serviceURL, false)
	if err != nil {
		return RegisterStartResult{}, err
	}
	encoded, err := json.Marshal(map[string]string{
		"server_id": strings.TrimSpace(serverID),
	})
	if err != nil {
		return RegisterStartResult{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, joinEndpoint(serviceURL, "/v1/clients/register/start"), bytes.NewReader(encoded))
	if err != nil {
		return RegisterStartResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return RegisterStartResult{}, sanitizeTransportErr(err, secret)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return RegisterStartResult{}, parseUpstreamError(resp, readErrorPrefix(resp.Body, maxControlResponseBytes), secret)
	}
	raw, err := readBounded(resp.Body, maxControlResponseBytes)
	if err != nil {
		return RegisterStartResult{}, sanitizeTransportErr(err, secret)
	}
	var result RegisterStartResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return RegisterStartResult{}, fmt.Errorf("%w: invalid registration start response", ErrUpstreamProtocol)
	}
	if strings.TrimSpace(result.RequestID) == "" || strings.TrimSpace(result.AuthorizeURL) == "" {
		return RegisterStartResult{}, fmt.Errorf("%w: incomplete registration start response", ErrUpstreamProtocol)
	}
	if err := validateAuthorizeURL(serviceURL, result.AuthorizeURL); err != nil {
		return RegisterStartResult{}, fmt.Errorf("%w: %v", ErrUpstreamProtocol, err)
	}
	if secret != "" && (strings.Contains(result.RequestID, secret) || containsEncodedSecret(result.AuthorizeURL, secret)) {
		return RegisterStartResult{}, fmt.Errorf("%w: registration start response contained sensitive credential material", ErrUpstreamProtocol)
	}
	return result, nil
}

// CompleteRegistration calls POST /v1/clients/register/complete.
func (c *Client) CompleteRegistration(ctx context.Context, serviceURL, secret, requestID string) (RegisterCompleteResult, error) {
	httpClient, err := c.scopedClient(ctx, serviceURL, false)
	if err != nil {
		return RegisterCompleteResult{}, err
	}
	encoded, err := json.Marshal(map[string]string{"request_id": requestID})
	if err != nil {
		return RegisterCompleteResult{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, joinEndpoint(serviceURL, "/v1/clients/register/complete"), bytes.NewReader(encoded))
	if err != nil {
		return RegisterCompleteResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return RegisterCompleteResult{}, sanitizeTransportErr(err, secret)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusAccepted {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		retryAfter := parseRetryAfterSeconds(resp.Header.Get("Retry-After"))
		if retryAfter <= 0 {
			retryAfter = 2
		}
		return RegisterCompleteResult{
			Pending:           true,
			RetryAfterSeconds: retryAfter,
		}, nil
	}

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return RegisterCompleteResult{}, parseUpstreamError(resp, readErrorPrefix(resp.Body, maxControlResponseBytes), secret)
	}
	raw, err := readBounded(resp.Body, maxControlResponseBytes)
	if err != nil {
		return RegisterCompleteResult{}, sanitizeTransportErr(err, secret)
	}
	var result RegisterCompleteResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return RegisterCompleteResult{}, fmt.Errorf("%w: invalid registration completion response", ErrUpstreamProtocol)
	}
	if _, ok := parsePositiveInt64(result.ClientID); !ok {
		return RegisterCompleteResult{}, fmt.Errorf("%w: invalid client_id in registration completion response", ErrUpstreamProtocol)
	}
	if _, ok := parsePositiveInt64(result.AvatarID); !ok {
		return RegisterCompleteResult{}, fmt.Errorf("%w: invalid avatar_id in registration completion response", ErrUpstreamProtocol)
	}
	result.AvatarURL = normalizeGitHubAvatarURLPtr(result.AvatarURL)
	result.Created = resp.StatusCode == http.StatusCreated
	return result, nil
}

// Withdraw calls POST /v1/clients/withdraw and requires 204 No Content.
func (c *Client) Withdraw(ctx context.Context, serviceURL, secret string) error {
	httpClient, err := c.scopedClient(ctx, serviceURL, false)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, joinEndpoint(serviceURL, "/v1/clients/withdraw"), http.NoBody)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return sanitizeTransportErr(err, secret)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNoContent {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil
	}
	raw, _ := readBounded(resp.Body, maxControlResponseBytes)
	return parseUpstreamError(resp, raw, secret)
}

// PutDailyReport uploads a pre-serialized daily snapshot for utcDay and confirms
// that upstream returns HTTP 200 with a revision numerically equal to expectedRevision.
func (c *Client) PutDailyReport(ctx context.Context, serviceURL, secret, utcDay string, expectedRevision int64, payloadJSON []byte) (int64, error) {
	httpClient, err := c.scopedClient(ctx, serviceURL, false)
	if err != nil {
		return 0, err
	}
	bodyBytes := payloadJSON
	contentEncoding := ""
	if len(payloadJSON) > gzipThresholdBytes {
		var compressed bytes.Buffer
		gz := gzip.NewWriter(&compressed)
		if _, wErr := gz.Write(payloadJSON); wErr == nil && gz.Close() == nil && compressed.Len() < len(payloadJSON) {
			bodyBytes = compressed.Bytes()
			contentEncoding = "gzip"
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, joinEndpoint(serviceURL, "/v1/clients/report/"+utcDay), bytes.NewReader(bodyBytes))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if contentEncoding != "" {
		req.Header.Set("Content-Encoding", contentEncoding)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, sanitizeTransportErr(err, secret)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, parseUpstreamError(resp, readErrorPrefix(resp.Body, maxControlResponseBytes), secret)
	}
	raw, err := readBounded(resp.Body, maxControlResponseBytes)
	if err != nil {
		return 0, sanitizeTransportErr(err, secret)
	}
	var ack struct {
		Revision json.RawMessage `json:"revision"`
	}
	if err := json.Unmarshal(raw, &ack); err != nil {
		return 0, fmt.Errorf("%w: unparseable report acknowledgment", ErrUpstreamProtocol)
	}
	ackedRev, ok := parseFlexibleNonNegativeInt64(ack.Revision)
	if !ok || ackedRev != expectedRevision {
		return 0, fmt.Errorf("%w: report acknowledgment revision mismatch (got %d, want %d)", ErrUpstreamProtocol, ackedRev, expectedRevision)
	}
	return ackedRev, nil
}

// GetLeaderboard fetches GET /v1/leaderboards/{board}/{period}.
func (c *Client) GetLeaderboard(ctx context.Context, serviceURL, board, period, ifNoneMatch string) (LeaderboardResponse, error) {
	if !IsValidBoard(board) || !IsValidPeriod(period) {
		return LeaderboardResponse{}, errors.New("invalid leaderboard board or period")
	}
	httpClient, err := c.scopedClient(ctx, serviceURL, true)
	if err != nil {
		return LeaderboardResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, joinEndpoint(serviceURL, fmt.Sprintf("/v1/leaderboards/%s/%s", board, period)), nil)
	if err != nil {
		return LeaderboardResponse{}, err
	}
	req.Header.Set("Accept", "application/json")
	if strings.TrimSpace(ifNoneMatch) != "" {
		req.Header.Set("If-None-Match", strings.TrimSpace(ifNoneMatch))
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return LeaderboardResponse{}, sanitizeTransportErr(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return LeaderboardResponse{
			Board:       board,
			Period:      period,
			ETag:        strings.TrimSpace(resp.Header.Get("ETag")),
			NotModified: true,
		}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return LeaderboardResponse{}, parseUpstreamError(resp, readErrorPrefix(resp.Body, maxControlResponseBytes))
	}
	raw, err := readBounded(resp.Body, maxLeaderboardResponseBytes)
	if err != nil {
		return LeaderboardResponse{}, sanitizeTransportErr(err)
	}
	var out LeaderboardResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return LeaderboardResponse{}, fmt.Errorf("%w: invalid leaderboard payload", ErrUpstreamProtocol)
	}
	if trimmedBoard := strings.TrimSpace(out.Board); trimmedBoard != "" && !strings.EqualFold(trimmedBoard, board) {
		return LeaderboardResponse{}, fmt.Errorf("%w: leaderboard board mismatch: got %q, want %q", ErrUpstreamProtocol, trimmedBoard, board)
	}
	if trimmedPeriod := strings.TrimSpace(out.Period); trimmedPeriod != "" && !strings.EqualFold(trimmedPeriod, period) {
		return LeaderboardResponse{}, fmt.Errorf("%w: leaderboard period mismatch: got %q, want %q", ErrUpstreamProtocol, trimmedPeriod, period)
	}
	out.Board = board
	out.Period = period
	if out.Entries == nil {
		out.Entries = []LeaderboardEntry{}
	}
	for i := range out.Entries {
		out.Entries[i].AvatarURL = normalizeGitHubAvatarURLPtr(out.Entries[i].AvatarURL)
		out.Entries[i].ReportingClients = normalizeReportingClients(out.Entries[i].ReportingClients)
	}
	out.ETag = strings.TrimSpace(resp.Header.Get("ETag"))
	return out, nil
}

// GetAvatarCatalog fetches and validates GET /avatars/catalog.json.
func (c *Client) GetAvatarCatalog(ctx context.Context, serviceURL string) (AvatarCatalog, error) {
	httpClient, err := c.scopedClient(ctx, serviceURL, true)
	if err != nil {
		return AvatarCatalog{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, joinEndpoint(serviceURL, "/avatars/catalog.json"), nil)
	if err != nil {
		return AvatarCatalog{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return AvatarCatalog{}, sanitizeTransportErr(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return AvatarCatalog{}, parseUpstreamError(resp, readErrorPrefix(resp.Body, maxControlResponseBytes))
	}
	raw, err := readBounded(resp.Body, maxCatalogResponseBytes)
	if err != nil {
		return AvatarCatalog{}, sanitizeTransportErr(err)
	}
	var catalog AvatarCatalog
	if err := json.Unmarshal(raw, &catalog); err != nil {
		return AvatarCatalog{}, fmt.Errorf("%w: invalid avatar catalog response", ErrUpstreamProtocol)
	}
	if catalog.DefaultAvatarID <= 0 || len(catalog.Avatars) == 0 {
		return AvatarCatalog{}, fmt.Errorf("%w: avatar catalog is empty", ErrUpstreamProtocol)
	}
	valid := make([]AvatarCatalogItem, 0, len(catalog.Avatars))
	seen := make(map[int64]struct{}, len(catalog.Avatars))
	hasDefault := false
	for _, item := range catalog.Avatars {
		if item.AvatarID <= 0 || !isValidAvatarRelPath(item.Path) {
			continue
		}
		if _, dup := seen[item.AvatarID]; dup {
			continue
		}
		seen[item.AvatarID] = struct{}{}
		if item.AvatarID == catalog.DefaultAvatarID {
			hasDefault = true
		}
		valid = append(valid, item)
	}
	if len(valid) == 0 {
		return AvatarCatalog{}, fmt.Errorf("%w: avatar catalog contains no valid entries", ErrUpstreamProtocol)
	}
	if !hasDefault {
		catalog.DefaultAvatarID = valid[0].AvatarID
	}
	catalog.Avatars = valid
	catalog.ETag = strings.TrimSpace(resp.Header.Get("ETag"))
	return catalog, nil
}

// GetAvatarImage fetches a validated avatar image relative to /avatars/.
func (c *Client) GetAvatarImage(ctx context.Context, serviceURL, relPath string) (AvatarImage, error) {
	if !isValidAvatarRelPath(relPath) {
		return AvatarImage{}, errors.New("invalid avatar path")
	}
	httpClient, err := c.scopedClient(ctx, serviceURL, true)
	if err != nil {
		return AvatarImage{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, joinEndpoint(serviceURL, "/avatars/"+relPath), nil)
	if err != nil {
		return AvatarImage{}, err
	}
	req.Header.Set("Accept", "image/webp,image/*")
	resp, err := httpClient.Do(req)
	if err != nil {
		return AvatarImage{}, sanitizeTransportErr(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return AvatarImage{}, parseUpstreamError(resp, readErrorPrefix(resp.Body, maxControlResponseBytes))
	}
	data, err := readBounded(resp.Body, maxAvatarImageBytes)
	if err != nil {
		return AvatarImage{}, sanitizeTransportErr(err)
	}
	if !isValidWebP(data) {
		return AvatarImage{}, fmt.Errorf("%w: avatar response is not a valid WebP image", ErrUpstreamProtocol)
	}
	return AvatarImage{
		Data:        data,
		ContentType: "image/webp",
		ETag:        strings.TrimSpace(resp.Header.Get("ETag")),
	}, nil
}

// GitHubAvatarRef names one GitHub account avatar: the account's numeric ID and the version GitHub
// stamps on its URL, which changes whenever the picture does.
type GitHubAvatarRef struct {
	UserID  string
	Version string
}

// ParseGitHubAvatarURL reads the canonical account avatar URL GitHub reports for a user,
// https://avatars.githubusercontent.com/u/<id>[?v=<n>]. Any other shape is not an account avatar.
func ParseGitHubAvatarURL(raw string) (GitHubAvatarRef, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 512 || strings.ContainsAny(trimmed, " \\#") {
		return GitHubAvatarRef{}, false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || !strings.EqualFold(parsed.Host, "avatars.githubusercontent.com") ||
		parsed.User != nil || parsed.Opaque != "" || parsed.Fragment != "" {
		return GitHubAvatarRef{}, false
	}
	userID, found := strings.CutPrefix(parsed.EscapedPath(), "/u/")
	if !found || !githubUserIDPattern.MatchString(userID) {
		return GitHubAvatarRef{}, false
	}
	ref := GitHubAvatarRef{UserID: userID}
	if parsed.RawQuery != "" {
		version, isVersion := strings.CutPrefix(parsed.RawQuery, "v=")
		if !isVersion || !githubAvatarVersionMatch.MatchString(version) {
			return GitHubAvatarRef{}, false
		}
		ref.Version = version
	}
	return ref, true
}

// IsValid reports whether the ref names an account and, when it carries one, a version.
func (r GitHubAvatarRef) IsValid() bool {
	return githubUserIDPattern.MatchString(r.UserID) && (r.Version == "" || githubAvatarVersionMatch.MatchString(r.Version))
}

// String is the canonical avatar URL the ref was read from.
func (r GitHubAvatarRef) String() string {
	out := GitHubAvatarOrigin + "/u/" + r.UserID
	if r.Version != "" {
		out += "?v=" + r.Version
	}
	return out
}

var reportingClientPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// normalizeReportingClients keeps the well-formed, distinct product slugs a seat lists, in
// the service's order and within maxReportingClients; the slugs are self-reported text.
func normalizeReportingClients(raw []string) []string {
	clients := make([]string, 0, min(len(raw), maxReportingClients))
	for _, slug := range raw {
		if len(clients) == maxReportingClients {
			break
		}
		if reportingClientPattern.MatchString(slug) && !slices.Contains(clients, slug) {
			clients = append(clients, slug)
		}
	}
	return clients
}

func normalizeGitHubAvatarURLPtr(raw *string) *string {
	if raw == nil {
		return nil
	}
	ref, ok := ParseGitHubAvatarURL(*raw)
	if !ok {
		return nil
	}
	canonical := ref.String()
	return &canonical
}

// GetGitHubAvatar fetches one account avatar from GitHub's avatar host, scaled to the size the
// console draws, and accepts it only as a PNG, JPEG or GIF raster.
func (c *Client) GetGitHubAvatar(ctx context.Context, ref GitHubAvatarRef) (AvatarImage, error) {
	if !ref.IsValid() {
		return AvatarImage{}, errors.New("invalid github avatar reference")
	}
	origin := c.githubAvatarOrigin
	httpClient, err := c.scopedClient(ctx, origin, true)
	if err != nil {
		return AvatarImage{}, err
	}
	query := url.Values{"s": {githubAvatarFetchSize}}
	if ref.Version != "" {
		query.Set("v", ref.Version)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, joinEndpoint(origin, "/u/"+ref.UserID)+"?"+query.Encode(), nil)
	if err != nil {
		return AvatarImage{}, err
	}
	req.Header.Set("Accept", "image/png,image/jpeg,image/gif")
	resp, err := httpClient.Do(req)
	if err != nil {
		return AvatarImage{}, sanitizeTransportErr(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return AvatarImage{}, &UpstreamError{StatusCode: resp.StatusCode, Code: "github_avatar_unavailable", Message: "GitHub avatar unavailable"}
	}
	data, err := readBounded(resp.Body, maxAvatarImageBytes)
	if err != nil {
		return AvatarImage{}, sanitizeTransportErr(err)
	}
	contentType, ok := rasterAvatarType(data)
	if !ok {
		return AvatarImage{}, fmt.Errorf("%w: GitHub avatar is not a supported image", ErrUpstreamProtocol)
	}
	return AvatarImage{
		Data:        data,
		ContentType: contentType,
		ETag:        strings.TrimSpace(resp.Header.Get("ETag")),
	}, nil
}

// rasterAvatarType names the image type of an avatar body by its own header, never by what the
// response claimed, and refuses anything that is not a well-formed raster of a sane size.
func rasterAvatarType(data []byte) (string, bool) {
	var decodeConfig func(io.Reader) (image.Config, error)
	var decode func(io.Reader) (image.Image, error)
	var contentType string
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		decodeConfig, decode, contentType = png.DecodeConfig, png.Decode, "image/png"
	case bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff}):
		decodeConfig, decode, contentType = jpeg.DecodeConfig, jpeg.Decode, "image/jpeg"
	case bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")):
		decodeConfig, decode, contentType = gif.DecodeConfig, gif.Decode, "image/gif"
	default:
		return "", false
	}
	// The header bounds the pixel budget before the full decode proves the body is
	// a whole image rather than a valid header over truncated or foreign bytes.
	cfg, err := decodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxGitHubAvatarDimension || cfg.Height > maxGitHubAvatarDimension {
		return "", false
	}
	if _, err := decode(bytes.NewReader(data)); err != nil {
		return "", false
	}
	return contentType, true
}

func isValidAvatarRelPath(rel string) bool {
	if !avatarRelPathPattern.MatchString(rel) {
		return false
	}
	if strings.Contains(rel, "..") || strings.Contains(rel, "/./") || strings.HasSuffix(rel, "/.") {
		return false
	}
	return path.Clean(rel) == rel
}

// isValidWebP accepts a RIFF WebP container that holds every byte its header declares and whose
// first chunk is an image (VP8, VP8L) or the extended header (VP8X), so a truncated image or a
// header alone fails.
func isValidWebP(data []byte) bool {
	if len(data) < 20 || !bytes.Equal(data[0:4], []byte("RIFF")) || !bytes.Equal(data[8:12], []byte("WEBP")) {
		return false
	}
	riffSize := int64(binary.LittleEndian.Uint32(data[4:8]))
	if riffSize < 12 || riffSize+8 > int64(len(data)) {
		return false
	}
	if first := string(data[12:16]); first != "VP8 " && first != "VP8L" && first != "VP8X" {
		return false
	}
	// Walk every chunk inside the RIFF body: each declared chunk and its padding must fit,
	// the chunks must fill the body exactly, and one must carry image data (a still frame,
	// or an animation frame behind a VP8X header).
	end := riffSize + 8
	hasImage := false
	offset := int64(12)
	for offset+8 <= end {
		size := int64(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		body := offset + 8
		if size+size&1 > end-body {
			return false
		}
		switch string(data[offset : offset+4]) {
		case "VP8 ", "VP8L", "ANMF":
			hasImage = hasImage || size > 0
		}
		offset = body + size + size&1
	}
	return hasImage && offset == end
}

func validateAuthorizeURL(serviceURL, authorizeURL string) error {
	base, err := ValidateAndNormalizeServiceURL(serviceURL)
	if err != nil {
		return err
	}
	if strings.ContainsAny(authorizeURL, " \\\t\r\n") {
		return errors.New("invalid authorize_url returned by ranking service")
	}
	// authorize_url must point back to the same origin as the configured ranking service.
	// Using strings.HasPrefix after parsing scheme+host ensures no phishing redirect.
	baseLower := strings.ToLower(base)
	authLower := strings.ToLower(strings.TrimSpace(authorizeURL))
	if !strings.HasPrefix(authLower, baseLower+"/") {
		// Compare scheme + host in case serviceURL has a sub-path and authorize_url is root-mounted.
		baseOrigin, err1 := originOf(base)
		authOrigin, err2 := originOf(authorizeURL)
		if err1 != nil || err2 != nil || baseOrigin != authOrigin {
			return errors.New("authorize_url origin does not match configured ranking service")
		}
	}
	return nil
}

func originOf(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	idx := strings.Index(trimmed, "://")
	if idx <= 0 {
		return "", errors.New("missing scheme")
	}
	scheme := strings.ToLower(trimmed[:idx])
	rest := trimmed[idx+3:]
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		rest = rest[:slash]
	}
	if rest == "" || strings.ContainsAny(rest, "@?#") {
		return "", errors.New("invalid authority")
	}
	authority := strings.ToLower(rest)
	// An origin names its scheme's default port whether or not the URL spells it out.
	if (scheme == "https" && strings.HasSuffix(authority, ":443")) || (scheme == "http" && strings.HasSuffix(authority, ":80")) {
		authority = authority[:strings.LastIndexByte(authority, ':')]
	}
	return scheme + "://" + authority, nil
}

func joinEndpoint(serviceURL, suffix string) string {
	return strings.TrimRight(strings.TrimSpace(serviceURL), "/") + "/" + strings.TrimLeft(suffix, "/")
}

func readErrorPrefix(r io.Reader, limit int64) []byte {
	if r == nil || limit <= 0 {
		return nil
	}
	data, _ := io.ReadAll(io.LimitReader(r, limit))
	return data
}

func readBounded(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("ranking upstream response exceeded maximum size")
	}
	return data, nil
}

// knownUpstreamErrorCodes restricts persisted/surfaced upstream error codes
// to the documented CPA Usage Ranking protocol vocabulary so untrusted servers
// cannot smuggle arbitrary text or echoed credentials into status/audit records.
var knownUpstreamErrorCodes = map[string]struct{}{
	"invalid_credential":           {},
	"unauthorized":                 {},
	"client_disabled":              {},
	"client_withdrawn":             {},
	"github_authorization_denied":  {},
	"github_account_seat_limit":    {},
	"registration_request_expired": {},
	"registration_closed":          {},
	"registration_not_found":       {},
	"registration_rate_limited":    {},
	"registration_capacity":        {},
	"client_request_rate_limited":  {},
	"report_rate_limited":          {},
	"report_capacity":              {},
	"report_overloaded":            {},
	"revision_conflict":            {},
	"expired_day":                  {},
	"future_day":                   {},
	"invalid_day":                  {},
	"invalid_avatar":               {},
	"invalid_server_id":            {},
	"invalid_request":              {},
	"invalid_source":               {},
	"invalid_parameter":            {},
	"invalid_report":               {},
	"too_many_items":               {},
	"request_too_large":            {},
	"payload_too_large":            {},
	"request_timeout":              {},
	"unsupported_media_type":       {},
	"rate_limited":                 {},
	"leaderboard_unavailable":      {},
	"not_found":                    {},
	"method_not_allowed":           {},
	"internal_error":               {},
}

func sanitizeUpstreamErrorCode(raw string) string {
	code := strings.ToLower(strings.TrimSpace(raw))
	if code == "" {
		return ""
	}
	if _, ok := knownUpstreamErrorCodes[code]; ok {
		return code
	}
	return "ranking_upstream_error"
}

func parseUpstreamError(resp *http.Response, body []byte, secrets ...string) *UpstreamError {
	up := &UpstreamError{
		StatusCode:        resp.StatusCode,
		RetryAfterSeconds: parseRetryAfterSeconds(resp.Header.Get("Retry-After")),
	}
	var envelope struct {
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Revision json.RawMessage `json:"revision"`
	}
	if json.Unmarshal(body, &envelope) == nil && envelope.Error != nil {
		up.Code = sanitizeUpstreamErrorCode(envelope.Error.Code)
		up.Message = security.RedactText(strings.TrimSpace(envelope.Error.Message), secrets...)
		if rev, ok := parseFlexibleNonNegativeInt64(envelope.Revision); ok {
			up.ConflictRevision = &rev
		}
	}
	if up.Message == "" {
		up.Message = http.StatusText(resp.StatusCode)
	}
	return up
}

func parseRetryAfterSeconds(header string) int {
	trimmed := strings.TrimSpace(header)
	if trimmed == "" {
		return 0
	}
	if secs, err := strconv.Atoi(trimmed); err == nil && secs > 0 {
		return secs
	}
	if parsed, err := http.ParseTime(trimmed); err == nil {
		if delta := int(time.Until(parsed).Seconds()); delta > 0 {
			return delta
		}
	}
	return 0
}

func parsePositiveInt64(raw string) (int64, bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] < '1' || trimmed[0] > '9' {
		return 0, false
	}
	for i := 1; i < len(trimmed); i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(trimmed, 10, 64)
	return v, err == nil && v > 0
}

func parseFlexibleNonNegativeInt64(raw json.RawMessage) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, false
	}
	var text string
	if trimmed[0] == '"' {
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return 0, false
		}
	} else {
		text = string(trimmed)
	}
	if text == "" {
		return 0, false
	}
	for i := 0; i < len(text); i++ {
		if text[i] < '0' || text[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(text, 10, 64)
	return v, err == nil && v >= 0
}

func sanitizeTransportErr(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	redacted := security.RedactText(err.Error(), secrets...)
	switch {
	case errors.Is(err, ErrInvalidServiceURL):
		return fmt.Errorf("%w: %s", ErrInvalidServiceURL, redacted)
	case errors.Is(err, ErrRedirectBlocked):
		return fmt.Errorf("%w: %s", ErrRedirectBlocked, redacted)
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%w: request timed out", ErrUpstreamRequestFailed)
	default:
		return fmt.Errorf("%w: %s", ErrUpstreamRequestFailed, redacted)
	}
}

// containsEncodedSecret reports whether value carries secret as written or once percent-decoded,
// the form a URL can hide it in. A value that does not decode cleanly cannot be shown free of the
// secret, so it counts as carrying it.
func containsEncodedSecret(value, secret string) bool {
	if strings.Contains(value, secret) {
		return true
	}
	decoded, err := url.QueryUnescape(value)
	return err != nil || strings.Contains(decoded, secret)
}
