// The peer service's contract (plan 195 §4): the default FB registration, the
// source gate, the two modes and the switches between them, the CC side's
// hands-off rule, the placeholder inbox, the status the record carries, and
// the in-process helpers the extension block reads.
//
// Every case points all four directory overrides at its own temporary
// directories — a test binary without them would read and write the user's
// real entries — and both socket directories come from the platform's short
// temporary namespace: on darwin and linux /tmp, whose sticky bit is what the
// socket directory vetting expects.
package process

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/peer"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
)

// peerTestDirs points the four overrides at fresh directories and returns
// them. The FB rendezvous directory and the CC rendezvous directory start
// absent — their creation is the service's (FB) or forbidden (CC).
type peerTestDirs struct {
	fbDir  string
	fbSock string
	ccDir  string
	ccSock string
}

// socketTempBase is where a test's socket directory is created: /tmp where an
// endpoint is a file, because a socket path may not exceed 103 bytes and
// t.TempDir is too deep on macOS for that, and the platform temporary directory
// where an endpoint is a pipe name, which has no length limit but also no /tmp.
func socketTempBase() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	return "/tmp"
}

func peerTestDirsFor(t *testing.T) peerTestDirs {
	t.Helper()
	base := t.TempDir()
	fbSock, err := os.MkdirTemp(socketTempBase(), "fbp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(fbSock) })
	ccSock, err := os.MkdirTemp(socketTempBase(), "fbp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(ccSock) })
	dirs := peerTestDirs{
		fbDir:  filepath.Join(base, "fb-sessions"),
		fbSock: fbSock,
		ccDir:  filepath.Join(base, "cc-sessions"),
		ccSock: ccSock,
	}
	t.Setenv("FOREBRAIN_PEERS_DIR", dirs.fbDir)
	t.Setenv("FOREBRAIN_PEER_SOCKET_DIR", dirs.fbSock)
	t.Setenv("FOREBRAIN_PEERS_CC_DIR", dirs.ccDir)
	t.Setenv("FOREBRAIN_PEER_CC_SOCKET_DIR", dirs.ccSock)
	return dirs
}

// peerTestEnv builds the minimal environment the service reads: a launch
// directory and a run controller. The fast tick and the counting detection
// wrapper are installed and restored per test.
type peerTestEnv struct {
	*Environment
	dirs        peerTestDirs
	detectCalls *int
}

func peerTestEnvFor(t *testing.T, kind string, session func() string) *peerTestEnv {
	t.Helper()
	dirs := peerTestDirsFor(t)
	previousTick := peerTickInterval
	peerTickInterval = 20 * time.Millisecond
	t.Cleanup(func() { peerTickInterval = previousTick })
	calls := 0
	previousDetect := detectClaudeCode
	detectClaudeCode = func() bool {
		calls++
		return previousDetect()
	}
	t.Cleanup(func() { detectClaudeCode = previousDetect })
	launch := t.TempDir()
	env := &Environment{Root: t.TempDir(), LaunchDir: launch, Control: run.NewController()}
	if kind == "gateway" {
		// The gateway's agent list reads the session store; its emptiness is
		// what this harness needs.
		env.deps().RunRT = nil
	}
	return &peerTestEnv{Environment: env, dirs: dirs, detectCalls: &calls}
}

// setSwitch writes the interop switch into the snapshot the service reads.
func (env *peerTestEnv) setSwitch(on bool) {
	env.reloadMu.Lock()
	raw := env.RawConfigValue()
	if on {
		raw.Peers.ClaudeCode = appcfg.BoolPtr(true)
	} else {
		raw.Peers.ClaudeCode = nil
	}
	env.SetRawConfig(raw)
	env.reloadMu.Unlock()
}

// waitFor polls cond until it holds or the deadline passes.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// ownRecord reads this process's record out of dir.
func ownRecord(t *testing.T, dir string) *peer.Record {
	t.Helper()
	for _, rec := range peer.ReadRecords(dir) {
		if rec.PID == os.Getpid() {
			return &rec
		}
	}
	return nil
}

// dirNames lists a directory's file names, or nil when it does not exist.
func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, entry.Name())
	}
	return out
}

func TestStartPeersGatewayKeepsOnlyInProcessPeer(t *testing.T) {
	env := peerTestEnvFor(t, "gateway", nil)
	// Open installs the cross-process port before StartPeers; the gateway must
	// clear it while retaining the in-process delivery and display paths.
	env.deps().Peers = env.peerDirectory()
	stop := env.StartPeers(context.Background(), PeerSurface{Kind: "gateway"})
	t.Cleanup(stop)

	if env.deps().Peers != nil {
		t.Fatal("gateway retained a cross-process peer port")
	}
	if rec := ownRecord(t, env.dirs.fbDir); rec != nil {
		t.Fatalf("gateway registered a peer record: %+v", rec)
	}
	if env.peerDelivery == nil {
		t.Fatal("gateway lost in-process peer delivery")
	}
	if env.deps().PeerDisplay == nil {
		t.Fatal("gateway lost in-process peer display")
	}
}

