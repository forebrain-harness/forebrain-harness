// Tests for the startup progress screen (plan 566): the render contract at
// every size, the no-flash fast path, the painted slow path, cancellation
// summaries in byte order, the failure copy, the non-terminal path, panic
// restore, and the opener-context lifetime.
package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	statepkg "github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// startupTestBuffer is a thread-safe writer: the work goroutine and the paint
// loop both touch the output.
type startupTestBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *startupTestBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *startupTestBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

// startupWaitFor polls a condition the paint loop produces, without sleeping
// on the screen's real 120ms/1s timers.
func startupWaitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("condition not met before the timeout")
}

// startupSeams overrides the screen's seams for a test: a short delay and
// tick, a fixed terminal size, and a terminal-looking output.
func startupSeams(t *testing.T, cols, rows int) {
	t.Helper()
	prevDelay, prevTick := startupScreenDelay, startupTickInterval
	prevSize := startupTerminalSize
	t.Cleanup(func() {
		startupScreenDelay, startupTickInterval = prevDelay, prevTick
		startupTerminalSize = prevSize
	})
	startupScreenDelay = 2 * time.Millisecond
	startupTickInterval = 5 * time.Millisecond
	startupTerminalSize = func(io.Writer) (int, int, bool) { return cols, rows, true }
}

// startupPlainRows renders a view and returns the stripped text of every row,
// so copy assertions do not fight the ANSI escapes.
func startupPlainRows(t *testing.T, view startupView, cols, rows, tick int, elapsed time.Duration) string {
	t.Helper()
	var parts []string
	for _, line := range renderStartupScreen(view, cols, rows, tick, elapsed) {
		parts = append(parts, sgrPattern.ReplaceAllString(line, ""))
	}
	return strings.Join(parts, "\n")
}

// startupContractViews is every copy variant the contract table names.
func startupContractViews(t *testing.T) map[string]startupView {
	t.Helper()
	return map[string]startupView{
		"opening":             {Status: StartupStatus{Phase: StartupPhaseOpening}, Version: "0.48.0", Directory: "~/workspace/atlas"},
		"preparing":           {Status: StartupStatus{Phase: StartupPhasePreparing}, Version: "0.48.0", Directory: "~/workspace/atlas"},
		"checking":            {Status: StartupStatus{Phase: StartupPhaseChecking, ToVersion: 3}, Version: "0.48.0", Directory: "~/workspace/atlas"},
		"upgrading":           {Status: StartupStatus{Phase: StartupPhaseUpgrading, Dialect: "sqlite", FromVersion: 2, ToVersion: 3, Step: 1, Steps: 1}, Version: "0.48.0", Directory: "~/workspace/atlas"},
		"verifying":           {Status: StartupStatus{Phase: StartupPhaseVerifying, Dialect: "sqlite", FromVersion: 2, ToVersion: 3, Step: 1, Steps: 1}, Version: "0.48.0", Directory: "~/workspace/atlas"},
		"committed":           {Status: StartupStatus{Phase: StartupPhaseCommitted, Dialect: "sqlite", FromVersion: 2, ToVersion: 3, Committed: true}, Version: "0.48.0", Directory: "~/workspace/atlas"},
		"fresh":               {Status: StartupStatus{Phase: StartupPhaseCommitted, Dialect: "sqlite", FromVersion: 0, ToVersion: 3, Committed: true, Fresh: true}, Version: "0.48.0", Directory: "~/workspace/atlas"},
		"compacting":          {Status: StartupStatus{Phase: StartupPhaseCompacting, Dialect: "sqlite", FromVersion: 2, ToVersion: 3, Committed: true}, Version: "0.48.0", Directory: "~/workspace/atlas"},
		"canceling startup":   {Status: StartupStatus{Phase: StartupPhaseCanceling}, PhaseBeforeCancel: StartupPhaseOpening, Version: "0.48.0", Directory: "~/workspace/atlas"},
		"canceling rollback":  {Status: StartupStatus{Phase: StartupPhaseCanceling, Dialect: "sqlite", FromVersion: 2, ToVersion: 3}, SawUpgrade: true, PhaseBeforeCancel: StartupPhaseUpgrading, Version: "0.48.0", Directory: "~/workspace/atlas"},
		"canceling partial":   {Status: StartupStatus{Phase: StartupPhaseCanceling, Dialect: "mysql", FromVersion: 2, ToVersion: 3}, SawUpgrade: true, PhaseBeforeCancel: StartupPhaseUpgrading, Version: "0.48.0", Directory: "~/workspace/atlas"},
		"canceling committed": {Status: StartupStatus{Phase: StartupPhaseCanceling, Dialect: "sqlite", FromVersion: 2, ToVersion: 3, Committed: true}, PhaseBeforeCancel: StartupPhaseCommitted, Version: "0.48.0", Directory: "~/workspace/atlas"},
	}
}

