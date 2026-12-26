package usage

import (
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

// UpstreamTransport is the allowlisted transport hop CPA observed when sending
// an attempt upstream. Empty means no safe target was observed (older gateway
// or rejected target), never "same as the configured credential base URL".
type UpstreamTransport string

const (
	UpstreamTransportHTTP           UpstreamTransport = "http"
	UpstreamTransportWebsocket      UpstreamTransport = "websocket"
	UpstreamTransportWebsocketRelay UpstreamTransport = "websocket_relay"
)

// CPA-sized bounds mirroring CLIProxyAPI's sdk/cliproxy/usage/upstream.go.
const (
	MaxUpstreamHostBytes     = 320
	MaxUpstreamMethodBytes   = 16
	MaxUpstreamPathBytes     = 1024
	MaxUpstreamOriginBytes   = len("https://") + MaxUpstreamHostBytes
	MaxUpstreamEndpointBytes = MaxUpstreamMethodBytes + 1 + MaxUpstreamPathBytes
)

// sensitiveUpstreamTarget mirrors CLIProxyAPI's secret-shape detector so OMC
// omits suspicious hosts or paths rather than truncating or keeping part of a
// credential.
var sensitiveUpstreamTarget = regexp.MustCompile(`(?i)[\x00-\x1f\x7f]|[a-z0-9_+\-]{80,}|` +
	`dca:|devin-session-token\$|` +
	`(?:^|[^a-z0-9])(?:sk-|xai-[a-z0-9_-]{16,}|ya29\.|AIza|gh[pousr]_|github_pat_|xox[baprs]-|eyJ[a-z0-9_-]+\.|1//|` +
	`(?:(?:api[_-]?)?keys?|(?:access[_-]?|refresh[_-]?)?token|password|secret|authorization|bearer|credentials?)(?:[/:= _-]|$))`)

// NormalizeUpstreamTransport keeps only CPA's allowlisted transport tokens.
// Unknown values stay empty rather than becoming free-text storage.
func NormalizeUpstreamTransport(value UpstreamTransport) UpstreamTransport {
	switch value {
	case UpstreamTransportHTTP, UpstreamTransportWebsocket, UpstreamTransportWebsocketRelay:
		return value
	default:
		return ""
	}
}

// NormalizeUpstreamOrigin validates and bounds an observed upstream origin
// (`http(s)://host[:port]` or `ws(s)://host[:port]`). Userinfo, paths, query
// strings, fragments, oversized hosts, and secret-shaped hosts are omitted or
// stripped so no sensitive material is persisted.
func NormalizeUpstreamOrigin(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || hasControlOrSpace(raw) {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Opaque != "" || parsed.User != nil {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	switch scheme {
	case "http", "https", "ws", "wss":
	default:
		return ""
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return ""
	}
	if parsed.RawPath != "" && parsed.RawPath != "/" {
		return ""
	}
	host := parsed.Host
	hostname := parsed.Hostname()
	if host == "" || len(host) > MaxUpstreamHostBytes || hostname == "" || !utf8.ValidString(host) {
		return ""
	}
	if strings.HasSuffix(host, ":") || strings.ContainsAny(host, "/@?#%\\ ") {
		return ""
	}
	if strings.HasPrefix(host, "[") {
		if net.ParseIP(hostname) == nil {
			return ""
		}
	} else if strings.Contains(hostname, ":") || strings.Count(host, ":") > 1 {
		return ""
	}
	if port := parsed.Port(); port != "" {
		number, portErr := strconv.Atoi(port)
		if portErr != nil || number < 1 || number > 65535 {
			return ""
		}
	}
	if isSensitiveUpstreamText(host) {
		return ""
	}
	origin := scheme + "://" + host
	if len(origin) > MaxUpstreamOriginBytes {
		return ""
	}
	return origin
}

// NormalizeUpstreamEndpoint validates and bounds an observed upstream endpoint
// (`METHOD /path` for HTTP/relay hops or `/path` for WebSocket handshakes).
// Query strings and fragments are stripped; oversized, malformed, or
// secret-shaped paths are omitted rather than truncated.
func NormalizeUpstreamEndpoint(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || hasControl(raw) {
		return ""
	}
	method, rawPath, hasSpace := strings.Cut(raw, " ")
	if !hasSpace {
		rawPath = method
		method = ""
	} else {
		if !isValidUpstreamMethod(method) {
			return ""
		}
		rawPath = strings.TrimSpace(rawPath)
	}
	if rawPath == "" || hasControlOrSpace(rawPath) {
		return ""
	}
	pathOnly, _, _ := strings.Cut(rawPath, "?")
	pathOnly, _, _ = strings.Cut(pathOnly, "#")
	if pathOnly == "" || !strings.HasPrefix(pathOnly, "/") || strings.HasPrefix(pathOnly, "//") {
		return ""
	}
	if len(pathOnly) > MaxUpstreamPathBytes {
		return ""
	}
	parsed, err := url.Parse(pathOnly)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" || parsed.User != nil || parsed.Opaque != "" {
		return ""
	}
	if len(parsed.Path) > MaxUpstreamPathBytes || len(parsed.RawPath) > MaxUpstreamPathBytes || !utf8.ValidString(parsed.Path) {
		return ""
	}
	if hasControl(parsed.Path) || strings.ContainsAny(parsed.Path, "?#%\\=;") || strings.Contains(parsed.Path, "://") {
		return ""
	}
	if isSensitiveUpstreamText(parsed.Path) {
		return ""
	}
	escaped := parsed.EscapedPath()
	if escaped == "" {
		escaped = "/"
	}
	if len(escaped) > MaxUpstreamPathBytes || escaped[0] != '/' || isSensitiveUpstreamText(escaped) {
		return ""
	}
	if method == "" {
		return escaped
	}
	endpoint := method + " " + escaped
	if len(endpoint) > MaxUpstreamEndpointBytes {
		return ""
	}
	return endpoint
}

func isValidUpstreamMethod(method string) bool {
	if method == "" || len(method) > MaxUpstreamMethodBytes {
		return false
	}
	for i := 0; i < len(method); i++ {
		c := method[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '-') {
			return false
		}
	}
	return !isSensitiveUpstreamText(method)
}

func isSensitiveUpstreamText(value string) bool {
	if value == "" {
		return false
	}
	return sensitiveUpstreamTarget.MatchString(value) || security.RedactText(value) != value
}

func hasControl(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f || unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func hasControlOrSpace(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f || unicode.IsControl(r) || unicode.IsSpace(r) {
			return true
		}
	}
	return false
}
