// The browser tools: browser (read the page), browser_act (change it) and
// browser_evaluate (run page JavaScript). They drive the user's own Chrome
// through the Forebrain browser extension (plans 547/550) — the extension runs
// in the user's signed-in profile, so the model sees the pages a person would.
//
// They live in pkg/run for the same reason capture does (pkg/tool is at its
// production-file cap) and because browser_act's approval gate needs the
// Runner's permission rules, its action service and the configured browser
// settings — none of which pkg/tool may reach.
package run

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/browser"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// BrowserBridge is the part of *browser.Service the tools use, so tests can
// stand in for the extension. *browser.Service implements it.
type BrowserBridge interface {
	Status() browser.ServiceStatus
	Call(ctx context.Context, req browser.Request) (json.RawMessage, error)
}

// BrowserInput is the browser tool's input: one read of the page.
type BrowserInput struct {
	Action      string `json:"action" jsonschema:"enum=status,enum=tabs,enum=snapshot,enum=locate,enum=read_text,enum=screenshot,enum=wait_for,enum=console_logs,enum=network_log,enum=page_health" jsonschema_description:"What to read (see the tool description for each)."`
	TabID       *int   `json:"tab_id,omitempty" jsonschema:"description=Tab to read; omit for this conversation's active tab."`
	Query       string `json:"query,omitempty" jsonschema:"description=locate: element text, role, placeholder or name."`
	Find        string `json:"find,omitempty" jsonschema:"description=read_text: return snippets around this text instead of the whole page."`
	Selector    string `json:"selector,omitempty" jsonschema:"description=wait_for: CSS selector to appear (or vanish with gone)."`
	Text        string `json:"text,omitempty" jsonschema:"description=wait_for: text to appear."`
	URLContains string `json:"url_contains,omitempty" jsonschema:"description=wait_for: substring the URL must contain."`
	Gone        bool   `json:"gone,omitempty" jsonschema:"description=wait_for: wait for the selector/text to disappear."`
	TimeoutMs   int    `json:"timeout_ms,omitempty" jsonschema:"description=wait_for: how long to wait, default 15000."`
	MaxChars    int    `json:"max_chars,omitempty" jsonschema:"description=snapshot/read_text: cap on returned text, default 25000/30000."`
	MaxWidth    int    `json:"max_width,omitempty" jsonschema:"description=screenshot: downscale to this CSS width, default 1280."`
	FullPage    bool   `json:"full_page,omitempty" jsonschema:"description=screenshot: the whole scrollable page instead of the viewport."`
	Regex       string `json:"regex,omitempty" jsonschema:"description=console_logs: only messages matching this regular expression."`
	ErrorsOnly  bool   `json:"errors_only,omitempty" jsonschema:"description=console_logs: errors and exceptions only."`
	FailedOnly  bool   `json:"failed_only,omitempty" jsonschema:"description=network_log: failed and 4xx/5xx requests only."`
	URLFilter   string `json:"url_filter,omitempty" jsonschema:"description=network_log: only requests whose URL contains this."`
	Limit       int    `json:"limit,omitempty" jsonschema:"description=console_logs/network_log/locate: at most this many lines, default 50."`
	Profile     string `json:"profile,omitempty" jsonschema:"description=Which connected Chrome profile to use when several run the extension."`
}

// BrowserActField is one ref/value pair of a fill_form call.
type BrowserActField struct {
	Ref   string `json:"ref"`
	Value string `json:"value"`
}

// BrowserActInput is the browser_act tool's input: one page-changing action.
type BrowserActInput struct {
	Action     string            `json:"action" jsonschema:"enum=tab_open,enum=tab_activate,enum=tab_close,enum=tab_adopt,enum=navigate,enum=click,enum=hover,enum=type,enum=fill_form,enum=press_key,enum=scroll,enum=upload,enum=dialog,enum=handover,enum=done,enum=clear_site_data" jsonschema_description:"What to do (see the tool description for each)."`
	TabID      *int              `json:"tab_id,omitempty" jsonschema:"description=Tab to act on; omit for this conversation's active tab."`
	URL        string            `json:"url,omitempty" jsonschema:"description=tab_open/navigate: the URL; navigate also accepts back, forward, reload."`
	Title      string            `json:"title,omitempty" jsonschema:"description=tab_open: a short task title for the conversation's tab group."`
	Ref        string            `json:"ref,omitempty" jsonschema:"description=Element ref from a snapshot, e.g. e12."`
	X          *int              `json:"x,omitempty" jsonschema:"description=CSS pixel x from a screenshot (click/hover without ref)."`
	Y          *int              `json:"y,omitempty" jsonschema:"description=CSS pixel y from a screenshot (click/hover without ref)."`
	Button     string            `json:"button,omitempty" jsonschema:"description=click: left | right | middle. Default left."`
	Double     bool              `json:"double,omitempty" jsonschema:"description=click: double click."`
	Force      bool              `json:"force,omitempty" jsonschema:"description=click: DOM click even when covered. Default false."`
	Text       string            `json:"text,omitempty" jsonschema:"description=type: the text to type."`
	Clear      bool              `json:"clear,omitempty" jsonschema:"description=type: select-all and delete first."`
	Submit     bool              `json:"submit,omitempty" jsonschema:"description=type: press Enter after typing."`
	Fields     []BrowserActField `json:"fields,omitempty" jsonschema:"description=fill_form: refs and values; each value is verified after typing."`
	Keys       string            `json:"keys,omitempty" jsonschema:"description=press_key: space-separated keys or combos, e.g. cmd+a Backspace, Tab Tab Enter."`
	Direction  string            `json:"direction,omitempty" jsonschema:"description=scroll: up | down | left | right. Default down."`
	Amount     int               `json:"amount,omitempty" jsonschema:"description=scroll: steps of 100px, default 5; or scroll centers the ref element."`
	Paths      []string          `json:"paths,omitempty" jsonschema:"description=upload: absolute file paths on this machine to attach to the ref file input."`
	Accept     *bool             `json:"accept,omitempty" jsonschema:"description=dialog: accept (default true) or dismiss the open JS confirm/prompt."`
	DialogText string            `json:"dialog_text,omitempty" jsonschema:"description=dialog: text for a prompt."`
	Kind       string            `json:"kind,omitempty" jsonschema:"description=handover: login | register | captcha | verify | other."`
	Reason     string            `json:"reason,omitempty" jsonschema:"description=handover: what the user has to do, e.g. which site to sign in to."`
	WaitSec    int               `json:"wait_sec,omitempty" jsonschema:"description=handover: wait up to this many seconds for the user (max 170); 0 = return at once."`
	Keep       bool              `json:"keep,omitempty" jsonschema:"description=done: keep the tab group for the user instead of closing it."`
	Domain     string            `json:"domain,omitempty" jsonschema:"description=clear_site_data: the site to log out, e.g. example.com."`
	Profile    string            `json:"profile,omitempty" jsonschema:"description=Which connected Chrome profile to use when several run the extension."`
}

