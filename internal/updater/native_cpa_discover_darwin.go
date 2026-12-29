//go:build darwin

package updater

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

func discoverLocalCPAProcessByPort(port int) (CPADiscovery, error) {
	out, err := exec.Command("/usr/sbin/lsof", "-nP", fmt.Sprintf("-iTCP:%d", port), "-sTCP:LISTEN", "-Fp").Output()
	if err != nil {
		return CPADiscovery{Reason: ReasonCPAProcessNotFound}, nil
	}
	pid := 0
	for _, line := range strings.Split(string(out), "\n") {
		if raw, ok := strings.CutPrefix(strings.TrimSpace(line), "p"); ok {
			if parsed, convErr := strconv.Atoi(raw); convErr == nil && parsed > 0 {
				pid = parsed
				break
			}
		}
	}
	if pid <= 0 {
		return CPADiscovery{Reason: ReasonCPAProcessNotFound}, nil
	}

	var exePath, workDir string
	if filesOut, err := exec.Command("/usr/sbin/lsof", "-p", strconv.Itoa(pid), "-a", "-d", "txt,cwd", "-Ffn").Output(); err == nil {
		currentFD := ""
		for _, line := range strings.Split(string(filesOut), "\n") {
			trimmed := strings.TrimSpace(line)
			if fd, ok := strings.CutPrefix(trimmed, "f"); ok {
				currentFD = fd
			} else if name, ok := strings.CutPrefix(trimmed, "n"); ok {
				if currentFD == "cwd" && workDir == "" {
					workDir = name
				} else if currentFD == "txt" && exePath == "" && filepath.IsAbs(name) {
					exePath = name
				}
			}
		}
	}
	argsOut, _ := exec.Command("/bin/ps", "-ww", "-o", "args=", "-p", strconv.Itoa(pid)).Output()
	args := SplitArgString(strings.TrimSpace(string(argsOut)))
	if exePath == "" && len(args) > 0 && filepath.IsAbs(args[0]) {
		exePath = args[0]
	}
	if exePath == "" {
		return CPADiscovery{PID: pid, Reason: ReasonCPAPermissionDenied}, nil
	}
	if !looksLikeCPABinary(exePath) {
		return CPADiscovery{PID: pid, ExePath: exePath, Reason: ReasonCPAProcessNotFound}, nil
	}
	if workDir == "" {
		workDir = filepath.Dir(exePath)
	}
	if len(args) == 0 {
		args = []string{exePath}
	}
	return CPADiscovery{
		Found:   true,
		PID:     pid,
		ExePath: exePath,
		WorkDir: workDir,
		Args:    args,
	}, nil
}