// TestStartupRenderContract walks every copy variant through every modelled
// size: nothing overflows, the mandated layouts keep their copy, the mascot
// obeys the width rule, and no forbidden punctuation appears.
func TestStartupRenderContract(t *testing.T) {
	useANSI256ColorProfile(t)
	views := startupContractViews(t)
	sizes := [][2]int{{120, 32}, {80, 24}, {68, 24}, {80, 12}, {50, 24}, {40, 24}}

	for name, view := range views {
		for _, sz := range sizes {
			cols, rows := sz[0], sz[1]
			lines := renderStartupScreen(view, cols, rows, 0, 12*time.Second)
			if len(lines) > rows {
				t.Errorf("%s at %dx%d: %d rows painted, terminal has %d", name, cols, rows, len(lines), rows)
			}
			plain := ""
			for _, line := range lines {
				if w := displayLineWidth(line); w > cols {
					t.Errorf("%s at %dx%d: row of width %d exceeds the terminal", name, cols, rows, w)
				}
				plain += sgrPattern.ReplaceAllString(line, "") + "\n"
			}
			if strings.Contains(plain, "%") {
				t.Errorf("%s at %dx%d: activity output carries a percentage: %q", name, cols, rows, plain)
			}
			if strings.ContainsAny(plain, "·—") {
				t.Errorf("%s at %dx%d: forbidden separator in %q", name, cols, rows, plain)
			}
		}
	}

	// The two layouts the prototype models must keep their state copy — the
	// note may wrap at 68 columns, so every word has to survive.
	for _, sz := range [][2]int{{80, 24}, {68, 24}} {
		plain := startupPlainRows(t, views["upgrading"], sz[0], sz[1], 0, 12*time.Second)
		if len(renderStartupScreen(views["upgrading"], sz[0], sz[1], 0, 12*time.Second)) > sz[1] {
			t.Errorf("upgrading card does not fit %dx%d", sz[0], sz[1])
		}
		for _, want := range []string{"Upgrading database schema", "v2 → v3", "step 1 of 1"} {
			if !strings.Contains(plain, want) {
				t.Errorf("upgrading at %dx%d lost %q", sz[0], sz[1], want)
			}
		}
		for _, word := range strings.Fields("Large databases can take a few minutes. Keep this window open.") {
			if !strings.Contains(plain, word) {
				t.Errorf("upgrading at %dx%d lost note word %q", sz[0], sz[1], word)
			}
		}
	}

	// The mascot shows beside the text column only when the card is wide
	// enough: the body colour paints at 120 columns and is gone at 68. The
	// key hint carries the key colour role. Both need the raw rows — the
	// evidence is in the escapes, which stripping removes.
	raw120 := strings.Join(renderStartupScreen(views["upgrading"], 120, 32, 0, time.Second), "\n")
	if !strings.Contains(raw120, "48;5;74") {
		t.Error("the 120-column card does not paint the mascot")
	}
	raw68 := strings.Join(renderStartupScreen(views["upgrading"], 68, 24, 0, time.Second), "\n")
	if strings.Contains(raw68, "48;5;74") {
		t.Error("the 68-column card must hide the mascot")
	}
	if !strings.Contains(raw68, bannerKeyStyle.Render("ctrl+c")) {
		t.Error("the key hint is not painted in the key colour role")
	}

	// The tracker starts neutral: the very first frame before any schema
	// event is the Opening copy.
	if got := newStartupTracker().view().Status.Phase; got != StartupPhaseOpening {
		t.Fatalf("initial tracked phase = %q, want opening", got)
	}

	// Copy, phase rail and key hints, verbatim at the prototype's widest
	// layout.
	at120 := func(name string) string {
		return startupPlainRows(t, views[name], 120, 32, 0, 12*time.Second)
	}
	copies := map[string][]string{
		"opening":             {"Starting Forebrain", "Loading your workspace", "This usually takes only a moment.", "ctrl+c  cancel"},
		"preparing":           {"Preparing database", "First-time setup", "Keep this window open.", "ctrl+c  cancel"},
		"checking":            {"Waiting for database access", "Another Forebrain window or the gateway may be using it", "Forebrain continues automatically when the database is free.", "ctrl+c  cancel"},
		"upgrading":           {"Upgrading database schema", "v2 → v3   step 1 of 1", "Large databases can take a few minutes. Keep this window open.", "ctrl+c  cancel upgrade"},
		"verifying":           {"Verifying database upgrade", "v2 → v3   step 1 of 1", "Checking that the upgraded database is consistent.", "ctrl+c  cancel upgrade"},
		"committed":           {"Opening Forebrain", "Database upgraded to v3", "Your database is ready. Loading your session.", "ctrl+c  cancel"},
		"fresh":               {"Opening Forebrain", "Database ready at v3", "Your database is ready. Loading your session.", "ctrl+c  cancel"},
		"compacting":          {"Compacting database file", "v2 → v3   upgrade saved", "The upgrade is saved. Reclaiming space can take a while.", "ctrl+c  cancel cleanup"},
		"canceling startup":   {"Canceling startup", "Waiting for the database to stop", "Forebrain exits as soon as the current operation stops."},
		"canceling rollback":  {"Canceling database upgrade", "Waiting for the rollback to finish", "Forebrain exits after the database rolls back safely."},
		"canceling partial":   {"Canceling database upgrade", "Waiting for the current step to stop", "Some changes may already be applied."},
		"canceling committed": {"Canceling database upgrade", "Stopping cleanup", "The upgrade is already saved. Keep this window open until cleanup stops."},
	}
	for name, wants := range copies {
		plain := at120(name)
		for _, want := range wants {
			if !strings.Contains(plain, want) {
				t.Errorf("%s copy missing %q in %q", name, want, plain)
			}
		}
	}
	// The canceling states have no key hint.
	for _, name := range []string{"canceling startup", "canceling rollback", "canceling partial", "canceling committed"} {
		if strings.Contains(at120(name), "ctrl+c") {
			t.Errorf("%s must not offer a key hint", name)
		}
	}

	// Phase rail: the marker states the copy contract names, at tick 0.
	rails := map[string][]string{
		"checking":   {"⠋ Check", "○ Upgrade", "○ Verify"},
		"upgrading":  {"✓ Check", "⠋ Upgrade", "○ Verify"},
		"verifying":  {"✓ Check", "✓ Upgrade", "⠋ Verify"},
		"committed":  {"✓ Check", "✓ Upgrade", "✓ Verify"},
		"compacting": {"✓ Check", "✓ Upgrade", "✓ Verify"},
	}
	for name, markers := range rails {
		plain := at120(name)
		for _, want := range markers {
			if !strings.Contains(plain, want) {
				t.Errorf("%s rail missing %q in %q", name, want, plain)
			}
		}
	}
	for _, name := range []string{"opening", "preparing"} {
		if plain := at120(name); strings.Contains(plain, "Check") {
			t.Errorf("%s must not draw a phase rail: %q", name, plain)
		}
	}
	// The canceling screens keep the rail of the phase they interrupted.
	if plain := at120("canceling rollback"); !strings.Contains(plain, "✓ Check") || !strings.Contains(plain, "⠋ Upgrade") {
		t.Errorf("canceling a rollback must keep the interrupted rail: %q", plain)
	}

	// The active marker advances with the tick.
	if plain := startupPlainRows(t, views["upgrading"], 120, 32, 1, time.Second); !strings.Contains(plain, "⠙") {
		t.Error("the active marker does not advance with the tick")
	}
}

