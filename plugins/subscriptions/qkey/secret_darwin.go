//go:build darwin

// secret_darwin.go reads QKey's device credential out of the macOS login
// keychain, where QKey seals it: a generic password under the service
// "top.evtoken.qkey" whose account name QKey derives from the state
// directory and the credential itself.
//
// The read goes through /usr/bin/security, which is the same Security
// framework lookup the QKey client makes. macOS asks the user once when a
// program other than the writer reads an item, so the read happens at
// sign-in and after a refused request — never on every call.
package qkey

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// keychainService is the service QKey seals its credential under.
const keychainService = "top.evtoken.qkey"

// keychainReadTimeout bounds the read: the system asks the user to allow
// it, and the answer can take a while.
const keychainReadTimeout = 2 * time.Minute

// platformSecret reads one credential out of the macOS login keychain.
func platformSecret(ctx context.Context, ref sealedRef) (string, error) {
	if ref.store != storeKeychain {
		return "", fmt.Errorf("%w: this reference names a store macOS does not have", ErrCredentialUnreadable)
	}
	account := strings.TrimSpace(ref.payload)
	if account == "" {
		return "", fmt.Errorf("%w: the keychain reference names no account", ErrCredentialUnreadable)
	}
	readCtx, cancel := context.WithTimeout(ctx, keychainReadTimeout)
	defer cancel()
	out, err := exec.CommandContext(readCtx, "/usr/bin/security",
		"find-generic-password", "-s", keychainService, "-a", account, "-w").Output()
	if err != nil {
		// The tool's own complaint names the account, never the credential,
		// but the exit status is the whole story a user can act on.
		return "", fmt.Errorf("%w: the login keychain refused the read (%v)", ErrCredentialUnreadable, err)
	}
	return strings.TrimRight(string(out), "\r\n"), nil
}

// relayPlatform is the platform the relay reads out of the header. Only a
// macOS client sends it.
func relayPlatform() string {
	if runtime.GOARCH == "arm64" {
		return "macos-arm64"
	}
	return "macos-x64"
}

// relayUserAgent is the agent the relay admits.
func relayUserAgent() string { return "QKey/" + relayVersion().Version + " (macOS)" }

// qkeyBundlePaths are the places a macOS install of QKey puts its bundle:
// the system-wide one, then the per-user one.
func qkeyBundlePaths() []string {
	paths := []string{"/Applications/QKey.app"}
	if home, err := os.UserHomeDir(); err == nil {
		paths = append(paths, filepath.Join(home, "Applications", "QKey.app"))
	}
	return paths
}

// readInstalledVersion reads the version of the installed QKey bundle from
// its own metadata: the short version string the bundle keeps in its
// property list.
func readInstalledVersion() (string, error) {
	var lastErr error
	for _, bundle := range qkeyBundlePaths() {
		version, err := readBundleVersion(bundle)
		if err == nil {
			return version, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("qkey: no QKey bundle was found")
	}
	return "", lastErr
}
