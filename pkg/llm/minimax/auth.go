package minimax

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// ErrNoLogin is the answer when no sign-in is stored for a provider:
// nothing is wrong with what is stored — nothing is stored at all.
var ErrNoLogin = errors.New("no MiniMax sign-in stored on this machine")

// Credentials is one MiniMax sign-in, in the shape this package writes to
// FOREBRAIN_HOME/minimax-<provider>.json. The field names are the token
// endpoint's own, so the file is readable by anyone who knows the protocol;
// identity and region say which grant and which account system it belongs to.
type Credentials struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresAt    time.Time `json:"expires_at"`
	Identity     Identity  `json:"identity"`
	Region       Region    `json:"region"`
	// Account is who the login belongs to (an email, or the token's subject
	// when the server publishes no email). It is cosmetic: nothing reads it
	// to authenticate.
	Account string `json:"account,omitempty"`
	// Scope is the grant the token was minted for, when the server said.
	Scope string `json:"scope,omitempty"`
}

// Load reads credentials from an explicit file path. A file that is not there
// is ErrNoLogin: the login was never stored, which is not a broken one.
func Load(path string) (Credentials, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Credentials{}, ErrNoLogin
		}
		return Credentials{}, err
	}
	c, err := parseCredentials(raw)
	if err != nil {
		return Credentials{}, fmt.Errorf("parse MiniMax credentials %s: %w", path, err)
	}
	return c, nil
}

func parseCredentials(raw []byte) (Credentials, error) {
	var c Credentials
	if err := json.Unmarshal(raw, &c); err != nil {
		return Credentials{}, err
	}
	c.AccessToken = strings.TrimSpace(c.AccessToken)
	c.RefreshToken = strings.TrimSpace(c.RefreshToken)
	if c.AccessToken == "" || c.RefreshToken == "" {
		return Credentials{}, errors.New("MiniMax credentials are incomplete; run /connect to log in")
	}
	return c, nil
}

// CredentialsStore is the port behind the login files: it hands back the
// stored bytes and takes new ones, both in the file's own shape, so swapping
// the backend never rewrites what is stored. The composition root installs a
// database-backed store after the state database opens; with none installed
// the credentials live in the file at DefaultPath(home, provider).
//
// This package is Layer 0 and cannot reach the state database, so the store
// arrives installed by the composition root, like the transport pieces llm
// exposes for the same reason.
type CredentialsStore interface {
	// LoadCredentials returns the stored bytes, or nil when no login is
	// stored.
	LoadCredentials(ctx context.Context, provider string) (json.RawMessage, error)
	SaveCredentials(ctx context.Context, provider string, raw json.RawMessage) error
}

var credentialsStore atomic.Value

type credentialsStoreHolder struct{ store CredentialsStore }

// SetCredentialsStore installs the backend the store-based credential
// accesses go through; nil restores the file default.
func SetCredentialsStore(store CredentialsStore) {
	if store == nil {
		credentialsStore.Store(credentialsStoreHolder{})
		return
	}
	credentialsStore.Store(credentialsStoreHolder{store: store})
}

func installedStore() (CredentialsStore, bool) {
	if h, ok := credentialsStore.Load().(credentialsStoreHolder); ok && h.store != nil {
		return h.store, true
	}
	return nil, false
}

// LoadProcessCredentials reads the login this process holds for provider, from
// the installed store when there is one (the state database) and the file at
// DefaultPath(home, provider) otherwise.
func LoadProcessCredentials(ctx context.Context, home, provider string) (Credentials, error) {
	path := DefaultPath(home, provider)
	if store, ok := installedStore(); ok {
		raw, err := store.LoadCredentials(ctx, provider)
		if err != nil {
			return Credentials{}, err
		}
		if raw == nil {
			// The store answers nil for "no row", the same absence the file
			// branch sees as a missing file.
			return Credentials{}, ErrNoLogin
		}
		c, err := parseCredentials(raw)
		if err != nil {
			return Credentials{}, fmt.Errorf("parse stored MiniMax credentials: %w", err)
		}
		return c, nil
	}
	return Load(path)
}

// SaveProcessCredentials writes the login this process holds for provider.
func SaveProcessCredentials(ctx context.Context, home, provider string, c Credentials) error {
	if store, ok := installedStore(); ok {
		raw, err := json.MarshalIndent(c, "", "  ")
		if err != nil {
			return err
		}
		return store.SaveCredentials(ctx, provider, raw)
	}
	return Save(DefaultPath(home, provider), c)
}

// LoadStoredCredentials reads the process's stored login for provider through
// the installed store (the file otherwise). Absent is (nil, nil): "no login
// stored", not an error.
func LoadStoredCredentials(ctx context.Context, home, provider string) (json.RawMessage, error) {
	if store, ok := installedStore(); ok {
		return store.LoadCredentials(ctx, provider)
	}
	b, err := os.ReadFile(DefaultPath(home, provider))
	if err != nil && os.IsNotExist(err) {
		return nil, nil
	}
	return b, err
}

// Save writes credentials to path with an atomic replace, mode 0600. The
// refresh token rotates on every refresh, so a half-written file would leave
// the user logged out with no way to recover the old token.
func Save(path string, c Credentials) error {
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(path, append(raw, '\n'), ".minimax-*")
}

// ClearStoredCredentials removes the stored login everywhere it can exist: the
// installed store's row (a nil write is a delete) and the file. A missing file
// is fine — what matters afterwards is that no login is stored.
func ClearStoredCredentials(ctx context.Context, home, provider string) error {
	if store, ok := installedStore(); ok {
		if err := store.SaveCredentials(ctx, provider, nil); err != nil {
			return err
		}
	}
	if err := os.Remove(DefaultPath(home, provider)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func writeAtomic(path string, raw []byte, pattern string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
