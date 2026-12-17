// The process-level peer service (plan 195): every TUI and gateway process
// registers itself as one peer in its current registration mode, keeps the
// record's status and forebrain extension current, and answers the frames
// that arrive on its socket. The wiring lives here because both surfaces
// share it — the TUI and the gateway each hand StartPeers a small surface and
// nothing else.
//
// Receiving is a placeholder in this plan: every user frame that passes the
// source gate is answered with a refused receipt ("inbox not ready"), the
// one line 196 replaces with routing, admission and delivery.
package process

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/peer"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/google/uuid"
)

// Tunables the tests replace: the tick cadence (20ms in a test) and the
// Claude Code detection function (a counter that never stats anything).
var (
	peerTickInterval = time.Second
	detectClaudeCode = peer.ClaudeCodeDetected
)

// The tick multiples the slower duties run on, and the caches' lifetimes.
const (
	peerCheckTicks = 5 // registration check and Claude Code detection
	// peerCleanTicks is the dead-record sweep. A process killed outright
	// leaves its record behind and announces nothing — no exit, no directory
	// event — so whoever notices first removes it, and that removal is the
	// event everybody else follows (plan 466). Five beats, not sixty: nobody
	// polls the directory any more, so this is the only clock left.
	peerCleanTicks     = 5
	peerDirCacheTTL    = time.Second
	peerBranchCacheTTL = 30 * time.Second
)

// ClaudeCodeDetected reports whether this machine has Claude Code installed:
// its session directory exists and is a directory. Only the stat happens —
// nothing is read, written or created — and the answer is what decides
// whether the surfaces show the peers.claude_code switch at all (owner
// 2026-10-30). pkg/tui and pkg/gateway ask through this function; they do
// not import pkg/peer.
func ClaudeCodeDetected() bool { return peer.ClaudeCodeDetected() }

// PeerSurface is what the peer service needs from the process that runs it.
type PeerSurface struct {
	// Kind is "tui", "vscode" or "gateway"; it names the surface in the
	// record's extension block and picks the entrypoint string.
	Kind string
	// CurrentSession is the conversation on screen, for the TUI and the
	// app-server; nil for the gateway, whose fixed process id is generated at
	// start.
	CurrentSession func() string
	// SessionRoot is where the conversation CurrentSession names works, or ""
	// when that is the launch directory itself. A process that hosts
	// conversations in other directories — the app-server, one window per
	// project — answers here; the record's cwd, its agents' roots, its name
	// and its view of "same tree" all follow the conversation (plan 464).
	SessionRoot func(sessionID string) string
	// Publish is the surface's run-event funnel, the same one the abandoned-run
	// reaper writes through. It carries the two facts about a peer message that
	// belong in the conversation's log rather than in the transcript: that one
	// is being held for the person's decision, and what became of it.
	Publish func(ctx context.Context, sessionID, runID, typ string, payload any) error
	// Wake starts a turn for a peer prompt in a conversation that is idle. A
	// surface that cannot start one — no attached UI, no turn runtime — returns
	// ErrPeerWakeUnavailable, and the message is refused instead.
	Wake func(ctx context.Context, p PeerPrompt) error
}

// PeerPrompt is a peer message handed to a surface to run as a turn of its own:
// the conversation it belongs to, and the envelope the model reads.
type PeerPrompt struct {
	SessionID string
	Text      string
	// Origin is state.MessageOriginPeer: the turn's prompt row was written on
	// the person's behalf by another session.
	Origin   string
	MsgID    string
	FromName string
	// BackgroundWork marks the prompt as work this process owes a conversation
	// rather than somebody's letter: a finished subagent's report, or a
	// background process's exit note (plan 522 B1). A surface that is not
	// showing the conversation runs it anyway — the person asked for that work
	// and it has a result waiting — where a plain peer message for a
	// conversation off screen is still dropped and logged. It is carried, not
	// inferred: the process that produced the prompt is the only one that knows
	// what the turn is for.
	BackgroundWork bool
}

// ParsePeerEnvelope reads one peer message the way a card needs it: the
// sender's display name and the body the envelope carried. It is the thin
// wrapper a surface uses instead of importing pkg/peer itself, so the live line
// and a replay draw the same card from the same parse. Content that is not
// exactly one envelope reports false, and the caller shows it as plain text —
// which is what the receiving model reads in the same case.
func ParsePeerEnvelope(content string) (fromName, body string, ok bool) {
	envelope, ok := peer.Parse(strings.TrimSpace(content))
	if !ok {
		return "", "", false
	}
	return strings.TrimSpace(envelope.FromName), envelope.Body, true
}

// PeerMark is the identity block a surface draws for one agent: the two
// characters it carries and the tone it is drawn in (plan 200 §3). Both are
// derived here, once, so the same agent reads the same everywhere — the top
// bar, a letter, the drawer, an approval card — and no surface has to hash a
// name itself.
//
// name is the agent's own name; parent is the hosting primary agent's name
// when the agent is a subagent, empty otherwise. A primary agent's mark is the
// first two characters of the last dash-separated segment of its name
// (forebrain-harness-a3 → a3, forebrain-gw-3c1a → 3c). A subagent's is the
// initials of the dash-separated segments of the part after its last dot
// (forebrain-gw-3c1a.review-auth → ra), padded from the first segment when
// there is only one initial to read.
//
// The tone is a stable hash of the *process* agent's name — the parent's for a
// subagent, so a subagent wears its parent's colour — taken modulo the four
// identity tones. FNV-1a is used because it is stable across processes and
// platforms, which is the whole requirement: nothing about the mapping is a
// secret, it only has to agree everywhere.
func PeerMark(name, parent string) (mark string, tone int) {
	name = strings.TrimSpace(name)
	parent = strings.TrimSpace(parent)
	toneName := name
	if parent != "" {
		toneName = parent
	}
	if toneName == "" {
		toneName = name
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(toneName))
	tone = int(h.Sum32() % peerToneCount)
	if parent != "" {
		return peerSubagentMark(name), tone
	}
	return peerNameMark(name), tone
}

// peerToneCount is how many identity tones there are; the palette itself is
// the surface's, indexed by the tone a mark carries.
const peerToneCount = 4

// peerNameMark is a primary agent's two characters: the first two of the last
// dash-separated segment of its name.
func peerNameMark(name string) string {
	segments := strings.Split(name, "-")
	for i := len(segments) - 1; i >= 0; i-- {
		if segment := strings.TrimSpace(segments[i]); segment != "" {
			return firstRunes(segment, 2)
		}
	}
	return firstRunes(name, 2)
}

// peerSubagentMark is a subagent's two characters: the initial of each
// dash-separated segment of the name after its last dot, padded from the first
// segment when that yields a single character.
func peerSubagentMark(name string) string {
	base := name
	if dot := strings.LastIndex(name, "."); dot >= 0 {
		base = name[dot+1:]
	}
	segments := strings.Split(base, "-")
	out := make([]rune, 0, 2)
	for _, segment := range segments {
		for _, r := range segment {
			out = append(out, r)
			break
		}
		if len(out) == 2 {
			return string(out)
		}
	}
	if len(out) == 1 {
		// One initial to read: the block still carries two characters, so the
		// second comes after it in the same segment.
		if runes := []rune(segments[0]); len(runes) > 1 {
			out = append(out, runes[1])
		}
	}
	return string(out)
}

