package api

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

// The plugin host supplies the native CPA contract to trusted installed pages.
// Unlike ordinary console DTOs, management responses may contain secrets; reads
// and writes are audited. A page's own management credential is judged against
// the stored key before CPA is called, resource reads carry none, and
// gateway models use only the page's client key.

// PLUGIN_HOST_ROUTE is the host's mount point below `/api/v1`.
const PLUGIN_HOST_ROUTE = "/plugin-host"

// pluginHostOwnerHeader is an internal OMC hint injected by the hosted-page shim so
// legacy `/v0/management/...` plugin route calls can assert the calling page's plugin ID
// when upgrading to `/v8/management/plugin-routes/<id>/<subpath>`. It is never forwarded to CPA.
const pluginHostOwnerHeader = "X-OMC-Plugin-ID"

// pluginHostResponseHeaders are the headers of a plugin's answer the browser needs.
// Everything else stays behind, `Set-Cookie` in particular: a plugin must not be able
// to plant a cookie on the console's origin.
var pluginHostResponseHeaders = []string{
	"Content-Type", "Cache-Control", "Content-Disposition", "Content-Language",
	"ETag", "Last-Modified", "Expires", "Retry-After",
}

// pluginHostRequestHeaders are the headers of the page's request a plugin may need.
// Cookies never cross this boundary. Explicit credentials are read only for API calls,
// and v8 plugin identity assertion headers are forwarded only on scoped plugin routes.
var pluginHostRequestHeaders = []string{
	"Accept", "Accept-Language", "Content-Type", "If-None-Match", "If-Modified-Since",
	"Authorization", "X-Management-Key",
	management.PluginHeaderGeneration, management.PluginHeaderSHA256,
}

// pluginHostReference finds absolute references to the supported CPA trees.
// A reference that continues a longer path or a full URL is left alone, so one that
// already points at this host, or at another origin, is not re-based twice.
var pluginHostReference = regexp.MustCompile(`(^|[^A-Za-z0-9_.:/\\-])(/(?:v0/resource/plugins|v[08]/management)/)`)
var pluginHostModelsReference = regexp.MustCompile(`(^|[^A-Za-z0-9_.:/\\-])(/v1/models)([/?#\s\x22\x27\x60]|$)`)

var (
	htmlHeadOpen    = regexp.MustCompile(`(?i)<head(\s[^>]*)?>`)
	htmlRootOpen    = regexp.MustCompile(`(?i)<html(\s[^>]*)?>`)
	htmlDoctypeOpen = regexp.MustCompile(`(?i)^\s*<!doctype[^>]*>`)
)

func (h *Handler) pluginHostPrefix() string {
	return joinURLPath(h.cfg.BasePath, "/api/v1"+PLUGIN_HOST_ROUTE)
}

// pluginHostTarget is the CPA path a host request names: what follows the mount point.
func (h *Handler) pluginHostTarget(request *http.Request) string {
	return strings.TrimPrefix(request.URL.Path, h.pluginHostPrefix())
}

// pluginHostRawTarget extracts the undecoded path suffix following the host mount point
// so percent-encoded smuggling (e.g. `ex%61mple`) on scoped plugin routes is rejected.
func (h *Handler) pluginHostRawTarget(request *http.Request) (string, bool) {
	rawPath := request.URL.RawPath
	if rawPath == "" && strings.HasPrefix(request.RequestURI, "/") {
		rawPath, _, _ = strings.Cut(request.RequestURI, "?")
	}
	if rawPath == "" {
		return "", true
	}
	prefix := h.pluginHostPrefix()
	if rawPath != prefix && !strings.HasPrefix(rawPath, prefix+"/") {
		return "", false
	}
	return strings.TrimPrefix(rawPath, prefix), true
}

