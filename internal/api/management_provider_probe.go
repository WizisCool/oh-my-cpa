package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

const (
	probeTimeout                   = 30 * time.Second
	probeMaxErrorSnippet           = 16 * 1024
	probeMaxSuccessBody            = 256 * 1024
	probeMaxCompletionTokensBudget = 64
	probeMaxDiagnosticTextRunes    = 2048
)

var errInvalidProbeURL = errors.New("invalid probe URL")
var errProbeRedirectRefused = errors.New("probe redirect refused")

var (
	probeModernGPTModelPattern = regexp.MustCompile(`(?i)^gpt-(\d+)(?:[.-]|$)`)
	probeModernOModelPattern   = regexp.MustCompile(`(?i)^o\d+(?:[.-]|$)`)
	probeLegacyOpenAIPattern   = regexp.MustCompile(`(?i)^(?:gpt-|o\d)`)
	probeUnsupportedParamRe    = regexp.MustCompile(`(?i)unsupported parameter|is not supported|not supported|(?:does not|doesn't) support|unrecognized|unknown parameter|unknown field|extra inputs are not permitted|not permitted`)
	probeUnsupportedValueRe    = regexp.MustCompile(`(?i)unsupported[\s_]+value|invalid[\s_]+value`)
)

type probeProviderRequest struct {
	ProviderID string            `json:"provider_id"`
	Family     string            `json:"family"`
	BaseURL    string            `json:"base_url"`
	APIKey     string            `json:"api_key"`
	ProxyURL   string            `json:"proxy_url"`
	Model      string            `json:"model"`
	Headers    map[string]string `json:"headers"`
	// Interactions selects the Interactions dialect for a vertex draft whose
	// stored entry has not been read; stored entries resolve it server-side.
	Interactions bool `json:"interactions,omitempty"`
	// UseMaxCompletionTokens selects max_completion_tokens instead of max_tokens
	// for an openai-compatibility draft; stored entries resolve the matching model
	// option server-side when omitted.
	UseMaxCompletionTokens *bool `json:"use_max_completion_tokens,omitempty"`
}

// probeSpec is the fixed minimal inference request one provider family is
// tested with. The shapes mirror CPAMC's connectivity test: a short "Hi"
// through the family's own dialect, so a key that passes can actually serve.
type probeSpec struct {
	target     string
	body       map[string]any
	tokenParam string
	apply      func(header http.Header, apiKey string)
}

func probeEndpointForFamily(family, baseURL, model string) (probeSpec, error) {
	return probeEndpointSpec(family, baseURL, model, usesCompletionTokensByModelName(model))
}

func probeEndpointSpec(family, baseURL, model string, useMaxCompletionTokens bool) (probeSpec, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	join := func(suffix string) string { return trimmed + suffix }
	switch family {
	case openAICompatibilityFamily:
		if trimmed == "" {
			return probeSpec{}, fmt.Errorf("%w: base URL is required", errInvalidProbeURL)
		}
		target := trimmed
		if !strings.HasSuffix(strings.ToLower(target), "/chat/completions") {
			target = join("/chat/completions")
		}
		tokenParam := "max_tokens"
		tokenBudget := 5
		if useMaxCompletionTokens {
			tokenParam = "max_completion_tokens"
			tokenBudget = probeMaxCompletionTokensBudget
		}
		body := map[string]any{
			"model":    model,
			"messages": []any{map[string]any{"role": "user", "content": "Hi"}},
			"stream":   false,
			tokenParam: tokenBudget,
		}
		return probeSpec{
			target:     target,
			body:       body,
			tokenParam: tokenParam,
			apply: func(header http.Header, apiKey string) {
				setProbeAuthHeader(header, "Authorization", "Bearer "+apiKey)
			},
		}, nil
	case string(management.ConfigFamilyCodex), string(management.ConfigFamilyMeta), string(management.ConfigFamilyXAI):
		if trimmed == "" {
			return probeSpec{}, fmt.Errorf("%w: base URL is required", errInvalidProbeURL)
		}
		lower := strings.ToLower(trimmed)
		target := trimmed
		switch {
		case strings.HasSuffix(lower, "/responses"):
		case strings.HasSuffix(lower, "/v1/models"):
			target = trimmed[:len(trimmed)-len("/models")] + "/responses"
		case strings.HasSuffix(lower, "/v1"):
			target = join("/responses")
		default:
			target = join("/responses")
		}
		return probeSpec{
			target: target,
			body:   map[string]any{"model": model, "input": "Hi", "stream": false},
			apply: func(header http.Header, apiKey string) {
				setProbeAuthHeader(header, "Authorization", "Bearer "+apiKey)
			},
		}, nil
	case string(management.ConfigFamilyClaude):
		if trimmed == "" {
			trimmed = "https://api.anthropic.com"
		}
		target := claudeAPIRoot(trimmed) + "/messages"
		return probeSpec{
			target: target,
			body:   map[string]any{"model": model, "max_tokens": 8, "messages": []any{map[string]any{"role": "user", "content": "Hi"}}},
			apply: func(header http.Header, apiKey string) {
				setProbeAuthHeader(header, "anthropic-version", "2023-06-01")
				if header.Get("x-api-key") == "" {
					if bearer := probeBearerToken(header); bearer != "" {
						header.Set("x-api-key", bearer)
					} else {
						header.Set("x-api-key", apiKey)
					}
				}
			},
		}, nil
	case string(management.ConfigFamilyGemini):
		if trimmed == "" {
			trimmed = "https://generativelanguage.googleapis.com"
		}
		resource := probeGeminiResource(model)
		if resource == "" {
			return probeSpec{}, fmt.Errorf("%w: model is required", errInvalidProbeURL)
		}
		if strings.HasSuffix(strings.ToLower(trimmed), ":generatecontent") {
			return probeSpec{
				target: trimmed,
				body:   map[string]any{"contents": []any{map[string]any{"parts": []any{map[string]any{"text": "Hi"}}}}, "generationConfig": map[string]any{"maxOutputTokens": 8}},
				apply: func(header http.Header, apiKey string) {
					setProbeAuthHeader(header, "x-goog-api-key", apiKey)
				},
			}, nil
		}
		return probeSpec{
			target: geminiAPIRoot(trimmed) + "/" + resource + ":generateContent",
			body:   map[string]any{"contents": []any{map[string]any{"parts": []any{map[string]any{"text": "Hi"}}}}, "generationConfig": map[string]any{"maxOutputTokens": 8}},
			apply: func(header http.Header, apiKey string) {
				setProbeAuthHeader(header, "x-goog-api-key", apiKey)
			},
		}, nil
	case string(management.ConfigFamilyVertex):
		// The target follows CPA's vertexAPIKeyModelsURL: a base naming a
		// publishers resource only gains "/{model}:action"; any other base gains
		// "/v1" unless it already ends in a version segment such as "/v1beta1",
		// then "/publishers/google/models/{model}:action".
		if trimmed == "" {
			trimmed = "https://aiplatform.googleapis.com"
		}
		resource := probeGeminiResource(model)
		if resource == "" {
			return probeSpec{}, fmt.Errorf("%w: model is required", errInvalidProbeURL)
		}
		vertexModel := resource
		if len(vertexModel) > len("models/") && strings.EqualFold(vertexModel[:len("models/")], "models/") {
			vertexModel = vertexModel[len("models/"):]
		}
		target := trimmed
		switch {
		case strings.HasSuffix(strings.ToLower(trimmed), ":generatecontent"):
		case strings.Contains(trimmed, "/publishers/"):
			target = trimmed + "/" + vertexModel + ":generateContent"
		case hasVertexAPIVersionSuffix(trimmed):
			target = trimmed + "/publishers/google/models/" + vertexModel + ":generateContent"
		default:
			target = trimmed + "/v1/publishers/google/models/" + vertexModel + ":generateContent"
		}
		return probeSpec{
			target: target,
			body:   map[string]any{"contents": []any{map[string]any{"parts": []any{map[string]any{"text": "Hi"}}}}, "generationConfig": map[string]any{"maxOutputTokens": 8}},
			apply: func(header http.Header, apiKey string) {
				setProbeAuthHeader(header, "x-goog-api-key", apiKey)
			},
		}, nil
	case string(management.ConfigFamilyInteractions):
		if trimmed == "" {
			trimmed = "https://generativelanguage.googleapis.com"
		}
		return probeSpec{
			target: geminiAPIRoot(trimmed) + "/interactions",
			body:   map[string]any{"model": model, "input": "Hi"},
			apply: func(header http.Header, apiKey string) {
				setProbeAuthHeader(header, "x-goog-api-key", apiKey)
				setProbeAuthHeader(header, "Api-Revision", "2026-05-20")
			},
		}, nil
	}
	return probeSpec{}, fmt.Errorf("%w: unsupported family %q", errInvalidProbeURL, family)
}

