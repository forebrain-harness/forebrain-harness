package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/lsp"
)

// buildAppServer compiles the real CLI once per test. The suite already builds
// helper binaries this way (pkg/lsp), and the spawn contract is only proven by
// the process itself.
func buildAppServer(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	// The built file carries the platform's executable suffix: the loader
	// only runs an extensionless PE when handed one by its exact name, and
	// go build on Windows writes forebrain.exe.
	name := "forebrain"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(t.TempDir(), name)
	cmd := exec.Command("go", "build", "-tags", "fts5", "-o", exe, "./cmd/forebrain")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=1",
		"PKG_CONFIG_PATH="+filepath.Join(root, "third_party", "pdfium", runtime.GOOS+"_"+runtime.GOARCH))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build forebrain: %v\n%s", err, out)
	}
	return exe
}

func newAppServerHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "state"), 0o755); err != nil {
		t.Fatal(err)
	}
	seed := "agents:\n  definitions:\n    main:\n      primary: true\n      llm_providers:\n" +
		"        - provider: openai\n          model: gpt-main\n          api_key: ${OPENAI_API_KEY}\n          base_url: http://localhost:0/v1\n"
	if err := os.WriteFile(filepath.Join(home, "forebrain.yaml"), []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

type appServerProcess struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
}

func startAppServer(t *testing.T, home string) *appServerProcess {
	t.Helper()
	cmd := exec.Command(buildAppServer(t), "app-server")
	cmd.Env = append(os.Environ(), "FOREBRAIN_HOME="+home, "OPENAI_API_KEY=test-key")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	rawOut, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start app-server: %v", err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return &appServerProcess{cmd: cmd, stdin: stdin, stdout: bufio.NewReader(rawOut)}
}

func (p *appServerProcess) call(t *testing.T, method string, params map[string]any) map[string]any {
	t.Helper()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	if err := lsp.WriteMessage(p.stdin, body); err != nil {
		t.Fatalf("write request: %v", err)
	}
	reply, err := lsp.ReadMessage(p.stdout)
	if err != nil {
		t.Fatalf("read reply: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(reply, &decoded); err != nil {
		t.Fatalf("decode reply %s: %v", reply, err)
	}
	return decoded
}

func (p *appServerProcess) wait(t *testing.T, what string) int {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- p.cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			if exit, ok := err.(*exec.ExitError); ok {
				return exit.ExitCode()
			}
			t.Fatalf("%s: wait: %v", what, err)
		}
		return 0
	case <-time.After(20 * time.Second):
		t.Fatalf("%s: app-server did not exit", what)
		return -1
	}
}

// TestAppServerStdioContract is the scriptable end-to-end check: a spawned
// process answers one REST request over stdio and exits 0 when stdin closes.
func TestAppServerStdioContract(t *testing.T) {
	proc := startAppServer(t, newAppServerHome(t))
	reply := proc.call(t, "http", map[string]any{"method": "GET", "path": "/api/v1/projects"})
	result, _ := reply["result"].(map[string]any)
	if result == nil {
		t.Fatalf("reply has no result: %v", reply)
	}
	if status, _ := result["status"].(float64); status != 200 {
		t.Fatalf("GET /api/v1/projects status = %v, want 200 (reply %v)", result["status"], reply)
	}
	// stdout carries frames only: nothing is buffered behind the answer, and no
	// startup banner ever reaches it.
	time.Sleep(50 * time.Millisecond)
	if n := proc.stdout.Buffered(); n != 0 {
		t.Fatalf("stdout carried %d extra bytes behind the reply frame", n)
	}
	if err := proc.stdin.Close(); err != nil {
		t.Fatalf("close stdin: %v", err)
	}
	if code := proc.wait(t, "EOF shutdown"); code != 0 {
		t.Fatalf("exit code after stdin EOF = %d, want 0", code)
	}
}

// TestAppServerExitsOnSIGTERM pins the second half of the lifecycle: a signal
// ends the process cleanly, without waiting for stdin.
func TestAppServerExitsOnSIGTERM(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SIGTERM is not deliverable on Windows")
	}
	proc := startAppServer(t, newAppServerHome(t))
	reply := proc.call(t, "http", map[string]any{"method": "GET", "path": "/api/v1/projects"})
	result, _ := reply["result"].(map[string]any)
	if status, _ := result["status"].(float64); status != 200 {
		t.Fatalf("GET /api/v1/projects status = %v, want 200", result["status"])
	}
	if err := proc.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM: %v", err)
	}
	if code := proc.wait(t, "SIGTERM shutdown"); code != 0 {
		t.Fatalf("exit code after SIGTERM = %d, want 0", code)
	}
}
