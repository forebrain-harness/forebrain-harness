package tui

import (
	"bytes"
	"context"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/mattn/go-runewidth"
	"github.com/stretchr/testify/require"
)

type testRawInputHistoryStore struct {
	history []string
}

func (s testRawInputHistoryStore) Load() ([]string, error) {
	return append([]string(nil), s.history...), nil
}

func (testRawInputHistoryStore) Append(string) error { return nil }

func drainInteractiveInputSeedQueue() {
	for {
		select {
		case <-interactiveInputSeedCh:
		default:
			return
		}
	}
}

func nextNonDraftEvent(t *testing.T, events <-chan inputEvent) inputEvent {
	t.Helper()
	for {
		ev, ok := <-events
		if !ok {
			t.Fatal("expected input event, channel closed")
		}
		if ev.kind == inputEventDraft {
			continue
		}
		return ev
	}
}

func TestReadRawInputEventsSlashEmitsDraftEvent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
	if _, err := w.Write([]byte("/")); err != nil {
		t.Fatalf("write slash: %v", err)
	}
	var draft inputEvent
	for {
		ev, ok := <-events
		if !ok {
			t.Fatal("channel closed before draft event")
		}
		if ev.kind == inputEventDraft {
			draft = ev
			break
		}
	}
	if draft.draft != "/" {
		t.Fatalf("expected draft %q, got %q", "/", draft.draft)
	}
	_ = w.Close()
}

func TestReadRawInputEventsShiftTabEmitsTogglePlanMode(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
	if _, err := w.Write([]byte{0x1b, '[', 'Z'}); err != nil {
		t.Fatalf("write shift-tab: %v", err)
	}
	ev := nextNonDraftEvent(t, events)
	if ev.kind != inputEventHotkey || ev.hotkey != hotkeyCycleMode {
		t.Fatalf("expected toggle-plan-mode hotkey, got %#v", ev)
	}
	_ = w.Close()
}

func TestReadRawInputEventsEmitsTerminalFocusChanges(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
	if _, err := w.Write([]byte("\x1b[O\x1b[I")); err != nil {
		t.Fatalf("write focus reports: %v", err)
	}
	if ev := nextNonDraftEvent(t, events); ev.kind != inputEventFocusLost {
		t.Fatalf("first focus event = %#v, want focus lost", ev)
	}
	if ev := nextNonDraftEvent(t, events); ev.kind != inputEventFocusGained {
		t.Fatalf("second focus event = %#v, want focus gained", ev)
	}
	_ = w.Close()
}

func TestReadRawInputEventsEmitsTabQueueFollowUpHotkey(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
	if _, err := w.Write([]byte{0x09}); err != nil {
		t.Fatalf("write tab: %v", err)
	}
	select {
	case ev := <-events:
		if ev.kind != inputEventHotkey || ev.hotkey != hotkeyQueueFollowUp {
			t.Fatalf("expected tab to emit queue-follow-up hotkey, got %#v", ev)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("expected tab queue-follow-up hotkey")
	}
	_ = w.Close()
}

func TestReadRawInputEventsEmitsShiftLeftEditLastQueuedHotkey(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
	if _, err := w.Write([]byte{0x1b, '[', '1', ';', '2', 'D'}); err != nil {
		t.Fatalf("write shift-left: %v", err)
	}
	ev := nextNonDraftEvent(t, events)
	if ev.kind != inputEventHotkey || ev.hotkey != hotkeyEditLastQueued {
		t.Fatalf("expected edit-last-queued hotkey, got %#v", ev)
	}
	_ = w.Close()
}

func TestAltArrowDirection(t *testing.T) {
	cases := []struct {
		name string
		seq  []byte
		want int
	}{
		{"xterm-alt-up", []byte{0x1b, '[', '1', ';', '3', 'A'}, -1},
		{"xterm-alt-down", []byte{0x1b, '[', '1', ';', '3', 'B'}, 1},
		{"meta-alt-up", []byte{0x1b, 0x1b, '[', 'A'}, -1},
		{"meta-alt-down", []byte{0x1b, 0x1b, '[', 'B'}, 1},
		{"meta-alt-up-application", []byte{0x1b, 0x1b, 'O', 'A'}, -1},
		{"meta-alt-down-application", []byte{0x1b, 0x1b, 'O', 'B'}, 1},
		{"kitty-alt-up", []byte("\x1b[57352;3u"), -1},
		{"kitty-alt-down", []byte("\x1b[57353;3u"), 1},
		{"plain-up", []byte{0x1b, '[', 'A'}, 0},
		{"plain-down", []byte{0x1b, '[', 'B'}, 0},
		{"shift-up", []byte{0x1b, '[', '1', ';', '2', 'A'}, 0},
		{"empty", nil, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := altArrowDirection(tc.seq); got != tc.want {
				t.Fatalf("altArrowDirection(%q) = %d, want %d", tc.seq, got, tc.want)
			}
		})
	}
}

func TestReadRawInputEventsAltArrowEmitsAnchorHotkeys(t *testing.T) {
	cases := []struct {
		name string
		seq  []byte
		want inputHotkey
	}{
		{"xterm-alt-up", []byte{0x1b, '[', '1', ';', '3', 'A'}, hotkeyAnchorPrev},
		{"xterm-alt-down", []byte{0x1b, '[', '1', ';', '3', 'B'}, hotkeyAnchorNext},
		{"meta-alt-up", []byte{0x1b, 0x1b, '[', 'A'}, hotkeyAnchorPrev},
		{"meta-alt-down", []byte{0x1b, 0x1b, '[', 'B'}, hotkeyAnchorNext},
		{"meta-alt-up-application", []byte{0x1b, 0x1b, 'O', 'A'}, hotkeyAnchorPrev},
		{"meta-alt-down-application", []byte{0x1b, 0x1b, 'O', 'B'}, hotkeyAnchorNext},
		{"kitty-alt-up", []byte("\x1b[57352;3u"), hotkeyAnchorPrev},
		{"kitty-alt-down", []byte("\x1b[57353;3u"), hotkeyAnchorNext},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatalf("pipe error: %v", err)
			}
			defer r.Close()

			events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
			if _, err := w.Write(tc.seq); err != nil {
				t.Fatalf("write sequence: %v", err)
			}
			ev := nextNonDraftEvent(t, events)
			if ev.kind != inputEventHotkey || ev.hotkey != tc.want {
				t.Fatalf("expected hotkey %q, got %#v", tc.want, ev)
			}
			_ = w.Close()
		})
	}
}

func TestReadRawInputEventsCtrlOEmitsOpenAnchorsHotkey(t *testing.T) {
	readCtrlO := func(t *testing.T) inputEvent {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatalf("pipe error: %v", err)
		}
		defer r.Close()

		events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
		if _, err := w.Write([]byte{0x0f}); err != nil {
			t.Fatalf("write ctrl-o: %v", err)
		}
		ev := nextNonDraftEvent(t, events)
		_ = w.Close()
		return ev
	}

	t.Run("plain", func(t *testing.T) {
		ev := readCtrlO(t)
		if ev.kind != inputEventHotkey || ev.hotkey != hotkeyOpenAnchors {
			t.Fatalf("Ctrl+O = %#v, want hotkeyOpenAnchors", ev)
		}
	})
	t.Run("panel open", func(t *testing.T) {
		setUIPanelActive(true)
		t.Cleanup(func() { setUIPanelActive(false) })
		ev := readCtrlO(t)
		if ev.kind != inputEventHotkey || ev.hotkey != hotkeyOpenAnchors {
			t.Fatalf("Ctrl+O with a panel open = %#v, want hotkeyOpenAnchors", ev)
		}
	})
	t.Run("read-only composer", func(t *testing.T) {
		composerReadOnly.Store(true)
		t.Cleanup(func() { composerReadOnly.Store(false) })
		ev := readCtrlO(t)
		if ev.kind != inputEventHotkey || ev.hotkey != hotkeyOpenAnchors {
			t.Fatalf("Ctrl+O with a read-only composer = %#v, want hotkeyOpenAnchors", ev)
		}
	})
}

// TestReadRawInputEventsCtrlUDEmitsAnchorHotkeys pins the default anchor-step
// pair: Ctrl+U (0x15) and Ctrl+D (0x04) arrive as plain control bytes on every
// terminal — including macOS Terminal.app, which drops the Option modifier
// from arrows — and step to the previous / next session anchor. They are
// navigation, so they pass the read-only composer gate; an open panel owns the
// keys and drops them.
func TestReadRawInputEventsCtrlUDEmitsAnchorHotkeys(t *testing.T) {
	read := func(t *testing.T, b byte) inputEvent {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatalf("pipe error: %v", err)
		}
		defer r.Close()

		events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
		if _, err := w.Write([]byte{b}); err != nil {
			t.Fatalf("write %#x: %v", b, err)
		}
		ev := nextNonDraftEvent(t, events)
		_ = w.Close()
		return ev
	}

	cases := []struct {
		name string
		b    byte
		want inputHotkey
	}{
		{"ctrl-u", 0x15, hotkeyAnchorPrev},
		{"ctrl-d", 0x04, hotkeyAnchorNext},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev := read(t, tc.b)
			if ev.kind != inputEventHotkey || ev.hotkey != tc.want {
				t.Fatalf("%s = %#v, want hotkey %q", tc.name, ev, tc.want)
			}
		})
		t.Run(tc.name+" read-only composer", func(t *testing.T) {
			composerReadOnly.Store(true)
			t.Cleanup(func() { composerReadOnly.Store(false) })
			ev := read(t, tc.b)
			if ev.kind != inputEventHotkey || ev.hotkey != tc.want {
				t.Fatalf("%s with a read-only composer = %#v, want hotkey %q", tc.name, ev, tc.want)
			}
		})
	}
	t.Run("panel open drops it", func(t *testing.T) {
		setUIPanelActive(true)
		t.Cleanup(func() { setUIPanelActive(false) })
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatalf("pipe error: %v", err)
		}
		defer r.Close()
		events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
		if _, err := w.Write([]byte{0x15, 0x04}); err != nil {
			t.Fatalf("write ctrl-u/d: %v", err)
		}
		for _, ev := range collectRawInputEvents(t, events, 120*time.Millisecond) {
			if ev.kind == inputEventHotkey && (ev.hotkey == hotkeyAnchorPrev || ev.hotkey == hotkeyAnchorNext) {
				t.Fatalf("panel open: Ctrl+U/D emitted %q; the panel owns the keys", ev.hotkey)
			}
		}
		_ = w.Close()
	})
}

func TestReadRawInputEventsAltEnterInsertsNewline(t *testing.T) {
	for name, seq := range map[string][]byte{
		"esc-cr": {0x1b, '\r'},
		"esc-lf": {0x1b, '\n'},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatalf("pipe error: %v", err)
			}
			defer r.Close()

			events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
			if _, err := w.Write([]byte("ab")); err != nil {
				t.Fatalf("write ab: %v", err)
			}
			time.Sleep(20 * time.Millisecond)
			if _, err := w.Write(seq); err != nil {
				t.Fatalf("write alt+enter: %v", err)
			}
			time.Sleep(20 * time.Millisecond)
			if _, err := w.Write([]byte("cd")); err != nil {
				t.Fatalf("write cd: %v", err)
			}
			time.Sleep(20 * time.Millisecond)
			_ = w.Close()

			var lastDraft string
			for ev := range events {
				if ev.kind == inputEventLine {
					t.Fatalf("alt+enter must not submit, got line event %q", ev.line)
				}
				if ev.kind == inputEventHotkey && ev.hotkey == hotkeyEscapeInterrupt {
					t.Fatal("alt+enter must not emit escape-interrupt hotkey")
				}
				if ev.kind == inputEventDraft {
					lastDraft = ev.draft
				}
			}
			if lastDraft != "ab\ncd" {
				t.Fatalf("final draft = %q, want %q", lastDraft, "ab\ncd")
			}
		})
	}
}

// TestReadRawInputEventsBareLFInsertsNewline covers the macOS Terminal.app
// Option+Enter case: with "Use Option as Meta key" off (the default), the
// terminal emits a bare LF (0x0a, same as Ctrl+J) with no ESC prefix. That must
// insert a newline into the draft, not submit.
func TestReadRawInputEventsBareLFInsertsNewline(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
	if _, err := w.Write([]byte("ab")); err != nil {
		t.Fatalf("write ab: %v", err)
	}
	time.Sleep(typedPause())
	if _, err := w.Write([]byte{'\n'}); err != nil { // Ctrl+J / Terminal.app Option+Enter
		t.Fatalf("write LF: %v", err)
	}
	time.Sleep(typedPause())
	if _, err := w.Write([]byte("cd")); err != nil {
		t.Fatalf("write cd: %v", err)
	}
	time.Sleep(typedPause())
	_ = w.Close()

	var lastDraft string
	for ev := range events {
		if ev.kind == inputEventLine {
			t.Fatalf("bare LF must not submit, got line event %q", ev.line)
		}
		if ev.kind == inputEventDraft {
			lastDraft = ev.draft
		}
	}
	if lastDraft != "ab\ncd" {
		t.Fatalf("final draft = %q, want %q", lastDraft, "ab\ncd")
	}
}

func TestReadRawInputEventsSlashFollowedByCharEmitsDrafts(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
	if _, err := w.Write([]byte("/")); err != nil {
		t.Fatalf("write slash: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	if _, err := w.Write([]byte("m")); err != nil {
		t.Fatalf("write m: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	_ = w.Close()

	var drafts []string
	for ev := range events {
		if ev.kind == inputEventDraft {
			drafts = append(drafts, ev.draft)
		}
	}
	if len(drafts) < 2 {
		t.Fatalf("expected at least 2 draft events, got %d: %v", len(drafts), drafts)
	}
	if drafts[0] != "/" {
		t.Fatalf("first draft = %q, want %q", drafts[0], "/")
	}
	if drafts[1] != "/m" {
		t.Fatalf("second draft = %q, want %q", drafts[1], "/m")
	}
}

func TestPauseAndResumeInteractiveInputRead(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pauseInteractiveInputRead()
	started := make(chan struct{})
	done := make(chan struct {
		paused bool
		ok     bool
	}, 1)
	go func() {
		close(started)
		paused, ok := waitIfInteractiveInputPaused(ctx)
		done <- struct {
			paused bool
			ok     bool
		}{paused: paused, ok: ok}
	}()
	<-started
	time.Sleep(2 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("wait returned before resume")
	default:
	}
	resumeInteractiveInputRead()
	res := <-done
	if !res.ok || !res.paused {
		t.Fatal("expected wait to return true after resume")
	}
}

func TestReadRawInputEventsProcessesPausedHotkeyAfterResume(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pauseInteractiveInputRead()
	defer resumeInteractiveInputRead()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()

	var out bytes.Buffer
	events := readRawInputEvents(ctx, r, &out, stubRawInputController{}, testRawInputHistoryStore{})
	received := make(chan string, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ev := range events {
			if ev.kind == inputEventHotkey && ev.hotkey == hotkeyBackground {
				select {
				case received <- "background hotkey":
				default:
				}
				return
			}
			if ev.kind == inputEventDone {
				return
			}
		}
	}()

	if _, err := w.Write([]byte{0x02}); err != nil {
		t.Fatalf("write hotkey: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	resumeInteractiveInputRead()
	if err := w.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for raw input reader to finish")
	}
	select {
	case msg := <-received:
		// After resume, the hotkey byte is processed normally.
		_ = msg
	default:
		t.Fatal("expected background hotkey to be processed after resume")
	}
}

// TestPauseAckSucceedsWhileInnerReaderBlockedOnReadCh reproduces the freeze
// that occurs after multiple tool-approval overlays. The inner reader goroutine
// can get stuck on <-ackCh when the middle goroutine is blocked sending an
// event on the unbuffered ch channel because the main event loop is busy
// rendering. Without the fix, the inner goroutine never reaches its top-of-loop
// pause check, pauseInteractiveInputReadAndWait times out, and the overlay's
// readKey races with the inner goroutine for stdin bytes — causing the TUI to
// freeze.
func TestPauseAckSucceedsWhileInnerReaderBlockedOnReadCh(t *testing.T) {
	if !canGateTerminalReads {
		// The pause handshake exists only where a blocked read can be gated:
		// this platform keeps the reader on the terminal and hands its bytes
		// to the modal instead, so there is nothing to acknowledge.
		t.Skip("terminal reads cannot be gated on readiness on this platform")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Ensure clean pause state, and put it back however the test ends: a
	// leaked pause flag makes every later reader test drop in-flight escapes.
	resumeInteractiveInputRead()
	t.Cleanup(resumeInteractiveInputRead)
	drainInteractiveInputSeedQueue()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	defer w.Close()

	var out bytes.Buffer
	events := readRawInputEvents(ctx, r, &out, stubRawInputController{}, testRawInputHistoryStore{})

	// Write 0x02 (Ctrl+B) which causes the middle goroutine to immediately
	// block on ch <- (sending hotkeyBackground) because we don't receive
	// from events. This blocks the inner goroutine on <-ackCh because the
	// middle goroutine never reaches the ackCh send.
	if _, err := w.Write([]byte{0x02}); err != nil {
		t.Fatalf("write: %v", err)
	}

	// Give the pipeline time to back up: inner goroutine reads 0x02, sends
	// to readCh, middle goroutine receives and blocks on ch <-.
	time.Sleep(50 * time.Millisecond)

	// Now request a pause. The inner goroutine is stuck on <-ackCh and
	// cannot reach its top-of-loop pause check. Without the fix, this would
	// time out after 50ms. With the fix, acknowledgePauseIfRequested runs
	// inside the <-ackCh wait loop and stores the ack.
	pauseInteractiveInputRead()
	ackDone := make(chan bool, 1)
	go func() {
		ackDone <- pauseInteractiveInputReadAndWait(500 * time.Millisecond)
	}()

	select {
	case ok := <-ackDone:
		if !ok {
			t.Fatal("pauseInteractiveInputReadAndWait returned false (timeout) — inner goroutine did not acknowledge pause while blocked on ackCh")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pauseInteractiveInputReadAndWait did not return — deadlock")
	}

	// Clean up: drain the event and resume.
	select {
	case <-events:
	case <-time.After(time.Second):
		t.Fatal("timeout draining event from events channel")
	}
	resumeInteractiveInputRead()
}

// collectRawInputEvents drains the reader's channel until deadline passes.
// The reader publishes on a buffered channel from its own goroutine, so a test
// cannot know it has seen everything one write causes without waiting.
func collectRawInputEvents(t *testing.T, events <-chan inputEvent, deadline time.Duration) []inputEvent {
	t.Helper()
	var out []inputEvent
	expired := time.After(deadline)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				return out
			}
			out = append(out, ev)
		case <-expired:
			return out
		}
	}
}

// draftTextsFromEvents returns every text that would reach the composer: a
// draft replacement or a paste insertion.
func draftTextsFromEvents(events []inputEvent) []string {
	var out []string
	for _, ev := range events {
		switch ev.kind {
		case inputEventDraft:
			out = append(out, ev.draft)
		case inputEventPaste:
			out = append(out, ev.paste)
		}
	}
	return out
}

// newSeedTornInputReader starts the raw input reader on a pipe and returns the
// write end and its events, with the shared seed/caret channels cleared.
func newSeedTornInputReader(t *testing.T) (*os.File, <-chan inputEvent) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	resumeInteractiveInputRead()
	drainInteractiveInputSeedQueue()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	t.Cleanup(func() {
		w.Close()
		r.Close()
	})

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, testRawInputHistoryStore{})
	return w, events
}

// A seed replaces the composer's draft; it must not tear a terminal report that
// is still arriving. rawInputReadBufferSize is 1, so one SGR mouse report spans
// several reads: dropping its head used to leak the tail into the composer as
// text — the ";18M" a mouse press at row 18 left behind after Esc seeded an
// empty draft.
func TestReaderKeepsAPendingEscapeAcrossASeed(t *testing.T) {
	w, events := newSeedTornInputReader(t)

	// ESC[<0;12 — a left-button press at column 12, row 18, stopped mid-field.
	if _, err := w.Write([]byte("\x1b[<0;12")); err != nil {
		t.Fatalf("write mouse report head: %v", err)
	}
	time.Sleep(30 * time.Millisecond)

	// What Esc does when it leaves a view or withdraws a submission.
	seedInteractiveInput("", 0)
	time.Sleep(30 * time.Millisecond)

	if _, err := w.Write([]byte(";18M")); err != nil {
		t.Fatalf("write mouse report tail: %v", err)
	}

	seen := collectRawInputEvents(t, events, 300*time.Millisecond)
	drafts := draftTextsFromEvents(seen)
	var press *inputEvent
	for i := range seen {
		if seen[i].kind == inputEventMousePress {
			press = &seen[i]
			break
		}
	}
	if press == nil {
		t.Fatalf("seed tore the in-flight mouse report: no press decoded; drafts=%q", drafts)
	}
	if press.mouseCol != 11 || press.mouseRow != 17 {
		t.Fatalf("mouse press at (%d,%d), want (11,17)", press.mouseCol, press.mouseRow)
	}
	for _, draft := range drafts {
		if strings.Contains(draft, "18M") {
			t.Fatalf("mouse report tail leaked into the composer: drafts=%q", drafts)
		}
	}
}

// Hover reports are the same wire format as click reports with Cb=35 (motion,
// no button). ?1003h delivers them, so the decoder must turn one into a move
// event carrying the 0-based pointer cell — and nothing else: no draft, no
// paste, no caret request.
func TestReadRawInputEventsEmitsHoverMoveForNoButtonMotion(t *testing.T) {
	w, events := newSeedTornInputReader(t)

	// ESC[<35;13;5M — pointer motion at column 13, row 5 (1-based).
	if _, err := w.Write([]byte("\x1b[<35;13;5M")); err != nil {
		t.Fatalf("write hover report: %v", err)
	}

	seen := collectRawInputEvents(t, events, 300*time.Millisecond)
	if len(seen) != 1 {
		t.Fatalf("hover report produced %d events (%#v), want exactly one move", len(seen), seen)
	}
	move := seen[0]
	if move.kind != inputEventMouseMove {
		t.Fatalf("hover report decoded as %v, want a move", move.kind)
	}
	if move.mouseCol != 12 || move.mouseRow != 4 {
		t.Fatalf("hover move at (%d,%d), want (12,4)", move.mouseCol, move.mouseRow)
	}
	if drafts := draftTextsFromEvents(seen); len(drafts) != 0 {
		t.Fatalf("hover report reached the composer: drafts=%q", drafts)
	}
}

// The torn-report guard must cover hover reports too: a seed that interrupts a
// no-button motion report used to leave its tail (";18M") to be typed into the
// composer, which is what makes ?1003h risky without this scrub.
func TestReaderKeepsAPendingHoverReportAcrossASeed(t *testing.T) {
	w, events := newSeedTornInputReader(t)

	// ESC[<35;12 — a hover report at column 12, row 18, stopped mid-field.
	if _, err := w.Write([]byte("\x1b[<35;12")); err != nil {
		t.Fatalf("write hover report head: %v", err)
	}
	time.Sleep(30 * time.Millisecond)

	seedInteractiveInput("", 0)
	time.Sleep(30 * time.Millisecond)

	if _, err := w.Write([]byte(";18M")); err != nil {
		t.Fatalf("write hover report tail: %v", err)
	}

	seen := collectRawInputEvents(t, events, 300*time.Millisecond)
	drafts := draftTextsFromEvents(seen)
	var move *inputEvent
	for i := range seen {
		if seen[i].kind == inputEventMouseMove {
			move = &seen[i]
			break
		}
	}
	if move == nil {
		t.Fatalf("seed tore the in-flight hover report: no move decoded; drafts=%q", drafts)
	}
	if move.mouseCol != 11 || move.mouseRow != 17 {
		t.Fatalf("hover move at (%d,%d), want (11,17)", move.mouseCol, move.mouseRow)
	}
	for _, draft := range drafts {
		if strings.Contains(draft, "18M") {
			t.Fatalf("hover report tail leaked into the composer: drafts=%q", drafts)
		}
	}
}

// Enabling and disabling hover tracking is a protocol pair: 1002 must be turned
// off before 1003 goes on (a terminal that still has the narrower mode from an
// earlier session would otherwise keep sending both event sets), and exit must
// turn 1003 back off or the user's shell inherits all-motion reporting.
func TestMouseSequencesEnableHoverAndTurnItOffOnExit(t *testing.T) {
	off1002 := strings.Index(enableMouseSeq, "?1002l")
	on1003 := strings.Index(enableMouseSeq, "?1003h")
	on1006 := strings.Index(enableMouseSeq, "?1006h")
	if off1002 < 0 || on1003 < 0 || on1006 < 0 || !(off1002 < on1003 && on1003 < on1006) {
		t.Fatalf("enableMouseSeq must disable ?1002, then enable ?1003, then SGR ?1006: %q", enableMouseSeq)
	}
	for _, seq := range []string{"?1006l", "?1003l", "?1002l"} {
		if !strings.Contains(disableMouseSeq, seq) {
			t.Fatalf("disableMouseSeq = %q, missing %q", disableMouseSeq, seq)
		}
	}
}

// A bare Esc followed, inside the 60ms window that decides whether it stands
// alone, by a report whose first byte is itself ESC used to join the two into
// one buffer that no decoder claims: the interrupt was lost and so was the
// report. A second Esc is not a sequence start, so the pending Esc was a
// complete keypress and the byte after it is the next key.
func TestReaderKeepsABareEscapeBeforeTheNextReport(t *testing.T) {
	w, events := newSeedTornInputReader(t)

	if _, err := w.Write([]byte("\x1b")); err != nil {
		t.Fatalf("write bare esc: %v", err)
	}
	// Inside the 60ms window, so the reader waits rather than deciding now.
	time.Sleep(20 * time.Millisecond)
	// ESC[<0;12;18M — a left-button press at column 12, row 18.
	if _, err := w.Write([]byte("\x1b[<0;12;18M")); err != nil {
		t.Fatalf("write mouse report: %v", err)
	}

	seen := collectRawInputEvents(t, events, 300*time.Millisecond)
	drafts := draftTextsFromEvents(seen)
	var interrupted, pressed bool
	for _, ev := range seen {
		if ev.kind == inputEventHotkey && ev.hotkey == hotkeyEscapeInterrupt {
			interrupted = true
		}
		if ev.kind == inputEventMousePress && ev.mouseCol == 11 && ev.mouseRow == 17 {
			pressed = true
		}
	}
	if !interrupted {
		t.Fatalf("the bare Esc before the report was swallowed: no interrupt; drafts=%q", drafts)
	}
	if !pressed {
		t.Fatalf("the report after the bare Esc was swallowed: no press at (11,17); drafts=%q", drafts)
	}
	for _, draft := range drafts {
		if strings.Contains(draft, "[") || strings.Contains(draft, "18M") {
			t.Fatalf("report bytes leaked into the composer: drafts=%q", drafts)
		}
	}
}

// The modal reader hands a byte back when it turns out not to belong to an
// escape sequence. The composer reader is the other half of that handshake: it
// must consult the queue again mid-run, not only when it starts, or the byte is
// still lost — in a different place.
func TestReaderResumesFromTheHandedBackByte(t *testing.T) {
	t.Cleanup(func() { takePendingTerminalInput() })
	w, events := newSeedTornInputReader(t)

	// One ordinary key first: it proves the reader is past the queue it took at
	// startup, so the byte queued below arrives mid-run.
	if _, err := w.Write([]byte("a")); err != nil {
		t.Fatalf("write lead-in: %v", err)
	}
	seen := collectRawInputEvents(t, events, 300*time.Millisecond)
	if drafts := draftTextsFromEvents(seen); len(drafts) == 0 || drafts[len(drafts)-1] != "a" {
		t.Fatalf("reader did not start: drafts=%q", drafts)
	}

	keepTerminalInputForInputPipeline([]byte("x"))
	seen = collectRawInputEvents(t, events, 300*time.Millisecond)
	if drafts := draftTextsFromEvents(seen); len(drafts) == 0 || drafts[len(drafts)-1] != "ax" {
		t.Fatalf("handed-back byte never reached the composer: drafts=%q", drafts)
	}
}

// Same root cause, second symptom: a multi-byte rune split across a seed lost
// its continuation bytes (RuneError, size 1 → silently dropped).
func TestReaderKeepsAPendingRuneAcrossASeed(t *testing.T) {
	w, events := newSeedTornInputReader(t)

	// First byte of 我 (0xe6 0x88 0x91).
	if _, err := w.Write([]byte("\xe6")); err != nil {
		t.Fatalf("write rune head: %v", err)
	}
	time.Sleep(30 * time.Millisecond)

	seedInteractiveInput("", 0)
	time.Sleep(30 * time.Millisecond)

	if _, err := w.Write([]byte("\x88\x91")); err != nil {
		t.Fatalf("write rune tail: %v", err)
	}

	seen := collectRawInputEvents(t, events, 300*time.Millisecond)
	drafts := draftTextsFromEvents(seen)
	if len(drafts) == 0 || drafts[len(drafts)-1] != "我" {
		t.Fatalf("seed tore the in-flight rune: drafts=%q, want last draft %q", drafts, "我")
	}
}

// Editing keys are escape sequences too, and they must survive a seed for the
// same reason. A seed re-sends the same draft, so the forward-delete at the end
// of the line is a no-op: nothing may be inserted as text, and the draft has to
// stay "ab".
func TestReaderKeepsAPendingEscapeAcrossASeedForKnownKeys(t *testing.T) {
	w, events := newSeedTornInputReader(t)

	if _, err := w.Write([]byte("ab")); err != nil {
		t.Fatalf("write text: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	// ESC[3~ (forward delete), stopped after the introducer.
	if _, err := w.Write([]byte("\x1b[")); err != nil {
		t.Fatalf("write key sequence head: %v", err)
	}
	time.Sleep(30 * time.Millisecond)

	seedInteractiveInput("ab", -1)
	time.Sleep(30 * time.Millisecond)

	if _, err := w.Write([]byte("3~")); err != nil {
		t.Fatalf("write key sequence tail: %v", err)
	}

	seen := collectRawInputEvents(t, events, 300*time.Millisecond)
	drafts := draftTextsFromEvents(seen)
	for _, draft := range drafts {
		if strings.Contains(draft, "[") || strings.Contains(draft, "3~") {
			t.Fatalf("seed tore the in-flight key sequence: drafts=%q", drafts)
		}
	}
	if len(drafts) == 0 || drafts[len(drafts)-1] != "ab" {
		t.Fatalf("drafts=%q, want last draft %q", drafts, "ab")
	}
}

func TestBrowseRawInputHistoryNavigatesUpAndDown(t *testing.T) {
	history := []string{"first", "second", "third"}
	current := []rune("draft")
	line, draft, index, changed := browseRawInputHistory(history, current, nil, -1, -1)
	if !changed || string(line) != "third" || string(draft) != "draft" || index != 2 {
		t.Fatalf("unexpected first up browse: changed=%v line=%q draft=%q index=%d", changed, string(line), string(draft), index)
	}
	line, draft, index, changed = browseRawInputHistory(history, line, draft, index, -1)
	if !changed || string(line) != "second" || string(draft) != "draft" || index != 1 {
		t.Fatalf("unexpected second up browse: changed=%v line=%q draft=%q index=%d", changed, string(line), string(draft), index)
	}
	line, draft, index, changed = browseRawInputHistory(history, line, draft, index, 1)
	if !changed || string(line) != "third" || string(draft) != "draft" || index != 2 {
		t.Fatalf("unexpected first down browse: changed=%v line=%q draft=%q index=%d", changed, string(line), string(draft), index)
	}
	line, draft, index, changed = browseRawInputHistory(history, line, draft, index, 1)
	if !changed || string(line) != "draft" || draft != nil || index != -1 {
		t.Fatalf("unexpected second down browse: changed=%v line=%q draft=%v index=%d", changed, string(line), draft, index)
	}
}

// typedPause is how long a test waits for typed input to commit before the
// next key. It must outlast the burst idle threshold, which is platform-tuned
// (Windows flushes held typing on a slower clock); a run still in the burst
// window takes the following Enter as its newline, not as a submit.
func typedPause() time.Duration {
	return pasteBurstIdleTimeout + 10*time.Millisecond
}

func TestReadRawInputEventsUsesArrowEscapeSequenceForHistoryBrowse(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	var out bytes.Buffer
	events := readRawInputEvents(ctx, r, &out, stubRawInputController{}, nil)
	if _, err := w.Write([]byte("first")); err != nil {
		t.Fatalf("write content: %v", err)
	}
	time.Sleep(typedPause())
	if _, err := w.Write([]byte{'\r'}); err != nil {
		t.Fatalf("write submit: %v", err)
	}
	ev := nextNonDraftEvent(t, events)
	if ev.kind != inputEventLine || ev.line != "first" {
		t.Fatalf("expected first submitted line, got %#v", ev)
	}
	if _, err := w.Write([]byte("second")); err != nil {
		t.Fatalf("write second content: %v", err)
	}
	time.Sleep(typedPause())
	if _, err := w.Write([]byte{0x1b, '[', 'A', '\r'}); err != nil {
		t.Fatalf("write history up sequence: %v", err)
	}
	ev = nextNonDraftEvent(t, events)
	if ev.kind != inputEventLine || ev.line != "first" {
		t.Fatalf("expected up arrow to recall first line, got %#v", ev)
	}
	_ = w.Close()
}

func TestReadRawInputEventsIgnoresSplitArrowEscapeSequence(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
	parts := [][]byte{{0x1b}, {'['}, {'A'}}
	for _, part := range parts {
		if _, err := w.Write(part); err != nil {
			t.Fatalf("write arrow chunk: %v", err)
		}
		select {
		case ev := <-events:
			t.Fatalf("expected split arrow chunk ignored, got %#v", ev)
		case <-time.After(50 * time.Millisecond):
		}
	}
	cancel()
	_ = w.Close()
}

func TestReadRawInputEventsArrowWithoutHistoryProducesNoEvent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
	if _, err := w.Write([]byte{0x1b, '[', 'A'}); err != nil {
		t.Fatalf("write arrow sequence: %v", err)
	}
	select {
	case ev := <-events:
		t.Fatalf("expected empty-history arrow sequence ignored, got %#v", ev)
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	_ = w.Close()
}

func TestReadRawInputEventsBackspaceRedrawsWideRunes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	var out bytes.Buffer
	events := readRawInputEvents(ctx, r, &out, stubRawInputController{}, nil)
	defer func() {
		cancel()
		_ = w.Close()
		for range events {
		}
	}()

	if _, err := w.Write([]byte("ＡＢ")); err != nil {
		t.Fatalf("write wide runes: %v", err)
	}
	if _, err := w.Write([]byte{0x7f, 0x7f, '\r'}); err != nil {
		t.Fatalf("write backspaces: %v", err)
	}
	ev := nextNonDraftEvent(t, events)
	if ev.kind != inputEventLine || ev.line != "" {
		t.Fatalf("expected empty submitted line after deleting all runes, got %#v", ev)
	}

	got := out.String()
	if got != "" {
		t.Fatalf("raw input reader must not paint backspace redraws directly, got %q", got)
	}
}

func TestReadRawInputEventsBackspaceToEmptyEmitsEmptyDraft(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
	defer func() {
		cancel()
		_ = w.Close()
		for range events {
		}
	}()

	if _, err := w.Write([]byte("a")); err != nil {
		t.Fatalf("write char: %v", err)
	}
	time.Sleep(pasteBurstCharInterval + 2*time.Millisecond)

	var sawTypedDraft bool
	for !sawTypedDraft {
		ev := <-events
		if ev.kind == inputEventDraft && ev.draft == "a" {
			sawTypedDraft = true
		}
	}

	if _, err := w.Write([]byte{0x7f}); err != nil {
		t.Fatalf("write backspace: %v", err)
	}
	for {
		ev := <-events
		if ev.kind == inputEventDraft {
			if ev.draft != "" {
				t.Fatalf("expected empty draft after deleting last char, got %#v", ev)
			}
			return
		}
	}
}

func TestReadRawInputEventsLeftRightArrowsMoveCursorForMidLineInsert(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	var out bytes.Buffer
	events := readRawInputEvents(ctx, r, &out, stubRawInputController{}, nil)
	resultCh := make(chan inputEvent, 1)
	go func() {
		for ev := range events {
			if ev.kind == inputEventLine {
				resultCh <- ev
				return
			}
		}
	}()

	if _, err := w.Write([]byte("ac")); err != nil {
		t.Fatalf("write seed text: %v", err)
	}
	time.Sleep(pasteBurstCharInterval + 2*time.Millisecond)
	if _, err := w.Write([]byte{0x1b, '[', 'D'}); err != nil {
		t.Fatalf("write left arrow: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	if _, err := w.Write([]byte("b")); err != nil {
		t.Fatalf("write inserted rune: %v", err)
	}
	time.Sleep(pasteBurstCharInterval + 2*time.Millisecond)
	if _, err := w.Write([]byte{'\r'}); err != nil {
		t.Fatalf("write enter: %v", err)
	}

	ev := <-resultCh
	if ev.kind != inputEventLine || ev.line != "abc" {
		t.Fatalf("expected mid-line insert result abc, got %#v", ev)
	}
	_ = w.Close()

	got := out.String()
	if got != "" {
		t.Fatalf("raw input reader must not paint mid-line edits directly, got %q", got)
	}
}

func TestReadRawInputEventsSeededSecondPasteStillAllowsArrowAndBackspaceEditing(t *testing.T) {
	drainInteractiveInputSeedQueue()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	var out bytes.Buffer
	events := readRawInputEvents(ctx, r, &out, stubRawInputController{}, nil)
	defer func() {
		_ = w.Close()
		for range events {
		}
	}()

	if _, err := w.Write([]byte("first")); err != nil {
		t.Fatalf("write initial text: %v", err)
	}
	time.Sleep(pasteBurstCharInterval + 2*time.Millisecond)

	seedInteractiveInput("second", seedCursorEnd)

	var sawSeed bool
	deadline := time.After(time.Second)
	for !sawSeed {
		select {
		case ev := <-events:
			if ev.kind == inputEventDraft && ev.draft == "second" {
				sawSeed = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for seeded draft")
		}
	}

	if _, err := w.Write([]byte{0x1b, '[', 'D', 0x7f, '\r'}); err != nil {
		t.Fatalf("write left+backspace+enter: %v", err)
	}

	for {
		select {
		case ev := <-events:
			if ev.kind == inputEventLine {
				if ev.line != "secod" {
					t.Fatalf("expected left+backspace after second seed to submit %q, got %#v", "secod", ev)
				}
				return
			}
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for edited seeded submission")
		}
	}
}

func TestRedrawRawInputBufferDoesNotWriteScreenInComposerMode(t *testing.T) {
	var out bytes.Buffer
	redrawRawInputBuffer(&out, []rune("old"), len([]rune("old")), []rune("new pasted text"), len([]rune("new pasted text")))
	if out.Len() != 0 {
		t.Fatalf("raw input reader must not paint composer text directly, got %q", out.String())
	}
}

func TestReadRawInputEventsEmitsBracketedPasteEvent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
	if _, err := w.Write([]byte{0x1b, '[', '2', '0', '0', '~'}); err != nil {
		t.Fatalf("write paste start: %v", err)
	}
	if _, err := w.Write([]byte("line1\nline2")); err != nil {
		t.Fatalf("write paste content: %v", err)
	}
	if _, err := w.Write([]byte{0x1b, '[', '2', '0', '1', '~'}); err != nil {
		t.Fatalf("write paste end: %v", err)
	}
	ev := <-events
	if ev.kind != inputEventPaste || ev.paste != "line1\nline2" {
		t.Fatalf("expected paste event, got %#v", ev)
	}
	_ = w.Close()
}

func TestReadRawInputEventsPreservesTrailingBracketedPasteNewlines(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
	if _, err := w.Write([]byte("\x1b[200~line1\rline2\rline3\r\x1b[201~")); err != nil {
		t.Fatalf("write paste: %v", err)
	}

	ev := <-events
	want := "line1\nline2\nline3\n"
	if ev.kind != inputEventPaste || ev.paste != want {
		t.Fatalf("expected newline-preserving paste event, got %#v", ev)
	}
	_ = w.Close()
}

func TestReadRawInputEventsSanitizesBracketedPaste(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
	if _, err := w.Write([]byte("\x1b[200~hello\x1b[<35;48;27M[<35;48;27Mworld\x1b[201~")); err != nil {
		t.Fatalf("write paste: %v", err)
	}
	ev := <-events
	if ev.kind != inputEventPaste || ev.paste != "helloworld" {
		t.Fatalf("expected sanitized paste event, got %#v", ev)
	}
	_ = w.Close()
}

func TestReadRawInputEventsFastLargeCharBurstBecomesPasteEvent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
	large := strings.Repeat("x", largePasteCharThreshold+5)
	if _, err := w.Write([]byte(large)); err != nil {
		t.Fatalf("write burst content: %v", err)
	}

	select {
	case ev := <-events:
		if ev.kind != inputEventPaste || ev.paste != large {
			t.Fatalf("expected large char burst to flush as paste event, got %#v", ev)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("expected paste burst event")
	}

	_ = w.Close()
}

func TestReadRawInputEventsRepeatedShortChineseBurstsStayLinear(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
	phrase := "我是中国人"
	want := strings.Repeat(phrase, 4)

	for i := 0; i < 4; i++ {
		if _, err := w.Write([]byte(phrase)); err != nil {
			t.Fatalf("write chinese burst %d: %v", i+1, err)
		}
		time.Sleep(typedPause())
	}
	_ = w.Close()

	var gotDraft string
	for ev := range events {
		if ev.kind == inputEventPaste {
			t.Fatalf("expected repeated short Chinese bursts to stay in draft updates, got paste event %#v with draft %q", ev, gotDraft)
		}
		if ev.kind == inputEventDraft {
			gotDraft = ev.draft
		}
	}

	if gotDraft != want {
		t.Fatalf("final draft = %q, want %q", gotDraft, want)
	}
}

func TestReadRawInputEventsHistoryBrowseClearsWideRunes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	var out bytes.Buffer
	events := readRawInputEvents(ctx, r, &out, stubRawInputController{}, nil)
	defer func() {
		cancel()
		_ = w.Close()
		for range events {
		}
	}()

	if _, err := w.Write([]byte("ＡＢ")); err != nil {
		t.Fatalf("write history seed: %v", err)
	}
	time.Sleep(pasteBurstIdleTimeout + 2*time.Millisecond)
	if _, err := w.Write([]byte("\r")); err != nil {
		t.Fatalf("write history seed enter: %v", err)
	}
	ev := nextNonDraftEvent(t, events)
	if ev.kind != inputEventLine || ev.line != "ＡＢ" {
		t.Fatalf("expected first submitted line to seed history, got %#v", ev)
	}

	if _, err := w.Write([]byte{0x1b, '[', 'A', 0x1b, '[', 'B', '\r'}); err != nil {
		t.Fatalf("write history browse sequences: %v", err)
	}
	ev = nextNonDraftEvent(t, events)
	if ev.kind != inputEventLine || ev.line != "" {
		t.Fatalf("expected empty draft restored after browsing down, got %#v", ev)
	}

	got := out.String()
	if got != "" {
		t.Fatalf("raw input reader must not paint history redraws directly, got %q", got)
	}
}

func TestFileRawInputHistoryStoreAppendAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "cli-input-history.txt")
	store := newRawInputHistoryStore(path)
	if store == nil {
		t.Fatal("expected file history store")
	}
	if err := store.Append("first"); err != nil {
		t.Fatalf("append first: %v", err)
	}
	if err := store.Append(" "); err != nil {
		t.Fatalf("append blank: %v", err)
	}
	if err := store.Append(" second "); err != nil {
		t.Fatalf("append second: %v", err)
	}
	got, err := store.Load()
	if err != nil {
		t.Fatalf("load history: %v", err)
	}
	want := []string{"first", " second "}
	if len(got) != len(want) {
		t.Fatalf("history len=%d want=%d history=%#v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("history[%d]=%q want=%q history=%#v", i, got[i], want[i], got)
		}
	}
}

