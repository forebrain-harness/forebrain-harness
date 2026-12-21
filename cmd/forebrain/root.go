package main

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/home"
	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/tui"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var globalHome string
var globalYOLO bool
var rootIsTerminal = func(f *os.File) bool {
	return f != nil && term.IsTerminal(int(f.Fd()))
}

var rootCmd = &cobra.Command{
	Use:           "forebrain",
	Short:         "Forebrain Harness interactive agent",
	Args:          cobra.NoArgs,
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE:          rootMainRun,
}

func Execute() {
	// Chrome launches the native-messaging host by the link forebrain browser
	// install created (plan 547): argv[0] is that link's name, argv[1] the
	// calling extension's origin. Host mode speaks only protocol frames on
	// stdout, so it must run before cobra touches anything.
	if hostMode(os.Args[0]) {
		os.Exit(runBrowserHost(os.Args[1:], os.Stdin, os.Stdout))
	}
	rootCmd.Version = home.Version
	rootCmd.SetVersionTemplate("{{.Version}}\n")
	err := rootCmd.Execute()
	// The shell diff capture keeps a private git repository per work tree for
	// the process's lifetime; releasing it here is what keeps a CLI run from
	// leaving one behind (the sweep only covers crashed processes).
	tool.CloseShellDiffRepos()
	if err == nil {
		return
	}
	if errors.Is(err, tui.ErrCancelled) {
		return
	}
	rh := ""
	if root, derr := home.Root(); derr == nil {
		rh = root
	}
	telemetry.ErrorThenFprintln(rh, os.Stderr, err, "cmd/forebrain rootCmd.Execute")
	os.Exit(1)
}

func init() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: defaultSlogLevel()})))
	rootCmd.CompletionOptions.DisableDefaultCmd = true
	// Cobra requires a help-command placeholder when subcommands exist. Keep
	// the --help flag as the only public help entrypoint and hide the placeholder
	// behind a non-public name that always fails if invoked directly.
	rootCmd.SetHelpCommand(&cobra.Command{
		Use:    "__help",
		Hidden: true,
		RunE: func(*cobra.Command, []string) error {
			return fmt.Errorf("unknown command %q for %q", "__help", "forebrain")
		},
	})
	rootCmd.PersistentFlags().StringVar(&globalHome, "home", "", "data root directory (sets FOREBRAIN_HOME)")
	rootCmd.PersistentFlags().BoolVar(&globalYOLO, "yolo", false, "bypass tool approvals and force danger-full-access execution for executable tools")
	rootCmd.PersistentPreRunE = prepPersistentHome
}

func defaultSlogLevel() slog.Level {
	for _, env := range []string{"LOG_LEVEL", "FOREBRAIN_LOG_LEVEL"} {
		switch strings.ToLower(strings.TrimSpace(os.Getenv(env))) {
		case "error":
			return slog.LevelError
		case "warn", "warning":
			return slog.LevelWarn
		case "info":
			return slog.LevelInfo
		case "debug":
			return slog.LevelDebug
		}
	}
	return slog.LevelDebug
}

func rootMainRun(cmd *cobra.Command, _ []string) error {
	tty := rootIsTerminal(os.Stdin) && rootIsTerminal(os.Stdout)
	if !tty {
		printNonInteractiveHint(cmd.ErrOrStderr())
		return fmt.Errorf("non-interactive")
	}
	return runInteractive(cmd)
}

func prepPersistentHome(cmd *cobra.Command, args []string) error {
	if globalHome != "" {
		if err := os.Setenv("FOREBRAIN_HOME", globalHome); err != nil {
			return err
		}
	}
	root, err := home.Root()
	if err != nil {
		return err
	}
	if err := os.Setenv("FOREBRAIN_HOME", root); err != nil {
		return err
	}
	if globalYOLO {
		if err := os.Setenv("FOREBRAIN_YOLO", "1"); err != nil {
			return err
		}
	}
	// The event log is opened once per process and every later writer replaces
	// its source rather than its file: OpenEventLog creates the file on the
	// first record, so a command that never logs leaves none behind. The
	// terminal keeps the console format it always had; the log is the second
	// destination, not a replacement (plan 285).
	//
	// The log replaced here is closed: a process runs one command, but a test
	// process runs many against fresh homes, and an unclosed log keeps its
	// home's files open — which Windows cannot remove.
	if prev := telemetry.DefaultEventLog(); prev != nil {
		_ = prev.Close()
	}
	telemetry.SetDefaultEventLog(telemetry.OpenEventLog(root, "cli"))
	slog.SetDefault(slog.New(telemetry.NewFanoutHandler(
		stderrLogHandler(defaultSlogLevel(), true),
		telemetry.NewEventHandler(telemetry.DefaultEventLog(), defaultSlogLevel()),
	)))
	return nil
}
