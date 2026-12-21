package run

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/browser"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

const browserTestSession = "conv-browser"

// fakeBrowserBridge stands in for the extension: it records every request the
// tools send and answers with whatever the test's handler says.
type fakeBrowserBridge struct {
	mu      sync.Mutex
	calls   []browser.Request
	conns   []browser.ConnInfo
	tabURL  string
	tabHost string
	handler func(req browser.Request) (json.RawMessage, error)
}

func newFakeBrowserBridge() *fakeBrowserBridge {
	return &fakeBrowserBridge{
		conns:  []browser.ConnInfo{{ExtensionInfo: browser.ExtensionInfo{Version: "0.1.0", Chrome: "Mozilla/5.0", Profile: "default", ID: "ext"}}},
		tabURL: "https://github.com/x",
	}
}

func (f *fakeBrowserBridge) Status() browser.ServiceStatus {
	return browser.ServiceStatus{Listening: true, Endpoint: "unix:/tmp/browser.sock", PID: 1, Connections: f.conns}
}

func (f *fakeBrowserBridge) Call(_ context.Context, req browser.Request) (json.RawMessage, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	handler := f.handler
	tabURL, tabHost := f.tabURL, f.tabHost
	f.mu.Unlock()
	if handler != nil {
		return handler(req)
	}
	if req.Tool == "tab_info" {
		if tabHost == "" {
			tabHost = browserHostOfURL(tabURL)
		}
		body, _ := json.Marshal(map[string]any{"text": tabURL, "url": tabURL, "host": tabHost})
		return body, nil
	}
	return json.RawMessage(`{"text":"ok"}`), nil
}

func (f *fakeBrowserBridge) requests() []browser.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]browser.Request(nil), f.calls...)
}

// browserTestRunner builds a Runner with the three browser tools registered,
// the given browser settings, a permission store and an action hook that
// records every question it is asked.
type browserTestFixture struct {
	runner    *Runner
	state     *tool.State
	bridge    *fakeBrowserBridge
	hookCalls *int
	hookKinds *[]string
	hookPays  *[]map[string]any
	hookID    string
}

func newBrowserTestFixture(t *testing.T, cfg appcfg.BrowserConfig, bridge *fakeBrowserBridge) browserTestFixture {
	t.Helper()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	ensureRunSessions(t, db, browserTestSession)

	store := safety.NewStore()
	store.SetApprovalPolicy(safety.ApprovalPolicy{Mode: safety.ApprovalOnRequest})
	root := &appcfg.Root{SandboxMode: appcfg.SandboxModeWorkspaceWrite}
	root.Agents.Defaults.Browser = cfg

	st := tool.NewState(t.TempDir())
	r := &Runner{
		Deps: (&Deps{
			Home:          t.TempDir(),
			WorkspaceRoot: t.TempDir(),
			Actions:       &state.ActionService{DB: db},
		}).WithConfig(root),
		permRuntime: safety.NewRuntimeWithStore(store),
		tools:       st,
	}
	if bridge != nil {
		r.Deps.Browser = bridge
	}
	hookCalls := 0
	kinds := []string{}
	pays := []map[string]any{}
	fx := browserTestFixture{runner: r, state: st, bridge: bridge, hookCalls: &hookCalls, hookKinds: &kinds, hookPays: &pays, hookID: "action-1"}
	st.SetActionHook(func(_ context.Context, kind string, payload any) (string, bool, error) {
		hookCalls++
		kinds = append(kinds, kind)
		if m, ok := payload.(map[string]any); ok {
			copied := map[string]any{}
			for k, v := range m {
				copied[k] = v
			}
			pays = append(pays, copied)
		}
		return fx.hookID, true, nil
	})
	return fx
}

func browserTestContext() context.Context {
	return tool.WithConversationSessionID(context.Background(), browserTestSession)
}

