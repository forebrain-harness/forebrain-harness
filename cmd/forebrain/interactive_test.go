package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/home"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tui"
	"github.com/spf13/cobra"
)

func TestRunStreamingTerminalAutoRunsOnboardWhenNeeded(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", root)

	prevIsTerminal := interactiveIsTerminal
	prevNeedsSetup := interactiveNeedsFirstSetup
	prevRunOnboard := interactiveRunOnboard
	prevStartupError := interactiveStartupConfigError
	prevOpenChat := interactiveOpenChatSession
	prevTUIRun := interactiveTUIRun
	t.Cleanup(func() {
		interactiveIsTerminal = prevIsTerminal
		interactiveNeedsFirstSetup = prevNeedsSetup
		interactiveRunOnboard = prevRunOnboard
		interactiveStartupConfigError = prevStartupError
		interactiveOpenChatSession = prevOpenChat
		interactiveTUIRun = prevTUIRun
	})

	interactiveIsTerminal = func(*os.File) bool { return true }
	interactiveNeedsFirstSetup = func() (bool, error) { return true, nil }
	onboardCalled := false
	interactiveRunOnboard = func(ctx context.Context, in io.Reader, out io.Writer) error {
		onboardCalled = true
		return nil
	}
	interactiveStartupConfigError = func() error { return nil }
	sessionOpened := false
	interactiveOpenChatSession = func(context.Context, string, func(state.SchemaMigrationEvent)) (*tui.ChatSession, error) {
		sessionOpened = true
		return &tui.ChatSession{}, nil
	}
	streamRunCalled := false
	wantDir, _ := os.Getwd()
	interactiveTUIRun = func(ctx context.Context, opts tui.Options) error {
		streamRunCalled = true
		if opts.Version != home.Version {
			t.Fatalf("expected version %q, got %q", home.Version, opts.Version)
		}
		if opts.WorkingDirectory != wantDir {
			t.Fatalf("expected working directory %q, got %q", wantDir, opts.WorkingDirectory)
		}
		return nil
	}

	err := runStreamingTerminal(&cobra.Command{})
	if err != nil {
		t.Fatalf("runStreamingTerminal error: %v", err)
	}
	if !onboardCalled {
		t.Fatal("expected onboard to run")
	}
	if !sessionOpened {
		t.Fatal("expected chat session to open after onboard")
	}
	if !streamRunCalled {
		t.Fatal("expected stream terminal to start")
	}
}

func TestRunStreamingTerminalStopsWhenOnboardCancelled(t *testing.T) {
	// Every sibling of this test pins the home to a temp directory and this one
	// must too. Without it the session open below reaches the developer's real
	// ~/.forebrain, which is harmless only while the schema happens to be
	// current: a build with a newer schema migrates the real database as a side
	// effect of running the suite, and blocks on whatever process holds its
	// write lock.
	t.Setenv("FOREBRAIN_HOME", t.TempDir())
	prevIsTerminal := interactiveIsTerminal
	prevNeedsSetup := interactiveNeedsFirstSetup
	prevRunOnboard := interactiveRunOnboard
	prevStartupError := interactiveStartupConfigError
	prevOpenChat := interactiveOpenChatSession
	prevTUIRun := interactiveTUIRun
	t.Cleanup(func() {
		interactiveIsTerminal = prevIsTerminal
		interactiveNeedsFirstSetup = prevNeedsSetup
		interactiveRunOnboard = prevRunOnboard
		interactiveStartupConfigError = prevStartupError
		interactiveOpenChatSession = prevOpenChat
		interactiveTUIRun = prevTUIRun
	})

	interactiveIsTerminal = func(*os.File) bool { return true }
	interactiveNeedsFirstSetup = func() (bool, error) { return true, nil }
	interactiveRunOnboard = func(context.Context, io.Reader, io.Writer) error { return tui.ErrCancelled }
	interactiveStartupConfigError = func() error { return nil }
	interactiveOpenChatSession = func(context.Context, string, func(state.SchemaMigrationEvent)) (*tui.ChatSession, error) {
		t.Fatal("chat session should not open after onboard cancellation")
		return nil, nil
	}
	interactiveTUIRun = func(context.Context, tui.Options) error {
		t.Fatal("tui should not start after onboard cancellation")
		return nil
	}

	err := runStreamingTerminal(&cobra.Command{})
	if err == nil || err != tui.ErrCancelled {
		t.Fatalf("expected ErrCancelled, got %v", err)
	}
}

