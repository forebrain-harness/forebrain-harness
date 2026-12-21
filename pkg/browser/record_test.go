package browser

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRecordWriteRead(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "run", "browser")
	rec := Record{
		PID:       int64(os.Getpid()),
		StartedAt: ProcessStart(os.Getpid()),
		Endpoint:  filepath.Join(dir, "x.sock"),
		Version:   "v1.2.3",
		CWD:       "/tmp",
		Surface:   "tui",
	}
	path, err := WriteRecord(dir, rec)
	if err != nil {
		t.Fatalf("WriteRecord: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat record: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("record mode = %o, want 600", mode)
	}
	got, err := ReadRecords(dir)
	if err != nil {
		t.Fatalf("ReadRecords: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("ReadRecords returned %d records, want 1", len(got))
	}
	if got[0].PID != rec.PID || got[0].Endpoint != rec.Endpoint || got[0].Surface != "tui" || got[0].StartedAt != rec.StartedAt {
		t.Fatalf("record round trip lost fields: %+v", got[0])
	}
}

func TestRecordSkipsDeadPID(t *testing.T) {
	dir := t.TempDir()
	dead := int64(1 << 22)
	if ProcessStart(int(dead)) != 0 {
		t.Skipf("pid %d unexpectedly alive on this machine", dead)
	}
	if _, err := WriteRecord(dir, Record{PID: dead, Endpoint: "/nonexistent/sock"}); err != nil {
		t.Fatalf("WriteRecord: %v", err)
	}
	got, err := ReadRecords(dir)
	if err != nil {
		t.Fatalf("ReadRecords: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ReadRecords kept a dead pid's record: %+v", got)
	}
}

func TestRecordSkipsStaleStart(t *testing.T) {
	dir := t.TempDir()
	pid := int64(os.Getpid())
	start := ProcessStart(int(pid))
	if start == 0 {
		t.Skip("this platform reports no process start time")
	}
	if _, err := WriteRecord(dir, Record{PID: pid, StartedAt: start - 60000, Endpoint: "/nonexistent/sock"}); err != nil {
		t.Fatalf("WriteRecord: %v", err)
	}
	got, err := ReadRecords(dir)
	if err != nil {
		t.Fatalf("ReadRecords: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ReadRecords kept a record whose start time does not match: %+v", got)
	}
}

func TestRecordSkipsCorruptFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "1.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadRecords(dir)
	if err != nil {
		t.Fatalf("ReadRecords: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ReadRecords kept a corrupt record: %+v", got)
	}
	if _, err := ReadRecords(filepath.Join(t.TempDir(), "missing")); err != nil {
		t.Fatalf("ReadRecords on a missing directory: %v", err)
	}
}