func TestBrowserToolDescriptionsAreTheStableText(t *testing.T) {
	const read = "Read the browser through the Forebrain browser extension: the user's own Chrome with their logins. `action` picks one: `status` (is the extension connected), `tabs` (open tabs), `snapshot` (the page's interactive elements as `[eN] role \"name\"` lines — the refs that click, type and fill address; refs expire when the page navigates, so snapshot again), `locate` (elements by text, role or placeholder), `read_text` (the visible page text, or snippets around `find`), `screenshot` (the pixels, for layout-dependent steps; comes back like capture), `wait_for` (text, a selector or a URL change), `console_logs`, `network_log`, `page_health` (for debugging a site). Read-only, never asks for approval. Not connected: run `forebrain browser install`, load the extension in chrome://extensions, retry. Loop: snapshot → act (browser_act) → snapshot; call `done` in browser_act when the browser part is over."
	const act = "Act in the user's browser through the Forebrain browser extension: `tab_open` (in this conversation's tab group), `navigate` (a URL, or back / forward / reload), `click` (by `ref` from a snapshot, or `x`,`y` CSS pixels from a screenshot), `hover`, `type` (into a field; `clear`, `submit`), `fill_form` (several fields, each value verified after typing), `press_key` (\"cmd+a Backspace\", \"Enter\"), `scroll`, `upload` (files from this machine), `dialog` (answer an open JS confirm/prompt), `handover` (bring the tab to the front for the user — logins, captchas, payments — and optionally wait), `done` (close the conversation's tab group, or `keep` it), `clear_site_data`, `tab_activate` / `tab_close` / `tab_adopt`. Works in the user's signed-in sessions: page-changing actions ask for approval once per site (remember domain:<host> to stop being asked for that site). Never type passwords or verification codes: call `handover` and tell the user. A NEEDS_HUMAN notice in a result means stop automating that step."
	const evaluate = "Run a JavaScript expression in the page — the user's signed-in session — through the browser extension, and return the result as text (JSON for objects, truncated at max_chars; continue with offset). Asks for approval every time: the expression can read anything the page can, cookies and session data included. Prefer browser snapshot / read_text when they already answer the question."
	if BrowserToolDescription != read {
		t.Errorf("BrowserToolDescription drifted:\n got=%s\nwant=%s", BrowserToolDescription, read)
	}
	if BrowserActToolDescription != act {
		t.Errorf("BrowserActToolDescription drifted:\n got=%s\nwant=%s", BrowserActToolDescription, act)
	}
	if BrowserEvaluateToolDescription != evaluate {
		t.Errorf("BrowserEvaluateToolDescription drifted:\n got=%s\nwant=%s", BrowserEvaluateToolDescription, evaluate)
	}
}

func TestBrowserToolsRegisteredWithSchemas(t *testing.T) {
	st := tool.NewState(t.TempDir())
	collector := &toolCollector{}
	r := &Runner{Deps: &Deps{}}
	if err := RegisterBrowserTools(collector, st, r); err != nil {
		t.Fatalf("RegisterBrowserTools: %v", err)
	}
	for _, name := range []string{"browser", "browser_act", "browser_evaluate"} {
		if collector.byName(name) == nil {
			t.Fatalf("tool %q was not registered", name)
		}
	}
	read := collector.byName("browser")
	schema, err := json.Marshal(read.InputSchema())
	if err != nil {
		t.Fatalf("marshal browser schema: %v", err)
	}
	for _, want := range []string{`"action"`, "snapshot", "read_text", "page_health"} {
		if !strings.Contains(string(schema), want) {
			t.Fatalf("browser schema is missing %s: %s", want, schema)
		}
	}
	act := collector.byName("browser_act")
	actSchema, err := json.Marshal(act.InputSchema())
	if err != nil {
		t.Fatalf("marshal browser_act schema: %v", err)
	}
	for _, want := range []string{"tab_open", "handover", "clear_site_data", `"fields"`, `"wait_sec"`} {
		if !strings.Contains(string(actSchema), want) {
			t.Fatalf("browser_act schema is missing %s: %s", want, actSchema)
		}
	}
	metas := st.ToolMetas()
	byName := map[string]bool{}
	for _, meta := range metas {
		byName[meta.Name] = true
	}
	for _, name := range []string{"browser", "browser_act", "browser_evaluate"} {
		if !byName[name] {
			t.Fatalf("tool meta for %q was not registered", name)
		}
	}
}

