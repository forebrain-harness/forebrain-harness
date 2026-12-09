//go:build windows

package tui

import (
	"os"
	"testing"
	"unsafe"
)

// The console record layout the readiness gate reads: INPUT_RECORD is 20
// bytes on x64 and the key record inside it 16, with the character at offset
// 10 and the control-key state at 12. A layout that drifts would make the
// gate read the wrong bytes, and a console with a key waiting would look
// idle.
func TestWindowsConsoleRecordLayout(t *testing.T) {
	if got := unsafe.Sizeof(windowsInputRecord{}); got != 20 {
		t.Fatalf("sizeof(INPUT_RECORD) = %d, want 20", got)
	}
	if got := unsafe.Sizeof(windowsKeyEventRecord{}); got != 16 {
		t.Fatalf("sizeof(KEY_EVENT_RECORD) = %d, want 16", got)
	}
	var rec windowsInputRecord
	checks := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		// The record itself: the event type first, the key record four bytes
		// in, so the whole record is twenty.
		{"EventType", unsafe.Offsetof(rec.EventType), 0},
		{"Event", unsafe.Offsetof(rec.Event), 4},
		// Inside the key record: the flag, the virtual key, the character and
		// the control-key state.
		{"bKeyDown", unsafe.Offsetof(rec.Event.KeyDown), 0},
		{"wVirtualKeyCode", unsafe.Offsetof(rec.Event.VirtualKeyCode), 6},
		{"UnicodeChar", unsafe.Offsetof(rec.Event.UnicodeChar), 10},
		{"dwControlKeyState", unsafe.Offsetof(rec.Event.ControlKeyState), 12},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Fatalf("offsetof(%s) = %d, want %d", c.name, c.got, c.want)
		}
	}
}

// The gate answers for a pipe too: it says so when a byte is waiting and
// says nothing when the pipe is empty. A reader that took the gate for
// "readable" on an empty pipe would block in the read and hold the terminal.
func TestWindowsPollReadableInputFDReportsWaitingPipeBytes(t *testing.T) {
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer pr.Close()
	defer pw.Close()

	ready, err := pollReadableInputFD(int(pr.Fd()), 50)
	if err != nil {
		t.Fatalf("poll an empty pipe: %v", err)
	}
	if ready {
		t.Fatal("an empty pipe reported ready")
	}
	if _, err := pw.Write([]byte("x")); err != nil {
		t.Fatalf("write: %v", err)
	}
	ready, err = pollReadableInputFD(int(pr.Fd()), 50)
	if err != nil {
		t.Fatalf("poll a pipe with a byte: %v", err)
	}
	if !ready {
		t.Fatal("a pipe with a byte waiting reported nothing to read")
	}
}
