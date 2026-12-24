// The startup progress screen (plan 566): an honest view of what a launch is
// waiting on while the state database opens, upgrades or compacts. It takes
// the terminal only after the work has run longer than the no-flash
// threshold, never reads stdin, and hands the terminal back the moment the
// work finishes.
package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/lipgloss"
	statepkg "github.com/forebrain-harness/forebrain-harness/pkg/state"
	"golang.org/x/term"
)

// StartupPhase names the stage the startup screen describes.
type StartupPhase string

const (
	StartupPhaseOpening    StartupPhase = "opening"
	StartupPhasePreparing  StartupPhase = "preparing"
	StartupPhaseChecking   StartupPhase = "checking"
	StartupPhaseUpgrading  StartupPhase = "upgrading"
	StartupPhaseVerifying  StartupPhase = "verifying"
	StartupPhaseCommitted  StartupPhase = "committed"
	StartupPhaseCompacting StartupPhase = "compacting"
	StartupPhaseCanceling  StartupPhase = "canceling"
)

// StartupStatus is one observable stage of the startup work, carrying the
// schema facts the copy and the phase rail are built from.
type StartupStatus struct {
	Phase       StartupPhase
	Dialect     string
	FromVersion int
	ToVersion   int
	Step        int
	Steps       int
	StepVersion int
	Committed   bool
	Fresh       bool
}

// StartupOptions carries what the screen needs about this launch. Out is the
// terminal the screen paints on and the writer the cancellation summary and
// nothing else goes to.
type StartupOptions struct {
	Out              io.Writer
	Version          string
	WorkingDirectory string
	Home             string
	LogsDir          string
}

// StartupStatusForSchema maps a state open's schema event onto the startup
// copy. The ready event lands on the neutral Opening copy: once the schema
// open is done, slow configuration or session work after it must not leave a
// stale Waiting or Compacting state on screen.
func StartupStatusForSchema(ev statepkg.SchemaMigrationEvent) StartupStatus {
	phase := StartupPhaseOpening
	switch ev.Phase {
	case statepkg.SchemaPhaseChecking:
		phase = StartupPhaseChecking
	case statepkg.SchemaPhaseCreating:
		phase = StartupPhasePreparing
	case statepkg.SchemaPhaseUpgrading:
		phase = StartupPhaseUpgrading
	case statepkg.SchemaPhaseVerifying:
		phase = StartupPhaseVerifying
	case statepkg.SchemaPhaseCommitted:
		phase = StartupPhaseCommitted
	case statepkg.SchemaPhaseCompacting:
		phase = StartupPhaseCompacting
	}
	return StartupStatus{
		Phase:       phase,
		Dialect:     ev.Dialect,
		FromVersion: ev.FromVersion,
		ToVersion:   ev.ToVersion,
		Step:        ev.Step,
		Steps:       ev.Steps,
		StepVersion: ev.StepVersion,
		Committed:   ev.Committed,
		Fresh:       ev.Fresh,
	}
}

// StartupError is the failure a startup work returned when that work was a
// schema upgrade. The root command prints it once, after the alternate screen
// is gone, so it must describe the database's state without guessing and
// without ever quoting a database URL or password: only the raw error and the
// logs directory travel here.
type StartupError struct {
	Status  StartupStatus
	LogsDir string
	Home    string
	Err     error
}

func (e *StartupError) Unwrap() error { return e.Err }

func (e *StartupError) Error() string {
	var b strings.Builder
	// An empty logs directory omits the block entirely: a home that never
	// said where its logs live must not print a guessed path (and the home
	// abbreviation of an empty path is not a path).
	logsLine := ""
	if strings.TrimSpace(e.LogsDir) != "" {
		logsLine = "Logs: " + abbreviateHomePath(e.LogsDir, e.Home)
	}
	version := fmt.Sprintf("v%d → v%d", e.Status.FromVersion, e.Status.ToVersion)
	reason := "  " + e.Err.Error()
	if e.Status.Committed {
		b.WriteString("Forebrain could not finish the database cleanup.\n\n")
		b.WriteString("  " + version + "   upgrade saved\n")
		b.WriteString(reason + "\n\n")
		b.WriteString(fmt.Sprintf("Your database is already upgraded to v%d.\n", e.Status.ToVersion))
		b.WriteString("Run forebrain again to open it.\n")
	} else if e.Status.Dialect == "sqlite" {
		b.WriteString("Forebrain could not finish the database upgrade.\n\n")
		b.WriteString("  " + startupVersionStepLine(e.Status) + "\n")
		b.WriteString(reason + "\n\n")
		b.WriteString(fmt.Sprintf("The upgrade was rolled back. Your database is still at v%d.\n", e.Status.FromVersion))
		b.WriteString("Close other Forebrain windows, then run forebrain again.\n")
	} else {
		b.WriteString("Forebrain could not finish the database upgrade.\n\n")
		b.WriteString("  " + startupVersionStepLine(e.Status) + "\n")
		b.WriteString(reason + "\n\n")
		b.WriteString("The upgrade stopped before it finished. Some changes may already be applied.\n")
		b.WriteString("Run forebrain again to retry; if it fails again, check the log.\n")
	}
	if logsLine != "" {
		b.WriteString("\n" + logsLine)
	}
	return b.String()
}

