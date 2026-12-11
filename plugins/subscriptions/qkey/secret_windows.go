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
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

// qkeyExecutablePaths are the places a Windows install of QKey puts its
// program: the directory its state lives in (QKey's own state layout), the
// per-user install, and the per-machine one.
func qkeyExecutablePaths() []string {
	var paths []string
	if dir := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); dir != "" {
		paths = append(paths,
			filepath.Join(dir, "QKey", "QKey.exe"),
			filepath.Join(dir, "Programs", "QKey", "QKey.exe"),
		)
	}
	if dir := strings.TrimSpace(os.Getenv("ProgramFiles")); dir != "" {
		paths = append(paths, filepath.Join(dir, "QKey", "QKey.exe"))
	}
	return paths
}

// readInstalledVersion reads the version of the installed QKey program from
// its own version resource.
func readInstalledVersion() (string, error) {
	var lastErr error
	for _, executable := range qkeyExecutablePaths() {
		version, err := readExecutableVersion(executable)
		if err == nil {
			return version, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("qkey: no QKey program was found")
	}
	return "", lastErr
}

// readExecutableVersion reads the file version a Windows program carries in
// its version resource.
func readExecutableVersion(path string) (string, error) {
	var handle uint32
	size, err := windows.GetFileVersionInfoSize(path, (*windows.Handle)(unsafe.Pointer(&handle)))
	if err != nil {
		return "", err
	}
	if size == 0 {
		return "", fmt.Errorf("qkey: %s carries no version resource", path)
	}
	buffer := make([]byte, size)
	if err := windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&buffer[0])); err != nil {
		return "", err
	}
	var fixed *windows.VS_FIXEDFILEINFO
	var length uint32
	if err := windows.VerQueryValue(unsafe.Pointer(&buffer[0]), `\`, unsafe.Pointer(&fixed), &length); err != nil {
		return "", err
	}
	if fixed == nil {
		return "", fmt.Errorf("qkey: %s carries no fixed version information", path)
	}
	return formatFileVersion(fixed.FileVersionMS, fixed.FileVersionLS), nil
}