func TestFileRawInputHistoryStoreRestoresStructuredComposerMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "cli-input-history.txt")
	store := newRawInputHistoryStore(path)
	structured, ok := store.(structuredRawInputHistoryStore)
	if !ok {
		t.Fatal("expected structured file history store")
	}
	line := "inspect [Image #1] [Pasted Content 1200 chars]"
	if err := store.Append(line); err != nil {
		t.Fatalf("append history: %v", err)
	}
	want := rawInputHistoryEntry{
		Text:          line,
		Attachments:   []InputAttachment{{Path: "/tmp/clip.png", MIMEType: "image/png", Label: "clip.png"}},
		PendingPastes: []PendingPaste{{ID: "paste-1", Content: strings.Repeat("x", 1200), Placeholder: "[Pasted Content 1200 chars]"}},
	}
	if err := structured.Enrich(0, want); err != nil {
		t.Fatalf("enrich history: %v", err)
	}

	entries, err := structured.LoadEntries()
	if err != nil {
		t.Fatalf("reload structured history: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("history len=%d want=1: %#v", len(entries), entries)
	}
	got := entries[0]
	if got.Text != want.Text || len(got.Attachments) != 1 || got.Attachments[0] != want.Attachments[0] {
		t.Fatalf("restored entry attachment mismatch: got=%#v want=%#v", got, want)
	}
	if len(got.PendingPastes) != 1 || got.PendingPastes[0] != want.PendingPastes[0] {
		t.Fatalf("restored entry paste mismatch: got=%#v want=%#v", got, want)
	}

	// The public legacy loader still exposes one visible history line rather
	// than leaking the appended metadata record as a second composer item.
	plain, err := store.Load()
	if err != nil || len(plain) != 1 || plain[0] != line {
		t.Fatalf("legacy history view=%#v err=%v", plain, err)
	}
}

func TestReadRawInputEventsHistoryRecallCarriesStructuredMetadata(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	path := filepath.Join(t.TempDir(), "cli-input-history.txt")
	store := newRawInputHistoryStore(path)
	line := "inspect [Image #1] [Pasted Content 1201 chars]"
	if err := store.Append(line); err != nil {
		t.Fatalf("append history: %v", err)
	}
	wantAttachment := InputAttachment{Path: "/tmp/clip.png", MIMEType: "image/png"}
	wantPaste := PendingPaste{ID: "paste-1", Content: strings.Repeat("z", 1201), Placeholder: "[Pasted Content 1201 chars]"}
	if err := store.(structuredRawInputHistoryStore).Enrich(0, rawInputHistoryEntry{
		Text: line, Attachments: []InputAttachment{wantAttachment}, PendingPastes: []PendingPaste{wantPaste},
	}); err != nil {
		t.Fatalf("enrich history: %v", err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	defer r.Close()
	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, store)
	if _, err := w.Write([]byte{0x1b, '[', 'A'}); err != nil {
		t.Fatalf("write up arrow: %v", err)
	}
	select {
	case ev := <-events:
		if ev.kind != inputEventDraft || !ev.historyNavigation || ev.historyIndex != 0 || ev.draft != line {
			t.Fatalf("unexpected history recall event: %#v", ev)
		}
		if len(ev.historyEntry.Attachments) != 1 || ev.historyEntry.Attachments[0] != wantAttachment ||
			len(ev.historyEntry.PendingPastes) != 1 || ev.historyEntry.PendingPastes[0] != wantPaste {
			t.Fatalf("history recall lost structured metadata: %#v", ev.historyEntry)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for structured history recall")
	}
	_ = w.Close()
}

func TestReadRawInputEventsLoadsPersistedHistoryAcrossSessions(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	path := filepath.Join(t.TempDir(), "state", "cli-input-history.txt")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir history dir: %v", err)
	}
	if err := os.WriteFile(path, []byte("persisted\n"), 0o600); err != nil {
		t.Fatalf("seed history file: %v", err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, newRawInputHistoryStore(path))
	if _, err := w.Write([]byte{0x1b, '[', 'A', '\r'}); err != nil {
		t.Fatalf("write persisted history browse: %v", err)
	}
	ev := nextNonDraftEvent(t, events)
	if ev.kind != inputEventLine || ev.line != "persisted" {
		t.Fatalf("expected persisted history replay, got %#v", ev)
	}
	_ = w.Close()
	cancel()
	for range events {
	}
}

func TestLineStart(t *testing.T) {
	tests := []struct {
		name   string
		line   string
		cursor int
		want   int
	}{
		{"empty line cursor 0", "", 0, 0},
		{"single line cursor at start", "hello", 0, 0},
		{"single line cursor mid", "hello", 2, 0},
		{"single line cursor at end", "hello", 5, 0},
		{"two lines cursor on first", "ab\ncd", 0, 0},
		{"two lines cursor on first mid", "ab\ncd", 1, 0},
		{"two lines cursor at newline", "ab\ncd", 2, 0},
		{"two lines cursor on second line start", "ab\ncd", 3, 3},
		{"two lines cursor on second line mid", "ab\ncd", 4, 3},
		{"three lines cursor on middle", "a\nbc\ndef", 4, 2},
		{"three lines cursor on last", "a\nbc\ndef", 5, 5},
		{"cursor past end clamped", "abc", 100, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := lineStart([]rune(tt.line), tt.cursor)
			if got != tt.want {
				t.Fatalf("lineStart(%q, %d) = %d, want %d", tt.line, tt.cursor, got, tt.want)
			}
		})
	}
}

func TestCursorUp(t *testing.T) {
	tests := []struct {
		name    string
		line    string
		cursor  int
		wantCur int
		wantOk  bool
	}{
		{"single line", "hello", 2, 2, false},
		{"two lines cursor on second, same col", "ab\ncd", 4, 1, true},
		{"two lines cursor on second, longer col clamped", "abc\nd", 4, 0, true},
		{"two lines cursor on first line", "ab\ncd", 1, 1, false},
		{"three lines middle to first", "a\nbc\ndef", 4, 1, true},
		{"empty line", "", 0, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotCur, gotOk := cursorUp([]rune(tt.line), tt.cursor, 0)
			if gotCur != tt.wantCur || gotOk != tt.wantOk {
				t.Fatalf("cursorUp(%q, %d) = (%d, %v), want (%d, %v)", tt.line, tt.cursor, gotCur, gotOk, tt.wantCur, tt.wantOk)
			}
		})
	}
}

func TestCursorDown(t *testing.T) {
	tests := []struct {
		name    string
		line    string
		cursor  int
		wantCur int
		wantOk  bool
	}{
		{"single line", "hello", 2, 2, false},
		{"two lines cursor on first, same col", "ab\ncd", 1, 4, true},
		{"two lines cursor on first, longer col clamped", "abc\nd", 2, 5, true},
		{"two lines cursor on second line", "ab\ncd", 4, 4, false},
		{"three lines first to middle", "a\nbc\ndef", 1, 3, true},
		{"three lines last line no-op", "a\nbc\ndef", 5, 5, false},
		{"empty line", "", 0, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotCur, gotOk := cursorDown([]rune(tt.line), tt.cursor, 0)
			if gotCur != tt.wantCur || gotOk != tt.wantOk {
				t.Fatalf("cursorDown(%q, %d) = (%d, %v), want (%d, %v)", tt.line, tt.cursor, gotCur, gotOk, tt.wantCur, tt.wantOk)
			}
		})
	}
}

func TestCursorUpWithSoftWrap(t *testing.T) {
	tests := []struct {
		name    string
		line    string
		width   int
		cursor  int
		wantCur int
		wantOk  bool
	}{
		{"single line shorter than width", "hello", 10, 2, 2, false},
		{"single line wrapped, move up from second visual line", "abcdefghij", 3, 4, 1, true},
		{"single line wrapped, cursor on first visual line", "abcdefghij", 3, 1, 1, false},
		{"single line wrapped, move from third to second", "abcdefghij", 3, 7, 4, true},
		{"single line wrapped, move from last line", "abcdefghij", 3, 9, 6, true},
		{"hard newline still works with width", "ab\ncd", 10, 4, 1, true},
		{"mixed hard and soft, move up within hard line", "abc\ndefghijkl", 3, 8, 5, true},
		{"empty line", "", 10, 0, 0, false},
		{"width=0 falls back to hard newlines only", "abcdefghij", 0, 4, 4, false},
		{"width=0 with hard newlines", "ab\ncd", 0, 4, 1, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotCur, gotOk := cursorUp([]rune(tt.line), tt.cursor, tt.width)
			if gotCur != tt.wantCur || gotOk != tt.wantOk {
				t.Fatalf("cursorUp(%q, %d, %d) = (%d, %v), want (%d, %v)", tt.line, tt.cursor, tt.width, gotCur, gotOk, tt.wantCur, tt.wantOk)
			}
		})
	}
}

func TestCursorDownWithSoftWrap(t *testing.T) {
	tests := []struct {
		name    string
		line    string
		width   int
		cursor  int
		wantCur int
		wantOk  bool
	}{
		{"single line shorter than width", "hello", 10, 2, 2, false},
		{"single line wrapped, move down from first visual line", "abcdefghij", 3, 1, 4, true},
		{"single line wrapped, cursor on last visual line", "abcdefghij", 3, 10, 10, false},
		{"single line wrapped, move from second to third", "abcdefghij", 3, 4, 7, true},
		{"hard newline still works with width", "ab\ncd", 10, 1, 4, true},
		{"mixed hard and soft, move down across hard line", "abc\ndefghijkl", 3, 1, 5, true},
		{"empty line", "", 10, 0, 0, false},
		{"width=0 falls back to hard newlines only", "abcdefghij", 0, 1, 1, false},
		{"width=0 with hard newlines", "ab\ncd", 0, 1, 4, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotCur, gotOk := cursorDown([]rune(tt.line), tt.cursor, tt.width)
			if gotCur != tt.wantCur || gotOk != tt.wantOk {
				t.Fatalf("cursorDown(%q, %d, %d) = (%d, %v), want (%d, %v)", tt.line, tt.cursor, tt.width, gotCur, gotOk, tt.wantCur, tt.wantOk)
			}
		})
	}
}

// TestReadRawInputEventsUpArrowMovesCursorInMultiLine verifies that pressing
// Up inside a multi-line composer moves the cursor up one visual line instead
// of immediately jumping to history.
func TestReadRawInputEventsUpArrowMovesCursorInMultiLine(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	var out bytes.Buffer
	events := readRawInputEvents(ctx, r, &out, stubRawInputController{}, nil)
	defer func() {
		cancel()
		_ = w.Close()
		for range events {
		}
	}()

	// Use seed to set multi-line text directly, avoiding paste-burst timing issues.
	seedInteractiveInput("ab\ncd", seedCursorEnd)

	// Wait for the seeded draft at cursor position 5 (end).
	var sawSeed bool
	deadline := time.After(time.Second)
	for !sawSeed {
		select {
		case ev := <-events:
			if ev.kind == inputEventDraft && ev.draft == "ab\ncd" {
				sawSeed = true
				if ev.cursor != 5 {
					t.Fatalf("seeded draft cursor = %d, want 5", ev.cursor)
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for seeded draft")
		}
	}

	// Drain any additional events.
	for {
		select {
		case <-events:
		case <-time.After(50 * time.Millisecond):
			goto drained
		}
	}
drained:

	// Press Up arrow — should move cursor to first line, not history
	if _, err := w.Write([]byte{0x1b, '[', 'A'}); err != nil {
		t.Fatalf("write up arrow: %v", err)
	}
	select {
	case ev := <-events:
		if ev.kind == inputEventHotkey {
			t.Fatalf("up arrow should move cursor in multi-line text, not emit hotkey %q", ev.hotkey)
		}
		if ev.kind == inputEventDraft {
			if ev.cursor > 2 {
				t.Fatalf("cursor should be in first line (≤2), got cursor=%d draft=%q", ev.cursor, ev.draft)
			}
		} else {
			t.Fatalf("expected draft event from cursor movement, got %#v", ev)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("expected up arrow cursor movement draft event")
	}
}

// TestReadRawInputEventsDownArrowMovesCursorInMultiLine verifies that pressing
// Down inside a multi-line composer moves the cursor down one visual line.
func TestReadRawInputEventsDownArrowMovesCursorInMultiLine(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	var out bytes.Buffer
	events := readRawInputEvents(ctx, r, &out, stubRawInputController{}, nil)
	defer func() {
		cancel()
		_ = w.Close()
		for range events {
		}
	}()

	// Use seed to set multi-line text directly, avoiding paste-burst timing issues.
	seedInteractiveInput("ab\ncd", seedCursorEnd)

	// Wait for the seeded draft.
	var sawSeed bool
	deadline := time.After(time.Second)
	for !sawSeed {
		select {
		case ev := <-events:
			if ev.kind == inputEventDraft && ev.draft == "ab\ncd" {
				sawSeed = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for seeded draft")
		}
	}

	// Move cursor left to position 2 (at the newline)
	if _, err := w.Write([]byte{0x1b, '[', 'D', 0x1b, '[', 'D', 0x1b, '[', 'D'}); err != nil {
		t.Fatalf("write left arrows: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	// Drain any draft events from left-arrow cursor moves
	for {
		select {
		case <-events:
		case <-time.After(50 * time.Millisecond):
			goto drainedLeft
		}
	}
drainedLeft:

	// Press Down arrow — should move cursor to second line
	if _, err := w.Write([]byte{0x1b, '[', 'B'}); err != nil {
		t.Fatalf("write down arrow: %v", err)
	}
	select {
	case ev := <-events:
		if ev.kind == inputEventDraft {
			if ev.cursor < 3 {
				t.Fatalf("cursor should be in second line (≥3), got cursor=%d draft=%q", ev.cursor, ev.draft)
			}
		} else {
			t.Fatalf("expected draft event from cursor movement, got %#v", ev)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("expected down arrow cursor movement draft event")
	}
}

// TestReadRawInputEventsUpAtTopLineBrowsesHistory verifies that pressing Up when
// the cursor is already on the first line falls through to history browsing.
func TestReadRawInputEventsUpAtTopLineBrowsesHistory(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{},
		testRawInputHistoryStore{history: []string{"history item"}})
	defer func() {
		cancel()
		_ = w.Close()
		for range events {
		}
	}()

	// Use seed to set multi-line text directly.
	seedInteractiveInput("ab\ncd", seedCursorEnd)

	// Wait for the seeded draft.
	var sawSeed bool
	deadline := time.After(time.Second)
	for !sawSeed {
		select {
		case ev := <-events:
			if ev.kind == inputEventDraft && ev.draft == "ab\ncd" {
				sawSeed = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for seeded draft")
		}
	}

	// Move cursor to first line, position 0.
	for i := 0; i < 10; i++ {
		if _, err := w.Write([]byte{0x1b, '[', 'D'}); err != nil {
			t.Fatalf("write left arrow: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	// Drain cursor-move drafts.
	for {
		select {
		case <-events:
		case <-time.After(50 * time.Millisecond):
			goto drainedLeft
		}
	}
drainedLeft:

	// Now cursor is at 0 (first line). Press Up — should browse history.
	if _, err := w.Write([]byte{0x1b, '[', 'A'}); err != nil {
		t.Fatalf("write up arrow: %v", err)
	}

	var sawHistory bool
	deadline2 := time.After(500 * time.Millisecond)
	for !sawHistory {
		select {
		case ev := <-events:
			if ev.kind == inputEventDraft && ev.draft == "history item" {
				sawHistory = true
			}
		case <-deadline2:
			t.Fatal("up arrow at top line should have browsed to history item")
		}
	}
}

// TestReadRawInputEventsUpMovesCursorWithinMultiLineHistory verifies that after
// browsing to a multi-line history item, pressing Up moves the cursor within
// that history item instead of immediately jumping to the previous history
// entry. This is a regression test for a bug where the cursor-movement path was
// gated by `historyIndex < 0`, causing it to be skipped while browsing history.
func TestReadRawInputEventsUpMovesCursorWithinMultiLineHistory(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{},
		testRawInputHistoryStore{history: []string{"ef\ngh"}})
	defer func() {
		cancel()
		_ = w.Close()
		for range events {
		}
	}()

	seedInteractiveInput("ab\ncd", seedCursorEnd)

	var sawSeed bool
	seedDeadline := time.After(time.Second)
	for !sawSeed {
		select {
		case ev := <-events:
			if ev.kind == inputEventDraft && ev.draft == "ab\ncd" {
				sawSeed = true
			}
		case <-seedDeadline:
			t.Fatal("timed out waiting for seeded draft")
		}
	}

	// Move cursor to the first line so Up falls through to history browsing.
	for i := 0; i < 10; i++ {
		if _, err := w.Write([]byte{0x1b, '[', 'D'}); err != nil {
			t.Fatalf("write left arrow: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	for {
		select {
		case <-events:
		case <-time.After(50 * time.Millisecond):
			goto drainedLeft
		}
	}
drainedLeft:

	// Press Up — should browse to the multi-line history item "ef\ngh".
	if _, err := w.Write([]byte{0x1b, '[', 'A'}); err != nil {
		t.Fatalf("write up arrow: %v", err)
	}
	var sawHistory bool
	histDeadline := time.After(500 * time.Millisecond)
	for !sawHistory {
		select {
		case ev := <-events:
			if ev.kind == inputEventDraft && ev.draft == "ef\ngh" {
				sawHistory = true
				if ev.cursor != 5 {
					t.Fatalf("history item cursor = %d, want 5 (end of last line)", ev.cursor)
				}
			}
		case <-histDeadline:
			t.Fatal("up arrow should have browsed to multi-line history item")
		}
	}

	// Drain any extra events.
	for {
		select {
		case <-events:
		case <-time.After(50 * time.Millisecond):
			goto drainedHistory
		}
	}
drainedHistory:

	// Press Up again — the cursor is at the end of "gh" (last line of the
	// multi-line history item). It should move UP within the history text to
	// the first line, NOT jump further back in history.
	if _, err := w.Write([]byte{0x1b, '[', 'A'}); err != nil {
		t.Fatalf("write up arrow: %v", err)
	}
	select {
	case ev := <-events:
		if ev.kind != inputEventDraft {
			t.Fatalf("expected draft event, got %#v", ev)
		}
		if ev.draft != "ef\ngh" {
			t.Fatalf("draft should still be the history item %q, got %q (cursor moved to previous history instead of within the item)", "ef\ngh", ev.draft)
		}
		if ev.cursor > 2 {
			t.Fatalf("cursor should have moved to first line (≤2), got cursor=%d draft=%q", ev.cursor, ev.draft)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("expected up arrow to move cursor within multi-line history item")
	}
}

// TestReadRawInputEventsSeededCursorPreservedAtInsertionPoint is a regression
// test for a bug where pasting text in the middle of the composer moved the
// cursor to the end of the whole buffer instead of the end of the inserted
// text. The raw reader's applySeed used to hardcode cursor = len(line); it must
// instead honour the cursor carried by the seed so that both the visible cursor
// and the subsequent character insertion point land right after the paste.
func TestReadRawInputEventsSeededCursorPreservedAtInsertionPoint(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
	defer func() {
		cancel()
		_ = w.Close()
		for range events {
		}
	}()

	// Seed with text whose cursor sits in the middle (position 6, right after
	// the inserted "XYZ"), mirroring the composer state after a mid-buffer
	// paste of "XYZ" into "abcdefg".
	seedInteractiveInput("abcXYZdefg", 6)

	var sawSeed bool
	deadline := time.After(time.Second)
	for !sawSeed {
		select {
		case ev := <-events:
			if ev.kind == inputEventDraft && ev.draft == "abcXYZdefg" {
				sawSeed = true
				if ev.cursor != 6 {
					t.Fatalf("seeded draft cursor = %d, want 6 (end of inserted text, not %d end of buffer)", ev.cursor, len([]rune("abcXYZdefg")))
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for seeded draft")
		}
	}

	// Type a single character; it must be inserted at the preserved cursor
	// (position 6), proving the raw reader's internal cursor - not just the
	// emitted draft cursor - is correct.
	if _, err := w.Write([]byte("Q")); err != nil {
		t.Fatalf("write Q: %v", err)
	}

	var sawTyped bool
	typedDeadline := time.After(time.Second)
	for !sawTyped {
		select {
		case ev := <-events:
			if ev.kind == inputEventDraft {
				sawTyped = true
				if ev.draft != "abcXYZQdefg" {
					t.Fatalf("typed char inserted at wrong position: draft=%q want %q", ev.draft, "abcXYZQdefg")
				}
				if ev.cursor != 7 {
					t.Fatalf("cursor after typing = %d, want 7", ev.cursor)
				}
			}
		case <-typedDeadline:
			t.Fatal("timed out waiting for typed-char draft")
		}
	}
}

// The helpers below were production functions that only the tests ever
// called: each is a thin composition of live code. They live here so the
// production files carry no unused code while the tests keep exercising
// the live functions underneath.

func waitIfInteractiveInputPaused(ctx context.Context) (paused bool, ok bool) {
	for interactiveInputPaused.Load() {
		paused = true
		select {
		case <-ctx.Done():
			return paused, false
		default:
		}
		time.Sleep(time.Millisecond)
	}
	return paused, true
}

// TestRawReaderAdoptsRequestedCaretAndInsertsThere is the other half of the
// composer gesture: the renderer resolves the click, the raw input reader —
// which owns the line buffer — adopts the position, and the next keystroke
// lands there.
func TestRawReaderAdoptsRequestedCaretAndInsertsThere(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer pr.Close()
	defer pw.Close()
	drainCaretRequest()

	events := readRawInputEvents(ctx, pr, io.Discard, stubRawInputController{}, nil)
	if _, err := pw.Write([]byte("hello")); err != nil {
		t.Fatalf("write: %v", err)
	}
	waitForDraft(t, events, "hello", 5)

	requestComposerCaret(2)
	moved := waitForDraft(t, events, "hello", 2)
	if moved.cursor != 2 {
		t.Fatalf("reader should adopt the requested caret, got %d", moved.cursor)
	}

	if _, err := pw.Write([]byte("X")); err != nil {
		t.Fatalf("write: %v", err)
	}
	typed := waitForDraft(t, events, "heXllo", 3)
	if typed.draft != "heXllo" {
		t.Fatalf("typing after a click should insert at the caret, got %q", typed.draft)
	}
}

// TestReaderTakesNoEditsWhileTheComposerIsReadOnly pins the reader half of a
// view that takes no input (a subagent's view while it is idle): typed text, a
// paste and the arrow keys change nothing, while Esc and Ctrl+C still reach the
// loop, since those are the keys that leave or stop things.
func TestReaderTakesNoEditsWhileTheComposerIsReadOnly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer pr.Close()
	defer pw.Close()

	composerReadOnly.Store(true)
	t.Cleanup(func() { composerReadOnly.Store(false) })

	events := readRawInputEvents(ctx, pr, io.Discard, stubRawInputController{}, nil)
	if _, err := pw.Write([]byte("abc")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := pw.Write([]byte("\x1b[200~xyz\x1b[201~")); err != nil {
		t.Fatalf("write paste: %v", err)
	}
	if _, err := pw.Write([]byte("\x1b[A")); err != nil {
		t.Fatalf("write arrow: %v", err)
	}
	deadline := time.After(300 * time.Millisecond)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatal("the reader stopped")
			}
			if ev.kind == inputEventDraft && strings.Contains(ev.draft, "abc") {
				t.Fatalf("a read-only composer took a draft: %q", ev.draft)
			}
			if ev.kind == inputEventPaste && strings.Contains(ev.paste, "xyz") {
				t.Fatalf("a read-only composer took a paste: %q", ev.paste)
			}
		case <-deadline:
			// Esc is not an edit: it still reaches the loop.
			if _, err := pw.Write([]byte{0x1b}); err != nil {
				t.Fatalf("write esc: %v", err)
			}
			got := nextNonDraftEvent(t, events)
			if got.kind != inputEventHotkey || got.hotkey != hotkeyEscapeInterrupt {
				t.Fatalf("Esc while read-only = %#v, want the interrupt hotkey", got)
			}
			return
		}
	}
}

// TestRawReaderClampsRequestedCaretToItsBuffer covers the race the request is
// designed for: the click was resolved against a painted buffer, so a position
// past the buffer the reader holds now is clamped instead of trusted.
func TestRawReaderClampsRequestedCaretToItsBuffer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer pr.Close()
	defer pw.Close()
	drainCaretRequest()

	events := readRawInputEvents(ctx, pr, io.Discard, stubRawInputController{}, nil)
	if _, err := pw.Write([]byte("ab")); err != nil {
		t.Fatalf("write: %v", err)
	}
	waitForDraft(t, events, "ab", 2)

	requestComposerCaret(99)
	if _, err := pw.Write([]byte("Z")); err != nil {
		t.Fatalf("write: %v", err)
	}
	typed := waitForDraft(t, events, "abZ", 3)
	if typed.draft != "abZ" {
		t.Fatalf("an out-of-range caret must clamp to the end of the buffer, got %q", typed.draft)
	}
}

// waitForDraft reads events until a draft with the given text and cursor
// arrives.
func waitForDraft(t *testing.T, events <-chan inputEvent, draft string, cursor int) inputEvent {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatalf("input channel closed waiting for draft %q cursor %d", draft, cursor)
			}
			if ev.kind == inputEventDraft && ev.draft == draft && ev.cursor == cursor {
				return ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for draft %q cursor %d", draft, cursor)
		}
	}
}

// The composer holds a typed character for up to one burst interval before it is
// inserted, so that a fast burst is not painted character by character. Every
// path that can run during that window must hand the held character back, never
// drop it: the reader has already accepted those keystrokes. These three cases
// are the paths that used to lose one character each.

func TestPasteBurstHeldCharacterSurvivesTheNextKey(t *testing.T) {
	base := time.Now()
	var p pasteBurstState

	if got := p.onASCIIChar('x', base); got != pasteBurstCharDecisionRetainFirstChar {
		t.Fatalf("first char decision = %v, want the character to be held", got)
	}
	// The next key flushes whatever is held before it acts — Tab, a click, '/',
	// Escape and every other non-plain key take this path.
	if got := p.flushBeforeModifiedInput(); got != "x" {
		t.Fatalf("flushBeforeModifiedInput() = %q, want %q: the held character was discarded", got, "x")
	}
}

func TestPasteBurstHeldCharacterSurvivesABurstWindowReset(t *testing.T) {
	base := time.Now()
	var p pasteBurstState

	p.onASCIIChar('x', base)
	// The non-character paths reset the burst window (consecutive-char count and
	// the Enter-suppression deadline). That reset must not strand a character
	// the reader is holding, because the idle flush is the only other way it can
	// reach the composer.
	p.clearWindowAfterNonChar()

	flush := p.flushIfDue(base.Add(time.Second))
	if flush.kind != pasteBurstResultTyped || flush.text != "x" {
		t.Fatalf("flushIfDue() = %+v, want the held character typed out as %q", flush, "x")
	}
}

func TestPasteBurstSecondCharacterDoesNotEraseTheFirst(t *testing.T) {
	base := time.Now()
	var p pasteBurstState

	p.onASCIIChar('r', base)
	// Just outside the burst interval: too slow to continue a burst, so the
	// second character must not overwrite the first.
	p.onASCIIChar('e', base.Add(pasteBurstCharInterval+time.Millisecond))

	flush := p.flushIfDue(base.Add(time.Second))
	if flush.text != "re" {
		t.Fatalf("flushIfDue() = %+v, want both characters as %q", flush, "re")
	}
}

// TestReadRawInputEventsKeepsACharTypedBeforeTheRosterStopKey drives the same
// window through the real reader. The roster-stop shortcut intercepts a bare 'x'
// only while the composer holds what it held when the roster took focus, and
// text the reader is still holding is typed input: it must be committed rather
// than dropped along with the shortcut's burst-window reset, and the 'x' after
// it must be ordinary input.
func TestReadRawInputEventsKeepsACharTypedBeforeTheRosterStopKey(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()

	// The shortcut only arms while a roster row is selected; the composer
	// was empty when it did.
	armRosterStop(t, "")

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
	if _, err := w.Write([]byte("a")); err != nil { // held, not yet committed
		t.Fatalf("write char: %v", err)
	}
	if _, err := w.Write([]byte("x")); err != nil { // roster stop, if the line is empty
		t.Fatalf("write roster key: %v", err)
	}
	// Let both characters settle into the reader's line before submitting: Enter
	// pressed while input is still held is the multi-line/paste gesture, not a
	// submit.
	time.Sleep(40 * time.Millisecond)
	if _, err := w.Write([]byte("\r")); err != nil { // submit
		t.Fatalf("write enter: %v", err)
	}

	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				_ = w.Close()
				t.Fatal("channel closed before the submitted line")
			}
			if ev.kind != inputEventLine {
				continue
			}
			_ = w.Close()
			if ev.line != "ax" {
				t.Fatalf("submitted line = %q, want %q: input typed before the roster key was dropped", ev.line, "ax")
			}
			return
		case <-deadline:
			_ = w.Close()
			t.Fatal("timed out waiting for the submitted line")
		}
	}
}

// typeRawInputText writes text the way a person types it, one byte per pause
// longer than the paste-burst interval, so every character reaches the
// reader's line as typed input rather than as one pasted block.
func typeRawInputText(t *testing.T, w *os.File, text string) {
	t.Helper()
	for _, b := range []byte(text) {
		if _, err := w.Write([]byte{b}); err != nil {
			t.Fatalf("write %q: %v", b, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// rawInputEventsUntil reads a raw reader's events until a predicate holds and
// hands back everything it read on the way, the match included.
func rawInputEventsUntil(t *testing.T, events <-chan inputEvent, match func(inputEvent) bool) []inputEvent {
	t.Helper()
	deadline := time.After(3 * time.Second)
	var got []inputEvent
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatalf("reader closed before the expected event; events so far: %+v", got)
			}
			got = append(got, ev)
			if match(ev) {
				return got
			}
		case <-deadline:
			t.Fatalf("timed out waiting for the expected event; events so far: %+v", got)
		}
	}
}

func rawInputDraftEvent(ev inputEvent) bool { return ev.kind == inputEventDraft }

func rawInputLineEvent(ev inputEvent) bool { return ev.kind == inputEventLine }

func rosterStopHotkeys(events []inputEvent) int {
	n := 0
	for _, ev := range events {
		if ev.kind == inputEventHotkey && ev.hotkey == hotkeyRosterStop {
			n++
		}
	}
	return n
}

// armRosterStop does what the event loop does when the roster takes focus on
// a subagent row: it arms the shortcut with the draft the composer shows.
func armRosterStop(t *testing.T, draft string) {
	t.Helper()
	agentRosterStopArmed.Store(&draft)
	t.Cleanup(func() { agentRosterStopArmed.Store(nil) })
}

// TestReadRawInputEventsRosterStopKeyStopsWithTextInTheComposer is the owner's
// report (2026-12-04): with a draft already typed, focusing the roster and
// pressing x typed an x instead of stopping the subagent. The shortcut is
// armed with the draft the composer showed when the roster took focus, and an
// x that finds the line still equal to it stops whatever the line holds.
func TestReadRawInputEventsRosterStopKeyStopsWithTextInTheComposer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)

	// The draft typed before the roster takes focus, committed character by
	// character on the reader's idle timer.
	typeRawInputText(t, w, "fix the bug")
	rawInputEventsUntil(t, events, func(ev inputEvent) bool {
		return rawInputDraftEvent(ev) && ev.draft == "fix the bug"
	})
	armRosterStop(t, "fix the bug")

	if _, err := w.Write([]byte("x")); err != nil {
		t.Fatalf("write roster key: %v", err)
	}
	// Enter pressed while input is still held is the paste gesture, not a
	// submit: let the x settle first.
	time.Sleep(40 * time.Millisecond)
	if _, err := w.Write([]byte("\r")); err != nil {
		t.Fatalf("write enter: %v", err)
	}
	got := rawInputEventsUntil(t, events, rawInputLineEvent)

	if n := rosterStopHotkeys(got); n != 1 {
		t.Fatalf("roster stop hotkeys = %d, want 1: x with a draft in the composer must stop the subagent (events %+v)", n, got)
	}
	last := got[len(got)-1]
	if last.line != "fix the bug" {
		t.Fatalf("submitted line = %q, want %q: the roster key must not land in the draft", last.line, "fix the bug")
	}
}

// The other half of the contract: text typed after the roster took focus
// still turns the x into input, so "fix" typed on a focused roster does not
// stop the subagent. The draft the reader holds after that typing no longer
// equals the one the roster was armed with.
func TestReadRawInputEventsRosterStopKeyIsInputAfterTypingOnTheRoster(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)

	typeRawInputText(t, w, "fix the bug")
	rawInputEventsUntil(t, events, func(ev inputEvent) bool {
		return rawInputDraftEvent(ev) && ev.draft == "fix the bug"
	})
	armRosterStop(t, "fix the bug")

	// The event loop has not yet taken the focus back (it does that on the
	// draft), so the shortcut is still armed when the x arrives.
	if _, err := w.Write([]byte("s")); err != nil {
		t.Fatalf("write typed char: %v", err)
	}
	rawInputEventsUntil(t, events, func(ev inputEvent) bool {
		return rawInputDraftEvent(ev) && ev.draft == "fix the bugs"
	})
	if _, err := w.Write([]byte("x")); err != nil {
		t.Fatalf("write x: %v", err)
	}
	time.Sleep(40 * time.Millisecond)
	if _, err := w.Write([]byte("\r")); err != nil {
		t.Fatalf("write enter: %v", err)
	}
	got := rawInputEventsUntil(t, events, rawInputLineEvent)

	if n := rosterStopHotkeys(got); n != 0 {
		t.Fatalf("roster stop hotkeys = %d, want 0: an x after typing on the roster is input (events %+v)", n, got)
	}
	last := got[len(got)-1]
	if last.line != "fix the bugsx" {
		t.Fatalf("submitted line = %q, want %q", last.line, "fix the bugsx")
	}
}

// TestReadRawInputEventsSubmitsEveryCharacterWhateverTheTiming is the
// pipeline-level statement of the contract this reader owes the composer: every
// character written to the terminal reaches the submitted line, in order, at any
// typing speed. The speeds below are the ones the burst heuristic treats
// differently — an instantaneous write that reads as a paste, a fast burst, and
// a pace just inside and just outside the burst interval — so a regression in
// that machinery shows up here as a missing or reordered character.
func TestReadRawInputEventsSubmitsEveryCharacterWhateverTheTiming(t *testing.T) {
	const text = "read the sam"
	for _, gap := range []time.Duration{0, 2 * time.Millisecond, 5 * time.Millisecond, 9 * time.Millisecond} {
		t.Run(gap.String(), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatalf("pipe error: %v", err)
			}
			defer r.Close()

			events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
			go func() {
				for _, b := range []byte(text) {
					if _, err := w.Write([]byte{b}); err != nil {
						return
					}
					if gap > 0 {
						time.Sleep(gap)
					}
				}
				// Let the reader settle the last characters, then submit: Enter
				// pressed while input is still held inserts a newline instead.
				time.Sleep(typedPause())
				_, _ = w.Write([]byte("\r"))
			}()

			deadline := time.After(5 * time.Second)
			for {
				select {
				case ev, ok := <-events:
					if !ok {
						_ = w.Close()
						t.Fatal("channel closed before the submitted line")
					}
					if ev.kind != inputEventLine {
						continue
					}
					_ = w.Close()
					if ev.line != text {
						t.Fatalf("submitted line = %q, want %q", ev.line, text)
					}
					return
				case <-deadline:
					_ = w.Close()
					t.Fatal("timed out waiting for the submitted line")
				}
			}
		})
	}
}

// startSelectionReader runs the raw input reader over a pipe and seeds its
// buffer, so a test can publish a mouse selection and watch one key act on it.
// The seed goes through the reader's own channel: the buffer belongs to the
// reader, and that channel is the only way in.
func startSelectionReader(t *testing.T, text string) (<-chan inputEvent, *os.File) {
	t.Helper()
	return startSelectionReaderAt(t, text, seedCursorEnd)
}

// startSelectionReaderAt runs the reader with the caret at a rune offset, so a
// test can aim a key at a character in the middle of the buffer.
func startSelectionReaderAt(t *testing.T, text string, at int) (<-chan inputEvent, *os.File) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
	t.Cleanup(func() {
		cancel()
		_ = w.Close()
		_ = r.Close()
		for range events {
		}
		composerSelectionRange.Store(nil)
	})
	drainInteractiveInputSeedQueue()
	interactiveInputSeedCh <- interactiveInputSeed{text: text, cursor: at}
	if ev := nextDraftEvent(t, events); ev.draft != text {
		t.Fatalf("seed draft = %q, want %q", ev.draft, text)
	}
	return events, w
}

