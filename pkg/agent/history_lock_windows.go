//go:build windows

package agent

// Windows takes no ledger lock here, so it never compacts: replacing the
// ledger under another process's append needs a lock both sides agree on, and
// an append that runs without one can land in an inode no reader opens again.
// Windows keeps the tail scan and an append-only ledger.
//
// This half could not be compiled on the machine it was written on (a
// CGO-less windows build of this repository fails on an unrelated dependency),
// so it deliberately does the smallest correct thing and names no Windows API.
func acquireHistoryLock(workspaceRoot string) (release func(), err error) {
	return nil, errHistoryLockUnsupported
}
