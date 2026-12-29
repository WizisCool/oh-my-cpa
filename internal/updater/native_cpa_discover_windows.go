//go:build windows

package updater

import (
	"encoding/binary"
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

func discoverLocalCPAProcessByPort(port int) (CPADiscovery, error) {
	pid := findWindowsListeningPID(port)
	if pid <= 0 {
		return CPADiscovery{Reason: ReasonCPAProcessNotFound}, nil
	}
	exePath, err := queryWindowsExePath(pid)
	if err != nil {
		return CPADiscovery{PID: pid, Reason: ReasonCPAPermissionDenied}, nil
	}
	if !looksLikeCPABinary(exePath) {
		return CPADiscovery{PID: pid, ExePath: exePath, Reason: ReasonCPAProcessNotFound}, nil
	}
	// Verify we can either control the process directly or it is supervised.
	if handle, openErr := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(pid)); openErr == nil {
		_ = windows.CloseHandle(handle)
	} else {
		return CPADiscovery{PID: pid, ExePath: exePath, Reason: ReasonCPAPermissionDenied}, nil
	}

	args, workDir := readWindowsProcessArgsAndCwd(pid, exePath)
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

func findWindowsListeningPID(port int) int {
	if pid := findWindowsListeningPIDFamily(port, afInet, 24, 8, 20); pid > 0 {
		return pid
	}
	// MIB_TCP6ROW_OWNER_PID: LocalAddr(16) + LocalScopeId(4) + LocalPort(4) + RemoteAddr(16) + RemoteScopeId(4) + RemotePort(4) + State(4) + OwningPid(4) = 56 bytes.
	return findWindowsListeningPIDFamily(port, afInet6, 56, 20, 52)
}

func findWindowsListeningPIDFamily(port int, family uint32, rowSize, portOffset, pidOffset int) int {
	var size uint32
	ret, _, _ := procGetExtendedTcpTable.Call(0, uintptr(unsafe.Pointer(&size)), 0, uintptr(family), tcpTableOwnerPIDListener, 0)
	if ret != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) || size < 4 {
		return 0
	}
	buf := make([]byte, size)
	ret, _, _ = procGetExtendedTcpTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, uintptr(family), tcpTableOwnerPIDListener, 0)
	if ret != 0 {
		return 0
	}
	count := int(binary.LittleEndian.Uint32(buf[:4]))
	for i := 0; i < count; i++ {
		base := 4 + i*rowSize
		if base+rowSize > len(buf) {
			break
		}
		// LocalPort is stored in network byte order in the low 16 bits of the DWORD.
		netPort := int(binary.BigEndian.Uint16(buf[base+portOffset : base+portOffset+2]))
		if netPort == port {
			return int(binary.LittleEndian.Uint32(buf[base+pidOffset : base+pidOffset+4]))
		}
	}
	return 0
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

// readWindowsProcessArgsAndCwd reads the target process's CommandLine and
// CurrentDirectory from its 64-bit PEB when accessible (same user, matching bitness).
func readWindowsProcessArgsAndCwd(pid int, exePath string) ([]string, string) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		return []string{exePath}, filepath.Dir(exePath)
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, uint32(pid))
	if err != nil {
		return []string{exePath}, filepath.Dir(exePath)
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
		return []string{exePath}, filepath.Dir(exePath)
	}

	// On 64-bit Windows, PEB.ProcessParameters sits at offset 0x20.
	var paramsAddr uintptr
	if !readRemoteBytes(handle, pbi.PebBaseAddress+0x20, unsafe.Pointer(&paramsAddr), unsafe.Sizeof(paramsAddr)) || paramsAddr == 0 {
		return []string{exePath}, filepath.Dir(exePath)
	}

	// RTL_USER_PROCESS_PARAMETERS on 64-bit Windows:
	// CurrentDirectory.DosPath (UNICODE_STRING) at offset 0x38, CommandLine at offset 0x70.
	workDir := readRemoteUnicodeString(handle, paramsAddr+0x38)
	cmdLine := readRemoteUnicodeString(handle, paramsAddr+0x70)
	args := parseWindowsCommandLine(cmdLine)
	if len(args) == 0 {
		args = []string{exePath}
	}
	return args, strings.TrimSpace(workDir)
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