func TestResumeCommandUsesExplicitSessionID(t *testing.T) {
	prevIsTerminal := interactiveIsTerminal
	prevNeedsSetup := interactiveNeedsFirstSetup
	prevRunOnboard := interactiveRunOnboard
	prevStartupError := interactiveStartupConfigError
	prevOpenChat := interactiveOpenChatSession
	prevTUIRun := interactiveTUIRun
	t.Cleanup(func() {
		interactiveIsTerminal = prevIsTerminal
		interactiveNeedsFirstSetup = prevNeedsSetup
		interactiveRunOnboard = prevRunOnboard
		interactiveStartupConfigError = prevStartupError
		interactiveOpenChatSession = prevOpenChat
		interactiveTUIRun = prevTUIRun
	})

	interactiveIsTerminal = func(*os.File) bool { return true }
	interactiveNeedsFirstSetup = func() (bool, error) { return false, nil }
	interactiveRunOnboard = func(context.Context, io.Reader, io.Writer) error { return nil }
	interactiveStartupConfigError = func() error { return nil }
	interactiveOpenChatSession = func(context.Context, string, func(state.SchemaMigrationEvent)) (*tui.ChatSession, error) {
		return &tui.ChatSession{}, nil
	}
	gotInitial := ""
	interactiveTUIRun = func(ctx context.Context, opts tui.Options) error {
		gotInitial = opts.InitialSessionID
		return nil
	}

	if err := resumeCmd.RunE(&cobra.Command{}, []string{"session-123"}); err != nil {
		t.Fatalf("resume command error: %v", err)
	}
	if gotInitial != "session-123" {
		t.Fatalf("initial session id = %q, want session-123", gotInitial)
	}
}

// stubInteractiveLaunch replaces every stage of an interactive launch with a
// stub that does nothing, for the test to override the ones it is about.
func stubInteractiveLaunch(t *testing.T) {
	t.Helper()
	t.Setenv("FOREBRAIN_HOME", t.TempDir())
	prevIsTerminal := interactiveIsTerminal
	prevNeedsSetup := interactiveNeedsFirstSetup
	prevRunOnboard := interactiveRunOnboard
	prevStartupError := interactiveStartupConfigError
	prevOpenChat := interactiveOpenChatSession
	prevTUIRun := interactiveTUIRun
	t.Cleanup(func() {
		interactiveIsTerminal = prevIsTerminal
		interactiveNeedsFirstSetup = prevNeedsSetup
		interactiveRunOnboard = prevRunOnboard
		interactiveStartupConfigError = prevStartupError
		interactiveOpenChatSession = prevOpenChat
		interactiveTUIRun = prevTUIRun
	})
	interactiveIsTerminal = func(*os.File) bool { return true }
	interactiveNeedsFirstSetup = func() (bool, error) { return false, nil }
	interactiveRunOnboard = func(context.Context, io.Reader, io.Writer) error { return nil }
	interactiveStartupConfigError = func() error { return nil }
	interactiveOpenChatSession = func(context.Context, string, func(state.SchemaMigrationEvent)) (*tui.ChatSession, error) {
		return &tui.ChatSession{}, nil
	}
	interactiveTUIRun = func(context.Context, tui.Options) error { return nil }
}