// startupVersionStepLine is the version/step detail line of a failure block.
// The step fragment only appears when the upgrade had steps to count.
func startupVersionStepLine(st StartupStatus) string {
	line := fmt.Sprintf("v%d → v%d", st.FromVersion, st.ToVersion)
	if st.Steps > 0 {
		line += fmt.Sprintf("   step %d of %d", st.Step, st.Steps)
	}
	return line
}

// The screen's tunables and seams, overridable from this package's tests.
var (
	startupScreenDelay      = 250 * time.Millisecond
	startupTickInterval     = 120 * time.Millisecond
	startupNow              = time.Now
	startupOutputIsTerminal = func(out io.Writer) bool {
		f, ok := out.(*os.File)
		return ok && f != nil && term.IsTerminal(int(f.Fd()))
	}
	startupTerminalSize = func(out io.Writer) (cols, rows int, ok bool) {
		if f, ok := out.(*os.File); ok && f != nil {
			if w, h, err := term.GetSize(int(f.Fd())); err == nil {
				return w, h, true
			}
		}
		return 80, 24, false
	}
)

// startupView is everything one frame is drawn from.
type startupView struct {
	Status            StartupStatus
	SawUpgrade        bool
	PhaseBeforeCancel StartupPhase
	Version           string
	Directory         string
}

// startupTracker guards the status the screen draws from. The work goroutine
// only ever calls report; the paint loop reads snapshots.
type startupTracker struct {
	mu                sync.Mutex
	last              StartupStatus
	sawUpgrade        bool
	committed         bool
	phaseBeforeCancel StartupPhase
	canceling         bool
	wake              chan struct{}
}

func newStartupTracker() *startupTracker {
	return &startupTracker{
		last: StartupStatus{Phase: StartupPhaseOpening},
		wake: make(chan struct{}, 1),
	}
}

// report is the callback handed to the work: it records the status and wakes
// the paint loop without ever blocking the database goroutine.
func (t *startupTracker) report(st StartupStatus) {
	t.mu.Lock()
	t.last = st
	switch st.Phase {
	case StartupPhaseUpgrading, StartupPhaseVerifying, StartupPhaseCommitted, StartupPhaseCompacting:
		t.sawUpgrade = true
	}
	if st.Committed {
		t.committed = true
	}
	t.mu.Unlock()
	t.wakeLoop()
}

// beginCancel flips the display to the canceling phase, remembering what the
// screen showed before.
func (t *startupTracker) beginCancel() {
	t.mu.Lock()
	if !t.canceling {
		t.canceling = true
		t.phaseBeforeCancel = t.last.Phase
		t.last.Phase = StartupPhaseCanceling
	}
	t.mu.Unlock()
	t.wakeLoop()
}

func (t *startupTracker) isCanceling() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.canceling
}

func (t *startupTracker) wakeLoop() {
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

func (t *startupTracker) view() startupView {
	t.mu.Lock()
	defer t.mu.Unlock()
	return startupView{
		Status:            t.last,
		SawUpgrade:        t.sawUpgrade,
		PhaseBeforeCancel: t.phaseBeforeCancel,
	}
}

func (t *startupTracker) summary() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return startupCancellationSummary(t.last, t.sawUpgrade)
}

// startupCancellationSummary is the one line printed to the normal screen
// after a canceled startup leaves the alternate screen. Each variant states
// only what the database guarantees.
func startupCancellationSummary(st StartupStatus, sawUpgrade bool) string {
	switch {
	case st.Committed && st.Fresh:
		return fmt.Sprintf("Database ready at v%d. Startup was canceled. Run forebrain again to open it.", st.ToVersion)
	case st.Committed:
		return fmt.Sprintf("Upgrade saved to v%d. Startup was canceled. Run forebrain again to open it.", st.ToVersion)
	case sawUpgrade && st.Dialect == "sqlite":
		return fmt.Sprintf("Upgrade canceled. Your database is still at v%d.", st.FromVersion)
	case sawUpgrade && (st.Dialect == "mysql" || st.Dialect == "postgres"):
		return "Upgrade canceled. Some changes may already be applied. Run forebrain again to retry."
	default:
		return "Startup canceled."
	}
}

