//go:build windows

// secret_windows.go reads QKey's device credential out of the Windows DPAPI
// store, where QKey seals it: CryptProtectData under the description "QKey
// device credential" and with no entropy, so the credential is bound to the
// user account that sealed it and to that machine alone.
//
// The reference carries the sealed blob as base64; only the user who sealed
// it can unprotect it.
package qkey

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// platformSecret reads one credential out of the Windows DPAPI store.
func platformSecret(ctx context.Context, ref sealedRef) (string, error) {
	if ref.store != storeDPAPI {
		return "", fmt.Errorf("%w: this reference names a store Windows does not have", ErrCredentialUnreadable)
	}
	blob, err := decodeBase64(strings.TrimSpace(ref.payload))
	if err != nil {
		return "", fmt.Errorf("%w: the reference is not base64", ErrCredentialUnreadable)
	}
	plain, err := unprotectData(blob)
	if err != nil {
		return "", fmt.Errorf("%w: DPAPI refused the read (%v)", ErrCredentialUnreadable, err)
	}
	return string(plain), nil
}

// decodeBase64 reads the sealed blob. QKey writes urlsafe base64, but a
// blob that came through a file may carry the standard alphabet, and the
// padding may be missing.
func decodeBase64(value string) ([]byte, error) {
	encodings := []*base64.Encoding{
		base64.URLEncoding, base64.RawURLEncoding,
		base64.StdEncoding, base64.RawStdEncoding,
	}
	var err error
	for _, encoding := range encodings {
		var out []byte
		out, err = encoding.DecodeString(value)
		if err == nil {
			return out, nil
		}
	}
	return nil, err
}

// unprotectData runs CryptUnprotectData with no entropy, in the current
// user's scope.
func unprotectData(blob []byte) ([]byte, error) {
	if len(blob) == 0 {
		return nil, fmt.Errorf("the sealed blob is empty")
	}
	in := windows.DataBlob{Size: uint32(len(blob)), Data: &blob[0]}
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(&in, nil, nil, 0, nil, 0, &out); err != nil {
		return nil, err
	}
	if out.Data == nil {
		return nil, fmt.Errorf("DPAPI returned no credential")
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return unsafe.Slice(out.Data, int(out.Size)), nil
}

// relayPlatform is the platform the relay reads out of the header. Only a
// macOS client sends it.
func relayPlatform() string { return "" }

// relayUserAgent is the agent the relay admits. A Windows client sends
// none.
func relayUserAgent() string { return "" }
