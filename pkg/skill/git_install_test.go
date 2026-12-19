package skill

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/testkit"
)

// fakeGit installs a shell script named git at the front of PATH and returns
// the directory holding it (a test may rewrite the script's body between
// calls by writing it again).
//
// On Windows the script also gets a .bat shim: the loader there resolves
// executables through PATHEXT, a bare "git" is none of them, and without the
// shim the fake silently yielded to the real git in PATH — a test pinning
// git's behaviour would have been pinning the network instead. The shim runs
// the same script through the POSIX shell a Git for Windows install provides.
func fakeGit(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "git")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatalf("write fake git: %v", err)
	}
	if runtime.GOOS == "windows" {
		sh, ok := testkit.POSIXShellForWindows()
		if !ok {
			t.Skip("no POSIX shell (Git for Windows) is installed")
		}
		shim := "@\"" + sh + "\" \"%~dp0git\" %*\r\n"
		if err := os.WriteFile(filepath.Join(dir, "git.bat"), []byte(shim), 0o644); err != nil {
			t.Fatalf("write fake git shim: %v", err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

// TestGitOutDeadlineHoldsWhenAGrandchildKeepsThePipe pins the root cause of the
// /skills freeze: git spawns helpers that inherit stdout/stderr, so killing git
// at the deadline left cmd.Wait blocked on the pipes until the helper exited —
// a 2 s deadline measured 1m15s. WaitDelay is what bounds it.
func TestGitOutDeadlineHoldsWhenAGrandchildKeepsThePipe(t *testing.T) {
	fakeGit(t, "sleep 5 &\nwait")
	previous := gitKillGrace
	gitKillGrace = 200 * time.Millisecond
	t.Cleanup(func() { gitKillGrace = previous })

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _ = gitOut(ctx, "", "ls-remote", "https://example.invalid/x.git", "HEAD")
	elapsed := time.Since(start)
	// Unfixed this blocks for the script's full 5 s; the deadline plus the
	// grace is the bound the callers depend on.
	if elapsed >= 2*time.Second {
		t.Fatalf("gitOut returned after %v: a deadline does not bound the call while a grandchild holds the pipes", elapsed)
	}
}

// TestCachedRemoteHeadNeverProbes pins the read side: an unanswered repository
// reports cached=false and runs no git at all.
func TestCachedRemoteHeadNeverProbes(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "probed")
	fakeGit(t, fmt.Sprintf("printf ran > %q", marker))
	ForgetRemoteHeadCache()
	t.Cleanup(ForgetRemoteHeadCache)

	rev, ok, cached := CachedRemoteHead("https://example.invalid/x.git")
	if rev != "" || ok || cached {
		t.Fatalf("CachedRemoteHead = (%q, %v, %v), want an empty unanswered report", rev, ok, cached)
	}
	time.Sleep(100 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("CachedRemoteHead ran git; the panel path must only ever read the cache")
	}
}

// TestPrimeRemoteHeadFillsTheCache pins the write side: asking for a probe
// returns at once, and the answer the probe fetched is what the next read
// reports.
func TestPrimeRemoteHeadFillsTheCache(t *testing.T) {
	const want = "0123456789abcdef0123456789abcdef01234567"
	dir := t.TempDir()
	started := filepath.Join(dir, "probe-started")
	release := filepath.Join(dir, "probe-release")
	// The probe writes a marker and then blocks until it is released, so a
	// PrimeRemoteHead that returned while the release file is still absent
	// cannot have waited for the probe's answer — no wall-clock bound needed.
	fakeGit(t, fmt.Sprintf(
		"printf started > %q\nwhile [ ! -f %q ]; do sleep 0.01; done\necho %s",
		started, release, want))
	previous := remoteHeadPrimeTimeout
	remoteHeadPrimeTimeout = 30 * time.Second
	t.Cleanup(func() {
		// Release a probe still blocked when the test fails, then restore the
		// production timeout. A failed run leaves the timeout alone so the
		// restore cannot race a probe goroutine still reading it.
		_ = os.WriteFile(release, nil, 0o644)
		if !t.Failed() {
			remoteHeadPrimeTimeout = previous
		}
	})
	ForgetRemoteHeadCache()
	t.Cleanup(ForgetRemoteHeadCache)

	repo := "https://example.invalid/x.git"
	returned := make(chan struct{})
	go func() {
		PrimeRemoteHead(repo)
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("PrimeRemoteHead blocked; it must return without waiting for the probe")
	}
	// Wait for the probe to be blocked on its release file before asserting:
	// the wanted revision cannot be cached while the probe is still blocked.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the background probe never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, _, cached := CachedRemoteHead(repo); cached {
		t.Fatal("CachedRemoteHead answered while the probe was still blocked")
	}
	if err := os.WriteFile(release, nil, 0o644); err != nil {
		t.Fatalf("release probe: %v", err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		rev, ok, cached := CachedRemoteHead(repo)
		if cached {
			if !ok || rev != want {
				t.Fatalf("cached probe = (%q, %v), want (%q, true)", rev, ok, want)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the background probe never answered")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestPrimeRemoteHeadProbesOncePerRepository pins the in-flight de-duplication:
// a listing recomputes every row, so the same repository asked repeatedly must
// start one probe, not one per row.
func TestPrimeRemoteHeadProbesOncePerRepository(t *testing.T) {
	countFile := filepath.Join(t.TempDir(), "count")
	fakeGit(t, fmt.Sprintf(
		"echo x >> %q\necho %s", countFile, "0123456789abcdef0123456789abcdef01234567"))
	ForgetRemoteHeadCache()
	t.Cleanup(ForgetRemoteHeadCache)

	repo := "https://example.invalid/x.git"
	for i := 0; i < 20; i++ {
		PrimeRemoteHead(repo)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, _, cached := CachedRemoteHead(repo); cached {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the background probe never answered")
		}
		time.Sleep(10 * time.Millisecond)
	}
	raw, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatalf("read probe count: %v", err)
	}
	if got := strings.Count(string(raw), "\n"); got != 1 {
		t.Fatalf("20 requests started %d probes, want 1", got)
	}
}
