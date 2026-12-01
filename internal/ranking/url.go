package ranking

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	ErrInvalidServiceURL = errors.New("invalid ranking service URL")
	ErrRedirectBlocked   = errors.New("ranking service redirect blocked")
)

const (
	maxServiceURLLength = 512
	defaultHTTPTimeout  = 15 * time.Second
)

// ValidateAndNormalizeServiceURL enforces transport and host safety rules for
// the configured CPA Usage Ranking endpoint.
//
// Production public hosts must use HTTPS. Plaintext HTTP is allowed only for
// localhost, loopback, or private LAN addresses/hostnames (resolved and pinned
// at dial time). Link-local, metadata, unspecified, and multicast IPs, URL
// userinfo, queries, fragments, backslashes, and control characters are rejected.
func ValidateAndNormalizeServiceURL(raw string) (string, error) {
	if strings.IndexFunc(raw, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return "", fmt.Errorf("%w: URL contains control characters", ErrInvalidServiceURL)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultServiceURL, nil
	}
	if len(trimmed) > maxServiceURLLength {
		return "", fmt.Errorf("%w: URL is too long", ErrInvalidServiceURL)
	}
	if strings.ContainsAny(trimmed, " \\") {
		return "", fmt.Errorf("%w: URL contains whitespace or backslashes", ErrInvalidServiceURL)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return "", fmt.Errorf("%w: malformed URL", ErrInvalidServiceURL)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", fmt.Errorf("%w: only https and local/LAN http URLs are supported", ErrInvalidServiceURL)
	}
	if parsed.User != nil || parsed.Opaque != "" || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", fmt.Errorf("%w: userinfo, query parameters, and fragments are not allowed", ErrInvalidServiceURL)
	}
	host := parsed.Hostname()
	if host == "" {
		return "", fmt.Errorf("%w: host is required", ErrInvalidServiceURL)
	}
	if port := parsed.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("%w: invalid port", ErrInvalidServiceURL)
		}
	}
	if ip := parseHostIP(host); ip.IsValid() {
		if isBlockedIP(ip) {
			return "", fmt.Errorf("%w: target IP range is not allowed", ErrInvalidServiceURL)
		}
		if scheme == "http" && !ip.IsLoopback() && !ip.IsPrivate() {
			return "", fmt.Errorf("%w: public ranking endpoints must use HTTPS", ErrInvalidServiceURL)
		}
	}
	parsed.Scheme = scheme
	parsed.Host = strings.ToLower(parsed.Host)
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawPath = ""
	return parsed.String(), nil
}

// isDefaultAllowedReturnURL reports whether returnTo satisfies CPA Usage Ranking's default
// return-origin allowlist: loopback hosts (localhost, 127.0.0.1, ::1) or the service's own origin.
func isDefaultAllowedReturnURL(serviceURL, returnTo string) bool {
	u, ok := parseReturnURL(returnTo)
	if !ok {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	svc, ok := parseReturnURL(serviceURL)
	if !ok {
		return false
	}
	return normalizedOriginKey(u) == normalizedOriginKey(svc)
}

func parseReturnURL(raw string) (*url.URL, bool) {
	if raw == "" || strings.ContainsAny(raw, " \\") || strings.IndexFunc(raw, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return nil, false
	}
	u, err := url.Parse(raw)
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil, false
	}
	if port := u.Port(); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return nil, false
		}
	}
	if strings.HasPrefix(u.Host, "[") {
		if addr, err := netip.ParseAddr(u.Hostname()); err != nil || !addr.Is6() {
			return nil, false
		}
	} else if strings.ContainsRune(u.Hostname(), ':') {
		return nil, false
	}
	return u, true
}

func normalizedOriginKey(u *url.URL) string {
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	} else {
		n, _ := strconv.ParseUint(port, 10, 16)
		port = strconv.FormatUint(n, 10)
	}
	return u.Scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