// RunStartupTask runs one startup step — the legacy home migration preflight
// is the caller here — and paints the progress screen only if the step runs
// longer than startupScreenDelay. The work's context stays alive after a
// successful return: the session opener starts session-lifetime services on
// it, and the caller cancels the parent context only after the TUI exits.
func RunStartupTask(ctx context.Context, opts StartupOptions, work func(context.Context, func(StartupStatus)) error) error {
	if work == nil {
		return fmt.Errorf("nil startup work")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return ErrCancelled
	}
	out := opts.Out
	if out == nil {
		out = io.Discard
	}
	tracker := newStartupTracker()

	// restoreScreen is the single exit for the alternate screen: idempotent,
	// so the deferred call below becomes a no-op after an explicit restore.
	var ticker *time.Ticker
	screenOn := false
	restoreScreen := func() {
		if ticker != nil {
			ticker.Stop()
			ticker = nil
		}
		if screenOn {
			screenOn = false
			_, _ = fmt.Fprint(out, "\x1b[2J\x1b[H\x1b[?1049l")
		}
	}
	defer restoreScreen()

	workCtx, cancelWork := context.WithCancel(ctx)
	// result carries the work's outcome; buffered so the goroutine's own
	// deferred panic report never blocks.
	result := make(chan error, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				result <- fmt.Errorf("startup task panicked: %v\n%s", r, debug.Stack())
			}
		}()
		result <- work(workCtx, tracker.report)
	}()

	start := startupNow()
	// mapResult applies the error contract on every path: a canceled work is
	// ErrCancelled with its summary on the normal screen, a schema failure is
	// a StartupError even when the screen never showed, and everything else
	// travels unchanged.
	mapResult := func(err error, screenWasVisible bool) error {
		if err == nil && !tracker.isCanceling() {
			return nil
		}
		if err == nil || isStartupCancellation(err) {
			restoreScreen()
			if screenWasVisible {
				if summary := tracker.summary(); summary != "" {
					_, _ = fmt.Fprintln(out, summary)
				}
			}
			return ErrCancelled
		}
		cancelWork()
		var migErr *statepkg.SchemaMigrationError
		if errors.As(err, &migErr) {
			return &StartupError{
				Status:  StartupStatusForSchema(migErr.Event),
				LogsDir: opts.LogsDir,
				Home:    opts.Home,
				Err:     err,
			}
		}
		return err
	}

	// A non-terminal Out paints nothing: the work runs to completion (the
	// goroutine above is simply waited on) and only the error contract
	// applies.
	if !startupOutputIsTerminal(out) {
		return mapResult(<-result, false)
	}

	trigger := time.NewTimer(startupScreenDelay)
	defer trigger.Stop()
	paint := func(tick int) {
		cols, rows, ok := startupTerminalSize(out)
		if !ok {
			cols, rows = 80, 24
		}
		view := tracker.view()
		view.Version = bannerVersion(opts.Version)
		view.Directory = startupWorkingDirectoryDisplay(opts.WorkingDirectory)
		lines := renderStartupScreen(view, cols, rows, tick, startupNow().Sub(start))
		writeStartupFrame(out, lines)
	}

	var tick int
	select {
	case err := <-result:
		return mapResult(err, false)
	case <-ctx.Done():
		// Canceled before the screen ever showed: no entry, no summary, but
		// still no early return — the database operation must finish first.
		tracker.beginCancel()
		cancelWork()
		return mapResult(<-result, false)
	case <-trigger.C:
	}

	// The work outlived the threshold: take the alternate screen and paint.
	_, _ = fmt.Fprint(out, "\x1b[?1049h\x1b[2J\x1b[H")
	screenOn = true
	ticker = time.NewTicker(startupTickInterval)
	tickC := ticker.C
	ctxDone := ctx.Done()
	cancelSeen := false
	paint(tick)
	for {
		select {
		case err := <-result:
			return mapResult(err, true)
		case <-ctxDone:
			// An already-completed result wins over a ready cancellation.
			select {
			case err := <-result:
				return mapResult(err, true)
			default:
			}
			if !cancelSeen {
				cancelSeen = true
				tracker.beginCancel()
				cancelWork()
				// Nil the channel so the loop stops selecting a done channel
				// that will never fire again.
				ctxDone = nil
				paint(tick)
			}
		case <-tickC:
			tick++
			paint(tick)
		case <-tracker.wake:
			paint(tick)
		}
	}
}

