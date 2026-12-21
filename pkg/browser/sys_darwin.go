//go:build darwin

package browser

import (
	"net"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// procStart reads a process's start time from the kernel in Unix milliseconds.
// Nothing is executed: the host may not depend on PATH.
func procStart(pid int) (int64, bool) {
	if pid <= 0 {
		return 0, false
	}
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || info == nil {
		return 0, false
	}
	return time.Unix(int64(info.Proc.P_starttime.Sec), 0).UnixMilli(), true
}

// peerUID asks the kernel who is on the other end of a local socket. The
// syscall sequence is pkg/peer's (sys_darwin.go peerCreds), copied rather than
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
		cred    *unix.Xucred
		credErr error
	)
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	}); err != nil {
		return 0, false
	}
	if credErr != nil || cred == nil {
		return 0, false
	}
	return int(cred.Uid), true
}

// browserUserRoot is where macOS keeps every browser's profile directory.
func browserUserRoot() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "Application Support"), nil
}

// registerNativeHost has nothing to do on macOS, where a manifest is a file in
// the browser's own NativeMessagingHosts directory.
func registerNativeHost(string, string) error { return nil }

// unregisterNativeHost has nothing to remove on macOS.
func unregisterNativeHost(string) error { return nil }

// registeredNativeHost reports no registry path: macOS has no registry.
func registeredNativeHost(string) (string, error) { return "", nil }