func TestBrowserToolsRefuseWhenNotConnected(t *testing.T) {
	// No bridge at all: the composition root started none.
	fx := newBrowserTestFixture(t, appcfg.BrowserConfig{}, nil)
	_, err := fx.runner.browserRead(browserTestContext(), fx.state, &BrowserInput{Action: "snapshot"})
	if err == nil || !strings.Contains(err.Error(), "forebrain browser install") {
		t.Fatalf("browser without a bridge: err=%v, want the not-connected sentence", err)
	}
	_, err = fx.runner.browserAct(browserTestContext(), fx.state, &BrowserActInput{Action: "navigate", URL: "https://github.com/x"})
	if err == nil || !strings.Contains(err.Error(), "forebrain browser install") {
		t.Fatalf("browser_act without a bridge: err=%v, want the not-connected sentence", err)
	}
	_, err = fx.runner.browserEvaluate(browserTestContext(), fx.state, &BrowserEvaluateInput{Expression: "1+1"})
	if err == nil || !strings.Contains(err.Error(), "forebrain browser install") {
		t.Fatalf("browser_evaluate without a bridge: err=%v, want the not-connected sentence", err)
	}
	// A bridge with no extension connected answers the same sentence.
	bridge := newFakeBrowserBridge()
	bridge.conns = nil
	fx = newBrowserTestFixture(t, appcfg.BrowserConfig{}, bridge)
	_, err = fx.runner.browserRead(browserTestContext(), fx.state, &BrowserInput{Action: "tabs"})
	if err == nil || !strings.Contains(err.Error(), "forebrain browser install") {
		t.Fatalf("browser with no connection: err=%v, want the not-connected sentence", err)
	}
	if len(bridge.requests()) != 0 {
		t.Fatalf("a not-connected call still reached the bridge: %+v", bridge.requests())
	}
}

func TestBrowserActNavigateAsksOncePerDomain(t *testing.T) {
	bridge := newFakeBrowserBridge()
	fx := newBrowserTestFixture(t, appcfg.BrowserConfig{}, bridge)
	ctx := browserTestContext()

	_, err := fx.runner.browserAct(ctx, fx.state, &BrowserActInput{Action: "navigate", URL: "https://github.com/settings"})
	var rae *tool.RequiresActionError
	if !errors.As(err, &rae) || rae.ActionKind != "browser_act" || rae.ActionID != "action-1" {
		t.Fatalf("navigate err = %v, want a RequiresActionError for browser_act", err)
	}
	if *fx.hookCalls != 1 || (*fx.hookKinds)[0] != "browser_act" {
		t.Fatalf("hook calls = %d kinds=%v, want one browser_act question", *fx.hookCalls, *fx.hookKinds)
	}
	payload := (*fx.hookPays)[0]
	if payload["rule_content"] != "domain:github.com" || payload["url"] != "https://github.com/settings" {
		t.Fatalf("hook payload = %v, want the site's domain rule and the URL", payload)
	}
	if got, _ := rae.ToolInput.(map[string]any); got["rule_content"] != "domain:github.com" {
		t.Fatalf("RequiresActionError.ToolInput = %v, want the gate's payload map", rae.ToolInput)
	}
	if len(bridge.requests()) != 0 {
		t.Fatalf("the call reached the extension before the user answered: %+v", bridge.requests())
	}

	// The operator's allow rule for the site runs the call unasked.
	store := fx.runner.permRuntimeGet().Store(fx.runner.Config())
	store.AddRule(safety.SourceLocalSettings, safety.BehaviorAllow, safety.PermissionRuleValue{ToolName: "BrowserAct", RuleContent: "domain:github.com"})
	requests := len(bridge.requests())
	if _, err := fx.runner.browserAct(ctx, fx.state, &BrowserActInput{Action: "navigate", URL: "https://github.com/settings"}); err != nil {
		t.Fatalf("navigate under an allow rule: %v", err)
	}
	if *fx.hookCalls != 1 {
		t.Fatalf("hook was asked again under an allow rule: %d calls", *fx.hookCalls)
	}
	if len(bridge.requests()) != requests+1 {
		t.Fatalf("the allowed call did not reach the extension")
	}
	store.RemoveRules(safety.SourceLocalSettings, safety.BehaviorAllow, []safety.PermissionRuleValue{{ToolName: "BrowserAct", RuleContent: "domain:github.com"}})

	// A replayed approval verifies the row it is replaying and passes the host
	// the user approved to the extension.
	action, err := fx.runner.Actions.CreatePending(ctx, browserTestSession, "browser_act", map[string]any{
		"action": "navigate", "url": "https://github.com/settings", "rule_content": "domain:github.com",
	})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	if _, err := fx.runner.Actions.Approve(ctx, action.ID, "ok"); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	replay := tool.WithApprovedActionID(ctx, action.ID)
	if _, err := fx.runner.browserAct(replay, fx.state, &BrowserActInput{Action: "navigate", URL: "https://github.com/settings"}); err != nil {
		t.Fatalf("replayed navigate: %v", err)
	}
	last := bridge.requests()[len(bridge.requests())-1]
	var args map[string]any
	if err := json.Unmarshal(last.Args, &args); err != nil {
		t.Fatalf("decode args: %v", err)
	}
	if args["approvedHost"] != "github.com" {
		t.Fatalf("replayed args = %v, want approvedHost=github.com", args)
	}

	// The same replay against a page on another host is refused: the approval
	// was for a site this call is not on.
	bridge.tabURL = "https://gitlab.com/x"
	otherAction, err := fx.runner.Actions.CreatePending(ctx, browserTestSession, "browser_act", map[string]any{
		"action": "navigate", "url": "https://github.com/settings",
	})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	if _, err := fx.runner.Actions.Approve(ctx, otherAction.ID, "ok"); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	_, err = fx.runner.browserAct(tool.WithApprovedActionID(ctx, otherAction.ID), fx.state, &BrowserActInput{Action: "navigate", URL: "https://gitlab.com/x"})
	if err == nil || !strings.Contains(err.Error(), browser.ErrHostChanged) {
		t.Fatalf("navigate to another host under a github.com approval: err=%v, want HOST_CHANGED", err)
	}

	// An action id with no row behind it is a stale approval: the model must
	// ask again rather than run.
	_, err = fx.runner.browserAct(tool.WithApprovedActionID(ctx, "no-such-action"), fx.state, &BrowserActInput{Action: "navigate", URL: "https://github.com/settings"})
	if err == nil || !strings.Contains(err.Error(), "ask again") {
		t.Fatalf("navigate under a missing approval row: err=%v, want the ask-again refusal", err)
	}
}