// isStartupCancellation reports an error that is the startup's own
// cancellation: the work returned context.Canceled (or the runner's
// ErrCancelled) because the parent context was canceled.
func isStartupCancellation(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, ErrCancelled)
}

// RunStartup runs the session opener under the same screen. The session is
// returned on success; if cancellation (or any failure) arrived after the
// opener produced one, that session is closed here because the caller never
// receives it.
func RunStartup(ctx context.Context, opts StartupOptions, open func(context.Context, func(StartupStatus)) (*ChatSession, error)) (*ChatSession, error) {
	var sess *ChatSession
	err := RunStartupTask(ctx, opts, func(runCtx context.Context, report func(StartupStatus)) error {
		s, openErr := open(runCtx, report)
		if s != nil {
			sess = s
		}
		return openErr
	})
	if err != nil {
		if sess != nil {
			sess.Close()
		}
		return nil, err
	}
	return sess, nil
}

// writeStartupFrame paints one frame: home the cursor, write each row, clear
// each row's tail and everything below the frame. No scrolling, no raw mode,
// no input.
func writeStartupFrame(out io.Writer, lines []string) {
	var b strings.Builder
	b.WriteString("\x1b[H")
	for i, line := range lines {
		if i > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString(line)
		b.WriteString("\x1b[K")
	}
	b.WriteString("\x1b[J")
	_, _ = fmt.Fprint(out, b.String())
}

// The screen's colour roles. Everything comes from the startup banner's
// existing adaptive palette except the two animated roles, which reuse the
// running marker and compact-bar colours already in this package (xterm 70
// for done, 117 for the moving segment, 238 for the quiet track).
var (
	startupActiveStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("117")).Bold(true)
	startupDoneStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("70")).Bold(true)
	startupPendingStyle = bannerMutedStyle
	startupTrackStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("238"))
)

const (
	startupProductName = "Forebrain Harness"
	// startupCardMinWidth is the narrowest terminal that still gets the card;
	// below it the copy prints as bare wrapped lines.
	startupCardMinWidth = 58
	// startupMaxCardWidth caps the card on very wide terminals.
	startupMaxCardWidth = 96
	// startupMascotMinCardWidth is the card width that still has room for the
	// mascot beside a readable text column (20 mascot columns + 3 gutter).
	startupMascotMinCardWidth = 68
	// startupActivitySegment is the moving segment's width on the track.
	startupActivitySegment = 5
)

// startupRailKind is one phase-rail marker's state.
type startupRailKind string

const (
	startupRailNone    startupRailKind = ""
	startupRailPending startupRailKind = "pending"
	startupRailActive  startupRailKind = "active"
	startupRailDone    startupRailKind = "done"
)

// startupCopy is one state's copy, exactly the prototype's contract.
type startupCopy struct {
	title  string
	detail []string
	note   string
	key    string
	hint   string
	rail   [3]startupRailKind
}

// startupRailNoneRail is the rail-less state's marker triple.
func startupRailNoneRail() [3]startupRailKind {
	return [3]startupRailKind{startupRailNone, startupRailNone, startupRailNone}
}

// startupRailFor returns the phase rail a status draws. A canceling screen
// keeps the rail of the phase it interrupted; with no phase before the
// cancellation, everything is still pending.
func startupRailFor(st StartupStatus, beforeCancel StartupPhase) [3]startupRailKind {
	phase := st.Phase
	if phase == StartupPhaseCanceling {
		phase = beforeCancel
	}
	switch phase {
	case StartupPhaseChecking:
		return [3]startupRailKind{startupRailActive, startupRailPending, startupRailPending}
	case StartupPhaseUpgrading:
		return [3]startupRailKind{startupRailDone, startupRailActive, startupRailPending}
	case StartupPhaseVerifying:
		return [3]startupRailKind{startupRailDone, startupRailDone, startupRailActive}
	case StartupPhaseCommitted, StartupPhaseCompacting:
		return [3]startupRailKind{startupRailDone, startupRailDone, startupRailDone}
	default:
		// Opening and preparing have no rail of their own; a cancellation
		// before any phase reports everything as still pending.
		return [3]startupRailKind{startupRailPending, startupRailPending, startupRailPending}
	}
}