// BrowserEvaluateInput is the browser_evaluate tool's input: one JavaScript
// expression evaluated in the page.
type BrowserEvaluateInput struct {
	TabID      *int   `json:"tab_id,omitempty" jsonschema:"description=Tab to evaluate in; omit for this conversation's active tab."`
	Expression string `json:"expression" jsonschema:"description=A JavaScript expression evaluated in the page; keep it side-effect free when you plan to page through the result."`
	Offset     int    `json:"offset,omitempty" jsonschema:"description=Character offset to continue a truncated result."`
	MaxChars   int    `json:"max_chars,omitempty" jsonschema:"description=Cap on the returned text, default 20000 (max 60000)."`
	Profile    string `json:"profile,omitempty" jsonschema:"description=Which connected Chrome profile to use when several run the extension."`
}

// The three tools' provider-facing descriptions. They are a contract with the
// prompt prefix (golden-tested): the model reads them verbatim.
const BrowserToolDescription = "Read the browser through the Forebrain browser extension: the user's own Chrome with their logins. `action` picks one: `status` (is the extension connected), `tabs` (open tabs), `snapshot` (the page's interactive elements as `[eN] role \"name\"` lines — the refs that click, type and fill address; refs expire when the page navigates, so snapshot again), `locate` (elements by text, role or placeholder), `read_text` (the visible page text, or snippets around `find`), `screenshot` (the pixels, for layout-dependent steps; comes back like capture), `wait_for` (text, a selector or a URL change), `console_logs`, `network_log`, `page_health` (for debugging a site). Read-only, never asks for approval. Not connected: run `forebrain browser install`, load the extension in chrome://extensions, retry. Loop: snapshot → act (browser_act) → snapshot; call `done` in browser_act when the browser part is over."

const BrowserActToolDescription = "Act in the user's browser through the Forebrain browser extension: `tab_open` (in this conversation's tab group), `navigate` (a URL, or back / forward / reload), `click` (by `ref` from a snapshot, or `x`,`y` CSS pixels from a screenshot), `hover`, `type` (into a field; `clear`, `submit`), `fill_form` (several fields, each value verified after typing), `press_key` (\"cmd+a Backspace\", \"Enter\"), `scroll`, `upload` (files from this machine), `dialog` (answer an open JS confirm/prompt), `handover` (bring the tab to the front for the user — logins, captchas, payments — and optionally wait), `done` (close the conversation's tab group, or `keep` it), `clear_site_data`, `tab_activate` / `tab_close` / `tab_adopt`. Works in the user's signed-in sessions: page-changing actions ask for approval once per site (remember domain:<host> to stop being asked for that site). Never type passwords or verification codes: call `handover` and tell the user. A NEEDS_HUMAN notice in a result means stop automating that step."

const BrowserEvaluateToolDescription = "Run a JavaScript expression in the page — the user's signed-in session — through the browser extension, and return the result as text (JSON for objects, truncated at max_chars; continue with offset). Asks for approval every time: the expression can read anything the page can, cookies and session data included. Prefer browser snapshot / read_text when they already answer the question."

// browserActionTimeouts is how long the extension gets for each action: a
// handover waits for a person, a navigation for a page, a screenshot for the
// compositor, and everything else the default 15s.
const (
	browserDefaultTimeoutMs = 15000
	browserNavTimeoutMs     = 45000
	browserCaptureTimeoutMs = 20000
)

// browserSessionTitles remembers, per conversation, the title its tab group
// was opened under. It is package-level because a subagent's tab_open and the
// primary agent's requests name the same group: the title a subagent set has
// to reach the primary agent's requests too.
var browserSessionTitles sync.Map

