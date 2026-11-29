//go:build windows

package gateway

import (
	"errors"

	"golang.org/x/sys/windows"
)

// errLoginLockHeld is the cross-process half of the one-login-per-machine rule;
// see login_lock_unix.go for why the loopback ports cannot be shared.
var errLoginLockHeld = errors.New("another login is in progress on this machine")

// loginLock is a named mutex. Windows abandons a mutex when its last handle
// closes, so a crashed window does not leave the machine locked.
type loginLock struct {
	handle windows.Handle
}

func acquireLoginLock(_ string) (*loginLock, error) {
	name, err := windows.UTF16PtrFromString("Local\\forebrain-app-server-login")
	if err != nil {
		return nil, err
	}
	const synchronize = 0x00100000
	existing, err := windows.OpenMutex(synchronize, false, name)
	if err == nil {
		_ = windows.CloseHandle(existing)
		return nil, errLoginLockHeld
	}
	sa := windows.SecurityAttributes{}
	created, err := windows.CreateMutex(&sa, false, name)
	if err != nil && windows.GetLastError() != windows.ERROR_ALREADY_EXISTS {
		return nil, err
	}
	if created == 0 {
		return nil, errLoginLockHeld
	}
	const waitObject0 = 0
	if event, _ := windows.WaitForSingleObject(created, 0); event != waitObject0 {
		_ = windows.CloseHandle(created)
		return nil, errLoginLockHeld
	}
	return &loginLock{handle: created}, nil
}

func (l *loginLock) release() {
	if l == nil || l.handle == 0 {
		return
	}
	_ = windows.ReleaseMutex(l.handle)
	_ = windows.CloseHandle(l.handle)
	l.handle = 0
}