// nextDraftEvent returns the next draft the reader posts, skipping the other
// events a burst can produce along the way.
func nextDraftEvent(t *testing.T, events <-chan inputEvent) inputEvent {
	t.Helper()
	return nextDraftMatching(t, events, func(string) bool { return true })
}

// nextDraftMatching returns the next draft whose text satisfies want.
func nextDraftMatching(t *testing.T, events <-chan inputEvent, want func(string) bool) inputEvent {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatal("channel closed while waiting for a draft")
			}
			if ev.kind == inputEventDraft && want(ev.draft) {
				return ev
			}
		case <-deadline:
			t.Fatal("timed out waiting for a draft")
		}
	}
}

// TestComposerSelectionDeleteReplacesTheCaretDelete is the reported bug: a
// mouse selection in the composer was ignored, so Delete removed the rune
// before the caret — somewhere else entirely.
func TestComposerSelectionDeleteReplacesTheCaretDelete(t *testing.T) {
	events, w := startSelectionReader(t, "hello world foo")

	composerSelectionRange.Store(&[2]int{6, 11}) // "world"
	if _, err := w.Write([]byte{0x7f}); err != nil {
		t.Fatalf("write backspace: %v", err)
	}

	ev := nextDraftEvent(t, events)
	if ev.draft != "hello  foo" {
		t.Fatalf("Delete over a selection should remove it, got %q", ev.draft)
	}
	if ev.cursor != 6 {
		t.Fatalf("the caret must land at the start of the selection, got %d", ev.cursor)
	}
}

// TestComposerSelectionTypingReplacesTheSelection covers the editor convention
// the whole change exists for: typing over a selection replaces it.
func TestComposerSelectionTypingReplacesTheSelection(t *testing.T) {
	events, w := startSelectionReader(t, "hello world foo")

	composerSelectionRange.Store(&[2]int{6, 11})
	if _, err := w.Write([]byte{'Q'}); err != nil {
		t.Fatalf("write rune: %v", err)
	}

	ev := nextDraftMatching(t, events, func(draft string) bool { return strings.Contains(draft, "Q") })
	if ev.draft != "hello Q foo" {
		t.Fatalf("typing over a selection should replace it, got %q", ev.draft)
	}
	if ev.cursor != 7 {
		t.Fatalf("the caret must follow the typed rune, got %d", ev.cursor)
	}
}

// TestComposerSelectionDeleteOnWideRunes pins the other half of the wide-rune
// drag bug: once the range names whole runes, Delete removes exactly them. The
// fix belongs to the mapping, never to a compensating off-by-one in the editor.
func TestComposerSelectionDeleteOnWideRunes(t *testing.T) {
	events, w := startSelectionReader(t, "你好世界")

	composerSelectionRange.Store(&[2]int{1, 3}) // 好世
	if _, err := w.Write([]byte{0x7f}); err != nil {
		t.Fatalf("write backspace: %v", err)
	}

	ev := nextDraftEvent(t, events)
	if ev.draft != "你界" {
		t.Fatalf("Delete over a wide-rune selection should remove both runes, got %q", ev.draft)
	}
	if ev.cursor != 1 {
		t.Fatalf("the caret must land at the start of the selection, got %d", ev.cursor)
	}
}

// TestComposerSelectionIsConsumedOnce guards the "one key, one edit" rule: the
// range is handed over exactly once, so a second Delete deletes one rune rather
// than the same span again.
func TestComposerSelectionIsConsumedOnce(t *testing.T) {
	events, w := startSelectionReader(t, "hello world foo")

	composerSelectionRange.Store(&[2]int{6, 11})
	if _, err := w.Write([]byte{0x7f}); err != nil {
		t.Fatalf("write first backspace: %v", err)
	}
	if ev := nextDraftEvent(t, events); ev.draft != "hello  foo" {
		t.Fatalf("first Delete should remove the selection, got %q", ev.draft)
	}

	if _, err := w.Write([]byte{0x7f}); err != nil {
		t.Fatalf("write second backspace: %v", err)
	}
	ev := nextDraftEvent(t, events)
	if ev.draft != "hello foo" || ev.cursor != 5 {
		t.Fatalf("a second Delete should delete one rune, got %q at %d", ev.draft, ev.cursor)
	}
}

// TestComposerSelectionIsDroppedWhenTheDraftIsReplaced keeps a published range
// from outliving the buffer it was measured against: a seeded draft is a
// different text, and the range now names characters it never had.
func TestComposerSelectionIsDroppedWhenTheDraftIsReplaced(t *testing.T) {
	events, w := startSelectionReader(t, "hello world foo")

	composerSelectionRange.Store(&[2]int{6, 11})
	interactiveInputSeedCh <- interactiveInputSeed{text: "fresh", cursor: seedCursorEnd}
	if ev := nextDraftEvent(t, events); ev.draft != "fresh" {
		t.Fatalf("seed draft = %q, want %q", ev.draft, "fresh")
	}

	if _, err := w.Write([]byte{0x7f}); err != nil {
		t.Fatalf("write backspace: %v", err)
	}
	if ev := nextDraftEvent(t, events); ev.draft != "fres" {
		t.Fatalf("a replaced draft must not be cut with the old range, got %q", ev.draft)
	}
}

// forwardDelete is the key an Apple fn+Delete or a PC's Delete sends. The
// composer had no binding for it, so it reached the reader and was dropped.
var forwardDelete = []byte{0x1b, '[', '3', '~'}

// TestComposerForwardDeleteRemovesTheRuneUnderTheCaret is the contract: the
// caret stays where it is and the character under it goes.
func TestComposerForwardDeleteRemovesTheRuneUnderTheCaret(t *testing.T) {
	events, w := startSelectionReaderAt(t, "hello", 2)

	if _, err := w.Write(forwardDelete); err != nil {
		t.Fatalf("write forward delete: %v", err)
	}

	ev := nextDraftEvent(t, events)
	if ev.draft != "helo" {
		t.Fatalf("forward delete should remove the rune under the caret, got %q", ev.draft)
	}
	if ev.cursor != 2 {
		t.Fatalf("forward delete must leave the caret alone, got %d", ev.cursor)
	}
}

// TestComposerForwardDeleteTakesTheSelection covers the editor convention the
// key shares with Backspace: a selection is the key's whole edit, once.
func TestComposerForwardDeleteTakesTheSelection(t *testing.T) {
	events, w := startSelectionReaderAt(t, "hello world foo", 6)

	composerSelectionRange.Store(&[2]int{6, 11}) // "world"
	if _, err := w.Write(forwardDelete); err != nil {
		t.Fatalf("write forward delete: %v", err)
	}
	ev := nextDraftEvent(t, events)
	if ev.draft != "hello  foo" || ev.cursor != 6 {
		t.Fatalf("forward delete over a selection should remove it, got %q at %d", ev.draft, ev.cursor)
	}

	if _, err := w.Write(forwardDelete); err != nil {
		t.Fatalf("write second forward delete: %v", err)
	}
	ev = nextDraftEvent(t, events)
	if ev.draft != "hello foo" || ev.cursor != 6 {
		t.Fatalf("a second forward delete should remove one rune, got %q at %d", ev.draft, ev.cursor)
	}
}

// TestComposerForwardDeleteAtTheEndOfTheDraftIsANoOp keeps the key from
// posting a draft — a redraw, and a history-browse reset — when there is
// nothing after the caret to remove.
func TestComposerForwardDeleteAtTheEndOfTheDraftIsANoOp(t *testing.T) {
	events, w := startSelectionReader(t, "ab")

	if _, err := w.Write(forwardDelete); err != nil {
		t.Fatalf("write forward delete: %v", err)
	}
	if _, err := w.Write([]byte{'X'}); err != nil {
		t.Fatalf("write rune: %v", err)
	}

	ev := nextDraftMatching(t, events, func(draft string) bool { return strings.Contains(draft, "X") })
	if ev.draft != "abX" || ev.cursor != 3 {
		t.Fatalf("forward delete at the end must delete nothing, got %q at %d", ev.draft, ev.cursor)
	}
}

// TestComposerForwardDeleteOnAHardNewlineJoinsTheLines is the mirror of
// Backspace at the start of a line, which merges it with the one above.
func TestComposerForwardDeleteOnAHardNewlineJoinsTheLines(t *testing.T) {
	events, w := startSelectionReaderAt(t, "ab\ncd", 2)

	if _, err := w.Write(forwardDelete); err != nil {
		t.Fatalf("write forward delete: %v", err)
	}

	ev := nextDraftEvent(t, events)
	if ev.draft != "abcd" || ev.cursor != 2 {
		t.Fatalf("forward delete on a newline should join the lines, got %q at %d", ev.draft, ev.cursor)
	}
}

// nextLineEvent returns the next submitted line the reader posts.
func nextLineEvent(t *testing.T, events <-chan inputEvent) inputEvent {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatal("channel closed while waiting for a submitted line")
			}
			if ev.kind == inputEventLine {
				return ev
			}
		case <-deadline:
			t.Fatal("timed out waiting for a submitted line")
		}
	}
}

// TestReaderDoesNotEchoEmptyDraftAfterOverlayAccept pins the reader half of the
// lost-attachment bug: an Enter that answers an open @ picker is the surface
// choosing a row, not the user clearing the draft. Publishing the now-empty
// buffer anyway told the surface "the user deleted everything", and its
// attachment bookkeeping (syncAttachmentsWithDraft) pruned the chip the accept
// had just added — so the composer showed an image the turn never carried.
func TestReaderDoesNotEchoEmptyDraftAfterOverlayAccept(t *testing.T) {
	mentionOverlayActive.Store(true)
	t.Cleanup(func() {
		mentionOverlayActive.Store(false)
		drainInteractiveInputSeedQueue()
	})
	events, w := startSelectionReader(t, "")

	if _, err := w.Write([]byte("@x")); err != nil {
		t.Fatalf("write mention token: %v", err)
	}
	// Enter has to arrive as its own key: pressed while the burst is still held
	// it is the multi-line gesture, not a submit.
	time.Sleep(typedPause())
	if _, err := w.Write([]byte("\r")); err != nil {
		t.Fatalf("write mention accept: %v", err)
	}
	if line := nextLineEvent(t, events); line.line != "@x" {
		t.Fatalf("submitted line = %q, want %q", line.line, "@x")
	}
	select {
	case ev := <-events:
		if ev.kind == inputEventDraft && ev.draft == "" {
			t.Fatal("reader published an empty draft after an overlay accept: " +
				"the surface reads that as the user clearing the draft and drops " +
				"the attachment the accept just added")
		}
		t.Fatalf("unexpected event after an overlay accept: %#v", ev)
	case <-time.After(250 * time.Millisecond):
	}

	// The surface adopts the selection and re-seeds the reader; the echo is the
	// accepted draft, and it is what keeps the attachment alive.
	seedInteractiveInput("[Image #1]", seedCursorEnd)
	if ev := nextDraftEvent(t, events); ev.draft != "[Image #1]" {
		t.Fatalf("seed echo = %q, want %q", ev.draft, "[Image #1]")
	}
}

// TestReaderEchoesEmptyDraftAfterPlainSubmit is the control: with no picker
// open, Enter really is a submission of this buffer, so the empty draft that
// follows is authoritative and must keep being published — the composer
// clearing itself after a send rides on it.
func TestReaderEchoesEmptyDraftAfterPlainSubmit(t *testing.T) {
	events, w := startSelectionReader(t, "")

	if _, err := w.Write([]byte("hello")); err != nil {
		t.Fatalf("write text: %v", err)
	}
	time.Sleep(typedPause())
	if _, err := w.Write([]byte("\r")); err != nil {
		t.Fatalf("write submit: %v", err)
	}
	if line := nextLineEvent(t, events); line.line != "hello" {
		t.Fatalf("submitted line = %q, want %q", line.line, "hello")
	}
	if ev := nextDraftEvent(t, events); ev.draft != "" {
		t.Fatalf("a plain submit must still echo an empty draft, got %q", ev.draft)
	}
}

// TestOverlayAcceptKeepsComposerAttachmentThroughSeedEcho is the surface-side
// twin of TestReaderDoesNotEchoEmptyDraftAfterOverlayAccept: accept an @ image,
// then apply the draft the reader echoes back. A reader that also published the
// stale empty buffer would clear the attachment here instead.
func TestOverlayAcceptKeepsComposerAttachmentThroughSeedEcho(t *testing.T) {
	root := t.TempDir()
	writeTinyPNG(t, filepath.Join(root, "small.png"))
	setMentionRoot(root)
	t.Cleanup(func() {
		setMentionRoot("")
		drainInteractiveInputSeedQueue()
	})

	state := &streamState{}
	state.composer.DraftText = "@small"
	state.composer.Cursor = len([]rune("@small"))
	state.composer.MentionOverlay = &MentionOverlay{
		Active:     true,
		TokenStart: 0,
		TokenEnd:   len([]rune("@small")),
		Visible:    []MentionCandidate{{Path: "small.png"}},
	}

	acc, ok := state.composer.AcceptMentionSelection()
	if !ok {
		t.Fatal("accept failed")
	}
	state.applyMentionAcceptance(acc)
	if got := len(state.composer.Attachments); got != 1 {
		t.Fatalf("attachments after accept = %d, want 1", got)
	}
	if want := imageAttachmentPlaceholder(0); state.composer.DraftText != want {
		t.Fatalf("draft after accept = %q, want the chip %q", state.composer.DraftText, want)
	}

	// The seed echo the reader sends back after the surface re-seeded it.
	state.syncAttachmentsWithDraft(state.composer.DraftText)
	if got := len(state.composer.Attachments); got != 1 {
		t.Fatalf("the seed echo pruned the accepted image: %d attachments left", got)
	}

	// And this is what the stale empty draft used to do: the reason the reader
	// must not publish one for an accept.
	state.syncAttachmentsWithDraft("")
	if got := len(state.composer.Attachments); got != 0 {
		t.Fatalf("an empty draft clears attachments, got %d left", got)
	}
}

// TestReadRawInputEventsReadsCmdCFromAKeyReport: Cmd+C never arrives as a byte
// — Terminal.app keeps it and other terminals report it only as a CSI-u key
// report — so the report is what a macOS copy has to be read from. With a
// selection it copies; with none it does nothing at all, never Ctrl+C's clear.
func TestReadRawInputEventsReadsCmdCFromAKeyReport(t *testing.T) {
	var selected atomic.Bool
	probe := selected.Load
	viewportSelectionProbe.Store(&probe)
	t.Cleanup(func() { viewportSelectionProbe.Store(nil) })

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	defer w.Close()
	events := readRawInputEvents(context.Background(), r, io.Discard, stubRawInputController{}, nil)
	const draft = "hello"
	if _, err := w.Write([]byte(draft)); err != nil {
		t.Fatalf("write content: %v", err)
	}

	selected.Store(true)
	if _, err := w.Write([]byte("\x1b[99;9u")); err != nil {
		t.Fatalf("write cmd+c: %v", err)
	}
	if ev := nextNonDraftEvent(t, events); ev.kind != inputEventHotkey || ev.hotkey != hotkeyCopySelection {
		t.Fatalf("cmd+c with text selected should copy it, got %#v", ev)
	}

	// Nothing selected: the key is spent, not turned into Ctrl+C's clear.
	selected.Store(false)
	if _, err := w.Write([]byte("\x1b[99;9u")); err != nil {
		t.Fatalf("write cmd+c: %v", err)
	}
	if _, err := w.Write([]byte("x")); err != nil {
		t.Fatalf("write x: %v", err)
	}
	select {
	case ev := <-events:
		if ev.kind == inputEventHotkey {
			t.Fatalf("cmd+c with nothing selected must do nothing, got %#v", ev)
		}
		if ev.kind == inputEventDraft && ev.draft != draft+"x" {
			t.Fatalf("cmd+c with nothing selected must leave the draft alone, got %q", ev.draft)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("typing after cmd+c produced nothing")
	}
}

// TestReadRawInputEventsCtrlCAsAKeyReport: a terminal on the kitty keyboard
// protocol reports Ctrl+C as a key report too, and it must keep Ctrl+C's
// meaning — with a selection it copies, without one it clears the draft.
func TestReadRawInputEventsCtrlCAsAKeyReport(t *testing.T) {
	var selected atomic.Bool
	probe := selected.Load
	viewportSelectionProbe.Store(&probe)
	t.Cleanup(func() { viewportSelectionProbe.Store(nil) })

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	defer w.Close()
	events := readRawInputEvents(context.Background(), r, io.Discard, stubRawInputController{}, nil)
	if _, err := w.Write([]byte("hello")); err != nil {
		t.Fatalf("write content: %v", err)
	}

	selected.Store(true)
	if _, err := w.Write([]byte("\x1b[99;5u")); err != nil {
		t.Fatalf("write ctrl+c report: %v", err)
	}
	if ev := nextNonDraftEvent(t, events); ev.kind != inputEventHotkey || ev.hotkey != hotkeyCopySelection {
		t.Fatalf("ctrl+c with text selected should copy it, got %#v", ev)
	}

	selected.Store(false)
	if _, err := w.Write([]byte("\x1b[99;5u")); err != nil {
		t.Fatalf("write ctrl+c report: %v", err)
	}
	if ev := nextNonDraftEvent(t, events); ev.kind != inputEventHotkey || ev.hotkey != hotkeyClearInput {
		t.Fatalf("ctrl+c with nothing selected should clear the draft, got %#v", ev)
	}
}

// TestReadRawInputEventsCtrlCCopiesASelection is the reader's half of Ctrl+C
// over selected text: it becomes the copy and leaves the draft it would
// otherwise have cleared, and with nothing selected it is Ctrl+C again.
func TestReadRawInputEventsCtrlCCopiesASelection(t *testing.T) {
	var selected atomic.Bool
	selected.Store(true)
	probe := selected.Load
	viewportSelectionProbe.Store(&probe)
	t.Cleanup(func() { viewportSelectionProbe.Store(nil) })

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()
	defer w.Close()
	events := readRawInputEvents(context.Background(), r, io.Discard, stubRawInputController{}, nil)
	if _, err := w.Write([]byte("hello")); err != nil {
		t.Fatalf("write content: %v", err)
	}
	if _, err := w.Write([]byte{0x03}); err != nil {
		t.Fatalf("write ctrl+c: %v", err)
	}
	if ev := nextNonDraftEvent(t, events); ev.kind != inputEventHotkey || ev.hotkey != hotkeyCopySelection {
		t.Fatalf("ctrl+c with text selected should copy it, got %#v", ev)
	}

	selected.Store(false)
	if _, err := w.Write([]byte{0x03}); err != nil {
		t.Fatalf("write ctrl+c: %v", err)
	}
	// The draft the copy left is still there for this Ctrl+C to clear.
	if ev := nextNonDraftEvent(t, events); ev.kind != inputEventHotkey || ev.hotkey != hotkeyClearInput {
		t.Fatalf("ctrl+c with nothing selected should clear the draft, got %#v", ev)
	}
}

// TestReadRawInputEventsCtrlPEmitsThePaidTierSwitch pins the key the paid-tier
// notice offers. A hotkey constant plus a comparison in the loop is not a key:
// the byte has to be parsed into the event, or the notice promises something
// that cannot be pressed.
func TestReadRawInputEventsCtrlPEmitsThePaidTierSwitch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
	if _, err := w.Write([]byte{0x10}); err != nil {
		t.Fatalf("write ctrl-p: %v", err)
	}
	ev := nextNonDraftEvent(t, events)
	if ev.kind != inputEventHotkey || ev.hotkey != hotkeyPaidTierSwitch {
		t.Fatalf("expected the paid-tier switch hotkey, got %#v", ev)
	}
	_ = w.Close()
}

// A key typed while a modal owns the input belongs to the modal, on every
// platform.
//
// The reader stops only once it has reached its pause check, and a modal
// takes the input before that: a key typed in the window between the two
// would otherwise go to the composer, and the person pressed a key on the
// panel that just opened and the panel never saw it.
func TestReaderHandsAKeyToTheModalThatOwnsTheInput(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, testRawInputHistoryStore{})
	t.Cleanup(func() {
		cancel()
		r.Close()
		w.Close()
		for range events {
		}
	})
	// A modal owns the input and the reader has not stopped yet: the window
	// the handover covers. The depth is the ownership signal, so the reader
	// reads and the key is the modal's.
	interactiveInputPauseDepth.Store(1)
	t.Cleanup(func() { interactiveInputPauseDepth.Store(0) })

	if _, err := w.WriteString("x"); err != nil {
		t.Fatalf("write to the reader: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for {
		if b, ok := takePendingTerminalInputByte(); ok {
			if b != 'x' {
				t.Fatalf("the modal got %q, want the key that was typed", b)
			}
			return
		}
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatal("the input pipeline closed before the key reached the modal")
			}
			if ev.kind == inputEventDraft && ev.draft != "" {
				t.Fatalf("the composer took the key a modal owns: %q", ev.draft)
			}
		case <-time.After(5 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("the key never reached the modal that owns the input")
		}
	}
}

// End to end through the real background reader and handChunkToModal: a window
// focus report the reader takes while the modal owns the input lands in the
// pending queue and must not cancel an open user_interaction form as an Esc.
func TestFocusReportHandedOverByRealReaderDoesNotCancelQuestion(t *testing.T) {
	takePendingTerminalInput()
	t.Cleanup(func() { takePendingTerminalInput() })

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, testRawInputHistoryStore{})
	t.Cleanup(func() {
		cancel()
		r.Close()
		w.Close()
		for range events {
		}
	})
	interactiveInputPauseDepth.Store(1)
	t.Cleanup(func() { interactiveInputPauseDepth.Store(0) })

	for _, seq := range []string{"\x1b[O", "\x1b[I"} {
		if _, err := w.WriteString(seq); err != nil {
			t.Fatalf("write focus report: %v", err)
		}
		// The reader polls on a 20ms cadence while unpaused (only the modal's
		// pause depth is held here, exactly as in the handoff window). Give it
		// time to read this whole report and hand it to the modal queue.
		time.Sleep(40 * time.Millisecond)

		rs := newRawSelector(r, nil)
		overlay := questionOverlayForInputTest(t, rs)
		key, err := rs.readKey()
		if err != nil {
			t.Fatalf("readKey: %v", err)
		}
		decision, done := overlay.handleKey(key)
		if done || decision.Cancelled {
			t.Fatalf("real reader handoff of %q cancelled the question: key=%+v", seq, key)
		}
		if got := takePendingTerminalInput(); len(got) != 0 {
			t.Fatalf("bytes left after %q: %q", seq, got)
		}
	}
}

// pngTestHeader is the full 8-byte PNG signature. Mention classification
// sniffs content, so a stub shorter than this is not recognized as an image.
var pngTestHeader = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}

func newMentionTestRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "internal", "webui"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "internal", "webui", "x.go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// No index reset needed: the engine caches per root, and every test gets a
	// fresh temp root.
	setMentionRoot(root)
	return root
}

func TestUpdateMentionOverlayLifecycle(t *testing.T) {
	newMentionTestRoot(t)
	c := &ComposerState{}

	c.Cursor = 1
	c.HandleDraftUpdate("@", nil)
	if c.MentionOverlay == nil || !c.MentionOverlay.Active || len(c.MentionOverlay.Visible) == 0 {
		t.Fatalf("overlay did not open: %#v", c.MentionOverlay)
	}

	c.Cursor = 4
	c.HandleDraftUpdate("@int", nil)
	if c.MentionOverlay == nil || c.MentionOverlay.Query != "int" {
		t.Fatalf("overlay did not refilter: %#v", c.MentionOverlay)
	}

	c.Cursor = 5
	c.HandleDraftUpdate("@int ", nil)
	if c.MentionOverlay != nil {
		t.Fatalf("overlay should close on space")
	}

	c.Cursor = 1
	c.HandleDraftUpdate("/", nil)
	if c.MentionOverlay != nil {
		t.Fatal("mention overlay active alongside slash overlay")
	}
}

// 选择器是从草稿派生出来的，而「谁持有键盘」的闸门必须与「有没有可选项」一致：
// 0 候选的 @ 菜单（"(no matching files)"）与 0 匹配的 / 面板（"No matching commands"）都不该
// 扣押 ↑/↓/Tab，也不该在 Enter 时抑制「草稿已空」的回声；反过来，有可选项时它们照旧持键。
func TestComposerPickersHoldTheKeyboardOnlyWithRows(t *testing.T) {
	newMentionTestRoot(t)
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	state := &streamState{sessionID: "conv", session: &fakeSession{}}
	t.Cleanup(func() {
		mentionOverlayActive.Store(false)
		slashOverlayActive.Store(false)
		composerReadOnly.Store(false)
		setMentionRoot("")
	})

	// 0 候选的 @ 菜单：画出来，但不持键。
	draft := "@vscode/test-electron"
	state.composer.Cursor = len([]rune(draft))
	state.composer.HandleDraftUpdate(draft, nil)
	if state.composer.MentionOverlay == nil {
		t.Fatalf("fixture: %q must open the picker", draft)
	}
	renderComposerWithState(renderer, state)
	lines := stripANSI(strings.Join(renderer.buildComposerBlock(renderer.composerState, 100).lines, "\n"))
	if !strings.Contains(lines, "(no matching files)") {
		t.Fatalf("fixture: the empty menu must be drawn, got %q", lines)
	}
	if mentionOverlayActive.Load() {
		t.Fatal("a picker with no candidates claimed the keyboard")
	}

	// 发送路径：草稿走了，选择器不能留下（resetComposerForActiveRunDraft）。
	state.composer.Text = draft
	state.resetComposerForActiveRunDraft()
	renderComposerWithState(renderer, state)
	if state.composer.MentionOverlay != nil {
		t.Fatalf("the emptied draft kept the picker: %#v", state.composer.MentionOverlay)
	}
	if mentionOverlayActive.Load() {
		t.Fatal("the emptied draft still claims the keyboard")
	}
	lines = stripANSI(strings.Join(renderer.buildComposerBlock(renderer.composerState, 100).lines, "\n"))
	if strings.Contains(lines, "(no matching files)") {
		t.Fatalf("the composer still draws the dead menu: %q", lines)
	}

	// 有候选时闸门照旧：rows 在，方向键归菜单。
	state.composer.Cursor = 1
	state.composer.HandleDraftUpdate("@", nil)
	renderComposerWithState(renderer, state)
	if !mentionOverlayActive.Load() {
		t.Fatal("a picker with rows must keep the arrow keys")
	}

	// / 选择器同一个形状：0 匹配时面板自己写着 "No matching commands"，但仍 Active=true。
	cmd := "/zzzznosuchcommand"
	state.composer.Cursor = len([]rune(cmd))
	state.composer.HandleDraftUpdate(cmd, nil)
	if state.composer.SlashOverlay == nil {
		t.Fatalf("fixture: %q must open the slash picker", cmd)
	}
	if len(state.composer.SlashOverlay.Visible) != 0 {
		t.Fatalf("fixture: %q must match nothing, got %d rows", cmd, len(state.composer.SlashOverlay.Visible))
	}
	renderComposerWithState(renderer, state)
	if slashOverlayActive.Load() {
		t.Fatal("a slash picker with no matches claimed the keyboard")
	}

	// 有匹配的 / 查询（内建命令表里 /mod 恰好只命中一个）仍归菜单。
	state.composer.Cursor = len([]rune("/mod"))
	state.composer.HandleDraftUpdate("/mod", nil)
	renderComposerWithState(renderer, state)
	if state.composer.SlashOverlay == nil || len(state.composer.SlashOverlay.Visible) == 0 {
		t.Fatalf("fixture: /mod must match something: %+v", state.composer.SlashOverlay)
	}
	if !slashOverlayActive.Load() {
		t.Fatal("a slash picker with matches must keep the arrow keys")
	}
}

