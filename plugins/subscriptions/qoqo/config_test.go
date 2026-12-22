// config_test.go covers the local-install seam: the platform state-dir rule,
// the proxy URL, QOQO_STATE redirection, the stored sign-in's two homes, and
// the local import probe against a synthetic listener and gateway.
package qoqo

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
)

func TestQoQoStateDirPerPlatform(t *testing.T) {
	cases := []struct {
		name         string
		goos         string
		home         string
		localAppData string
		xdgData      string
		want         string
	}{
		{"macOS", "darwin", "/Users/me", "", "", filepath.Join("/Users/me", "Library", "Application Support", "QoQo")},
		{"Windows with LOCALAPPDATA", "windows", "/Users/me", `C:\Local`, "", filepath.Join(`C:\Local`, "QoQo")},
		{"Windows fallback", "windows", "/Users/me", "", "", filepath.Join("/Users/me", "AppData", "Local", "QoQo")},
		{"Linux with XDG_DATA_HOME", "linux", "/Users/me", "", "/xdg", filepath.Join("/xdg", "QoQo")},
		{"Linux fallback", "linux", "/Users/me", "", "", filepath.Join("/Users/me", ".local", "share", "QoQo")},
		{"unknown system", "plan9", "/Users/me", "", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := qoqoStateDir(tc.goos, tc.home, tc.localAppData, tc.xdgData); got != tc.want {
				t.Fatalf("qoqoStateDir(%q) = %q, want %q", tc.goos, got, tc.want)
			}
		})
	}
}

func TestStateDirPrefersQoQoState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("XDG_DATA_HOME", "")

	override := filepath.Join(home, "seam")
	t.Setenv("QOQO_STATE", override)
	got, err := stateDir()
	if err != nil || got != override {
		t.Fatalf("stateDir() = %q err=%v, want the QOQO_STATE override", got, err)
	}

	// QODR_STATE belongs to another plugin and must not redirect QoQo's state.
	t.Setenv("QOQO_STATE", "")
	t.Setenv("QODR_STATE", filepath.Join(home, "qkey-state"))
	got, err = stateDir()
	if err != nil {
		t.Fatalf("stateDir(): %v", err)
	}
	want := qoqoStateDir(runtime.GOOS, home, "", "")
	if want != "" && got != want {
		t.Fatalf("stateDir() = %q, want the platform rule %q", got, want)
	}
	if got == filepath.Join(home, "qkey-state") {
		t.Fatal("QODR_STATE redirected QoQo's state directory")
	}
}

func TestProxyURLDefaultsAndIPv6(t *testing.T) {
	if got, ok := (qoqoConfig{}).proxyURL(); ok {
		t.Fatalf("a config with the proxy off answered %q", got)
	}
	got, ok := (qoqoConfig{EnableProxy: true}).proxyURL()
	if !ok || got != "http://127.0.0.1:8903" {
		t.Fatalf("defaults = %q ok=%v", got, ok)
	}
	got, ok = (qoqoConfig{ProxyHost: "127.0.0.1", ProxyPort: 9999, EnableProxy: true}).proxyURL()
	if !ok || got != "http://127.0.0.1:9999" {
		t.Fatalf("configured = %q ok=%v", got, ok)
	}
	got, ok = (qoqoConfig{ProxyHost: " ::1 ", ProxyPort: 8903, EnableProxy: true}).proxyURL()
	if !ok || got != "http://[::1]:8903" {
		t.Fatalf("IPv6 = %q ok=%v", got, ok)
	}
}

func TestLoadConfigMissingIsNoLocalInstall(t *testing.T) {
	t.Setenv("QOQO_STATE", t.TempDir())
	if _, err := loadConfig(); !errors.Is(err, ErrNoLocalInstall) {
		t.Fatalf("loadConfig error = %v, want ErrNoLocalInstall", err)
	}
}

