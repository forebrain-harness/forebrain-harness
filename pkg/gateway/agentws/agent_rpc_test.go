package agentws

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/gorilla/websocket"
)

type fakeBus struct {
	mu   sync.RWMutex
	next int
	subs map[int]fakeSub
}

type fakeSub struct {
	sid string
	fn  func(event.RunEvent)
}

func newFakeBus() *fakeBus {
	return &fakeBus{subs: make(map[int]fakeSub)}
}

func (b *fakeBus) publish(ctx context.Context, evt event.RunEvent) error {
	b.mu.RLock()
	var fns []func(event.RunEvent)
	for _, s := range b.subs {
		if s.sid == evt.SessionID {
			fns = append(fns, s.fn)
		}
	}
	b.mu.RUnlock()
	for _, fn := range fns {
		fn(evt)
	}
	return nil
}

func (b *fakeBus) subscribe(sid string, fn func(event.RunEvent)) func() {
	b.mu.Lock()
	b.next++
	id := b.next
	b.subs[id] = fakeSub{sid: sid, fn: fn}
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		delete(b.subs, id)
		b.mu.Unlock()
	}
}

func (b *fakeBus) subCount() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subs)
}

type agentHarness struct {
	rs     *state.RunStore
	ss     *state.SessionStore
	bus    *fakeBus
	h      *Handler
	srv    *httptest.Server
	agents map[string]bool
	mu     sync.RWMutex
	exec   func(ctx context.Context, req turn.TurnRequest) (*agent.Result, error)
	stores map[string]*state.SessionStore
	wsDirs map[string]string
	calls  int32
}

func newAgentHarness(t *testing.T, extraAgents ...string) *agentHarness {
	t.Helper()
	sqldb, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "agent-rpc.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqldb.Close() })
	ss := state.NewSessionStore(sqldb, "main")
	stores := map[string]*state.SessionStore{"main": ss}
	agentsSet := map[string]bool{"main": true}
	wsDirs := map[string]string{"main": t.TempDir()}
	for _, a := range extraAgents {
		stores[a] = state.NewSessionStore(sqldb, a)
		agentsSet[a] = true
		wsDirs[a] = t.TempDir()
	}
	bus := newFakeBus()
	rs := &state.RunStore{DB: sqldb, Owner: "replica-test"}
	stopLease, err := rs.HoldOwnerLease(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stopLease)
	ag := &agentHarness{rs: rs, ss: ss, bus: bus, agents: agentsSet, stores: stores, wsDirs: wsDirs}

	cfg := &appcfg.Root{}
	cfg.Gateway.AgentWSEnabled = boolPtr(true)
	cfg.Gateway.Auth.Token = "secret-token"

	h := &Handler{Config: func() *appcfg.Root { return cfg }, Home: t.TempDir()}
	h.Deps.RunRT = rs
	h.Deps.SyncConfig = func(ctx context.Context) error { return nil }
	h.Deps.AgentExists = func(agentID string) bool {
		ag.mu.RLock()
		defer ag.mu.RUnlock()
		return ag.agents[agentID]
	}
	h.Deps.SessionAgentID = func(ctx context.Context, sid string) (string, error) {
		return state.NewSessionStore(sqldb, "").SessionAgentID(ctx, sid)
	}
	h.Deps.SessionStore = func(agentID string) *state.SessionStore {
		ag.mu.Lock()
		defer ag.mu.Unlock()
		if s := stores[agentID]; s != nil {
			return s
		}
		s := state.NewSessionStore(sqldb, agentID)
		stores[agentID] = s
		return s
	}
	h.Deps.TenantWorkspace = func(agentID string) string {
		ag.mu.Lock()
		defer ag.mu.Unlock()
		if d := wsDirs[agentID]; d != "" {
			return d
		}
		d := t.TempDir()
		wsDirs[agentID] = d
		return d
	}
	h.Deps.CoreForTenant = func(agentID string) *turn.Service {
		return turn.New(turn.WithRunExecutor(&fakeTurnExecutor{h: ag}))
	}
	h.Deps.SettleRun = func(ctx context.Context, sid, runID string, st state.RunStatus) {
		_ = rs.SetStatus(ctx, runID, st)
	}
	h.Deps.PublishRunEvent = bus.publish
	h.Deps.SubscribeSessionEvents = func(sid string, fn func(event.RunEvent)) (func(), bool) {
		return bus.subscribe(sid, fn), true
	}
	h.Deps.CancelLocalRun = func(ctx context.Context, sid, runID string) bool {
		turn.FinalizeCancel(ctx, rs, runID)
		return true
	}
	h.agentState().pollInitialBackoff = 20 * time.Millisecond
	h.agentState().pollMaxBackoff = 60 * time.Millisecond
	h.agentState().livePollInterval = 25 * time.Millisecond

	mux := http.NewServeMux()
	mux.HandleFunc("/ws/agent", h.ServeWS)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	ag.h = h
	ag.srv = srv
	return ag
}

