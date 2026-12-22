//go:build !windows

package lsp

import (
	"os/exec"
	"strconv"
	"strings"
)

// processState reports the process state ps knows, or "" when the process is
// gone.
func processState(pid int) string {
	out, err := exec.Command("ps", "-o", "state=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