// TestStartupFastPathNoFlash pins the 250ms threshold from below: an opener
// that returns before the trigger paints nothing at all.
func TestStartupFastPathNoFlash(t *testing.T) {
	prev := startupOutputIsTerminal
	t.Cleanup(func() { startupOutputIsTerminal = prev })
	startupOutputIsTerminal = func(io.Writer) bool { return true }

	var out startupTestBuffer
	sess, err := RunStartup(context.Background(), StartupOptions{Out: &out}, func(context.Context, func(StartupStatus)) (*ChatSession, error) {
		return &ChatSession{}, nil
	})
	if err != nil {
		t.Fatalf("RunStartup: %v", err)
	}
	if sess == nil {
		t.Fatal("RunStartup returned no session")
	}
	if s := out.String(); strings.Contains(s, "\x1b[?1049h") || strings.Contains(s, "\x1b[?1049l") {
		t.Fatalf("the fast path painted an alternate screen: %q", s)
	}
}

// TestStartupSlowMigrationPaint pins the painted slow path: the first visible
// frame is the Opening copy, the upgrading event repaints with the contract
// copy, a tick moves the markers, and the screen is left before returning.
func TestStartupSlowMigrationPaint(t *testing.T) {
	startupSeams(t, 120, 32)
	prev := startupOutputIsTerminal
	t.Cleanup(func() { startupOutputIsTerminal = prev })
	startupOutputIsTerminal = func(io.Writer) bool { return true }

	var out startupTestBuffer
	gate := make(chan struct{})
	release := make(chan struct{})
	opener := func(ctx context.Context, report func(StartupStatus)) (*ChatSession, error) {
		<-gate
		report(StartupStatusForSchema(statepkg.SchemaMigrationEvent{
			Phase: statepkg.SchemaPhaseUpgrading, Dialect: "sqlite",
			FromVersion: 2, ToVersion: 3, Step: 1, Steps: 1,
		}))
		<-release
		return &ChatSession{}, nil
	}

	type result struct {
		sess *ChatSession
		err  error
	}
	done := make(chan result, 1)
	go func() {
		sess, err := RunStartup(context.Background(), StartupOptions{Out: &out}, opener)
		done <- result{sess, err}
	}()

	startupWaitFor(t, 5*time.Second, func() bool {
		s := out.String()
		return strings.Contains(s, "\x1b[?1049h") && strings.Contains(s, "Starting Forebrain")
	})
	close(gate)
	startupWaitFor(t, 5*time.Second, func() bool {
		s := out.String()
		for _, want := range []string{"Upgrading database schema", "v2 → v3", "step 1 of 1", "Large databases can take a few minutes.", "Elapsed"} {
			if !strings.Contains(s, want) {
				return false
			}
		}
		return true
	})
	// A later tick repaints with the next spinner glyph: the markers move
	// without any new event.
	startupWaitFor(t, 5*time.Second, func() bool {
		return strings.Count(out.String(), "\x1b[H") >= 2 && strings.Contains(out.String(), "⠙")
	})
	close(release)

	var res result
	select {
	case res = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunStartup did not return")
	}
	if res.err != nil {
		t.Fatalf("RunStartup: %v", res.err)
	}
	if res.sess == nil {
		t.Fatal("RunStartup returned no session")
	}
	s := out.String()
	if strings.LastIndex(s, "\x1b[?1049l") < strings.LastIndex(s, "\x1b[?1049h") {
		t.Fatalf("the alternate screen was left open: %q", s)
	}
}