func parseHostIP(host string) netip.Addr {
	clean := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if zone := strings.IndexByte(clean, '%'); zone >= 0 {
		clean = clean[:zone]
	}
	addr, err := netip.ParseAddr(clean)
	if err != nil {
		return netip.Addr{}
	}
	return addr.Unmap()
}

func isBlockedIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	return addr.IsUnspecified() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsInterfaceLocalMulticast()
}

// resolveAndValidateTarget ensures DNS targets for plaintext HTTP resolve solely
// to loopback/private addresses (returning pinned IPs) and rejects link-local/metadata
// targets on direct dials.
func resolveServiceTarget(ctx context.Context, target *url.URL, resolver *net.Resolver) ([]net.IPAddr, error) {
	if target == nil || target.Hostname() == "" {
		return nil, ErrInvalidServiceURL
	}
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	host := target.Hostname()
	if ip := parseHostIP(host); ip.IsValid() {
		if isBlockedIP(ip) {
			return nil, fmt.Errorf("%w: target IP range is not allowed", ErrInvalidServiceURL)
		}
		if target.Scheme == "http" && !ip.IsLoopback() && !ip.IsPrivate() {
			return nil, fmt.Errorf("%w: public ranking endpoints must use HTTPS", ErrInvalidServiceURL)
		}
		return nil, nil
	}
	if target.Scheme == "https" {
		return nil, nil
	}
	// Plaintext HTTP hostname (including localhost): resolve and require every
	// resolved IP to be loopback or RFC1918/ULA private (loopback-only for localhost),
	// then pin those exact IPs on the transport.
	isLocalhost := strings.EqualFold(strings.TrimSuffix(host, "."), "localhost")
	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addresses, err := resolver.LookupIPAddr(lookupCtx, host)
	if err != nil || len(addresses) == 0 {
		return nil, fmt.Errorf("%w: HTTP host did not resolve to a private address", ErrInvalidServiceURL)
	}
	for _, address := range addresses {
		addr, ok := netip.AddrFromSlice(address.IP)
		if !ok || isBlockedIP(addr) {
			return nil, fmt.Errorf("%w: public ranking endpoints must use HTTPS", ErrInvalidServiceURL)
		}
		if isLocalhost && !addr.IsLoopback() {
			return nil, fmt.Errorf("%w: localhost must resolve only to loopback addresses", ErrInvalidServiceURL)
		}
		if !addr.IsLoopback() && !addr.IsPrivate() {
			return nil, fmt.Errorf("%w: public ranking endpoints must use HTTPS", ErrInvalidServiceURL)
		}
	}
	return addresses, nil
}

func buildScopedHTTPClient(ctx context.Context, baseTransport http.RoundTripper, serviceURL string, allowSameOriginRedirects bool, timeout time.Duration) (*http.Client, error) {
	normalized, err := ValidateAndNormalizeServiceURL(serviceURL)
	if err != nil {
		return nil, err
	}
	target, err := url.Parse(normalized)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidServiceURL, err)
	}
	if timeout <= 0 {
		timeout = defaultHTTPTimeout
	}

	// Each client serves one operation and is then dropped, so it keeps no idle connections behind.
	var transport http.RoundTripper
	if baseTransport != nil {
		if concrete, ok := baseTransport.(*http.Transport); ok {
			cloned := concrete.Clone()
			cloned.DisableKeepAlives = true
			if err := applyTransportGuards(ctx, cloned, target); err != nil {
				return nil, err
			}
			transport = cloned
		} else {
			// Custom RoundTripper supplied by unit tests.
			transport = baseTransport
		}
	} else {
		cloned := http.DefaultTransport.(*http.Transport).Clone()
		cloned.DisableKeepAlives = true
		if err := applyTransportGuards(ctx, cloned, target); err != nil {
			return nil, err
		}
		transport = cloned
	}

	redirectPolicy := func(req *http.Request, via []*http.Request) error {
		if !allowSameOriginRedirects {
			return fmt.Errorf("%w: redirects are disabled on authenticated ranking endpoints", ErrRedirectBlocked)
		}
		if len(via) >= 3 {
			return fmt.Errorf("%w: too many redirects", ErrRedirectBlocked)
		}
		origin := via[0].URL
		if !strings.EqualFold(req.URL.Scheme, origin.Scheme) || !strings.EqualFold(req.URL.Host, origin.Host) {
			return fmt.Errorf("%w: cross-origin redirect refused", ErrRedirectBlocked)
		}
		return nil
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       timeout,
		CheckRedirect: redirectPolicy,
	}, nil
}

