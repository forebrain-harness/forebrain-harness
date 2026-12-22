// Sending's contract (plan 197 §4 step 2): who is reachable and how a listing
// describes them, how a name resolves to one of them, what a send puts on the
// wire, the pacing that keeps two agents from ping-ponging, what becomes of a
// receipt, and which directory the whole thing reads in each interop mode.
//
// Every case points all four directory overrides at its own temporary
// directories (peerTestDirsFor, from peers_test.go), so nothing here can read
// or write the user's real entries. The other processes in these cases are
// records plus sockets the test owns: a real second peer would be a second
// process, and every process in a test binary shares one pid — which the
// registry keys records by — so the reachable neighbour is written as a live
// record of a pid that is not ours.
package process

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/peer"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// peerOutboundFixture is one running registration plus this process's port onto
// the other processes' agents.
type peerOutboundFixture struct {
	env     *peerTestEnv
	view    *peerTestView
	port    *peerOutbound
	socket  string // the socket this process listens on
	addr    string // the address its peers answer to
	name    string // the name its record advertises
	dir     string // the rendezvous directory in use
	session string
	// notes counts the delivery updates already handed to the surface, so a
	// case that expects two waits for the second one rather than re-reading
	// the first.
	notes int
}

// startPeerOutbound brings up a terminal registration and the port. configure
// runs before the service starts, so a conversation, a session store or the
// interop switch can be in place from the first byte.
//
// The tick is slowed to an hour: these cases write other peers' records beside
// this process's own, and a tick that rewrote our record mid-case would change
// what the listing was being asked about. Nothing here needs the tick.
func startPeerOutbound(t *testing.T, session string, configure func(*peerTestEnv)) *peerOutboundFixture {
	t.Helper()
	env := peerTestEnvFor(t, "tui", func() string { return session })
	peerTickInterval = time.Hour
	if configure != nil {
		configure(env)
	}
	view := &peerTestView{}
	stop := env.StartPeers(context.Background(), view.surface("tui", func() string { return session }))
	t.Cleanup(stop)
	waitFor(t, "the peer registration", func() bool {
		return ownRecord(t, env.dirs.fbDir) != nil || ownRecord(t, env.dirs.ccDir) != nil
	})
	dir := env.dirs.fbDir
	if ownRecord(t, env.dirs.ccDir) != nil {
		dir = env.dirs.ccDir
	}
	rec := ownRecord(t, dir)
	port := env.outbound()
	if port == nil {
		t.Fatal("this process has no port onto the other processes")
	}
	return &peerOutboundFixture{
		env: env, view: view, port: port, socket: rec.MessagingSocketPath,
		addr: peer.EncodeUDS(rec.MessagingSocketPath), name: rec.Name, dir: dir, session: session,
	}
}

// caller is peer_send's view of who is speaking.
func (f *peerOutboundFixture) caller() run.PeerCaller {
	return run.PeerCaller{SessionID: f.session}
}

// peerRemote is another process's agent as this one can reach it: a socket that
// takes what is sent to it, and the frames it received.
type peerRemote struct {
	socket string
	frames chan peer.Frame
}

// peerRemoteHandler keeps the user frames a remote peer received.
type peerRemoteHandler struct {
	frames chan peer.Frame
}

func (h *peerRemoteHandler) HandleFrame(_ context.Context, in peer.Inbound) {
	if in.Frame.Type != peer.FrameTypeUser {
		return
	}
	select {
	case h.frames <- in.Frame:
	default:
	}
}

// startPeerRemote listens where a peer of this machine would.
func startPeerRemote(t *testing.T, socketDir, file string) *peerRemote {
	t.Helper()
	handler := &peerRemoteHandler{frames: make(chan peer.Frame, 64)}
	server := &peer.Server{Path: peer.EndpointName(socketDir, file+".sock"), Token: peer.NewToken(), Handler: handler}
	if err := server.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	return &peerRemote{socket: server.Path, frames: handler.frames}
}

// frame waits for the next user frame this remote received.
func (r *peerRemote) frame(t *testing.T, what string) peer.Frame {
	t.Helper()
	select {
	case frame := <-r.frames:
		return frame
	case <-time.After(4 * time.Second):
		t.Fatalf("%s: nothing arrived", what)
	}
	return peer.Frame{}
}

// writePeerRecord registers one more process in the rendezvous directory. Its
// pid is not this process's: a record keyed by our own pid is this process's own
// registration, and nothing here may impersonate it.
func writePeerRecord(t *testing.T, env *peerTestEnv, dir string, rec peer.Record) {
	t.Helper()
	if rec.PID == 0 {
		rec.PID = os.Getppid()
	}
	rec.Kind = "interactive"
	rec.PeerFeatures = []string{"reply_across_default_dirs"}
	rec.StatusUpdatedAt = time.Now().UnixMilli()
	if err := peer.WriteRecord(dir, rec); err != nil {
		t.Fatal(err)
	}
	env.peers.resetDirCache()
}

// terminalPeer is a neighbour that hosts agents, the shape a forebrain process
// advertises.
func terminalPeer(socket, cwd, name string, agents ...peer.ExtAgent) peer.Record {
	return peer.Record{
		Cwd:                 cwd,
		Name:                name,
		MessagingSocketPath: socket,
		Status:              peer.StatusIdle,
		Forebrain:           &peer.Extension{V: 1, Surface: "tui", Agents: agents},
	}
}

// peerNames lists a listing's rows as "name [ref] kind" for assertions.
func peerNames(listing run.PeerListing) []string {
	out := make([]string, 0, len(listing.Peers))
	for _, entry := range listing.Peers {
		line := entry.Name
		if entry.Ref != "" {
			line += " [" + entry.Ref + "]"
		}
		out = append(out, line+" "+entry.Kind)
	}
	return out
}