// asciiLower folds ASCII letters only, so a case-insensitive match keeps every
// byte offset of the original. A Unicode case mapping can change a rune's byte
// length, and an offset found in the folded copy would then slice the original at
// the wrong place - or past its end.
func asciiLower(value string) string {
	folded := []byte(value)
	for index, character := range folded {
		if character >= 'A' && character <= 'Z' {
			folded[index] = character + ('a' - 'A')
		}
	}
	return string(folded)
}

// claudeAPIRoot is the root the Anthropic Messages dialect publishes under.
//
// The official API puts every endpoint behind /v1, while an operator enters the
// bare host because CPA appends that segment itself. Both the inference probe and
// the model directory pull derive the root here, so neither can disagree about
// where a typed base URL points.
func claudeAPIRoot(baseURL string) string {
	root := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	lower := asciiLower(root)
	if strings.HasSuffix(lower, "/v1/messages") {
		return root[:len(root)-len("/messages")]
	}
	if strings.HasSuffix(lower, "/v1") {
		return root
	}
	return root + "/v1"
}

// geminiAPIRoot is the root both Gemini dialects (generateContent and
// Interactions) publish under: /v1beta, whatever the operator typed. A base that
// already names a resource under that segment keeps everything up to it, so
// /v1beta/openai/models resolves to the root rather than to a second version
// segment.
func geminiAPIRoot(baseURL string) string {
	root := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	lower := asciiLower(root)
	if strings.HasSuffix(lower, "/v1beta/models") {
		return root[:len(root)-len("/models")]
	}
	if strings.HasSuffix(lower, "/v1beta") {
		return root
	}
	if index := strings.LastIndex(lower, "/v1beta/"); index >= 0 {
		return root[:index] + "/v1beta"
	}
	return root + "/v1beta"
}

func probeGeminiResource(model string) string {
	trimmed := strings.TrimSpace(model)
	trimmed = strings.TrimLeft(trimmed, "/")
	if index := strings.LastIndex(strings.ToLower(trimmed), ":generatecontent"); index >= 0 {
		trimmed = trimmed[:index]
	}
	if trimmed == "" {
		return ""
	}
	if lower := strings.ToLower(trimmed); strings.HasPrefix(lower, "models/") || strings.HasPrefix(lower, "tunedmodels/") {
		parts := strings.Split(trimmed, "/")
		for index, part := range parts {
			parts[index] = url.PathEscape(part)
		}
		return strings.Join(parts, "/")
	}
	return "models/" + url.PathEscape(trimmed)
}

func setProbeAuthHeader(header http.Header, key, value string) {
	if header.Get(key) == "" && value != "" {
		header.Set(key, value)
	}
}

// probeBearerToken reuses an Authorization bearer the operator already placed
// in custom headers, the way CPAMC prefers an explicit key, then a stored one,
// then the bearer from the form headers.
func probeBearerToken(header http.Header) string {
	for key, values := range header {
		if strings.EqualFold(key, "authorization") && len(values) > 0 {
			if match := strings.Fields(values[0]); len(match) == 2 && strings.EqualFold(match[0], "bearer") {
				return strings.TrimSpace(match[1])
			}
		}
	}
	return ""
}

func probeSecrets(apiKey string, headers map[string]string) []string {
	secrets := []string{apiKey}
	for _, value := range headers {
		secrets = append(secrets, value)
		// An upstream may echo the credential without its scheme, so its
		// substrings redact too. Fragments stay long enough to avoid
		// redacting ordinary prose that happens to share a short word.
		for _, field := range strings.FieldsFunc(value, func(rune rune) bool {
			switch rune {
			case ' ', '\t', '"', '\'', ',', ';', '=', '&', '?', ':', '/', '(', ')', '[', ']', '{', '}':
				return true
			}
			return false
		}) {
			if len(field) >= 8 {
				secrets = append(secrets, field)
			}
		}
	}
	return secrets
}

// ProbeProviderResponseDTO reports the connectivity and inference probe outcome for a provider.
type ProbeProviderResponseDTO struct {
	OK         bool   `json:"ok"`
	StatusCode int    `json:"status_code,omitempty"`
	Model      string `json:"model,omitempty"`
	LatencyMS  int64  `json:"latency_ms,omitempty"`
	Error      string `json:"error,omitempty"`
}

