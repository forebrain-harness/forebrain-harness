// The directory watch's contract (plan 466): a burst of entry changes is
// reported once, an atomic replace is an entry change, the watcher stops when
// it is told to — and it does not touch its descriptors after it has ended —
// and a directory that goes away reports once and ends. Every case runs on
// macOS, Linux and Windows: the point of the platform files is that the answer
// is the same on all three.
package peer

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// watchCounter counts the callbacks a watch made, so a case can say "exactly
// once".
type watchCounter struct {
	n atomic.Int32
}

func (c *watchCounter) onChange() { c.n.Add(1) }

func (c *watchCounter) count() int { return int(c.n.Load()) }

// waitForCount waits until the counter reaches want, and fails naming what was
// seen instead.
func (c *watchCounter) waitForCount(t *testing.T, want int) {
	t.Helper()
	// Directory notifications are delivered after the quiesce window and can
	// queue behind other work on a loaded machine; a second is not a bound.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if c.count() >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("onChange calls = %d after five seconds, want %d", c.count(), want)
}

// startWatch starts a watch on dir, skipping the case on a platform whose
// answer is ErrWatchUnsupported.
func startWatch(t *testing.T, dir string, onChange func()) (stop func(), ended <-chan struct{}) {
	t.Helper()
	stop, ended, err := WatchDir(dir, onChange)
	if errors.Is(err, ErrWatchUnsupported) {
		t.Skipf("directory watches are not implemented on %s", runtime.GOOS)
	}
	if err != nil {
		t.Fatalf("watch %s: %v", dir, err)
	}
	t.Cleanup(stop)
	return stop, ended
}

// writeRecord writes one record into dir, the way a process registering does.
func writeRecord(t *testing.T, dir string, pid int) {
	t.Helper()
	rec := Record{PID: pid, Kind: "interactive", Name: fmt.Sprintf("peer-%d", pid)}
	if err := WriteRecord(dir, rec); err != nil {
		t.Fatal(err)
	}
}

// TestWatchDirReportsABurstOnce pins the debounce: a process registering writes
// its record and its key, and one leaving removes them, and a reader hears the
// whole burst once.
func TestWatchDirReportsABurstOnce(t *testing.T) {
	dir := t.TempDir()
	var calls watchCounter
	startWatch(t, dir, calls.onChange)

	writeRecord(t, dir, 5001)
	time.Sleep(10 * time.Millisecond)
	writeRecord(t, dir, 5002)
	time.Sleep(10 * time.Millisecond)
	if err := os.Remove(filepath.Join(dir, "5001.json")); err != nil {
		t.Fatal(err)
	}
	calls.waitForCount(t, 1)

	// A quiet directory reports nothing more, however long it stays quiet.
	time.Sleep(300 * time.Millisecond)
	if got := calls.count(); got != 1 {
		t.Fatalf("onChange calls = %d while quiet, want 1", got)
	}

	writeRecord(t, dir, 5003)
	calls.waitForCount(t, 2)
}

// TestWatchDirSeesAnAtomicReplace pins the write path a record takes: a
// temporary file renamed over the record is one change of the directory, with
// no partial file a reader could see.
func TestWatchDirSeesAnAtomicReplace(t *testing.T) {
	dir := t.TempDir()
	var calls watchCounter
	startWatch(t, dir, calls.onChange)

	writeRecord(t, dir, 5004)
	calls.waitForCount(t, 1)
	// The replacement is what a heartbeat does: write, rename over.
	writeRecord(t, dir, 5004)
	calls.waitForCount(t, 2)
}

// TestWatchDirStopEndsIt pins the stop side: a watcher blocked on the kernel
// returns, reports nothing, and never again reports a change.
func TestWatchDirStopEndsIt(t *testing.T) {
	dir := t.TempDir()
	var calls watchCounter
	stop, _ := startWatch(t, dir, calls.onChange)

	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("stop did not return within a second")
	}
	if got := calls.count(); got != 0 {
		t.Fatalf("onChange calls = %d after stop, want 0", got)
	}

	writeRecord(t, dir, 5005)
	time.Sleep(300 * time.Millisecond)
	if got := calls.count(); got != 0 {
		t.Fatalf("onChange calls = %d after stop, want 0", got)
	}
	// Stopping again is safe, and still silent.
	stop()
	if got := calls.count(); got != 0 {
		t.Fatalf("onChange calls = %d after a second stop, want 0", got)
	}
}

// TestWatchDirReportsAGoneDirectoryOnce pins the ending: a directory that is
// removed is a change nobody would otherwise notice, so the reader is told
// once, the watch reports it ended, and a later stop touches nothing — a
// descriptor number reused by the process must not be closed or written to.
func TestWatchDirReportsAGoneDirectoryOnce(t *testing.T) {
	dir := t.TempDir()
	var calls watchCounter
	stop, ended := startWatch(t, dir, calls.onChange)

	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	calls.waitForCount(t, 1)
	select {
	case <-ended:
	case <-time.After(time.Second):
		t.Fatal("the watch did not report its ending")
	}

	// Hand the process 64 fresh descriptors at the numbers the watch's own
	// just released, so a stop that closed or wrote to them would be caught.
	var files []*os.File
	for i := 0; i < 64; i++ {
		path := filepath.Join(t.TempDir(), fmt.Sprintf("f%d", i))
		file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file)
	}
	defer func() {
		for _, file := range files {
			file.Close()
		}
	}()

	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stop()
		}()
	}
	wg.Wait()

	if got := calls.count(); got != 1 {
		t.Fatalf("onChange calls = %d, want exactly 1", got)
	}
	for i, file := range files {
		data, err := os.ReadFile(file.Name())
		if err != nil {
			t.Fatalf("file %d: %v", i, err)
		}
		if len(data) != 0 {
			t.Fatalf("file %d holds %q, want it untouched", i, data)
		}
	}
}

// TestWatchDirPlatformSupport pins which platforms have a watch at all: the
// three that ship do, and everywhere else says ErrWatchUnsupported rather than
// pretending to watch.
func TestWatchDirPlatformSupport(t *testing.T) {
	dir := t.TempDir()
	stop, _, err := WatchDir(dir, func() {})
	switch runtime.GOOS {
	case "darwin", "linux", "windows":
		if err != nil {
			t.Fatalf("watch on %s: %v", runtime.GOOS, err)
		}
		stop()
	default:
		if !errors.Is(err, ErrWatchUnsupported) {
			t.Fatalf("watch on %s = %v, want ErrWatchUnsupported", runtime.GOOS, err)
		}
	}
}