type fakeTurnExecutor struct {
	h *agentHarness
}

func (f *fakeTurnExecutor) Run(ctx context.Context, req turn.TurnRequest, started func(string)) (*agent.Result, error) {
	atomic.AddInt32(&f.h.calls, 1)
	if started != nil {
		started(req.ExistingRunID)
	}
	f.h.mu.RLock()
	fn := f.h.exec
	f.h.mu.RUnlock()
	if fn != nil {
		return fn(ctx, req)
	}
	reply := "answer to " + req.UserText
	res := &agent.Result{Parts: []llm.ContentPart{llm.Text(reply)}}
	sid, rid := req.SessionID, req.ExistingRunID
	_ = f.h.h.publishRunEvent(ctx, event.NewRunEvent("", rid, sid, event.RunEventFirstToken, event.FirstTokenPayload{}, time.Now()))
	_ = f.h.h.publishRunEvent(ctx, event.NewRunEvent("", rid, sid, event.RunEventAssistantDelta, event.AssistantDeltaPayload{Text: reply[:3]}, time.Now()))
	_ = f.h.h.publishRunEvent(ctx, event.NewRunEvent("", rid, sid, event.RunEventAssistantDelta, event.AssistantDeltaPayload{Text: reply[3:]}, time.Now()))
	_ = f.h.h.publishRunEvent(ctx, event.NewRunEvent("", rid, sid, event.RunEventToolStarted, event.ToolCallStartedPayload{StepID: "tc-1", ToolName: "read_file", Input: map[string]any{"path": "a"}}, time.Now()))
	_ = f.h.h.publishRunEvent(ctx, event.NewRunEvent("", rid, sid, event.RunEventToolCompleted, event.ToolCallCompletedPayload{StepID: "tc-1", ToolName: "read_file", Output: map[string]any{"text": "tool out"}}, time.Now()))
	ss := f.h.h.sessionStoreForAgent(agentFromSessionOrMain(sid))
	if ss != nil {
		turn.PersistAssistantTurn(context.WithoutCancel(ctx), ss, turn.AssistantTurn{
			SessionID: sid, RunID: rid, Result: res, Model: "gpt-test",
			End: turn.RunEnd{StartedAt: time.Now(), FinishedAt: time.Now()},
		})
	}
	return res, nil
}

func agentFromSessionOrMain(sid string) string {
	if a, ok := agentIDFromSessionKey(sid); ok {
		return a
	}
	return "main"
}

