package management

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Trusted installed pages use CPA's native management contract. This is a bounded
// exception to the ordinary facade's DTO projection: only this instance's fixed
// management trees and model directory are reachable.

const (
	// PluginResourcePrefix is where CPA serves the browser-navigable resources of plugins.
	PluginResourcePrefix = "/v0/resource/plugins/"
	// PluginRoutePrefix is where CPA serves the legacy management routes plugins register.
	PluginRoutePrefix   = "/v0/management/"
	PluginRouteV8Prefix = "/v8/management/"
	// PluginScopedRoutePrefix is CPA v8.1.29+'s isolated, owner- and generation-checked
	// dispatch tree for plugin-owned management routes (`/v8/management/plugin-routes/<id>/<subpath>`).
	PluginScopedRoutePrefix = "/v8/management/plugin-routes/"
	PluginModelsPath        = "/v1/models"

	// PluginHeaderGeneration asserts the expected per-process positive runtime generation
	// of the target plugin on scoped v8 plugin-route calls.
	PluginHeaderGeneration = "X-CPA-Plugin-Generation"
	// PluginHeaderSHA256 optionally asserts the 64-character lowercase hex SHA-256 digest
	// of the loaded plugin artifact on scoped v8 plugin-route calls.
	PluginHeaderSHA256 = "X-CPA-Plugin-SHA256"

	// PLUGIN_HOST_BODY_LIMIT bounds one plugin page request or response body.
	PLUGIN_HOST_BODY_LIMIT = 32 * 1024 * 1024

	maxPluginIDLen          = 128
	maxPluginSubpathLen     = 2048
	maxScopedPluginRouteLen = len(PluginScopedRoutePrefix) + maxPluginIDLen + maxPluginSubpathLen
)

var pluginIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// coreManagementSegments classify native v0 writes that may save CPA's config.
// Plugin namespaces share /plugins with core operations; their deeper routes are
// classified separately so an evaluation does not acquire the config write gate.
var coreManagementSegments = map[string]struct{}{
	"anthropic-auth-url": {}, "antigravity-auth-url": {}, "api-call": {}, "api-key-usage": {},
	"api-keys": {}, "auth-files": {}, "claude-api-key": {}, "codex-api-key": {},
	"codex-auth-url": {}, "config": {}, "config.yaml": {}, "debug": {}, "devin-auth-url": {},
	"error-logs-max-files": {}, "force-model-prefix": {}, "gemini-api-key": {},
	"get-auth-status": {}, "interactions-api-key": {}, "kimi-ai-auth-url": {},
	"kimi-auth-url": {}, "latest-version": {}, "logging-to-file": {}, "logs": {},
	"logs-max-total-size-mb": {}, "max-retry-credentials": {}, "max-retry-interval": {},
	"meta-api-key": {}, "meta-auth-url": {}, "model-definitions": {},
	"oauth-excluded-models": {}, "oauth-model-alias": {}, "oauth-request-scoped-errors": {},
	"oauth-session": {}, "openai-compatibility": {}, "plugin-store": {}, "plugins": {},
	"proxy-url": {}, "quota": {}, "quota-exceeded": {}, "request-error-logs": {},
	"request-log": {}, "request-log-by-id": {}, "request-retry": {}, "reset-quota": {},
	"routing": {}, "usage-queue": {}, "usage-statistics-enabled": {}, "vertex": {},
	"vertex-api-key": {}, "ws-auth": {}, "xai-api-key": {}, "xai-auth-url": {},
}

// reservedCoreV0Routes are CPA v8.1.29's exact core `(method, subpath)` endpoints
// under `/v0/management`. Scoped plugin routes and projected `management_routes`
// reserve these method/path pairs while permitting plugins to register unreserved
// methods on the same path (e.g., `POST /v0/management/logs`).
var reservedCoreV0Routes = map[string]map[string]struct{}{
	"/api-key-usage":                       {http.MethodGet: {}},
	"/api-keys":                            {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}, http.MethodDelete: {}},
	"/auth-files":                          {http.MethodGet: {}, http.MethodPost: {}, http.MethodDelete: {}},
	"/auth-files/download":                 {http.MethodGet: {}},
	"/auth-files/fields":                   {http.MethodPatch: {}},
	"/auth-files/models":                   {http.MethodGet: {}},
	"/auth-files/refresh":                  {http.MethodPost: {}},
	"/auth-files/status":                   {http.MethodPatch: {}},
	"/claude-api-key":                      {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}, http.MethodDelete: {}},
	"/codex-api-key":                       {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}, http.MethodDelete: {}},
	"/config":                              {http.MethodGet: {}},
	"/config.yaml":                         {http.MethodGet: {}, http.MethodPut: {}},
	"/debug":                               {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}},
	"/error-logs-max-files":                {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}},
	"/force-model-prefix":                  {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}},
	"/gemini-api-key":                      {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}, http.MethodDelete: {}},
	"/get-auth-status":                     {http.MethodGet: {}},
	"/interactions-api-key":                {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}, http.MethodDelete: {}},
	"/latest-version":                      {http.MethodGet: {}},
	"/logging-to-file":                     {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}},
	"/logs":                                {http.MethodGet: {}, http.MethodDelete: {}},
	"/logs-max-total-size-mb":              {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}},
	"/max-retry-credentials":               {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}},
	"/max-retry-interval":                  {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}},
	"/meta-api-key":                        {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}, http.MethodDelete: {}},
	"/oauth-callback":                      {http.MethodGet: {}, http.MethodPost: {}},
	"/oauth-excluded-models":               {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}, http.MethodDelete: {}},
	"/oauth-model-alias":                   {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}, http.MethodDelete: {}},
	"/oauth-request-scoped-errors":         {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}, http.MethodDelete: {}},
	"/oauth-session":                       {http.MethodDelete: {}},
	"/openai-compatibility":                {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}, http.MethodDelete: {}},
	"/plugin-store":                        {http.MethodGet: {}},
	"/plugins":                             {http.MethodGet: {}},
	"/proxy-url":                           {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}, http.MethodDelete: {}},
	"/quota-exceeded/switch-preview-model": {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}},
	"/quota-exceeded/switch-project":       {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}},
	"/quota/fetch":                         {http.MethodPost: {}},
	"/quota/providers":                     {http.MethodGet: {}},
	"/quota/reset":                         {http.MethodPost: {}},
	"/request-error-logs":                  {http.MethodGet: {}},
	"/request-log":                         {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}},
	"/request-retry":                       {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}},
	"/reset-quota":                         {http.MethodPost: {}},
	"/routing/strategy":                    {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}},
	"/usage-queue":                         {http.MethodGet: {}},
	"/usage-statistics-enabled":            {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}},
	"/vertex-api-key":                      {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}, http.MethodDelete: {}},
	"/vertex/import":                       {http.MethodPost: {}},
	"/ws-auth":                             {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}},
	"/xai-api-key":                         {http.MethodGet: {}, http.MethodPut: {}, http.MethodPatch: {}, http.MethodDelete: {}},
}

