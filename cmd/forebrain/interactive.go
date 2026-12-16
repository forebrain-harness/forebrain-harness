package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/cardview"
	"github.com/forebrain-harness/forebrain-harness/pkg/home"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tui"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func printNonInteractiveHint(w io.Writer) {
	_, _ = fmt.Fprintln(w, "forebrain: stdin/stdout must be a terminal; use `forebrain gateway start` for the gateway service or run `forebrain --help`.")
}

var interactiveRunner = runStreamingTerminal
var interactiveIsTerminal = func(f *os.File) bool {
	return f != nil && term.IsTerminal(int(f.Fd()))
}
var interactiveNeedsFirstSetup = tui.NeedsFirstSetup
var onboardRunner = tui.RunOnboarding
var interactiveRunOnboard = onboardRunner
var interactiveStartupConfigError = tui.StartupConfigError

// interactiveMigrateLegacyHome runs the pre-plan-268 migrations before the
// startup gate judges the configuration: a home that kept its model key in .env
// reads as keyless until they have run (plan 268).
var interactiveMigrateLegacyHome = func(ctx context.Context) error {
	root, err := home.Root()
	if err != nil {
		return err
	}
	cfgPath, err := home.ResolveConfigPath(root)
	if err != nil {
		return nil
	}
	if err := process.MigrateLegacyHome(ctx, root, cfgPath); err != nil {
		return err
	}
	process.ResetResolve()
	return nil
}
var interactiveOpenChatSession = func(ctx context.Context, cwd string) (*tui.ChatSession, error) {
	// The session composes its own configuration from the file's startup
	// sections and the database's runtime sections (plan 187); handing
	// Resolve()'s file copy in would bypass exactly that. The card renderer
	// (plan 521C) is this command's injection: the composition edge is where
	// pkg/cardview enters the process, so the terminal and the gateway both
	// serve facts-first cards from one wiring.
	return tui.OpenChatSessionForProjectCards(ctx, cwd, cardview.StepCards{})
}
var interactiveTUIRun = tui.Run

func runInteractive(cmd *cobra.Command) error {
	return interactiveRunner(cmd)
}

func runStreamingTerminal(cmd *cobra.Command) error {
	return runStreamingTerminalWithInitialSessionID(cmd, "")
}

func runStreamingTerminalWithInitialSessionID(cmd *cobra.Command, initialSessionID string) error {
	if cmd == nil {
		return fmt.Errorf("nil command")
	}
	if !interactiveIsTerminal(os.Stdin) || !interactiveIsTerminal(os.Stdout) {
		return fmt.Errorf("stdin/stdout must be a terminal")
	}
	root, err := home.Root()
	if err != nil {
		return err
	}
	// The directory the TUI starts in is its project (R2). It is resolved and
	// validated before anything else — the session, and the onboarding wizard
	// that may still precede the TUI — so a launch the project model cannot
	// accept stops here, and every prompt and session that follows speaks
	// about this exact directory rather than a .git ancestor it would
	// otherwise walk up to.
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	launchRoot, err := state.ValidateProjectRoot(root, cwd)
	if err != nil {
		return launchDirRefusal(err)
	}
	caret := hideLaunchCaret(cmd.OutOrStdout())
	defer caret.restore()
	restoreLog := tui.RedirectProcessLoggingForTUI(root)
	defer restoreLog()
	// The .env a pre-plan-268 home kept its values in is retired by the
	// migrations, and the gates below judge the configuration before anything
	// opens one (plan 268).
	if err := interactiveMigrateLegacyHome(cmd.Context()); err != nil {
		return err
	}
	if needs, err := interactiveNeedsFirstSetup(); err != nil {
		return err
	} else if needs {
		if err := interactiveRunOnboard(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout()); err != nil {
			return err
		}
		// Onboarding is the gateway's first-run setup too, so it ends by
		// handing the caret back as a shell wants it. This launch is not
		// over: the TUI is still to come.
		caret.hide()
		process.ResetResolve()
	}
	// Pre-warm the runtime config cache so the subsequent OpenChatSession call
	// shares the same loaded config instead of parsing forebrain.yaml a second time.
	// The cached result also seeds the global model catalog.
	if err := interactiveStartupConfigError(); err != nil {
		return err
	}
	slog.Info("opening chat session for streaming terminal")
	sess, err := interactiveOpenChatSession(cmd.Context(), launchRoot)
	if err != nil {
		return err
	}
	defer sess.Close()
	// A resume adopts the resumed conversation's own project, refusing one
	// that belongs to a different directory so a conversation never continues
	// as the wrong project. A fresh launch registers its directory inside the
	// TUI, after the trust question there is answered.
	if resumeID := strings.TrimSpace(initialSessionID); resumeID != "" {
		if err := sess.ResumeOnLaunchProject(cmd.Context(), resumeID); err != nil {
			return resumeRefusal(err)
		}
	}
	// Typed input is tenant data: it is what the operator said to *this*
	// primary agent. It hangs off the agent workspace root like the other
	// per-agent stores, never off the shared home.
	workspaceRoot := strings.TrimSpace(sess.StateRoot())
	if workspaceRoot == "" {
		workspaceRoot = filepath.Join(root, home.WorkspaceDirName)
	}
	caret.handOff()
	return interactiveTUIRun(cmd.Context(), tui.Options{
		In:               cmd.InOrStdin(),
		Out:              cmd.OutOrStdout(),
		Err:              cmd.ErrOrStderr(),
		Session:          sess,
		InitialSessionID: strings.TrimSpace(initialSessionID),
		Banner:           "Forebrain Harness",
		Version:          home.Version,
		InputHistoryPath: filepath.Join(workspaceRoot, "state", "cli-input-history.txt"),
		WorkingDirectory: launchRoot,
		Home:             root,
		WorkspaceRoot:    workspaceRoot,
	})
}

