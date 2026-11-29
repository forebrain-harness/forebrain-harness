//go:build !windows

package gateway

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// errLoginLockHeld is the cross-process half of the one-login-per-machine rule:
// the loopback ports and a device code are fixed resources, so two app-server
// windows sharing one home must not both drive a flow.
var errLoginLockHeld = errors.New("another login is in progress on this machine")

// loginLock is a released-on-exit advisory lock: the kernel drops it the moment
// the process dies, so a crashed window never leaves the machine locked.
type loginLock struct {
	file *os.File
}

func acquireLoginLock(path string) (*loginLock, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return nil, errLoginLockHeld
		}
		return nil, err
	}
	return &loginLock{file: file}, nil
}

func (l *loginLock) release() {
	if l == nil || l.file == nil {
		return
	}
	_ = unix.Flock(int(l.file.Fd()), unix.LOCK_UN)
	_ = l.file.Close()
	l.file = nil
}