// ErrPluginHostPath marks a path that is not a plugin resource or a plugin route.
var ErrPluginHostPath = errors.New("not a plugin resource or plugin route path")

// PluginHostResponse is what a plugin answered, whatever its status.
type PluginHostResponse struct {
	StatusCode int
	Header     http.Header
	Body       []byte
}

// ScopedPluginRoute is a validated `/v8/management/plugin-routes/<id>/<subpath>` target.
type ScopedPluginRoute struct {
	PluginID   string
	Subpath    string
	RoutePath  string
	LegacyPath string
}

// ValidatePluginID reports whether id matches CPA's plugin identifier contract.
func ValidatePluginID(id string) bool {
	return pluginIDPattern.MatchString(id)
}

// IsValidPluginSHA256 reports whether digest is a 64-character lowercase hex SHA-256.
func IsValidPluginSHA256(digest string) bool {
	if len(digest) != 64 {
		return false
	}
	for i := 0; i < len(digest); i++ {
		ch := digest[i]
		if (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') {
			continue
		}
		return false
	}
	return true
}

// IsScopedPluginRouteMethodAllowed reports whether method is supported on CPA's scoped plugin routes.
func IsScopedPluginRouteMethodAllowed(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead:
		return true
	default:
		return false
	}
}

// IsCanonicalPluginRouteSubpath validates `<subpath>` (including its leading `/`) under
// CPA v8.1.29's canonical plugin management route rules.
func IsCanonicalPluginRouteSubpath(subpath string) bool {
	if len(subpath) <= 1 || len(subpath) > maxPluginSubpathLen || !strings.HasPrefix(subpath, "/") || strings.HasSuffix(subpath, "/") || !utf8.ValidString(subpath) {
		return false
	}
	if strings.Contains(subpath, "..") || strings.Contains(subpath, "//") {
		return false
	}
	for _, r := range subpath {
		if r <= 0x20 || r == 0x7f || unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
		switch r {
		case ':', '*', '%', '\\', ';', '?', '#':
			return false
		}
	}
	for _, segment := range strings.Split(subpath[1:], "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

// IsWireSafeScopedPluginSubpath reports whether subpath is canonical and serializes
// verbatim through Go's URL path encoder without percent-encoding (which CPA v8.1.29
// rejects in scoped `/v8/management/plugin-routes/<id>/<subpath>` raw paths).
func IsWireSafeScopedPluginSubpath(subpath string) bool {
	return IsCanonicalPluginRouteSubpath(subpath) && (&url.URL{Path: subpath}).EscapedPath() == subpath
}

// IsPluginAuthURLManagementPath reports whether fullPath matches CPA's reserved
// `/v0/management/<provider>-auth-url` pattern.
func IsPluginAuthURLManagementPath(fullPath string) bool {
	const suffix = "-auth-url"
	trimmed := strings.TrimSpace(fullPath)
	lower := strings.ToLower(trimmed)
	if !strings.HasPrefix(lower, PluginRoutePrefix) || !strings.HasSuffix(lower, suffix) {
		return false
	}
	provider := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(lower, PluginRoutePrefix), suffix))
	if provider == "" {
		return false
	}
	for _, r := range provider {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9':
		case r == '-':
		default:
			return false
		}
	}
	return true
}

func methodMatchesReserved(method string, allowed ...string) bool {
	if method == "" {
		return true
	}
	for _, candidate := range allowed {
		if method == candidate {
			return true
		}
	}
	return false
}

