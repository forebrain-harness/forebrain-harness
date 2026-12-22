package appserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/lsp"
	"github.com/forebrain-harness/forebrain-harness/pkg/peer"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

func TestDispatchHTTPRPCAnswersWithTheRouterReply(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/projects" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"projects":[]}`))
	})
	out, err := DispatchRPC(context.Background(), handler, "http",
		json.RawMessage(`{"method":"GET","path":"/api/v1/projects"}`))
	if err != nil {
		t.Fatalf("DispatchRPC: %v", err)
	}
	reply, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("reply type %T, want map", out)
	}
	if reply["status"] != http.StatusOK {
		t.Fatalf("status = %v, want 200", reply["status"])
	}
	if body, _ := reply["body"].(string); body != `{"projects":[]}` {
		t.Fatalf("body = %q", reply["body"])
	}
}

func TestDispatchRefusesNonAPIPathsAndUnknownMethods(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	if _, err := DispatchRPC(context.Background(), handler, "http",
		json.RawMessage(`{"method":"GET","path":"/health"}`)); err == nil {
		t.Fatal("a path outside /api/ must be refused")
	}
	if _, err := DispatchRPC(context.Background(), handler, "ws.open", nil); err == nil {
		t.Fatal("an unknown rpc method must be refused")
	}
}

func TestDispatchBinaryBodyCrossesAsBase64(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte{0x00, 0xff, 0x10})
	})
	out, err := DispatchRPC(context.Background(), handler, "http",
		json.RawMessage(`{"method":"GET","path":"/api/files/f1/download","binary":true}`))
	if err != nil {
		t.Fatalf("DispatchRPC: %v", err)
	}
	reply := out.(map[string]any)
	if got, _ := reply["body"].(string); got != base64.StdEncoding.EncodeToString([]byte{0x00, 0xff, 0x10}) {
		t.Fatalf("binary body = %q, want base64", reply["body"])
	}
}

// TestServeHandlerExitsOnEOFWithAQuietStdout is the spawn contract: a parent
// that closes stdin ends the process, and stdout carries nothing but frames.
func TestServeHandlerExitsOnEOFWithAQuietStdout(t *testing.T) {
	inRead, inWrite := io.Pipe()
	out := &bytes.Buffer{}
	done := make(chan error, 1)
	go func() {
		done <- ServeHandler(context.Background(), inRead, out, http.NotFoundHandler(), Options{})
	}()
	if err := inWrite.Close(); err != nil {
		t.Fatalf("close stdin: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ServeHandler returned %v, want nil on EOF", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ServeHandler did not exit after stdin EOF")
	}
	if out.Len() != 0 {
		t.Fatalf("stdout carried %d bytes of non-frame output: %q", out.Len(), out.String())
	}
}

func TestServeHandlerExitsOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	inRead, _ := io.Pipe()
	out := &bytes.Buffer{}
	done := make(chan error, 1)
	go func() { done <- ServeHandler(ctx, inRead, out, http.NotFoundHandler(), Options{}) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ServeHandler returned %v, want nil on cancel", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ServeHandler did not exit after cancellation")
	}
}

// TestServeHandlerCarriesALargeFrameThrough proves the raised limit is wired
// into the serving connection, not just offered: a frame above the package
// default is delivered to the router.
func TestServeHandlerCarriesALargeFrameThrough(t *testing.T) {
	raw := make([]byte, 50<<20) // base64 ~67 MiB, above the package 64 MiB limit
	for i := range raw {
		raw[i] = byte(i)
	}
	encoded := base64.StdEncoding.EncodeToString(raw)
	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      7,
		"method":  "http",
		"params": map[string]any{
			"method":     "POST",
			"path":       "/api/files",
			"body":       encoded,
			"bodyBase64": true,
		},
	}
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}

	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(jsonNumber(n)))
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- ServeHandler(ctx, inRead, outWrite, handler, Options{})
		_ = outWrite.Close()
	}()
	go func() { _ = lsp.WriteMessage(inWrite, body) }()

	reply, err := lsp.ReadMessage(bufio.NewReader(outRead))
	if err != nil {
		t.Fatalf("read reply: %v", err)
	}
	if !strings.Contains(string(reply), jsonNumber(int64(len(raw)))) {
		t.Fatalf("reply %s does not report the decoded %d-byte body", reply, len(raw))
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ServeHandler returned %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ServeHandler did not exit after cancellation")
	}
}