// A listing describes the agents of another process — the same directory tree
// first — and a send reaches the one the name picks out, addressed to that
// agent rather than to its process.
func TestPeerOutboundListsAndMessagesTheAgentsOfAnotherProcess(t *testing.T) {
	f := startPeerOutbound(t, "cli-out-cross", nil)
	remote := startPeerRemote(t, f.env.dirs.fbSock, "900001")
	writePeerRecord(t, f.env, f.dir, terminalPeer(remote.socket, f.env.LaunchDir, "elsewhere-1",
		peer.ExtAgent{ID: "cli-far-1", Name: "elsewhere-1", Kind: "primary", Root: f.env.LaunchDir,
			Branch: "dev", Status: peer.StatusBusy, Task: "Refactoring the importer"},
		peer.ExtAgent{ID: "cli-far-1/task-watch", Name: "elsewhere-1.task-watch", Kind: "subagent",
			Parent: "cli-far-1", Root: t.TempDir(), Status: peer.StatusBusy, Task: "Watching the tests"},
	))

	listing, err := f.port.List(context.Background(), f.caller())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if got := peerNames(listing); len(got) != 2 || got[0] != "elsewhere-1 terminal" || got[1] != "elsewhere-1.task-watch subagent in another process" {
		t.Fatalf("listing = %v, want the same-tree primary first and its subagent next", got)
	}
	if !listing.Peers[0].SameTree || listing.Peers[1].SameTree {
		t.Fatalf("same_tree = %v/%v, want the primary's own tree only", listing.Peers[0].SameTree, listing.Peers[1].SameTree)
	}
	if listing.Peers[0].Task != "Refactoring the importer" || listing.Peers[0].Status != peer.StatusBusy {
		t.Fatalf("row = %#v, want the peer's own task and status", listing.Peers[0])
	}
	if listing.Peers[0].ActiveAgo <= 0 || listing.Peers[0].ActiveAgo > time.Minute {
		t.Fatalf("active = %v, want it just did something", listing.Peers[0].ActiveAgo)
	}

	result, err := f.port.Send(context.Background(), f.caller(), "elsewhere-1", "I am about to change pkg/run/runner.go")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if result.Name != "elsewhere-1" || result.Status != peer.StatusBusy {
		t.Fatalf("result = %#v, want the recipient named with its own status", result)
	}
	frame := remote.frame(t, "the message")
	if frame.From != f.addr {
		t.Fatalf("frame from = %q, want this process's address %q", frame.From, f.addr)
	}
	if frame.Forebrain == nil || frame.Forebrain.To != "cli-far-1" || frame.Forebrain.From != "cli-out-cross" {
		t.Fatalf("extension = %+v, want the addressed agent and the sender's id", frame.Forebrain)
	}
	envelope, ok := peer.Parse(frame.Message.Content)
	if !ok {
		t.Fatalf("content %q is not an envelope", frame.Message.Content)
	}
	if envelope.From != f.addr || envelope.FromName != f.name || envelope.FromMode != "prompting" {
		t.Fatalf("envelope = %+v, want this process, its name and its mode", envelope)
	}
	if envelope.Body != "I am about to change pkg/run/runner.go" {
		t.Fatalf("body = %q, want the message", envelope.Body)
	}
}

// A conversation another process left behind is listed as what it is: a
// background conversation, addressable like any other agent.
func TestPeerOutboundListsBackgroundConversations(t *testing.T) {
	f := startPeerOutbound(t, "cli-out-bg", nil)
	remote := startPeerRemote(t, f.env.dirs.fbSock, "900003")
	writePeerRecord(t, f.env, f.dir, terminalPeer(remote.socket, f.env.LaunchDir, "elsewhere-1",
		peer.ExtAgent{ID: "cli-far-1", Name: "elsewhere-1", Kind: peer.AgentKindPrimary, Root: f.env.LaunchDir,
			Branch: "dev", Status: peer.StatusBusy, Task: "Refactoring the importer"},
		peer.ExtAgent{ID: "cli-left-1", Name: "left-behind", Kind: peer.AgentKindBackground, Root: t.TempDir(),
			Status: peer.StatusBusy, Task: "Running the migration"},
	))

	listing, err := f.port.List(context.Background(), f.caller())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if got := peerNames(listing); len(got) != 2 || got[1] != "left-behind background conversation" {
		t.Fatalf("listing = %v, want the background conversation named as one", got)
	}
	if listing.Peers[1].Status != peer.StatusBusy || listing.Peers[1].Task != "Running the migration" {
		t.Fatalf("row = %#v, want the conversation's own status and task", listing.Peers[1])
	}
}

// A stop for a name nobody holds, and a stop aimed at a socket rather than an
// agent, are both refused: nothing is sent.
func TestPeerStopRefusesATargetItCannotName(t *testing.T) {
	f := startPeerOutbound(t, "cli-out-stop", nil)
	remote := startPeerRemote(t, f.env.dirs.fbSock, "900004")
	writePeerRecord(t, f.env, f.dir, terminalPeer(remote.socket, f.env.LaunchDir, "elsewhere-1",
		peer.ExtAgent{ID: "cli-far-1", Name: "elsewhere-1", Kind: peer.AgentKindPrimary, Root: f.env.LaunchDir,
			Branch: "dev", Status: peer.StatusBusy},
	))

	if err := f.port.Stop(context.Background(), f.caller(), "nobody"); err == nil {
		t.Fatal("a stop for a name nobody holds was accepted")
	}
	// A socket address names a process, not an agent: a stop cannot be aimed
	// at one.
	if err := f.port.Stop(context.Background(), f.caller(), peer.EncodeUDS(remote.socket)); err == nil {
		t.Fatal("a stop aimed at a socket was accepted")
	}
}

// stopForwarder is the other end of the socket a stop travels: it hands the
// frame to the service that owns the conversation, exactly as the service's
// own socket would.
type stopForwarder struct {
	svc *peerService
}