func browserSessionTitle(sessionID string) string {
	if v, ok := browserSessionTitles.Load(strings.TrimSpace(sessionID)); ok {
		title, _ := v.(string)
		return title
	}
	return ""
}

func browserRememberSessionTitle(sessionID, title string) {
	sessionID = strings.TrimSpace(sessionID)
	title = strings.TrimSpace(title)
	if sessionID == "" || title == "" {
		return
	}
	browserSessionTitles.Store(sessionID, title)
}

func browserForgetSessionTitle(sessionID string) {
	browserSessionTitles.Delete(strings.TrimSpace(sessionID))
}

// RegisterBrowserTools registers the three browser tools. They are registered
// unconditionally: a tool array whose shape depends on whether an extension is
// connected would re-bill every cached prefix each time one connects.
func RegisterBrowserTools(a tool.ToolAdder, st *tool.State, r *Runner) error {
	if a == nil || st == nil || r == nil {
		return nil
	}
	readTool, err := llm.NewTool("browser", BrowserToolDescription, func(ctx context.Context, in *BrowserInput) ([]llm.ContentPart, error) {
		if err := st.GuardTool(ctx, "browser"); err != nil {
			return nil, err
		}
		if in == nil {
			return nil, fmt.Errorf("input required")
		}
		return r.browserRead(ctx, st, in)
	})
	if err != nil {
		return err
	}
	actTool, err := llm.NewTool("browser_act", BrowserActToolDescription, func(ctx context.Context, in *BrowserActInput) ([]llm.ContentPart, error) {
		if err := st.GuardTool(ctx, "browser_act"); err != nil {
			return nil, err
		}
		if in == nil {
			return nil, fmt.Errorf("input required")
		}
		return r.browserAct(ctx, st, in)
	})
	if err != nil {
		return err
	}
	evalTool, err := llm.NewTool("browser_evaluate", BrowserEvaluateToolDescription, func(ctx context.Context, in *BrowserEvaluateInput) ([]llm.ContentPart, error) {
		if err := st.GuardTool(ctx, "browser_evaluate"); err != nil {
			return nil, err
		}
		if in == nil {
			return nil, fmt.Errorf("input required")
		}
		return r.browserEvaluate(ctx, st, in)
	})
	if err != nil {
		return err
	}
	for _, item := range []struct {
		tool *llm.Tool
		meta event.ToolMeta
	}{
		{readTool, event.ToolMeta{
			Name: "browser", Description: BrowserToolDescription, Category: "session",
			ReadOnly: true, ConcurrencySafe: true, InterruptBehavior: "interrupt",
		}},
		{actTool, event.ToolMeta{
			Name: "browser_act", Description: BrowserActToolDescription, Category: "session",
			Destructive: true, InterruptBehavior: "interrupt",
		}},
		{evalTool, event.ToolMeta{
			Name: "browser_evaluate", Description: BrowserEvaluateToolDescription, Category: "session",
			Destructive: true, InterruptBehavior: "interrupt",
		}},
	} {
		if err := st.Register(a, item.tool); err != nil {
			return err
		}
		if schema, err := json.Marshal(item.tool.InputSchema()); err == nil {
			item.meta.InputSchema = schema
		}
		st.RegisterToolMeta(item.meta)
	}
	return nil
}

// browserConfig is the configured browser settings, safe on a Runner with no
// configuration: a zero BrowserConfig reads as on, ask, evaluate allowed.
func browserConfig(r *Runner) appcfg.BrowserConfig {
	if r == nil || r.Deps == nil {
		return appcfg.BrowserConfig{}
	}
	cfg := r.Config()
	if cfg == nil {
		return appcfg.BrowserConfig{}
	}
	return cfg.Agents.Defaults.Browser
}

// browserBridge is this Runner's bridge to the extension, or nil when the
// process started none.
func (r *Runner) browserBridge() BrowserBridge {
	if r == nil || r.Deps == nil || r.Deps.Browser == nil {
		return nil
	}
	return r.Deps.Browser
}

// browserToolsRefusal is the one guard every browser tool passes first: the
// unit switch, then a bridge with at least one extension connected.
func (r *Runner) browserToolsRefusal() (BrowserBridge, error) {
	cfg := browserConfig(r)
	if !cfg.EnabledOrDefault() {
		return nil, fmt.Errorf("browser tools are disabled by agents.defaults.browser.enabled")
	}
	bridge := r.browserBridge()
	if bridge == nil || len(bridge.Status().Connections) == 0 {
		return nil, errors.New(browser.NotConnectedMessage(""))
	}
	return bridge, nil
}

// browserCall sends one request to the extension through the bridge and turns
// its errors into the text the model reads.
func (r *Runner) browserCall(ctx context.Context, bridge BrowserBridge, session, toolName string, args map[string]any, timeoutMs int, profile string) (json.RawMessage, error) {
	if bridge == nil {
		return nil, errors.New(browser.NotConnectedMessage(""))
	}
	if strings.TrimSpace(profile) == "" {
		profile = browserConfig(r).Profile
	}
	rawArgs, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	req := browser.Request{
		Type:         "request",
		Session:      strings.TrimSpace(session),
		SessionTitle: browserSessionTitle(session),
		Tool:         toolName,
		Args:         rawArgs,
		TimeoutMs:    timeoutMs,
		Profile:      strings.TrimSpace(profile),
	}
	result, err := bridge.Call(ctx, req)
	if err != nil {
		return nil, browserToolError(err)
	}
	return result, nil
}

