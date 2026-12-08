//go:build windows

package peer

import (
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

// stillActive is the exit code Windows reports for a process that has not
// exited. x/sys/windows does not name it.
const stillActive = 259

// windowsToUnix is the number of 100-nanosecond intervals between the
// FILETIME epoch (1601-01-01 UTC) and the Unix epoch.
const windowsToUnix = 116444736000000000

// selfIdentityOnce caches this process's own identity: it cannot change while
// the process runs, and every send and every connection asks for it.
var selfIdentityOnce struct {
	sync.Once
	value string
}

// selfIdentity is this process's user identity, the only user whose
// connections the protocol serves: the user SID of its own token.
func selfIdentity() string {
	selfIdentityOnce.Do(func() {
		if sid, err := currentProcessSID(); err == nil {
			selfIdentityOnce.value = sid.String()
		}
	})
	return selfIdentityOnce.value
}

// fileOwnerUID is unavailable, and unneeded: Windows endpoints are named
// pipes, so no directory is vetted before listening. vetSocketDir refuses
// every directory because of this, which nothing there reaches.
func fileOwnerUID(os.FileInfo) (int, bool) { return 0, false }

// processExists reports whether pid names a live process. A process this user
// may not open is not one of ours and reads as absent, which is the safe
// answer for a record that claims to be a peer.
func processExists(pid int) bool {
	if pid <= 0 {
		return false
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	var code uint32
	if err := windows.GetExitCodeProcess(handle, &code); err != nil {
		return false
	}
	return code == stillActive
}

// procStartSys reads a process start time from the kernel, formatted exactly
// like `LC_ALL=C TZ=UTC ps -o lstart= -p <pid>` trims to — the string Claude
// Code puts in procStart. Nothing is executed: the protocol may not depend on
// another process or on PATH.
func procStartSys(pid int) (string, bool) {
	if pid <= 0 {
		return "", false
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(handle)
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &creation, &exit, &kernel, &user); err != nil {
		return "", false
	}
	ticks := int64(creation.HighDateTime)<<32 | int64(creation.LowDateTime)
	if ticks <= windowsToUnix {
		return "", false
	}
	return time.Unix(0, (ticks-windowsToUnix)*100).UTC().Format(procStartLayout), true
}

// machineGUID is the machine's GUID, which is what makes one Windows
// machine's pid domain different from another's.
func machineGUID() string {
	subkey, err := windows.UTF16PtrFromString(`SOFTWARE\Microsoft\Cryptography`)
	if err != nil {
		return ""
	}
	var key windows.Handle
	if err := windows.RegOpenKeyEx(
		windows.HKEY_LOCAL_MACHINE,
		subkey,
		0,
		windows.KEY_READ|windows.KEY_WOW64_64KEY,
		&key,
	); err != nil {
		return ""
	}
	defer windows.RegCloseKey(key)

	name, err := windows.UTF16PtrFromString("MachineGuid")
	if err != nil {
		return ""
	}
	var valueType uint32
	var size uint32
	if err := windows.RegQueryValueEx(key, name, nil, &valueType, nil, &size); err != nil {
		return ""
	}
	if valueType != windows.REG_SZ || size < 2 {
		return ""
	}
	buf := make([]byte, size)
	if err := windows.RegQueryValueEx(key, name, nil, &valueType, &buf[0], &size); err != nil {
		return ""
	}
	utf16 := make([]uint16, 0, len(buf)/2)
	for i := 0; i+1 < len(buf); i += 2 {
		utf16 = append(utf16, uint16(buf[i])|uint16(buf[i+1])<<8)
	}
	return strings.TrimSpace(windows.UTF16ToString(utf16))
}