// firstRunes is the first n runes of s, or all of them when s is shorter.
func firstRunes(s string, n int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) > n {
		runes = runes[:n]
	}
	return string(runes)
}

// peerService is the running registration: one mode, one socket, one record.
type peerService struct {
	env     *Environment
	surface PeerSurface

	ctx    context.Context
	cancel context.CancelFunc
	// interval is the tick cadence frozen at start, so a test that restores
	// the package variable cannot race the loop's first read.
	interval time.Duration

	hopKey    []byte
	gatewayID string

	startedAt    int64  // ms, the record's StartedAt
	procStart    string // this process's start time, read once
	entrypoint   string
	statusAt     int64
	lastStatus   string
	lastSig      []byte // the record content last written (UpdatedAt zeroed)
	ownAddresses map[string]bool

	// mu guards everything below; the tick loop is the only writer, and the
	// frame handler plus stop read under it.
	mu      sync.Mutex
	running bool
	// modeEntered says the initial registration was entered. The loop runs
	// before it is, so a first attempt that fails is retried instead of
	// leaving this process invisible for its whole life (plan 237 §3).
	modeEntered bool
	// enterWarned makes the retry cost one warning: after the first failure the
	// cadence is a debug line.
	enterWarned bool
	ccMode      bool
	layout      peer.Layout
	server      *peer.Server
	token       string
	socketPath  string
	addr        string
	name        string
	nameSource  string
	nameSince   int64
	// namedRoot is the directory the current name was derived from: a name
	// follows the conversation's root when that changes under it.
	namedRoot  string
	switchOn   bool
	detected   bool
	sinceCheck int
	ticks      int
	branch     map[string]peerBranchEntry
	// agentTrees is where this process last watched each of its own agents
	// write inside a linked worktree, keyed by the ledger's agent address (the
	// conversation and the agent key). A dispatch that declared its worktree
	// does not need it; an agent that made its own does, and the record would
	// otherwise report the conversation's tree for it. Bounded by the agents
	// of one process, and emptied lazily by the same 30-minute window the
	// ledger keeps.
	agentTrees map[string]agentTreeEntry

	// dirMu guards the directory listing cache: the frame handler reads it
	// off the tick loop's lock, which the tick loop itself holds.
	dirMu      sync.Mutex
	dirCache   []peer.Record
	dirCacheAt time.Time

	stopOnce sync.Once
	// stopWatch ends the rendezvous directory's watch, and watchEnded is closed
	// when that watch ended on its own (the directory was removed, or the
	// kernel dropped it). The surfaces are told when the directory changes,
	// never polled, so a watch that ended is re-armed by the heartbeat (plan
	// 466). Both are guarded by mu, and the stop is always called outside it.
	stopWatch  func()
	watchEnded <-chan struct{}
	// refreshNow asks the loop to write this process's record at once — a
	// conversation appeared on screen, a subagent started or ended — so the
	// count other processes read follows the change without waiting for a
	// beat. It holds one request, which is what makes a burst one write.
	refreshNow chan struct{}
	// inbox is the receiving half (plan 196): admission, hold, routing,
	// delivery and receipts. It keeps its own lock, so the frame handler and
	// the tick loop hand it snapshots instead of sharing this one.
	inbox *peerInbox
	// onTeardown runs when the registration is torn down for a reason other
	// than this process exiting normally — and on exit too, with its own
	// reason: what happens to the messages being held and to the subscriptions
	// standing depends on which it is, and both must be answered while the old
	// socket is still open (plan 196 §3.2).
	onTeardown func(reason peerInboxTeardown)
}

// peerBranchEntry is one cached branch name, keyed by work tree root.
type peerBranchEntry struct {
	branch string
	at     time.Time
}

// StartPeers registers this process as a local peer and keeps the
// registration current until the returned stop runs (or the context ends, or
// the environment closes). Cross-process coordination is always on (owner
// 2026-10-31): the only reason this does nothing is a platform the protocol
// does not implement, or an unisolated test binary — peer.Enabled's own
// guard. Failures are logged, never returned: the peer service must not be
// able to keep a TUI or a gateway from starting.
func (env *Environment) StartPeers(ctx context.Context, s PeerSurface) (stop func()) {
	// The tools' port onto the other processes' agents (plan 197), installed
	// before the service decides whether it can run: the pair is always on
	// (owner 2026-10-31), and the tool table sits in the prompt prefix, so the
	// port may not follow the registration's life — a call made while the
	// service is between modes answers that messaging is not available.
	if env != nil {
		env.deps().PeerDisplay = env.peerDisplay()
		if strings.TrimSpace(s.Kind) == "gateway" {
			env.deps().Peers = nil // 覆盖 Open:722；跨进程半部 inert
		} else {
			env.deps().Peers = env.peerDirectory()
		}
	}
	svc := &peerService{
		env:          env,
		surface:      s,
		hopKey:       peer.NewHopKey(),
		gatewayID:    uuid.NewString(),
		startedAt:    time.Now().UnixMilli(),
		ownAddresses: map[string]bool{},
		branch:       map[string]peerBranchEntry{},
		agentTrees:   map[string]agentTreeEntry{},
		refreshNow:   make(chan struct{}, 1),
	}
	svc.procStart, _ = peer.ProcStart(os.Getpid())
	svc.inbox = newPeerInbox(svc, s)
	// The inbox is also this process's delivery table for a conversation's own
	// agent (deliverPrimary), and a subagent reporting to the dispatcher that
	// started it is in-process work: it is wired here, before the peer.Enabled
	// gate below, so the report reaches an idle dispatcher on a platform where
	// the cross-process protocol cannot run (plan 306). reloadMu guards the
	// pointer: the exit dispatcher reads it from its own goroutines (plan 518).
	if env != nil {
		env.reloadMu.Lock()
		env.peerDelivery = svc.inbox
		env.reloadMu.Unlock()
		// An exit note that queued before the table existed retries now
		// instead of waiting out its backoff.
		env.KickProcessExits()
	}
	// The receipts a peer sends about a message this process sent are what the
	// sending conversation hears back (plan 197 §3.6): they go to this
	// process's outbound table, which aggregates them into one note.
	if port := env.outbound(); port != nil {
		svc.inbox.onReceipt = port.tracker.receipt
	}
	svc.onTeardown = svc.inbox.teardown
	svc.entrypoint = "forebrain-" + strings.TrimSpace(s.Kind)
	stop = func() { svc.stop() }
	if strings.TrimSpace(s.Kind) == "gateway" {
		return stop
	}
	if env == nil || !peer.Enabled() {
		return stop
	}
	// The service is wired before the first registration attempt, not after it:
	// start() launches the loop that retries a failed attempt, so a process that
	// registers on a later tick must already be reachable through the port —
	// held messages released, peer_list/peer_send live, the write ledger
	// written. Wiring only a successful first attempt left exactly that process
	// listening and holding messages nothing could release (plan 237's retry,
	// plan 240's wiring).
	env.setPeerService(svc)
	if err := svc.start(ctx); err != nil {
		slog.Warn("peer registration did not start; retrying every tick", "err", err)
	}
	return stop
}

