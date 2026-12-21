// forebrain browser: install and inspect the Forebrain browser extension's
// side of the bridge — the extension copy under the home, the native-messaging
// host link Chrome starts, and the per-browser manifests (plan 547).
//
// The same file holds host mode: Chrome starts the link as a native-messaging
// host, and because argv[0] is that link's name, the forebrain binary
// dispatches into the relay before cobra reads anything.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/browser"
	"github.com/forebrain-harness/forebrain-harness/pkg/home"
	"github.com/spf13/cobra"
)

var browserCmd = &cobra.Command{
	Use:   "browser",
	Short: "Install and inspect the Forebrain browser extension bridge",
	Args:  cobra.NoArgs,
	RunE: func(*cobra.Command, []string) error {
		return fmt.Errorf("forebrain browser needs a subcommand: install, status, uninstall")
	},
}

var (
	browserInstallCmd = &cobra.Command{
		Use:   "install",
		Short: "Install the extension copy, the host link and the browser manifests for this home",
		Args:  cobra.NoArgs,
		RunE:  runBrowserInstall,
	}
	browserStatusCmd = &cobra.Command{
		Use:   "status",
		Short: "Report which pieces of the browser bridge are installed",
		Args:  cobra.NoArgs,
		RunE:  runBrowserStatus,
	}
	browserUninstallCmd = &cobra.Command{
		Use:   "uninstall",
		Short: "Remove the browser manifests, the host link and the home marker",
		Args:  cobra.NoArgs,
		RunE:  runBrowserUninstall,
	}
)

func init() {
	browserInstallCmd.Flags().String("from", "", "the built extension directory to install from (default: browser-extension beside the forebrain binary)")
	browserInstallCmd.Flags().String("browsers", "", "comma-separated browsers to write manifests for (default: every browser installed on this machine)")
	browserInstallCmd.Flags().Bool("no-open", false, "do not open the extension directory or chrome://extensions")
	browserUninstallCmd.Flags().Bool("purge", false, "also delete the installed extension copy")
	browserCmd.AddCommand(browserInstallCmd, browserStatusCmd, browserUninstallCmd)
	rootCmd.AddCommand(browserCmd)
}

