package gateway

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/klauspost/compress/zstd"
)

var (
	gatewayZstdPool = sync.Pool{
		New: func() any {
			dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true))
			if err != nil {
				return nil
			}
			return dec
		},
	}
	gatewayGzipPool = sync.Pool{}
)

var transports = [2]http.RoundTripper{newCompressingGatewayTransport(false), newCompressingGatewayTransport(true)}

func newCompressingGatewayTransport(isInsecure bool) http.RoundTripper {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = 64
	transport.MaxIdleConnsPerHost = 32
	transport.DisableCompression = true
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: isInsecure} // #nosec G402 -- explicit operator opt-in.
	transport.ResponseHeaderTimeout = 120 * time.Second
	return &gatewayCompressingTransport{base: transport}
}

type gatewayCompressingTransport struct {
	base http.RoundTripper
}

func (t *gatewayCompressingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	injected := false
	outReq := req
	// Negotiate zstd/gzip on non-streaming GET reads (e.g., GET /v1/models)
	// while leaving SSE inference streams uncompressed for immediate flushing.
	if req.Method == http.MethodGet && req.Header.Get("Accept-Encoding") == "" && req.Header.Get("Range") == "" {
		outReq = req.Clone(req.Context())
		outReq.Header.Set("Accept-Encoding", "zstd, gzip")
		injected = true
	}
	resp, err := t.base.RoundTrip(outReq)
	if err != nil || !injected || resp == nil || resp.Body == nil || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotModified {
		return resp, err
	}
	switch strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding"))) {
	case "zstd":
		dec, _ := gatewayZstdPool.Get().(*zstd.Decoder)
		if dec == nil {
			var decErr error
			dec, decErr = zstd.NewReader(resp.Body, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true))
			if decErr != nil {
				_ = resp.Body.Close()
				return nil, decErr
			}
		} else if resetErr := dec.Reset(resp.Body); resetErr != nil {
			gatewayZstdPool.Put(dec)
			_ = resp.Body.Close()
			return nil, resetErr
		}
		resp.Body = &gatewayZstdCloser{dec: dec, raw: resp.Body}
		resp.Header.Del("Content-Encoding")
		resp.Header.Del("Content-Length")
		resp.ContentLength = -1
		resp.Uncompressed = true
	case "gzip":
		var gr *gzip.Reader
		if pooled, ok := gatewayGzipPool.Get().(*gzip.Reader); ok && pooled != nil {
			if resetErr := pooled.Reset(resp.Body); resetErr == nil {
				gr = pooled
			}
		}
		if gr == nil {
			var gzErr error
			gr, gzErr = gzip.NewReader(resp.Body)
			if gzErr != nil {
				_ = resp.Body.Close()
				return nil, gzErr
			}
		}
		resp.Body = &gatewayGzipCloser{gr: gr, raw: resp.Body}
		resp.Header.Del("Content-Encoding")
		resp.Header.Del("Content-Length")
		resp.ContentLength = -1
		resp.Uncompressed = true
	}
	return resp, nil
}

type gatewayZstdCloser struct {
	dec    *zstd.Decoder
	raw    io.ReadCloser
	closed bool
}

func (r *gatewayZstdCloser) Read(p []byte) (int, error) { return r.dec.Read(p) }
func (r *gatewayZstdCloser) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	_ = r.dec.Reset(nil)
	gatewayZstdPool.Put(r.dec)
	r.dec = nil
	return r.raw.Close()
}

type gatewayGzipCloser struct {
	gr     *gzip.Reader
	raw    io.ReadCloser
	closed bool
}

func (r *gatewayGzipCloser) Read(p []byte) (int, error) { return r.gr.Read(p) }
func (r *gatewayGzipCloser) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	err := r.gr.Close()
	gatewayGzipPool.Put(r.gr)
	r.gr = nil
	rawErr := r.raw.Close()
	if err != nil {
		return err
	}
	return rawErr
}

type Client struct {
	baseURL     string
	clientKey   string
	httpClient  *http.Client
	idleTimeout time.Duration
}