// probeProvider answers whether one provider entry can actually serve: it sends
// the family's fixed minimal inference request with the operator's values,
// validates that a 2xx response actually contains a non-error inference result
// for that protocol dialect, and reports the outcome. Stored entries resolve
// server-side through provider_id, so the browser never holds their secrets;
// typed values win over stored ones. Successful response bodies are never
// echoed back — only status, model, latency, and redacted failure diagnostics
// return to the caller.
//
// @Summary Probe provider connectivity
// @Description Send a minimal inference request against a draft or stored provider entry, validate the inference response, and return redacted diagnostics.
// @Tags Providers
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param body body probeProviderRequest true "Probe target and model"
// @Success 200 {object} ProbeProviderResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/providers/probe [post]
func (h *Handler) probeProvider(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	var req probeProviderRequest
	if err := decodeManagementJSON(writer, request, 32*1024, &req); err != nil {
		return
	}

	baseURL := strings.TrimSpace(req.BaseURL)
	apiKey := strings.TrimSpace(req.APIKey)
	proxyURL := strings.TrimSpace(req.ProxyURL)
	headers := req.Headers
	family := strings.ToLower(strings.TrimSpace(req.Family))
	model := strings.TrimSpace(req.Model)
	// storedBaseURL and storedKey record what the stored entry carries, so a
	// stored key is never sent to a destination it was not configured for.
	// storedInteractions does the same for the vertex dialect switch.
	storedBaseURL := ""
	storedKey := ""
	storedInteractions := false
	storedUseMaxCompletionTokens := false

	if req.ProviderID != "" {
		if client, ok := h.managementClientOrError(writer, request); ok {
			storedFamily, index, err := parseProviderID(req.ProviderID)
			if err == nil && index >= 0 {
				ctx := request.Context()
				switch {
				case storedFamily == openAICompatibilityFamily:
					if entries, err := client.EditableOpenAICompatibility(ctx); err == nil && index < len(entries) {
						entry := entries[index]
						storedBaseURL = entry.BaseURL
						storedUseMaxCompletionTokens = storedModelUsesMaxCompletionTokens(entry.Models, model)
						if len(entry.APIKeyEntries) > 0 {
							stored := entry.APIKeyEntries[0]
							storedKey = stored.APIKey
							baseURL, apiKey, proxyURL, headers = mergeProbeDefaults(entry.BaseURL, stored.APIKey, stored.ProxyURL, entry.Headers, baseURL, apiKey, proxyURL, headers)
						} else {
							baseURL, _, proxyURL, headers = mergeProbeDefaults(entry.BaseURL, "", "", entry.Headers, baseURL, apiKey, proxyURL, headers)
						}
					}
				default:
					if spec, isConfigFamily := lookupProviderConfigFamily(storedFamily); isConfigFamily {
						if entries, err := client.EditableConfigAPIKeys(ctx, spec.Family); err == nil && index < len(entries) {
							entry := entries[index].ProviderRuntimeView()
							storedBaseURL = entry.BaseURL
							storedKey = entry.APIKey
							storedInteractions = entry.Interactions
							baseURL, apiKey, proxyURL, headers = mergeProbeDefaults(entry.BaseURL, entry.APIKey, entry.ProxyURL, entry.Headers, baseURL, apiKey, proxyURL, headers)
						}
					}
				}
				if family == "" {
					family = storedFamily
				}
			}
		} else {
			return
		}
	}

	if family == "" || model == "" {
		writeError(writer, http.StatusBadRequest, "family and model are required")
		return
	}
	// A vertex entry with Interactions enabled is served through the
	// Interactions dialect, so it probes as one: the builder, body and
	// headers below all follow the effective dialect, not the entry family.
	if family == string(management.ConfigFamilyVertex) && (req.Interactions || storedInteractions) {
		family = string(management.ConfigFamilyInteractions)
	}
	// A stored key travels only to its configured endpoint (or the family's
	// default when none is configured): probing another URL with it needs the
	// key retyped, so a stored secret never leaves for a caller-chosen host.
	if strings.TrimSpace(req.APIKey) == "" && storedKey != "" && !probeDestinationMatches(storedBaseURL, strings.TrimSpace(req.BaseURL)) {
		writeError(writer, http.StatusBadRequest, "the stored key is only sent to its configured endpoint; retype the key to probe a different URL")
		return
	}
	// Stored headers can carry their own bearer, so they stay behind with the
	// key: a probe aimed elsewhere carries only the headers its caller typed.
	if req.ProviderID != "" && !probeDestinationMatches(storedBaseURL, strings.TrimSpace(req.BaseURL)) {
		headers = req.Headers
	}
	// A caller-chosen proxy sees the request in transit, so only credentials
	// the caller typed may travel through it: borrowing stored secrets while
	// naming another proxy needs the key retyped, like a changed base URL.
	if req.ProviderID != "" && strings.TrimSpace(req.ProxyURL) != "" {
		apiKey = strings.TrimSpace(req.APIKey)
		headers = req.Headers
	}
	useMaxCompletionTokens := resolveProbeUseMaxCompletionTokens(req.UseMaxCompletionTokens, storedUseMaxCompletionTokens, model)
	secrets := probeSecrets(apiKey, headers)
	spec, err := probeEndpointSpec(family, baseURL, model, useMaxCompletionTokens)
	if err != nil {
		writeError(writer, http.StatusBadRequest, security.RedactText(err.Error(), secrets...))
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), probeTimeout)
	defer cancel()
	parsed, err := url.Parse(spec.target)
	addresses, isAllowed := resolveProviderURLAddresses(ctx, parsed)
	if err != nil || !isAllowed {
		writeError(writer, http.StatusBadRequest, "probe URL must use HTTPS unless it targets localhost, a loopback/private IP address, or a hostname resolving only to those addresses")
		return
	}
	if apiKey == "" && probeBearerToken(headerFromMap(headers)) == "" && !hasProbeAuthHeader(headers, family) {
		writeError(writer, http.StatusBadRequest, "api_key is required")
		return
	}

	transport := &http.Transport{Proxy: h.providerProxy()}
	if proxyURL != "" {
		// A proxy the operator named must be the path taken: falling back to
		// a direct connection on a parse failure would silently change it.
		parsedProxy, err := url.Parse(proxyURL)
		if err != nil || parsedProxy.Host == "" {
			writeError(writer, http.StatusBadRequest, "proxy_url is not a valid URL")
			return
		}
		transport.Proxy = http.ProxyURL(parsedProxy)
	}
	defer transport.CloseIdleConnections()

	// The probe exercises a credential outside the process, so the attempt is
	// audited before anything is sent, and a lost audit record aborts the
	// probe. The row names the family and the target host, never the key.
	auditTarget := req.ProviderID
	if auditTarget == "" {
		auditTarget = parsed.Host
	}
	if err := h.recordAudit(request, "provider.probe", "provider", auditTarget, "attempt", map[string]any{"family": family, "host": parsed.Host}); err != nil {
		writeAuditFailure(writer, "audit log failure; provider probe aborted")
		return
	}
	auditOutcome := func(result string, details map[string]any) {
		if details == nil {
			details = map[string]any{}
		}
		details["family"] = family
		details["host"] = parsed.Host
		_ = h.recordAudit(request, "provider.probe", "provider", auditTarget, result, details)
	}

	client := &http.Client{
		Timeout:       probeTimeout,
		Transport:     pinProviderHostname(transport, parsed, addresses),
		CheckRedirect: sameOriginRedirectGuard(errProbeRedirectRefused, MAX_MODEL_PULL_REDIRECTS),
	}

	startedAt := time.Now()
	outcome := executeProviderProbe(ctx, client, family, spec, headers, apiKey, secrets)
	// Retry once on openai-compatibility only when the upstream explicitly
	// rejects max_tokens or max_completion_tokens as an unsupported parameter
	// (never on auth, balance, quota, or rate-limit errors).
	if !outcome.ok && family == openAICompatibilityFamily && probeRejectsTokenParameter(outcome.statusCode, outcome.rawErrorBody, spec.tokenParam) {
		retrySpec, retryErr := probeEndpointSpec(family, baseURL, model, !useMaxCompletionTokens)
		if retryErr == nil {
			outcome = executeProviderProbe(ctx, client, family, retrySpec, headers, apiKey, secrets)
		}
	}
	elapsed := time.Since(startedAt)
	latencyMS := elapsed.Milliseconds()
	if elapsed > 0 && latencyMS == 0 {
		latencyMS = 1
	}

	if outcome.ok {
		auditOutcome("success", map[string]any{"status_code": outcome.statusCode})
		writeJSON(writer, http.StatusOK, ProbeProviderResponseDTO{
			OK:         true,
			StatusCode: outcome.statusCode,
			Model:      model,
			LatencyMS:  latencyMS,
		})
		return
	}

	auditDetails := map[string]any{}
	if outcome.statusCode > 0 {
		auditDetails["status_code"] = outcome.statusCode
	}
	if outcome.auditError != "" {
		auditDetails["error"] = outcome.auditError
	}
	auditOutcome("failure", auditDetails)
	writeJSON(writer, http.StatusOK, ProbeProviderResponseDTO{
		OK:         false,
		StatusCode: outcome.statusCode,
		Model:      model,
		LatencyMS:  latencyMS,
		Error:      outcome.errText,
	})
}

type probeAttemptOutcome struct {
	ok           bool
	statusCode   int
	errText      string
	auditError   string
	rawErrorBody []byte
}

func executeProviderProbe(
	ctx context.Context,
	client *http.Client,
	family string,
	spec probeSpec,
	headers map[string]string,
	apiKey string,
	secrets []string,
) probeAttemptOutcome {
	payload, err := json.Marshal(spec.body)
	if err != nil {
		return probeAttemptOutcome{errText: "failed to encode probe request", auditError: "failed to encode probe request"}
	}
	outgoing, err := http.NewRequestWithContext(ctx, http.MethodPost, spec.target, bytes.NewReader(payload))
	if err != nil {
		msg := security.RedactText(err.Error(), secrets...)
		return probeAttemptOutcome{errText: msg, auditError: msg}
	}
	outgoing.Header.Set("Content-Type", "application/json")
	for key, value := range headers {
		outgoing.Header.Set(key, value)
	}
	spec.apply(outgoing.Header, apiKey)

	resp, err := client.Do(outgoing)
	if err != nil {
		if errors.Is(err, errProbeRedirectRefused) {
			// The refusal names no destination: client.Do wraps the guard
			// error in a url.Error whose method and URL repeat the
			// upstream-controlled redirect target, which may echo a
			// credential back. The guard's own reason carries no URL.
			refusal := errProbeRedirectRefused.Error()
			var urlErr *url.Error
			if errors.As(err, &urlErr) && urlErr.Err != nil {
				refusal = urlErr.Err.Error()
			}
			refusal = security.RedactText(refusal, secrets...)
			return probeAttemptOutcome{errText: refusal, auditError: refusal}
		}
		msg := security.RedactText(probeTransportError(err), secrets...)
		return probeAttemptOutcome{errText: msg, auditError: msg}
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if validErr := validateProbeSuccessResponse(family, resp, secrets); validErr != "" {
			return probeAttemptOutcome{
				ok:         false,
				statusCode: resp.StatusCode,
				errText:    fmt.Sprintf("upstream answered %d: %s", resp.StatusCode, sanitizeProbeDiagnostic(validErr, secrets)),
			}
		}
		return probeAttemptOutcome{ok: true, statusCode: resp.StatusCode}
	}

	// Never expose a partial response: it can contain a truncated secret.
	snippet, readErr := io.ReadAll(io.LimitReader(resp.Body, probeMaxErrorSnippet+1))
	reason := formatProbeErrorBody(resp.StatusCode, resp.Header.Get("Content-Type"), snippet, readErr, secrets)
	var rawBody []byte
	if readErr == nil && len(snippet) <= probeMaxErrorSnippet {
		rawBody = snippet
	}
	return probeAttemptOutcome{
		ok:           false,
		statusCode:   resp.StatusCode,
		errText:      fmt.Sprintf("upstream answered %d: %s", resp.StatusCode, reason),
		rawErrorBody: rawBody,
	}
}

