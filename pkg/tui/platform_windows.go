//go:build windows

package tui

import (
	"context"
	"fmt"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// canGateTerminalReads is false on Windows: the surfaces that need the
// terminal to themselves — the /connect panel and the sign-in wait — are
// skipped there. The background reader keeps the terminal instead and hands
// its bytes to the modal that owns the input (see rawSelector.readModalByte).
const canGateTerminalReads = false

// The Win32 console input records, in the layout the console itself uses:
// INPUT_RECORD is 20 bytes on x64 and the key record inside it 16, with the
// character at offset 10 and the control-key state at 12 — the layout
// wincon.h describes. TestWindowsConsoleRecordLayout pins the sizes.
const (
	windowsKeyEvent   = 1
	windowsMouseEvent = 2
)

type windowsKeyEventRecord struct {
	KeyDown         uint32
	RepeatCount     uint16
	VirtualKeyCode  uint16
	VirtualScanCode uint16
	UnicodeChar     uint16
	ControlKeyState uint32
}

type windowsInputRecord struct {
	EventType uint16
	_         uint16
	Event     windowsKeyEventRecord
}

// producesBytes reports whether this record reaches the reader as bytes. A
// key release carries none, and neither does a focus or resize event; a mouse
// does, as the escape sequence the console writes for it.
func (r *windowsInputRecord) producesBytes() bool {
	switch r.EventType {
	case windowsKeyEvent:
		if r.Event.KeyDown == 0 {
			return false
		}
		if r.Event.UnicodeChar != 0 {
			return true
		}
		return windowsVirtualKeyCarriesBytes(r.Event.VirtualKeyCode)
	case windowsMouseEvent:
		return true
	}
	return false
}

// windowsVirtualKeyCarriesBytes reports whether a key with no character of
// its own still reaches the reader: the console turns the navigation and
// function keys into escape sequences.
func windowsVirtualKeyCarriesBytes(vk uint16) bool {
	switch vk {
	case 0x21, 0x22, // page up, page down
		0x23, 0x24, // end, home
		0x25, 0x26, 0x27, 0x28, // left, up, right, down
		0x2D, 0x2E: // insert, delete
		return true
	}
	return vk >= 0x70 && vk <= 0x87 // F1 through F24
}

// pollReadableInputFD reports whether the terminal has input waiting, without
// consuming it. The Unix variant uses unix.Poll to gate Reads so a paused raw
// selector session is not racing against the background reader; Windows needs
// the same gate, and the console answers it with its records.
//
// The wait matters as much as the answer: callers pass a timeout because they
// are asking "will a byte arrive within this window" — the bare-Esc detector
// waits 60 ms for a sequence's continuation, and the reader loop polls to keep
// its pause handshake alive. Answering "no" the instant the buffer looks empty
// would turn that window into zero (every Esc became an interrupt, a split
// escape sequence was cut apart) and would spin the reader at full CPU. So a
// console waits on the handle's input events, and a pipe peeks until the
// deadline.
//
// The records are what makes the console answer true: the console buffer holds
// key releases and focus events beside the keys that carry bytes, and a read
// that found only a release would block until the next key. So the answer is
// "readable" only when a record that carries bytes is waiting.
func pollReadableInputFD(fd int, timeoutMs int) (bool, error) {
	h := windows.Handle(uintptr(fd))
	if h == 0 || h == windows.InvalidHandle {
		return true, nil
	}
	if timeoutMs < 0 {
		timeoutMs = 0
	}
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err == nil {
		// WaitForSingleObject on the console's input handle signals when input
		// records are available; a write of only non-byte records (a release,
		// a focus event) wakes it without making the console readable, so the
		// wait repeats for the rest of the window.
		for {
			ready, err := consoleInputReady(h)
			if err != nil {
				return false, err
			}
			if ready {
				return true, nil
			}
			remaining := time.Until(deadline)
			if timeoutMs <= 0 || remaining <= 0 {
				return false, nil
			}
			waitMs := uint32(remaining / time.Millisecond)
			if waitMs == 0 {
				waitMs = 1
			}
			event, err := windows.WaitForSingleObject(h, waitMs)
			if err != nil {
				return false, err
			}
			if event == uint32(windows.WAIT_TIMEOUT) {
				return false, nil
			}
			// The handle stays signaled while only non-byte records (a key
			// release, a focus event) wait in the buffer: yield for a tick
			// before looking again rather than spinning on a signaled handle.
			time.Sleep(time.Millisecond)
		}
	}
	var avail uint32
	if err := peekNamedPipeBytes(h, &avail); err != nil {
		// Not a pipe either: the caller falls back to a blocking read, whose
		// own blocking is the wait.
		return true, nil
	}
	for {
		if avail > 0 {
			return true, nil
		}
		remaining := time.Until(deadline)
		if timeoutMs <= 0 || remaining <= 0 {
			return false, nil
		}
		// PeekNamedPipe has no wait of its own; a short sleep keeps the window
		// honest without spinning.
		sleep := remaining
		if sleep > time.Millisecond {
			sleep = time.Millisecond
		}
		time.Sleep(sleep)
		if err := peekNamedPipeBytes(h, &avail); err != nil {
			return true, nil
		}
	}
}

// consoleInputReady reports whether the console's input buffer holds a record
// that carries bytes. The records stay in the buffer: the reader consumes them
// when it reads, and a key that arrives in the meantime is not thrown away.
func consoleInputReady(h windows.Handle) (bool, error) {
	var count uint32
	if err := windows.GetNumberOfConsoleInputEvents(h, &count); err != nil {
		return false, err
	}
	if count == 0 {
		return false, nil
	}
	size := int(unsafe.Sizeof(windowsInputRecord{}))
	records := make([]byte, int(count)*size)
	var read uint32
	if err := peekConsoleInput(h, records, &read); err != nil {
		return false, err
	}
	for i := 0; i < int(read); i++ {
		rec := (*windowsInputRecord)(unsafe.Pointer(&records[i*size]))
		if rec.producesBytes() {
			return true, nil
		}
	}
	return false, nil
}

var (
	windowsKernel32           = windows.NewLazySystemDLL("kernel32.dll")
	procPeekConsoleInput      = windowsKernel32.NewProc("PeekConsoleInputW")
	procPeekNamedPipeByteSize = windowsKernel32.NewProc("PeekNamedPipe")
)

// peekConsoleInput reads the console's pending records without taking them
// out of the buffer.
func peekConsoleInput(h windows.Handle, records []byte, read *uint32) error {
	count := uintptr(len(records) / int(unsafe.Sizeof(windowsInputRecord{})))
	if count == 0 {
		*read = 0
		return nil
	}
	r, _, err := procPeekConsoleInput.Call(uintptr(h),
		uintptr(unsafe.Pointer(&records[0])), count, uintptr(unsafe.Pointer(read)))
	if r == 0 {
		return err
	}
	return nil
}

// peekNamedPipeBytes reports how many bytes a pipe holds.
func peekNamedPipeBytes(h windows.Handle, avail *uint32) error {
	r, _, err := procPeekNamedPipeByteSize.Call(uintptr(h),
		0, 0, 0, uintptr(unsafe.Pointer(avail)), 0)
	if r == 0 {
		return err
	}
	return nil
}

// attachProcessStderr points the process's stderr at path: a panic's trace and
// a C library's complaint reach the file even if the Go side is already dying.
// The returned func puts the previous console handle back and closes the file.
func attachProcessStderr(path string) func() {
	lf, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return func() {}
	}
	prevH, ghErr := windows.GetStdHandle(windows.STD_ERROR_HANDLE)
	if ghErr != nil {
		prevH = windows.Handle(os.Stderr.Fd())
	}
	if prevH == 0 || prevH == windows.InvalidHandle {
		if cerr := lf.Close(); cerr != nil {
			return func() {}
		}
		return func() {}
	}
	logH := windows.Handle(lf.Fd())
	if err := windows.SetStdHandle(windows.STD_ERROR_HANDLE, logH); err != nil {
		if cerr := lf.Close(); cerr != nil {
			return func() {}
		}
		return func() {}
	}
	prevStderr := os.Stderr
	os.Stderr = lf
	return func() {
		rerr := windows.SetStdHandle(windows.STD_ERROR_HANDLE, prevH)
		os.Stderr = prevStderr
		cerr := lf.Close()
		if rerr != nil || cerr != nil {
			if _, werr := fmt.Fprintf(prevStderr, "forebrain: stderr restore: setStd=%v closeLog=%v\n", rerr, cerr); werr != nil {
				return
			}
		}
	}
}

// watchTerminalResize repaints the viewport when the terminal size changes.
// Windows has no SIGWINCH, so this polls the terminal dimensions at a low
// cadence and repaints only when they differ from the last observed size. The
// repaint itself is mutex-guarded in the renderer. No-op for the
// non-interactive renderer (ViewportResize returns early when viewportMode is
// off).
func watchTerminalResize(ctx context.Context, renderer *Renderer) {
	if renderer == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		lastW, lastH := termWidthOrDefault(), termHeightOrDefault()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				w, h := termWidthOrDefault(), termHeightOrDefault()
				if w != lastW || h != lastH {
					lastW, lastH = w, h
					renderer.ViewportResize()
				}
			}
		}
	}()
}

func (s *rawTerminalSession) FlushInput() error {
	if s == nil {
		return nil
	}
	return windows.FlushConsoleInputBuffer(windows.Handle(uintptr(s.fd)))
}
