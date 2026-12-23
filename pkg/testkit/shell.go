package testkit

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// POSIXShellForWindows returns the POSIX shell a Windows test can run a shell
// script with: sh or bash from PATH first, then the Git for Windows locations
// the product itself falls back to. A Windows loader never runs a script file
// directly, so a test that fakes an executable writes a .bat shim beside it
// that calls this shell with the script's path.
//
// ok is false when no POSIX shell is installed; the caller skips, because a
// test that needs a shell script cannot say anything on such a machine.
func POSIXShellForWindows() (string, bool) {
	for _, name := range []string{"sh.exe", "bash.exe", "sh", "bash"} {
		if p, err := exec.LookPath(name); err == nil && !isWSLBashLauncher(p) {
			return p, true
		}
	}
	for _, base := range []string{
		os.Getenv("ProgramFiles"),
		os.Getenv("ProgramFiles(x86)"),
		`C:\Program Files`,
		`C:\Program Files (x86)`,
	} {
		if strings.TrimSpace(base) == "" {
			continue
		}
		for _, rel := range []string{
			filepath.Join("Git", "bin", "sh.exe"),
			filepath.Join("Git", "usr", "bin", "sh.exe"),
		} {
			candidate := filepath.Join(base, rel)
			if _, err := os.Stat(candidate); err == nil {
				return candidate, true
			}
		}
	}
	return "", false
}

// ShellQuote quotes s for a POSIX shell. Hook commands and shell tools are
// shell text: a Windows path pasted in unquoted loses its backslashes to the
// shell, and the command then writes or reads a file that does not exist.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// isWSLBashLauncher reports whether p is the Windows Subsystem for Linux
// launcher rather than a shell over the Windows filesystem: handing a Windows
// script path to it runs nothing useful, and its startup can stall.
func isWSLBashLauncher(p string) bool {
	if !strings.EqualFold(filepath.Base(p), "bash.exe") {
		return false
	}
	parts := strings.FieldsFunc(strings.ToLower(filepath.Clean(p)), func(r rune) bool {
		return r == '\\' || r == '/'
	})
	for _, part := range parts[:len(parts)-1] {
		if part == "system32" || part == "windowsapps" {
			return true
		}
	}
	return false
}