// caretShown reports whether the last caret-visibility sequence in out shows
// the caret.
func caretShown(out string) bool {
	return strings.LastIndex(out, showCaretSeq) > strings.LastIndex(out, hideCaretSeq)
}

// Nothing before the TUI is typed at the caret, so from the first byte of the
// launch until the TUI paints its own it stays hidden — including after
// onboarding, which hands it back as the gateway's shell wants it.
func TestRunStreamingTerminalKeepsCaretHiddenUntilTheTUI(t *testing.T) {
	stubInteractiveLaunch(t)
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	interactiveNeedsFirstSetup = func() (bool, error) { return true, nil }
	interactiveRunOnboard = func(_ context.Context, _ io.Reader, w io.Writer) error {
		_, _ = io.WriteString(w, "\x1b[0m"+showCaretSeq)
		return nil
	}
	tuiStarted := false
	interactiveTUIRun = func(context.Context, tui.Options) error {
		tuiStarted = true
		if caretShown(out.String()) {
			t.Fatalf("the caret must still be hidden when the TUI starts, got %q", out.String())
		}
		return nil
	}

	if err := runStreamingTerminal(cmd); err != nil {
		t.Fatalf("runStreamingTerminal error: %v", err)
	}
	if !tuiStarted {
		t.Fatal("expected the TUI to start")
	}
	if !caretShown(out.String()) {
		t.Fatalf("the caret must be back when the launch ends, got %q", out.String())
	}
}

// A launch inside the forebrain data directory (or below it) is refused before
// any prompt: the data directory is not a project.
func TestRunStreamingTerminalRefusesDataDirectoryLaunch(t *testing.T) {
	stubInteractiveLaunch(t)
	dataRoot, err := home.Root()
	if err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(dataRoot, "workspace", "sub")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(inside)

	err = runStreamingTerminal(&cobra.Command{})
	if err == nil || !strings.Contains(err.Error(), "数据目录") {
		t.Fatalf("launch inside the data directory must be refused with the data-directory message, got %v", err)
	}
}

// TestRunStreamingTerminalPassesSchemaObserver pins the wiring plan 566 makes
// between the launch and the startup screen: both phases hand a working
// schema observer down, and a synthetic migration event travels through the
// same mapping the real open uses.
func TestRunStreamingTerminalPassesSchemaObserver(t *testing.T) {
	stubInteractiveLaunch(t)

	// The migrate stub is not one of stubInteractiveLaunch's saved stages:
	// save and restore it here so later tests in the package run the real
	// preflight.
	prevMigrate := interactiveMigrateLegacyHome
	t.Cleanup(func() { interactiveMigrateLegacyHome = prevMigrate })
	migrateObserved := false
	interactiveMigrateLegacyHome = func(ctx context.Context, onSchemaMigration func(state.SchemaMigrationEvent)) error {
		if onSchemaMigration == nil {
			t.Fatal("the first startup phase got no schema observer")
		}
		migrateObserved = true
		onSchemaMigration(state.SchemaMigrationEvent{
			Phase: state.SchemaPhaseUpgrading, Dialect: "sqlite",
			FromVersion: 2, ToVersion: 3, Step: 1, Steps: 1,
		})
		return nil
	}
	openObserved := false
	interactiveOpenChatSession = func(ctx context.Context, cwd string, onSchemaMigration func(state.SchemaMigrationEvent)) (*tui.ChatSession, error) {
		if onSchemaMigration == nil {
			t.Fatal("the session opener got no schema observer")
		}
		openObserved = true
		// The same mapping the launch wires in must not panic on a real
		// event shape.
		reported := tui.StartupStatusForSchema(state.SchemaMigrationEvent{
			Phase: state.SchemaPhaseCommitted, Dialect: "sqlite",
			FromVersion: 2, ToVersion: 3, Committed: true,
		})
		if reported.Phase != tui.StartupPhaseCommitted {
			t.Fatalf("StartupStatusForSchema mapped committed to %q", reported.Phase)
		}
		_ = onSchemaMigration
		return &tui.ChatSession{}, nil
	}
	tuiRan := false
	interactiveTUIRun = func(ctx context.Context, opts tui.Options) error {
		tuiRan = true
		if opts.Session == nil {
			t.Fatal("the TUI received no session")
		}
		return nil
	}

	if err := runStreamingTerminal(&cobra.Command{}); err != nil {
		t.Fatalf("runStreamingTerminal error: %v", err)
	}
	if !migrateObserved || !openObserved || !tuiRan {
		t.Fatalf("phases did not all run: migrate=%v open=%v tui=%v", migrateObserved, openObserved, tuiRan)
	}
}