func TestBrowserActClickResolvesTabURLBeforeAsking(t *testing.T) {
	bridge := newFakeBrowserBridge()
	bridge.tabURL = "https://docs.example.com/guide"
	fx := newBrowserTestFixture(t, appcfg.BrowserConfig{}, bridge)
	ctx := browserTestContext()

	_, err := fx.runner.browserAct(ctx, fx.state, &BrowserActInput{Action: "click", Ref: "e12"})
	var rae *tool.RequiresActionError
	if !errors.As(err, &rae) {
		t.Fatalf("click err = %v, want a RequiresActionError", err)
	}
	reqs := bridge.requests()
	if len(reqs) != 1 || reqs[0].Tool != "tab_info" {
		t.Fatalf("requests = %+v, want one tab_info before the question", reqs)
	}
	payload := (*fx.hookPays)[0]
	if payload["rule_content"] != "domain:docs.example.com" || payload["url"] != "https://docs.example.com/guide" {
		t.Fatalf("hook payload = %v, want the tab's resolved domain and URL", payload)
	}
	if payload["action"] != "click" {
		t.Fatalf("hook payload action = %v, want click", payload["action"])
	}

	// A rule for the resolved host allows the click without a question.
	store := fx.runner.permRuntimeGet().Store(fx.runner.Config())
	store.AddRule(safety.SourceLocalSettings, safety.BehaviorAllow, safety.PermissionRuleValue{ToolName: "BrowserAct", RuleContent: "domain:docs.example.com"})
	if _, err := fx.runner.browserAct(ctx, fx.state, &BrowserActInput{Action: "click", Ref: "e12"}); err != nil {
		t.Fatalf("click under an allow rule: %v", err)
	}
	if *fx.hookCalls != 1 {
		t.Fatalf("hook calls = %d, want the allow rule to skip the question", *fx.hookCalls)
	}
	reqs = bridge.requests()
	if reqs[len(reqs)-1].Tool != "click" {
		t.Fatalf("last request = %+v, want click", reqs[len(reqs)-1])
	}
}

