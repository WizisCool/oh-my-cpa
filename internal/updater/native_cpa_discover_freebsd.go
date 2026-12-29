//go:build freebsd

package updater

import (
	"bytes"
	"net"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

func discoverLocalCPAProcessByPort(targetHost string, port int) (CPADiscovery, error) {
	pids := findFreeBSDListeningPIDs(targetHost, port)
	if len(pids) == 0 {
		return CPADiscovery{Reason: ReasonCPAProcessNotFound}, nil
	}
	var cpaMatches []CPADiscovery
	var nonCPAMatch *CPADiscovery
	permDenied := false

	for _, pid := range pids {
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
		args, argsOK := readFreeBSDProcStrings(pid, 7) // KERN_PROC_ARGS
		if !argsOK {
			if cmdOut, err := exec.Command("/usr/bin/procstat", "-ch", strconv.Itoa(pid)).Output(); err == nil {
				fields := strings.Fields(strings.TrimSpace(string(cmdOut)))
				if len(fields) >= 3 {
					args = fields[2:]
				}
			}
		}
		env, envOK := readFreeBSDProcStrings(pid, 35) // KERN_PROC_ENV
		if exePath == "" {
			permDenied = true
			continue
		}
		if !looksLikeCPABinary(exePath) {
			if nonCPAMatch == nil {
				nonCPAMatch = &CPADiscovery{PID: pid, ExePath: exePath, Reason: ReasonCPAProcessNotFound}
			}
			continue
		}
		if workDir == "" {
			workDir = filepath.Dir(exePath)
		}
		if len(args) == 0 {
			args = []string{exePath}
		}
		cpaMatches = append(cpaMatches, CPADiscovery{
			Found:       true,
			PID:         pid,
			ExePath:     exePath,
			WorkDir:     workDir,
			Args:        args,
			Env:         env,
			EnvCaptured: envOK,
		})
	}
	if len(cpaMatches) == 1 {
		return cpaMatches[0], nil
	}
	if len(cpaMatches) > 1 {
		return CPADiscovery{Reason: ReasonAmbiguousContainer}, nil
	}
	if nonCPAMatch != nil {
		return *nonCPAMatch, nil
	}
	if permDenied {
		return CPADiscovery{Reason: ReasonCPAPermissionDenied}, nil
	}
	return CPADiscovery{Reason: ReasonCPAProcessNotFound}, nil
}

func findFreeBSDListeningPIDs(targetHost string, port int) []int {
	out, err := exec.Command("/usr/bin/sockstat", "-46", "-l", "-p", strconv.Itoa(port), "-q").Output()
	if err != nil {
		return nil
	}
	seen := make(map[int]bool)
	var pids []int
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		// USER COMMAND PID FD PROTO LOCAL ADDRESS FOREIGN ADDRESS
		if len(fields) < 6 {
			continue
		}
		if !sockstatAddressMatches(targetHost, port, fields[5]) {
			continue
		}
		if parsed, convErr := strconv.Atoi(fields[2]); convErr == nil && parsed > 0 && !seen[parsed] {
			seen[parsed] = true
			pids = append(pids, parsed)
		}
	}
	return pids
}

func sockstatAddressMatches(targetHost string, port int, localAddr string) bool {
	trimmed := strings.TrimSpace(localAddr)
	lastColon := strings.LastIndexByte(trimmed, ':')
	if lastColon < 0 {
		return false
	}
	hostPart := strings.Trim(trimmed[:lastColon], "[]")
	portPart := trimmed[lastColon+1:]
	if portPart != strconv.Itoa(port) {
		return false
	}
	if hostPart == "*" || hostPart == "" {
		return true
	}
	return listenIPMatchesTarget(targetHost, net.ParseIP(hostPart))
}

func readFreeBSDProcStrings(pid int, subMIB int32) ([]string, bool) {
	const (
		ctlKern  = 1
		kernProc = 14
	)
	mib := [4]int32{ctlKern, kernProc, subMIB, int32(pid)}
	var size uintptr
	if _, _, errno := unix.Syscall6(
		unix.SYS___SYSCTL,
		uintptr(unsafe.Pointer(&mib[0])),
		uintptr(len(mib)),
		0,
		uintptr(unsafe.Pointer(&size)),
		0,
		0,
	); errno != 0 {
		return nil, false
	}
	if size == 0 {
		return nil, true
	}
	if size > 1<<20 {
		size = 1 << 20
	}
	buf := make([]byte, size)
	if _, _, errno := unix.Syscall6(
		unix.SYS___SYSCTL,
		uintptr(unsafe.Pointer(&mib[0])),
		uintptr(len(mib)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
		0,
		0,
	); errno != 0 {
		return nil, false
	}
	parts := bytes.Split(buf[:size], []byte{0})
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if len(part) == 0 {
			continue
		}
		out = append(out, string(part))
	}
	return out, true
}