func startupCopyFor(view startupView) startupCopy {
	st := view.Status
	versionLine := fmt.Sprintf("v%d → v%d", st.FromVersion, st.ToVersion)
	stepLine := ""
	if st.Steps > 0 {
		stepLine = fmt.Sprintf("   step %d of %d", st.Step, st.Steps)
	}
	switch st.Phase {
	case StartupPhasePreparing:
		return startupCopy{
			title:  "Preparing database",
			detail: []string{"First-time setup"},
			note:   "Keep this window open.",
			key:    "ctrl+c",
			hint:   "cancel",
			rail:   startupRailNoneRail(),
		}
	case StartupPhaseChecking:
		return startupCopy{
			title:  "Waiting for database access",
			detail: []string{"Another Forebrain window or the gateway may be using it"},
			note:   "Forebrain continues automatically when the database is free.",
			key:    "ctrl+c",
			hint:   "cancel",
			rail:   startupRailFor(st, view.PhaseBeforeCancel),
		}
	case StartupPhaseUpgrading:
		return startupCopy{
			title:  "Upgrading database schema",
			detail: []string{versionLine + stepLine},
			note:   "Large databases can take a few minutes. Keep this window open.",
			key:    "ctrl+c",
			hint:   "cancel upgrade",
			rail:   startupRailFor(st, view.PhaseBeforeCancel),
		}
	case StartupPhaseVerifying:
		return startupCopy{
			title:  "Verifying database upgrade",
			detail: []string{versionLine + stepLine},
			note:   "Checking that the upgraded database is consistent.",
			key:    "ctrl+c",
			hint:   "cancel upgrade",
			rail:   startupRailFor(st, view.PhaseBeforeCancel),
		}
	case StartupPhaseCommitted:
		detail := fmt.Sprintf("Database upgraded to v%d", st.ToVersion)
		if st.Fresh {
			detail = fmt.Sprintf("Database ready at v%d", st.ToVersion)
		}
		return startupCopy{
			title:  "Opening Forebrain",
			detail: []string{detail},
			note:   "Your database is ready. Loading your session.",
			key:    "ctrl+c",
			hint:   "cancel",
			rail:   startupRailFor(st, view.PhaseBeforeCancel),
		}
	case StartupPhaseCompacting:
		return startupCopy{
			title:  "Compacting database file",
			detail: []string{versionLine + "   upgrade saved"},
			note:   "The upgrade is saved. Reclaiming space can take a while.",
			key:    "ctrl+c",
			hint:   "cancel cleanup",
			rail:   startupRailFor(st, view.PhaseBeforeCancel),
		}
	default: // StartupPhaseOpening and the canceling fallthrough below.
		if st.Phase == StartupPhaseCanceling {
			return startupCancelingCopy(view)
		}
		return startupCopy{
			title:  "Starting Forebrain",
			detail: []string{"Loading your workspace"},
			note:   "This usually takes only a moment.",
			key:    "ctrl+c",
			hint:   "cancel",
			rail:   startupRailNoneRail(),
		}
	}
}

// startupCancelingCopy is the copy a cancellation paints, chosen by what the
// database has already done — never claiming a rollback the engine cannot
// promise.
func startupCancelingCopy(view startupView) startupCopy {
	st := view.Status
	switch {
	case st.Committed:
		return startupCopy{
			title:  "Canceling database upgrade",
			detail: []string{"Stopping cleanup"},
			note:   "The upgrade is already saved. Keep this window open until cleanup stops.",
			rail:   startupRailFor(st, view.PhaseBeforeCancel),
		}
	case view.SawUpgrade && st.Dialect == "sqlite":
		return startupCopy{
			title:  "Canceling database upgrade",
			detail: []string{"Waiting for the rollback to finish"},
			note:   "Keep this window open. Forebrain exits after the database rolls back safely.",
			rail:   startupRailFor(st, view.PhaseBeforeCancel),
		}
	case view.SawUpgrade && (st.Dialect == "mysql" || st.Dialect == "postgres"):
		return startupCopy{
			title:  "Canceling database upgrade",
			detail: []string{"Waiting for the current step to stop"},
			note:   "Keep this window open. Some changes may already be applied.",
			rail:   startupRailFor(st, view.PhaseBeforeCancel),
		}
	default:
		return startupCopy{
			title:  "Canceling startup",
			detail: []string{"Waiting for the database to stop"},
			note:   "Keep this window open. Forebrain exits as soon as the current operation stops.",
			rail:   startupRailFor(st, view.PhaseBeforeCancel),
		}
	}
}

// startupElapsedText is the elapsed-time line: seconds below a minute, then
// minutes with a zero-padded second count.
func startupElapsedText(elapsed time.Duration) string {
	total := int(elapsed.Seconds())
	if total < 60 {
		return fmt.Sprintf("Elapsed %ds", total)
	}
	return fmt.Sprintf("Elapsed %dm %02ds", total/60, total%60)
}