func formatProbeErrorBody(statusCode int, contentType string, snippet []byte, readErr error, secrets []string) string {
	reason := http.StatusText(statusCode)
	if len(snippet) > probeMaxErrorSnippet || readErr != nil {
		reason += " (response unavailable or too large)"
	} else if json.Valid(snippet) {
		// Decode before redacting so JSON escapes cannot hide known secrets.
		if safe, err := security.RedactJSON(snippet, secrets...); err == nil {
			reason = string(safe)
		}
	} else if !strings.Contains(strings.ToLower(contentType), "json") && !strings.HasPrefix(strings.TrimSpace(string(snippet)), "{") && !strings.HasPrefix(strings.TrimSpace(string(snippet)), "[") {
		if text := strings.TrimSpace(string(snippet)); text != "" {
			reason = text
		}
	}
	return security.RedactText(reason, secrets...)
}

func resolveProbeUseMaxCompletionTokens(explicit *bool, stored bool, model string) bool {
	if explicit != nil {
		return *explicit
	}
	if stored {
		return true
	}
	return usesCompletionTokensByModelName(model)
}

func storedModelUsesMaxCompletionTokens(models []management.ModelAlias, target string) bool {
	normalizedTarget := normalizeProbeModelName(target)
	if normalizedTarget == "" {
		return false
	}
	for _, entry := range models {
		if normalizeProbeModelName(entry.Name) == normalizedTarget {
			return entry.UseMaxCompletionTokens
		}
	}
	for _, entry := range models {
		if normalizeProbeModelName(entry.Alias) == normalizedTarget {
			return entry.UseMaxCompletionTokens
		}
	}
	return false
}

func normalizeProbeModelName(value string) string {
	trimmed := strings.TrimSpace(value)
	if lastOpen := strings.LastIndexByte(trimmed, '('); lastOpen >= 0 && strings.HasSuffix(trimmed, ")") {
		trimmed = strings.TrimSpace(trimmed[:lastOpen])
	}
	return strings.ToLower(trimmed)
}

func isModernOpenAIModelSegment(segment string) bool {
	base := strings.TrimSpace(segment)
	if cut := strings.IndexAny(base, "@("); cut >= 0 {
		base = strings.TrimSpace(base[:cut])
	}
	if base == "" {
		return false
	}
	if match := probeModernGPTModelPattern.FindStringSubmatch(base); len(match) == 2 {
		if generation, err := strconv.Atoi(match[1]); err == nil && generation >= 5 {
			return true
		}
	}
	return probeModernOModelPattern.MatchString(base)
}

func usesCompletionTokensByModelName(model string) bool {
	trimmed := strings.TrimSpace(model)
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "ft:") {
		parts := strings.Split(trimmed, ":")
		if len(parts) < 2 {
			return false
		}
		base := strings.TrimSpace(parts[1])
		if slash := strings.LastIndexByte(base, '/'); slash >= 0 {
			base = base[slash+1:]
		}
		return isModernOpenAIModelSegment(base)
	}
	tail := trimmed
	if slash := strings.LastIndexByte(tail, '/'); slash >= 0 {
		tail = strings.TrimSpace(tail[slash+1:])
	}
	if tail == "" {
		return false
	}
	rawParts := strings.Split(tail, ":")
	colonParts := make([]string, 0, len(rawParts))
	for _, part := range rawParts {
		if p := strings.TrimSpace(part); p != "" {
			colonParts = append(colonParts, p)
		}
	}
	if len(colonParts) == 0 {
		return false
	}
	if strings.EqualFold(colonParts[0], "ft") {
		return len(colonParts) > 1 && isModernOpenAIModelSegment(colonParts[1])
	}
	if isModernOpenAIModelSegment(colonParts[0]) {
		return true
	}
	if probeLegacyOpenAIPattern.MatchString(colonParts[0]) {
		return false
	}
	return len(colonParts) > 1 && isModernOpenAIModelSegment(colonParts[1])
}

func probeRejectsTokenParameter(statusCode int, rawBody []byte, tokenParam string) bool {
	if tokenParam != "max_tokens" && tokenParam != "max_completion_tokens" {
		return false
	}
	if statusCode != http.StatusBadRequest && statusCode != http.StatusUnprocessableEntity {
		return false
	}
	if len(rawBody) == 0 {
		return false
	}
	var param, code, errType, message string
	var body map[string]any
	if err := json.Unmarshal(rawBody, &body); err == nil && body != nil {
		if errObj, ok := body["error"].(map[string]any); ok {
			param, _ = errObj["param"].(string)
			code = probeScalarString(errObj["code"])
			errType = probeScalarString(errObj["type"])
			message, _ = errObj["message"].(string)
		} else if errText, ok := body["error"].(string); ok {
			message = errText
		}
		if param == "" {
			param, _ = body["param"].(string)
		}
		if code == "" {
			code = probeScalarString(body["code"])
		}
		if errType == "" {
			errType = probeScalarString(body["type"])
		}
		if strings.TrimSpace(message) == "" {
			message, _ = body["message"].(string)
		}
	}
	if strings.TrimSpace(message) == "" {
		message = string(rawBody)
	}
	normalizedCode := strings.ToLower(strings.TrimSpace(code))
	normalizedType := strings.ToLower(strings.TrimSpace(errType))
	if normalizedCode == "unsupported_value" || normalizedCode == "invalid_value" || isNonTokenParamProbeError(normalizedCode, normalizedType) {
		return false
	}
	trimmedParam := strings.TrimSpace(param)
	if trimmedParam != "" && trimmedParam != tokenParam {
		return false
	}
	lowerMsg := strings.ToLower(message)
	if trimmedParam != tokenParam && !containsTokenWord(lowerMsg, tokenParam) {
		return false
	}
	if normalizedCode == "unsupported_parameter" {
		return true
	}
	if probeUnsupportedValueRe.MatchString(lowerMsg) {
		return false
	}
	return probeUnsupportedParamRe.MatchString(lowerMsg)
}

func isNonTokenParamProbeError(code, errType string) bool {
	for _, value := range []string{code, errType} {
		if value == "" {
			continue
		}
		for _, token := range []string{
			"quota", "billing", "balance", "credit", "payment",
			"rate_limit", "ratelimit", "too_many_requests",
			"auth", "api_key", "permission", "forbidden", "unauthorized", "access_denied", "account",
		} {
			if strings.Contains(value, token) {
				return true
			}
		}
	}
	return false
}