func TestMentionDismissSuppressionUntilDraftChanges(t *testing.T) {
	newMentionTestRoot(t)
	c := &ComposerState{}
	c.Cursor = 1
	c.HandleDraftUpdate("@", nil)
	if c.MentionOverlay == nil {
		t.Fatal("overlay did not open")
	}

	c.MentionOverlay = nil
	c.MentionDismissedDraft = "@"

	c.HandleDraftUpdate("@", nil)
	if c.MentionOverlay != nil {
		t.Fatal("overlay reopened on unchanged draft after dismissal")
	}
	c.Cursor = 2
	c.HandleDraftUpdate("@m", nil)
	if c.MentionOverlay == nil {
		t.Fatal("overlay did not reopen after draft changed")
	}
}

func TestAcceptMentionSelection(t *testing.T) {
	newMentionTestRoot(t)
	c := &ComposerState{}

	// A directory keeps the "@" so the token stays open for drill-down.
	c.Cursor = 4
	c.HandleDraftUpdate("@int", nil)
	if c.MentionOverlay == nil || len(c.MentionOverlay.Visible) == 0 {
		t.Fatalf("no candidates for @int: %#v", c.MentionOverlay)
	}
	c.MentionOverlay.SelectedIdx = 0
	acc, ok := c.AcceptMentionSelection()
	if !ok || acc.Draft != "@internal/" {
		t.Fatalf("dir accept: got %q %v", acc.Draft, ok)
	}
	if acc.Cursor != len([]rune("@internal/")) {
		t.Fatalf("dir accept cursor = %d, want %d", acc.Cursor, len([]rune("@internal/")))
	}
	if c.MentionOverlay == nil {
		t.Fatal("overlay closed on directory accept")
	}

	// A file resolves to a bare path: "@" is a picker affordance, not syntax
	// the model is ever told about.
	c.Cursor = len([]rune("@main.go"))
	c.HandleDraftUpdate("@main.go", nil)
	if c.MentionOverlay == nil || len(c.MentionOverlay.Visible) == 0 {
		t.Fatalf("no candidates for @main.go")
	}
	for i, cand := range c.MentionOverlay.Visible {
		if cand.Path == "main.go" {
			c.MentionOverlay.SelectedIdx = i
		}
	}
	acc, ok = c.AcceptMentionSelection()
	if !ok || acc.Draft != "main.go " {
		t.Fatalf("file accept: got %q %v", acc.Draft, ok)
	}
	if acc.ImagePath != "" {
		t.Fatalf("text file routed to the attachment pipeline: %q", acc.ImagePath)
	}
	if c.MentionOverlay != nil {
		t.Fatal("overlay still open after file accept")
	}
}

func TestAcceptMentionSelectionAttachesImageInsteadOfNamingIt(t *testing.T) {
	root := newMentionTestRoot(t)
	imgPath := filepath.Join(root, "shot.png")
	if err := os.WriteFile(imgPath, pngTestHeader, 0o644); err != nil {
		t.Fatal(err)
	}

	c := &ComposerState{}
	draft := "look at @shot.png"
	c.Cursor = len([]rune(draft))
	c.HandleDraftUpdate(draft, nil)
	if c.MentionOverlay == nil || len(c.MentionOverlay.Visible) == 0 {
		t.Fatalf("no candidates: %#v", c.MentionOverlay)
	}
	for i, cand := range c.MentionOverlay.Visible {
		if cand.Path == "shot.png" {
			c.MentionOverlay.SelectedIdx = i
		}
	}

	acc, ok := c.AcceptMentionSelection()
	if !ok {
		t.Fatal("accept failed")
	}
	if acc.ImagePath != imgPath {
		t.Fatalf("image path = %q, want %q", acc.ImagePath, imgPath)
	}
	// The token is gone entirely: the image arrives as an attachment, so
	// naming it in the prompt too would be redundant.
	if acc.Draft != "look at " {
		t.Fatalf("draft = %q, want the token removed", acc.Draft)
	}
	if want := len([]rune("look at ")); acc.Cursor != want {
		t.Fatalf("cursor = %d, want %d", acc.Cursor, want)
	}
	if c.MentionOverlay != nil {
		t.Fatal("overlay still open after image accept")
	}
}

func TestOverlayRowsFromMentionListsEveryCandidate(t *testing.T) {
	o := &MentionOverlay{Active: true, Visible: []MentionCandidate{
		{Path: "internal/", IsDir: true},
		{Path: "main.go"},
	}, SelectedIdx: 1}
	rows := overlayRowsFromMention(o)
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2", len(rows))
	}
	if rows[0].Lead+rows[0].Text != "+ internal/" || rows[0].Selected {
		t.Fatalf("row0 = %#v", rows[0])
	}
	if rows[1].Lead+rows[1].Text != "+ main.go" || !rows[1].Selected {
		t.Fatalf("row1 = %#v", rows[1])
	}
}

func TestMentionOverlayMoveSelectionWraps(t *testing.T) {
	o := &MentionOverlay{Active: true, Visible: []MentionCandidate{{Path: "a"}, {Path: "b"}, {Path: "c"}}}
	o.MoveSelection(-1)
	if o.SelectedIdx != 2 {
		t.Fatalf("up from 0: got %d, want 2", o.SelectedIdx)
	}
	o.MoveSelection(1)
	if o.SelectedIdx != 0 {
		t.Fatalf("down from 2: got %d, want 0", o.SelectedIdx)
	}
}

func TestNoExternalLegacyTUIImports(t *testing.T) {
	repoRoot := findRepoRoot(t)
	var offenders []string

	err := filepath.WalkDir(filepath.Join(repoRoot, "pkg"), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(repoRoot, path)
		rel = filepath.ToSlash(rel)
		fset := token.NewFileSet()
		file, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			return parseErr
		}
		for _, imp := range file.Imports {
			spec := strings.Trim(imp.Path.Value, "\"")
			if strings.Contains(spec, "/internal/forebraintui") || strings.Contains(spec, "/internal/tui") {
				offenders = append(offenders, rel+" -> "+spec)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk failed: %v", err)
	}
	if len(offenders) == 0 {
		return
	}
	var b bytes.Buffer
	b.WriteString("legacy TUI imports detected:\n")
	for _, item := range offenders {
		b.WriteString(" - ")
		b.WriteString(item)
		b.WriteByte('\n')
	}
	t.Fatal(b.String())
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	cur := wd
	for {
		if fileExists(filepath.Join(cur, "go.mod")) {
			return cur
		}
		next := filepath.Dir(cur)
		if next == cur {
			t.Fatalf("repo root not found from %s", wd)
		}
		cur = next
	}
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func mcLocalTexts(state *streamState) []string {
	return state.sessionQueue().Preview().Steers
}

// Simulate the screenshot: user repeatedly edits the last queued steer and
// resubmits with Enter, while the agent is actively working (draining steers at
// tool boundaries). interactive=true to match the real composer.
func TestMultiCycleEditAccumulates(t *testing.T) {
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	dispatch := func(ev inputEvent) {
		handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, ev, nil)
	}

	edits := []string{
		"auto fix and commit",
		"auto fix and commits",
		"auto fix and commit and push",
		"auto fix and commit and push to remote",
	}

	// First queue.
	dispatch(inputEvent{kind: inputEventLine, line: edits[0]})
	t.Logf("cycle 0 queue: local=%v rt=%d", mcLocalTexts(state), len(session.rt.Snapshot()))

	for i := 1; i < len(edits); i++ {
		// Agent works between user actions: drain delivers pending steers.
		session.rt.DrainSteers()
		// User recalls last queued message to edit it.
		dispatch(inputEvent{kind: inputEventHotkey, hotkey: hotkeyEditLastQueued})
		// User edits and resubmits with Enter.
		dispatch(inputEvent{kind: inputEventDraft, draft: edits[i], cursor: 0})
		dispatch(inputEvent{kind: inputEventLine, line: edits[i]})
		t.Logf("cycle %d: local=%v rt=%d", i, mcLocalTexts(state), len(session.rt.Snapshot()))
	}

	got := mcLocalTexts(state)
	if len(got) != 1 {
		t.Fatalf("expected queue to hold a single edited message, accumulated %d: %v", len(got), got)
	}
}

// Without a drain in between, every edit-hotkey recalls the steer it just
// queued, so repeated edit/resubmit cycles replace one message instead of
// stacking a new copy per cycle — in both the local mirror and the runtime.
func TestMultiCycleEditNoDrainReplacesPendingSteer(t *testing.T) {
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	dispatch := func(ev inputEvent) {
		handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, ev, nil)
	}
	dispatch(inputEvent{kind: inputEventLine, line: "v0"})
	for i := 1; i <= 4; i++ {
		dispatch(inputEvent{kind: inputEventHotkey, hotkey: hotkeyEditLastQueued})
		txt := "v" + string(rune('0'+i))
		dispatch(inputEvent{kind: inputEventDraft, draft: txt, cursor: 0})
		dispatch(inputEvent{kind: inputEventLine, line: txt})
		t.Logf("cycle %d: local=%v rt=%d", i, mcLocalTexts(state), len(session.rt.Snapshot()))
	}
	if got := mcLocalTexts(state); len(got) != 1 || got[0] != "v4" {
		t.Fatalf("expected the queue to hold only the newest edit, got %v", got)
	}
	if got := len(session.rt.Snapshot()); got != 1 {
		t.Fatalf("expected the runtime queue to match the mirror, got %d entries", got)
	}
	_ = run.TurnInputModeSteer
	_ = llm.Text
}

func localSteerTexts(state *streamState) []string {
	return state.sessionQueue().Preview().Steers
}

// An undelivered pending steer is recalled by the queue-edit shortcut: it is
// retracted from the runtime and pulled back into the composer, so the preview's
// "edit last queued message" hint is honest for the pending-steer section.
func TestEditPendingSteerNoDrainRecallsSteerForEditing(t *testing.T) {
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	dispatch := func(ev inputEvent) {
		handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, ev, nil)
	}

	dispatch(inputEvent{kind: inputEventLine, line: "auto fix all bugs"})
	dispatch(inputEvent{kind: inputEventHotkey, hotkey: hotkeyEditLastQueued})

	if got := localSteerTexts(state); len(got) != 0 {
		t.Fatalf("recalled steer must leave the queue, got %v", got)
	}
	for _, entry := range session.rt.Snapshot() {
		if entry.Mode == run.TurnInputModeSteer {
			t.Fatalf("recalled steer must be retracted from the runtime, got %#v", entry)
		}
	}
	if state.composer.DraftText != "auto fix all bugs" {
		t.Fatalf("expected steer restored to composer, got %q", state.composer.DraftText)
	}
}

func TestDeliveredPendingSteerIsReconciledBeforeNewSteer(t *testing.T) {
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	dispatch := func(ev inputEvent) {
		handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, ev, nil)
	}

	// User queues a steer while the agent works.
	dispatch(inputEvent{kind: inputEventLine, line: "auto fix all bugs"})
	// Agent hits a tool boundary and delivers the steer to the model.
	if delivered := session.rt.DrainSteers(); len(delivered) != 1 {
		t.Fatalf("expected 1 delivered steer, got %d", len(delivered))
	}
	// User submits a distinct follow-up after the original steer was delivered.
	dispatch(inputEvent{kind: inputEventDraft, draft: "auto fix all bugs and commit", cursor: 0})
	dispatch(inputEvent{kind: inputEventLine, line: "auto fix all bugs and commit"})

	got := localSteerTexts(state)
	if len(got) != 1 || got[0] != "auto fix all bugs and commit" {
		t.Fatalf("delivered steer was not reconciled — got duplicate queue: %v", got)
	}
}

func TestPendingSteerPreviewDropsDeliveredSteerAndKeepsNewOne(t *testing.T) {
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	dispatch := func(ev inputEvent) {
		handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, ev, nil)
	}

	dispatch(inputEvent{kind: inputEventLine, line: "review后提交代码"})
	// Agent delivers it at a tool boundary, so it is no longer recallable and the
	// next message is queued alongside nothing.
	session.rt.DrainSteers()
	dispatch(inputEvent{kind: inputEventHotkey, hotkey: hotkeyEditLastQueued})
	dispatch(inputEvent{kind: inputEventDraft, draft: "review后修复问题并提交代码", cursor: len([]rune("review后修复问题并提交代码"))})
	dispatch(inputEvent{kind: inputEventLine, line: "review后修复问题并提交代码"})

	preview := state.composerPendingInputPreview()
	if len(preview.PendingSteers) != 1 {
		t.Fatalf("expected only the undelivered pending steer, got %#v", preview.PendingSteers)
	}
	if preview.PendingSteers[0] != "review后修复问题并提交代码" {
		t.Fatalf("unexpected pending steer preview: %#v", preview.PendingSteers)
	}
	// The delivered one moved into the transcript rather than vanishing.
	if got := deliveredSteerTranscript(t, renderer); len(got) != 1 || got[0] != "review后提交代码" {
		t.Fatalf("delivered steer missing from transcript: %#v", got)
	}
}

// Once the runtime has drained a steer it is on its way to the model, so the
// recall shortcut must not hand the user an editable copy of it.
func TestEditDeliveredPendingSteerLeavesSteerUntouched(t *testing.T) {
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	dispatch := func(ev inputEvent) {
		handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, ev, nil)
	}

	dispatch(inputEvent{kind: inputEventLine, line: "review后提交代码"})
	// The queue hook mirrors production: the surface renders the delivered
	// steers as soon as the delivery notification lands.
	session.SurfaceInputQueue("s1").SetChangeHook(func() {
		deliveries, peers := state.takeDeliveredSteersForDisplay()
		renderDeliveredInputCards(renderer, peers)
		renderDeliveredSteerMessages(renderer, deliveries)
	})
	session.rt.DrainSteers()

	dispatch(inputEvent{kind: inputEventHotkey, hotkey: hotkeyEditLastQueued})

	if got := strings.TrimSpace(state.composer.DraftText); got != "" {
		t.Fatalf("delivered steer must not be restored to composer, got %q", got)
	}
	if got := localSteerTexts(state); len(got) != 0 {
		t.Fatalf("delivered steer must leave the preview, got %v", got)
	}
	if got := deliveredSteerTranscript(t, renderer); len(got) != 1 || got[0] != "review后提交代码" {
		t.Fatalf("delivered steer missing from transcript: %#v", got)
	}
}

// End-to-end through the real composer: a steer carrying an image and a folded
// large paste must reach the transcript in its composer form. The model-facing
// text has the image placeholder stripped and the paste expanded, so rendering
// that instead would drop the image entirely (an image-only steer would render
// nothing at all) and dump the whole paste into history.
func TestDeliveredSteerTranscriptKeepsImageAndPastePlaceholders(t *testing.T) {
	imagePath := filepath.Join(t.TempDir(), "clip.png")
	writeTinyPNG(t, imagePath)
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	dispatch := func(ev inputEvent) {
		handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, ev, nil)
	}

	pasted := strings.Repeat("payload", 200)
	dispatch(inputEvent{kind: inputEventPaste, paste: pasted})
	placeholder := strings.TrimSpace(state.composer.PendingPastes[0].Placeholder)
	state.appendImageAttachment(InputAttachment{Path: imagePath, MIMEType: "image/png", Label: "clip.png"})
	line := state.composer.DraftText
	dispatch(inputEvent{kind: inputEventDraft, draft: line, cursor: len([]rune(line))})
	dispatch(inputEvent{kind: inputEventLine, line: line})

	// Agent reaches a tool boundary and hands the steer to the model.
	session.rt.DrainSteers()
	dispatch(inputEvent{kind: inputEventMouseMove})

	got := deliveredSteerTranscript(t, renderer)
	if len(got) != 1 {
		t.Fatalf("expected the delivered steer in the transcript, got %#v", got)
	}
	if !strings.Contains(got[0], "[Image #1]") {
		t.Fatalf("image placeholder missing from transcript: %q", got[0])
	}
	if !strings.Contains(got[0], placeholder) {
		t.Fatalf("paste placeholder %q missing from transcript: %q", placeholder, got[0])
	}
	if strings.Contains(got[0], pasted) {
		t.Fatalf("expanded paste leaked into transcript: %q", got[0])
	}
}

// An image-only steer has no model-facing text whatsoever, so it is the case
// that vanished outright: nothing left the queue into the transcript and the
// user could only conclude the message had been dropped.
func TestDeliveredImageOnlySteerReachesTranscript(t *testing.T) {
	imagePath := filepath.Join(t.TempDir(), "clip.png")
	writeTinyPNG(t, imagePath)
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	dispatch := func(ev inputEvent) {
		handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, ev, nil)
	}

	state.appendImageAttachment(InputAttachment{Path: imagePath, MIMEType: "image/png", Label: "clip.png"})
	line := state.composer.DraftText
	dispatch(inputEvent{kind: inputEventDraft, draft: line, cursor: len([]rune(line))})
	dispatch(inputEvent{kind: inputEventLine, line: line})

	if preview := session.SurfaceInputQueue("s1").Preview(); len(preview.Steers) != 1 || preview.Steers[0] != "[Image #1]" {
		t.Fatalf("expected one text-less pending steer, got %#v", preview.Steers)
	}
	session.rt.DrainSteers()
	dispatch(inputEvent{kind: inputEventMouseMove})

	if got := deliveredSteerTranscript(t, renderer); len(got) != 1 || !strings.Contains(got[0], "[Image #1]") {
		t.Fatalf("expected image-only steer in transcript, got %#v", got)
	}
}

// Reconciliation must keep the undelivered tail when only some steers were
// delivered: queue A then B, deliver both, queue C, then reconcile.
func TestReconcilePendingSteersKeepsUndeliveredSuffix(t *testing.T) {
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueSteer("s1", ComposerSubmission{Text: "A", Parts: []llm.ContentPart{llm.Text("A")}, DisplayText: "A"})
	session.enqueueSteer("s1", ComposerSubmission{Text: "B", Parts: []llm.ContentPart{llm.Text("B")}, DisplayText: "B"})
	// The run delivers A and B at a tool boundary; C was typed after it.
	session.rt.DrainSteers()
	session.enqueueSteer("s1", ComposerSubmission{Text: "C", Parts: []llm.ContentPart{llm.Text("C")}, DisplayText: "C"})

	delivered := state.takeDeliveredSteers()
	if len(delivered) != 2 || delivered[0].DisplayText != "A" || delivered[1].DisplayText != "B" {
		t.Fatalf("expected the delivered prefix handed back, got %#v", delivered)
	}

	if got := localSteerTexts(state); len(got) != 1 || got[0] != "C" {
		t.Fatalf("expected only undelivered suffix [C], got %v", got)
	}
}

// When no run is active, the delivered-drain path leaves the queued steers
// untouched so other lifecycle code (turn-boundary decisions, interrupt
// resubmit) keeps working.
func TestReconcilePendingSteersNoopWhenInactive(t *testing.T) {
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueSteer("s1", ComposerSubmission{
		Text: "A", Parts: []llm.ContentPart{llm.Text("A")}, DisplayText: "A",
	})
	// The turn ended: no runtime is attached, so nothing can be delivered.
	session.SurfaceInputQueue("s1").Detach()
	if got := state.takeDeliveredSteers(); len(got) != 0 {
		t.Fatalf("expected nothing delivered while inactive, got %v", got)
	}
	if got := localSteerTexts(state); len(got) != 1 {
		t.Fatalf("expected queue untouched when inactive, got %v", got)
	}
}

func TestNewSlashOverlay_StartsActiveAndEmpty(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	if !o.Active {
		t.Fatal("new overlay must start Active")
	}
	if o.HintCommand != nil {
		t.Fatalf("new overlay must have nil HintCommand, got %#v", o.HintCommand)
	}
	if o.FilterText != "" {
		t.Fatalf("FilterText should be empty, got %q", o.FilterText)
	}
	if o.SelectedIdx != 0 {
		t.Fatalf("SelectedIdx should start at 0, got %d", o.SelectedIdx)
	}
}

func TestRebuildFiltered_EmptyFilterReturnsAllVisible(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.rebuildFiltered(nil)
	if len(o.Visible) == 0 {
		t.Fatal("empty filter should surface all visible commands")
	}
}

func TestRebuildFiltered_MatchCaseInsensitive(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.FilterText = "CO"
	o.rebuildFiltered(nil)
	if len(o.Visible) == 0 || !startsWithLower(o.Visible[0].Name, "co") {
		t.Fatalf("expected /compact or /context first for filter 'CO', got %v", o.Visible)
	}
	for _, cmd := range o.Visible {
		if !strings.Contains(strings.ToLower(cmd.Name), "co") {
			t.Errorf("command %q surfaced for filter 'CO' but does not contain it", cmd.Name)
		}
	}
}

func TestRebuildFiltered_NoMatchYieldsEmptyVisible(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.FilterText = "zzz-nonexistent"
	o.rebuildFiltered(nil)
	if len(o.Visible) != 0 {
		t.Fatalf("expected zero matches for nonsense prefix, got %d", len(o.Visible))
	}
	if o.SelectedIdx != 0 {
		t.Fatalf("SelectedIdx must clamp to 0 on empty Visible, got %d", o.SelectedIdx)
	}
}

func TestRebuildFiltered_CursorClampsOnShrinking(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.rebuildFiltered(nil)
	total := len(o.Visible)
	if total < 3 {
		t.Skipf("registry has only %d commands; need >=3 for clamp test", total)
	}
	o.SelectedIdx = total - 1
	o.FilterText = "co"
	o.rebuildFiltered(nil)
	if o.SelectedIdx >= len(o.Visible) {
		t.Fatalf("cursor %d not clamped into Visible len %d", o.SelectedIdx, len(o.Visible))
	}
}

func TestLookupExactOrSinglePrefix_ExactMatchWins(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.rebuildFiltered(nil)
	cmd := o.lookupExactOrSinglePrefix("compact")
	if cmd == nil {
		t.Fatal("expected /compact to be found by exact name")
	}
	if cmd.Name != "compact" {
		t.Fatalf("lookup returned %q, want compact", cmd.Name)
	}
}

func TestLookupExactOrSinglePrefix_AmbiguousReturnsNil(t *testing.T) {
	t.Parallel()
	// "co" prefix-matches both /compact and /context in the live registry.
	o := newSlashOverlay()
	o.rebuildFiltered(nil)
	cmd := o.lookupExactOrSinglePrefix("co")
	if cmd != nil {
		t.Fatalf("expected nil for ambiguous prefix 'co', got %#v", cmd)
	}
}

func TestLookupExactOrSinglePrefix_UnknownReturnsNil(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.rebuildFiltered(nil)
	cmd := o.lookupExactOrSinglePrefix("xyzzy")
	if cmd != nil {
		t.Fatalf("expected nil for unknown name, got %#v", cmd)
	}
}

func TestLookupExactOrSinglePrefix_SinglePrefixLocks(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.rebuildFiltered(nil)
	// "compa" only prefix-matches /assembly.
	cmd := o.lookupExactOrSinglePrefix("compa")
	if cmd == nil {
		t.Fatal("expected /compact to be matched by unique prefix 'compa'")
	}
	if cmd.Name != "compact" {
		t.Fatalf("single-prefix lookup returned %q, want compact", cmd.Name)
	}
}

func TestUpdateFromDraft_RejectsNonSlashPrefix(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	kept := o.UpdateFromDraft("hello", 5, nil)
	if kept {
		t.Fatal("non-slash prefix must signal overlay removal")
	}
}

func TestUpdateFromDraft_SlashPrefixActivatesFiltering(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.UpdateFromDraft("/co", 3, nil)
	if !o.Active {
		t.Fatal("'/co' must keep overlay Active for filtering")
	}
	if o.HintCommand != nil {
		t.Fatalf("'/co' must not lock a HintCommand, got %#v", o.HintCommand)
	}
	if o.FilterText != "co" {
		t.Fatalf("FilterText = %q, want %q", o.FilterText, "co")
	}
}

func TestUpdateFromDraft_SpaceLocksExactMatch(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.UpdateFromDraft("/compact ", 9, nil)
	if o.Active {
		t.Fatal("space after exact match must dismiss Active")
	}
	if o.HintCommand == nil {
		t.Fatal("space after exact match must lock HintCommand")
	}
	if o.HintCommand.Name != "compact" {
		t.Fatalf("HintCommand = %q, want compact", o.HintCommand.Name)
	}
}

// A skill command locks like a built-in once its name is typed or chosen, and
// the dim hint it then shows is the skill's own argument-hint — the variants
// /audit takes — not a generic placeholder.
func TestUpdateFromDraft_SkillCommandShowsItsVariants(t *testing.T) {
	turn.ResetDynamic()
	t.Cleanup(turn.ResetDynamic)
	audit := turn.DynamicCommand{
		Command: turn.Command{
			Name: "audit", Description: "audit", Category: turn.SkillCategory,
			AllowedSurfaces: []turn.Surface{turn.SurfaceTUI}, Visibility: turn.VisibilityPublic,
			SupportsInlineArgs: true, ArgumentHint: "[quick|deep|branch]",
		},
		Handler: func(turn.Context, string, []string) turn.Result { return turn.Result{Handled: true} },
	}
	if err := turn.ReplaceDynamicSource("test", []turn.DynamicCommand{audit}); err != nil {
		t.Fatal(err)
	}
	o := newSlashOverlay()
	o.UpdateFromDraft("/audit ", 7, nil)
	if o.HintCommand == nil || o.HintCommand.Name != "audit" {
		t.Fatalf("HintCommand = %#v, want the audit skill", o.HintCommand)
	}
	if !showArgumentHint("/audit ", o.HintCommand) || o.HintCommand.ArgumentHint != "[quick|deep|branch]" {
		t.Fatalf("hint = %q shown=%v, want the skill's variants", o.HintCommand.ArgumentHint, showArgumentHint("/audit ", o.HintCommand))
	}
	if showArgumentHint("/audit quick", o.HintCommand) {
		t.Fatal("the hint must disappear once a variant is typed")
	}
}

func TestUpdateFromDraft_AmbiguousSpaceStaysActive(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.UpdateFromDraft("/co ", 4, nil)
	if !o.Active {
		t.Fatal("space after ambiguous prefix must keep Active")
	}
	if o.HintCommand != nil {
		t.Fatal("ambiguous prefix must not lock HintCommand")
	}
}

func TestUpdateFromDraft_BackspaceFromLockedReactivates(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	// Lock first.
	o.UpdateFromDraft("/compact ", 9, nil)
	if o.HintCommand == nil {
		t.Fatal("setup: expected HintCommand after lock")
	}
	// Now user backspaces the space.
	o.UpdateFromDraft("/compact", 8, nil)
	if !o.Active {
		t.Fatal("after backspacing space, overlay should re-activate")
	}
	if o.HintCommand != nil {
		t.Fatal("after backspacing space, HintCommand must clear")
	}
}

func TestShowArgumentHint_NilCommand(t *testing.T) {
	t.Parallel()
	if showArgumentHint("/compact", nil) {
		t.Fatal("nil cmd must yield false")
	}
}

func TestShowArgumentHint_EmptyArgumentHint(t *testing.T) {
	t.Parallel()
	cmd := &turn.Command{Name: "noop"}
	if showArgumentHint("/noop", cmd) {
		t.Fatal("empty ArgumentHint must yield false")
	}
}

func TestShowArgumentHint_ExactCommandName(t *testing.T) {
	t.Parallel()
	cmd := &turn.Command{Name: "compact", ArgumentHint: "[reason]"}
	if !showArgumentHint("/compact", cmd) {
		t.Fatal("'/compact' must show hint")
	}
}

func TestShowArgumentHint_TrailingSpace(t *testing.T) {
	t.Parallel()
	cmd := &turn.Command{Name: "compact", ArgumentHint: "[reason]"}
	if !showArgumentHint("/compact ", cmd) {
		t.Fatal("'/compact ' (trailing space) must show hint")
	}
}

func TestShowArgumentHint_MultipleTrailingSpaces(t *testing.T) {
	t.Parallel()
	cmd := &turn.Command{Name: "compact", ArgumentHint: "[reason]"}
	if !showArgumentHint("/compact   ", cmd) {
		t.Fatal("'/compact   ' (multi-space) must show hint")
	}
}

func TestShowArgumentHint_HidesAfterFirstArgChar(t *testing.T) {
	t.Parallel()
	cmd := &turn.Command{Name: "compact", ArgumentHint: "[reason]"}
	if showArgumentHint("/compact reason", cmd) {
		t.Fatal("hint must hide once any non-space char follows")
	}
}

func TestShowArgumentHint_RequiresSlashPrefix(t *testing.T) {
	t.Parallel()
	cmd := &turn.Command{Name: "compact", ArgumentHint: "[reason]"}
	if showArgumentHint("compact", cmd) {
		t.Fatal("text without leading '/' must not show hint")
	}
}

func slashMenuPlain(p slashPanel, width, rows, top int) ([]string, panelLayout) {
	layout := p.layout(width, rows, top, true)
	var out []string
	for _, line := range layout.lines {
		out = append(out, stripAnsi(line))
	}
	return out, layout
}

func TestSlashMenuPanel_NilOrEmptyShowsNoMatchRow(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.FilterText = "zzz-nonexistent"
	o.rebuildFiltered(nil)
	for _, overlay := range []*SlashOverlay{nil, o} {
		if got, _ := slashMenuPlain(slashMenuPanel(overlay), 80, 0, 0); got[1] != "  No matching commands" {
			t.Fatalf("empty menu = %q", got)
		}
	}
}

// The slash menu lists the built-in commands and the skills under a heading
// each, built-ins first, the descriptions in one column; an exact match leads,
// so Enter runs what was typed.
func TestSlashMenuPanelGroupsCommandsAndSkills(t *testing.T) {
	o := &SlashOverlay{Visible: []turn.Command{
		{Name: "model", Description: "choose a model"},
		{Name: "new", Description: "start a new chat"},
		{Name: "caveman", Description: "talk less", Category: turn.SkillCategory},
	}}
	got, _ := slashMenuPlain(slashMenuPanel(o), 80, 0, 0)
	want := []string{
		"",
		"  Commands",
		"> /model    choose a model",
		"  /new      start a new chat",
		"",
		"  Skills",
		"  /caveman  talk less",
		"",
		"  ↑/↓ to navigate tab to complete enter to run esc to close",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("menu = %q, want %q", got, want)
	}

	turn.ResetDynamic()
	t.Cleanup(turn.ResetDynamic)
	skill := turn.DynamicCommand{
		Command: turn.Command{Name: "context-save", Description: "save", Category: turn.SkillCategory, AllowedSurfaces: []turn.Surface{turn.SurfaceTUI}, Visibility: turn.VisibilityPublic},
		Handler: func(turn.Context, string, []string) turn.Result { return turn.Result{Handled: true} },
	}
	if err := turn.ReplaceDynamicSource("test", []turn.DynamicCommand{skill}); err != nil {
		t.Fatal(err)
	}
	filtered := newSlashOverlay()
	filtered.FilterText = "context-save"
	filtered.rebuildFiltered(nil)
	if len(filtered.Visible) == 0 || filtered.Visible[0].Name != "context-save" {
		t.Fatalf("exact skill match does not lead: %v", filtered.Visible)
	}
}

// The menu takes the rows it is given whatever it lists, scrolls its body so
// the selected command shows whole — a heading is never left on screen
// without its first row under it — and keeps its key hint on screen. A
// description too long for the terminal wraps under its own column instead of
// being cut.
func TestSlashMenuPanelScrollsTheSelectionIntoView(t *testing.T) {
	o := &SlashOverlay{Visible: []turn.Command{
		{Name: "connect", Description: "configure or switch LLM provider"},
		{Name: "golang-continuous-integration", Description: "GitHub Actions CI/CD pipeline configuration for Golang projects with workflow files for test, lint and coverage jobs", Category: turn.SkillCategory},
	}}
	const hint = "  ↑/↓ to navigate tab to complete enter to run esc to close"
	got, layout := slashMenuPlain(slashMenuPanel(o), 80, 8, 0)
	want := []string{
		"",
		"  Commands",
		"> /connect                        configure or switch LLM provider",
		"",
		"  Skills",
		"  /golang-continuous-integration  GitHub Actions CI/CD pipeline configuration",
		"  ↓ 2 more",
		hint,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("menu = %q, want %q", got, want)
	}

	o.SelectedIdx = 1
	got, _ = slashMenuPlain(slashMenuPanel(o), 80, 8, layout.top)
	want = []string{
		"",
		"",
		"  Skills",
		"> /golang-continuous-integration  GitHub Actions CI/CD pipeline configuration",
		"                                  for Golang projects with workflow files for",
		"                                  test, lint and coverage jobs",
		"  ↑ 2 more",
		hint,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("menu = %q, want %q", got, want)
	}
}

// The @ mention menu takes a fixed eight lines around the selected row, and
// a row too long for the terminal wraps whole under its own text instead of
// being cut.
func TestComposerMenuLinesWrapRowsWholeAroundTheSelection(t *testing.T) {
	t.Parallel()
	r := &Renderer{}
	var rows []OverlayRow
	for i := 0; i < 20; i++ {
		rows = append(rows, OverlayRow{Lead: fmt.Sprintf("/cmd%02d  ", i), Text: "short"})
	}
	rows[12].Text = "a description long enough that it cannot fit on one forty-column row"
	rows[12].Selected = true
	lines := r.composerMenuLines(rows, 40)
	if len(lines) != composerMenuRows {
		t.Fatalf("menu takes %d lines, want %d: %q", len(lines), composerMenuRows, lines)
	}
	var plain []string
	for _, line := range lines {
		plain = append(plain, stripAnsi(line))
		if w := runewidth.StringWidth(stripAnsi(line)); w > 39 {
			t.Fatalf("line %q is %d columns, past the terminal", stripAnsi(line), w)
		}
	}
	joined := strings.Join(plain, "\n")
	if strings.Contains(joined, "…") || !strings.Contains(joined, "/cmd12  a description") {
		t.Fatalf("selected row not shown whole:\n%s", joined)
	}
	var body []string
	for _, line := range plain {
		if strings.HasPrefix(line, "  /cmd12") || (len(body) > 0 && strings.HasPrefix(line, strings.Repeat(" ", 10)) && !strings.HasPrefix(line, "  /cmd")) {
			body = append(body, strings.TrimSpace(strings.TrimPrefix(line, "  /cmd12")))
		}
	}
	if strings.Join(body, " ") != rows[12].Text {
		t.Fatalf("wrapped row reads %q, want %q", strings.Join(body, " "), rows[12].Text)
	}
	if !strings.Contains(joined, "/cmd11") || !strings.Contains(joined, "/cmd13") {
		t.Fatalf("rows around the selection are missing:\n%s", joined)
	}
}

func TestComposerStateHandleDraftUpdate_ActivatesOnSlash(t *testing.T) {
	t.Parallel()
	c := &ComposerState{}
	c.HandleDraftUpdate("/", nil)
	if c.SlashOverlay == nil {
		t.Fatal("'/' draft must spawn SlashOverlay")
	}
	if !c.SlashOverlay.Active {
		t.Fatal("fresh overlay must be Active")
	}
}

func TestComposerStateHandleDraftUpdate_DropsLeadingSlashClearsOverlay(t *testing.T) {
	t.Parallel()
	c := &ComposerState{}
	c.HandleDraftUpdate("/", nil)
	if c.SlashOverlay == nil {
		t.Fatal("setup: overlay must spawn first")
	}
	c.HandleDraftUpdate("hello", nil)
	if c.SlashOverlay != nil {
		t.Fatal("non-slash draft must clear overlay")
	}
}

// A newline the composer card does not draw must not hide the picker: the
// card trims leading newlines, so "\n/" reads as a bare slash on screen and
// dispatches as one on Enter, and the overlay has to agree with both.
func TestComposerStateHandleDraftUpdate_ActivatesWhenLeadingNewlineHidesTheSlash(t *testing.T) {
	t.Parallel()
	for _, draft := range []string{"\n/", "\n\n/", "\r\n/"} {
		c := &ComposerState{}
		c.HandleDraftUpdate(draft, nil)
		if c.SlashOverlay == nil || !c.SlashOverlay.Active {
			t.Fatalf("draft %q shows as %q in the composer and must spawn an active SlashOverlay", draft, composerDisplayText(draft))
		}
	}
}

