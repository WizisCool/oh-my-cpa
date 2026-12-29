package updater

import (
	"debug/elf"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// CPADiscovery describes a locally discovered or explicitly configured native CPA process.
type CPADiscovery struct {
	Found   bool
	PID     int
	ExePath string
	WorkDir string
	Args    []string
	// Env is captured strictly in memory for direct process restarts and is never logged or persisted.
	Env         []string
	EnvCaptured bool
	// IsContainerListener is true when the listening PID on this host belongs to a
	// container mount namespace (e.g. a host-network Docker CPA container).
	IsContainerListener bool
	Supervision         SupervisionInfo
	Variant             string
	ConfigPath          string
	Reason              string
}

func isLoopbackOrLocalCPAURL(rawURL string) (int, bool) {
	_, port, isLocal := parseLocalCPAAddress(rawURL)
	return port, isLocal
}

func parseLocalCPAAddress(rawURL string) (host string, port int, isLocal bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Hostname() == "" {
		return "", 0, false
	}
	host = strings.ToLower(parsed.Hostname())
	if p := parsed.Port(); p != "" {
		parsedPort, convErr := strconv.Atoi(p)
		if convErr != nil || parsedPort <= 0 || parsedPort > 65535 {
			return "", 0, false
		}
		port = parsedPort
	} else if parsed.Scheme == "https" {
		port = 443
	} else if parsed.Scheme == "http" {
		port = 80
	} else {
		return "", 0, false
	}

	if host == "localhost" {
		return host, port, true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return "", 0, false
	}
	if ip.IsLoopback() || ip.IsUnspecified() {
		return host, port, true
	}
	addrs, err := net.InterfaceAddrs()
	if err == nil {
		for _, addr := range addrs {
			if ipNet, ok := addr.(*net.IPNet); ok && ipNet.IP.Equal(ip) {
				return host, port, true
			}
		}
	}
	return "", 0, false
}

// listenIPMatchesTarget reports whether a socket bound to listenIP accepts connections
// directed at targetHost (handling wildcard bindings and localhost/IPv4/IPv6 matching).
func listenIPMatchesTarget(targetHost string, listenIP net.IP) bool {
	if listenIP == nil || listenIP.IsUnspecified() {
		return true
	}
	target := strings.ToLower(strings.TrimSpace(targetHost))
	if target == "" || target == "localhost" {
		return listenIP.IsLoopback()
	}
	targetIP := net.ParseIP(target)
	if targetIP == nil {
		return false
	}
	if targetIP.IsUnspecified() {
		return true
	}
	return listenIP.Equal(targetIP)
}

func looksLikeCPABinary(exePath string) bool {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(exePath)))
	if base == "" {
		return false
	}
	for _, rejected := range []string{
		"docker-proxy", "com.docker.backend", "vpnkit", "nginx", "caddy",
		"haproxy", "envoy", "traefik", "ssh", "sshd", "apache2", "httpd",
	} {
		if base == rejected || base == rejected+".exe" {
			return false
		}
	}
	stem := strings.TrimSuffix(base, ".exe")
	return stem == "cli-proxy-api" || stem == "cliproxyapi" ||
		strings.Contains(stem, "cli-proxy-api") || strings.Contains(stem, "cliproxyapi")
}

func isDockerProxyBinary(exePath string) bool {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(exePath)))
	stem := strings.TrimSuffix(base, ".exe")
	switch stem {
	case "docker-proxy", "com.docker.backend", "vpnkit", "rootlesskit", "slirp4netns", "gvproxy", "lima-guestagent", "orbstack-helper":
		return true
	}
	return false
}

// detectCPAReleaseVariant determines whether a native CPA installation uses the default
// (plugin-enabled) archive or the static `_no-plugin` archive.
func detectCPAReleaseVariant(exePath, override string) string {
	switch strings.ToLower(strings.TrimSpace(override)) {
	case "default", "glibc", "plugin":
		return "default"
	case "no-plugin", "no_plugin", "static", "musl":
		return "no-plugin"
	}
	if runtime.GOOS == "freebsd" && runtime.GOARCH == "arm64" {
		return "no-plugin"
	}
	if runtime.GOOS == "linux" && strings.TrimSpace(exePath) != "" {
		if f, err := elf.Open(exePath); err == nil {
			hasInterp := false
			for _, prog := range f.Progs {
				if prog.Type == elf.PT_INTERP {
					hasInterp = true
					break
				}
			}
			_ = f.Close()
			if !hasInterp {
				return "no-plugin"
			}
		}
	}
	return "default"
}

// cpaReleaseAssetName builds the upstream router-for-me/CLIProxyAPI GitHub release
// archive filename and binary name for a target version and platform.
func cpaReleaseAssetName(versionTag, goos, goarch, variant string) (assetName, binaryName string, err error) {
	version := strings.TrimPrefix(strings.TrimSpace(versionTag), "v")
	if version == "" {
		return "", "", fmt.Errorf("empty CPA target version")
	}
	var assetArch string
	switch goarch {
	case "amd64":
		assetArch = "amd64"
	case "arm64":
		// Upstream CLIProxyAPI uses "aarch64" in release archive names.
		assetArch = "aarch64"
	default:
		return "", "", fmt.Errorf("unsupported CPA architecture %q", goarch)
	}
	var ext string
	switch goos {
	case "windows":
		ext = "zip"
		binaryName = "cli-proxy-api.exe"
	case "linux", "darwin", "freebsd":
		ext = "tar.gz"
		binaryName = "cli-proxy-api"
	default:
		return "", "", fmt.Errorf("unsupported CPA OS %q", goos)
	}
	suffix := ""
	if (goos == "linux" && variant == "no-plugin") || (goos == "freebsd" && assetArch == "aarch64") {
		suffix = "_no-plugin"
	}
	assetName = fmt.Sprintf("CLIProxyAPI_%s_%s_%s%s.%s", version, goos, assetArch, suffix, ext)
	return assetName, binaryName, nil
}

func extractCPAConfigPath(args []string, workDir string) string {
	absWorkDir := strings.TrimSpace(workDir)
	if absWorkDir != "" {
		if resolved, err := filepath.Abs(absWorkDir); err == nil {
			absWorkDir = resolved
		}
	}
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "-config" || arg == "--config" {
			if i+1 < len(args) {
				return resolveRelativePath(args[i+1], absWorkDir)
			}
		}
		if value, ok := strings.CutPrefix(arg, "-config="); ok {
			return resolveRelativePath(value, absWorkDir)
		}
		if value, ok := strings.CutPrefix(arg, "--config="); ok {
			return resolveRelativePath(value, absWorkDir)
		}
	}
	if absWorkDir != "" {
		candidate := filepath.Join(absWorkDir, "config.yaml")
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

func resolveRelativePath(target, workDir string) string {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return ""
	}
	if !filepath.IsAbs(trimmed) && strings.TrimSpace(workDir) != "" {
		trimmed = filepath.Join(workDir, trimmed)
	}
	if abs, err := filepath.Abs(trimmed); err == nil {
		return abs
	}
	return trimmed
}

// SplitArgString splits a simple command-line argument string supporting single and
// double quotes (used for optional OMCPA_CPA_ARGS overrides, including paths with spaces).
func SplitArgString(raw string) []string {
	var args []string
	var current strings.Builder
	var quote rune
	inToken := false
	for _, r := range raw {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				current.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
			inToken = true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if inToken {
				args = append(args, current.String())
				current.Reset()
				inToken = false
			}
		default:
			current.WriteRune(r)
			inToken = true
		}
	}
	if inToken {
		args = append(args, current.String())
	}
	return args
}