// startupRow is one full-width card line plus the information the fitter
// needs: whether it is optional whitespace and how early it is dropped when
// the card must shrink. Mandatory rows carry priority 0 and never drop.
type startupRow struct {
	text     string
	blank    bool
	priority int
}

// renderStartupScreen is pure: the same view, size, tick and elapsed produce
// the same ANSI rows. Rows never exceed the terminal's height or width; when
// the card does not fit, optional rows are dropped before any copy.
func renderStartupScreen(view startupView, cols, rows, tick int, elapsed time.Duration) []string {
	if cols < startupCardMinWidth {
		return startupBareRows(view, cols, rows, tick, elapsed)
	}
	return startupCardRows(view, cols, rows, tick, elapsed)
}

// startupCardRows lays the card out at the prototype's geometry: width
// clamp(cols-4, 54, 96), centered horizontally, centered vertically while it
// fits and top-aligned with optional rows dropped when it does not.
func startupCardRows(view startupView, cols, rows, tick int, elapsed time.Duration) []string {
	cardW := min(max(54, cols-4), startupMaxCardWidth)
	innerW := cardW - 6
	card := startupCopyFor(view)
	glyph := spinnerGlyphs[tick%len(spinnerGlyphs)]

	// line builds one dashed-border row around content padded to the inner
	// width. priority ranks how early the row drops when the card must
	// shrink; 0 is mandatory.
	line := func(content string, width, priority int) startupRow {
		pad := strings.Repeat(" ", max(0, innerW-width))
		text := bannerBorderStyle.Render(bannerFrameV) + "  " + content + pad + "  " + bannerBorderStyle.Render(bannerFrameV)
		return startupRow{text: text, priority: priority}
	}
	blank := func(priority int) startupRow {
		return startupRow{text: strings.Repeat(" ", cardW), blank: true, priority: priority}
	}
	frame := func(left, right string) startupRow {
		return startupRow{text: bannerBorderStyle.Render(left + strings.Repeat(bannerFrameH, cardW-2) + right)}
	}

	rowsList := []startupRow{frame("╭", "╮"), blank(1)}
	rowsList = append(rowsList, startupHeaderRows(cardW, innerW, view)...)
	titleWidth := displayLineWidth(glyph) + 1 + displayLineWidth(card.title)
	rowsList = append(rowsList, blank(1), line(startupActiveStyle.Render(glyph)+" "+forebrainLogoStyle.Render(card.title), titleWidth, 90))
	for _, d := range card.detail {
		for _, w := range startupWrapWords(d, innerW-2) {
			rowsList = append(rowsList, line("  "+bannerMutedStyle.Render(w), 2+displayLineWidth(w), 60))
		}
	}
	if card.rail[0] != startupRailNone {
		railText, railWidth := startupRailLine(card.rail, glyph)
		rowsList = append(rowsList, blank(1), line("  "+railText, 2+railWidth, 50))
	}
	activityWidth := startupActivityWidth(innerW - 4)
	rowsList = append(rowsList, blank(1), line("  "+startupActivityLine(activityWidth, tick), 2+activityWidth, 40))
	elapsedText := startupElapsedText(elapsed)
	rowsList = append(rowsList, blank(1), line("  "+bannerMutedStyle.Render(elapsedText), 2+displayLineWidth(elapsedText), 30))
	for _, w := range startupWrapWords(card.note, innerW-2) {
		rowsList = append(rowsList, line("  "+bannerMutedStyle.Render(w), 2+displayLineWidth(w), 20))
	}
	if card.key != "" {
		keyWidth := 2 + displayLineWidth(card.key) + 2 + displayLineWidth(card.hint)
		rowsList = append(rowsList, blank(1), line("  "+bannerKeyStyle.Render(card.key)+"  "+bannerMutedStyle.Render(card.hint), keyWidth, 100))
	}
	rowsList = append(rowsList, blank(1), frame("╰", "╯"))

	rowsList = startupFitRows(rowsList, rows)
	top := max(0, (rows-len(rowsList))/2)
	left := max(0, (cols-cardW)/2)
	prefix := strings.Repeat(" ", left)
	lines := make([]string, 0, len(rowsList)+top)
	for i := 0; i < top; i++ {
		lines = append(lines, "")
	}
	for _, r := range rowsList {
		lines = append(lines, prefix+r.text)
	}
	return lines
}

