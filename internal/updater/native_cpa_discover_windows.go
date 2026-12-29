//go:build windows

package updater

import (
	"encoding/binary"
	"net"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modIPHlpAPI                = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedTcpTable    = modIPHlpAPI.NewProc("GetExtendedTcpTable")
	modNtDLL                   = windows.NewLazySystemDLL("ntdll.dll")
	procNtQueryInformationProc = modNtDLL.NewProc("NtQueryInformationProcess")
	modKernel32                = windows.NewLazySystemDLL("kernel32.dll")
	procReadProcessMemory      = modKernel32.NewProc("ReadProcessMemory")
	modShell32                 = windows.NewLazySystemDLL("shell32.dll")
	procCommandLineToArgvW     = modShell32.NewProc("CommandLineToArgvW")
)

const (
	tcpTableOwnerPIDListener = 3
	afInet                   = 2
	afInet6                  = 23
)

func discoverLocalCPAProcessByPort(targetHost string, port int) (CPADiscovery, error) {
	pids := findWindowsListeningPIDs(targetHost, port)
	if len(pids) == 0 {
		return CPADiscovery{Reason: ReasonCPAProcessNotFound}, nil
	}
	var cpaMatches []CPADiscovery
	var nonCPAMatch *CPADiscovery
	permDenied := false

	for _, pid := range pids {
		exePath, err := queryWindowsExePath(pid)
		if err != nil {
			permDenied = true
			continue
		}
		if !looksLikeCPABinary(exePath) {
			if nonCPAMatch == nil {
				nonCPAMatch = &CPADiscovery{PID: pid, ExePath: exePath, Reason: ReasonCPAProcessNotFound}
			}
			continue
		}
		// Verify we can control the process directly or inspect it.
		if handle, openErr := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(pid)); openErr == nil {
			_ = windows.CloseHandle(handle)
		} else {
			permDenied = true
			continue
		}

		args, workDir, env, envCaptured := readWindowsProcessParams(pid, exePath)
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
			EnvCaptured: envCaptured,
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

func findWindowsListeningPIDs(targetHost string, port int) []int {
	seen := make(map[int]bool)
	var pids []int
	collect := func(found []int) {
		for _, pid := range found {
			if pid > 0 && !seen[pid] {
				seen[pid] = true
				pids = append(pids, pid)
			}
		}
	}
	// MIB_TCPROW_OWNER_PID: State(4) + LocalAddr(4) + LocalPort(4) + RemoteAddr(4) + RemotePort(4) + OwningPid(4) = 24 bytes.
	collect(findWindowsListeningPIDsFamily(targetHost, port, afInet, 24, 4, 4, 8, 20))
	// MIB_TCP6ROW_OWNER_PID: LocalAddr(16) + LocalScopeId(4) + LocalPort(4) + RemoteAddr(16) + RemoteScopeId(4) + RemotePort(4) + State(4) + OwningPid(4) = 56 bytes.
	collect(findWindowsListeningPIDsFamily(targetHost, port, afInet6, 56, 0, 16, 20, 52))
	return pids
}

func findWindowsListeningPIDsFamily(targetHost string, port int, family uint32, rowSize, addrOffset, addrLen, portOffset, pidOffset int) []int {
	var size uint32
	ret, _, _ := procGetExtendedTcpTable.Call(0, uintptr(unsafe.Pointer(&size)), 0, uintptr(family), tcpTableOwnerPIDListener, 0)
	if ret != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) || size < 4 {
		return nil
	}
	buf := make([]byte, size)
	ret, _, _ = procGetExtendedTcpTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, uintptr(family), tcpTableOwnerPIDListener, 0)
	if ret != 0 {
		return nil
	}
	count := int(binary.LittleEndian.Uint32(buf[:4]))
	var pids []int
	for i := 0; i < count; i++ {
		base := 4 + i*rowSize
		if base+rowSize > len(buf) {
			break
		}
		// LocalPort is stored in network byte order in the low 16 bits of the DWORD.
		netPort := int(binary.BigEndian.Uint16(buf[base+portOffset : base+portOffset+2]))
		if netPort != port {
			continue
		}
		ipBytes := make([]byte, addrLen)
		copy(ipBytes, buf[base+addrOffset:base+addrOffset+addrLen])
		if !listenIPMatchesTarget(targetHost, net.IP(ipBytes)) {
			continue
		}
		pid := int(binary.LittleEndian.Uint32(buf[base+pidOffset : base+pidOffset+4]))
		if pid > 0 {
			pids = append(pids, pid)
		}
	}
	return pids
}

func queryWindowsExePath(pid int) (string, error) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(handle)
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(handle, 0, &buf[0], &n); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:n]), nil
}

type windowsUnicodeString struct {
	Length        uint16
	MaximumLength uint16
	_             uint32
	Buffer        uintptr
}

type windowsProcessBasicInfo struct {
	Reserved1       uintptr
	PebBaseAddress  uintptr
	Reserved2       [2]uintptr
	UniqueProcessID uintptr
	Reserved3       uintptr
}