// A "/" in the middle of a message opens the picker inline, listing only skills,
// and accepting it replaces just the token — the rest of the message is left
// alone.
func TestHandleDraftUpdate_OpensInlineSkillPicker(t *testing.T) {
	registerTUISkill(t, "improve")
	c := &ComposerState{}
	draft := "看下 /imp"
	c.Cursor = len([]rune(draft))
	c.HandleDraftUpdate(draft, nil)
	if c.SlashOverlay == nil || !c.SlashOverlay.Inline {
		t.Fatalf("inline skill picker did not open: %#v", c.SlashOverlay)
	}
	if c.SlashOverlay.TokenStart != 3 {
		t.Fatalf("TokenStart = %d, want 3", c.SlashOverlay.TokenStart)
	}
	if len(c.SlashOverlay.Visible) == 0 {
		t.Fatal("inline picker listed nothing for /imp")
	}
	for _, cmd := range c.SlashOverlay.Visible {
		if cmd.Category != turn.SkillCategory {
			t.Fatalf("inline picker must list skills only, got %q", cmd.Name)
		}
	}
	c.SlashOverlay.SelectedIdx = 0
	newDraft, cursor, ok := c.AcceptSlashSelection()
	if !ok || newDraft != "看下 /improve " {
		t.Fatalf("inline accept = %q, want %q (ok=%v)", newDraft, "看下 /improve ", ok)
	}
	if want := len([]rune("看下 /improve ")); cursor != want {
		t.Fatalf("inline accept cursor = %d, want %d", cursor, want)
	}
}

// A command typed in front of a message already in the composer is read up to
// the caret: the message after it is not part of the name being typed, nor
// the arguments of a command the user has not finished naming. Both ways of
// typing it in front keep the picker open on the name typed so far.
func TestHandleDraftUpdate_SlashTypedBeforeAMessageFiltersUpToTheCaret(t *testing.T) {
	registerTUISkill(t, "frontend-design")
	for _, tc := range []struct {
		name    string
		message string
	}{
		{"against the first word", "commit 1527c467 /Users/doudou/x"},
		{"before a space", " commit 1527c467 /Users/doudou/x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &ComposerState{}
			c.HandleDraftUpdate(tc.message, nil)
			typed := ""
			for _, r := range "/fron" {
				typed += string(r)
				c.Cursor = len([]rune(typed))
				c.HandleDraftUpdate(typed+tc.message, nil)
				o := c.SlashOverlay
				if o == nil || !o.Active || o.Inline {
					t.Fatalf("after typing %q the leading picker must be open, got %#v", typed, o)
				}
				if want := strings.TrimPrefix(typed, "/"); o.FilterText != want {
					t.Fatalf("after typing %q FilterText = %q, want %q", typed, o.FilterText, want)
				}
			}
			if v := c.SlashOverlay.Visible; len(v) == 0 || v[0].Name != "frontend-design" {
				t.Fatalf("/fron lists %v, want frontend-design first", v)
			}
		})
	}
}

// Completing a command typed in front of a message replaces only the name
// being typed: the message stays, as the command's arguments.
func TestAcceptSlashSelection_KeepsTheMessageAfterTheCommand(t *testing.T) {
	registerTUISkill(t, "frontend-design")
	for _, tc := range []struct {
		name, draft, want string
	}{
		{"against the first word", "/froncommit 1527", "/frontend-design commit 1527"},
		{"before a space", "/fron commit 1527", "/frontend-design commit 1527"},
		{"behind a hidden newline", "\n/fron commit 1527", "/frontend-design commit 1527"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &ComposerState{}
			c.Cursor = strings.Index(tc.draft, "/fron") + len("/fron")
			c.HandleDraftUpdate(tc.draft, nil)
			if c.SlashOverlay == nil || !c.SlashOverlay.Active {
				t.Fatalf("setup: picker did not open on %q", tc.draft)
			}
			draft, cursor, ok := c.AcceptSlashSelection()
			if !ok || draft != tc.want {
				t.Fatalf("accept = %q (ok=%v), want %q", draft, ok, tc.want)
			}
			if want := len([]rune("/frontend-design ")); cursor != want {
				t.Fatalf("accept cursor = %d, want %d", cursor, want)
			}
			// The caret lands past the name, on its arguments, so the command
			// locks and the picker closes the way it does for "/frontend-design ".
			c.Cursor = cursor
			c.HandleDraftUpdate(draft, nil)
			if o := c.SlashOverlay; o == nil || o.Active || o.HintCommand == nil || o.HintCommand.Name != "frontend-design" {
				t.Fatalf("accepted draft must lock frontend-design, got %#v", o)
			}
		})
	}
}

// Enter on the open picker runs the highlighted command, with the message the
// command was typed in front of as its arguments rather than dropped.
func TestSlashPickerSubmitLine_KeepsTheMessage(t *testing.T) {
	registerTUISkill(t, "frontend-design")
	c := &ComposerState{}
	draft := "/fron commit 1527"
	c.Cursor = len([]rune("/fron"))
	c.HandleDraftUpdate(draft, nil)
	if got := c.SlashPickerSubmitLine(draft); got != "/frontend-design commit 1527" {
		t.Fatalf("submitted line = %q, want %q", got, "/frontend-design commit 1527")
	}
	c = &ComposerState{}
	c.Cursor = len([]rune("/fron"))
	c.HandleDraftUpdate("/fron", nil)
	if got := c.SlashPickerSubmitLine("/fron"); got != "/frontend-design" {
		t.Fatalf("submitted line = %q, want %q", got, "/frontend-design")
	}
}

// A "@" token under the cursor wins over an open command picker: "/plan see @pk"
// opens the file picker, not the command menu.
func TestUpdateMentionOverlayWinsOverSlashPicker(t *testing.T) {
	newMentionTestRoot(t)
	c := &ComposerState{}
	c.Cursor = len([]rune("/plan "))
	c.HandleDraftUpdate("/plan ", nil)
	if c.SlashOverlay == nil {
		t.Fatal("setup: '/plan ' should open the slash picker")
	}
	draft := "/plan see @pk"
	c.Cursor = len([]rune(draft))
	c.HandleDraftUpdate(draft, nil)
	if c.MentionOverlay == nil || !c.MentionOverlay.Active {
		t.Fatalf("the @ token did not open the file picker: %#v", c.MentionOverlay)
	}
	if c.SlashOverlay != nil {
		t.Fatal("the command picker must yield to the @ token")
	}
}

func TestComposerStateHandleDraftUpdate_FiltersThroughALeadingNewline(t *testing.T) {
	t.Parallel()
	c := &ComposerState{}
	c.HandleDraftUpdate("\n/", nil)
	if c.SlashOverlay == nil {
		t.Fatal("setup: overlay must spawn first")
	}
	c.HandleDraftUpdate("\n/mo", nil)
	if c.SlashOverlay == nil || !c.SlashOverlay.Active {
		t.Fatal("typing after a hidden newline must keep the picker open")
	}
	if c.SlashOverlay.FilterText != "mo" {
		t.Fatalf("FilterText = %q, want %q", c.SlashOverlay.FilterText, "mo")
	}
}

func TestShowArgumentHint_IgnoresALeadingNewline(t *testing.T) {
	t.Parallel()
	cmd := &turn.Command{Name: "model", ArgumentHint: "[model-name]"}
	if !showArgumentHint("\n/model ", cmd) {
		t.Fatal("a draft the composer shows as \"/model \" must show the argument hint")
	}
}

func registerTUISkills(t *testing.T, names ...string) {
	t.Helper()
	turn.ResetDynamic()
	t.Cleanup(turn.ResetDynamic)
	commands := make([]turn.DynamicCommand, 0, len(names))
	for _, name := range names {
		commands = append(commands, turn.DynamicCommand{
			Command: turn.Command{
				Name: name, Description: name, Category: turn.SkillCategory,
				AllowedSurfaces: []turn.Surface{turn.SurfaceTUI, turn.SurfaceWebChat},
				Visibility:      turn.VisibilityPublic,
			},
			SkillPath: "/skills/" + name + "/SKILL.md",
			Handler: func(turn.Context, string, []string) turn.Result {
				return turn.Result{}
			},
		})
	}
	if err := turn.ReplaceDynamicSource("tui-test", commands); err != nil {
		t.Fatalf("ReplaceDynamicSource: %v", err)
	}
}

func TestRenderComposerState_InlineSlashMenuDrawnOnNonLeadingDraft(t *testing.T) {
	registerTUISkills(t, "alpha582", "beta582")
	newMentionTestRoot(t)
	t.Cleanup(func() {
		mentionOverlayActive.Store(false)
		slashOverlayActive.Store(false)
		composerReadOnly.Store(false)
		setMentionRoot("")
	})

	const width = 110
	cardBorder := strings.Repeat("─", width-1)
	for _, tc := range []struct {
		name      string
		draft     string
		wantRow   string
		wantFirst string
		wantCard  bool
	}{
		{"non-leading token in prose", "look /alpha5", "/alpha582", "alpha582", true},
		{"later non-leading token in prose", "先看 alpha 再看 /beta5", "/beta582", "beta582", true},
		// A draft starting with "/" keeps the pre-existing slash-mode outer layout.
		{"inline token after leading slash", "/improve 看下 /beta5", "/beta582", "beta582", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			renderer := NewRenderer(nil, nil)
			renderer.viewportMode = true
			state := &streamState{sessionID: "conv", session: &fakeSession{}}
			state.composer.Cursor = len([]rune(tc.draft))
			state.composer.HandleDraftUpdate(tc.draft, nil)
			o := state.composer.SlashOverlay
			if o == nil || !o.Inline || !o.Active || len(o.Visible) == 0 {
				t.Fatalf("fixture: %q must open an active inline picker with rows, got %#v", tc.draft, o)
			}
			if o.Visible[0].Name != tc.wantFirst {
				t.Fatalf("fixture: %q top match = %q, want %q", tc.draft, o.Visible[0].Name, tc.wantFirst)
			}

			renderComposerWithState(renderer, state)
			block := renderer.buildComposerBlock(renderer.composerState, width)
			plain := stripANSI(strings.Join(block.lines, "\n"))
			if !strings.Contains(plain, tc.wantRow) {
				t.Fatalf("rendered composer is missing menu row %q for draft %q:\n%s", tc.wantRow, tc.draft, plain)
			}
			if !strings.Contains(plain, composerPromptMarker) || !strings.Contains(plain, tc.draft) {
				t.Fatalf("composer text missing from rendered block:\n%s", plain)
			}
			if tc.wantCard {
				if strings.Count(plain, cardBorder) < 2 {
					t.Fatalf("inline picker on %q must keep top and bottom card borders:\n%s", tc.draft, plain)
				}
			} else if strings.Contains(plain, cardBorder) {
				t.Fatalf("leading-slash draft %q must keep slash-mode layout without card borders:\n%s", tc.draft, plain)
			}
			if block.cursorRow < 0 || block.cursorRow >= len(block.lines) {
				t.Fatalf("cursorRow = %d out of range [0, %d)", block.cursorRow, len(block.lines))
			}
			if got := stripANSI(block.lines[block.cursorRow]); !strings.Contains(got, tc.draft) {
				t.Fatalf("cursorRow %d line = %q, want composer draft %q", block.cursorRow, got, tc.draft)
			}
			if !slashOverlayActive.Load() {
				t.Fatalf("inline picker with rows for %q must hold the keyboard", tc.draft)
			}
		})
	}
}

func TestRenderComposerState_InlineSlashMenuNoMatchOnNonLeadingDraft(t *testing.T) {
	registerTUISkills(t, "alpha582", "beta582")
	newMentionTestRoot(t)
	t.Cleanup(func() {
		mentionOverlayActive.Store(false)
		slashOverlayActive.Store(false)
		composerReadOnly.Store(false)
		setMentionRoot("")
	})

	const width = 110
	draft := "look /zzzznope"
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	state := &streamState{sessionID: "conv", session: &fakeSession{}}
	state.composer.Cursor = len([]rune(draft))
	state.composer.HandleDraftUpdate(draft, nil)
	o := state.composer.SlashOverlay
	if o == nil || !o.Inline || len(o.Visible) != 0 {
		t.Fatalf("fixture: %q must open an empty inline picker, got %#v", draft, o)
	}

	renderComposerWithState(renderer, state)
	block := renderer.buildComposerBlock(renderer.composerState, width)
	plain := stripANSI(strings.Join(block.lines, "\n"))
	if !strings.Contains(plain, "No matching commands") {
		t.Fatalf("rendered composer is missing empty-menu notice for draft %q:\n%s", draft, plain)
	}
	if strings.Count(plain, strings.Repeat("─", width-1)) < 2 {
		t.Fatalf("empty inline picker must keep card borders:\n%s", plain)
	}
	if slashOverlayActive.Load() {
		t.Fatal("empty inline picker must not claim the keyboard")
	}
}

func TestComposerStateHandleDraftUpdate_MidLineSlashOpensInlinePicker(t *testing.T) {
	t.Parallel()
	c := &ComposerState{Cursor: len([]rune("hello /co"))}
	c.HandleDraftUpdate("hello /co", nil)
	if c.SlashOverlay == nil || !c.SlashOverlay.Inline || c.SlashOverlay.TokenStart != len([]rune("hello ")) {
		t.Fatalf("mid-line slash must open inline picker at token start, got %#v", c.SlashOverlay)
	}
}

func TestUpdateFromDraft_PrefersInlineTokenAfterALeadingCommand(t *testing.T) {
	registerTUISkills(t, "improve", "audit")
	draft := "/improve 看下 /aud"
	cursor := len([]rune(draft))
	o := newSlashOverlay()
	if !o.UpdateFromDraft(draft, cursor, nil) {
		t.Fatal("UpdateFromDraft returned false for trailing /aud token")
	}
	wantStart := len([]rune(draft[:strings.Index(draft, "/aud")]))
	if !o.Inline || o.TokenStart != wantStart || o.FilterText != "aud" {
		t.Fatalf("overlay = Inline:%v TokenStart:%d FilterText:%q, want Inline true TokenStart %d FilterText aud", o.Inline, o.TokenStart, o.FilterText, wantStart)
	}
	if len(o.Visible) == 0 || o.Visible[0].Name != "audit" {
		t.Fatalf("Visible = %#v, want audit first", o.Visible)
	}

	o2 := newSlashOverlay()
	if !o2.UpdateFromDraft(draft, len([]rune("/im")), nil) {
		t.Fatal("UpdateFromDraft returned false on leading /improve token")
	}
	if o2.Inline {
		t.Fatalf("cursor on the leading token must keep the leading picker (Inline=false), got %#v", o2)
	}
}

func TestAcceptInlineSlashEnter_KeepsDraftAndDoesNotSubmit(t *testing.T) {
	registerTUISkills(t, "improve", "audit")
	state := &streamState{}
	draft := "看下 /imp"
	state.composer.Cursor = len([]rune(draft))
	state.composer.HandleDraftUpdate(draft, nil)

	if !state.acceptInlineSlashEnter(nil, draft) {
		t.Fatal("acceptInlineSlashEnter returned false with an active inline match")
	}
	wantDraft := "看下 /improve "
	if state.composer.DraftText != wantDraft || state.composer.Cursor != len([]rune(wantDraft)) {
		t.Fatalf("after accept DraftText=%q Cursor=%d, want %q Cursor=%d", state.composer.DraftText, state.composer.Cursor, wantDraft, len([]rune(wantDraft)))
	}
	if state.composer.Text != "" {
		t.Fatalf("accept must not commit composer.Text, got %q", state.composer.Text)
	}
	if state.acceptInlineSlashEnter(nil, "a stale line that does not match") {
		t.Fatal("stale line must not trigger inline acceptance")
	}
}

func TestActiveRunAcceptsInlineSkillAndSteersEverySelectedSkill(t *testing.T) {
	registerTUISkills(t, "improve", "audit")
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	dispatch := func(ev inputEvent) {
		handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, ev, nil)
	}

	first := "看下 /imp"
	dispatch(inputEvent{kind: inputEventDraft, draft: first, cursor: len([]rune(first))})
	dispatch(inputEvent{kind: inputEventLine, line: first})
	if len(session.rt.Snapshot()) != 0 {
		t.Fatal("accepting an inline skill on Enter must not steer a half-typed message")
	}
	if state.composer.DraftText != "看下 /improve " {
		t.Fatalf("DraftText = %q, want %q", state.composer.DraftText, "看下 /improve ")
	}

	// Complete the second skill the same way, then press Enter on the finished
	// draft (picker closed) to steer it.
	secondPrefix := "再看 /aud"
	second := state.composer.DraftText + secondPrefix
	dispatch(inputEvent{kind: inputEventDraft, draft: second, cursor: len([]rune(second))})
	dispatch(inputEvent{kind: inputEventLine, line: second})
	if state.composer.DraftText != "看下 /improve 再看 /audit " {
		t.Fatalf("after second accept DraftText = %q", state.composer.DraftText)
	}
	submitted := state.composer.DraftText
	dispatch(inputEvent{kind: inputEventDraft, draft: submitted, cursor: len([]rune(submitted))})
	dispatch(inputEvent{kind: inputEventLine, line: submitted})

	snapshot := session.rt.Snapshot()
	require.Len(t, snapshot, 1, "finished draft should steer once")
	names := make([]string, 0, len(snapshot[0].Skills))
	for _, sel := range snapshot[0].Skills {
		names = append(names, sel.Name)
	}
	require.Equal(t, []string{"improve", "audit"}, names)
}

func TestActiveRunEscClosesInlinePickerWithoutCancelling(t *testing.T) {
	registerTUISkills(t, "improve", "audit")
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	draft := "看下 /imp"
	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventDraft, draft: draft, cursor: len([]rune(draft))}, nil)
	if state.composer.SlashOverlay == nil {
		t.Fatal("setup: inline picker should be open")
	}
	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventHotkey, hotkey: hotkeyEscapeInterrupt}, nil)
	if state.composer.SlashOverlay != nil {
		t.Fatal("Esc must close the inline picker")
	}
	if len(session.rt.Snapshot()) != 0 || len(state.sessionQueue().Preview().Steers) != 0 {
		t.Fatal("closing the picker must not queue or steer input")
	}
	if state.userInterrupted {
		t.Fatal("closing the picker must not mark the run interrupted")
	}
}

func TestActiveRunLeadingPickerEnterSubstitutesSelectedCommand(t *testing.T) {
	registerRequestSkill(t, "frontend-design")
	var ran string
	session := &fakeSession{streamSlashFn: func(_ context.Context, _ string, line string) (SlashOutcome, bool) {
		ran = line
		return SlashOutcome{
			Handled: true, ShouldContinueRun: true, ContinueInput: "commit 1527",
			SkillName: "frontend-design", SkillPath: "/skills/frontend-design/SKILL.md",
		}, true
	}}
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	cmds := newCommandController(session, renderer, &stubSelector{}, nil, "")

	draft := "/fron commit 1527"
	cursor := len([]rune("/fron"))
	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventDraft, draft: draft, cursor: cursor}, cmds)
	if state.composer.SlashOverlay == nil || state.composer.SlashOverlay.Inline {
		t.Fatalf("setup: leading picker should be open, got %#v", state.composer.SlashOverlay)
	}
	visible := state.composer.SlashOverlay.Visible
	picked := -1
	for i, cmd := range visible {
		if cmd.Name == "frontend-design" {
			picked = i
			break
		}
	}
	require.GreaterOrEqual(t, picked, 0, "frontend-design should be listed for /fron")
	state.composer.SlashOverlay.SelectedIdx = picked

	handleActiveRunInput(context.Background(), session, renderer, nil, state, nil,
		inputEvent{kind: inputEventLine, line: draft}, cmds)
	if ran != "/frontend-design commit 1527" {
		t.Fatalf("command ran on %q, want %q", ran, "/frontend-design commit 1527")
	}
}

func TestOverlay_SelectedIdxWrapsForward(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.rebuildFiltered(nil)
	if len(o.Visible) < 2 {
		t.Skip("registry too small")
	}
	o.SelectedIdx = len(o.Visible) - 1
	o.SelectedIdx++
	if o.SelectedIdx < len(o.Visible) {
		t.Fatal("setup: bumped past end")
	}
	// Wrap logic mirrors run.go event-loop branch.
	if o.SelectedIdx >= len(o.Visible) {
		o.SelectedIdx = 0
	}
	if o.SelectedIdx != 0 {
		t.Fatalf("wrap-forward failed: SelectedIdx = %d", o.SelectedIdx)
	}
}

func TestOverlay_SelectedIdxWrapsBackward(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.rebuildFiltered(nil)
	if len(o.Visible) < 2 {
		t.Skip("registry too small")
	}
	o.SelectedIdx = 0
	o.SelectedIdx--
	if o.SelectedIdx < 0 {
		o.SelectedIdx = len(o.Visible) - 1
	}
	if o.SelectedIdx != len(o.Visible)-1 {
		t.Fatalf("wrap-backward failed: SelectedIdx = %d", o.SelectedIdx)
	}
}

// startsWithLower is a local helper for assertions.
func startsWithLower(s, prefix string) bool {
	if len(s) < len(prefix) {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		a := s[i]
		b := prefix[i]
		if a >= 'A' && a <= 'Z' {
			a += 'a' - 'A'
		}
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if a != b {
			return false
		}
	}
	return true
}

func TestAcceptSlashSelection(t *testing.T) {
	t.Parallel()
	c := &ComposerState{}
	c.HandleDraftUpdate("/", nil)
	if c.SlashOverlay == nil || len(c.SlashOverlay.Visible) == 0 {
		t.Fatal("overlay should have visible commands after '/'")
	}
	c.SlashOverlay.SelectedIdx = 0
	firstCmd := c.SlashOverlay.Visible[0].Name
	newDraft, cursor, ok := c.AcceptSlashSelection()
	if !ok {
		t.Fatal("AcceptSlashSelection should return true when overlay is active")
	}
	expected := "/" + firstCmd + " "
	if newDraft != expected {
		t.Fatalf("AcceptSlashSelection: got %q, want %q", newDraft, expected)
	}
	if want := len([]rune(expected)); cursor != want {
		t.Fatalf("AcceptSlashSelection cursor = %d, want %d", cursor, want)
	}
}

func TestAcceptSlashSelection_NilOverlay(t *testing.T) {
	t.Parallel()
	c := &ComposerState{}
	newDraft, _, ok := c.AcceptSlashSelection()
	if ok || newDraft != "" {
		t.Fatalf("AcceptSlashSelection on nil overlay: got %q %v", newDraft, ok)
	}
}

func TestAcceptSlashSelection_InactiveOverlay(t *testing.T) {
	t.Parallel()
	c := &ComposerState{}
	// Directly construct an inactive (locked) overlay — AcceptSlashSelection
	// should return false when Active==false.
	c.SlashOverlay = &SlashOverlay{
		Active:      false,
		HintCommand: &turn.Command{Name: "help"},
		Visible:     []turn.Command{{Name: "help", Description: "Show help"}},
		SelectedIdx: 0,
	}
	newDraft, _, ok := c.AcceptSlashSelection()
	if ok || newDraft != "" {
		t.Fatalf("AcceptSlashSelection on inactive overlay: got %q %v", newDraft, ok)
	}
}

func TestAcceptSlashSelection_EmptyVisible(t *testing.T) {
	t.Parallel()
	c := &ComposerState{}
	c.SlashOverlay = &SlashOverlay{Active: true, Visible: []turn.Command{}}
	newDraft, _, ok := c.AcceptSlashSelection()
	if ok || newDraft != "" {
		t.Fatalf("AcceptSlashSelection with empty visible: got %q %v", newDraft, ok)
	}
}

func TestNewStandaloneRawSelectorFallsBackForNonTTY(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	var out strings.Builder
	sel, wrapped, restore, ok := NewStandaloneRawSelector(r, &out)
	if ok {
		t.Fatal("expected ok=false for a pipe (non-terminal) stdin")
	}
	if sel != nil {
		t.Fatal("expected nil selector when not ready")
	}
	if wrapped != &out {
		t.Fatal("expected wrapped writer to be the original out when not ready")
	}
	if restore == nil {
		t.Fatal("expected a non-nil restore closure")
	}
	restore() // must be a safe no-op
}

// A standalone selector has no renderer/viewport, so it must paint straight to
// its writer. When it silently rendered nothing the onboarding wizard sat on an
// invisible picker and a single stray Enter confirmed whichever provider was
// first in the list.
func TestStandaloneSelectorPaintsOptionsToWriter(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	var out strings.Builder
	sel := newStandaloneRawSelector(r, &out)

	go func() {
		w.Write([]byte{0x1b, '[', 'B'}) // Down
		w.Write([]byte{'\r'})           // Enter
	}()

	got, ok, err := sel.Select("Model/auth provider", []string{"ChatGPT", "OpenAI", "Anthropic"}, "ChatGPT")
	if err != nil {
		t.Fatalf("Select error: %v", err)
	}
	if !ok || got != "OpenAI" {
		t.Fatalf("Select = (%q, %v), want (OpenAI, true)", got, ok)
	}
	rendered := out.String()
	for _, want := range []string{"Model/auth provider", "ChatGPT", "OpenAI", "Anthropic"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("expected %q in standalone render, got %q", want, rendered)
		}
	}
	if !strings.Contains(rendered, selectorCursorGlyph) {
		t.Fatalf("expected cursor glyph in standalone render, got %q", rendered)
	}
}

func TestStandaloneSelectorPaintsInputAndConfirm(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	var out strings.Builder
	sel := newStandaloneRawSelector(r, &out)

	go func() {
		w.Write([]byte("sk-test"))
		w.Write([]byte{'\r'})
	}()
	value, ok, err := sel.Input("OpenAI API key", "")
	if err != nil || !ok || value != "sk-test" {
		t.Fatalf("Input = (%q, %v, %v)", value, ok, err)
	}
	if !strings.Contains(out.String(), "OpenAI API key") {
		t.Fatalf("expected input label in standalone render, got %q", out.String())
	}

	out.Reset()
	go func() { w.Write([]byte{'\r'}) }()
	confirmed, ok, err := sel.Confirm("Apply setup now?", true)
	if err != nil || !ok || !confirmed {
		t.Fatalf("Confirm = (%v, %v, %v)", confirmed, ok, err)
	}
	if !strings.Contains(out.String(), "Apply setup now?") {
		t.Fatalf("expected confirm label in standalone render, got %q", out.String())
	}
}

func TestNewStandaloneRawSelectorFallsBackForNilFile(t *testing.T) {
	var out strings.Builder
	sel, wrapped, restore, ok := NewStandaloneRawSelector(nil, &out)
	if ok || sel != nil {
		t.Fatal("expected fallback for nil file")
	}
	if wrapped != &out {
		t.Fatal("expected original writer on fallback")
	}
	restore()
}

// seedSubagentTranscript reproduces what a subagent leaves behind: lifecycle
// cards in the primary transcript carrying its roster key, and its own frames
// in the per-agent view.
func seedSubagentTranscript(t *testing.T, agentID string) *Renderer {
	t.Helper()
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	r.retainFrameLocked(Frame{Kind: FrameUser, Content: "review the plan"})
	r.retainFrameLocked(Frame{
		Kind: FrameStatus, Title: "subagent plan-reviewer spawned",
		Content: "plan-reviewer", AgentID: agentID, SubagentLifecycleCard: true, Final: true,
	})
	r.retainFrameLocked(Frame{
		Kind: FrameAssistant, Content: "Verdict: rework. internal/x.go:12 says otherwise.",
		AgentID: agentID, Final: true,
	})
	r.retainFrameLocked(Frame{
		Kind: FrameStatus, Title: "subagent plan-reviewer ended",
		Content: "plan-reviewer ok", AgentID: agentID, SubagentLifecycleCard: true, Final: true,
	})
	r.vpBodyHeight = 20
	r.vpHeight = 20
	r.vpLastRender = renderViewport(&r.vm, 80, 20, 0, DiffThemeDark)
	return r
}

// A subagent's own frames never enter the primary transcript; only its
// lifecycle cards do, and those are what the click resolves against.
func TestSubagentFramesStayOutOfThePrimaryTranscript(t *testing.T) {
	r := seedSubagentTranscript(t, "subagent-42")
	primary := stripANSI(strings.Join(r.vpLastRender.lines, "\n"))
	if strings.Contains(primary, "internal/x.go:12") {
		t.Fatalf("subagent output leaked into the conversation:\n%s", primary)
	}
	vm := r.perAgentVM["subagent-42"]
	if vm == nil || len(vm.blocks) == 0 {
		t.Fatal("subagent view must retain the agent's own frames")
	}
}

// A subagent's approval is put to the user on behalf of a call that only ever
// appeared in that subagent's own view, so the confirmation answering it
// belongs there too — directly above the call it authorises — and must not
// spill into the conversation, which never showed the request.
func TestApprovalSink_SubagentConfirmationStaysInTheSubagentView(t *testing.T) {
	const agentID = "subagent-42"
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	r.RenderFrame(Frame{Kind: FrameUser, Content: "review the staged diff"})
	r.RenderFrame(Frame{
		Kind: FrameTool, Title: "shell", StepID: "call-1", AgentID: agentID,
		ToolMeta: tool.ToolMeta{Status: "awaiting approval"},
	})

	req, decision := exactCommandApproval("git diff --cached")
	req.AgentID = agentID
	NewInteractiveApprovalSinkWithTTY(&out, nil).WithRenderer(r).printApprovalConfirmation(req, decision)

	for _, b := range r.vm.blocks {
		if strings.Contains(b.frame.Content, "You approved") {
			t.Fatalf("the subagent's confirmation leaked into the conversation: %q", b.frame.Content)
		}
	}
	vm := r.perAgentVM[agentID]
	if vm == nil || len(vm.blocks) != 2 {
		t.Fatalf("subagent view must hold the confirmation and the call, got %d blocks", len(vm.blocks))
	}
	confirmation := vm.blocks[0].frame
	if confirmation.Kind != FrameStatus ||
		!strings.Contains(confirmation.Content, "You approved forebrain to always run git diff --cached") {
		t.Fatalf("unexpected first block in the subagent view: %#v", confirmation)
	}
	if got := vm.blocks[1].frame.Kind; got != FrameTool {
		t.Fatalf("confirmation must read before the call it authorises, got trailing kind %q", got)
	}
}

// A gate whose call holds no card has no parked block for its confirmation to
// sit above: the line keeps the order it was produced in, right after the
// response that asked. A gated call that does park a card keeps the old rule
// — its line still reads above that card.
func TestApprovalSink_CardlessGateConfirmationKeepsProducerOrder(t *testing.T) {
	for _, tc := range []struct {
		name       string
		actionKind string
		toolName   string
		wantTail   bool
	}{
		{name: "exit gate holds no card", actionKind: "exit_plan_mode", toolName: "exit_plan_mode", wantTail: true},
		{name: "gated call keeps its card above", actionKind: "shell", toolName: "shell", wantTail: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			r := NewRenderer(&out, &out)
			r.EnableViewportMode()
			t.Cleanup(r.DisableViewportMode)
			r.RenderFrame(Frame{
				Kind: FrameTool, Title: "shell", StepID: "call-1",
				ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "awaiting approval"},
			})
			r.RenderFrame(Frame{Kind: FrameAssistant, Content: "here is the plan", Final: true})

			req := turn.ToolApprovalRequest{ActionID: "act-exit", ActionKind: tc.actionKind, ToolName: tc.toolName}
			decision := turn.ToolApprovalDecision{Cancelled: true}
			NewInteractiveApprovalSinkWithTTY(&out, nil).WithRenderer(r).printApprovalConfirmation(req, decision)

			confirmation := -1
			lastTool := -1
			for i, b := range r.vm.blocks {
				switch {
				case b.frame.Kind == FrameStatus && strings.Contains(b.frame.Content, "canceled"):
					confirmation = i
				case b.frame.Kind == FrameTool:
					lastTool = i
				}
			}
			if confirmation < 0 || lastTool < 0 {
				t.Fatalf("replay lost a record: confirmation=%d tool=%d %#v", confirmation, lastTool, r.vm.blocks)
			}
			if tc.wantTail && confirmation != len(r.vm.blocks)-1 {
				t.Fatalf("a cardless gate's line must be the transcript's last record, at %d of %d", confirmation, len(r.vm.blocks))
			}
			if !tc.wantTail && confirmation > lastTool {
				t.Fatalf("a gated call's line must read above its card: confirmation=%d tool=%d", confirmation, lastTool)
			}
		})
	}
}

// One approval-gated shell call leaves three blocks in the subagent's view, and
// only three: the attempt the sandbox refused, the confirmation answering the
// gate, and the result the approved replay returned. The gate's own card is not
// a fourth — it is the same call, so the replay replaces it — and the attempt is
// kept beside the result rather than replaced by it, which is the whole point of
// retaining it.
//
// The reported bug painted the attempt three times over instead, once for every
// boundary whose event the log had swallowed; this asserts the shape the view is
// supposed to end in once each boundary is its own event.
func TestSubagentViewKeepsOneCardPerToolBoundary(t *testing.T) {
	const agentID = "subagent-42"
	const command = "rg -n security src"
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	call := Frame{Kind: FrameTool, Title: "shell", StepID: "call-1", AgentID: agentID}

	running := call
	running.ToolMeta = tool.ToolMeta{Status: "running"}
	r.RenderFrame(running)

	attempt := call
	attempt.Content = "the sandboxed attempt"
	attempt.RetainAsHistory = true
	r.RenderFrame(attempt)

	gate := call
	gate.ToolMeta = tool.ToolMeta{Status: "awaiting approval"}
	r.RenderFrame(gate)

	req, decision := exactCommandApproval(command)
	req.AgentID = agentID
	NewInteractiveApprovalSinkWithTTY(&out, nil).WithRenderer(r).printApprovalConfirmation(req, decision)

	r.RenderFrame(running)
	result := call
	result.Content = "what the command really returned"
	r.RenderFrame(result)

	vm := r.perAgentVM[agentID]
	if vm == nil || len(vm.blocks) != 3 {
		t.Fatalf("one gated call must leave the attempt, the confirmation and the result, got %d blocks", len(vm.blocks))
	}
	if got := vm.blocks[0].frame; got.Kind != FrameTool || got.Content != "the sandboxed attempt" {
		t.Fatalf("the refused attempt must be kept first: %#v", got)
	}
	if got := vm.blocks[1].frame; got.Kind != FrameStatus || !strings.Contains(got.Content, "You approved") {
		t.Fatalf("the confirmation must read above the call it authorises: %#v", got)
	}
	if got := vm.blocks[2].frame; got.Kind != FrameTool || got.Content != "what the command really returned" {
		t.Fatalf("the approved replay's result must be the view's last card: %#v", got)
	}
}

// The conversation's own approvals are unchanged: with no agent to own it, the
// confirmation stays in the primary transcript.
func TestApprovalSink_PrimaryConfirmationStaysInTheConversation(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	r.RenderFrame(Frame{Kind: FrameTool, Title: "shell", StepID: "call-1", ToolMeta: tool.ToolMeta{Status: "awaiting approval"}})

	req, decision := exactCommandApproval("go test ./...")
	NewInteractiveApprovalSinkWithTTY(&out, nil).WithRenderer(r).printApprovalConfirmation(req, decision)

	if len(r.perAgentVM) != 0 {
		t.Fatalf("an unowned confirmation must not open a subagent view: %v", r.perAgentVM)
	}
	if len(r.vm.blocks) != 2 || r.vm.blocks[0].frame.Kind != FrameStatus ||
		!strings.Contains(r.vm.blocks[0].frame.Content, "You approved forebrain to always run go test ./...") {
		t.Fatalf("conversation must hold the confirmation above the call: %#v", r.vm.blocks)
	}
}

