package browser

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// pinnedManifestKey is the extension public key plans 547/550 pin: the
// manifest `key` whose extension id every allowed_origins names.
const pinnedManifestKey = "MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEA5AjAl/M5u57gyK3yF8ePZe4EKlhMkz/L+XCcip5T4Mw18J3I04gk6h6wbZC+ruIpM4eiXjtLn/rBkQBnK14aY141pHhk7hMMP6+NZuNKlm+nZmJ6yz2gvxOUGhkne6PY5FevJ6/vGfR/OyKEGg0DBJ2njZhsvURXKbNRExiXanh/YRub6axiQ0Mi5Hkc9gVFb4chBZI1RD4CmKhYAIpjeTrLgpu5A76fDl+jO8BhJHGtkwLo/0UeFlEB1ZTgl7xHSZLGz/M72uTilxg6+LmnYBU8fT7lbYYlrUlHDIBk/aO8xYv2D0HA4VSPDGYl/OD5Za5rcTd6DEIxFGHdWcZK7QIDAQAB"

const pinnedExtensionID = "offdaengnilonmdlhojbjjcbnkgigaji"

func TestExtensionIDMatchesPinnedKey(t *testing.T) {
	got, err := ExtensionID(pinnedManifestKey)
	if err != nil {
		t.Fatalf("ExtensionID: %v", err)
	}
	if got != pinnedExtensionID {
		t.Fatalf("ExtensionID = %q, want %q", got, pinnedExtensionID)
	}
	if _, err := ExtensionID(""); err == nil {
		t.Fatal("ExtensionID accepted an empty key")
	}
	if _, err := ExtensionID("not base64 !!"); err == nil {
		t.Fatal("ExtensionID accepted a key that is not base64")
	}
}

// installFixture lays out a fake user home with Chrome and Edge installed, an
// extension build to install from, and a forebrain binary to link to.
type installFixture struct {
	home      string
	extension string
	exe       string
}

