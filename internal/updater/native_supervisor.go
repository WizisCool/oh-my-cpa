package updater

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

// SupervisionMode defines how a native process should be restarted after replacing its binary.
const (
	SupervisionDirect     = "direct"
	SupervisionSupervisor = "supervisor"
	SupervisionCommand    = "command"
)

// SupervisionInfo describes how a native OMC or CPA process is managed.
type SupervisionInfo struct {
	Mode                string
	Kind                string
	ServiceName         string
	RestartCommand      string
	ExitCode            int
	CannotRestartReason string
}

func normalizeRestartMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "direct", "exec", "spawn":
		return SupervisionDirect
	case "supervisor", "service":
		return SupervisionSupervisor
	case "command":
		return SupervisionCommand
	default:
		return "auto"
	}
}

// resolveSupervision applies explicit operator overrides before falling back to
// OS-specific process supervision detection.
func resolveSupervision(pid int, isSelf bool, overrideMode, serviceName, restartCmd string) SupervisionInfo {
	serviceName = strings.TrimSpace(serviceName)
	restartCmd = strings.TrimSpace(restartCmd)
	if restartCmd != "" {
		return SupervisionInfo{
			Mode:           SupervisionCommand,
			Kind:           "custom",
			ServiceName:    serviceName,
			RestartCommand: restartCmd,
		}
	}
	mode := normalizeRestartMode(overrideMode)
	if mode == SupervisionDirect {
		return SupervisionInfo{Mode: SupervisionDirect}
	}
	if mode == SupervisionSupervisor {
		exitCode := 0
		if runtime.GOOS == "windows" {
			exitCode = 1
		}
		return SupervisionInfo{
			Mode:        SupervisionSupervisor,
			Kind:        "configured",
			ServiceName: serviceName,
			ExitCode:    exitCode,
		}
	}
	return detectOSSupervision(pid, isSelf, serviceName)
}

// runRestartCommand executes an operator-configured restart command (e.g.
// `systemctl restart oh-my-cpa` or `Restart-Service`). Only operator-supplied
// environment configuration may set this command; it is never accepted over HTTP.
func runRestartCommand(ctx context.Context, command string) error {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return fmt.Errorf("restart command is empty")
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd.exe", "/C", trimmed)
	} else {
		cmd = exec.CommandContext(ctx, "/bin/sh", "-c", trimmed)
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(output))
		if msg != "" {
			return fmt.Errorf("restart command failed: %w: %s", err, msg)
		}
		return fmt.Errorf("restart command failed: %w", err)
	}
	return nil
}