// TestServeHandlerCarriesALargeDownloadThrough is the outbound half of the B1
// contract: a ~50 MiB binary answer (base64 ~67 MiB) must round-trip without
// the connection ending on ErrWriteStalled.
func TestServeHandlerCarriesALargeDownloadThrough(t *testing.T) {
	raw := make([]byte, 50<<20)
	for i := range raw {
		raw[i] = byte(i)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(raw)
	})
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- ServeHandler(ctx, inRead, outWrite, handler, Options{})
		_ = outWrite.Close()
	}()
	request, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      9,
		"method":  "http",
		"params": map[string]any{
			"method": "GET",
			"path":   "/api/files/f1/download",
			"binary": true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = lsp.WriteMessage(inWrite, request) }()

	body := readFramedMessage(t, outRead)
	var reply struct {
		Result struct {
			Status int    `json:"status"`
			Body   string `json:"body"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		t.Fatalf("decode reply: %v", err)
	}
	if reply.Result.Status != http.StatusOK {
		t.Fatalf("download status = %d, want 200", reply.Result.Status)
	}
	got, err := base64.StdEncoding.DecodeString(reply.Result.Body)
	if err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if len(got) != len(raw) || !bytes.Equal(got, raw) {
		t.Fatalf("downloaded %d bytes, want the %d-byte body", len(got), len(raw))
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ServeHandler returned %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ServeHandler did not exit after cancellation")
	}
}

func TestOptionsDefaultsMatchTheStdioContract(t *testing.T) {
	o := Options{}
	if got := o.maxMessageBytes(); got != DefaultMaxMessageBytes {
		t.Fatalf("maxMessageBytes = %d, want DefaultMaxMessageBytes %d", got, DefaultMaxMessageBytes)
	}
	if DefaultMaxMessageBytes != 128<<20 || DefaultMaxOutboxBytes != 128<<20 {
		t.Fatalf("the stdio frame bounds must stay 128 MiB, got in=%d out=%d", DefaultMaxMessageBytes, DefaultMaxOutboxBytes)
	}
	if got := o.maxOutboxBytes(); got != DefaultMaxOutboxBytes {
		t.Fatalf("maxOutboxBytes = %d, want DefaultMaxOutboxBytes %d", got, DefaultMaxOutboxBytes)
	}
	if got := o.stallTimeout(); got != DefaultWriteStallTimeout {
		t.Fatalf("stallTimeout = %s, want DefaultWriteStallTimeout %s", got, DefaultWriteStallTimeout)
	}
	if DefaultWriteStallTimeout != 10*time.Minute {
		t.Fatalf("DefaultWriteStallTimeout = %s, want the documented 10m", DefaultWriteStallTimeout)
	}
}

// readFramedMessage reads one Content-Length frame, with no package limit: the
// whole point is that a large answer crosses.
func readFramedMessage(t *testing.T, r io.Reader) []byte {
	t.Helper()
	br := bufio.NewReader(r)
	length := -1
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("read header: %v", err)
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if line == "" {
			break
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			t.Fatalf("malformed header %q", line)
		}
		if strings.EqualFold(strings.TrimSpace(name), "Content-Length") {
			n, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil {
				t.Fatalf("parse Content-Length %q: %v", value, err)
			}
			length = n
		}
	}
	if length < 0 {
		t.Fatal("frame has no Content-Length")
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(br, body); err != nil {
		t.Fatalf("read frame body: %v", err)
	}
	return body
}

func jsonNumber(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// TestBuildServesTheRESTAPIWithoutCron is the assembly check: the same core the
// gateway builds serves projects here, registered as a terminal replica with no
// address, and never starts the cron scheduler.
func TestBuildServesTheRESTAPIWithoutCron(t *testing.T) {
	home := t.TempDir()
	t.Setenv("OPENAI_API_KEY", "test-key")
	t.Setenv("FOREBRAIN_HOME", home)
	cfgPath := filepath.Join(home, "forebrain.yaml")
	seed := "agents:\n  definitions:\n    main:\n      primary: true\n      llm_providers:\n" +
		"        - provider: openai\n          model: gpt-main\n          api_key: ${OPENAI_API_KEY}\n          base_url: http://localhost:0/v1\n" +
		"    review:\n      primary: true\n      llm_providers:\n" +
		"        - provider: openai\n          model: gpt-review\n          api_key: ${OPENAI_API_KEY}\n          base_url: http://localhost:0/v1\n"
	if err := os.WriteFile(cfgPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	// A model row is what makes the agent switch itself succeed; the plugin
	// installs one through /connect, the test writes it directly before the
	// process opens its database.
	if err := os.MkdirAll(filepath.Join(home, "state"), 0o755); err != nil {
		t.Fatal(err)
	}
	seedDB, err := state.OpenStateFromHome(context.Background(), home, "")
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	if _, err := (&state.LLMModelStore{DB: seedDB}).Create(context.Background(), state.LLMModel{
		ID: "llm-test", Provider: "openai", Model: "gpt-review",
		BaseURL: "http://localhost:0/v1", APIKey: "test-key",
	}); err != nil {
		t.Fatalf("seed model row: %v", err)
	}
	if err := seedDB.Close(); err != nil {
		t.Fatalf("close seeded state: %v", err)
	}

	core, handler, err := Build(context.Background(), Options{})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer core.Close()

	resp, err := Dispatch(context.Background(), handler, http.MethodGet, "/api/v1/projects", nil, nil)
	if err != nil {
		t.Fatalf("dispatch projects: %v", err)
	}
	if resp.Status != http.StatusOK {
		t.Fatalf("GET /api/v1/projects = %d %s, want 200", resp.Status, resp.Body)
	}
	if got := core.Env.Cron().AgentID(); got != "" {
		t.Fatalf("cron agent = %q, want none bound", got)
	}
	// The switch path must leave no scheduler running either.
	switchResp, err := Dispatch(context.Background(), handler, http.MethodPost,
		"/api/agents/primary/switch",
		http.Header{"Content-Type": []string{"application/json"}},
		[]byte(`{"agent_id":"review"}`))
	if err != nil {
		t.Fatalf("dispatch agent switch: %v", err)
	}
	if switchResp.Status != http.StatusOK {
		t.Fatalf("switch = %d %s, want 200", switchResp.Status, switchResp.Body)
	}
	if got := core.Env.Cron().AgentID(); got != "" {
		t.Fatalf("cron agent after a switch = %q, want none bound", got)
	}
	owner := core.Env.Runner.Deps.RunRT.Owner
	var kind, addr string
	err = core.Env.SQL.QueryRowContext(context.Background(),
		`SELECT kind, internal_addr FROM fb_run_owners WHERE owner=?`, owner).Scan(&kind, &addr)
	if err != nil {
		t.Fatalf("read replica row: %v", err)
	}
	if kind != "tui" || addr != "" {
		t.Fatalf("replica kind=%q addr=%q, want tui and empty", kind, addr)
	}
}

// peerSocketDir makes a directory for endpoints where the platform wants them:
// /tmp on darwin and linux, because a socket path may not exceed 103 bytes and
// t.TempDir is too deep on macOS for that, and the platform default on Windows,
// where an endpoint is a pipe name with no length limit.
func peerSocketDir(t *testing.T) string {
	t.Helper()
	base := ""
	if runtime.GOOS != "windows" {
		base = "/tmp"
	}
	dir, err := os.MkdirTemp(base, "fbp")
	if err != nil {
		t.Fatalf("socket directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// waitForPeerRecord polls this process's record out of dir.
func waitForPeerRecord(t *testing.T, dir string) *peer.Record {
	t.Helper()
	// The app-server builds its process environment before it registers; under
	// a full parallel test run that can take far longer than the old 15s.
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		for _, rec := range peer.ReadRecords(dir) {
			if rec.PID == os.Getpid() {
				return &rec
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("no peer record in %s after 90s", dir)
	return nil
}

// TestServeRegistersTheWindowAsAPeer pins the app-server's registration (plan
// 464): the window is a local peer from the moment it serves, its record says
// which surface it is, and it lists no agent until a page binds a conversation.
// Closing the channel takes the registration away with it.
func TestServeRegistersTheWindowAsAPeer(t *testing.T) {
	peersDir := t.TempDir()
	t.Setenv("FOREBRAIN_PEERS_DIR", peersDir)
	t.Setenv("FOREBRAIN_PEER_SOCKET_DIR", peerSocketDir(t))
	seedHome(t)

	inRead, inWrite := io.Pipe()
	out := &bytes.Buffer{}
	done := make(chan error, 1)
	go func() { done <- Serve(context.Background(), inRead, out, Options{}) }()

	layout := peer.NewLayout(false)
	rec := waitForPeerRecord(t, layout.Dir)
	if rec.Forebrain == nil || rec.Forebrain.Surface != "vscode" {
		t.Fatalf("extension block = %+v, want surface vscode", rec.Forebrain)
	}
	if rec.Entrypoint != "forebrain-vscode" {
		t.Fatalf("entrypoint = %q, want forebrain-vscode", rec.Entrypoint)
	}
	if len(rec.Forebrain.Agents) != 0 {
		t.Fatalf("agents = %+v, want none before a page binds a conversation", rec.Forebrain.Agents)
	}

	if err := inWrite.Close(); err != nil {
		t.Fatalf("close stdin: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve returned %v, want nil on EOF", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Serve did not exit after stdin EOF")
	}
	entries, err := os.ReadDir(layout.Dir)
	if err != nil {
		t.Fatalf("read the rendezvous directory: %v", err)
	}
	pid := strconv.Itoa(os.Getpid())
	for _, entry := range entries {
		if entry.Name() == pid+".json" || strings.HasPrefix(entry.Name(), pid+".") {
			t.Fatalf("%s survived the window's exit", entry.Name())
		}
	}
}

// TestServeStillServesWhenRegistrationFails pins the failure path (plan 464): a
// rendezvous directory the process cannot use costs a warning and nothing else
// — the window answers its host exactly as before.
func TestServeStillServesWhenRegistrationFails(t *testing.T) {
	t.Setenv("FOREBRAIN_PEERS_DIR", t.TempDir())
	// A directory that cannot exist: its parent is a regular file, so creating
	// the endpoint namespace fails and StartPeers only warns.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FOREBRAIN_PEER_SOCKET_DIR", filepath.Join(blocker, "socks"))
	seedHome(t)

	serverRead, clientWrite := io.Pipe() // the host's requests
	clientRead, serverWrite := io.Pipe() // the window's answers
	done := make(chan error, 1)
	go func() {
		done <- Serve(context.Background(), serverRead, serverWrite, Options{})
		_ = serverWrite.Close()
	}()
	client := lsp.NewConn(clientRead, clientWrite, lsp.ConnOptions{
		MaxMessageBytes:   128 << 20,
		MaxOutboxBytes:    128 << 20,
		WriteStallTimeout: time.Minute,
	})
	t.Cleanup(func() {
		_ = clientWrite.Close()
		_ = client.Close()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Error("the window did not exit")
		}
	})

	var reply struct {
		Status int    `json:"status"`
		Body   string `json:"body"`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := client.Call(ctx, "http", map[string]any{"method": "GET", "path": "/api/v1/projects"}, &reply); err != nil {
		t.Fatalf("http rpc: %v", err)
	}
	if reply.Status != http.StatusOK {
		t.Fatalf("GET /api/v1/projects = %d %s, want 200", reply.Status, reply.Body)
	}
}