// pluginHostRefererOwner extracts the owning plugin ID from a same-origin hosted page
// Referer URL when X-OMC-Plugin-ID was omitted (e.g., stripped by a fetch mode or client).
func (h *Handler) pluginHostRefererOwner(request *http.Request) string {
	referer := strings.TrimSpace(request.Referer())
	if referer == "" {
		return ""
	}
	parsed, err := url.Parse(referer)
	if err != nil || parsed.Host == "" || !strings.EqualFold(parsed.Host, request.Host) {
		return ""
	}
	prefix := h.pluginHostPrefix()
	if !strings.HasPrefix(parsed.Path, prefix+"/") {
		return ""
	}
	_, owner, ok := management.PluginResourcePath(strings.TrimPrefix(parsed.Path, prefix))
	if !ok || !management.ValidatePluginID(owner) {
		return ""
	}
	return owner
}

func forwardedPluginHeaders(request *http.Request) http.Header {
	header := http.Header{}
	for _, name := range pluginHostRequestHeaders {
		canonical := http.CanonicalHeaderKey(name)
		if values, exists := request.Header[canonical]; exists {
			header[canonical] = append([]string(nil), values...)
		}
	}
	return header
}

// rebasePluginReferences points a text body's absolute plugin references at the host.
func rebasePluginReferences(body []byte, hostPrefix string) []byte {
	body = pluginHostReference.ReplaceAll(body, []byte("${1}"+hostPrefix+"${2}"))
	return pluginHostModelsReference.ReplaceAll(body, []byte("${1}"+hostPrefix+"${2}${3}"))
}

//go:embed management_plugin_host_shim.js
var pluginHostShimSource string

func pluginHostShim(hostPrefix string) []byte {
	return []byte("<script>" + strings.Replace(pluginHostShimSource, `"__OMC_PLUGIN_HOST_PREFIX__"`, mustJSON(hostPrefix), 1) + "</script>")
}

// hostPluginDocument re-bases an HTML document and installs the run-time shim as the
// first thing in it that can run.
func hostPluginDocument(body []byte, hostPrefix string) ([]byte, error) {
	body, err := hostPluginInlineScripts(body)
	if err != nil {
		return nil, err
	}
	body = rebasePluginReferences(body, hostPrefix)
	shim := pluginHostShim(hostPrefix)
	for _, anchor := range []*regexp.Regexp{htmlHeadOpen, htmlRootOpen, htmlDoctypeOpen} {
		if location := anchor.FindIndex(body); location != nil {
			result := make([]byte, 0, len(body)+len(shim))
			result = append(result, body[:location[1]]...)
			result = append(result, shim...)
			return append(result, body[location[1]:]...), nil
		}
	}
	return append(shim, body...), nil
}

func pluginHostMediaType(header http.Header) string {
	mediaType, _, err := mime.ParseMediaType(header.Get("Content-Type"))
	if err != nil {
		return ""
	}
	return strings.ToLower(mediaType)
}

func isRebasedPluginText(mediaType string) bool {
	return mediaType == "text/css" || isPluginJavaScriptType(mediaType)
}

func (h *Handler) writePluginHostResponse(writer http.ResponseWriter, response management.PluginHostResponse, body []byte) {
	for _, name := range pluginHostResponseHeaders {
		if value := response.Header.Get(name); value != "" {
			writer.Header().Set(name, value)
		}
	}
	if location := response.Header.Get("Location"); location != "" {
		writer.Header().Set("Location", string(rebasePluginReferences([]byte(location), h.pluginHostPrefix())))
	}
	if writer.Header().Get("Cache-Control") == "" {
		writer.Header().Set("Cache-Control", "no-store")
	}
	writer.WriteHeader(response.StatusCode)
	_, _ = writer.Write(body)
}

func writePluginHostError(writer http.ResponseWriter, err error) {
	if errors.Is(err, errPluginHostAdaptation) {
		writeJSON(writer, http.StatusBadGateway, map[string]string{
			"error": "plugin page could not be adapted",
			"code":  "plugin_adaptation_refused",
		})
		return
	}
	if errors.Is(err, management.ErrPluginHostPath) {
		writeError(writer, http.StatusNotFound, "not a plugin resource or plugin route")
		return
	}
	var writeErr *providerWriteError
	if errors.As(err, &writeErr) || errors.Is(err, errProviderWriteBusy) {
		writeProviderWriteError(writer, err)
		return
	}
	writeCPAFacadeError(writer, err)
}