// IsReservedPluginManagementRoute reports whether `(method, fullPath)` collides with CPA's
// core `/v0/management/*` endpoints, outbound `api-call` bridge, or `<provider>-auth-url` routes.
// When method is empty, any core reserved path is treated conservatively as reserved.
func IsReservedPluginManagementRoute(method, fullPath string) bool {
	normalizedMethod := strings.ToUpper(strings.TrimSpace(method))
	trimmed := strings.TrimSpace(fullPath)
	lowerFull := strings.ToLower(trimmed)
	if !strings.HasPrefix(lowerFull, PluginRoutePrefix) {
		return true
	}
	subpath := "/" + strings.TrimPrefix(lowerFull, PluginRoutePrefix)
	if subpath == "/api-call" || strings.HasPrefix(subpath, "/api-call/") {
		return true
	}
	if IsPluginAuthURLManagementPath(lowerFull) {
		return true
	}
	if methods, exists := reservedCoreV0Routes[subpath]; exists {
		if normalizedMethod == "" {
			return true
		}
		if _, reserved := methods[normalizedMethod]; reserved {
			return true
		}
	}
	segments := strings.Split(strings.TrimPrefix(subpath, "/"), "/")
	switch len(segments) {
	case 2:
		switch segments[0] {
		case "request-error-logs", "request-log-by-id", "model-definitions":
			return segments[1] != "" && methodMatchesReserved(normalizedMethod, http.MethodGet)
		case "plugins":
			return segments[1] != "" && methodMatchesReserved(normalizedMethod, http.MethodDelete)
		}
	case 3:
		if segments[0] == "plugin-store" && segments[1] != "" && segments[2] == "install" {
			return methodMatchesReserved(normalizedMethod, http.MethodPost)
		}
		if segments[0] == "plugins" && segments[1] != "" {
			switch segments[2] {
			case "enabled":
				return methodMatchesReserved(normalizedMethod, http.MethodPatch)
			case "config":
				return methodMatchesReserved(normalizedMethod, http.MethodGet, http.MethodPut, http.MethodPatch)
			case "quota":
				return methodMatchesReserved(normalizedMethod, http.MethodGet, http.MethodPost, http.MethodDelete)
			}
		}
	case 4:
		if segments[0] == "plugins" && segments[1] == "store" && segments[2] != "" && segments[3] == "install" {
			return methodMatchesReserved(normalizedMethod, http.MethodPost)
		}
		if segments[0] == "plugins" && segments[1] != "" && segments[2] == "quota" && segments[3] == "reset" {
			return methodMatchesReserved(normalizedMethod, http.MethodPost)
		}
	}
	return false
}

func scopedPluginErrorResponse(status int, code, message string) *PluginHostResponse {
	encoded, _ := json.Marshal(map[string]string{
		"error":   code,
		"message": message,
	})
	return &PluginHostResponse{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json; charset=utf-8"}},
		Body:       encoded,
	}
}

// ParseScopedPluginRoute inspects a Plugin Host target and optional raw (undecoded) path.
// When isScoped is true, either a deterministic rejection response or a validated
// ScopedPluginRoute is returned; scoped paths never fall back to generic `/v8/management/*`.
func ParseScopedPluginRoute(method, decodedPath, rawPath string) (route ScopedPluginRoute, rejection *PluginHostResponse, isScoped bool) {
	const lowerRoot = "/v8/management/plugin-routes"
	lowerDecoded := strings.ToLower(decodedPath)
	lowerRaw := strings.ToLower(rawPath)
	if lowerDecoded != lowerRoot && !strings.HasPrefix(lowerDecoded, lowerRoot+"/") &&
		lowerRaw != lowerRoot && !strings.HasPrefix(lowerRaw, lowerRoot+"/") {
		return ScopedPluginRoute{}, nil, false
	}
	if !strings.HasPrefix(decodedPath, PluginScopedRoutePrefix) || len(decodedPath) > maxScopedPluginRouteLen {
		return ScopedPluginRoute{}, scopedPluginErrorResponse(http.StatusNotFound, "plugin_route_not_found", "plugin management route not found"), true
	}
	rest := strings.TrimPrefix(decodedPath, PluginScopedRoutePrefix)
	pluginID, subpathTail, hasSubpath := strings.Cut(rest, "/")
	if !hasSubpath {
		if pluginID == "" {
			return ScopedPluginRoute{}, scopedPluginErrorResponse(http.StatusNotFound, "plugin_route_not_found", "plugin management route not found"), true
		}
		if !ValidatePluginID(pluginID) {
			return ScopedPluginRoute{}, scopedPluginErrorResponse(http.StatusBadRequest, "invalid_plugin_id", "invalid plugin id"), true
		}
		return ScopedPluginRoute{}, scopedPluginErrorResponse(http.StatusNotFound, "plugin_route_not_found", "plugin management route not found"), true
	}
	if !ValidatePluginID(pluginID) {
		return ScopedPluginRoute{}, scopedPluginErrorResponse(http.StatusBadRequest, "invalid_plugin_id", "invalid plugin id"), true
	}
	subpath := "/" + subpathTail
	if !IsWireSafeScopedPluginSubpath(subpath) {
		return ScopedPluginRoute{}, scopedPluginErrorResponse(http.StatusBadRequest, "invalid_plugin_route_path", "invalid plugin management route path"), true
	}
	if rawPath != "" {
		expectedRawPrefix := PluginScopedRoutePrefix + pluginID
		if !strings.HasPrefix(rawPath, expectedRawPrefix+"/") {
			rawRest := strings.TrimPrefix(rawPath, PluginScopedRoutePrefix)
			rawID, _, hasRawSlash := strings.Cut(rawRest, "/")
			if hasRawSlash && rawID != pluginID {
				return ScopedPluginRoute{}, scopedPluginErrorResponse(http.StatusBadRequest, "invalid_plugin_id", "invalid plugin id"), true
			}
			return ScopedPluginRoute{}, scopedPluginErrorResponse(http.StatusBadRequest, "invalid_plugin_route_path", "invalid plugin management route path"), true
		}
		rawSubpath := rawPath[len(expectedRawPrefix):]
		if !IsWireSafeScopedPluginSubpath(rawSubpath) || rawSubpath != subpath {
			return ScopedPluginRoute{}, scopedPluginErrorResponse(http.StatusBadRequest, "invalid_plugin_route_path", "invalid plugin management route path"), true
		}
	}
	legacyPath := "/v0/management" + subpath
	if method != "" && !IsScopedPluginRouteMethodAllowed(method) {
		return ScopedPluginRoute{}, scopedPluginErrorResponse(http.StatusNotFound, "plugin_route_not_found", "plugin management route not found"), true
	}
	if IsReservedPluginManagementRoute(method, legacyPath) {
		return ScopedPluginRoute{}, scopedPluginErrorResponse(http.StatusNotFound, "plugin_route_not_found", "plugin management route not found"), true
	}
	return ScopedPluginRoute{
		PluginID:   pluginID,
		Subpath:    subpath,
		RoutePath:  PluginScopedRoutePrefix + pluginID + subpath,
		LegacyPath: legacyPath,
	}, nil, true
}

