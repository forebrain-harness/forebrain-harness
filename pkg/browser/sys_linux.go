//go:build linux

package browser

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// userHZ is the unit of /proc/<pid>/stat's starttime, fixed at 100 on Linux.
const userHZ = 100

// procStart reads a process's start time from /proc in Unix milliseconds.
// Nothing is executed: the host may not depend on PATH.
func procStart(pid int) (int64, bool) {
	if pid <= 0 {
		return 0, false
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	// Field 2 is the executable name in parentheses and may itself contain
	// spaces, so the fields after the last ')' are the ones that count.
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 {
		return 0, false
	}
	fields := strings.Fields(string(stat[end+1:]))
	// fields[0] is field 3 (state), so field 22 (starttime) is fields[19].
	if len(fields) < 20 {
		return 0, false
	}
	start, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil {
		return 0, false
	}
	boot, ok := bootTime()
	if !ok {
		return 0, false
	}
	return (boot + start/userHZ) * 1000, true
}

// bootTime is the kernel boot time in seconds since the epoch.
func bootTime() (int64, bool) {
	stat, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(stat), "\n") {
		rest, ok := strings.CutPrefix(line, "btime ")
		if !ok {
			continue
		}
		boot, err := strconv.ParseInt(strings.TrimSpace(rest), 10, 64)
		if err != nil {
			return 0, false
		}
		return boot, true
	}
	return 0, false
}

// peerUID asks the kernel who is on the other end of a local socket. The
// syscall sequence is pkg/peer's (sys_linux.go peerCreds), copied rather than
// imported: pkg/peer's types are the Claude Code protocol's.
func peerUID(conn *net.UnixConn) (int, bool) {
	if conn == nil {
		return 0, false
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, false
	}
	var (
		cred    *unix.Ucred
		credErr error
	)
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return 0, false
	}
	if credErr != nil || cred == nil {
		return 0, false
	}
	return int(cred.Uid), true
}

// browserUserRoot is where Linux keeps browser profile directories:
// $XDG_CONFIG_HOME, or ~/.config when it is unset.
func browserUserRoot() (string, error) {
	if config := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); config != "" {
		return config, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config"), nil
}

// registerNativeHost has nothing to do on Linux, where a manifest is a file in
// the browser's own NativeMessagingHosts directory.
func registerNativeHost(string, string) error { return nil }

// unregisterNativeHost has nothing to remove on Linux.
func unregisterNativeHost(string) error { return nil }

// registeredNativeHost reports no registry path: Linux has no registry.
func registeredNativeHost(string) (string, error) { return "", nil }