// servePluginResource serves one resource of a plugin page: the document itself, or
// a stylesheet, script or image it loads.
//
// @Summary Serve hosted plugin page resource
// @Description Proxy and rebase HTML, JS, CSS, or static resources belonging to an installed CPA plugin page.
// @Tags PluginHost
// @Security CookieAuth
// @Param path path string true "Plugin resource path"
// @Success 200 {file} binary
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/plugin-host/v0/resource/plugins/{path} [get]
func (h *Handler) servePluginResource(writer http.ResponseWriter, request *http.Request) {
	resourcePath, _, ok := management.PluginResourcePath(h.pluginHostTarget(request))
	if !ok {
		writeError(writer, http.StatusNotFound, "not a plugin resource")
		return
	}
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	response, err := client.PluginResource(request.Context(), resourcePath, request.URL.RawQuery, forwardedPluginHeaders(request))
	if err != nil {
		writePluginHostError(writer, err)
		return
	}
	body := response.Body
	mediaType := pluginHostMediaType(response.Header)
	switch {
	case mediaType == "text/html":
		body, err = hostPluginDocument(body, h.pluginHostPrefix())
	case isRebasedPluginText(mediaType):
		if mediaType != "text/css" {
			body, err = hostPluginScript(body)
		}
		if err == nil {
			body = rebasePluginReferences(body, h.pluginHostPrefix())
		}
	}
	if err != nil {
		writePluginHostError(writer, err)
		return
	}
	if mediaType == "text/html" {
		// Override the global no-referrer header on hosted plugin documents only so
		// same-origin navigations and form submissions carry Referer owner binding
		// while cross-origin requests still send no Referer.
		writer.Header().Set("Referrer-Policy", "same-origin")
	}
	h.writePluginHostResponse(writer, response, body)
}

// serveScopedPluginRoute invokes a read-only plugin-owned management route under CPA
// v8.1.29+'s isolated `/v8/management/plugin-routes/<id>/<subpath>` contract.
//
// @Summary Invoke scoped plugin management read route
// @Description Forward authenticated GET or HEAD calls to an isolated CPA v8 plugin-owned management route (`/v8/management/plugin-routes/{id}/{path}`) with runtime generation and optional artifact SHA-256 assertions and fail-closed audit logging.
// @Tags PluginHost
// @Produce json
// @Security CookieAuth
// @Param id path string true "CPA plugin ID"
// @Param path path string true "Canonical plugin-owned management subpath"
// @Param X-CPA-Plugin-Generation header string true "Expected positive CPA plugin runtime generation (unsigned 64-bit decimal integer)"
// @Param X-CPA-Plugin-SHA256 header string false "Optional 64-character hex SHA-256 artifact digest"
// @Success 200 {object} object
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/plugin-host/v8/management/plugin-routes/{id}/{path} [get]
// @Router /v1/plugin-host/v8/management/plugin-routes/{id}/{path} [head]
func (h *Handler) serveScopedPluginRoute(writer http.ResponseWriter, request *http.Request) {
	h.handlePluginRoute(writer, request)
}

// serveScopedPluginRouteDelete invokes a DELETE plugin-owned management route with an
// optional payload under CPA v8.1.29+'s isolated scoped route contract.
//
// @Summary Invoke scoped plugin management delete route
// @Description Forward authenticated DELETE calls with an optional payload to an isolated CPA v8 plugin-owned management route (`/v8/management/plugin-routes/{id}/{path}`) with runtime generation and optional artifact SHA-256 assertions, write serialization, pre-write encrypted backup, and fail-closed audit logging.
// @Tags PluginHost
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param id path string true "CPA plugin ID"
// @Param path path string true "Canonical plugin-owned management subpath"
// @Param X-CPA-Plugin-Generation header string true "Expected positive CPA plugin runtime generation (unsigned 64-bit decimal integer)"
// @Param X-CPA-Plugin-SHA256 header string false "Optional 64-character hex SHA-256 artifact digest"
// @Param body body any false "Optional JSON payload forwarded to the plugin-owned management route"
// @Success 200 {object} object
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/plugin-host/v8/management/plugin-routes/{id}/{path} [delete]
func (h *Handler) serveScopedPluginRouteDelete(writer http.ResponseWriter, request *http.Request) {
	h.handlePluginRoute(writer, request)
}

