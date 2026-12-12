//go:build windows

// platform_windows.go reads the release of the one system whose version the
// client cannot read from a file.
//
// RtlGetVersion is the call that answers the system's own version and ignores
// the manifest, so the number is the machine's and not the program's.
package zcode

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// hostOSRelease reads the Windows release as major.minor.build.
func hostOSRelease() string {
	info := windows.RtlGetVersion()
	if info == nil {
		return ""
	}
	return fmt.Sprintf("%d.%d.%d", info.MajorVersion, info.MinorVersion, info.BuildNumber)
}
