//go:build linux

package peer

import (
	"errors"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

// watchDirEvents is the directory watch on Linux: an inotify watch on the
// directory, and a pipe as the stop signal. A read blocked on a descriptor
// another goroutine closes does not wake up, so stopping is a byte in the pipe
// that the watcher answers by closing its own descriptors.
func watchDirEvents(dir string) (<-chan struct{}, func(), error) {
	infd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return nil, nil, err
	}
	mask := uint32(unix.IN_CREATE | unix.IN_MOVED_TO | unix.IN_DELETE | unix.IN_MODIFY |
		unix.IN_CLOSE_WRITE | unix.IN_DELETE_SELF | unix.IN_MOVE_SELF)
	if _, err := unix.InotifyAddWatch(infd, dir, mask); err != nil {
		unix.Close(infd)
		return nil, nil, err
	}
	var pipe [2]int
	if err := unix.Pipe2(pipe[:], unix.O_CLOEXEC|unix.O_NONBLOCK); err != nil {
		unix.Close(infd)
		return nil, nil, err
	}
	r, w := pipe[0], pipe[1]

	events := make(chan struct{}, 1)
	// mu is what makes closeWatch safe after the watch ended: only one side
	// ever touches the descriptors, and a byte written to a closed pipe's
	// descriptor number would land on whatever the process opened next.
	var mu sync.Mutex
	closed := false
	closeWatch := func() {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return
		}
		// The byte only wakes the loop; the loop closes the descriptors.
		_, _ = unix.Write(w, []byte{1})
	}
	go func() {
		defer close(events)
		buf := make([]byte, 4096)
		maxfd := int(infd)
		if r > maxfd {
			maxfd = r
		}
		for {
			var set unix.FdSet
			set.Set(int(infd))
			set.Set(r)
			if _, err := unix.Select(maxfd+1, &set, nil, nil, nil); err != nil {
				if errors.Is(err, unix.EINTR) {
					continue
				}
				break
			}
			if set.IsSet(r) {
				break // stop
			}
			if !set.IsSet(int(infd)) {
				continue
			}
			n, err := unix.Read(infd, buf)
			if err != nil {
				if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EINTR) {
					continue
				}
				break // the kernel dropped the watch
			}
			end := false
			for offset := 0; offset+unix.SizeofInotifyEvent <= n; {
				ev := (*unix.InotifyEvent)(unsafe.Pointer(&buf[offset]))
				offset += unix.SizeofInotifyEvent + int(ev.Len)
				if ev.Mask&(unix.IN_DELETE_SELF|unix.IN_MOVE_SELF|unix.IN_IGNORED) != 0 {
					end = true // the directory is gone: the watch is over
					break
				}
			}
			if end {
				break
			}
			select {
			case events <- struct{}{}:
			default:
			}
		}
		mu.Lock()
		closed = true
		unix.Close(infd)
		unix.Close(r)
		unix.Close(w)
		mu.Unlock()
	}()
	return events, closeWatch, nil
}
