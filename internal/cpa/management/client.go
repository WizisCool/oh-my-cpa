package management

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Clients carry per-instance credentials, but transports must outlive requests.
// Creating one pool per API call prevents keep-alive reuse and leaves idle
// connections/goroutines around until their timeout. TLS policies stay isolated.
var managementTransports = [2]http.RoundTripper{
	newCompressingTransport(newManagementTransport(false)),
	newCompressingTransport(newManagementTransport(true)),
}

func newManagementTransport(insecure bool) *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// Every CPA call targets one management host; Go's default of 2 idle
	// connections per host tears down and re-handshakes sockets on every
	// concurrent read burst.
	transport.MaxIdleConns = 64
	transport.MaxIdleConnsPerHost = 32
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: insecure} // #nosec G402 -- explicit operator opt-in only.
	return transport
}

type Client struct {
	baseURL       string
	management    string
	cacheScopeVal string
	httpClient    *http.Client
	configBackup  ConfigBackup
	credCache     *credentialCacheStore
}

func NewClient(baseURL, managementKey string, timeout time.Duration, tlsSkipVerify bool) (*Client, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return nil, errors.New("CPA base URL is required")
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid CPA base URL %q", baseURL)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("CPA base URL must use http or https")
	}
	if parsed.User != nil {
		return nil, errors.New("CPA base URL must not contain user info")
	}
	if strings.TrimSpace(managementKey) == "" {
		return nil, errors.New("CPA management key is required")
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	transport := managementTransports[0]
	if tlsSkipVerify {
		transport = managementTransports[1]
	}
	return &Client{
		baseURL:       baseURL,
		management:    managementKey,
		cacheScopeVal: gatewayCacheScope(baseURL, managementKey),
		// Every request carries the stored management key, and net/http forwards
		// Authorization to a redirect on the same hostname, whatever its port or
		// scheme. CPA's management API never redirects, so a 3xx is returned as the
		// answer instead of followed: the key reaches the configured origin only.
		httpClient: &http.Client{Timeout: timeout, Transport: transport, CheckRedirect: refuseRedirect},
	}, nil
}

func refuseRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func (c *Client) BaseURL() string { return c.baseURL }

// HasManagementKey is intentionally the only key-related observation the
// client exposes. The actual key is never returned or formatted in an error.
func (c *Client) HasManagementKey() bool { return c != nil && c.management != "" }

func (c *Client) DoJSON(ctx context.Context, method, endpoint string, output any) error {
	_, err := c.DoJSONWithMeta(ctx, method, endpoint, output)
	return err
}

// ResponseMeta contains non-sensitive metadata from a CPA management response.
// It intentionally excludes request URLs and authorization values.
type ResponseMeta struct {
	StatusCode int
	Header     http.Header
	Duration   time.Duration
}

// DoJSONWithMeta is kept as a typed internal escape hatch for response metadata
// such as CPA version headers. Callers still provide a fixed /v8/management
// endpoint; this client does not expose a general-purpose browser proxy.
func (c *Client) DoJSONWithMeta(ctx context.Context, method, endpoint string, output any) (ResponseMeta, error) {
	if c == nil {
		return ResponseMeta{}, errors.New("CPA client is not initialized")
	}
	request, err := c.newRequest(ctx, method, endpoint, nil, "")
	if err != nil {
		return ResponseMeta{}, err
	}
	return c.do(request, output)
}

// managementV8Prefix is the /v8/management API tree Oh My CPA speaks exclusively.
const managementV8Prefix = "/v8/management"

// newRequest addresses /v8/management, which every client operation uses.
func (c *Client) newRequest(ctx context.Context, method, endpoint string, body io.Reader, contentType string) (*http.Request, error) {
	if c == nil {
		return nil, errors.New("CPA client is not initialized")
	}
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+managementV8Prefix+endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("create CPA request: %w", err)
	}
	if strings.TrimSpace(contentType) != "" {
		request.Header.Set("Content-Type", contentType)
	}
	return request, nil
}

func (c *Client) doJSONBody(ctx context.Context, method, endpoint string, payload any, output any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode CPA request: %w", err)
	}
	return c.doBody(ctx, method, endpoint, data, "application/json", output)
}

func (c *Client) doBody(ctx context.Context, method, endpoint string, data []byte, contentType string, output any) error {
	request, err := c.newRequest(ctx, method, endpoint, bytes.NewReader(data), contentType)
	if err != nil {
		return err
	}
	_, err = c.do(request, output)
	return err
}

