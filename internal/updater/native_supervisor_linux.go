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
		return inspectSystemdUnit(configuredService, isSelf, false)
	}
	if unit, isUser := systemdOwnedUnitForPID(pid); unit != "" {
		return inspectSystemdUnit(unit, isSelf, isUser)
	}
	if isSelf && strings.TrimSpace(os.Getenv("SUPERVISOR_ENABLED")) != "" {
		return SupervisionInfo{Mode: SupervisionSupervisor, Kind: "supervisord", ExitCode: 0}
	}
	if parentName := linuxParentComm(pid); isKnownUnixSupervisor(parentName) {
		return SupervisionInfo{Mode: SupervisionSupervisor, Kind: parentName, ExitCode: 0}
	}
	return SupervisionInfo{Mode: SupervisionDirect}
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
		ExitCode:    75,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	args := []string{"show", "-p", "Restart", "--value", unit}
	if isUser {
		args = append([]string{"--user"}, args...)
	}
	out, err := exec.CommandContext(ctx, "systemctl", args...).Output()
	if err != nil && !isUser {
		out, err = exec.CommandContext(ctx, "systemctl", "--user", "show", "-p", "Restart", "--value", unit).Output()
	}
	if err != nil {
		return info
	}
	restartPolicy := strings.ToLower(strings.TrimSpace(string(out)))
	switch restartPolicy {
	case "always":
		info.ExitCode = 0
	case "on-failure", "on-abnormal", "on-abort", "on-watchdog":
		info.ExitCode = 75
	case "no", "":
		if isSelf {
			info.CannotRestartReason = ReasonServiceRestartNotConfigured
		}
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
	if info.RestartCommand != "" {
		return runRestartCommand(ctx, info.RestartCommand)
	}
	if info.Kind == "systemd" && info.ServiceName != "" {
		if out, err := exec.CommandContext(ctx, "systemctl", "restart", info.ServiceName).CombinedOutput(); err == nil {
			return nil
		} else if userOut, userErr := exec.CommandContext(ctx, "systemctl", "--user", "restart", info.ServiceName).CombinedOutput(); userErr == nil {
			return nil
		} else {
			return fmt.Errorf("systemctl restart %s failed: %v (%s / %s)", info.ServiceName, err, strings.TrimSpace(string(out)), strings.TrimSpace(string(userOut)))
		}
	}
	return fmt.Errorf("no service restart mechanism available for %s", info.ServiceName)
}
