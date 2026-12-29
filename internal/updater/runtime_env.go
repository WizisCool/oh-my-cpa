package updater

import (
	"os"
	"strings"
)

// IsContainerised reports whether the current process is running inside a Linux/OCI
// container (Docker, Podman, or Kubernetes) rather than natively on a host OS.
func IsContainerised() bool {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	if _, err := os.Stat("/run/.containerenv"); err == nil {
		return true
	}
	if strings.TrimSpace(os.Getenv("KUBERNETES_SERVICE_HOST")) != "" {
		return true
	}
	return false
}

// IsDevExecutable reports whether the current process is running from an ephemeral
// local development build (such as `pnpm dev` / Air's `tmp/air/main.exe` or `go run`'s
// `go-build` cache) rather than an installed release binary or container image binary.
func IsDevExecutable() bool {
	exePath, err := os.Executable()
	if err != nil {
		return false
	}
	return IsDevExecutablePath(exePath)
}

// IsDevExecutablePath reports whether exePath points to an ephemeral local dev build.
func IsDevExecutablePath(exePath string) bool {
	normalized := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(exePath), "\\", "/"))
	if normalized == "" {
		return false
	}
	// Air (`pnpm dev` / `pnpm dev:api`) compiles into `<repo>/tmp/air/main.exe`.
	if strings.Contains(normalized, "/tmp/air/") {
		return true
	}
	// `go run` compiles into `<temp>/go-build<digits>/b001/exe/<name>`.
	if strings.Contains(normalized, "/go-build") && strings.Contains(normalized, "/exe/") {
		return true
	}
	return false
}