func applyTransportGuards(ctx context.Context, transport *http.Transport, target *url.URL) error {
	// Clear a custom TLS dial hook so direct HTTPS connections always traverse
	// the guarded DialContext below.
	transport.DialTLSContext = nil

	pinned, err := resolveServiceTarget(ctx, target, nil)
	if err != nil {
		return err
	}
	if len(pinned) > 0 {
		if proxy := transport.Proxy; proxy != nil {
			transport.Proxy = func(request *http.Request) (*url.URL, error) {
				selected, err := proxy(request)
				if err != nil {
					return nil, err
				}
				if selected != nil {
					return nil, fmt.Errorf("%w: HTTP hostnames require a direct connection; add the host to NO_PROXY or use HTTPS", ErrInvalidServiceURL)
				}
				return nil, nil
			}
		}
		baseDial := transport.DialContext
		if baseDial == nil {
			baseDial = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
		}
		transport.DialContext = func(dialCtx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			if !strings.EqualFold(host, target.Hostname()) {
				return nil, fmt.Errorf("%w: connection left configured host", ErrInvalidServiceURL)
			}
			var failures []error
			for _, candidate := range pinned {
				attemptCtx, cancel := context.WithTimeout(dialCtx, 5*time.Second)
				conn, err := baseDial(attemptCtx, network, net.JoinHostPort(candidate.String(), port))
				cancel()
				if err == nil {
					return conn, nil
				}
				failures = append(failures, err)
			}
			return nil, errors.Join(failures...)
		}
		return nil
	}

	// For direct dials (HTTPS hostnames or localhost), guard against DNS resolving
	// to cloud metadata or link-local addresses. When an operator explicitly configures
	// an outbound HTTP(S)/SOCKS proxy, DialContext connects to the proxy itself, and the
	// operator-trusted proxy owns egress destination resolution (matching OMC's outbound
	// proxy model in docs/dev/architecture.md).
	baseDial := transport.DialContext
	if baseDial == nil {
		baseDial = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	}
	transport.DialContext = func(dialCtx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		if ip := parseHostIP(host); ip.IsValid() {
			if isBlockedIP(ip) {
				return nil, fmt.Errorf("%w: blocked target IP", ErrInvalidServiceURL)
			}
			// Dial the address that passed the check, not a spelling (such as a trailing dot) the
			// dialer would send through name resolution.
			return baseDial(dialCtx, network, net.JoinHostPort(ip.String(), port))
		}
		addrs, err := net.DefaultResolver.LookupIPAddr(dialCtx, host)
		if err != nil || len(addrs) == 0 {
			return nil, err
		}
		var allowed []net.IPAddr
		for _, candidate := range addrs {
			if addr, ok := netip.AddrFromSlice(candidate.IP); ok && !isBlockedIP(addr) {
				allowed = append(allowed, candidate)
			}
		}
		if len(allowed) == 0 {
			return nil, fmt.Errorf("%w: target resolved only to blocked IP ranges", ErrInvalidServiceURL)
		}
		var failures []error
		for _, candidate := range allowed {
			attemptCtx, cancel := context.WithTimeout(dialCtx, 5*time.Second)
			conn, err := baseDial(attemptCtx, network, net.JoinHostPort(candidate.String(), port))
			cancel()
			if err == nil {
				return conn, nil
			}
			failures = append(failures, err)
		}
		return nil, errors.Join(failures...)
	}
	return nil
}