// errUnreadableAnswer marks a 2xx answer whose body could not be decoded: CPA took the request,
// but what it did cannot be told.
var errUnreadableAnswer = errors.New("decode CPA response")

// do sends a gated request and decodes its JSON answer.
func (c *Client) do(request *http.Request, output any) (ResponseMeta, error) {
	return c.doWithAdmission(request, output, nil)
}

func (c *Client) doWithAdmission(request *http.Request, output any, admit func() error) (ResponseMeta, error) {
	if err := c.requireManagementV8(request.Context()); err != nil {
		return ResponseMeta{}, err
	}
	request.Header.Set("Accept", "application/json")
	if admit != nil {
		if err := admit(); err != nil {
			return ResponseMeta{}, err
		}
	}
	response, meta, err := c.send(request)
	if err != nil {
		return meta, err
	}
	defer response.Body.Close()
	if output == nil || response.StatusCode == http.StatusNoContent {
		return meta, nil
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, 16*1024*1024))
	if err := decoder.Decode(output); err != nil {
		return meta, fmt.Errorf("%w: %w", errUnreadableAnswer, err)
	}
	return meta, nil
}

// doBytes sends a gated request and returns its body, for downloads.
func (c *Client) doBytes(request *http.Request, maxBytes int64) ([]byte, ResponseMeta, error) {
	if err := c.requireManagementV8(request.Context()); err != nil {
		return nil, ResponseMeta{}, err
	}
	return c.sendBytes(request, maxBytes)
}

func (c *Client) sendBytes(request *http.Request, maxBytes int64) ([]byte, ResponseMeta, error) {
	request.Header.Set("Accept", "application/json, application/octet-stream")
	response, meta, err := c.send(request)
	if err != nil {
		return nil, meta, err
	}
	defer response.Body.Close()
	if maxBytes <= 0 {
		maxBytes = 8 * 1024 * 1024
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
	if err != nil {
		return nil, meta, fmt.Errorf("read CPA response: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, meta, fmt.Errorf("CPA response exceeds %d bytes", maxBytes)
	}
	return data, meta, nil
}

// send rejects non-2xx responses unless an operation explicitly owns their body.
func (c *Client) send(request *http.Request) (*http.Response, ResponseMeta, error) {
	return c.sendAccepting(request, 0)
}

// sendRaw dispatches an authenticated management request and returns the raw HTTP
// response without enforcing status codes. Callers own closing the body and any
// status-driven cache invalidation.
func (c *Client) sendRaw(request *http.Request) (*http.Response, ResponseMeta, error) {
	request.Header.Set("Authorization", "Bearer "+c.management)
	start := time.Now()
	response, err := c.httpClient.Do(request)
	if err != nil {
		return nil, ResponseMeta{}, fmt.Errorf("CPA request failed: %w", err)
	}
	meta := ResponseMeta{
		StatusCode: response.StatusCode,
		Header:     response.Header.Clone(),
		Duration:   time.Since(start),
	}
	if response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices &&
		request.URL != nil && strings.HasPrefix(request.URL.Path, managementV8Prefix+"/") {
		// Passively harvest non-secret gateway identity/version headers stamped
		// by CPA's authenticated middleware on every 2xx management response.
		c.observeGatewayHeaders(meta.Header)
	}
	return response, meta, nil
}

// sendAccepting accepts 2xx responses plus one caller-owned non-2xx status (for
// example 304 Not Modified on conditional config reads).
func (c *Client) sendAccepting(request *http.Request, acceptedStatus int) (*http.Response, ResponseMeta, error) {
	response, meta, err := c.sendRaw(request)
	if err != nil {
		return nil, ResponseMeta{}, err
	}
	if (response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices) || response.StatusCode == acceptedStatus {
		return response, meta, nil
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 16*1024))
	httpErr := &HTTPError{StatusCode: response.StatusCode, Body: redactSecret(strings.TrimSpace(string(body)), c.management)}
	if httpErr.StatusCode == http.StatusUnauthorized || httpErr.StatusCode == http.StatusForbidden {
		c.invalidateAllCredentialCache()
	}
	if shouldForgetManagementV8(request, httpErr) {
		c.forgetManagementV8()
	}
	return nil, meta, httpErr
}

type HTTPError struct {
	StatusCode int
	Body       string
}

func redactSecret(value, secret string) string {
	if strings.TrimSpace(secret) == "" {
		return value
	}
	return strings.ReplaceAll(value, secret, "[redacted]")
}

func (e *HTTPError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("CPA returned HTTP %d", e.StatusCode)
	}
	return fmt.Sprintf("CPA returned HTTP %d: %s", e.StatusCode, e.Body)
}