// setPeerService records the running service so Close can stop it; the
// surface's own stop is the same once-guarded call, so double stopping is
// safe.
func (env *Environment) setPeerService(svc *peerService) {
	env.reloadMu.Lock()
	env.peers = svc
	env.reloadMu.Unlock()
}

// RequestPeerRefresh writes this process's peer record now, without waiting
// for the heartbeat, coalescing every request that arrives while one is being
// served. For the facts other processes count — a conversation appearing on
// screen, a subagent starting or ending (plan 466). A process without a
// registration, or one whose first attempt is still being retried, has nothing
// to write yet; the heartbeat picks the change up.
func (env *Environment) RequestPeerRefresh() {
	if env == nil {
		return
	}
	env.reloadMu.Lock()
	svc := env.peers
	env.reloadMu.Unlock()
	if svc == nil || svc.refreshNow == nil {
		return
	}
	select {
	case svc.refreshNow <- struct{}{}:
	default:
	}
}

// peerTreeListener is one subscriber to the rendezvous directory's changes.
// It is a pointer so cancelling can find its own registration: two closures are
// never equal.
type peerTreeListener struct {
	fn func()
}

// SubscribePeerTree calls fn whenever the rendezvous directory changes — a
// process arriving, leaving, or rewriting its record — after the burst has
// gone quiet. fn runs on the watcher's goroutine: it must not block and must
// not take the peer registration's lock (a listener that reads the roster
// would deadlock a mode switch or a stop). cancel removes it. A listener
// registered before the registration exists is kept: the watch starts with
// StartPeers whether or not the first attempt succeeds.
func (env *Environment) SubscribePeerTree(fn func()) (cancel func()) {
	if env == nil || fn == nil {
		return func() {}
	}
	listener := &peerTreeListener{fn: fn}
	env.peerTreeMu.Lock()
	env.peerTreeListeners = append(env.peerTreeListeners, listener)
	env.peerTreeMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			env.peerTreeMu.Lock()
			defer env.peerTreeMu.Unlock()
			kept := env.peerTreeListeners[:0]
			for _, entry := range env.peerTreeListeners {
				if entry != listener {
					kept = append(kept, entry)
				}
			}
			env.peerTreeListeners = kept
		})
	}
}

// notifyPeerTreeChanged is what the directory watch calls: a copy of the
// listeners under the tree lock, each called outside it. It never reads the
// directory itself — that takes the registration's lock.
func (env *Environment) notifyPeerTreeChanged() {
	if env == nil {
		return
	}
	env.peerTreeMu.Lock()
	listeners := make([]func(), 0, len(env.peerTreeListeners))
	for _, entry := range env.peerTreeListeners {
		listeners = append(listeners, entry.fn)
	}
	env.peerTreeMu.Unlock()
	for _, fn := range listeners {
		fn()
	}
}

// peersConfigSnapshot reads the configuration snapshot in force — the one
// the per-turn sync keeps current — under the lock that applies it.
func (env *Environment) peersConfigSnapshot() (cfg peerConfigView) {
	env.reloadMu.Lock()
	defer env.reloadMu.Unlock()
	raw := env.RawConfigValue()
	if raw.Peers.ClaudeCode != nil {
		cfg.on = *raw.Peers.ClaudeCode
		cfg.set = true
	}
	return cfg
}

// peerConfigView is the peers section as the service reads it each tick.
type peerConfigView struct {
	set bool
	on  bool
}

func (v peerConfigView) enabled() bool { return v.set && v.on }

// start enters the initial mode and starts the tick loop. The loop starts
// before the first attempt, so an attempt that fails is retried on the tick
// cadence rather than leaving this process unregistered until it exits (plan
// 237 §3); the error is still reported, because being invisible is news.
func (svc *peerService) start(ctx context.Context) error {
	svc.ctx, svc.cancel = context.WithCancel(context.WithoutCancel(ctx))
	svc.interval = peerTickInterval
	switchOn := svc.env.peersConfigSnapshot().enabled()
	target := false
	if switchOn {
		svc.mu.Lock()
		svc.switchOn = true
		svc.detected = detectClaudeCode()
		svc.sinceCheck = 0
		target = svc.detected
		svc.mu.Unlock()
	}
	svc.mu.Lock()
	defer svc.mu.Unlock()
	svc.running = true
	go svc.tickLoop()
	// The watch comes before the first attempt, not after it: a first
	// registration that fails (an unusable socket directory, a socket another
	// process holds) leaves a reader that still needs to be told when the
	// directory changes, and the fallback a surface reads in that state is the
	// directory itself (plan 466).
	svc.watchPeerTreeDir(peer.NewLayout(target).Dir)
	if err := svc.enterModeLocked(target, false); err != nil {
		// StartPeers reports this failure; the retries the loop makes after it
		// are debug lines (plan 237 §4: one warning per cause).
		svc.enterWarned = true
		return err
	}
	svc.modeEntered = true
	return nil
}

// tickLoop is the service's heartbeat: every peerTickInterval it recomputes
// the target mode and the record, and between beats it answers a surface that
// asked for the record to be written now.
func (svc *peerService) tickLoop() {
	ticker := time.NewTicker(svc.interval)
	defer ticker.Stop()
	for {
		select {
		case <-svc.ctx.Done():
			return
		case <-svc.refreshNow:
			// Something that changes what others see — a conversation appeared
			// on screen, a subagent started or ended — asked for the record to
			// be written now instead of on the next heartbeat (plan 466).
			svc.mu.Lock()
			if svc.running && svc.modeEntered {
				svc.refreshRecordLocked()
			}
			svc.mu.Unlock()
		case <-ticker.C:
			svc.tick()
		}
	}
}

// watchPeerTreeDir starts watching a rendezvous directory for this process's
// surfaces, and reports whether a watch now holds it. A directory that cannot
// be watched (not created yet, not this platform) is not an error: the surfaces
// simply are not told.
func (svc *peerService) watchPeerTreeDir(dir string) bool {
	if svc.env == nil || dir == "" {
		return false
	}
	stop, ended, err := peer.WatchDir(dir, svc.env.notifyPeerTreeChanged)
	if err != nil {
		if !errors.Is(err, peer.ErrWatchUnsupported) {
			slog.Debug("peer directory watch unavailable", "dir", dir, "err", err)
		}
		return false
	}
	svc.stopWatch, svc.watchEnded = stop, ended
	return true
}