func headerValuesFold(header http.Header, name string) ([]string, bool) {
	if len(header) == 0 {
		return nil, false
	}
	canonical := http.CanonicalHeaderKey(name)
	var out []string
	present := false
	if values, ok := header[canonical]; ok {
		present = true
		out = append(out, values...)
	}
	for key, values := range header {
		if key != canonical && strings.EqualFold(key, name) {
			present = true
			out = append(out, values...)
		}
	}
	return out, present
}

func deleteHeaderFold(header http.Header, name string) {
	for key := range header {
		if strings.EqualFold(key, name) {
			delete(header, key)
		}
	}
}

// ValidateScopedPluginHeaders validates `X-CPA-Plugin-Generation` (required when requireGeneration
// is true) and optional `X-CPA-Plugin-SHA256` on a scoped plugin route call.
func ValidateScopedPluginHeaders(header http.Header, requireGeneration bool) (generation uint64, sha256Hex string, rejection *PluginHostResponse) {
	genValues, hasGen := headerValuesFold(header, PluginHeaderGeneration)
	if !hasGen || len(genValues) == 0 {
		if requireGeneration {
			return 0, "", scopedPluginErrorResponse(http.StatusBadRequest, "missing_plugin_generation", "X-CPA-Plugin-Generation header is required")
		}
	} else if len(genValues) > 1 {
		return 0, "", scopedPluginErrorResponse(http.StatusBadRequest, "invalid_plugin_generation", "duplicate X-CPA-Plugin-Generation header")
	} else {
		parsed, err := strconv.ParseUint(strings.TrimSpace(genValues[0]), 10, 64)
		if err != nil || parsed == 0 {
			return 0, "", scopedPluginErrorResponse(http.StatusBadRequest, "invalid_plugin_generation", "invalid X-CPA-Plugin-Generation header")
		}
		generation = parsed
	}

	shaValues, hasSHA := headerValuesFold(header, PluginHeaderSHA256)
	if len(shaValues) > 1 {
		return 0, "", scopedPluginErrorResponse(http.StatusBadRequest, "invalid_plugin_sha256", "duplicate X-CPA-Plugin-SHA256 header")
	}
	if hasSHA && len(shaValues) == 1 {
		normalized := strings.ToLower(strings.TrimSpace(shaValues[0]))
		if !IsValidPluginSHA256(normalized) {
			return 0, "", scopedPluginErrorResponse(http.StatusBadRequest, "invalid_plugin_sha256", "X-CPA-Plugin-SHA256 header must be a 64-character hex SHA-256 digest")
		}
		sha256Hex = normalized
	} else if hasSHA && len(shaValues) == 0 {
		return 0, "", scopedPluginErrorResponse(http.StatusBadRequest, "invalid_plugin_sha256", "X-CPA-Plugin-SHA256 header must be a 64-character hex SHA-256 digest")
	}
	return generation, sha256Hex, nil
}

func cleanPluginHostPath(raw string) (string, bool) {
	if raw == "" || len(raw) > 2048 || !strings.HasPrefix(raw, "/") || strings.ContainsAny(raw, "\\") || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", false
	}
	trimmed := strings.TrimRight(raw, "/")
	if trimmed == "" || path.Clean(trimmed) != trimmed {
		return "", false
	}
	return trimmed, true
}

// PluginResourcePath validates a plugin resource path and returns it with the id of
// the plugin that owns it.
func PluginResourcePath(raw string) (resourcePath, pluginID string, ok bool) {
	cleaned, ok := cleanPluginHostPath(raw)
	if !ok || !strings.HasPrefix(cleaned, PluginResourcePrefix) {
		return "", "", false
	}
	pluginID, rest, found := strings.Cut(strings.TrimPrefix(cleaned, PluginResourcePrefix), "/")
	if !found || pluginID == "" || rest == "" {
		return "", "", false
	}
	return cleaned, pluginID, true
}

// PluginRoutePath permits the native management trees and validated scoped plugin routes,
// but never CPA's arbitrary outbound api-call bridge or malformed/reserved scoped paths.
// The target cannot be chosen as a URL or another origin.
func PluginRoutePath(raw string) (string, bool) {
	if route, rejection, isScoped := ParseScopedPluginRoute("", raw, raw); isScoped {
		if rejection != nil {
			return "", false
		}
		return route.RoutePath, true
	}
	cleaned, ok := cleanPluginHostPath(raw)
	if !ok {
		return "", false
	}
	for _, prefix := range []string{PluginRoutePrefix, PluginRouteV8Prefix} {
		if !strings.HasPrefix(cleaned, prefix) {
			continue
		}
		relative := strings.ToLower(strings.TrimPrefix(cleaned, prefix))
		blocked := "api-call"
		if prefix == PluginRouteV8Prefix {
			blocked = "requests/api-call"
		}
		if relative == "" || relative == blocked || strings.HasPrefix(relative, blocked+"/") {
			return "", false
		}
		return cleaned, true
	}
	return "", false
}