// browserToolError renders a bridge failure the way the model should read it:
// the protocol's own code first, then the message, then the hint.
func browserToolError(err error) error {
	if err == nil {
		return nil
	}
	var browserErr *browser.Error
	if errors.As(err, &browserErr) {
		text := browserErr.Code + ": " + browserErr.Message
		if hint := strings.TrimSpace(browserErr.Hint); hint != "" {
			text += " (" + hint + ")"
		}
		return errors.New(text)
	}
	return err
}

// browserTimeoutMs is how long the extension gets for one read action.
func browserTimeoutMs(action string, waitForMs int) int {
	switch action {
	case "wait_for":
		if waitForMs <= 0 {
			waitForMs = browserDefaultTimeoutMs
		}
		return waitForMs + 5000
	case "screenshot":
		return browserCaptureTimeoutMs
	default:
		return browserDefaultTimeoutMs
	}
}

// browserActTimeoutMs is how long the extension gets for one action:
// navigation waits for a page, handover waits for a person (up to the
// protocol's 180s ceiling), the rest take the default.
func browserActTimeoutMs(action string, waitSec int) int {
	switch action {
	case "tab_open", "navigate":
		return browserNavTimeoutMs
	case "handover":
		if waitSec <= 0 {
			return browserDefaultTimeoutMs
		}
		ms := waitSec*1000 + 5000
		if ms > browser.MaxTimeoutMs {
			return browser.MaxTimeoutMs
		}
		return ms
	case "screenshot", "upload":
		return browserCaptureTimeoutMs
	default:
		return browserDefaultTimeoutMs
	}
}

// browserRead runs one read action of the browser tool. None of them changes
// the page, so none of them asks.
func (r *Runner) browserRead(ctx context.Context, st *tool.State, in *BrowserInput) ([]llm.ContentPart, error) {
	action := strings.ToLower(strings.TrimSpace(in.Action))
	switch action {
	case "status", "tabs", "snapshot", "locate", "read_text", "screenshot", "wait_for", "console_logs", "network_log", "page_health":
	case "":
		return nil, fmt.Errorf("action is required: status, tabs, snapshot, locate, read_text, screenshot, wait_for, console_logs, network_log or page_health")
	default:
		return nil, fmt.Errorf("action %q is not a read action: use status, tabs, snapshot, locate, read_text, screenshot, wait_for, console_logs, network_log or page_health (page-changing actions are browser_act)", in.Action)
	}
	bridge, err := r.browserToolsRefusal()
	if err != nil {
		return nil, err
	}
	if action == "status" {
		return r.browserStatus(st, bridge), nil
	}
	args := map[string]any{}
	setBrowserTabID(args, in.TabID)
	switch action {
	case "snapshot":
		setBrowserInt(args, "maxChars", in.MaxChars)
	case "locate":
		setBrowserString(args, "query", in.Query)
		setBrowserInt(args, "limit", in.Limit)
	case "read_text":
		setBrowserString(args, "find", in.Find)
		setBrowserInt(args, "maxChars", in.MaxChars)
	case "screenshot":
		setBrowserInt(args, "maxWidth", in.MaxWidth)
		if in.FullPage {
			args["fullPage"] = true
		}
	case "wait_for":
		setBrowserString(args, "selector", in.Selector)
		setBrowserString(args, "text", in.Text)
		setBrowserString(args, "urlContains", in.URLContains)
		if in.Gone {
			args["gone"] = true
		}
		waitMs := in.TimeoutMs
		if waitMs <= 0 {
			waitMs = browserDefaultTimeoutMs
		}
		args["timeoutMs"] = waitMs
	case "console_logs":
		setBrowserString(args, "regex", in.Regex)
		if in.ErrorsOnly {
			args["errorsOnly"] = true
		}
		setBrowserInt(args, "limit", in.Limit)
	case "network_log":
		if in.FailedOnly {
			args["failedOnly"] = true
		}
		setBrowserString(args, "urlContains", in.URLFilter)
		setBrowserInt(args, "limit", in.Limit)
	}
	sessionID := tool.ConversationSessionIDFromContext(ctx)
	raw, err := r.browserCall(ctx, bridge, sessionID, action, args, browserTimeoutMs(action, in.TimeoutMs), in.Profile)
	if err != nil {
		return nil, err
	}
	return r.browserResult(ctx, st, raw)
}

