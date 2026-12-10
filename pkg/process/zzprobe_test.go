package process

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestProbeProcWatch2(t *testing.T) {
	env := peerTestEnvFor(t, "tui", nil)
	if err := os.MkdirAll(env.dirs.fbDir, 0o700); err != nil {
		t.Fatal(err)
	}
	blocker := filepath.Join(env.dirs.fbDir, fmt.Sprintf("%d.json", os.Getpid()))
	if err := os.Mkdir(blocker, 0o700); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	cancel := env.SubscribePeerTree(func() { calls.Add(1) })
	defer cancel()
	stop := env.StartPeers(context.Background(), PeerSurface{Kind: "tui", CurrentSession: func() string { return "cli-failed" }})
	defer stop()
	time.Sleep(300 * time.Millisecond)
	_, statErr := os.Stat(blocker)
	t.Logf("blocker still there: %v", statErr == nil)
	_, recErr := os.Stat(filepath.Join(env.dirs.fbDir, fmt.Sprintf("%d.json", os.Getpid())))
	t.Logf("record file exists: %v", recErr == nil)
	t.Logf("calls after start: %d", calls.Load())

	if err := peerWriteProbe(t, env); err != nil {
		t.Logf("write probe failed: %v", err)
	}
	time.Sleep(600 * time.Millisecond)
	t.Logf("calls after write: %d", calls.Load())
}

func peerWriteProbe(t *testing.T, env *peerTestEnv) error {
	path := filepath.Join(env.dirs.fbDir, fmt.Sprintf("%d.json", os.Getppid()))
	return os.WriteFile(path, []byte("{}"), 0o644)
}
