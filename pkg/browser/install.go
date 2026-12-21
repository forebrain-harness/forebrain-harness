// Installing the browser bridge: the extension directory under the home, the
// host link Chrome starts, the home marker beside it, and the native-messaging
// manifests the browsers read — written only for the browsers that are actually
// installed on this machine.
package browser

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// browserSpec is one browser's user-data directory and Windows registry key,
// per official documentation. A browser whose directory is absent on this
// machine gets no manifest.
type browserSpec struct {
	Name       string `json:"name"`
	MacDir     string `json:"macDir,omitempty"`
	LinuxDir   string `json:"linuxDir,omitempty"`
	WindowsDir string `json:"windowsDir,omitempty"`
	WindowsReg string `json:"windowsReg,omitempty"`
}

// browserSpecs is the closed set of browsers the installer knows. The table is
// the official layout of each browser's profile directory (and, on Windows, the
// registry key Chrome documents for native messaging hosts).
var browserSpecs = []browserSpec{
	{
		Name: "chrome", MacDir: "Google/Chrome", LinuxDir: "google-chrome",
		WindowsDir: "Google/Chrome/User Data", WindowsReg: `Software\Google\Chrome\NativeMessagingHosts`,
	},
	{
		Name: "edge", MacDir: "Microsoft Edge", LinuxDir: "microsoft-edge",
		WindowsDir: "Microsoft/Edge/User Data", WindowsReg: `Software\Microsoft\Edge\NativeMessagingHosts`,
	},
	{
		Name: "chromium", MacDir: "Chromium", LinuxDir: "chromium",
		WindowsDir: "Chromium/User Data", WindowsReg: `Software\Chromium\NativeMessagingHosts`,
	},
	{
		Name: "brave", MacDir: "BraveSoftware/Brave-Browser", LinuxDir: "BraveSoftware/Brave-Browser",
		WindowsDir: "BraveSoftware/Brave-Browser/User Data", WindowsReg: `Software\BraveSoftware\Brave-Browser\NativeMessagingHosts`,
	},
	{
		// Arc has no Linux or Windows native-messaging manifest to write.
		Name: "arc", MacDir: "Arc/User Data",
	},
	{
		Name: "vivaldi", MacDir: "Vivaldi", LinuxDir: "vivaldi",
		WindowsDir: "Vivaldi/User Data", WindowsReg: `Software\Vivaldi\NativeMessagingHosts`,
	},
}

// dir returns the browser's profile-directory path relative to the platform's
// user directory, or "" when this platform has none for it.
func (s browserSpec) dir(goos string) string {
	switch goos {
	case "windows":
		return s.WindowsDir
	case "darwin":
		return s.MacDir
	default:
		return s.LinuxDir
	}
}

// userDataDir is the browser's profile directory for the current user.
func (s browserSpec) userDataDir(goos, userRoot string) string {
	rel := s.dir(goos)
	if rel == "" || strings.TrimSpace(userRoot) == "" {
		return ""
	}
	return filepath.Join(userRoot, filepath.FromSlash(rel))
}

// Browser is one browser the installer can write a manifest for.
type Browser struct {
	// Name is chrome, edge, chromium, brave, arc or vivaldi.
	Name string
}

// BrowserNames lists every browser the installer knows, in table order.
func BrowserNames() []string {
	out := make([]string, 0, len(browserSpecs))
	for _, spec := range browserSpecs {
		out = append(out, spec.Name)
	}
	return out
}

func browserSpecByName(name string) (browserSpec, bool) {
	for _, spec := range browserSpecs {
		if strings.EqualFold(spec.Name, strings.TrimSpace(name)) {
			return spec, true
		}
	}
	return browserSpec{}, false
}

// ManifestPath is one native-messaging manifest the installer wrote (or, for
// uninstall, removed).
type ManifestPath struct {
	Path    string `json:"path"`
	Browser string `json:"browser"`
}

// InstallOptions tells Install what to install and where from.
type InstallOptions struct {
	// Home is the forebrain home the extension directory and host link go
	// under.
	Home string
	// Exe is the absolute path of the running forebrain binary: the host link
	// points at it (Chrome dispatches into host mode on the link's name).
	Exe string
	// From is the extension's built directory (the one holding manifest.json).
	From string
	// Browsers limits which browsers get a manifest; empty means every browser
	// installed on this machine.
	Browsers []string
	// NoOpen skips opening the extension directory and chrome://extensions.
	NoOpen bool
}

