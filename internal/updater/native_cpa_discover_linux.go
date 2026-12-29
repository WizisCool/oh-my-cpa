//go:build linux

package updater

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func discoverLocalCPAProcessByPort(targetHost string, port int) (CPADiscovery, error) {
	inodes := findLinuxListeningSocketInodes(targetHost, port)
	if len(inodes) == 0 {
		return CPADiscovery{Reason: ReasonCPAProcessNotFound}, nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return CPADiscovery{Reason: ReasonCPAProcessNotFound}, err
	}
	selfMntNS, _ := os.Readlink("/proc/self/ns/mnt")
	permissionDenied := false
	var cpaMatches []CPADiscovery
	var nonCPAMatch *CPADiscovery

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

		rawExe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
		if err != nil {
			if errors.Is(err, os.ErrPermission) {
				permissionDenied = true
			}
			continue
		}

		// A process in a different mount namespace may be either a container (e.g. a
		// host-network Docker CPA container) or a native systemd unit using PrivateTmp/
		// ProtectSystem. Only classify it as a container when it does not share the host
		// executable file (or its cgroup shows a container runtime).
		if selfMntNS != "" {
			if pidMntNS, nsErr := os.Readlink(fmt.Sprintf("/proc/%d/ns/mnt", pid)); nsErr == nil && pidMntNS != "" && pidMntNS != selfMntNS {
				if linuxProcessIsContainer(pid, rawExe) {
					if nonCPAMatch == nil {
						nonCPAMatch = &CPADiscovery{PID: pid, IsContainerListener: true, Reason: ReasonCPAProcessNotFound}
					}
					continue
				}
			}
		}

		exePath := strings.TrimSuffix(rawExe, " (deleted)")
		if !looksLikeCPABinary(exePath) {
			if nonCPAMatch == nil {
				nonCPAMatch = &CPADiscovery{PID: pid, ExePath: exePath, Reason: ReasonCPAProcessNotFound}
			}
			continue
		}
		workDir, _ := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid))
		if workDir == "" {
			workDir = filepath.Dir(exePath)
		}
		args := readLinuxNullSeparated(fmt.Sprintf("/proc/%d/cmdline", pid))
		if len(args) == 0 {
			args = []string{exePath}
		}
		env, envOK := readLinuxEnviron(fmt.Sprintf("/proc/%d/environ", pid))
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
	if permissionDenied {
		return CPADiscovery{Reason: ReasonCPAPermissionDenied}, nil
	}
	return CPADiscovery{Reason: ReasonCPAProcessNotFound}, nil
}

func findLinuxListeningSocketInodes(targetHost string, port int) map[string]bool {
	inodes := make(map[string]bool)
	wantPort := fmt.Sprintf("%04X", port)
	for _, spec := range []struct {
		file string
		ipv6 bool
	}{
		{"/proc/net/tcp", false},
		{"/proc/net/tcp6", true},
	} {
		raw, err := os.ReadFile(spec.file)
		if err != nil {
			continue
		}
		for idx, line := range strings.Split(string(raw), "\n") {
			if idx == 0 {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) < 10 || fields[3] != "0A" {
				continue
			}
			hexAddr, hexPort, found := strings.Cut(fields[1], ":")
			if !found || !strings.EqualFold(hexPort, wantPort) {
				continue
			}
			ip := parseProcNetIP(hexAddr, spec.ipv6)
			if !listenIPMatchesTarget(targetHost, ip) {
				continue
			}
			if fields[9] != "" && fields[9] != "0" {
				inodes[fields[9]] = true
			}
		}
	}
	return inodes
}

func parseProcNetIP(hexAddr string, ipv6 bool) net.IP {
	raw, err := hex.DecodeString(hexAddr)
	if err != nil {
		return nil
	}
	if !ipv6 {
		if len(raw) != 4 {
			return nil
		}
		// /proc/net/tcp encodes IPv4 in host (little-endian on amd64/arm64) 32-bit word order.
		return net.IPv4(raw[3], raw[2], raw[1], raw[0])
	}
	if len(raw) != 16 {
		return nil
	}
	ip := make(net.IP, 16)
	for word := 0; word < 4; word++ {
		base := word * 4
		ip[base+0] = raw[base+3]
		ip[base+1] = raw[base+2]
		ip[base+2] = raw[base+1]
		ip[base+3] = raw[base+0]
	}
	return ip
}

func linuxProcessIsContainer(pid int, rawExe string) bool {
	isDeleted := strings.HasSuffix(rawExe, " (deleted)")
	if !isDeleted && strings.TrimSpace(rawExe) != "" {
		procInfo, procErr := os.Stat(fmt.Sprintf("/proc/%d/exe", pid))
		hostInfo, hostErr := os.Stat(rawExe)
		if procErr == nil && hostErr == nil && os.SameFile(procInfo, hostInfo) {
			// Same host device/inode (e.g. systemd PrivateTmp=yes / ProtectSystem=): native host binary.
			return false
		}
	}
	if rawCgroup, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid)); err == nil {
		lower := strings.ToLower(string(rawCgroup))
		for _, marker := range []string{"docker", "containerd", "kubepods", "podman", "libpod", "lxc", "crio-"} {
			if strings.Contains(lower, marker) {
				return true
			}
		}
	}
	// If the executable is not deleted and did not match the host path (e.g. container
	// overlayfs rootfs), treat it as a container process. For a deleted executable without
	// container cgroup markers, stay conservative and continue native inspection.
	return !isDeleted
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

func readLinuxEnviron(path string) ([]string, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	if len(raw) == 0 {
		return nil, true
	}
	parts := bytes.Split(raw, []byte{0})
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if len(part) == 0 {
			continue
		}
		result = append(result, string(part))
	}
	return result, true
}