func TestBrowserReadOnlyNeverAsks(t *testing.T) {
	bridge := newFakeBrowserBridge()
	fx := newBrowserTestFixture(t, appcfg.BrowserConfig{}, bridge)
	ctx := browserTestContext()
	for _, in := range []*BrowserInput{
		{Action: "status"},
		{Action: "tabs"},
		{Action: "snapshot"},
		{Action: "read_text"},
		{Action: "screenshot"},
	} {
		if _, err := fx.runner.browserRead(ctx, fx.state, in); err != nil {
			t.Fatalf("browser %s: %v", in.Action, err)
		}
	}
	if *fx.hookCalls != 0 {
		t.Fatalf("read actions asked %d questions, want none", *fx.hookCalls)
	}
	// status is answered by the service itself; the rest went to the extension.
	tools := []string{}
	for _, req := range bridge.requests() {
		tools = append(tools, req.Tool)
	}
	for _, want := range []string{"tabs", "snapshot", "read_text", "screenshot"} {
		found := false
		for _, got := range tools {
			if got == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("bridge saw %v, want %q", tools, want)
		}
	}
	for _, got := range tools {
		if got == "status" {
			t.Fatal("status went to the extension; it is the service's own answer")
		}
	}
}

func TestBrowserActNeverApprovalSkipsHook(t *testing.T) {
	bridge := newFakeBrowserBridge()
	fx := newBrowserTestFixture(t, appcfg.BrowserConfig{Approval: "never"}, bridge)
	ctx := browserTestContext()
	if _, err := fx.runner.browserAct(ctx, fx.state, &BrowserActInput{Action: "navigate", URL: "https://github.com/x"}); err != nil {
		t.Fatalf("navigate under approval never: %v", err)
	}
	if *fx.hookCalls != 0 {
		t.Fatalf("approval: never asked %d questions, want none", *fx.hookCalls)
	}
	// The action still says which host it ran on.
	reqs := bridge.requests()
	if len(reqs) != 1 || reqs[0].Tool != "navigate" {
		t.Fatalf("requests = %+v, want one navigate", reqs)
	}
	var args map[string]any
	if err := json.Unmarshal(reqs[0].Args, &args); err != nil {
		t.Fatalf("decode args: %v", err)
	}
	if args["approvedHost"] != "github.com" {
		t.Fatalf("args = %v, want approvedHost=github.com", args)
	}
	// A deny rule still refuses under approval never: the rules are judged
	// before the approval mode is consulted.
	store := fx.runner.permRuntimeGet().Store(fx.runner.Config())
	store.AddRule(safety.SourceLocalSettings, safety.BehaviorDeny, safety.PermissionRuleValue{ToolName: "BrowserAct", RuleContent: "domain:gitlab.com"})
	_, err := fx.runner.browserAct(ctx, fx.state, &BrowserActInput{Action: "navigate", URL: "https://gitlab.com/x"})
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("navigate under a deny rule: err=%v, want a refusal", err)
	}
}

func TestBrowserEvaluateAlwaysAsks(t *testing.T) {
	for _, approval := range []string{"ask", "never"} {
		bridge := newFakeBrowserBridge()
		fx := newBrowserTestFixture(t, appcfg.BrowserConfig{Approval: approval}, bridge)
		ctx := browserTestContext()
		_, err := fx.runner.browserEvaluate(ctx, fx.state, &BrowserEvaluateInput{Expression: "document.cookie"})
		var rae *tool.RequiresActionError
		if !errors.As(err, &rae) || rae.ActionKind != "browser_evaluate" {
			t.Fatalf("approval %s: evaluate err = %v, want a RequiresActionError", approval, err)
		}
		if *fx.hookCalls != 1 || (*fx.hookKinds)[0] != "browser_evaluate" {
			t.Fatalf("approval %s: hook calls = %d, want exactly one browser_evaluate question", approval, *fx.hookCalls)
		}
		payload := (*fx.hookPays)[0]
		if payload["expression"] != "document.cookie" || payload["url"] != "https://github.com/x" {
			t.Fatalf("approval %s: payload = %v, want the expression and the page URL", approval, payload)
		}
		for _, req := range bridge.requests() {
			if req.Tool == "evaluate" {
				t.Fatalf("approval %s: the expression ran before it was approved", approval)
			}
		}
	}

	// allow_evaluate: false switches the tool off as a unit.
	bridge := newFakeBrowserBridge()
	fx := newBrowserTestFixture(t, appcfg.BrowserConfig{AllowEvaluate: new(bool)}, bridge)
	if _, err := fx.runner.browserEvaluate(browserTestContext(), fx.state, &BrowserEvaluateInput{Expression: "1+1"}); err == nil || !strings.Contains(err.Error(), "agents.defaults.browser.allow_evaluate") {
		t.Fatalf("evaluate with allow_evaluate=false: err=%v, want the config key named", err)
	}
}