func (f *stopForwarder) HandleFrame(ctx context.Context, in peer.Inbound) {
	f.svc.HandleFrame(ctx, peer.Inbound{
		Frame:        in.Frame,
		PeerPID:      os.Getpid(),
		PeerIdentity: in.PeerIdentity,
		Local:        f.svc.socketPath,
	})
}

// A stop crosses the process boundary: the conversation another process left
// behind is really ended by the request this process sends.
//
// The other process is a service of its own, on its own socket and with its
// own environment. Two services cannot both listen in one test binary — the
// socket is named after the pid — so the other one is built by hand and driven
// through the same entry point a frame from its socket takes.
func TestPeerStopEndsTheOtherProcessesBackgroundConversation(t *testing.T) {
	previousTick := peerTickInterval
	peerTickInterval = time.Hour
	t.Cleanup(func() { peerTickInterval = previousTick })
	dirs := peerTestDirsFor(t)

	// This process: the one that sends the stop.
	envA := &peerTestEnv{
		Environment: &Environment{Root: t.TempDir(), LaunchDir: t.TempDir(), Control: run.NewController()},
		dirs:        dirs,
	}
	stopA := envA.StartPeers(context.Background(), PeerSurface{
		Kind:           "tui",
		CurrentSession: func() string { return "sess-a" },
	})
	t.Cleanup(stopA)
	waitFor(t, "this process's registration", func() bool { return ownRecord(t, dirs.fbDir) != nil })

	// The other process: a conversation the person left behind, still running.
	envB := &Environment{Root: t.TempDir(), LaunchDir: t.TempDir(), Control: run.NewController()}
	state, err := envB.Control.Begin(context.Background(), "run-bg", "sess-bg")
	if err != nil {
		t.Fatal(err)
	}
	surfaceB := PeerSurface{
		Kind:           "tui",
		CurrentSession: func() string { return "sess-b-screen" },
	}
	svcB := &peerService{
		env:        envB,
		surface:    surfaceB,
		layout:     peer.Layout{Dir: dirs.fbDir, SocketDir: dirs.fbSock},
		branch:     map[string]peerBranchEntry{},
		agentTrees: map[string]agentTreeEntry{},
		ctx:        context.Background(),
	}
	svcB.inbox = newPeerInbox(svcB, surfaceB)
	otherSocket := peer.EndpointName(dirs.fbSock, "900123.sock")
	svcB.socketPath = otherSocket
	svcB.addr = peer.EncodeUDS(otherSocket)
	server := &peer.Server{Path: otherSocket, Token: peer.NewToken(), Handler: &stopForwarder{svc: svcB}}
	if err := server.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })

	// The other process's registration, under a pid that is not ours: a real
	// neighbour is another process, and every process in this binary shares
	// one pid.
	writePeerRecord(t, envA, dirs.fbDir, peer.Record{
		Cwd:                 envB.LaunchDir,
		Name:                "other",
		MessagingSocketPath: otherSocket,
		Forebrain: &peer.Extension{V: 1, Surface: "tui", Agents: []peer.ExtAgent{
			{ID: "sess-b-screen", Name: "other", Kind: peer.AgentKindPrimary, Root: envB.LaunchDir, Status: peer.StatusIdle},
			{ID: "sess-bg", Name: "left-behind", Kind: peer.AgentKindBackground, Root: envB.LaunchDir, Status: peer.StatusBusy},
		}},
	})

	port := envA.outbound()
	if port == nil {
		t.Fatal("this process has no port onto the other processes")
	}
	if err := port.Stop(context.Background(), run.PeerCaller{SessionID: "sess-a"}, "left-behind"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	select {
	case <-state.Context().Done():
	case <-time.After(4 * time.Second):
		t.Fatal("the other process's conversation is still running")
	}
}

