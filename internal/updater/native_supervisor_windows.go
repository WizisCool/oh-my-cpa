//go:build windows

package updater

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func detectOSSupervision(pid int, isSelf bool, configuredService string) SupervisionInfo {
	if isSelf {
		pid = os.Getpid()
	}
	if configuredService != "" {
		return SupervisionInfo{
			Mode:        SupervisionCommand,
			Kind:        "windows-service",
			ServiceName: configuredService,
		}
	}
	parent := strings.ToLower(windowsParentProcessName(pid))
	switch {
	case strings.Contains(parent, "nssm"):
		return SupervisionInfo{Mode: SupervisionSupervisor, Kind: "nssm", ExitCode: 1}
	case strings.Contains(parent, "winsw"):
		return SupervisionInfo{Mode: SupervisionSupervisor, Kind: "winsw", ExitCode: 1}
	case parent == "services.exe":
		return SupervisionInfo{Mode: SupervisionSupervisor, Kind: "windows-service", ExitCode: 1}
	case strings.Contains(parent, "pm2"):
		return SupervisionInfo{Mode: SupervisionSupervisor, Kind: "pm2", ExitCode: 0}
	default:
		return SupervisionInfo{Mode: SupervisionDirect}
	}
}

func windowsParentProcessName(pid int) string {
	if pid <= 0 {
		return ""
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(snapshot)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snapshot, &entry); err != nil {
		return ""
	}
	var ppid uint32
	names := make(map[uint32]string)
	for {
		names[entry.ProcessID] = windows.UTF16ToString(entry.ExeFile[:])
		if int(entry.ProcessID) == pid {
			ppid = entry.ParentProcessID
		}
		if err := windows.Process32Next(snapshot, &entry); err != nil {
			break
		}
	}
	if ppid == 0 {
		return ""
	}
	return names[ppid]
}

func restartOSService(ctx context.Context, info SupervisionInfo) error {
	return restartOSServiceWithEnv(ctx, info, nil)
}

func restartOSServiceWithEnv(ctx context.Context, info SupervisionInfo, env []string) error {
	if info.RestartCommand != "" {
		return runRestartCommandWithEnv(ctx, info.RestartCommand, env)
	}
	if info.ServiceName == "" {
		return fmt.Errorf("windows service name is required")
	}
	// Stop and start via PowerShell Restart-Service (waits cleanly for SCM transitions),
	// falling back to sc.exe with explicit STOPPED polling if PowerShell is unavailable.
	script := fmt.Sprintf("Restart-Service -Name '%s' -Force -ErrorAction Stop", strings.ReplaceAll(info.ServiceName, "'", "''"))
	if out, err := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput(); err == nil {
		return nil
	} else {
		stopOut, stopErr := exec.CommandContext(ctx, "sc.exe", "stop", info.ServiceName).CombinedOutput()
		if stopErr != nil && !isWindowsServiceAlreadyStopped(stopErr, string(stopOut)) {
			return fmt.Errorf("restart Windows service %q failed: %v (%s / stop: %v %s)", info.ServiceName, err, strings.TrimSpace(string(out)), stopErr, strings.TrimSpace(string(stopOut)))
		}
		if waitErr := waitWindowsServiceStopped(ctx, info.ServiceName, 30*time.Second); waitErr != nil {
			return fmt.Errorf("restart Windows service %q failed waiting for stop: %v (%s)", info.ServiceName, waitErr, strings.TrimSpace(string(out)))
		}
		if startOut, startErr := exec.CommandContext(ctx, "sc.exe", "start", info.ServiceName).CombinedOutput(); startErr == nil {
			return nil
		} else {
			return fmt.Errorf("restart Windows service %q failed: %v (%s / %s)", info.ServiceName, err, strings.TrimSpace(string(out)), strings.TrimSpace(string(startOut)))
		}
	}
}

func isWindowsServiceAlreadyStopped(err error, output string) bool {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1062 {
		return true
	}
	return strings.Contains(output, "1062")
}

func waitWindowsServiceStopped(ctx context.Context, serviceName string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		out, err := exec.CommandContext(ctx, "sc.exe", "query", serviceName).CombinedOutput()
		if err == nil && strings.Contains(strings.ToUpper(string(out)), "STOPPED") {
			return nil
		}
		if time.Now().After(deadline) {
			if err != nil {
				return err
			}
			return fmt.Errorf("service %q did not reach STOPPED state within %s", serviceName, timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func terminateHungExecutable(ctx context.Context, exePath string, ignorePID int) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(snapshot)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snapshot, &entry); err != nil {
		return
	}
	selfPID := os.Getpid()
	failedPath := exePath + ".omc-failed"
	for {
		pid := int(entry.ProcessID)
		if pid > 0 && pid != selfPID && pid != ignorePID {
			if procExe, qErr := queryWindowsExePath(pid); qErr == nil {
				if sameExecutablePath(procExe, exePath) || sameExecutablePath(procExe, failedPath) {
					stopCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
					_ = terminateProcess(stopCtx, pid, 5*time.Second)
					cancel()
				}
			}
		}
		if err := windows.Process32Next(snapshot, &entry); err != nil {
			break
		}
	}
}