func TestSignInDualHomeFresherWinsAndClear(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db := testState(t)
	store := &state.ConfigStore{DB: db}

	older := SignIn{ProxyURL: "http://127.0.0.1:8000", ObtainedAt: time.Now().UTC().Add(-time.Hour)}
	newer := SignIn{ProxyURL: "http://127.0.0.1:9000", ObtainedAt: time.Now().UTC()}

	// A file-only sign-in loads even when the DB is empty.
	if err := saveSignIn(ctx, nil, home, older); err != nil {
		t.Fatalf("save the file sign-in: %v", err)
	}
	got, ok, err := loadSignIn(ctx, db, home)
	if err != nil || !ok || got.ProxyURL != older.ProxyURL {
		t.Fatalf("file-only load = %+v ok=%v err=%v", got, ok, err)
	}

	// The DB holds the fresher record: the DB wins over the older file.
	rawNewer, err := json.Marshal(newer)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveCredential(ctx, credentialSection, rawNewer); err != nil {
		t.Fatalf("seed the DB sign-in: %v", err)
	}
	got, ok, err = loadSignIn(ctx, db, home)
	if err != nil || !ok || got.ProxyURL != newer.ProxyURL {
		t.Fatalf("DB-fresher load = %+v ok=%v err=%v, want %q", got, ok, err, newer.ProxyURL)
	}

	// The file holds the fresher record: the file wins over the older DB.
	rawOlder, err := json.Marshal(older)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveCredential(ctx, credentialSection, rawOlder); err != nil {
		t.Fatalf("seed the older DB sign-in: %v", err)
	}
	if err := saveSignIn(ctx, nil, home, newer); err != nil {
		t.Fatalf("save the fresher file sign-in: %v", err)
	}
	got, ok, err = loadSignIn(ctx, db, home)
	if err != nil || !ok || got.ProxyURL != newer.ProxyURL {
		t.Fatalf("file-fresher load = %+v ok=%v err=%v, want %q", got, ok, err, newer.ProxyURL)
	}

	// saveSignIn with a DB writes both homes.
	if err := saveSignIn(ctx, db, home, older); err != nil {
		t.Fatalf("save both: %v", err)
	}
	rawFile, err := os.ReadFile(signInPath(home))
	if err != nil {
		t.Fatalf("read the sign-in file: %v", err)
	}
	var filed SignIn
	if err := json.Unmarshal(rawFile, &filed); err != nil || filed.ProxyURL != older.ProxyURL {
		t.Fatalf("sign-in file = %q err=%v", rawFile, err)
	}
	rawDB, err := store.LoadCredential(ctx, credentialSection)
	if err != nil {
		t.Fatalf("load the DB sign-in: %v", err)
	}
	var stored SignIn
	if err := json.Unmarshal(rawDB, &stored); err != nil || stored.ProxyURL != older.ProxyURL {
		t.Fatalf("DB sign-in = %q err=%v", rawDB, err)
	}

	// clearSignIn removes both homes.
	if err := clearSignIn(ctx, db, home); err != nil {
		t.Fatalf("clear the sign-in: %v", err)
	}
	if _, ok, err := loadSignIn(ctx, db, home); err != nil || ok {
		t.Fatalf("load after clear = ok:%v err:%v, want not found", ok, err)
	}
	if _, err := os.Stat(signInPath(home)); !os.IsNotExist(err) {
		t.Fatal("the sign-in file survived clearSignIn")
	}
	rawDB, err = store.LoadCredential(ctx, credentialSection)
	if err != nil {
		t.Fatalf("load the cleared DB sign-in: %v", err)
	}
	if len(rawDB) != 0 {
		t.Fatalf("the DB sign-in survived clearSignIn: %s", rawDB)
	}
}

func TestImportLocalWithoutAnInstallIsTyped(t *testing.T) {
	ctx := context.Background()
	t.Setenv("QOQO_STATE", t.TempDir())
	if _, err := importLocal(ctx); !errors.Is(err, ErrNoLocalInstall) {
		t.Fatalf("missing config: error = %v, want ErrNoLocalInstall", err)
	}

	writeQoQoConfig(t, "127.0.0.1", 0, false, false)
	if _, err := importLocal(ctx); !errors.Is(err, ErrNoLocalInstall) {
		t.Fatalf("proxy off: error = %v, want ErrNoLocalInstall", err)
	}

	writeQoQoConfig(t, "127.0.0.1", 0, true, true)
	if _, err := importLocal(ctx); !errors.Is(err, ErrCNModeUnsupported) {
		t.Fatalf("CN mode: error = %v, want ErrCNModeUnsupported", err)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	writeQoQoConfig(t, "127.0.0.1", port, true, false)
	if _, err := importLocal(ctx); !errors.Is(err, ErrNoLocalInstall) {
		t.Fatalf("proxy not listening: error = %v, want ErrNoLocalInstall", err)
	}
}

func TestImportLocalProbesThePoolUsage(t *testing.T) {
	ctx := context.Background()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	port := listener.Addr().(*net.TCPAddr).Port
	writeQoQoConfig(t, "127.0.0.1", port, true, false)

	var seenMethod, seenPath, seenAuth string
	withGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenMethod, seenPath, seenAuth = r.Method, r.URL.Path, r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"qoderUsage":{"userQuota":{"remaining":1,"total":1}}}`))
	}))

	signIn, err := importLocal(ctx)
	if err != nil {
		t.Fatalf("importLocal: %v", err)
	}
	wantProxy := "http://127.0.0.1:" + strconv.Itoa(port)
	if signIn.ProxyURL != wantProxy {
		t.Fatalf("proxy = %q, want %q", signIn.ProxyURL, wantProxy)
	}
	if signIn.ObtainedAt.IsZero() {
		t.Fatal("the imported sign-in carries no obtained_at")
	}
	if seenMethod != http.MethodGet || seenPath != "/sash/api/v2/me/usage" {
		t.Fatalf("probe request = %s %s, want GET /sash/api/v2/me/usage", seenMethod, seenPath)
	}
	if seenAuth != "Bearer "+dummyToken {
		t.Fatalf("probe Authorization = %q, want the placeholder bearer", seenAuth)
	}
}

func TestImportLocalUsageProbeFailureIsNotASignIn(t *testing.T) {
	ctx := context.Background()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	writeQoQoConfig(t, "127.0.0.1", listener.Addr().(*net.TCPAddr).Port, true, false)
	withGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"pool card detail that must not be echoed"}`))
	}))

	home := t.TempDir()
	db := testState(t)
	sub := qoqoSubscription{}
	login, err := sub.Start(ctx, subscription.Env{Home: home, DB: db}, subscription.FlowDeviceCode)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	err = login.Wait(ctx)
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("Wait error = %v, want the probe status", err)
	}
	if strings.Contains(err.Error(), "must not be echoed") {
		t.Fatalf("the probe body leaked into the error: %v", err)
	}
	if _, ok, loadErr := loadSignIn(ctx, db, home); loadErr != nil || ok {
		t.Fatalf("a failed probe left a sign-in behind (ok=%v, err=%v)", ok, loadErr)
	}
	if _, statErr := os.Stat(signInPath(home)); !os.IsNotExist(statErr) {
		t.Fatal("a failed probe wrote the sign-in file")
	}
}
