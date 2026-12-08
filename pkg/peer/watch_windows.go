//go:build windows

package peer

import (
	"errors"
	"sync"

	"golang.org/x/sys/windows"
)

// watchBufferSize is the largest buffer ReadDirectoryChanges accepts, and so
// the size used here: a burst bigger than it is reported as an overflow, which
// this file treats as "something changed".
const watchBufferSize = 64 << 10

// watchDirEvents is the directory watch on Windows: ReadDirectoryChanges
// overlapped on a directory handle, and a manual-reset event as the stop
// signal. A handle another goroutine closes while an overlapped call is pending
// is not a cancellation, so stopping asks the kernel to cancel and then waits
// the cancellation out — the OVERLAPPED must not be reused while the kernel may
// still write to it.
func watchDirEvents(dir string) (<-chan struct{}, func(), error) {
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return nil, nil, err
	}
	handle, err := windows.CreateFile(
		path,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED,
		0,
	)
	if err != nil {
		return nil, nil, err
	}
	changed, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(handle)
		return nil, nil, err
	}
	stop, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(handle)
		windows.CloseHandle(changed)
		return nil, nil, err
	}

	events := make(chan struct{}, 1)
	// mu is what makes closeWatch safe after the watch ended: only one side
	// ever touches the handles, and a SetEvent on a closed handle's value would
	// signal whatever the process opened next.
	var mu sync.Mutex
	closed := false
	closeWatch := func() {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return
		}
		// The event only wakes the loop; the loop closes the handles.
		_ = windows.SetEvent(stop)
	}
	const mask = windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME |
		windows.FILE_NOTIFY_CHANGE_LAST_WRITE | windows.FILE_NOTIFY_CHANGE_SIZE
	go func() {
		defer close(events)
		buf := make([]byte, watchBufferSize)
		for {
			overlapped := new(windows.Overlapped)
			overlapped.HEvent = changed
			err := windows.ReadDirectoryChanges(handle, &buf[0], uint32(len(buf)), false, mask, nil, overlapped, 0)
			if err != nil && !errors.Is(err, windows.ERROR_IO_PENDING) {
				break
			}
			which, err := windows.WaitForMultipleObjects([]windows.Handle{changed, stop}, false, windows.INFINITE)
			if err != nil {
				break
			}
			var transferred uint32
			if which == uint32(windows.WAIT_OBJECT_0)+1 {
				// Stop: cancel it, and wait the cancellation out so the kernel
				// is done with this OVERLAPPED before the loop returns.
				if err := windows.CancelIoEx(handle, overlapped); err != nil && !errors.Is(err, windows.ERROR_NOT_FOUND) {
					break
				}
				_ = windows.GetOverlappedResult(handle, overlapped, &transferred, true)
				break
			}
			// An overflow is still a change — the buffer cannot say which ones.
			err = windows.GetOverlappedResult(handle, overlapped, &transferred, false)
			if err != nil && !errors.Is(err, windows.ERROR_NOTIFY_ENUM_DIR) {
				// A directory that went away, or a handle the kernel dropped:
				// the watch is over, as it is on the other two platforms.
				break
			}
			select {
			case events <- struct{}{}:
			default:
			}
		}
		mu.Lock()
		closed = true
		windows.CloseHandle(handle)
		windows.CloseHandle(changed)
		windows.CloseHandle(stop)
		mu.Unlock()
	}()
	return events, closeWatch, nil
}