// TestRunStreamingTerminalUpgradesDatabaseBeforeOnboard closes the onboarding
// gap: a home with no configuration file but an outdated state database is
// upgraded by the first startup phase, so the first-setup gate reads a
// current schema, and a non-terminal launch paints nothing.
func TestRunStreamingTerminalUpgradesDatabaseBeforeOnboard(t *testing.T) {
	stubInteractiveLaunch(t)
	root := os.Getenv("FOREBRAIN_HOME")

	dbPath := state.StateDBPath(root)
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	db, err := state.Open(ctx, dbPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, ddl := range []string{
		`ALTER TABLE fb_file_changes DROP COLUMN before_mode`,
		`ALTER TABLE fb_file_changes DROP COLUMN origin`,
		`ALTER TABLE fb_rewinds DROP COLUMN keep_paths_json`,
		`DROP TABLE fb_savepoint_gaps`,
		`PRAGMA user_version = 2`,
	} {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatalf("rewind %q: %v", ddl, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// The real preflight must have run by the time this gate fires: a
	// read-only open succeeds only on a current schema.
	gateSawCurrentSchema := false
	interactiveNeedsFirstSetup = func() (bool, error) {
		opened, err := state.OpenStateFromHomeWithOptions(ctx, root, "", &state.OpenOptions{ReadOnly: true})
		if err == nil {
			gateSawCurrentSchema = true
			_ = opened.Close()
		}
		return true, nil
	}

	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	if err := runStreamingTerminal(cmd); err != nil {
		t.Fatalf("runStreamingTerminal error: %v", err)
	}
	if !gateSawCurrentSchema {
		t.Fatal("the first-setup gate still saw an outdated schema: the preflight did not run before it")
	}
	if s := out.String(); strings.Contains(s, "\x1b[?1049h") || strings.Contains(s, "\x1b[?1049l") {
		t.Fatalf("a non-terminal launch painted a screen: %q", s)
	}
}

// TestRunStreamingTerminalSkipsPreflightOnConfiguredHome pins the complement:
// on a home with a configuration file the legacy migration opens the
// database, so the no-configuration preflight must never open it a second
// time.
func TestRunStreamingTerminalSkipsPreflightOnConfiguredHome(t *testing.T) {
	stubInteractiveLaunch(t)
	root := os.Getenv("FOREBRAIN_HOME")

	if err := os.WriteFile(filepath.Join(root, "forebrain.yaml"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	preflightRan := false
	prevUpgrade := interactiveUpgradeStateSchema
	t.Cleanup(func() { interactiveUpgradeStateSchema = prevUpgrade })
	interactiveUpgradeStateSchema = func(ctx context.Context, root string, onSchemaMigration func(state.SchemaMigrationEvent)) error {
		preflightRan = true
		return nil
	}

	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	if err := runStreamingTerminal(cmd); err != nil {
		t.Fatalf("runStreamingTerminal error: %v", err)
	}
	if preflightRan {
		t.Fatal("the no-configuration preflight ran on a configured home")
	}
	if _, err := os.Stat(state.StateDBPath(root)); err != nil {
		t.Fatalf("the legacy path did not open the database: %v", err)
	}
}
