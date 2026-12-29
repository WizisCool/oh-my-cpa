//go:build linux

package updater

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func discoverLocalCPAProcessByPort(port int) (CPADiscovery, error) {
	inodes := findLinuxListeningSocketInodes(port)
	if len(inodes) == 0 {
		return CPADiscovery{Reason: ReasonCPAProcessNotFound}, nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return CPADiscovery{Reason: ReasonCPAProcessNotFound}, err
	}
	permissionDenied := false
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		fdDir := fmt.Sprintf("/proc/%d/fd", pid)
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			if errors.Is(err, os.ErrPermission) {
				permissionDenied = true
			}
			continue
		}
		matched := false
		for _, fd := range fds {
			target, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
			if err != nil {
				continue
			}
			if inode, ok := strings.CutPrefix(target, "socket:["); ok {
				inode = strings.TrimSuffix(inode, "]")
				if inodes[inode] {
					matched = true
					break
				}
			}
		}
		if !matched {
			continue
		}
		exePath, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
		if err != nil {
			if errors.Is(err, os.ErrPermission) {
				return CPADiscovery{PID: pid, Reason: ReasonCPAPermissionDenied}, nil
			}
			return CPADiscovery{PID: pid, Reason: ReasonCPAProcessNotFound}, nil
		}
		exePath = strings.TrimSuffix(exePath, " (deleted)")
		if !looksLikeCPABinary(exePath) {
			return CPADiscovery{PID: pid, ExePath: exePath, Reason: ReasonCPAProcessNotFound}, nil
		}
		workDir, _ := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid))
		if workDir == "" {
			workDir = filepath.Dir(exePath)
		}
		args := readLinuxNullSeparated(fmt.Sprintf("/proc/%d/cmdline", pid))
		if len(args) == 0 {
			args = []string{exePath}
		}
		env := readLinuxNullSeparated(fmt.Sprintf("/proc/%d/environ", pid))
		return CPADiscovery{
			Found:   true,
			PID:     pid,
			ExePath: exePath,
			WorkDir: workDir,
			Args:    args,
			Env:     env,
		}, nil
	}
	if permissionDenied {
		return CPADiscovery{Reason: ReasonCPAPermissionDenied}, nil
	}
	return CPADiscovery{Reason: ReasonCPAProcessNotFound}, nil
}

func findLinuxListeningSocketInodes(port int) map[string]bool {
	inodes := make(map[string]bool)
	wantPort := fmt.Sprintf("%04X", port)
	for _, procFile := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		raw, err := os.ReadFile(procFile)
		if err != nil {
			continue
		}
		for idx, line := range strings.Split(string(raw), "\n") {
			if idx == 0 {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) < 10 {
				continue
			}
			// State 0A is TCP_LISTEN.
			if fields[3] != "0A" {
				continue
			}
			_, hexPort, found := strings.Cut(fields[1], ":")
			if !found || !strings.EqualFold(hexPort, wantPort) {
				continue
			}
			if fields[9] != "" && fields[9] != "0" {
				inodes[fields[9]] = true
			}
		}
	}
	return inodes
}

func readLinuxNullSeparated(path string) []string {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return nil
	}
	parts := bytes.Split(raw, []byte{0})
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if len(part) == 0 {
			continue
		}
		result = append(result, string(part))
	}
	return result
}
