//go:build !windows

package updater

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func dialDockerEndpoint(ctx context.Context, endpoint string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	trimmed := strings.TrimSpace(endpoint)
	switch {
	case strings.HasPrefix(trimmed, "unix://"):
		return dialer.DialContext(ctx, "unix", strings.TrimPrefix(trimmed, "unix://"))
	case strings.HasPrefix(trimmed, "tcp://"):
		parsed, err := url.Parse(trimmed)
		if err != nil || parsed.Host == "" {
			return nil, fmt.Errorf("invalid Docker TCP endpoint %q", trimmed)
		}
		if !isLoopbackHost(parsed.Hostname()) {
			return nil, fmt.Errorf("refusing non-loopback unencrypted Docker endpoint %q", trimmed)
		}
		return dialer.DialContext(ctx, "tcp", parsed.Host)
	default:
		return dialer.DialContext(ctx, "unix", trimmed)
	}
}

func defaultLocalDockerEndpoints() []string {
	if explicit := strings.TrimSpace(os.Getenv(ENV_SOCKET)); explicit != "" {
		return []string{explicit}
	}
	if host := strings.TrimSpace(os.Getenv("DOCKER_HOST")); host != "" {
		if strings.HasPrefix(host, "unix://") || strings.HasPrefix(host, "tcp://") {
			return []string{host}
		}
	}
	seen := make(map[string]bool)
	candidates := make([]string, 0, 6)
	addExisting := func(path string) {
		if path == "" || seen[path] {
			return
		}
		seen[path] = true
		if _, err := os.Stat(path); err == nil {
			candidates = append(candidates, path)
		}
	}
	addExisting(DEFAULT_SOCKET_PATH)
	if runtimeDir := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); runtimeDir != "" {
		addExisting(filepath.Join(runtimeDir, "docker.sock"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		addExisting(filepath.Join(home, ".docker", "run", "docker.sock"))
		addExisting(filepath.Join(home, ".orbstack", "run", "docker.sock"))
		addExisting(filepath.Join(home, ".colima", "default", "docker.sock"))
		addExisting(filepath.Join(home, ".rd", "docker.sock"))
	}
	return candidates
}

func isLoopbackHost(host string) bool {
	lower := strings.ToLower(strings.TrimSpace(host))
	if lower == "localhost" {
		return true
	}
	ip := net.ParseIP(lower)
	return ip != nil && ip.IsLoopback()
}

// ConnectLocalEngine connects to the local host's Docker Engine API when accessible
// to the current user (used only by non-containerised host deployments such as native
// installs and `pnpm dev` to manage a local Docker CPA container).
func ConnectLocalEngine(ctx context.Context) (*Engine, error) {
	endpoints := defaultLocalDockerEndpoints()
	if len(endpoints) == 0 {
		return nil, os.ErrNotExist
	}
	var firstErr error
	var permErr error
	for _, endpoint := range endpoints {
		engine, err := NewEngine(ctx, endpoint)
		if err == nil {
			return engine, nil
		}
		if errors.Is(err, os.ErrPermission) && permErr == nil {
			permErr = err
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	if permErr != nil {
		return nil, permErr
	}
	return nil, firstErr
}
