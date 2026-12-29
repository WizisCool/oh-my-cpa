//go:build darwin

package updater

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func detectOSSupervision(pid int, isSelf bool, configuredService string) SupervisionInfo {
	if isSelf {
		pid = os.Getpid()
	}
	if configuredService != "" {
		return SupervisionInfo{
			Mode:        SupervisionCommand,
			Kind:        "launchd",
			ServiceName: configuredService,
		}
	}
	if isSelf {
		xpc := strings.TrimSpace(os.Getenv("XPC_SERVICE_NAME"))
		// Terminal/GUI launches set XPC_SERVICE_NAME to "0" or a com.apple.Terminal /
		// application label rather than a launchd daemon/agent label.
		if xpc != "" && xpc != "0" && !strings.HasPrefix(xpc, "application.") && !strings.HasPrefix(xpc, "com.apple.Terminal") && !strings.HasPrefix(xpc, "com.googlecode.iterm2") {
			return SupervisionInfo{Mode: SupervisionSupervisor, Kind: "launchd", ServiceName: xpc, ExitCode: 0}
		}
	}
	if parentName := darwinParentComm(pid); parentName == "supervisord" || parentName == "pm2" {
		exitCode := 0
		if parentName == "supervisord" {
			exitCode = 75
		}
		return SupervisionInfo{Mode: SupervisionSupervisor, Kind: parentName, ExitCode: exitCode}
	}
	return SupervisionInfo{Mode: SupervisionDirect}
}

func darwinParentComm(pid int) string {
	if pid <= 0 {
		return ""
	}
	out, err := exec.Command("/bin/ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	ppid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || ppid <= 1 {
		return ""
	}
	comm, err := exec.Command("/bin/ps", "-o", "comm=", "-p", strconv.Itoa(ppid)).Output()
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.TrimSpace(string(comm)), "/")
	return strings.ToLower(parts[len(parts)-1])
}

func restartOSService(ctx context.Context, info SupervisionInfo) error {
	return restartOSServiceWithEnv(ctx, info, nil)
}

func restartOSServiceWithEnv(ctx context.Context, info SupervisionInfo, env []string) error {
	if info.RestartCommand != "" {
		return runRestartCommandWithEnv(ctx, info.RestartCommand, env)
	}
	if info.ServiceName == "" {
		return fmt.Errorf("launchd service label is required")
	}
	uid := os.Getuid()
	targets := []string{
		fmt.Sprintf("gui/%d/%s", uid, info.ServiceName),
		fmt.Sprintf("user/%d/%s", uid, info.ServiceName),
		fmt.Sprintf("system/%s", info.ServiceName),
	}
	var lastErr error
	for _, target := range targets {
		out, err := exec.CommandContext(ctx, "/bin/launchctl", "kickstart", "-k", target).CombinedOutput()
		if err == nil {
			return nil
		}
		lastErr = fmt.Errorf("launchctl kickstart %s: %w (%s)", target, err, strings.TrimSpace(string(out)))
	}
	return lastErr
}

func terminateHungExecutable(ctx context.Context, exePath string, ignorePID int) {
	out, err := exec.CommandContext(ctx, "/bin/ps", "-ax", "-o", "pid=,comm=").Output()
	if err != nil {
		return
	}
	selfPID := os.Getpid()
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		pid, convErr := strconv.Atoi(fields[0])
		if convErr != nil || pid <= 1 || pid == selfPID || pid == ignorePID {
			continue
		}
		if sameExecutablePath(strings.Join(fields[1:], " "), exePath) {
			stopCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			_ = terminateProcess(stopCtx, pid, 5*time.Second)
			cancel()
		}
	}
}