// launchDirRefusal renders a launch whose directory the project model cannot
// accept. The messages are Chinese because the interactive surface speaks
// Chinese to its operator; the underlying validation errors stay English, the
// wording the project API reports. The returned error both prints to stderr
// and ends the process non-zero through the root command.
func launchDirRefusal(err error) error {
	switch {
	case errors.Is(err, state.ErrProjectRootIsHome), errors.Is(err, state.ErrProjectRootInsideHome):
		return errors.New("不能在 forebrain 的数据目录里启动，请到项目目录下运行。")
	case errors.Is(err, state.ErrProjectRootFilesystem):
		return errors.New("不能在文件系统根目录启动，请到项目目录下运行。")
	default:
		return err
	}
}

// resumeRefusal renders a resume the project model refuses. Each refusal names
// the project and, where it helps, the command that would work.
func resumeRefusal(err error) error {
	var foreign tui.ErrResumeForeignProject
	if errors.As(err, &foreign) {
		return fmt.Errorf("这个对话属于项目 %s（%s），请在该目录运行：forebrain resume <id>。",
			strings.TrimSpace(foreign.Name), strings.TrimSpace(foreign.Root))
	}
	var missing tui.ErrResumeProjectMissing
	if errors.As(err, &missing) {
		return fmt.Errorf("这个对话所在的目录已不存在：%s。无法继续。", strings.TrimSpace(missing.Root))
	}
	var none tui.ErrResumeNoProject
	if errors.As(err, &none) {
		return errors.New("这个对话属于技能工坊，请在网页端打开。")
	}
	return err
}

// Caret visibility (DECTCEM).
const (
	hideCaretSeq = "\x1b[?25l"
	showCaretSeq = "\x1b[?25h"
)

// launchCaret keeps the terminal caret hidden for the part of an interactive
// launch that runs before the TUI paints its own. Onboarding draws its own
// caret and opening the session takes no input, so a bare caret blinking
// under the last prompt only claims the terminal wants typing when it does
// not.
//
// Hiding it obliges the launch to bring it back on every way out. A return
// does so through restore. An interrupt while the terminal is still cooked
// would end the process with the shell left caretless, so one is caught and
// ended the same way until the TUI, which handles interrupts itself, takes
// the terminal.
type launchCaret struct {
	out     io.Writer
	intr    chan os.Signal
	handoff sync.Once
}

func hideLaunchCaret(out io.Writer) *launchCaret {
	c := &launchCaret{out: out, intr: make(chan os.Signal, 1)}
	c.hide()
	signal.Notify(c.intr, os.Interrupt)
	go func() {
		if _, ok := <-c.intr; ok {
			c.show()
			os.Exit(130)
		}
	}()
	return c
}

func (c *launchCaret) hide() { _, _ = io.WriteString(c.out, hideCaretSeq) }

func (c *launchCaret) show() { _, _ = io.WriteString(c.out, showCaretSeq) }

// handOff stops the launch's interrupt handling, leaving the TUI's own as
// the only one. The caret stays hidden for the TUI to paint its own.
func (c *launchCaret) handOff() {
	c.handoff.Do(func() {
		signal.Stop(c.intr)
		close(c.intr)
	})
}

// restore ends the launch's hold on the caret, however the launch ends.
func (c *launchCaret) restore() {
	c.handOff()
	c.show()
}