func containsTokenWord(text, word string) bool {
	offset := 0
	for {
		idx := strings.Index(text[offset:], word)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(word)
		leftOK := start == 0 || !isWordChar(text[start-1])
		rightOK := end == len(text) || !isWordChar(text[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + len(word)
	}
}

func isWordChar(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_'
}

// validateProbeSuccessResponse verifies that a 2xx upstream response actually
// represents a successful model inference rather than a 200-wrapped error
// payload, an SSE error frame, an HTML portal page, or an empty catch-all body.
// It returns an empty string on a verified inference result, or a redacted
// diagnostic string on failure.
func validateProbeSuccessResponse(family string, resp *http.Response, secrets []string) string {
	mediaType := ""
	if rawCT := strings.TrimSpace(resp.Header.Get("Content-Type")); rawCT != "" {
		if parsedCT, _, err := mime.ParseMediaType(rawCT); err == nil {
			mediaType = strings.ToLower(parsedCT)
		} else {
			mediaType = strings.ToLower(strings.TrimSpace(strings.Split(rawCT, ";")[0]))
		}
	}
	if mediaType == "text/html" || mediaType == "application/xhtml+xml" {
		return "response is an HTML page instead of a model response"
	}

	reader := bufio.NewReader(io.LimitReader(resp.Body, probeMaxSuccessBody+1))
	// Strip at most one leading UTF-8 BOM (WHATWG SSE spec) while still
	// counting its bytes toward probeMaxSuccessBody.
	bomBytes, bomErr := consumeOptionalUTF8BOM(reader)
	if bomErr != nil && !errors.Is(bomErr, io.EOF) {
		return "response body could not be read"
	}
	if mediaType == "text/event-stream" {
		return validateProbeSSEResponse(family, reader, bomBytes, secrets)
	}

	// Skip leading ASCII whitespace/blank lines before inspecting the opening
	// bytes, so text/plain streams starting with blank lines before "data:"
	// route to the SSE parser without exceeding probeMaxSuccessBody.
	skippedBytes, skipErr := skipProbeLeadingWhitespace(reader, probeMaxSuccessBody-bomBytes)
	if skipErr != nil {
		if errors.Is(skipErr, io.EOF) {
			return "empty response body"
		}
		if errors.Is(skipErr, errProbeBodyLimit) {
			return "response body exceeded probe validation limit"
		}
		return "response body could not be read"
	}
	totalSkipped := bomBytes + skippedBytes

	head, _ := reader.Peek(6)
	if looksLikeHTML(head) {
		return "response is an HTML page instead of a model response"
	}
	if looksLikeSSE(head) {
		return validateProbeSSEResponse(family, reader, totalSkipped, secrets)
	}

	raw, readErr := io.ReadAll(reader)
	if readErr != nil {
		return "response body could not be read"
	}
	if totalSkipped+len(raw) > probeMaxSuccessBody {
		return "response body exceeded probe validation limit"
	}
	if bomBytes > 0 {
		// Keep non-SSE JSON validation strict: only SSE strips a leading UTF-8 BOM.
		raw = append([]byte{0xEF, 0xBB, 0xBF}, raw...)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "empty response body"
	}
	if looksLikeHTML(trimmed) {
		return "response is an HTML page instead of a model response"
	}
	if !json.Valid(trimmed) {
		return "non-JSON response instead of a model response"
	}
	return validateProbeJSONPayload(family, trimmed, secrets)
}

var errProbeBodyLimit = errors.New("probe body limit exceeded")

func consumeOptionalUTF8BOM(reader *bufio.Reader) (int, error) {
	peeked, err := reader.Peek(3)
	if len(peeked) == 3 && peeked[0] == 0xEF && peeked[1] == 0xBB && peeked[2] == 0xBF {
		return reader.Discard(3)
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, err
	}
	return 0, nil
}

func skipProbeLeadingWhitespace(reader *bufio.Reader, maxBytes int) (int, error) {
	skipped := 0
	for {
		b, err := reader.ReadByte()
		if err != nil {
			return skipped, err
		}
		switch b {
		case ' ', '\t', '\r', '\n':
			skipped++
			if skipped > maxBytes {
				return skipped, errProbeBodyLimit
			}
		default:
			if unreadErr := reader.UnreadByte(); unreadErr != nil {
				return skipped, unreadErr
			}
			return skipped, nil
		}
	}
}

func looksLikeHTML(trimmed []byte) bool {
	if len(trimmed) == 0 || trimmed[0] != '<' {
		return false
	}
	sampleLen := len(trimmed)
	if sampleLen > 64 {
		sampleLen = 64
	}
	prefix := asciiLower(string(trimmed[:sampleLen]))
	return strings.HasPrefix(prefix, "<!doctype") ||
		strings.HasPrefix(prefix, "<html") ||
		strings.HasPrefix(prefix, "<head") ||
		strings.HasPrefix(prefix, "<body") ||
		strings.HasPrefix(prefix, "<title")
}

func looksLikeSSE(trimmed []byte) bool {
	return bytes.HasPrefix(trimmed, []byte("data:")) ||
		bytes.HasPrefix(trimmed, []byte("event:")) ||
		bytes.HasPrefix(trimmed, []byte(":"))
}

func validateProbeJSONPayload(family string, raw []byte, secrets []string) string {
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return "malformed JSON instead of a model response"
	}
	switch typed := decoded.(type) {
	case map[string]any:
		return validateProbeJSONObject(family, typed, secrets)
	case []any:
		// Gemini / Vertex relays occasionally wrap generateContent chunks in a JSON array.
		if family == string(management.ConfigFamilyGemini) || family == string(management.ConfigFamilyVertex) {
			return validateProbeGeminiArray(typed, secrets)
		}
		return "unexpected JSON array instead of a model response"
	default:
		return "unexpected JSON value instead of a model response"
	}
}

func validateProbeGeminiArray(items []any, secrets []string) string {
	if len(items) == 0 {
		return "empty response list"
	}
	sawCandidate := false
	for _, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if errMsg := extractProbeObjectError(obj, secrets); errMsg != "" {
			return errMsg
		}
		hasOutput, _, candErr := inspectGeminiCandidates(obj["candidates"], secrets)
		if candErr != "" {
			return candErr
		}
		if hasOutput {
			sawCandidate = true
		} else if blockReason := extractGeminiBlockReason(obj, secrets); blockReason != "" {
			return blockReason
		}
	}
	if sawCandidate {
		return ""
	}
	return "missing Gemini candidate output"
}

func validateProbeJSONObject(family string, obj map[string]any, secrets []string) string {
	if errMsg := extractProbeObjectError(obj, secrets); errMsg != "" {
		return errMsg
	}
	switch family {
	case openAICompatibilityFamily:
		return validateOpenAIChatObject(obj, secrets)
	case string(management.ConfigFamilyCodex), string(management.ConfigFamilyMeta), string(management.ConfigFamilyXAI):
		return validateOpenAIResponsesObject(obj, secrets)
	case string(management.ConfigFamilyClaude):
		return validateClaudeMessageObject(obj, secrets)
	case string(management.ConfigFamilyGemini), string(management.ConfigFamilyVertex):
		return validateGeminiGenerateObject(obj, secrets)
	case string(management.ConfigFamilyInteractions):
		return validateInteractionsObject(obj, secrets)
	default:
		return "unsupported provider family for response validation"
	}
}

func validateOpenAIChatObject(obj map[string]any, secrets []string) string {
	choices, ok := obj["choices"].([]any)
	if !ok || len(choices) == 0 {
		if envErr := extractRelayStatusEnvelopeError(obj, secrets); envErr != "" {
			return envErr
		}
		return "missing chat completion choices"
	}
	for _, entry := range choices {
		choice, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if errMsg := extractNestedErrorValue(choice["error"], secrets); errMsg != "" {
			return errMsg
		}
		if finishReason, _ := choice["finish_reason"].(string); strings.EqualFold(strings.TrimSpace(finishReason), "error") {
			return "completion finished with an error"
		}
		if msg, ok := choice["message"].(map[string]any); ok && hasOpenAIMessageContent(msg) {
			return ""
		}
		if delta, ok := choice["delta"].(map[string]any); ok && hasOpenAIMessageContent(delta) {
			return ""
		}
		if text, ok := choice["text"].(string); ok && text != "" {
			return ""
		}
	}
	return "missing a valid chat completion choice"
}

func validateOpenAIResponsesObject(obj map[string]any, secrets []string) string {
	target := obj
	if nested, ok := obj["response"].(map[string]any); ok {
		if errMsg := extractProbeObjectError(nested, secrets); errMsg != "" {
			return errMsg
		}
		target = nested
	}
	status := strings.ToLower(strings.TrimSpace(probeScalarString(target["status"])))
	if status == "failed" || status == "cancelled" || status == "error" {
		if errMsg := extractIncompleteOrFailureReason(target, secrets); errMsg != "" {
			return errMsg
		}
		return fmt.Sprintf("response status was %q", status)
	}
	if hasNonEmptyList(target["output"]) {
		return ""
	}
	if text, ok := target["output_text"].(string); ok && strings.TrimSpace(text) != "" {
		return ""
	}
	if (status == "completed" || status == "incomplete") && (strings.TrimSpace(probeScalarString(target["id"])) != "" || strings.EqualFold(probeScalarString(target["object"]), "response")) {
		return ""
	}
	if envErr := extractRelayStatusEnvelopeError(obj, secrets); envErr != "" {
		return envErr
	}
	return "missing Responses API output"
}