func NewClient(baseURL, clientKey string, isInsecure bool) (*Client, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || strings.TrimSpace(clientKey) == "" {
		return nil, &Error{Code: "gateway_unavailable"}
	}
	transport := transports[0]
	if isInsecure {
		transport = transports[1]
	}
	return &Client{baseURL: strings.TrimRight(baseURL, "/"), clientKey: clientKey, idleTimeout: 120 * time.Second, httpClient: &http.Client{
		Transport: transport,
		// Even a same-origin redirect can change the operation: inference endpoints are fixed.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}
func (client *Client) request(ctx context.Context, method, endpoint string, body io.Reader) (*http.Response, error) {
	return client.requestWithUA(ctx, method, endpoint, body, DefaultUserAgent)
}

func (client *Client) requestWithUA(ctx context.Context, method, endpoint string, body io.Reader, userAgent string) (*http.Response, error) {
	return client.send(ctx, method, endpoint, body, userAgent, EndpointChat)
}

func (client *Client) send(ctx context.Context, method, path string, body io.Reader, userAgent string, endpoint Endpoint) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, client.baseURL+path, body)
	if err != nil {
		return nil, &Error{Code: "gateway_unavailable"}
	}
	request.Header.Set("Authorization", "Bearer "+client.clientKey)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	if endpoint == EndpointMessages {
		request.Header.Set("anthropic-version", MESSAGES_VERSION)
	}
	ua := strings.TrimSpace(userAgent)
	if ua == "" {
		ua = DefaultUserAgent
	}
	request.Header.Set("User-Agent", ua)
	response, err := client.httpClient.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &Error{Code: "gateway_unavailable"}
	}
	if response.StatusCode != http.StatusOK {
		defer response.Body.Close()
		failure := readError(response)
		failure.RequestID = RequestIDFromTrace(response.Header.Get(TraceIDHeader))
		return nil, failure
	}
	return response, nil
}

// TraceIDHeader is the response header CPA stamps once it has picked a credential for an
// inference request: `<selection time>-<auth index>-<request id>`.
const TraceIDHeader = "X-CPA-TRACE-ID"

// requestIDLength is the length of a CPA request id: a UUID in its canonical hyphenated form.
const requestIDLength = 36