// TestStartupCancellation walks the canceling copy and the one-line summary:
// the summary lands on the normal screen, after the restore sequence, and
// states only what the database guarantees.
func TestStartupCancellation(t *testing.T) {
	useANSI256ColorProfile(t)
	cases := []struct {
		name         string
		events       []statepkg.SchemaMigrationEvent
		cancelTitle  string
		cancelDetail string
		wantSummary  string
	}{
		{
			name:         "sqlite upgrade waits for the rollback",
			events:       []statepkg.SchemaMigrationEvent{{Phase: statepkg.SchemaPhaseUpgrading, Dialect: "sqlite", FromVersion: 2, ToVersion: 3, Step: 1, Steps: 1}},
			cancelTitle:  "Canceling database upgrade",
			cancelDetail: "Waiting for the rollback to finish",
			wantSummary:  "Upgrade canceled. Your database is still at v2.",
		},
		{
			name:         "before any upgrade the startup cancels",
			cancelTitle:  "Canceling startup",
			cancelDetail: "Waiting for the database to stop",
			wantSummary:  "Startup canceled.",
		},
		{
			name:         "mysql upgrade promises no rollback",
			events:       []statepkg.SchemaMigrationEvent{{Phase: statepkg.SchemaPhaseUpgrading, Dialect: "mysql", FromVersion: 2, ToVersion: 3, Step: 1, Steps: 1}},
			cancelTitle:  "Canceling database upgrade",
			cancelDetail: "Waiting for the current step to stop",
			wantSummary:  "Upgrade canceled. Some changes may already be applied. Run forebrain again to retry.",
		},
		{
			name:         "committed fresh database is ready",
			events:       []statepkg.SchemaMigrationEvent{{Phase: statepkg.SchemaPhaseCommitted, Dialect: "sqlite", FromVersion: 0, ToVersion: 3, Committed: true, Fresh: true}},
			cancelTitle:  "Canceling database upgrade",
			cancelDetail: "Stopping cleanup",
			wantSummary:  "Database ready at v3. Startup was canceled. Run forebrain again to open it.",
		},
		{
			name: "committed upgrade is saved",
			events: []statepkg.SchemaMigrationEvent{
				{Phase: statepkg.SchemaPhaseUpgrading, Dialect: "sqlite", FromVersion: 2, ToVersion: 3, Step: 1, Steps: 1},
				{Phase: statepkg.SchemaPhaseCommitted, Dialect: "sqlite", FromVersion: 2, ToVersion: 3, Committed: true},
			},
			cancelTitle:  "Canceling database upgrade",
			cancelDetail: "Stopping cleanup",
			wantSummary:  "Upgrade saved to v3. Startup was canceled. Run forebrain again to open it.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			startupSeams(t, 120, 32)
			prev := startupOutputIsTerminal
			t.Cleanup(func() { startupOutputIsTerminal = prev })
			startupOutputIsTerminal = func(io.Writer) bool { return true }

			var out startupTestBuffer
			parent, cancel := context.WithCancel(context.Background())
			release := make(chan struct{})
			opener := func(ctx context.Context, report func(StartupStatus)) (*ChatSession, error) {
				for _, ev := range tc.events {
					report(StartupStatusForSchema(ev))
				}
				<-ctx.Done()
				// Hold the opener until the test has seen the Canceling copy,
				// then let it return a wrapped context.Canceled: the screen
				// must show the canceling state before the run ends.
				<-release
				return nil, fmt.Errorf("open interrupted: %w", context.Canceled)
			}
			type result struct {
				sess *ChatSession
				err  error
			}
			done := make(chan result, 1)
			go func() {
				sess, err := RunStartup(parent, StartupOptions{Out: &out}, opener)
				done <- result{sess, err}
			}()

			startupWaitFor(t, 5*time.Second, func() bool {
				return strings.Contains(out.String(), "\x1b[?1049h")
			})
			if len(tc.events) > 0 {
				startupWaitFor(t, 5*time.Second, func() bool {
					return strings.Contains(out.String(), "Upgrading database schema") || strings.Contains(out.String(), "Opening Forebrain")
				})
			}
			cancel()
			startupWaitFor(t, 5*time.Second, func() bool {
				s := out.String()
				return strings.Contains(s, tc.cancelTitle) && strings.Contains(s, tc.cancelDetail)
			})
			close(release)

			var res result
			select {
			case res = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("RunStartup did not return after cancellation")
			}
			if !errors.Is(res.err, ErrCancelled) {
				t.Fatalf("error = %v, want ErrCancelled", res.err)
			}
			if res.sess != nil {
				t.Fatal("a canceled startup returned a session")
			}
			s := out.String()
			restore := strings.LastIndex(s, "\x1b[?1049l")
			summary := strings.Index(s, tc.wantSummary)
			if restore < 0 || summary < restore {
				t.Fatalf("summary %q must follow the restore sequence; output tail: %q", tc.wantSummary, s[max(0, restore):])
			}
		})
	}
}