// InstallResult is what Install did.
type InstallResult struct {
	// ExtensionDir is <home>/browser-extension.
	ExtensionDir string `json:"extensionDir"`
	// HostLink is <home>/browser-extension/bin/forebrain-browser-host.
	HostLink string `json:"hostLink"`
	// HomeMarker is the file the host reads to find the home it belongs to.
	HomeMarker string `json:"homeMarker"`
	// ExtensionID is the extension's identity, which allowed_origins names.
	ExtensionID string `json:"extensionId"`
	// Version is the extension manifest's version.
	Version string `json:"version"`
	// Manifests are the native-messaging manifests written.
	Manifests []ManifestPath `json:"manifests"`
	// Opened are the things the installer tried to open for the user.
	Opened []string `json:"opened,omitempty"`
}

// extensionManifest is the part of the extension's manifest.json the installer
// reads.
type extensionManifest struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Key     string `json:"key"`
}

// nativeHostManifest is the native-messaging host manifest every browser
// reads.
type nativeHostManifest struct {
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Path           string   `json:"path"`
	Type           string   `json:"type"`
	AllowedOrigins []string `json:"allowed_origins"`
}

// ExtensionID computes the Chrome extension id a manifest `key` names: the
// public key's DER bytes, hashed with sha256, the first 16 bytes written as
// hex with each digit mapped 0-9a-f → a-p.
func ExtensionID(manifestKey string) (string, error) {
	key := strings.TrimSpace(manifestKey)
	if key == "" {
		return "", errors.New("browser: the extension manifest carries no key")
	}
	der, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		return "", fmt.Errorf("browser: the extension key is not base64: %w", err)
	}
	sum := sha256.Sum256(der)
	id := make([]byte, 0, 32)
	for _, b := range sum[:16] {
		id = append(id, 'a'+(b>>4), 'a'+(b&0x0f))
	}
	return string(id), nil
}

// hostLinkFileName is the link's name with the platform's executable suffix.
func hostLinkFileName() string {
	if runtime.GOOS == "windows" {
		return HostLinkName + ".exe"
	}
	return HostLinkName
}

// ExtensionDir is where a home keeps its installed extension copy.
func ExtensionDir(home string) string {
	return filepath.Join(strings.TrimSpace(home), "browser-extension")
}