// IsPluginHostNativeWrite identifies writes that must participate in the console's
// configuration serialization and backup contract, not just native config PUTs.
func IsPluginHostNativeWrite(method, routePath string) bool {
	if method == http.MethodGet || method == http.MethodHead {
		return false
	}
	if strings.HasPrefix(routePath, PluginRouteV8Prefix) {
		return true
	}
	parts := strings.Split(strings.ToLower(strings.TrimPrefix(routePath, PluginRoutePrefix)), "/")
	if parts[0] == "plugins" && len(parts) >= 3 {
		return parts[1] == "store" || parts[2] == "enabled" || parts[2] == "config" || parts[2] == "quota"
	}
	_, isNative := coreManagementSegments[parts[0]]
	return isNative
}

// PluginResource reads one plugin resource. It is sent without the management key.
func (c *Client) PluginResource(ctx context.Context, resourcePath, rawQuery string, header http.Header) (PluginHostResponse, error) {
	cleaned, _, ok := PluginResourcePath(resourcePath)
	if !ok {
		return PluginHostResponse{}, ErrPluginHostPath
	}
	return c.sendPluginHost(ctx, http.MethodGet, cleaned, rawQuery, header, nil, pluginHostResourceAuth)
}

// pluginHostManagementCredential reads a page's management credential with CPA's
// own precedence: a Bearer Authorization, else the raw Authorization value, else
// X-Management-Key. isExplicit is true when either header was sent, even empty.
func pluginHostManagementCredential(header http.Header) (credential string, isExplicit bool) {
	_, hasAuthorization := header["Authorization"]
	_, hasManagementKey := header["X-Management-Key"]
	credential = header.Get("Authorization")
	if scheme, token, found := strings.Cut(credential, " "); found && strings.EqualFold(scheme, "bearer") {
		credential = token
	}
	if credential == "" {
		credential = header.Get("X-Management-Key")
	}
	return credential, hasAuthorization || hasManagementKey
}

// refusedPluginHostCredential answers a wrong page credential in CPA's wire shape.
func refusedPluginHostCredential(credential string) PluginHostResponse {
	message := "invalid management key"
	if credential == "" {
		message = "missing management key"
	}
	return PluginHostResponse{
		StatusCode: http.StatusUnauthorized,
		Header:     http.Header{"Content-Type": {"application/json; charset=utf-8"}},
		Body:       []byte(`{"error":"` + message + `"}`),
	}
}

// VerifyPluginHostCredential validates an explicit page credential locally in constant time
// so mistyped credentials never consume CPA's per-IP failed-authentication budget.
func (c *Client) VerifyPluginHostCredential(header http.Header) *PluginHostResponse {
	if c == nil {
		return nil
	}
	if credential, isExplicit := pluginHostManagementCredential(header); isExplicit && subtle.ConstantTimeCompare([]byte(credential), []byte(c.management)) != 1 {
		refused := refusedPluginHostCredential(credential)
		return &refused
	}
	return nil
}

// PluginRoute judges an explicit page credential here and never sends it to CPA.
// CPA counts failed management authentications per client address and bans the
// address; every hosted page shares this process's address, so a key mistyped
// into a plugin's own prompt would otherwise lock the whole console out of CPA.
// A page that sends no credential acts with the session's stored key.
func (c *Client) PluginRoute(ctx context.Context, method, routePath, rawQuery string, header http.Header, body []byte) (PluginHostResponse, error) {
	if scoped, rejection, isScoped := ParseScopedPluginRoute(method, routePath, routePath); isScoped {
		if c == nil {
			return PluginHostResponse{}, errors.New("CPA client is not initialized")
		}
		if refused := c.VerifyPluginHostCredential(header); refused != nil {
			return *refused, nil
		}
		if rejection != nil {
			return *rejection, nil
		}
		return c.sendScopedPluginRoute(ctx, method, scoped, rawQuery, header, body)
	}
	cleaned, ok := PluginRoutePath(routePath)
	if !ok {
		return PluginHostResponse{}, ErrPluginHostPath
	}
	if c == nil {
		return PluginHostResponse{}, errors.New("CPA client is not initialized")
	}
	if refused := c.VerifyPluginHostCredential(header); refused != nil {
		return *refused, nil
	}
	if IsPluginHostNativeWrite(method, cleaned) {
		if _, err := c.keepStoredConfig(WithBackupReason(ctx, BackupReasonConfigChanges)); err != nil {
			return PluginHostResponse{}, err
		}
	}
	return c.sendPluginHost(ctx, method, cleaned, rawQuery, header, body, pluginHostManagementAuth)
}

func (c *Client) sendScopedPluginRoute(ctx context.Context, method string, scoped ScopedPluginRoute, rawQuery string, header http.Header, body []byte) (PluginHostResponse, error) {
	gen, sha, rejection := ValidateScopedPluginHeaders(header, true)
	if rejection != nil {
		return *rejection, nil
	}
	forwarded := header.Clone()
	if forwarded == nil {
		forwarded = http.Header{}
	}
	deleteHeaderFold(forwarded, PluginHeaderGeneration)
	deleteHeaderFold(forwarded, PluginHeaderSHA256)
	forwarded.Set(PluginHeaderGeneration, strconv.FormatUint(gen, 10))
	if sha != "" {
		forwarded.Set(PluginHeaderSHA256, sha)
	}
	if IsPluginHostNativeWrite(method, scoped.RoutePath) {
		if _, err := c.keepStoredConfig(WithBackupReason(ctx, BackupReasonConfigChanges)); err != nil {
			return PluginHostResponse{}, err
		}
	}
	return c.sendPluginHost(ctx, method, scoped.RoutePath, rawQuery, forwarded, body, pluginHostManagementAuth)
}