// startupFitRows drops rows when the card is taller than the terminal:
// optional blank rows first, then the least important copy (its priority
// rank, lowest first), never the status title, the key hint, the header or
// the frame.
func startupFitRows(rows []startupRow, height int) []startupRow {
	if len(rows) <= height {
		return rows
	}
	kept := make([]startupRow, 0, len(rows))
	for _, r := range rows {
		if r.blank && len(rows) > height {
			continue
		}
		kept = append(kept, r)
	}
	rows = kept
	for len(rows) > height {
		idx := -1
		lowest := 0
		for i, r := range rows {
			if r.priority > 0 && (idx < 0 || r.priority < lowest) {
				lowest = r.priority
				idx = i
			}
		}
		if idx < 0 {
			break
		}
		rows = append(rows[:idx], rows[idx+1:]...)
	}
	return rows
}

// startupHeaderRows is the card's product header: the mascot beside the name,
// version, rule and workspace path when the card is wide enough, the same
// text rows at full width when it is not. A long path wraps at its
// separators instead of clipping.
func startupHeaderRows(cardW, innerW int, view startupView) []startupRow {
	version := bannerVersion(view.Version)
	if cardW < startupMascotMinCardWidth {
		var rows []startupRow
		add := func(content string, width int) {
			pad := strings.Repeat(" ", max(0, innerW-width))
			rows = append(rows, startupRow{text: bannerBorderStyle.Render(bannerFrameV) + "  " + content + pad + "  " + bannerBorderStyle.Render(bannerFrameV)})
		}
		titleGap := max(1, innerW-displayLineWidth(startupProductName)-displayLineWidth(version))
		titlePlain := startupProductName + strings.Repeat(" ", titleGap) + version
		add(forebrainLogoStyle.Render(startupProductName)+strings.Repeat(" ", titleGap)+bannerMutedStyle.Render(version), displayLineWidth(titlePlain))
		add(bannerBorderStyle.Render(strings.Repeat(bannerFrameH, innerW)), innerW)
		for _, p := range startupWrapPath(view.Directory, innerW) {
			add(bannerPathStyle.Render(p), displayLineWidth(p))
		}
		return rows
	}

	// The 6-row mascot on the left, the text column (20 + 3 gutter) on the
	// right. Text rows start one row below the mascot's top so the block is
	// centred against the art.
	textW := max(10, innerW-23)
	titleGap := max(1, textW-displayLineWidth(startupProductName)-displayLineWidth(version))
	titlePlain := startupProductName + strings.Repeat(" ", titleGap) + version
	rulePlain := strings.Repeat(bannerFrameH, max(8, textW))
	pathLines := startupWrapPath(view.Directory, textW)
	textRows := append([]string{titlePlain, rulePlain}, pathLines...)

	art := forebrainMascotRows()
	total := max(len(art), len(textRows)+2)
	rows := make([]startupRow, 0, total)
	for r := 0; r < total; r++ {
		var text string
		if r >= 1 && r-1 < len(textRows) {
			text = textRows[r-1]
		}
		text = startupPadTo(text, textW)
		var content string
		if r < len(art) {
			content = art[r]
		} else {
			content = strings.Repeat(" ", forebrainMascotWidth)
		}
		var styled string
		switch {
		case r == 1:
			styled = forebrainLogoStyle.Render(startupProductName) + strings.Repeat(" ", titleGap) + bannerMutedStyle.Render(version) + strings.Repeat(" ", max(0, textW-displayLineWidth(titlePlain)))
		case r == 2:
			styled = bannerBorderStyle.Render(rulePlain)
		default:
			styled = bannerPathStyle.Render(strings.TrimRight(text, " "))
			if pad := textW - displayLineWidth(strings.TrimRight(text, " ")); pad > 0 {
				styled += strings.Repeat(" ", pad)
			}
		}
		body := content + "   " + styled
		width := forebrainMascotWidth + 3 + textW
		pad := strings.Repeat(" ", max(0, innerW-width))
		rows = append(rows, startupRow{text: bannerBorderStyle.Render(bannerFrameV) + "  " + body + pad + "  " + bannerBorderStyle.Render(bannerFrameV)})
	}
	return rows
}

func startupPadTo(text string, width int) string {
	return text + strings.Repeat(" ", max(0, width-displayLineWidth(text)))
}

// startupRailLine renders the three-item phase rail, spaced like the
// prototype: marker, space, label, three spaces between items.
func startupRailLine(rail [3]startupRailKind, glyph string) (string, int) {
	labels := [3]string{"Check", "Upgrade", "Verify"}
	var b strings.Builder
	width := 0
	for i, kind := range rail {
		if i > 0 {
			b.WriteString("   ")
			width += 3
		}
		mark, style := "○", startupPendingStyle
		switch kind {
		case startupRailActive:
			mark, style = glyph, startupActiveStyle
		case startupRailDone:
			mark, style = "✓", startupDoneStyle
		}
		b.WriteString(style.Render(mark) + " " + labels[i])
		width += displayLineWidth(mark) + 1 + displayLineWidth(labels[i])
	}
	return b.String(), width
}