// Install writes the extension copy, the host link, the home marker and the
// native-messaging manifests. It is idempotent: running it again refreshes
// every piece and leaves any browser it cannot see alone.
func Install(opt InstallOptions) (InstallResult, error) {
	var result InstallResult
	home := strings.TrimSpace(opt.Home)
	if home == "" {
		return result, errors.New("browser: install needs a home directory")
	}
	absHome, err := filepath.Abs(home)
	if err != nil {
		return result, err
	}
	from := strings.TrimSpace(opt.From)
	if from == "" {
		return result, errors.New("browser: install needs the extension directory to install from")
	}
	absFrom, err := filepath.Abs(from)
	if err != nil {
		return result, err
	}
	manifest, err := readExtensionManifest(filepath.Join(absFrom, "manifest.json"))
	if err != nil {
		return result, err
	}
	if strings.TrimSpace(manifest.Version) == "" {
		return result, fmt.Errorf("browser: %s names no version", filepath.Join(absFrom, "manifest.json"))
	}
	extensionID, err := ExtensionID(manifest.Key)
	if err != nil {
		return result, err
	}
	exe := strings.TrimSpace(opt.Exe)
	if exe == "" {
		return result, errors.New("browser: install needs the forebrain binary's path")
	}
	absExe, err := filepath.Abs(exe)
	if err != nil {
		return result, err
	}
	if _, statErr := os.Stat(absExe); statErr != nil {
		return result, fmt.Errorf("browser: the forebrain binary %s is not there: %w", absExe, statErr)
	}

	extDir := ExtensionDir(absHome)
	if filepath.Clean(absFrom) != filepath.Clean(extDir) {
		if err := copyTree(absFrom, extDir); err != nil {
			return result, fmt.Errorf("browser: copy the extension into %s: %w", extDir, err)
		}
	} else if err := os.MkdirAll(extDir, 0o700); err != nil {
		return result, err
	}

	binDir := filepath.Join(extDir, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		return result, err
	}
	link := filepath.Join(binDir, hostLinkFileName())
	if err := linkHostBinary(absExe, link); err != nil {
		return result, fmt.Errorf("browser: create the host link %s: %w", link, err)
	}
	marker, err := writeHomeMarker(link, absHome)
	if err != nil {
		return result, fmt.Errorf("browser: write the home marker: %w", err)
	}

	result = InstallResult{
		ExtensionDir: extDir,
		HostLink:     link,
		HomeMarker:   marker,
		ExtensionID:  extensionID,
		Version:      strings.TrimSpace(manifest.Version),
	}

	selected := opt.Browsers
	if len(selected) == 0 {
		selected = BrowserNames()
	}
	wanted := map[string]bool{}
	for _, name := range selected {
		if _, ok := browserSpecByName(name); !ok {
			return result, fmt.Errorf("browser: %q is not a browser this installer knows (chrome, edge, chromium, brave, arc, vivaldi)", name)
		}
		wanted[strings.ToLower(strings.TrimSpace(name))] = true
	}
	userRoot, err := browserUserRoot()
	if err != nil {
		return result, err
	}
	goos := runtime.GOOS

	// Windows stores one manifest under the home and points each browser's
	// registry key at it; every other platform puts a manifest in each
	// browser's own NativeMessagingHosts directory.
	var windowsManifestPath string
	if goos == "windows" {
		windowsManifestPath = filepath.Join(extDir, "native-host", HostName+".json")
		body := nativeHostManifest{
			Name:           HostName,
			Description:    "Forebrain Harness browser bridge",
			Path:           `..\bin\` + hostLinkFileName(),
			Type:           "stdio",
			AllowedOrigins: []string{"chrome-extension://" + extensionID + "/"},
		}
		if err := writeJSONFile(windowsManifestPath, body); err != nil {
			return result, err
		}
	}
	for _, spec := range browserSpecs {
		if !wanted[strings.ToLower(spec.Name)] {
			continue
		}
		userDir := spec.userDataDir(goos, userRoot)
		if userDir == "" {
			continue
		}
		if info, statErr := os.Stat(userDir); statErr != nil || !info.IsDir() {
			continue
		}
		if goos == "windows" {
			absManifest, absErr := filepath.Abs(windowsManifestPath)
			if absErr != nil {
				return result, absErr
			}
			if err := registerNativeHost(spec.WindowsReg, absManifest); err != nil {
				return result, fmt.Errorf("browser: register the native host for %s: %w", spec.Name, err)
			}
			result.Manifests = append(result.Manifests, ManifestPath{Path: absManifest, Browser: spec.Name})
			continue
		}
		manifestPath := filepath.Join(userDir, "NativeMessagingHosts", HostName+".json")
		body := nativeHostManifest{
			Name:           HostName,
			Description:    "Forebrain Harness browser bridge",
			Path:           link,
			Type:           "stdio",
			AllowedOrigins: []string{"chrome-extension://" + extensionID + "/"},
		}
		if err := writeJSONFile(manifestPath, body); err != nil {
			return result, err
		}
		result.Manifests = append(result.Manifests, ManifestPath{Path: manifestPath, Browser: spec.Name})
	}
	if !opt.NoOpen {
		result.Opened = openForTheUser(extDir)
	}
	return result, nil
}

// ManifestStatus is one browser's manifest, as Status reports it.
type ManifestStatus struct {
	Browser string `json:"browser"`
	Path    string `json:"path"`
	Exists  bool   `json:"exists"`
	// PointsToHost is true when the manifest's path is the host link this
	// home's install created.
	PointsToHost bool   `json:"pointsToHost"`
	Err          string `json:"err,omitempty"`
}

// InstallStatus is everything Status found.
type InstallStatus struct {
	ExtensionDir     string           `json:"extensionDir"`
	ExtensionPresent bool             `json:"extensionPresent"`
	ExtensionVersion string           `json:"extensionVersion,omitempty"`
	HostLink         string           `json:"hostLink"`
	HostLinkValid    bool             `json:"hostLinkValid"`
	HomeMarker       string           `json:"homeMarker"`
	HomeMarkerHome   string           `json:"homeMarkerHome,omitempty"`
	Manifests        []ManifestStatus `json:"manifests"`
}

// Status reports which pieces of the install are in place: the extension
// copy's version, whether the host link resolves, whether the home marker
// points at a usable home, and each browser's manifest.
func Status(home string) (InstallStatus, error) {
	var out InstallStatus
	home = strings.TrimSpace(home)
	if home == "" {
		return out, errors.New("browser: status needs a home directory")
	}
	absHome, err := filepath.Abs(home)
	if err != nil {
		return out, err
	}
	extDir := ExtensionDir(absHome)
	out.ExtensionDir = extDir
	if manifest, err := readExtensionManifest(filepath.Join(extDir, "manifest.json")); err == nil {
		out.ExtensionPresent = true
		out.ExtensionVersion = strings.TrimSpace(manifest.Version)
	}
	link := filepath.Join(extDir, "bin", hostLinkFileName())
	out.HostLink = link
	if target, err := os.Readlink(link); err == nil {
		out.HostLinkValid = target != "" && fileExists(target)
	} else if info, statErr := os.Stat(link); statErr == nil && !info.IsDir() {
		out.HostLinkValid = true
	}
	out.HomeMarker = markerPath(link)
	if marker, err := readMarker(link); err == nil && marker != "" {
		// The host's whole job depends on the home holding a record directory:
		// the service creates run/browser on start, so Status checks that it
		// can.
		if info, statErr := os.Stat(marker); statErr == nil && info.IsDir() {
			if mkErr := os.MkdirAll(filepath.Join(marker, "run", "browser"), 0o700); mkErr == nil {
				out.HomeMarkerHome = marker
			}
		}
	}

	userRoot, err := browserUserRoot()
	if err != nil {
		return out, err
	}
	goos := runtime.GOOS
	var windowsManifest string
	if goos == "windows" {
		windowsManifest = filepath.Join(extDir, "native-host", HostName+".json")
	}
	for _, spec := range browserSpecs {
		userDir := spec.userDataDir(goos, userRoot)
		status := ManifestStatus{Browser: spec.Name}
		if goos == "windows" {
			status.Path = windowsManifest
			if registered, err := registeredNativeHost(spec.WindowsReg); err == nil && registered != "" {
				status.Exists = fileExists(registered)
				status.PointsToHost = fileExists(filepath.Join(extDir, "bin", hostLinkFileName()))
			}
			out.Manifests = append(out.Manifests, status)
			continue
		}
		if userDir == "" {
			continue
		}
		status.Path = filepath.Join(userDir, "NativeMessagingHosts", HostName+".json")
		data, err := os.ReadFile(status.Path)
		if err != nil {
			out.Manifests = append(out.Manifests, status)
			continue
		}
		status.Exists = true
		var body nativeHostManifest
		if err := json.Unmarshal(data, &body); err != nil {
			status.Err = "not a native-messaging manifest"
		} else if filepath.Clean(body.Path) == filepath.Clean(link) {
			status.PointsToHost = true
		} else {
			status.Err = "path is " + body.Path
		}
		out.Manifests = append(out.Manifests, status)
	}
	return out, nil
}

// Uninstall removes the native-messaging manifests, the host link and the home
// marker. The extension copy stays (the user may still load it); Purge removes
// it too.
func Uninstall(home string) ([]string, error) {
	return UninstallWithOptions(home, false)
}

// UninstallWithOptions is Uninstall with the extension-copy decision spelled
// out: purge also deletes <home>/browser-extension.
func UninstallWithOptions(home string, purge bool) ([]string, error) {
	var removed []string
	home = strings.TrimSpace(home)
	if home == "" {
		return removed, errors.New("browser: uninstall needs a home directory")
	}
	absHome, err := filepath.Abs(home)
	if err != nil {
		return removed, err
	}
	extDir := ExtensionDir(absHome)
	userRoot, err := browserUserRoot()
	if err != nil {
		return removed, err
	}
	goos := runtime.GOOS
	var firstErr error
	note := func(path string, err error) {
		if err == nil {
			removed = append(removed, path)
		} else if !errors.Is(err, os.ErrNotExist) && firstErr == nil {
			firstErr = err
		}
	}
	for _, spec := range browserSpecs {
		if goos == "windows" {
			if _, err := registeredNativeHost(spec.WindowsReg); err == nil {
				if err := unregisterNativeHost(spec.WindowsReg); err == nil {
					removed = append(removed, `HKCU\`+spec.WindowsReg+`\`+HostName)
				}
			}
			continue
		}
		userDir := spec.userDataDir(goos, userRoot)
		if userDir == "" {
			continue
		}
		note(filepath.Join(userDir, "NativeMessagingHosts", HostName+".json"), os.Remove(filepath.Join(userDir, "NativeMessagingHosts", HostName+".json")))
	}
	link := filepath.Join(extDir, "bin", hostLinkFileName())
	note(link, os.Remove(link))
	note(markerPath(link), os.Remove(markerPath(link)))
	if goos == "windows" {
		note(filepath.Join(extDir, "native-host", HostName+".json"), os.Remove(filepath.Join(extDir, "native-host", HostName+".json")))
		_ = os.Remove(filepath.Join(extDir, "native-host"))
	}
	_ = os.Remove(filepath.Join(extDir, "bin"))
	if purge {
		if err := os.RemoveAll(extDir); err == nil {
			removed = append(removed, extDir)
		}
	}
	sort.Strings(removed)
	return removed, firstErr
}

// readExtensionManifest reads the extension manifest's identity and version.
func readExtensionManifest(path string) (extensionManifest, error) {
	var out extensionManifest
	data, err := os.ReadFile(path)
	if err != nil {
		return out, fmt.Errorf("browser: read the extension manifest: %w", err)
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return out, fmt.Errorf("browser: %s is not a JSON manifest: %w", path, err)
	}
	return out, nil
}

// writeJSONFile writes one manifest, owner-readable and owner-writable only
// under a directory that exists.
func writeJSONFile(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("browser: write %s: %w", path, err)
	}
	return nil
}

// linkHostBinary creates the name Chrome starts: a symlink on unix, a hard link
// (or a copy when the filesystem refuses one) on Windows.
func linkHostBinary(exe, link string) error {
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		return err
	}
	_ = os.Remove(link)
	if runtime.GOOS == "windows" {
		if err := os.Link(exe, link); err == nil {
			return nil
		}
	}
	if runtime.GOOS != "windows" {
		return os.Symlink(exe, link)
	}
	return copyFile(exe, link, 0o755)
}

// copyTree copies the extension's built files from src into dst, keeping each
// file's mode bits. A directory that does not exist yet is created 0700.
func copyTree(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("browser: %s is not a directory", src)
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	return filepath.Walk(src, func(path string, entry os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		target := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !entry.Mode().IsRegular() {
			return nil
		}
		return copyFile(path, target, entry.Mode().Perm())
	})
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// readMarker returns the home the marker beside linkPath names, or "".
func readMarker(linkPath string) (string, error) {
	if strings.TrimSpace(linkPath) == "" {
		return "", nil
	}
	data, err := os.ReadFile(markerPath(linkPath))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// openForTheUser opens the extension directory and Chrome's extensions page so
// the next step is a click. Nothing here fails the install: a desktop that
// will not open a URL only costs the user a manual navigation.
func openForTheUser(extDir string) []string {
	var opened []string
	open := func(name string, args ...string) {
		if err := runOpener(name, args...); err == nil {
			opened = append(opened, name+" "+strings.Join(args, " "))
		}
	}
	switch runtime.GOOS {
	case "darwin":
		open("open", extDir)
		open("open", "-a", "Google Chrome", "chrome://extensions")
	case "windows":
		open("explorer", extDir)
		open("cmd", "/c", "start", "", "chrome", "chrome://extensions")
	default:
		open("xdg-open", extDir)
		open("xdg-open", "chrome://extensions")
	}
	for _, item := range opened {
		slog.Info("browser install: opened", "what", item)
	}
	return opened
}

// runOpener runs one desktop opener; a test replaces it so nothing opens
// during a test run.
var runOpener = func(name string, args ...string) error {
	return exec.Command(name, args...).Start()
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