func TestBrowserBlockedHostsRefuses(t *testing.T) {
	bridge := newFakeBrowserBridge()
	fx := newBrowserTestFixture(t, appcfg.BrowserConfig{BlockedHosts: []string{"*.example.com", "bank.test"}}, bridge)
	ctx := browserTestContext()
	_, err := fx.runner.browserAct(ctx, fx.state, &BrowserActInput{Action: "navigate", URL: "https://api.example.com/x"})
	if err == nil || !strings.Contains(err.Error(), "agents.defaults.browser.blocked_hosts") {
		t.Fatalf("navigate to a blocked host: err=%v, want the blocked_hosts refusal", err)
	}
	if *fx.hookCalls != 0 || len(bridge.requests()) != 0 {
		t.Fatalf("a blocked host was asked about or reached the extension: hook=%d requests=%d", *fx.hookCalls, len(bridge.requests()))
	}
	_, err = fx.runner.browserAct(ctx, fx.state, &BrowserActInput{Action: "navigate", URL: "https://bank.test/login"})
	if err == nil || !strings.Contains(err.Error(), "bank.test") {
		t.Fatalf("navigate to an exact blocked host: err=%v, want a refusal naming it", err)
	}
	// clear_site_data is checked the same way, on the domain it names.
	_, err = fx.runner.browserAct(ctx, fx.state, &BrowserActInput{Action: "clear_site_data", Domain: "bank.test"})
	if err == nil || !strings.Contains(err.Error(), "blocked_hosts") {
		t.Fatalf("clear_site_data on a blocked host: err=%v, want a refusal", err)
	}
}

func TestBrowserArgsUseCamelCaseOnTheWire(t *testing.T) {
	bridge := newFakeBrowserBridge()
	fx := newBrowserTestFixture(t, appcfg.BrowserConfig{}, bridge)
	ctx := browserTestContext()
	tab := 7
	if _, err := fx.runner.browserRead(ctx, fx.state, &BrowserInput{
		Action: "wait_for", TabID: &tab, Selector: "#done", Text: "ready", URLContains: "/app", Gone: true, TimeoutMs: 3000,
	}); err != nil {
		t.Fatalf("wait_for: %v", err)
	}
	if _, err := fx.runner.browserRead(ctx, fx.state, &BrowserInput{Action: "snapshot", TabID: &tab, MaxChars: 500}); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if _, err := fx.runner.browserRead(ctx, fx.state, &BrowserInput{Action: "console_logs", Regex: "boom", ErrorsOnly: true, Limit: 20}); err != nil {
		t.Fatalf("console_logs: %v", err)
	}
	if _, err := fx.runner.browserRead(ctx, fx.state, &BrowserInput{Action: "network_log", FailedOnly: true, URLFilter: "/api/", Limit: 30}); err != nil {
		t.Fatalf("network_log: %v", err)
	}
	if _, err := fx.runner.browserRead(ctx, fx.state, &BrowserInput{Action: "screenshot", MaxWidth: 800, FullPage: true}); err != nil {
		t.Fatalf("screenshot: %v", err)
	}
	if _, err := fx.runner.browserAct(ctx, fx.state, &BrowserActInput{Action: "handover", Kind: "login", Reason: "sign in", WaitSec: 30}); err != nil {
		t.Fatalf("handover: %v", err)
	}

	wantKeys := map[string][]string{
		"wait_for":     {"tabId", "selector", "text", "urlContains", "gone", "timeoutMs"},
		"snapshot":     {"tabId", "maxChars"},
		"console_logs": {"regex", "errorsOnly", "limit"},
		"network_log":  {"failedOnly", "urlContains", "limit"},
		"screenshot":   {"maxWidth", "fullPage"},
		"handover":     {"kind", "reason", "waitSec"},
	}
	seen := map[string]map[string]any{}
	for _, req := range bridge.requests() {
		var args map[string]any
		if err := json.Unmarshal(req.Args, &args); err != nil {
			t.Fatalf("decode %s args: %v", req.Tool, err)
		}
		seen[req.Tool] = args
		for key := range args {
			if strings.Contains(key, "_") {
				t.Fatalf("%s sent snake_case key %q: the extension reads camelCase only", req.Tool, key)
			}
		}
	}
	for toolName, keys := range wantKeys {
		args, ok := seen[toolName]
		if !ok {
			t.Fatalf("the bridge saw no %s request", toolName)
		}
		for _, key := range keys {
			if _, present := args[key]; !present {
				t.Errorf("%s args = %v, missing %q", toolName, args, key)
			}
		}
	}
	if seen["wait_for"]["timeoutMs"] != float64(3000) || seen["wait_for"]["gone"] != true {
		t.Errorf("wait_for args = %v, want timeoutMs=3000 and gone=true", seen["wait_for"])
	}
	// The envelope carries the session, not the args.
	for _, req := range bridge.requests() {
		if req.Session != browserTestSession {
			t.Errorf("%s request session = %q, want %q", req.Tool, req.Session, browserTestSession)
		}
		if _, present := seen[req.Tool]["session"]; present {
			t.Errorf("%s put the session in args", req.Tool)
		}
	}
}

