//go:build windows

package lsp

import "golang.org/x/sys/windows"

// processState reports "running" while pid is alive, "" once it has exited.
// Windows has no ps; the process's own exit code is the state.
func processState(pid int) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return ""
	}
	if code == 259 { // STILL_ACTIVE
		return "running"
	}
	return ""
}
