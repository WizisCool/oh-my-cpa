//go:build freebsd

package updater

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

func detectOSSupervision(pid int, isSelf bool, configuredService string) SupervisionInfo {
	if isSelf {
		pid = os.Getpid()
	}
	if configuredService != "" {
		return SupervisionInfo{
			Mode:        SupervisionCommand,
			Kind:        "rc",
			ServiceName: configuredService,
		}
	}
	if parentName := freebsdParentComm(pid); parentName == "daemon" || parentName == "supervisord" || parentName == "runsv" {
		return SupervisionInfo{Mode: SupervisionSupervisor, Kind: parentName, ExitCode: 0}
	}
	return SupervisionInfo{Mode: SupervisionDirect}
}

func freebsdParentComm(pid int) string {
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
	return strings.ToLower(strings.TrimSpace(string(comm)))
}

func restartOSService(ctx context.Context, info SupervisionInfo) error {
	if info.RestartCommand != "" {
		return runRestartCommand(ctx, info.RestartCommand)
	}
	if info.ServiceName == "" {
		return fmt.Errorf("FreeBSD service name is required")
	}
	out, err := exec.CommandContext(ctx, "/usr/sbin/service", info.ServiceName, "restart").CombinedOutput()
	if err != nil {
		return fmt.Errorf("service %s restart failed: %w (%s)", info.ServiceName, err, strings.TrimSpace(string(out)))
	}
	return nil
}
