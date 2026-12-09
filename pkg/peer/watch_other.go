//go:build !darwin && !linux && !windows

package peer

// watchDirEvents is the answer on a platform this package does not ship on: a
// directory watch is not implemented, and the caller simply is not told. The
// three release platforms — macOS, Linux and Windows — each have a real
// implementation; nothing is downgraded here that ships.
func watchDirEvents(string) (<-chan struct{}, func(), error) {
	return nil, nil, ErrWatchUnsupported
}
