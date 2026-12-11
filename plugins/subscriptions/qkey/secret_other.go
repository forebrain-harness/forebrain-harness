//go:build !darwin && !windows && !linux

// secret_other.go is the platform fallback: an operating system outside the
// three QKey itself runs on. The credential store of those three is
// implemented in their own files; this one answers, for every reference
// format, that this build has no store that holds it.
package qkey

import (
	"context"
	"fmt"
)

// platformSecret reads one credential out of the platform's secret store.
func platformSecret(ctx context.Context, ref sealedRef) (string, error) {
	return "", fmt.Errorf("%w: this build has no secret store for a %q reference", ErrCredentialUnreadable, ref.store)
}

// relayPlatform is the platform the relay reads out of the header. Only a
// macOS client sends it.
func relayPlatform() string { return "" }

// relayUserAgent is the agent the relay admits.
func relayUserAgent() string { return "QKey/" + relayVersion + " (Linux)" }