// @Summary Invoke scoped plugin management write route
// @Description Forward authenticated POST, PUT, or PATCH calls with an optional payload to an isolated CPA v8 plugin-owned management route (`/v8/management/plugin-routes/{id}/{path}`) with runtime generation and optional artifact SHA-256 assertions, write serialization, pre-write encrypted backup, and fail-closed audit logging.
// @Tags PluginHost
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param id path string true "CPA plugin ID"
// @Param path path string true "Canonical plugin-owned management subpath"
// @Param X-CPA-Plugin-Generation header string true "Expected positive CPA plugin runtime generation (unsigned 64-bit decimal integer)"
// @Param X-CPA-Plugin-SHA256 header string false "Optional 64-character hex SHA-256 artifact digest"
// @Param body body any false "Optional JSON payload forwarded to the plugin-owned management route"
// @Success 200 {object} object
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/plugin-host/v8/management/plugin-routes/{id}/{path} [post]
// @Router /v1/plugin-host/v8/management/plugin-routes/{id}/{path} [put]
// @Router /v1/plugin-host/v8/management/plugin-routes/{id}/{path} [patch]
func (h *Handler) serveScopedPluginRouteWithBody(writer http.ResponseWriter, request *http.Request) {
	h.handlePluginRoute(writer, request)
}

// servePluginRoute keeps native secret reads auditable and native writes serialized.
//
// @Summary Proxy hosted plugin management route (read / delete)
// @Description Forward authenticated GET, HEAD, or DELETE plugin-host API calls to CPA v0/v8 management endpoints with fail-closed audit logging.
// @Tags PluginHost
// @Produce json
// @Security CookieAuth
// @Param path path string true "CPA plugin management subpath"
// @Success 200 {object} object
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/plugin-host/v0/management/{path} [get]
// @Router /v1/plugin-host/v0/management/{path} [head]
// @Router /v1/plugin-host/v0/management/{path} [delete]
// @Router /v1/plugin-host/v8/management/{path} [get]
// @Router /v1/plugin-host/v8/management/{path} [head]
// @Router /v1/plugin-host/v8/management/{path} [delete]
func (h *Handler) servePluginRoute(writer http.ResponseWriter, request *http.Request) {
	h.handlePluginRoute(writer, request)
}

// @Summary Proxy hosted plugin management write route
// @Description Forward authenticated POST, PUT, or PATCH plugin-host API calls with an optional JSON payload to CPA v0/v8 management endpoints with fail-closed audit logging and write serialization.
// @Tags PluginHost
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param path path string true "CPA plugin management subpath"
// @Param body body any false "Optional JSON payload forwarded to the CPA plugin management endpoint"
// @Success 200 {object} object
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 413 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/plugin-host/v0/management/{path} [post]
// @Router /v1/plugin-host/v0/management/{path} [put]
// @Router /v1/plugin-host/v0/management/{path} [patch]
// @Router /v1/plugin-host/v8/management/{path} [post]
// @Router /v1/plugin-host/v8/management/{path} [put]
// @Router /v1/plugin-host/v8/management/{path} [patch]
func (h *Handler) servePluginRouteWithBody(writer http.ResponseWriter, request *http.Request) {
	h.handlePluginRoute(writer, request)
}

func readPluginHostRequestBody(writer http.ResponseWriter, request *http.Request) ([]byte, bool) {
	if request.Body == nil || request.Method == http.MethodGet || request.Method == http.MethodHead {
		return nil, true
	}
	data, err := io.ReadAll(http.MaxBytesReader(writer, request.Body, management.PLUGIN_HOST_BODY_LIMIT))
	if err != nil {
		// Only an overflow is the body's size; a dropped connection is not.
		if maxBytes, tooLarge := isRequestBodyTooLarge(err); tooLarge {
			writeRequestBodyTooLarge(writer, maxBytes)
		} else {
			writeError(writer, http.StatusBadRequest, "invalid request body")
		}
		return nil, false
	}
	return data, true
}