func validateClaudeMessageObject(obj map[string]any, secrets []string) string {
	msgType := strings.ToLower(strings.TrimSpace(probeScalarString(obj["type"])))
	if msgType == "error" {
		if errMsg := extractProbeObjectError(obj, secrets); errMsg != "" {
			return errMsg
		}
		return "Anthropic error payload"
	}
	hasContent := hasNonEmptyList(obj["content"])
	hasStopReason := strings.TrimSpace(probeScalarString(obj["stop_reason"])) != ""
	if msgType == "message" && (hasContent || hasStopReason) {
		return ""
	}
	if hasContent && strings.TrimSpace(probeScalarString(obj["id"])) != "" {
		return ""
	}
	if envErr := extractRelayStatusEnvelopeError(obj, secrets); envErr != "" {
		return envErr
	}
	return "missing Anthropic message content"
}

func validateGeminiGenerateObject(obj map[string]any, secrets []string) string {
	hasOutput, _, candErr := inspectGeminiCandidates(obj["candidates"], secrets)
	if candErr != "" {
		return candErr
	}
	if hasOutput {
		return ""
	}
	if blockReason := extractGeminiBlockReason(obj, secrets); blockReason != "" {
		return blockReason
	}
	if envErr := extractRelayStatusEnvelopeError(obj, secrets); envErr != "" {
		return envErr
	}
	return "missing Gemini candidate output"
}

func inspectGeminiCandidates(raw any, secrets []string) (hasOutput bool, hasTerminal bool, errMsg string) {
	candidates, ok := raw.([]any)
	if !ok || len(candidates) == 0 {
		return false, false, ""
	}
	blockedReason := ""
	for _, entry := range candidates {
		candidate, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		reason := strings.TrimSpace(probeScalarString(candidate["finishReason"]))
		if reason != "" {
			hasTerminal = true
		}
		if isGeminiBlockingFinishReason(reason) {
			if blockedReason == "" {
				blockedReason = reason
			}
			continue
		}
		if hasGeminiCandidateOutput(candidate) {
			hasOutput = true
		}
	}
	if hasOutput {
		return true, hasTerminal, ""
	}
	if blockedReason != "" {
		return false, hasTerminal, "candidate blocked: " + sanitizeProbeDiagnostic(blockedReason, secrets)
	}
	return false, hasTerminal, ""
}

func isGeminiBlockingFinishReason(reason string) bool {
	switch strings.ToUpper(strings.TrimSpace(reason)) {
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII",
		"IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION", "NO_IMAGE",
		"MALFORMED_FUNCTION_CALL", "UNEXPECTED_TOOL_CALL", "LANGUAGE", "MODEL_ARMOR":
		return true
	default:
		return false
	}
}

func hasGeminiCandidateOutput(candidate map[string]any) bool {
	content, ok := candidate["content"].(map[string]any)
	if !ok {
		return false
	}
	parts, ok := content["parts"].([]any)
	if !ok || len(parts) == 0 {
		return false
	}
	for _, entry := range parts {
		part, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if text, ok := part["text"].(string); ok && text != "" {
			return true
		}
		for _, key := range []string{
			"inlineData", "inline_data",
			"fileData", "file_data",
			"functionCall", "function_call",
			"functionResponse", "function_response",
			"executableCode", "executable_code",
			"codeExecutionResult", "code_execution_result",
		} {
			if val, ok := part[key].(map[string]any); ok && len(val) > 0 {
				return true
			}
		}
	}
	return false
}

func validateInteractionsObject(obj map[string]any, secrets []string) string {
	status := strings.ToLower(strings.TrimSpace(probeScalarString(obj["status"])))
	if status == "failed" || status == "cancelled" || status == "error" {
		if errMsg := extractIncompleteOrFailureReason(obj, secrets); errMsg != "" {
			return errMsg
		}
		return fmt.Sprintf("interaction status was %q", status)
	}
	if hasNonEmptyList(obj["outputs"]) {
		return ""
	}
	if (status == "completed" || status == "incomplete") && strings.TrimSpace(probeScalarString(obj["id"])) != "" {
		return ""
	}
	if envErr := extractRelayStatusEnvelopeError(obj, secrets); envErr != "" {
		return envErr
	}
	return "missing Interactions API output"
}

// sseJSONBalance tracks whether accumulated SSE data lines have reached a
// balanced top-level JSON object/array boundary in O(n) total time, avoiding
// quadratic join+parse checks on long multiline events while still flushing
// streams that omit blank-line event separators.
type sseJSONBalance struct {
	started  bool
	invalid  bool
	inString bool
	escaped  bool
	depth    int
}

func (b *sseJSONBalance) reset() {
	*b = sseJSONBalance{}
}

func (b *sseJSONBalance) feed(line string) {
	if b.invalid {
		return
	}
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if !b.started {
			switch ch {
			case ' ', '\t', '\r', '\n':
				continue
			case '{', '[':
				b.started = true
				b.depth = 1
			default:
				b.invalid = true
				return
			}
			continue
		}
		if b.inString {
			if b.escaped {
				b.escaped = false
			} else if ch == '\\' {
				b.escaped = true
			} else if ch == '"' {
				b.inString = false
			}
			continue
		}
		switch ch {
		case '"':
			b.inString = true
		case '{', '[':
			b.depth++
		case '}', ']':
			b.depth--
			if b.depth < 0 {
				b.invalid = true
				return
			}
		}
	}
}

func (b *sseJSONBalance) isComplete() bool {
	return b.started && !b.invalid && !b.inString && b.depth == 0
}

func validateProbeSSEResponse(family string, reader *bufio.Reader, initialBytes int, secrets []string) string {
	var (
		eventName   string
		dataLines   []string
		jsonBalance sseJSONBalance
		sawOutput   bool
		sawTerminal bool
		prevCR      bool
		readBytes   = initialBytes
	)
	flushEvent := func() (stop bool, errMsg string) {
		if len(dataLines) == 0 && eventName == "" {
			return false, ""
		}
		currentEvent := strings.ToLower(strings.TrimSpace(eventName))
		payload := strings.TrimSpace(strings.Join(dataLines, "\n"))
		eventName = ""
		dataLines = dataLines[:0]
		jsonBalance.reset()

		if payload == "" {
			if currentEvent == "error" {
				return true, "upstream returned an SSE error event"
			}
			return false, ""
		}
		if payload == "[DONE]" {
			sawTerminal = true
			return true, ""
		}
		if !json.Valid([]byte(payload)) {
			if currentEvent == "error" {
				// Return a generic diagnostic for unparsed SSE error text so encoded
				// or escaped echoes of stored credentials cannot leak to the console.
				return true, "upstream returned an SSE error event"
			}
			return false, ""
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(payload), &obj); err != nil || obj == nil {
			if currentEvent == "error" {
				return true, "upstream returned an SSE error event"
			}
			return false, ""
		}
		if currentEvent == "error" || strings.HasSuffix(currentEvent, ".failed") {
			if msg := extractProbeObjectError(obj, secrets); msg != "" {
				return true, msg
			}
			if msg := extractRelayStatusEnvelopeError(obj, secrets); msg != "" {
				return true, msg
			}
			if safe, redErr := security.RedactJSON([]byte(payload), secrets...); redErr == nil {
				return true, sanitizeProbeDiagnostic(string(safe), secrets)
			}
			return true, "upstream returned an SSE error event"
		}
		if msg := extractProbeObjectError(obj, secrets); msg != "" {
			return true, msg
		}

		eventOutput, eventTerminal, eventErr := inspectProbeSSEObject(family, currentEvent, obj, secrets)
		if eventErr != "" {
			return true, eventErr
		}
		if eventOutput {
			sawOutput = true
		}
		if eventTerminal {
			sawTerminal = true
			return true, ""
		}
		return false, ""
	}

	for {
		text, consumed, hasLine, eof, limitExceeded, err := readProbeSSELine(reader, probeMaxSuccessBody-readBytes, &prevCR)
		readBytes += consumed
		if limitExceeded || readBytes > probeMaxSuccessBody {
			if sawOutput && sawTerminal {
				return ""
			}
			return "streaming response exceeded probe validation limit without completing"
		}
		if err != nil {
			return "streaming response could not be read"
		}
		if hasLine {
			switch {
			case text == "":
				if stop, errMsg := flushEvent(); stop {
					if errMsg != "" {
						return errMsg
					}
					if sawOutput {
						return ""
					}
					return "upstream closed the stream without producing model output"
				}
			case strings.HasPrefix(text, ":"):
				// SSE comment / keepalive frame (e.g. ": OPENROUTER PROCESSING").
			case strings.HasPrefix(text, "event:"):
				if len(dataLines) > 0 {
					if stop, errMsg := flushEvent(); stop {
						if errMsg != "" {
							return errMsg
						}
						if sawOutput {
							return ""
						}
						return "upstream closed the stream without producing model output"
					}
				}
				eventName = strings.TrimSpace(strings.TrimPrefix(text, "event:"))
			case strings.HasPrefix(text, "data:"):
				if len(dataLines) > 0 && ((len(dataLines) == 1 && dataLines[0] == "[DONE]") || jsonBalance.isComplete()) {
					if stop, errMsg := flushEvent(); stop {
						if errMsg != "" {
							return errMsg
						}
						if sawOutput {
							return ""
						}
						return "upstream closed the stream without producing model output"
					}
				}
				dataValue := strings.TrimSpace(strings.TrimPrefix(text, "data:"))
				dataLines = append(dataLines, dataValue)
				jsonBalance.feed(dataValue)
			}
		}
		if eof {
			if _, errMsg := flushEvent(); errMsg != "" {
				return errMsg
			}
			if sawOutput {
				return ""
			}
			return "upstream closed the stream without producing model output"
		}
	}
}

