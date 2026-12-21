//go:build windows

package browser

import (
	"time"

	"golang.org/x/sys/windows"
)

// stillActive is the exit code Windows reports for a process that has not
// exited. x/sys/windows does not name it.
const stillActive = 259

// windowsToUnix is the number of 100-nanosecond intervals between the
// FILETIME epoch (1601-01-01 UTC) and the Unix epoch.
const windowsToUnix = 116444736000000000

// procStart reads a process's start time from the kernel in Unix milliseconds.
// A process this user may open but cannot time is reported as alive with an
// unknown start (0): a non-zero answer is always compared, so 0 never reads as
// "a different process".
func procStart(pid int) (int64, bool) {
	if pid <= 0 {
		return 0, false
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(handle)
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &creation, &exit, &kernel, &user); err != nil {
		var code uint32
		if err := windows.GetExitCodeProcess(handle, &code); err != nil || code != stillActive {
			return 0, false
		}
		return 0, true
	}
	ticks := int64(creation.HighDateTime)<<32 | int64(creation.LowDateTime)
	if ticks <= windowsToUnix {
		return 0, true
	}
	return (ticks - windowsToUnix) / 10000, true
}