func (h *Handler) handlePluginRoute(writer http.ResponseWriter, request *http.Request) {
	decodedTarget := h.pluginHostTarget(request)
	rawTarget, okRaw := h.pluginHostRawTarget(request)
	scoped, scopedRejection, isScoped := management.ParseScopedPluginRoute(request.Method, decodedTarget, rawTarget)
	if isScoped {
		body, okBody := readPluginHostRequestBody(writer, request)
		if !okBody {
			return
		}
		client, ok := h.managementClientOrError(writer, request)
		if !ok {
			return
		}
		headers := forwardedPluginHeaders(request)
		if !okRaw && scopedRejection == nil {
			_, scopedRejection, _ = management.ParseScopedPluginRoute(request.Method, decodedTarget, "%")
		}
		if scopedRejection != nil {
			if refused := client.VerifyPluginHostCredential(headers); refused != nil {
				refused.Header.Set("Cache-Control", "no-store")
				h.writePluginHostResponse(writer, *refused, refused.Body)
				return
			}
			scopedRejection.Header.Set("Cache-Control", "no-store")
			h.writePluginHostResponse(writer, *scopedRejection, scopedRejection.Body)
			return
		}
		isNativeWrite := management.IsPluginHostNativeWrite(request.Method, scoped.RoutePath)
		if isNativeWrite {
			if err := h.providerWrites.acquire(request.Context()); err != nil {
				writeProviderWriteError(writer, err)
				return
			}
			defer h.providerWrites.release()
			if err := h.flushCoordinatorUnderProviderGate(request.Context()); err != nil {
				writeProviderWriteError(writer, err)
				return
			}
		}
		h.serveAuditedPluginCall(writer, request, scoped.RoutePath, scoped.PluginID, func() (management.PluginHostResponse, error) {
			response, err := client.PluginRoute(request.Context(), request.Method, scoped.RoutePath, request.URL.RawQuery, headers, body)
			if isNativeWrite && err == nil && response.StatusCode >= 200 && response.StatusCode < 300 {
				h.afterConfigWrite()
			}
			return response, err
		})
		return
	}

	routePath, ok := management.PluginRoutePath(decodedTarget)
	if !ok {
		writeError(writer, http.StatusNotFound, "not a plugin route")
		return
	}
	body, okBody := readPluginHostRequestBody(writer, request)
	if !okBody {
		return
	}
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}

	headers := forwardedPluginHeaders(request)
	effectiveRoute := routePath
	effectiveHeaders := headers
	effectivePluginID := ""

	isCandidatePluginV0 := strings.HasPrefix(routePath, management.PluginRoutePrefix) &&
		((management.IsScopedPluginRouteMethodAllowed(request.Method) &&
			!management.IsReservedPluginManagementRoute(request.Method, routePath)) ||
			management.HasExplicitScopedPluginAssertion(headers))
	if isCandidatePluginV0 {
		expectedOwner := strings.TrimSpace(request.Header.Get(pluginHostOwnerHeader))
		if expectedOwner == "" {
			expectedOwner = h.pluginHostRefererOwner(request)
		}
		upgradedScoped, resolvedHeaders, upgraded, rejection, resolveErr := client.ResolvePluginScopedRoute(
			request.Context(), expectedOwner, request.Method, routePath, headers,
		)
		if resolveErr != nil {
			writePluginHostError(writer, resolveErr)
			return
		}
		if rejection != nil {
			if rejection.Header == nil {
				rejection.Header = http.Header{}
			}
			rejection.Header.Set("Cache-Control", "no-store")
			h.writePluginHostResponse(writer, *rejection, rejection.Body)
			return
		}
		if upgraded {
			effectiveRoute = upgradedScoped.RoutePath
			effectiveHeaders = resolvedHeaders
			effectivePluginID = upgradedScoped.PluginID
		}
	}

	isNativeWrite := management.IsPluginHostNativeWrite(request.Method, effectiveRoute)
	if isNativeWrite {
		if err := h.providerWrites.acquire(request.Context()); err != nil {
			writeProviderWriteError(writer, err)
			return
		}
		defer h.providerWrites.release()
		if err := h.flushCoordinatorUnderProviderGate(request.Context()); err != nil {
			writeProviderWriteError(writer, err)
			return
		}
	}

	h.serveAuditedPluginCall(writer, request, effectiveRoute, effectivePluginID, func() (management.PluginHostResponse, error) {
		response, err := client.PluginRoute(request.Context(), request.Method, effectiveRoute, request.URL.RawQuery, effectiveHeaders, body)
		if isNativeWrite && err == nil && response.StatusCode >= 200 && response.StatusCode < 300 {
			h.afterConfigWrite()
		}
		return response, err
	})
}

