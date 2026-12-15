// auth.go owns the QoQo sign-in: how this machine imports its local QoQo
// install (read-only — only config.json is read, never the vault files), where
// the sign-in is kept (the Forebrain state store, with a file fallback for the
// request path), and how it is cleared.
//
// The stored record holds no token: QoQo owns the card identity and swaps the
// active pool card on its own, so there is nothing here a surface could reveal
// or a leak could expose.
package qoqo

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// credentialSection is the fb_config section the sign-in lands in.
const credentialSection = "auth.qoqo"

// SignIn is the stored QoQo sign-in: that this machine imported its local QoQo
// install, and the proxy URL observed at import. It holds no token — QoQo owns
// the card identity.
type SignIn struct {
	ProxyURL   string    `json:"proxy_url"`
	ObtainedAt time.Time `json:"obtained_at"`
}

// signInPath is the file the request path reads: the run-time transport has no
// state handle, so the sign-in also lives in a file under the Forebrain home.
func signInPath(home string) string {
	return filepath.Join(home, "qoqo.json")
}

// loadSignIn reads the stored sign-in. The state store and the file may both
// hold one, and the fresher wins.
func loadSignIn(ctx context.Context, db *sql.DB, home string) (SignIn, bool, error) {
	var stored, filed SignIn
	var haveStored, haveFiled bool
	if db != nil {
		raw, err := (&state.ConfigStore{DB: db}).LoadCredential(ctx, credentialSection)
		if err != nil {
			return SignIn{}, false, err
		}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &stored); err != nil {
				return SignIn{}, false, fmt.Errorf("qoqo: stored sign-in: %w", err)
			}
			haveStored = true
		}
	}
	if raw, err := os.ReadFile(signInPath(home)); err == nil {
		if err := json.Unmarshal(raw, &filed); err != nil {
			return SignIn{}, false, fmt.Errorf("qoqo: sign-in file: %w", err)
		}
		haveFiled = true
	} else if !os.IsNotExist(err) {
		return SignIn{}, false, err
	}
	switch {
	case haveStored && haveFiled:
		if filed.ObtainedAt.After(stored.ObtainedAt) {
			return filed, true, nil
		}
		return stored, true, nil
	case haveStored:
		return stored, true, nil
	case haveFiled:
		return filed, true, nil
	}
	return SignIn{}, false, nil
}

// saveSignIn writes the sign-in to both places loadSignIn reads. A nil DB
// leaves only the file (0600 under a 0700 home).
func saveSignIn(ctx context.Context, db *sql.DB, home string, s SignIn) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if db != nil {
		if err := (&state.ConfigStore{DB: db}).SaveCredential(ctx, credentialSection, raw); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	return os.WriteFile(signInPath(home), raw, 0o600)
}

// clearSignIn removes the stored sign-in from both places.
func clearSignIn(ctx context.Context, db *sql.DB, home string) error {
	if db != nil {
		if err := (&state.ConfigStore{DB: db}).SaveCredential(ctx, credentialSection, nil); err != nil {
			return err
		}
	}
	if err := os.Remove(signInPath(home)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// importLocal is the whole sign-in: it checks that a local QoQo install exists
// and that its proxy is enabled and listening, then proves the pool answers
// with one read-only usage request carrying the placeholder bearer. It writes
// nothing under QoQo's directories, reads no vault file, and never logs the
// token.
func importLocal(ctx context.Context) (SignIn, error) {
	cfg, err := loadConfig()
	if err != nil {
		return SignIn{}, err
	}
	if cfg.CNMode {
		return SignIn{}, ErrCNModeUnsupported
	}
	proxy, ok := cfg.proxyURL()
	if !ok {
		return SignIn{}, fmt.Errorf("%w: enable QoQo's proxy — 请在 QoQo 中开启代理", ErrNoLocalInstall)
	}
	parsed, err := url.Parse(proxy)
	if err != nil || parsed.Host == "" {
		return SignIn{}, fmt.Errorf("%w: the QoQo proxy URL %q is not usable", ErrNoLocalInstall, proxy)
	}
	conn, err := net.DialTimeout("tcp", parsed.Host, 2*time.Second)
	if err != nil {
		return SignIn{}, fmt.Errorf("%w: the QoQo engine is not listening on %s — 请先启动 QoQo", ErrNoLocalInstall, parsed.Host)
	}
	_ = conn.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, openapiURL("/sash/api/v2/me/usage"), nil)
	if err != nil {
		return SignIn{}, err
	}
	req.Header.Set("Authorization", "Bearer "+dummyToken)
	resp, err := proxyClient(proxy).Do(req)
	if err != nil {
		return SignIn{}, fmt.Errorf("qoqo: the usage probe failed: %w", err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return SignIn{}, fmt.Errorf("qoqo: the usage probe answered %s", resp.Status)
	}
	return SignIn{ProxyURL: proxy, ObtainedAt: time.Now().UTC()}, nil
}
