//go:build darwin

package updater

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

func discoverLocalCPAProcessByPort(targetHost string, port int) (CPADiscovery, error) {
	pids := findDarwinListeningPIDs(targetHost, port)
	if len(pids) == 0 {
		return CPADiscovery{Reason: ReasonCPAProcessNotFound}, nil
	}
	var cpaMatches []CPADiscovery
	var nonCPAMatch *CPADiscovery
	permDenied := false

	for _, pid := range pids {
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
		procExe, args, env, procOK := readDarwinProcArgs2(pid)
		if exePath == "" && filepath.IsAbs(procExe) {
			exePath = procExe
		}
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
			EnvCaptured: procOK,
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

func findDarwinListeningPIDs(targetHost string, port int) []int {
	out, err := exec.Command("/usr/sbin/lsof", "-nP", fmt.Sprintf("-iTCP:%d", port), "-sTCP:LISTEN", "-Fpn").Output()
	if err != nil {
		return nil
	}
	seen := make(map[int]bool)
	var pids []int
	currentPID := 0
	for _, line := range strings.Split(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		if raw, ok := strings.CutPrefix(trimmed, "p"); ok {
			if parsed, convErr := strconv.Atoi(raw); convErr == nil && parsed > 0 {
				currentPID = parsed
			}
		} else if name, ok := strings.CutPrefix(trimmed, "n"); ok && currentPID > 0 {
			if lsofAddressMatches(targetHost, port, name) && !seen[currentPID] {
				seen[currentPID] = true
				pids = append(pids, currentPID)
			}
		}
	}
	return pids
}

func lsofAddressMatches(targetHost string, port int, name string) bool {
	// Examples: "*:8317", "127.0.0.1:8317", "[::1]:8317", "[::]:8317"
	trimmed := strings.TrimSpace(name)
	hostPart, portPart, err := net.SplitHostPort(trimmed)
	if err != nil {
		return false
	}
	if portPart != strconv.Itoa(port) {
		return false
	}
	if hostPart == "*" || hostPart == "" {
		return true
	}
	return listenIPMatchesTarget(targetHost, net.ParseIP(hostPart))
}

// readDarwinProcArgs2 reads the exact NUL-delimited executable path, argv vector, and
// environment vector via macOS KERN_PROCARGS2 sysctl (no space-splitting ambiguity).
func readDarwinProcArgs2(pid int) (execPath string, argv []string, env []string, ok bool) {
	const (
		ctlKern      = 1
		kernProcArgs = 49 // KERN_PROCARGS2
	)
	mib := [3]int32{ctlKern, kernProcArgs, int32(pid)}
	var size uintptr
	if _, _, errno := unix.Syscall6(
		unix.SYS___SYSCTL,
		uintptr(unsafe.Pointer(&mib[0])),
		uintptr(len(mib)),
		0,
		uintptr(unsafe.Pointer(&size)),
		0,
		0,
	); errno != 0 || size < 4 {
		return "", nil, nil, false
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
	); errno != 0 || size < 4 {
		return "", nil, nil, false
	}
	buf = buf[:size]
	argc := int(binary.LittleEndian.Uint32(buf[:4]))
	if argc < 0 || argc > 10000 {
		return "", nil, nil, false
	}
	pos := 4
	endExec := bytes.IndexByte(buf[pos:], 0)
	if endExec < 0 {
		return "", nil, nil, false
	}
	execPath = string(buf[pos : pos+endExec])
	pos += endExec + 1
	// Skip padding NUL bytes between exec_path and argv[0].
	for pos < len(buf) && buf[pos] == 0 {
		pos++
	}
	argv = make([]string, 0, argc)
	for len(argv) < argc && pos < len(buf) {
		end := bytes.IndexByte(buf[pos:], 0)
		if end < 0 {
			break
		}
		argv = append(argv, string(buf[pos:pos+end]))
		pos += end + 1
	}
	for pos < len(buf) {
		if buf[pos] == 0 {
			pos++
			continue
		}
		end := bytes.IndexByte(buf[pos:], 0)
		if end < 0 {
			break
		}
		entry := string(buf[pos : pos+end])
		if strings.Contains(entry, "=") {
			env = append(env, entry)
		}
		pos += end + 1
	}
	return execPath, argv, env, true
}
