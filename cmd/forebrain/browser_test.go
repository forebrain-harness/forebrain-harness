package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/browser"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"
)

// browserTestManifestKey is the extension public key plans 547/550 pin: the
// installer reads it out of the manifest to name the extension id.
const browserTestManifestKey = "MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEA5AjAl/M5u57gyK3yF8ePZe4EKlhMkz/L+XCcip5T4Mw18J3I04gk6h6wbZC+ruIpM4eiXjtLn/rBkQBnK14aY141pHhk7hMMP6+NZuNKlm+nZmJ6yz2gvxOUGhkne6PY5FevJ6/vGfR/OyKEGg0DBJ2njZhsvURXKbNRExiXanh/YRub6axiQ0Mi5Hkc9gVFb4chBZI1RD4CmKhYAIpjeTrLgpu5A76fDl+jO8BhJHGtkwLo/0UeFlEB1ZTgl7xHSZLGz/M72uTilxg6+LmnYBU8fT7lbYYlrUlHDIBk/aO8xYv2D0HA4VSPDGYl/OD5Za5rcTd6DEIxFGHdWcZK7QIDAQAB"

// browserInstallSource lays out a minimal built extension and a fake user home
// with no browser profile directories, so an install writes no native-messaging
// manifest onto the machine running the test.
func browserInstallSource(t *testing.T) string {
	t.Helper()
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	if runtime.GOOS == "linux" {
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(userHome, ".config"))
	}
	from := filepath.Join(t.TempDir(), "dist")
	if err := os.MkdirAll(from, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"manifest_version":3,"name":"Forebrain Browser Bridge","version":"0.1.0","key":"` + browserTestManifestKey + `"}`
	if err := os.WriteFile(filepath.Join(from, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(from, "background.js"), []byte("// service worker\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return from
}

// runCommandInHome executes one forebrain command line against a fixed home,
// returning what it printed.
func runCommandInHome(t *testing.T, home string, args ...string) (string, error) {
	t.Helper()
	t.Setenv("FOREBRAIN_HOME", home)
	process.ResetResolve()
	t.Cleanup(func() {
		rootCmd.SetArgs(nil)
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
		process.ResetResolve()
		if log := telemetry.DefaultEventLog(); log != nil {
			_ = log.Close()
			telemetry.SetDefaultEventLog(nil)
		}
	})
	var buf bytes.Buffer
	rootCmd.SetOut(&buf)
	rootCmd.SetArgs(args)
	err := rootCmd.Execute()
	return buf.String(), err
}

func TestBrowserInstallCreatesExpectedTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Windows installer registers registry keys rather than writing per-browser manifests")
	}
	from := browserInstallSource(t)
	home := t.TempDir()
	out, err := runCommandInHome(t, home, "browser", "install", "--from", from, "--no-open")
	if err != nil {
		t.Fatalf("browser install: %v\n%s", err, out)
	}
	extDir := filepath.Join(home, "browser-extension")
	link := filepath.Join(extDir, "bin", browser.HostLinkName)
	target, err := os.Readlink(link)
	if err != nil {
		t.Fatalf("host link %s: %v", link, err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Clean(target) != filepath.Clean(exe) {
		t.Fatalf("host link points at %q, want the running binary %q", target, exe)
	}
	marker := filepath.Join(extDir, "bin", browser.HomeMarkerName)
	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("home marker: %v", err)
	}
	absHome, err := filepath.Abs(home)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(data)); got != absHome {
		t.Fatalf("home marker = %q, want %q", got, absHome)
	}
	if _, err := os.Stat(filepath.Join(extDir, "manifest.json")); err != nil {
		t.Fatalf("the extension copy has no manifest: %v", err)
	}
	if _, err := os.Stat(filepath.Join(extDir, "background.js")); err != nil {
		t.Fatalf("the extension copy is incomplete: %v", err)
	}
	for _, want := range []string{extDir, "0.1.0", "offdaengnilonmdlhojbjjcbnkgigaji", link} {
		if !strings.Contains(out, want) {
			t.Fatalf("install output does not name %q:\n%s", want, out)
		}
	}
}

func TestBrowserStatusPrintsPieces(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Windows installer registers registry keys rather than writing per-browser manifests")
	}
	from := browserInstallSource(t)
	home := t.TempDir()
	out, err := runCommandInHome(t, home, "browser", "status")
	if err != nil {
		t.Fatalf("browser status on a fresh home: %v", err)
	}
	if !strings.Contains(out, "missing") {
		t.Fatalf("status on a fresh home reports nothing missing:\n%s", out)
	}
	if _, err := runCommandInHome(t, home, "browser", "install", "--from", from, "--no-open"); err != nil {
		t.Fatalf("browser install: %v", err)
	}
	out, err = runCommandInHome(t, home, "browser", "status")
	if err != nil {
		t.Fatalf("browser status: %v", err)
	}
	if !strings.Contains(out, "0.1.0") {
		t.Fatalf("status does not report the installed extension version:\n%s", out)
	}
	if strings.Contains(out, "host link: missing") {
		t.Fatalf("status reports the host link missing right after install:\n%s", out)
	}
	if strings.Contains(out, "home marker: missing") {
		t.Fatalf("status reports the home marker missing right after install:\n%s", out)
	}

	out, err = runCommandInHome(t, home, "browser", "uninstall")
	if err != nil {
		t.Fatalf("browser uninstall: %v", err)
	}
	if !strings.Contains(out, "removed") {
		t.Fatalf("uninstall removed nothing:\n%s", out)
	}
	if _, err := os.Lstat(filepath.Join(home, "browser-extension", "bin", browser.HostLinkName)); !os.IsNotExist(err) {
		t.Fatalf("host link survived uninstall: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "browser-extension", "manifest.json")); err != nil {
		t.Fatalf("uninstall removed the extension copy without --purge: %v", err)
	}
}

func TestHostModeDetectsLinkName(t *testing.T) {
	for _, argv0 := range []string{
		"forebrain-browser-host",
		"/Users/x/.forebrain/browser-extension/bin/forebrain-browser-host",
		`C:\Users\x\.forebrain\browser-extension\bin\forebrain-browser-host.exe`,
	} {
		if !hostMode(argv0) {
			t.Errorf("hostMode(%q) = false, want true", argv0)
		}
	}
	for _, argv0 := range []string{"forebrain", "/usr/local/bin/forebrain", "forebrain-browser", "forebrain-browser-install"} {
		if hostMode(argv0) {
			t.Errorf("hostMode(%q) = true, want false", argv0)
		}
	}
}

func TestRunBrowserHostExitsOnStdinEOF(t *testing.T) {
	// The host scans $FOREBRAIN_HOME/run/browser; a test must never look at the
	// real home's records.
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	var out bytes.Buffer
	if code := runBrowserHost(nil, strings.NewReader(""), &out); code != 0 {
		t.Fatalf("runBrowserHost exit code = %d, want 0", code)
	}
	if out.Len() != 0 {
		t.Fatalf("host wrote %d bytes to stdout with no harness connected: %q", out.Len(), out.String())
	}
}
