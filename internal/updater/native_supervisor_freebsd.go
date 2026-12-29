//go:build freebsd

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
			Kind:        "rc",
			ServiceName: configuredService,
		}
	}
	parentPID, parentName := freebsdParentInfo(pid)
	switch parentName {
	case "daemon":
		if freebsdDaemonHasRestartFlag(parentPID) {
			return SupervisionInfo{Mode: SupervisionSupervisor, Kind: parentName, ExitCode: 0}
		}
	case "supervisord":
		return SupervisionInfo{Mode: SupervisionSupervisor, Kind: parentName, ExitCode: 75}
	case "runsv":
		return SupervisionInfo{Mode: SupervisionSupervisor, Kind: parentName, ExitCode: 0}
	}
	return SupervisionInfo{Mode: SupervisionDirect}
}

func freebsdParentInfo(pid int) (int, string) {
	if pid <= 0 {
		return 0, ""
	}
	out, err := exec.Command("/bin/ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, ""
	}
	ppid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || ppid <= 1 {
		return 0, ""
	}
	comm, err := exec.Command("/bin/ps", "-o", "comm=", "-p", strconv.Itoa(ppid)).Output()
	if err != nil {
		return ppid, ""
	}
	return ppid, strings.ToLower(strings.TrimSpace(string(comm)))
}

// freebsdDaemonHasRestartFlag checks whether FreeBSD's daemon(8) wrapper was invoked
// with -r or -R (including combined short flags such as -fcr). Without -r/-R, daemon(8)
// does not restart its child on exit.
func freebsdDaemonHasRestartFlag(ppid int) bool {
	if ppid <= 1 {
		return false
	}
	out, err := exec.Command("/bin/ps", "-ww", "-o", "args=", "-p", strconv.Itoa(ppid)).Output()
	if err != nil {
		return false
	}
	fields := strings.Fields(strings.TrimSpace(string(out)))
	for i := 1; i < len(fields); i++ {
		arg := fields[i]
		if arg == "--" {
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			// First non-flag token is the child command itself.
			break
		}
		if strings.HasPrefix(arg, "--") {
			continue
		}
		flags := arg[1:]
		for j := 0; j < len(flags); j++ {
			c := flags[j]
			if c == 'r' || c == 'R' {
				return true
			}
			// Options that take an argument consume either the rest of this token or the next token.
			switch c {
			case 'u', 'p', 'P', 't', 'o', 'm', 's', 'l', 'T':
				if j == len(flags)-1 {
					i++
				}
				j = len(flags)
			}
		}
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
	if info.ServiceName == "" {
		return fmt.Errorf("FreeBSD service name is required")
	}
	out, err := exec.CommandContext(ctx, "/usr/sbin/service", info.ServiceName, "restart").CombinedOutput()
	if err != nil {
		return fmt.Errorf("service %s restart failed: %w (%s)", info.ServiceName, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func terminateHungExecutable(ctx context.Context, exePath string, ignorePID int) {
	out, err := exec.CommandContext(ctx, "/bin/ps", "-ax", "-o", "pid=").Output()
	if err != nil {
		return
	}
	selfPID := os.Getpid()
	for _, field := range strings.Fields(string(out)) {
		pid, convErr := strconv.Atoi(field)
		if convErr != nil || pid <= 1 || pid == selfPID || pid == ignorePID {
			continue
		}
		binOut, binErr := exec.CommandContext(ctx, "/usr/bin/procstat", "-bh", strconv.Itoa(pid)).Output()
		if binErr != nil {
			continue
		}
		parts := strings.Fields(strings.TrimSpace(string(binOut)))
		if len(parts) >= 4 && sameExecutablePath(parts[len(parts)-1], exePath) {
			stopCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			_ = terminateProcess(stopCtx, pid, 5*time.Second)
			cancel()
		}
	}
}
