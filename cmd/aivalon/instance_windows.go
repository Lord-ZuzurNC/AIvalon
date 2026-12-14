package main

import (
	"encoding/binary"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func processRunning(pid int) bool {
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer windows.CloseHandle(handle)
	event, err := windows.WaitForSingleObject(handle, 0)
	return err != nil || event == uint32(windows.WAIT_TIMEOUT)
}

func isAivalonProcess(pid int) bool {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	path := make([]uint16, 32768)
	size := uint32(len(path))
	if err := windows.QueryFullProcessImageName(handle, 0, &path[0], &size); err != nil {
		return false
	}
	return strings.EqualFold(filepath.Base(windows.UTF16ToString(path[:size])), "aivalon.exe")
}

func signalProcess(pid int, _ bool) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		if !processRunning(pid) {
			return nil
		}
		return err
	}
	defer p.Release()
	err = p.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}

func ownsSidecar(parent, pid int) bool {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err := windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if entry.ProcessID == uint32(pid) {
			return entry.ParentProcessID == uint32(parent)
		}
	}
	return false
}

func childPIDs(int) []int          { return nil }
func listeningPorts(int) []int     { return nil }
func legacyPID(string) int         { return 0 }
func legacyStopHint(string) string { return "`taskkill /IM aivalon.exe /F`" }

var tcpTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

func listeningPID(address string) int {
	host, port, err := net.SplitHostPort(address)
	number, portErr := strconv.Atoi(port)
	if err != nil || portErr != nil || number <= 0 || number > 65535 {
		return 0
	}
	ip := net.ParseIP(host)
	if host == "localhost" {
		if pid := listeningPID("127.0.0.1:" + port); pid != 0 {
			return pid
		}
		return listeningPID("[::1]:" + port)
	}
	if ip == nil {
		return 0
	}
	// MIB_TCPROW_OWNER_PID or MIB_TCP6ROW_OWNER_PID, with a row count prefix.
	family, rowSize, portOffset, ipOffset := uintptr(windows.AF_INET6), 56, 20, 0
	if v4 := ip.To4(); v4 != nil {
		ip = v4
		family, rowSize, portOffset, ipOffset = windows.AF_INET, 24, 8, 4
	}
	const ownerPIDListener = 3
	var size uint32
	buffer := make([]byte, 4096)
	for attempts := 0; attempts < 3; attempts++ {
		size = uint32(len(buffer))
		code, _, _ := tcpTable.Call(uintptr(unsafe.Pointer(&buffer[0])), uintptr(unsafe.Pointer(&size)), 0, family, ownerPIDListener, 0)
		if code == uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
			buffer = make([]byte, size)
			continue
		}
		if code != 0 {
			return 0
		}
		pid := 0
		count := int(binary.LittleEndian.Uint32(buffer[:4]))
		for offset := 4; count > 0 && offset+rowSize <= int(size); offset, count = offset+rowSize, count-1 {
			row := buffer[offset : offset+rowSize]
			if int(binary.BigEndian.Uint16(row[portOffset:])) != number {
				continue
			}
			local := net.IP(row[ipOffset : ipOffset+len(ip)])
			if local.IsUnspecified() || local.Equal(ip) {
				owner := int(binary.LittleEndian.Uint32(row[rowSize-4:]))
				if pid != 0 && pid != owner {
					return 0
				}
				pid = owner
			}
		}
		return pid
	}
	return 0
}

func addressInUse(err error) bool { return errors.Is(err, windows.WSAEADDRINUSE) }

// Windows uses ACLs for file access. Protect the token before writing it.
func protectInstanceFile(path string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.SET_ACCESS,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(user.User.Sid),
		},
	}}, nil)
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}