// TestStartupErrorCopy pins the failure copy: SQLite pre-commit names the
// rollback, MySQL/PostgreSQL never do, a committed failure says the upgrade
// is saved, and a raw error and logs path travel unchanged without any
// credential.
func TestStartupErrorCopy(t *testing.T) {
	lockErr := errors.New("database is locked")

	sqliteErr := &StartupError{
		Status:  StartupStatus{Phase: StartupPhaseUpgrading, Dialect: "sqlite", FromVersion: 2, ToVersion: 3, Step: 1, Steps: 1},
		LogsDir: "/data/forebrain/logs", Home: "/data/forebrain", Err: lockErr,
	}
	plain := sqliteErr.Error()
	for _, want := range []string{
		"could not finish the database upgrade", "v2 → v3   step 1 of 1", "database is locked",
		"The upgrade was rolled back. Your database is still at v2.",
		"Close other Forebrain windows, then run forebrain again.", "Logs: ~/logs",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("sqlite failure copy missing %q in %q", want, plain)
		}
	}

	serverErr := &StartupError{
		Status:  StartupStatus{Phase: StartupPhaseUpgrading, Dialect: "mysql", FromVersion: 2, ToVersion: 3, Step: 2, Steps: 3},
		LogsDir: "/data/forebrain/logs", Home: "/data/forebrain", Err: lockErr,
	}
	plain = serverErr.Error()
	for _, want := range []string{
		"could not finish the database upgrade", "v2 → v3   step 2 of 3", "database is locked",
		"The upgrade stopped before it finished. Some changes may already be applied.",
		"Run forebrain again to retry; if it fails again, check the log.",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("mysql failure copy missing %q in %q", want, plain)
		}
	}
	if strings.Contains(plain, "rolled back") {
		t.Errorf("mysql failure copy must not claim a rollback: %q", plain)
	}

	committedErr := &StartupError{
		Status:  StartupStatus{Phase: StartupPhaseCompacting, Dialect: "sqlite", FromVersion: 2, ToVersion: 3, Committed: true},
		LogsDir: "/data/forebrain/logs", Home: "/data/forebrain", Err: lockErr,
	}
	plain = committedErr.Error()
	for _, want := range []string{
		"could not finish the database cleanup", "v2 → v3   upgrade saved", "database is locked",
		"Your database is already upgraded to v3.", "Run forebrain again to open it.",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("committed failure copy missing %q in %q", want, plain)
		}
	}

	// No steps, no step fragment; an empty logs directory, no Logs block —
	// and nothing guessed in its place.
	noSteps := (&StartupError{
		Status: StartupStatus{Phase: StartupPhaseUpgrading, Dialect: "sqlite", FromVersion: 2, ToVersion: 3},
		Err:    lockErr,
	}).Error()
	if strings.Contains(noSteps, "step") || strings.Contains(noSteps, "Logs:") {
		t.Errorf("failure copy invented a step or logs line: %q", noSteps)
	}

	// A secret-looking URL is never added by the formatter.
	if strings.Contains(plain, "mysql://") || strings.Contains(plain, "postgres://") || strings.Contains(plain, "password") {
		t.Errorf("failure copy leaked a database URL: %q", plain)
	}

	// The runner maps a wrapped migration error into StartupError even when
	// the screen never showed, and returns an unrelated error raw.
	prev := startupOutputIsTerminal
	t.Cleanup(func() { startupOutputIsTerminal = prev })
	startupOutputIsTerminal = func(io.Writer) bool { return false }

	var out startupTestBuffer
	mapped := RunStartupTask(context.Background(), StartupOptions{Out: &out}, func(context.Context, func(StartupStatus)) error {
		return fmt.Errorf("open state database: %w", &statepkg.SchemaMigrationError{
			Event: statepkg.SchemaMigrationEvent{Phase: statepkg.SchemaPhaseUpgrading, Dialect: "sqlite", FromVersion: 2, ToVersion: 3, Step: 1, Steps: 1},
			Err:   lockErr,
		})
	})
	var startupErr *StartupError
	if !errors.As(mapped, &startupErr) {
		t.Fatalf("mapped error = %v of %T, want *StartupError", mapped, mapped)
	}
	if !strings.Contains(mapped.Error(), "database is locked") {
		t.Errorf("mapped error lost the raw text: %q", mapped.Error())
	}

	unrelated := errors.New("boom after a successful migration")
	raw := RunStartupTask(context.Background(), StartupOptions{Out: &out}, func(ctx context.Context, report func(StartupStatus)) error {
		report(StartupStatusForSchema(statepkg.SchemaMigrationEvent{Phase: statepkg.SchemaPhaseCommitted, Dialect: "sqlite", FromVersion: 2, ToVersion: 3, Committed: true}))
		report(StartupStatusForSchema(statepkg.SchemaMigrationEvent{Phase: statepkg.SchemaPhaseReady, Dialect: "sqlite", FromVersion: 2, ToVersion: 3, Committed: true}))
		return unrelated
	})
	if !errors.Is(raw, unrelated) {
		t.Fatalf("an unrelated error after a successful migration was wrapped: %v", raw)
	}
	if out.String() != "" {
		t.Errorf("a non-terminal run wrote %q", out.String())
	}
}