// tick is one beat: mode first, then the record, then the slower duties.
func (svc *peerService) tick() {
	switchOn := svc.env.peersConfigSnapshot().enabled()
	target := svc.targetMode(switchOn)
	// Before this tick's own lock: the receiving half answers peers over
	// sockets, and a peer that is slow or gone must not hold the registration's
	// lock while it does.
	svc.inbox.tick(svc.ctx)

	svc.mu.Lock()
	if !svc.running {
		svc.mu.Unlock()
		return
	}
	if !svc.modeEntered {
		svc.enterPendingModeLocked(target)
		// A registration that cannot be entered still has readers: the
		// fallback they read while unregistered is the same directory, so the
		// watch is armed here too. Without it a process whose socket directory
		// is unusable would tell nobody about anything for as long as the
		// failure lasted (plan 466).
		if svc.stopWatch == nil {
			svc.watchPeerTreeDir(peer.NewLayout(target).Dir)
		}
		svc.mu.Unlock()
		return
	}
	svc.ticks++
	if target != svc.ccMode {
		// The watch follows the mode. Its stop waits for the watcher goroutine
		// to leave, so the handle is taken out under the lock and called after
		// it: a listener waiting on svc.mu must never be the one this tick is
		// waiting for (plan 466).
		watch := svc.stopWatch
		svc.stopWatch, svc.watchEnded = nil, nil
		err := svc.switchModeLocked(target)
		svc.mu.Unlock()
		if watch != nil {
			watch()
		}
		if err != nil {
			slog.Warn("peer registration mode switch failed; retrying next tick", "err", err, "target_cc", target)
		}
		return
	}
	// rearmed records that this tick gave the surfaces a watch they did not
	// have: what changed while nobody held the directory is read once after the
	// unlock.
	rearmed := false
	switch {
	case svc.watchEnded == nil:
		// No watch: none was ever started, or the last re-arm failed while
		// the directory was still missing. The surfaces are told, never
		// polled, so nothing else would notice — the heartbeat tries again,
		// once a second, until a watch holds (review: a single attempt would
		// leave the footer frozen for good).
		rearmed = svc.watchPeerTreeDir(svc.layout.Dir)
	default:
		select {
		case <-svc.watchEnded:
			// The watch ended on its own (the directory was removed, or the
			// kernel dropped it): re-arm now, and again on later ticks if the
			// directory is not back yet.
			svc.watchEnded, svc.stopWatch = nil, nil
			rearmed = svc.watchPeerTreeDir(svc.layout.Dir)
		default:
		}
	}
	svc.refreshRecordLocked()
	if svc.ticks%peerCheckTicks == 0 {
		svc.checkRegistrationLocked()
	}
	dir := svc.layout.Dir
	sweep := svc.ticks%peerCleanTicks == 0
	svc.mu.Unlock()
	if sweep {
		// Probing a dead record dials its socket with a 250ms budget, and this
		// now happens twelve times as often: never under the lock (plan 466).
		svc.sweepDeadRecords(dir)
		// The same beat drops the subagent channels this process holds that
		// nothing reaches any more: they are process-wide, so they would
		// otherwise stay for the life of the process.
		run.SweepIdleSubagentChannels()
	}
	if rearmed {
		// A watch that was not holding the directory until now cannot vouch
		// for what happened while it was away: whatever arrived in between is
		// in no event, so the readers are told to read once. Listeners run
		// outside the lock, like every other notification (plan 466).
		svc.env.notifyPeerTreeChanged()
	}
}

// enterPendingModeLocked retries the registration the first attempt could not
// enter. Until it succeeds the loop has no other job: there is no socket, no
// record and no mode to refresh (plan 237 §3).
func (svc *peerService) enterPendingModeLocked(target bool) {
	if err := svc.enterModeLocked(target, false); err != nil {
		// One warning names the reason; the retries after it are debug lines, so
		// a directory that stays unusable does not fill the log.
		if !svc.enterWarned {
			svc.enterWarned = true
			slog.Warn("peer registration could not be entered; retrying every tick", "err", err, "target_cc", target)
		} else {
			slog.Debug("peer registration retry failed", "err", err, "target_cc", target)
		}
		return
	}
	svc.modeEntered = true
}

// targetMode computes the registration mode the switch and the machine
// justify. The switch off means FB mode without ever statting Claude Code's
// directory; on, the directory is looked at the tick the switch turned on and
// then once every peerCheckTicks ticks.
func (svc *peerService) targetMode(switchOn bool) bool {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	justOn := switchOn && !svc.switchOn
	svc.switchOn = switchOn
	if !switchOn {
		svc.detected = false
		svc.sinceCheck = 0
		return false
	}
	if justOn || svc.sinceCheck >= peerCheckTicks {
		svc.detected = detectClaudeCode()
		svc.sinceCheck = 0
	} else {
		svc.sinceCheck++
	}
	return svc.detected
}

// enterModeLocked sets the registration up in one mode: layout, socket,
// server, name, record and key. keepName carries an already-derived name
// across a mode switch; the name only rolls again when the new directory
// holds a live peer already using it. A failure undoes everything this call
// did, so the next tick's retry starts from a clean slate rather than a
// half-listening process.
func (svc *peerService) enterModeLocked(cc bool, keepName bool) error {
	layout := peer.NewLayout(cc)
	if err := layout.Prepare(); err != nil {
		return fmt.Errorf("prepare %s: %w", layout.SocketDir, err)
	}
	server := &peer.Server{Path: layout.SocketPath(os.Getpid()), Token: peer.NewToken(), Handler: svc}
	if err := server.Start(svc.ctx); err != nil {
		return fmt.Errorf("listen %s: %w", server.Path, err)
	}
	svc.layout = layout
	// The watch follows the directory the registration now uses. A watch that
	// already holds this directory — the first attempt, or a retry after a
	// failure that was not about the directory — is left alone; one that ended
	// with the old directory, or that never started because the directory was
	// missing, is started here (plan 466).
	if svc.stopWatch == nil {
		svc.watchPeerTreeDir(layout.Dir)
	}
	svc.server = server
	svc.token = server.Token
	svc.socketPath = server.Path
	svc.addr = peer.EncodeUDS(server.Path)
	svc.ownAddresses[svc.addr] = true
	// The receiving half answers on this socket from here on: its receipts and
	// idle notices are sent from the address they belong to, and after a mode
	// switch the old one is what the messages still held arrived on.
	svc.inbox.remember(server.Path, svc.addr)
	svc.resetDirCache()

	svc.namedRoot = svc.sessionRootLocked(svc.sessionID())
	switch {
	case !keepName || svc.name == "":
		svc.renameLocked()
	case svc.nameTakenLocked(peer.NormalizeName(svc.name)):
		svc.renameLocked()
		svc.nameSource = "collision"
	}

	if err := svc.writeRegistrationLocked(); err != nil {
		// Undo the listening half so a retry cannot stack a second socket.
		svc.teardownSocketLocked()
		return err
	}
	svc.ccMode = cc
	svc.statusAt = svc.startedAt
	svc.lastStatus = ""
	svc.lastSig = nil
	return nil
}

// teardownSocketLocked closes the server (which removes the socket file) and
// clears the listening half of the state.
func (svc *peerService) teardownSocketLocked() {
	if svc.server != nil {
		_ = svc.server.Close()
		svc.server = nil
	}
	if svc.socketPath != "" {
		_ = peer.RemoveEndpoint(svc.socketPath)
	}
	svc.socketPath = ""
	svc.addr = ""
}