func hasV8PluginRuntimeIdentity(plugins []PluginItem) bool {
	for _, item := range plugins {
		if item.RuntimeGeneration != nil || item.ManagementRoutes != nil || item.Fused != nil {
			return true
		}
	}
	return false
}

func findPluginItemByID(plugins []PluginItem, id string) *PluginItem {
	for index := range plugins {
		if plugins[index].ID == id {
			return &plugins[index]
		}
	}
	return nil
}

func findPluginRouteOwner(plugins []PluginItem, method, legacyPath string) *PluginItem {
	upper := strings.ToUpper(strings.TrimSpace(method))
	for index := range plugins {
		routes := plugins[index].ManagementRoutes
		if routes == nil {
			continue
		}
		for _, route := range *routes {
			routeMethod := strings.ToUpper(strings.TrimSpace(route.Method))
			if strings.TrimSpace(route.Path) != legacyPath {
				continue
			}
			if routeMethod == upper {
				return &plugins[index]
			}
		}
	}
	return nil
}

func unresolvedPluginAssertionRejection(callerGen uint64, callerSHA string) *PluginHostResponse {
	if callerGen != 0 {
		return scopedPluginErrorResponse(http.StatusConflict, "plugin_generation_mismatch", "plugin runtime generation cannot be verified")
	}
	if callerSHA != "" {
		return scopedPluginErrorResponse(http.StatusConflict, "plugin_artifact_mismatch", "plugin artifact SHA-256 cannot be verified")
	}
	return scopedPluginErrorResponse(http.StatusNotFound, "plugin_route_not_found", "plugin management route not found")
}

// HasExplicitScopedPluginAssertion reports whether the request supplies an explicit
// X-CPA-Plugin-Generation or X-CPA-Plugin-SHA256 assertion header (even if empty or malformed).
func HasExplicitScopedPluginAssertion(header http.Header) bool {
	if len(header) == 0 {
		return false
	}
	if _, hasGen := headerValuesFold(header, PluginHeaderGeneration); hasGen {
		return true
	}
	_, hasSHA := headerValuesFold(header, PluginHeaderSHA256)
	return hasSHA
}