// A message that answers one this process received carries the chain that
// brought it, extended with this process's own token.
func TestPeerSendInheritsTheChainOfTheMessageItAnswers(t *testing.T) {
	var store *state.SessionStore
	f := startPeerOutbound(t, "cli-out-chain", func(env *peerTestEnv) {
		store = openPeerSessions(t, env)
		seedPeerSession(t, store, "cli-out-chain", env.LaunchDir)
	})
	remote := startPeerRemote(t, f.env.dirs.fbSock, "900002")
	writePeerRecord(t, f.env, f.dir, terminalPeer(remote.socket, t.TempDir(), "elsewhere-2",
		peer.ExtAgent{ID: "cli-far-2", Name: "elsewhere-2", Kind: "primary", Root: t.TempDir(), Status: peer.StatusIdle},
	))

	inherited := "aaaaaaaaaaaaaaaaaaaaaaaa"
	arrival := llm.UserMessage(llm.Text(peer.Build(peer.Envelope{
		From: peer.EncodeUDS(remote.socket), FromName: "elsewhere-2",
		HopChain: []string{inherited}, Body: "can you take the importer?",
	})))
	arrival.Origin = state.MessageOriginPeer
	if err := store.AppendMessageSequence(context.Background(), "cli-out-chain", []llm.Message{arrival}, "test-model", ""); err != nil {
		t.Fatalf("append the arrival: %v", err)
	}

	if _, err := f.port.Send(context.Background(), f.caller(), "elsewhere-2", "yes, on it"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	frame := remote.frame(t, "the answer")
	envelope, ok := peer.Parse(frame.Message.Content)
	if !ok {
		t.Fatalf("content %q is not an envelope", frame.Message.Content)
	}
	if len(envelope.HopChain) != 2 || envelope.HopChain[0] != inherited {
		t.Fatalf("hop chain = %v, want the arrival's chain with this process's token appended", envelope.HopChain)
	}
	if envelope.HopChain[1] == "" || envelope.HopChain[1] == inherited {
		t.Fatalf("hop chain = %v, want a token of this process's own", envelope.HopChain)
	}
}

// Two agents can carry one name; the listing then prints a ref beside each, and
// the name alone is refused until it comes with its ref.
func TestPeerSendNeedsTheRefWhenTwoAgentsShareAName(t *testing.T) {
	f := startPeerOutbound(t, "cli-out-dup", nil)
	remote := startPeerRemote(t, f.env.dirs.fbSock, "900003")
	tree := t.TempDir()
	writePeerRecord(t, f.env, f.dir, terminalPeer(remote.socket, tree, "elsewhere-3",
		peer.ExtAgent{ID: "cli-far-3a", Name: "dup-name", Kind: "primary", Root: tree, Status: peer.StatusIdle},
		peer.ExtAgent{ID: "cli-far-3b", Name: "dup-name", Kind: "subagent", Parent: "cli-far-3a", Root: tree, Status: peer.StatusBusy},
	))

	listing, err := f.port.List(context.Background(), f.caller())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if got := peerNames(listing); len(got) != 2 || !strings.Contains(got[0], "[") || !strings.Contains(got[1], "[") {
		t.Fatalf("listing = %v, want a ref beside both rows", got)
	}

	_, err = f.port.Send(context.Background(), f.caller(), "dup-name", "which of you?")
	if err == nil || !strings.Contains(err.Error(), `"dup-name" matches several agents:`) ||
		!strings.Contains(err.Error(), "Use the name with its [ref].") {
		t.Fatalf("ambiguous send = %v, want the several-agents answer", err)
	}
	if len(remote.frames) != 0 {
		t.Fatalf("%d frames were sent for an ambiguous name", len(remote.frames))
	}

	printed := listing.Peers[1].Name + " [" + listing.Peers[1].Ref + "]"
	result, err := f.port.Send(context.Background(), f.caller(), printed, "are you the subagent?")
	if err != nil {
		t.Fatalf("Send with the ref: %v", err)
	}
	if result.Name != printed {
		t.Fatalf("result name = %q, want %q", result.Name, printed)
	}
	frame := remote.frame(t, "the message to the subagent")
	if frame.Forebrain == nil || frame.Forebrain.To != "cli-far-3b" {
		t.Fatalf("extension = %+v, want the second agent", frame.Forebrain)
	}
}

// A name nobody carries, and an address nobody listens on, are answered the way
// the protocol words them.
func TestPeerSendRefusesNamesAndAddressesNobodyHolds(t *testing.T) {
	f := startPeerOutbound(t, "cli-out-unknown", nil)

	_, err := f.port.Send(context.Background(), f.caller(), "nobody", "hello")
	if err == nil || err.Error() != `No agent named "nobody". Run peer_list to see who is reachable.` {
		t.Fatalf("unknown name = %v", err)
	}

	orphan := peer.EndpointName(f.env.dirs.fbSock, "900004.sock")
	_, err = f.port.Send(context.Background(), f.caller(), peer.EncodeUDS(orphan), "hello")
	if err == nil || err.Error() != "No agent at "+peer.EncodeUDS(orphan)+". Run peer_list to see who is reachable." {
		t.Fatalf("unknown address = %v", err)
	}
}

// One target has one budget: after a burst, the next message waits, so two
// agents cannot ping-pong the machine into a stall.
func TestPeerSendPacesOneTarget(t *testing.T) {
	f := startPeerOutbound(t, "cli-out-pace", nil)
	remote := startPeerRemote(t, f.env.dirs.fbSock, "900005")
	writePeerRecord(t, f.env, f.dir, terminalPeer(remote.socket, t.TempDir(), "elsewhere-5",
		peer.ExtAgent{ID: "cli-far-5", Name: "elsewhere-5", Kind: "primary", Root: t.TempDir(), Status: peer.StatusIdle},
	))

	started := time.Now()
	for i := 0; i < int(peer.DefaultLimits.BucketCapacity); i++ {
		if _, err := f.port.Send(context.Background(), f.caller(), "elsewhere-5", "message"); err != nil {
			t.Fatalf("send %d of a burst: %v", i+1, err)
		}
	}
	// A burst that a loaded machine stretches past a refill — one token every
	// two seconds — leaves the pacer a token to hand back. Those sends are the
	// budget working, so the refusal is asked for until it comes, and no more
	// may go through than the time could have refilled before it does.
	var err error
	for sent := 0; ; sent++ {
		_, err = f.port.Send(context.Background(), f.caller(), "elsewhere-5", "one too many")
		if err != nil {
			break
		}
		refilled := int(time.Since(started).Seconds()*peer.DefaultLimits.RefillPerSecond) + 1
		if sent >= refilled || sent >= int(peer.DefaultLimits.BucketCapacity) {
			t.Fatalf("%d messages past the budget went through in %s, more than the %d tokens that refills", sent+1, time.Since(started).Round(time.Millisecond), refilled)
		}
	}
	if !strings.Contains(err.Error(), "Not sent: too many messages to elsewhere-5 in a short time.") {
		t.Fatalf("the message past the budget = %v, want the pacing refusal", err)
	}
}

// A record that names an agent whose socket is gone is a process that is no
// longer running, and that is what its sender is told.
func TestPeerSendReportsAProcessThatIsNoLongerRunning(t *testing.T) {
	f := startPeerOutbound(t, "cli-out-gone", nil)
	writePeerRecord(t, f.env, f.dir, terminalPeer("", t.TempDir(), "elsewhere-6",
		peer.ExtAgent{ID: "cli-far-6", Name: "elsewhere-gone", Kind: "primary", Root: t.TempDir(), Status: peer.StatusIdle},
	))

	_, err := f.port.Send(context.Background(), f.caller(), "elsewhere-gone", "are you there?")
	if err == nil || err.Error() != "elsewhere-gone is no longer running." {
		t.Fatalf("send to a gone process = %v", err)
	}
}

// A message the receiving side held is reported to the conversation that sent
// it, once, as a delivery update rather than as a message from anyone.
func TestPeerReceiptsReachTheConversationThatSent(t *testing.T) {
	previous := peerReceiptDebounce
	peerReceiptDebounce = 20 * time.Millisecond
	t.Cleanup(func() { peerReceiptDebounce = previous })

	f := startPeerOutbound(t, "cli-out-receipt", func(env *peerTestEnv) {
		store := openPeerSessions(t, env)
		seedPeerSession(t, store, "cli-out-receipt", env.LaunchDir)
	})
	remote := startPeerRemote(t, f.env.dirs.fbSock, "900007")
	writePeerRecord(t, f.env, f.dir, terminalPeer(remote.socket, t.TempDir(), "elsewhere-7",
		peer.ExtAgent{ID: "cli-far-7", Name: "elsewhere-7", Kind: "primary", Root: t.TempDir(), Status: peer.StatusIdle},
	))

	if _, err := f.port.Send(context.Background(), f.caller(), "elsewhere-7", "merge the branch?"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	frame := remote.frame(t, "the message")

	// The receiving side answers from the address it was reached at. Here that
	// is this process's own socket — the receipt's transport is 196's business,
	// and what this case is about is what the sender does with it.
	f.sendReceipt(t, peer.PeerMessageStatus{
		Status: peer.StatusHeld, Reason: "held: permission modes differ", OrigMsgID: frame.MsgID,
	})
	prompt := f.awaitNote(t, "the held receipt")
	if prompt.Origin != state.MessageOriginPeerStatus {
		t.Fatalf("origin = %q, want a delivery update", prompt.Origin)
	}
	if !strings.Contains(prompt.Text, "- to elsewhere-7: held by the receiving session;") {
		t.Fatalf("note = %q, want the held line", prompt.Text)
	}
	if !strings.HasPrefix(prompt.Text, "<system-reminder>\nPeer message delivery update:\n") ||
		!strings.HasSuffix(prompt.Text, "\n</system-reminder>") {
		t.Fatalf("note = %q, want the delivery-update framing", prompt.Text)
	}

	f.sendReceipt(t, peer.PeerMessageStatus{
		Status: peer.StatusDelivered, Reason: "released after approval", OrigMsgID: frame.MsgID,
	})
	prompt = f.awaitNote(t, "the delivered receipt")
	if !strings.Contains(prompt.Text, "- to elsewhere-7: released after approval and delivered.") {
		t.Fatalf("note = %q, want the delivered line", prompt.Text)
	}
}

// sendReceipt posts one receipt to this process's socket, the way a peer that
// received a message answers it.
func (f *peerOutboundFixture) sendReceipt(t *testing.T, status peer.PeerMessageStatus) {
	t.Helper()
	frame := status.Frame()
	frame.From = f.addr
	if err := peer.Send(context.Background(), f.socket, frame, peer.SendOptions{Timeout: 2 * time.Second}); err != nil {
		t.Fatalf("send receipt: %v", err)
	}
}

// awaitNote waits for the next delivery update the surface was asked to run.
func (f *peerOutboundFixture) awaitNote(t *testing.T, what string) PeerPrompt {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		f.view.mu.Lock()
		var notes []PeerPrompt
		for _, prompt := range f.view.wakes {
			if prompt.Origin == state.MessageOriginPeerStatus {
				notes = append(notes, prompt)
			}
		}
		f.view.mu.Unlock()
		if len(notes) > f.notes {
			f.notes++
			return notes[f.notes-1]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s: no delivery update reached the sending conversation", what)
	return PeerPrompt{}
}

// With the interop switch off, which is the default, only forebrain processes
// are reachable: another kind of agent's record is not a candidate, by name or
// by address.
func TestPeerOutboundIgnoresTheOtherDirectoryWithTheSwitchOff(t *testing.T) {
	f := startPeerOutbound(t, "cli-out-fb-only", func(env *peerTestEnv) {
		if err := os.MkdirAll(env.dirs.ccDir, 0o700); err != nil {
			t.Fatal(err)
		}
	})
	remote := startPeerRemote(t, f.env.dirs.ccSock, "900008")
	if err := peer.WriteRecord(f.env.dirs.ccDir, peer.Record{
		PID: os.Getppid(), Kind: "interactive", Cwd: t.TempDir(), Name: "other-agent", Status: peer.StatusBusy,
		MessagingSocketPath: remote.socket, PeerFeatures: []string{"reply_across_default_dirs"},
	}); err != nil {
		t.Fatal(err)
	}

	if listing, err := f.port.List(context.Background(), f.caller()); err != nil || len(listing.Peers) != 0 {
		t.Fatalf("listing = %v, %v, want nobody reachable in FB mode", peerNames(listing), err)
	}
	_, err := f.port.Send(context.Background(), f.caller(), "other-agent", "hello")
	if err == nil || err.Error() != `No agent named "other-agent". Run peer_list to see who is reachable.` {
		t.Fatalf("send by name = %v", err)
	}
	_, err = f.port.Send(context.Background(), f.caller(), peer.EncodeUDS(remote.socket), "hello")
	if err == nil || !strings.HasPrefix(err.Error(), "No agent at ") {
		t.Fatalf("send by address = %v", err)
	}
}

// With the interop switch on and its directory present, this process moves into
// that directory: the agents registered there are reachable as themselves, a
// forebrain process still in the other directory is not, and once it moves too
// the two see each other again.
func TestPeerOutboundFollowsTheInteropSwitch(t *testing.T) {
	requireClaudeCode(t)
	f := startPeerOutbound(t, "cli-out-cc", func(env *peerTestEnv) {
		if err := os.MkdirAll(env.dirs.ccDir, 0o700); err != nil {
			t.Fatal(err)
		}
		env.setSwitch(true)
	})
	if f.dir != f.env.dirs.ccDir {
		t.Fatalf("registration directory = %q, want the interop directory", f.dir)
	}

	other := startPeerRemote(t, f.env.dirs.ccSock, "900009")
	if err := peer.WriteRecord(f.env.dirs.ccDir, peer.Record{
		PID: os.Getppid(), Kind: "interactive", Cwd: t.TempDir(), Name: "other-agent", Status: peer.StatusBusy,
		MessagingSocketPath: other.socket, PeerFeatures: []string{"reply_across_default_dirs"},
	}); err != nil {
		t.Fatal(err)
	}
	// A forebrain process that has not moved: reachable only from the directory
	// it registered in, which this process no longer reads.
	if err := os.MkdirAll(f.env.dirs.fbDir, 0o700); err != nil {
		t.Fatal(err)
	}
	fbRemote := startPeerRemote(t, f.env.dirs.fbSock, "900010")
	writePeerRecord(t, f.env, f.env.dirs.fbDir, terminalPeer(fbRemote.socket, t.TempDir(), "fb-neighbour",
		peer.ExtAgent{ID: "cli-fb-1", Name: "fb-neighbour", Kind: "primary", Root: t.TempDir(), Status: peer.StatusIdle},
	))

	listing, err := f.port.List(context.Background(), f.caller())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if got := peerNames(listing); len(got) != 1 || got[0] != "other-agent agent session" {
		t.Fatalf("listing = %v, want the interop directory's agent and nobody else", got)
	}
	if _, err := f.port.Send(context.Background(), f.caller(), "fb-neighbour", "hello"); err == nil ||
		!strings.Contains(err.Error(), `No agent named "fb-neighbour"`) {
		t.Fatalf("send to a forebrain process in the other directory = %v, want it unreachable", err)
	}

	if _, err := f.port.Send(context.Background(), f.caller(), "other-agent", "hello"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	frame := other.frame(t, "the message to the interop peer")
	if frame.From != f.addr || !strings.HasPrefix(f.addr, peer.EncodeUDS(f.env.dirs.ccSock)) {
		t.Fatalf("frame from = %q, want this process's address in %s", frame.From, f.env.dirs.ccSock)
	}
	// The extension block carries who is speaking; its `to` is filled only for a
	// target that is a forebrain agent, and this one hosts none.
	if frame.Forebrain == nil || frame.Forebrain.To != "" || frame.Forebrain.From != "cli-out-cc" {
		t.Fatalf("extension = %+v, want the sender's id and no addressed agent", frame.Forebrain)
	}
	if envelope, ok := peer.Parse(frame.Message.Content); !ok || envelope.From != f.addr {
		t.Fatalf("envelope = %+v, want this process's address as the sender", envelope)
	}

	// The other forebrain process moves too, and the two are visible again. It
	// is a third pid: records are keyed by pid, so reusing the interop peer's
	// would replace it rather than add a process.
	moved := terminalPeer(fbRemote.socket, t.TempDir(), "fb-neighbour",
		peer.ExtAgent{ID: "cli-fb-1", Name: "fb-neighbour", Kind: "primary", Root: t.TempDir(), Status: peer.StatusIdle})
	moved.PID = 1 // every machine has pid 1, and it is never this process
	writePeerRecord(t, f.env, f.env.dirs.ccDir, moved)
	listing, err = f.port.List(context.Background(), f.caller())
	if err != nil {
		t.Fatalf("List after the move: %v", err)
	}
	if got := peerNames(listing); len(got) != 2 ||
		!containsString(got, "fb-neighbour terminal") || !containsString(got, "other-agent agent session") {
		t.Fatalf("listing = %v, want the moved neighbour back beside the interop peer", got)
	}
	if _, err := f.port.Send(context.Background(), f.caller(), "fb-neighbour", "hello again"); err != nil {
		t.Fatalf("Send after the move: %v", err)
	}
	if frame := fbRemote.frame(t, "the message after the move"); frame.From != f.addr {
		t.Fatalf("frame from = %q, want this process's interop address", frame.From)
	}
}

// TestParsePeerReceiptSummary pins the reading the web's delivery card makes of
// the note this process writes (plan 200 §3): one row per recipient, with the
// state the protocol reported and the reason in plain words. The round trip is
// the contract — a summary this package wrote must read back as the rows it was
// built from — and content in any other shape must yield nothing rather than a
// guess.
func TestParsePeerReceiptSummary(t *testing.T) {
	summary := peerReceiptSummary([]string{
		peerReceiptLine("forebrain-harness-28", peer.PeerMessageStatus{Status: peer.StatusHeld, Reason: "held"}),
		peerReceiptLine("forebrain-gw-3c1a", peer.PeerMessageStatus{Status: peer.StatusDelivered}),
		peerReceiptLine("forebrain-harness-a3", peer.PeerMessageStatus{Status: peer.StatusDenied}),
		peerReceiptLine("docs-site-7f", peer.PeerMessageStatus{Status: peer.StatusDropped, DropReason: "rate-limited"}),
	})
	rows := ParsePeerReceiptSummary(summary)
	if len(rows) != 4 {
		t.Fatalf("ParsePeerReceiptSummary returned %d rows, want 4: %+v", len(rows), rows)
	}
	want := []PeerReceiptRow{
		{Name: "forebrain-harness-28", Status: PeerReceiptHeld},
		{Name: "forebrain-gw-3c1a", Status: PeerReceiptDelivered},
		{Name: "forebrain-harness-a3", Status: PeerReceiptDenied},
		{Name: "docs-site-7f", Status: PeerReceiptDropped, Reason: "rate-limited"},
	}
	for i, row := range rows {
		if row.Name != want[i].Name || row.Status != want[i].Status || row.Reason != want[i].Reason {
			t.Fatalf("row %d = %+v, want %+v", i, row, want[i])
		}
	}
	if rows := ParsePeerReceiptSummary("not a delivery note"); len(rows) != 0 {
		t.Fatalf("ParsePeerReceiptSummary read rows out of unrelated content: %+v", rows)
	}
}

// peer_list and peer_send speak with this process's own registration, and a
// process whose first registration is still being retried has none: the tools
// answer "not available right now" (plan 240 wired the service early, plan 253
// makes an unlistening service answer like no service).
func TestPeerToolsAnswerUnavailableWhileTheFirstRegistrationIsRetried(t *testing.T) {
	env := peerTestEnvFor(t, "tui", func() string { return "cli-tools-retry" })
	blockRegistration(t, env)

	stop := env.StartPeers(context.Background(), PeerSurface{Kind: "tui", CurrentSession: func() string { return "cli-tools-retry" }})
	defer stop()
	if env.peers == nil {
		t.Fatal("this case needs the service wired while its registration is retried")
	}
	if rec := ownRecord(t, env.dirs.fbDir); rec != nil {
		t.Fatalf("record = %+v, want the first attempt to have failed", rec)
	}

	port := env.outbound()
	if port == nil {
		t.Fatal("this process has no port onto the other processes")
	}
	caller := run.PeerCaller{SessionID: "cli-tools-retry"}
	if _, err := port.List(context.Background(), caller); !errors.Is(err, errPeerMessagingUnavailable) {
		t.Fatalf("List while unregistered = %v, want %v", err, errPeerMessagingUnavailable)
	}
	if _, err := port.Send(context.Background(), caller, "editing", "hello"); !errors.Is(err, errPeerMessagingUnavailable) {
		t.Fatalf("Send while unregistered = %v, want %v", err, errPeerMessagingUnavailable)
	}
}

// TestPeerCandidateInAWorktreeIsNotSameTree pins the listing half of a
// subagent's worktree (owner 2026-11-10): a subagent whose own root is a linked
// worktree checked out below this directory is listed under "other", with the
// worktree as its path — while a submodule stays part of the checkout that
// contains it, the same boundary the guards apply.
func TestPeerCandidateInAWorktreeIsNotSameTree(t *testing.T) {
	f := startPeerOutbound(t, "cli-out-worktree", nil)
	root := resolvePath(f.env.LaunchDir)
	linked := nestedWorktreeRepo(t, root)
	submodule := filepath.Join(root, "vendor", "lib")
	remote := startPeerRemote(t, f.env.dirs.fbSock, "900720")
	writePeerRecord(t, f.env, f.dir, terminalPeer(remote.socket, root, "worktree-host",
		peer.ExtAgent{ID: "cli-wt-1", Name: "worktree-host", Kind: "primary", Root: root,
			Status: peer.StatusIdle},
		peer.ExtAgent{ID: "cli-wt-1/task-exec", Name: "worktree-host.task-exec", Kind: "subagent",
			Parent: "cli-wt-1", Root: linked, Status: peer.StatusBusy, Task: "Executing in its worktree"},
		peer.ExtAgent{ID: "cli-wt-2", Name: "worktree-host.submodule", Kind: "primary",
			Root: submodule, Status: peer.StatusIdle},
	))

	listing, err := f.port.List(context.Background(), f.caller())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	rows := map[string]run.PeerEntry{}
	for _, entry := range listing.Peers {
		rows[entry.Name] = entry
	}
	executor, ok := rows["worktree-host.task-exec"]
	if !ok {
		t.Fatalf("listing = %v, want the subagent row", peerNames(listing))
	}
	if executor.SameTree || executor.Cwd != linked {
		t.Fatalf("subagent row = %#v, want its own worktree %q and not same_tree", executor, linked)
	}
	if primary, ok := rows["worktree-host"]; !ok || !primary.SameTree || primary.Cwd != root {
		t.Fatalf("primary row = %#v, want the conversation's tree", primary)
	}
	if sub, ok := rows["worktree-host.submodule"]; !ok || !sub.SameTree {
		t.Fatalf("submodule row = %#v, want it still in this tree", sub)
	}
}

// A delivery note reaches a person as words, not as the wrapper and the prose
// the model reads (plan 420): the card's list names each recipient with the
// page's own state words, the queue's line is one row, and neither carries the
// system-reminder framing. The two surfaces share this reading, so neither of
// them parses the note itself.
func TestPeerReceiptDisplay(t *testing.T) {
	note := func(lines ...string) string { return peerReceiptSummary(lines) }
	cases := []struct {
		name      string
		content   string
		cardBody  string
		queueLine string
	}{
		{
			name:      "held",
			content:   note(fmt.Sprintf(peerSummaryHeld, "builder")),
			cardBody:  "- builder: Waiting for release (The other side has not seen it yet)",
			queueLine: "Delivery update: builder (Waiting for release)",
		},
		{
			name:      "delivered",
			content:   note(fmt.Sprintf(peerSummaryDelivered, "builder")),
			cardBody:  "- builder: Delivered (Released by the other side's user)",
			queueLine: "Delivery update: builder (Delivered)",
		},
		{
			name:      "denied",
			content:   note(fmt.Sprintf(peerSummaryDenied, "builder")),
			cardBody:  "- builder: Declined (Declined by the other side's user)",
			queueLine: "Delivery update: builder (Declined)",
		},
		{
			name:      "expired",
			content:   note(fmt.Sprintf(peerSummaryExpired, "builder")),
			cardBody:  "- builder: Expired (Expired with no answer)",
			queueLine: "Delivery update: builder (Expired)",
		},
		{
			name:      "refused keeps the engine's reason",
			content:   note(fmt.Sprintf(peerSummaryRefused, "builder", "unknown agent")),
			cardBody:  "- builder: Refused (unknown agent)",
			queueLine: "Delivery update: builder (Refused)",
		},
		{
			name:      "dropped keeps the engine's reason",
			content:   note(fmt.Sprintf(peerSummaryDropped, "builder", "the inbox went away")),
			cardBody:  "- builder: Not delivered (the inbox went away)",
			queueLine: "Delivery update: builder (Not delivered)",
		},
		{
			name: "two recipients stay one card and one queue row",
			content: note(
				fmt.Sprintf(peerSummaryHeld, "builder"),
				fmt.Sprintf(peerSummaryDelivered, "docs-site"),
			),
			cardBody: "- builder: Waiting for release (The other side has not seen it yet)\n" +
				"- docs-site: Delivered (Released by the other side's user)",
			queueLine: "Delivery update: builder (Waiting for release), docs-site (Delivered)",
		},
		{
			// A sentence this build did not write is the reader's only account
			// of what happened, so it is kept as the reason (owner decision).
			name:      "unrecognised sentence is kept as the reason",
			content:   note("- to builder: quarantined by the relay until the next turn"),
			cardBody:  "- builder: Expired (quarantined by the relay until the next turn)",
			queueLine: "Delivery update: builder (Expired)",
		},
		{
			// The owner's screenshot: a build laid the wrapper and its list out
			// on one line, so no "- to " row exists to parse. The wrapper still
			// comes off, in the card and in the queue alike.
			name:      "squashed onto one line",
			content:   `<system-reminder> Peer message delivery update: - to builder: held by the receiving session; it has not seen your message yet. </system-reminder>`,
			cardBody:  "- to builder: held by the receiving session; it has not seen your message yet.",
			queueLine: "Delivery update: - to builder: held by the receiving session; it has not seen your message yet.",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cardBody, queueLine, ok := PeerReceiptDisplay(tc.content)
			if !ok {
				t.Fatalf("a delivery note was not recognised: %q", tc.content)
			}
			if cardBody != tc.cardBody {
				t.Fatalf("card body = %q, want %q", cardBody, tc.cardBody)
			}
			if queueLine != tc.queueLine {
				t.Fatalf("queue line = %q, want %q", queueLine, tc.queueLine)
			}
			for _, painted := range []string{cardBody, queueLine} {
				if strings.Contains(painted, "system-reminder") || strings.Contains(painted, "Peer message delivery update:") {
					t.Fatalf("the transport's own words reached the reader: %q", painted)
				}
			}
		})
	}
}

// A message a person typed is theirs: text that names a recipient and an
// outcome but did not arrive in a note's wrapper is not rewritten (plan 420).
// The gate is the wrapper, which only this process writes.
func TestPeerReceiptDisplayLeavesTypedTextAlone(t *testing.T) {
	for _, content := range []string{
		"please reword:\n- to builder: nothing delivered\n- to docs-site: ping",
		"<system-reminder>\nsomething else entirely\n</system-reminder>",
		"",
	} {
		if cardBody, queueLine, ok := PeerReceiptDisplay(content); ok {
			t.Fatalf("typed text was read as a delivery note: %q -> card %q queue %q", content, cardBody, queueLine)
		}
	}
}

// TestPeerKindOfNamesAVSCodeConversation pins the wire value an app-server's
// agents report (plan 464): a listing row says the agent belongs to a VS Code
// window, which is neither a terminal nor a gateway conversation, and the three
// older kinds keep their values.
func TestPeerKindOfNamesAVSCodeConversation(t *testing.T) {
	primary := peer.ExtAgent{Kind: "primary"}
	if got := peerKindOf("vscode", primary); got != peerKindVSCode {
		t.Fatalf("peerKindOf(vscode) = %q, want %q", got, peerKindVSCode)
	}
	if peerKindVSCode != "vscode conversation" {
		t.Fatalf("peerKindVSCode = %q, want the wire value peerKindLabel reads", peerKindVSCode)
	}
	for _, tc := range []struct {
		surface string
		agent   peer.ExtAgent
		want    string
	}{
		{surface: "tui", agent: primary, want: peerKindTerminal},
		{surface: "gateway", agent: primary, want: peerKindGateway},
		{surface: "vscode", agent: peer.ExtAgent{Kind: "subagent"}, want: peerKindSubagent},
		{surface: "", agent: primary, want: peerKindTerminal},
		{surface: " VSCode ", agent: primary, want: peerKindVSCode},
	} {
		if got := peerKindOf(tc.surface, tc.agent); got != tc.want {
			t.Fatalf("peerKindOf(%q, %q) = %q, want %q", tc.surface, tc.agent.Kind, got, tc.want)
		}
	}
}

// TestPeerListMarksSameTreeAgainstTheConversationsRoot pins the listing's
// same-tree half for a process that hosts conversations elsewhere (plan 464):
// the tree is the conversation's, not the directory the process was started in,
// so a neighbour in the page's project is the same tree and one beside the
// binary is not.
func TestPeerListMarksSameTreeAgainstTheConversationsRoot(t *testing.T) {
	f := startPeerOutbound(t, "cli-root", nil)
	project := projectDir(t, "proj-conversation")
	// The service is started by the fixture; the root its conversation works in
	// is set under its lock, the way a surface answers (the fixture's tick is an
	// hour away, so nothing else reads it meanwhile).
	f.env.peers.mu.Lock()
	f.env.peers.surface.SessionRoot = func(string) string { return project }
	f.env.peers.mu.Unlock()
	f.env.peers.tick()

	remote := startPeerRemote(t, f.env.dirs.fbSock, "900420")
	writePeerRecord(t, f.env, f.dir, terminalPeer(remote.socket, project, "in-project",
		peer.ExtAgent{ID: "peer-in-project", Name: "in-project", Kind: "primary", Root: project,
			Status: peer.StatusBusy, Task: "Editing the page"},
		peer.ExtAgent{ID: "peer-at-launch", Name: "at-launch", Kind: "primary", Root: f.env.LaunchDir,
			Status: peer.StatusIdle},
	))

	listing, err := f.port.List(context.Background(), f.caller())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	rows := map[string]bool{}
	for _, entry := range listing.Peers {
		rows[entry.Name] = entry.SameTree
	}
	if same, ok := rows["in-project"]; !ok || !same {
		t.Fatalf("rows = %v, want in-project in the conversation's tree", rows)
	}
	if same, ok := rows["at-launch"]; !ok || same {
		t.Fatalf("rows = %v, want at-launch outside the conversation's tree", rows)
	}
}