// sessionRootLocked is where sid works: the surface's own answer, else the
// launch directory. Caller holds svc.mu.
func (svc *peerService) sessionRootLocked(sid string) string {
	if sid != "" && svc.surface.SessionRoot != nil {
		if root := strings.TrimSpace(svc.surface.SessionRoot(sid)); root != "" {
			return filepath.Clean(root)
		}
	}
	return svc.env.LaunchDir
}

// renameLocked derives a fresh name from the root the record now describes.
// Caller holds svc.mu.
func (svc *peerService) renameLocked() {
	svc.name = peer.DeriveName(svc.namedRoot, svc.nameTakenLocked)
	svc.nameSource = "derived"
	svc.nameSince = time.Now().UnixMilli()
}

// switchModeLocked moves the whole registration to the other mode, in the
// order plan 195 §3.4 fixes: hook, old registration out, old socket closed,
// new mode entered, name kept unless taken, new registration written.
func (svc *peerService) switchModeLocked(target bool) error {
	if svc.onTeardown != nil {
		svc.onTeardown(peerTeardownModeSwitch)
	}
	oldDir := svc.layout.Dir
	svc.removeOwnFiles(oldDir)
	svc.teardownSocketLocked()
	return svc.enterModeLocked(target, true)
}

// writeRegistrationLocked writes the record and the key of the current
// registration.
func (svc *peerService) writeRegistrationLocked() error {
	rec := svc.buildRecordLocked(svc.sessionRootLocked(svc.sessionID()))
	rec.UpdatedAt = time.Now().UnixMilli()
	if err := peer.WriteRecord(svc.layout.Dir, rec); err != nil {
		return fmt.Errorf("write record in %s: %w", svc.layout.Dir, err)
	}
	if err := peer.WriteKey(svc.layout.Dir, os.Getpid(), svc.socketPath, svc.token); err != nil {
		return fmt.Errorf("write key in %s: %w", svc.layout.Dir, err)
	}
	sig, _ := json.Marshal(rec)
	sig = clearUpdatedAt(sig)
	svc.lastSig = sig
	return nil
}

// refreshRecordLocked recomputes the record and rewrites it only when its
// content changed: Claude Code's liveness test does not look at updatedAt, so
// an unchanged registration costs no disk write.
func (svc *peerService) refreshRecordLocked() {
	// The window switched to a conversation in another tree: the name is the
	// tree's, so it is derived again, exactly as a collision derives it. A root
	// that is unknown (no conversation on screen, or one without a project)
	// keeps the last name: a record that flips to DeriveName("")'s "forebrain"
	// fallback and back would leave every peer_send addressed to it
	// undeliverable (plan 464, review).
	root := svc.sessionRootLocked(svc.sessionID())
	if root != "" && root != svc.namedRoot {
		svc.namedRoot = root
		svc.renameLocked()
	}
	rec := svc.buildRecordLocked(root)
	sig, err := json.Marshal(rec)
	if err != nil {
		return
	}
	sig = clearUpdatedAt(sig)
	if string(sig) == string(svc.lastSig) {
		return
	}
	rec.UpdatedAt = time.Now().UnixMilli()
	if err := peer.WriteRecord(svc.layout.Dir, rec); err != nil {
		slog.Warn("peer record write failed", "dir", svc.layout.Dir, "err", err)
		return
	}
	svc.lastSig = sig
}

// clearUpdatedAt zeroes the updatedAt field inside a marshaled record, so the
// change comparison ignores the one field that moves with every write.
func clearUpdatedAt(sig []byte) []byte {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(sig, &doc); err != nil {
		return sig
	}
	doc["updatedAt"] = json.RawMessage("0")
	out, err := json.Marshal(doc)
	if err != nil {
		return sig
	}
	return out
}

// checkRegistrationLocked rewrites the registration when the directory no
// longer holds it — a tmp cleaner, or Claude Code wiping its own directory.
// A CC directory that is gone is not recreated here; the next detection falls
// back to FB mode instead.
func (svc *peerService) checkRegistrationLocked() {
	dir := svc.layout.Dir
	if _, err := os.Stat(dir); err != nil {
		return
	}
	recordPath := filepath.Join(dir, fmt.Sprintf("%d.json", os.Getpid()))
	if _, err := os.Stat(recordPath); err == nil && svc.ownKeyPresentLocked(dir) {
		return
	}
	if err := svc.writeRegistrationLocked(); err != nil {
		slog.Warn("peer registration rewrite failed", "dir", dir, "err", err)
	}
}

// ownKeyPresentLocked reports whether the directory holds this pid's key
// file, whatever socket path it hashed.
func (svc *peerService) ownKeyPresentLocked(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	prefix := fmt.Sprintf("%d.", os.Getpid())
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) && strings.HasSuffix(entry.Name(), ".key") {
			return true
		}
	}
	return false
}

// peerKeyPattern matches a pid's key files across socket paths.
var peerKeyPattern = regexp.MustCompile(`^(\d+)\.[0-9a-f]{64}\.key$`)

// removeOwnFiles removes this pid's record and key files from dir, tolerating
// a directory that is already gone.
func (svc *peerService) removeOwnFiles(dir string) {
	if dir == "" {
		return
	}
	pid := fmt.Sprintf("%d", os.Getpid())
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.Name() != pid+".json" {
			if match := peerKeyPattern.FindStringSubmatch(entry.Name()); match == nil || match[1] != pid {
				continue
			}
		}
		_ = os.Remove(filepath.Join(dir, entry.Name()))
	}
}

// sweepDeadRecords removes the dead forebrain records from dir. Probing runs
// outside svc.mu — it dials every record's socket — and only the removal takes
// the lock.
func (svc *peerService) sweepDeadRecords(dir string) {
	var dead []peer.Record
	for _, rec := range peer.ReadRecords(dir) {
		if rec.Forebrain != nil && !peer.Alive(rec) {
			dead = append(dead, rec)
		}
	}
	if len(dead) == 0 {
		return
	}
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if !svc.running || svc.layout.Dir != dir {
		return // the mode moved while the probe ran
	}
	svc.removeDeadRecordsLocked(dir, dead)
}

// removeDeadRecordsLocked deletes the records the forebrain extension block
// makes this package's own — Claude Code's records are Claude Code's to clean
// — together with each one's key files. Caller holds svc.mu.
func (svc *peerService) removeDeadRecordsLocked(dir string, dead []peer.Record) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, rec := range dead {
		_ = os.Remove(filepath.Join(dir, fmt.Sprintf("%d.json", rec.PID)))
		pid := fmt.Sprintf("%d", rec.PID)
		for _, entry := range entries {
			if match := peerKeyPattern.FindStringSubmatch(entry.Name()); match != nil && match[1] == pid {
				_ = os.Remove(filepath.Join(dir, entry.Name()))
			}
		}
	}
	svc.resetDirCache()
}

