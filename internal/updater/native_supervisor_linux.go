//go:build linux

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
		return inspectConfiguredSystemdUnit(configuredService, isSelf)
	}
	if unit, isUser := systemdOwnedUnitForPID(pid); unit != "" {
		return inspectSystemdUnit(unit, isSelf, isUser)
	}
	if isSelf && strings.TrimSpace(os.Getenv("SUPERVISOR_ENABLED")) != "" {
		// supervisord defaults to autorestart=unexpected with exitcodes=0, so exit
		// with a non-zero status to trigger a restart.
		return SupervisionInfo{Mode: SupervisionSupervisor, Kind: "supervisord", ExitCode: 75}
	}
	if parentName := linuxParentComm(pid); isKnownUnixSupervisor(parentName) {
		exitCode := 0
		if parentName == "supervisord" {
			exitCode = 75
		}
		return SupervisionInfo{Mode: SupervisionSupervisor, Kind: parentName, ExitCode: exitCode}
	}
	return SupervisionInfo{Mode: SupervisionDirect}
}

func inspectConfiguredSystemdUnit(unit string, isSelf bool) SupervisionInfo {
	if systemdUnitExists(unit, false) {
		return inspectSystemdUnit(unit, isSelf, false)
	}
	if systemdUnitExists(unit, true) {
		return inspectSystemdUnit(unit, isSelf, true)
	}
	return inspectSystemdUnit(unit, isSelf, false)
}

func systemdUnitExists(unit string, isUser bool) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	args := []string{"show", "-p", "LoadState", "--value", unit}
	if isUser {
		args = append([]string{"--user"}, args...)
	}
	out, err := exec.CommandContext(ctx, "systemctl", args...).Output()
	if err != nil {
		return false
	}
	state := strings.TrimSpace(string(out))
	return state != "" && state != "not-found"
}

// systemdOwnedUnitForPID returns the systemd .service unit ONLY when pid is the
// unit's own MainPID. Processes launched from an interactive shell, SSH session, or
// parent daemon inherit that daemon's cgroup .service path and INVOCATION_ID, so
// matching the cgroup string alone would misidentify an unrelated service (e.g.
// sshd.service) as the target's supervisor.
func systemdOwnedUnitForPID(pid int) (unit string, isUser bool) {
	if pid <= 0 {
		return "", false
	}
	candidate := systemdCgroupServiceForPID(pid)
	if candidate == "" {
		return "", false
	}
	if querySystemdMainPID(candidate, false) == pid {
		return candidate, false
	}
	if querySystemdMainPID(candidate, true) == pid {
		return candidate, true
	}
	return "", false
}

func systemdCgroupServiceForPID(pid int) string {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), ":", 3)
		if len(parts) != 3 {
			continue
		}
		segments := strings.Split(parts[2], "/")
		for i := len(segments) - 1; i >= 0; i-- {
			seg := strings.TrimSpace(segments[i])
			if strings.HasSuffix(seg, ".service") {
				return seg
			}
		}
	}
	return ""
}

func querySystemdMainPID(unit string, isUser bool) int {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	args := []string{"show", "-p", "MainPID", "--value", unit}
	if isUser {
		args = append([]string{"--user"}, args...)
	}
	out, err := exec.CommandContext(ctx, "systemctl", args...).Output()
	if err != nil {
		return 0
	}
	mainPID, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || mainPID <= 0 {
		return 0
	}
	return mainPID
}

func inspectSystemdUnit(unit string, isSelf, isUser bool) SupervisionInfo {
	info := SupervisionInfo{
		Mode:        SupervisionSupervisor,
		Kind:        "systemd",
		ServiceName: unit,
		UserScope:   isUser,
		ExitCode:    75,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	args := []string{"show", "-p", "Restart", "--value", unit}
	if isUser {
		args = append([]string{"--user"}, args...)
	}
	out, err := exec.CommandContext(ctx, "systemctl", args...).Output()
	if err != nil {
		return info
	}
	restartPolicy := strings.ToLower(strings.TrimSpace(string(out)))
	switch restartPolicy {
	case "always":
		info.ExitCode = 0
	case "on-failure":
		info.ExitCode = 75
	case "on-abnormal", "on-abort", "on-watchdog":
		if isSelf {
			// systemd does not restart these policies on a non-zero exit code.
			info.CannotRestartReason = ReasonServiceRestartNotConfigured
		}
	case "no", "":
		if isSelf {
			info.CannotRestartReason = ReasonServiceRestartNotConfigured
		}
	}
	if !isSelf && !isUser && os.Geteuid() != 0 {
		// An unprivileged process cannot run `systemctl restart` against a system unit
		// without an explicit OMCPA_CPA_RESTART_COMMAND or privileged updater service.
		info.CannotRestartReason = ReasonCPAPermissionDenied
	}
	return info
}

func linuxParentComm(pid int) string {
	if pid <= 0 {
		return ""
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return ""
	}
	text := string(raw)
	closeParen := strings.LastIndexByte(text, ')')
	if closeParen < 0 || closeParen+2 >= len(text) {
		return ""
	}
	fields := strings.Fields(text[closeParen+2:])
	if len(fields) < 2 {
		return ""
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil || ppid <= 1 {
		return ""
	}
	comm, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", ppid))
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(string(comm)))
}

func isKnownUnixSupervisor(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "supervisord", "runsv", "s6-supervise", "pm2", "circusd", "monit":
		return true
	}
	return false
}

func restartOSService(ctx context.Context, info SupervisionInfo) error {
	return restartOSServiceWithEnv(ctx, info, nil)
}

func restartOSServiceWithEnv(ctx context.Context, info SupervisionInfo, env []string) error {
	if info.RestartCommand != "" {
		return runRestartCommandWithEnv(ctx, info.RestartCommand, env)
	}
	if info.Kind == "systemd" && info.ServiceName != "" {
		args := []string{"restart", info.ServiceName}
		if info.UserScope {
			args = append([]string{"--user"}, args...)
		}
		if out, err := exec.CommandContext(ctx, "systemctl", args...).CombinedOutput(); err == nil {
			return nil
		} else {
			return fmt.Errorf("systemctl %s failed: %v (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
	}
	return fmt.Errorf("no service restart mechanism available for %s", info.ServiceName)
}

func terminateHungExecutable(ctx context.Context, exePath string, ignorePID int) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	selfPID := os.Getpid()
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, convErr := strconv.Atoi(entry.Name())
		if convErr != nil || pid <= 1 || pid == selfPID || pid == ignorePID {
			continue
		}
		link, readErr := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
		if readErr != nil {
			continue
		}
		cleaned := strings.TrimSuffix(link, " (deleted)")
		if sameExecutablePath(cleaned, exePath) {
			stopCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			_ = terminateProcess(stopCtx, pid, 5*time.Second)
			cancel()
		}
	}
}