// RequestIDFromTrace returns the request id a CPA trace header ends with, or "" when the
// header is absent or not in that shape.
//
// The id is the same `request_id` CPA publishes on the request's usage record, so it names
// that record exactly. It is cut by length because the id and the auth index before it both
// carry hyphens. Anything else is refused rather than guessed at: a wrong id would look up
// some other request, or none.
func RequestIDFromTrace(header string) string {
	header = strings.TrimSpace(header)
	cut := len(header) - requestIDLength
	if cut < 2 || header[cut-1] != '-' {
		return ""
	}
	id := header[cut:]
	if uuid.Validate(id) != nil {
		return ""
	}
	return id
}
func readError(response *http.Response) *Error {
	failure := &Error{Code: "upstream_rejected", Status: response.StatusCode}
	switch response.StatusCode {
	case 401, 403:
		failure.Code = "gateway_auth_failed"
	case 404:
		failure.Code = "model_or_endpoint_missing"
	case 429:
		failure.Code = "upstream_rate_limited"
	case 413:
		failure.Code = "request_too_large"
	}
	var payload struct {
		Error json.RawMessage `json:"error"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&payload) == nil && len(payload.Error) > 0 {
		structured := decodeAgentStreamError(payload.Error)
		// A body that named a code is more specific than the status line; the decoder's own
		// defaults name nothing, and overwriting the status with one would lose the 4xx/5xx split
		// the retry loop reads.
		if structured.Code != "upstream_rejected" && structured.Code != "upstream_stream_rejected" && structured.Code != "invalid_gateway_response" {
			failure.Code = structured.Code
		}
		failure.Parameter = structured.Parameter
	}

	return failure
}
func (client *Client) ListModels(ctx context.Context) ([]Model, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	response, err := client.request(ctx, http.MethodGet, "/v1/models", nil)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&payload); err != nil {
		return nil, &Error{Code: "invalid_gateway_response"}
	}
	models := make([]Model, 0, len(payload.Data))
	seen := map[string]bool{}
	for _, item := range payload.Data {
		if item.ID != "" && len(item.ID) <= 512 && !seen[item.ID] && !strings.Contains(item.ID, client.clientKey) {
			models = append(models, Model{ID: item.ID, CallPoint: item.ID, Vision: "unknown"})
			seen[item.ID] = true
		}
	}
	sort.Slice(models, func(left, right int) bool { return models[left].ID < models[right].ID })
	return models, nil
}

type activityReader struct {
	reader io.Reader
	touch  func()
}

func (reader activityReader) Read(buffer []byte) (int, error) {
	count, err := reader.reader.Read(buffer)
	if count > 0 {
		reader.touch()
	}
	return count, err
}

// hasJSONValue distinguishes an absent/null field from a tool payload. A tool
// call is not text this page can render or execute, even when its finish reason
// arrives separately or not at all.
func hasJSONValue(value json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(value))
	return trimmed != "" && trimmed != "null" && trimmed != "[]" && trimmed != "{}"
}

// sendPayload sends a composed body to its endpoint. isLimitOurs says that this console, not the
// operator, chose its max_tokens: a model that allows less refuses the request by naming the
// parameter, before it has answered anything, so a smaller limit is tried in its place.
func (client *Client) sendPayload(ctx context.Context, endpoint Endpoint, payload map[string]any, userAgent string, isLimitOurs bool) (*http.Response, error) {
	var fallbacks []int
	if isLimitOurs {
		fallbacks = messagesFallbackMaxTokens
	}
	for {
		body, err := json.Marshal(payload)
		if err != nil {
			return nil, &Error{Code: "invalid_request"}
		}
		response, err := client.send(ctx, http.MethodPost, endpoint.Path(), bytes.NewReader(body), userAgent, endpoint)
		var refusal *Error
		if len(fallbacks) == 0 || !errors.As(err, &refusal) || refusal.Status != http.StatusBadRequest || refusal.Parameter != "max_tokens" {
			return response, err
		}
		payload = maps.Clone(payload)
		payload["max_tokens"], fallbacks = fallbacks[0], fallbacks[1:]
	}
}

// Stream owns the upstream body. Cancellation closes it even when no SSE frame is
// arriving. The sink is synchronous, providing backpressure rather than an event queue.
//
// The caller supplies the payload, because it must be the same map that was validated:
// composing it here as well would give validation and transmission two chances to
// disagree, which is exactly how an override used to slip past the image checks.
func (client *Client) Stream(ctx context.Context, request ChatRequest, payload map[string]any, emit func(Event) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var hasTimedOut atomic.Bool
	timer := time.AfterFunc(client.idleTimeout, func() { hasTimedOut.Store(true); cancel() })
	defer timer.Stop()
	// A limit the operator set is sent as it stands. One from `custom_body` was decoded from JSON
	// and so is never an int, as the one this console composes is.
	_, isComposed := payload["max_tokens"].(int)
	isLimitOurs := request.Endpoint == EndpointMessages && request.MaxTokens == nil && isComposed
	response, err := client.sendPayload(ctx, request.Endpoint, payload, request.UserAgent, isLimitOurs)
	if err != nil {
		if hasTimedOut.Load() {
			return &Error{Code: "upstream_timeout"}
		}
		return err
	}
	defer response.Body.Close()
	if requestID := RequestIDFromTrace(response.Header.Get(TraceIDHeader)); requestID != "" {
		if err := emit(Event{Type: "request", RequestID: requestID}); err != nil {
			return err
		}
	}
	if !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		return &Error{Code: "invalid_gateway_response"}
	}
	scanner := bufio.NewScanner(activityReader{reader: response.Body, touch: func() { timer.Reset(client.idleTimeout) }})
	scanner.Buffer(make([]byte, 4096), 1<<20)
	var data []string
	totalBytes := 0
	decoder := decoderFor(request.Endpoint)
	dispatch := func() (bool, error) {
		if len(data) == 0 {
			return false, nil
		}
		joined := strings.Join(data, "\n")
		data = nil
		return decoder.decode(joined, emit)
	}
	for scanner.Scan() {
		line := scanner.Text()
		totalBytes += len(line)
		if totalBytes > MaxResponseBytes {
			return &Error{Code: "response_too_large"}
		}
		if line == "" {
			isDone, err := dispatch()
			if err != nil {
				return err
			}
			if isDone {
				return nil
			}
		} else if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if hasTimedOut.Load() {
		return &Error{Code: "upstream_timeout"}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if scanner.Err() != nil {
		return &Error{Code: "stream_incomplete"}
	}
	if len(data) > 0 {
		isDone, err := dispatch()
		if err != nil {
			return err
		}
		if isDone {
			return nil
		}
	}
	return &Error{Code: "stream_incomplete"}
}

func ErrorEvent(err error) Event {
	event := Event{Type: "error", Code: "gateway_unavailable"}
	var failure *Error
	if errors.As(err, &failure) {
		event.Code = failure.Code
		event.UpstreamStatus = failure.Status
		event.Parameter = failure.Parameter
		event.RequestID = failure.RequestID
	}
	if errors.Is(err, context.DeadlineExceeded) {
		event.Code = "upstream_timeout"
	}
	return event
}