// browserStatus answers the `status` action from the service itself: it is the
// question "is the extension connected", which is answered here, not by asking
// the extension whether it is there.
func (r *Runner) browserStatus(st *tool.State, bridge BrowserBridge) []llm.ContentPart {
	status := bridge.Status()
	var b strings.Builder
	fmt.Fprintf(&b, "forebrain browser bridge: listening=%t", status.Listening)
	if status.Endpoint != "" {
		fmt.Fprintf(&b, ", endpoint=%s", status.Endpoint)
	}
	fmt.Fprintf(&b, ", connections=%d", len(status.Connections))
	for _, conn := range status.Connections {
		fmt.Fprintf(&b, "\n- profile=%s extension=%s chrome=%s connected since %s",
			orDefault(conn.Profile, "default"), orDefault(conn.Version, "?"), orDefault(conn.Chrome, "?"), conn.Since.Format(time.RFC3339))
	}
	browser := browserConfig(r)
	if strings.TrimSpace(browser.Profile) != "" {
		fmt.Fprintf(&b, "\nconfigured profile: %s", browser.Profile)
	}
	fmt.Fprintf(&b, "\nbrowser_act approval: %s, browser_evaluate: %s", browser.ApprovalOrDefault(), evaluateState(browser))
	return []llm.ContentPart{llm.Text(b.String())}
}

func evaluateState(cfg appcfg.BrowserConfig) string {
	if cfg.AllowEvaluateOrDefault() {
		return "enabled (asks every time)"
	}
	return "disabled by agents.defaults.browser.allow_evaluate"
}

func orDefault(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

// browserAct runs one page-changing action, asking for approval when the site
// is not already allowed.
func (r *Runner) browserAct(ctx context.Context, st *tool.State, in *BrowserActInput) ([]llm.ContentPart, error) {
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if !browserActActions[action] {
		return nil, fmt.Errorf("action %q is not one of tab_open, tab_activate, tab_close, tab_adopt, navigate, click, hover, type, fill_form, press_key, scroll, upload, dialog, handover, done, clear_site_data", in.Action)
	}
	bridge, err := r.browserToolsRefusal()
	if err != nil {
		return nil, err
	}
	args, err := browserActArgs(action, in)
	if err != nil {
		return nil, err
	}
	cfg := browserConfig(r)
	sessionID := tool.ConversationSessionIDFromContext(ctx)
	if browserActAskable(action, in) {
		targetURL, host, err := r.browserActTarget(ctx, bridge, sessionID, action, in)
		if err != nil {
			return nil, err
		}
		if host != "" {
			if err := browserRefuseBlockedHost(cfg, action, targetURL, host); err != nil {
				return nil, err
			}
			payload := map[string]any{
				"action":       action,
				"url":          targetURL,
				"summary":      browserActSummary(action, in),
				"rule_content": "domain:" + host,
			}
			if in.TabID != nil {
				payload["tab_id"] = *in.TabID
			}
			if err := r.browserGate(ctx, st, sessionID, "browser_act", cfg, payload, host); err != nil {
				return nil, err
			}
			args["approvedHost"] = host
		}
	}
	raw, err := r.browserCall(ctx, bridge, sessionID, action, args, browserActTimeoutMs(action, in.WaitSec), in.Profile)
	if err != nil {
		return nil, err
	}
	switch action {
	case "tab_open":
		browserRememberSessionTitle(sessionID, in.Title)
	case "done":
		browserForgetSessionTitle(sessionID)
	}
	return r.browserResult(ctx, st, raw)
}

// browserActActions is the closed set of browser_act actions.
var browserActActions = map[string]bool{
	"tab_open": true, "tab_activate": true, "tab_close": true, "tab_adopt": true,
	"navigate": true, "click": true, "hover": true, "type": true, "fill_form": true,
	"press_key": true, "scroll": true, "upload": true, "dialog": true,
	"handover": true, "done": true, "clear_site_data": true,
}

// browserActAskable reports the actions that ask for approval before they
// reach the page (plan 547): the ones that change a site. Activating, closing,
// adopting a tab, handing the browser back to the user and closing the group
// stay inside the browser's own furniture and never ask; opening a tab with no
// URL is the same.
func browserActAskable(action string, in *BrowserActInput) bool {
	switch action {
	case "tab_open":
		return strings.TrimSpace(in.URL) != ""
	case "tab_activate", "tab_close", "handover", "done":
		return false
	default:
		return browserActActions[action]
	}
}

// browserActTarget resolves the URL and host an action is about. Navigation
// and a new tab name their own URL; clear_site_data names a site; everything
// else acts on the conversation's tab, whose URL only the extension knows.
func (r *Runner) browserActTarget(ctx context.Context, bridge BrowserBridge, sessionID, action string, in *BrowserActInput) (string, string, error) {
	url := ""
	switch action {
	case "tab_open":
		url = strings.TrimSpace(in.URL)
	case "navigate":
		if !browserNavKeyword(in.URL) {
			url = strings.TrimSpace(in.URL)
		}
	case "clear_site_data":
		url = "https://" + strings.TrimSpace(in.Domain)
	}
	if url != "" {
		return url, browserHostOfURL(url), nil
	}
	info, err := r.browserTabInfo(ctx, bridge, sessionID, in.TabID, in.Profile)
	if err != nil {
		return "", "", err
	}
	return info.URL, info.Host, nil
}

// browserNavKeyword reports the three navigation words that are not URLs.
func browserNavKeyword(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "back", "forward", "reload":
		return true
	default:
		return false
	}
}

// browserTabLocation is where the conversation's tab is, as tab_info reports
// it.
type browserTabLocation struct {
	URL  string
	Host string
}

