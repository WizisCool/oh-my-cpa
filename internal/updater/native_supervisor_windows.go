//go:build windows

package updater

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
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
	if info.RestartCommand != "" {
		return runRestartCommand(ctx, info.RestartCommand)
	}
	if info.ServiceName == "" {
		return fmt.Errorf("windows service name is required")
	}
	// Stop and start via PowerShell Restart-Service (waits cleanly for SCM transitions),
	// falling back to sc.exe if PowerShell is unavailable.
	script := fmt.Sprintf("Restart-Service -Name '%s' -Force -ErrorAction Stop", strings.ReplaceAll(info.ServiceName, "'", "''"))
	if out, err := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput(); err == nil {
		return nil
	} else {
		_, _ = exec.CommandContext(ctx, "sc.exe", "stop", info.ServiceName).CombinedOutput()
		if startOut, startErr := exec.CommandContext(ctx, "sc.exe", "start", info.ServiceName).CombinedOutput(); startErr == nil {
			return nil
		} else {
			return fmt.Errorf("restart Windows service %q failed: %v (%s / %s)", info.ServiceName, err, strings.TrimSpace(string(out)), strings.TrimSpace(string(startOut)))
		}
	}
}
