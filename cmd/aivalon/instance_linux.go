package main

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

func procStat(pid int) (name, state string, parent int) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", "", 0
	}
	line := string(data)
	first, last := strings.IndexByte(line, '('), strings.LastIndexByte(line, ')')
	if first < 0 || last <= first {
		return "", "", 0
	}
	fields := strings.Fields(line[last+1:])
	if len(fields) < 2 {
		return "", "", 0
	}
	parent, _ = strconv.Atoi(fields[1])
	return line[first+1 : last], fields[0], parent
}

func procPIDs() []int {
	entries, _ := os.ReadDir("/proc")
	var pids []int
	for _, entry := range entries {
		if pid, err := strconv.Atoi(entry.Name()); err == nil && pid > 0 {
			pids = append(pids, pid)
		}
	}
	sort.Ints(pids)
	return pids
}

func childPIDs(pid int) []int {
	var children []int
	if pid <= 0 {
		return children
	}
	for _, child := range procPIDs() {
		_, _, parent := procStat(child)
		if parent == pid {
			children = append(children, child)
		}
	}
	return children
}

func processRunning(pid int) bool {
	_, state, _ := procStat(pid)
	return state != "" && state != "Z" && state != "X"
}

func isAivalonProcess(pid int) bool {
	exe, _ := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
	name, _, _ := procStat(pid)
	return filepath.Base(strings.TrimSuffix(exe, " (deleted)")) == "aivalon" || name == "aivalon"
}

func signalProcess(pid int, force bool) error {
	signal := syscall.SIGTERM
	if force {
		signal = syscall.SIGKILL
	}
	if err := syscall.Kill(pid, signal); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

func ownsSidecar(parent, pid int) bool {
	_, _, actualParent := procStat(pid)
	group, err := syscall.Getpgid(pid)
	return actualParent == parent && err == nil && group == pid
}

func legacyPID(address string) int {
	if pid := listeningPID(address); pid > 0 && isAivalonProcess(pid) {
		return pid
	}
	return 0
}

func legacyStopHint(address string) string {
	if pid := legacyPID(address); pid > 0 {
		return fmt.Sprintf("`kill -TERM %d`", pid)
	}
	return "`pkill -x aivalon`"
}

func listeningPID(address string) int {
	host, port, err := net.SplitHostPort(address)
	number, portErr := strconv.Atoi(port)
	if err != nil || portErr != nil || number <= 0 || number > 65535 {
		return 0
	}
	var ips []net.IP
	switch host {
	case "", "localhost":
		ips = []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}
	case "0.0.0.0":
		ips = []net.IP{net.IPv4(127, 0, 0, 1)}
	case "::":
		ips = []net.IP{net.IPv6loopback}
	default:
		if ip := net.ParseIP(host); ip != nil {
			ips = []net.IP{ip}
		}
	}
	if len(ips) == 0 {
		return 0
	}
	inodes := make(map[string]bool)
	for _, table := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		readListenerInodes(table, fmt.Sprintf("%04X", number), ips, inodes)
	}
	if len(inodes) == 0 {
		return 0
	}
	owner := 0
	for _, pid := range procPIDs() {
		dir := fmt.Sprintf("/proc/%d/fd", pid)
		fds, _ := os.ReadDir(dir)
		for _, fd := range fds {
			target, err := os.Readlink(filepath.Join(dir, fd.Name()))
			if err == nil && inodes[target] {
				if owner != 0 && owner != pid {
					return 0
				}
				owner = pid
				break
			}
		}
	}
	return owner
}

func readListenerInodes(table, port string, ips []net.IP, inodes map[string]bool) {
	f, err := os.Open(table)
	if err != nil {
		return
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 10 || fields[3] != "0A" {
			continue
		}
		host, actualPort, _ := strings.Cut(fields[1], ":")
		if actualPort != port {
			continue
		}
		ip, err := hex.DecodeString(host)
		if err != nil || (len(ip) != net.IPv4len && len(ip) != net.IPv6len) {
			continue
		}
		// procfs displays each 32-bit address word in native byte order.
		if binary.NativeEndian.Uint32([]byte{1, 0, 0, 0}) == 1 {
			for n := 0; n < len(ip); n += 4 {
				ip[n], ip[n+1], ip[n+2], ip[n+3] = ip[n+3], ip[n+2], ip[n+1], ip[n]
			}
		}
		local := net.IP(ip)
		for _, candidate := range ips {
			if local.Equal(candidate) || local.IsUnspecified() {
				inodes["socket:["+fields[9]+"]"] = true
				break
			}
		}
	}
}

func addressInUse(err error) bool { return errors.Is(err, syscall.EADDRINUSE) }

// CreateTemp already creates the file with mode 0600.
func protectInstanceFile(string) error { return nil }

// listeningPorts returns the TCP ports pid is listening on.
func listeningPorts(pid int) []int {
	dir := fmt.Sprintf("/proc/%d/fd", pid)
	fds, _ := os.ReadDir(dir)
	inodes := make(map[string]bool)
	for _, fd := range fds {
		if target, err := os.Readlink(filepath.Join(dir, fd.Name())); err == nil && strings.HasPrefix(target, "socket:[") {
			inodes[strings.TrimSuffix(strings.TrimPrefix(target, "socket:["), "]")] = true
		}
	}
	var ports []int
	for _, table := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		f, err := os.Open(table)
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			fields := strings.Fields(scanner.Text())
			if len(fields) < 10 || fields[3] != "0A" || !inodes[fields[9]] {
				continue
			}
			_, hexPort, _ := strings.Cut(fields[1], ":")
			if port, err := strconv.ParseInt(hexPort, 16, 32); err == nil {
				ports = append(ports, int(port))
			}
		}
		f.Close()
	}
	return ports
}
