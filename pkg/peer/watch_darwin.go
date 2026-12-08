//go:build darwin

package peer

import (
	"errors"
	"sync"

	"golang.org/x/sys/unix"
)

// watchDirEvents is the directory watch on macOS: a kqueue with the directory's
// vnode registered, and a user event as the stop signal. A descriptor closed by
// another goroutine that is blocked in Kevent is not guaranteed to wake it, so
// stopping is a trigger the watcher answers by closing its own descriptors.
func watchDirEvents(dir string) (<-chan struct{}, func(), error) {
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	kq, err := unix.Kqueue()
	if err != nil {
		unix.Close(fd)
		return nil, nil, err
	}
	changes := []unix.Kevent_t{
		{Ident: uint64(fd), Filter: unix.EVFILT_VNODE, Flags: unix.EV_ADD | unix.EV_CLEAR,
			Fflags: unix.NOTE_WRITE | unix.NOTE_DELETE | unix.NOTE_RENAME},
		{Ident: 1, Filter: unix.EVFILT_USER, Flags: unix.EV_ADD | unix.EV_CLEAR}, // the stop signal
	}
	now := unix.Timespec{}
	if _, err := unix.Kevent(kq, changes, nil, &now); err != nil {
		unix.Close(kq)
		unix.Close(fd)
		return nil, nil, err
	}

	events := make(chan struct{}, 1)
	// mu is what makes closeWatch safe after the watch ended: only one side
	// ever touches the descriptors, and a trigger posted against a closed
	// kqueue would land on a descriptor number the process has since reused.
	var mu sync.Mutex
	closed := false
	closeWatch := func() {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return
		}
		// The trigger only wakes the loop; the loop closes the descriptors.
		_, _ = unix.Kevent(kq, []unix.Kevent_t{{
			Ident: 1, Filter: unix.EVFILT_USER, Fflags: unix.NOTE_TRIGGER,
		}}, nil, &now)
	}
	go func() {
		defer close(events)
		buf := make([]unix.Kevent_t, 8)
		for {
			n, err := unix.Kevent(kq, nil, buf, nil)
			if err != nil {
				if errors.Is(err, unix.EINTR) {
					continue
				}
				break // the kernel dropped the watch
			}
			end := false
			for i := range buf[:n] {
				switch buf[i].Filter {
				case unix.EVFILT_USER:
					end = true // stop
				case unix.EVFILT_VNODE:
					if buf[i].Fflags&unix.NOTE_DELETE != 0 {
						end = true // the directory is gone: the watch is over
						break
					}
					select {
					case events <- struct{}{}:
					default:
					}
				}
				if end {
					break
				}
			}
			if end {
				break
			}
		}
		mu.Lock()
		closed = true
		unix.Close(kq)
		unix.Close(fd)
		mu.Unlock()
	}()
	return events, closeWatch, nil
}
