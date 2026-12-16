package main

import (
	"os"
	"os/signal"
	"syscall"

	"github.com/forebrain-harness/forebrain-harness/pkg/appserver"
	"github.com/forebrain-harness/forebrain-harness/pkg/cardview"
	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(appServerCmd)
}

// appServerCmd is the per-window backend the VS Code extension spawns: one
// process per window, driven by framed JSON-RPC on stdin and answered on
// stdout, killed with the window.
var appServerCmd = &cobra.Command{
	Use:   "app-server",
	Short: "Serve one window's forebrain core over stdio",
	Args:  cobra.NoArgs,
	RunE:  runAppServerE,
}

func runAppServerE(cmd *cobra.Command, _ []string) error {
	ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	err := appserver.Serve(ctx, cmd.InOrStdin(), cmd.OutOrStdout(), appserver.Options{
		// The card renderer (plan 521C) is this command's injection: the
		// composition edge is where pkg/cardview enters the process, so a
		// window's notifications are facts-first like every other surface's.
		StepCards: cardview.StepCards{},
	})
	if err != nil && ctx.Err() != nil {
		// A signal that lands during startup cancels the context the build is
		// using; that is a clean shutdown, not a failure to report.
		return nil
	}
	return err
}