// readWindowsProcessParams reads the target process's CommandLine, CurrentDirectory,
// and Environment block from its 64-bit PEB when accessible (same user, matching bitness).
func readWindowsProcessParams(pid int, exePath string) ([]string, string, []string, bool) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		return []string{exePath}, filepath.Dir(exePath), nil, false
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, uint32(pid))
	if err != nil {
		return []string{exePath}, filepath.Dir(exePath), nil, false
	}
	defer windows.CloseHandle(handle)

	var pbi windowsProcessBasicInfo
	var retLen uint32
	status, _, _ := procNtQueryInformationProc.Call(
		uintptr(handle),
		0, // ProcessBasicInformation
		uintptr(unsafe.Pointer(&pbi)),
		unsafe.Sizeof(pbi),
		uintptr(unsafe.Pointer(&retLen)),
	)
	if status != 0 || pbi.PebBaseAddress == 0 {
		return []string{exePath}, filepath.Dir(exePath), nil, false
	}

	// On 64-bit Windows, PEB.ProcessParameters sits at offset 0x20.
	var paramsAddr uintptr
	if !readRemoteBytes(handle, pbi.PebBaseAddress+0x20, unsafe.Pointer(&paramsAddr), unsafe.Sizeof(paramsAddr)) || paramsAddr == 0 {
		return []string{exePath}, filepath.Dir(exePath), nil, false
	}

	// RTL_USER_PROCESS_PARAMETERS on 64-bit Windows:
	// CurrentDirectory.DosPath at 0x38, CommandLine at 0x70, Environment PVOID at 0x80, EnvironmentSize at 0x3F0.
	workDir := readRemoteUnicodeString(handle, paramsAddr+0x38)
	cmdLine := readRemoteUnicodeString(handle, paramsAddr+0x70)
	args := parseWindowsCommandLine(cmdLine)
	if len(args) == 0 {
		args = []string{exePath}
	}
	env, envOK := readRemoteWindowsEnvironment(handle, paramsAddr)
	return args, strings.TrimSpace(workDir), env, envOK
}

func readRemoteWindowsEnvironment(handle windows.Handle, paramsAddr uintptr) ([]string, bool) {
	var envPtr uintptr
	if !readRemoteBytes(handle, paramsAddr+0x80, unsafe.Pointer(&envPtr), unsafe.Sizeof(envPtr)) || envPtr == 0 {
		return nil, false
	}
	var envSize uintptr
	_ = readRemoteBytes(handle, paramsAddr+0x3F0, unsafe.Pointer(&envSize), unsafe.Sizeof(envSize))
	const maxEnvBytes = 256 << 10
	const pageSize = 4096
	if envSize == 0 || envSize > maxEnvBytes {
		envSize = 64 << 10
	}
	raw := make([]uint16, 0, envSize/2)
	const chunkWords = 2048
	chunk := make([]uint16, chunkWords)
	offset := uintptr(0)
	foundTerminator := false
	for offset < maxEnvBytes {
		// Cap every ReadProcessMemory call at the next 4 KiB page boundary so a read
		// never crosses from the end of a committed environment block into an unmapped
		// page (which makes ReadProcessMemory fail completely).
		pageRem := pageSize - int((envPtr+offset)&(pageSize-1))
		toRead := chunkWords * 2
		if toRead > pageRem {
			toRead = pageRem
		}
		if int(offset)+toRead > maxEnvBytes {
			toRead = maxEnvBytes - int(offset)
		}
		if toRead > 2 && toRead%2 != 0 {
			toRead--
		}
		if toRead < 2 {
			break
		}
		var read uintptr
		ok, _, _ := procReadProcessMemory.Call(uintptr(handle), envPtr+offset, uintptr(unsafe.Pointer(&chunk[0])), uintptr(toRead), uintptr(unsafe.Pointer(&read)))
		if ok == 0 || read < 2 {
			break
		}
		words := int(read / 2)
		raw = append(raw, chunk[:words]...)
		for i := len(raw) - words; i < len(raw)-1; i++ {
			if i >= 0 && raw[i] == 0 && raw[i+1] == 0 {
				raw = raw[:i+1]
				foundTerminator = true
				break
			}
		}
		if foundTerminator {
			break
		}
		offset += read
	}
	if !foundTerminator || len(raw) == 0 {
		return nil, false
	}
	var env []string
	start := 0
	for i, w := range raw {
		if w == 0 {
			if i > start {
				entry := windows.UTF16ToString(raw[start:i])
				if strings.Contains(entry, "=") {
					env = append(env, entry)
				}
			}
			start = i + 1
		}
	}
	return env, true
}

func readRemoteBytes(handle windows.Handle, addr uintptr, dst unsafe.Pointer, size uintptr) bool {
	var read uintptr
	ok, _, _ := procReadProcessMemory.Call(uintptr(handle), addr, uintptr(dst), size, uintptr(unsafe.Pointer(&read)))
	return ok != 0 && read == size
}

func readRemoteUnicodeString(handle windows.Handle, addr uintptr) string {
	var us windowsUnicodeString
	if !readRemoteBytes(handle, addr, unsafe.Pointer(&us), unsafe.Sizeof(us)) {
		return ""
	}
	if us.Length == 0 || us.Length > 32768 || us.Buffer == 0 {
		return ""
	}
	buf := make([]uint16, us.Length/2)
	if !readRemoteBytes(handle, us.Buffer, unsafe.Pointer(&buf[0]), uintptr(us.Length)) {
		return ""
	}
	return windows.UTF16ToString(buf)
}

func parseWindowsCommandLine(cmdLine string) []string {
	trimmed := strings.TrimSpace(cmdLine)
	if trimmed == "" {
		return nil
	}
	ptr, err := windows.UTF16PtrFromString(trimmed)
	if err != nil {
		return SplitArgString(trimmed)
	}
	var argc int32
	argvPtr, _, _ := procCommandLineToArgvW.Call(uintptr(unsafe.Pointer(ptr)), uintptr(unsafe.Pointer(&argc)))
	if argvPtr == 0 || argc <= 0 {
		return SplitArgString(trimmed)
	}
	defer windows.LocalFree(windows.Handle(argvPtr))
	ptrs := unsafe.Slice((**uint16)(unsafe.Pointer(argvPtr)), int(argc))
	args := make([]string, 0, argc)
	for _, p := range ptrs {
		args = append(args, windows.UTF16PtrToString(p))
	}
	return args
}
