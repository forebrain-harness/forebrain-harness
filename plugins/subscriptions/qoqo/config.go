// config.go reads the QoQo install this machine holds: its plain-JSON
// config.json (where the proxy listens and whether the pool routing is on), the
// proxy URL the plugin dials every request through, and the platform rule for
// where QoQo keeps its state.
//
// QoQo's vault files are never opened here: only config.json is read, and
// nothing under QoQo's own directories is ever written.
package qoqo

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// qoqoConfig is the part of QoQo's config.json the plugin reads.
type qoqoConfig struct {
	ProxyHost   string `json:"proxy_host"`
	ProxyPort   int    `json:"proxy_port"`
	EnableProxy bool   `json:"enable_proxy"`
	CNMode      bool   `json:"cn_mode_enabled"`
}

var (
	// ErrNoLocalInstall is returned when QoQo's config is absent or its proxy
	// is turned off: there is nothing local to import.
	ErrNoLocalInstall = errors.New("qoqo: no local QoQo install was found")
	// ErrCNModeUnsupported rejects QoQo's CN mode: only the international pool
	// routed through openapi.qoder.sh was validated.
	ErrCNModeUnsupported = errors.New("qoqo: QoQo 国内模式 (CN mode) is not supported; turn it off in QoQo — 请在 QoQo 中关闭国内模式")
)

// qoqoStateDir is the pure platform rule: QoQo keeps its state at
// ~/Library/Application Support/QoQo on macOS, %LOCALAPPDATA%/QoQo on
// Windows, and $XDG_DATA_HOME/QoQo (or ~/.local/share/QoQo) on Linux. The
// operating system and the environment directories are parameters so all three
// rules can be checked from one test on any host; the running build passes its
// own. An unknown system has no known directory and answers "".
func qoqoStateDir(goos, home, localAppData, xdgData string) string {
	switch goos {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "QoQo")
	case "windows":
		if dir := strings.TrimSpace(localAppData); dir != "" {
			return filepath.Join(dir, "QoQo")
		}
		return filepath.Join(home, "AppData", "Local", "QoQo")
	case "linux":
		if dir := strings.TrimSpace(xdgData); dir != "" {
			return filepath.Join(dir, "QoQo")
		}
		return filepath.Join(home, ".local", "share", "QoQo")
	}
	return ""
}

// stateDir is QoQo's state directory: QOQO_STATE overrides it (tests point it
// at a temp dir), otherwise the platform rule answers. Only QOQO_STATE is
// read — QODR_STATE belongs to qkey and points at a different app's state.
func stateDir() (string, error) {
	if value := strings.TrimSpace(os.Getenv("QOQO_STATE")); value != "" {
		return filepath.Clean(value), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := qoqoStateDir(runtime.GOOS, home, os.Getenv("LOCALAPPDATA"), os.Getenv("XDG_DATA_HOME"))
	if dir == "" {
		return "", fmt.Errorf("qoqo: no QoQo state directory is known for %s", runtime.GOOS)
	}
	return dir, nil
}

// loadConfig reads QoQo's config.json. A missing file is ErrNoLocalInstall:
// there is no local install to import.
func loadConfig() (qoqoConfig, error) {
	dir, err := stateDir()
	if err != nil {
		return qoqoConfig{}, err
	}
	path := filepath.Join(dir, "config.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return qoqoConfig{}, fmt.Errorf("%w: %s holds no config.json", ErrNoLocalInstall, dir)
		}
		return qoqoConfig{}, fmt.Errorf("qoqo: read config.json: %w", err)
	}
	var cfg qoqoConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return qoqoConfig{}, fmt.Errorf("qoqo: read config.json: %w", err)
	}
	return cfg, nil
}

// proxyURL answers the local MITM proxy QoQo runs its card pool behind:
// http://host:port, defaulting the host to 127.0.0.1 and the port to 8903 when
// the config omits them. ok is false when the proxy is turned off.
func (c qoqoConfig) proxyURL() (string, bool) {
	if !c.EnableProxy {
		return "", false
	}
	host := strings.TrimSpace(c.ProxyHost)
	if host == "" {
		host = "127.0.0.1"
	}
	port := c.ProxyPort
	if port <= 0 {
		port = 8903
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(port)), true
}

// proxyTransports caches one proxy transport per proxy URL, so connections are
// reused across turns instead of dialed anew every request.
var proxyTransports sync.Map

// failingTransport answers every request with the same error: an unparseable
// proxy URL must fail loudly rather than fall back to a direct dial.
type failingTransport struct{ err error }

func (t failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, t.err
}

// proxyTransport dials through QoQo's local MITM proxy. It is a var so tests
// substitute an httptest server's transport.
//
// The proxy is mandatory: an unparseable URL returns a transport that fails
// every request instead of falling back to a direct dial. Never set
// InsecureSkipVerify — system roots trust QoQo's mitmproxy CA.
var proxyTransport = func(proxyURL string) http.RoundTripper {
	if cached, ok := proxyTransports.Load(proxyURL); ok {
		return cached.(http.RoundTripper)
	}
	u, err := url.Parse(proxyURL)
	if err != nil {
		return failingTransport{err: fmt.Errorf("qoqo: invalid QoQo proxy URL %q: %w", proxyURL, err)}
	}
	if u.Host == "" {
		return failingTransport{err: fmt.Errorf("qoqo: invalid QoQo proxy URL %q: missing host", proxyURL)}
	}
	transport := &http.Transport{Proxy: http.ProxyURL(u)}
	actual, _ := proxyTransports.LoadOrStore(proxyURL, http.RoundTripper(transport))
	return actual.(http.RoundTripper)
}

// proxyClient is the client for the non-streaming GET calls (usage, model
// listing). Chat does not use it: streaming responses must not carry a
// client-level timeout.
func proxyClient(proxyURL string) *http.Client {
	return &http.Client{Timeout: 30 * time.Second, Transport: proxyTransport(proxyURL)}
}