func dialAgentWS(t *testing.T, srv *httptest.Server, caps ...string) *websocket.Conn {
	t.Helper()
	u := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/agent"
	c, _, err := websocket.DefaultDialer.Dial(u, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = readRawFrame(t, c)
	if caps == nil {
		caps = []string{"tool-events"}
	}
	_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := c.WriteJSON(connectFrame("c1", func(p map[string]any) { p["caps"] = caps })); err != nil {
		t.Fatal(err)
	}
	hello := readRawFrame(t, c)
	if hello["ok"] != true {
		t.Fatalf("handshake failed: %v", hello)
	}
	return c
}

func readRawFrame(t *testing.T, c *websocket.Conn) map[string]any {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, raw, err := c.ReadMessage()
	if err != nil {
		t.Fatalf("read ws frame: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode ws frame %s: %v", raw, err)
	}
	return m
}

func writeRawReq(t *testing.T, c *websocket.Conn, id, method string, params map[string]any) {
	t.Helper()
	_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := c.WriteJSON(map[string]any{"type": "req", "id": id, "method": method, "params": params}); err != nil {
		t.Fatal(err)
	}
}

func agentParamsMap(key, sessionKey, msg string) map[string]any {
	return map[string]any{
		"message": msg, "sessionKey": sessionKey, "createSessionIfMissing": true,
		"idempotencyKey": key, "timeout": 30,
	}
}

func collectRunFramesErr(c *websocket.Conn, reqID string) ([]map[string]any, error) {
	var out []map[string]any
	for i := 0; i < 2000; i++ {
		_ = c.SetReadDeadline(time.Now().Add(8 * time.Second))
		_, raw, err := c.ReadMessage()
		if err != nil {
			return out, err
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			return out, err
		}
		out = append(out, m)
		if m["type"] == "res" && fmt.Sprint(m["id"]) == reqID {
			payload, _ := m["payload"].(map[string]any)
			isAccepted := payload != nil && payload["status"] == "accepted"
			if m["ok"] == false || !isAccepted {
				return out, nil
			}
		}
	}
	return out, fmt.Errorf("too many frames without terminal res for %s", reqID)
}

func collectRunFrames(t *testing.T, c *websocket.Conn, reqID string) []map[string]any {
	t.Helper()
	frames, err := collectRunFramesErr(c, reqID)
	if err != nil {
		t.Fatalf("collect frames %s: %v", reqID, err)
	}
	return frames
}

func findAgentEvents(frames []map[string]any, runID string) []map[string]any {
	var out []map[string]any
	for _, m := range frames {
		if m["type"] != "event" || m["event"] != "agent" {
			continue
		}
		p, _ := m["payload"].(map[string]any)
		if p != nil && p["runId"] == runID {
			out = append(out, p)
		}
	}
	return out
}

func TestAgentRPCDoubleResOrderRunIDAndStreams(t *testing.T) {
	ag := newAgentHarness(t)
	c := dialAgentWS(t, ag.srv)
	writeRawReq(t, c, "req-a1", "agent", agentParamsMap("gateway-ws-round-1", "agent:main:app:20261231-101010", "hello"))
	frames := collectRunFrames(t, c, "req-a1")

	if frames[0]["type"] != "res" || frames[0]["ok"] != true {
		t.Fatalf("first frame not accepted res: %v", frames[0])
	}
	p0 := frames[0]["payload"].(map[string]any)
	if p0["status"] != "accepted" || p0["runId"] != "gateway-ws-round-1" || p0["agentId"] != "main" {
		t.Fatalf("accepted payload wrong: %v", p0)
	}
	evs := findAgentEvents(frames, "gateway-ws-round-1")
	if len(evs) < 4 {
		t.Fatalf("expected streamed agent events, got %d", len(evs))
	}
	lastEv := evs[len(evs)-1]
	lcData, _ := lastEv["data"].(map[string]any)
	if lastEv["stream"] != "lifecycle" || lcData["phase"] != "end" || lcData["aborted"] != false {
		t.Fatalf("last agent event not normal lifecycle end: %v", lastEv)
	}
	if _, hasStatus := lcData["status"]; hasStatus {
		t.Fatalf("normal end lifecycle has status key: %v", lcData)
	}
	// Wire order: lifecycle end frame immediately precedes terminal res.
	lastFrame := frames[len(frames)-1]
	if lastFrame["type"] != "res" || lastFrame["id"] != "req-a1" || lastFrame["ok"] != true {
		t.Fatalf("last frame not terminal ok:true res: %v", lastFrame)
	}
	termP := lastFrame["payload"].(map[string]any)
	if termP["runId"] != "gateway-ws-round-1" || termP["status"] != "ok" || termP["summary"] != "completed" {
		t.Fatalf("terminal res payload wrong: %v", termP)
	}
	payloads := termP["result"].(map[string]any)["payloads"].([]any)
	if payloads[0].(map[string]any)["text"] != "answer to hello" {
		t.Fatalf("terminal payload text wrong: %v", payloads)
	}
	if _, hasMU := payloads[0].(map[string]any)["mediaUrl"]; !hasMU {
		t.Fatal("payloads[0].mediaUrl must be present (null)")
	}
	sawToolResult := false
	for _, ev := range evs {
		if ev["stream"] == "tool" {
			d := ev["data"].(map[string]any)
			if _, hasTopText := d["text"]; hasTopText {
				t.Fatalf("tool frame has forbidden top-level text: %v", d)
			}
			if d["phase"] == "result" {
				sawToolResult = true
				content := d["result"].(map[string]any)["content"].([]any)
				if content[0].(map[string]any)["text"] != "tool out" {
					t.Fatalf("tool result text mismatch: %v", d)
				}
			}
		}
	}
	if !sawToolResult {
		t.Fatal("no tool result event emitted despite tool-events cap")
	}
	rn, err := ag.rs.GetRun(context.Background(), "gateway-ws-round-1")
	if err != nil || rn.Status != state.RunStatusDone {
		t.Fatalf("DB run status = %+v err=%v, want done", rn, err)
	}
}

func TestAgentRPCSessionSerializationAndSharedPoller(t *testing.T) {
	ag := newAgentHarness(t)
	var active, maxActive int32
	ag.mu.Lock()
	ag.exec = func(ctx context.Context, req turn.TurnRequest) (*agent.Result, error) {
		cur := atomic.AddInt32(&active, 1)
		for {
			m := atomic.LoadInt32(&maxActive)
			if cur <= m || atomic.CompareAndSwapInt32(&maxActive, m, cur) {
				break
			}
		}
		time.Sleep(90 * time.Millisecond)
		atomic.AddInt32(&active, -1)
		text := "ok-" + req.UserText
		res := &agent.Result{Parts: []llm.ContentPart{llm.Text(text)}}
		ss := ag.h.sessionStoreForAgent("main")
		turn.PersistAssistantTurn(context.WithoutCancel(ctx), ss, turn.AssistantTurn{
			SessionID: req.SessionID, RunID: req.ExistingRunID, Result: res, Model: "m",
			End: turn.RunEnd{StartedAt: time.Now(), FinishedAt: time.Now()},
		})
		return res, nil
	}
	ag.mu.Unlock()

	const n = 4
	conns := make([]*websocket.Conn, n)
	for i := 0; i < n; i++ {
		conns[i] = dialAgentWS(t, ag.srv)
	}
	sessionKey := "agent:main:app:20261231-111111"
	type readerRes struct {
		ok  bool
		err error
	}
	results := make(chan readerRes, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			c := conns[i]
			_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := c.WriteJSON(map[string]any{"type": "req", "id": "q", "method": "agent", "params": agentParamsMap("gateway-ws-round-q-"+string(rune('a'+i)), sessionKey, "m")}); err != nil {
				results <- readerRes{err: err}
				return
			}
			frames, err := collectRunFramesErr(c, "q")
			if err != nil {
				results <- readerRes{err: err}
				return
			}
			results <- readerRes{ok: frames[len(frames)-1]["ok"] == true}
		}(i)
	}
	maxSeenPollers := int64(0)
	deadline := time.Now().Add(150 * time.Millisecond)
	for time.Now().Before(deadline) {
		p := ag.h.activePollerCount()
		if p > maxSeenPollers {
			maxSeenPollers = p
		}
		time.Sleep(5 * time.Millisecond)
	}
	for i := 0; i < n; i++ {
		r := <-results
		if r.err != nil || !r.ok {
			t.Fatalf("queued turn %d failed: %v", i, r.err)
		}
	}
	if atomic.LoadInt32(&maxActive) != 1 {
		t.Fatalf("same session ran concurrently: maxActive=%d, want 1", maxActive)
	}
	if maxSeenPollers > 1 {
		t.Fatalf("expected at most 1 shared poller for one session, saw %d", maxSeenPollers)
	}
	if maxSeenPollers != 1 {
		t.Fatalf("expected shared poller to run during busy queue, maxSeenPollers=%d", maxSeenPollers)
	}
	idleDeadline := time.Now().Add(2 * time.Second)
	for ag.h.activePollerCount() != 0 && time.Now().Before(idleDeadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if ag.h.activePollerCount() != 0 {
		t.Fatalf("shared poller leaked after queue drained: %d", ag.h.activePollerCount())
	}
}

func TestAgentRPCTenantGateReservedPrefixAndUnknownParam(t *testing.T) {
	ag := newAgentHarness(t, "sa-b")
	ssB := ag.h.sessionStoreForAgent("sa-b")
	sidMismatch := "agent:main:app:20261231-120099"
	if err := ssB.Ensure(context.Background(), sidMismatch, sidMismatch); err != nil {
		t.Fatal(err)
	}
	c := dialAgentWS(t, ag.srv)

	writeRawReq(t, c, "g1", "agent", agentParamsMap("k-g1", sidMismatch, "hi"))
	r1 := readRawFrame(t, c)
	if r1["ok"] != false || r1["error"].(map[string]any)["code"] != CodeForbidden {
		t.Fatalf("cross-tenant session not refused FORBIDDEN: %v", r1)
	}

	p := agentParamsMap("exec-approval-followup:abc", "agent:main:app:1", "hi")
	writeRawReq(t, c, "g2", "agent", p)
	r2 := readRawFrame(t, c)
	if r2["ok"] != false || r2["error"].(map[string]any)["code"] != CodeInvalidRequest {
		t.Fatalf("reserved prefix not refused: %v", r2)
	}

	p2 := agentParamsMap("k-extra", "agent:main:app:1", "hi")
	p2["bogusField"] = 1
	writeRawReq(t, c, "g3", "agent", p2)
	r3 := readRawFrame(t, c)
	if r3["ok"] != false {
		t.Fatalf("unknown param not refused: %v", r3)
	}

	p3 := agentParamsMap("k-seg", "two:segments", "hi")
	writeRawReq(t, c, "g4", "agent", p3)
	if readRawFrame(t, c)["ok"] != false {
		t.Fatal("short sessionKey accepted")
	}

	p4 := agentParamsMap("k-missing", "agent:ghost:app:1", "hi")
	writeRawReq(t, c, "g5", "agent", p4)
	r5 := readRawFrame(t, c)
	if r5["ok"] != false {
		t.Fatalf("missing agent accepted: %v", r5)
	}
	if msg := r5["error"].(map[string]any)["message"].(string); msg != `Agent "ghost" no longer exists in configuration` {
		t.Fatalf("agent missing message = %q", msg)
	}
}

func TestChatAbortSignalsTenantGateAndSingleRes(t *testing.T) {
	ag := newAgentHarness(t, "sa-b")
	entered := make(chan string, 1)
	ag.mu.Lock()
	ag.exec = func(ctx context.Context, req turn.TurnRequest) (*agent.Result, error) {
		entered <- req.ExistingRunID
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ag.mu.Unlock()

	c := dialAgentWS(t, ag.srv)
	sessionKey := "agent:main:app:20261231-130000"
	runKey := "gateway-ws-round-abort-1"
	writeRawReq(t, c, "req-run", "agent", agentParamsMap(runKey, sessionKey, "run long"))

	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("run did not start")
	}

	cAbortOther := dialAgentWS(t, ag.srv)
	writeRawReq(t, cAbortOther, "ab-other", "chat.abort", map[string]any{"sessionKey": "agent:sa-b:app:1", "runId": runKey})
	abOther := readRawFrame(t, cAbortOther)
	if abOther["ok"] != false || abOther["error"].(map[string]any)["code"] != CodeForbidden {
		t.Fatalf("cross-tenant abort not refused: %v", abOther)
	}

	// Now send abort on a second socket and read agent socket concurrently so
	// socket buffers never block.
	cAbort := dialAgentWS(t, ag.srv)
	writeRawReq(t, cAbort, "ab-1", "chat.abort", map[string]any{"sessionKey": sessionKey, "runId": runKey})
	abRes := readRawFrame(t, cAbort)
	if abRes["type"] != "res" || abRes["id"] != "ab-1" || abRes["ok"] != true {
		t.Fatalf("chat.abort ack wrong: %v", abRes)
	}

	frames, err := collectRunFramesErr(c, "req-run")
	if err != nil {
		t.Fatal(err)
	}
	evs := findAgentEvents(frames, runKey)
	lastEv := evs[len(evs)-1]["data"].(map[string]any)
	if lastEv["phase"] != "end" || lastEv["aborted"] != true || lastEv["status"] != "cancelled" {
		t.Fatalf("abort lifecycle end wrong: %v", lastEv)
	}
	lastRes := frames[len(frames)-1]
	if lastRes["ok"] != true || lastRes["type"] != "res" {
		t.Fatalf("aborted terminal res should be ok:true, got %v", lastRes)
	}
	// Check lifecycle end frame precedes terminal res on wire.
	idxEnd := -1
	for i, m := range frames {
		if m["type"] == "event" && m["event"] == "agent" {
			p := m["payload"].(map[string]any)
			if d, ok := p["data"].(map[string]any); ok && p["stream"] == "lifecycle" && d["phase"] == "end" {
				idxEnd = i
			}
		}
	}
	if idxEnd < 0 || idxEnd >= len(frames)-1 {
		t.Fatalf("lifecycle end (%d) not before terminal res (%d)", idxEnd, len(frames)-1)
	}
}

func TestAgentRPCDisconnectLeavesOrphanRunCompleting(t *testing.T) {
	ag := newAgentHarness(t)
	started := make(chan struct{})
	ag.mu.Lock()
	ag.exec = func(ctx context.Context, req turn.TurnRequest) (*agent.Result, error) {
		close(started)
		select {
		case <-time.After(250 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		res := &agent.Result{Parts: []llm.ContentPart{llm.Text("ORPHAN_ANSWER")}}
		ss := ag.h.sessionStoreForAgent("main")
		turn.PersistAssistantTurn(context.WithoutCancel(ctx), ss, turn.AssistantTurn{
			SessionID: req.SessionID, RunID: req.ExistingRunID, Result: res, Model: "m",
			End: turn.RunEnd{StartedAt: time.Now(), FinishedAt: time.Now()},
		})
		return res, nil
	}
	ag.mu.Unlock()

	c := dialAgentWS(t, ag.srv)
	sessionKey := "agent:main:app:20261231-140000"
	key := "gateway-ws-round-orphan"
	writeRawReq(t, c, "req-o", "agent", agentParamsMap(key, sessionKey, "start orphan"))
	for {
		m := readRawFrame(t, c)
		if m["type"] == "res" {
			break
		}
	}
	_ = c.Close()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("run did not start")
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		rn, err := ag.rs.GetRun(context.Background(), key)
		if err == nil && rn != nil && rn.Status == state.RunStatusDone {
			text := ag.h.lastAssistantTextForRun(context.Background(), "main", key)
			if text == "ORPHAN_ANSWER" {
				subDeadline := time.Now().Add(time.Second)
				for ag.bus.subCount() != 0 && time.Now().Before(subDeadline) {
					time.Sleep(20 * time.Millisecond)
				}
				if ag.bus.subCount() != 0 {
					t.Fatalf("bus subscription leaked after disconnect: %d", ag.bus.subCount())
				}
				return
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("orphan run did not complete with transcript persisted after disconnect")
}

func TestAgentRPCExtraSystemPromptOverrideNotInTranscript(t *testing.T) {
	ag := newAgentHarness(t)
	var seen []string
	ag.mu.Lock()
	ag.exec = func(ctx context.Context, req turn.TurnRequest) (*agent.Result, error) {
		ag.mu.Lock()
		seen = append(seen, run.ExtraSystemPromptFromContext(ctx))
		ag.mu.Unlock()
		res := &agent.Result{Parts: []llm.ContentPart{llm.Text("reply-" + req.UserText)}}
		ss := ag.h.sessionStoreForAgent("main")
		turn.PersistAssistantTurn(context.WithoutCancel(ctx), ss, turn.AssistantTurn{
			SessionID: req.SessionID, RunID: req.ExistingRunID, Result: res, Model: "m",
			End: turn.RunEnd{StartedAt: time.Now(), FinishedAt: time.Now()},
		})
		return res, nil
	}
	ag.mu.Unlock()

	c := dialAgentWS(t, ag.srv)
	sessionKey := "agent:main:app:20261231-150000"
	p1 := agentParamsMap("gw-r-esp-1", sessionKey, "question one")
	p1["extraSystemPrompt"] = "INSTRUCTION_ALPHA_991"
	writeRawReq(t, c, "r1", "agent", p1)
	_ = collectRunFrames(t, c, "r1")

	p2 := agentParamsMap("gw-r-esp-2", sessionKey, "question two")
	p2["extraSystemPrompt"] = "INSTRUCTION_BETA_992"
	writeRawReq(t, c, "r2", "agent", p2)
	_ = collectRunFrames(t, c, "r2")

	ag.mu.RLock()
	gotSeen := append([]string(nil), seen...)
	ag.mu.RUnlock()
	if len(gotSeen) != 2 || gotSeen[0] != "INSTRUCTION_ALPHA_991" || gotSeen[1] != "INSTRUCTION_BETA_992" {
		t.Fatalf("fake executor saw extraSystemPrompt sequence %v", gotSeen)
	}
	rows, err := ag.ss.ListRecentMessages(context.Background(), sessionKey, 50)
	if err != nil {
		t.Fatal(err)
	}
	fullText := transcriptRowsText(rows)
	if strings.Contains(fullText, "INSTRUCTION_ALPHA_991") || strings.Contains(fullText, "INSTRUCTION_BETA_992") {
		t.Fatalf("extraSystemPrompt leaked into persisted transcript: %s", fullText)
	}
	if !strings.Contains(fullText, "question one") || !strings.Contains(fullText, "question two") {
		t.Fatalf("user messages missing from transcript: %s", fullText)
	}
}

func transcriptRowsText(rows []state.Message) string {
	var b strings.Builder
	for _, r := range rows {
		b.WriteString(r.Content)
		b.WriteByte('\n')
	}
	return b.String()
}

func TestAgentRPCBusOverflowStillDeliversTerminalAndStalenessSync(t *testing.T) {
	ag := newAgentHarness(t)
	ag.h.agentState().eventBufCap = 8
	ag.mu.Lock()
	ag.exec = func(ctx context.Context, req turn.TurnRequest) (*agent.Result, error) {
		sid, rid := req.SessionID, req.ExistingRunID
		for i := 0; i < 200; i++ {
			_ = ag.h.publishRunEvent(context.WithoutCancel(ctx), event.NewRunEvent("", rid, sid, event.RunEventAssistantDelta, event.AssistantDeltaPayload{Text: "x"}, time.Now()))
		}
		text := "FULL_ANSWER_AFTER_OVERFLOW"
		res := &agent.Result{Parts: []llm.ContentPart{llm.Text(text)}}
		ss := ag.h.sessionStoreForAgent("main")
		turn.PersistAssistantTurn(context.WithoutCancel(ctx), ss, turn.AssistantTurn{
			SessionID: sid, RunID: rid, Result: res, Model: "m",
			End: turn.RunEnd{StartedAt: time.Now(), FinishedAt: time.Now()},
		})
		return res, nil
	}
	ag.mu.Unlock()

	c := dialAgentWS(t, ag.srv)
	writeRawReq(t, c, "ovf", "agent", agentParamsMap("gw-r-ovf", "agent:main:app:160000", "flood"))
	frames := collectRunFrames(t, c, "ovf")
	last := frames[len(frames)-1]
	if last["ok"] != true || last["type"] != "res" {
		t.Fatalf("overflow terminal res missing or failed: %v", last)
	}
	p := last["payload"].(map[string]any)
	payloads := p["result"].(map[string]any)["payloads"].([]any)
	if payloads[0].(map[string]any)["text"] != "FULL_ANSWER_AFTER_OVERFLOW" {
		t.Fatalf("terminal fallback text wrong: %v", payloads)
	}

	// Stale replica: entrance sync makes agent visible before existence check.
	ag2 := newAgentHarness(t)
	var order []string
	ag2.h.Deps.SyncConfig = func(ctx context.Context) error {
		ag2.mu.Lock()
		defer ag2.mu.Unlock()
		ag2.agents["sa-late"] = true
		order = append(order, "sync")
		return nil
	}
	origExists := ag2.h.Deps.AgentExists
	ag2.h.Deps.AgentExists = func(agentID string) bool {
		ag2.mu.Lock()
		defer ag2.mu.Unlock()
		_ = origExists
		order = append(order, "exists:"+agentID)
		return ag2.agents[agentID]
	}
	c2 := dialAgentWS(t, ag2.srv)
	writeRawReq(t, c2, "late1", "agent", agentParamsMap("gw-r-late-1", "agent:sa-late:app:1", "first round"))
	f2 := collectRunFrames(t, c2, "late1")
	if f2[len(f2)-1]["ok"] != true {
		t.Fatalf("late agent first round failed after sync: %v", f2[len(f2)-1])
	}
	idxSync, idxExists := -1, -1
	for i, s := range order {
		if s == "sync" && idxSync == -1 {
			idxSync = i
		}
		if strings.HasPrefix(s, "exists:sa-late") && idxExists == -1 {
			idxExists = i
		}
	}
	if idxSync < 0 || idxExists < 0 || idxSync > idxExists {
		t.Fatalf("SyncConfig must precede agent existence check: order=%v", order)
	}
}

func TestAgentRPCTimeoutWatchdogUsesInternalAbort(t *testing.T) {
	ag := newAgentHarness(t)
	ag.h.agentState().watchdogGrace = 2 * time.Second
	entered := make(chan struct{})
	ag.mu.Lock()
	ag.exec = func(ctx context.Context, req turn.TurnRequest) (*agent.Result, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ag.mu.Unlock()

	c := dialAgentWS(t, ag.srv)
	p := agentParamsMap("gw-r-wd", "agent:main:app:170000", "hang")
	p["timeout"] = 1
	writeRawReq(t, c, "wd1", "agent", p)
	start := time.Now()
	frames := collectRunFrames(t, c, "wd1")
	elapsed := time.Since(start)
	if len(frames) == 0 {
		t.Fatal("no frames on watchdog")
	}
	select {
	case <-entered:
	default:
		t.Fatal("executor not entered")
	}
	if elapsed > 5*time.Second {
		t.Fatalf("watchdog took too long: %v", elapsed)
	}
	rn, err := ag.rs.GetRun(context.Background(), "gw-r-wd")
	if err != nil || isRunLiveStatus(rn.Status) {
		t.Fatalf("watchdog run still live in DB: %+v err=%v", rn, err)
	}
}

func TestAgentRPCDedupReplayThroughHandler(t *testing.T) {
	ag := newAgentHarness(t)
	c1 := dialAgentWS(t, ag.srv)
	writeRawReq(t, c1, "r1", "agent", agentParamsMap("gw-dedup-h1", "agent:main:app:180000", "first"))
	f1 := collectRunFrames(t, c1, "r1")
	callsAfterFirst := atomic.LoadInt32(&ag.calls)

	// Same key on a DIFFERENT socket/replica-socket replays without executing again.
	c2 := dialAgentWS(t, ag.srv)
	writeRawReq(t, c2, "r2", "agent", agentParamsMap("gw-dedup-h1", "agent:main:app:180000", "first"))
	f2 := collectRunFrames(t, c2, "r2")
	if atomic.LoadInt32(&ag.calls) != callsAfterFirst {
		t.Fatalf("replay re-ran executor: calls %d -> %d", callsAfterFirst, ag.calls)
	}
	last1, last2 := f1[len(f1)-1], f2[len(f2)-1]
	if last1["ok"] != true || last2["ok"] != true {
		t.Fatal("replay not ok:true")
	}
	if fmt.Sprint(last1["payload"]) != fmt.Sprint(last2["payload"]) {
		t.Fatalf("replay payload mismatch: %v vs %v", last1["payload"], last2["payload"])
	}
}

func TestRunAgentTurnUsesTenantWorkspaceAsWorkingDir(t *testing.T) {
	ag := newAgentHarness(t)
	ctx := context.Background()
	sess := "agent:main:app:workdir1"
	runID := "run-workdir-649"
	if err := ag.ss.EnsureAt(ctx, sess, sess, state.SessionBirth{Source: "agentws"}); err != nil {
		t.Fatalf("EnsureAt: %v", err)
	}
	if _, _, err := ag.rs.CreateRunWithID(ctx, runID, sess, "write"); err != nil {
		t.Fatalf("CreateRunWithID: %v", err)
	}
	var gotWD string
	ag.mu.Lock()
	ag.exec = func(c context.Context, req turn.TurnRequest) (*agent.Result, error) {
		wd, err := tool.WorkingDir(c)
		if err == nil {
			gotWD = wd
		}
		return &agent.Result{}, nil
	}
	ag.mu.Unlock()
	_ = ag.h.runAgentTurn(ctx, sess, "main", runID, "hello", "")
	wantWS, _ := filepath.Abs(ag.wsDirs["main"])
	if gotWD != wantWS {
		t.Fatalf("WorkingDir in turn ctx = %q, want tenant workspace %q", gotWD, wantWS)
	}
}