// readProbeSSELine reads one WHATWG SSE line terminated by LF, CR, or CRLF
// without exceeding remaining bytes. Tracking a trailing CR in prevCR avoids
// blocking on a lookahead read after CR while still collapsing CRLF into one
// line ending even across buffered read boundaries and counting every byte.
func readProbeSSELine(reader *bufio.Reader, remaining int, prevCR *bool) (line string, consumed int, hasLine bool, eof bool, limitExceeded bool, err error) {
	var buf []byte
	for {
		b, readErr := reader.ReadByte()
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return string(buf), consumed, len(buf) > 0, true, false, nil
			}
			return "", consumed, false, false, false, readErr
		}
		consumed++
		if consumed > remaining {
			return "", consumed, false, false, true, nil
		}
		if *prevCR {
			*prevCR = false
			if b == '\n' {
				continue
			}
		}
		if b == '\n' {
			return string(buf), consumed, true, false, false, nil
		}
		if b == '\r' {
			*prevCR = true
			return string(buf), consumed, true, false, false, nil
		}
		buf = append(buf, b)
	}
}

func inspectProbeSSEObject(family, eventName string, obj map[string]any, secrets []string) (sawOutput bool, sawTerminal bool, errMsg string) {
	chunkType := strings.ToLower(strings.TrimSpace(probeScalarString(obj["type"])))
	switch family {
	case openAICompatibilityFamily:
		choices, ok := obj["choices"].([]any)
		if !ok || len(choices) == 0 {
			if envErr := extractRelayStatusEnvelopeError(obj, secrets); envErr != "" {
				return false, false, envErr
			}
			return false, false, ""
		}
		for _, entry := range choices {
			choice, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			if nestedErr := extractNestedErrorValue(choice["error"], secrets); nestedErr != "" {
				return false, false, nestedErr
			}
			if finishReason, _ := choice["finish_reason"].(string); strings.TrimSpace(finishReason) != "" {
				if strings.EqualFold(strings.TrimSpace(finishReason), "error") {
					return false, false, "upstream finished the stream with an error"
				}
				sawTerminal = true
			}
			if delta, ok := choice["delta"].(map[string]any); ok && hasOpenAIMessageContent(delta) {
				sawOutput = true
			}
			if msg, ok := choice["message"].(map[string]any); ok && hasOpenAIMessageContent(msg) {
				sawOutput = true
			}
			if text, ok := choice["text"].(string); ok && text != "" {
				sawOutput = true
			}
		}
		return sawOutput, sawTerminal, ""

	case string(management.ConfigFamilyCodex), string(management.ConfigFamilyMeta), string(management.ConfigFamilyXAI):
		if chunkType == "response.failed" || chunkType == "response.cancelled" || eventName == "response.failed" || eventName == "response.cancelled" {
			if nested, ok := obj["response"].(map[string]any); ok {
				if msg := extractProbeObjectError(nested, secrets); msg != "" {
					return false, false, msg
				}
				if msg := extractIncompleteOrFailureReason(nested, secrets); msg != "" {
					return false, false, msg
				}
			}
			return false, false, "upstream response failed"
		}
		if chunkType == "response.completed" || chunkType == "response.incomplete" || eventName == "response.completed" || eventName == "response.incomplete" {
			if nested, ok := obj["response"].(map[string]any); ok {
				if errText := validateOpenAIResponsesObject(nested, secrets); errText != "" {
					return false, false, errText
				}
				return true, true, ""
			}
			return true, true, ""
		}
		switch chunkType {
		case "response.output_text.delta", "response.output_text.done", "response.output_item.added", "response.output_item.done",
			"response.content_part.added", "response.content_part.done", "response.reasoning.delta", "response.reasoning_summary_text.delta":
			return true, false, ""
		}
		if hasNonEmptyList(obj["output"]) {
			return true, false, ""
		}
		return false, false, ""

	case string(management.ConfigFamilyClaude):
		if chunkType == "error" {
			if msg := extractProbeObjectError(obj, secrets); msg != "" {
				return false, false, msg
			}
			return false, false, "upstream returned an Anthropic stream error"
		}
		switch chunkType {
		case "content_block_start", "content_block_delta", "content_block_stop":
			return true, false, ""
		case "message_delta":
			if delta, ok := obj["delta"].(map[string]any); ok && strings.TrimSpace(probeScalarString(delta["stop_reason"])) != "" {
				return true, false, ""
			}
			return false, false, ""
		case "message_stop":
			return false, true, ""
		}
		return false, false, ""

	case string(management.ConfigFamilyGemini), string(management.ConfigFamilyVertex):
		hasOutput, hasTerminal, candErr := inspectGeminiCandidates(obj["candidates"], secrets)
		if candErr != "" {
			return false, false, candErr
		}
		if !hasOutput {
			if blockReason := extractGeminiBlockReason(obj, secrets); blockReason != "" {
				return false, false, blockReason
			}
		}
		return hasOutput, hasTerminal, ""

	case string(management.ConfigFamilyInteractions):
		status := strings.ToLower(strings.TrimSpace(probeScalarString(obj["status"])))
		if status == "failed" || status == "cancelled" || status == "error" || chunkType == "interaction.failed" || eventName == "interaction.failed" {
			if msg := extractIncompleteOrFailureReason(obj, secrets); msg != "" {
				return false, false, msg
			}
			return false, false, "upstream interaction failed"
		}
		if chunkType == "interaction.complete" || eventName == "interaction.complete" || status == "completed" || status == "incomplete" {
			return true, true, ""
		}
		if hasNonEmptyList(obj["outputs"]) || obj["delta"] != nil {
			return true, false, ""
		}
		return false, false, ""
	}
	return false, false, ""
}

func hasOpenAIMessageContent(msg map[string]any) bool {
	if content, ok := msg["content"].(string); ok && content != "" {
		return true
	}
	if hasNonEmptyList(msg["content"]) {
		return true
	}
	for _, key := range []string{"reasoning_content", "reasoning", "refusal"} {
		if text, ok := msg[key].(string); ok && text != "" {
			return true
		}
	}
	if hasNonEmptyList(msg["reasoning_details"]) || hasNonEmptyList(msg["tool_calls"]) || hasNonEmptyList(msg["images"]) {
		return true
	}
	if fn, ok := msg["function_call"].(map[string]any); ok && len(fn) > 0 {
		return true
	}
	if audio, ok := msg["audio"].(map[string]any); ok && len(audio) > 0 {
		return true
	}
	return false
}

