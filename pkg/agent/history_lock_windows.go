//go:build windows

package agent

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// acquireHistoryLock takes the ledger's cross-process lock: an exclusive lock
// on the first byte of a file beside the ledger, which Windows releases once the
// last handle to it closes, so a crashed process never leaves a ledger locked.
// The wait is bounded on purpose -- a subagent's whole life must not hang
// behind another process's compaction -- and a caller that times out appends
// anyway and repairs the race itself.
//
// The lock lives beside the ledger rather than in it, so replacing the ledger
// never replaces the lock.
func acquireHistoryLock(workspaceRoot string) (release func(), err error) {
	file, err := os.OpenFile(historyPath(workspaceRoot)+".lock", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	handle := windows.Handle(file.Fd())
	const lockBytes = 1
	deadline := time.Now().Add(historyLockWait)
	for {
		lockErr := windows.LockFileEx(handle,
			windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
			0, lockBytes, 0, &windows.Overlapped{})
		if lockErr == nil {
			return func() {
				_ = windows.UnlockFileEx(handle, 0, lockBytes, 0, &windows.Overlapped{})
				_ = file.Close()
			}, nil
		}
		if !errors.Is(lockErr, windows.ERROR_LOCK_VIOLATION) && !errors.Is(lockErr, windows.ERROR_IO_PENDING) {
			_ = file.Close()
			return nil, lockErr
		}
		if !time.Now().Before(deadline) {
			_ = file.Close()
			return nil, errHistoryLockBusy
		}
		time.Sleep(historyLockPoll)
	}
}