// Inside a subagent's own view a tool card never names the agent — it would
// only repeat the view the reader is already in. The footer is the one place
// that names it, and it must keep naming it after the roster row that supplied
// the name is gone, because the view stays open and readable.
func TestSubagentViewNamesTheAgentInTheFooterNotOnToolCards(t *testing.T) {
	const agentID = "subagent-bbfae04b-820d-421c-bf30-e67c406c0dda"
	const command = "git diff --cached -- pkg/run/compaction.go | head -40"

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	var red Reducer
	for _, f := range red.Reduce(NewMessageMsg{Msg: Message{
		Kind: MsgKindTool, StepID: "call-1", ToolName: "shell", AgentID: agentID, Content: "diff --git a/x b/x",
		ToolMeta: tool.ToolMeta{
			ToolName: "shell", Status: "completed", AgentID: agentID,
			AgentType: "explore", AgentKind: "typed",
			Input: map[string]any{"command": command},
		},
	}}).Frames {
		r.RenderFrame(f)
	}
	red.Reduce(SubagentSpawnedMsg{AgentID: agentID, AgentType: "explore", TaskID: agentID, Task: "read the diff"})
	r.RenderComposerState(ComposerRenderState{AgentRoster: red.AgentRosterSnapshot()})
	// The subagent finishes: its roster row goes away, its view does not.
	red.Reduce(SubagentEndedMsg{AgentID: agentID, AgentType: "explore", TaskID: agentID, Status: "ok"})
	r.RenderComposerState(ComposerRenderState{AgentRoster: red.AgentRosterSnapshot()})
	r.SetActiveView(agentID)

	painted := stripANSI(strings.Join(renderViewport(r.perAgentVM[agentID], 100, 40, 0, DiffThemeDark).lines, "\n"))
	if !strings.Contains(painted, "Ran "+command) {
		t.Fatalf("subagent view lost the call it is about:\n%s", painted)
	}
	for _, unwanted := range []string{agentID, "typed:explore", "[explore"} {
		if strings.Contains(painted, unwanted) {
			t.Fatalf("tool card names the agent (%q) inside that agent's own view:\n%s", unwanted, painted)
		}
	}
	r.NoteSubagentSpawned(agentID, "explore", ComposerFooter{})
	footer := stripANSI(r.composerFooterText(100))
	if want := "viewing explore bbfa esc to return"; !strings.Contains(footer, want) {
		t.Fatalf("footer = %q, want it to contain %q", footer, want)
	}
	r.SetActiveView("")
	if got := strings.TrimSpace(stripANSI(r.composerFooterText(100))); got != "" {
		t.Fatalf("the conversation's own footer must not name an agent, got %q", got)
	}
}

// The rule that routes the confirmation is ownership, not frame kind: a
// subagent's plan card is its own checklist and belongs in its view, next to
// the work it describes, rather than in the conversation's transcript.
func TestSubagentPlanCardStaysInTheSubagentView(t *testing.T) {
	const agentID = "subagent-7"
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	r.retainFrameLocked(Frame{
		Kind: FramePlan, Title: "Updated Plan", Content: "- read source",
		AgentID: agentID, Final: true,
	})

	if len(r.vm.blocks) != 0 {
		t.Fatalf("a subagent's plan card leaked into the conversation: %#v", r.vm.blocks[0].frame)
	}
	vm := r.perAgentVM[agentID]
	if vm == nil || len(vm.blocks) != 1 || vm.blocks[0].frame.Kind != FramePlan {
		t.Fatalf("the subagent's own view must hold its plan card, got %#v", vm)
	}
}

// The point of the feature: after the subagent has finished and its roster row
// is gone, clicking its card in the history reopens its transcript.
func TestClickingAFinishedSubagentCardOpensItsView(t *testing.T) {
	r := seedSubagentTranscript(t, "subagent-42")
	row := rowOfPrimaryText(t, r, "subagent plan-reviewer ended")

	if !r.ViewportClickToggle(0, row) {
		t.Fatal("clicking a subagent card must be handled")
	}
	if got := r.ActiveView(); got != "subagent-42" {
		t.Fatalf("active view = %q, want the clicked subagent", got)
	}
	// The view shows that agent's own history. (This renderer has no terminal,
	// so the paint is a no-op and the render is refreshed here by hand.)
	r.vpLastRender = renderViewport(r.activeVMLocked(), 80, 20, 0, DiffThemeDark)
	shown := stripANSI(strings.Join(r.vpLastRender.lines, "\n"))
	if !strings.Contains(shown, "internal/x.go:12") {
		t.Fatalf("subagent view is missing its transcript:\n%s", shown)
	}
	// Clicking inside the agent's own view is inert rather than re-entering it.
	for row := range r.vpLastRender.lines {
		if r.openAgentViewAtRowLocked(r.vpLastRender, row) {
			t.Fatalf("row %d re-opened the view the user is already in", row)
		}
	}
}

func TestClickingASubagentCardIsInertWithoutARetainedTranscript(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true
	r.retainFrameLocked(Frame{
		Kind: FrameStatus, Title: "subagent explore spawned", AgentID: "subagent-empty",
		SubagentLifecycleCard: true, Final: true,
	})
	r.vpBodyHeight = 10
	r.vpHeight = 10
	r.vpLastRender = renderViewport(&r.vm, 80, 10, 0, DiffThemeDark)

	if r.ViewportClickToggle(0, rowOfPrimaryText(t, r, "subagent explore spawned")) {
		t.Fatal("a card with no retained transcript must not open an empty view")
	}
	if r.ActiveView() != "" {
		t.Fatalf("active view = %q, want the primary view", r.ActiveView())
	}
}

// Hovering a subagent card highlights it, which is how the user learns the card
// is clickable at all.
func TestSubagentCardRowsAreClickableForHover(t *testing.T) {
	r := seedSubagentTranscript(t, "subagent-42")
	row := rowOfPrimaryText(t, r, "subagent plan-reviewer ended")
	if !r.vpLastRender.isClickableRow(row, &r.vm) {
		t.Fatal("a subagent card row must register as clickable")
	}
	userRow := rowOfPrimaryText(t, r, "review the plan")
	if r.vpLastRender.isClickableRow(userRow, &r.vm) {
		t.Fatal("an ordinary user message row must not register as clickable")
	}
}

// The footer is the standing cue that the transcript on screen belongs to a
// subagent, and it names the way back.
func TestComposerFooterAnnouncesTheSubagentView(t *testing.T) {
	r := seedSubagentTranscript(t, "subagent-42")
	r.footer.Model = "openai/gpt-5.1"
	r.NoteSubagentSpawned("subagent-42", "plan-reviewer", ComposerFooter{})

	if got := stripANSI(r.composerFooterText(120)); strings.Contains(got, "viewing") {
		t.Fatalf("primary view footer must not claim a subagent view: %q", got)
	}
	r.setActiveViewLocked("subagent-42")
	got := stripANSI(r.composerFooterText(120))
	if !strings.Contains(got, "viewing plan-reviewer 42") || !strings.Contains(got, "esc to return") {
		t.Fatalf("subagent view footer = %q", got)
	}
}

// A subagent's view names the model that subagent is running on, not the
// conversation's. It says nothing about how the run is going: the working line
// above the composer and the "Worked for" line that closes the transcript both
// report that agent's own run, and repeating either in the footer would be a
// second, differently-timed answer to a question already answered.
func TestSubagentFooterNamesThatSubagentsModelAndNotItsRun(t *testing.T) {
	const agentID = "subagent-bbfae04b-820d-421c-bf30-e67c406c0dda"

	r := NewRenderer(nil, nil)
	r.SetComposerFooter(ComposerFooter{Model: "deepseek/deepseek-v4-flash", ReasoningEffort: "medium"})
	r.SetComposerTokenStats("", ComposerTokenStats{
		Active: true, InputTokens: 816000, OutputTokens: 20000, PercentLeft: 97, ContextWindow: 1000000,
	})
	r.NoteSubagentSpawned(agentID, "explore", ComposerFooter{
		Model: "openai/gpt-4.1-mini", ReasoningEffort: "low",
	})

	// The conversation's own footer is untouched by any of this. The level is
	// the one label table's name lowercased: the footer is an all-lowercase
	// status line (owner 2026-11-18).
	primary := stripANSI(r.composerFooterText(140))
	if !strings.Contains(primary, "deepseek/deepseek-v4-flash medium") ||
		!strings.Contains(primary, "97%") {
		t.Fatalf("primary footer = %q", primary)
	}

	// The view names the model this execution's spawn announced — never the
	// conversation's, which the run may not be using at all.
	r.setActiveViewLocked(agentID)
	running := strings.TrimRight(stripANSI(r.composerFooterText(140)), " ")
	if running != "viewing explore bbfa esc to return openai/gpt-4.1-mini low" {
		t.Fatalf("own-model footer = %q", running)
	}
	if strings.Contains(running, "deepseek-v4-flash") {
		t.Fatalf("the conversation's model leaked into a subagent view: %q", running)
	}
	if strings.Contains(running, "97%") {
		t.Fatalf("the conversation's token budget leaked into a subagent view: %q", running)
	}
	// The full roster key is 45 columns and used to push the model off the end.
	if strings.Contains(running, agentID) {
		t.Fatalf("footer spends the line on the whole roster key: %q", running)
	}
}

// The model named under a subagent view is the one this execution runs on —
// resolved once when it started and carried by its spawn — never the primary
// agent's by assumption. A spawn recorded before executions carried models
// (a replayed old session) names no model at all rather than borrowing the
// conversation's.
func TestSubagentFooterNamesTheModelThisExecutionRunsOn(t *testing.T) {
	const agentID = "subagent-e3581eba-0000-0000-0000-000000000000"
	r := NewRenderer(nil, nil)
	r.SetComposerFooter(ComposerFooter{Model: "zhipuai/glm-5.3", ReasoningEffort: "xhigh"})

	r.NoteSubagentSpawned(agentID, "plan-reviewer", ComposerFooter{
		Model: "zhipuai/glm-5.3-flash", ReasoningEffort: "high",
	})
	r.setActiveViewLocked(agentID)
	got := stripANSI(r.composerFooterText(140))
	if !strings.Contains(got, "zhipuai/glm-5.3-flash high") {
		t.Fatalf("subagent view footer = %q, want the model this execution runs on", got)
	}
	if strings.Contains(got, "glm-5.3 xhigh") {
		t.Fatalf("subagent view footer borrowed the primary agent's model: %q", got)
	}

	// A spawn with no model of its own — recorded before executions carried
	// one — leaves the model segment out entirely.
	const legacyID = "subagent-00000000-0000-0000-0000-000000000001"
	r.NoteSubagentSpawned(legacyID, "explore", ComposerFooter{})
	r.setActiveViewLocked(legacyID)
	legacy := stripANSI(r.composerFooterText(140))
	if strings.Contains(legacy, "glm-5.3") {
		t.Fatalf("a spawn with no model must not borrow the conversation's: %q", legacy)
	}
	if !strings.Contains(legacy, "viewing explore") || !strings.Contains(legacy, "esc to return") {
		t.Fatalf("legacy footer = %q, want the view's own facts", legacy)
	}
}

// The whole line has to survive a normal terminal. The redesign exists because
// the old one spent 45 columns on the roster key and 61 on the conversation's
// token budget, which truncated the model away at 140 columns.
func TestSubagentFooterFitsWithoutTruncationAtOneHundredColumns(t *testing.T) {
	const agentID = "subagent-bbfae04b-820d-421c-bf30-e67c406c0dda"
	r := NewRenderer(nil, nil)
	r.SetComposerFooter(ComposerFooter{Model: "deepseek/deepseek-v4-flash", ReasoningEffort: "medium"})
	r.SetComposerTokenStats("", ComposerTokenStats{
		Active: true, InputTokens: 816000, OutputTokens: 20000, PercentLeft: 97, ContextWindow: 1000000,
	})
	r.NoteSubagentSpawned(agentID, "explore", ComposerFooter{
		Model: "openai/gpt-4.1-mini", ReasoningEffort: "low",
	})
	r.setActiveViewLocked(agentID)

	for _, width := range []int{100, 120, 140} {
		got := stripANSI(r.composerFooterText(width))
		if strings.Contains(got, "…") {
			t.Fatalf("footer truncated at %d columns: %q", width, got)
		}
		if displayLineWidth(got) > width {
			t.Fatalf("footer of %d columns overflows a %d-column terminal: %q", displayLineWidth(got), width, got)
		}
	}
}

// The live status line is rendered for the view it is painted into, not baked
// into a string by whoever installed it. That is what makes it possible for one
// line to describe the conversation's turn and the subagent's own run, and it
// takes effect the moment the reader switches views rather than on the next
// tick of the clock that drives it.
func TestWorkingLineIsRenderedForTheViewOnScreen(t *testing.T) {
	const agentID = "subagent-42"
	r := NewRenderer(nil, nil)
	r.installTransientStatus(transientSourceWorking, func(view string) string {
		if view == "" {
			return "| Working (1m 15s • esc to interrupt) ☑1/3"
		}
		return "| Working (57s)"
	})

	cursor := 0
	state := ComposerRenderState{Cursor: &cursor}
	painted := func() string {
		return stripANSI(strings.Join(r.buildComposerBlock(state, 120).lines, "\n"))
	}
	if got := painted(); !strings.Contains(got, "Working (1m 15s • esc to interrupt)") {
		t.Fatalf("conversation composer lost its working line:\n%s", got)
	}
	r.setActiveViewLocked(agentID)
	subagent := painted()
	if !strings.Contains(subagent, "Working (57s)") {
		t.Fatalf("subagent view does not show its own working line:\n%s", subagent)
	}
	if strings.Contains(subagent, "1m 15s") || strings.Contains(subagent, "esc to interrupt") {
		t.Fatalf("the conversation's working line leaked into a subagent view:\n%s", subagent)
	}
	// Finishing the line clears it from every view.
	r.FinishTransientStatus(transientSourceWorking)
	if got := painted(); strings.Contains(got, "Working (") {
		t.Fatalf("finished status still painted:\n%s", got)
	}
}

// A source that has nothing to say about the view on screen yields to the next
// one: the line on screen is the highest-priority source that draws something
// for that view. This is what lets the conversation's turn and the subagents'
// own runs share the screen without either hiding the other, and it takes
// effect on the view switch itself rather than on the next tick of whichever
// clock is running.
func TestTransientSelectionFallsThroughEmptyViewRender(t *testing.T) {
	const agentID = "subagent-42"
	r := NewRenderer(nil, nil)
	// The conversation's line, higher priority, says nothing inside a
	// subagent's view.
	r.installTransientStatus(transientSourceWorking, func(view string) string {
		if view != "" {
			return ""
		}
		return "| Working (1m 15s • esc to interrupt)"
	})
	// The subagents' line says nothing in the conversation.
	r.installTransientStatus(transientSourceAgentWorking, func(view string) string {
		if view != agentID {
			return ""
		}
		return "| Working (57s)"
	})
	defer r.FinishAllTransientStatus()

	cursor := 0
	state := ComposerRenderState{Cursor: &cursor}
	painted := func() string {
		return stripANSI(strings.Join(r.buildComposerBlock(state, 120).lines, "\n"))
	}

	if got := painted(); !strings.Contains(got, "1m 15s") {
		t.Fatalf("the conversation lost its own line to a silent one:\n%s", got)
	}
	r.setActiveViewLocked(agentID)
	subagent := painted()
	if !strings.Contains(subagent, "Working (57s)") {
		t.Fatalf("the subagent's view has no line of its own:\n%s", subagent)
	}
	if strings.Contains(subagent, "esc to interrupt") {
		t.Fatalf("the conversation's line leaked into the subagent's view:\n%s", subagent)
	}

	// The conversation's turn ending takes its source away; the subagent's view
	// keeps the line that was never the turn's.
	r.FinishTransientStatus(transientSourceWorking)
	r.setActiveViewLocked("")
	if got := painted(); strings.Contains(got, "Working (") {
		t.Fatalf("the conversation still shows a line after its source ended:\n%s", got)
	}
	r.setActiveViewLocked(agentID)
	if got := painted(); !strings.Contains(got, "Working (57s)") {
		t.Fatalf("the subagent's view lost its line when the turn's source ended:\n%s", got)
	}
}

// A subagent's own view is closed the way the conversation's is: by a "Worked
// for" line stating how long that agent worked and the minute it finished. It
// is that view's only account of its own run, so it is emitted for a short run
// too, and it belongs to the agent's transcript rather than the conversation's.
func TestSubagentViewIsClosedByItsOwnWorkedLine(t *testing.T) {
	const agentID = "subagent-42"
	started := time.Now().Add(-10 * time.Minute)

	tracker := NewTracker()
	var red Reducer
	red.WithTracker(tracker)
	red.Reduce(RunStartedMsg{RunID: "run-1"})
	red.Reduce(SubagentSpawnedMsg{AgentID: agentID, AgentType: "explore", TaskID: agentID, Task: "read the diff", Timestamp: started})
	red.Reduce(NewMessageMsg{Msg: Message{
		Kind: MsgKindTool, StepID: "call-1", ToolName: "shell", AgentID: agentID,
		ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", AgentID: agentID},
	}})
	red.Reduce(TokenUsageDeltaMsg{AgentID: agentID, InputTokens: 5000, OutputTokens: 300})

	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true
	for _, f := range red.Reduce(SubagentEndedMsg{
		AgentID: agentID, AgentType: "explore", TaskID: agentID, Status: "ok",
		Timestamp: started.Add(4*time.Minute + 12*time.Second),
	}).Frames {
		r.RenderFrame(f)
	}

	vm := r.perAgentVM[agentID]
	if vm == nil || len(vm.blocks) == 0 {
		t.Fatal("the subagent's own view holds no frames")
	}
	closing := vm.blocks[len(vm.blocks)-1].frame
	if closing.Kind != FrameStatus || !strings.HasPrefix(closing.Title, "Worked for 4m 12s ") || !workedCompletionSuffix.MatchString(closing.Title) {
		t.Fatalf("closing frame = %#v, want this agent's own worked line with completion time", closing)
	}
	for _, b := range r.vm.blocks {
		if strings.HasPrefix(b.frame.Title, "Worked for ") {
			t.Fatalf("the subagent's worked line leaked into the conversation: %#v", b.frame)
		}
	}
}

func TestSwitchingAgentViewsRestoresEachViewsBrowseState(t *testing.T) {
	r := seedSubagentTranscript(t, "subagent-42")
	r.vpScrollOffset = 7
	r.vpFollow = false
	r.vpNewMessages = 2

	r.setActiveViewLocked("subagent-42")
	if r.vpScrollOffset != 0 || !r.vpFollow || r.vpNewMessages != 0 {
		t.Fatalf("new child browse state = (%d,%t,%d), want bottom-following default", r.vpScrollOffset, r.vpFollow, r.vpNewMessages)
	}
	r.vpScrollOffset = 3
	r.vpFollow = false
	r.vpNewMessages = 1

	r.setActiveViewLocked("")
	if r.vpScrollOffset != 7 || r.vpFollow || r.vpNewMessages != 2 {
		t.Fatalf("restored primary browse state = (%d,%t,%d), want (7,false,2)", r.vpScrollOffset, r.vpFollow, r.vpNewMessages)
	}
	r.setActiveViewLocked("subagent-42")
	if r.vpScrollOffset != 3 || r.vpFollow || r.vpNewMessages != 1 {
		t.Fatalf("restored child browse state = (%d,%t,%d), want (3,false,1)", r.vpScrollOffset, r.vpFollow, r.vpNewMessages)
	}
}

// Every line a task contributes — title, stats, tool progress, error — belongs
// to that task's subagent, and a task with no agent yet owns none.
func TestFanoutContentAttributesEveryLineToItsTask(t *testing.T) {
	content, lineAgents, _ := renderFanoutContent(&fanoutState{Tasks: []FanoutTaskState{
		{
			Title: "first", AgentID: "task-a", Status: "done", ToolTotal: 2,
			RecentTools: []fanoutToolEntry{{Label: "grep foo"}},
		},
		{Title: "second", AgentID: "task-b", Status: "failed", Error: "boom"},
		{Title: "third", Status: "waiting"},
	}})

	lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	if len(lines) != len(lineAgents) {
		t.Fatalf("content has %d lines but %d owners", len(lines), len(lineAgents))
	}
	for i, line := range lines {
		plain := stripANSI(line)
		var want string
		switch {
		case strings.Contains(plain, "first"), strings.Contains(plain, "tool uses"),
			strings.Contains(plain, "grep foo"):
			want = "task-a"
		case strings.Contains(plain, "second"), strings.Contains(plain, "boom"):
			want = "task-b"
		}
		if lineAgents[i] != want {
			t.Fatalf("line %d (%q) owned by %q, want %q", i, plain, lineAgents[i], want)
		}
	}
}

// The third layer is marked once — fanoutActivityPrefix — and the renderer keys
// its one-row rule on that same marker, so a change on either side fails here
// instead of silently painting a paragraph again.
func TestFanoutThirdLayerUsesTheActivityPrefix(t *testing.T) {
	for _, tc := range []struct {
		name string
		task FanoutTaskState
		want string
	}{
		{name: "latest tool", task: FanoutTaskState{
			Title: "probe", AgentID: "task-a", Status: "running", ToolTotal: 1,
			RecentTools: []fanoutToolEntry{{Label: "sleep 8"}},
		}, want: "sleep 8"},
		{name: "paused", task: FanoutTaskState{
			Title: "probe", AgentID: "task-a", Status: "running", Paused: true,
		}, want: subagentPausedCardLine},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content, _, _ := renderFanoutContent(&fanoutState{Tasks: []FanoutTaskState{tc.task}})
			var marked []string
			for _, line := range strings.Split(strings.TrimSuffix(content, "\n"), "\n") {
				if isFanoutActivityLine(line) {
					marked = append(marked, line)
				}
			}
			if len(marked) != 1 || !strings.HasPrefix(marked[0], fanoutActivityPrefix) || !strings.Contains(marked[0], tc.want) {
				t.Fatalf("third layer = %q, want one %q row carrying %q", marked, fanoutActivityPrefix, tc.want)
			}
		})
	}
}

// Cutting the third layer to one row must not cost its click: the row still
// belongs to the task whose call it names.
func TestSubagentCardElidedToolRowKeepsItsTask(t *testing.T) {
	fs := &fanoutState{
		StepID: "fanout-owner", Verb: "continue", Running: true,
		Tasks: []FanoutTaskState{{
			Title: "Execute plan 302", AgentID: "subagent-7", Status: "running",
			ToolTotal: 1, RecentTools: []fanoutToolEntry{{StepID: "tool-1", Label: strings.Repeat("python3 - <<'EOF' ", 20)}},
		}},
	}
	f := (&Reducer{}).emitFanoutFrame(fs)
	lines, agents := renderFrameLinesWithAgents(f, 120, DiffThemeDark, 0)
	if len(lines) != 3 || len(agents) != 3 {
		t.Fatalf("card renders %d rows with %d owners, want 3 and 3", len(lines), len(agents))
	}
	if agents[2] != "subagent-7" {
		t.Fatalf("third-layer row owner = %q, want subagent-7", agents[2])
	}
}

// A failure can reach the user on more than one line — an error carries its own
// text, and a turn recorded under the older wording still holds two — so the
// reason a task carries arrives with its own line breaks. The fanout block is
// line-oriented — a row's role is read from its leading whitespace and its
// owner is looked up by line number — so every line has to be its own indented
// content line. Added as one line, the lines after the first reached the
// renderer with no indent, were drawn as fresh "└" task rows, and shifted every
// later row's owner by one.
func TestFanoutErrorKeepsEverySentenceOnItsOwnContinuationLine(t *testing.T) {
	const failure = "The provider is rate-limiting this account — available again in 1h 3m, at 2026-09-07 15:40 CST.\n" +
		"Number of requests has exceeded your rate limit."
	content, lineAgents, _ := renderFanoutContent(&fanoutState{Tasks: []FanoutTaskState{
		{
			Title: "read-only investigation", AgentID: "task-a", Status: "failed",
			ToolTotal: 93, Error: failure,
			RecentTools: []fanoutToolEntry{{Label: "read render.go"}},
		},
		{Title: "second task", AgentID: "task-b", Status: "done"},
	}})

	lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	if len(lines) != len(lineAgents) {
		t.Fatalf("content has %d lines but %d owners", len(lines), len(lineAgents))
	}
	for i, line := range lines {
		plain := stripANSI(line)
		for _, sentence := range strings.Split(failure, "\n") {
			if !strings.Contains(plain, sentence) {
				continue
			}
			if isFanoutTaskLine(plain) {
				t.Fatalf("failure line %d (%q) reads as a new task row", i, plain)
			}
			if lineAgents[i] != "task-a" {
				t.Fatalf("failure line %d (%q) owned by %q, want task-a", i, plain, lineAgents[i])
			}
		}
	}
	if owner := lineAgents[len(lineAgents)-1]; owner != "task-b" {
		t.Fatalf("the line after a multi-line failure is owned by %q, want task-b", owner)
	}

	// Painted, the whole reason sits at the depth of the task's other detail
	// rows — including the fragments a long sentence wraps onto.
	var out strings.Builder
	r := NewRenderer(&out, &out)
	r.renderFanout(Frame{Kind: FrameFanout, Final: true, Summary: "Ran 2 tasks", Content: content})
	painted := strings.Split(stripANSI(out.String()), "\n")
	indentOf := func(line string) int { return len(line) - len(strings.TrimLeft(line, " ")) }
	// The tool-progress row is the surviving detail row to align with.
	want := -1
	for _, line := range painted {
		if strings.Contains(line, "read render.go") {
			want = indentOf(line)
		}
	}
	if want < 0 {
		t.Fatalf("the tool-progress row was not painted:\n%s", strings.Join(painted, "\n"))
	}
	seen := 0
	for i, line := range painted {
		if i == 0 || strings.TrimSpace(line) == "" || strings.Contains(line, "read render.go") {
			continue
		}
		if !strings.Contains(failure, strings.TrimSpace(line)) {
			continue
		}
		seen++
		if strings.Contains(line, "└") {
			t.Fatalf("a failure sentence was painted as a tree child: %q", line)
		}
		if got := indentOf(line); got != want {
			t.Fatalf("failure line %q indented %d columns, want %d", line, got, want)
		}
	}
	if seen < 3 {
		t.Fatalf("painted %d failure lines, want at least one per sentence:\n%s", seen, strings.Join(painted, "\n"))
	}
}

// Clicking one task row inside a fanout block opens that task's subagent view,
// not the block's first agent and not a fold toggle.
func TestClickingAFanoutTaskRowOpensThatTasksView(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true
	r.retainFrameLocked(fanoutFrameForTest())
	for _, agentID := range []string{"task-a", "task-b"} {
		r.ensurePerAgentVM(agentID).append(Frame{
			Kind: FrameAssistant, Content: "transcript of " + agentID, AgentID: agentID, Final: true,
		})
	}
	r.vpBodyHeight = 30
	r.vpHeight = 30
	r.vpLastRender = renderViewport(&r.vm, 100, 30, 0, DiffThemeDark)

	row := rowOfPrimaryText(t, r, "check the sandbox profile")
	if !r.ViewportClickToggle(0, row) {
		t.Fatal("clicking a fanout task row must be handled")
	}
	if got := r.ActiveView(); got != "task-b" {
		t.Fatalf("active view = %q, want the clicked task's subagent", got)
	}

	// A continuation row of the same task resolves to the same subagent, and a
	// task with no subagent yet resolves to none.
	r.setActiveViewLocked("")
	r.vpLastRender = renderViewport(&r.vm, 100, 30, 0, DiffThemeDark)
	errRow := rowOfPrimaryText(t, r, "sandbox denied the probe")
	if agentID, ok := r.vm.agentAtScreenRow(r.vpLastRender, errRow); !ok || agentID != "task-b" {
		t.Fatalf("error row -> (%q,%t), want task-b", agentID, ok)
	}
	toolRow := rowOfPrimaryText(t, r, "read_file approval.go")
	if agentID, ok := r.vm.agentAtScreenRow(r.vpLastRender, toolRow); !ok || agentID != "task-a" {
		t.Fatalf("tool row -> (%q,%t), want task-a", agentID, ok)
	}
	waitingRow := rowOfPrimaryText(t, r, "not started yet")
	if agentID, ok := r.vm.agentAtScreenRow(r.vpLastRender, waitingRow); ok {
		t.Fatalf("a task with no subagent yet resolved to %q", agentID)
	}
	if r.ViewportClickToggle(0, waitingRow) {
		t.Fatal("clicking an unstarted task must not open a view")
	}
}

// TestSubagentCardRowsAreTargetsOnlyOnTheirText extends the owner's 2026-11-26
// ruling to the rows that open a subagent's view — a lifecycle card's row and
// a fanout task row: the click must land on the row's text; the blank cells to
// its right open nothing. The frames are painted for real (a hand-made render
// is re-laid-out by the first paint at another width).
func TestSubagentCardRowsAreTargetsOnlyOnTheirText(t *testing.T) {
	paint := func(t *testing.T, frames ...Frame) *Renderer {
		t.Helper()
		r, _ := newPlanDrawerScreenWithOut(t, 100, 30)
		for _, f := range frames {
			r.retainFrameLocked(f)
		}
		r.mu.Lock()
		r.paintViewportLocked()
		r.mu.Unlock()
		return r
	}

	t.Run("a lifecycle card row", func(t *testing.T) {
		r := paint(t,
			Frame{Kind: FrameStatus, Title: "subagent plan-reviewer spawned", Content: "plan-reviewer", AgentID: "subagent-42", SubagentLifecycleCard: true, Final: true},
			Frame{Kind: FrameAssistant, Content: "Verdict: rework. internal/x.go:12 says otherwise.", AgentID: "subagent-42", Final: true},
			Frame{Kind: FrameStatus, Title: "subagent plan-reviewer ended", Content: "plan-reviewer ok", AgentID: "subagent-42", SubagentLifecycleCard: true, Final: true},
		)
		row := rowOfPrimaryText(t, r, "subagent plan-reviewer ended")
		end := rowTextEnd(r.vpPainted[row])
		clickCell(r, end, row)
		if changed := r.ViewportClickToggle(99, row); changed || r.ActiveView() != "" {
			t.Fatalf("a click right of the card's text opened view %q (changed=%v)", r.ActiveView(), changed)
		}
		clickCell(r, end-1, row)
		if got := r.ActiveView(); got != "subagent-42" {
			t.Fatalf("the last text cell opened %q, want subagent-42", got)
		}
	})

	t.Run("a fanout task row", func(t *testing.T) {
		r := paint(t, fanoutFrameForTest())
		for _, agentID := range []string{"task-a", "task-b"} {
			r.ensurePerAgentVM(agentID).append(Frame{Kind: FrameAssistant, Content: "transcript of " + agentID, AgentID: agentID, Final: true})
		}
		row := rowOfPrimaryText(t, r, "check the sandbox profile")
		end := rowTextEnd(r.vpPainted[row])
		clickCell(r, end, row)
		if changed := r.ViewportClickToggle(99, row); changed || r.ActiveView() != "" {
			t.Fatalf("a click right of the task row's text opened view %q (changed=%v)", r.ActiveView(), changed)
		}
		clickCell(r, end-1, row)
		if got := r.ActiveView(); got != "task-b" {
			t.Fatalf("the last text cell opened %q, want task-b", got)
		}
	})

	t.Run("the agent's own view keeps row-wide targets", func(t *testing.T) {
		// The frames a subagent produces carry its AgentID, so every row of its
		// long cards answers agentAtScreenRow — yet a click there opens nothing:
		// openAgentViewAtRowLocked refuses the view the user is already in. Such
		// a row is not a text-only target; it keeps the row-wide target and the
		// any-row fold a long thinking or compact card has, which is what its
		// own view showed before the deliverables rows were narrowed.
		r, _ := newPlanDrawerScreenWithOut(t, 80, 20)
		body := strings.Repeat("reasoning step\n", 12)
		r.retainFrameLocked(Frame{Kind: FrameThinking, Title: "thinking", Content: body, AgentID: "subagent-42", Final: true})
		r.retainFrameLocked(Frame{Kind: FrameMemoryCompact, Title: "compacted", Content: body, AgentID: "subagent-42", Final: true})
		r.setActiveViewLocked("subagent-42")
		r.mu.Lock()
		r.paintViewportLocked()
		r.mu.Unlock()

		row := rowOfPrimaryText(t, r, "click to expand")
		if end, ok := r.vpLastRender.textOnlyTarget(row, r.activeView, r.activeVMLocked()); ok {
			t.Fatalf("row %d of the view's own card reports a text-only target (end=%d); its rows stay row-wide", row, end)
		}
		r.HandleMouse(inputEvent{kind: inputEventMouseMove, mouseCol: 70, mouseRow: row, at: time.Now()})
		if cells := len(rowCellBackgrounds(r.vpPainted[row])); cells != 80 {
			t.Fatalf("hovering beside the card's text highlighted %d cells, want the whole 80-cell row", cells)
		}
		before := stripANSI(strings.Join(r.vpPainted, "\n"))
		clickCell(r, 70, row)
		if after := stripANSI(strings.Join(r.vpPainted, "\n")); after == before {
			t.Fatalf("a click on the card's blank cells did not fold it:\n%s", before)
		}
	})
}

// The roster cursor names the agent whose transcript is on screen, however the
// user got there. Opening a subagent by clicking its card in the conversation
// is one of those ways, and the roster used to keep its own selection — written
// only by Up/Down — so the arrow stayed on the primary row while the screen
// showed the subagent. The > shows only while the roster holds the keyboard,
// so the cursor is read with the roster focused; without the focus the roster
// marks no row, the caret in the composer being where the keyboard is.
func TestRosterCursorFollowsTheViewOpenedByClickingACard(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.SetComposerFooter(ComposerFooter{Model: "m", Directory: "d"})
	r.retainFrameLocked(fanoutFrameForTest())
	for _, agentID := range []string{"task-a", "task-b"} {
		r.ensurePerAgentVM(agentID).append(Frame{
			Kind: FrameAssistant, Content: "transcript of " + agentID, AgentID: agentID, Final: true,
		})
	}
	r.vpBodyHeight = 30
	r.vpHeight = 30
	r.vpLastRender = renderViewport(&r.vm, 100, 30, 0, DiffThemeDark)
	roster := AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "main", Kind: "primary", Label: "main", Status: "running"},
		{ID: "task-a", Kind: "subagent", Label: "explore", Status: "running", Title: "map the approval flow"},
		{ID: "task-b", Kind: "subagent", Label: "explore", Status: "running", Title: "check the sandbox profile"},
	}}
	rosterBlock := func(focused bool) composerBlock {
		r.composerState = ComposerRenderState{Text: "", Cursor: ptrInt(0), AgentRoster: roster, RosterFocused: focused}
		return r.buildComposerBlock(r.composerState, 100)
	}
	rosterLines := func() string {
		return stripANSI(strings.Join(rosterBlock(true).lines, "\n"))
	}

	// The keyboard is in the composer: the composer shows its caret and the
	// roster no >. With it on the roster the roster shows the > and the
	// composer no caret.
	free := rosterBlock(false)
	if strings.Contains(stripANSI(strings.Join(free.lines, "\n")), ">") || free.cursorRow < 0 {
		t.Fatalf("with the keyboard in the composer: caret row %d, roster:\n%s", free.cursorRow, stripANSI(strings.Join(free.lines, "\n")))
	}
	if held := rosterBlock(true); held.cursorRow >= 0 || !strings.Contains(stripANSI(strings.Join(held.lines, "\n")), ">") {
		t.Fatalf("with the keyboard on the roster: caret row %d, roster:\n%s", held.cursorRow, stripANSI(strings.Join(held.lines, "\n")))
	}

	// The conversation is on screen: the cursor is on the primary row.
	painted := rosterLines()
	if !strings.Contains(painted, "> main") {
		t.Fatalf("the primary row must carry the cursor while the conversation is shown:\n%s", painted)
	}

	// Opening a subagent from its card moves the cursor with the view, with no
	// roster navigation in between.
	if !r.ViewportClickToggle(0, rowOfPrimaryText(t, r, "check the sandbox profile")) {
		t.Fatal("clicking a fanout task row must be handled")
	}
	if got := r.ActiveView(); got != "task-b" {
		t.Fatalf("active view = %q, want the clicked task's subagent", got)
	}
	painted = rosterLines()
	cursorRow := ""
	for _, line := range strings.Split(painted, "\n") {
		if strings.HasPrefix(line, ">") {
			cursorRow = line
		}
	}
	if !strings.Contains(cursorRow, "check the sandbox profile") {
		t.Fatalf("the cursor must follow the view onto the clicked subagent's row, got %q in:\n%s", cursorRow, painted)
	}
	// Exactly one row carries it.
	if got := strings.Count(painted, ">"); got != 1 {
		t.Fatalf("expected one cursor in the roster, got %d:\n%s", got, painted)
	}

	// Escaping back to the conversation returns it.
	r.SetActiveView("")
	painted = rosterLines()
	if !strings.Contains(painted, "> main") {
		t.Fatalf("returning to the conversation must bring the cursor back:\n%s", painted)
	}
}

