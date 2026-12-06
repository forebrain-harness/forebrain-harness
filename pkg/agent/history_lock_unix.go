//go:build !windows

package agent

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// acquireHistoryLock takes the ledger's cross-process lock: an advisory flock
// the kernel drops the moment the process dies, so a crashed process never
// leaves a ledger locked. The wait is bounded on purpose -- a subagent's whole
// life must not hang behind another process's compaction -- and a caller that
// times out appends anyway and repairs the race itself.
//
// The lock lives beside the ledger rather than in it, so replacing the ledger
// never replaces the lock.
func acquireHistoryLock(workspaceRoot string) (release func(), err error) {
	file, err := os.OpenFile(historyPath(workspaceRoot)+".lock", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(historyLockWait)
	for {
		lockErr := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if lockErr == nil {
			return func() {
				_ = unix.Flock(int(file.Fd()), unix.LOCK_UN)
				_ = file.Close()
			}, nil
		}
		if !errors.Is(lockErr, unix.EWOULDBLOCK) && !errors.Is(lockErr, unix.EAGAIN) {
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