func TestBrowserScreenshotBecomesImagePart(t *testing.T) {
	// A 1x1 JPEG: what the extension sends back is a data payload, and the tool
	// hands it over as pixels the way capture does.
	pixel, err := base64.StdEncoding.DecodeString("/9j/4AAQSkZJRgABAQEASABIAAD/2wBDAP//////////////////////////////////////////////////////////////////////////////////////wgALCAABAAEBAREA/8QAFBABAAAAAAAAAAAAAAAAAAAAAP/aAAgBAQABPxA=")
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	bridge := newFakeBrowserBridge()
	bridge.handler = func(req browser.Request) (json.RawMessage, error) {
		if req.Tool == "tab_info" {
			return json.RawMessage(`{"url":"https://github.com/x","host":"github.com","text":""}`), nil
		}
		body, _ := json.Marshal(map[string]any{
			"text":  "the sign-in form",
			"image": map[string]any{"mime": "image/jpeg", "data": base64.StdEncoding.EncodeToString(pixel)},
		})
		return body, nil
	}
	fx := newBrowserTestFixture(t, appcfg.BrowserConfig{}, bridge)
	parts, err := fx.runner.browserRead(browserTestContext(), fx.state, &BrowserInput{Action: "screenshot"})
	if err != nil {
		t.Fatalf("screenshot: %v", err)
	}
	if len(parts) != 2 {
		t.Fatalf("screenshot returned %d parts, want text plus the image", len(parts))
	}
	if parts[1].Type != llm.ContentTypeImageURL && parts[1].Type != llm.ContentTypeImageBase64 {
		t.Fatalf("parts[1] type = %q, want an image part", parts[1].Type)
	}
	dir := fx.runner.captureDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read capture dir %s: %v", dir, err)
	}
	found := false
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "browser-") {
			found = true
			info, err := entry.Info()
			if err != nil {
				t.Fatal(err)
			}
			if mode := info.Mode().Perm(); mode != 0o600 {
				t.Fatalf("screenshot file mode = %o, want 600", mode)
			}
		}
	}
	if !found {
		t.Fatalf("no browser-* file was written under %s", dir)
	}
}

func TestBrowserScreenshotRefusedWithoutVision(t *testing.T) {
	pixel, err := base64.StdEncoding.DecodeString("/9j/4AAQSkZJRgABAQEASABIAAD/2wBDAP//////////////////////////////////////////////////////////////////////////////////////wgALCAABAAEBAREA/8QAFBABAAAAAAAAAAAAAAAAAAAAAP/aAAgBAQABPxA=")
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	bridge := newFakeBrowserBridge()
	bridge.handler = func(browser.Request) (json.RawMessage, error) {
		body, _ := json.Marshal(map[string]any{
			"text":  "the sign-in form",
			"image": map[string]any{"mime": "image/jpeg", "data": base64.StdEncoding.EncodeToString(pixel)},
		})
		return body, nil
	}
	fx := newBrowserTestFixture(t, appcfg.BrowserConfig{}, bridge)
	fx.state.SetImageInputGate(func(context.Context) string { return "the session model does not accept image input" })
	_, err = fx.runner.browserRead(browserTestContext(), fx.state, &BrowserInput{Action: "screenshot"})
	if err == nil || !strings.Contains(err.Error(), "cannot receive it") {
		t.Fatalf("screenshot without vision: err=%v, want the refusal naming the written file", err)
	}
}