// runBrowserInstall writes the extension copy, the host link, the home marker
// and the manifests for every browser this machine has.
func runBrowserInstall(cmd *cobra.Command, _ []string) error {
	out := cmd.OutOrStdout()
	root, err := home.Root()
	if err != nil {
		return err
	}
	from, _ := cmd.Flags().GetString("from")
	from = strings.TrimSpace(from)
	if from == "" {
		exe, exeErr := os.Executable()
		if exeErr != nil {
			return exeErr
		}
		from = filepath.Join(filepath.Dir(exe), "browser-extension")
		if _, statErr := os.Stat(filepath.Join(from, "manifest.json")); statErr != nil {
			return fmt.Errorf("no built extension at %s: build it first (see plan 550) or pass --from <dir>", from)
		}
	}
	browsersFlag, _ := cmd.Flags().GetString("browsers")
	var browsers []string
	for _, name := range strings.Split(browsersFlag, ",") {
		if name = strings.TrimSpace(name); name != "" {
			browsers = append(browsers, name)
		}
	}
	noOpen, _ := cmd.Flags().GetBool("no-open")
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	result, err := browser.Install(browser.InstallOptions{
		Home:     root,
		Exe:      exe,
		From:     from,
		Browsers: browsers,
		NoOpen:   noOpen,
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "installed the browser extension into %s (version %s, id %s)\n", result.ExtensionDir, result.Version, result.ExtensionID)
	fmt.Fprintf(out, "host link: %s\n", result.HostLink)
	fmt.Fprintf(out, "home marker: %s\n", result.HomeMarker)
	if len(result.Manifests) == 0 {
		fmt.Fprintln(out, "no browser on this machine has a profile directory here, so no native-messaging manifest was written")
		return nil
	}
	for _, manifest := range result.Manifests {
		fmt.Fprintf(out, "manifest for %s: %s\n", manifest.Browser, manifest.Path)
	}
	if !noOpen {
		fmt.Fprintln(out, "next: load the extension in chrome://extensions (Developer mode → Load unpacked) and pick the directory above")
	}
	return nil
}

// runBrowserStatus reports what is installed, piece by piece.
func runBrowserStatus(cmd *cobra.Command, _ []string) error {
	out := cmd.OutOrStdout()
	root, err := home.Root()
	if err != nil {
		return err
	}
	status, err := browser.Status(root)
	if err != nil {
		return err
	}
	if status.ExtensionPresent {
		fmt.Fprintf(out, "extension: %s (version %s)\n", status.ExtensionDir, status.ExtensionVersion)
	} else {
		fmt.Fprintf(out, "extension: missing (%s)\n", status.ExtensionDir)
	}
	if status.HostLinkValid {
		fmt.Fprintf(out, "host link: %s\n", status.HostLink)
	} else {
		fmt.Fprintf(out, "host link: missing or broken (%s)\n", status.HostLink)
	}
	if status.HomeMarkerHome != "" {
		fmt.Fprintf(out, "home marker: %s -> %s\n", status.HomeMarker, status.HomeMarkerHome)
	} else {
		fmt.Fprintf(out, "home marker: missing (%s)\n", status.HomeMarker)
	}
	for _, manifest := range status.Manifests {
		switch {
		case manifest.Exists && manifest.PointsToHost:
			fmt.Fprintf(out, "manifest for %s: %s\n", manifest.Browser, manifest.Path)
		case manifest.Exists:
			fmt.Fprintf(out, "manifest for %s: %s (%s)\n", manifest.Browser, manifest.Path, manifest.Err)
		default:
			fmt.Fprintf(out, "manifest for %s: missing (%s)\n", manifest.Browser, manifest.Path)
		}
	}
	return nil
}

// runBrowserUninstall removes the manifests, the host link and the home marker.
func runBrowserUninstall(cmd *cobra.Command, _ []string) error {
	out := cmd.OutOrStdout()
	root, err := home.Root()
	if err != nil {
		return err
	}
	purge, _ := cmd.Flags().GetBool("purge")
	removed, err := browser.UninstallWithOptions(root, purge)
	for _, path := range removed {
		fmt.Fprintf(out, "removed %s\n", path)
	}
	if len(removed) == 0 && err == nil {
		fmt.Fprintln(out, "nothing to remove")
	}
	return err
}

// hostMode reports whether argv0 is the native-messaging host link Chrome
// starts: the installer created it under browser.HostLinkName, and the
// forebrain binary dispatches into the relay on that name alone. Both path
// separators are recognised so a Windows-shaped path names the same link
// wherever it is tested.
func hostMode(argv0 string) bool {
	name := strings.TrimSpace(argv0)
	if idx := strings.LastIndexAny(name, `/\`); idx >= 0 {
		name = name[idx+1:]
	}
	return strings.TrimSuffix(name, ".exe") == browser.HostLinkName
}

// hostLinkPath is the link path host mode reads the home marker beside. On
// unix it is argv[0] — Chrome starts the manifest's absolute path, which is the
// link itself — because os.Executable resolves through /proc/self/exe to the
// real binary, whose directory has no marker. On Windows Chrome starts a path
// relative to the manifest, so argv[0]'s directory is not the marker's either:
// the hard link (or copy) lives in bin/, beside the marker.
func hostLinkPath() string {
	if runtime.GOOS == "windows" {
		if exe, err := os.Executable(); err == nil {
			return exe
		}
	}
	if len(os.Args) > 0 {
		return os.Args[0]
	}
	return ""
}

// runBrowserHost is the native-messaging relay: Chrome starts it with the
// extension's hello on stdin and reads the harnesses' frames from stdout, so
// stdout carries protocol frames and nothing else.
func runBrowserHost(args []string, stdin io.Reader, stdout io.Writer) int {
	origin := ""
	if len(args) > 0 {
		origin = args[0]
	}
	root, err := browser.ResolveHome(hostLinkPath())
	if err != nil {
		fmt.Fprintf(os.Stderr, "forebrain browser host: %v\n", err)
		return 1
	}
	err = browser.RunHost(context.Background(), stdin, stdout, browser.HostOptions{
		Home:    root,
		Version: home.Version,
		Origin:  origin,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "forebrain browser host: %v\n", err)
		return 1
	}
	return 0
}