func newInstallFixture(t *testing.T) installFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the Windows installer registers registry keys and writes one manifest under the home")
	}
	root := shortTempDir(t)
	userHome := filepath.Join(root, "user")
	appSupport := filepath.Join(userHome, "Library", "Application Support")
	if runtime.GOOS == "linux" {
		appSupport = filepath.Join(userHome, ".config")
	}
	t.Setenv("HOME", userHome)
	if runtime.GOOS == "linux" {
		t.Setenv("XDG_CONFIG_HOME", appSupport)
	}
	for _, dir := range []string{"Google/Chrome", "Microsoft Edge"} {
		if err := os.MkdirAll(filepath.Join(appSupport, filepath.FromSlash(dir)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	extension := filepath.Join(root, "dist")
	if err := os.MkdirAll(extension, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"manifest_version":3,"name":"Forebrain Browser Bridge","version":"0.1.0","key":"` + pinnedManifestKey + `"}`
	if err := os.WriteFile(filepath.Join(extension, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extension, "background.js"), []byte("// service worker\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(root, "forebrain")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return installFixture{home: filepath.Join(root, "forebrain-home"), extension: extension, exe: exe}
}

func TestInstallWritesManifestsOnlyForPresentBrowsers(t *testing.T) {
	fx := newInstallFixture(t)
	before := runOpener
	runOpener = func(string, ...string) error {
		t.Fatal("NoOpen was set but the installer opened something")
		return nil
	}
	t.Cleanup(func() { runOpener = before })

	res, err := Install(InstallOptions{Home: fx.home, Exe: fx.exe, From: fx.extension, NoOpen: true})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if res.ExtensionID != pinnedExtensionID {
		t.Fatalf("ExtensionID = %q, want %q", res.ExtensionID, pinnedExtensionID)
	}
	if res.Version != "0.1.0" {
		t.Fatalf("Version = %q, want 0.1.0", res.Version)
	}
	if len(res.Manifests) != 2 {
		t.Fatalf("wrote %d manifests (%+v), want one for Chrome and one for Edge", len(res.Manifests), res.Manifests)
	}
	gotBrowsers := []string{res.Manifests[0].Browser, res.Manifests[1].Browser}
	if gotBrowsers[0] != "chrome" || gotBrowsers[1] != "edge" {
		t.Fatalf("manifest browsers = %v, want chrome and edge", gotBrowsers)
	}
	wantLink := filepath.Join(fx.home, "browser-extension", "bin", HostLinkName)
	for _, written := range res.Manifests {
		data, err := os.ReadFile(written.Path)
		if err != nil {
			t.Fatalf("read %s: %v", written.Path, err)
		}
		var body nativeHostManifest
		if err := json.Unmarshal(data, &body); err != nil {
			t.Fatalf("manifest %s is not JSON: %v", written.Path, err)
		}
		if body.Name != HostName || body.Type != "stdio" || body.Description != "Forebrain Harness browser bridge" {
			t.Fatalf("manifest %s = %+v", written.Path, body)
		}
		if !filepath.IsAbs(body.Path) || filepath.Clean(body.Path) != filepath.Clean(wantLink) {
			t.Fatalf("manifest path = %q, want the absolute host link %q", body.Path, wantLink)
		}
		if len(body.AllowedOrigins) != 1 || body.AllowedOrigins[0] != "chrome-extension://"+pinnedExtensionID+"/" {
			t.Fatalf("allowed_origins = %v", body.AllowedOrigins)
		}
		if !strings.HasSuffix(written.Path, filepath.Join("NativeMessagingHosts", HostName+".json")) {
			t.Fatalf("manifest written to %s, want <browser dir>/NativeMessagingHosts/%s.json", written.Path, HostName)
		}
	}
	// The extension's own files were copied into the home.
	if _, err := os.Stat(filepath.Join(fx.home, "browser-extension", "background.js")); err != nil {
		t.Fatalf("extension copy is incomplete: %v", err)
	}
}

func TestInstallHostLinkResolvesToExe(t *testing.T) {
	fx := newInstallFixture(t)
	res, err := Install(InstallOptions{Home: fx.home, Exe: fx.exe, From: fx.extension, NoOpen: true})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	wantLink := filepath.Join(fx.home, "browser-extension", "bin", HostLinkName)
	if res.HostLink != wantLink {
		t.Fatalf("HostLink = %q, want %q", res.HostLink, wantLink)
	}
	target, err := os.Readlink(res.HostLink)
	if err != nil {
		t.Fatalf("Readlink: %v", err)
	}
	if filepath.Clean(target) != filepath.Clean(fx.exe) {
		t.Fatalf("host link resolves to %q, want %q", target, fx.exe)
	}
	info, err := os.Stat(res.HostLink)
	if err != nil {
		t.Fatalf("stat host link: %v", err)
	}
	if info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("host link mode = %o, want the binary executable", info.Mode().Perm())
	}
}

func TestInstallWritesHomeMarker(t *testing.T) {
	fx := newInstallFixture(t)
	res, err := Install(InstallOptions{Home: fx.home, Exe: fx.exe, From: fx.extension, NoOpen: true})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	wantMarker := filepath.Join(fx.home, "browser-extension", "bin", HomeMarkerName)
	if res.HomeMarker != wantMarker {
		t.Fatalf("HomeMarker = %q, want %q", res.HomeMarker, wantMarker)
	}
	data, err := os.ReadFile(wantMarker)
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	wantHome, err := filepath.Abs(fx.home)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(data)); got != wantHome {
		t.Fatalf("marker = %q, want %q", got, wantHome)
	}
	info, err := os.Stat(wantMarker)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("marker mode = %o, want 600", mode)
	}
	// The host resolves its home from the marker, with no FOREBRAIN_HOME set.
	t.Setenv("FOREBRAIN_HOME", "")
	got, err := ResolveHome(res.HostLink)
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	if got != wantHome {
		t.Fatalf("ResolveHome = %q, want %q", got, wantHome)
	}
}

func TestInstallIsIdempotent(t *testing.T) {
	fx := newInstallFixture(t)
	first, err := Install(InstallOptions{Home: fx.home, Exe: fx.exe, From: fx.extension, NoOpen: true})
	if err != nil {
		t.Fatalf("first Install: %v", err)
	}
	second, err := Install(InstallOptions{Home: fx.home, Exe: fx.exe, From: fx.extension, NoOpen: true})
	if err != nil {
		t.Fatalf("second Install: %v", err)
	}
	if len(first.Manifests) != len(second.Manifests) || second.HostLink != first.HostLink || second.ExtensionID != first.ExtensionID {
		t.Fatalf("second install differs:\nfirst  %+v\nsecond %+v", first, second)
	}
	target, err := os.Readlink(second.HostLink)
	if err != nil || filepath.Clean(target) != filepath.Clean(fx.exe) {
		t.Fatalf("host link after reinstall = %q, %v", target, err)
	}
	if info, err := os.Stat(filepath.Join(fx.home, "browser-extension", "manifest.json")); err != nil || info.IsDir() {
		t.Fatalf("extension manifest after reinstall: %v", err)
	}
}

func TestUninstallRemovesManifestsAndLink(t *testing.T) {
	fx := newInstallFixture(t)
	res, err := Install(InstallOptions{Home: fx.home, Exe: fx.exe, From: fx.extension, NoOpen: true})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	removed, err := Uninstall(fx.home)
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if len(removed) != len(res.Manifests)+2 {
		t.Fatalf("removed %d paths (%v), want the %d manifests, the link and the marker", len(removed), removed, len(res.Manifests))
	}
	for _, written := range res.Manifests {
		if _, err := os.Stat(written.Path); !os.IsNotExist(err) {
			t.Fatalf("manifest %s survived Uninstall: %v", written.Path, err)
		}
	}
	if _, err := os.Stat(res.HostLink); !os.IsNotExist(err) {
		t.Fatalf("host link survived Uninstall: %v", err)
	}
	if _, err := os.Stat(res.HomeMarker); !os.IsNotExist(err) {
		t.Fatalf("home marker survived Uninstall: %v", err)
	}
	// The extension copy stays: the user may still have it loaded.
	if _, err := os.Stat(filepath.Join(fx.home, "browser-extension", "manifest.json")); err != nil {
		t.Fatalf("Uninstall removed the extension copy: %v", err)
	}
	if _, err := UninstallWithOptions(fx.home, true); err != nil {
		t.Fatalf("purge Uninstall: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fx.home, "browser-extension")); !os.IsNotExist(err) {
		t.Fatalf("purge kept the extension copy: %v", err)
	}
}

func TestStatusReportsMissingPieces(t *testing.T) {
	fx := newInstallFixture(t)
	before, err := Status(fx.home)
	if err != nil {
		t.Fatalf("Status before install: %v", err)
	}
	if before.ExtensionPresent || before.HostLinkValid || before.ExtensionVersion != "" {
		t.Fatalf("fresh home already reports pieces: %+v", before)
	}
	for _, manifest := range before.Manifests {
		if manifest.Exists {
			t.Fatalf("fresh home reports %s's manifest at %s", manifest.Browser, manifest.Path)
		}
	}

	res, err := Install(InstallOptions{Home: fx.home, Exe: fx.exe, From: fx.extension, NoOpen: true})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if _, err := Uninstall(fx.home); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	// Re-install so the status describes a complete install, and break one
	// piece to check it is reported as missing rather than silently passed.
	if _, err := Install(InstallOptions{Home: fx.home, Exe: fx.exe, From: fx.extension, NoOpen: true}); err != nil {
		t.Fatalf("reinstall: %v", err)
	}
	if err := os.Remove(res.Manifests[0].Path); err != nil {
		t.Fatal(err)
	}
	after, err := Status(fx.home)
	if err != nil {
		t.Fatalf("Status after install: %v", err)
	}
	if !after.ExtensionPresent || after.ExtensionVersion != "0.1.0" {
		t.Fatalf("extension after install = %+v", after)
	}
	if !after.HostLinkValid {
		t.Fatalf("host link reported invalid after install: %+v", after)
	}
	if after.HomeMarkerHome == "" {
		t.Fatalf("home marker not reported after install: %+v", after)
	}
	seen := map[string]ManifestStatus{}
	for _, manifest := range after.Manifests {
		seen[manifest.Browser] = manifest
	}
	if seen["chrome"].Exists {
		t.Fatalf("chrome manifest reported present after it was removed: %+v", seen["chrome"])
	}
	if !seen["edge"].Exists || !seen["edge"].PointsToHost {
		t.Fatalf("edge manifest = %+v, want present and pointing at the host link", seen["edge"])
	}
	if after.ExtensionDir != res.ExtensionDir {
		t.Fatalf("ExtensionDir = %q, want %q", after.ExtensionDir, res.ExtensionDir)
	}
}