// browserTabInfo asks the extension where the tab is: the gate needs the real
// URL before it can decide what the user is being asked about, and the
// remembered domain rule is the host of that URL.
func (r *Runner) browserTabInfo(ctx context.Context, bridge BrowserBridge, sessionID string, tabID *int, profile string) (browserTabLocation, error) {
	args := map[string]any{}
	setBrowserTabID(args, tabID)
	raw, err := r.browserCall(ctx, bridge, sessionID, "tab_info", args, browserDefaultTimeoutMs, profile)
	if err != nil {
		return browserTabLocation{}, err
	}
	var info struct {
		URL  string `json:"url"`
		Host string `json:"host"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &info); err != nil {
			return browserTabLocation{}, fmt.Errorf("browser: tab_info answered something other than JSON: %w", err)
		}
	}
	url := strings.TrimSpace(info.URL)
	host := strings.ToLower(strings.TrimSpace(info.Host))
	if host == "" {
		host = browserHostOfURL(url)
	}
	return browserTabLocation{URL: url, Host: host}, nil
}

// browserEvaluate runs one JavaScript expression in the page. It asks every
// time: the expression can read anything the page can, cookies and session data
// included.
func (r *Runner) browserEvaluate(ctx context.Context, st *tool.State, in *BrowserEvaluateInput) ([]llm.ContentPart, error) {
	cfg := browserConfig(r)
	if !cfg.AllowEvaluateOrDefault() {
		return nil, fmt.Errorf("browser_evaluate is disabled by agents.defaults.browser.allow_evaluate")
	}
	expression := strings.TrimSpace(in.Expression)
	if expression == "" {
		return nil, fmt.Errorf("expression is required")
	}
	bridge, err := r.browserToolsRefusal()
	if err != nil {
		return nil, err
	}
	sessionID := tool.ConversationSessionIDFromContext(ctx)
	info, err := r.browserTabInfo(ctx, bridge, sessionID, in.TabID, in.Profile)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		"expression": expression,
		"url":        info.URL,
		"summary":    "evaluate " + truncateText(expression, 40),
	}
	if in.TabID != nil {
		payload["tab_id"] = *in.TabID
	}
	if info.Host != "" {
		if err := browserRefuseBlockedHost(cfg, "browser_evaluate", info.URL, info.Host); err != nil {
			return nil, err
		}
	}
	if err := r.browserGate(ctx, st, sessionID, "browser_evaluate", cfg, payload, info.Host); err != nil {
		return nil, err
	}
	args := map[string]any{"expression": expression}
	if in.Offset > 0 {
		args["offset"] = in.Offset
	}
	if in.MaxChars > 0 {
		args["maxChars"] = in.MaxChars
	}
	if info.Host != "" {
		args["approvedHost"] = info.Host
	}
	raw, err := r.browserCall(ctx, bridge, sessionID, "evaluate", args, browserCaptureTimeoutMs, in.Profile)
	if err != nil {
		return nil, err
	}
	return r.browserResult(ctx, st, raw)
}

// browserGate is the browser tools' own approval question (plan 547). The
// middleware judges the operator's rules for these tools and never asks: only
// here is the URL the call is really about known (it takes a tab_info round
// trip for everything but a navigation), which is what makes the remembered
// "don't ask again for <host>" a domain rule that matches.
//
// Rules written against browser_act's URL are judged here again for that
// resolved URL — a deny refuses, an allow runs unasked. A call replaying an
// approved action verifies that approval still describes this call before it
// runs. Everything else asks, except browser_act under
// agents.defaults.browser.approval: never.
func (r *Runner) browserGate(ctx context.Context, st *tool.State, sessionID, kind string, cfg appcfg.BrowserConfig, payload map[string]any, host string) error {
	decision := r.evaluateToolPermission(sessionID, kind, payload)
	if decision.Behavior == safety.BehaviorDeny {
		return formatPermissionDenyError(decision, kind, payload)
	}
	if id := tool.ApprovedActionIDFromContext(ctx); id != "" {
		approvedHost, err := r.browserApprovedHost(ctx, id, kind)
		if err != nil {
			return err
		}
		if approvedHost != host {
			return fmt.Errorf("%s: the page is on %s but the approval was for %s; call browser snapshot again and retry so the new site is approved", browser.ErrHostChanged, host, approvedHost)
		}
		return nil
	}
	if decision.Behavior == safety.BehaviorAllow {
		return nil
	}
	if kind == "browser_act" && cfg.ApprovalOrDefault() == appcfg.BrowserApprovalNever {
		return nil
	}
	if kind == "browser_act" && tool.PolicyApprovedFromContext(ctx) {
		return nil
	}
	hook := st.ActionHook()
	if hook == nil {
		return fmt.Errorf("%s: this call needs approval but no approval hook is wired", kind)
	}
	actionID, ok, err := hook(ctx, kind, payload)
	if err != nil {
		return err
	}
	if ok && strings.TrimSpace(actionID) != "" {
		tool.CaptureToolRequiresAction(ctx, actionID, kind, map[string]any{"requires_action": true})
		return &tool.RequiresActionError{ActionID: actionID, ActionKind: kind, ToolName: kind, ToolInput: payload}
	}
	return nil
}

// errBrowserApprovalStale is what a replayed call reports when its approval row
// no longer describes it: the model retries, and the retry asks again.
var errBrowserApprovalStale = errors.New("the approval no longer matches this call; ask again")

// browserApprovedHost reads the approval a replayed call is running under and
// returns the host the user approved. A row that is missing, not approved, not
// this kind of call, or carries no URL is a stale approval: the call must be
// asked again rather than run on an approval that was about something else.
func (r *Runner) browserApprovedHost(ctx context.Context, actionID, kind string) (string, error) {
	if r == nil || r.Actions == nil {
		return "", errBrowserApprovalStale
	}
	action, err := r.Actions.Get(ctx, actionID)
	if err != nil {
		if errors.Is(err, state.ErrActionNotFound) {
			return "", errBrowserApprovalStale
		}
		return "", err
	}
	if action == nil || action.Status != state.ActionApproved || !strings.EqualFold(strings.TrimSpace(action.Kind), kind) {
		return "", errBrowserApprovalStale
	}
	var payload map[string]any
	if json.Unmarshal([]byte(action.PayloadJSON), &payload) != nil {
		return "", errBrowserApprovalStale
	}
	url, _ := payload["url"].(string)
	host := browserHostOfURL(strings.TrimSpace(url))
	if host == "" {
		return "", errBrowserApprovalStale
	}
	return host, nil
}

// browserRefuseBlockedHost refuses a host the operator blocked before anything
// reaches the browser. The patterns are WebFetch's domain rules, so one matcher
// serves both.
func browserRefuseBlockedHost(cfg appcfg.BrowserConfig, action, url, host string) error {
	for _, pattern := range cfg.BlockedHosts {
		pattern = strings.ToLower(strings.TrimSpace(pattern))
		if pattern == "" {
			continue
		}
		if safety.WebFetchRuleMatches("domain:"+pattern, url) || strings.EqualFold(pattern, host) {
			return fmt.Errorf("%s: %s is blocked by agents.defaults.browser.blocked_hosts", action, host)
		}
	}
	return nil
}

// browserActArgs maps one browser_act call onto the extension's camelCase
// arguments (plan 547's table): the model's snake_case field names never reach
// the wire, where the extension would read nothing and silently act on the
// wrong tab.
func browserActArgs(action string, in *BrowserActInput) (map[string]any, error) {
	args := map[string]any{}
	setBrowserTabID(args, in.TabID)
	switch action {
	case "tab_open":
		if strings.TrimSpace(in.URL) == "" {
			return nil, fmt.Errorf("tab_open needs a url")
		}
		args["url"] = strings.TrimSpace(in.URL)
		setBrowserString(args, "title", in.Title)
	case "navigate":
		if strings.TrimSpace(in.URL) == "" {
			return nil, fmt.Errorf("navigate needs a url (or back, forward, reload)")
		}
		args["url"] = strings.TrimSpace(in.URL)
	case "click":
		setBrowserString(args, "ref", in.Ref)
		setBrowserIntPointer(args, "x", in.X)
		setBrowserIntPointer(args, "y", in.Y)
		setBrowserString(args, "button", in.Button)
		if in.Double {
			args["double"] = true
		}
		if in.Force {
			args["force"] = true
		}
		if strings.TrimSpace(in.Ref) == "" && (in.X == nil || in.Y == nil) {
			return nil, fmt.Errorf("click needs a ref from a snapshot, or both x and y")
		}
	case "hover":
		setBrowserString(args, "ref", in.Ref)
		setBrowserIntPointer(args, "x", in.X)
		setBrowserIntPointer(args, "y", in.Y)
		if strings.TrimSpace(in.Ref) == "" && (in.X == nil || in.Y == nil) {
			return nil, fmt.Errorf("hover needs a ref from a snapshot, or both x and y")
		}
	case "type":
		if strings.TrimSpace(in.Ref) == "" {
			return nil, fmt.Errorf("type needs the ref of the field to type into")
		}
		args["ref"] = strings.TrimSpace(in.Ref)
		args["text"] = in.Text
		if in.Clear {
			args["clear"] = true
		}
		if in.Submit {
			args["submit"] = true
		}
	case "fill_form":
		if len(in.Fields) == 0 {
			return nil, fmt.Errorf("fill_form needs at least one field")
		}
		fields := make([]map[string]any, 0, len(in.Fields))
		for _, field := range in.Fields {
			fields = append(fields, map[string]any{"ref": strings.TrimSpace(field.Ref), "value": field.Value})
		}
		args["fields"] = fields
	case "press_key":
		if strings.TrimSpace(in.Keys) == "" {
			return nil, fmt.Errorf("press_key needs keys, e.g. \"cmd+a Backspace\" or \"Enter\"")
		}
		args["keys"] = strings.TrimSpace(in.Keys)
	case "scroll":
		setBrowserString(args, "direction", in.Direction)
		setBrowserString(args, "ref", in.Ref)
		setBrowserInt(args, "amount", in.Amount)
	case "upload":
		if strings.TrimSpace(in.Ref) == "" || len(in.Paths) == 0 {
			return nil, fmt.Errorf("upload needs the ref of a file input and the paths to attach")
		}
		args["ref"] = strings.TrimSpace(in.Ref)
		args["paths"] = append([]string(nil), in.Paths...)
	case "dialog":
		if in.Accept != nil {
			args["accept"] = *in.Accept
		}
		setBrowserString(args, "text", in.DialogText)
	case "handover":
		setBrowserString(args, "kind", in.Kind)
		setBrowserString(args, "reason", in.Reason)
		setBrowserInt(args, "waitSec", in.WaitSec)
	case "done":
		if in.Keep {
			args["keep"] = true
		}
	case "clear_site_data":
		if strings.TrimSpace(in.Domain) == "" {
			return nil, fmt.Errorf("clear_site_data needs the domain to log out of, e.g. example.com")
		}
		args["domain"] = strings.TrimSpace(in.Domain)
	}
	return args, nil
}

// browserActSummary is the one line an approval card shows for a call: what is
// about to happen, in the terms the model's arguments use.
func browserActSummary(action string, in *BrowserActInput) string {
	switch action {
	case "tab_open", "navigate":
		return action + " " + truncateText(strings.TrimSpace(in.URL), 80)
	case "click", "hover":
		if ref := strings.TrimSpace(in.Ref); ref != "" {
			return action + " " + ref
		}
		return fmt.Sprintf("%s (%d, %d)", action, intOrZero(in.X), intOrZero(in.Y))
	case "type":
		return fmt.Sprintf("type into %s: %s", strings.TrimSpace(in.Ref), truncateText(in.Text, 40))
	case "fill_form":
		return fmt.Sprintf("fill %d fields", len(in.Fields))
	case "press_key":
		return "press " + truncateText(strings.TrimSpace(in.Keys), 60)
	case "scroll":
		return "scroll " + truncateText(strings.TrimSpace(in.Direction), 20)
	case "upload":
		return fmt.Sprintf("upload %d files into %s", len(in.Paths), strings.TrimSpace(in.Ref))
	case "dialog":
		return "answer the page's dialog"
	case "clear_site_data":
		return "clear site data for " + strings.TrimSpace(in.Domain)
	default:
		return action
	}
}

func intOrZero(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}

// browserResultPayload is what the extension answers: the text the model sees
// and, for a screenshot, the pixels.
type browserResultPayload struct {
	Text  string `json:"text"`
	Image *struct {
		Mime string `json:"mime"`
		Data string `json:"data"`
	} `json:"image,omitempty"`
}

// browserResult turns one extension answer into the model's content parts: the
// text, and for a screenshot the pixels — written under the state root's
// capture directory and handed over through the product's image budget, the
// same way capture does.
func (r *Runner) browserResult(ctx context.Context, st *tool.State, raw json.RawMessage) ([]llm.ContentPart, error) {
	var res browserResultPayload
	if len(raw) > 0 && strings.TrimSpace(string(raw)) != "" && strings.TrimSpace(string(raw)) != "null" {
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, fmt.Errorf("browser: the extension answered something other than the expected JSON: %w", err)
		}
	}
	text := res.Text
	if res.Image == nil || strings.TrimSpace(res.Image.Data) == "" {
		return []llm.ContentPart{llm.Text(text)}, nil
	}
	data, err := base64.StdEncoding.DecodeString(res.Image.Data)
	if err != nil {
		return nil, fmt.Errorf("browser: the screenshot's base64 data did not decode: %w", err)
	}
	if len(data) == 0 {
		return []llm.ContentPart{llm.Text(text)}, nil
	}
	mime := strings.TrimSpace(res.Image.Mime)
	if mime == "" {
		mime = "image/jpeg"
	}
	ext := ".jpeg"
	if strings.Contains(mime, "png") {
		ext = ".png"
	}
	dir := r.captureDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, fmt.Sprintf("browser-%d%s", time.Now().UnixNano(), ext))
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return nil, err
	}
	if refusal := st.ImageInputRefusal(ctx); refusal != "" {
		return nil, fmt.Errorf("the browser screenshot was written to %s but this session's model cannot receive it: %s", path, refusal)
	}
	part, readRes, err := llm.ImagePartWithin(path, mime, data, 0)
	if err != nil {
		return nil, err
	}
	tool.CaptureToolOutput(ctx, tool.ImageReadOutput(path, path, readRes))
	note := path
	if strings.TrimSpace(text) != "" {
		note += "\n" + text
	}
	return []llm.ContentPart{llm.Text(note), part}, nil
}

// browserHostOfURL is the host a remembered rule is written against: lower-case,
// no port, no scheme.
func browserHostOfURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	// A bare host ("example.com/x") has no scheme; url.Parse would read it as a
	// path. The extension always reports a full URL, but a model's navigate may
	// not.
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	idx := strings.Index(raw, "://")
	rest := raw[idx+3:]
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		rest = rest[:end]
	}
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		rest = rest[at+1:]
	}
	if colon := strings.Index(rest, ":"); colon >= 0 {
		rest = rest[:colon]
	}
	return strings.ToLower(strings.TrimSpace(rest))
}

func truncateText(value string, limit int) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if limit <= 0 || len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}

func setBrowserString(args map[string]any, key, value string) {
	if v := strings.TrimSpace(value); v != "" {
		args[key] = v
	}
}

func setBrowserInt(args map[string]any, key string, value int) {
	if value > 0 {
		args[key] = value
	}
}

func setBrowserIntPointer(args map[string]any, key string, value *int) {
	if value != nil {
		args[key] = *value
	}
}

func setBrowserTabID(args map[string]any, tabID *int) {
	setBrowserIntPointer(args, "tabId", tabID)
}