// stop tears the registration down: tick loop first, then the mode-switch
// hook, the server and socket, this pid's files in the current directory, and
// the directory watch. Safe to call from the surface and from Close. A process
// whose first mode attempt failed still has a loop to cancel, because running
// is set before the attempt (plan 237 §3).
func (svc *peerService) stop() {
	svc.stopOnce.Do(func() {
		svc.mu.Lock()
		if !svc.running {
			svc.mu.Unlock()
			return
		}
		svc.running = false
		if svc.cancel != nil {
			svc.cancel()
		}
		if svc.onTeardown != nil {
			svc.onTeardown(peerTeardownStopped)
		}
		dir := svc.layout.Dir
		// The watch's stop waits for its goroutine to leave, and that goroutine
		// may be waiting on this lock to hand a change to a listener: it is
		// taken out here and called after the unlock (plan 466).
		watch := svc.stopWatch
		svc.stopWatch, svc.watchEnded = nil, nil
		svc.teardownSocketLocked()
		svc.removeOwnFiles(dir)
		svc.mu.Unlock()
		if watch != nil {
			watch()
		}
	})
}

// HandleFrame is this process's inbox: 195's source gate first, then the
// receiving pipeline (plan 196), which admits, routes, holds, delivers and
// answers.
//
// The gate is what makes the two registration modes one pipe with two doors. In
// FB mode a frame is served only when its sender is a live forebrain record
// whose socket is the address the frame claims; anyone else's connection is not
// answered at all, because in that mode nothing but forebrain talks to us. In CC
// mode the senders are Claude Code sessions too, so the sender's record is
// looked up by the pid the connection proved, and its features are what a reply
// may rely on.
func (svc *peerService) HandleFrame(ctx context.Context, in peer.Inbound) {
	svc.mu.Lock()
	local := svc.socketPath
	cc := svc.ccMode
	dir := svc.layout.Dir
	svc.mu.Unlock()

	// A frame on a socket this service no longer listens on belongs to the mode
	// it just left.
	if in.Local != local {
		slog.Debug("peer frame on a retired socket ignored", "local", in.Local)
		return
	}
	if in.Frame.Type != peer.FrameTypeUser && in.Frame.Type != peer.FrameTypeControl {
		slog.Debug("peer frame of an unknown type ignored", "type", in.Frame.Type)
		return
	}

	var features []string
	if cc {
		if rec := svc.recordByPID(dir, in.PeerPID); rec != nil {
			features = rec.PeerFeatures
		}
	} else {
		rec := svc.gateRecord(dir, in)
		if rec == nil {
			slog.Debug("peer frame from a non-forebrain process ignored", "peer_pid", in.PeerPID)
			return
		}
		features = rec.PeerFeatures
	}
	if scheme, target := peer.DecodeAddress(in.Frame.From); scheme == "uds" && target != "" {
		if !peer.ReplyTargetAllowed(target, local, peer.SelfIdentity(), features) {
			// The frame's sender can never be answered where it asks, so the
			// message is not taken either: a message whose fate cannot be
			// reported would leave its sender waiting forever.
			slog.Debug("peer frame's reply target is not allowed", "from", in.Frame.From)
			return
		}
	}
	svc.inbox.handle(ctx, peerArrival{
		Frame:        in.Frame,
		PeerPID:      in.PeerPID,
		Local:        in.Local,
		Dir:          dir,
		PeerFeatures: features,
	})
}

// gateRecord is the FB-mode source gate: the frame's sender must be a record
// in the FB directory that carries the forebrain extension block, belongs to
// the connected pid, and names the socket the frame says it came from.
func (svc *peerService) gateRecord(dir string, in peer.Inbound) *peer.Record {
	records := svc.cachedRecords(dir)
	for i := range records {
		rec := records[i]
		if rec.PID != in.PeerPID || rec.Forebrain == nil {
			continue
		}
		if peer.EncodeUDS(rec.MessagingSocketPath) == in.Frame.From {
			return &rec
		}
	}
	return nil
}

// recordByPID finds the connected pid's record in dir, whatever process
// wrote it — the CC-mode lookup the receipt's features come from.
func (svc *peerService) recordByPID(dir string, pid int) *peer.Record {
	records := svc.cachedRecords(dir)
	for i := range records {
		if records[i].PID == pid {
			rec := records[i]
			return &rec
		}
	}
	return nil
}

// resetDirCache drops the listing cache — a mode switch changed the
// directory it describes.
func (svc *peerService) resetDirCache() {
	svc.dirMu.Lock()
	svc.dirCache, svc.dirCacheAt = nil, time.Time{}
	svc.dirMu.Unlock()
}

// cachedRecords lists a rendezvous directory at most once per TTL: the gate
// runs on every frame, and the directory is shared state a listing should
// not re-read for each one.
func (svc *peerService) cachedRecords(dir string) []peer.Record {
	svc.dirMu.Lock()
	defer svc.dirMu.Unlock()
	now := time.Now()
	if svc.dirCache != nil && now.Sub(svc.dirCacheAt) < peerDirCacheTTL {
		return svc.dirCache
	}
	records := peer.ReadRecords(dir)
	svc.dirCache, svc.dirCacheAt = records, now
	return records
}

// nameTakenLocked reports whether a normalized name is in use by a live
// record in the current directory, this process's own record excluded.
func (svc *peerService) nameTakenLocked(normalized string) bool {
	for _, rec := range peer.ReadRecords(svc.layout.Dir) {
		if rec.PID == os.Getpid() {
			continue
		}
		if !peer.Alive(rec) {
			continue
		}
		if peer.NormalizeName(rec.Name) == normalized {
			return true
		}
	}
	return false
}

// buildRecordLocked assembles the registration record with the extension
// block, UpdatedAt left zero (the caller stamps it on write). root is where the
// conversation on screen works, which is what cwd and the agents' roots report.
func (svc *peerService) buildRecordLocked(root string) peer.Record {
	status, agents := svc.statusAndAgentsLocked(root)
	if status != svc.lastStatus {
		svc.statusAt = time.Now().UnixMilli()
		svc.lastStatus = status
	}
	return peer.Record{
		PID:                 os.Getpid(),
		SessionID:           svc.sessionID(),
		Cwd:                 root,
		StartedAt:           svc.startedAt,
		ProcStart:           svc.procStart,
		Version:             "forebrain " + AppVersion(),
		PeerProtocol:        1,
		PeerFeatures:        []string{"reply_across_default_dirs"},
		Kind:                "interactive",
		Entrypoint:          svc.entrypoint,
		PIDDomain:           peer.PIDDomain(),
		MessagingSocketPath: svc.socketPath,
		Name:                svc.name,
		NameSource:          svc.nameSource,
		NameSince:           svc.nameSince,
		Status:              status,
		StatusUpdatedAt:     svc.statusAt,
		Forebrain:           &peer.Extension{V: 1, Surface: svc.surface.Kind, Agents: agents},
	}
}

// sessionID is the record's sessionId: the conversation on screen for the
// TUI, the fixed process id for the gateway.
func (svc *peerService) sessionID() string {
	if svc.surface.Kind == "gateway" {
		return svc.gatewayID
	}
	if svc.surface.CurrentSession == nil {
		return ""
	}
	return strings.TrimSpace(svc.surface.CurrentSession())
}