func extractProbeObjectError(obj map[string]any, secrets []string) string {
	if obj == nil {
		return ""
	}
	if errMsg := extractNestedErrorValue(obj["error"], secrets); errMsg != "" {
		return errMsg
	}
	if nested, ok := obj["response"].(map[string]any); ok {
		if errMsg := extractNestedErrorValue(nested["error"], secrets); errMsg != "" {
			return errMsg
		}
	}
	if strings.EqualFold(probeScalarString(obj["type"]), "error") {
		if msg := extractMessageField(obj, secrets); msg != "" {
			return msg
		}
		return "upstream returned an error payload"
	}
	if success, ok := obj["success"].(bool); ok && !success {
		if msg := extractMessageField(obj, secrets); msg != "" {
			return msg
		}
		return "upstream reported success=false"
	}
	if okFlag, ok := obj["ok"].(bool); ok && !okFlag {
		if msg := extractMessageField(obj, secrets); msg != "" {
			return msg
		}
		return "upstream reported ok=false"
	}
	if statusBool, ok := obj["status"].(bool); ok && !statusBool {
		if msg := extractMessageField(obj, secrets); msg != "" {
			return msg
		}
		return "upstream reported status=false"
	}
	return ""
}

func extractRelayStatusEnvelopeError(obj map[string]any, secrets []string) string {
	if obj == nil {
		return ""
	}
	statusStr := strings.ToLower(strings.TrimSpace(probeScalarString(obj["status"])))
	if statusStr == "error" || statusStr == "failed" || statusStr == "fail" {
		if msg := extractMessageField(obj, secrets); msg != "" {
			return msg
		}
		return fmt.Sprintf("upstream reported status=%s", statusStr)
	}
	codeText := firstNonEmpty(probeScalarString(obj["code"]), probeScalarString(obj["errcode"]), probeScalarString(obj["error_code"]), probeScalarString(obj["ret"]))
	msg := extractMessageField(obj, secrets)
	if codeText != "" && !isZeroOrTwoHundredCode(codeText) {
		if msg != "" {
			return sanitizeProbeDiagnostic(fmt.Sprintf("%s (code %s)", msg, codeText), secrets)
		}
		return sanitizeProbeDiagnostic(fmt.Sprintf("upstream error code %s", codeText), secrets)
	}
	if msg != "" {
		return msg
	}
	return ""
}

func extractNestedErrorValue(value any, secrets []string) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case bool:
		if typed {
			return "upstream reported an error"
		}
		return ""
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return ""
		}
		return sanitizeProbeDiagnostic(trimmed, secrets)
	case map[string]any:
		if len(typed) == 0 {
			return ""
		}
		if msg := extractMessageField(typed, secrets); msg != "" {
			if code := probeScalarString(typed["code"]); code != "" && !strings.Contains(msg, code) {
				return sanitizeProbeDiagnostic(fmt.Sprintf("%s (code %s)", msg, code), secrets)
			}
			return msg
		}
		if raw, err := json.Marshal(typed); err == nil {
			if safe, redErr := security.RedactJSON(raw, secrets...); redErr == nil {
				return sanitizeProbeDiagnostic(string(safe), secrets)
			}
		}
		return "upstream returned an error object"
	default:
		if text := strings.TrimSpace(probeScalarString(typed)); text != "" {
			return sanitizeProbeDiagnostic(text, secrets)
		}
		return ""
	}
}

func extractIncompleteOrFailureReason(obj map[string]any, secrets []string) string {
	if errMsg := extractNestedErrorValue(obj["error"], secrets); errMsg != "" {
		return errMsg
	}
	if msg := extractMessageField(obj, secrets); msg != "" {
		return msg
	}
	if details, ok := obj["incomplete_details"].(map[string]any); ok {
		if reason := strings.TrimSpace(probeScalarString(details["reason"])); reason != "" {
			return sanitizeProbeDiagnostic(reason, secrets)
		}
	}
	return ""
}

func extractMessageField(obj map[string]any, secrets []string) string {
	for _, key := range []string{"message", "msg", "errmsg", "error_message", "detail", "reason"} {
		if raw, exists := obj[key]; exists {
			if text, ok := raw.(string); ok && strings.TrimSpace(text) != "" {
				return sanitizeProbeDiagnostic(text, secrets)
			}
		}
	}
	return ""
}

func extractGeminiBlockReason(obj map[string]any, secrets []string) string {
	feedback, ok := obj["promptFeedback"].(map[string]any)
	if !ok {
		return ""
	}
	reason := strings.TrimSpace(probeScalarString(feedback["blockReason"]))
	if reason == "" {
		return ""
	}
	return fmt.Sprintf("request blocked by upstream (%s)", sanitizeProbeDiagnostic(reason, secrets))
}

func isZeroOrTwoHundredCode(code string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(code))
	return trimmed == "" || trimmed == "0" || trimmed == "200" || trimmed == "ok" || trimmed == "success"
}

func hasNonEmptyList(value any) bool {
	items, ok := value.([]any)
	return ok && len(items) > 0
}

func probeScalarString(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case json.Number:
		return typed.String()
	default:
		return ""
	}
}

func sanitizeProbeDiagnostic(text string, secrets []string) string {
	trimmed := strings.TrimSpace(text)
	redacted := security.RedactText(trimmed, secrets...)
	runes := []rune(redacted)
	if len(runes) > probeMaxDiagnosticTextRunes {
		return string(runes[:probeMaxDiagnosticTextRunes]) + "…"
	}
	return redacted
}

func mergeProbeDefaults(entryBaseURL, entryAPIKey, entryProxyURL string, entryHeaders map[string]string, baseURL, apiKey, proxyURL string, headers map[string]string) (string, string, string, map[string]string) {
	return mergePullDefaults(entryBaseURL, entryAPIKey, entryProxyURL, entryHeaders, baseURL, apiKey, proxyURL, headers)
}

// probeDestinationMatches reports whether a typed base URL names the endpoint
// a stored key is already configured for. An empty typed URL falls back to the
// stored (or family-default) endpoint; anything else must match it, so the
// comparison is a guardrail backed by the audit row, not a canonicalization.
func probeDestinationMatches(storedBaseURL, typedBaseURL string) bool {
	if strings.TrimSpace(typedBaseURL) == "" {
		return true
	}
	if strings.TrimSpace(storedBaseURL) == "" {
		return false
	}
	normalize := func(raw string) string {
		return strings.TrimRight(strings.TrimSpace(raw), "/")
	}
	return normalize(typedBaseURL) == normalize(storedBaseURL)
}

func headerFromMap(headers map[string]string) http.Header {
	outgoing := http.Header{}
	for key, value := range headers {
		outgoing.Set(key, value)
	}
	return outgoing
}

// hasProbeAuthHeader reports whether custom headers already authenticate the
// family's dialect, so a key the operator placed in headers is not demanded
// twice. Vertex and Gemini share the x-goog-api-key dialect.
func hasProbeAuthHeader(headers map[string]string, family string) bool {
	want := "authorization"
	switch family {
	case string(management.ConfigFamilyClaude):
		want = "x-api-key"
	case string(management.ConfigFamilyGemini), string(management.ConfigFamilyVertex), string(management.ConfigFamilyInteractions):
		want = "x-goog-api-key"
	}
	for key := range headers {
		if strings.EqualFold(key, want) {
			return true
		}
	}
	return false
}

func probeTransportError(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Timeout() {
		return fmt.Sprintf("probe timed out after %d seconds", int(probeTimeout.Seconds()))
	}
	return err.Error()
}

// hasVertexAPIVersionSuffix mirrors CPA's vertexAPIVersionSuffix: the last path
// segment is "v" followed by lowercase letters, digits, "-" or "_", with at
// least one digit ("/v1", "/v1beta1").
func hasVertexAPIVersionSuffix(base string) bool {
	segment := base[strings.LastIndexByte(base, '/')+1:]
	if len(segment) < 2 || segment[0] != 'v' {
		return false
	}
	hasDigit := false
	for _, character := range segment[1:] {
		switch {
		case character >= '0' && character <= '9':
			hasDigit = true
		case character == '_' || character == '-' || (character >= 'a' && character <= 'z'):
		default:
			return false
		}
	}
	return hasDigit
}
