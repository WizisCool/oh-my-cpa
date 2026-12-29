//go:build windows

package updater

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Microsoft/go-winio"
)

const defaultWindowsDockerPipe = `\\.\pipe\docker_engine`

func dialDockerEndpoint(ctx context.Context, endpoint string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	trimmed := strings.TrimSpace(endpoint)
	switch {
	case strings.HasPrefix(strings.ToLower(trimmed), "npipe://"):
		pipePath := strings.ReplaceAll(strings.TrimPrefix(trimmed, trimmed[:len("npipe://")]), "/", `\`)
		return winio.DialPipeContext(ctx, pipePath)
	case strings.HasPrefix(trimmed, `\\.\pipe\`) || strings.HasPrefix(trimmed, "//./pipe/"):
		pipePath := strings.ReplaceAll(trimmed, "/", `\`)
		return winio.DialPipeContext(ctx, pipePath)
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
		// Support AF_UNIX sockets on Windows (used by tests and WSL/custom setups).
		return dialer.DialContext(ctx, "unix", strings.TrimPrefix(trimmed, "unix://"))
	}
}

func defaultLocalDockerEndpoints() []string {
	if explicit := strings.TrimSpace(os.Getenv(ENV_SOCKET)); explicit != "" {
		return []string{explicit}
	}
	if host := strings.TrimSpace(os.Getenv("DOCKER_HOST")); host != "" {
		lower := strings.ToLower(host)
		if strings.HasPrefix(lower, "npipe://") || strings.HasPrefix(lower, "unix://") || strings.HasPrefix(lower, "tcp://") {
			return []string{host}
		}
	}
	return []string{defaultWindowsDockerPipe}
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