// statusAndAgentsLocked computes the process status and the extension
// block's agent list. The TUI lists the conversation on screen and its live
// subagents, all of them working in root, and the conversations this process
// is still working on after the person left them.
func (svc *peerService) statusAndAgentsLocked(root string) (string, []peer.ExtAgent) {
	if svc.env == nil {
		return peer.StatusIdle, nil
	}
	ctx := svc.ctx
	sid := svc.sessionID()
	if sid == "" {
		return peer.StatusIdle, nil
	}
	status := svc.sessionStatus(sid)
	primary := peer.ExtAgent{
		ID:     sid,
		Name:   svc.name,
		Kind:   peer.AgentKindPrimary,
		Root:   root,
		Branch: svc.branchFor(root),
		Status: status,
		Task:   svc.sessionTask(sid),
		Mode:   svc.modeFor(ctx, sid),
		Since:  svc.startedAt,
	}
	agents := append([]peer.ExtAgent{primary}, svc.subagentsFor(ctx, sid, svc.name, root)...)
	return status, append(agents, svc.backgroundAgents(ctx, sid)...)
}

// backgroundAgents lists the conversations this process is still working on
// after the person left them: each conversation's own agent and the subagents
// it dispatched. They are addressable like any other agent — another process
// can see them, and can ask for them to be stopped — so they carry their own
// kind and their own tree.
//
// The gateway's face is left out: its runs are tracked by the conversation
// they serve, its own session id names the process rather than a conversation,
// and every run of it would read as a conversation this process had left
// behind (owner 2026-12-09).
func (svc *peerService) backgroundAgents(ctx context.Context, current string) []peer.ExtAgent {
	if svc.env == nil || svc.env.Control == nil {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(svc.surface.Kind), "gateway") {
		return nil
	}
	sessions := svc.backgroundSessions(current)
	if len(sessions) == 0 {
		return nil
	}
	agents := make([]peer.ExtAgent, 0, len(sessions))
	for _, sid := range sessions {
		root := svc.sessionRootLocked(sid)
		// The name is the tree's own, so a conversation in another work tree
		// reads as that tree. It is not derived through peer.DeriveName: that
		// asks the rendezvous directory whether a name is taken, and this
		// runs on every beat of the heartbeat.
		name := peerSlug(filepath.Base(strings.TrimSpace(root)))
		agents = append(agents, peer.ExtAgent{
			ID:     sid,
			Name:   name,
			Kind:   peer.AgentKindBackground,
			Root:   root,
			Branch: svc.branchFor(root),
			Status: svc.sessionStatus(sid),
			Task:   svc.sessionTask(sid),
			Mode:   svc.modeFor(ctx, sid),
			Since:  svc.startedAt,
		})
		agents = append(agents, svc.subagentsFor(ctx, sid, name, root)...)
	}
	return agents
}

// backgroundSessions lists the conversations this process is still working on,
// other than the one on screen, in conversation-id order. A conversation is in
// the list while its own run is live: a run parked on an approval gate is
// waiting for the person, not finished.
//
// A conversation whose own turn has ended but whose dispatched subagents still
// run is in the list too: those child runs are the work left behind, so
// another process must see the conversation and must be able to stop it.
//
// A run that is stopping is not live work: the stop was asked for, and the
// run's own executor is what releases it, so a conversation that was stopped
// leaves the record at once (owner 2026-12-12).
func (svc *peerService) backgroundSessions(current string) []string {
	if svc.env == nil || svc.env.Control == nil {
		return nil
	}
	current = strings.TrimSpace(current)
	live := svc.env.Control.LiveRuns()
	seen := map[string]bool{}
	var sessions []string
	// Every conversation whose own turn is live.
	for _, r := range live {
		if r.Kind != run.RunKindPrimary {
			continue
		}
		if !run.IsLivePhase(r.Phase) {
			continue
		}
		sid := strings.TrimSpace(r.SessionID)
		if sid == "" || sid == current || seen[sid] {
			continue
		}
		seen[sid] = true
		sessions = append(sessions, sid)
	}
	// A conversation whose own turn ended while the subagents it dispatched
	// still run. A child run is tagged with the conversation it serves
	// (ParentSessionID), never with the worker session it runs in, so the
	// conversation is still work this process is doing.
	for _, r := range live {
		if r.Kind != run.RunKindSubagent {
			continue
		}
		if !run.IsLivePhase(r.Phase) {
			continue
		}
		sid := strings.TrimSpace(r.ParentSessionID)
		if sid == "" || sid == current || seen[sid] {
			continue
		}
		seen[sid] = true
		sessions = append(sessions, sid)
	}
	sort.Strings(sessions)
	return sessions
}

// sessionStatus is one session's status as the record reports it: busy while
// its run is live, waiting while it is parked on an approval, idle
// otherwise.
//
// A conversation whose own turn has ended but whose dispatched subagents still
// run is not idle: the child runs are the work left behind, and the record
// has to say what they are doing.
func (svc *peerService) sessionStatus(sid string) string {
	if svc.env == nil || svc.env.Control == nil {
		return peer.StatusIdle
	}
	if _, phase, ok := svc.env.Control.Find(sid); ok {
		if status := statusForPhase(phase); status != peer.StatusIdle {
			return status
		}
	}
	if phase, ok := svc.childPhase(sid); ok {
		return statusForPhase(phase)
	}
	return peer.StatusIdle
}

// statusForPhase is what a run's phase reads as in the record.
func statusForPhase(phase run.Phase) string {
	switch phase {
	case run.Running:
		return peer.StatusBusy
	case run.Waiting:
		return peer.StatusWaiting
	}
	return peer.StatusIdle
}

// childPhase is what a conversation's still-running subagents are doing, as
// one phase: the strongest of their child runs. It reports false when the
// conversation has no live child run.
func (svc *peerService) childPhase(conversationSessionID string) (run.Phase, bool) {
	conv := strings.TrimSpace(conversationSessionID)
	if conv == "" || svc.env == nil || svc.env.Control == nil {
		return run.Finished, false
	}
	phase := run.Finished
	found := false
	for _, r := range svc.env.Control.LiveRuns() {
		if r.Kind != run.RunKindSubagent || strings.TrimSpace(r.ParentSessionID) != conv {
			continue
		}
		if !found || childPhaseRank(r.Phase) > childPhaseRank(phase) {
			phase = r.Phase
		}
		found = true
	}
	return phase, found
}

// childPhaseRank orders a conversation's children by what they are doing.
func childPhaseRank(phase run.Phase) int {
	switch phase {
	case run.Running:
		return 2
	case run.Waiting:
		return 1
	}
	return 0
}

// sessionTask is the session's live primary input — the one line that says
// what it is doing — or empty when it is idle.
func (svc *peerService) sessionTask(sid string) string {
	if svc.env.deps().RunRT == nil {
		return ""
	}
	task, err := svc.env.deps().RunRT.LivePrimaryInput(context.Background(), sid)
	if err != nil {
		return ""
	}
	return task
}

