// Registration records: <home>/run/browser/<pid>.json, one per running
// harness process, written atomically on start and removed on close. The host
// relay scans the directory every two seconds and dials every record whose
// process is still alive under the same start time.
package browser

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Record is one harness process's registration.
type Record struct {
	// PID is the process listening on Endpoint.
	PID int64 `json:"pid"`
	// StartedAt is the process's start time in Unix milliseconds, which is
	// what tells a recycled pid from the process that wrote the record.
	StartedAt int64 `json:"startedAt"`
	// Endpoint is the socket path on unix, "127.0.0.1:<port>" on Windows.
	Endpoint string `json:"endpoint"`
	// Token is the per-process secret the Windows loopback transport asks
	// for; empty on unix, where the socket's mode and the peer's uid are the
	// admission check.
	Token string `json:"token,omitempty"`
	// Version is the forebrain version that wrote the record.
	Version string `json:"version"`
	// CWD is the process's working directory, for the extension's status view.
	CWD string `json:"cwd"`
	// Surface is "tui", "gateway" or "app-server".
	Surface string `json:"surface"`
}

// RecordsDir is the directory the records and sockets of one home live in.
func RecordsDir(home string) string {
	return filepath.Join(home, "run", "browser")
}

// ProcessStart reports the process's start time in Unix milliseconds, or 0
// when the platform cannot tell (or the process does not exist). Callers
// compare only non-zero values: 0 means "unknown", never "different".
func ProcessStart(pid int) int64 {
	if pid <= 0 {
		return 0
	}
	start, ok := procStart(pid)
	if !ok {
		return 0
	}
	return start
}

// WriteRecord writes rec to dir/<pid>.json atomically (temporary file plus
// rename) with mode 0600, creating dir owner-only.
func WriteRecord(dir string, rec Record) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", errors.New("browser: record directory is required")
	}
	if rec.PID <= 0 {
		return "", errors.New("browser: record needs a positive pid")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".record-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return "", err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	path := filepath.Join(dir, strconv.FormatInt(rec.PID, 10)+".json")
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	return path, nil
}

// ReadRecords reads every live record in dir. A file that does not parse, or
// names a process that no longer exists or now runs under another start time,
// is skipped: a crashed harness must not keep the host dialing it forever.
func ReadRecords(dir string) ([]Record, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []Record
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var rec Record
		if err := json.Unmarshal(data, &rec); err != nil {
			continue
		}
		if rec.PID <= 0 || strings.TrimSpace(rec.Endpoint) == "" {
			continue
		}
		if !recordAlive(rec) {
			continue
		}
		out = append(out, rec)
	}
	return out, nil
}

// recordAlive reports whether rec still describes a running process: one whose
// start time matches the one the record captured, when the platform can report
// it.
func recordAlive(rec Record) bool {
	start, ok := procStart(int(rec.PID))
	if !ok {
		return false
	}
	if start != 0 && rec.StartedAt != 0 && start != rec.StartedAt {
		return false
	}
	return true
}

// removeStaleFiles deletes the records and sockets in dir whose process is
// gone: what a crashed harness leaves behind. A file whose name is not a pid
// is left alone.
func removeStaleFiles(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		ext := filepath.Ext(name)
		if ext != ".json" && ext != ".sock" {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSuffix(name, ext))
		if err != nil || pid <= 0 {
			continue
		}
		path := filepath.Join(dir, name)
		if ext == ".json" {
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			var rec Record
			if err := json.Unmarshal(data, &rec); err != nil {
				_ = os.Remove(path)
				continue
			}
			if !recordAlive(rec) {
				_ = os.Remove(path)
			}
			continue
		}
		if _, ok := procStart(pid); !ok {
			_ = os.Remove(path)
		}
	}
}

// recordError wraps a record failure with the path it was about, so a log line
// names the file.
func recordError(op, path string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("browser: %s %s: %w", op, path, err)
}
