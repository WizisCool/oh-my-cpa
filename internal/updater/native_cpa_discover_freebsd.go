//go:build freebsd

package updater

import (
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

func discoverLocalCPAProcessByPort(port int) (CPADiscovery, error) {
	out, err := exec.Command("/usr/bin/sockstat", "-46", "-l", "-p", strconv.Itoa(port), "-q").Output()
	if err != nil {
		return CPADiscovery{Reason: ReasonCPAProcessNotFound}, nil
	}
	pid := 0
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		// USER COMMAND PID FD PROTO LOCAL ADDRESS FOREIGN ADDRESS
		if len(fields) < 6 {
			continue
		}
		if parsed, convErr := strconv.Atoi(fields[2]); convErr == nil && parsed > 0 {
			pid = parsed
			break
		}
	}
	if pid <= 0 {
		return CPADiscovery{Reason: ReasonCPAProcessNotFound}, nil
	}

	var exePath, workDir string
	if binOut, err := exec.Command("/usr/bin/procstat", "-bh", strconv.Itoa(pid)).Output(); err == nil {
		fields := strings.Fields(strings.TrimSpace(string(binOut)))
		if len(fields) >= 4 {
			exePath = fields[len(fields)-1]
		}
	}
	if cwdOut, err := exec.Command("/usr/bin/procstat", "-fh", strconv.Itoa(pid)).Output(); err == nil {
		for _, line := range strings.Split(string(cwdOut), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 10 && fields[2] == "cwd" {
				workDir = fields[len(fields)-1]
				break
			}
		}
	}
	var args []string
	if cmdOut, err := exec.Command("/usr/bin/procstat", "-ch", strconv.Itoa(pid)).Output(); err == nil {
		fields := strings.Fields(strings.TrimSpace(string(cmdOut)))
		if len(fields) >= 3 {
			args = fields[2:]
		}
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