// TestStartupNonTerminal pins the non-terminal path: the opener runs to
// completion synchronously and nothing is written.
func TestStartupNonTerminal(t *testing.T) {
	prev := startupOutputIsTerminal
	t.Cleanup(func() { startupOutputIsTerminal = prev })
	startupOutputIsTerminal = func(io.Writer) bool { return false }

	var out startupTestBuffer
	sess, err := RunStartup(context.Background(), StartupOptions{Out: &out}, func(ctx context.Context, report func(StartupStatus)) (*ChatSession, error) {
		report(StartupStatus{Phase: StartupPhaseUpgrading})
		return &ChatSession{}, nil
	})
	if err != nil {
		t.Fatalf("RunStartup: %v", err)
	}
	if sess == nil {
		t.Fatal("RunStartup returned no session")
	}
	if out.String() != "" {
		t.Fatalf("a non-terminal run wrote %q", out.String())
	}
}

// TestStartupPanicRestoresScreen pins the panic path: the recovery returns
// the panic as an error and the deferred restore closes the alternate screen.
func TestStartupPanicRestoresScreen(t *testing.T) {
	startupSeams(t, 120, 32)
	prev := startupOutputIsTerminal
	t.Cleanup(func() { startupOutputIsTerminal = prev })
	startupOutputIsTerminal = func(io.Writer) bool { return true }

	var out startupTestBuffer
	_, err := RunStartup(context.Background(), StartupOptions{Out: &out}, func(ctx context.Context, report func(StartupStatus)) (*ChatSession, error) {
		// Outlive the 2ms threshold so the screen is on when the panic hits.
		time.Sleep(10 * time.Millisecond)
		panic("boom in the opener")
	})
	if err == nil || !strings.Contains(err.Error(), "panicked") || !strings.Contains(err.Error(), "boom in the opener") {
		t.Fatalf("panic error = %v, want the recovered panic", err)
	}
	s := out.String()
	if strings.LastIndex(s, "\x1b[?1049l") < strings.LastIndex(s, "\x1b[?1049h") {
		t.Fatalf("the alternate screen survived the panic: %q", s)
	}
}