// TestPeerServiceRegistersInFBModeByDefault pins the default: the switch off
// means FB mode without a single look at Claude Code's directories, with the
// record's protocol values and file modes exactly as the wire expects.
func TestPeerServiceRegistersInFBModeByDefault(t *testing.T) {
	env := peerTestEnvFor(t, "tui", func() string { return "cli-sess-default" })
	if err := os.MkdirAll(env.dirs.ccDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stop := env.StartPeers(context.Background(), PeerSurface{Kind: "tui", CurrentSession: func() string { return "cli-sess-default" }})
	defer stop()

	waitFor(t, "the FB record", func() bool { return ownRecord(t, env.dirs.fbDir) != nil })
	rec := ownRecord(t, env.dirs.fbDir)
	if rec.Kind != "interactive" || rec.Entrypoint != "forebrain-tui" {
		t.Fatalf("kind/entrypoint = %q/%q", rec.Kind, rec.Entrypoint)
	}
	if !strings.HasPrefix(rec.Version, "forebrain ") || rec.PeerProtocol != 1 {
		t.Fatalf("version/protocol = %q/%d", rec.Version, rec.PeerProtocol)
	}
	if len(rec.PeerFeatures) != 1 || rec.PeerFeatures[0] != "reply_across_default_dirs" {
		t.Fatalf("peerFeatures = %v", rec.PeerFeatures)
	}
	if rec.NameSource != "derived" || rec.Name == "" {
		t.Fatalf("name/source = %q/%q", rec.Name, rec.NameSource)
	}
	if rec.Cwd != env.LaunchDir || rec.SessionID != "cli-sess-default" {
		t.Fatalf("cwd/sessionId = %q/%q", rec.Cwd, rec.SessionID)
	}
	if rec.Forebrain == nil || rec.Forebrain.V != 1 || rec.Forebrain.Surface != "tui" || rec.Forebrain.Agents == nil {
		t.Fatalf("extension block = %+v", rec.Forebrain)
	}
	if rec.Status != peer.StatusIdle {
		t.Fatalf("status = %q, want idle", rec.Status)
	}
	if len(rec.Forebrain.Agents) != 1 || rec.Forebrain.Agents[0].ID != "cli-sess-default" || rec.Forebrain.Agents[0].Mode != "prompting" {
		t.Fatalf("agents = %+v", rec.Forebrain.Agents)
	}

	pid := fmt.Sprintf("%d", os.Getpid())
	keys := 0
	for _, name := range dirNames(t, env.dirs.fbDir) {
		if strings.HasPrefix(name, pid+".") && strings.HasSuffix(name, ".key") {
			keys++
			info, err := os.Stat(filepath.Join(env.dirs.fbDir, name))
			if err != nil {
				t.Fatalf("stat key %s: %v", name, err)
			}
			// A mode means nothing on Windows, where the file's own ACL is what
			// keeps it private.
			if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
				t.Fatalf("key %s mode = %v err=%v, want 0600", name, info.Mode().Perm(), err)
			}
		}
	}
	if keys != 1 {
		t.Fatalf("found %d key files, want 1", keys)
	}
	socket := peer.EndpointName(env.dirs.fbSock, pid+".sock")
	if runtime.GOOS != "windows" {
		// Where an endpoint is a file, only this user may open it. Where it
		// is a named pipe there is no file to stat: the pipe's own ACL is
		// what keeps it private.
		info, err := os.Stat(socket)
		if err != nil {
			t.Fatalf("socket: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("socket mode = %v, want 0600", info.Mode().Perm())
		}
	}

	// The two CC directories stay empty and the detector never ran.
	if got := dirNames(t, env.dirs.ccDir); len(got) != 0 {
		t.Fatalf("cc rendezvous dir = %v, want empty", got)
	}
	if got := dirNames(t, env.dirs.ccSock); len(got) != 0 {
		t.Fatalf("cc socket dir = %v, want empty", got)
	}
	time.Sleep(120 * time.Millisecond)
	if *env.detectCalls != 0 {
		t.Fatalf("detection ran %d times with the switch off, want 0", *env.detectCalls)
	}

	stop()
	waitFor(t, "the FB record to disappear", func() bool { return ownRecord(t, env.dirs.fbDir) == nil })
	if _, err := os.Stat(socket); !os.IsNotExist(err) {
		t.Fatalf("socket survived stop: %v", err)
	}
}

// TestPeerRecordListsBackgroundConversations pins what the record says about
// the conversations this process is still working on after the person left
// them: each one is an addressable agent of its own kind, in its own tree,
// and the conversation on screen still comes first.
func TestPeerRecordListsBackgroundConversations(t *testing.T) {
	env := peerTestEnvFor(t, "tui", func() string { return "sess-a" })
	launch := env.LaunchDir
	other := t.TempDir()
	stop := env.StartPeers(context.Background(), PeerSurface{
		Kind:           "tui",
		CurrentSession: func() string { return "sess-a" },
		SessionRoot: func(sid string) string {
			if sid == "sess-b" {
				return other
			}
			return launch
		},
	})
	defer stop()
	waitFor(t, "the FB record", func() bool { return ownRecord(t, env.dirs.fbDir) != nil })

	// Two conversations are running: the one on screen, and one the person
	// left behind.
	if _, err := env.Control.Begin(context.Background(), "run-a", "sess-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Control.Begin(context.Background(), "run-b", "sess-b"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the record to list both conversations", func() bool {
		rec := ownRecord(t, env.dirs.fbDir)
		return rec != nil && rec.Forebrain != nil && len(rec.Forebrain.Agents) == 2
	})
	agents := ownRecord(t, env.dirs.fbDir).Forebrain.Agents
	if agents[0].Kind != peer.AgentKindPrimary || agents[0].ID != "sess-a" {
		t.Fatalf("the first agent = %+v, want the conversation on screen", agents[0])
	}
	background := agents[1]
	if background.Kind != peer.AgentKindBackground || background.ID != "sess-b" {
		t.Fatalf("the second agent = %+v, want the background conversation", background)
	}
	if background.Root != other {
		t.Fatalf("the background conversation's root = %q, want %q", background.Root, other)
	}
	if background.Status != peer.StatusBusy {
		t.Fatalf("the background conversation's status = %q, want busy", background.Status)
	}
	if background.Name != peerSlug(filepath.Base(other)) {
		t.Fatalf("the background conversation's name = %q", background.Name)
	}
}

// TestPeerRecordListsAConversationWhoseOwnTurnEnded pins that a conversation
// whose own turn is over but whose dispatched subagents still run is still
// listed: those child runs are the work left behind, and the record has to
// say the conversation is busy.
func TestPeerRecordListsAConversationWhoseOwnTurnEnded(t *testing.T) {
	env := peerTestEnvFor(t, "tui", func() string { return "sess-a" })
	launch := env.LaunchDir
	other := t.TempDir()
	stop := env.StartPeers(context.Background(), PeerSurface{
		Kind:           "tui",
		CurrentSession: func() string { return "sess-a" },
		SessionRoot: func(sid string) string {
			if sid == "sess-b" {
				return other
			}
			return launch
		},
	})
	defer stop()
	waitFor(t, "the FB record", func() bool { return ownRecord(t, env.dirs.fbDir) != nil })

	// The conversation on screen is running.
	if _, err := env.Control.Begin(context.Background(), "run-a", "sess-a"); err != nil {
		t.Fatal(err)
	}
	// sess-b's own turn is over: only the subagent it dispatched still runs.
	env.Control.TrackChild("run-sub", "worker-9", "sess-b", func() {})
	waitFor(t, "the record to list the detached conversation", func() bool {
		rec := ownRecord(t, env.dirs.fbDir)
		return rec != nil && rec.Forebrain != nil && len(rec.Forebrain.Agents) == 2
	})
	agents := ownRecord(t, env.dirs.fbDir).Forebrain.Agents
	if agents[0].Kind != peer.AgentKindPrimary || agents[0].ID != "sess-a" {
		t.Fatalf("the first agent = %+v, want the conversation on screen", agents[0])
	}
	detached := agents[1]
	if detached.Kind != peer.AgentKindBackground || detached.ID != "sess-b" {
		t.Fatalf("the second agent = %+v, want the detached conversation", detached)
	}
	if detached.Status != peer.StatusBusy {
		t.Fatalf("the detached conversation's status = %q, want busy", detached.Status)
	}
	// The worker session is not a conversation: the child run never speaks for
	// one.
	for _, agent := range agents {
		if agent.ID == "worker-9" {
			t.Fatalf("the worker session is listed as an agent: %+v", agent)
		}
	}
}

// TestPeerRecordLeavesTheGatewayFaceAlone pins that the gateway's face says
// what it always said: its runs are tracked by the conversation they serve,
// and every one of them would read as a conversation this process had left
// behind.
//
// The gateway never registers a record of its own, so the face is exercised
// directly: what it would publish is the question.
func TestPeerRecordLeavesTheGatewayFaceAlone(t *testing.T) {
	env := peerTestEnvFor(t, "gateway", nil)
	if _, err := env.Control.Begin(context.Background(), "run-gw", "sess-gw"); err != nil {
		t.Fatal(err)
	}
	svc := &peerService{
		env:        env.Environment,
		surface:    PeerSurface{Kind: "gateway"},
		gatewayID:  "gw-1",
		name:       "gateway-1",
		startedAt:  time.Now().UnixMilli(),
		branch:     map[string]peerBranchEntry{},
		agentTrees: map[string]agentTreeEntry{},
	}
	_, agents := svc.statusAndAgentsLocked(env.LaunchDir)
	if len(agents) != 1 {
		t.Fatalf("the gateway's agents = %+v, want only the process itself", agents)
	}
	if agents[0].Kind != peer.AgentKindPrimary {
		t.Fatalf("the gateway's only agent = %+v, want the process itself", agents[0])
	}
}

// A conversation that was stopped leaves the record's background list at once.
// The cancel asks the run's own executor to unwind, and the run stays in the
// controller's table until that executor finishes it, so a list built from the
// table alone would keep naming a conversation the user just stopped (owner
// 2026-12-12).
func TestPeerRecordDropsAStoppedBackgroundConversation(t *testing.T) {
	env := peerTestEnvFor(t, "tui", nil)
	if _, err := env.Control.Begin(context.Background(), "run-a", "conv-a"); err != nil {
		t.Fatal(err)
	}
	svc := &peerService{
		env:        env.Environment,
		surface:    PeerSurface{Kind: "tui"},
		name:       "stopper",
		startedAt:  time.Now().UnixMilli(),
		branch:     map[string]peerBranchEntry{},
		agentTrees: map[string]agentTreeEntry{},
	}
	if got := svc.backgroundSessions("conv-cur"); len(got) != 1 || got[0] != "conv-a" {
		t.Fatalf("the background list = %+v, want the conversation whose run is live", got)
	}
	if !env.Control.Cancel("run-a", context.Canceled) {
		t.Fatal("the run was not cancelled")
	}
	if got := svc.backgroundSessions("conv-cur"); len(got) != 0 {
		t.Fatalf("the background list = %+v, want the stopped conversation gone", got)
	}
}

// captureHandler collects the control frames a test's sender server receives.
type captureHandler struct {
	frames chan peer.Frame
}

func (h *captureHandler) HandleFrame(ctx context.Context, in peer.Inbound) {
	if in.Frame.Type == peer.FrameTypeControl {
		select {
		case h.frames <- in.Frame:
		default:
		}
	}
}

// startSender listens on its own socket in socketDir and returns its address
// and the frames it receives.
func startSender(t *testing.T, socketDir string) (string, *captureHandler) {
	t.Helper()
	server := &peer.Server{
		Path:    peer.EndpointName(socketDir, "424242.sock"),
		Token:   peer.NewToken(),
		Handler: &captureHandler{frames: make(chan peer.Frame, 8)},
	}
	if err := server.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	handler := server.Handler.(*captureHandler)
	return server.Path, handler
}

// sendUserFrame sends one user frame from the sender's socket to the
// service's socket.
func sendUserFrame(t *testing.T, from, to string) {
	t.Helper()
	frame := peer.NewUserFrame(peer.UserFrameOptions{From: peer.EncodeUDS(from), Content: "<cross-session-message>hi</cross-session-message>"})
	if err := peer.Send(context.Background(), to, frame, peer.SendOptions{Timeout: 2 * time.Second}); err != nil {
		t.Fatalf("send: %v", err)
	}
}

// TestPeerServiceFBModeSourceGate pins the gate: in FB mode a frame is only
// answered when the sender's pid matches a record carrying the forebrain
// extension block whose socket is the frame's own address. What it is answered
// with is the receiving pipeline's business (plan 196).
func TestPeerServiceFBModeSourceGate(t *testing.T) {
	env := peerTestEnvFor(t, "tui", func() string { return "cli-gate" })
	senderSocket, sender := startSender(t, env.dirs.fbSock)
	stop := env.StartPeers(context.Background(), PeerSurface{Kind: "tui", CurrentSession: func() string { return "cli-gate" }})
	defer stop()
	waitFor(t, "the FB record", func() bool { return ownRecord(t, env.dirs.fbDir) != nil })

	serviceSocket := peer.EndpointName(env.dirs.fbSock, fmt.Sprintf("%d.sock", os.Getpid()))
	// The sender is this test process: its record takes over this pid's own
	// file, which is exactly what a foreign same-pid entry would look like to
	// the gate.
	writeSenderRecord := func(withExtension bool) {
		t.Helper()
		rec := peer.Record{
			PID: os.Getpid(), Kind: "interactive", Name: "sender-1",
			MessagingSocketPath: senderSocket,
		}
		if withExtension {
			rec.Forebrain = &peer.Extension{V: 1, Surface: "tui"}
		}
		if err := peer.WriteRecord(env.dirs.fbDir, rec); err != nil {
			t.Fatal(err)
		}
		env.peers.resetDirCache()
	}

	writeSenderRecord(false)
	sendUserFrame(t, senderSocket, serviceSocket)
	select {
	case frame := <-sender.frames:
		t.Fatalf("frame without a forebrain record was answered: %+v", frame)
	case <-time.After(300 * time.Millisecond):
	}

	writeSenderRecord(true)
	sendUserFrame(t, senderSocket, serviceSocket)
	select {
	case frame := <-sender.frames:
		if frame.Status != peer.StatusExpired || frame.StatusDetail != peer.StatusDetailRefused {
			t.Fatalf("receipt = %s/%s, want expired/refused", frame.Status, frame.StatusDetail)
		}
		// Nothing is attached to run a turn here, so the pipeline refuses the
		// message instead of taking it into a conversation that cannot run it
		// (plan 196 §3.2 step 7).
		if frame.Reason != "inbox not attached" {
			t.Fatalf("receipt reason = %q", frame.Reason)
		}
		if frame.From != peer.EncodeUDS(serviceSocket) {
			t.Fatalf("receipt from = %q, want the service's own address", frame.From)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the gated frame was never answered")
	}
}

// TestPeerServiceFollowsTheCCDirectory pins the whole mode lifecycle: the
// switch on with no directory stays FB, the directory's appearance moves the
// registration to CC within a check period, its removal moves it back —
// without recreating the directory — and the name survives both moves.
func TestPeerServiceFollowsTheCCDirectory(t *testing.T) {
	requireClaudeCode(t)
	env := peerTestEnvFor(t, "tui", func() string { return "cli-cc" })
	stop := env.StartPeers(context.Background(), PeerSurface{Kind: "tui", CurrentSession: func() string { return "cli-cc" }})
	defer stop()
	waitFor(t, "the FB record", func() bool { return ownRecord(t, env.dirs.fbDir) != nil })
	fbName := ownRecord(t, env.dirs.fbDir).Name

	env.setSwitch(true)
	time.Sleep(200 * time.Millisecond)
	if ownRecord(t, env.dirs.fbDir) == nil {
		t.Fatal("left FB mode although the CC directory does not exist")
	}
	if _, err := os.Stat(env.dirs.ccDir); !os.IsNotExist(err) {
		t.Fatalf("CC rendezvous directory was created: %v", err)
	}

	if err := os.MkdirAll(env.dirs.ccDir, 0o700); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the CC record", func() bool { return ownRecord(t, env.dirs.ccDir) != nil })
	ccRec := ownRecord(t, env.dirs.ccDir)
	if ccRec.Name != fbName {
		t.Fatalf("name moved %q -> %q, want it kept", fbName, ccRec.Name)
	}
	if !strings.HasPrefix(ccRec.MessagingSocketPath, env.dirs.ccSock) {
		t.Fatalf("CC socket = %q, want it inside %s", ccRec.MessagingSocketPath, env.dirs.ccSock)
	}
	if ownRecord(t, env.dirs.fbDir) != nil {
		t.Fatal("the FB record survived the switch to CC")
	}
	if got := dirNames(t, env.dirs.fbSock); len(got) != 0 {
		t.Fatalf("FB socket dir = %v, want no file of ours", got)
	}
	ccSocket := ccRec.MessagingSocketPath

	if err := os.RemoveAll(env.dirs.ccDir); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the return to FB", func() bool { return ownRecord(t, env.dirs.fbDir) != nil })
	if _, err := os.Stat(env.dirs.ccDir); !os.IsNotExist(err) {
		t.Fatal("the CC rendezvous directory was recreated")
	}
	if got := dirNames(t, env.dirs.ccSock); len(got) != 0 {
		t.Fatalf("CC socket dir = %v, want the socket gone with the mode", got)
	}
	if name := ownRecord(t, env.dirs.fbDir).Name; name != fbName {
		t.Fatalf("name moved back as %q, want %q", name, fbName)
	}
	_ = ccSocket
}

// TestPeerServiceCCModeLeavesTheFBSideAlone pins the hands-off rule: while
// in CC mode the service does not read, write or clean anything in the FB
// directories, dead record or not.
func TestPeerServiceCCModeLeavesTheFBSideAlone(t *testing.T) {
	requireClaudeCode(t)
	env := peerTestEnvFor(t, "tui", func() string { return "cli-hands-off" })
	if err := os.MkdirAll(env.dirs.ccDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(env.dirs.fbDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := peer.WriteRecord(env.dirs.fbDir, peer.Record{PID: 4123456, Kind: "interactive", Name: "stranger", MessagingSocketPath: peer.EndpointName(env.dirs.fbSock, "4123456.sock")}); err != nil {
		t.Fatal(err)
	}
	env.setSwitch(true)
	stop := env.StartPeers(context.Background(), PeerSurface{Kind: "tui", CurrentSession: func() string { return "cli-hands-off" }})
	defer stop()
	waitFor(t, "the CC record", func() bool { return ownRecord(t, env.dirs.ccDir) != nil })

	snapshot := func() (names []string, mtimes map[string]int64) {
		mtimes = map[string]int64{}
		for _, dir := range []string{env.dirs.fbDir, env.dirs.fbSock} {
			entries, err := os.ReadDir(dir)
			if err != nil {
				if os.IsNotExist(err) {
					continue
				}
				t.Fatal(err)
			}
			for _, entry := range entries {
				path := filepath.Join(dir, entry.Name())
				info, err := os.Stat(path)
				if err != nil {
					continue
				}
				names = append(names, path)
				mtimes[path] = info.ModTime().UnixNano()
			}
		}
		return names, mtimes
	}
	beforeNames, beforeTimes := snapshot()
	// 70 ticks cover the dead-record cleanup period (60 ticks) plus margin.
	time.Sleep(70 * 20 * time.Millisecond)
	afterNames, afterTimes := snapshot()
	if len(beforeNames) == 0 || strings.Join(beforeNames, "|") != strings.Join(afterNames, "|") {
		t.Fatalf("FB side changed:\nbefore %v\nafter  %v", beforeNames, afterNames)
	}
	for path, at := range beforeTimes {
		if afterTimes[path] != at {
			t.Fatalf("%s was touched during CC mode", path)
		}
	}
}

// TestPeerServiceCCModeReceivesFrames pins the placeholder inbox in CC mode:
// a sender with no forebrain block — a Claude Code session's shape — is
// answered from the CC address.
func TestPeerServiceCCModeReceivesFrames(t *testing.T) {
	requireClaudeCode(t)
	env := peerTestEnvFor(t, "tui", func() string { return "cli-cc-inbox" })
	if err := os.MkdirAll(env.dirs.ccDir, 0o700); err != nil {
		t.Fatal(err)
	}
	env.setSwitch(true)
	stop := env.StartPeers(context.Background(), PeerSurface{Kind: "tui", CurrentSession: func() string { return "cli-cc-inbox" }})
	defer stop()
	waitFor(t, "the CC record", func() bool { return ownRecord(t, env.dirs.ccDir) != nil })
	serviceSocket := ownRecord(t, env.dirs.ccDir).MessagingSocketPath

	senderSocket, sender := startSender(t, env.dirs.ccSock)
	// This test process is the sender; its record takes this pid's file in
	// the CC directory, without the extension block Claude Code would not
	// write either.
	if err := peer.WriteRecord(env.dirs.ccDir, peer.Record{PID: os.Getpid(), Kind: "interactive", Name: "cc-sender", MessagingSocketPath: senderSocket}); err != nil {
		t.Fatal(err)
	}
	env.peers.resetDirCache()

	sendUserFrame(t, senderSocket, serviceSocket)
	select {
	case frame := <-sender.frames:
		if frame.Status != peer.StatusExpired || frame.StatusDetail != peer.StatusDetailRefused {
			t.Fatalf("receipt = %s/%s, want expired/refused", frame.Status, frame.StatusDetail)
		}
		if frame.From != peer.EncodeUDS(serviceSocket) {
			t.Fatalf("receipt from = %q, want the current CC address", frame.From)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the CC-mode frame was never answered")
	}
}

// TestPeerServiceSwitchOffLeavesCC pins the runtime switch-off: the next tick
// returns the registration to FB, the CC side keeps nothing of ours, and the
// detector stops being consulted.
func TestPeerServiceSwitchOffLeavesCC(t *testing.T) {
	requireClaudeCode(t)
	env := peerTestEnvFor(t, "tui", func() string { return "cli-off" })
	if err := os.MkdirAll(env.dirs.ccDir, 0o700); err != nil {
		t.Fatal(err)
	}
	env.setSwitch(true)
	stop := env.StartPeers(context.Background(), PeerSurface{Kind: "tui", CurrentSession: func() string { return "cli-off" }})
	defer stop()
	waitFor(t, "the CC record", func() bool { return ownRecord(t, env.dirs.ccDir) != nil })
	ccSocket := ownRecord(t, env.dirs.ccDir).MessagingSocketPath

	env.setSwitch(false)
	waitFor(t, "the return to FB", func() bool { return ownRecord(t, env.dirs.fbDir) != nil })
	if ownRecord(t, env.dirs.ccDir) != nil {
		t.Fatal("the CC record survived the switch-off")
	}
	if _, err := os.Stat(ccSocket); !os.IsNotExist(err) {
		t.Fatal("the CC socket survived the switch-off")
	}
	calls := *env.detectCalls
	time.Sleep(10 * 20 * time.Millisecond)
	if *env.detectCalls != calls {
		t.Fatalf("detector ran %d more times after the switch-off, want 0", *env.detectCalls-calls)
	}
}

// TestPeerServiceStatusFollowsRuns pins the record's status: busy while the
// current session's run is live, idle after it ends, and not one disk write
// in between when nothing changed.
func TestPeerServiceStatusFollowsRuns(t *testing.T) {
	env := peerTestEnvFor(t, "tui", func() string { return "cli-busy" })
	stop := env.StartPeers(context.Background(), PeerSurface{Kind: "tui", CurrentSession: func() string { return "cli-busy" }})
	defer stop()
	waitFor(t, "the FB record", func() bool { return ownRecord(t, env.dirs.fbDir) != nil })
	recordPath := filepath.Join(env.dirs.fbDir, fmt.Sprintf("%d.json", os.Getpid()))

	if _, err := env.Control.Begin(context.Background(), "run-busy-1", "cli-busy"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "status busy", func() bool {
		rec := ownRecord(t, env.dirs.fbDir)
		return rec != nil && rec.Status == peer.StatusBusy
	})
	firstStat, err := os.Stat(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	if !env.Control.Finish("run-busy-1") {
		t.Fatal("Finish")
	}
	waitFor(t, "status idle", func() bool {
		rec := ownRecord(t, env.dirs.fbDir)
		return rec != nil && rec.Status == peer.StatusIdle
	})
	secondStat, err := os.Stat(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * 20 * time.Millisecond)
	thirdStat, err := os.Stat(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	if secondStat.ModTime() != thirdStat.ModTime() {
		t.Fatal("an unchanged tick rewrote the record")
	}
	_ = firstStat
}

// TestPeerServiceCleansOnlyItsOwnDeadRecords pins the cleanup: a dead record
// carrying the forebrain block disappears, a dead one without it — Claude
// Code's own — stays.
func TestPeerServiceCleansOnlyItsOwnDeadRecords(t *testing.T) {
	env := peerTestEnvFor(t, "tui", func() string { return "cli-clean" })
	if err := os.MkdirAll(env.dirs.fbDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dead := peer.Record{PID: 424243, Kind: "interactive", Name: "dead-forebrain", Forebrain: &peer.Extension{V: 1, Surface: "tui"}}
	if err := peer.WriteRecord(env.dirs.fbDir, dead); err != nil {
		t.Fatal(err)
	}
	foreign := peer.Record{PID: 424244, Kind: "interactive", Name: "dead-claude"}
	if err := peer.WriteRecord(env.dirs.fbDir, foreign); err != nil {
		t.Fatal(err)
	}
	stop := env.StartPeers(context.Background(), PeerSurface{Kind: "tui", CurrentSession: func() string { return "cli-clean" }})
	defer stop()
	waitFor(t, "our own record", func() bool { return ownRecord(t, env.dirs.fbDir) != nil })

	deadPath := filepath.Join(env.dirs.fbDir, "424243.json")
	foreignPath := filepath.Join(env.dirs.fbDir, "424244.json")
	started := time.Now()
	waitFor(t, "the dead forebrain record to be cleaned", func() bool {
		_, err := os.Stat(deadPath)
		return os.IsNotExist(err)
	})
	// The sweep is the fifth beat, not the sixtieth (plan 466): a process killed
	// outright announces nothing — no exit, no directory event — so this clock
	// is the only one that notices it, and five beats is the target.
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("the dead record took %s to be cleaned, want the fifth beat", elapsed)
	}
	if _, err := os.Stat(foreignPath); err != nil {
		t.Fatalf("the record without an extension block was cleaned: %v", err)
	}
}

// A failed start is not the end of the registration. The loop is running
// before the first attempt is made, so the next tick tries again: a socket
// directory that is unusable once — a transient failure, or one the person
// fixes — must not cost this process its entire life (plan 237 §3).
func TestPeerServiceRetriesAFailedStart(t *testing.T) {
	env := peerTestEnvFor(t, "tui", func() string { return "cli-retry" })
	// A regular file where the socket directory belongs: the first attempt
	// cannot create the directory under it. Removing the file is the person
	// clearing whatever it was.
	blocker := blockRegistration(t, env)

	stop := env.StartPeers(context.Background(), PeerSurface{Kind: "tui", CurrentSession: func() string { return "cli-retry" }})
	defer stop()

	// The first attempt failed before anything was written, and no attempt can
	// succeed while the file is there.
	if rec := ownRecord(t, env.dirs.fbDir); rec != nil {
		t.Fatalf("record = %+v, want the first attempt to have failed", rec)
	}
	time.Sleep(3 * peerTickInterval)
	if rec := ownRecord(t, env.dirs.fbDir); rec != nil {
		t.Fatalf("record = %+v, want nothing registered while the directory is unusable", rec)
	}
	// The port is wired even though the first attempt failed: the loop will
	// register this process on a later tick, and it must be reachable then.
	if env.peerInboxState() == nil {
		t.Fatal("the peer inbox is unwired after a failed first attempt")
	}
	if err := env.ReleasePeerMessage("no-such-message"); err == nil ||
		strings.Contains(err.Error(), "no peer service is running") {
		t.Fatalf("release reached no inbox: %v", err)
	}

	// Without a restart, the loop's next attempt registers the process.
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the retried registration", func() bool { return ownRecord(t, env.dirs.fbDir) != nil })
	// Registered and reachable are the same process here: the record says so and
	// the port answers from the same service.
	if env.peerInboxState() == nil {
		t.Fatal("the peer inbox is unwired after the retried registration")
	}
	rec := ownRecord(t, env.dirs.fbDir)
	if rec.SessionID != "cli-retry" {
		t.Fatalf("sessionId = %q, want the retried registration to be the real one", rec.SessionID)
	}
}

// One warning names the reason a first registration could not start
// (plan 237 §4): StartPeers already says it, so the retries the loop makes
// while the socket directory stays unusable are debug lines only.
func TestPeerServiceWarnsOnceForAFailedFirstRegistration(t *testing.T) {
	env := peerTestEnvFor(t, "tui", func() string { return "cli-warn-once" })
	capture := &peerWarnCapture{}
	previous := slog.Default()
	slog.SetDefault(slog.New(capture))
	t.Cleanup(func() { slog.SetDefault(previous) })

	blockRegistration(t, env)

	stop := env.StartPeers(context.Background(), PeerSurface{Kind: "tui", CurrentSession: func() string { return "cli-warn-once" }})
	defer stop()
	// The loop retries at least twice in this window; only the first failure
	// may be a warning.
	time.Sleep(3 * peerTickInterval)

	warned := 0
	for _, line := range capture.warnings() {
		if strings.HasPrefix(line, "peer registration") {
			warned++
		}
	}
	if warned != 1 {
		t.Fatalf("peer registration warnings = %d, want exactly one: %v", warned, capture.warnings())
	}
}

// TestClaudeCodeDetectedOnlyStats pins the display condition helper: an
// existing directory answers true, a missing one false — and the missing one
// stays missing.
func TestClaudeCodeDetectedOnlyStats(t *testing.T) {
	env := peerTestEnvFor(t, "tui", nil)
	if ClaudeCodeDetected() {
		t.Fatal("ClaudeCodeDetected true with no CC directory")
	}
	if _, err := os.Stat(env.dirs.ccDir); !os.IsNotExist(err) {
		t.Fatalf("the missing CC directory was created: %v", err)
	}
	if err := os.MkdirAll(env.dirs.ccDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if !peer.ClaudeCodeSupported() {
		// Interop is off on this platform (owner ruling 2026-12-08), so the
		// directory's presence does not make detection answer true: the
		// helper must not even look at a directory it may not read.
		if ClaudeCodeDetected() {
			t.Fatal("ClaudeCodeDetected true where interop is unavailable")
		}
		return
	}
	if !ClaudeCodeDetected() {
		t.Fatal("ClaudeCodeDetected false with the CC directory present")
	}
}

// TestReadGitBranchInProcess pins the branch reader both ways a work tree
// presents itself: a plain .git directory and a linked worktree's .git file.
func TestReadGitBranchInProcess(t *testing.T) {
	plain := t.TempDir()
	gitDir := filepath.Join(plain, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/feat-x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readGitBranch(plain); got != "feat-x" {
		t.Fatalf("plain work tree branch = %q, want feat-x", got)
	}

	tree := t.TempDir()
	realGit := filepath.Join(t.TempDir(), "real-git")
	if err := os.MkdirAll(realGit, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realGit, "HEAD"), []byte("ref: refs/heads/feat-x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rel := filepath.Join(tree, ".git")
	if err := os.WriteFile(rel, []byte("gitdir: "+realGit+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readGitBranch(tree); got != "feat-x" {
		t.Fatalf("linked worktree branch = %q, want feat-x", got)
	}

	if got := readGitBranch(t.TempDir()); got != "" {
		t.Fatalf("no .git anywhere branch = %q, want empty", got)
	}
	detached := t.TempDir()
	detachedGit := filepath.Join(detached, ".git")
	if err := os.MkdirAll(detachedGit, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(detachedGit, "HEAD"), []byte("0123456789abcdef\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readGitBranch(detached); got != "0123456" {
		t.Fatalf("detached branch = %q, want 0123456", got)
	}
}

// TestParsePeerEnvelope pins the thin wrapper the terminal reads a peer message
// through (plan 199): the sender's name and the body, and plain text for
// anything that is not exactly one envelope.
func TestParsePeerEnvelope(t *testing.T) {
	envelope := peer.Build(peer.Envelope{From: "uds:/tmp/a.sock", FromName: "builder", Body: "please review line 12"})
	name, body, ok := ParsePeerEnvelope(envelope)
	if !ok {
		t.Fatalf("ParsePeerEnvelope(%q) reported false", envelope)
	}
	if name != "builder" || body != "please review line 12" {
		t.Fatalf("ParsePeerEnvelope = %q, %q; want builder, please review line 12", name, body)
	}
	// The row is stored trimmed: surrounding space must not defeat the parse.
	if _, _, ok := ParsePeerEnvelope("\n  " + envelope + "  \n"); !ok {
		t.Fatal("ParsePeerEnvelope rejected an envelope the row had padded")
	}
	if _, _, ok := ParsePeerEnvelope("just a message"); ok {
		t.Fatal("ParsePeerEnvelope accepted plain text")
	}
	if name, _, ok := ParsePeerEnvelope(peer.Build(peer.Envelope{Body: "no name"})); !ok || name != "" {
		t.Fatalf("envelope without from-name = %q, %v; want empty name and true", name, ok)
	}
}

// TestPeerMark pins the identity block's derivation (plan 200 §3): the two
// characters a surface draws, and the tone that stays with one agent wherever
// it is drawn. The marks are the design's own examples; the tones are only
// pinned as "stable and in range" — the palette's index is an implementation
// choice, the stability is the contract.
func TestPeerMark(t *testing.T) {
	for _, tc := range []struct {
		name   string
		parent string
		mark   string
	}{
		{name: "forebrain-harness-a3", mark: "a3"},
		{name: "forebrain-harness-28", mark: "28"},
		{name: "forebrain-gw-3c1a", mark: "3c"},
		{name: "docs-site-7f", mark: "7f"},
		{name: "forebrain-gw-3c1a.review-auth", parent: "forebrain-gw-3c1a", mark: "ra"},
		{name: "solo", mark: "so"},
		{name: "forebrain-harness-a3.review", parent: "forebrain-harness-a3", mark: "re"},
	} {
		mark, tone := PeerMark(tc.name, tc.parent)
		if mark != tc.mark {
			t.Fatalf("PeerMark(%q, %q) mark = %q, want %q", tc.name, tc.parent, mark, tc.mark)
		}
		if tone < 0 || tone >= peerToneCount {
			t.Fatalf("PeerMark(%q, %q) tone = %d, want 0..%d", tc.name, tc.parent, tone, peerToneCount-1)
		}
	}
	// The same agent reads the same everywhere: the derivation is a pure
	// function of the name.
	first, firstTone := PeerMark("forebrain-harness-a3", "")
	again, againTone := PeerMark("forebrain-harness-a3", "")
	if first != again || firstTone != againTone {
		t.Fatalf("PeerMark is not stable: %q/%d then %q/%d", first, firstTone, again, againTone)
	}
	// A subagent wears its parent's tone, not its own name's.
	_, subTone := PeerMark("forebrain-harness-a3.review-auth", "forebrain-harness-a3")
	_, parentTone := PeerMark("forebrain-harness-a3", "")
	if subTone != parentTone {
		t.Fatalf("subagent tone = %d, parent tone = %d; want them equal", subTone, parentTone)
	}
}

// peerRoot is a conversation root a test moves while the service reads it from
// its tick loop: the answer a process that hosts conversations in other
// directories gives (plan 464).
type peerRoot struct {
	mu   sync.Mutex
	root string
}

func (r *peerRoot) set(root string) {
	r.mu.Lock()
	r.root = root
	r.mu.Unlock()
}

// answer is the SessionRoot hook the surface carries.
func (r *peerRoot) answer(string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.root
}

// projectDir makes a project directory whose base name is the given one, so a
// name derived from it has a prefix a case can look for.
func projectDir(t *testing.T, base string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), base)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

// TestPeerServiceRecordFollowsTheConversationsRoot pins the app-server's
// registration (plan 464): a window hosting conversations in other directories
// reports the conversation's own tree — cwd, the agent's root, and the name
// derived from it — and follows the page when it switches project.
func TestPeerServiceRecordFollowsTheConversationsRoot(t *testing.T) {
	env := peerTestEnvFor(t, "vscode", func() string { return "cli-a" })
	projectA := projectDir(t, "proj-a")
	projectB := projectDir(t, "proj-b")
	root := &peerRoot{root: projectA}
	stop := env.StartPeers(context.Background(), PeerSurface{
		Kind:           "vscode",
		CurrentSession: func() string { return "cli-a" },
		SessionRoot:    root.answer,
	})
	defer stop()
	waitFor(t, "the record in project A", func() bool {
		rec := ownRecord(t, env.dirs.fbDir)
		return rec != nil && rec.Cwd == projectA
	})
	rec := ownRecord(t, env.dirs.fbDir)
	if rec.Forebrain == nil || rec.Forebrain.Surface != "vscode" {
		t.Fatalf("extension block = %+v, want surface vscode", rec.Forebrain)
	}
	if rec.Entrypoint != "forebrain-vscode" {
		t.Fatalf("entrypoint = %q, want forebrain-vscode", rec.Entrypoint)
	}
	if len(rec.Forebrain.Agents) != 1 || rec.Forebrain.Agents[0].Root != projectA {
		t.Fatalf("agents = %+v, want one agent in %s", rec.Forebrain.Agents, projectA)
	}
	if !strings.HasPrefix(rec.Name, "proj-a-") {
		t.Fatalf("name = %q, want one derived from %s", rec.Name, projectA)
	}
	if strings.HasPrefix(rec.Name, filepath.Base(env.LaunchDir)+"-") {
		t.Fatalf("name = %q, want the conversation's tree, not the launch directory", rec.Name)
	}

	root.set(projectB)
	env.peers.tick()
	rec = ownRecord(t, env.dirs.fbDir)
	if rec == nil || rec.Cwd != projectB {
		t.Fatalf("record = %+v, want cwd %s", rec, projectB)
	}
	if len(rec.Forebrain.Agents) != 1 || rec.Forebrain.Agents[0].Root != projectB {
		t.Fatalf("agents = %+v, want one agent in %s", rec.Forebrain.Agents, projectB)
	}
	if !strings.HasPrefix(rec.Name, "proj-b-") || rec.NameSource != "derived" {
		t.Fatalf("name/source = %q/%q, want one derived from %s", rec.Name, rec.NameSource, projectB)
	}
}

// TestPeerServiceNameHoldsWhileTheRootHolds pins the other half: a process
// whose root never moves — the terminal, which passes no SessionRoot — derives
// its name once and every tick after it leaves the name and its timestamp
// alone.
func TestPeerServiceNameHoldsWhileTheRootHolds(t *testing.T) {
	env := peerTestEnvFor(t, "tui", func() string { return "cli-hold" })
	stop := env.StartPeers(context.Background(), PeerSurface{Kind: "tui", CurrentSession: func() string { return "cli-hold" }})
	defer stop()
	waitFor(t, "the FB record", func() bool { return ownRecord(t, env.dirs.fbDir) != nil })
	first := ownRecord(t, env.dirs.fbDir)
	for i := 0; i < 3; i++ {
		env.peers.tick()
	}
	after := ownRecord(t, env.dirs.fbDir)
	if after.Name != first.Name || after.NameSince != first.NameSince {
		t.Fatalf("name/%d became %q/%d over three ticks, want %q/%d",
			first.NameSince, after.Name, after.NameSince, first.Name, first.NameSince)
	}
	if after.Cwd != env.LaunchDir {
		t.Fatalf("cwd = %q, want the launch directory %q", after.Cwd, env.LaunchDir)
	}
}

// TestPeerServiceWithNoConversationListsNobody pins a window that has opened
// nothing: it is registered, it works where the process does, and it is
// nobody's same-tree peer because it lists no agent.
func TestPeerServiceWithNoConversationListsNobody(t *testing.T) {
	env := peerTestEnvFor(t, "vscode", func() string { return "" })
	stop := env.StartPeers(context.Background(), PeerSurface{
		Kind:           "vscode",
		CurrentSession: func() string { return "" },
		SessionRoot:    func(string) string { return projectDir(t, "proj-unbound") },
	})
	defer stop()
	waitFor(t, "the record of a window with no conversation", func() bool { return ownRecord(t, env.dirs.fbDir) != nil })
	rec := ownRecord(t, env.dirs.fbDir)
	if rec.Forebrain == nil || len(rec.Forebrain.Agents) != 0 {
		t.Fatalf("agents = %+v, want none", rec.Forebrain)
	}
	if rec.Cwd != env.LaunchDir {
		t.Fatalf("cwd = %q, want the launch directory %q", rec.Cwd, env.LaunchDir)
	}
}

// TestPeerServiceWithNoKnownRootKeepsItsName pins the window whose project
// cannot be named any more: the record keeps the name peers address it by,
// because a name that flipped to the empty root's fallback and back would make
// every message sent to it undeliverable (plan 464).
func TestPeerServiceWithNoKnownRootKeepsItsName(t *testing.T) {
	env := peerTestEnvFor(t, "vscode", func() string { return "cli-gone" })
	// The app-server opens with no launch project, so it has no directory to
	// fall back to: an unknown root stays unknown (plan 464).
	env.LaunchDir = ""
	project := projectDir(t, "proj-gone")
	root := &peerRoot{root: project}
	stop := env.StartPeers(context.Background(), PeerSurface{
		Kind:           "vscode",
		CurrentSession: func() string { return "cli-gone" },
		SessionRoot:    root.answer,
	})
	defer stop()
	waitFor(t, "the record in the project", func() bool {
		rec := ownRecord(t, env.dirs.fbDir)
		return rec != nil && rec.Cwd == project
	})
	before := ownRecord(t, env.dirs.fbDir)

	root.set("")
	env.peers.tick()
	after := ownRecord(t, env.dirs.fbDir)
	if after.Name != before.Name || after.NameSince != before.NameSince {
		t.Fatalf("name/%d became %q/%d with the root gone, want %q/%d",
			before.NameSince, after.Name, after.NameSince, before.Name, before.NameSince)
	}
	if env.peers.namedRoot != project {
		t.Fatalf("namedRoot = %q, want the last known root %q", env.peers.namedRoot, project)
	}
}

// peerTestSession is a conversation that changes under the service, the way the
// person switching conversations does: the reader is the tick loop's goroutine,
// so the hand-off needs a lock.
type peerTestSession struct {
	mu sync.Mutex
	id string
}

func (s *peerTestSession) set(id string) {
	s.mu.Lock()
	s.id = id
	s.mu.Unlock()
}

func (s *peerTestSession) get() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.id
}

// serviceNow is this environment's running registration.
func (env *peerTestEnv) serviceNow(t *testing.T) *peerService {
	t.Helper()
	env.reloadMu.Lock()
	defer env.reloadMu.Unlock()
	if env.peers == nil {
		t.Fatal("this environment has no peer service")
	}
	return env.peers
}

// tickCount is how many beats the loop has taken.
func (svc *peerService) tickCount() int {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	return svc.ticks
}

// TestPeerServiceRefreshesAtOnceWhenAsked pins the write side's immediacy: a
// fact that changes the count other processes read — the conversation on
// screen, a subagent starting or ending — is written when it happens. The beat
// is an hour away here, so the heartbeat cannot be what wrote it (plan 466).
func TestPeerServiceRefreshesAtOnceWhenAsked(t *testing.T) {
	env := peerTestEnvFor(t, "tui", nil)
	peerTickInterval = time.Hour
	session := &peerTestSession{id: "cli-before"}
	stop := env.StartPeers(context.Background(), PeerSurface{Kind: "tui", CurrentSession: session.get})
	defer stop()
	waitFor(t, "the FB record", func() bool { return ownRecord(t, env.dirs.fbDir) != nil })
	if got := ownRecord(t, env.dirs.fbDir).SessionID; got != "cli-before" {
		t.Fatalf("session = %q, want cli-before", got)
	}

	session.set("cli-after")
	env.RequestPeerRefresh()
	waitFor(t, "the record written without a beat", func() bool {
		rec := ownRecord(t, env.dirs.fbDir)
		return rec != nil && rec.SessionID == "cli-after"
	})

	// A process with no registration has nothing to write: the request is
	// dropped rather than kept, and it neither panics nor blocks.
	other := peerTestEnvFor(t, "tui", nil)
	requested := make(chan struct{})
	go func() {
		other.RequestPeerRefresh()
		var nilEnv *Environment
		nilEnv.RequestPeerRefresh()
		close(requested)
	}()
	select {
	case <-requested:
	case <-time.After(time.Second):
		t.Fatal("a request without a registration blocked")
	}
}

// TestSubscribePeerTreeSeesANeighbourArrive pins the reader side's signal: a
// record appearing in the rendezvous directory reaches a subscriber, and a
// cancelled subscription hears nothing (plan 466).
func TestSubscribePeerTreeSeesANeighbourArrive(t *testing.T) {
	f := startPeerOutbound(t, "cli-watch", nil)
	var calls atomic.Int32
	cancel := f.env.SubscribePeerTree(func() { calls.Add(1) })

	writePeerRecord(t, f.env, f.env.dirs.fbDir, terminalPeer("/tmp/466-neighbour.sock", t.TempDir(), "fb-neighbour"))
	waitFor(t, "the neighbour's arrival", func() bool { return calls.Load() > 0 })

	cancel()
	quiet := calls.Load()
	writePeerRecord(t, f.env, f.env.dirs.fbDir, terminalPeer("/tmp/466-neighbour-2.sock", t.TempDir(), "fb-neighbour-2"))
	time.Sleep(500 * time.Millisecond)
	if got := calls.Load(); got != quiet {
		t.Fatalf("callback ran %d times after cancel, want %d", got, quiet)
	}
}

// TestPeerTreeWatchSurvivesAFailedRegistration pins the lifecycle's first half:
// the watch starts with StartPeers whether or not the registration could be
// entered, because the fallback a surface reads while unregistered reads the
// same directory (plan 466).
func TestPeerTreeWatchSurvivesAFailedRegistration(t *testing.T) {
	env := peerTestEnvFor(t, "tui", nil)
	// The watch reports a burst once it has been quiet for watchQuiesce. A
	// registration that keeps failing rewrites its temporary record on every
	// tick, so the test's 20 ms cadence would never leave the directory quiet
	// long enough to see the arrival. Space the retries so each attempt is a
	// burst of its own, as the production cadence does.
	previousTick := peerTickInterval
	peerTickInterval = time.Second
	t.Cleanup(func() { peerTickInterval = previousTick })
	// A regular file where the socket directory belongs: no attempt can enter a
	// mode, so nothing is ever registered.
	blockRegistration(t, env)

	var calls atomic.Int32
	cancel := env.SubscribePeerTree(func() { calls.Add(1) })
	defer cancel()
	stop := env.StartPeers(context.Background(), PeerSurface{Kind: "tui", CurrentSession: func() string { return "cli-failed" }})
	if rec := ownRecord(t, env.dirs.fbDir); rec != nil {
		t.Fatalf("record = %+v, want nothing registered", rec)
	}

	if err := os.MkdirAll(env.dirs.fbDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// The directory did not exist when StartPeers ran, so the heartbeat that
	// follows is what arms the watch: the subscriber hears about what appears
	// in it once the watch holds it.
	svc := env.serviceNow(t)
	waitFor(t, "the watch on the unregistered directory", func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return svc.stopWatch != nil
	})
	writePeerRecord(t, env, env.dirs.fbDir, terminalPeer("/tmp/466-unregistered.sock", t.TempDir(), "fb-other"))
	waitFor(t, "the arrival while unregistered", func() bool { return calls.Load() > 0 })

	stop()
	quiet := calls.Load()
	writePeerRecord(t, env, env.dirs.fbDir, terminalPeer("/tmp/466-after-stop.sock", t.TempDir(), "fb-after"))
	time.Sleep(500 * time.Millisecond)
	if got := calls.Load(); got != quiet {
		t.Fatalf("callback ran %d times after stop, want %d", got, quiet)
	}
}

// TestPeerServiceStopsTheWatchOutsideItsLock pins the lock discipline the stop
// depends on: the watch's stop waits for the watcher goroutine, and a listener
// on that goroutine may want the registration's lock. A listener is made to
// take it — production listeners never do — and the stop still returns, with
// writes landing throughout and the race detector watching (plan 466).
func TestPeerServiceStopsTheWatchOutsideItsLock(t *testing.T) {
	f := startPeerOutbound(t, "cli-stop-watch", nil)
	svc := f.env.serviceNow(t)
	cancel := f.env.SubscribePeerTree(func() {
		svc.mu.Lock()
		time.Sleep(50 * time.Millisecond)
		svc.mu.Unlock()
	})
	defer cancel()

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			svc.stop()
		}()
		go func(n int) {
			defer wg.Done()
			rec := terminalPeer(fmt.Sprintf("/tmp/466-concurrent-%d.sock", n), t.TempDir(), fmt.Sprintf("fb-concurrent-%d", n))
			rec.PID = 420000 + n
			rec.Kind = "interactive"
			_ = peer.WriteRecord(f.env.dirs.fbDir, rec)
		}(i)
	}
	finished := make(chan struct{})
	go func() {
		wg.Wait()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("stop and the writes did not finish within a second: the stop held the lock its listener wanted")
	}
}

// TestPeerTreeWatchEndsWithTheDirectoryAndReArms pins the lifecycle's second
// half: a directory that is removed ends the watch and is reported once, the
// heartbeat re-arms it, and the first record written once the directory is back
// reaches the subscriber again (plan 466).
func TestPeerTreeWatchEndsWithTheDirectoryAndReArms(t *testing.T) {
	var calls atomic.Int32
	f := startPeerOutbound(t, "cli-rearm", func(*peerTestEnv) { peerTickInterval = time.Second })
	t.Cleanup(func() { peerTickInterval = time.Hour })
	svc := f.env.serviceNow(t)
	f.env.SubscribePeerTree(func() { calls.Add(1) })

	if err := os.RemoveAll(f.env.dirs.fbDir); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the gone directory's report", func() bool { return calls.Load() > 0 })
	waitFor(t, "the watch to end", func() bool {
		svc.mu.Lock()
		ended := svc.watchEnded
		svc.mu.Unlock()
		if ended == nil {
			return false
		}
		select {
		case <-ended:
			return true
		default:
			return false
		}
	})
	// The re-arm is tried on the next heartbeat and fails: the directory is not
	// back, so no watch holds it.
	waitFor(t, "the failed re-arm to clear the watch", func() bool {
		svc.mu.Lock()
		held := svc.stopWatch
		svc.mu.Unlock()
		return held == nil
	})

	if err := os.MkdirAll(f.env.dirs.fbDir, 0o700); err != nil {
		t.Fatal(err)
	}
	before := calls.Load()
	writePeerRecord(t, f.env, f.env.dirs.fbDir, terminalPeer("/tmp/466-rearmed.sock", t.TempDir(), "fb-rearmed"))
	waitFor(t, "the re-armed watch's report", func() bool { return calls.Load() > before })
}

// TestPeerServiceModeSwitchMovesTheWatch pins the watch following the mode: it
// watches the directory of the mode the registration is in, and the other one
// is not watched at all (plan 466).
func TestPeerServiceModeSwitchMovesTheWatch(t *testing.T) {
	requireClaudeCode(t)
	var calls atomic.Int32
	f := startPeerOutbound(t, "cli-switch-watch", func(*peerTestEnv) { peerTickInterval = 20 * time.Millisecond })
	f.env.SubscribePeerTree(func() { calls.Add(1) })

	f.env.setSwitch(true)
	if err := os.MkdirAll(f.env.dirs.ccDir, 0o700); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the CC record", func() bool { return ownRecord(t, f.env.dirs.ccDir) != nil })
	// The switch's own removals and writes are directory events of the mode it
	// left; the watch is moved by the same switch, so they are not this case.
	time.Sleep(300 * time.Millisecond)

	before := calls.Load()
	writePeerRecord(t, f.env, f.env.dirs.ccDir, terminalPeer("/tmp/466-cc-neighbour.sock", t.TempDir(), "cc-neighbour"))
	waitFor(t, "the CC directory's neighbour", func() bool { return calls.Load() > before })

	quiet := calls.Load()
	writePeerRecord(t, f.env, f.env.dirs.fbDir, terminalPeer("/tmp/466-fb-neighbour.sock", t.TempDir(), "fb-neighbour"))
	time.Sleep(500 * time.Millisecond)
	if got := calls.Load(); got != quiet {
		t.Fatalf("the left mode's directory still reported %d changes", got-quiet)
	}
}

// requireClaudeCode skips a case whose subject is Claude Code interop.
//
// Interop is off on Windows until a spike has established what local
// transport Claude Code's Windows build speaks (owner ruling 2026-12-08),
// so a process there never enters CC mode: no CC record appears and the
// detection helper answers false even for a directory that exists. A case
// about that mode has nothing to observe on such a platform.
func requireClaudeCode(t *testing.T) {
	t.Helper()
	if !peer.ClaudeCodeSupported() {
		t.Skip("Claude Code interop is unavailable on this platform")
	}
}

// blockRegistration makes every registration attempt fail, and returns the
// path that blocks it so a test can clear it.
//
// Where an endpoint is a file in a directory, a regular file where that
// directory belongs stops the attempt: the directory cannot be created
// under it. Where an endpoint is a named pipe there is no such directory,
// so the attempt is stopped where it writes its own record instead: a
// directory where that record belongs cannot be written over.
//
// Either way the attempt fails before anything is registered, and the loop
// retries it on its next beat.
func blockRegistration(t *testing.T, env *peerTestEnv) string {
	t.Helper()
	blocker := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocker, []byte("in the way"), 0o600); err != nil {
		t.Fatal(err)
	}
	if peer.EndpointHasDirectory() {
		// The socket directory is what the attempt cannot create.
		t.Setenv("FOREBRAIN_PEER_SOCKET_DIR", filepath.Join(blocker, "sock"))
		return blocker
	}
	// There is no socket directory here, so the rendezvous directory is
	// where the record goes, and a directory where that record belongs
	// cannot be written over.
	if err := os.MkdirAll(env.dirs.fbDir, 0o700); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(env.dirs.fbDir, fmt.Sprintf("%d.json", os.Getpid()))
	if err := os.Mkdir(record, 0o700); err != nil {
		t.Fatal(err)
	}
	return record
}