func TestBrowserDisabledByConfig(t *testing.T) {
	off := false
	bridge := newFakeBrowserBridge()
	fx := newBrowserTestFixture(t, appcfg.BrowserConfig{Enabled: &off}, bridge)
	ctx := browserTestContext()
	if _, err := fx.runner.browserRead(ctx, fx.state, &BrowserInput{Action: "snapshot"}); err == nil || !strings.Contains(err.Error(), "agents.defaults.browser.enabled") {
		t.Fatalf("browser with enabled=false: err=%v, want the config key named", err)
	}
	if _, err := fx.runner.browserAct(ctx, fx.state, &BrowserActInput{Action: "navigate", URL: "https://github.com/x"}); err == nil || !strings.Contains(err.Error(), "agents.defaults.browser.enabled") {
		t.Fatalf("browser_act with enabled=false: err=%v, want the config key named", err)
	}
	if _, err := fx.runner.browserEvaluate(ctx, fx.state, &BrowserEvaluateInput{Expression: "1+1"}); err == nil || !strings.Contains(err.Error(), "agents.defaults.browser.enabled") {
		t.Fatalf("browser_evaluate with enabled=false: err=%v, want the config key named", err)
	}
	if len(bridge.requests()) != 0 {
		t.Fatalf("a disabled tool still reached the extension: %+v", bridge.requests())
	}
}

// The three tools go through the same permission middleware every other tool
// does (plan 547's approval boundary). A read runs without a question, and the
// two page-changing tools reach their own gate — which is where the question is
// asked, with a payload that names the site.
func TestBrowserToolsThroughMiddleware(t *testing.T) {
	bridge := newFakeBrowserBridge()
	fx := newBrowserTestFixture(t, appcfg.BrowserConfig{}, bridge)
	ctx := browserTestContext()
	collector := &toolCollector{}
	if err := RegisterBrowserTools(collector, fx.state, fx.runner); err != nil {
		t.Fatalf("RegisterBrowserTools: %v", err)
	}
	run := func(name string, args string) error {
		t.Helper()
		tl := collector.byName(name)
		if tl == nil {
			t.Fatalf("tool %q is not registered", name)
		}
		wrapped := fx.runner.newToolPermissionMiddleware()(tl, func(callCtx context.Context, arguments string) (any, error) {
			return tl.Handle(callCtx, arguments)
		})
		_, err := wrapped(ctx, args)
		return err
	}

	if err := run("browser", `{"action":"snapshot"}`); err != nil {
		t.Fatalf("browser snapshot through the middleware: %v", err)
	}
	if *fx.hookCalls != 0 {
		t.Fatalf("the read-only browser tool was asked about: %d", *fx.hookCalls)
	}

	err := run("browser_act", `{"action":"navigate","url":"https://github.com/x"}`)
	var rae *tool.RequiresActionError
	if !errors.As(err, &rae) || rae.ActionKind != "browser_act" {
		t.Fatalf("browser_act through the middleware: err=%v, want its own browser_act question", err)
	}
	if *fx.hookCalls != 1 {
		t.Fatalf("hook calls = %d, want the tool's own gate to ask once", *fx.hookCalls)
	}

	err = run("browser_evaluate", `{"expression":"1+1"}`)
	rae = nil
	if !errors.As(err, &rae) || rae.ActionKind != "browser_evaluate" {
		t.Fatalf("browser_evaluate through the middleware: err=%v, want its own browser_evaluate question", err)
	}
	if *fx.hookCalls != 2 {
		t.Fatalf("hook calls = %d, want the evaluate gate to ask too", *fx.hookCalls)
	}
}

func TestIsolatedRunnerInheritsBrowserPort(t *testing.T) {
	bridge := newFakeBrowserBridge()
	owner := &Runner{Deps: &Deps{Home: t.TempDir(), WorkspaceRoot: t.TempDir()}}
	owner.Deps.Browser = bridge
	f := Factory{Home: owner.Home, WorkspaceRoot: owner.WorkspaceRoot, Owner: owner}
	child := f.NewIsolatedRunner("worker")
	if child.Deps == nil || child.Deps.Browser == nil {
		t.Fatal("a subagent runner inherited no browser port")
	}
	// A runner assembled without one keeps nil rather than a nil-interface call.
	plain := Factory{Home: t.TempDir(), WorkspaceRoot: t.TempDir(), Owner: &Runner{Deps: &Deps{}}}
	if got := plain.NewIsolatedRunner("worker").Deps.Browser; got != nil {
		t.Fatalf("a subagent inherited %v from an owner with no bridge", got)
	}
}
