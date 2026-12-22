// The rendezvous directory's watch (plan 466): a reader is told when the set of
// records changes instead of looking on a clock. The platform half
// (watch_darwin.go, watch_linux.go, watch_windows.go) reports raw entry changes
// — a record written is a rename, a process leaving is a removal — and this half
// answers the same way on all three: once, after the burst has gone quiet.
package peer

import (
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// watchQuiesce is how long a directory must stay quiet after a change before
// its readers are told: a process registering writes its record and its key,
// and one that leaves removes both, and each of those is an event of its own.
const watchQuiesce = 150 * time.Millisecond

// ErrWatchUnsupported is what a platform without a directory watch answers.
// A caller that gets it is simply not told about changes; there is no clock
// behind it to fall back to.
var ErrWatchUnsupported = errors.New("peer: directory watches are not implemented on this platform")

// WatchDir calls onChange once after each burst of changes to dir's entries —
// files added, replaced or removed — once the burst has gone quiet for
// watchQuiesce, and once more when the watch itself ends because the
// directory went away: a directory that is gone holds nobody, and a reader
// that is told nothing would keep a stale answer (plan 466, review). The
// callback runs on the watcher's goroutine and must not block. ended is closed
// when the watcher stopped on its own — a caller that can re-arm watches it,
// because nothing in this package runs on a clock. stop ends the watch and
// waits for the watcher goroutine to leave; it is safe to call more than once
// and after the watcher has ended, and it never reports a change.
func WatchDir(dir string, onChange func()) (stop func(), ended <-chan struct{}, err error) {
	events, closeWatch, err := watchDirEvents(dir)
	if err != nil {
		return nil, nil, err
	}
	done := make(chan struct{})
	endedCh := make(chan struct{})
	var stopped atomic.Bool
	go func() {
		defer close(done)
		defer close(endedCh)
		timer := time.NewTimer(0)
		if !timer.Stop() {
			<-timer.C
		}
		pending := false
		for {
			select {
			case _, ok := <-events:
				if !ok {
					if !stopped.Load() {
						onChange() // the watch is over: whoever reads now finds another directory
					}
					return
				}
				pending = true
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(watchQuiesce)
			case <-timer.C:
				if pending {
					pending = false
					onChange()
					// Windows' ReadDirectoryChanges does not report the watched
					// directory itself going away and keeps waiting on the dead
					// handle. Every platform promises the watch ends with the
					// directory, so check the one thing the events cannot say
					// once the burst is quiet.
					if _, err := os.Stat(dir); err != nil && os.IsNotExist(err) {
						stopped.Store(true)
						closeWatch()
						return
					}
				}
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			select {
			case <-done:
				return // the watcher already ended and closed its descriptors
			default:
			}
			stopped.Store(true)
			closeWatch()
			<-done
		})
	}, endedCh, nil
}