// startupActivityLine is the indeterminate activity track: a quiet line of
// ─ with a moving ━ segment. No percentage, no ETA, no label.
func startupActivityLine(width, tick int) string {
	width = startupActivityWidth(width)
	seg := startupActivitySegment
	pos := (tick*2)%(width+seg) - seg
	var b strings.Builder
	for i := 0; i < width; i++ {
		if i >= pos && i < pos+seg {
			b.WriteString(startupActiveStyle.Render("━"))
		} else {
			b.WriteString(startupTrackStyle.Render("─"))
		}
	}
	return b.String()
}

func startupActivityWidth(width int) int {
	return max(18, width)
}

// startupBareRows is the below-58-column fallback: the same copy as bare
// wrapped lines, no frame, no centering, nothing dropped before its turn.
func startupBareRows(view startupView, cols, rows, tick int, elapsed time.Duration) []string {
	width := max(16, cols-2)
	card := startupCopyFor(view)
	glyph := spinnerGlyphs[tick%len(spinnerGlyphs)]
	var bare []startupRow
	push := func(text string, priority int) {
		bare = append(bare, startupRow{text: text, priority: priority})
	}
	push(forebrainLogoStyle.Render(startupProductName)+"  "+bannerMutedStyle.Render(bannerVersion(view.Version)), 55)
	for _, p := range startupWrapPath(view.Directory, width) {
		push(bannerPathStyle.Render(p), 55)
	}
	push(startupActiveStyle.Render(glyph)+" "+forebrainLogoStyle.Render(card.title), 90)
	for _, d := range card.detail {
		for _, w := range startupWrapWords(d, width) {
			push("  "+bannerMutedStyle.Render(w), 60)
		}
	}
	if card.rail[0] != startupRailNone {
		railText, _ := startupRailLine(card.rail, glyph)
		push("  "+railText, 50)
	}
	push("  "+startupActivityLine(max(18, min(width-2, 54)), tick), 40)
	push("  "+bannerMutedStyle.Render(startupElapsedText(elapsed)), 30)
	for _, w := range startupWrapWords(card.note, width) {
		push("  "+bannerMutedStyle.Render(w), 20)
	}
	if card.key != "" {
		push("  "+bannerKeyStyle.Render(card.key)+"  "+bannerMutedStyle.Render(card.hint), 100)
	}
	for len(bare) > rows {
		idx, lowest := -1, 0
		for i, r := range bare {
			if r.priority > 0 && (idx < 0 || r.priority < lowest) {
				lowest = r.priority
				idx = i
			}
		}
		if idx < 0 {
			break
		}
		bare = append(bare[:idx], bare[idx+1:]...)
	}
	lines := make([]string, 0, len(bare))
	for _, r := range bare {
		lines = append(lines, r.text)
	}
	return lines
}

// startupWrapWords wraps text at word boundaries so no copy is ever silently
// truncated at a narrow width.
func startupWrapWords(text string, width int) []string {
	if displayLineWidth(text) <= width {
		return []string{text}
	}
	var (
		words = strings.Fields(text)
		out   []string
		line  string
	)
	for _, word := range words {
		if line == "" {
			line = word
			continue
		}
		if displayLineWidth(line)+1+displayLineWidth(word) <= width {
			line += " " + word
			continue
		}
		out = append(out, line)
		line = word
	}
	if line != "" {
		out = append(out, line)
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

// startupWrapPath wraps a path at its separators, so a long workspace path
// stays whole and readable instead of clipped. An absolute path keeps its
// leading separator on the first line.
func startupWrapPath(path string, width int) []string {
	path = strings.TrimSpace(path)
	if path == "" {
		return []string{""}
	}
	if displayLineWidth(path) <= width {
		return []string{path}
	}
	parts := strings.Split(path, "/")
	if len(parts) > 1 && parts[0] == "" {
		// The split of an absolute path starts with an empty segment; carry
		// the separator into the first segment instead of dropping it.
		parts = parts[1:]
		parts[0] = "/" + parts[0]
	}
	var (
		out  []string
		line string
	)
	for _, part := range parts {
		candidate := part
		if line != "" {
			candidate = line + "/" + part
		}
		if line != "" && displayLineWidth(candidate) > width {
			out = append(out, line)
			line = part
			continue
		}
		line = candidate
	}
	if line != "" {
		out = append(out, line)
	}
	return out
}
