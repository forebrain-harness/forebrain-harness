package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Host-side opening of a delivered file for the Web surface: HTML goes to the
// desktop's default browser and images/other files to the OS default viewer,
// matching TUI's deliverable opener (owner 2026-12-23). The file path comes
// from the session's own artifact row, never from the request body.

// artifactOpenCommand returns the platform launcher argv: on macOS an HTML
// file names the https handler's browser bundle (the file type's default app
// can be an editor); elsewhere the platform handler is the OS browser.
func artifactOpenCommand(filePath, goos, browserBundle string) (string, []string) {
	ext := strings.ToLower(filepath.Ext(filePath))
	isHTML := ext == ".html" || ext == ".htm"
	switch goos {
	case "darwin":
		if isHTML {
			return "open", []string{"-b", browserBundle, filePath}
		}
		return "open", []string{filePath}
	case "windows":
		// rundll32 hands the target straight to ShellExecute; cmd.exe /c start
		// would parse `&`, `%`, `^` in an agent-chosen filename or URL as syntax.
		return "rundll32", []string{"url.dll,FileProtocolHandler", filePath}
	default:
		return "xdg-open", []string{filePath}
	}
}

var artifactBrowserBundle = artifactDefaultBrowserBundle

var artifactOpenStart = func(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	// Reap asynchronously: the launcher exits once it hands off to the app,
	// and must never be left as a zombie.
	go func() { _ = cmd.Wait() }()
	return nil
}

func artifactDefaultBrowserBundle() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "com.apple.Safari"
	}
	plist := filepath.Join(home, "Library", "Preferences", "com.apple.LaunchServices", "com.apple.launchservices.secure.plist")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "plutil", "-convert", "json", "-o", "-", plist).Output()
	if err != nil {
		return "com.apple.Safari"
	}
	var parsed struct {
		LSHandlers []struct {
			Scheme  string `json:"LSHandlerURLScheme"`
			RoleAll string `json:"LSHandlerRoleAll"`
		} `json:"LSHandlers"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return "com.apple.Safari"
	}
	for _, scheme := range []string{"https", "http"} {
		for _, h := range parsed.LSHandlers {
			if strings.EqualFold(h.Scheme, scheme) && strings.TrimSpace(h.RoleAll) != "" {
				return h.RoleAll
			}
		}
	}
	return "com.apple.Safari"
}

// handleSessionArtifactOpen answers POST /api/chat/sessions/:id/artifacts/:aid/open
// — opens one delivered file on the gateway host's browser or default viewer.
func (s *Server) handleSessionArtifactOpen(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	a, ok := s.artifactFromRequest(w, r)
	if !ok {
		return
	}
	st, err := os.Stat(a.Path)
	if err != nil || st.IsDir() {
		writeJSONStatus(w, http.StatusNotFound, map[string]string{"error": "artifact_missing"})
		return
	}
	bundle := ""
	ext := strings.ToLower(filepath.Ext(a.Path))
	if (ext == ".html" || ext == ".htm") && runtime.GOOS == "darwin" {
		bundle = artifactBrowserBundle()
	}
	name, args := artifactOpenCommand(a.Path, runtime.GOOS, bundle)
	if err := artifactOpenStart(name, args...); err != nil {
		writeJSONStatus(w, http.StatusBadGateway, map[string]string{"error": "open_failed", "detail": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"opened": true})
}