// subagentsFor lists one session's live subagents, named after the session's
// own primary agent. A subagent is always busy.
func (svc *peerService) subagentsFor(ctx context.Context, sid, primaryName, root string) []peer.ExtAgent {
	runner, ok := svc.env.BoundRunnerForSession(ctx, sid)
	if !ok || runner == nil {
		return nil
	}
	live := run.LiveSubagents(runner, sid)
	if len(live) == 0 {
		return nil
	}
	mode := svc.modeFor(ctx, sid)
	agents := make([]peer.ExtAgent, 0, len(live))
	names := map[string]bool{}
	for _, sub := range live {
		name := primaryName + "." + peerSlug(sub.Title)
		for suffix := 2; names[name]; suffix++ {
			name = fmt.Sprintf("%s-%d", name, suffix)
		}
		names[name] = true
		// The tree is the agent's own, not the process's: a subagent dispatched
		// into a worktree edits there, and its row must say so (owner
		// 2026-11-10).
		tree := svc.subagentTree(sid, sub, root)
		agents = append(agents, peer.ExtAgent{
			ID:     sid + "/" + sub.Key,
			Name:   name,
			Kind:   peer.AgentKindSubagent,
			Parent: sid,
			Root:   tree,
			Branch: svc.branchFor(tree),
			Status: peer.StatusBusy,
			Task:   sub.Title,
			Mode:   mode,
			Since:  sub.StartedAt.UnixMilli(),
		})
	}
	return agents
}

// subagentTree is where a live subagent works: the worktree its dispatch
// declared, else the one this process watched it write in, else the session's
// own tree. The declared answer is the dispatch contract; the observed one is
// the fallback for a subagent that made its own worktree (owner 2026-11-10),
// and the session tree is only what remains when nothing says otherwise.
// Caller holds svc.mu.
func (svc *peerService) subagentTree(sid string, sub run.LiveSubagent, root string) string {
	if tree := strings.TrimSpace(sub.Worktree); tree != "" {
		return tree
	}
	if tree := svc.agentTreeLocked(sid + "/" + sub.Key); tree != "" {
		return tree
	}
	return root
}

// agentTreeEntry is one observation of an agent writing inside a linked
// worktree: the tree, and when the last such write happened.
type agentTreeEntry struct {
	tree string
	at   time.Time
}

// noteAgentTree records that agentID wrote inside the linked worktree tree.
// Only the file tools call this — once per write — so the registration's
// every-second record rewrite reads the table without doing that work.
func (svc *peerService) noteAgentTree(agentID, tree string, at time.Time) {
	agentID = strings.TrimSpace(agentID)
	tree = strings.TrimSpace(tree)
	if svc == nil || agentID == "" || tree == "" {
		return
	}
	if at.IsZero() {
		at = time.Now()
	}
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if svc.agentTrees == nil {
		svc.agentTrees = map[string]agentTreeEntry{}
	}
	svc.agentTrees[agentID] = agentTreeEntry{tree: tree, at: at}
	// One entry per agent of this process, so sweeping on write stays cheap.
	for id, entry := range svc.agentTrees {
		if at.Sub(entry.at) > agentTouchRetention {
			delete(svc.agentTrees, id)
		}
	}
}

// agentTreeLocked answers the linked worktree agentID was last seen writing
// in, "" when it has not written in one inside the ledger's window.
// Caller holds svc.mu.
func (svc *peerService) agentTreeLocked(agentID string) string {
	entry, ok := svc.agentTrees[strings.TrimSpace(agentID)]
	if !ok || time.Since(entry.at) > agentTouchRetention {
		return ""
	}
	return entry.tree
}

// modeFor is the session's peer mode: bypass when its approval policy never
// asks, prompting otherwise. A session with no runner here is prompting —
// the safer assumption for a sender to see.
func (svc *peerService) modeFor(ctx context.Context, sid string) string {
	runner, ok := svc.env.BoundRunnerForSession(ctx, sid)
	if !ok || runner == nil {
		return "prompting"
	}
	if runner.PermissionSnapshotForSession(sid).ApprovalPolicy.Mode == safety.ApprovalNever {
		return "bypass"
	}
	return "prompting"
}

// branchFor reads the work tree's branch in-process — never by running git —
// and caches the answer per root for peerBranchCacheTTL. Any failure reads
// as empty.
func (svc *peerService) branchFor(root string) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return ""
	}
	now := time.Now()
	if entry, ok := svc.branch[root]; ok && now.Sub(entry.at) < peerBranchCacheTTL {
		return entry.branch
	}
	branch := readGitBranch(root)
	svc.branch[root] = peerBranchEntry{branch: branch, at: now}
	return branch
}

// readGitBranch walks up from root looking for .git: a directory whose HEAD
// names refs/heads/<name>, or a worktree's .git file pointing at the real
// gitdir (its path relative to the file when it is not absolute).
func readGitBranch(root string) string {
	dir := strings.TrimSpace(root)
	if dir == "" {
		return ""
	}
	for {
		dot := filepath.Join(dir, ".git")
		info, err := os.Stat(dot)
		if err == nil {
			head := ""
			if info.IsDir() {
				head = readHEADFile(dot)
			} else {
				head = headThroughGitdirFile(dot)
			}
			if branch := branchFromHEAD(head); branch != "" {
				return branch
			}
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// readHEADFile reads <dir>/HEAD, tolerating anything wrong with it.
func readHEADFile(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "HEAD"))
	if err != nil {
		return ""
	}
	return string(data)
}

// headThroughGitdirFile follows a worktree's .git file to the gitdir whose
// HEAD it stands for.
func headThroughGitdirFile(dotFile string) string {
	data, err := os.ReadFile(dotFile)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(data))
	target, ok := strings.CutPrefix(line, "gitdir:")
	if !ok {
		return ""
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(dotFile), target)
	}
	return readHEADFile(target)
}

// branchFromHEAD reads a branch name out of a HEAD file: "ref:
// refs/heads/<name>" is the name, anything else is a detached head reported
// by its first seven characters.
func branchFromHEAD(head string) string {
	head = strings.TrimSpace(head)
	if rest, ok := strings.CutPrefix(head, "ref: refs/heads/"); ok {
		name := strings.TrimSpace(rest)
		if name != "" {
			return name
		}
	}
	if head == "" {
		return ""
	}
	if len(head) > 7 {
		return head[:7]
	}
	return head
}

// peerSlug folds a name fragment the way the peer protocol's own slugs do:
// letters, digits and a few separators survive, everything else folds into a
// dash, and an empty result is "forebrain".
func peerSlug(s string) string {
	var b strings.Builder
	dashed := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '.', r == '_', r == '-':
			b.WriteRune(r)
			dashed = false
		default:
			if !dashed {
				b.WriteRune('-')
				dashed = true
			}
		}
	}
	out := strings.Trim(b.String(), "._-")
	if len([]rune(out)) > 20 {
		out = string([]rune(out)[:20])
		out = strings.Trim(out, "._-")
	}
	if out == "" {
		return "forebrain"
	}
	return out
}