// @Summary List gateway models for hosted plugin pages
// @Description Proxy CPA /v1/models for CPAMC-compatible plugin pages using the caller's own API key.
// @Tags PluginHost
// @Produce json
// @Security CookieAuth
// @Success 200 {object} object
// @Failure 401 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/plugin-host/v1/models [get]
func (h *Handler) servePluginModels(writer http.ResponseWriter, request *http.Request) {
	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	h.serveAuditedPluginCall(writer, request, management.PluginModelsPath, "", func() (management.PluginHostResponse, error) {
		return client.PluginModels(request.Context(), request.URL.RawQuery, forwardedPluginHeaders(request))
	})
}

func pluginRouteAuditTarget(routePath string) string {
	if strings.HasPrefix(routePath, management.PluginScopedRoutePrefix) {
		return management.PluginScopedRoutePrefix
	}
	if strings.HasPrefix(routePath, management.PluginRouteV8Prefix) {
		return management.PluginRouteV8Prefix
	}
	if routePath == management.PluginModelsPath {
		return management.PluginModelsPath
	}
	return management.PluginRoutePrefix
}

func pluginRouteAuditDetails(method, pluginID string, status int) map[string]any {
	details := map[string]any{"method": method}
	if pluginID != "" {
		redacted := boundedText(security.RedactText(pluginID), 128)
		details["plugin_id"] = redacted
		if redacted != pluginID {
			sum := sha256.Sum256([]byte(pluginID))
			details["plugin_id_sha256"] = hex.EncodeToString(sum[:])
		}
	}
	if status > 0 {
		details["status"] = status
	}
	return details
}

func (h *Handler) serveAuditedPluginCall(
	writer http.ResponseWriter,
	request *http.Request,
	routePath string,
	pluginID string,
	call func() (management.PluginHostResponse, error),
) {
	// Caller path segments and query values can themselves carry opaque tokens or secrets,
	// so every plugin-host audit row records only the fixed API surface (plus the validated
	// owning plugin ID on scoped routes), never dynamic subpath segments, queries, or bodies.
	target := pluginRouteAuditTarget(routePath)
	if auditErr := h.recordAudit(request, "plugin.route_call", "plugin_route", target, "attempt", pluginRouteAuditDetails(request.Method, pluginID, 0)); auditErr != nil {
		writeAuditFailure(writer, "audit failure; plugin request aborted")
		return
	}
	response, err := call()
	if err != nil {
		_ = h.recordAudit(request, "plugin.route_call", "plugin_route", target, "failure", pluginRouteAuditDetails(request.Method, pluginID, 0))
		writePluginHostError(writer, err)
		return
	}
	result := "success"
	if response.StatusCode >= http.StatusBadRequest {
		result = "failure"
	}
	auditErr := h.recordAudit(request, "plugin.route_call", "plugin_route", target, result, pluginRouteAuditDetails(request.Method, pluginID, response.StatusCode))
	if auditErr != nil && (request.Method == http.MethodGet || request.Method == http.MethodHead) {
		writeAuditFailure(writer, "audit log failure; credential reveal aborted")
		return
	}
	if response.Header == nil {
		response.Header = http.Header{}
	}
	response.Header.Set("Cache-Control", "no-store")
	h.writePluginHostResponse(writer, response, response.Body)
}