// The roster's cursor must follow the view even while the roster holds
// keyboard focus: taking the keyboard onto the roster and then opening a
// subagent from its card — with no roster navigation in between — has to move
// the cursor onto that subagent's row, not leave it on the row focus landed
// on. This is the reported bug: after one Down and a card click, the arrow
// still pointed at main while the subagent's transcript was on screen.
func TestRosterCursorFollowsAClickedCardWhileTheRosterHasFocus(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.SetComposerFooter(ComposerFooter{Model: "m", Directory: "d"})
	r.retainFrameLocked(fanoutFrameForTest())
	for _, agentID := range []string{"task-a", "task-b"} {
		r.ensurePerAgentVM(agentID).append(Frame{
			Kind: FrameAssistant, Content: "transcript of " + agentID, AgentID: agentID, Final: true,
		})
	}
	r.vpBodyHeight = 30
	r.vpHeight = 30
	r.vpLastRender = renderViewport(&r.vm, 100, 30, 0, DiffThemeDark)
	roster := AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "main", Kind: "primary", Label: "main", Status: "running"},
		{ID: "task-a", Kind: "subagent", Label: "explore", Status: "running", Title: "map the approval flow"},
		{ID: "task-b", Kind: "subagent", Label: "explore", Status: "running", Title: "check the sandbox profile"},
	}}
	// One Down takes the keyboard onto the roster; the cursor lands where the
	// view already is, on the primary row.
	st := &streamState{agentRoster: roster}
	rosterLines := func() string {
		r.composerState = ComposerRenderState{Text: "", Cursor: ptrInt(0), AgentRoster: roster, RosterFocused: true}
		block := r.buildComposerBlock(r.composerState, 100)
		return stripANSI(strings.Join(block.lines, "\n"))
	}
	st.handleOverlayNav(hotkeyOverlayDown, r)
	if !st.agentRosterFocused {
		t.Fatal("Down must move keyboard focus onto the roster")
	}
	painted := rosterLines()
	if !strings.Contains(painted, "> main") {
		t.Fatalf("focus must land on the primary row while the conversation is shown:\n%s", painted)
	}

	// Opening a subagent from its card moves the cursor with the view even
	// though the roster keeps focus.
	if !r.ViewportClickToggle(0, rowOfPrimaryText(t, r, "check the sandbox profile")) {
		t.Fatal("clicking a fanout task row must be handled")
	}
	if got := r.ActiveView(); got != "task-b" {
		t.Fatalf("active view = %q, want the clicked task's subagent", got)
	}
	painted = rosterLines()
	cursorRow := ""
	for _, line := range strings.Split(painted, "\n") {
		if strings.HasPrefix(line, ">") {
			cursorRow = line
		}
	}
	if !strings.Contains(cursorRow, "check the sandbox profile") {
		t.Fatalf("the cursor must follow the view onto the clicked subagent's row, got %q in:\n%s", cursorRow, painted)
	}
	// Exactly one row carries it.
	if got := strings.Count(painted, ">"); got != 1 {
		t.Fatalf("expected one cursor in the roster, got %d:\n%s", got, painted)
	}
}

// A wrapped task line must attribute every one of its visual rows to the same
// subagent: the map is built from the render, so wrapping cannot shift it.
func TestFanoutRowMappingSurvivesWrapping(t *testing.T) {
	long := strings.Repeat("investigate the approval overlay wiring ", 6)
	frame := (&Reducer{}).emitFanoutFrame(&fanoutState{
		StepID: "fanout-2", Running: false,
		Tasks: []FanoutTaskState{
			{Title: long, AgentID: "task-long", Status: "done"},
			{Title: "short one", AgentID: "task-short", Status: "done"},
		},
	})
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true
	r.retainFrameLocked(frame)
	r.vpBodyHeight = 40
	r.vpHeight = 40
	r.vpLastRender = renderViewport(&r.vm, 60, 40, 0, DiffThemeDark)

	wrapped := 0
	for row := range r.vpLastRender.lines {
		agentID, ok := r.vm.agentAtScreenRow(r.vpLastRender, row)
		if !ok {
			continue
		}
		plain := stripANSI(r.vpLastRender.lines[row])
		if strings.Contains(plain, "short one") {
			if agentID != "task-short" {
				t.Fatalf("short row owned by %q", agentID)
			}
			continue
		}
		if agentID != "task-long" {
			t.Fatalf("row %d (%q) owned by %q, want task-long", row, plain, agentID)
		}
		wrapped++
	}
	if wrapped < 2 {
		t.Fatalf("expected the long title to wrap onto several attributed rows, got %d", wrapped)
	}
}

// A subagent's view has to open with the instruction it was given, or it starts
// mid-conversation: answers to a question the reader cannot see.
func TestSubagentSpawnEmitsTheDispatchPromptForItsView(t *testing.T) {
	r := &Reducer{}
	ev := r.Reduce(SubagentSpawnedMsg{
		AgentID: "subagent-7", AgentType: "plan-reviewer", TaskID: "subagent-7",
		Task: "Review the plan below before the user approves it.", Timestamp: time.Now(),
	})

	if len(ev.Frames) != 2 {
		t.Fatalf("frames=%d, want the prompt plus the card: %#v", len(ev.Frames), ev.Frames)
	}
	prompt := ev.Frames[0]
	if prompt.Kind != FrameUser || prompt.AgentID != "subagent-7" {
		t.Fatalf("prompt frame = %#v", prompt)
	}
	if prompt.Content != "Review the plan below before the user approves it." {
		t.Fatalf("prompt content = %q", prompt.Content)
	}
	card := ev.Frames[1]
	if card.Kind != FrameFanout || card.AgentID != "" {
		t.Fatalf("card = %#v", card)
	}
	if got := card.FanoutLineAgents[0]; got != "subagent-7" {
		t.Fatalf("card row opens %q's view, want subagent-7", got)
	}
}

func TestSubagentSpawnWithoutAPromptEmitsOnlyTheCard(t *testing.T) {
	r := &Reducer{}
	ev := r.Reduce(SubagentSpawnedMsg{AgentID: "subagent-7", AgentType: "explore", TaskID: "subagent-7"})
	if len(ev.Frames) != 1 || ev.Frames[0].Kind != FrameFanout {
		t.Fatalf("frames = %#v, want just the card", ev.Frames)
	}
}

// One dispatch can be announced twice (the direct notification and the run-step
// mirror); a continued subagent gets a genuinely new instruction. The first must
// not repeat in the view, the second must appear.
func TestSubagentPromptRepeatsOnlyForANewInstruction(t *testing.T) {
	r := &Reducer{}
	spawn := SubagentSpawnedMsg{
		AgentID: "subagent-7", AgentType: "explore", TaskID: "subagent-7", Task: "find the callers",
	}
	first := r.Reduce(spawn)
	if len(first.Frames) != 2 {
		t.Fatalf("first spawn frames = %#v", first.Frames)
	}
	repeat := r.Reduce(spawn)
	for _, f := range repeat.Frames {
		if f.Kind == FrameUser {
			t.Fatalf("the same instruction was shown twice: %#v", f)
		}
	}
	spawn.Task = "now check the tests"
	followUp := r.Reduce(spawn)
	found := false
	for _, f := range followUp.Frames {
		if f.Kind == FrameUser && f.Content == "now check the tests" {
			found = true
		}
	}
	if !found {
		t.Fatalf("a continued subagent's new instruction must be shown: %#v", followUp.Frames)
	}
}

// The prompt belongs to the subagent's transcript, not to the conversation.
func TestSubagentPromptOpensTheAgentViewAndStaysOutOfTheConversation(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	reducer := &Reducer{}
	ev := reducer.Reduce(SubagentSpawnedMsg{
		AgentID: "subagent-7", AgentType: "plan-reviewer", TaskID: "subagent-7",
		Task: "Review the plan: 1. Ship it.",
	})
	for _, f := range ev.Frames {
		r.retainFrameLocked(f)
	}
	r.retainFrameLocked(Frame{
		Kind: FrameAssistant, Content: "Verdict: rework.", AgentID: "subagent-7", Final: true,
	})

	vm := r.perAgentVM["subagent-7"]
	if vm == nil || len(vm.blocks) == 0 {
		t.Fatal("subagent view was never created")
	}
	first := vm.blocks[0].frame
	if first.Kind != FrameUser || !strings.Contains(first.Content, "Ship it.") {
		t.Fatalf("first message in the subagent view = %#v, want the dispatch prompt", first)
	}
	if len(vm.blocks) < 2 || vm.blocks[1].frame.Kind != FrameAssistant {
		t.Fatalf("subagent view blocks = %#v, want the prompt then its answer", vm.blocks)
	}
	for _, b := range r.vm.blocks {
		if b.frame.Kind == FrameUser {
			t.Fatalf("the subagent's prompt leaked into the conversation: %#v", b.frame)
		}
	}
}

// A subagent's closing answer is the one the user opens its view to read, and
// it is the one with nothing after it to flush the surface's text buffer: no
// further tool call, only the end of the run. It must still be retained in the
// subagent's own transcript, never in the conversation the dispatching agent
// is having with the user.
func TestSubagentClosingAnswerStaysInItsOwnView(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	const rosterKey = "task-explore-1"
	reducer := &Reducer{}
	retain := func(frames []Frame) {
		for _, f := range frames {
			r.retainFrameLocked(f)
		}
	}

	retain(reducer.Reduce(RunStartedMsg{RunID: "run-1"}).Frames)
	retain(reducer.Reduce(SubagentSpawnedMsg{
		AgentID: rosterKey, AgentType: "explore", TaskID: rosterKey, Task: "find the callers",
	}).Frames)
	// The subagent works, then speaks its conclusion: streamed deltas tagged
	// with its roster key, with no tool call behind them.
	retain(reducer.Reduce(NewMessageMsg{Msg: Message{
		Kind: MsgKindTool, StepID: "step-1", ToolName: "grep", AgentID: rosterKey,
		ToolPhase: event.RunEventToolCompleted,
	}}).Frames)
	for _, chunk := range []string{"Three callers, ", "all in pkg/run."} {
		retain(reducer.Reduce(NewMessageMsg{Msg: Message{
			Kind: MsgKindAssistant, Content: chunk, AgentID: rosterKey,
		}}).Frames)
	}
	retain(reducer.Reduce(SubagentEndedMsg{
		AgentID: rosterKey, AgentType: "explore", TaskID: rosterKey, Status: "ok",
	}).Frames)
	// The dispatching agent then answers the user itself.
	retain(reducer.Reduce(NewMessageMsg{Msg: Message{
		Kind: MsgKindAssistant, Content: "I checked with a subagent.",
	}}).Frames)
	retain(reducer.Reduce(RunEndedMsg{RunID: "run-1"}).Frames)

	vm := r.perAgentVM[rosterKey]
	if vm == nil {
		t.Fatalf("subagent view was never created: %v", r.perAgentVM)
	}
	answer := ""
	for _, b := range vm.blocks {
		if b.frame.Kind == FrameAssistant {
			answer += b.frame.Content
		}
	}
	if answer != "Three callers, all in pkg/run." {
		t.Fatalf("subagent view assistant text = %q, want the closing answer", answer)
	}
	for _, b := range r.vm.blocks {
		if b.frame.Kind == FrameAssistant && strings.Contains(b.frame.Content, "Three callers") {
			t.Fatalf("the subagent's closing answer leaked into the conversation: %#v", b.frame)
		}
	}
	// The primary agent's own answer still belongs to the conversation.
	primary := false
	for _, b := range r.vm.blocks {
		if b.frame.Kind == FrameAssistant && b.frame.Content == "I checked with a subagent." {
			primary = true
		}
	}
	if !primary {
		t.Fatalf("the dispatching agent's own answer must stay in the conversation: %#v", r.vm.blocks)
	}
}

// The fanout path replaces the lifecycle card with the aggregate block; the
// prompt still has to reach the subagent's own view.
func TestFanoutSpawnStillEmitsTheDispatchPrompt(t *testing.T) {
	r := &Reducer{}
	r.fanoutStates = map[string]*fanoutState{
		"fanout-1": {
			StepID: "fanout-1", Verb: "run", Running: true,
			Tasks: []FanoutTaskState{{Title: "map the flow", Status: "waiting"}},
		},
	}
	ev := r.Reduce(SubagentSpawnedMsg{
		AgentID: "task-a", AgentType: "explore", TaskID: "task-a", Task: "map the approval flow",
		ParentToolCallID: "fanout-1", TaskIndex: 0,
	})

	sawPrompt, sawFanout := false, false
	for _, f := range ev.Frames {
		switch f.Kind {
		case FrameUser:
			if f.AgentID == "task-a" && f.Content == "map the approval flow" {
				sawPrompt = true
			}
		case FrameFanout:
			sawFanout = true
		}
	}
	if !sawPrompt {
		t.Fatalf("fanout spawn dropped the dispatch prompt: %#v", ev.Frames)
	}
	if !sawFanout {
		t.Fatalf("fanout spawn must still refresh its block: %#v", ev.Frames)
	}
}

// One dispatch is announced twice — directly by the runner and again through
// the run-step mirror — and each announcement used to append its own card, so
// every subagent showed up twice in the transcript.
// One dispatch is announced twice — directly by the runner and again through
// the run-step mirror. Both announcements must land on the SAME card (one
// StepID, replaced in place), never two blocks, and the dispatch prompt still
// reaches the subagent's own view exactly once.
func TestSubagentLifecycleCardIsEmittedOncePerEvent(t *testing.T) {
	r := &Reducer{}
	cardOf := func(ev EventResult) (Frame, bool) {
		var out Frame
		for _, f := range ev.Frames {
			if f.Kind == FrameFanout {
				out = f
			}
		}
		return out, out.Kind == FrameFanout
	}

	// Mirror path carries no task text; the direct path carries it. Same agent.
	spawnA := r.Reduce(SubagentSpawnedMsg{AgentID: "task-1", AgentType: "explore", TaskID: "task-1"})
	spawnB := r.Reduce(SubagentSpawnedMsg{
		AgentID: "task-1", AgentType: "explore", TaskID: "task-1", Task: "find callers",
	})
	cardA, okA := cardOf(spawnA)
	cardB, okB := cardOf(spawnB)
	if !okA || !okB || cardA.StepID != cardB.StepID {
		t.Fatalf("the two announcements must be one card: %#v vs %#v", cardA, cardB)
	}
	// The prompt still reaches the subagent's view even though the card was
	// already open for the second announcement.
	sawPrompt := false
	for _, f := range spawnB.Frames {
		if f.Kind == FrameUser && f.AgentID == "task-1" {
			sawPrompt = true
		}
	}
	if !sawPrompt {
		t.Fatalf("the dispatch prompt must survive card dedup: %#v", spawnB.Frames)
	}

	endA := r.Reduce(SubagentEndedMsg{AgentID: "task-1", AgentType: "explore", TaskID: "task-1", Status: "ok"})
	endB := r.Reduce(SubagentEndedMsg{AgentID: "task-1", AgentType: "explore", TaskID: "task-1", Status: "ok"})
	endCard, okEnd := cardOf(endA)
	if !okEnd || endCard.StepID != cardA.StepID {
		t.Fatalf("the end must close the card it opened: %#v vs %#v", endCard, cardA)
	}
	repeatCard, okRepeat := cardOf(endB)
	if !okRepeat || repeatCard.StepID != cardA.StepID {
		t.Fatalf("a re-delivered end must close the same card: %#v", endB.Frames)
	}

	// A continued subagent runs again: that is a new event, not a repeat.
	again := r.Reduce(SubagentSpawnedMsg{AgentID: "task-1", AgentType: "explore", TaskID: "task-1"})
	againCard, okAgain := cardOf(again)
	if !okAgain || againCard.StepID != cardA.StepID {
		t.Fatalf("re-dispatch cards = %#v, want the agent's card again", again.Frames)
	}
}

// An end whose spawn was never seen still has to close the block, or a subagent
// announced only by the mirror would leave a card open forever.
func TestSubagentEndWithoutASpawnStillEmitsItsCard(t *testing.T) {
	r := &Reducer{}
	ev := r.Reduce(SubagentEndedMsg{AgentID: "task-9", AgentType: "explore", TaskID: "task-9", Status: "ok"})
	for _, f := range ev.Frames {
		if f.Kind == FrameFanout && f.Summary == "Ran 1 explore task" {
			return
		}
	}
	t.Fatalf("expected an ended card, got %#v", ev.Frames)
}

func TestSanitizeTerminalInputText(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"complete SGR mouse", "hello\x1b[<35;48;27Mworld", "helloworld"},
		{"orphan SGR mouse with bracket", "hello[<35;48;27Mworld", "helloworld"},
		{"orphan SGR mouse without bracket", "hello<35;48;27Mworld", "helloworld"},
		{"generic CSI", "hello\x1b[2Kworld", "helloworld"},
		{"OSC", "hello\x1b]0;title\x07world", "helloworld"},
		{"C0 controls", "a\x00b\x07c\td\ne", "abc\td\ne"},
		{"CRLF and CR normalized to newline", "line1\r\nline2\rline3", "line1\nline2\nline3"},
		{"Unicode preserved", "中文\tline\n🙂", "中文\tline\n🙂"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sanitizeTerminalInputText(tc.input); got != tc.want {
				t.Fatalf("sanitizeTerminalInputText(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestSanitizeTerminalDraftAdjustsCursor(t *testing.T) {
	input := "ab[<35;48;27M中文"
	got, cursor := sanitizeTerminalDraft(input, len([]rune(input)))
	if got != "ab中文" {
		t.Fatalf("sanitized draft = %q, want %q", got, "ab中文")
	}
	if cursor != len([]rune(got)) {
		t.Fatalf("cursor = %d, want %d", cursor, len([]rune(got)))
	}
}

func TestMouseTrackingEnablesAllMotionForHover(t *testing.T) {
	// Hover highlighting needs no-button motion, so all-motion tracking is on.
	if !strings.Contains(enableMouseSeq, "?1003h") {
		t.Fatalf("enableMouseSeq must enable all-motion tracking for hover: %q", enableMouseSeq)
	}
	// 1003 supersedes 1002's event set; leaving 1002 on as well only produces
	// duplicate reports on terminals that keep both modes.
	if strings.Contains(enableMouseSeq, "?1002h") {
		t.Fatalf("enableMouseSeq must not also enable ?1002h: %q", enableMouseSeq)
	}
	if !strings.Contains(enableMouseSeq, "?1006h") {
		t.Fatalf("enableMouseSeq = %q, missing %q", enableMouseSeq, "?1006h")
	}
	for _, seq := range []string{"?1002l", "?1003l", "?1006l"} {
		if !strings.Contains(disableMouseSeq, seq) {
			t.Fatalf("disableMouseSeq = %q, missing %q", disableMouseSeq, seq)
		}
	}
}

func TestFocusReportingSequencesUseTerminalFocusProtocol(t *testing.T) {
	if enableFocusReportingSeq != "\x1b[?1004h" {
		t.Fatalf("enableFocusReportingSeq = %q", enableFocusReportingSeq)
	}
	if disableFocusReportingSeq != "\x1b[?1004l" {
		t.Fatalf("disableFocusReportingSeq = %q", disableFocusReportingSeq)
	}
}

func TestMouseEventFromSGRDecodesNoButtonMotionAsHover(t *testing.T) {
	got, ok := mouseEventFromSGR(sgrMouseEvent{button: 35, press: true, col: 7, row: 3})
	if !ok || got.kind != inputEventMouseMove {
		t.Fatalf("Cb=35 = (%#v, %v), want a hover move at (7,3)", got, ok)
	}
	if got.mouseCol != 7 || got.mouseRow != 3 {
		t.Fatalf("hover move at (%d,%d), want (7,3)", got.mouseCol, got.mouseRow)
	}
	if got, ok := mouseEventFromSGR(sgrMouseEvent{button: 32, press: true, col: 4, row: 2}); !ok || got.kind != inputEventMouseDrag {
		t.Fatalf("left drag = (%#v, %v), want mouse drag", got, ok)
	}
}

func TestStreamStateAppendPasteSanitizesTerminalControls(t *testing.T) {
	var state streamState
	state.appendPaste("hello\x1b[<35;48;27M[<35;48;27Mworld")
	if state.composer.DraftText != "helloworld" {
		t.Fatalf("draft = %q, want %q", state.composer.DraftText, "helloworld")
	}
	if state.composer.Cursor != len([]rune("helloworld")) {
		t.Fatalf("cursor = %d, want %d", state.composer.Cursor, len([]rune("helloworld")))
	}
}

func TestSanitizeTerminalTitleText(t *testing.T) {
	in := "hello\x1b]0;evil\x07world\nnext\rline\x7f"
	got := sanitizeTerminalTitleText(in)
	if strings.ContainsAny(got, "\x1b\x07\n\r\x7f") {
		t.Fatalf("sanitized title still contains control bytes: %q", got)
	}
	if got == "" {
		t.Fatalf("sanitized title must keep printable text")
	}
}

func TestTerminalTitleAnimatorAnimateAndSettle(t *testing.T) {
	buf := &lockedBuffer{}
	a := newTerminalTitleAnimator(buf)
	a.Animate("优化 Forebrain Harness agent 的记忆机制")
	first := buf.String()
	if !strings.Contains(first, "\x1b]0;") || !strings.Contains(first, "优化 Forebrain Harness agent 的记忆机制\x07") {
		t.Fatalf("expected immediate animated frame, got %q", first)
	}
	// The animated frame must lead with the Braille spinner glyph, not the
	// half-moon set other agents use in their titles.
	if !strings.Contains(first, spinnerGlyphs[0]+" 优化") {
		t.Fatalf("expected braille spinner glyph in frame, got %q", first)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && strings.Count(buf.String(), "\x1b]0;") < 3 {
		time.Sleep(20 * time.Millisecond)
	}
	if strings.Count(buf.String(), "\x1b]0;") < 3 {
		t.Fatalf("expected animated frames on tick, got %q", buf.String())
	}

	a.Settle("优化 Forebrain Harness agent 的记忆机制")
	out := buf.String()
	if !strings.HasSuffix(out, "\x1b]0;优化 Forebrain Harness agent 的记忆机制\x07") {
		t.Fatalf("expected static title last, got %q", out)
	}
	settled := strings.Count(buf.String(), "\x1b]0;")
	time.Sleep(3 * terminalTitleTick)
	if got := strings.Count(buf.String(), "\x1b]0;"); got != settled {
		t.Fatalf("animation kept writing after Settle: %d -> %d", settled, got)
	}
}

func TestTerminalTitleSettleEmptyFallsBackToAppName(t *testing.T) {
	buf := &lockedBuffer{}
	a := newTerminalTitleAnimator(buf)
	a.Settle("")
	if !strings.HasSuffix(buf.String(), "\x1b]0;forebrain\x07") {
		t.Fatalf("expected fallback app title, got %q", buf.String())
	}
}

func TestTerminalTitleClear(t *testing.T) {
	buf := &lockedBuffer{}
	a := newTerminalTitleAnimator(buf)
	a.Animate("working")
	a.Clear()
	if !strings.HasSuffix(buf.String(), "\x1b]0;\x07") {
		t.Fatalf("expected empty title on clear, got %q", buf.String())
	}
}

func TestSessionTitleForTurnFallback(t *testing.T) {
	got := sessionTitleForTurn(context.Background(), nil, "cli-x", "优化 Forebrain Harness agent 的记忆机制\nsecond line")
	if got != "优化 Forebrain Harness agent 的记忆机制" {
		t.Fatalf("expected provisional first-line title, got %q", got)
	}
}

func TestResolveDiffTheme_EnvLight(t *testing.T) {
	t.Setenv("FOREBRAIN_THEME", "light")
	if got := ResolveDiffTheme(); got != DiffThemeLight {
		t.Fatalf("want DiffThemeLight, got %v", got)
	}
}

func TestResolveDiffTheme_EnvDark(t *testing.T) {
	t.Setenv("FOREBRAIN_THEME", "dark")
	if got := ResolveDiffTheme(); got != DiffThemeDark {
		t.Fatalf("want DiffThemeDark, got %v", got)
	}
}

func TestResolveDiffTheme_NoColor(t *testing.T) {
	t.Setenv("FOREBRAIN_THEME", "")
	t.Setenv("NO_COLOR", "1")
	defer os.Unsetenv("NO_COLOR")
	// With NO_COLOR active, ResolveDiffTheme must return Unknown (no probe).
	if got := ResolveDiffTheme(); got != DiffThemeUnknown {
		t.Fatalf("NO_COLOR: want DiffThemeUnknown, got %v", got)
	}
}

func TestResolveDiffTheme_DumbTerminalShortCircuit(t *testing.T) {
	t.Setenv("FOREBRAIN_THEME", "")

	tests := []struct {
		term string
	}{
		{"dumb"},
		{"screen"},
		{"screen-256color"},
		{"tmux"},
		{"tmux-256color"},
	}

	for _, tt := range tests {
		t.Run(tt.term, func(t *testing.T) {
			t.Setenv("TERM", tt.term)
			got := ResolveDiffTheme()
			if got != DiffThemeUnknown {
				t.Errorf("TERM=%s should return DiffThemeUnknown, got %v", tt.term, got)
			}
		})
	}
}

func TestParseOSC11Response(t *testing.T) {
	tests := []struct {
		name     string
		response string
		wantDark bool
		wantOk   bool
	}{
		{
			name:     "dark background 16-bit",
			response: "\x1b]11;rgb:1111/1111/1111\x1b\\",
			wantDark: true,
			wantOk:   true,
		},
		{
			name:     "light background 16-bit",
			response: "\x1b]11;rgb:ffff/ffff/ffff\x1b\\",
			wantDark: false,
			wantOk:   true,
		},
		{
			name:     "dark background 8-bit",
			response: "\x1b]11;rgb:20/20/20\x07",
			wantDark: true,
			wantOk:   true,
		},
		{
			name:     "light background 8-bit",
			response: "\x1b]11;rgb:ff/ff/ff\x07",
			wantDark: false,
			wantOk:   true,
		},
		{
			name:     "mid-gray (should be dark)",
			response: "\x1b]11;rgb:7f/7f/7f\x1b\\",
			wantDark: true,
			wantOk:   true,
		},
		{
			name:     "no rgb prefix",
			response: "\x1b]11;something\x1b\\",
			wantDark: false,
			wantOk:   false,
		},
		{
			name:     "malformed rgb",
			response: "\x1b]11;rgb:ff/ff\x1b\\",
			wantDark: false,
			wantOk:   false,
		},
		{
			name:     "invalid hex",
			response: "\x1b]11;rgb:gg/hh/ii\x1b\\",
			wantDark: false,
			wantOk:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotDark, gotOk := parseOSC11Response(tt.response)
			if gotOk != tt.wantOk {
				t.Errorf("parseOSC11Response() ok = %v, want %v", gotOk, tt.wantOk)
			}
			if gotOk && gotDark != tt.wantDark {
				t.Errorf("parseOSC11Response() dark = %v, want %v", gotDark, tt.wantDark)
			}
		})
	}
}

func TestProbeDarkBackgroundBounded_Timeout(t *testing.T) {
	// This test verifies the timeout mechanism works
	// In a non-terminal environment (CI), the probe should timeout quickly
	start := time.Now()
	isDark, ok := probeDarkBackgroundBounded(50 * time.Millisecond)
	elapsed := time.Since(start)

	// Should return false, false (no terminal or timeout)
	if ok {
		t.Errorf("probeDarkBackgroundBounded() in non-terminal should return ok=false, got ok=true, isDark=%v", isDark)
	}

	// Should complete within reasonable time (not hang for 5s like termenv would)
	if elapsed > 500*time.Millisecond {
		t.Errorf("probeDarkBackgroundBounded() took %v, expected < 500ms", elapsed)
	}
}

// A terminal query must never leave a read in flight. The probe used to hand
// its read to a goroutine and walk away at the timeout; a Read() blocked on a
// tty cannot be cancelled, so that goroutine stayed live for the rest of the
// session and ate the next thing the user typed.
func TestReadOSC11ResponseStopsReadingWhenItGivesUp(t *testing.T) {
	if !canGateTerminalReads {
		t.Skip("terminal reads cannot be gated on readiness on this platform")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	if dark, ok := readOSC11Response(r, 50*time.Millisecond); ok {
		t.Fatalf("silent terminal reported an answer (dark=%v)", dark)
	}

	// Whatever arrives after the probe gave up belongs to the input pipeline.
	const typed = "read it"
	if _, err := w.Write([]byte(typed)); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, err := readAllAvailableForTest(r, len(typed))
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if got != typed {
		t.Fatalf("input typed after the probe gave up arrived as %q, want %q", got, typed)
	}
}

// A silent terminal costs at most the one byte that proved it silent: the rest
// of a type-ahead burst has to stay in the stream, because there is no way to
// put a byte back into a tty.
func TestReadOSC11ResponseLeavesTypeAheadBehind(t *testing.T) {
	if !canGateTerminalReads {
		t.Skip("terminal reads cannot be gated on readiness on this platform")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	if _, err := w.Write([]byte("read it")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if dark, ok := readOSC11Response(r, 200*time.Millisecond); ok {
		t.Fatalf("typed text was parsed as an answer (dark=%v)", dark)
	}
	got, err := readAllAvailableForTest(r, len("ead it"))
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if got != "ead it" {
		t.Fatalf("probe consumed %q of the typed text, want it to stop after the first byte", "read it"[:len("read it")-len(got)])
	}
}

func TestReadOSC11ResponseParsesAnAnswerSplitAcrossWrites(t *testing.T) {
	if !canGateTerminalReads {
		t.Skip("terminal reads cannot be gated on readiness on this platform")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	go func() {
		_, _ = w.Write([]byte("\x1b]11;rgb:1a1a"))
		time.Sleep(10 * time.Millisecond)
		_, _ = w.Write([]byte("/1a1a/1a1a\x1b\\"))
	}()

	dark, ok := readOSC11Response(r, time.Second)
	if !ok {
		t.Fatal("an answer delivered in two writes was not parsed")
	}
	if !dark {
		t.Fatal("rgb:1a1a/1a1a/1a1a is a dark background")
	}
}

// The answer has to be consumed to its terminator. Its colour triple parses
// while the last component is still arriving, and stopping there left the tail
// of the reply in the tty for the input pipeline to read as keystrokes: a
// composer that opened holding "a43".
func TestReadOSC11ResponseConsumesTheWholeAnswer(t *testing.T) {
	if !canGateTerminalReads {
		t.Skip("terminal reads cannot be gated on readiness on this platform")
	}
	for _, answer := range []string{
		"\x1b]11;rgb:1e1e/1e1e/2a43\x1b\\",
		"\x1b]11;rgb:20/20/20\x07",
	} {
		t.Run(strconv.Quote(answer), func(t *testing.T) {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatalf("os.Pipe: %v", err)
			}
			defer r.Close()
			defer w.Close()

			if _, err := w.Write([]byte(answer)); err != nil {
				t.Fatalf("write: %v", err)
			}
			dark, ok := readOSC11Response(r, time.Second)
			if !ok {
				t.Fatalf("answer %q was not parsed", answer)
			}
			if !dark {
				t.Fatalf("answer %q is a dark background", answer)
			}

			// Anything still in the stream is the tail of the answer, and the
			// input pipeline would show it as typed characters.
			leftover, err := readAllAvailableForTest(r, 1)
			if err != nil {
				t.Fatalf("read back: %v", err)
			}
			if leftover != "" {
				t.Fatalf("probe left %q of the answer in the stream", leftover)
			}
		})
	}
}

// Leaving lipgloss unpinned is not inert: the first AdaptiveColor render makes
// it ask termenv, which queries the terminal and then reads the terminal fd
// itself, discarding everything that is not the ESC it wants — keystrokes
// included. Every theme, DiffThemeUnknown included, has to pin a value.
func TestApplyDiffThemePinsLipglossForEveryTheme(t *testing.T) {
	restore := lipgloss.HasDarkBackground()
	t.Cleanup(func() { lipgloss.SetHasDarkBackground(restore) })

	for _, tc := range []struct {
		name  string
		theme DiffTheme
		want  bool
	}{
		{"dark", DiffThemeDark, true},
		{"light", DiffThemeLight, false},
		{"unknown", DiffThemeUnknown, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Start from the opposite value: a theme that pins nothing would
			// leave this one standing.
			lipgloss.SetHasDarkBackground(!tc.want)
			ApplyDiffTheme(tc.theme)
			if got := lipgloss.HasDarkBackground(); got != tc.want {
				t.Fatalf("ApplyDiffTheme(%v) left lipgloss at dark=%v, want %v", tc.theme, got, tc.want)
			}
		})
	}
}

// The one byte that proved the terminal silent is the user's. It cannot go back
// into the tty, so it has to reach the input pipeline instead of being dropped.
func TestReadOSC11ResponseHandsTypeAheadToTheInputPipeline(t *testing.T) {
	if !canGateTerminalReads {
		t.Skip("terminal reads cannot be gated on readiness on this platform")
	}
	t.Cleanup(func() { takePendingTerminalInput() })
	takePendingTerminalInput()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	if _, err := w.Write([]byte("hello")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, ok := readOSC11Response(r, 200*time.Millisecond); ok {
		t.Fatal("typed text was parsed as an answer")
	}

	carried := string(takePendingTerminalInput())
	rest, err := readAllAvailableForTest(r, len("ello"))
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if carried+rest != "hello" {
		t.Fatalf("the input pipeline would see %q, want the whole %q", carried+rest, "hello")
	}
}

// readAllAvailableForTest reads until want bytes have arrived or the pipe goes
// quiet, so a test can assert on what a probe did and did not consume.
func readAllAvailableForTest(r *os.File, want int) (string, error) {
	var got []byte
	buf := make([]byte, 64)
	for len(got) < want {
		readable, err := pollReadableInputFD(int(r.Fd()), 200)
		if err != nil {
			return string(got), err
		}
		if !readable {
			break
		}
		n, err := r.Read(buf)
		got = append(got, buf[:n]...)
		if err != nil {
			return string(got), err
		}
	}
	return string(got), nil
}

func TestFanoutHeaderIncludesExecutorDurationOnlyWhenFinal(t *testing.T) {
	var out strings.Builder
	r := NewRenderer(&out, &out)
	r.renderFanout(Frame{Kind: FrameFanout, Final: true, Summary: "Ran 2 tasks", Duration: 1250 * time.Millisecond})
	if got := stripANSI(out.String()); !strings.Contains(got, "Ran 2 tasks 1.2s") {
		t.Fatalf("final fanout header missing duration: %q", got)
	}

	out.Reset()
	r.renderFanout(Frame{Kind: FrameFanout, Final: false, Summary: "Running 2 tasks…", Duration: 1250 * time.Millisecond})
	if got := stripANSI(out.String()); strings.Contains(got, "1.2s") {
		t.Fatalf("running fanout header unexpectedly includes duration: %q", got)
	}
}

func TestCompletedToolFrameUsesSuppliedDurationWithoutStartEvent(t *testing.T) {
	var reducer Reducer
	frames := reducer.Reduce(NewMessageMsg{Msg: Message{
		Kind:      MsgKindTool,
		StepID:    "read-1",
		ToolName:  "read_file",
		ToolMeta:  tool.ToolMeta{ToolName: "read_file", Status: "completed"},
		ToolPhase: "tool_call_completed",
		Duration:  150 * time.Millisecond,
		Timestamp: time.Now(),
	}}).Frames
	if len(frames) != 1 {
		t.Fatalf("expected one frame, got %#v", frames)
	}
	if got := frames[0].Duration; got != 150*time.Millisecond {
		t.Fatalf("duration = %s, want 150ms", got)
	}
	if header := ToolDisplayHeader(frames[0], ""); !strings.Contains(header, "0.1s") {
		t.Fatalf("header = %q, want supplied duration", header)
	}
}

func TestSpecialToolHeadersIncludeExecutorDuration(t *testing.T) {
	for _, toolName := range []string{"enter_plan_mode", "exit_plan_mode", "user_interaction"} {
		header := ToolDisplayHeader(Frame{
			Kind:     FrameTool,
			Title:    toolName,
			Final:    true,
			Duration: 2 * time.Second,
			ToolMeta: tool.ToolMeta{ToolName: toolName, Status: "completed"},
		}, "")
		if !strings.Contains(header, "2.0s") {
			t.Fatalf("%s header missing duration: %q", toolName, header)
		}
	}
}

func TestToolDurationTerminalStatusRules(t *testing.T) {
	for _, tc := range []struct {
		status string
		want   bool
	}{
		{status: "completed", want: true},
		{status: "failed", want: true},
		{status: "running", want: false},
		{status: "awaiting approval", want: false},
		{status: "denied", want: false},
		{status: "canceled", want: false},
	} {
		header := ToolDisplayHeader(Frame{
			Kind:     FrameTool,
			Title:    "shell",
			Final:    tc.status != "running",
			Duration: 1200 * time.Millisecond,
			ToolMeta: tool.ToolMeta{ToolName: "shell", Status: tc.status},
		}, "")
		if got := strings.Contains(header, "1.2s"); got != tc.want {
			t.Fatalf("status=%q header=%q durationVisible=%v want %v", tc.status, header, got, tc.want)
		}
	}
}

func TestNotifyToolStepHooksUsesLocalNotificationHookWhenNoExternalHook(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		StepID:   "tool-1",
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "hello.go"},
		Output:   map[string]any{"preview_text": "1|package hello", "preview_kind": "file"},
		Duration: 150 * time.Millisecond,
	})

	require.Eventually(t, func() bool {
		select {
		case got := <-msgCh:
			return got.Kind == MsgKindTool &&
				got.ToolName == "read_file" &&
				got.Content != "" &&
				got.Summary == "ran read hello.go 1 line" &&
				got.ToolPhase == event.RunEventToolCompleted &&
				got.Duration == 150*time.Millisecond
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)

	turns, err := s.sessStore().ListRecentMessages(context.Background(), "sid", 8)
	require.NoError(t, err)
	require.Len(t, turns, 0)
}

// The main agent's own tool steps reach the UI straight from the step hook —
// they never pass the published-event funnel — so the reducer's tool-message
// entry is the only filter they meet. A gate parked on its approval must come
// through that entry and still draw nothing: no running card, no awaiting
// card, nothing for an abort to relabel.
func TestMainAgentExitGateStepsDrawNoCard(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 4)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     tool.StepKindToolStarted,
		StepID:   "call-exit",
		ToolName: "exit_plan_mode",
	})
	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:       tool.StepKindToolCompleted,
		StepID:     "call-exit",
		ToolName:   "exit_plan_mode",
		ActionID:   "act-1",
		ActionKind: "exit_plan_mode",
		Output:     map[string]any{"requires_action": true},
	})

	var msgs []Message
	require.Eventually(t, func() bool {
		for {
			select {
			case got := <-msgCh:
				msgs = append(msgs, got)
			default:
				return len(msgs) == 2
			}
		}
	}, time.Second, 10*time.Millisecond)

	var r Reducer
	for _, m := range msgs {
		if m.Kind != MsgKindTool || m.ToolName != "exit_plan_mode" {
			t.Fatalf("unexpected step message: %#v", m)
		}
		for _, f := range r.Reduce(NewMessageMsg{Msg: m}).Frames {
			if f.Kind == FrameTool {
				t.Fatalf("the gate's wait drew a card from status %q: %#v", m.ToolMeta.Status, f)
			}
		}
	}
}

