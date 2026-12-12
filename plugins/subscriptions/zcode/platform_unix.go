//go:build darwin || linux

// platform_unix.go reads the release of the two systems whose kernel the
// client can ask directly.
//
// Both answer the same fact — the kernel release — because both read it the
// same way: the kernel's own name for itself.
package zcode

import (
	"golang.org/x/sys/unix"
)

// hostOSRelease reads the kernel release.
func hostOSRelease() string {
	var uts unix.Utsname
	if err := unix.Uname(&uts); err != nil {
		return ""
	}
	return unix.ByteSliceToString(uts.Release[:])
}