// TestStartupSuccessKeepsOpenerContextAlive pins the browser/peer lifetime
// contract: success does not cancel the opener's context, and the context
// dies only when the caller cancels its parent.
func TestStartupSuccessKeepsOpenerContextAlive(t *testing.T) {
	var out startupTestBuffer
	var captured context.Context
	parent, cancelParent := context.WithCancel(context.Background())
	defer cancelParent()
	sess, err := RunStartup(parent, StartupOptions{Out: &out}, func(ctx context.Context, report func(StartupStatus)) (*ChatSession, error) {
		captured = ctx
		return &ChatSession{}, nil
	})
	if err != nil {
		t.Fatalf("RunStartup: %v", err)
	}
	if sess == nil {
		t.Fatal("RunStartup returned no session")
	}
	if captured == nil {
		t.Fatal("the opener was never called")
	}
	if err := captured.Err(); err != nil {
		t.Fatalf("the opener context was canceled on success: %v", err)
	}
	cancelParent()
	if err := captured.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceling the parent did not cancel the opener context: %v", err)
	}
}

// TestStartupElapsedText pins the elapsed copy's two formats.
func TestStartupElapsedText(t *testing.T) {
	if got := startupElapsedText(12 * time.Second); got != "Elapsed 12s" {
		t.Fatalf("elapsed text = %q, want %q", got, "Elapsed 12s")
	}
	if got := startupElapsedText(62 * time.Second); got != "Elapsed 1m 02s" {
		t.Fatalf("elapsed text = %q, want %q", got, "Elapsed 1m 02s")
	}
}

// TestStartupWrapPathKeepsTheAbsoluteMarker pins the path wrap: an absolute
// path keeps its leading separator when it wraps at separators, and no
// content is dropped.
func TestStartupWrapPathKeepsTheAbsoluteMarker(t *testing.T) {
	path := "/private/var/folders/scratch/my.project"
	lines := startupWrapPath(path, 20)
	if !strings.HasPrefix(lines[0], "/") {
		t.Fatalf("the wrapped path lost its leading separator: %q", lines)
	}
	if got := strings.Join(lines, "/"); got != path {
		t.Fatalf("the wrapped path lost content: %q -> %q", path, lines)
	}
}