func TestNotifyToolStepHooksForwardsShellOutputDelta(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-live", "tui", tool.StepEvent{
		Kind:     tool.StepKindToolOutputDelta,
		StepID:   "shell-live",
		ToolName: "shell",
		Input:    map[string]any{"command": "go test ./..."},
		Output:   map[string]any{"stream": "stdout", "chunk": "package one passed\n"},
	})

	select {
	case got := <-msgCh:
		require.Equal(t, MsgKindTool, got.Kind)
		require.Equal(t, "shell-live", got.StepID)
		require.Equal(t, "package one passed\n", got.Content)
		require.Equal(t, "running", got.ToolMeta.Status)
		require.Equal(t, "running go test ./...", got.Summary)
		require.Equal(t, event.RunEventToolOutputDelta, got.ToolPhase)
		require.True(t, got.ToolOutputDelta)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for shell output delta")
	}
}

func TestNotifyToolStepHooksShowsRequestPermissionsCard(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		StepID:   "tool-request-permissions-1",
		ToolName: "request_permissions",
		Input:    map[string]any{"reason": "inspect external files"},
		Output: map[string]any{
			"scope":           "session",
			"permissions":     map[string]any{"file_system": map[string]any{"entries": []map[string]any{{"path": map[string]any{"path": "/tmp/external"}, "access": "read"}}}},
			"approval_status": "auto_approved",
			"approval_reason": "matched allow rule `request_permissions` (user settings)",
		},
	})

	select {
	case got := <-msgCh:
		require.Equal(t, MsgKindTool, got.Kind)
		require.Equal(t, "request_permissions", got.ToolName)
		require.Contains(t, got.Content, "auto-approved without an approval prompt")
		require.Contains(t, got.Content, "matched allow rule")
		require.Contains(t, got.Summary, "auto-approved")
	case <-time.After(time.Second):
		t.Fatal("request_permissions must produce a tool card")
	}
}

func TestNotifyToolBatchSummaryLifecycleCarriesMetadataAndDuration(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	messages := make(chan Message, 2)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			messages <- m.Msg
		}
	})

	ctx := tool.WithRunID(context.Background(), "run-1")
	for _, evt := range []tool.StepEvent{
		{
			Kind:     tool.StepKindToolParallelStarted,
			StepID:   "batch-1",
			ToolName: "read_file",
			Output:   map[string]any{"summary": "Read 2 files"},
		},
		{
			Kind:     tool.StepKindToolParallelCompleted,
			StepID:   "batch-1",
			ToolName: "read_file",
			Output:   map[string]any{"summary": "Read 2 files"},
			Duration: 250 * time.Millisecond,
		},
	} {
		s.notifyToolStepHooks(ctx, "sid", "run-1", "tui", evt)
	}

	started := <-messages
	completed := <-messages
	require.Equal(t, "batch-1", started.StepID)
	require.Equal(t, "batch-1", completed.StepID)
	require.Equal(t, tool.StepKindToolParallelStarted, started.ToolPhase)
	require.Equal(t, tool.StepKindToolParallelCompleted, completed.ToolPhase)
	require.Equal(t, "running", started.ToolMeta.Status)
	require.Equal(t, "completed", completed.ToolMeta.Status)
	require.Equal(t, "run-1", completed.RunID)
	require.Equal(t, 250*time.Millisecond, completed.Duration)
}

func TestNotifyToolBatchSummaryPrecedesChildToolCards(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	messages := make(chan Message, 3)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			messages <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     tool.StepKindToolParallelStarted,
		StepID:   "batch-1",
		ToolName: "read_file",
		Output:   map[string]any{"summary": "Read 2 files"},
	})
	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     event.RunEventToolStarted,
		StepID:   "tool-1",
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "first.go"},
	})
	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		StepID:   "tool-1",
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "first.go"},
		Output:   map[string]any{"preview_text": "package first"},
	})

	got := make([]Message, 0, 3)
	for len(got) < 3 {
		select {
		case msg := <-messages:
			got = append(got, msg)
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for ordered tool messages, got %#v", got)
		}
	}
	require.Equal(t, []string{"batch-1", "tool-1", "tool-1"}, []string{got[0].StepID, got[1].StepID, got[2].StepID})
	require.Equal(t, "running read 2 files", got[0].Summary)
	require.Equal(t, "running", got[1].ToolMeta.Status)
	require.Equal(t, "completed", got[2].ToolMeta.Status)
}

func TestNotifyToolStepHooksCarriesSubagentIdentityIntoUIAndTranscript(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	ctx := tool.WithHookAgentID(tool.WithSubagentType(context.Background(), "verification"), "agent-7")
	s.notifyToolStepHooks(ctx, "sid", "run-1", "tui", tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		StepID:   "tool-1",
		ToolName: "shell",
		Input:    map[string]any{"command": "git diff"},
		Output:   map[string]any{"stdout_preview": "diff --git a/x b/x"},
	})

	require.Eventually(t, func() bool {
		select {
		case got := <-msgCh:
			return got.AgentID == "agent-7" &&
				got.ToolMeta.AgentID == "agent-7" &&
				got.ToolMeta.AgentType == "verification" &&
				got.ToolMeta.AgentKind == "typed"
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)

	turns, err := s.sessStore().ListRecentMessages(context.Background(), "sid", 8)
	require.NoError(t, err)
	require.Len(t, turns, 0)
}

func TestToolStepSummaryPrefersExplicitResultLinesOverPreviewInference(t *testing.T) {
	got := toolStepSummary(tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "hello.go"},
		Output: map[string]any{
			"preview_text": "1|package hello",
			"preview_kind": "file",
			"result_lines": 27,
		},
	})
	require.Equal(t, "ran read hello.go lines 1-27", got)
}

func TestNotifyToolStepHooksPropagatesStepID(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     event.RunEventToolStarted,
		StepID:   "call-123",
		ToolName: "shell",
		Input:    map[string]any{"command": "git status --porcelain=v1 -b"},
	})

	require.Eventually(t, func() bool {
		select {
		case got := <-msgCh:
			return got.Kind == MsgKindTool &&
				got.ToolName == "shell" &&
				got.StepID == "call-123" &&
				got.Summary == "running git status --porcelain=v1 -b"
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)
}

func TestNotifyToolStepHooksUsesBatchSummaryWithoutPersistingSyntheticTurn(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     tool.StepKindToolParallelStarted,
		ToolName: "read_file",
		Output: map[string]any{
			"summary": "Read server.go, load.go, status.go, open.go, config_reload.go",
		},
	})

	require.Eventually(t, func() bool {
		select {
		case got := <-msgCh:
			return got.Kind == MsgKindTool &&
				got.ToolName == "read_file" &&
				got.Content == "" &&
				got.Summary == "running read server.go, load.go, status.go, open.go, config_reload.go"
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)

	turns, err := s.sessStore().ListRecentMessages(context.Background(), "sid", 8)
	require.NoError(t, err)
	require.Empty(t, turns)
}

func TestNotifyToolStepHooksShowsReadFileCompletedWhenBatchStartedWasSuppressed(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	suppressedStarted := tool.StepEvent{
		Kind:       tool.StepKindToolStarted,
		StepID:     "call-read-1",
		ToolName:   "read_file",
		Input:      map[string]any{"file_path": "server.go"},
		SuppressUI: true,
	}
	require.False(t, shouldNotifyToolStep(suppressedStarted))

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		StepID:   "call-read-1",
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "server.go"},
		Output: map[string]any{
			"stdout_bytes": 42,
		},
	})

	require.Eventually(t, func() bool {
		select {
		case got := <-msgCh:
			return got.Kind == MsgKindTool &&
				got.ToolName == "read_file" &&
				got.StepID == "call-read-1" &&
				got.Summary == "ran read server.go 42 bytes"
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)
}

func TestEmitPartialAssistantFromRAEFindsAssistantBeforeCompletedToolResults(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	assistant := llm.AssistantMessage([]llm.ContentPart{llm.Text("checking status")}, llm.ToolCall{
		ID:       "call-review",
		Type:     llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "review", Arguments: `{}`},
	}, llm.ToolCall{
		ID:       "call-gated",
		Type:     llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"git status --porcelain=v1 -b"}`},
	})
	s.emitPartialAssistantFromRAE(&tool.RequiresActionError{
		SessionSnapshot: []llm.Message{
			llm.UserMessage(llm.Text("review")),
			assistant,
			llm.ToolResultMessage("call-review", llm.Text("review loaded")),
		},
	}, false)

	require.Eventually(t, func() bool {
		select {
		case got := <-msgCh:
			return got.Kind == MsgKindAssistant && got.Content == "checking status"
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)
}

// A gate reached inside a subagent's own tool call carries that subagent's
// snapshot: the text is the subagent speaking and has to be tagged with its
// roster key, or the surface retains it in the primary conversation instead of
// the subagent's view.
func TestEmitPartialAssistantFromRAETagsSubagentTextWithItsRosterKey(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.emitPartialAssistantFromRAE(&tool.RequiresActionError{
		AgentID: "task-explore-1",
		SessionSnapshot: []llm.Message{
			llm.UserMessage(llm.Text("find the callers")),
			llm.AssistantMessage([]llm.ContentPart{llm.Text("running a search first")}, llm.ToolCall{
				ID:       "call-gated",
				Type:     llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"rg caller"}`},
			}),
		},
	}, false)

	require.Eventually(t, func() bool {
		select {
		case got := <-msgCh:
			return got.Kind == MsgKindAssistant &&
				got.Content == "running a search first" &&
				got.AgentID == "task-explore-1"
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)
}

func TestEmitPartialAssistantFromRAESkipsTextAlreadyStreamedToTUI(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.emitPartialAssistantFromRAE(&tool.RequiresActionError{
		SessionSnapshot: []llm.Message{
			llm.AssistantMessage([]llm.ContentPart{llm.Text("plan summary")}, llm.ToolCall{
				ID:       "call-exit-plan",
				Type:     llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "exit_plan_mode", Arguments: `{}`},
			}),
		},
	}, true)

	select {
	case got := <-msgCh:
		t.Fatalf("already-streamed assistant text was emitted again: %#v", got)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestShouldNotifySuppressedToolStepWhenRequiresAttention(t *testing.T) {
	require.False(t, shouldNotifyToolStep(tool.StepEvent{SuppressUI: true}))
	require.True(t, shouldNotifyToolStep(tool.StepEvent{SuppressUI: true, Error: "failed"}))
	require.True(t, shouldNotifyToolStep(tool.StepEvent{SuppressUI: true, ActionID: "act-1"}))
	require.True(t, shouldNotifyToolStep(tool.StepEvent{SuppressUI: true, Output: map[string]any{"requires_action": true}}))
}

func TestIsPlanEmittingTool(t *testing.T) {
	require.True(t, event.PlanEmittingTool("session_todo"))
	require.False(t, event.PlanEmittingTool("shell"))
	require.False(t, event.PlanEmittingTool("read_file"))
	require.False(t, event.PlanEmittingTool(""))
}

func TestToolStepSummaryUsesGenericOutputByteCount(t *testing.T) {
	got := toolStepSummary(tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		ToolName: "example_tool",
		Output: map[string]any{
			"stdout_bytes": 834,
		},
	})
	require.Equal(t, "ran example_tool 834 bytes", got)
}

func TestToolStepSummaryExplainsShellGitCommandLifecycle(t *testing.T) {
	require.Equal(t, "running git diff --staged", toolStepSummary(tool.StepEvent{
		Kind:     tool.StepKindToolStarted,
		ToolName: "shell",
		Input:    map[string]any{"command": "git diff --staged"},
	}))

	require.Equal(t, "awaiting approval git status --porcelain=v1 -b", toolStepSummary(tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		ToolName: "shell",
		Input:    map[string]any{"command": "git status --porcelain=v1 -b"},
		Output:   map[string]any{"requires_action": true},
	}))

	require.Equal(t, "ran git diff 122.2 KB", toolStepSummary(tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		ToolName: "shell",
		Input:    map[string]any{"command": "git diff"},
		Output: map[string]any{
			"command":      "git diff",
			"stdout_bytes": 125132,
		},
	}))
}

func TestNotifyToolStepHooksPublishesSummaryWithoutBodyWhenRenderedNotificationSuppressed(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     tool.StepKindToolStarted,
		ToolName: "shell",
		Input:    map[string]any{"command": "git status --porcelain=v1 -b"},
	})

	require.Eventually(t, func() bool {
		select {
		case got := <-msgCh:
			return got.Kind == MsgKindTool &&
				got.ToolName == "shell" &&
				got.Content == "" &&
				got.Summary == "running git status --porcelain=v1 -b"
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)
}

func TestNotifyToolStepHooksPublishesNoOpEditCompletionWithEmptyBody(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		StepID:   "call-edit-1",
		ToolName: "edit_file",
		Input:    map[string]any{"file_path": "/repo/demo.go"},
		Output: map[string]any{
			"status":   "ok",
			"abs_path": "/repo/demo.go",
			"replaced": 1,
			"turn_diff": map[string]any{
				"path":         "/repo/demo.go",
				"added":        0,
				"deleted":      0,
				"unified_diff": "",
			},
		},
	})

	select {
	case got := <-msgCh:
		require.Equal(t, MsgKindTool, got.Kind)
		require.Equal(t, "call-edit-1", got.StepID)
		require.Equal(t, "edit_file", got.ToolName)
		require.Equal(t, "/repo/demo.go", got.FilePath)
		require.Empty(t, got.Content)
		require.NotEmpty(t, got.Summary)
		require.Equal(t, tool.StepKindToolCompleted, got.ToolPhase)
		require.Equal(t, "completed", got.ToolMeta.Status)
		require.Equal(t, "edit /repo/demo.go", got.ToolMeta.Invocation)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for no-op edit completion")
	}
}

func TestNotifyToolStepHooksShowsCompactMCPInputWhileRunning(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     tool.StepKindToolStarted,
		StepID:   "call-mcp-1",
		ToolName: "mcp__codegraph__codegraph_explore",
		Input: map[string]any{
			"query":       "tui tool render",
			"projectPath": "/repo",
		},
	})

	require.Eventually(t, func() bool {
		select {
		case got := <-msgCh:
			return got.Kind == MsgKindTool &&
				got.ToolName == "mcp__codegraph__codegraph_explore" &&
				got.StepID == "call-mcp-1" &&
				strings.Contains(got.Summary, "running codegraph.codegraph_explore") &&
				strings.Contains(got.Content, "\"query\": \"tui tool render\"") &&
				strings.Contains(got.Content, "\"projectPath\": \"/repo\"")
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)
}

func TestNotifyToolStepHooksShowsCompactMCPInputWhileAwaitingApproval(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:       tool.StepKindToolCompleted,
		StepID:     "call-mcp-2",
		ToolName:   "mcp__codegraph__codegraph_explore",
		ActionID:   "act-1",
		ActionKind: "tool_approval",
		Input: map[string]any{
			"query": "agent loop",
		},
		Output: map[string]any{
			"requires_action": true,
		},
	})

	require.Eventually(t, func() bool {
		select {
		case got := <-msgCh:
			return got.Kind == MsgKindTool &&
				got.ToolName == "mcp__codegraph__codegraph_explore" &&
				got.StepID == "call-mcp-2" &&
				strings.Contains(got.Summary, "awaiting approval") &&
				strings.Contains(got.Content, "\"query\": \"agent loop\"")
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)
}

func TestExtractFilePathFromInputSupportsCommonPathKeys(t *testing.T) {
	for _, key := range []string{"file_path", "path", "full_path", "abs_path"} {
		got := extractFilePathFromInput(map[string]any{key: " /repo/a.go "})
		require.Equal(t, "/repo/a.go", got, key)
	}
}

func TestShouldEmitRunEndedOnRequiresAction(t *testing.T) {
	require.False(t, shouldEmitRunEndedOnRequiresAction(true))
	require.True(t, shouldEmitRunEndedOnRequiresAction(false))
}

// A tool approval does not pause the agent loop in place: the run that hit the
// gate ends with RequiresAction and is resumed under the same run ID once the
// user decides. Messages the user queued during that run live in the TUI
// turn-input runtime, so the suspension must not take the queue down with it -
// otherwise the queued text never reaches the model and the composer's queue
// preview empties itself the moment it reconciles against the resumed run's
// (fresh, empty) runtime.
func TestPendingTurnInputSurvivesToolApprovalSuspension(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	ctx, _, cleanupStream := s.prepareTUIAgentBase("sid", context.Background())
	defer cleanupStream()
	require.NotNil(t, run.TurnInputRuntimeFromContext(ctx))

	s.tuiTrack("run-1", "sid", func() {})
	require.True(t, s.SurfaceInputQueue("sid").Steer(run.Input{Parts: []llm.ContentPart{llm.Text("also update the README")}}))

	// supervisorrun reports the approval gate as RequiresAction and hands the
	// run back; the decision then resumes it under the same run ID.
	s.tuiWait("run-1")
	resumeCtx, _, cleanupResume := s.prepareTUIAgentBase("sid", context.Background())
	defer cleanupResume()
	s.tuiTrack("run-1", "sid", func() {})
	t.Cleanup(func() { s.tuiFinish("run-1") })

	steers := 0
	for _, entry := range s.SurfaceInputQueue("sid").Runtime().Snapshot() {
		if entry.Mode == run.TurnInputModeSteer {
			steers++
		}
	}
	require.Equal(t, 1, steers, "steer queued before the approval must still be pending after the resume")

	rt := run.TurnInputRuntimeFromContext(resumeCtx)
	require.NotNil(t, rt)
	entries := rt.DrainSteers()
	require.Len(t, entries, 1, "the resumed run must drain the steer the suspended run collected")
	require.Equal(t, "also update the README", llm.TextContent(entries[0].Parts...))
}

// The suspension keeps the queue alive across the approval, so the turn
// boundary - not the run boundary - has to be what finally discards it.
// Without that, input the user queued for a turn whose approval was cancelled
// would linger in the runtime and be delivered into the next turn, duplicating
// the copy tui restores into the composer.
func TestSurfaceTurnBoundaryDiscardsSuspendedTurnInput(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	_, _, cleanupStream := s.prepareTUIAgentBase("sid", context.Background())
	defer cleanupStream()
	s.tuiTrack("run-1", "sid", func() {})
	require.True(t, s.SurfaceInputQueue("sid").Steer(run.Input{Parts: []llm.ContentPart{llm.Text("stale steer")}}))
	// The user cancelled the approval, so no resume run ever claims the queue.
	s.tuiWait("run-1")

	require.NoError(t, dispatchSurfaceText(context.Background(), s, "sid", "/exit"))

	require.Nil(t, s.tuiTurnInputRuntimeFor("sid"),
		"a completed surface turn must not leave queued input behind for the next turn")
}

func TestRenderTurnDiffCard_Structure(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	block, ok := renderTurnDiffCard(sampleTurnDiffFacts(t, nil), DiffThemeDark, termWidthOrDefault())
	if !ok {
		t.Fatal("expected render to succeed")
	}
	plain := stripANSI(block)

	if !strings.Contains(plain, "Added 2 lines, removed 1 line") {
		t.Fatalf("summary line missing:\n%s", plain)
	}
	// gutter line numbers and markers present (tabs expanded to spaces)
	for _, want := range []string{"10 ", "- " + sp(4) + "x := oldValue", "+ " + sp(4) + "x := newValue", "+ " + sp(4) + "y := 42"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q in:\n%s", want, plain)
		}
	}
	// tool-card prefix baked in
	if !strings.HasPrefix(block, "  └ ") {
		t.Fatalf("expected '  └ ' prefix, got:\n%s", block)
	}
	for _, line := range strings.Split(block, "\n")[1:] {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !strings.HasPrefix(line, "    ") {
			t.Fatalf("diff row not indented: %q", line)
		}
	}
}

func TestRenderTurnDiffCard_BandsAndHighlight(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	block, ok := renderTurnDiffCard(sampleTurnDiffFacts(t, nil), DiffThemeDark, termWidthOrDefault())
	if !ok {
		t.Fatal("render failed")
	}
	p := diffPaletteFor(DiffThemeDark)
	addBG := p.bandBG(p.addBG, p.addBG256)
	delBG := p.bandBG(p.delBG, p.delBG256)
	if !strings.Contains(block, addBG) {
		t.Fatalf("add rows should carry the green band SGR %q", addBG)
	}
	if !strings.Contains(block, delBG) {
		t.Fatalf("del rows should carry the red band SGR %q", delBG)
	}
	// context line ("func main() {") must NOT be wrapped in a band.
	for _, line := range strings.Split(block, "\n") {
		if strings.Contains(stripANSI(line), "func main() {") {
			if strings.Contains(line, addBG) || strings.Contains(line, delBG) {
				t.Fatalf("context line should have no band: %q", line)
			}
		}
	}
}

func TestRenderTurnDiffCard_NoColor(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	block, ok := renderTurnDiffCard(sampleTurnDiffFacts(t, nil), DiffThemeDark, termWidthOrDefault())
	if !ok {
		t.Fatal("render failed")
	}
	if strings.Contains(block, "\x1b[48;2;") {
		t.Fatalf("NO_COLOR output must not contain band SGR:\n%q", block)
	}
	if !strings.Contains(block, "11 - "+sp(4)+"x := oldValue") {
		t.Fatalf("gutter + marker still expected under NO_COLOR:\n%s", block)
	}
}

func sp(n int) string { return strings.Repeat(" ", n) }

func TestCoalesceQueuedToolOutputKeepsSinglePreview(t *testing.T) {
	queue := []any{NewMessageMsg{Msg: Message{
		ToolOutputDelta: true, StepID: "step", RunID: "run", Content: "first\n",
	}}}
	incoming := NewMessageMsg{Msg: Message{
		ToolOutputDelta: true, StepID: "step", RunID: "run", Content: strings.Repeat("x", maxQueuedLiveOutputBytes),
	}}
	if !coalesceQueuedToolOutput(queue, incoming) {
		t.Fatal("delta was not coalesced")
	}
	got := queue[0].(NewMessageMsg).Msg.Content
	if len(got) > maxQueuedLiveOutputBytes+64 || !strings.Contains(got, "coalesced") {
		t.Fatalf("content bytes=%d", len(got))
	}
}

func TestCoalesceQueuedToolOutputNeverConsumesControlEvent(t *testing.T) {
	if coalesceQueuedToolOutput(nil, RunEndedMsg{}) {
		t.Fatal("control event was consumed")
	}
}

// Bare Up remains history navigation even when queued input exists. Queue recall
// is reserved for Shift+Left.
func TestBareUpWithEditableQueuedInputBrowsesHistory(t *testing.T) {
	drainInteractiveInputSeedQueue()
	editableQueuedInputActive.Store(true)
	t.Cleanup(func() { editableQueuedInputActive.Store(false) })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, testRawInputHistoryStore{history: []string{"older entry"}})
	if _, err := w.Write([]byte("\x1b[A")); err != nil {
		t.Fatalf("write up: %v", err)
	}
	var draft inputEvent
	for {
		ev, ok := <-events
		if !ok {
			t.Fatal("channel closed before draft event")
		}
		if ev.kind == inputEventHotkey && ev.hotkey == hotkeyEditLastQueued {
			t.Fatalf("bare up must browse history, got edit hotkey")
		}
		if ev.kind == inputEventDraft {
			draft = ev
			break
		}
	}
	if draft.draft != "older entry" {
		t.Fatalf("expected history recall %q, got %q", "older entry", draft.draft)
	}
	_ = w.Close()
}

// With no editable queued input, a bare Up keeps its history-browse meaning.
func TestBareUpWithoutQueuedInputBrowsesHistory(t *testing.T) {
	drainInteractiveInputSeedQueue()
	editableQueuedInputActive.Store(false)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, testRawInputHistoryStore{history: []string{"older entry"}})
	if _, err := w.Write([]byte("\x1b[A")); err != nil {
		t.Fatalf("write up: %v", err)
	}
	var draft inputEvent
	for {
		ev, ok := <-events
		if !ok {
			t.Fatal("channel closed before draft event")
		}
		if ev.kind == inputEventHotkey && ev.hotkey == hotkeyEditLastQueued {
			t.Fatalf("bare up must browse history when nothing is queued, got edit hotkey")
		}
		if ev.kind == inputEventDraft {
			draft = ev
			break
		}
	}
	if draft.draft != "older entry" {
		t.Fatalf("expected history recall %q, got %q", "older entry", draft.draft)
	}
	_ = w.Close()
}

// A second Up while already browsing history must keep browsing even when
// queued input exists — only the first press at an empty composer is an edit
// gesture.
func TestUpWhileBrowsingHistoryKeepsBrowsing(t *testing.T) {
	drainInteractiveInputSeedQueue()
	editableQueuedInputActive.Store(false)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, testRawInputHistoryStore{history: []string{"first", "second"}})
	if _, err := w.Write([]byte("\x1b[A")); err != nil {
		t.Fatalf("write up: %v", err)
	}
	var draft inputEvent
	for {
		ev, ok := <-events
		if !ok {
			t.Fatal("channel closed before draft event")
		}
		if ev.kind == inputEventDraft {
			draft = ev
			break
		}
	}
	if draft.draft != "second" {
		t.Fatalf("expected first recall %q, got %q", "second", draft.draft)
	}

	// Queue becomes editable mid-browse; the next Up must still browse.
	editableQueuedInputActive.Store(true)
	t.Cleanup(func() { editableQueuedInputActive.Store(false) })
	if _, err := w.Write([]byte("\x1b[A")); err != nil {
		t.Fatalf("write up: %v", err)
	}
	for {
		ev, ok := <-events
		if !ok {
			t.Fatal("channel closed before second draft event")
		}
		if ev.kind == inputEventHotkey && ev.hotkey == hotkeyEditLastQueued {
			t.Fatalf("up mid-browse must keep browsing history, got edit hotkey")
		}
		if ev.kind == inputEventDraft {
			draft = ev
			break
		}
	}
	if draft.draft != "first" {
		t.Fatalf("expected deeper recall %q, got %q", "first", draft.draft)
	}
	_ = w.Close()
}

// The user card renderer ends with an erase-in-line spacer row so the
// append-only path is not glued to the activity area below it. In viewport mode
// renderViewport already separates blocks with one blank row, so that spacer
// must be trimmed with the block's other trailing blanks - otherwise the card
// sits two blank rows above whatever follows it.
func TestUserMessageCardHasSingleBlankRowBelow(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()

	r.RenderFrame(Frame{Kind: FrameUser, Content: "change the fetch call"})
	r.RenderFrame(Frame{Kind: FrameThinking, Content: "Reasoning about the change.", Final: true})

	lines := renderViewport(&r.vm, 100, 60, 0, DiffThemeDark).allLines
	card := -1
	for i, line := range lines {
		if strings.Contains(line, composerPromptMarker) {
			card = i
			break
		}
	}
	if card < 0 {
		t.Fatalf("user card not rendered:\n%s", strings.Join(lines, "\n"))
	}
	// card, bottom border, exactly one blank row, then the next block.
	blank := card + 2
	if blank >= len(lines) || !isBlankRow(lines[blank]) {
		t.Fatalf("expected a blank row at %d, got %q", blank, lines[blank])
	}
	if next := blank + 1; next >= len(lines) || isBlankRow(lines[next]) {
		t.Fatalf("expected content directly after the blank row, rows:\n%q", lines[card:])
	}
}

func isBlankRow(line string) bool {
	return strings.TrimSpace(blankRowPattern.ReplaceAllString(line, "")) == ""
}

// The floating control announces messages that arrived below the viewport while
// the user was reading history: " 1 new message (ctrl+End) ↓ ". Reaching the
// bottom by any route marks them read and restores the plain label.

func TestNewMessageBadgeCountsMessagesArrivingWhileScrolledUp(t *testing.T) {
	r, out := newScrolledJumpToBottomRenderer(t)

	out.Reset()
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "first reply", Final: true})
	if got := stripAnsi(out.String()); !strings.Contains(got, "1 new message (ctrl+End) ↓") {
		t.Fatalf("one new message should be announced; output=%q", got)
	}

	out.Reset()
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "second reply", Final: true})
	r.RenderFrame(Frame{Kind: FrameUser, Content: "queued question"})
	got := stripAnsi(out.String())
	if !strings.Contains(got, "3 new messages (ctrl+End) ↓") {
		t.Fatalf("three new messages should be announced in plural; output=%q", got)
	}
	if r.vpFollow {
		t.Fatal("arriving messages must not yank a scrolled-up viewport to the bottom")
	}
}

func TestNewMessageBadgeStaysSilentWhileFollowing(t *testing.T) {
	r, out := newScrolledJumpToBottomRenderer(t)
	r.ViewportJumpToBottom()

	out.Reset()
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "streamed at the bottom", Final: true})
	if got := stripAnsi(out.String()); strings.Contains(got, "new message") {
		t.Fatalf("messages seen at the bottom need no badge; output=%q", got)
	}
	if r.vpNewMessages != 0 {
		t.Fatalf("unseen count=%d, want 0 while following", r.vpNewMessages)
	}
}

func TestNewMessageBadgeClearsOnJumpToBottom(t *testing.T) {
	r, out := newScrolledJumpToBottomRenderer(t)
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "unseen reply", Final: true})
	if r.vpNewMessages != 1 {
		t.Fatalf("unseen count=%d, want 1", r.vpNewMessages)
	}

	out.Reset()
	r.ViewportJumpToBottom()
	if r.vpNewMessages != 0 {
		t.Fatalf("ctrl+End should mark messages read, count=%d", r.vpNewMessages)
	}
	if got := stripAnsi(out.String()); strings.Contains(got, "new message") {
		t.Fatalf("badge should disappear at the bottom; output=%q", got)
	}
}

func TestNewMessageBadgeClearsWhenScrolledBackToBottom(t *testing.T) {
	r, out := newScrolledJumpToBottomRenderer(t)
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "unseen reply", Final: true})

	out.Reset()
	r.ViewportScroll(50)
	if !r.vpFollow {
		t.Fatal("scrolling past the last row should re-arm follow mode")
	}
	if r.vpNewMessages != 0 {
		t.Fatalf("scrolling to the bottom should mark messages read, count=%d", r.vpNewMessages)
	}
	if got := stripAnsi(out.String()); strings.Contains(got, "new message") {
		t.Fatalf("badge should disappear once the newest rows are shown; output=%q", got)
	}
}

func TestNewMessageBadgeIgnoresInPlaceUpdatesAndStatuses(t *testing.T) {
	r, _ := newScrolledJumpToBottomRenderer(t)

	// A tool block is replaced in place when it moves from running to completed:
	// one message, not one per update.
	r.RenderFrame(Frame{Kind: FrameTool, StepID: "step-1", Title: "shell", Content: "running"})
	r.RenderFrame(Frame{Kind: FrameTool, StepID: "step-1", Title: "shell", Content: "done", Final: true})
	// Streaming reasoning coalesces into a single live block.
	r.RenderFrame(Frame{Kind: FrameThinking, Content: "think"})
	r.RenderFrame(Frame{Kind: FrameThinking, Content: "thinking harder"})
	r.RenderFrame(Frame{Kind: FrameThinking, Content: "thought", Final: true})
	// Statuses annotate the surrounding messages; they are not messages.
	r.RenderFrame(Frame{Kind: FrameStatus, Content: "Worked for 12s"})

	if r.vpNewMessages != 2 {
		t.Fatalf("unseen count=%d, want 2 (one tool, one thinking)", r.vpNewMessages)
	}
}

func TestNewMessageBadgeRemainsClickable(t *testing.T) {
	r, _ := newScrolledJumpToBottomRenderer(t)
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "unseen reply", Final: true})

	label, startCol, endCol, row := jumpToBottomButtonLayout(forcedTermWidth, r.vpBodyHeight, r.vpNewMessages)
	if !strings.Contains(label, "1 new message") {
		t.Fatalf("layout label=%q, want the counted badge", label)
	}
	if !r.ViewportClickToggle((startCol+endCol)/2, row) {
		t.Fatal("clicking the badge should consume the click")
	}
	if !r.vpFollow || r.vpNewMessages != 0 {
		t.Fatalf("clicking the badge should jump to bottom; follow=%v count=%d", r.vpFollow, r.vpNewMessages)
	}
}

func TestJumpToBottomButtonTextPluralization(t *testing.T) {
	tests := []struct {
		newMessages int
		want        string
	}{
		{newMessages: 0, want: jumpToBottomButtonLabel},
		{newMessages: 1, want: " 1 new message (ctrl+End) ↓ "},
		{newMessages: 2, want: " 2 new messages (ctrl+End) ↓ "},
	}
	for _, tt := range tests {
		if got := jumpToBottomButtonText(tt.newMessages); got != tt.want {
			t.Fatalf("jumpToBottomButtonText(%d)=%q, want %q", tt.newMessages, got, tt.want)
		}
	}
}