// ResolvePluginScopedRoute upgrades a plugin-owned `/v0/management/<subpath>` call to
// CPA v8.1.29+'s `/v8/management/plugin-routes/<id>/<subpath>` contract when the gateway
// advertises v8 runtime identity, resolving `runtime_generation` and `artifact_sha256`
// from the plugin's v8 entry while preserving any explicit caller assertion headers.
//
// Legacy `/v0/management/...` passthrough (`upgraded == false`, `rejection == nil`) is
// permitted only when no explicit `X-CPA-Plugin-Generation`/`X-CPA-Plugin-SHA256`
// assertion is supplied AND either:
//   - the route is a reserved core `/v0/management/*` route or uses a non-scoped method,
//   - the gateway lacks v8 runtime identity (`404`/`405`/`501` or absent identity fields),
//   - the subpath is not wire-safe for scoped dispatch, or
//   - on a v8 gateway, the call is completely unattributed (no owner hint, no declared
//     route owner, no `/plugins/<id>` path hint, and no leading segment matching a listed
//     plugin ID), which preserves unenumerated legacy `/v0/management/*` endpoints.
//
// Once a request carries explicit assertion headers (including on reserved or non-wire-safe
// legacy paths) or attributes a wire-safe call to a plugin on a v8 gateway, any missing
// target, fused state, missing/stale generation, artifact mismatch, or transient `5xx`
// plugin-list error fails closed.
func (c *Client) ResolvePluginScopedRoute(
	ctx context.Context,
	expectedPluginID string,
	method string,
	legacyRoutePath string,
	header http.Header,
) (resolved ScopedPluginRoute, resolvedHeader http.Header, upgraded bool, rejection *PluginHostResponse, err error) {
	if c == nil {
		return ScopedPluginRoute{}, nil, false, nil, errors.New("CPA client is not initialized")
	}
	if !strings.HasPrefix(legacyRoutePath, PluginRoutePrefix) {
		return ScopedPluginRoute{}, nil, false, nil, nil
	}
	subpath := "/" + strings.TrimPrefix(legacyRoutePath, PluginRoutePrefix)
	if !IsScopedPluginRouteMethodAllowed(method) || IsReservedPluginManagementRoute(method, legacyRoutePath) {
		if HasExplicitScopedPluginAssertion(header) {
			if refused := c.VerifyPluginHostCredential(header); refused != nil {
				return ScopedPluginRoute{}, nil, false, refused, nil
			}
			return ScopedPluginRoute{}, nil, false, scopedPluginErrorResponse(http.StatusBadRequest, "invalid_plugin_route_path", "invalid plugin management route path"), nil
		}
		return ScopedPluginRoute{}, nil, false, nil, nil
	}
	if refused := c.VerifyPluginHostCredential(header); refused != nil {
		return ScopedPluginRoute{}, nil, false, refused, nil
	}
	expectedPluginID = strings.TrimSpace(expectedPluginID)
	if expectedPluginID != "" && !ValidatePluginID(expectedPluginID) {
		return ScopedPluginRoute{}, nil, false, scopedPluginErrorResponse(http.StatusBadRequest, "invalid_plugin_id", "invalid plugin id"), nil
	}
	callerGen, callerSHA, hdrRejection := ValidateScopedPluginHeaders(header, false)
	if hdrRejection != nil {
		return ScopedPluginRoute{}, nil, false, hdrRejection, nil
	}
	hasCallerAssertion := callerGen != 0 || callerSHA != ""
	if !IsWireSafeScopedPluginSubpath(subpath) {
		if hasCallerAssertion {
			return ScopedPluginRoute{}, nil, false, scopedPluginErrorResponse(http.StatusBadRequest, "invalid_plugin_route_path", "invalid plugin management route path"), nil
		}
		return ScopedPluginRoute{}, nil, false, nil, nil
	}

	list, err := c.PluginList(ctx)
	if err != nil {
		if IsMissingCapability(err) {
			if hasCallerAssertion {
				return ScopedPluginRoute{}, nil, false, unresolvedPluginAssertionRejection(callerGen, callerSHA), nil
			}
			return ScopedPluginRoute{}, nil, false, nil, nil
		}
		return ScopedPluginRoute{}, nil, false, nil, err
	}
	if !hasV8PluginRuntimeIdentity(list.Plugins) {
		if hasCallerAssertion {
			return ScopedPluginRoute{}, nil, false, unresolvedPluginAssertionRejection(callerGen, callerSHA), nil
		}
		return ScopedPluginRoute{}, nil, false, nil, nil
	}

	routeOwner := findPluginRouteOwner(list.Plugins, method, legacyRoutePath)
	var pathPluginID string
	if strings.HasPrefix(subpath, "/plugins/") {
		candidate, rest, hasMore := strings.Cut(strings.TrimPrefix(subpath, "/plugins/"), "/")
		if hasMore && rest != "" && ValidatePluginID(candidate) {
			pathPluginID = candidate
		}
	}

	targetID := expectedPluginID
	if targetID == "" {
		switch {
		case routeOwner != nil:
			targetID = routeOwner.ID
		case pathPluginID != "":
			targetID = pathPluginID
		default:
			firstSeg, _, _ := strings.Cut(subpath[1:], "/")
			if ValidatePluginID(firstSeg) && findPluginItemByID(list.Plugins, firstSeg) != nil {
				targetID = firstSeg
			}
		}
	}
	if targetID == "" {
		if hasCallerAssertion {
			return ScopedPluginRoute{}, nil, false, unresolvedPluginAssertionRejection(callerGen, callerSHA), nil
		}
		return ScopedPluginRoute{}, nil, false, nil, nil
	}
	if routeOwner != nil && routeOwner.ID != targetID {
		return ScopedPluginRoute{}, nil, false, scopedPluginErrorResponse(http.StatusConflict, "plugin_route_owner_mismatch", "plugin management route belongs to another plugin"), nil
	}

	targetPlugin := findPluginItemByID(list.Plugins, targetID)
	if targetPlugin == nil {
		if hasCallerAssertion {
			return ScopedPluginRoute{}, nil, false, unresolvedPluginAssertionRejection(callerGen, callerSHA), nil
		}
		return ScopedPluginRoute{}, nil, false, scopedPluginErrorResponse(http.StatusNotFound, "plugin_route_not_found", "plugin management route not found"), nil
	}
	if targetPlugin.Fused != nil && *targetPlugin.Fused {
		return ScopedPluginRoute{}, nil, false, scopedPluginErrorResponse(http.StatusConflict, "plugin_fused", "plugin is fused"), nil
	}
	if !targetPlugin.Registered || !targetPlugin.EffectiveEnabled {
		return ScopedPluginRoute{}, nil, false, scopedPluginErrorResponse(http.StatusNotFound, "plugin_route_not_found", "plugin management route not found"), nil
	}
	if targetPlugin.RuntimeGeneration == nil || *targetPlugin.RuntimeGeneration == 0 {
		if hasCallerAssertion {
			return ScopedPluginRoute{}, nil, false, unresolvedPluginAssertionRejection(callerGen, callerSHA), nil
		}
		return ScopedPluginRoute{}, nil, false, scopedPluginErrorResponse(http.StatusConflict, "plugin_generation_mismatch", "plugin runtime generation is unavailable"), nil
	}

	activeGen := uint64(*targetPlugin.RuntimeGeneration)
	if callerGen != 0 && callerGen != activeGen {
		return ScopedPluginRoute{}, nil, false, scopedPluginErrorResponse(http.StatusConflict, "plugin_generation_mismatch", "plugin runtime generation mismatch"), nil
	}
	activeSHA := strings.ToLower(strings.TrimSpace(targetPlugin.ArtifactSHA256))
	if !IsValidPluginSHA256(activeSHA) {
		activeSHA = ""
	}
	if callerSHA != "" && (activeSHA == "" || callerSHA != activeSHA) {
		return ScopedPluginRoute{}, nil, false, scopedPluginErrorResponse(http.StatusConflict, "plugin_artifact_mismatch", "plugin artifact SHA-256 mismatch"), nil
	}

	resolvedHeader = header.Clone()
	if resolvedHeader == nil {
		resolvedHeader = http.Header{}
	}
	deleteHeaderFold(resolvedHeader, PluginHeaderGeneration)
	deleteHeaderFold(resolvedHeader, PluginHeaderSHA256)
	effectiveGen := activeGen
	if callerGen != 0 {
		effectiveGen = callerGen
	}
	resolvedHeader.Set(PluginHeaderGeneration, strconv.FormatUint(effectiveGen, 10))
	effectiveSHA := activeSHA
	if callerSHA != "" {
		effectiveSHA = callerSHA
	}
	if effectiveSHA != "" {
		resolvedHeader.Set(PluginHeaderSHA256, effectiveSHA)
	}
	return ScopedPluginRoute{
		PluginID:   targetID,
		Subpath:    subpath,
		RoutePath:  PluginScopedRoutePrefix + targetID + subpath,
		LegacyPath: legacyRoutePath,
	}, resolvedHeader, true, nil, nil
}

// InvokePluginRoute invokes a plugin-owned management route for pluginID, preferring
// CPA v8.1.29+'s scoped `/v8/management/plugin-routes/<id>/<subpath>` endpoint with
// `runtime_generation` and `artifact_sha256` resolved from the plugin's v8 entry, and
// falling back to `/v0/management<subpath>` only on older pre-v8.1.29 gateways.
func (c *Client) InvokePluginRoute(ctx context.Context, pluginID, method, subpath, rawQuery string, header http.Header, body []byte) (PluginHostResponse, error) {
	if c == nil {
		return PluginHostResponse{}, errors.New("CPA client is not initialized")
	}
	pluginID = strings.TrimSpace(pluginID)
	if !ValidatePluginID(pluginID) {
		return *scopedPluginErrorResponse(http.StatusBadRequest, "invalid_plugin_id", "invalid plugin id"), nil
	}
	subpath = strings.TrimSpace(subpath)
	if strings.HasPrefix(subpath, PluginRoutePrefix) {
		subpath = "/" + strings.TrimPrefix(subpath, PluginRoutePrefix)
	}
	if !IsCanonicalPluginRouteSubpath(subpath) {
		return *scopedPluginErrorResponse(http.StatusBadRequest, "invalid_plugin_route_path", "invalid plugin management route path"), nil
	}
	legacyPath := "/v0/management" + subpath
	if !IsScopedPluginRouteMethodAllowed(method) || IsReservedPluginManagementRoute(method, legacyPath) {
		return *scopedPluginErrorResponse(http.StatusNotFound, "plugin_route_not_found", "plugin management route not found"), nil
	}
	scoped, resolvedHeader, upgraded, rejection, err := c.ResolvePluginScopedRoute(ctx, pluginID, method, legacyPath, header)
	if err != nil {
		return PluginHostResponse{}, err
	}
	if rejection != nil {
		return *rejection, nil
	}
	if upgraded {
		return c.sendScopedPluginRoute(ctx, method, scoped, rawQuery, resolvedHeader, body)
	}
	return c.PluginRoute(ctx, method, legacyPath, rawQuery, header, body)
}

// PluginModels exposes only the fixed directory read, using the caller's gateway
// credential. A management key must never be substituted for a missing client key.
func (c *Client) PluginModels(ctx context.Context, rawQuery string, header http.Header) (PluginHostResponse, error) {
	return c.sendPluginHost(ctx, http.MethodGet, PluginModelsPath, rawQuery, header, nil, pluginHostGatewayAuth)
}

type pluginHostAuth uint8

const (
	pluginHostResourceAuth pluginHostAuth = iota
	pluginHostManagementAuth
	pluginHostGatewayAuth
)

func (c *Client) sendPluginHost(ctx context.Context, method, cleanedPath, rawQuery string, header http.Header, body []byte, authentication pluginHostAuth) (PluginHostResponse, error) {
	if c == nil {
		return PluginHostResponse{}, errors.New("CPA client is not initialized")
	}
	if err := c.requireManagementV8(ctx); err != nil {
		return PluginHostResponse{}, err
	}
	target := c.baseURL + (&url.URL{Path: cleanedPath, RawQuery: rawQuery}).String()
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return PluginHostResponse{}, fmt.Errorf("create CPA request: %w", err)
	}
	for _, name := range []string{"Accept", "Accept-Language", "Content-Type", "If-None-Match", "If-Modified-Since"} {
		for _, value := range header.Values(name) {
			request.Header.Add(name, value)
		}
	}
	switch authentication {
	case pluginHostManagementAuth:
		// Always the stored key: a page's own header is judged in PluginRoute and
		// must not reach CPA's failed-attempt counter.
		request.Header.Set("Authorization", "Bearer "+c.management)
		if strings.HasPrefix(cleanedPath, PluginScopedRoutePrefix) {
			for _, name := range []string{PluginHeaderGeneration, PluginHeaderSHA256} {
				values, _ := headerValuesFold(header, name)
				for _, value := range values {
					request.Header.Add(name, value)
				}
			}
		}
	case pluginHostGatewayAuth:
		if values, exists := header["Authorization"]; exists {
			request.Header["Authorization"] = append([]string(nil), values...)
		}
	}
	// The client never follows a redirect, so one a plugin issues is passed on as its
	// answer to the browser rather than somewhere this process goes.
	response, err := c.httpClient.Do(request)
	if authentication == pluginHostManagementAuth && method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions {
		// Plugin management mutations can create, remove, or modify credentials on CPA.
		c.invalidateAuthFilesCache()
	}
	if err != nil {
		return PluginHostResponse{}, fmt.Errorf("CPA request failed: %w", err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, PLUGIN_HOST_BODY_LIMIT+1))
	if err != nil {
		return PluginHostResponse{}, fmt.Errorf("read CPA response: %w", err)
	}
	if len(data) > PLUGIN_HOST_BODY_LIMIT {
		return PluginHostResponse{}, fmt.Errorf("CPA response exceeds %d bytes", PLUGIN_HOST_BODY_LIMIT)
	}
	return PluginHostResponse{StatusCode: response.StatusCode, Header: response.Header.Clone(), Body: data}, nil
}
