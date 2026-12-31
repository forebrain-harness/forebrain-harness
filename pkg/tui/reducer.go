// The UI state reducer and viewport.
package tui

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	xansi "github.com/charmbracelet/x/ansi"
	"github.com/forebrain-harness/forebrain-harness/pkg/assembly"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/mattn/go-runewidth"
	"github.com/rivo/uniseg"
)

type FrameKind string

// intermediateToolName is the tool whose results (saved investigation notes)
// are exempt from line-based output truncation in the compact renderer.
const intermediateToolName = "intermediate_tool"

const (
	FrameAssistant     FrameKind = "assistant"
	FrameThinking      FrameKind = "thinking"
	FrameUser          FrameKind = "user"
	FrameTool          FrameKind = "tool"
	FrameSystem        FrameKind = "system"
	FrameError         FrameKind = "error"
	FramePlan          FrameKind = "plan"
	FrameStatus        FrameKind = "status"
	FrameMemoryCompact FrameKind = "memory_compact"
	// FrameMigration is the /migrate progress card: one block above the
	// composer that carries the compact-style percentage bar while the
	// import runs and becomes the finished report when it reports back.
	FrameMigration FrameKind = "migration"
	// FrameSkillInstall is the live card a background skill install owns: one
	// block that reports the phase while the package is fetched and becomes
	// the install's result when it finishes.
	FrameSkillInstall FrameKind = "skill_install"
	// FrameGoal is a /goal's own line in the transcript: the objective it
	// opened with, each continuation round, and how it ended.
	FrameGoal FrameKind = "goal"
	// FrameRaw carries already-styled, pre-wrapped lines rendered verbatim. Used
	// to seed status text such as the OAuth URL as retained viewport blocks so
	// it lives inside the alt-screen transcript instead of the hidden normal
	// buffer.
	FrameRaw    FrameKind = "raw"
	FrameFanout FrameKind = "fanout"
	// FrameBannerInfo is the startup banner card: Title carries the version
	// and Content the working directory. Its render branch lays the card out
	// for the current terminal width on every repaint, so a resize reflows
	// it; the directory is wrapped, never truncated.
	FrameBannerInfo FrameKind = "banner_info"
	// FrameDeliverables is a turn's "deliverables" group: one row per file the
	// turn presented, drawn once after the turn's last text and before its
	// "Worked for" line. It carries the rows themselves (Frame.Deliverables),
	// never prose.
	FrameDeliverables FrameKind = "deliverables"
)

type Frame struct {
	turn    *foregroundTurn // Exact retained submission identity, never serialized.
	Kind    FrameKind
	Title   string
	Content string
	// MaxDisplayLines caps the rendered visual lines for this frame. When the
	// content exceeds the cap, the final line is truncated with an ellipsis.
	// Zero leaves rendering unrestricted.
	MaxDisplayLines int
	// InsertBeforeLastTool is a tui-only layout hint for an approval
	// confirmation: the line lands above the parked tool block it answers,
	// not at the transcript tail. A gate whose call holds no card
	// (approvalGateHoldsNoCard) leaves it false, as do ordinary status
	// frames, so they keep producer order.
	InsertBeforeLastTool bool
	StepID               string
	RunID                string
	Final                bool
	// EventID is the stable identity of the run event this frame was built
	// from, when the event has one (an error event's derived id, for instance).
	// Empty for everything a surface invents locally, and for transcript rows,
	// which have no event. It is what lets a card painted live and the same card
	// painted again by a replay be recognized as one card — see
	// retainCardOnceLocked.
	EventID string
	// AgentID names the subagent this frame belongs to, and is empty for the
	// conversation's own frames. It is the routing key: a frame that names an
	// agent is retained in that agent's view, never in the conversation.
	AgentID string
	// SubagentLifecycleCard marks the one class of frame that names an agent
	// yet belongs to the conversation: its own account of something done with
	// that agent — a goal line opening the view of the check that decided it.
	// The subagent card itself needs no marker: it is a fanout frame, whose
	// owner is the dispatching agent and whose task rows carry the agents.
	// Everything else a subagent produces — including the confirmation of an
	// approval answered on its behalf — is retained in the subagent's own view.
	SubagentLifecycleCard bool
	// FanoutLineAgents maps each line of a fanout frame's Content to the roster
	// key of the subagent that line describes ("" when a line belongs to none).
	// A fanout block shows many subagents at once, so ownership cannot live on
	// the frame's single AgentID; this is what lets a click on one task row open
	// that task's subagent view.
	FanoutLineAgents []string
	// FanoutLineClocks aligns with the Content lines the same way
	// FanoutLineAgents does, and carries a task row's execution clock: the
	// running clock while the task runs (rendered from "now" at paint time),
	// the final elapsed once it ended. Only task title lines carry a clock.
	FanoutLineClocks []fanoutLineClock
	// FanoutQuery marks a fanout frame as a query card (subagent_status, wait,
	// close, list): a snapshot of the call that must settle when its turn or
	// its agent ends, unlike a dispatch card whose agents outlive the call.
	FanoutQuery bool
	// FanoutWaitDeadline is when a running subagent_wait call's own budget
	// runs out — the moment the call answers with its task still running. The
	// header counts down to it at paint time, the way a task row reads its
	// running clock from "now". Zero for every card that is not a wait still
	// in flight.
	FanoutWaitDeadline time.Time
	// FanoutCallError is the dispatch or query call's own failure text, drawn
	// as the first line under the card header: the one place it belongs,
	// instead of a copy on every task row.
	FanoutCallError string
	// FanoutCallStatus is how the card's own call ended — "failed", "canceled",
	// or "" while it is in flight or ended well — in the vocabulary a tool
	// frame's ToolMeta.Status uses, so the header takes the colour
	// toolHeaderColor gives a tool card in the same state. The header's words
	// already say it ("Failed to check 1 task"); this is what lets the renderer
	// paint them without reading its own text back. It is not FanoutCallError:
	// a dispatch whose agent failed says why on its task row and draws no call
	// error, and its head is a failed one all the same.
	FanoutCallStatus string
	Summary          string // Phase 1 redesign: pre-rendered one-line summary.
	ToolMeta         tool.ToolMeta
	// Facts is the call's versioned structured card facts (plan 521C), parsed
	// once when the frame was built from the raw document the step carried.
	// The head renders from the facts first and falls back to the legacy
	// derivation only for a card written without them; the body keeps reading
	// the stored display body the engine still writes. Nil for a card whose
	// facts were absent, malformed or of an unknown version.
	Facts *tool.CardFacts
	// FilePath is the file path extracted from tool input (e.g. read_file file_path).
	// Carried separately from ToolMeta.Input so the renderer always has a reliable
	// path for syntax highlighting even when ToolMeta.Input is nil or malformed.
	FilePath string
	// Duration is executor supplied for tool/fanout frames and reducer supplied
	// only for non-tool features such as finalized thinking blocks. A skill
	// install card carries the time the install has been running so far.
	Duration time.Duration
	// Progress is a running compaction's percentage, 0 to 99.
	Progress int
	// StreamingOutput marks Content as accumulated live shell stdout/stderr.
	StreamingOutput bool
	// RetainAsHistory keeps a completed attempt immutable when the logical tool
	// call continues with an approval-gated retry using the same StepID.
	RetainAsHistory bool
	// MarkdownBody draws Content as Markdown, through the same renderer an
	// assistant answer uses, instead of wrapping it as text. It is set only on
	// a peer message's card and its delivery note — text another session
	// authored — never on the other system cards, whose "*" and "_" are part of
	// what they say (plan 246 §3.3).
	MarkdownBody bool
	// Marker replaces the one glyph the frame's kind draws in front of its
	// title; empty leaves that kind's own mark. It says what a card is, never
	// what state it is in — state stays the spinner, the ✗ and the ○.
	Marker string
	// Deliverables is the delivered files a FrameDeliverables group lists, in
	// the order they were presented. The rows are the frame's whole content:
	// each one renders as its own line, and the block folds by rows, not by
	// rendered lines (a long title wraps).
	Deliverables []tool.Deliverable
	// TurnDiffs is the turn's own file changes, as its tool bodies reported
	// them; it rides the FrameDeliverables frame so a row can end in its net
	// +N -N. Read-only facts for the group's rows, never drawn on their own.
	TurnDiffs []event.TurnDiffFile
	// Anchor marks a FrameUser frame as a session anchor — a message the
	// person themselves sent (a submitted prompt, a steer, a queued follow-up
	// or a "!" shell line). Peer messages, subagent prompts and every other
	// frame leave it false. The rail, the list panel and Alt+↑/↓ read it
	// (plan 549).
	Anchor bool
}

// TransportRetryStatus is the network retry an agent is waiting on, read by
// the Working line. The zero value means none.
type TransportRetryStatus struct {
	Retry    int
	Total    int
	Deadline time.Time
	// Status is the HTTP status of the failure, 0 for transport errors; it
	// picks the line's generic reason (API error vs Network error).
	Status int
}

// Active reports whether a retry is pending.
func (s TransportRetryStatus) Active() bool { return s.Total > 0 }

// Counters captures the running tally for the active session.
type Counters struct {
	Tools        int
	InputTokens  int
	OutputTokens int
	Files        int
	Agents       int
	Duration     time.Duration
	PlanDone     int
	PlanTotal    int
	// GoalRound is the round a running /goal is in, 0 when none is running.
	GoalRound int
	// GoalEvaluating is set while the goal's check reads the workspace.
	GoalEvaluating bool
	// FirstToken is how long the run waited for the model's first output, 0
	// while it has not arrived and for a run that never measured one. Read by
	// the live "Working" line and, once the run ends, the "Worked for" line.
	FirstToken time.Duration
	// Retry is the pending network retry of the agent this snapshot belongs
	// to; only live snapshots fill it.
	Retry TransportRetryStatus
}

type EventResult struct {
	Frames                []Frame
	WorkedStatus          string
	SwitchSessionID       string
	RequestPicker         *turn.Picker
	RequestSessionSelect  bool
	RequestPermissionMgmt bool
	RequestSkillSelect    bool
	QuitRequested         bool
	ComposerTokenStats    *ComposerTokenStats
	// ComposerTokenStatsAgent names the view the budget belongs to ("" for the
	// conversation's own, a roster key for a subagent's). The caller routes
	// the stats to that view's footer.
	ComposerTokenStatsAgent string
	// SessionOutputRate is the output rate in tok/s the message carried from
	// the engine; nil when the message carried none.
	SessionOutputRate *float64
	// SessionOutputRateAgent names the view the rate belongs to ("" for the
	// main agent's own conversation, a roster key for a subagent's), the way
	// ComposerTokenStatsAgent routes a budget to its view.
	SessionOutputRateAgent string
}

// composerTokenStatsFromBudget is the footer's reading of a budget: how much
// of the auto-compact budget is left, of which window.
func composerTokenStatsFromBudget(m TokenBudgetUpdatedMsg) ComposerTokenStats {
	return ComposerTokenStats{
		Active:        m.TokenUsage > 0 || m.ContextWindow > 0,
		PercentLeft:   m.PercentLeft,
		ContextWindow: m.ContextWindow,
	}
}

func compactionStepID(compactionID string) string {
	return "compact-" + strings.TrimSpace(compactionID)
}

// runningCompactionFrame is a running compaction's card: its phase and the
// size of the history being compacted, and how far it has come.
func (r *Reducer) runningCompactionFrame(compactionID string, card *compactionCard) Frame {
	detail := []string{compactPhaseLabel(card.phase)}
	if card.tokensBefore > 0 {
		detail = append(detail, assembly.FormatTokenCount(card.tokensBefore)+" tokens")
	}
	return Frame{
		Kind:     FrameMemoryCompact,
		StepID:   compactionStepID(compactionID),
		AgentID:  card.agentID,
		RunID:    r.activeRunID,
		Title:    compactTitleRunning,
		Summary:  strings.Join(detail, " "),
		Progress: max(card.percent, 0),
	}
}

func compactPhaseLabel(phase string) string {
	switch phase {
	case event.CompactPhaseReading:
		return "reading history"
	case event.CompactPhaseSummarizing:
		return "summarizing"
	case event.CompactPhaseSaving:
		return "saving checkpoint"
	default:
		return "starting"
	}
}

// agentBuffer holds the per-agent streaming state for buffering
// assistant/reasoning deltas and deduplicating tool running/completed frames.
type agentBuffer struct {
	agentID            string
	assistant          strings.Builder
	reasoning          strings.Builder
	reasoningStartedAt time.Time
	runningStepIDs     map[string]bool
	sawAssistant       bool
}

// maxFanoutRecentTools caps the per-task ring buffer of recent tool labels
// shown in the fanout third layer.
const maxFanoutRecentTools = 1

// fanoutToolEntry is one recent tool invocation for a fanout task
// live third-layer display.
type fanoutToolEntry struct {
	StepID string
	Label  string
}

// fanoutLineClock is one task row's execution clock, aligned with the fanout
// content lines. Start is when the execution bound to the row began (its
// subagent_spawned), End when it stopped (its subagent_ended). A zero End with
// a non-zero Start is a clock still running; both zero is a row that never
// started (waiting or skipped) and shows no time at all.
type fanoutLineClock struct {
	Start time.Time
	End   time.Time
}

// FanoutTaskState is one task of a subagent card: a dispatched execution, the
// execution a query looked at, or the single task of a plan review. Dispatch
// tasks bind to their agent through the lifecycle events; query tasks carry
// the snapshot the call's facts reported.
type FanoutTaskState struct {
	Title        string // display title (SubagentTaskTitle's answer, one line by construction)
	SubagentType string // e.g. "explore"; "fork" when the dispatch named none
	AgentID      string // roster key of the execution this row follows, "" while unbound
	Status       string // "waiting" | "running" | "done" | "failed" | "cancelled" | "interrupted" | "skipped" | ""
	Error        string // error or skip reason, shown below the task title
	ExecutionID  string // the execution this row's clock follows
	StartedAt    time.Time
	EndedAt      time.Time
	// TimedOut and StopRequested are a query row's phrases: the wait ended
	// while the task was still running, and the close asked it to stop.
	TimedOut      bool
	StopRequested bool
	// Paused is a running task the user interrupted from its view: it waits
	// for their next message, so its row says so instead of naming the last
	// call it made.
	Paused      bool
	ToolTotal   int               // total subagent tool calls (deduped by StepID)
	RecentTools []fanoutToolEntry // recent tool labels (ring buffer, cap maxFanoutRecentTools)
	// toolSteps is every call ToolTotal counted, so a call already pushed out
	// of RecentTools is not counted — or shown as the latest — a second time.
	toolSteps map[string]struct{}
}

// fanoutState is one subagent card: the subagent_* call (or the review
// request, or an execution dispatched with no call at all) and the tasks it is
// about. The names stay "fanout" — the card kind is FrameFanout — but every
// subagent_* tool draws through here.
type fanoutState struct {
	StepID string
	// Verb is what the call does to its tasks: "run" (subagent_run,
	// subagent_fanout and dispatches with no call), "send", "continue",
	// "status", "wait", "close", "list", or "review" (the plan review card).
	Verb string
	// Query marks the snapshot verbs (status/wait/close/list): their card is
	// the call's answer and settles when the call, its turn or its agent ends,
	// unlike a dispatch card whose agents outlive the call.
	Query   bool
	Tasks   []FanoutTaskState
	Running bool
	// Duration is the call's own execution time.
	Duration time.Duration
	RunID    string
	// OwnerAgentID is the subagent whose view owns this card: the agent that
	// made the call. Empty — the conversation — for the primary agent's calls
	// and for executions dispatched with no call.
	OwnerAgentID string
	// CallError is the call's own failure, shown once under the header.
	CallError string
	// CallStatus is "canceled" when the call never ran to completion.
	CallStatus string
	// ReviewTarget names the model a plan review runs on ("provider/model"),
	// for the canceled review's label.
	ReviewTarget string
	// WaitDeadline is when a running wait call's budget runs out, read from
	// the call's own limit and the moment it started; zero for every other
	// card and for a wait opened without a limit.
	WaitDeadline time.Time
}

// cardTaskRef locates the card task an agent's current execution belongs to.
type cardTaskRef struct {
	stepID string
	index  int
}

type Reducer struct {
	activeTurn         *foregroundTurn
	activeRunID        string
	activeRunStartedAt time.Time
	// buffers holds per-agent streaming state keyed by AgentID.
	// The empty string key is the primary agent. Subagent keys are their
	// roster key (TaskID). Created lazily via agentBuf().
	buffers          map[string]*agentBuffer
	tracker          *Tracker
	agentRoster      map[string]AgentRosterRow
	agentRosterOrder []string
	// fanoutStates tracks live subagent cards keyed by StepID: the dispatching
	// or querying call's id, a review's ReviewID, or "subagent-exec:<id>" for
	// an execution dispatched with no call.
	fanoutStates map[string]*fanoutState
	// cardTaskOfAgent maps a roster key to the card task its current execution
	// belongs to. It is written when a subagent_spawned binds a task and
	// cleared when that execution ends, and it is the only way a subagent's
	// tool messages and a query's rows find their card.
	cardTaskOfAgent map[string]cardTaskRef
	// queryRowsOfExecution holds the query-card rows that reported an
	// execution, keyed by that execution: the execution's ended event settles
	// those rows with it, so a snapshot taken while a task ran ends the way
	// the task did.
	queryRowsOfExecution map[string][]cardTaskRef
	// endedExecutions remembers how each execution ended. A replayed
	// transcript flushes a run's rows after its subagent events, so a query
	// row can arrive after the execution's end already did; the row settles
	// from this record the way the live order settles from the event.
	endedExecutions map[string]endedExecution
	// lastAgentPrompt holds the dispatch prompt most recently shown in each
	// subagent's view, keyed by roster key. Spawn notifications can arrive twice
	// for one subagent (the direct call and the run-step mirror), so the text is
	// compared rather than the key: a repeat is skipped, while a genuinely new
	// instruction — a continued subagent — is appended as the next message.
	lastAgentPrompt map[string]string
	// toolOutput holds bounded, transient output for in-flight shell cards.
	toolOutput map[string]string
	// compactions holds each running compaction's card state, keyed by
	// compaction id, until its terminal event replaces the card.
	compactions map[string]*compactionCard
	// pendingDeliverables is what this turn has presented so far, in order and
	// across its runs (an approval resume is a second run of one turn). The
	// turn's one group is drawn from it when the turn closes, and it is reset
	// there — or when a withdrawn turn's rows would otherwise leak into the
	// next turn's group.
	pendingDeliverables []tool.Deliverable
	// pendingTurnDiffs is what this turn's own tool calls changed, one entry
	// per step and path, overwritten when the same step is republished (a
	// started/completed pair, or the canonical re-delivery of a step the live
	// path already showed). The turn's group carries them when it closes, and
	// the boundary clears them so the next turn starts at zero.
	pendingTurnDiffs []pendingTurnDiff
}

// pendingTurnDiff is one step's counts for one path, keyed so a republished
// step replaces its own counts instead of doubling them.
type pendingTurnDiff struct {
	key  string
	file event.TurnDiffFile
}

// compactionCard is what a running compaction's card shows between events.
type compactionCard struct {
	agentID      string
	tokensBefore int
	percent      int
	phase        string
}

const maxLiveToolOutputBytes = 256 * 1024

// appendDeliverables adds rows to a turn's group, one row per file: a row whose
// path the group already holds replaces that row in place — the later version's
// content, the first presentation's position — and a path it does not hold is
// appended. A step republished (the same completion reaching the reducer twice)
// therefore cannot double a row, and neither can one file presented twice. A
// row with no path at all is kept as it arrives: it names no file identity to
// merge by, and the renderer drops a row it cannot label.
func appendDeliverables(existing, rows []tool.Deliverable) []tool.Deliverable {
	for _, row := range rows {
		key := deliverablePathKey(row)
		if key == "" {
			existing = append(existing, row)
			continue
		}
		at := -1
		for i := range existing {
			if deliverablePathKey(existing[i]) == key {
				at = i
				break
			}
		}
		if at < 0 {
			existing = append(existing, row)
			continue
		}
		existing[at] = row
	}
	return existing
}

// deliverablePathKey is the file identity a deliverables group dedupes by: the
// path the group draws (RelPath, falling back to Name), cleaned and slashed.
// The artifact id identifies a version row — present_files records a new row
// each time a path is presented — so it cannot key the group.
func deliverablePathKey(d tool.Deliverable) string {
	p := strings.TrimSpace(d.RelPath)
	if p == "" {
		p = strings.TrimSpace(d.Name)
	}
	if p == "" {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(p))
}

// frameDeliverable converts one run-end artifact row into the deliverable
// shape the group draws. The group keys by the path it draws, so a framed row
// and a presented row for the same file are one entry, the way the web merges
// them; the id travels with the row as the version it holds. The label rule is
// the path (owner 2026-11-19): a row the frame gave a relative path keeps it,
// and a row that only carries its absolute path keeps that. For an office or
// batch conversation the renderer drops rows outside the project at the
// group's one entry (filterDeliverablesWithinProject) and relativizes an
// in-project absolute path at draw time; a coding conversation keeps rows
// outside the project too (owner 2026-12-15) and draws them by their absolute
// path.
func frameDeliverable(row event.Artifact) tool.Deliverable {
	return tool.Deliverable{
		ID:      row.ID,
		Title:   firstNonEmpty(row.Title, row.Name),
		Name:    row.Name,
		Kind:    row.Kind,
		RelPath: firstNonEmpty(row.RelPath, row.Path),
		Size:    row.Size,
	}
}

// filterDeliverablesWithinProject keeps the rows an office or batch
// deliverables group may draw: owner 2026-11-19 ruled that a row outside the
// project workspace is not a deliverable there; a coding conversation keeps
// every changed file, inside or outside (owner 2026-12-15), and its group
// goes through the gate in appendFrameViewportLocked. The one row that lands
// outside an office project is a kept plan (plans live in the workspace root),
// and it used to reach the group on every surface as an absolute path. A row
// that names no path is dropped: an invisible row would still count toward
// the fold threshold and would misalign the click index against the rows
// painted behind it. A relative one is in the project by construction; an
// absolute one is kept only when it lands inside cwd, the project root the
// renderer was launched with. A root the renderer does not know keeps every
// row — the same keep the web applies when it has no root.
//
// It returns a new slice: rows can share a backing array with the replay
// mapper's per-run accumulations, and filtering in place would silently drop
// rows from a group still to be drawn.
func filterDeliverablesWithinProject(rows []tool.Deliverable, cwd string) []tool.Deliverable {
	if len(rows) == 0 {
		return rows
	}
	kept := make([]tool.Deliverable, 0, len(rows))
	for _, row := range rows {
		label := strings.TrimSpace(row.RelPath)
		if label == "" {
			label = strings.TrimSpace(row.Name)
		}
		if label == "" {
			continue
		}
		if !filepath.IsAbs(filepath.FromSlash(label)) || cwd == "" ||
			tool.PathWithinRoot(filepath.FromSlash(label), cwd) {
			kept = append(kept, row)
		}
	}
	return kept
}

// takePendingDeliverables hands over the turn's presented files and clears the
// accumulator, so a group can never be drawn twice from one turn.
func (r *Reducer) takePendingDeliverables() []tool.Deliverable {
	if r == nil || len(r.pendingDeliverables) == 0 {
		return nil
	}
	rows := r.pendingDeliverables
	r.pendingDeliverables = nil
	return rows
}

// takePendingTurnDiffs hands over the turn's collected per-step counts and
// clears the accumulator, so no count can cross a turn boundary.
func (r *Reducer) takePendingTurnDiffs() []event.TurnDiffFile {
	if r == nil || len(r.pendingTurnDiffs) == 0 {
		return nil
	}
	out := make([]event.TurnDiffFile, 0, len(r.pendingTurnDiffs))
	for _, entry := range r.pendingTurnDiffs {
		out = append(out, entry.file)
	}
	r.pendingTurnDiffs = nil
	return out
}

// collectTurnDiffs reads one settled main-agent tool body's change counts into
// the turn's accumulator: a file tool's turn diff section names one path, a
// shell card's changed-file blocks name several. Paths and counts are kept as
// the body stated them — the surface matches them against the deliverables by
// path. Nothing is parsed from streaming fragments (their tail is not the
// body) or from a subagent's calls (its files are not this conversation's
// deliverables).
func (r *Reducer) collectTurnDiffs(msg Message) {
	if msg.ToolOutputDelta || strings.TrimSpace(msg.AgentID) != "" {
		return
	}
	facts, ok := tool.ParseCardFacts(msg.Facts)
	if !ok || facts.Result == nil {
		return
	}
	var rows []event.TurnDiffFile
	if file := facts.Result.File; file != nil && file.Diff != nil {
		rows = append(rows, event.TurnDiffFile{Path: file.Diff.Path, Added: file.Diff.Added, Deleted: file.Diff.Deleted})
	}
	if card := facts.Result.Shell; card != nil {
		for _, f := range card.Files {
			rows = append(rows, event.TurnDiffFile{Path: f.Path, Added: f.Added, Deleted: f.Deleted})
		}
	}
	if len(rows) == 0 {
		return
	}
	stepID := strings.TrimSpace(msg.StepID)
	for _, row := range rows {
		key := stepID + "\x00" + row.Path
		replaced := false
		for i := range r.pendingTurnDiffs {
			if r.pendingTurnDiffs[i].key == key {
				r.pendingTurnDiffs[i].file = row
				replaced = true
				break
			}
		}
		if !replaced {
			r.pendingTurnDiffs = append(r.pendingTurnDiffs, pendingTurnDiff{key: key, file: row})
		}
	}
}

func liveToolOutputKey(msg Message) string {
	return strings.TrimSpace(msg.AgentID) + "\x00" + strings.TrimSpace(msg.StepID)
}

func appendLiveToolOutput(current, chunk string) string {
	chunk = strings.ToValidUTF8(chunk, "\uFFFD")
	chunk = strings.ReplaceAll(chunk, "\r\n", "\n")
	chunk = strings.ReplaceAll(chunk, "\r", "\n")
	current += chunk
	if len(current) <= maxLiveToolOutputBytes {
		return current
	}
	current = current[len(current)-maxLiveToolOutputBytes:]
	if i := strings.IndexByte(current, '\n'); i >= 0 && i+1 < len(current) {
		current = current[i+1:]
	}
	return "[earlier output omitted]\n" + current
}

// WithTracker plugs a counter Tracker into the reducer so tui can update
// the transient working line. nil tracker is safe.
func (r *Reducer) WithTracker(t *Tracker) *Reducer {
	if r == nil {
		return r
	}
	r.tracker = t
	return r
}

// agentBuf returns the per-agent buffer for the given AgentID.
// Empty string is the primary agent. Created lazily.
func (r *Reducer) agentBuf(agentID string) *agentBuffer {
	if r == nil {
		return nil
	}
	id := strings.TrimSpace(agentID)
	if r.buffers == nil {
		r.buffers = make(map[string]*agentBuffer)
	}
	buf, ok := r.buffers[id]
	if !ok {
		buf = &agentBuffer{agentID: id}
		r.buffers[id] = buf
	}
	return buf
}

// findFanoutByStepID returns the card state for the given StepID.
func (r *Reducer) findFanoutByStepID(stepID string) *fanoutState {
	if r == nil || r.fanoutStates == nil {
		return nil
	}
	return r.fanoutStates[strings.TrimSpace(stepID)]
}

// fanoutTaskForLifecycle resolves the exact card task a lifecycle event names:
// the dispatching call's StepID and the task's index in it. Anything else — a
// missing call, an index past the call's tasks — is not this card's task.
func (r *Reducer) fanoutTaskForLifecycle(parentToolCallID string, taskIndex int) (*fanoutState, *FanoutTaskState) {
	stepID := strings.TrimSpace(parentToolCallID)
	if stepID == "" {
		return nil, nil
	}
	fs := r.findFanoutByStepID(stepID)
	if fs == nil || taskIndex < 0 || taskIndex >= len(fs.Tasks) {
		return nil, nil
	}
	return fs, &fs.Tasks[taskIndex]
}

// appendFanoutTaskTool folds a subagent tool event into a task ring buffer. A
// call counts once, on whichever of its events comes first: live that is its
// start, and its completion only refines the label. A reload rebuilds the call
// from its result row and sees only the completion — ignoring that left the
// reloaded card without the line naming the subagent's last call, which the
// live card showed.
func appendFanoutTaskTool(t *FanoutTaskState, stepID, label string) {
	if t == nil {
		return
	}
	stepID = strings.TrimSpace(stepID)
	label = strings.TrimSpace(label)
	for i := range t.RecentTools {
		if t.RecentTools[i].StepID != "" && t.RecentTools[i].StepID == stepID {
			if label != "" {
				t.RecentTools[i].Label = label
			}
			return
		}
	}
	if stepID != "" {
		if _, counted := t.toolSteps[stepID]; counted {
			return
		}
		if t.toolSteps == nil {
			t.toolSteps = make(map[string]struct{})
		}
		t.toolSteps[stepID] = struct{}{}
	}
	t.ToolTotal++
	t.RecentTools = append(t.RecentTools, fanoutToolEntry{StepID: stepID, Label: label})
	if len(t.RecentTools) > maxFanoutRecentTools {
		t.RecentTools = t.RecentTools[len(t.RecentTools)-maxFanoutRecentTools:]
	}
}

// fanoutToolLabel names a subagent's tool call on the dispatching card's third
// layer with the very header its own card draws (ToolDisplayHeader): one
// wording source, so the row and the card it names never disagree. The row used
// to read the invocation label, which for a process call is the raw argument
// JSON — "process {…}" beside a card head saying "Started background process
// <cmd>" (owner 2026-11-27). A frame the header cannot word keeps the invocation
// label, then the tool name.
func fanoutToolLabel(f Frame) string {
	if header := ToolDisplayHeader(f, ""); header != "" {
		return header
	}
	if inv := strings.TrimSpace(f.ToolMeta.Invocation); inv != "" {
		return inv
	}
	if name := strings.TrimSpace(f.Title); name != "" {
		return name
	}
	return "tool"
}

// removeSubagentRoster removes a subagent from the agent roster.
func (r *Reducer) removeSubagentRoster(agentID string) {
	if r == nil || agentID == "" || r.agentRoster == nil {
		return
	}
	delete(r.agentRoster, agentID)
	filtered := r.agentRosterOrder[:0]
	for _, id := range r.agentRosterOrder {
		if id != agentID {
			filtered = append(filtered, id)
		}
	}
	r.agentRosterOrder = filtered
}

// standaloneExecStepID is the card id of an execution dispatched with no call:
// the reviewer of a plan the user asked about, an engine-dispatched helper. It
// is keyed by the execution, so the second delivery of one spawn (the direct
// notification and the run-step mirror) finds the same card.
func standaloneExecStepID(executionID, taskID string) string {
	id := strings.TrimSpace(executionID)
	if id == "" {
		id = strings.TrimSpace(taskID)
	}
	return "subagent-exec:" + id
}

// setCardTaskOfAgent records which card task an agent's current execution
// belongs to.
func (r *Reducer) setCardTaskOfAgent(agentID string, ref cardTaskRef) {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return
	}
	if r.cardTaskOfAgent == nil {
		r.cardTaskOfAgent = make(map[string]cardTaskRef)
	}
	r.cardTaskOfAgent[agentID] = ref
}

// dropCardTaskOfAgent forgets an agent's execution binding: the execution
// ended, and the next one names the card it belongs to.
func (r *Reducer) dropCardTaskOfAgent(agentID string) {
	delete(r.cardTaskOfAgent, strings.TrimSpace(agentID))
}

// cardTaskOf looks up the card task an agent's current execution belongs to.
func (r *Reducer) cardTaskOf(agentID string) (*fanoutState, *FanoutTaskState) {
	ref, ok := r.cardTaskOfAgent[strings.TrimSpace(agentID)]
	if !ok {
		return nil, nil
	}
	fs := r.findFanoutByStepID(ref.stepID)
	if fs == nil || ref.index < 0 || ref.index >= len(fs.Tasks) {
		return nil, nil
	}
	return fs, &fs.Tasks[ref.index]
}

// adoptReplayedCards takes over the card state a resume's replay built. The
// replay renders through its own reducer, which is then discarded, while the
// events that still arrive for the resumed conversation — this process's
// reaper settling a subagent the killed one left running, first among them —
// reach the live reducer, which never saw the dispatch. Handing the replayed
// cards over keeps one binding: the ended settles the card on screen, with the
// stop time its payload stamps, exactly as the full replay settles it from the
// log. The replayed conversation is everything on screen after the switch, so
// its state replaces whatever an earlier conversation left behind.
func (r *Reducer) adoptReplayedCards(from *Reducer) {
	r.fanoutStates = from.fanoutStates
	r.cardTaskOfAgent = from.cardTaskOfAgent
	r.queryRowsOfExecution = from.queryRowsOfExecution
	r.endedExecutions = from.endedExecutions
}

// adoptReplayedRunningAgents takes over the subagent executions a resume's
// replay left running. The replay's tracker saw their whole life — the spawn,
// every counter, the pause and resume the log carries — and is then discarded
// with the throwaway reducer, so without this the live tracker holds no window
// for an agent that is still working: its view shows no Working line, and when
// its end does arrive there is no start to count from, so the "Worked for" line
// that closes that view is never drawn. Only windows still open are taken: a
// finished one is the replay's account, already drawn, and copying it over
// would re-open a clock the log closed. A window the live tracker already
// knows wins, because it is the one this process is actually counting (/rewind
// replays a conversation this surface is still running).
func (r *Reducer) adoptReplayedRunningAgents(from *Reducer) {
	if r == nil || from == nil || from.tracker == nil || r.tracker == nil {
		return
	}
	from.tracker.mu.RLock()
	defer from.tracker.mu.RUnlock()
	r.tracker.mu.Lock()
	defer r.tracker.mu.Unlock()
	for _, id := range from.agentRosterOrder {
		row, listed := from.agentRoster[id]
		if !listed {
			continue
		}
		run := from.tracker.agentRuns[id]
		if run == nil || run.startedAt.IsZero() || !run.endedAt.IsZero() {
			continue
		}
		if live := r.tracker.agentRuns[id]; live != nil && !live.startedAt.IsZero() {
			continue
		}
		adopted := *run
		if r.tracker.agentRuns == nil {
			r.tracker.agentRuns = make(map[string]*agentRun)
		}
		r.tracker.agentRuns[id] = &adopted
		// The row is what the reader navigates to the view by, so it comes with
		// the window: a running agent the roster does not list cannot be opened.
		r.upsertSubagentRoster(id, row.Label, row.Title, row.Task, row.Status, row.RunID)
	}
}

// bindFanoutTaskToSpawn binds a spawned execution to a card task: the task now
// runs as this agent, its clock starts at the spawn, and the agent's tool
// messages find the row through cardTaskOfAgent. A task already settled by its
// own end — a re-delivered spawn arriving after it — keeps its outcome.
func (r *Reducer) bindFanoutTaskToSpawn(fs *fanoutState, index int, m SubagentSpawnedMsg) {
	if fs == nil || index < 0 || index >= len(fs.Tasks) {
		return
	}
	t := &fs.Tasks[index]
	started := m.Timestamp
	if started.IsZero() {
		started = time.Now()
	}
	t.AgentID = strings.TrimSpace(m.AgentID)
	t.ExecutionID = strings.TrimSpace(m.ExecutionID)
	t.StartedAt = started
	if fanoutTaskTerminal(t.Status) {
		// The task's outcome already arrived — a re-delivered spawn after its
		// end, or a replay whose completed row settled it before the events.
		// The identity is still the fact this message carries, and the
		// execution's calls still belong to this row: a replayed continue card
		// is settled by its row first, and unbound its calls found no row, so
		// it lost the line naming the subagent's last call. The outcome stays.
		r.setCardTaskOfAgent(m.AgentID, cardTaskRef{stepID: fs.StepID, index: index})
		return
	}
	t.Status = "running"
	t.EndedAt = time.Time{}
	t.Paused = false
	if t.Title == "" {
		t.Title = firstNonEmpty(strings.TrimSpace(m.Title), tool.SubagentTaskTitle("", strings.TrimSpace(m.Task)))
	}
	if t.SubagentType == "" {
		t.SubagentType = strings.TrimSpace(m.AgentType)
	}
	r.setCardTaskOfAgent(m.AgentID, cardTaskRef{stepID: fs.StepID, index: index})
}

// settleFanoutTaskOnEnd writes an execution's outcome into the card task it
// was bound to. The clock stops at the payload's own stop time — a reaped
// execution was already dead when the reaper said so.
func settleFanoutTaskOnEnd(t *FanoutTaskState, m SubagentEndedMsg, status string) {
	t.Status = status
	t.Paused = false
	t.Error = strings.TrimSpace(m.Error)
	ended := m.FinishedAt
	if ended.IsZero() {
		ended = m.Timestamp
	}
	if !ended.IsZero() && !t.StartedAt.IsZero() {
		t.EndedAt = ended
	}
}

// fanoutTaskTerminal reports whether a task's outcome is final: one of the
// five endings — done, failed, cancelled, interrupted, skipped.
func fanoutTaskTerminal(status string) bool {
	switch status {
	case "done", "failed", "cancelled", "interrupted", "skipped":
		return true
	default:
		return false
	}
}

// subagentQueryVerb reports whether a verb's card is a snapshot of its call.
func subagentQueryVerb(verb string) bool {
	switch strings.TrimSpace(verb) {
	case "status", "wait", "close", "list":
		return true
	default:
		return false
	}
}

// fanoutTaskFromFacts copies one task's facts into a card task. The facts'
// seconds become times; a running clock needs only its start.
func fanoutTaskFromFacts(task event.SubagentCallTask) FanoutTaskState {
	out := FanoutTaskState{
		Title:         strings.TrimSpace(task.Title),
		SubagentType:  strings.TrimSpace(task.AgentType),
		AgentID:       strings.TrimSpace(task.Key),
		Status:        strings.TrimSpace(task.Status),
		Error:         strings.TrimSpace(task.Error),
		ExecutionID:   strings.TrimSpace(task.ExecutionID),
		TimedOut:      task.TimedOut,
		StopRequested: task.StopRequested,
	}
	if task.StartedAt > 0 {
		out.StartedAt = time.Unix(task.StartedAt, 0).UTC()
	}
	if task.FinishedAt > 0 {
		out.EndedAt = time.Unix(task.FinishedAt, 0).UTC()
	}
	return out
}

// applyFanoutTaskFacts settles one dispatch task from the call's facts,
// keeping what the lifecycle events already said where they said more.
func applyFanoutTaskFacts(t *FanoutTaskState, task event.SubagentCallTask) {
	from := fanoutTaskFromFacts(task)
	t.Status = from.Status
	if from.Error != "" {
		t.Error = from.Error
	}
	if from.Title != "" {
		t.Title = from.Title
	}
	if from.SubagentType != "" {
		t.SubagentType = from.SubagentType
	}
	if from.AgentID != "" {
		t.AgentID = from.AgentID
	}
	if from.ExecutionID != "" {
		t.ExecutionID = from.ExecutionID
	}
	if !from.StartedAt.IsZero() {
		t.StartedAt = from.StartedAt
	}
	if !from.EndedAt.IsZero() {
		t.EndedAt = from.EndedAt
	}
}

// resolveQueryTaskTitles names a query call's tasks while only their ids are
// known: the title the reducer already has for the task behind the id the call
// names. A call that named only a run id names the execution it looks up, so
// its task is found by that execution. Rows the reducer cannot name stay
// titleless and are not drawn until the result names them.
func (r *Reducer) resolveQueryTaskTitles(fs *fanoutState) {
	for i := range fs.Tasks {
		t := &fs.Tasks[i]
		if t.Title != "" {
			continue
		}
		title, agentType := r.queryTaskIdentity(t)
		if title == "" {
			continue
		}
		t.Title = title
		if t.SubagentType == "" {
			t.SubagentType = agentType
		}
	}
}

// queryTaskIdentity is the title and type the reducer holds for a query row's
// task: the card task bound to the agent the row names, else any card task of
// that agent or of the execution the row names, else the agent's roster row.
func (r *Reducer) queryTaskIdentity(t *FanoutTaskState) (string, string) {
	agentID := strings.TrimSpace(t.AgentID)
	if agentID != "" {
		if _, bound := r.cardTaskOf(agentID); bound != nil && strings.TrimSpace(bound.Title) != "" {
			return strings.TrimSpace(bound.Title), strings.TrimSpace(bound.SubagentType)
		}
	}
	executionID := strings.TrimSpace(t.ExecutionID)
	for _, fs := range r.fanoutStates {
		for i := range fs.Tasks {
			other := &fs.Tasks[i]
			named := (agentID != "" && strings.TrimSpace(other.AgentID) == agentID) ||
				(executionID != "" && strings.TrimSpace(other.ExecutionID) == executionID)
			if !named {
				continue
			}
			if title := strings.TrimSpace(other.Title); title != "" {
				return title, strings.TrimSpace(other.SubagentType)
			}
		}
	}
	if row, ok := r.agentRoster[agentID]; ok && agentID != "" {
		return strings.TrimSpace(row.Title), ""
	}
	for _, id := range r.agentRosterOrder {
		if row := r.agentRoster[id]; executionID != "" && strings.TrimSpace(row.RunID) == executionID {
			return strings.TrimSpace(row.Title), ""
		}
	}
	return "", ""
}

// handleSubagentToolMessage is the card path every subagent_* call takes. The
// start opens the card from the call's facts; the completion settles it — a
// dispatch card takes the facts only for the tasks no lifecycle event ever
// bound, a query card is redrawn from them whole.
func (r *Reducer) handleSubagentToolMessage(msg Message) []Frame {
	stepID := strings.TrimSpace(msg.StepID)
	call := msg.ToolMeta.SubagentCall
	owner := strings.TrimSpace(msg.AgentID)
	buf := r.agentBuf(owner)
	if fs := r.findFanoutByStepID(stepID); fs != nil {
		fs.Running = false
		fs.Duration = msg.Duration
		r.applySubagentCallCompletion(fs, msg)
		return r.withFlushedBuffers(buf, r.emitFanoutFrame(fs), msg.Timestamp)
	}
	runID := strings.TrimSpace(msg.RunID)
	if runID == "" {
		runID = r.activeRunID
	}
	fs := r.fanoutStateFromCall(stepID, call, msg, runID)
	fs.Duration = msg.Duration
	if r.fanoutStates == nil {
		r.fanoutStates = make(map[string]*fanoutState)
	}
	r.fanoutStates[stepID] = fs
	r.resolveQueryTaskTitles(fs)
	if !fs.Running {
		r.applySubagentCallCompletion(fs, msg)
	}
	return r.withFlushedBuffers(buf, r.emitFanoutFrame(fs), msg.Timestamp)
}

// fanoutStateFromCall opens a card from a call's facts: which tasks, named
// how, and what the call does to them.
func (r *Reducer) fanoutStateFromCall(stepID string, call *event.SubagentCall, msg Message, runID string) *fanoutState {
	fs := &fanoutState{
		StepID:       stepID,
		Verb:         strings.TrimSpace(call.Verb),
		Query:        subagentQueryVerb(call.Verb),
		OwnerAgentID: strings.TrimSpace(msg.AgentID),
		RunID:        runID,
		Tasks:        make([]FanoutTaskState, 0, len(call.Tasks)),
	}
	for _, task := range call.Tasks {
		fs.Tasks = append(fs.Tasks, fanoutTaskFromFacts(task))
	}
	fs.Running = msg.ToolPhase != event.RunEventToolCompleted &&
		(strings.TrimSpace(msg.ToolMeta.Status) == "" || strings.EqualFold(strings.TrimSpace(msg.ToolMeta.Status), "running"))
	if fs.Running {
		fs.WaitDeadline = fanoutWaitDeadline(call, msg)
	}
	return fs
}

// fanoutWaitDeadline is when a running call's waiting budget runs out: the
// limit the call carries (subagent_wait's timeout_ms, or the tool's default)
// counted from the moment the call started. Zero for any other card, whose
// call has no budget of its own.
func fanoutWaitDeadline(call *event.SubagentCall, msg Message) time.Time {
	if call == nil || strings.TrimSpace(call.Verb) != "wait" || call.WaitTimeoutMS <= 0 {
		return time.Time{}
	}
	started := msg.Timestamp
	if ms := msg.ToolMeta.StartedAtMs; ms > 0 {
		started = time.UnixMilli(ms)
	}
	if started.IsZero() {
		started = time.Now()
	}
	return started.Add(time.Duration(call.WaitTimeoutMS) * time.Millisecond)
}

// applySubagentCallCompletion settles a card from its completed call. The
// call's own failure or cancellation is the header's story; the tasks take
// their outcomes from the facts.
func (r *Reducer) applySubagentCallCompletion(fs *fanoutState, msg Message) {
	status := strings.TrimSpace(msg.ToolMeta.Status)
	call := msg.ToolMeta.SubagentCall
	switch {
	case strings.EqualFold(status, "canceled"):
		fs.CallStatus = "canceled"
	case strings.EqualFold(status, "failed"):
		fs.CallError = normalizeFailedToolContent(strings.TrimSpace(msg.ToolName), strings.TrimSpace(msg.Content))
	}
	if call == nil {
		return
	}
	if fs.Query {
		// The result replaces the rows: a snapshot reports the tasks as the
		// record described them, titled by the record itself.
		fs.Tasks = make([]FanoutTaskState, 0, len(call.Tasks))
		for _, task := range call.Tasks {
			fs.Tasks = append(fs.Tasks, fanoutTaskFromFacts(task))
		}
		r.followQueryRowsOfExecution(fs)
		return
	}
	for i := range fs.Tasks {
		if i >= len(call.Tasks) {
			break
		}
		if fs.Tasks[i].AgentID != "" {
			// Bound by a lifecycle event: its own end says how it went.
			continue
		}
		applyFanoutTaskFacts(&fs.Tasks[i], call.Tasks[i])
	}
}

// endedExecution is how one execution ended, as its ended event said.
type endedExecution struct {
	status string
	at     time.Time
}

// followQueryRowsOfExecution remembers, per execution, the query rows that
// reported it: when that execution ends in this session, the rows end with
// it, so a snapshot taken while a task ran closes the way the task did.
func (r *Reducer) followQueryRowsOfExecution(fs *fanoutState) {
	for i := range fs.Tasks {
		t := &fs.Tasks[i]
		if t.ExecutionID == "" || t.Status != "running" {
			continue
		}
		// A replayed transcript delivers a run's rows after its subagent
		// events, so the end may already have been seen: the row settles from
		// that record now, exactly as the live order settles from the event.
		if ended, ok := r.endedExecutions[t.ExecutionID]; ok {
			t.Status = ended.status
			if !ended.at.IsZero() {
				t.EndedAt = ended.at
			}
			continue
		}
		if r.queryRowsOfExecution == nil {
			r.queryRowsOfExecution = make(map[string][]cardTaskRef)
		}
		ref := cardTaskRef{stepID: fs.StepID, index: i}
		rows := r.queryRowsOfExecution[t.ExecutionID]
		for _, existing := range rows {
			if existing == ref {
				continue
			}
		}
		r.queryRowsOfExecution[t.ExecutionID] = append(rows, ref)
	}
}

// settleQueryRowsOnExecutionEnd closes the query rows that reported an
// execution when that execution ends. Every card a settled row belongs to is
// re-emitted: the row on screen is the conversation's account of the task, and
// state no frame carries never reaches it — the row's running clock would walk
// past the execution's own end.
func (r *Reducer) settleQueryRowsOnExecutionEnd(executionID string, status string, ended time.Time) []Frame {
	if executionID == "" {
		return nil
	}
	rows := r.queryRowsOfExecution[executionID]
	delete(r.queryRowsOfExecution, executionID)
	var out []Frame
	for _, ref := range rows {
		fs := r.findFanoutByStepID(ref.stepID)
		if fs == nil || ref.index < 0 || ref.index >= len(fs.Tasks) {
			continue
		}
		t := &fs.Tasks[ref.index]
		t.Status = status
		if !ended.IsZero() {
			t.EndedAt = ended
		}
		out = append(out, r.emitFanoutFrame(fs))
	}
	return out
}

// emitFanoutFrame builds the FrameFanout card from the current state.
func (r *Reducer) emitFanoutFrame(fs *fanoutState) Frame {
	if fs == nil {
		return Frame{}
	}
	content, lineAgents, clocks := renderFanoutContent(fs)
	// The header names a duration only when the rows do not already: a
	// query's own call, and a multi-task batch's wall clock. A single
	// dispatched task carries its final elapsed on its row.
	duration := fs.Duration
	if !fs.Query && len(fs.Tasks) <= 1 {
		duration = 0
	}
	// A wait still in flight carries the moment its budget runs out: the
	// header counts down to it until the call settles.
	var waitDeadline time.Time
	if fs.Running && !fs.WaitDeadline.IsZero() {
		waitDeadline = fs.WaitDeadline
	}
	return Frame{
		Kind:               FrameFanout,
		StepID:             fs.StepID,
		RunID:              r.activeRunID,
		AgentID:            fs.OwnerAgentID,
		Final:              fanoutCardSettled(fs),
		Content:            content,
		FanoutLineAgents:   lineAgents,
		FanoutLineClocks:   clocks,
		FanoutWaitDeadline: waitDeadline,
		Summary:            fanoutCardHeader(fs),
		Duration:           duration,
		FanoutQuery:        fs.Query,
		FanoutCallError:    fanoutDrawnCallError(fs),
		FanoutCallStatus:   fanoutCallStatus(fs),
	}
}

// fanoutDrawnCallError is the call failure the card draws under its header.
// On a dispatch card whose task row already says why it failed, the call
// failed because that task did, and the row's reason is the described one —
// the call's text is the same failure again, as the raw error the tool
// returned — so the card says it once, on the row. The header still reads
// the call's failure from fs.CallError. A query card's rows are a snapshot of
// other executions, never the reason its own call failed, so it always draws
// the call's error.
func fanoutDrawnCallError(fs *fanoutState) string {
	if fs.CallError == "" || fs.Query {
		return fs.CallError
	}
	for _, t := range fs.Tasks {
		if t.Status == "failed" && strings.TrimSpace(t.Error) != "" {
			return ""
		}
	}
	return fs.CallError
}

// fanoutCardSettled reports whether the card has nothing left in flight: its
// call finished and none of its tasks is running or waiting. A query card
// settles with its call — the rows it leaves running describe a snapshot.
func fanoutCardSettled(fs *fanoutState) bool {
	switch fanoutCardPhase(fs) {
	case "running", "starting":
		return false
	default:
		return true
	}
}

// fanoutCardPhase is which header row the card shows: starting, running, the
// settled done/failed forms, or the canceled label.
func fanoutCardPhase(fs *fanoutState) string {
	if fs.CallStatus == "canceled" {
		return "canceled"
	}
	if fs.CallError != "" {
		return "failed"
	}
	if fs.Query {
		if fs.Running {
			return "running"
		}
		return "done"
	}
	if fs.Running || fanoutAnyTaskLive(fs) {
		// A send or a review whose agent has not begun — and none has ended —
		// is starting one; every other dispatch is already going.
		if (fs.Verb == "send" || fs.Verb == "review") &&
			!fanoutAnyTaskRunning(fs) && !fanoutAnyTaskTerminal(fs) {
			return "starting"
		}
		return "running"
	}
	return "done"
}

// fanoutCallStatus is how the card's own call ended, in the vocabulary a tool
// frame's ToolMeta.Status uses: "failed", "canceled", or "" while the call is
// still in flight or ended well. It rides the Frame so the header can take the
// colour toolHeaderColor gives a tool card in the same state.
func fanoutCallStatus(fs *fanoutState) string {
	switch fanoutCardPhase(fs) {
	case "failed":
		return "failed"
	case "canceled":
		return "canceled"
	}
	return ""
}

// fanoutAnyTaskTerminal reports whether any task already reached an outcome.
func fanoutAnyTaskTerminal(fs *fanoutState) bool {
	for _, t := range fs.Tasks {
		if fanoutTaskTerminal(t.Status) {
			return true
		}
	}
	return false
}

func fanoutAnyTaskRunning(fs *fanoutState) bool {
	for _, t := range fs.Tasks {
		if t.Status == "running" {
			return true
		}
	}
	return false
}

func fanoutAnyTaskLive(fs *fanoutState) bool {
	for _, t := range fs.Tasks {
		if t.Status == "running" || t.Status == "waiting" {
			return true
		}
	}
	return false
}

// fanoutTaskCountLabel is the "<N> [<type>] task(s)" a subagent card header
// counts its tasks with: the type appears when every task runs as the same
// known type. The rule is pkg/tool's subagentTaskCountLabel restated, so the
// card header and the transcript summary cannot disagree.
func fanoutTaskCountLabel(fs *fanoutState, withType bool) string {
	n := len(fs.Tasks)
	noun := "tasks"
	if n == 1 {
		noun = "task"
	}
	if !withType || n == 0 {
		return fmt.Sprintf("%d %s", n, noun)
	}
	first := ""
	same := true
	for i, t := range fs.Tasks {
		typ := strings.TrimSpace(t.SubagentType)
		if typ == "" {
			same = false
			break
		}
		if i == 0 {
			first = typ
		} else if typ != first {
			same = false
			break
		}
	}
	if !same {
		return fmt.Sprintf("%d %s", n, noun)
	}
	return fmt.Sprintf("%d %s %s", n, first, noun)
}

// fanoutCardHeader is the card's header row: the verb's phrase for the phase
// the card is in, its task count, and — for a settled dispatch whose tasks
// did not all succeed — the outcome tally. One table, one place; the lowercase
// forms are what pkg/tool's step summaries say.
func fanoutCardHeader(fs *fanoutState) string {
	phase := fanoutCardPhase(fs)
	if phase == "canceled" {
		return "Canceled " + fanoutCanceledLabel(fs)
	}
	count := func(withType bool) string { return fanoutTaskCountLabel(fs, withType) }
	var head string
	switch fs.Verb {
	case "send":
		switch phase {
		case "starting":
			head = "Starting " + count(true) + " in background…"
		case "running":
			head = "Running " + count(true) + " in background…"
		case "failed":
			head = "Failed to start " + count(true) + " in background"
		default:
			head = "Ran " + count(true) + " in background"
		}
	case "continue":
		switch phase {
		case "running":
			head = "Continuing " + count(true) + "…"
		case "failed":
			head = "Failed to continue " + count(true)
		default:
			head = "Continued " + count(true)
		}
	case "status":
		switch phase {
		case "running":
			head = "Checking " + count(false) + "…"
		case "failed":
			head = "Failed to check " + count(false)
		default:
			head = "Checked " + count(true)
		}
	case "wait":
		switch phase {
		case "running":
			head = "Waiting for " + count(true) + "…"
		case "failed":
			head = "Failed to wait for " + count(false)
		default:
			head = "Waited for " + count(true)
		}
	case "close":
		switch phase {
		case "running":
			head = "Stopping " + count(false) + "…"
		case "failed":
			head = "Failed to stop " + count(false)
		default:
			head = "Stopped " + count(true)
		}
	case "list":
		switch phase {
		case "running":
			head = "Listing tasks…"
		case "failed":
			head = "Failed to list tasks"
		default:
			head = "Listed " + count(false)
		}
	case "review":
		switch phase {
		case "starting":
			head = "Starting " + count(true) + "…"
		case "running":
			head = "Running " + count(true) + "…"
		case "failed":
			head = "Failed to start " + count(true)
		default:
			head = "Ran " + count(true)
		}
	default: // "run": subagent_run, subagent_fanout, dispatches with no call
		switch phase {
		case "running":
			head = "Running " + count(true) + "…"
		case "failed":
			head = "Failed to run " + count(true)
		default:
			head = "Ran " + count(true)
		}
	}
	if phase == "done" && !fs.Query {
		if breakdown := fanoutOutcomeBreakdown(fs); breakdown != "" {
			head += " " + breakdown
		}
	}
	return head
}

// fanoutOutcomeBreakdown counts the outcomes a settled dispatch card reports
// on its header. All-done needs no arithmetic; anything else lists every
// non-zero count, done included.
func fanoutOutcomeBreakdown(fs *fanoutState) string {
	var done, failed, cancelled, interrupted, skipped int
	for _, t := range fs.Tasks {
		switch t.Status {
		case "done":
			done++
		case "failed":
			failed++
		case "cancelled":
			cancelled++
		case "interrupted":
			interrupted++
		case "skipped":
			skipped++
		}
	}
	if failed+cancelled+interrupted+skipped == 0 {
		return ""
	}
	parts := make([]string, 0, 5)
	parts = append(parts, fmt.Sprintf("%d done", done))
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", failed))
	}
	if cancelled > 0 {
		parts = append(parts, fmt.Sprintf("%d cancelled", cancelled))
	}
	if interrupted > 0 {
		parts = append(parts, fmt.Sprintf("%d interrupted", interrupted))
	}
	if skipped > 0 {
		parts = append(parts, fmt.Sprintf("%d skipped", skipped))
	}
	return strings.Join(parts, ", ")
}

// fanoutCanceledLabel is what a canceled call says it was doing, in the voice
// the invocation labels use ("wait for X", "run 3 tasks").
func fanoutCanceledLabel(fs *fanoutState) string {
	name := ""
	for _, t := range fs.Tasks {
		if t.Title != "" {
			name = t.Title
			break
		}
	}
	switch fs.Verb {
	case "send":
		return "send " + name
	case "continue":
		return "continue " + name
	case "status":
		return "check " + name
	case "wait":
		return "wait for " + name
	case "close":
		return "stop " + name
	case "list":
		return "list tasks"
	case "review":
		if fs.ReviewTarget != "" {
			return "review the plan with " + fs.ReviewTarget
		}
		return "review the plan"
	default:
		if len(fs.Tasks) > 1 {
			return "run " + fanoutTaskCountLabel(fs, true)
		}
		return "run " + name
	}
}

// cancelInFlightQueryCards settles the query cards a run or an agent leaves
// behind: their call never completed, so the card says the call was canceled
// rather than waiting forever. Dispatch cards are left alone — their agents
// outlive the call and the turn.
func (r *Reducer) cancelInFlightQueryCards(runID, ownerAgentID string) []Frame {
	var out []Frame
	for _, fs := range r.fanoutStates {
		if !fs.Query || !fs.Running {
			continue
		}
		if runID != "" && fs.RunID != "" && fs.RunID != runID {
			continue
		}
		if ownerAgentID != "" && fs.OwnerAgentID != ownerAgentID {
			continue
		}
		fs.Running = false
		fs.CallStatus = "canceled"
		out = append(out, r.emitFanoutFrame(fs))
	}
	return out
}

// openPlanReviewCard opens the plan review's card: one task, waiting, named
// for what the review is of. The review request is the dispatch — the
// reviewer's spawned event names the ReviewID as its parent tool call.
func (r *Reducer) openPlanReviewCard(reviewID, provider, model, catalogProvider string) *fanoutState {
	stepID := strings.TrimSpace(reviewID)
	if fs := r.findFanoutByStepID(stepID); fs != nil {
		return fs
	}
	fs := &fanoutState{
		StepID:       stepID,
		Verb:         "review",
		RunID:        r.activeRunID,
		ReviewTarget: llm.FormatRowModelDisplay(provider, model, catalogProvider),
		Tasks: []FanoutTaskState{{
			Title:        "Plan review",
			SubagentType: run.PlanReviewSubagentType,
			Status:       "waiting",
		}},
	}
	if r.fanoutStates == nil {
		r.fanoutStates = make(map[string]*fanoutState)
	}
	r.fanoutStates[stepID] = fs
	return fs
}

// ResetSession forgets the roster of the conversation that is being left.
// A roster row is a subagent of one conversation, and the reducer only ever
// hears the events of the conversation the surface is looking at: a row that
// outlives its conversation would sit on the next conversation's roster with
// no end event ever coming to remove it (plan 472).
//
// Only the roster is conversation-scoped here. The cards are keyed by the
// execution that opened them and are replaced wholesale by the replay path
// (adoptReplayedCards), and the tracker is the switch's own business.
func (r *Reducer) ResetSession() {
	if r == nil {
		return
	}
	r.agentRoster = nil
	r.agentRosterOrder = nil
}

func (r *Reducer) AgentRosterSnapshot() AgentRosterSnapshot {
	if r == nil || len(r.agentRosterOrder) == 0 {
		return AgentRosterSnapshot{Rows: []AgentRosterRow{}}
	}
	rows := make([]AgentRosterRow, 0, len(r.agentRosterOrder))
	for _, id := range r.agentRosterOrder {
		if row, ok := r.agentRoster[id]; ok {
			row.fromReducer = true
			rows = append(rows, row)
		}
	}
	return AgentRosterSnapshot{Rows: rows}
}

func (r *Reducer) Reduce(msg any) EventResult {
	switch m := msg.(type) {
	case RunStartedMsg:
		if m.turn.isWithdrawn() {
			return EventResult{}
		}
		r.activeTurn = m.turn
		r.activeRunID = strings.TrimSpace(m.RunID)
		if r.tracker != nil {
			r.tracker.StartRun(r.activeRunID)
		}
		r.activeRunStartedAt = time.Now()
		if buf := r.agentBuf(""); buf != nil {
			buf.assistant.Reset()
			buf.reasoning.Reset()
		}
		return EventResult{}
	case FirstTokenMsg:
		// The one first-token wait, measured by the engine. The conversation's
		// run holds it so the live "Working" line can show it without waiting
		// for the turn to end, and the "Worked for" line reads it back from the
		// same run; a wait that names a subagent is that execution's own, held
		// on the agent's tally its own two lines read.
		if r.tracker != nil {
			if agentID := strings.TrimSpace(m.AgentID); agentID != "" {
				r.tracker.ObserveAgentFirstToken(agentID, m.Wait)
			} else {
				r.tracker.ObserveFirstToken(strings.TrimSpace(m.RunID), m.Wait)
			}
		}
		return EventResult{}
	case NewMessageMsg:
		if m.turn.isWithdrawn() {
			return EventResult{}
		}
		return EventResult{Frames: r.reduceMessage(m.Msg)}
	case ReasoningDoneMsg:
		if m.turn.isWithdrawn() {
			return EventResult{}
		}
		return EventResult{Frames: r.flushReasoningFinal(r.agentBuf(strings.TrimSpace(m.AgentID)), m.Timestamp)}
	case AssistantDoneMsg:
		if m.turn.isWithdrawn() {
			return EventResult{}
		}
		return EventResult{Frames: r.flushAssistantFinal(r.agentBuf(strings.TrimSpace(m.AgentID)))}
	case RunEndedMsg:
		runID := strings.TrimSpace(m.RunID)
		if m.turn.isWithdrawn() {
			// A withdrawn turn is presented as a turn that never happened, so it
			// is the one case that does not close with a "Worked for …" line.
			// This exception is scoped to withdrawal and nothing else: an
			// interrupted turn, a failed turn and a turn cancelled after the
			// model answered all keep that line, because those did happen.
			//
			// Accounting is not part of the exception. The request went out and
			// was billed, so its tokens are still folded into the session totals
			// the composer footer and the prompt-cache hit-rate numbers are
			// computed from — only the conversation residue is dropped.
			if r.tracker != nil && runID != "" {
				if m.InputTokens > 0 || m.OutputTokens > 0 {
					r.tracker.ObserveRunEndForRun(runID, m.InputTokens, m.OutputTokens)
				}
				r.tracker.EndRun(runID)
			}
			if r.activeTurn == m.turn {
				r.activeTurn = nil
				r.activeRunID = ""
				r.activeRunStartedAt = time.Time{}
				if r.tracker != nil {
					r.tracker.StartRun("")
				}
				if buf := r.agentBuf(""); buf != nil {
					buf.assistant.Reset()
					buf.reasoning.Reset()
					buf.runningStepIDs = nil
				}
			}
			// A withdrawn turn is presented as a turn that never happened, so
			// the files it presented go with it: keeping them would leak the
			// rows into the next turn's group. Its diff counts go the same way.
			r.pendingDeliverables = nil
			r.pendingTurnDiffs = nil
			return EventResult{}
		}
		if runID == "" {
			runID = r.activeRunID
		}
		if r.tracker != nil && (m.InputTokens > 0 || m.OutputTokens > 0) {
			r.tracker.ObserveRunEndForRun(runID, m.InputTokens, m.OutputTokens)
		}
		workDuration := m.WorkedDuration
		if workDuration <= 0 && !r.activeRunStartedAt.IsZero() {
			workDuration = time.Since(r.activeRunStartedAt)
		}
		var out []Frame
		if buf := r.agentBuf(""); buf != nil {
			out = append(out, r.flushReasoningFinal(buf)...)
			if text := strings.TrimSpace(buf.assistant.String()); text != "" {
				out = append(out, Frame{Kind: FrameAssistant, Content: text, RunID: runID, Final: true})
			}
		}
		if errText := strings.TrimSpace(m.Error); errText != "" {
			out = append(out, Frame{Kind: FrameError, Title: "run error", Content: errText, RunID: runID, Final: true})
		}
		// Every run is closed by its "Worked for" line, whatever ended it and
		// however short it was: a normal completion, the user interrupting, or
		// a failure. The line is the transcript's boundary between one turn and
		// the next and the only place a turn's own duration and spend are
		// stated, so a run that ends without one leaves the reader unable to
		// tell where it stopped or what it cost.
		worked := r.formatWorkedStatusTitle(workDuration, runID)
		if r.tracker != nil {
			r.tracker.EndRun(runID)
			r.tracker.StartRun("")
		}
		r.activeRunID = ""
		r.activeTurn = nil
		r.activeRunStartedAt = time.Time{}
		if buf := r.agentBuf(""); buf != nil {
			buf.assistant.Reset()
			buf.reasoning.Reset()
			buf.runningStepIDs = nil
		}
		// The turn's own query calls (subagent_status and friends) that never
		// completed are canceled with it. A dispatch's agents outlive the
		// turn, so those cards are deliberately left running.
		out = append(out, r.cancelInFlightQueryCards(runID, "")...)
		// The turn's deliverables are said once, at its close and after its last
		// text: every file it presented, in one group, immediately above the
		// "Worked for" line. A turn that ran more than once (an approval
		// resumed it) presents the same group here, because only the run-end
		// that closes the turn carries ClosesTurn. The frame carries no event
		// id: one turn has exactly one producer, so it needs no identity to be
		// recognized by, and a derived id would only invite a reader to key
		// card deduplication on something that can repeat.
		//
		// The group is the union of what the present_files steps showed live
		// with the run-end frame's artifact rows, one row per file: a file
		// both sources know is one row, in its presented place, holding the
		// later row's content. A file only the frame knows about — a batch
		// task's collected output, registered without a present_files call —
		// arrives in the frame's rows, and the web's group unions the same
		// two sources — order is pinned here as presented first, frame-only
		// after (the web's plan→presented→frame order differs slightly;
		// content parity is the contract, not order).
		if m.ClosesTurn {
			rows := r.takePendingDeliverables()
			diffs := r.takePendingTurnDiffs()
			// The group is what a finished turn hands over. A turn the user
			// stopped or a request that failed wrote what it wrote, but it
			// delivers nothing (owner 2026-11-23): the rows are taken either way
			// so they cannot leak into the next turn's group, and only a normal
			// ending draws them.
			if m.EndedNormally {
				for _, artifact := range m.RunArtifacts.Artifacts {
					rows = appendDeliverables(rows, []tool.Deliverable{frameDeliverable(artifact)})
				}
				if len(rows) > 0 {
					out = append(out, Frame{Kind: FrameDeliverables, Deliverables: rows, TurnDiffs: diffs, RunID: runID, Final: true})
				}
			}
		}
		return EventResult{Frames: out, WorkedStatus: worked}
	case TokenUsageDeltaMsg:
		if r.tracker != nil && (m.InputTokens > 0 || m.OutputTokens > 0) {
			runID := strings.TrimSpace(m.RunID)
			if runID == "" {
				runID = r.activeRunID
			}
			// Deltas tagged with a subagent AgentID are accumulated in the
			// dedicated subagent counters so they survive the parent run's
			// end-of-run reconciliation (ObserveRunEndForRun overwrites
			// runUsage with the parent's authoritative Summary.Usage, which
			// does not include subagent LLM calls).
			if saID := strings.TrimSpace(m.AgentID); saID != "" {
				// Use the parent's activeRunID for the per-run subagent
				// accumulator so SnapshotRun(parentRunID) includes subagent
				// tokens in the "Worked for" message and turn separator.
				r.tracker.ObserveSubagentUsage(r.activeRunID, saID, m.InputTokens, m.OutputTokens)
				return EventResult{}
			}
			r.tracker.ObserveUsageDelta(runID, m.InputTokens, m.OutputTokens)
		}
		return EventResult{}
	case StreamResetMsg:
		if m.turn.isWithdrawn() {
			return EventResult{}
		}
		if buf := r.agentBuf(""); buf != nil {
			buf.assistant.Reset()
			buf.reasoning.Reset()
		}
		// An aborted run takes its still-running query calls with it: the
		// calls never complete, so their cards settle as canceled here the
		// way the tool cards do below them (Renderer.FinalizePendingTools).
		return EventResult{Frames: r.cancelInFlightQueryCards(r.activeRunID, "")}
	case TransportRetryMsg:
		if m.turn.isWithdrawn() {
			return EventResult{}
		}
		agentID := strings.TrimSpace(m.AgentID)
		// The dead attempt's buffered text goes and run.go withdraws its
		// live blocks on every notice, Cleared included: at exhaustion the
		// final dead attempt only ever gets Cleared, and on success the
		// notice lands before the retried stream's first token, when the
		// buffers are already empty — a no-op.
		if buf := r.agentBuf(agentID); buf != nil {
			buf.assistant.Reset()
			buf.reasoning.Reset()
		}
		if m.Cleared {
			if r.tracker != nil {
				r.tracker.ClearTransportRetry(agentID)
			}
			return EventResult{}
		}
		if r.tracker != nil {
			r.tracker.ObserveTransportRetry(agentID, m.Retry, m.Total, m.Wait, m.Status)
		}
		return EventResult{}
	case ResponseNoticeMsg:
		agentID := strings.TrimSpace(m.AgentID)
		// A line about the response itself: an answer finished from what
		// completed reads as an error frame with a title, a retry without
		// streaming as a plain system line. Both are final — nothing of the
		// response they describe is still coming.
		if m.Kind == string(llm.ResponseNoticeIncomplete) {
			return EventResult{Frames: r.withFlushedBuffers(r.agentBuf(agentID), Frame{Kind: FrameError, Title: "Response incomplete", Content: m.Text, AgentID: agentID, Final: true})}
		}
		return EventResult{Frames: r.withFlushedBuffers(r.agentBuf(agentID), Frame{Kind: FrameSystem, Content: m.Text, AgentID: agentID, Final: true})}
	case GoalStartedMsg:
		if r.tracker != nil {
			r.tracker.ObserveGoalRound(1)
		}
		return EventResult{Frames: r.withFlushedBuffers(r.agentBuf(""), goalStartedFrame(m.RunID, m.Objective))}
	case GoalRoundStartedMsg:
		if r.tracker != nil {
			r.tracker.ObserveGoalRound(m.Round)
		}
		// The round's answer is its own block: whatever the last round said is
		// closed here, so rounds never run together into one paragraph.
		return EventResult{Frames: r.withFlushedBuffers(r.agentBuf(""), goalRoundFrame(m.RunID, m.Round, m.Why, m.CheckAgentID))}
	case GoalCompletedMsg:
		if r.tracker != nil {
			r.tracker.ObserveGoalRound(0)
		}
		return EventResult{Frames: r.withFlushedBuffers(r.agentBuf(""), goalCompletedFrame(m.RunID, m.Payload))}
	case ContextCompactingMsg:
		card := &compactionCard{agentID: strings.TrimSpace(m.AgentID), tokensBefore: m.TokensBefore}
		if r.compactions == nil {
			r.compactions = make(map[string]*compactionCard)
		}
		r.compactions[m.CompactionID] = card
		return EventResult{Frames: r.withFlushedBuffers(r.agentBuf(card.agentID), r.runningCompactionFrame(m.CompactionID, card))}
	case ContextCompactProgressMsg:
		card := r.compactions[m.CompactionID]
		if card == nil {
			// The card's start was drawn before this reducer existed — a
			// surface that attached mid-compaction — so the progress starts it.
			card = &compactionCard{agentID: strings.TrimSpace(m.AgentID)}
			if r.compactions == nil {
				r.compactions = make(map[string]*compactionCard)
			}
			r.compactions[m.CompactionID] = card
		}
		card.percent, card.phase = m.Percent, m.Phase
		return EventResult{Frames: []Frame{r.runningCompactionFrame(m.CompactionID, card)}}
	case ContextCompactFailedMsg:
		delete(r.compactions, m.CompactionID)
		agentID := strings.TrimSpace(m.AgentID)
		ended := Frame{
			Kind: FrameMemoryCompact, StepID: compactionStepID(m.CompactionID), AgentID: agentID,
			RunID: r.activeRunID, Final: true, Title: compactTitleFailed, Content: strings.TrimSpace(m.Error),
		}
		if m.Cancelled {
			ended.Title, ended.Content = compactTitleCancelled, ""
		}
		return EventResult{Frames: r.withFlushedBuffers(r.agentBuf(agentID), ended)}
	case ContextCompactedMsg:
		p := m.Payload
		delete(r.compactions, p.CompactionID)
		agentID := strings.TrimSpace(p.AgentID)
		// The payload's duration is the engine's reading ("1m 32s"), which
		// carries spaces Go's own parser does not know; the engine reads it
		// back the one way it wrote it.
		duration, _ := tool.ParseDuration(p.Duration)
		banner := Frame{
			Kind:    FrameMemoryCompact,
			StepID:  compactionStepID(p.CompactionID),
			AgentID: agentID,
			RunID:   r.activeRunID,
			Final:   true,
			Title:   compactTitleDone,
			Summary: assembly.FormatCompactBanner(p, duration),
			Content: assembly.FormatCompactOutput(p),
		}
		frames := r.withFlushedBuffers(r.agentBuf(agentID), banner)
		if p.Strategy == "local" {
			frames = append(frames, Frame{Kind: FrameSystem, Title: "warning", Content: assembly.WarningMessage, AgentID: agentID, RunID: r.activeRunID, Final: true})
		}
		return EventResult{Frames: frames}
	case TokenBudgetUpdatedMsg:
		// A budget tagged with an agent is that subagent's own gauge; it
		// belongs to that subagent's view footer, never to the conversation's.
		stats := composerTokenStatsFromBudget(m)
		return EventResult{ComposerTokenStats: &stats, ComposerTokenStatsAgent: strings.TrimSpace(m.AgentID)}
	case SessionRateUpdatedMsg:
		if !(m.Rate > 0) {
			return EventResult{}
		}
		rate := m.Rate
		return EventResult{SessionOutputRate: &rate}
	case SubagentRateUpdatedMsg:
		agentID := strings.TrimSpace(m.AgentID)
		if !(m.Rate > 0) || agentID == "" {
			return EventResult{}
		}
		rate := m.Rate
		return EventResult{SessionOutputRate: &rate, SessionOutputRateAgent: agentID}
	case PlanUpdatedMsg:
		// A subagent's plan is its own: it belongs in that subagent's view, its
		// progress belongs on that view's working line, and the composer's
		// progress line keeps tracking the conversation's plan rather than
		// being overwritten by a worker's checklist.
		agentID := strings.TrimSpace(m.Payload.AgentID)
		if r.tracker != nil {
			if agentID == "" {
				r.tracker.ObservePlanProgress(m.Payload.Completed, m.Payload.Total)
			} else {
				r.tracker.ObserveAgentPlanProgress(agentID, m.Payload.Completed, m.Payload.Total)
			}
		}
		frame := Frame{Kind: FramePlan, Title: planTitle(m.Payload), Content: planText(m.Payload), RunID: r.activeRunID, Final: true, AgentID: agentID}
		return EventResult{Frames: r.withFlushedBuffers(r.agentBuf(agentID), frame)}
	case SubagentInputDeliveredMsg:
		// A message reached this subagent's model: it belongs in that
		// subagent's own view, the way a delivered steer is one in the
		// conversation. It never appears in the primary transcript. Whose
		// message it is decides the card: the person's own words are a user
		// message, while a peer letter draws the sender's card — the one
		// peerOriginCard defines for every surface — rather than the person's,
		// and rather than the envelope it travelled in.
		text := strings.TrimSpace(m.Text)
		agentID := strings.TrimSpace(m.AgentID)
		if text == "" || agentID == "" {
			return EventResult{}
		}
		// A message reaching the model is what resumes a paused execution.
		if r.tracker != nil {
			r.tracker.ObserveAgentPaused(agentID, false)
		}
		// The roster row says what the execution is doing, and it is working
		// again: the row a pause marked "paused" goes back to "running" with
		// the message that resumed it.
		r.updateSubagentStatus(agentID, "running")
		frame := Frame{
			Kind:    FrameUser,
			Title:   "you",
			Content: text,
			RunID:   strings.TrimSpace(m.RunID),
			AgentID: agentID,
			Final:   true,
			Anchor:  strings.TrimSpace(m.Origin) == "",
		}
		if drawn, ok := peerOriginCard(m.Origin, text); ok {
			frame = Frame{
				Kind:         FrameSystem,
				Title:        drawn.Title,
				Content:      drawn.Content,
				MarkdownBody: drawn.MarkdownBody,
				Marker:       drawn.Marker,
				RunID:        strings.TrimSpace(m.RunID),
				AgentID:      agentID,
				Final:        true,
			}
		}
		frames := []Frame{frame}
		return EventResult{Frames: append(frames, r.setCardTaskPaused(agentID, false)...)}
	case SubagentPausedMsg:
		// The user interrupted this subagent from its view and it now waits
		// for them: what it was saying is sealed where it stopped, and its
		// view says so, the way the conversation's view does when its own run
		// is interrupted.
		agentID := strings.TrimSpace(m.AgentID)
		if agentID == "" {
			return EventResult{}
		}
		if r.tracker != nil {
			r.tracker.ObserveAgentPaused(agentID, true)
		}
		// The execution is not working — it is waiting for the user — and the
		// roster row is the only place outside its own view that says so: a row
		// still reading "running" leaves the reader unable to tell the subagent
		// that needs them from the ones that are busy.
		r.updateSubagentStatus(agentID, "paused")
		frame := Frame{Kind: FrameStatus, Title: subagentPausedLine, RunID: firstNonEmpty(strings.TrimSpace(m.RunID), r.activeRunID), AgentID: agentID, Final: true}
		frames := r.withFlushedBuffers(r.agentBuf(agentID), frame)
		return EventResult{Frames: append(frames, r.setCardTaskPaused(agentID, true)...)}
	case SubagentSpawnedMsg:
		if r.tracker != nil {
			r.tracker.ObserveAgent(strings.TrimSpace(m.AgentID), strings.TrimSpace(m.ExecutionID), m.Timestamp)
		}
		r.upsertSubagentRoster(m.AgentID, m.AgentType, m.Title, m.Task, "running", m.ExecutionID)
		// The dispatching agent's prompt opens the subagent's own view, ahead of
		// anything the subagent produces, so that view reads as a conversation
		// from its first line.
		frames := r.subagentPromptFrames(m)
		// A goal's check belongs to the goal: the round or closing line it
		// produces opens its view, so it draws no card of its own.
		if strings.TrimSpace(m.AgentType) == run.GoalEvaluatorSubagentType {
			if r.tracker != nil {
				r.tracker.ObserveGoalEvaluator(true)
			}
			return EventResult{Frames: frames}
		}
		// Exact binding first: the dispatching call's id and the task's index
		// in it. A dispatch the transcript cannot account for — a runtime
		// dispatch, an unmigrated old send — opens a card of its own keyed by
		// its execution, which the spawn's own re-delivery finds again.
		if fs, _ := r.fanoutTaskForLifecycle(m.ParentToolCallID, m.TaskIndex); fs != nil {
			r.bindFanoutTaskToSpawn(fs, m.TaskIndex, m)
			return EventResult{Frames: append(frames, r.emitFanoutFrame(fs))}
		}
		stepID := standaloneExecStepID(m.ExecutionID, m.TaskID)
		fs := r.findFanoutByStepID(stepID)
		if fs == nil {
			fs = &fanoutState{
				StepID: stepID,
				Verb:   "run",
				RunID:  r.activeRunID,
				Tasks: []FanoutTaskState{{
					Title: firstNonEmpty(strings.TrimSpace(m.Title),
						tool.SubagentTaskTitle("", strings.TrimSpace(m.Task)),
						strings.TrimSpace(m.AgentType)),
					SubagentType: strings.TrimSpace(m.AgentType),
					Status:       "waiting",
				}},
			}
			if r.fanoutStates == nil {
				r.fanoutStates = make(map[string]*fanoutState)
			}
			r.fanoutStates[stepID] = fs
		}
		r.bindFanoutTaskToSpawn(fs, 0, m)
		return EventResult{Frames: append(frames, r.emitFanoutFrame(fs))}
	case SubagentEndedMsg:
		status := strings.TrimSpace(m.Status)
		if status == "" {
			status = "done"
		}
		endStatus := status
		switch endStatus {
		case "cancelled", "interrupted":
			// The two stops keep their own names: neither is a failure, and the
			// card, the tally and the agent's own view all say which it was.
		default:
			if endStatus == "failed" || strings.TrimSpace(m.Error) != "" {
				endStatus = "failed"
			} else {
				endStatus = "done"
			}
		}
		agentID := strings.TrimSpace(m.AgentID)
		if agentID == "" {
			agentID = strings.TrimSpace(m.TaskID)
		}
		r.removeSubagentRoster(agentID)
		// Flush buffered assistant/reasoning text as AgentID-tagged final
		// frames so the subagent's per-agent view retains its full transcript
		// (these route only to perAgentVM, never the primary surface).
		buf := r.agentBuf(agentID)
		hadStreamedAnswer := buf.sawAssistant
		flushed := r.flushBufferedText(buf, m.Timestamp)
		if !hadStreamedAnswer && strings.TrimSpace(m.Output) != "" {
			flushed = append(flushed, Frame{Kind: FrameAssistant, Content: strings.TrimSpace(m.Output), RunID: r.activeRunID, AgentID: agentID, Final: true})
		}
		buf.sawAssistant = false
		// The closing frames belong to the subagent's own view; the card is
		// the conversation's account of the same event. Both are needed: a
		// user who opens the agent to read what happened must find the ending
		// there, not only on the card they clicked to get in.
		if r.tracker != nil {
			r.tracker.ObserveAgentEnded(agentID, m.Timestamp)
			// The ended event persists the first-token wait alongside its finish:
			// a replay has no push-only first_token event to observe, so it reads
			// the wait back from here. Live carries the same value it already
			// fed, and the tracker keeps the first write either way.
			r.tracker.ObserveAgentFirstToken(agentID, m.FirstToken)
		}
		closing := r.subagentClosingFrames(agentID, m)
		closing = append(closing, r.subagentWorkedFrames(agentID)...)
		if strings.TrimSpace(m.AgentType) == run.GoalEvaluatorSubagentType {
			if r.tracker != nil {
				r.tracker.ObserveGoalEvaluator(false)
			}
			return EventResult{Frames: append(flushed, closing...)}
		}
		// The card task this end settles: the one its dispatching call names,
		// else the one this agent's execution was bound to. An end whose start
		// was never seen (a replay window that begins mid-execution) closes a
		// card of its own, already ended.
		fs, task := r.fanoutTaskForLifecycle(m.ParentToolCallID, m.TaskIndex)
		if task == nil {
			fs, task = r.cardTaskOf(agentID)
		}
		if task == nil {
			stepID := standaloneExecStepID(m.ExecutionID, m.TaskID)
			fs = r.findFanoutByStepID(stepID)
			if fs == nil {
				fs = &fanoutState{
					StepID: stepID,
					Verb:   "run",
					RunID:  r.activeRunID,
					Tasks: []FanoutTaskState{{
						Title:        firstNonEmpty(strings.TrimSpace(m.AgentType), "(empty task)"),
						SubagentType: strings.TrimSpace(m.AgentType),
						AgentID:      agentID,
						ExecutionID:  strings.TrimSpace(m.ExecutionID),
					}},
				}
				if r.fanoutStates == nil {
					r.fanoutStates = make(map[string]*fanoutState)
				}
				r.fanoutStates[stepID] = fs
			}
			task = &fs.Tasks[0]
		}
		settleFanoutTaskOnEnd(task, m, endStatus)
		card := r.emitFanoutFrame(fs)
		// The event's own clock settles everything this end touches: a task
		// with no start of its own (a dispatch never bound) still knows when
		// it stopped, and the rows following this execution end at that time.
		ended := m.FinishedAt
		if ended.IsZero() {
			ended = m.Timestamp
		}
		executionKey := firstNonEmpty(strings.TrimSpace(m.ExecutionID), agentID)
		if executionKey != "" {
			if r.endedExecutions == nil {
				r.endedExecutions = make(map[string]endedExecution)
			}
			r.endedExecutions[executionKey] = endedExecution{status: endStatus, at: ended}
		}
		// The query rows that reported this execution end with it, and the
		// agent's own in-flight query calls are canceled by its end.
		extra := r.settleQueryRowsOnExecutionEnd(executionKey, endStatus, ended)
		extra = append(extra, r.cancelInFlightQueryCards("", agentID)...)
		r.dropCardTaskOfAgent(agentID)
		return EventResult{Frames: append(append(append(flushed, closing...), card), extra...)}
	case PlanReviewStartedMsg:
		fs := r.openPlanReviewCard(m.ReviewID, m.Provider, m.Model, m.CatalogProvider)
		return EventResult{Frames: []Frame{r.emitFanoutFrame(fs)}}
	case PlanReviewReviewedMsg:
		fs := r.openPlanReviewCard(m.ReviewID, m.Provider, m.Model, m.CatalogProvider)
		task := &fs.Tasks[0]
		outcome := strings.TrimSpace(m.Outcome)
		switch outcome {
		case "done":
			if !fanoutTaskTerminal(task.Status) {
				task.Status = "done"
			}
		case "stopped":
			if !fanoutTaskTerminal(task.Status) {
				// The review was stopped before its reviewer started; once
				// one ran, its own ended event settles the task.
				fs.CallStatus = "canceled"
			}
		default: // "failed", "timed_out"
			if fanoutTaskTerminal(task.Status) {
				// The reviewer ran and ended; this only adds the review's own
				// account of why it did not produce one.
				task.Error = firstNonEmpty(strings.TrimSpace(m.Error), task.Error)
				break
			}
			// The reviewer never started: the request itself is what failed,
			// and the card says so without naming a subject.
			fs.CallError = strings.TrimSpace(m.Error)
			task.Status = "failed"
		}
		return EventResult{Frames: []Frame{r.emitFanoutFrame(fs)}}
	case SessionSwitchedMsg:
		frames := []Frame{}
		content := sessionSummary(m)
		// The reply a switched command produced is carried here — the
		// standalone NewMessageMsg for it was suppressed in the surface — so
		// exactly one frame carries it, and only after the switch succeeds
		// (the main loop holds EventResult frames until then).
		if reason := strings.TrimSpace(m.Reason); reason != "" && reason != content {
			content = reason
		}
		if !suppressStatusFrame("session switched", content) {
			frames = append(frames, Frame{Kind: FrameStatus, Title: "session switched", Content: content})
		}
		return EventResult{
			Frames:          frames,
			SwitchSessionID: strings.TrimSpace(m.SessionID),
		}
	// A picker a command asked for opens at once; it needs no line of its
	// own announcing it.
	case SessionSelectionRequestedMsg:
		return EventResult{RequestSessionSelect: true}
	case SlashPickerRequestedMsg:
		return EventResult{RequestPicker: m.Picker}
	case PermissionManagementRequestedMsg:
		return EventResult{RequestPermissionMgmt: true}
	case SkillSelectionRequestedMsg:
		return EventResult{RequestSkillSelect: true}
	case QuitRequestedMsg:
		return EventResult{
			Frames:        []Frame{{Kind: FrameStatus, Title: "quit", Content: strings.TrimSpace(m.Reason), Final: true}},
			QuitRequested: true,
		}
	default:
		return EventResult{}
	}
}

// subagentPromptFrames renders the dispatching agent's prompt in the
// subagent's own view. New writes deduplicate by execution identity, not prompt
// text: repeating the same continue instruction is still a distinct message.
func (r *Reducer) subagentPromptFrames(m SubagentSpawnedMsg) []Frame {
	agentID := strings.TrimSpace(m.AgentID)
	task := strings.TrimSpace(m.Task)
	if agentID == "" || task == "" {
		return nil
	}
	if r.lastAgentPrompt == nil {
		r.lastAgentPrompt = make(map[string]string)
	}
	promptKey := agentID + "\x00" + strings.TrimSpace(m.ExecutionID)
	if strings.TrimSpace(m.ExecutionID) == "" {
		// Legacy notifications had no execution id. Text is the only available
		// best-effort retransmission key for those records.
		promptKey = agentID + "\x00legacy\x00" + task
	}
	if r.lastAgentPrompt[promptKey] == task {
		return nil
	}
	r.lastAgentPrompt[promptKey] = task
	return []Frame{{
		Kind:    FrameUser,
		Content: task,
		RunID:   r.activeRunID,
		AgentID: agentID,
		Final:   true,
	}}
}

func (r *Reducer) upsertSubagentRoster(agentID, agentType, title, task, status, runID string) {
	if r == nil {
		return
	}
	id := strings.TrimSpace(agentID)
	if id == "" {
		return
	}
	if r.agentRoster == nil {
		r.agentRoster = make(map[string]AgentRosterRow)
	}
	if _, seen := r.agentRoster[id]; !seen {
		r.agentRosterOrder = append(r.agentRosterOrder, id)
	}
	label := strings.TrimSpace(agentType)
	if label == "" {
		label = "subagent"
	}
	row := r.agentRoster[id]
	row.ID = id
	row.Kind = "subagent"
	row.Label = label
	if t := strings.TrimSpace(title); t != "" {
		row.Title = t
	}
	if t := strings.TrimSpace(task); t != "" {
		row.Task = t
	}
	// The run the execution runs in is what names it among the conversation's
	// subagents: the session's own roster lists the same subagent by that run
	// (the registry row carries it), so the row that says which agent it is
	// has to carry it too — otherwise the two are two names for one
	// subagent, and the roster lists it twice (plan 472).
	if rid := strings.TrimSpace(runID); rid != "" {
		row.RunID = rid
	}
	if nextStatus := strings.TrimSpace(status); nextStatus != "" {
		row.Status = nextStatus
	}
	if row.Status == "" {
		row.Status = "running"
	}
	r.agentRoster[id] = row
}

func (r *Reducer) updateSubagentStatus(agentID, status string) {
	if r == nil || r.agentRoster == nil {
		return
	}
	id := strings.TrimSpace(agentID)
	row, ok := r.agentRoster[id]
	if !ok {
		return
	}
	row.Status = strings.TrimSpace(status)
	r.agentRoster[id] = row
}

func (r *Reducer) formatWorkedStatusTitle(workDuration time.Duration, runID string) string {
	parts := []string{workedForLabel(workDuration)}
	if r != nil && r.tracker != nil {
		snapshot := r.tracker.SnapshotRun(runID)
		if counters := formatWorkingCounters(snapshot); counters != "" {
			parts = append(parts, counters)
		}
	}
	parts = append(parts, workedCompletionTime(time.Now()))
	return strings.Join(parts, " ")
}

// workedCompletionTime renders the local wall-clock minute at which a run
// closed. A "Worked for" line says how long the turn took and what it spent;
// the hour it finished in is the one fact about the moment that neither of
// those figures carries, and the next line down the transcript may start hours
// later.
func workedCompletionTime(t time.Time) string {
	return t.Format("15:04")
}

// workedForPrefix opens the line that closes a run — live, replayed and in a
// subagent's own view. The plan drawer's transcript entry is recognised by it.
const workedForPrefix = "Worked for "

// workedForLabel renders a finished run's duration. The renderer paints a
// status whose title starts with it as a full-width rule, which is what closes
// a transcript.
func workedForLabel(elapsed time.Duration) string {
	return workedForPrefix + formatElapsedDuration(elapsed)
}

// firstTokenLabel and formatFirstTokenDuration were removed with the TUI's
// display of the first-token wait: the working and worked-for lines no longer
// carry it. The measurement itself (tracker counters, FirstTokenMsg, the
// persisted RunWorkedLine) stays — the web surface still renders it.

// formatThoughtDurationLabel renders the elapsed thinking time for the "Thought"
// disclosure header, e.g. "Thought for 1m 10s". Returns empty when elapsed is
// zero or negative so the header falls back to plain "Thought".
func formatThoughtDurationLabel(elapsed time.Duration) string {
	if elapsed <= 0 {
		return ""
	}
	return "Thought for " + formatElapsedDuration(elapsed)
}

// formatElapsedDuration renders a duration as "42s", "9m 09s", or "1h 02m 03s".
// Sub-second durations round up to 1s so the label never reads "0s"; a
// duration that is not positive reads nothing — a negative elapsed used to
// spell itself "-5s". The shape is the engine's (tool.FormatWorkingElapsed),
// so this line and a card's clock cannot drift apart.
func formatElapsedDuration(elapsed time.Duration) string {
	if elapsed <= 0 {
		return ""
	}
	if elapsed < time.Second {
		elapsed = time.Second
	}
	return tool.FormatWorkingElapsed(elapsed)
}

func suppressStatusFrame(title, content string) bool {
	title = strings.ToLower(strings.TrimSpace(title))
	content = strings.ToLower(strings.TrimSpace(content))
	switch title {
	case "run started", "run ended", "token budget", "context compacted", "stream reset":
		return true
	}
	if strings.Contains(content, "input tokens updated") {
		return true
	}
	return false
}

func (r *Reducer) reduceMessage(msg Message) []Frame {
	switch msg.Kind {
	case MsgKindAssistant:
		// Assistant messages arrive as incremental chunks during a run, and the
		// answer has to appear as it streams rather than all at once when the
		// run ends. Same technique as reasoning below: accumulate, then emit the
		// FULL accumulated text as a live (non-final) frame so the renderer
		// re-wraps and redraws one block in place. Emitting the delta alone
		// would print one fragment per line.
		//
		// The buffer is still what flushBufferedText seals into the final frame,
		// which replaces this live block rather than adding a second one.
		content := strings.ReplaceAll(msg.Content, "\r", "")
		if content == "" {
			return nil
		}
		agentID := strings.TrimSpace(msg.AgentID)
		// Subagent assistant text (including fanout tasks) buffers under its own
		// AgentID key; flushed on SubagentEndedMsg to the per-agent view.
		buf := r.agentBuf(agentID)
		out := r.flushReasoningFinal(buf, msg.Timestamp)
		buf.assistant.WriteString(content)
		buf.sawAssistant = true
		text := strings.TrimSpace(buf.assistant.String())
		if text == "" {
			return out
		}
		runID := r.activeRunID
		if rid := strings.TrimSpace(msg.RunID); rid != "" {
			runID = rid
		}
		return append(out, Frame{
			Kind:    FrameAssistant,
			Content: text,
			RunID:   runID,
			AgentID: agentID,
		})
	case MsgKindReasoning:
		content := strings.ReplaceAll(msg.Content, "\r", "")
		if content == "" {
			return nil
		}
		agentID := strings.TrimSpace(msg.AgentID)
		buf := r.agentBuf(agentID)
		// A block of one kind ends when a block of the other kind starts, in
		// either direction; the tool frame that usually sits between them is
		// not what ends the text. Sealing the streamed answer here is what
		// keeps the next text block its own block instead of a repeat of
		// everything said so far.
		out := r.flushAssistantFinal(buf)
		runID := r.activeRunID
		if rid := strings.TrimSpace(msg.RunID); rid != "" {
			runID = rid
		}
		// A replayed reasoning row is a whole block already and carries its own
		// duration: seal it into the final frame now instead of buffering it as
		// a live delta, which would derive the duration from the row's
		// second-precision created_at (the same second for every row of a turn,
		// so it never reads a nonzero elapsed).
		if msg.Duration > 0 {
			return append(out, Frame{
				Kind:     FrameThinking,
				Content:  strings.TrimSpace(content),
				RunID:    runID,
				AgentID:  agentID,
				Final:    true,
				Duration: msg.Duration,
			})
		}
		if buf.reasoning.Len() == 0 {
			buf.reasoningStartedAt = msg.Timestamp
			if buf.reasoningStartedAt.IsZero() {
				buf.reasoningStartedAt = time.Now()
			}
		}
		buf.reasoning.WriteString(content)
		text := strings.TrimSpace(buf.reasoning.String())
		if text == "" {
			return out
		}
		// Pass the full accumulated reasoning as Content (not just this delta)
		// so the renderer re-wraps and redraws the whole thinking block. Sending
		// only the delta makes token-level streaming print one fragment per line.
		return append(out, Frame{
			Kind:    FrameThinking,
			Content: text,
			RunID:   runID,
			AgentID: agentID,
		})
	case MsgKindUser:
		buf := r.agentBuf("")
		frame := r.buildFrame(FrameUser, "you", msg)
		frame.Anchor = true
		return r.withFlushedBuffers(buf, frame, msg.Timestamp)
	case MsgKindTool:
		// The hidden calls' facts are collected first, before any card
		// decision can drop them: a delivered call hands its rows to the
		// turn's deliverables group, and the turn's diff counts are read from
		// the settled bodies of the conversation's own tool calls.
		if strings.TrimSpace(msg.AgentID) == "" {
			if len(msg.ToolMeta.Deliverables) > 0 {
				r.pendingDeliverables = appendDeliverables(r.pendingDeliverables, msg.ToolMeta.Deliverables)
			}
			r.collectTurnDiffs(msg)
		}
		// The exit-plan gate's wait and a wait abandoned before it resolved
		// hold no card on any surface (tool.ToolStepHoldsNoCard): the gate's
		// wait lives in its approval prompt. A present_files call draws its
		// card — as its head alone (tool.ToolStepHeadOnly), the delivery's
		// account being the turn's group. Every tool message reaches the
		// transcript through here — the main agent's own step hook, the
		// published-event funnel, replay — so this is the one place the rule
		// is applied. The call still ends the response that preceded it, so
		// the streamed text is sealed exactly as a drawn card would have
		// sealed it.
		if tool.ToolStepHoldsNoCard(firstNonEmpty(msg.ToolName, msg.ToolMeta.ToolName), msg.ToolMeta.Status, msg.ToolMeta.DenyFeedback) {
			return r.flushBufferedText(r.agentBuf(strings.TrimSpace(msg.AgentID)), msg.Timestamp)
		}
		// A call a stop settled as canceled with nothing to say draws no card
		// either (tool.StoppedCardSaysNothing): the surface's own stop line
		// already said it. Two messages that reach this funnel are not this
		// rule's business and name no subject by design — a subagent_* call,
		// whose card is the task row built below from the facts on its meta,
		// and an approval, which moves the roster row and draws nothing.
		if msg.ToolMeta.SubagentCall == nil &&
			!strings.EqualFold(strings.TrimSpace(msg.ToolMeta.Category), "approval") {
			if facts, ok := tool.ParseCardFacts(msg.Facts); ok && tool.StoppedCardSaysNothingFacts(facts) {
				return r.flushBufferedText(r.agentBuf(strings.TrimSpace(msg.AgentID)), msg.Timestamp)
			}
		}
		stepID := strings.TrimSpace(msg.StepID)
		outputKey := liveToolOutputKey(msg)
		if msg.ToolOutputDelta {
			if r.toolOutput == nil {
				r.toolOutput = make(map[string]string)
			}
			r.toolOutput[outputKey] = appendLiveToolOutput(r.toolOutput[outputKey], msg.Content)
			msg.Content = r.toolOutput[outputKey]
		} else if msg.ToolPhase == event.RunEventToolStarted {
			delete(r.toolOutput, outputKey)
		} else if msg.ToolPhase == event.RunEventToolCompleted ||
			!strings.EqualFold(strings.TrimSpace(msg.ToolMeta.Status), "running") {
			delete(r.toolOutput, outputKey)
		}
		if r.tracker != nil && !msg.ToolOutputDelta {
			r.tracker.ObserveToolStep(strings.TrimSpace(msg.AgentID), stepID, strings.TrimSpace(msg.ToolName), strings.TrimSpace(msg.FilePath))
		}
		toolName := strings.TrimSpace(msg.ToolName)
		// A subagent_* call is a card, whatever its verb and whoever called it —
		// a nested dispatch from inside a subagent included. The facts on the
		// meta are the card; a call with no task facts yet (subagent_list at its
		// start) draws the header alone.
		if msg.ToolMeta.SubagentCall != nil {
			return r.handleSubagentToolMessage(msg)
		}
		agentID := strings.TrimSpace(msg.AgentID)
		if agentID != "" && strings.EqualFold(strings.TrimSpace(msg.ToolMeta.Category), "approval") {
			decision := strings.ToLower(strings.TrimSpace(msg.ToolMeta.Status))
			switch decision {
			case "waiting approval", "pending":
				r.updateSubagentStatus(agentID, "waiting_approval")
			case "cancelled":
				r.updateSubagentStatus(agentID, "cancelled")
			case "error", "expired":
				r.updateSubagentStatus(agentID, "failed")
			default:
				r.updateSubagentStatus(agentID, "running")
			}
			// An approval is the gate on a call, not a call of its own. It moves
			// the roster row and nothing else: the subagent's view already shows
			// the gated call as running, and the answer arrives there as the same
			// "✔ You approved …" confirmation the conversation gets for its own
			// approvals. A card of its own carried no tool name or input, so it
			// painted a nameless "Ran" block beside the call it was gating.
			return nil
		}
		// A subagent's own tool calls fold into the card task its execution is
		// bound to. Emit AgentID-tagged FrameTool for the per-agent view, then
		// re-emit the card for the surface that shows it. The card's third layer
		// names the call by the same frame's header, so the two surfaces read the
		// same words about it.
		if fs, task := r.cardTaskOf(agentID); task != nil {
			frame := r.buildFrame(FrameTool, toolName, msg)
			appendFanoutTaskTool(task, stepID, fanoutToolLabel(frame))
			frames := r.withFlushedBuffers(r.agentBuf(agentID), frame, msg.Timestamp)
			return append(frames, r.emitFanoutFrame(fs))
		}
		buf := r.agentBuf(agentID)
		return r.withFlushedBuffers(buf, r.buildFrame(FrameTool, toolName, msg), msg.Timestamp)
	case MsgKindError:
		buf := r.agentBuf("")
		return r.withFlushedBuffers(buf, r.buildFrame(FrameError, firstNonEmpty(msg.Title, "error"), msg), msg.Timestamp)
	case MsgKindPlan:
		buf := r.agentBuf("")
		return r.withFlushedBuffers(buf, r.buildFrame(FramePlan, "plan", msg), msg.Timestamp)
	default:
		buf := r.agentBuf("")
		return r.withFlushedBuffers(buf, r.buildFrame(FrameSystem, firstNonEmpty(msg.Title, "system"), msg), msg.Timestamp)
	}
}

// subagentPausedLine is what a subagent's view says where the user
// interrupted it: it stopped, and the next move is the user's.
const subagentPausedLine = "Interrupted waiting for your message"

// subagentPausedCardLine is the same pause on the task row of the card that
// dispatched the subagent.
const subagentPausedCardLine = "waiting for your message"

// The two lines that close a stopped subagent's own view, one per ending. A
// stop reaches a subagent from the roster, from cancel-all, from
// subagent_close, or from the dispatching turn ending above it, and the ended
// event does not say which — so neither line may claim the user pressed
// anything. They take the conversation's actorless stop wording
// (interruptStoppedRunLine) rather than its "You stopped this run". The roster
// answers the press itself where the press happened.
const (
	subagentStoppedLine     = "Run stopped"
	subagentInterruptedLine = "Run interrupted"
)

// setCardTaskPaused marks the card task bound to agentID paused or resumed and
// returns the card redrawn, or nothing when no running task follows it.
func (r *Reducer) setCardTaskPaused(agentID string, paused bool) []Frame {
	fs, task := r.cardTaskOf(agentID)
	if task == nil || task.Paused == paused || fanoutTaskTerminal(task.Status) {
		return nil
	}
	task.Paused = paused
	return []Frame{r.emitFanoutFrame(fs)}
}

// subagentClosingFrames renders how a subagent's run ended, tagged with its
// roster key so it lands in that subagent's own view.
//
// Without it a failed subagent's view simply stops after its last assistant
// message: the reason it stopped lives only on the fanout card or the
// lifecycle card in the primary transcript, which is the one place a user who
// has just opened the agent to find out what went wrong is not looking. A run
// that ended cleanly needs no such frame — its own final answer is the ending.
func (r *Reducer) subagentClosingFrames(agentID string, m SubagentEndedMsg) []Frame {
	agentID = strings.TrimSpace(agentID)
	errText := strings.TrimSpace(m.Error)
	status := strings.ToLower(strings.TrimSpace(m.Status))
	if agentID == "" {
		return nil
	}
	// A stop closes the view with the quiet line the web drawer draws
	// (RunStoppedLine): its word, and the reason beside it when there is one.
	// It is a status, not an error — nothing went wrong that the user must fix.
	if status == "cancelled" || status == "interrupted" {
		title := subagentStoppedLine
		content := errText
		if status == "interrupted" {
			title = subagentInterruptedLine
		} else {
			// A cancelled run's error field carries the engine's status word
			// ("cancelled"), which is a state name and not a reason. The web
			// drawer draws the same stop with no reason (RunStoppedLine), and a
			// reason belongs on this line only when there is a real one.
			content = ""
		}
		return []Frame{{
			Kind:    FrameStatus,
			Title:   title,
			Content: content,
			RunID:   r.activeRunID,
			AgentID: agentID,
			Final:   true,
		}}
	}
	if errText == "" && status != "failed" {
		return nil
	}
	content := errText
	if content == "" {
		content = "The subagent stopped before it produced an answer."
	}
	return []Frame{{
		Kind:    FrameError,
		Title:   "subagent failed",
		Content: content,
		RunID:   r.activeRunID,
		AgentID: agentID,
		Final:   true,
	}}
}

// subagentWorkedFrames closes a subagent's own view the way the turn-final
// status closes the conversation's: how long that agent worked and what it
// spent doing so. It is that view's only account of its own run — the footer
// names the agent, and the live "Working" line is gone the moment the run ends
// — so unlike the conversation's, it is not suppressed for a short run. Empty
// for an agent whose start was never observed, because there is nothing true to
// say about one.
func (r *Reducer) subagentWorkedFrames(agentID string) []Frame {
	if r == nil || r.tracker == nil || strings.TrimSpace(agentID) == "" {
		return nil
	}
	snap, ok := r.tracker.SnapshotAgentRun(agentID)
	if !ok {
		return nil
	}
	title := workedForLabel(snap.Elapsed)
	if counters := formatWorkingCounters(snap.Counters); counters != "" {
		title += " " + counters
	}
	// The minute the run closed is the tracker's own clock for an ended run
	// — a replay paints runs that finished long before, and now would stamp
	// the resume, not the run — and the live path's now while it runs (the
	// two are the same moment there).
	completion := time.Now()
	if snap.Ended && !snap.EndedAt.IsZero() {
		completion = snap.EndedAt.Local()
	}
	title += " " + workedCompletionTime(completion)
	return []Frame{{
		Kind:    FrameStatus,
		Title:   title,
		RunID:   r.activeRunID,
		AgentID: agentID,
		Final:   true,
	}}
}

// buildFrame assembles a Frame from a Message.
func (r *Reducer) buildFrame(kind FrameKind, title string, msg Message) Frame {
	runID := r.activeRunID
	if rid := strings.TrimSpace(msg.RunID); rid != "" {
		runID = rid
	}
	stepID := strings.TrimSpace(msg.StepID)
	summary := strings.TrimSpace(msg.Summary)
	f := Frame{
		Kind:            kind,
		Title:           title,
		Content:         strings.TrimSpace(msg.Content),
		StepID:          stepID,
		RunID:           runID,
		Final:           true,
		AgentID:         strings.TrimSpace(msg.AgentID),
		Summary:         summary,
		ToolMeta:        msg.ToolMeta,
		FilePath:        strings.TrimSpace(msg.FilePath),
		Duration:        msg.Duration,
		StreamingOutput: msg.ToolOutputDelta,
		RetainAsHistory: msg.RetainAsHistory,
		MarkdownBody:    msg.MarkdownBody,
		Marker:          strings.TrimSpace(msg.Marker),
		EventID:         strings.TrimSpace(msg.EventID),
	}
	// The card facts are parsed once, at frame build, never per repaint: the
	// document a frame carries is the one its head renders from (plan 521C),
	// and a missing, malformed or unknown-version document parses as no facts
	// — the card falls back to the legacy derivation it always had.
	if kind == FrameTool && len(msg.Facts) > 0 {
		if facts, ok := tool.ParseCardFacts(msg.Facts); ok {
			f.Facts = &facts
		}
	}
	return f
}

// flushBufferedText returns buffered reasoning and assistant frames for the
// given buffer, then resets it. Returns nil when nothing has accumulated.
func (r *Reducer) flushBufferedText(buf *agentBuffer, at ...time.Time) []Frame {
	if buf == nil {
		return nil
	}
	out := make([]Frame, 0, 3)
	out = append(out, r.flushReasoningFinal(buf, at...)...)
	out = append(out, r.flushAssistantFinal(buf)...)
	return out
}

// withFlushedBuffers returns the buffered assistant text (if any) as a final
// FrameAssistant immediately preceding the supplied frame, then resets the
// buffer. Preserves the order in which the LLM streamed text vs other
// interleaved messages (tool calls, errors, plans).
func (r *Reducer) withFlushedBuffers(buf *agentBuffer, next Frame, at ...time.Time) []Frame {
	return append(r.flushBufferedText(buf, at...), next)
}

func (r *Reducer) flushReasoningFinal(buf *agentBuffer, at ...time.Time) []Frame {
	if buf == nil {
		return nil
	}
	text := strings.TrimSpace(buf.reasoning.String())
	if text == "" {
		return nil
	}
	buf.reasoning.Reset()
	duration := time.Duration(0)
	if !buf.reasoningStartedAt.IsZero() {
		endedAt := time.Now()
		if len(at) > 0 && !at[0].IsZero() {
			endedAt = at[0]
		}
		duration = endedAt.Sub(buf.reasoningStartedAt)
		if duration < 0 {
			duration = 0
		}
		buf.reasoningStartedAt = time.Time{}
	}
	return []Frame{{
		Kind:     FrameThinking,
		Content:  text,
		RunID:    r.activeRunID,
		Final:    true,
		Duration: duration,
		AgentID:  buf.agentID,
	}}
}

// flushAssistantFinal seals buffered assistant text into one final frame and
// clears it — the mirror of flushReasoningFinal. A block of one kind ends
// when a block of the other kind starts, in either direction; the tool frame
// that usually sits between them is not what ends the text.
func (r *Reducer) flushAssistantFinal(buf *agentBuffer) []Frame {
	if buf == nil {
		return nil
	}
	text := strings.TrimSpace(buf.assistant.String())
	if text == "" {
		return nil
	}
	buf.assistant.Reset()
	return []Frame{{
		Kind:    FrameAssistant,
		Content: text,
		RunID:   r.activeRunID,
		Final:   true,
		AgentID: buf.agentID,
	}}
}

// renderFanoutContent builds the card's body and, alongside it, which
// subagent owns each content line and where each task row's clock sits. The
// three are built in one pass on purpose: the ownership map is what turns a
// click on a task row into "open that subagent's view", and the clock is what
// the renderer turns into the row's live or final elapsed — deriving either
// separately would let it drift out of step with the text the user is actually
// looking at.
//
// lineAgents[i] is the roster key of the subagent whose task produced content
// line i, or "" for a line that belongs to no single agent. FanoutLineClocks
// aligns the same way; only task title lines carry a clock.
func renderFanoutContent(fs *fanoutState) (string, []string, []fanoutLineClock) {
	lines := make([]string, 0, len(fs.Tasks)*2)
	lineAgents := make([]string, 0, len(fs.Tasks)*2)
	clocks := make([]fanoutLineClock, 0, len(fs.Tasks)*2)
	for i := range fs.Tasks {
		t := &fs.Tasks[i]
		agentID := strings.TrimSpace(t.AgentID)
		if fs.Query && strings.TrimSpace(t.Title) == "" {
			// A query row nothing can name yet: the result will name it, and a
			// row that says only an id says nothing — the card reads its
			// header alone until then.
			continue
		}
		// Every element of lines is exactly one content line, and lineAgents
		// and clocks are indexed by that same line number: the renderer splits
		// the joined content on newlines, reads each line's role from its
		// leading whitespace, and resolves a click through that index. Text
		// that carries its own line breaks — a described provider failure is
		// several sentences — therefore becomes one prefixed line per break
		// here. Added whole, its later sentences reached the renderer without
		// the indent that marks a continuation, so they were drawn as new "└"
		// task rows and every following line reported the wrong owner.
		add := func(prefix, text string) {
			for _, line := range strings.Split(text, "\n") {
				lines = append(lines, prefix+strings.TrimRight(line, "\r"))
				lineAgents = append(lineAgents, agentID)
				clocks = append(clocks, fanoutLineClock{})
			}
		}
		head := strings.Builder{}
		switch t.Status {
		case "done":
			head.WriteString("\x1b[32m✓\x1b[0m ")
		case "failed":
			head.WriteString("\x1b[31m✗\x1b[0m ")
		case "cancelled", "interrupted":
			// A stop is the quiet ending, never the red one a failure gets — the
			// same muted mark the web card draws for both.
			head.WriteString("\x1b[90m×\x1b[0m ")
		case "skipped":
			head.WriteString("\x1b[33m!\x1b[0m ")
		}
		// The task's name is SubagentTaskTitle's answer — one line by
		// construction — so the head row writes it as it stands. A dispatch
		// task with no prompt was skipped before it had one.
		head.WriteString(firstNonEmpty(strings.TrimSpace(t.Title), "(empty task)"))
		lines = append(lines, head.String())
		lineAgents = append(lineAgents, agentID)
		clocks = append(clocks, fanoutLineClock{Start: t.StartedAt, End: t.EndedAt})
		if fs.Query {
			if phrase := fanoutQueryPhrase(fs, t); phrase != "" {
				add("  ", phrase)
			}
		}
		// Reason line. The indent is repeated on every sentence so the whole
		// reason reads as one continuation of the task above it.
		// A stop's reason is said once, in the agent's own view (its closing
		// line); the card row only marks that it stopped, as the web card does.
		if t.Error != "" && fanoutTaskTerminal(t.Status) && t.Status != "cancelled" && t.Status != "interrupted" {
			add("  ", t.Error)
		}
		// A paused task's third layer is the pause: the last call it made was
		// stopped, and what it does next is the user's message.
		if t.Paused && !fanoutTaskTerminal(t.Status) {
			add(fanoutActivityPrefix, subagentPausedCardLine)
			continue
		}
		// Live tool progress (third layer): the most recent tool label.
		overflow := t.ToolTotal - len(t.RecentTools)
		for _, tool := range t.RecentTools {
			add(fanoutActivityPrefix, singleDisplayLine(tool.Label))
		}
		if t.ToolTotal > 0 && overflow > 0 {
			add("    ", fmt.Sprintf("… +%d tool uses", overflow))
		}
	}
	if len(lines) == 0 {
		return "", nil, nil
	}
	// The trailing newline the previous formatting emitted is preserved so the
	// rendered block keeps its final empty content line.
	return strings.Join(lines, "\n") + "\n", lineAgents, clocks
}

// fanoutQueryPhrase is the one-line status phrase under a query card's task
// row: only what the call's moment can mean — a wait that ended with the task
// still running, a stop that was asked for. The icon and the clock already say
// running, done, failed and cancelled.
func fanoutQueryPhrase(fs *fanoutState, t *FanoutTaskState) string {
	parts := make([]string, 0, 2)
	if fs.Verb == "list" && strings.TrimSpace(t.SubagentType) != "" {
		parts = append(parts, strings.TrimSpace(t.SubagentType))
	}
	if t.TimedOut {
		parts = append(parts, "still running when the wait ended")
	}
	if t.StopRequested {
		parts = append(parts, "stop requested")
	}
	return strings.Join(parts, " ")
}

func sessionSummary(m SessionSwitchedMsg) string {
	if title := strings.TrimSpace(m.Title); title != "" {
		return title
	}
	if id := strings.TrimSpace(m.SessionID); id != "" {
		return id
	}
	return strings.TrimSpace(m.Reason)
}

// viewport.go turns the retained viewModel into screen lines for the virtual
// viewport: it renders each block to its full set of lines (reusing the legacy
// renderers verbatim — only the OUTPUT SHAPE changes, from "print to terminal"
// to "return []string"), applies collapse/expand folding, concatenates the
// whole transcript, and slices out the window visible at the current scroll
// offset. It also maps a clicked screen row back to the block under it
// (blockAtRow), the 1-D equivalent of CC's ink/hit-test.ts DOM walk.

const liveToolOutputMaxLines = 12

const (
	// Status markers for tool blocks.
	toolRunning  = "○"
	toolComplete = "●"
	// Status markers for thinking blocks.
	thinkRunning  = "△"
	thinkComplete = "▲"
)

// lineSpan records, in ABSOLUTE row coordinates over the full transcript, the
// rows one block occupies. It is the 1-D analogue of CC's per-element rect in
// nodeCache: blockAtRow maps a row to the owning block via these spans.
type lineSpan struct {
	blockID   int
	startRow  int // absolute index of the block's first row in the full list
	rowCount  int // number of rows the block occupies
	headerRow int // absolute row of the clickable header, or -1 if not clickable
}

// viewportRender is one frame's worth of viewport output: the visible line
// slice plus the metadata needed to hit-test clicks and clamp scrolling.
type viewportRender struct {
	lines      []string   // visible, already scrolled + height-clamped rows
	allLines   []string   // full transcript rows (index == absolute row)
	spans      []lineSpan // per-block absolute-row spans (full transcript)
	totalLines int        // full transcript height (scroll range)
	firstRow   int        // absolute index of lines[0] (clamped scrollOffset)
	height     int        // viewport body height these lines were sliced to
}

// renderViewport renders every block to its (cached) full lines, folds each per
// its expand state, concatenates the transcript, and returns the window
// [scrollOffset, scrollOffset+height). scrollOffset is clamped to a valid range;
// the effective top is returned as firstRow so the caller can keep its own
// offset in sync (e.g. after content growth shrinks the max offset).
//
// Heavy per-block rendering (markdown, diff cards) is memoized in each block's
// cache, so a redraw triggered by scrolling, a click on another block, or a new
// frame only re-renders blocks whose width / content / fold state changed.
// Concatenating cached string slices for the off-screen blocks is cheap at the
// block counts a single session produces.
func renderViewport(m *viewModel, width, height, scrollOffset int, theme DiffTheme, cwdOpt ...string) viewportRender {
	cwd := ""
	if len(cwdOpt) > 0 {
		cwd = strings.TrimSpace(cwdOpt[0])
	}
	if width < 1 {
		width = 80
	}
	if height < 1 {
		height = 1
	}
	all := make([]string, 0, 256)
	spans := make([]lineSpan, 0, len(m.blocks))
	visibleBlocks := 0
	// The painter stamps the current spinner phase on the model each repaint;
	// thread it through so running-tool markers animate.
	spinnerPhase := m.spinnerPhase
	for _, b := range m.blocks {
		blockWidth := viewportBlockWidth(b, width)
		full := renderBlockFull(b, blockWidth, theme, spinnerPhase, cwd)
		displayed, headerLocal := foldBlock(b, full, blockWidth, spinnerPhase, cwd)
		if len(displayed) == 0 {
			continue
		}
		// Add blank separator between blocks for visual breathing room.
		if visibleBlocks > 0 {
			all = append(all, "")
		}
		visibleBlocks++
		start := len(all)
		headerRow := -1
		if headerLocal >= 0 {
			headerRow = start + headerLocal
		}
		spans = append(spans, lineSpan{
			blockID:   b.id,
			startRow:  start,
			rowCount:  len(displayed),
			headerRow: headerRow,
		})
		all = append(all, displayed...)
	}

	total := len(all)
	maxOffset := maxInt(0, total-height)
	if scrollOffset > maxOffset {
		scrollOffset = maxOffset
	}
	if scrollOffset < 0 {
		scrollOffset = 0
	}
	end := scrollOffset + height
	if end > total {
		end = total
	}
	visible := []string{}
	if scrollOffset < total {
		visible = all[scrollOffset:end]
	}
	return viewportRender{
		lines:      visible,
		allLines:   all,
		spans:      spans,
		totalLines: total,
		firstRow:   scrollOffset,
		height:     height,
	}
}

// viewportBlockWidth is the width block b is laid out at in a transcript of
// width columns. User message cards (the "›"-prefixed shared block) are
// full-bleed: they span the true terminal width so the card background and its
// top/bottom rules reach the right edge. Other transcript content keeps
// viewportRightPadding so readable text stays off the edge.
func viewportBlockWidth(b *viewBlock, width int) int {
	if b.frame.Kind == FrameUser {
		return width + viewportRightPadding
	}
	return width
}

// blockAtRow maps a 0-based SCREEN row (row within the rendered viewport body)
// to the block under it. isHeader reports whether that exact row is the block's
// clickable disclosure header (so the caller toggles expand only on a header
// click, leaving body rows free for text selection). Returns (-1,false) for a
// click on a blank gap or below the content.
func (vr viewportRender) blockAtRow(screenRow int) (blockID int, isHeader bool) {
	if screenRow < 0 {
		return -1, false
	}
	abs := vr.firstRow + screenRow
	for _, s := range vr.spans {
		if abs >= s.startRow && abs < s.startRow+s.rowCount {
			return s.blockID, s.headerRow >= 0 && abs == s.headerRow
		}
	}
	return -1, false
}

// onScreen returns the render cut down to the window it showed: the visible
// rows and the spans of the blocks they belong to. Every screen-row hit test
// reads only those, so a kept screen answers clicks exactly like the full
// render while holding none of the off-screen transcript; allLines is nil.
func (vr viewportRender) onScreen() viewportRender {
	end := vr.firstRow + len(vr.lines)
	spans := make([]lineSpan, 0, 8)
	for _, s := range vr.spans {
		if s.startRow < end && s.startRow+s.rowCount > vr.firstRow {
			spans = append(spans, s)
		}
	}
	vr.spans = spans
	vr.allLines = nil
	return vr
}

// maxScrollOffset is the largest valid scrollOffset for this render (top of the
// transcript's last full screen). Used to clamp wheel / follow scrolling.
func (vr viewportRender) maxScrollOffset() int {
	return maxInt(0, vr.totalLines-vr.height)
}

// toggleAtScreenRow resolves a 0-based screen row against this render and, when
// it lands on a collapsible block, flips that block's expand state in m.
// Returns true if a block was toggled (the caller redraws).
//
// Short blocks (≤ toolOutputMaxLines rows) render inline without a header and
// are NOT toggleable — their full content is already visible. Long tool,
// finalized thinking, and compact blocks toggle on ANY row within the block —
// the whole preview area is clickable, matching the "click preview to expand"
// interaction promised by the truncation hint. Blank gaps always return false.
//
// A deliverables group used to toggle on any row too; since its rows open
// files instead, only its fold hint row still toggles — a click on a file row
// must not fold the group out from under the row being opened, and a small
// group (nothing to fold) refuses everywhere.
//
// The hint's col-wise reach is the caller's call: transcriptClickLocked keeps
// a click right of the hint's text off it (textOnlyTarget).
func (m *viewModel) toggleAtScreenRow(vr viewportRender, screenRow int) bool {
	blockID, isHeader := vr.blockAtRow(screenRow)
	if blockID < 0 {
		return false
	}
	b := m.blockByID(blockID)
	if b == nil || !b.collapsible {
		return false
	}
	if b.frame.Kind == FrameDeliverables {
		// The early branch also bypasses the header lookup below: the fold
		// reports header 0, which would read the group's first file row as a
		// header and fold on it.
		if !deliverableHintRow(vr, screenRow) {
			return false
		}
		b.expanded = !b.expanded
		return true
	}
	span, ok := vr.spanForBlock(blockID)
	if !ok || span.headerRow < 0 {
		return false
	}
	if isHeader {
		// Header is a static status indicator for tool/thinking/memory-recall blocks.
		if b.frame.Kind == FrameTool || b.frame.Kind == FrameThinking {
			return false
		}
	} else {
		kind := b.frame.Kind
		// FrameDeliverables never reaches here: the early branch above owns
		// it, its hint being the one toggle target.
		fullBodyClickable := kind == FrameTool ||
			kind == FrameMemoryCompact ||
			(kind == FrameSystem && b.frame.MarkdownBody) ||
			(kind == FrameThinking && b.frame.Final)
		if !fullBodyClickable {
			return false
		}
	}
	b.expanded = !b.expanded
	return true
}

// agentAtScreenRow reports which subagent the block under this row belongs to.
//
// A subagent card is the conversation's durable account of that agent — the
// roster row disappears when the subagent finishes, but the card stays — and a
// nested card inside a subagent's view is that view's account of a
// grandchild. So a fanout block answers by the row that was hit first (which
// grandchild's task it is) and only then by the block's own owner.
//
// It resolves row to owner, not the target's reach along the row: that is
// textOnlyTarget, applied by the caller (transcriptClickLocked), so the blank
// cells right of a short row open nothing.
func (m *viewModel) agentAtScreenRow(vr viewportRender, screenRow int) (string, bool) {
	blockID, _ := vr.blockAtRow(screenRow)
	if blockID < 0 {
		return "", false
	}
	b := m.blockByID(blockID)
	if b == nil {
		return "", false
	}
	if b.frame.Kind == FrameFanout {
		if agentID, ok := b.agentAtLocalRow(vr, screenRow); ok {
			return agentID, true
		}
	}
	if agentID := strings.TrimSpace(b.frame.AgentID); agentID != "" {
		return agentID, true
	}
	return "", false
}

// imageMarkerAtScreenRow resolves a 0-based screen row to the image step whose
// marker row it is. Only the marker row answers: the card's own header (its
// title, which also names the file) and the block's separator row stay inert,
// so a click on the title keeps meaning what it meant before — nothing.
//
// Row to marker, not the marker's reach along the row: the caller
// (transcriptClickLocked) stops a click past the row's text with
// textOnlyTarget.
func (m *viewModel) imageMarkerAtScreenRow(vr viewportRender, screenRow int) (path, label string, ok bool) {
	blockID, _ := vr.blockAtRow(screenRow)
	if blockID < 0 {
		return "", "", false
	}
	b := m.blockByID(blockID)
	if b == nil || b.frame.Kind != FrameTool {
		return "", "", false
	}
	meta := b.frame.ToolMeta
	if !strings.EqualFold(strings.TrimSpace(meta.PreviewKind), "image") {
		return "", "", false
	}
	p := strings.TrimSpace(meta.PreviewPath)
	if p == "" {
		return "", "", false
	}
	if screenRow >= len(vr.lines) || !isImageMarkerRow(vr.lines[screenRow]) {
		return "", "", false
	}
	return p, imagePreviewLabel(meta), true
}

// isImageMarkerRow reports whether a painted row is an image step's marker line:
// the body row that opens on the body prefix "  └ " (and its wrapped
// continuations, indented under it). The card title opens on "● " and the
// block's separator row is blank, so neither matches. The block must already be
// an image step for this to be consulted, and such a block's body is exactly
// this one marker line (plus the rows it wraps into when the name is long) —
// renderCompactFrame writes it and returns.
//
// Two summary rows share the body's four-space indent and are NOT the marker
// line: the streaming hint "    … N earlier lines" (foldBlock) and the fold
// hint "    ··· N more lines (click to expand)" (truncationHint). On the text
// cards that paint them they are a toggle target, not a button, so they are
// excluded by their leading ellipsis. An image card draws neither anymore —
// it never folds (see frameCollapsible), so it has nothing to expand — but
// the exclusion stays: the predicate reads the row's text alone and must keep
// answering "not a marker" for both hint shapes.
func isImageMarkerRow(line string) bool {
	plain := sgrPattern.ReplaceAllString(line, "")
	if strings.HasPrefix(plain, "    …") || strings.HasPrefix(plain, "    ···") {
		return false
	}
	return strings.HasPrefix(plain, "  └ ") || strings.HasPrefix(plain, "    ")
}

// deliverableHintRow reports whether a painted screen row is a deliverables
// group's fold hint — "··· N more deliverables click to show" collapsed, or
// "··· click to hide" expanded. The hint is painted in a Faint style, so the
// style is stripped before its leading ellipsis is read. It is the one row of
// the group that still toggles the fold; every other row opens its file.
func deliverableHintRow(vr viewportRender, screenRow int) bool {
	if screenRow < 0 || screenRow >= len(vr.lines) {
		return false
	}
	plain := strings.TrimSpace(sgrPattern.ReplaceAllString(vr.lines[screenRow], ""))
	return strings.HasPrefix(plain, "···")
}

// textOnlyTarget reports whether a painted screen row is a click target that
// acts only from the cells its text is painted on, and the printed width of
// that text: a deliverables group's file row or fold hint (its wrapped
// continuations included), an image step's marker row, or a row that opens a
// subagent's view — a lifecycle card's row or one task row inside a fanout.
// Owner ruling 2026-11-26: these rows used to answer a click anywhere across
// the terminal row, so a click meant for the transcript beside a short path
// opened a file. The cells at and past end are the transcript's, not the
// target's. One predicate serves the click, the hover and the highlight, so
// the three cannot disagree about where the target ends. The width is read
// the way deliverableHintRow and isImageMarkerRow read the same rows — SGR
// stripped, trailing blanks dropped — which is exact for the rows named here:
// they carry SGR only and never an erase-to-end-of-line.
//
// view is the view on screen. A view's own rows are not targets: every frame a
// subagent produced carries its AgentID and answers agentAtScreenRow, yet
// openAgentViewAtRowLocked refuses the view the user is already in, so those
// rows keep the row-wide target (and the any-row fold) their long cards have.
func (vr viewportRender) textOnlyTarget(screenRow int, view string, vm *viewModel) (end int, ok bool) {
	if screenRow < 0 || screenRow >= len(vr.lines) {
		return 0, false
	}
	blockID, _ := vr.blockAtRow(screenRow)
	if blockID < 0 {
		return 0, false
	}
	b := vm.blockByID(blockID)
	if b == nil {
		return 0, false
	}
	switch b.frame.Kind {
	case FrameDeliverables:
		// Every row of the group: a file row, a wrapped continuation and the
		// fold hint alike.
	case FrameTool:
		if _, _, marker := vm.imageMarkerAtScreenRow(vr, screenRow); !marker {
			return 0, false
		}
	default:
		// The rows that open ANOTHER subagent's view — the same rows
		// openAgentViewAtRowLocked answers; a view's own rows carry its
		// AgentID but are inert there, so they keep their row-wide targets.
		agentID, agentRow := vm.agentAtScreenRow(vr, screenRow)
		if !agentRow || agentID == view {
			return 0, false
		}
	}
	plain := strings.TrimRight(sgrPattern.ReplaceAllString(vr.lines[screenRow], ""), " ")
	return displayLineWidth(plain), true
}

// deliverableAtScreenRow resolves a 0-based screen row to the delivered file
// whose row was clicked: the label the group paints for that deliverable,
// relative or absolute exactly as the frame carried it — the caller joins a
// relative label against the project root before opening. A long label's
// wrapped continuation rows answer with the same file, and the fold hint row
// answers nothing: it is the toggle target, not a file row.
//
// Row to file, not the row's reach along the line: the caller
// (transcriptClickLocked) rejects a click past the row's text with
// textOnlyTarget, so the blank cells beside a short path open nothing.
//
// The count runs over the block's full cached lines, not over the painted
// window: vr.lines only carries the visible slice, so a group whose top had
// scrolled off would lose the file rows above it and open the wrong file. The
// full lines and the painted ones agree line for line up to the hint
// (foldBlockLines only slices the prefix and appends the hint), and every
// frame mutation invalidates the cache and repaints through the same path —
// the same base the fold reads back.
func (m *viewModel) deliverableAtScreenRow(vr viewportRender, screenRow int) (label string, ok bool) {
	blockID, _ := vr.blockAtRow(screenRow)
	if blockID < 0 {
		return "", false
	}
	b := m.blockByID(blockID)
	if b == nil || b.frame.Kind != FrameDeliverables {
		return "", false
	}
	if deliverableHintRow(vr, screenRow) {
		return "", false
	}
	span, ok := vr.spanForBlock(blockID)
	if !ok {
		return "", false
	}
	local := vr.firstRow + screenRow - span.startRow
	if local < 0 || local >= len(b.cache.lines) {
		return "", false
	}
	// Count the file rows down to and including the clicked row; a wrapped
	// continuation starts none, so it stays inside its own file.
	index := -1
	for i := 0; i <= local; i++ {
		if i == 0 || startsDeliverableRow(sgrPattern.ReplaceAllString(b.cache.lines[i], "")) {
			index++
		}
	}
	if index < 0 || index >= len(b.frame.Deliverables) {
		return "", false
	}
	row := b.frame.Deliverables[index]
	label = strings.TrimSpace(row.RelPath)
	if label == "" {
		label = strings.TrimSpace(row.Name)
	}
	if label == "" {
		return "", false
	}
	return label, true
}

// agentAtLocalRow resolves a screen row to the subagent owning that row within
// this block. Only multi-agent blocks (fanout) carry the per-line map; blocks
// without one report nothing.
func (b *viewBlock) agentAtLocalRow(vr viewportRender, screenRow int) (string, bool) {
	if len(b.cache.lineAgents) == 0 {
		return "", false
	}
	span, ok := vr.spanForBlock(b.id)
	if !ok {
		return "", false
	}
	local := vr.firstRow + screenRow - span.startRow
	if local < 0 || local >= len(b.cache.lineAgents) {
		return "", false
	}
	agentID := strings.TrimSpace(b.cache.lineAgents[local])
	if agentID == "" {
		return "", false
	}
	return agentID, true
}

// spanForBlock returns the lineSpan for the given block id, or false if not
// found in this render.
func (vr viewportRender) spanForBlock(blockID int) (lineSpan, bool) {
	for _, s := range vr.spans {
		if s.blockID == blockID {
			return s, true
		}
	}
	return lineSpan{}, false
}

// isClickableRow reports whether the given 0-based screen row is part of a
// clickable block, i.e. hovering it should show a highlight. Returns true for
// any row inside a tool, finalized thinking, or compact block that has a
// disclosure header (long content).
//
// It answers "is this row a target at all"; how far along the row the target
// reaches is textOnlyTarget's answer, which the paint consults to stop a
// text-only row's highlight at its text.
func (vr viewportRender) isClickableRow(screenRow int, vm *viewModel) bool {
	blockID, isHeader := vr.blockAtRow(screenRow)
	if blockID < 0 {
		return false
	}
	// A row that opens a subagent's view is clickable regardless of folding: the
	// lifecycle card for a single subagent, or one task row inside a fanout.
	if b := vm.blockByID(blockID); b != nil {
		if strings.TrimSpace(b.frame.AgentID) != "" && b.frame.Kind == FrameStatus {
			return true
		}
		if _, ok := b.agentAtLocalRow(vr, screenRow); ok {
			return true
		}
		// Every row of a deliverables group is a click target — the file rows
		// open their file, the hint row folds — including a group too short
		// to fold at all, so the answer comes before the two bails below
		// (a headerless small group fails both span.headerRow < 0 and
		// !b.collapsible).
		if b.frame.Kind == FrameDeliverables {
			return true
		}
	}
	span, ok := vr.spanForBlock(blockID)
	if !ok || span.headerRow < 0 {
		return false
	}
	b := vm.blockByID(blockID)
	if b == nil || !b.collapsible {
		return false
	}
	kind := b.frame.Kind
	if kind == FrameMemoryCompact {
		// Both the header and the truncated checkpoint preview toggle.
		return true
	}
	if kind == FrameTool || (kind == FrameThinking && b.frame.Final) {
		return !isHeader
	}
	return false
}

// foldBlock applies the block's collapse state to its full rendered lines,
// returning the lines to display and the LOCAL index (within those lines) of
// the clickable header, or -1 when the block is not clickable this frame.
//
//   - non-collapsible kinds (assistant, user, status): full lines, no header.
//   - thinking, still streaming (!Final): full lines, no header — reasoning is
//     visible live and only becomes foldable once the model finalizes it.
//   - thinking, final, at/under toolOutputMaxLines rows: "Thought" header +
//     full body inline, not clickable (full content already visible).
//   - thinking, final, over toolOutputMaxLines rows: "Thought" disclosure
//     header; preview (default) shows header + up to toolOutputMaxLines body +
//     "… +N lines" hint; expanded shows header + full body.
//   - tool blocks: renderCompactFrame already emits a "• title summary" header
//     as full[0]. At/under toolOutputMaxLines body rows the full output
//     (header + body) is shown inline, not clickable. Over toolOutputMaxLines
//     body rows: disclosure header; preview (default) shows header + up to
//     toolOutputMaxLines body + "… +N lines" hint; expanded shows header +
//     full body.
//
// toolSpecificMaxLines returns the maximum rendered body rows before a tool
// block's output gets folded behind a clickable disclosure header. Most tools
// use the global toolOutputMaxLines (3); write_file and edit_file
// use 30 so their larger diff output stays visible without a click-to-expand.
// Memory query results are rendered Markdown, whose blank separator rows would
// leave a 3-row preview showing only a heading, so they get a middle budget.
func toolSpecificMaxLines(title string) int {
	if strings.EqualFold(title, "write_file") ||
		strings.EqualFold(title, "edit_file") {
		return 30
	}
	// A memory listing is a handful of short rows: it reads at a glance
	// instead of behind a click, the same budget a memory listing gets.
	if isMemoryQueryTool(title) {
		return 10
	}
	// A roster is one card per agent — the identity line and a line per fact
	// (owner 2026-12-12) — so the handful of agents that read at a glance takes
	// a card each. The budget covers that handful; a longer roster folds
	// behind a click.
	if strings.EqualFold(title, "peer_list") {
		return 30
	}
	return toolOutputMaxLines
}

// shellFrameHasDiffBlocks reports whether a shell frame's facts carry the
// file-change diff blocks a mutating command produced. Those frames render as
// diff cards, so they fold like one.
func shellFrameHasDiffBlocks(f Frame) bool {
	if f.Kind != FrameTool || !strings.EqualFold(strings.TrimSpace(f.Title), "shell") || toolStatusFailed(f) {
		return false
	}
	if f.Facts == nil || f.Facts.Result == nil || f.Facts.Result.Shell == nil {
		return false
	}
	return len(f.Facts.Result.Shell.Files) > 0 || len(f.Facts.Result.Shell.Notes) > 0
}

// toolFrameMaxLines is toolSpecificMaxLines with the frames that need it: a
// shell card with diff blocks gets the same 30-row budget an edit card's
// diff does, so its changes stay visible without a click-to-expand.
func toolFrameMaxLines(f Frame) int {
	if shellFrameHasDiffBlocks(f) {
		return 30
	}
	return toolSpecificMaxLines(f.Title)
}

// toolPreviewUsesRenderedBody reports whether a tool's collapsed preview must
// be sliced from the already-rendered body lines instead of being reconstructed
// from logical/plain output lines. These tools have rich renderers in
// renderCompactFrame (Markdown or diff cards); rebuilding their preview with
// formatToolOutputBlock would downgrade the collapsed output to plain text.
func toolPreviewUsesRenderedBody(f Frame) bool {
	if f.Kind != FrameTool {
		return false
	}
	title := strings.TrimSpace(f.Title)
	return strings.EqualFold(title, intermediateToolName) ||
		strings.EqualFold(title, "memories_add_ad_hoc_note") ||
		strings.EqualFold(title, "retrieve_output") ||
		isMemoryQueryTool(title) ||
		strings.EqualFold(title, "peer_send") ||
		strings.EqualFold(title, "list_usable_models") ||
		isMCPToolTitle(title) || isDiffTool(title) ||
		shellFrameHasDiffBlocks(f)
}

func foldBlock(b *viewBlock, full []string, width int, spinnerPhase int, cwdOpt ...string) (lines []string, headerLocal int) {
	// Memoize the fold. foldBlock runs for every block on every repaint, and
	// for a session with thousands of blocks the per-frame cost (a per-line
	// ANSI-strip regex in toolBodyLines plus a header rebuild/wrap per block)
	// dominates rendering. The output depends only on the cached full lines
	// (tracked via b.cache.gen, which bumps on any content/spinner change), the
	// width, cwd, and the expanded toggle, so it is safe to return the cached result
	// when those are unchanged. b.cache.gen was just refreshed by renderBlockFull.
	cwd := ""
	if len(cwdOpt) > 0 {
		cwd = strings.TrimSpace(cwdOpt[0])
	}
	fc := &b.foldCache
	if fc.serves(width, cwd, b.expanded, b.cache.gen) {
		return fc.lines, fc.headerLocal
	}
	// The fold at the other width travels with its lines: renderBlockFull
	// just swapped them in from the spare slot.
	if b.spareFold.serves(width, cwd, b.expanded, b.cache.gen) {
		b.foldCache, b.spareFold = b.spareFold, b.foldCache
		return fc.lines, fc.headerLocal
	}
	if fc.valid && fc.width != width {
		b.spareFold = *fc
	}
	*fc = foldBlockAt(b, full, width, spinnerPhase, cwd, b.cache.gen)
	return fc.lines, fc.headerLocal
}

// serves reports whether the slot holds the fold of the lines numbered gen
// for these inputs.
func (fc *foldLineCache) serves(width int, cwd string, expanded bool, gen int) bool {
	return fc.valid && fc.width == width && fc.cwd == cwd && fc.expanded == expanded && fc.gen == gen
}

// foldBlockAt folds the block's full lines (the lines numbered gen) into a
// fresh fold slot.
func foldBlockAt(b *viewBlock, full []string, width int, spinnerPhase int, cwd string, gen int) foldLineCache {
	lines, headerLocal := foldBlockLines(b, full, width, spinnerPhase, cwd)
	return foldLineCache{
		valid:       true,
		width:       width,
		cwd:         cwd,
		expanded:    b.expanded,
		gen:         gen,
		lines:       lines,
		headerLocal: headerLocal,
	}
}

// foldBlockLines is foldBlock without the memo.
func foldBlockLines(b *viewBlock, full []string, width int, spinnerPhase int, cwd string) (lines []string, headerLocal int) {
	defer func() {
		// The painter redraws any of these rows on its own, so every row must
		// open the style it is drawn in and end in the default state — the
		// wrapped coloured header used to leave its continuations relying on
		// the row above. Normalising here caches the fixed rows, so this runs
		// once per block per input change, not per frame.
		lines = selfContainedRows(lines)
	}()
	if !b.collapsible {
		return full, -1
	}
	if b.frame.Kind == FrameDeliverables {
		// The rows are the body (the block has no header), so the fold counts
		// deliverables and slices whole ones: a title that wrapped must not be
		// cut in half, and "1 more" must mean one more file. Expanded returns
		// header 0, never -1: a -1 header is what makes toggleAtScreenRow
		// refuse the click, which would leave "click to hide" dead.
		groups := deliverableLineGroups(full)
		if len(groups) <= toolOutputMaxLines {
			return full, -1
		}
		if b.expanded {
			return append(append([]string{}, full...),
				lipgloss.NewStyle().Faint(true).Render("  ··· click to hide")), 0
		}
		shown := deliverablePrefixLines(groups, toolOutputMaxLines)
		more := len(groups) - toolOutputMaxLines
		noun := "deliverables"
		if more == 1 {
			noun = "deliverable"
		}
		return append(append([]string{}, full[:shown]...),
			lipgloss.NewStyle().Faint(true).Render(fmt.Sprintf("  ··· %d more %s click to show", more, noun))), 0
	}
	if b.frame.Kind == FrameThinking {
		if !b.frame.Final {
			return full, -1
		}
		// thinkingDisplayLinesWithWidth bakes a "▸ " prefix into the first
		// line for the headerless streaming case. When we render with a
		// "Thought" header, replace it with "  " so there is no double
		// marker. Copy first to avoid mutating the cached lines.
		body := make([]string, len(full))
		copy(body, full)
		if len(body) > 0 && strings.Contains(body[0], "▸ ") {
			body[0] = strings.Replace(body[0], "▸ ", "  ", 1)
		}
		marker := statusMarker(b.frame, spinnerPhase)
		thoughtLabel := formatThoughtDurationLabel(b.frame.Duration)
		if thoughtLabel == "" {
			thoughtLabel = "Thought"
		}
		header := lipgloss.NewStyle().Foreground(lipgloss.Color(reasoningHeaderColor)).Render(marker + " " + thoughtLabel)
		if len(full) <= toolOutputMaxLines {
			// Short: header + full body, not clickable.
			out := make([]string, 0, len(body)+2)
			out = append(out, header)
			out = append(out, body...)
			return out, -1
		}
		if b.expanded {
			out := make([]string, 0, len(body)+1)
			out = append(out, header)
			out = append(out, body...)
			return out, 0
		}
		previewLines := min(len(body), toolOutputMaxLines)
		out := make([]string, 0, 1+previewLines+1)
		out = append(out, header)
		out = append(out, body[:previewLines]...)
		if len(body) > toolOutputMaxLines {
			out = append(out, truncationHint(len(body)-toolOutputMaxLines, b.frame.Kind))
		}
		return out, 0
	}
	body := toolBodyLines(full)
	// Build the collapsed header from the Style A display parts.
	// e.g. "○ Read types.go" or "○ Ran echo".
	// A peer letter is a system card, not a tool call: the engine's tool header
	// would word it "Called …", so it only ever takes the title fallback below,
	// which reproduces the header the full card draws.
	headerSummary := ""
	if b.frame.Kind != FrameSystem {
		headerSummary = ToolDisplayHeader(b.displayFrame(), cwd)
	}
	if headerSummary == "" && b.frame.Kind != FrameMemoryCompact {
		if b.frame.Kind == FrameTool {
			title := strings.TrimSpace(b.frame.Title)
			if title == "" {
				title = defaultFrameTitle(b.frame)
			}
			headerSummary = title
		} else {
			// Fallback for non-tool frames: use title + summary.
			title := strings.TrimSpace(b.frame.Title)
			if title == "" {
				title = defaultFrameTitle(b.frame)
			}
			headerSummary = title
			summary := strings.TrimSpace(blockHeaderSummary(b.frame))
			if summary != "" {
				headerSummary += " " + summary
			}
		}
	}
	header := headerStyleForFrame(b.frame).Render(statusMarker(b.frame, spinnerPhase) + " " + headerSummary)
	if b.frame.Kind == FrameMemoryCompact {
		// A folded checkpoint keeps the very header its full card shows: the
		// state and the before → after banner are the whole point of it.
		header = compactHeaderLine(b.frame, spinnerPhase)
	}
	// Wrap the fold header so long tool summaries don't exceed the viewport
	// width and trigger terminal autowrap, which shifts the pinned layout and
	// visually duplicates content.
	header = wrapCardHeader(header, headerColorForFrame(b.frame), width)
	// wrapToolDisplayLineWidth may produce multiple lines joined by "\n"; split
	// them so each rendered row is a separate viewport line.
	headerLines := strings.Split(header, "\n")
	// A running shell should visibly advance as new output arrives. Show its
	// newest rows by default instead of freezing the preview on the first rows;
	// users can still expand the block to inspect everything received so far.
	if b.frame.Kind == FrameTool && b.frame.StreamingOutput && toolStatusRunning(b.frame) {
		if len(body) <= liveToolOutputMaxLines {
			return full, -1
		}
		if b.expanded {
			out := make([]string, 0, len(headerLines)+len(body))
			out = append(out, headerLines...)
			out = append(out, body...)
			return out, 0
		}
		omitted := len(body) - liveToolOutputMaxLines
		hint := lipgloss.NewStyle().Faint(true).Render(fmt.Sprintf("    … %d earlier lines", omitted))
		out := make([]string, 0, len(headerLines)+liveToolOutputMaxLines+1)
		out = append(out, headerLines...)
		out = append(out, hint)
		out = append(out, body[len(body)-liveToolOutputMaxLines:]...)
		return out, 0
	}
	maxLines := toolFrameMaxLines(b.frame)
	if b.frame.Kind == FrameMemoryCompact {
		maxLines = toolOutputMaxLines
	}
	if toolPreviewUsesRenderedBody(b.frame) {
		if len(body) <= maxLines {
			return full, -1
		}
		if b.expanded {
			out := make([]string, 0, len(headerLines)+len(body))
			out = append(out, headerLines...)
			out = append(out, body...)
			return out, 0
		}
		previewLines := min(len(body), maxLines)
		out := make([]string, 0, len(headerLines)+previewLines+1)
		out = append(out, headerLines...)
		out = append(out, body[:previewLines]...)
		if len(body) > maxLines {
			out = append(out, truncationHint(len(body)-maxLines, b.frame.Kind))
		}
		return out, 0
	}
	// Read-like cards fold in whole logical file lines. The engine
	// reports how many content lines the result actually holds
	// (ToolMeta.ResultLines) and every rendered content line carries its
	// "N|" gutter, so the preview slices whole file lines and the hint
	// counts the engine's lines — counting rendered rows instead would
	// report the terminal's line wrapping as extra file lines.
	if b.frame.Kind == FrameTool && isReadLikeTool(b.frame.Title) && b.frame.ToolMeta.ResultLines > 0 {
		preview, groups := readFileFoldPreview(body, maxLines)
		if groups <= maxLines {
			return full, -1
		}
		if b.expanded {
			out := make([]string, 0, len(headerLines)+len(body))
			out = append(out, headerLines...)
			out = append(out, body...)
			return out, 0
		}
		out := make([]string, 0, len(headerLines)+len(preview)+1)
		out = append(out, headerLines...)
		out = append(out, preview...)
		out = append(out, truncationHint(b.frame.ToolMeta.ResultLines-maxLines, b.frame.Kind))
		return out, 0
	}
	if len(body) <= maxLines {
		// Short: renderCompactFrame's header (full[0]) + body inline,
		// not clickable.
		return full, -1
	}
	if b.expanded {
		out := make([]string, 0, len(headerLines)+len(body))
		out = append(out, headerLines...)
		out = append(out, body...)
		return out, 0
	}
	previewLines := min(len(body), maxLines)
	out := make([]string, 0, len(headerLines)+previewLines+1)
	out = append(out, headerLines...)
	out = append(out, body[:previewLines]...)
	if len(body) > maxLines {
		out = append(out, truncationHint(len(body)-maxLines, b.frame.Kind))
	}
	return out, 0
}

// toolBodyLines returns the tool output body from full, skipping past every
// header line. renderCompactFrame emits the header (possibly wrapped across
// multiple lines: first line starts with the status marker, continuations
// start with "  │ ") followed by the body (lines starting with "  └ " from
//
// Every body a collapsible block draws opens on "  └ " (output blocks, the
// Markdown and diff cards, a settled checkpoint), so a block without that row
// has no body at all: a running tool with no output yet, an awaiting-approval
// or header-only card, a checkpoint still in progress. Taking the rows past
// the first as body counted a wrapped header's own continuations as output,
// so a long running command was folded under its own header and those rows
// were repeated below it as an unstyled "output" preview.
// formatToolOutputBlock). When the header wraps, full[0] is only the first
// header line and full[1:] still contains header continuations — which would
// duplicate the fold header foldBlock builds separately. This skips past
// every header line to the first body line.
func toolBodyLines(full []string) []string {
	for i, line := range full {
		plain := sgrPattern.ReplaceAllString(line, "")
		if strings.HasPrefix(plain, "  └ ") {
			return full[i:]
		}
	}
	return nil
}

// startsReadFileLogicalLine reports whether a style-stripped read_file body
// row is the first row of a logical file line: the engine prefixes every
// content line with its "N|" gutter, and rows produced by wrapping a long
// line never carry one.
func startsReadFileLogicalLine(plain string) bool {
	plain = strings.TrimPrefix(plain, "  └ ")
	plain = strings.TrimPrefix(plain, "    ")
	bar := strings.IndexByte(plain, '|')
	if bar <= 0 {
		return false
	}
	for i := 0; i < bar; i++ {
		if plain[i] < '0' || plain[i] > '9' {
			return false
		}
	}
	return true
}

// readFileFoldPreview slices a read_file card's rendered body into logical
// file lines and returns the rows covering the first maxLines of them plus
// how many logical lines the body holds. The gutter each logical line starts
// with is the group boundary, so a wrapped preview shows whole file lines and
// the fold hint can count the engine's line total against them.
func readFileFoldPreview(body []string, maxLines int) (preview []string, groups int) {
	bounds := make([]int, 0, len(body))
	for i, line := range body {
		plain := sgrPattern.ReplaceAllString(line, "")
		if i == 0 || startsReadFileLogicalLine(plain) {
			bounds = append(bounds, i)
		}
	}
	groups = len(bounds)
	if groups <= maxLines {
		return body, groups
	}
	return body[:bounds[maxLines]], groups
}

// startsDeliverableRow reports whether a style-stripped group row is the FIRST
// rendered row of one deliverable: the two-cell indent, then the class glyph.
// A row wrapped by a long title continues one cell further in, so it never
// matches — which is what lets the fold count files instead of rows.
func startsDeliverableRow(plain string) bool {
	return strings.HasPrefix(plain, "  ") && len(plain) > 2 && plain[2] != ' '
}

// deliverableLineGroups splits a rendered deliverables body into one row range
// per deliverable, in order. renderDeliverables writes the first row of each
// file at the two-cell indent and its continuations at four, so the indent is
// the boundary between files.
func deliverableLineGroups(full []string) [][]int {
	var groups [][]int
	for i, line := range full {
		if i == 0 || startsDeliverableRow(sgrPattern.ReplaceAllString(line, "")) {
			groups = append(groups, []int{i, i + 1})
			continue
		}
		groups[len(groups)-1][1] = i + 1
	}
	return groups
}

// deliverablePrefixLines returns how many rendered rows cover the first n
// deliverables of the body, so a preview shows whole files.
func deliverablePrefixLines(groups [][]int, n int) int {
	if n <= 0 || len(groups) == 0 {
		return 0
	}
	if n >= len(groups) {
		return groups[len(groups)-1][1]
	}
	return groups[n][0]
}

// renderBlockFull returns the block's full (expanded) rendered lines, served
// from the per-block cache when the inputs that affect output are unchanged.
// The fold state is NOT part of the cache key: folding (foldBlock) is cheap
// post-processing on these lines and is recomputed every frame (and itself
// memoized via b.foldCache).
//
// Content changes are detected via the cache validity flag rather than a
// re-derived string signature: every site that mutates b.frame sets
// cache.valid=false (see viewmodel.go append/replaceOrAppendBlock and
// renderer.go FinalizePendingTools), so a redundant per-frame signature
// computation is avoided - important when thousands of blocks are checked on
// every repaint. gen increments on each regeneration so the fold cache can
// detect that `full` changed.
//
// The block keeps a second slot (b.spare) for the other width the transcript
// switches between, so a width that was left is served again without a
// re-render when the screen returns to it.
func renderBlockFull(b *viewBlock, width int, theme DiffTheme, spinnerPhase int, cwdOpt ...string) []string {
	cwd := ""
	if len(cwdOpt) > 0 {
		cwd = strings.TrimSpace(cwdOpt[0])
	}
	c := &b.cache
	animated := blockAnimated(b.frame)
	clockSec := blockClockSec(b.frame)
	if c.serves(width, cwd, clockSec, animated, spinnerPhase) {
		return c.lines
	}
	switch {
	case !c.valid:
		// The frame changed since either slot was drawn, so the spare is as
		// stale as the cache: every mutation site invalidates cache only.
		b.spare = blockLineCache{}
	case b.spare.serves(width, cwd, clockSec, animated, spinnerPhase):
		b.cache, b.spare = b.spare, b.cache
		return c.lines
	case c.width != width:
		// Keep the width being left: the transcript returns to it when the
		// drawer closes again.
		b.spare = *c
	}
	*c = renderBlockLines(b, width, theme, spinnerPhase, cwd, clockSec)
	return c.lines
}

// renderBlockLines renders the block at width into a fresh cache slot.
func renderBlockLines(b *viewBlock, width int, theme DiffTheme, spinnerPhase int, cwd string, clockSec int) blockLineCache {
	lines, lineAgents := renderFrameLinesWithAgents(b.displayFrame(), width, theme, spinnerPhase, cwd)
	b.renderGen++
	return blockLineCache{
		valid:        true,
		width:        width,
		cwd:          cwd,
		spinnerPhase: spinnerPhase,
		clockSec:     clockSec,
		gen:          b.renderGen,
		lines:        lines,
		lineAgents:   lineAgents,
	}
}

// serves reports whether the slot holds the block's lines for these inputs.
// Running tools, compact blocks and running subagent cards depend on the
// animation phase; all other blocks are phase-independent and reuse their
// cached lines.
func (c *blockLineCache) serves(width int, cwd string, clockSec int, animated bool, spinnerPhase int) bool {
	return c.valid && c.width == width && c.cwd == cwd && c.clockSec == clockSec &&
		(!animated || c.spinnerPhase == spinnerPhase)
}

// blockAnimated reports whether a frame's lines change with the spinner phase.
func blockAnimated(f Frame) bool {
	return (toolStatusRunning(f) && !toolStatusAwaitingApproval(f)) ||
		(f.Kind == FrameMemoryCompact && !f.Final) ||
		(f.Kind == FrameSkillInstall && !f.Final) ||
		(f.Kind == FrameMigration && !f.Final) ||
		(f.Kind == FrameFanout && !f.Final)
}

// blockClockSec is the second a subagent card's task clock is drawn at, or 0
// for a frame without a running one. The clock depends on the second, not the
// spinner phase. A settled card can still hold one — a query card's snapshot of
// executions still running — and keying it on the tick would re-render the
// whole card ten times for one visible change. A running wait's countdown is
// read the same way: its header walks once a second to the same second its
// budget does.
func blockClockSec(f Frame) int {
	if f.Kind == FrameFanout && (fanoutHasLiveClock(f) || !f.FanoutWaitDeadline.IsZero()) {
		return int(time.Now().Unix())
	}
	return 0
}

// fanoutHasLiveClock reports whether a subagent card holds a task row whose
// execution is still running: its clock is computed at paint time from "now",
// so the card changes once a second until the execution ends.
func fanoutHasLiveClock(f Frame) bool {
	for _, clock := range f.FanoutLineClocks {
		if !clock.Start.IsZero() && clock.End.IsZero() {
			return true
		}
	}
	return false
}

// renderFrameLinesWithAgents renders a frame and, for a fanout block, reports
// which subagent owns each rendered line. Every other kind reports nil: their
// ownership, when they have any, is the frame's own AgentID.
func renderFrameLinesWithAgents(f Frame, width int, theme DiffTheme, spinnerPhase int, cwdOpt ...string) ([]string, []string) {
	if f.Kind == FrameThinking {
		return trimTrailingBlank(thinkingDisplayLinesWithWidth(f, width)), nil
	}
	if f.Kind == FrameRaw {
		// Verbatim, already-styled lines (status text such as the OAuth URL).
		// No markdown, no re-wrap.
		return splitCapturedLines(f.Content), nil
	}
	if f.Kind == FrameBannerInfo {
		// The startup card is laid out for the painted width on every
		// repaint, so a terminal resize reflows it (renderBlockFull's cache
		// keys on width).
		return forebrainBannerLines(f.Title, f.Content, width), nil
	}

	var buf bytes.Buffer
	cwd := ""
	if len(cwdOpt) > 0 {
		cwd = strings.TrimSpace(cwdOpt[0])
	}
	sr := newRendererAt(&buf, &buf, cwd)
	// The block is laid out at the width it is given, carried by the scratch
	// renderer itself. It used to be passed by overwriting the process-wide
	// terminal size for the duration of the render, which any other goroutine
	// asking for the terminal size meanwhile read as the real one.
	sr.layoutWidth = width
	sr.fullBodyMode = true
	sr.diffTheme = theme
	// Inherit the live spinner phase so running-tool headers render the correct
	// Braille spinner frame (renderCompactFrame reads r.spinnerPhase).
	sr.spinnerPhase = spinnerPhase

	switch f.Kind {
	case FrameAssistant:
		sr.renderAssistant(f)
	case FrameUser:
		sr.renderUserMessage(f.Content)
	case FrameTool:
		sr.renderCompactFrame(f, "tool", "214")
	case FrameError:
		sr.renderCompactFrame(f, "error", "203")
	case FramePlan:
		sr.renderCompactFrame(f, "plan", "141")
	case FrameSystem:
		sr.renderCompactFrame(f, "system", "244")
	case FrameStatus:
		sr.renderStatus(f)
	case FrameFanout:
		sr.renderFanout(f)
	case FrameMemoryCompact:
		sr.renderMemoryCompact(f)
	case FrameMigration:
		sr.renderMigration(f)
	case FrameSkillInstall:
		sr.renderSkillInstall(f)
	case FrameGoal:
		sr.renderGoal(f)
	case FrameDeliverables:
		sr.renderDeliverables(f)
	default:
		sr.renderCompactFrame(f, "system", "244")
	}
	lines := splitCapturedLines(buf.String())
	if color := cardRuleColor(f); color != "" {
		lines = paintCardCorner(lines, color)
	}
	if f.Kind != FrameFanout {
		return lines, nil
	}
	return lines, fanoutLineAgents(f.FanoutLineAgents, sr.fanoutLineOwners, len(lines))
}

// fanoutLineAgents resolves the scratch renderer's per-line content-index map
// against the frame's per-content-line agents, producing one agent id per
// rendered line. It is clamped to the rendered line count because
// splitCapturedLines drops trailing blank rows the renderer emitted.
func fanoutLineAgents(contentAgents []string, owners []int, renderedLines int) []string {
	if len(contentAgents) == 0 || len(owners) == 0 || renderedLines <= 0 {
		return nil
	}
	out := make([]string, renderedLines)
	for i := 0; i < renderedLines && i < len(owners); i++ {
		owner := owners[i]
		if owner < 0 || owner >= len(contentAgents) {
			continue
		}
		out[i] = contentAgents[owner]
	}
	return out
}

// splitCapturedLines converts the raw byte stream a scratch renderer wrote
// (lines ended with "\r\n", styled with ANSI) into clean viewport rows: split
// on "\n", drop the carriage return each line carries, trim trailing blank
// rows so block spacing is uniform, and strip stray BEL bytes so a model or
// tool emitting 0x07 does not ring the terminal bell. Embedded styling escapes
// are preserved.
func splitCapturedLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	raw := strings.Split(s, "\n")
	out := make([]string, 0, len(raw))
	for _, line := range raw {
		// One full control-character cleaning at the capture boundary: tabs
		// expanded to tab stops, inline \r \v \f \b BEL dropped, every CSI
		// but SGR/EL dropped. Unbounded width: only cleaning happens here,
		// the canvas cuts at the physical row budget when it paints.
		out = append(out, fitPaintRow(strings.TrimRight(line, "\r"), math.MaxInt))
	}
	return trimTrailingBlank(out)
}

// statusMarker returns the status indicator for a collapsible block header.
// Tools: ⠋ (animated Braille spinner) running, ● complete, ◆ plan-mode,
// ○ awaiting-approval.  Thinking: △ streaming, ▲ finalized.
//
// spinnerPhase rotates the running-tool spinner; the viewport painter advances
// it on each repaint so in-flight tools visibly spin.
func statusMarker(f Frame, spinnerPhase int) string {
	if f.Kind == FrameThinking {
		if f.Final {
			return thinkComplete
		}
		return thinkRunning
	}
	// Plan-mode tools get a diamond marker.
	if f.Kind == FrameTool {
		lowerTitle := strings.ToLower(strings.TrimSpace(f.Title))
		if lowerTitle == "enter_plan_mode" || lowerTitle == "exit_plan_mode" {
			return "◆"
		}
		// A failed skill load is a definite failure, matching the ✗ the full
		// renderer draws for the same frame.
		if skillCardStatus(f) == "failed" {
			return "✗"
		}
		// A peer send card keeps its direction glyph when folded: the collapsed
		// header is the same card, and a ● there would contradict the ↗ (or ✗)
		// the expanded card draws.
		if lowerTitle == "peer_send" {
			switch {
			case toolStatusFailed(f):
				return "✗"
			case peerSendWentOut(f):
				return "↗"
			}
		}
		// A canceled call draws the same open circle the expanded card does.
		if toolStatusCanceled(f) {
			return toolRunning
		}
	}
	// A card that names its own mark keeps it folded too, the same rule the
	// full render applies (renderCompactFrame): a peer letter's ↘ is what the
	// card is. Tool state glyphs below are a tool card's business.
	if f.Kind != FrameTool {
		if m := strings.TrimSpace(f.Marker); m != "" {
			return m
		}
	}
	// Tool, compact, and other blocks: running/suspended vs complete.
	if !f.Final || toolStatusPending(f) {
		// A running (executing, not awaiting-approval) tool shows an animated
		// Braille spinner. Awaiting-approval and non-tool live blocks keep the
		// static open circle.
		if toolStatusRunning(f) && !toolStatusAwaitingApproval(f) {
			return spinnerGlyphs[spinnerPhase%len(spinnerGlyphs)]
		}
		return toolRunning
	}
	return toolComplete
}

func truncationHint(remaining int, kind FrameKind) string {
	// Match the continuation-line prefix of the body so the hint aligns
	// with the tool output / thinking lines above it.
	prefix := "    " // tool continuation prefix
	if kind == FrameThinking {
		prefix = "  " // thinking body prefix (after "▸ " replacement)
	}
	return lipgloss.NewStyle().Faint(true).Render(prefix + fmt.Sprintf("··· %d more lines (click to expand)", remaining))
}

func defaultFrameTitle(f Frame) string {
	switch f.Kind {
	case FrameTool:
		return "tool"
	case FrameError:
		return "error"
	case FramePlan:
		return "plan"
	case FrameSystem:
		return "system"
	case FrameMemoryCompact:
		return "compact"
	default:
		return "details"
	}
}

func headerStyleForFrame(f Frame) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(lipgloss.Color(headerColorForFrame(f)))
}

// headerColorForFrame is the colour a folded header is drawn in, which its
// wrapped rows' rule shares.
func headerColorForFrame(f Frame) string {
	switch f.Kind {
	case FrameTool:
		return toolHeaderColor(f)
	case FrameError:
		return "203"
	case FramePlan:
		return "141"
	case FrameMemoryCompact:
		// The folded checkpoint draws renderMemoryCompact's own header, so
		// its rule takes that header's title colour.
		return compactTitleColor(f)
	}
	return "244"
}

// maxFoldSummaryRunes caps the plain-text length of a fold header summary. A
// fold header is a one-line disclosure label; some replayed/error frames carry
// a multi-KB Summary that would otherwise wrap into hundreds of header lines
// (and, before wrapCardLine was made O(n), freeze the TUI on the renderer
// lock). 200 runes is well beyond any legitimate one-line summary.
const maxFoldSummaryRunes = 200

func blockHeaderSummary(f Frame) string {
	summary := strings.TrimSpace(f.Summary)
	if summary == "" {
		return ""
	}
	if runes := []rune(summary); len(runes) > maxFoldSummaryRunes {
		summary = string(runes[:maxFoldSummaryRunes]) + "…"
	}
	return lipgloss.NewStyle().Faint(true).Render(summary)
}

// maxInt returns the larger of two ints. (Previously defined in the deleted
// transcript_pager.go; relocated here as the viewport is its primary user.)
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// blankRowPattern matches the escapes a visually empty row can carry: SGR
// styling plus erase-in-line (\x1b[K, \x1b[2K), which the append-only renderers
// emit to paint a spacer row in the default background. Neither puts a glyph on
// screen, so a row consisting only of these is blank. Kept separate from
// sgrPattern, which measures display width and must not swallow non-SGR CSI.
var blankRowPattern = regexp.MustCompile(`\x1b\[[0-9;]*[mK]`)

// trimTrailingBlank removes trailing all-blank rows (after stripping ANSI) so
// every block ends on real content; renderViewport separates blocks with a
// single blank row, so a spacer row left on a block would double that gap.
func trimTrailingBlank(lines []string) []string {
	end := len(lines)
	for end > 0 && strings.TrimSpace(blankRowPattern.ReplaceAllString(lines[end-1], "")) == "" {
		end--
	}
	return lines[:end]
}

// viewport_screen.go is the interactive alt-screen compositor: it owns the whole
// terminal, painting a scrollable transcript region (rendered from the retained
// viewModel by viewport.go) above a bottom-pinned composer on every change. It
// replaces the legacy append-only stream for real terminals; the plain path in
// renderer.go survives only for non-TTY/pipe output.
//
// The composer block is built here as pure []string + cursor coordinates by
// reusing the exact leaf formatters the legacy inline composer uses
// (layoutNormalComposer, formatComposerPendingInputPreview, the shared-block
// line styles, the footer/overlay formatters) — only the OUTPUT SHAPE changes,
// from "write to terminal at a relative cursor" to "return lines for absolute
// placement". So the composer looks byte-for-byte identical; only its position
// (pinned bottom) and the transcript above it (redrawable) are new.

// composerBlock is the composer rendered to absolute lines plus the cursor's
// position within them. cursorRow/cursorCol are 0-based offsets into lines.
// When the block is taller than the allocated composer area, lines holds the
// visible slice and fullLines/scrollOffset preserve the un-scrolled source so
// selection anchors and line lookup stay stable as the user scrolls.
type composerBlock struct {
	lines        []string
	cursorRow    int
	cursorCol    int
	fullLines    []string // nil when lines is the full block
	scrollOffset int      // rows the visible slice is shifted down from fullLines
	// text records where the editable composer text sits inside the block so a
	// mouse click on one of its rows can be resolved back to a caret position
	// in the composer buffer. Zero for overlay blocks, which own their own
	// fields and hit-test them themselves.
	text composerTextArea
	// progressRow is the block-local (full, un-scrolled) index of the row that
	// carries the plan-progress token ☑N/M, or -1 when this block shows none —
	// a read-only composer, an overlay, or a status line whose token the
	// terminal width cut off. progressStart/progressEnd are the token's display
	// columns within that row, so the hit zone is the token actually drawn.
	hasProgress   bool
	progressRow   int
	progressStart int
	progressEnd   int
	// hasPeer says this block drew the footer's ⇄ N token (peerRow is the
	// block-local, un-scrolled index of its row; peerStart/peerEnd the token's
	// display columns). The flag is what says "none": a block that never sets
	// these — an overlay, a read-only composer with menu rows — has the zero
	// value, and a zero peerRow would otherwise read as its first row.
	hasPeer            bool
	peerRow            int
	peerStart, peerEnd int
	// hasMemories says the same for the footer's read-only `memories M/N`
	// entry: memRow is its row, memStart/memEnd its display columns.
	hasMemories      bool
	memRow           int
	memStart, memEnd int
	// hasProcesses says the same for the footer's ⚙ N entry: procRow is its
	// row, procStart/procEnd its display columns (plan 654).
	hasProcesses       bool
	procRow            int
	procStart, procEnd int
}

// progressScreenSpan maps the progress token to the screen cell it was painted
// on, given the body height the composer block starts below. A vertically
// scrolled composer moves the token with its row, and a token scrolled out of
// the visible slice has no screen span at all (row -1): there is nothing on
// screen to hover or click.
func (b composerBlock) progressScreenSpan(bodyHeight int) screenSpan {
	if !b.hasProgress {
		return screenSpan{row: -1}
	}
	visible := b.progressRow - b.scrollOffset
	if visible < 0 || visible >= len(b.lines) {
		return screenSpan{row: -1}
	}
	return screenSpan{row: bodyHeight + visible, startCol: b.progressStart, endCol: b.progressEnd}
}

// peerScreenSpan maps the footer's ⇄ N token to the screen cell it was painted
// on, the way progressScreenSpan does for the plan token.
func (b composerBlock) peerScreenSpan(bodyHeight int) screenSpan {
	if !b.hasPeer {
		return screenSpan{row: -1}
	}
	visible := b.peerRow - b.scrollOffset
	if visible < 0 || visible >= len(b.lines) {
		return screenSpan{row: -1}
	}
	return screenSpan{row: bodyHeight + visible, startCol: b.peerStart, endCol: b.peerEnd}
}

// processesScreenSpan maps the footer's ⚙ N token to the screen cell it was
// painted on, the way peerScreenSpan does for the ⇄ count (plan 654).
func (b composerBlock) processesScreenSpan(bodyHeight int) screenSpan {
	if !b.hasProcesses {
		return screenSpan{row: -1}
	}
	visible := b.procRow - b.scrollOffset
	if visible < 0 || visible >= len(b.lines) {
		return screenSpan{row: -1}
	}
	return screenSpan{row: bodyHeight + visible, startCol: b.procStart, endCol: b.procEnd}
}

// memoriesScreenSpan maps the footer's read-only `memories M/N` entry to the
// screen cell it was painted on, the way peerScreenSpan does for the ⇄ count.
func (b composerBlock) memoriesScreenSpan(bodyHeight int) screenSpan {
	if !b.hasMemories {
		return screenSpan{row: -1}
	}
	visible := b.memRow - b.scrollOffset
	if visible < 0 || visible >= len(b.lines) {
		return screenSpan{row: -1}
	}
	return screenSpan{row: bodyHeight + visible, startCol: b.memStart, endCol: b.memEnd}
}

// composerTextArea records where a composerBlock renders the composer buffer.
// rows are consecutive block lines starting at firstLine, indexed in the
// block's full (un-scrolled) line space so a scrolled composer resolves clicks
// through the same table. runes is the buffer as the card shows it, with the SGR
// styling of its chips removed — the rune space of the buffer the raw reader
// owns — and trimmed is how many runes the display dropped from the head of the
// buffer, which the resolved offset adds back so the caret refers to the buffer
// the raw reader owns rather than to the card's rendering of it.
type composerTextArea struct {
	runes     []rune
	trimmed   int
	firstLine int
	rows      []composerTextRow
}

// composerTextRow is one rendered row of composer text: the display width of
// the prompt marker or indent that precedes the text on that row, and the
// half-open rune range of composerTextArea.runes the row shows. A soft-wrapped
// row ends before the whitespace the wrap consumed, so a click past the last
// word lands at the end of the visible text rather than inside the break.
type composerTextRow struct {
	prefixWidth int
	startRune   int
	endRune     int
}

// caretAt maps a click at 0-based display column col on the block line at index
// line to a caret position in the composer buffer. ok is false when the line
// carries no composer text (a border, the footer, the status or preview rows).
func (a composerTextArea) caretAt(line, col int) (int, bool) {
	idx := line - a.firstLine
	if idx < 0 || idx >= len(a.rows) {
		return 0, false
	}
	row := a.rows[idx]
	return a.trimmed + row.startRune + caretIndexForClick(a.runes[row.startRune:row.endRune], row.prefixWidth, col), true
}

// selectionEndAt is caretAt's counterpart for a selection's end anchor: the same
// row and prefix resolution, but the column is a cell boundary, so it resolves
// past the rune its last cell covers (see runeIndexPastVisualCol). ok is false
// for the same lines caretAt rejects.
func (a composerTextArea) selectionEndAt(line, col int) (int, bool) {
	idx := line - a.firstLine
	if idx < 0 || idx >= len(a.rows) {
		return 0, false
	}
	row := a.rows[idx]
	return a.trimmed + row.startRune + selectionEndIndexForClick(a.runes[row.startRune:row.endRune], row.prefixWidth, col), true
}

// selectionRunes maps a selection expressed as two cells of the block this
// area belongs to onto the buffer the area describes. A selection that starts
// above the text starts at its first rune, one that ends below it ends at its
// last, and columns are clamped to the row they land on — the same clamping
// caretAt does for a click. ok is false when the two cells do not cover any
// rune.
//
// The anchors arrive in drag order, so a reverse drag hands over its right end
// first; they are ordered here the way the painter orders them before it reads
// them (see applySelectionHighlight). Only then do the two halves keep their own
// rules: the start anchor is a cell that belongs to a rune, the end anchor is
// the boundary after the cells it covers — which is why a drag that stops inside
// a wide rune still takes that rune whole, as the highlight shows it.
func (a composerTextArea) selectionRunes(startLine, startCol, endLine, endCol int) (start, end int, ok bool) {
	if len(a.rows) == 0 {
		return 0, 0, false
	}
	if startLine > endLine || (startLine == endLine && startCol > endCol) {
		startLine, startCol, endLine, endCol = endLine, endCol, startLine, startCol
	}
	endOfText := a.trimmed + len(a.runes)
	last := a.firstLine + len(a.rows) - 1
	at := func(line, col int, resolve func(int, int) (int, bool)) int {
		switch {
		case line < a.firstLine:
			return 0
		case line > last:
			return endOfText
		}
		// A row inside the text always resolves; the lines outside it are the
		// two cases above.
		offset, _ := resolve(line, col)
		return offset
	}
	start = at(startLine, startCol, a.caretAt)
	end = at(endLine, endCol, a.selectionEndAt)
	return start, end, end > start
}

// composerTextRowsFromSpans converts the wrap spans of the displayed composer
// text into the per-row rune ranges a click is resolved through. text is the
// string the spans index — the styled one the card lays out — but the offsets
// are counted with that styling removed, because they become offsets in the
// buffer the raw input reader owns, which carries no escapes. Spans are byte
// offsets into the text as laid out, which includes the argument hint appended
// after the buffer's own text; ranges are clamped to the buffer so a click on
// the hint lands at the end of what the user actually typed.
func composerTextRowsFromSpans(text string, spans []visualLineSpan) []composerTextRow {
	rows := make([]composerTextRow, len(spans))
	runeAt := func(byteOffset int) int {
		if byteOffset > len(text) {
			byteOffset = len(text)
		}
		return utf8.RuneCountInString(composerPlainText(text[:byteOffset]))
	}
	for i, span := range spans {
		start := runeAt(span.startByte)
		end := runeAt(span.endByte)
		if end < start {
			end = start
		}
		rows[i] = composerTextRow{
			prefixWidth: normalComposerLinePrefixWidth(i),
			startRune:   start,
			endRune:     end,
		}
	}
	return rows
}

// normalizeComposerText folds the buffer's line endings the way the composer
// card displays them. The card additionally trims leading newlines, which is
// what composerTextArea.trimmed accounts for when a click is resolved back to
// an offset in the buffer.
func normalizeComposerText(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
}

// composerDisplayText is the buffer as the composer card actually shows it:
// line endings folded, and the leading newlines the card never draws removed.
// It is the single definition of "what the composer currently holds", and
// everything that reads the composer as text must go through it — the
// renderer's slash-mode switch, the slash picker's activation, the argument
// hint. A draft of "\n/" draws as "/" and submits as a slash command, so a
// second reading that compares the raw buffer instead would silently disagree
// with both the screen and the executor.
func composerDisplayText(text string) string {
	return strings.TrimLeft(normalizeComposerText(text), "\n")
}

// composerPlainText is the composer text as the buffer holds it: the display
// string the card lays out, with the SGR styling the composer adds for its chips
// ([Image #1], [Pasted Content N chars]) removed. Click-to-caret and the caret's
// own visual position work in this rune space, because it is the rune space of
// the buffer the raw input reader owns; a styled string used as a coordinate
// space counts every escape byte as a phantom column and every escape rune as a
// phantom caret position.
func composerPlainText(displayText string) string {
	return sgrPattern.ReplaceAllString(displayText, "")
}

// buildComposerBlock renders the composer + transient status + pending-input
// preview + slash/roster overlay to a flat line slice. It mirrors
// renderComposerWithOverlayLocked's content exactly; the structural difference
// is that lines are returned for the painter to place at the bottom of the
// screen rather than written at a relative cursor offset.
func (r *Renderer) buildComposerBlock(cs ComposerRenderState, termWidth int) composerBlock {
	// Keep the raw input reader's visual-line computation in sync with the
	// current composer content width (soft-wrap width).
	composerContentWidth.Store(int32(normalComposerContentWidth(termWidth)))

	composerText := composerDisplayText(cs.Text)
	statusText := strings.TrimSpace(r.transientStatusTextLocked())

	footerText, footerToks := r.composerFooterLine(termWidth)
	if cs.ReadOnly {
		return r.buildReadOnlyComposerBlock(cs, statusText, footerText, footerToks, termWidth)
	}
	previewLines := formatComposerPendingInputPreview(cs.PendingInput, termWidth)

	slashMode := strings.HasPrefix(composerText, "/")
	if slashMode {
		return r.buildSlashComposerBlock(cs, composerText, statusText, footerText, footerToks, previewLines, cs.OverlayRows, termWidth)
	}
	return r.buildNormalComposerBlock(cs, composerText, statusText, footerText, footerToks, previewLines, cs.OverlayRows, cs.AgentRoster, termWidth)
}

// buildReadOnlyComposerBlock lays out a composer that takes no input: the status
// row while something is running, the footer — and no input box, because there
// is nothing to type into it. It draws no agent roster either: the roster is a
// keyboard control and this view's reader drops every byte but Esc, so a roster
// here would be painted rows that can never answer (agentRosterOperable). A
// subagent's view is read-only exactly while that subagent is idle (owner,
// 2026-10-26): an idle subagent belongs to the agent that dispatched it, and the
// view still has to say which one it shows and how to leave.
func (r *Renderer) buildReadOnlyComposerBlock(cs ComposerRenderState, statusText, footerText string, toks footerTokens, termWidth int) composerBlock {
	lines := make([]string, 0, 4)
	hasProgress, progressRow, progressStart, progressEnd := false, -1, 0, 0
	if statusText != "" {
		// Keep the live status visually separate from the transcript's last
		// retained row, the way the editable composer does.
		lines = append(lines, "")
		statusLine, startCol, endCol, hasToken := r.composerStatusLine(statusText, termWidth)
		lines = append(lines, statusLine)
		if hasToken {
			// The plan-progress entry is the token on this row: its own cells
			// are the hit zone, nothing else on the row is.
			hasProgress, progressRow, progressStart, progressEnd = true, len(lines)-1, startCol, endCol
		}
		lines = append(lines, "")
	}
	// This view has no spacer row above the card, so a hint adds its rows
	// between the last row this view already had and the footer.
	if hint := r.composerHintRows(termWidth); len(hint) > 0 {
		lines = append(lines, hint...)
	}
	hasPeer, peerRow := false, 0
	hasMemories, memRow := false, 0
	hasProcesses, procRow := false, 0
	if len(cs.OverlayRows) == 0 {
		lines = append(lines, sharedBlockFooterStyle+footerText+sharedBlockReset)
		if toks.peerShown {
			hasPeer, peerRow = true, len(lines)-1
		}
		if toks.memoriesShown {
			hasMemories, memRow = true, len(lines)-1
		}
		if toks.processesShown {
			hasProcesses, procRow = true, len(lines)-1
		}
	}
	if len(cs.OverlayRows) > 0 {
		lines = append(lines, r.composerMenuLines(cs.OverlayRows, termWidth)...)
	}
	for i := range lines {
		lines[i] = stripTerminalBells(lines[i])
	}
	// No caret: there is no text to place it in.
	return composerBlock{lines: lines, cursorRow: -1, hasProgress: hasProgress, progressRow: progressRow, progressStart: progressStart, progressEnd: progressEnd,
		hasPeer: hasPeer, peerRow: peerRow, peerStart: toks.peerStart, peerEnd: toks.peerEnd,
		hasMemories: hasMemories, memRow: memRow, memStart: toks.memoriesStart, memEnd: toks.memoriesEnd,
		hasProcesses: hasProcesses, procRow: procRow, procStart: toks.processesStart, procEnd: toks.processesEnd}
}

// composerFooterText is the footer line as it is drawn, without the geometry of
// the ⇄ N entry on it: every reader that only wants the words (the footer's own
// tests, the subagent view's footer) says so here.
func (r *Renderer) composerFooterText(termWidth int) string {
	text, _ := r.composerFooterLine(termWidth)
	return text
}

// footerTokens locates the footer's two clickable entries on the final
// rendered line: the ⇄ N peer count and the read-only `memories M/N` recall
// entry, each as a display-column span. An entry that is not on the line —
// nothing to count, or the terminal width cut it — is not shown.
type footerTokens struct {
	peerStart, peerEnd           int
	peerShown                    bool
	memoriesStart, memoriesEnd   int
	memoriesShown                bool
	processesStart, processesEnd int
	processesShown               bool
}

// composerFooterLine is the footer line plus where its clickable entries landed
// on it: the ⇄ N token's display columns and whether it is there at all, and
// the same for the read-only memories entry.
func (r *Renderer) composerFooterLine(termWidth int) (text string, tokens footerTokens) {
	left, right := r.composerFooterSidesLocked()
	if r.ctrlCExitHint {
		left = ctrlCExitHintText
	}
	if left == "" {
		left = " "
	}
	footerMaxWidth := termWidth - sharedBlockFooterTruncateExtraRoom
	if footerMaxWidth > 0 {
		if clip := r.clipNotificationText(); clip != "" {
			right = clip
		} else if rate := formatSessionOutputRate(r.sessionOutputRates.get(r.activeView)); rate != "" && !r.ctrlCExitHint {
			leftTrimmed := strings.TrimSpace(left)
			combined := rate
			if rightTrimmed := strings.TrimSpace(right); rightTrimmed != "" {
				combined = rate + "  " + rightTrimmed
			}
			if leftTrimmed == "" || runewidth.StringWidth(leftTrimmed)+3+runewidth.StringWidth(combined) <= footerMaxWidth {
				right = combined
			}
		}
		left = layoutComposerFooter(left, right, footerMaxWidth)
	}
	tokens.peerStart, tokens.peerEnd, tokens.peerShown = footerPeerToken(left)
	tokens.memoriesStart, tokens.memoriesEnd, tokens.memoriesShown = footerMemoriesToken(left)
	tokens.processesStart, tokens.processesEnd, tokens.processesShown = footerProcessesToken(left)
	return left, tokens
}

// memoriesFooterToken is the footer segment's own leading words
// (memoryRecallFooterSegment); nothing else on the line carries them.
const memoriesFooterToken = "memories "

// footerMemoriesToken locates the read-only `memories M/N` entry in a rendered
// footer line's plain text and returns its display-column span, measured on the
// FINAL line the way footerPeerToken measures the ⇄ count: an entry the width
// cut in half is not an entry, so a click can only land on a count the reader
// can read.
func footerMemoriesToken(text string) (startCol, endCol int, ok bool) {
	idx := strings.LastIndex(text, memoriesFooterToken)
	if idx < 0 {
		return 0, 0, false
	}
	end := idx + len(memoriesFooterToken)
	from := end
	for end < len(text) && text[end] >= '0' && text[end] <= '9' {
		end++
	}
	if end == from || end >= len(text) || text[end] != '/' {
		return 0, 0, false
	}
	end++
	from = end
	for end < len(text) && text[end] >= '0' && text[end] <= '9' {
		end++
	}
	if end == from {
		return 0, 0, false // no recalled count: nothing to open
	}
	if strings.HasPrefix(text[end:], "…") {
		return 0, 0, false
	}
	startCol = runewidth.StringWidth(text[:idx])
	return startCol, startCol + runewidth.StringWidth(text[idx:end]), true
}

// footerPeerToken locates the ⇄ N segment in a rendered footer line's plain
// text and returns its display-column span, measured on the FINAL line — after
// the truncation to the terminal width — so the entry the user can click is
// exactly the token they can see: a token the width cut is not an entry. The
// segment is the footer's own (peerTreeFooterSegment); nothing else on the
// line carries the glyph.
func footerPeerToken(text string) (startCol, endCol int, ok bool) {
	idx := strings.LastIndex(text, "⇄")
	if idx < 0 {
		return 0, 0, false
	}
	// The segment is the glyph, a space and the count (peerTreeFooterSegment).
	end := idx + len("⇄")
	if end < len(text) && text[end] == ' ' {
		end++
	}
	digitsFrom := end
	for end < len(text) && text[end] >= '0' && text[end] <= '9' {
		end++
	}
	if end == digitsFrom {
		return 0, 0, false // no count: nothing to open
	}
	if strings.HasPrefix(text[end:], "…") {
		return 0, 0, false
	}
	startCol = runewidth.StringWidth(text[:idx])
	return startCol, startCol + runewidth.StringWidth(text[idx:end]), true
}

// footerProcessesToken locates the ⚙ N segment in a rendered footer line's
// plain text and returns its display-column span, measured on the FINAL line
// the way footerPeerToken measures the ⇄ count: a token the width cut is not
// an entry. The segment is the footer's own (processesFooterSegment); nothing
// else on the line carries the glyph (plan 654).
func footerProcessesToken(text string) (startCol, endCol int, ok bool) {
	idx := strings.LastIndex(text, "⚙")
	if idx < 0 {
		return 0, 0, false
	}
	// The segment is the glyph, a space and the count (processesFooterSegment).
	end := idx + len("⚙")
	if end < len(text) && text[end] == ' ' {
		end++
	}
	digitsFrom := end
	for end < len(text) && text[end] >= '0' && text[end] <= '9' {
		end++
	}
	if end == digitsFrom {
		return 0, 0, false // no count: nothing to open
	}
	if strings.HasPrefix(text[end:], "…") {
		return 0, 0, false
	}
	startCol = runewidth.StringWidth(text[:idx])
	return startCol, startCol + runewidth.StringWidth(text[idx:end]), true
}

// composerFooterSidesLocked builds the two halves of the footer for whichever
// view is on screen. Caller holds r.mu.
//
// The conversation's footer answers "what is this session running and how much
// context is left". A subagent's view answers the first question about that
// subagent instead: the model is the one its type resolved to. Its right half
// answers the second question about that subagent — how much of its own
// context window is left — the same way the conversation's does about the
// conversation (owner requirement 4, formatComposerTokenStats).
func (r *Renderer) composerFooterSidesLocked() (string, string) {
	if view := strings.TrimSpace(r.activeView); view != "" {
		return r.subagentFooterLeftLocked(view), formatComposerTokenStats(r.composerTokens.get(view))
	}
	lead := ""
	if r.batchReadOnly {
		// A batch execution has no mode and no next turn to prepare for, so
		// the footer says what the terminal is instead (plan 152).
		lead = batchReadOnlyFooterLabel
	} else if r.planMode {
		// Plan mode outranks full access when both hold: the next turn is
		// being prepared in plan mode, and the posture it would run under is
		// the second thing to know, not the first (plan 215 §3.6).
		lead = planModeFooterLabel
	} else if r.fullAccess {
		lead = fullAccessFooterLabel
	}
	return joinFooterSegments(lead, r.footer.Model, effortFooterLabel(r.footer.ReasoningEffort),
			memoryRecallFooterSegment(r.memoryRecall), peerTreeFooterSegment(r.peerCount), processesFooterSegment(r.processCount)),
		formatComposerTokenStats(r.composerTokens.get(""))
}

// memoryRecallFooterSegment is the footer's read-only memories entry: how many
// of the memories that entered this session's context the model cited, over
// how many entered at all (plan 585). Nothing when nothing was recalled — an
// empty count would be a line about nothing, and an entry nobody can open.
func memoryRecallFooterSegment(counts memoryRecallCounts) string {
	if counts.Recalled < 1 {
		return ""
	}
	return "memories " + strconv.Itoa(counts.Cited) + "/" + strconv.Itoa(counts.Recalled)
}

// effortFooterLabel is the footer's thinking-level segment: the level's wire
// value, which the one label table already answers in lower case — none reads
// none, xhigh reads xhigh — so the segment says exactly what the request sends.
// Nothing at all when the conversation pins no level: a conversation that pins
// nothing has nothing to report, and the word a sentence would use for it
// ("default") never stands in for a level the user did not choose.
func effortFooterLabel(level string) string {
	if strings.TrimSpace(level) == "" {
		return ""
	}
	return turn.EffortEnglishLabel(level)
}

// peerTreeFooterSegment is the footer's ⇄ count: how many other agents are
// working in this conversation's directory tree. Nothing when there are none —
// working alone is the ordinary case rather than a fact — and the count alone
// when there are, since there is no room to name them (plan 199 §3.5).
func peerTreeFooterSegment(count int) string {
	if count <= 0 {
		return ""
	}
	return "⇄ " + strconv.Itoa(count)
}

// processesFooterSegment is the footer's ⚙ count: how many of this
// conversation's background processes are still running. Nothing when there
// are none — no background work is the ordinary case — and the count alone
// when there are (plan 654).
func processesFooterSegment(count int) string {
	if count < 1 {
		return ""
	}
	return "⚙ " + strconv.Itoa(count)
}

// subagentFooterLeftLocked names the subagent whose view is open, how to leave
// it, and what it is running on. Caller holds r.mu.
//
// The roster key is shortened to the same four characters the roster panel uses
// to tell two agents of one type apart: the whole "subagent-<uuid>" is 45
// columns, which used to push the model and effort off the end of the line
// entirely.
//
// The model is the one this execution's spawn announced — a dispatch-time
// override, a type's own chain, or nothing. Nothing means the spawn predates
// executions carrying models (a replayed old session): the segment is left out
// rather than answered with the conversation's model, which the run may never
// have used.
func (r *Renderer) subagentFooterLeftLocked(agentID string) string {
	agentType := r.subagentTypes[agentID]
	model, effort := r.subagentModels[agentID].Model, r.subagentModels[agentID].ReasoningEffort
	return joinFooterSegments(
		"viewing "+joinFooterSegments(agentType, shortAgentID(agentID)),
		"esc to return", model, effortFooterLabel(effort),
	)
}

// joinFooterSegments joins the non-empty segments of one footer half with the
// separator the footer uses throughout.
func joinFooterSegments(segments ...string) string {
	kept := make([]string, 0, len(segments))
	for _, segment := range segments {
		if segment = strings.TrimSpace(segment); segment != "" {
			kept = append(kept, segment)
		}
	}
	return strings.Join(kept, " ")
}

func (r *Renderer) buildNormalComposerBlock(cs ComposerRenderState, composerText, statusText, footerText string, toks footerTokens, previewLines []string, overlayRows []OverlayRow, roster AgentRosterSnapshot, termWidth int) composerBlock {
	displayText := composerText
	if cs.ArgumentHint != "" {
		displayText = composerText + "\x1b[38;5;245m " + cs.ArgumentHint + sharedBlockReset
	} else if cs.SuggestionGhost != "" && strings.TrimSpace(composerText) == "" {
		// The next-step ghost: dim placeholder text the reader can take with
		// Tab/Right or send with Enter, never part of the draft itself.
		displayText = "\x1b[38;5;245m" + cs.SuggestionGhost + sharedBlockReset
	}
	layout := layoutNormalComposer(displayText, cs.Cursor, termWidth)
	rosterVisible := len(overlayRows) == 0 && agentRosterHasLiveSubagent(roster)
	rosterLines := []string(nil)
	if rosterVisible {
		// The cursor is the renderer's own state — keyed by agent, kept on
		// the view by every view change — so it is resolved here, against
		// the renderer that owns it, rather than tracked by the caller.
		marked := agentRosterMarkedIndex(roster, cs.RosterFocused, r.rosterCursorIndex(roster))
		rosterLines = formatAgentRosterLines(roster, cs.RosterFocused, marked, termWidth)
	}

	lines := make([]string, 0, len(layout.lines)+len(previewLines)+len(rosterLines)+8)
	hasProgress, progressRow, progressStart, progressEnd := false, -1, 0, 0
	hasPeer, peerRow := false, 0
	hasMemories, memRow := false, 0
	hasProcesses, procRow := false, 0
	if statusText != "" {
		// Keep the live status visually separate from the transcript's last
		// retained row. The composer block is painted immediately after the
		// transcript region, so this leading row is the boundary spacing.
		lines = append(lines, "")
		statusLine, startCol, endCol, hasToken := r.composerStatusLine(statusText, termWidth)
		lines = append(lines, statusLine)
		if hasToken {
			hasProgress, progressRow, progressStart, progressEnd = true, len(lines)-1, startCol, endCol
		}
	}
	if statusText != "" && len(previewLines) > 0 {
		lines = append(lines, "")
	}
	if len(previewLines) > 0 {
		lines = append(lines, previewLines...)
	}
	// The hint rows double as the spacer above the card: with no preview
	// queued they are the rows that would have been blank anyway, and with a
	// preview they add transient rows rather than hiding the hint — the same
	// way a queued preview itself makes the composer taller.
	if hint := r.composerHintRows(termWidth); len(hint) > 0 {
		lines = append(lines, hint...)
	} else if len(previewLines) == 0 {
		lines = append(lines, "")
	}
	cursorRow := len(lines) + 1 // +1 for the leading border line below
	cursorCol := layout.cursorCol
	textArea := composerTextArea{
		runes:     []rune(composerPlainText(composerText)),
		trimmed:   utf8.RuneCountInString(normalizeComposerText(cs.Text)) - utf8.RuneCountInString(composerText),
		firstLine: cursorRow,
		rows:      composerTextRowsFromSpans(composerText, layout.spans),
	}
	lines = append(lines, strings.TrimRight(renderSharedBlockBorderLine(termWidth), "\r\n"))
	for i, line := range layout.lines {
		if i == 0 {
			lines = append(lines, strings.TrimRight(renderSharedBlockPromptLine(line, termWidth), "\r\n"))
			continue
		}
		lines = append(lines, strings.TrimRight(renderSharedBlockContinuationLine(line, termWidth), "\r\n"))
	}
	cursorRow += layout.cursorRowFromTop
	lines = append(lines, strings.TrimRight(renderSharedBlockBorderLine(termWidth), "\r\n"))
	if cs.SlashMenu == nil && len(overlayRows) == 0 {
		// The footer is laid out to exactly the terminal width, so its last
		// painted cell sits in the deferred-wrap column; a trailing \x1b[K
		// would erase that cell on terminals that keep the wrap pending
		// through it (macOS Terminal.app). No EL: the paint loop pre-clears
		// each row with \x1b[2K, so there is nothing left for it to do.
		lines = append(lines, sharedBlockFooterStyle+footerText+sharedBlockReset)
		if toks.peerShown {
			hasPeer, peerRow = true, len(lines)-1
		}
		if toks.memoriesShown {
			hasMemories, memRow = true, len(lines)-1
		}
		if toks.processesShown {
			hasProcesses, procRow = true, len(lines)-1
		}
	}
	if rosterVisible {
		lines = append(lines, "")
		lines = append(lines, rosterLines...)
	}
	// SlashMenu and OverlayRows are mutually exclusive in renderComposerWithState;
	// the card's bottom border above already separates the menu from the draft.
	if cs.SlashMenu != nil {
		layout := cs.SlashMenu.layout(termWidth-viewportRightPadding, slashPanelHeight(termHeightOrDefault())-2, r.slashMenuTop, true)
		r.slashMenuTop = layout.top
		lines = append(lines, selfContainedRows(layout.lines)...)
	} else if len(overlayRows) > 0 {
		lines = append(lines, r.composerMenuLines(overlayRows, termWidth)...)
	}
	for i := range lines {
		lines[i] = stripTerminalBells(lines[i])
	}
	if rosterVisible && cs.RosterFocused {
		// The keyboard is on the roster, whose > marks it: the composer shows
		// no caret, so there is one place the keyboard can be seen.
		cursorRow = -1
	}
	return composerBlock{lines: lines, cursorRow: cursorRow, cursorCol: cursorCol, text: textArea, hasProgress: hasProgress, progressRow: progressRow, progressStart: progressStart, progressEnd: progressEnd,
		hasPeer: hasPeer, peerRow: peerRow, peerStart: toks.peerStart, peerEnd: toks.peerEnd,
		hasMemories: hasMemories, memRow: memRow, memStart: toks.memoriesStart, memEnd: toks.memoriesEnd,
		hasProcesses: hasProcesses, procRow: procRow, procStart: toks.processesStart, procEnd: toks.processesEnd}
}

func (r *Renderer) buildSlashComposerBlock(cs ComposerRenderState, composerText, statusText, footerText string, toks footerTokens, previewLines []string, overlayRows []OverlayRow, termWidth int) composerBlock {
	displayText := composerText
	if cs.ArgumentHint != "" {
		displayText = composerText + "\x1b[38;5;245m " + cs.ArgumentHint + sharedBlockReset
	}
	// Slash mode draws the typed command without the card borders, but the
	// text still soft-wraps to the terminal width exactly as in the normal
	// composer: a long argument after "/command" used to be emitted as one
	// unwrapped row, so the terminal autowrapped it under the pinned layout,
	// shifted every row below it and put the caret in the wrong cell.
	layout := layoutNormalComposer(displayText, cs.Cursor, termWidth)

	lines := make([]string, 0, len(previewLines)+len(overlayRows)+len(layout.lines)+4)
	hasProgress, progressRow, progressStart, progressEnd := false, -1, 0, 0
	hasPeer, peerRow := false, 0
	hasMemories, memRow := false, 0
	hasProcesses, procRow := false, 0
	if statusText != "" {
		// Match the normal composer: the live status starts one row below the
		// transcript rather than touching its final retained row.
		lines = append(lines, "")
		statusLine, startCol, endCol, hasToken := r.composerStatusLine(statusText, termWidth)
		lines = append(lines, statusLine)
		if hasToken {
			hasProgress, progressRow, progressStart, progressEnd = true, len(lines)-1, startCol, endCol
		}
	}
	if statusText != "" && len(previewLines) > 0 {
		lines = append(lines, "")
	}
	if len(previewLines) > 0 {
		lines = append(lines, previewLines...)
	}
	// Slash mode has no spacer row of its own, so a hint adds its rows here,
	// above the typed command and any slash menu below it.
	if hint := r.composerHintRows(termWidth); len(hint) > 0 {
		lines = append(lines, hint...)
	}
	if cs.SlashMenu != nil {
		// The slash menu is a slash panel whose head is the composer itself:
		// the rule above the typed command, the menu below it, all in the
		// height every slash panel takes.
		lines = append(lines, overlaySeparatorLine(termWidth-viewportRightPadding))
	}
	firstLine := len(lines)
	textArea := composerTextArea{
		runes:     []rune(composerPlainText(composerText)),
		trimmed:   utf8.RuneCountInString(normalizeComposerText(cs.Text)) - utf8.RuneCountInString(composerText),
		firstLine: firstLine,
		rows:      composerTextRowsFromSpans(composerText, layout.spans),
	}
	for i, line := range layout.lines {
		if i == 0 {
			lines = append(lines, "\x1b[38;5;33m"+composerPromptMarker+sharedBlockReset+line)
			continue
		}
		lines = append(lines, "  "+line)
	}
	cursorRow := firstLine + layout.cursorRowFromTop
	if cs.SlashMenu != nil {
		layout := cs.SlashMenu.layout(termWidth-viewportRightPadding, slashPanelHeight(termHeightOrDefault())-2, r.slashMenuTop, true)
		r.slashMenuTop = layout.top
		lines = append(lines, selfContainedRows(layout.lines)...)
	} else if len(overlayRows) > 0 {
		lines = append(lines, r.composerMenuLines(overlayRows, termWidth)...)
	} else {
		// Same no-trailing-EL rule as the normal footer above: the row spans
		// the full terminal width and must not end in an erase.
		lines = append(lines, sharedBlockFooterStyle+footerText+sharedBlockReset)
		if toks.peerShown {
			hasPeer, peerRow = true, len(lines)-1
		}
		if toks.memoriesShown {
			hasMemories, memRow = true, len(lines)-1
		}
		if toks.processesShown {
			hasProcesses, procRow = true, len(lines)-1
		}
	}
	for i := range lines {
		lines[i] = stripTerminalBells(lines[i])
	}
	return composerBlock{lines: lines, cursorRow: cursorRow, cursorCol: layout.cursorCol, text: textArea, hasProgress: hasProgress, progressRow: progressRow, progressStart: progressStart, progressEnd: progressEnd,
		hasPeer: hasPeer, peerRow: peerRow, peerStart: toks.peerStart, peerEnd: toks.peerEnd,
		hasMemories: hasMemories, memRow: memRow, memStart: toks.memoriesStart, memEnd: toks.memoriesEnd,
		hasProcesses: hasProcesses, procRow: procRow, procStart: toks.processesStart, procEnd: toks.processesEnd}
}

// EnableViewportMode switches the renderer into the alt-screen virtual viewport.
// Called once from Run() for interactive terminals after the startup banner/info
// have been printed inline. It enters the alternate screen buffer, seeds follow
// mode (new frames keep the view pinned to the bottom), and paints the first
// frame. Non-TTY runs never call this and keep the legacy append path.
func (r *Renderer) EnableViewportMode() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.viewportMode {
		return
	}
	r.viewportMode = true
	r.vpFollow = true
	r.vpScrollOffset = 0
	r.spinnerEpoch = time.Now()
	// We have not yet emitted any DECTCEM sequence in this viewport session;
	// the caret is visible only as the terminal default. Mark it not-shown so
	// the first paint issues a single ?25h + CUP (a hidden->shown transition)
	// instead of a spurious hide/show pair, and never assumes steady.
	r.cursorShown = false
	r.cursorScreenRow = 0
	r.cursorScreenCol = 0
	// Enter alt-screen and clear it. Leaving is handled in DisableViewportMode.
	_, _ = fmt.Fprint(r.out, "\x1b[?1049h\x1b[2J\x1b[H")
	// The screen we just cleared is blank, and nothing the painter remembers
	// from a previous viewport session applies to it — including which
	// event-backed cards had already been drawn on it.
	r.dropPaintShadowLocked()
	r.screenCards = nil
	r.paintViewportLocked()
}

// DisableViewportMode leaves the alternate screen buffer and returns to the
// normal terminal scrollback. Called on shutdown. Idempotent.
func (r *Renderer) DisableViewportMode() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.viewportMode {
		return
	}
	r.stopCursorBlinkLocked()
	r.stopCompactAnimationLocked()
	r.softwareCursor = false
	r.viewportMode = false
	_, _ = fmt.Fprint(r.out, "\x1b[?25h\x1b[?1049l")
	r.dropPaintShadowLocked()
	// Leaving the alt-screen re-shows the caret above; drop the tracked state so
	// the next viewport entry starts from a known baseline.
	r.cursorShown = true
	r.cursorScreenRow = 0
	r.cursorScreenCol = 0
}

// EnableSoftwareCursor switches the composer caret from the terminal's
// hardware cursor to a software-rendered reverse-video block. This is
// necessary because macOS Terminal.app and iTerm2 restart the hardware
// blink timer on continuous output activity: during streaming the viewport
// is repainted many times per second, and each repaint's output keeps the
// hardware caret pinned in its "on" phase so it never blinks (the reported
// "cursor freezes solid during a conversation" bug). The software cursor is
// painted as part of the normal frame and toggled by a 500ms blink ticker,
// so it blinks at a steady rate regardless of terminal output activity.
//
// Called once from run.go for interactive TTY sessions, before
// EnableViewportMode so the viewport's first paint already draws the software
// caret instead of showing the hardware one. Tests that call
// EnableViewportMode directly keep the hardware cursor (softwareCursor
// defaults to false) so existing ?25h/?25l assertions are unaffected.
func (r *Renderer) EnableSoftwareCursor() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.softwareCursor {
		return
	}
	r.softwareCursor = true
	r.cursorBlinkVisible = true
	r.cursorShown = false
	r.cursorScreenRow = 0
	r.cursorScreenCol = 0
	// Hide the hardware cursor once; paintViewportLocked's software-cursor
	// path never emits ?25h/?25l afterwards.
	_, _ = fmt.Fprint(r.out, "\x1b[?25l")
	r.startCursorBlinkLocked()
	r.paintViewportLocked()
}

// DisableSoftwareCursor restores the hardware cursor and stops the blink
// ticker. Called by DisableViewportMode during shutdown.
func (r *Renderer) DisableSoftwareCursor() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.softwareCursor {
		return
	}
	r.stopCursorBlinkLocked()
	r.softwareCursor = false
	r.cursorBlinkVisible = false
	r.cursorShown = false
	r.cursorScreenRow = 0
	r.cursorScreenCol = 0
	_, _ = fmt.Fprint(r.out, "\x1b[?25h")
	r.paintViewportLocked()
}

// startCursorBlinkLocked launches the 500ms software-cursor blink ticker.
// The ticker toggles cursorBlinkVisible and triggers a repaint so the caret
// blinks even when no streaming frames are arriving (idle composer). Caller
// holds r.mu.
func (r *Renderer) startCursorBlinkLocked() {
	r.cursorBlinkVisible = true
	ticker := time.NewTicker(500 * time.Millisecond)
	r.cursorBlinkTicker = ticker
	stop := make(chan struct{})
	r.cursorBlinkStop = stop
	// The goroutine captures local channel references (ticker.C, stop) so
	// stopCursorBlinkLocked can nil out the struct fields without racing
	// on the select reads.
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				r.mu.Lock()
				// Exit if the cursor was disabled between ticks. Outside the
				// viewport the repaint below paints nothing.
				if !r.softwareCursor {
					r.mu.Unlock()
					return
				}
				r.cursorBlinkVisible = !r.cursorBlinkVisible
				// The tick is also the repair of last resort for rows an
				// input method shifted without telling anyone; see
				// imeRepairStart.
				r.vpIMERepairDue = true
				r.paintViewportLocked()
				r.mu.Unlock()
			}
		}
	}()
}

// stopCursorBlinkLocked stops the software-cursor blink ticker and signals
// the goroutine to exit. Caller holds r.mu.
func (r *Renderer) stopCursorBlinkLocked() {
	if r.cursorBlinkTicker != nil {
		r.cursorBlinkTicker.Stop()
		r.cursorBlinkTicker = nil
	}
	if r.cursorBlinkStop != nil {
		close(r.cursorBlinkStop)
		r.cursorBlinkStop = nil
	}
}

func (r *Renderer) startCompactAnimationLocked() {
	if r.compactAnimationTicker != nil || !r.viewportMode {
		return
	}
	ticker := time.NewTicker(120 * time.Millisecond)
	stop := make(chan struct{})
	r.compactAnimationTicker = ticker
	r.compactAnimationStop = stop
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				r.mu.Lock()
				if !r.viewportMode || !r.hasLiveBlockLocked() {
					r.mu.Unlock()
					return
				}
				r.paintViewportLocked()
				r.mu.Unlock()
			}
		}
	}()
}

func (r *Renderer) stopCompactAnimationLocked() {
	if r.compactAnimationTicker != nil {
		r.compactAnimationTicker.Stop()
		r.compactAnimationTicker = nil
	}
	if r.compactAnimationStop != nil {
		close(r.compactAnimationStop)
		r.compactAnimationStop = nil
	}
}

// hasLiveBlockLocked reports whether the view on screen holds a block that
// changes with time on its own: a running compaction — the conversation's, or
// the subagent's whose view is open — a subagent card still at work, which
// animates, or one with a task clock still walking.
func (r *Renderer) hasLiveBlockLocked() bool {
	vm := &r.vm
	if r.activeView != "" {
		vm = r.perAgentVM[r.activeView]
	}
	if vm == nil {
		return false
	}
	for _, block := range vm.blocks {
		switch {
		case block.frame.Kind == FrameMemoryCompact && !block.frame.Final:
			return true
		case block.frame.Kind == FrameMigration && !block.frame.Final:
			return true
		case block.frame.Kind == FrameFanout && (!block.frame.Final || fanoutHasLiveClock(block.frame)):
			return true
		}
	}
	return false
}

func (r *Renderer) syncLiveBlockAnimationLocked() {
	if r.hasLiveBlockLocked() {
		r.startCompactAnimationLocked()
		return
	}
	r.stopCompactAnimationLocked()
}

// maxScrollShift caps how far the painter will look for a vertical shift
// between two frames. A transcript that moved further than this is a jump
// (a new tool card, a scroll-to-bottom) rather than the steady advance of a
// reply being streamed, and repainting it outright is both correct and no more
// expensive than searching for it.
const maxScrollShift = 24

// minScrollGain is how many rows a scroll has to save over repainting before
// it is worth issuing. A scroll that rescues one or two rows is not worth the
// region switch it costs.
const minScrollGain = 3

// verticalShift picks the scroll, in rows, that best turns the screen the
// painter last left (old) into the frame about to be painted (new), over the
// transcript region's first h rows. A positive result moves content up (the
// transcript grew at the bottom), a negative one moves it down (the reader
// scrolled back). Zero means no scroll is worth issuing.
//
// The point is that a scroll is the terminal's own operation on its own grid:
// rows that merely moved are never re-sent, which is what keeps a streaming
// reply from rewriting the whole transcript on every delta. Correctness does
// not depend on the choice — whatever the scroll leaves wrong, the damage loop
// repaints — so the shift is chosen purely by how many rows it gets right.
func verticalShift(old, new []string, h int) int {
	if h < minScrollGain+1 || len(old) < h || len(new) < h {
		return 0
	}
	limit := h - 1
	if limit > maxScrollShift {
		limit = maxScrollShift
	}
	base := rowsAlreadyCorrect(old, new, h, 0)
	best, bestScore := 0, base
	for k := 1; k <= limit; k++ {
		for _, shift := range [2]int{k, -k} {
			if score := rowsAlreadyCorrect(old, new, h, shift); score > bestScore {
				best, bestScore = shift, score
			}
		}
	}
	if bestScore-base < minScrollGain {
		return 0
	}
	return best
}

// rowsAlreadyCorrect counts how many of the region's h rows would already hold
// the right bytes if the screen were scrolled by shift rows first. Rows the
// scroll brings in are blank.
func rowsAlreadyCorrect(old, new []string, h, shift int) int {
	correct := 0
	for i := 0; i < h; i++ {
		was := ""
		if src := i + shift; src >= 0 && src < h {
			was = old[src]
		}
		if was == new[i] {
			correct++
		}
	}
	return correct
}

// writeRegionScroll scrolls the top h rows of the screen by shift rows. The
// scrolling region is set so the bottom-pinned composer stays where it is, and
// SGR is reset first because the rows the scroll brings in are filled with the
// background colour in effect when it runs.
func writeRegionScroll(b *strings.Builder, h, shift int) {
	fmt.Fprintf(b, "\x1b[m\x1b[1;%dr", h)
	if shift > 0 {
		fmt.Fprintf(b, "\x1b[%dS", shift)
	} else {
		fmt.Fprintf(b, "\x1b[%dT", -shift)
	}
	// Restore the full-screen region immediately: every row this paint writes
	// afterwards is addressed absolutely.
	b.WriteString("\x1b[r")
}

// scrollShadow moves the painter's record of the screen the same way the
// terminal just moved the screen itself, so the damage comparison that follows
// is made against what is really there. Rows the scroll brought in are blank.
func scrollShadow(painted []string, h, shift int) []string {
	moved := make([]string, len(painted))
	copy(moved, painted)
	for i := 0; i < h; i++ {
		moved[i] = ""
		if src := i + shift; src >= 0 && src < h {
			moved[i] = painted[src]
		}
	}
	return moved
}

// glyphsCrossRowEdge reports whether a painted row holds a glyph that can draw
// past its own row, onto the rows above and below it.
//
// Damage tracking assumes a row's pixels come from that row's bytes alone. Box
// drawing and block elements break that: they are built to meet the glyphs in
// the next cell, and fonts draw them to the full line box or beyond it. In
// macOS Terminal.app with Fira Code, a │ reaches about a sixth of a row into the
// row below and a ╰ into the row above, while the terminal redraws only the rows
// it is sent. When such a row changes, the part of its old glyph lying over a
// neighbour stays on screen until that neighbour is written as well, and a row
// that never changes keeps it for good: the dot a scroll left under the
// transcript, on the composer's spacer row, was the foot of a card's │.
func glyphsCrossRowEdge(row string) bool {
	for _, rn := range row {
		if rn >= 0x2500 && rn <= 0x259f {
			return true
		}
	}
	return false
}

// dropPaintShadowLocked forgets what the painter believes is on the physical
// screen, so the next paint addresses every row. It is called wherever
// something other than the painter has changed the screen — entering or
// leaving the alt screen, or a resize, which makes the terminal reflow its own
// grid. Caller holds r.mu.
func (r *Renderer) dropPaintShadowLocked() {
	r.vpPainted = nil
	r.vpPaintedWidth, r.vpPaintedHeight = 0, 0
	r.vpCursor = paintedCursor{row: -1}
	r.vpIMEAnchor = -1
}

// imeRepairStart returns the first 0-based screen row the painter must
// rewrite in place because an input method's marked text may have shifted it,
// or -1 when no row needs it. anchor is the row the hardware cursor rested on
// after the last paint, painted the shadow, rows the frame about to be
// written, and due that the caret-blink tick asks for a repair.
//
// macOS Terminal.app draws the marked text of an input method (the pinyin
// being composed, before a candidate is chosen) by inserting it into its own
// screen at the hardware cursor: the rest of the row moves right, cells pushed
// past the right edge are dropped, and marked text that reaches the edge goes
// on into the next rows, shifting each of them the same way. Committing or
// cancelling the composition removes it and moves the rows back left, so
// every row it touched ends in blank cells on the terminal's default
// background — on the composer card, a square bitten out of its right edge.
// Nothing about this reaches the painter: a cancelled composition sends no
// byte at all, and a commit sends only the chosen text.
//
// So every row from the anchor down is suspect, and the repair rewrites all
// of them, over themselves and without an erase, whenever:
//
//   - one of them changed — what a commit always does, since the chosen text
//     lands at the caret and everything after it moves; the rows below that
//     did not change are exactly the ones that would keep the bite;
//   - the caret blinks — the only signal left once a composition was
//     cancelled, which leaves at most one blink interval with the bite on
//     screen.
//
// A caret that only moves rewrites nothing: an arrow key commits no text.
func imeRepairStart(anchor int, painted, rows []string, due bool) int {
	if anchor < 0 || anchor >= len(rows) || painted == nil {
		return -1
	}
	for i := anchor; i < len(rows) && !due; i++ {
		due = i >= len(painted) || painted[i] != rows[i]
	}
	if !due {
		return -1
	}
	return anchor
}

// fitPaintRow forces one synthesized row into the one form the canvas can
// guarantee to occupy exactly one physical row: tabs expanded to the next tab
// stop of the current display column, every byte that moves the cursor, breaks
// the line or scrolls the screen removed, display width cut at the row budget.
// SGR (\x1b[…m) and EL (\x1b[…K) are kept — they print no glyph and move no
// cursor. The measurement is the runewidth model the whole renderer already
// uses; no second metric is introduced.
//
// The cut lands at `width` display columns, not width-1: a row of exactly the
// terminal width never wraps (the terminal's deferred autowrap is cleared by
// the next absolute CUP), so the invariant "one synthesized row = one physical
// row" holds at width. The one-column courtesy margin is each producer's own
// choice — the status and preview rows keep it, while the composer footer, the
// card rows and the hover fill paint to the full width; clipping here at
// width-1 would slice one column off the composer footer, which deliberately
// sits flush against the terminal edge.
//
// This is not a fallback: damage tracking only repaints rows whose bytes
// changed, and its correctness rests entirely on one synthesized row being one
// physical row. This function enforces that invariant at the two points where
// a source row enters the canvas (through canvasRow).
func fitPaintRow(line string, width int) string {
	row, _ := fitRow(line, width)
	return row
}

// canvasRow is fitPaintRow for a row entering the canvas, closed with a reset
// when it ends with an attribute still in effect. Which row the painter writes
// after it depends on what changed, and an erase there fills with whatever
// background is left in effect: a slash command typed after an image chip left
// the card background on, and the footer under it came out on the card's grey.
// Captured rows go through fitPaintRow alone, because a style left open there
// is carried onto the next row by selfContainedRows rather than lost.
func canvasRow(line string, width int) string {
	row, open := fitRow(line, width)
	if open {
		row += "\x1b[0m"
	}
	return row
}

// fitRow is fitPaintRow, also reporting whether the row ends with an SGR
// attribute still in effect.
func fitRow(line string, width int) (string, bool) {
	if width < 1 {
		width = 1
	}
	// Fast path: almost every row is already clean and short. One byte scan
	// rules out every control byte; the width walk then runs on plain text.
	dirty := false
	for i := 0; i < len(line); i++ {
		if line[i] < 0x20 || line[i] == 0x7f {
			dirty = true
			break
		}
	}
	if !dirty && runewidth.StringWidth(line) <= width {
		return line, false
	}

	var b strings.Builder
	b.Grow(len(line))
	col := 0
	cut := false
	open := false // an SGR attribute is still in effect
	for i := 0; i < len(line); {
		if line[i] == 0x1b {
			seq, n := paintEscapeSequence(line[i:])
			if n == 0 {
				// A stray ESC or an unrecognized sequence: dropped.
				i++
				continue
			}
			if paintKeepsSequence(seq) {
				b.WriteString(seq)
				if seq[len(seq)-1] == 'm' {
					open = seq != "\x1b[m" && seq != "\x1b[0m"
				}
			}
			i += n
			continue
		}
		if line[i] < 0x20 || line[i] == 0x7f {
			if line[i] == '\t' {
				n := paintTabStop - col%paintTabStop
				b.WriteString(strings.Repeat(" ", n))
				col += n
			}
			// \n \r \v \f \b BEL and every other C0 byte is dropped: each
			// would move the cursor, break the row or scroll the screen.
			i++
			continue
		}
		rn, size := utf8.DecodeRuneInString(line[i:])
		w := runewidth.RuneWidth(rn)
		if col+w > width {
			cut = true
			break
		}
		b.WriteString(line[i : i+size])
		col += w
		i += size
	}
	if cut {
		// Whatever SGR the kept prefix left open must not bleed into the row
		// painted after this one; the cut already cost this row its tail.
		b.WriteString("\x1b[0m")
		open = false
	}
	return b.String(), open
}

// paintTabStop is the tab interval terminals expand \t against by default.
const paintTabStop = 8

// paintEscapeSequence recognizes one CSI sequence at the front of s. It
// returns the raw sequence and its length, or n == 0 when s does not start
// with a well-formed CSI (including a bare \x1b at the end of the line).
func paintEscapeSequence(s string) (string, int) {
	if len(s) < 2 || s[0] != 0x1b || s[1] != '[' {
		return "", 0
	}
	i := 2
	for i < len(s) && s[i] >= 0x30 && s[i] <= 0x3f { // parameter bytes
		i++
	}
	for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f { // intermediate bytes
		i++
	}
	if i >= len(s) || s[i] < 0x40 || s[i] > 0x7e { // final byte
		return "", 0
	}
	return s[:i+1], i + 1
}

// paintKeepsSequence reports whether a CSI sequence prints no glyph and moves
// no cursor, so a canvas row may carry it: SGR (…)m sets attributes and
// EL (…)K erases to the end of the row. Everything else — cursor addressing,
// scrolling, mode changes — would break the row model and is dropped.
func paintKeepsSequence(seq string) bool {
	final := seq[len(seq)-1]
	return final == 'm' || final == 'K'
}

// paintViewportLocked repaints the entire screen: the visible transcript window
// at the top, then the composer block pinned to the bottom, then positions the
// hardware cursor inside the composer. Caller holds r.mu.
//
// The transcript window height is the terminal height minus the composer block
// height, so the composer is always fully visible and the transcript fills the
// gateway. Follow mode keeps the newest content visible; an explicit scrollOffset
// (set by wheel / future keys) freezes the position until follow is re-armed.
func (r *Renderer) paintViewportLocked() {
	if !r.viewportMode || r.paintSuppressed > 0 {
		return
	}
	// The spinner phase is a function of elapsed time, not of how many times
	// the screen happened to be painted. Repaints are triggered by keystrokes,
	// streamed deltas and the caret blink as much as by the animation tickers,
	// so counting them made the spinner race with output volume — and, because
	// a changed glyph is a changed row, made every running tool's header row
	// rewrite itself on paints that had nothing to do with it.
	r.spinnerPhase = int(time.Since(r.spinnerEpoch) / spinnerAnimationTick)
	// composerSuppressed is set in non-viewport mode while a modal overlay is
	// active: skip viewport repaints (which are no-ops anyway outside viewport
	// mode). In viewport mode the composer-overlay path paints IN the viewport
	// surface below and does NOT set this flag.
	if r.composerSuppressed {
		return
	}
	width, height := termWidthOrDefault(), termHeightOrDefault()
	if width < 1 {
		width = 80
	}
	if height < 1 {
		height = 24
	}
	// A geometry change reflows the terminal's own grid, so nothing the shadow
	// remembers about the physical screen still holds: forget it and repaint
	// every row of this frame.
	if width != r.vpPaintedWidth || height != r.vpPaintedHeight {
		r.dropPaintShadowLocked()
	}

	// Right padding so content doesn't run flush against the terminal edge.
	contentWidth := width - viewportRightPadding
	if contentWidth < 1 {
		contentWidth = 1
	}

	// Build the composer block first; its height determines how many rows the
	// transcript region gets. While a composer overlay is active the overlay's
	// own lines replace the interactive composer (a separator rule is prepended
	// so the block reads as distinct from the transcript above), keeping the
	// conversation visible and text-selectable. Otherwise the normal composer is
	// built; it is hidden entirely only while a full-screen modal owns the
	// screen (composerSuppressed), which is handled by the early return above.
	var composer composerBlock
	composerHeight := 0
	if r.overlayActive && r.overlayPanel != nil {
		// A slash panel takes its fixed height whatever it holds and scrolls
		// its own body, so its head and key hint stay on screen.
		layout := r.overlayPanel.layout(contentWidth, slashPanelHeight(height)-1, r.overlayScrollOffset, r.overlayFocusPending)
		r.overlayScrollOffset = layout.top
		r.overlayFocusPending = false
		r.vpOverlayHits = layout.hits
		lines := append([]string{overlaySeparatorLine(contentWidth)}, selfContainedRows(layout.lines)...)
		r.vpOverlayRefs = make([]overlayRowRef, len(layout.lines))
		for i := range r.vpOverlayRefs {
			r.vpOverlayRefs[i] = overlayRowRef{line: i}
		}
		r.vpOverlayFirstRow = 0
		lines = append(lines, r.overlayNoteRowsLocked(contentWidth)...)
		cursorRow := -1
		if layout.caretRow >= 0 {
			cursorRow = layout.caretRow + 1 // past the separator
		}
		composer = composerBlock{lines: lines, cursorRow: cursorRow, cursorCol: layout.caretCol}
		composerHeight = len(composer.lines)
	} else if r.overlayActive {
		sep := overlaySeparatorLine(contentWidth)
		overlayLines, overlayRefs := r.overlayComposerLinesLocked(contentWidth)
		// The queued note is chrome, not content: it keeps its own rows under
		// the window however far the content scrolls, so an approval waiting
		// behind this modal is never scrolled out of sight.
		noteRows := r.overlayNoteRowsLocked(contentWidth)
		r.vpOverlayRefs = overlayRefs
		r.vpOverlayFirstRow = 0
		cursorRow, cursorCol := r.overlayCaretPositionLocked(overlayRefs)
		// Reserve at least 1/3 of the screen for the transcript so the
		// user can scroll to review conversation context above a tall
		// overlay. If the overlay content exceeds the remaining space it
		// becomes independently scrollable via ViewportScrollOverlay.
		minBodyHeight := height / 3
		if minBodyHeight < 3 {
			minBodyHeight = 3
		}
		maxComposerHeight := height - minBodyHeight
		// The separator is PINNED to the first row of the block: only the
		// overlay content below it scrolls, so the rule always divides the
		// overlay from the transcript above. Scrolling it with the content
		// would strip the overlay's top border the moment the user scrolls
		// down, leaving the modal visually fused to the conversation.
		// One row of the composer area is therefore permanently the rule,
		// which is why overlayMaxScrollLocked adds 1 to the content height.
		maxContentHeight := maxComposerHeight - 1 - len(noteRows)
		if maxContentHeight < 1 {
			maxContentHeight = 1
		}
		visible := overlayLines
		if len(overlayLines) > maxContentHeight {
			maxOverlayScroll := len(overlayLines) - maxContentHeight

			// Auto-scroll to keep the cursor (selected option / amend row)
			// visible.  Without this the user can arrow the cursor off-screen
			// when the command string is long enough to push options past the
			// bottom of the composer area, making the bottom choices invisible
			// and unselectable. An option list has no hardware cursor; its
			// focus rows are followed only when they moved, so a wheel or page
			// scroll over an unchanged selection is not snapped back on the
			// next paint.
			focusStart, focusEnd := cursorRow, cursorRow+1
			if cursorRow < 0 && r.overlayFocusPending {
				// The focus names lines of the installed table, and a table
				// that soft-wraps spreads one line over several rows: map it
				// through the refs. An unwrapped table's refs are the identity.
				focusStart, focusEnd = overlayFocusRows(overlayRefs, r.overlayFocusRow, r.overlayFocusEnd)
			}
			if focusStart >= 0 && focusEnd > focusStart {
				// The end first and the start last, so a range taller than
				// the area keeps its start on screen, as a panel's does.
				if focusEnd > r.overlayScrollOffset+maxContentHeight {
					r.overlayScrollOffset = focusEnd - maxContentHeight
				}
				if focusStart < r.overlayScrollOffset {
					r.overlayScrollOffset = focusStart
				}
			}

			// The caret outranks the range: a field taller than the overlay
			// keeps the cell being typed at on screen, not its first row.
			if row, ok := overlayCaretRow(overlayRefs, r.overlayFocusCaret); ok {
				if row >= r.overlayScrollOffset+maxContentHeight {
					r.overlayScrollOffset = row - maxContentHeight + 1
				}
				if row < r.overlayScrollOffset {
					r.overlayScrollOffset = row
				}
			}

			if r.overlayScrollOffset > maxOverlayScroll {
				r.overlayScrollOffset = maxOverlayScroll
			}
			if r.overlayScrollOffset < 0 {
				r.overlayScrollOffset = 0
			}
			end := r.overlayScrollOffset + maxContentHeight
			if end > len(overlayLines) {
				end = len(overlayLines)
			}
			visible = overlayLines[r.overlayScrollOffset:end]
			r.vpOverlayFirstRow = r.overlayScrollOffset
			if cursorRow >= r.overlayScrollOffset && cursorRow < end {
				cursorRow -= r.overlayScrollOffset
			} else {
				cursorRow = -1
			}
		}
		r.overlayFocusPending = false
		lines := make([]string, 0, len(visible)+1+len(noteRows))
		lines = append(lines, sep)
		lines = append(lines, visible...)
		// Below the window, at fixed rows: the note takes no part in
		// overlayScrollOffset and has no ref, so a click on it names no line.
		lines = append(lines, noteRows...)
		// Shift past the pinned separator row.
		if cursorRow >= 0 {
			cursorRow++
		}
		composer = composerBlock{lines: lines, cursorRow: cursorRow, cursorCol: cursorCol}
		composerHeight = len(composer.lines)
	} else if !r.composerSuppressed {
		fullComposer := r.buildComposerBlock(r.composerState, width)
		composer = fullComposer
		// Reserve at least 1/3 of the screen for the transcript so a tall
		// composer (e.g. a large pasted JSON) does not monopolize the viewport
		// and push the caret off the visible screen.
		minBodyHeight := height / 3
		if minBodyHeight < 3 {
			minBodyHeight = 3
		}
		maxComposerHeight := height - minBodyHeight
		if maxComposerHeight < 1 {
			maxComposerHeight = 1
		}
		fullHeight := len(fullComposer.lines)
		if fullHeight > maxComposerHeight {
			maxScroll := fullHeight - maxComposerHeight

			// Auto-scroll to keep the caret visible while the user types or
			// arrows through the composer content.
			cursorRow := fullComposer.cursorRow
			if cursorRow >= 0 {
				visibleEnd := r.composerScrollOffset + maxComposerHeight
				if cursorRow < r.composerScrollOffset {
					r.composerScrollOffset = cursorRow
				} else if cursorRow >= visibleEnd {
					r.composerScrollOffset = cursorRow - maxComposerHeight + 1
				}
			}

			if r.composerScrollOffset > maxScroll {
				r.composerScrollOffset = maxScroll
			}
			if r.composerScrollOffset < 0 {
				r.composerScrollOffset = 0
			}
			end := r.composerScrollOffset + maxComposerHeight
			if end > fullHeight {
				end = fullHeight
			}
			visibleLines := fullComposer.lines[r.composerScrollOffset:end]
			visibleCursorRow := -1
			if cursorRow >= r.composerScrollOffset && cursorRow < end {
				visibleCursorRow = cursorRow - r.composerScrollOffset
			}
			composer = composerBlock{
				lines:        visibleLines,
				cursorRow:    visibleCursorRow,
				cursorCol:    fullComposer.cursorCol,
				fullLines:    fullComposer.lines,
				scrollOffset: r.composerScrollOffset,
				// firstLine indexes the full block, so the scrolled slice
				// resolves clicks through the same table.
				text: fullComposer.text,
				// The progress token moves with the row it sits on, and a row
				// scrolled out of the slice has no hit zone.
				hasProgress:   fullComposer.hasProgress,
				progressRow:   fullComposer.progressRow,
				progressStart: fullComposer.progressStart,
				progressEnd:   fullComposer.progressEnd,
				// The footer's ⇄ N moves with its row exactly as the plan
				// token does, and so does the memories entry beside it.
				hasPeer:     fullComposer.hasPeer,
				peerRow:     fullComposer.peerRow,
				peerStart:   fullComposer.peerStart,
				peerEnd:     fullComposer.peerEnd,
				hasMemories: fullComposer.hasMemories,
				memRow:      fullComposer.memRow,
				memStart:    fullComposer.memStart,
				memEnd:      fullComposer.memEnd,
			}
		} else {
			r.composerScrollOffset = 0
		}
		composerHeight = len(composer.lines)
	}

	bodyHeight := height - composerHeight
	if bodyHeight < 1 {
		bodyHeight = 1
	}
	r.vpHeight = bodyHeight
	r.vpBodyHeight = bodyHeight

	offset := r.vpScrollOffset
	if r.vpFollow {
		offset = 1 << 30
	}
	// The todo drawer, when open, takes its columns out of the history region:
	// the transcript is laid out at the narrower width and reflows, while the
	// composer below keeps the full terminal width. drawerLayout.leftWidth is
	// the whole history region, divider included on the drawer's side of the
	// seam, so a physical row is leftWidth + drawerWidth = the terminal width.
	drawerLayout, drawerOpen := r.planDrawerLayoutLocked(width, bodyHeight)
	rowWidth := width
	historyWidth := viewportHistoryWidth(width, false)
	if drawerOpen {
		// The layout clamps the offset it was given, so the state follows it:
		// a resize that shrinks the drawer must not leave the list beyond its
		// end.
		r.planDrawer.scroll = drawerLayout.scroll
		rowWidth = drawerLayout.leftWidth
		historyWidth = viewportHistoryWidth(width, true)
	}
	r.vpDrawerLayout = drawerLayout
	r.vpDrawerOpen = drawerOpen
	r.vpRowWidth = rowWidth
	r.vpTermWidth = width
	activeVM := r.activeVMLocked()
	// Stamp the current spinner phase so renderViewport can rotate the
	// running-tool marker. paintViewportLocked runs every repaint (frame events
	// plus the ~200ms working-status and 500ms cursor-blink ticks), so the
	// Braille spinner advances while a tool is in flight.
	activeVM.spinnerPhase = r.spinnerPhase
	vr := renderViewport(activeVM, historyWidth, bodyHeight, offset, r.diffTheme, r.cwd)
	r.vpLastRender = vr
	// The anchors are layout facts only (block id, start row, row count):
	// the excerpts are derived when the Ctrl+O list opens (Step 2), never
	// here — this paint runs on every streamed delta, working tick, caret
	// blink and hover. The navigation cursor survives a paint only while
	// it still names the same block at the same index (an appended anchor
	// leaves it alone; a replay reset or a prepended page drops it).
	anchors := anchorsFromView(activeVM, vr)
	if r.vpAnchorCursor >= 0 && (r.vpAnchorCursor >= len(anchors) ||
		r.vpAnchorCursor >= len(r.vpAnchors) ||
		anchors[r.vpAnchorCursor].blockID != r.vpAnchors[r.vpAnchorCursor].blockID) {
		r.vpAnchorCursor = -1
	}
	r.vpAnchors = anchors
	r.vpActiveAnchor = activeAnchorIndex(anchorRowsOf(anchors), vr.firstRow+bodyHeight/2)
	r.kickDrawerWarmerLocked()
	r.vpScrollOffset = vr.firstRow
	r.vpLastComposer = composer
	r.publishComposerSelectionLocked()

	const hoverBgColor = hoverBackgroundColor
	hoverBgSeq := "\x1b[48;5;" + hoverBgColor + "m"
	const selectBgColor = "24"
	selectBgSeq := "\x1b[48;5;" + selectBgColor + "m"

	selStartRow, selEndRow := sortRows(r.selectStartRow, r.selectEndRow)
	selStartCol := r.selectStartCol
	selEndCol := r.selectEndCol
	if r.selectStartRow > r.selectEndRow {
		selStartCol, selEndCol = selEndCol, selStartCol
	}
	selecting := r.selectDidDrag || (r.selectStartRow >= 0 && (r.selectStartRow != r.selectEndRow || r.selectStartCol != r.selectEndCol))

	// Decide the desired hardware-cursor state for this frame before we start
	// writing, so the leading sequence can hide the caret during the repaint
	// only when its visibility/position is actually changing. When the caret is
	// "steady" (stays visible at the same cell) we leave it visible throughout
	// the batched write and only reposition it at the end - this avoids the
	// per-frame ?25l/?25h churn that would otherwise freeze the native blink.
	prevShown := r.cursorShown
	wantShown := composerHeight > 0 && !r.composerSuppressed && !r.selectDragging && composer.cursorRow >= 0
	desiredRow, desiredCol := 0, 0
	if wantShown {
		desiredRow = bodyHeight + composer.cursorRow + 1
		desiredCol = composer.cursorCol + 1
	}
	steady := wantShown && prevShown && r.cursorScreenRow == desiredRow && r.cursorScreenCol == desiredCol

	// Compose the exact bytes of every screen row BEFORE writing anything.
	// rows[i] is the content of 1-based screen row i+1 ("" for an empty row).
	// Composing first is what lets the write below address only the rows whose
	// bytes actually changed, leaving every unchanged row untouched.
	rows := make([]string, bodyHeight+composerHeight)
	var historyProgress []screenSpan
	for row := 0; row < bodyHeight; row++ {
		if row >= len(vr.lines) {
			if drawerOpen {
				// A row past the transcript's own content still carries the
				// drawer's column: the divider and its cells run the full
				// height of the region, not just beside text.
				rows[row] = planDrawerBlankCells(drawerLayout, row, r.vpControlHover == hoverTargetClose)
			}
			continue
		}
		line := canvasRow(vr.lines[row], rowWidth)
		// A run-closing "Worked for" row's ☑N/M is the drawer's transcript
		// entry. Measured on the row as it will be drawn (after the width cut),
		// so the hot zone is exactly the token on screen; a row with no ☑ pays
		// one substring check and nothing else.
		token := screenSpan{row: -1}
		if strings.Contains(line, "☑") {
			if span, ok := workedForTokenSpan(vr, activeVM, row, line); ok {
				token = span
				historyProgress = append(historyProgress, span)
			}
		}
		// Selection anchors are in absolute transcript-row space; map this
		// screen row to its absolute row to test membership.
		absRow := vr.firstRow + row
		inSelection := selecting && absRow >= selStartRow && absRow <= selEndRow
		if inSelection {
			startCol := 0
			if absRow == selStartRow {
				startCol = selStartCol
			}
			endCol := -1
			if absRow == selEndRow {
				endCol = selEndCol
			}
			if selStartRow == selEndRow {
				startCol = selStartCol
				endCol = selEndCol
				if startCol > endCol {
					startCol, endCol = endCol, startCol
				}
			}
			// The trailing \x1b[49m\x1b[0m closes the selection background; no
			// \x1b[K here — a full-width row (the composer footer) would have
			// its last painted cell erased on deferred-wrap terminals.
			line = applySelectionHighlight(line, selectBgSeq, startCol, endCol) + "\x1b[49m\x1b[0m"
		} else if r.vpHoverRow == row && vr.isClickableRow(row, activeVM) {
			if end, ok := vr.textOnlyTarget(row, r.activeView, activeVM); ok {
				// The row's target is its text, so its highlight is too: the
				// same painter as every other row, stopped at the text's end.
				line = applyHoverHighlight(line, end, hoverBgSeq)
			} else {
				line = applyHoverHighlight(line, rowWidth, hoverBgSeq)
			}
		}
		if token.row >= 0 && r.vpControlHover == hoverTargetProgress &&
			r.vpHoverProgress.on(r.activeView, absRow) {
			// Only the token's own cells take the hover background, the same
			// layer the composer's token uses.
			line = highlightCells(line, token.startCol, token.endCol, hoverBgSeq, "\x1b[49m")
		}
		if drawerOpen {
			// The hover background covers the history region only, and the
			// drawer's own cells follow it, so a hover can never bleed across
			// the divider.
			line = planDrawerSplitRow(line, rowWidth, drawerLayout, row, r.vpControlHover == hoverTargetClose)
		}
		rows[row] = line
	}
	// The paint's own slice, not the previous one scrubbed in place: a kept
	// screen still answers events against the tokens it drew.
	r.vpHistoryProgress = historyProgress
	// The session-anchor rail (plan 549): a window of ticks on the
	// right-padding column, one per anchor near the reader, addressed with a
	// CUP exactly like the floating jump control, so the transcript keeps its
	// width and wrapping. The window is centred on the highlighted anchor —
	// the navigation cursor when one is set, else the reading line — and is
	// centred vertically in the body, so a long session keeps its rail even
	// when no prompt card is on screen. Two anchors are the minimum for a
	// rail to help; a short body or a very narrow history region leaves it
	// off.
	railCol := rowWidth - 1
	railOn := len(anchors) >= 2 && bodyHeight >= 8 && rowWidth >= 30
	highlighted := r.highlightedAnchorLocked()
	hoverAnchor := -1
	if r.vpControlHover == hoverTargetAnchor {
		hoverAnchor = r.vpHoverAnchor
	}
	var anchorHits []shownAnchor
	if railOn {
		for _, slot := range anchorRailSlots(len(anchors), highlighted, bodyHeight) {
			glyph, color := "▏", "245"
			switch {
			case slot.index == hoverAnchor && slot.index == highlighted:
				glyph, color = "█", "141"
			case slot.index == hoverAnchor:
				glyph, color = "█", "255"
			case slot.index == highlighted:
				glyph, color = "▌", "141"
			}
			rows[slot.row] += fmt.Sprintf("\x1b[%d;%dH\x1b[38;5;%sm%s\x1b[0m", slot.row+1, railCol+1, color, glyph)
			anchorHits = append(anchorHits, shownAnchor{
				index: slot.index,
				span:  screenSpan{row: slot.row, startCol: railCol - 1, endCol: railCol + 1},
			})
		}
	}
	r.vpAnchorHits = anchorHits
	// When the user has scrolled away from the newest transcript rows, float a
	// compact clickable control over the last body row. It intentionally does
	// not consume layout height, so showing it cannot move the transcript or the
	// bottom-pinned composer. It carries its own absolute address and is kept as
	// part of that row's bytes, so the row's damage check covers the control too
	// and it is repainted exactly when it appears, changes or goes away.
	if !r.vpFollow && vr.maxScrollOffset() > 0 {
		// The floating control stays inside the history region: with the drawer
		// open it centres on the left column, never over the list.
		label, startCol, _, buttonRow := jumpToBottomButtonLayout(rowWidth, bodyHeight, r.vpNewMessages)
		if label != "" && buttonRow >= 0 && buttonRow < bodyHeight {
			rows[buttonRow] += fmt.Sprintf("\x1b[%d;%dH\x1b[38;5;255;48;5;236m%s\x1b[0m", buttonRow+1, startCol+1, label)
		}
	} else {
		// Following (or nothing to scroll): the newest rows are on screen, so
		// there is nothing unseen left to announce.
		r.vpNewMessages = 0
	}
	for i := 0; i < composerHeight; i++ {
		// Composer rows live in the sentinel space (>= composerRowBase); the
		// composer is bottom-pinned and does not scroll with the transcript.
		// When the composer itself is vertically scrolled, add the scroll offset
		// so selection anchors map to the full un-scrolled composer lines.
		unifiedRow := composerRowBase + i + r.vpLastComposer.scrollOffset
		// Fit before decorating: the selection and hover layers only add SGR
		// and EL, and the jump-to-bottom CUP lands on body rows painted above,
		// so a composer row enters the canvas right here, already single-row.
		composerLine := canvasRow(composer.lines[i], width)
		inSelection := selecting && unifiedRow >= selStartRow && unifiedRow <= selEndRow
		if inSelection {
			startCol := 0
			if unifiedRow == selStartRow {
				startCol = selStartCol
			}
			endCol := -1
			if unifiedRow == selEndRow {
				endCol = selEndCol
			}
			if selStartRow == selEndRow {
				startCol = selStartCol
				endCol = selEndCol
				if startCol > endCol {
					startCol, endCol = endCol, startCol
				}
			}
			// Same no-trailing-EL rule as the transcript selection above.
			rows[bodyHeight+i] = applySelectionHighlight(composerLine, selectBgSeq, startCol, endCol) + "\x1b[49m\x1b[0m"
		} else {
			rows[bodyHeight+i] = composerLine
		}
	}
	r.vpProgressSpan = composer.progressScreenSpan(bodyHeight)
	r.vpPeerSpan = composer.peerScreenSpan(bodyHeight)
	r.vpProcessesSpan = composer.processesScreenSpan(bodyHeight)
	r.vpMemoriesSpan = composer.memoriesScreenSpan(bodyHeight)
	if r.vpControlHover == hoverTargetProgress && r.vpProgressSpan.row >= 0 && r.vpProgressSpan.row < len(rows) {
		// Only the token's own cells take the hover background. The working
		// line is faint (\x1b[2m), and terminals dim a faint cell's background
		// too, which hides the hover colour; cancel faint inside the token and
		// restore it after, so the highlight shows like the worked-for token's.
		rows[r.vpProgressSpan.row] = highlightCells(rows[r.vpProgressSpan.row], r.vpProgressSpan.startCol, r.vpProgressSpan.endCol, "\x1b[22m"+hoverBgSeq, "\x1b[49m\x1b[2m")
	}
	if r.vpControlHover == hoverTargetPeerCount && r.vpPeerSpan.row >= 0 && r.vpPeerSpan.row < len(rows) {
		// Same treatment as the plan token: the footer is faint, and a faint
		// cell's background is dimmed too, so cancel faint inside the token.
		rows[r.vpPeerSpan.row] = highlightCells(rows[r.vpPeerSpan.row], r.vpPeerSpan.startCol, r.vpPeerSpan.endCol, "\x1b[22m"+hoverBgSeq, "\x1b[49m\x1b[2m")
	}
	if r.vpControlHover == hoverTargetMemoryRecall && r.vpMemoriesSpan.row >= 0 && r.vpMemoriesSpan.row < len(rows) {
		rows[r.vpMemoriesSpan.row] = highlightCells(rows[r.vpMemoriesSpan.row], r.vpMemoriesSpan.startCol, r.vpMemoriesSpan.endCol, "\x1b[22m"+hoverBgSeq, "\x1b[49m\x1b[2m")
	}

	var b strings.Builder
	// Hide the caret during the repaint only when it is currently visible AND its
	// state is changing (visibility toggle or position move). In the steady case
	// the caret stays visible; the batched write is applied atomically at the
	// terminal's next vsync so the intermediate traversal is never shown, and we
	// avoid restarting the blink timer.
	hidDuringRepaint := false
	forceHideOverlayCursor := r.overlayActive && !wantShown
	if prevShown && !steady {
		b.WriteString("\x1b[?25l")
		hidDuringRepaint = true
	} else if forceHideOverlayCursor {
		// Modal selection overlays use their own inline arrow/focus marker. Emit
		// an idempotent hide even when cursorShown says the caret is already
		// hidden, because the terminal's real cursor can be visible after external
		// writes or an earlier desync. A visible hardware cursor on a wrapped
		// overlay row looks like the option arrow started on the wrong item.
		b.WriteString("\x1b[?25l")
	}
	// overdrawn marks the rows whose bytes are right but whose pixels may still
	// carry ink from a neighbour's glyph that is gone (see glyphsCrossRowEdge).
	overdrawn := make([]bool, len(rows))
	// A transcript that scrolled is the same content on different rows, and
	// re-sending all of it is the other half of the flicker: a reply streaming
	// in follow mode shifts every row up on every delta. Hand the shift to the
	// terminal, which moves its own grid, and let the damage loop below fill in
	// only the rows the scroll exposed.
	if shift := verticalShift(r.vpPainted, rows, bodyHeight); shift != 0 {
		// The terminal redraws the region it scrolled, but not the row under
		// it, which keeps whatever the region's old bottom row drew over it.
		if bodyHeight < len(rows) && glyphsCrossRowEdge(r.vpPainted[bodyHeight-1]) {
			overdrawn[bodyHeight] = true
		}
		writeRegionScroll(&b, bodyHeight, shift)
		r.vpPainted = scrollShadow(r.vpPainted, bodyHeight, shift)
		r.vpCursor = r.vpCursor.scrolled(bodyHeight, shift)
	}
	// With no shadow the painter knows nothing about the physical screen, so
	// the frame starts from a blank one. Erasing row by row is not enough: a
	// terminal narrowed under us (macOS Terminal) keeps each row's cells past
	// the new right edge out of sight, erasing a row drops only its visible
	// part, and the hidden tail slides into view as residue of the wider
	// layout. Erasing the display drops every row whole.
	if r.vpPainted == nil {
		b.WriteString("\x1b[2J")
	}
	// Address only the rows whose bytes differ from what is on screen. A row
	// that did not change is not erased, so it cannot be caught blank by the
	// terminal's next present; it receives nothing at all unless a changed
	// neighbour's old glyphs drew over it. Each row is addressed absolutely
	// because a full-width line leaves many terminals in delayed-wrap state;
	// CUP also resets the column before EL clears the exact row we are about
	// to redraw.
	for i, content := range rows {
		if i < len(r.vpPainted) && r.vpPainted[i] != content && glyphsCrossRowEdge(r.vpPainted[i]) {
			if i > 0 {
				overdrawn[i-1] = true
			}
			if i+1 < len(rows) {
				overdrawn[i+1] = true
			}
		}
	}
	// The rows an input method's marked text may have shifted are right in the
	// shadow and wrong on screen; rewriting them in place puts back the cells
	// the terminal dropped. See imeRepairStart.
	if from := imeRepairStart(r.vpIMEAnchor, r.vpPainted, rows, r.vpIMERepairDue); from >= 0 {
		for i := from; i < len(rows); i++ {
			overdrawn[i] = true
		}
	}
	r.vpIMERepairDue = false
	repainted := make([]bool, len(rows))
	// The rows go out bottom row first. macOS hands a write of more than
	// 1024 bytes to the terminal in 1024-byte pieces and the terminal acts on
	// each piece as it arrives, so between two pieces of one frame the
	// hardware cursor rests where the first piece's last byte left it. An
	// input method inserts its marked text at that cursor (see
	// imeRepairStart), and on the screen's last row the insertion runs past
	// the bottom of the screen and scrolls all of it. With the full-width
	// footer written last, a frame whose 1024th byte fell in the footer's
	// last cells parked the cursor exactly there, and a composition updated
	// in that interval scrolled the screen — after which the repair from the
	// caret down left the prompt row copied above the card. Written first,
	// the footer ends well inside the first piece of a frame that starts on
	// an idle tty, and the cursor can rest only where an insertion shifts a
	// row without scrolling the screen.
	for i := len(rows) - 1; i >= 0; i-- {
		content := rows[i]
		if i < len(r.vpPainted) && r.vpPainted[i] == content {
			if !overdrawn[i] {
				continue
			}
			// Writing the row over itself makes the terminal redraw it, which
			// wipes the neighbour's leftover ink, and as nothing is erased the
			// row is never caught blank. A row with no visible cell writes
			// nothing a terminal would redraw for, so it is erased instead:
			// it is blank either way.
			fmt.Fprintf(&b, "\x1b[%d;1H", i+1)
			if lipgloss.Width(content) == 0 {
				b.WriteString("\x1b[K")
			}
			b.WriteString(content)
			repainted[i] = true
			continue
		}
		fmt.Fprintf(&b, "\x1b[%d;1H\x1b[2K", i+1)
		b.WriteString(content)
		repainted[i] = true
	}
	// A shorter frame than the last one leaves its surplus rows on screen; the
	// shadow knows exactly which they are.
	for i := len(rows); i < len(r.vpPainted); i++ {
		fmt.Fprintf(&b, "\x1b[%d;1H\x1b[2K", i+1)
	}
	r.vpPainted = rows
	r.vpPaintedWidth, r.vpPaintedHeight = width, height

	// The software caret is a one-cell object, so it is painted as one cell
	// rather than as part of its row: a blink toggle or an arrow key must not
	// erase and rewrite the line the user is typing on. paint draws it, clear
	// restores the cell underneath, and the pair is re-emitted only when the
	// caret changes or its row was repainted out from under it.
	caret := paintedCursor{row: -1}
	if wantShown && r.softwareCursor {
		caret = paintedCursor{
			row:   bodyHeight + composer.cursorRow,
			col:   desiredCol,
			paint: softwareCursorCell(composer, true),
			clear: softwareCursorCell(composer, false),
		}
		if !r.cursorBlinkVisible {
			// Off phase: the cell shows its own content, which is also what
			// restores it, so there is nothing left to undo.
			caret.paint, caret.clear = caret.clear, ""
		}
	}
	prev := r.vpCursor
	prevRepainted := prev.row >= 0 && prev.row < len(repainted) && repainted[prev.row]
	if caret.at(caret.paint) != prev.at(prev.paint) || (caret.row >= 0 && caret.row < len(repainted) && repainted[caret.row]) {
		// The previous caret cell keeps its reverse-video block until something
		// overwrites it: restore it whenever its row was not repainted and
		// neither the new caret nor the row itself already does so.
		if prev.clear != "" && !prevRepainted && prev.at(prev.clear) != caret.at(caret.paint) {
			b.WriteString(prev.at(prev.clear))
		}
		b.WriteString(caret.at(caret.paint))
	}
	r.vpCursor = caret

	// Reposition / toggle the hardware cursor. CUP (\x1b[<row>;<col>H) does not
	// reset the terminal's blink phase, so emitting it every frame is safe. We
	// only emit DECTCEM (?25h/?25l) on an actual visibility transition: in the
	// steady case (caret visible, same cell) we skip both, which lets the caret
	// keep blinking natively while the agent streams. See the cursorShown field
	// doc for why per-frame ?25h freezes the blink.
	if wantShown {
		if r.softwareCursor {
			// Software cursor: the hardware cursor is already hidden (?25l
			// issued in EnableSoftwareCursor). ALWAYS reposition it at the
			// caret cell, even on the blink-off phase. An inline IME (e.g.
			// pinyin) anchors its preedit at the hardware cursor's screen
			// position; if a frame leaves the cursor elsewhere the preedit
			// drifts there. Previously the off phase emitted no CUP, so the
			// cursor stayed at the footer's right edge (the last cell
			// written by the repaint): the IME drew the pinyin preedit
			// there, overflowed the bottom screen row and scrolled the
			// viewport up every 500ms - the "TUI jumps while typing pinyin"
			// bug, plus a stray third caret after "xxxxx tokens". CUP does
			// not reset the terminal blink phase, so emitting it every frame
			// is safe and mirrors the hardware-cursor path below.
			fmt.Fprintf(&b, "\x1b[%d;%dH", desiredRow, desiredCol)
			// Keep cursorShown false so the hardware-cursor steady/transition
			// logic (hidDuringRepaint, ?25h) is never triggered.
		} else {
			fmt.Fprintf(&b, "\x1b[%d;%dH", desiredRow, desiredCol)
			// Re-show only if we hid during the repaint (state changed) or the caret
			// was previously hidden (hidden -> shown transition). In the steady case
			// the caret never went hidden, so we must NOT re-issue ?25h.
			if hidDuringRepaint || !prevShown {
				b.WriteString("\x1b[?25h")
			}
			r.cursorShown = true
			r.cursorScreenRow = desiredRow
			r.cursorScreenCol = desiredCol
		}
	} else {
		// Caret should be hidden. If we hid it during the repaint it is already
		// hidden; if it was already hidden there is nothing to emit. Either way
		// just record the new state - never churn ?25l on an already-hidden
		// caret.
		if !r.softwareCursor {
			r.cursorShown = false
			r.cursorScreenRow = 0
			r.cursorScreenCol = 0
		}
	}
	// The cell the hardware cursor rests on is where an input method draws
	// its marked text, so it is recorded as the anchor the next paint repairs
	// from. With no caret the write above leaves the cursor wherever its last
	// byte did — the right edge of the full-width footer, say, where marked
	// text overflows the bottom row and scrolls the whole screen. It is
	// parked at the start of the last row instead: a line of marked text fits
	// there, and the one row it can shift is the one the repair rewrites.
	if wantShown {
		r.vpIMEAnchor = desiredRow - 1
	} else if b.Len() > 0 {
		fmt.Fprintf(&b, "\x1b[%d;1H", len(rows))
		r.vpIMEAnchor = len(rows) - 1
	}

	// An empty write means nothing on screen differs from the frame we were
	// asked to paint. Otherwise frame the whole write in synchronized output
	// (DEC private mode 2026) so a terminal that supports it presents the
	// changed rows in one step instead of sampling the screen somewhere between
	// a row's erase and its rewrite. Terminals that do not support it ignore
	// the unknown private mode.
	if b.Len() > 0 {
		_, _ = fmt.Fprint(r.out, "\x1b[?2026h"+b.String()+"\x1b[?2026l")
	}
	// Either way this frame is what the terminal now shows; mouse events read
	// from here on are resolved against it.
	r.recordScreenLocked()
}

// overlaySeparatorLine returns the horizontal rule painted above a modal
// composer overlay to delimit it from the conversation transcript. Styled to
// match the existing approval-block separator (bright-black ─ row).
func overlaySeparatorLine(width int) string {
	if width < 1 {
		width = 80
	}
	// One column of slack, like renderSharedBlockBorderLine: the rule must
	// never reach the terminal's autowrap threshold.
	if width > 1 {
		width--
	}
	return "\x1b[90m" + strings.Repeat("─", width) + "\x1b[0m"
}

// paintedCursor is the software caret the last paint left on the screen: the
// 0-based screen row and 1-based column it sits on, the cell that drew it, and
// the cell that puts it back the way it was. The painter keeps the pair so the
// caret can be moved, blinked off or removed by rewriting its one cell, instead
// of erasing and rewriting the whole line the user is typing on.
type paintedCursor struct {
	row   int
	col   int
	paint string
	clear string
}

// at is cell written at the caret's position; nothing for no cell.
func (c paintedCursor) at(cell string) string {
	if cell == "" || c.row < 0 {
		return ""
	}
	return fmt.Sprintf("\x1b[%d;%dH", c.row+1, c.col) + cell
}

// scrolled is the caret after the terminal scrolled its top h rows by shift,
// the way scrollShadow moves the rows: a caret on them moved with its cell,
// so restoring it means writing where the cell went, and one scrolled off
// them went with its cell, leaving nothing to restore.
func (c paintedCursor) scrolled(h, shift int) paintedCursor {
	if c.row < 0 || c.row >= h {
		return c
	}
	c.row -= shift
	if c.row < 0 || c.row >= h {
		return paintedCursor{row: -1}
	}
	return c
}

// softwareCursorCell returns the bytes that paint the software caret's cell,
// to be written at its position — in reverse video when reverse is true, and
// in the cell's own styling when it is false, which is exactly what restores
// the cell when the caret blinks off or moves away.
//
// The caret must cover the FULL display width of the rune sitting at the caret
// cell. Painting a single 1-cell reverse space ("\x1b[7m \x1b[0m") in front of a
// wide (CJK) rune overwrites only that rune's first cell, leaving its second as
// a dangling continuation cell. Terminals render such a cell inconsistently
// (blank / hatched / reverse), which made the caret visually drift by one CJK
// column relative to where text was actually inserted — the "paste CJK then the
// caret is off by one Chinese character" bug. Re-emitting the rune itself
// covers both cells of a wide char and preserves the glyph, so the caret is
// always drawn exactly where insertion happens. An empty cell (end of line)
// gets a 1-cell space.
func softwareCursorCell(cb composerBlock, reverse bool) string {
	style, glyph := cellAtDisplayCol(cb.lines, cb.cursorRow, cb.cursorCol)
	var b strings.Builder
	b.WriteString(style)
	if reverse {
		b.WriteString("\x1b[7m")
	}
	b.WriteString(glyph)
	b.WriteString("\x1b[0m")
	return b.String()
}

// cellAtDisplayCol returns the SGR styling in effect at display column `col`
// (0-based) of line `row` and the glyph occupying that cell, so the cell can be
// reproduced byte-exactly on its own. The styling is the ordered list of SGR
// sequences still active at that point, which replays to the same state.
//
// A column past the line's last rune is an empty cell painted by the line's
// erase-to-end-of-line, so it reports the styling that was active at that EL
// (the composer card's background, say) and a space — not the styling at the
// end of the line, which is a reset on every line the renderer produces.
func cellAtDisplayCol(lines []string, row, col int) (style, glyph string) {
	if row < 0 || row >= len(lines) || col < 0 {
		return "", " "
	}
	line := lines[row]
	var active []string
	var fill []string
	hasFill := false
	width := 0
	i := 0
	for i < len(line) {
		if line[i] == 0x1b {
			// Consume a CSI sequence: ESC [ <params/intermediates> <final>.
			// Also tolerate a bare ESC + single char.
			j := i + 1
			if j < len(line) && line[j] == '[' {
				j++
				paramStart := j
				final := byte(0)
				for j < len(line) {
					c := line[j]
					j++
					if c >= 0x40 && c <= 0x7e {
						final = c
						break
					}
				}
				switch final {
				case 'm':
					if params := line[paramStart : j-1]; params == "" || params == "0" {
						active = active[:0]
					} else {
						active = append(active, line[i:j])
					}
				case 'K':
					fill = append(fill[:0], active...)
					hasFill = true
				}
			} else if j < len(line) {
				j++
			}
			i = j
			continue
		}
		r, size := utf8.DecodeRuneInString(line[i:])
		rw := runewidth.RuneWidth(r)
		if width == col {
			return strings.Join(active, ""), string(r)
		}
		if width+rw > col {
			// col lands inside this rune's cells but not at its start (a wide
			// rune's second cell). No rune starts there.
			break
		}
		width += rw
		i += size
	}
	if hasFill {
		return strings.Join(fill, ""), " "
	}
	return strings.Join(active, ""), " "
}

// SetActiveView switches the viewport to show the transcript for the given
// subagent (by roster key / AgentID). Pass an empty string to return to the
// primary agent view. Each view keeps its own scroll/follow/unseen state.
func (r *Renderer) SetActiveView(agentID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.viewportMode {
		return
	}
	r.setActiveViewLocked(agentID)
}

// assignActiveViewLocked is the single writer of the active view: it sets the
// view and carries the roster cursor onto it, so nothing can change what is on
// screen while leaving the cursor naming an agent the user is not looking at.
// Caller holds r.mu.
func (r *Renderer) assignActiveViewLocked(view string) {
	r.activeView = view
	r.rosterCursor = view
}

// setActiveViewLocked switches the displayed view and repaints. Caller holds
// r.mu.
func (r *Renderer) setActiveViewLocked(agentID string) {
	nextView := strings.TrimSpace(agentID)
	if nextView == r.activeView {
		return
	}
	if r.viewBrowseState == nil {
		r.viewBrowseState = make(map[string]viewportBrowseState)
	}
	r.viewBrowseState[r.activeView] = viewportBrowseState{
		ScrollOffset: r.vpScrollOffset,
		Follow:       r.vpFollow,
		NewMessages:  r.vpNewMessages,
	}
	r.assignActiveViewLocked(nextView)
	// The drawer showed the outgoing view's plan; it belongs to that view, so
	// switching views closes it rather than showing one agent's list beside
	// another agent's transcript.
	if r.planDrawer.open {
		r.planDrawer = planDrawerState{}
		r.vpControlHover = hoverTargetNone
	}
	// The sweep animates the view on screen, which just changed.
	r.syncLiveBlockAnimationLocked()
	if saved, ok := r.viewBrowseState[nextView]; ok {
		r.vpScrollOffset = saved.ScrollOffset
		r.vpFollow = saved.Follow
		r.vpNewMessages = saved.NewMessages
	} else {
		r.vpScrollOffset = 0
		r.vpFollow = true
		r.vpNewMessages = 0
	}
	r.vpHoverRow = -1
	r.vpAnchorCursor = -1
	if r.vpControlHover == hoverTargetAnchor {
		r.vpControlHover = hoverTargetNone
		r.vpHoverAnchor = -1
	}
	r.selectClearLocked()
	r.paintViewportLocked()
}

// openAgentViewAtRowLocked switches to the subagent view for the card at this
// screen row of vr. It is what keeps a finished subagent reachable: its roster
// row is gone, but its card is still in the transcript and its transcript is
// still in memory, so clicking the card reopens the conversation it had. Caller
// holds r.mu.
func (r *Renderer) openAgentViewAtRowLocked(vr viewportRender, row int) bool {
	agentID, ok := r.activeVMLocked().agentAtScreenRow(vr, row)
	if !ok || agentID == r.activeView {
		return false
	}
	// Only open a view that has something in it. A card whose agent produced no
	// retained frames would otherwise open an empty screen the user then has to
	// escape from.
	if vm := r.perAgentVM[agentID]; vm == nil || len(vm.blocks) == 0 {
		return false
	}
	r.setActiveViewLocked(agentID)
	return true
}

// ActiveView reports the AgentID of the currently displayed view.
// Empty string means the primary (main agent) view.
func (r *Renderer) ActiveView() string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.activeView
}

// SnapshotBrowseState captures every primary/subagent viewport plus expanded
// block indexes. Block order is part of the canonical replay contract, making
// the index stable across a close/reopen of the same event prefix.
func (r *Renderer) SnapshotBrowseState() RendererBrowseState {
	if r == nil {
		return RendererBrowseState{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	views := make(map[string]RendererViewBrowseState, len(r.viewBrowseState)+1)
	for key, saved := range r.viewBrowseState {
		views[key] = RendererViewBrowseState{ScrollOffset: saved.ScrollOffset, Follow: saved.Follow, NewMessages: saved.NewMessages}
	}
	views[r.activeView] = RendererViewBrowseState{ScrollOffset: r.vpScrollOffset, Follow: r.vpFollow, NewMessages: r.vpNewMessages}
	expanded := make(map[string][]int)
	captureExpanded := func(key string, vm *viewModel) {
		if vm == nil {
			return
		}
		for index, block := range vm.blocks {
			if block != nil && block.collapsible && block.expanded {
				expanded[key] = append(expanded[key], index)
			}
		}
	}
	captureExpanded("", &r.vm)
	for key, vm := range r.perAgentVM {
		captureExpanded(key, vm)
	}
	return RendererBrowseState{ActiveView: r.activeView, Views: views, Expanded: expanded}
}

// RestoreBrowseState applies a snapshot after replay. Invalid/missing agent
// targets and stale block indexes are ignored, so an older snapshot cannot
// hide history or open an empty screen when the transcript changed.
func (r *Renderer) RestoreBrowseState(saved RendererBrowseState) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.viewportMode {
		return
	}
	vmFor := func(key string) *viewModel {
		if key == "" {
			return &r.vm
		}
		return r.perAgentVM[key]
	}
	resetAndExpand := func(key string, vm *viewModel) {
		if vm == nil {
			return
		}
		for _, block := range vm.blocks {
			if block != nil {
				block.expanded = false
			}
		}
		for _, index := range saved.Expanded[key] {
			if index >= 0 && index < len(vm.blocks) && vm.blocks[index] != nil && vm.blocks[index].collapsible {
				vm.blocks[index].expanded = true
			}
		}
	}
	resetAndExpand("", &r.vm)
	for key, vm := range r.perAgentVM {
		resetAndExpand(key, vm)
	}
	r.viewBrowseState = make(map[string]viewportBrowseState, len(saved.Views))
	for key, view := range saved.Views {
		if vmFor(key) == nil {
			continue
		}
		r.viewBrowseState[key] = viewportBrowseState{
			ScrollOffset: max(0, view.ScrollOffset),
			Follow:       view.Follow,
			NewMessages:  max(0, view.NewMessages),
		}
	}
	active := strings.TrimSpace(saved.ActiveView)
	if vm := vmFor(active); active != "" && (vm == nil || len(vm.blocks) == 0) {
		active = ""
	}
	r.assignActiveViewLocked(active)
	view, ok := r.viewBrowseState[active]
	if ok {
		r.vpScrollOffset = view.ScrollOffset
		r.vpFollow = view.Follow
		r.vpNewMessages = view.NewMessages
	} else {
		r.vpScrollOffset = 0
		r.vpFollow = true
		r.vpNewMessages = 0
	}
	r.vpHoverRow = -1
	r.selectClearLocked()
	r.paintViewportLocked()
}

// withdrawSubmission removes the retained user block belonging to a withdrawn
// turn. The block is found by the turn identity the frame was rendered with, so
// this can never take a block belonging to a different submission whose text
// happens to match. A foreground FrameUser always lands in the primary
// transcript (retainFrameLocked), so the search stays there and the repaint
// happens only when the primary transcript is what is on screen.
func (r *Renderer) withdrawSubmission(turn *foregroundTurn) {
	if r == nil || turn == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.vm.removeLast(func(f Frame) bool { return f.Kind == FrameUser && f.turn == turn }) {
		return
	}
	// The block was counted as unseen if it was appended while the user was
	// scrolled away from the bottom; scrolling back clears that count outright,
	// so giving one back is only right while the viewport is still detached.
	if !r.vpFollow && r.vpNewMessages > 0 {
		r.vpNewMessages--
	}
	if r.activeView != "" {
		return
	}
	r.vpHoverRow = -1
	r.selectClearLocked()
	r.paintViewportLocked()
}

// WithdrawDeadStreamBlocks removes the trailing live assistant and thinking
// blocks of the stream that just died on the network: the dead attempt's
// half-streamed words are withdrawn — the retry re-sends the whole request
// and its first delta starts its own block — while blocks that already
// finished (Final) stay, sealed as history. When finishedBlocks is true
// (DropFinishedThinking, or DropAttemptOutput for a whole-attempt resend or
// give-up before any tool call is ready) finished thinking blocks also leave,
// and trailing Final assistant blocks of the dead attempt leave with them.
// The walk always stops at the first other kind of frame (a tool card, a user
// block), so earlier rounds stay. A zero-output death holds no live blocks and
// is a no-op. run.go calls this from its TransportRetryMsg branch on every
// notice, Cleared included — at exhaustion the final dead attempt only ever
// gets the Cleared one.
func (r *Renderer) WithdrawDeadStreamBlocks(agentID string, finishedBlocks bool) {
	if r == nil {
		return
	}
	agentID = strings.TrimSpace(agentID)
	r.mu.Lock()
	defer r.mu.Unlock()
	vm := &r.vm
	if agentID != "" {
		vm = r.perAgentVM[agentID]
		if vm == nil {
			return
		}
	}
	removed := false
	for n := len(vm.blocks); n > 0; n-- {
		f := vm.blocks[n-1].frame
		if f.Kind != FrameAssistant && f.Kind != FrameThinking {
			break
		}
		if f.Final && !finishedBlocks {
			break
		}
		vm.blocks[n-1] = nil
		vm.blocks = vm.blocks[:n-1]
		removed = true
	}
	if !removed {
		return
	}
	if r.activeView != agentID {
		return
	}
	r.vpHoverRow = -1
	r.selectClearLocked()
	r.paintViewportLocked()
}

// appendFrameViewportLocked retains a frame in the view model and repaints.
// Follow mode remains as-is: if the user has scrolled up, a new frame must not
// yank the viewport back to the bottom — instead the frame is counted as an
// unseen message so the floating control can announce it. Caller holds r.mu.
func (r *Renderer) appendFrameViewportLocked(f Frame) {
	if f.Kind == FrameDeliverables {
		// The group's one entry, live and replay alike (both close through
		// RenderFrame): a coding conversation delivers every file the turn
		// changed, inside or outside the project workspace (owner 2026-12-15),
		// while an office or batch one keeps only in-project rows (owner
		// 2026-11-19). The gate runs before anything counts or paints them, so
		// the fold sees the kept rows and a group left with none is not built
		// at all.
		if state.NormalizeProjectType(r.projectType) != state.ProjectTypeCoding {
			f.Deliverables = filterDeliverablesWithinProject(f.Deliverables, r.cwd)
		}
		if len(f.Deliverables) == 0 {
			return
		}
	}
	if !r.retainCardOnceLocked(f) {
		return
	}
	visible := r.activeVMLocked()
	blocksBefore := len(visible.blocks)
	repaint := r.retainFrameLocked(f)
	// Count BEFORE painting: the paint reads vpNewMessages for the control's
	// label, so a deferred bump would render one message behind.
	r.countNewMessageLocked(f, visible, blocksBefore)
	if repaint {
		r.paintViewportLocked()
	}
}

// retainCardOnceLocked reports whether this frame may still be painted on the
// current screen. Caller holds r.mu.
//
// Only an error frame carrying an event id participates. Those are the cards
// whose duplicate is never legitimate — one run event is one card — while every
// other kind either updates in place (a tool card is replaced by its completed
// frame) or repeats on purpose (two approvals are two confirmations). A frame
// with no event id, and every non-error frame, passes untouched.
//
// The set is cleared with the screen (ViewportResetSession, EnableViewportMode)
// and that is the whole point: after a reset the cards on that screen are gone,
// so a replay has to be able to draw them again. Within one screen, whoever asks
// first — the live publisher or the replay — paints, and the other request is
// recognized as the same card.
//
// The gate sits before retainFrameLocked, so the frames one RenderFrame call
// produces are unaffected by each other: a terminal error is still retained in
// the view it names, exactly as before. Only a second call for the same event is
// dropped.
func (r *Renderer) retainCardOnceLocked(f Frame) bool {
	id := strings.TrimSpace(f.EventID)
	if id == "" || f.Kind != FrameError {
		return true
	}
	key := id + "\x00" + strings.TrimSpace(f.AgentID)
	if _, seen := r.screenCards[key]; seen {
		return false
	}
	if r.screenCards == nil {
		r.screenCards = make(map[string]struct{})
	}
	r.screenCards[key] = struct{}{}
	return true
}

// countNewMessageLocked bumps the unseen-message counter when a frame added a
// NEW block to the transcript the user is currently looking at while they are
// scrolled away from the bottom. Caller holds r.mu.
//
// Two exclusions keep the count honest. In-place updates grow no block —
// streaming thinking deltas coalesce and a tool block is replaced when it moves
// from running to completed — so one long tool would otherwise inflate the badge
// by one per output chunk. Statuses ("Worked for 12s", "✔ You approved",
// subagent lifecycle) are UI annotations of the surrounding messages, not
// messages of their own.
func (r *Renderer) countNewMessageLocked(f Frame, visible *viewModel, blocksBefore int) {
	if r.vpFollow || f.Kind == FrameStatus {
		return
	}
	if len(visible.blocks) > blocksBefore {
		r.vpNewMessages++
	}
}

// retainFrameLocked routes a frame into the view model it belongs to and
// reports whether the visible transcript changed and needs a repaint. Caller
// holds r.mu.
func (r *Renderer) retainFrameLocked(f Frame) bool {
	// A terminal error with no owner is the conversation's own: it is what
	// failed the turn, or something the conversation itself could not do, and
	// it belongs to the conversation's transcript alone. Each view tells its
	// own story — a subagent's view holds only the frames that name it, its own
	// error among them — so the conversation failing says nothing about a
	// subagent that is still working, and must not appear in its view (owner
	// 2026-11-17: the views are independent; an error that reaches a subagent's
	// view without naming it is a mirror, not news).
	//
	// A provider error can reach this point after RunEndedMsg has already
	// rendered this turn's final Worked for status. Only move the error ahead of
	// that status when the status is still the transcript tail; once newer
	// blocks exist, the status belongs to an earlier turn and must remain an
	// immutable boundary.
	if f.Kind == FrameError && f.AgentID == "" {
		if n := len(r.vm.blocks); n > 0 {
			tail := r.vm.blocks[n-1].frame
			if tail.Kind == FrameStatus && strings.HasPrefix(tail.Title, "Worked for ") {
				r.vm.insertBeforeLast(func(prev Frame) bool {
					return prev.Kind == FrameStatus && strings.HasPrefix(prev.Title, "Worked for ")
				}, f)
			} else {
				r.vm.append(f)
			}
		} else {
			r.vm.append(f)
		}
		return true
	}
	// A frame that names an agent belongs to that agent's own alt-screen view,
	// whatever its kind: its assistant, tool and thinking frames, its plan card,
	// the FrameUser holding the prompt the dispatching agent sent it — which is
	// that view's first message — the error frame naming how its run ended,
	// which is that view's last, and the "✔ You approved …" status confirming a
	// tool call the user authorised on its behalf, which belongs beside the call
	// it authorises rather than in a conversation that never showed the request.
	// SubagentLifecycleCard marks the exception: a frame that names an agent
	// but is the conversation's own account of it — a goal line opening the
	// view of the check that decided it.
	if f.AgentID != "" && !f.SubagentLifecycleCard {
		vm := r.ensurePerAgentVM(f.AgentID)
		if f.Kind == FrameStatus && f.InsertBeforeLastTool {
			vm.insertBeforeLast(func(prev Frame) bool {
				return prev.Kind == FrameTool
			}, f)
		} else {
			vm.replaceOrAppendBlock(f)
		}
		if f.Kind == FrameMemoryCompact || f.Kind == FrameFanout {
			r.syncLiveBlockAnimationLocked()
		}
		return r.activeView == f.AgentID
	}
	// Tool, fanout, memory-compact, skill-install and migration frames
	// replace the previous block with the same StepID (compact running →
	// compact ran, installing → installed, previewing → migrating →
	// migrated).
	if f.Kind == FrameFanout || f.Kind == FrameTool || f.Kind == FrameMemoryCompact || f.Kind == FrameSkillInstall || f.Kind == FrameMigration {
		r.vm.replaceOrAppendBlock(f)
		if f.Kind == FrameMemoryCompact || f.Kind == FrameFanout || f.Kind == FrameMigration {
			r.syncLiveBlockAnimationLocked()
		}
	} else if f.Kind == FrameStatus && f.InsertBeforeLastTool {
		// Approval confirmations explicitly land above the tool block they
		// authorise, so "✔ You approved" always reads before "● shell ran".
		r.vm.insertBeforeLast(func(prev Frame) bool {
			return prev.Kind == FrameTool
		}, f)
	} else {
		// Ordinary statuses retain producer order. In particular, turn-final
		// "Worked for" and transcript-final "resumed" statuses stay at the tail.
		r.vm.append(f)
	}
	return true
}

// activeVMLocked returns the view model backing the currently displayed view:
// the primary transcript, or the per-agent transcript of the subagent being
// viewed. Caller holds r.mu.
func (r *Renderer) activeVMLocked() *viewModel {
	if r.activeView != "" {
		if vm := r.perAgentVM[r.activeView]; vm != nil {
			return vm
		}
	}
	return &r.vm
}

func (r *Renderer) ensurePerAgentVM(agentID string) *viewModel {
	if r.perAgentVM == nil {
		r.perAgentVM = make(map[string]*viewModel)
	}
	vm, ok := r.perAgentVM[agentID]
	if !ok {
		vm = &viewModel{}
		r.perAgentVM[agentID] = vm
	}
	return vm
}

// ViewportScroll adjusts the viewport scroll offset by delta rows (negative =
// toward older content) and repaints. Any manual scroll disarms follow mode;
// scrolling back to the bottom re-arms it so new frames resume auto-following.
func (r *Renderer) ViewportScroll(delta int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.viewportMode {
		return
	}
	r.scrollViewportLocked(delta, false)
}

// ViewportScrollAt routes a scroll delta to either the transcript, the overlay
// composer, or the normal composer based on the mouse row. When the mouse is in
// the composer area (row >= vpBodyHeight) and a composer overlay is active, the
// overlay content scrolls; when the normal composer is taller than its
// allocated area it scrolls independently; otherwise the transcript scrolls.
//
// When the pointer is over an active overlay but the overlay has no room to
// scroll in the requested direction (a short picker that fits on screen, or the
// offset already pinned at the top/bottom edge), the notch falls through to the
// transcript. This keeps the wheel responsive instead of silently swallowing it,
// and preserves the pre-overlay-scroll behaviour where wheeling during a short
// picker scrolled the conversation above.
func (r *Renderer) ViewportScrollAt(delta, col, row int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.viewportScrollAtLocked(delta, col, row, time.Time{})
}

// viewportScrollAtLocked is ViewportScrollAt for a notch read at `at`: which
// region the pointer was over is answered by the screen showing then, since
// the composer's height — and so the row the transcript ends on — changes
// while a turn runs. Caller holds r.mu.
func (r *Renderer) viewportScrollAtLocked(delta, col, row int, at time.Time) {
	if !r.viewportMode {
		return
	}
	s := r.screenAtLocked(at)
	bodyHeight := s.bodyHeight
	// A notch over the open drawer's columns scrolls its list; the divider
	// column belongs to the drawer. At either end of the list the notch falls
	// through to the transcript, so a short list cannot swallow the wheel.
	if s.drawerOpen && col >= s.drawerLeft && row < bodyHeight {
		if r.scrollPlanDrawerLocked(delta) {
			return
		}
	}
	if r.overlayActive && row >= bodyHeight {
		if r.overlayCanScrollLocked(delta) {
			r.scrollViewportLocked(delta, true)
			return
		}
		r.scrollViewportLocked(delta, false)
		return
	}
	if row >= bodyHeight && r.vpLastComposer.fullLines != nil {
		r.scrollComposerLocked(delta)
		return
	}
	r.scrollViewportLocked(delta, false)
}

// ViewportScrollOverlay adjusts the overlay composer scroll offset by delta rows
// (negative = up / toward the top of the overlay, positive = down) and reports
// whether the overlay actually moved. It returns false when the overlay already
// fits on screen or is already at that end of its content, which is what lets a
// caller leave its view anchored on the row it cares about instead of releasing
// it for a scroll that changed nothing. No-op outside viewport mode.
func (r *Renderer) ViewportScrollOverlay(delta int) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.viewportMode {
		return false
	}
	// Asked before the scroll, and through the same predicate the wheel uses to
	// choose between the overlay and the transcript, so there is one definition
	// of "this overlay has somewhere to go".
	moved := r.overlayCanScrollLocked(delta)
	r.scrollViewportLocked(delta, true)
	return moved
}

// overlayMaxScrollLocked returns the maximum overlay composer scroll offset:
// how many rows the overlay content exceeds its allocated composer area. Mirrors
// the clamp computed in paintViewportLocked, where the pinned separator rule
// permanently consumes one row of that area. Returns 0 when the overlay fits on
// screen. Caller holds r.mu.
func (r *Renderer) overlayMaxScrollLocked() int {
	height := termHeightOrDefault()
	if height < 1 {
		height = 24
	}
	if r.overlayPanel != nil {
		width := maxInt(1, termWidthOrDefault()-viewportRightPadding)
		return r.overlayPanel.layout(width, slashPanelHeight(height)-1, r.overlayScrollOffset, false).maxTop
	}
	minBodyHeight := height / 3
	if minBodyHeight < 3 {
		minBodyHeight = 3
	}
	maxComposerHeight := height - minBodyHeight
	width := termWidthOrDefault() - viewportRightPadding
	if width < 1 {
		width = 1
	}
	// +1 for the separator rule pinned above the content at paint time, and one
	// row per note row pinned below it: neither moves with the scroll.
	overlayLines, _ := r.overlayComposerLinesLocked(width)
	fullHeight := len(overlayLines) + 1 + len(r.overlayNoteRowsLocked(width))
	if fullHeight > maxComposerHeight {
		return fullHeight - maxComposerHeight
	}
	return 0
}

// overlayRowRef maps one painted overlay row back to the logical line the
// overlay installed. line is that line's index; logicalCol is the display
// column of the logical line whose content the row resumes at; rowCol is the
// column within the painted row where that content starts, which is the
// indentation a soft-wrapped continuation row carries over from its line.
type overlayRowRef struct {
	line       int
	logicalCol int
	rowCol     int
}

// overlayFocusRows maps the focus range an overlay named in the lines it
// installed onto the rows those lines occupy: first, and one past the last,
// row whose line lies in [start, end), or (-1, -1) when no row's does. The
// refs run in line order, so the scan stops at the first row past the range;
// an unwrapped table's refs are the identity, and its range comes back as it
// went in.
func overlayFocusRows(refs []overlayRowRef, start, end int) (int, int) {
	first, last := -1, -1
	for i, ref := range refs {
		if ref.line < start {
			continue
		}
		if ref.line >= end {
			break
		}
		if first < 0 {
			first = i
		}
		last = i + 1
	}
	return first, last
}

// overlayCaretRow maps a soft-wrapped overlay's caret cell onto the row the
// reflow put it on: the last row of the caret's line whose content starts at or
// before the caret's column. ok is false when the overlay shows no caret, or
// when no row of that line reaches back far enough.
func overlayCaretRow(refs []overlayRowRef, caret softWrapCaret) (int, bool) {
	if !caret.Set {
		return 0, false
	}
	row, ok := 0, false
	for i, ref := range refs {
		if ref.line != caret.Line || ref.logicalCol > caret.Col {
			continue
		}
		row, ok = i, true
	}
	return row, ok
}

// overlayCaretPositionLocked is where the overlay's caret stands in the rows
// overlayComposerLinesLocked produced. An overlay that laid its caret out
// itself (the approval overlay, the panels) names it in the rows it installed,
// which are the rows the paint draws. One that soft-wraps instead keeps
// logical lines and names its field's caret in them, so the pair is mapped
// through the reflow's refs onto the row and column it really sits at — the
// same mapping the scroll above uses to bring the caret on screen.
func (r *Renderer) overlayCaretPositionLocked(refs []overlayRowRef) (row, col int) {
	if r.overlaySoftWrap && r.overlayFocusCaret.Set {
		mapped, ok := overlayCaretRow(refs, r.overlayFocusCaret)
		if !ok {
			return -1, 0
		}
		return mapped, overlayCaretCol(refs, mapped, r.overlayFocusCaret)
	}
	return r.overlayComposer.cursorRow, r.overlayComposer.cursorCol
}

// overlayCaretCol is the column the caret stands at on the row
// overlayCaretRow put it on: the row's own indent, plus however far the caret
// lies past the logical column that row's content starts at.
func overlayCaretCol(refs []overlayRowRef, row int, caret softWrapCaret) int {
	if row < 0 || row >= len(refs) {
		return 0
	}
	return refs[row].rowCol + caret.Col - refs[row].logicalCol
}

// overlayComposerLinesLocked returns the visual overlay rows for the current
// viewport width, together with the map from each row back to the logical line
// it came from. Most modal overlays already produce visual rows and bypass the
// wrap; user_interaction keeps logical rows so long model-provided text can
// naturally reflow whenever the terminal is resized. Content only: the queued
// note is pinned below the window at paint time, so scrolling the content never
// takes it away.
func (r *Renderer) overlayComposerLinesLocked(width int) ([]string, []overlayRowRef) {
	return r.overlayContentLinesLocked(width)
}

// overlayNoteRowsLocked is the queued-approval note: the renderer's own rows
// under whatever owns the overlay, so it reaches every modal and panel without
// any of them knowing about it. They have no ref: a click on them maps to no
// line.
func (r *Renderer) overlayNoteRowsLocked(width int) []string {
	note := strings.TrimSpace(r.overlayNote)
	if note == "" {
		return nil
	}
	parts := wrapMenuText(note, width-1)
	for i, part := range parts {
		parts[i] = overlayNoteStyle.Render(part)
	}
	return parts
}

// overlayNoteStyle is the queued-approval note's colour: the approval accent,
// at full brightness.
var overlayNoteStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))

func (r *Renderer) overlayContentLinesLocked(width int) ([]string, []overlayRowRef) {
	if !r.overlaySoftWrap || width < 1 {
		refs := make([]overlayRowRef, len(r.overlayComposer.lines))
		for i := range refs {
			refs[i] = overlayRowRef{line: i}
		}
		return selfContainedRows(r.overlayComposer.lines), refs
	}
	lines := make([]string, 0, len(r.overlayComposer.lines))
	refs := make([]overlayRowRef, 0, len(r.overlayComposer.lines))
	for i, line := range r.overlayComposer.lines {
		wrapped := softWrapOverlayLine(line, width)
		lines = append(lines, wrapped...)
		refs = append(refs, overlaySoftWrapRefs(line, wrapped, i, width)...)
	}
	// Normalise after the refs: they are derived from plain text, and the
	// inserted carry/reset sequences are zero-width, so the line↔ref mapping
	// is untouched. It must cover the WHOLE table before any window slicing,
	// or the first row a scroll exposes would miss the style opened rows
	// above the window.
	return selfContainedRows(lines), refs
}

// overlaySoftWrapRefs recovers, for each visual row a soft-wrapped logical line
// produced, the display column of the logical line its content resumes at. Word
// wrapping consumes the whitespace it breaks at and re-indents continuation
// rows, so the columns are recovered by walking the line's plain text alongside
// the rows that were emitted rather than by summing row widths.
func overlaySoftWrapRefs(logical string, rows []string, lineIdx, width int) []overlayRowRef {
	// The prefix softWrapOverlayLine re-adds is taken from the raw line
	// exactly as that function takes it, so a row that carries none is not
	// mistakenly stripped.
	prefix, continuation := overlayWrapPrefix(logical)
	if width-displayLineWidth(prefix) < 2 {
		continuation = "" // match softWrapOverlayLine's contentWidth<2 fallback
	}
	plain := stripAnsi(strings.ReplaceAll(logical, overlayHangMarker, ""))
	contents := make([]string, len(rows))
	for i, row := range rows {
		content := stripAnsi(row)
		if i > 0 && continuation != "" && strings.HasPrefix(content, continuation) {
			content = content[len(continuation):]
		}
		contents[i] = content
	}
	starts := plainWrapRowStarts(plain, contents)
	runes := []rune(plain)
	refs := make([]overlayRowRef, len(rows))
	for i := range rows {
		rowCol := 0
		if i > 0 {
			rowCol = runewidth.StringWidth(continuation)
		}
		refs[i] = overlayRowRef{line: lineIdx, logicalCol: visualColAtRuneIndex(runes, starts[i]), rowCol: rowCol}
	}
	return refs
}

// overlaySepMarker is the question overlay's separator line, expanded to a
// full-width rule by softWrapOverlayLine at the current terminal width.
const overlaySepMarker = "\x00QSEP\x00"

// overlayHangMarker separates a wrapped overlay line's styled label prefix from
// its wrappable text. The prefix before it sets the column continuation rows
// hang under (its display width); the marker itself is dropped from the content.
// Emitted by the question overlay's Other field, whose line begins with an
// ANSI-styled pointer that overlayWrapPrefix's plain leading-space scan cannot
// measure. Like overlaySepMarker it must be stripped by every c.lines consumer.
const overlayHangMarker = "\x00HANG\x00"

func softWrapOverlayLine(line string, width int) []string {
	if width < 1 {
		return []string{line}
	}
	// Expand special markers for dynamic-width content.
	if line == overlaySepMarker {
		// Question overlay separator: generate a full-width rule at the current
		// terminal width, minus right padding. This allows the separator to
		// adapt to terminal resizes without re-rendering the entire overlay.
		const viewportRightPadding = 2
		sepWidth := width - viewportRightPadding
		if sepWidth < 1 {
			sepWidth = 1
		}
		return []string{"\x1b[2m" + strings.Repeat("─", sepWidth) + "\x1b[0m"}
	}
	// Continuation rows hang under the line's text: the gutter is repeated
	// and the indentation and bullet become spaces, so a wrapped row neither
	// falls out of the gutter nor jumps back under its bullet.
	prefix, continuation := overlayWrapPrefix(line)
	contentWidth := width - displayLineWidth(prefix)
	// A wide (CJK) rune needs two cells, so a one-cell content budget cannot
	// hold it and xansi.WrapWc would emit an over-width row. Below two cells,
	// drop the hang prefix and wrap the whole line at the full width instead
	// (owner 2026-11-28: the pre-existing narrow-width overflow, fixed here).
	if contentWidth < 2 {
		prefix, continuation, contentWidth = "", "", width
	}

	// WrapWc is ANSI-aware, respects terminal-cell widths (including CJK),
	// prefers whitespace boundaries, and hard-wraps a single long token.
	content := strings.ReplaceAll(line[len(prefix):], overlayHangMarker, "")
	wrapped := strings.Split(xansi.WrapWc(content, contentWidth, ""), "\n")
	// Each row is made self-contained before the hang prefix is laid on it: a
	// style the wrapper left open at a row's end is replayed at the start of the
	// row after it, and that replay would land in front of the continuation's
	// blank hang and paint the whole indent in the row's style. A reversed run
	// that wraps inside itself (a tab chip does) otherwise drew its hang as a
	// solid block.
	wrapped = selfContainedRows(wrapped)
	for i := range wrapped {
		if i == 0 {
			wrapped[i] = prefix + wrapped[i]
		} else {
			wrapped[i] = continuation + wrapped[i]
		}
	}
	return wrapped
}

// overlayWrapPrefix splits off what a wrapped overlay line's continuation
// rows hang under — its indentation and a list bullet — and returns the
// prefix those rows carry instead: spaces as wide as it. A line that is
// nothing but its prefix has none, so a blank row is left alone.
func overlayWrapPrefix(line string) (prefix, continuation string) {
	if i := strings.Index(line, overlayHangMarker); i >= 0 {
		prefix = line[:i]
		return prefix, strings.Repeat(" ", displayLineWidth(prefix))
	}
	i := 0
	for i < len(line) && line[i] == ' ' {
		i++
	}
	for _, bullet := range []string{"· ", "↳ ", "• ", "- "} {
		if strings.HasPrefix(line[i:], bullet) {
			i += len(bullet)
			break
		}
	}
	if i == len(line) {
		return "", ""
	}
	prefix = line[:i]
	return prefix, strings.Repeat(" ", runewidth.StringWidth(prefix))
}

// overlayCanScrollLocked reports whether the overlay composer can move by delta
// rows (negative = up / toward older content, positive = down) from its current
// offset. Used by ViewportScrollAt to decide whether a wheel notch over the
// overlay scrolls the overlay or falls through to the transcript. Caller holds
// r.mu.
func (r *Renderer) overlayCanScrollLocked(delta int) bool {
	maxScroll := r.overlayMaxScrollLocked()
	if maxScroll <= 0 {
		return false
	}
	if delta < 0 {
		return r.overlayScrollOffset > 0
	}
	return r.overlayScrollOffset < maxScroll
}

// scrollViewportLocked applies a scroll delta to either the viewport transcript
// (scrollOverlay=false) or the overlay composer (scrollOverlay=true). Caller
// holds r.mu.
func (r *Renderer) scrollViewportLocked(delta int, scrollOverlay bool) {
	if scrollOverlay && r.overlayActive {
		r.overlayScrollOffset += delta
	} else {
		maxOffset := r.vpLastRender.maxScrollOffset()
		next := r.vpScrollOffset + delta
		if next < 0 {
			next = 0
		}
		if next > maxOffset {
			next = maxOffset
		}
		r.vpScrollOffset = next
		r.vpAnchorCursor = -1
		r.vpFollow = next >= maxOffset
		if r.vpFollow {
			// Scrolling back down to the newest rows counts as reading them.
			r.vpNewMessages = 0
		}
	}
	r.vpHoverRow = -1
	r.selectClearLocked()
	r.paintViewportLocked()
}

// scrollComposerLocked applies a scroll delta to a normal composer whose
// rendered height exceeds its allocated screen area. Caller holds r.mu.
func (r *Renderer) scrollComposerLocked(delta int) {
	if r.vpLastComposer.fullLines == nil {
		return
	}
	height := termHeightOrDefault()
	if height < 1 {
		height = 24
	}
	minBodyHeight := height / 3
	if minBodyHeight < 3 {
		minBodyHeight = 3
	}
	maxComposerHeight := height - minBodyHeight
	if maxComposerHeight < 1 {
		maxComposerHeight = 1
	}
	fullHeight := len(r.vpLastComposer.fullLines)
	maxScroll := fullHeight - maxComposerHeight
	if maxScroll <= 0 {
		r.composerScrollOffset = 0
		return
	}
	next := r.composerScrollOffset + delta
	if next < 0 {
		next = 0
	}
	if next > maxScroll {
		next = maxScroll
	}
	if next == r.composerScrollOffset {
		return
	}
	r.composerScrollOffset = next
	r.vpHoverRow = -1
	r.selectClearLocked()
	r.paintViewportLocked()
}

// HandleMouse routes one decoded pointer event to the viewport and reports how
// a release ended (viewportClick). Every surface that reads mouse reports — the
// idle loop, a running turn, a blocking slash command, a modal overlay — goes
// through it, so a gesture means the same thing in all of them. ev.at, the
// moment the reader decoded the report, picks the screen the event is resolved
// against (shownScreen); an event without one resolves against the live state.
func (r *Renderer) HandleMouse(ev inputEvent) viewportClick {
	if r == nil {
		return viewportClick{}
	}
	switch ev.kind {
	case inputEventMouseClick:
		_, peer, recall, proc := r.viewportClickToggleAt(ev.mouseCol, ev.mouseRow, ev.at)
		return viewportClick{peerCount: peer, memoryRecall: recall, processes: proc}
	case inputEventMousePress:
		r.mu.Lock()
		r.viewportPressLocked(ev.mouseCol, ev.mouseRow, ev.at)
		r.mu.Unlock()
	case inputEventMouseDrag:
		r.mu.Lock()
		r.viewportDragLocked(ev.mouseCol, ev.mouseRow, ev.at)
		r.mu.Unlock()
	case inputEventMouseRelease:
		return r.viewportRelease(ev.mouseCol, ev.mouseRow, ev.at)
	case inputEventMouseMove:
		r.viewportHoverAt(ev.mouseCol, ev.mouseRow, ev.at)
	case inputEventMouseWheel:
		r.mu.Lock()
		r.viewportScrollAtLocked(ev.wheelDelta, ev.mouseCol, ev.mouseRow, ev.at)
		r.mu.Unlock()
	}
	return viewportClick{}
}

// ViewportClickToggle handles a click reported as one event at the given
// 0-based screen coordinates, resolved against the live state: the jump
// control jumps, and a transcript row does what a plain click on it does
// (transcriptClickLocked). It reports whether the click changed the view.
func (r *Renderer) ViewportClickToggle(col, row int) bool {
	changed, _, _, _ := r.viewportClickToggleAt(col, row, time.Time{})
	return changed
}

// viewportClickToggleAt resolves a click reported as one event: it reports
// whether the click changed the view, and whether it landed on one of the
// footer's entries — the ⇄ N count, the read-only memories count or the ⚙ N
// process count — instead of on anything the renderer acts on by itself.
func (r *Renderer) viewportClickToggleAt(col, row int, at time.Time) (bool, bool, bool, bool) {
	if r == nil {
		return false, false, false, false
	}
	r.mu.Lock()
	if !r.viewportMode {
		r.mu.Unlock()
		return false, false, false, false
	}
	s := r.screenAtLocked(at)
	if s.peerCount.contains(col, row) || s.memories.contains(col, row) || s.processes.contains(col, row) {
		// The entry is the run loop's to open: the renderer only says the
		// click was there, so no text is selected, no card folds and no
		// caret moves. It also ends any multi-click sequence: two clicks on
		// the entry are two openings, never a double-click.
		r.lastClickTime = time.Time{}
		r.lastClickCol, r.lastClickRow = -1, -1
		r.clickCount = 0
		peer := s.peerCount.contains(col, row)
		recall := s.memories.contains(col, row)
		proc := s.processes.contains(col, row)
		r.mu.Unlock()
		return false, peer, recall, proc
	}
	if handled, changed := r.planDrawerClickLocked(s, col, row); handled {
		r.mu.Unlock()
		return changed, false, false, false
	}
	if s.view == r.activeView {
		if idx := s.anchorAt(col, row); idx >= 0 {
			// A click on a rail tick is that anchor's: it jumps like the keyboard
			// and acts on nothing beneath. It also ends any multi-click sequence.
			r.lastClickTime = time.Time{}
			r.lastClickCol, r.lastClickRow = -1, -1
			r.clickCount = 0
			r.jumpToAnchorLocked(idx)
			r.mu.Unlock()
			return true, false, false, false
		}
	}
	if s.jumpButton.contains(col, row) {
		r.jumpToBottomLocked()
		r.mu.Unlock()
		return true, false, false, false
	}
	r.selectClearLocked()
	changed, imagePath, imageLabel := r.transcriptClickLocked(s, col, row)
	r.mu.Unlock()
	openImagePreview(r, imagePath, imageLabel)
	return changed, false, false, false
}

// transcriptClickLocked does what a plain click on screen cell col of screen row
// row of s does to the transcript: it opens the subagent view of the card under
// it, or folds or expands the block, and names the file to open when the row is
// an image step's marker line or a deliverables group's file row. The file is
// resolved before the fold toggle, which repaints and can shift every row below
// the click; the caller starts the viewer once r.mu is released, as starting a
// process is not a paint. A row outside the transcript, or a screen of a view
// since left, does nothing. A row whose target is its text (textOnlyTarget)
// only acts from the cells that text is painted on, so col decides as well as
// row. Caller holds r.mu.
func (r *Renderer) transcriptClickLocked(s shownScreen, col, row int) (changed bool, imagePath, imageLabel string) {
	if row < 0 || row >= s.bodyHeight || s.view != r.activeView {
		return false, "", ""
	}
	vm := r.activeVMLocked()
	// A row whose target is its text (textOnlyTarget) acts only from the
	// cells that text is painted on: a click to the right of it lands on the
	// transcript, not on the file, the image, the fold or the subagent view.
	if end, ok := s.render.textOnlyTarget(row, r.activeView, vm); ok && col >= end {
		return false, "", ""
	}
	// A modal overlay owns the composer area while it is up, so the hint rows
	// the click would answer on are not painted: the image row and the
	// deliverable rows stay inert instead of accepting a gesture whose only
	// feedback cannot be shown.
	if !r.overlayActive {
		imagePath, imageLabel, _ = vm.imageMarkerAtScreenRow(s.render, row)
		if imagePath == "" {
			// A deliverables row names its file the way a marker names an
			// image: the label is resolved to a path here — a relative one
			// against the project root the renderer launched with — and the
			// same caller seam opens it.
			if label, ok := vm.deliverableAtScreenRow(s.render, row); ok {
				imagePath = label
				if !filepath.IsAbs(filepath.FromSlash(label)) {
					imagePath = filepath.Join(r.cwd, label)
				}
				imageLabel = label
			}
		}
	}
	if r.openAgentViewAtRowLocked(s.render, row) {
		return true, imagePath, imageLabel
	}
	if vm.toggleAtScreenRow(s.render, row) {
		r.paintViewportLocked()
		return true, imagePath, imageLabel
	}
	return false, imagePath, imageLabel
}

// ViewportHover records what the pointer is over so the next paint can apply a
// subtle background highlight: the local control under it (a footer entry, the
// plan-progress token or the drawer's close control), or the transcript row under it.
// Repaints only when that target actually changes — ?1003h reports every pointer
// move, so a repaint per report would flood the terminal once the pointer
// crosses cell boundaries. col/row are screen coordinates resolved against the
// live screen; HandleMouse routes a move report through viewportHoverAt with the
// screen that was on the terminal when the report was read.
func (r *Renderer) ViewportHover(col, row int) {
	r.viewportHoverAt(col, row, time.Time{})
}

// viewportHoverAt is ViewportHover for a move report read at `at`.
// Caller takes r.mu.
func (r *Renderer) viewportHoverAt(col, row int, at time.Time) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.viewportMode {
		return
	}
	s := r.screenAtLocked(at)
	target := controlHoverTarget(s, col, row)
	anchorIdx := -1
	if s.view == r.activeView {
		if idx := s.anchorAt(col, row); idx >= 0 {
			target = hoverTargetAnchor
			anchorIdx = idx
		}
	}
	hoverRow := -1
	if target == hoverTargetNone && !(s.drawerOpen && col >= s.drawerLeft && row < s.bodyHeight) {
		if row >= 0 && row < r.vpHeight {
			hoverRow = row
			// A row whose target is its text highlights only while the pointer
			// is on that text: the highlight is the clickable area, nowhere else.
			if s.view == r.activeView {
				if end, ok := s.render.textOnlyTarget(row, r.activeView, r.activeVMLocked()); ok && col >= end {
					hoverRow = -1
				}
			}
		}
	}
	hoverToken := planDrawerHoverToken{}
	if span, ok := s.historyProgressSpan(col, row); ok && s.view == r.activeView {
		hoverToken = planDrawerHoverToken{found: true, view: s.view, row: s.render.firstRow + span.row}
	}
	if target == r.vpControlHover && hoverRow == r.vpHoverRow && hoverToken == r.vpHoverProgress && anchorIdx == r.vpHoverAnchor {
		return
	}
	r.vpControlHover = target
	r.vpHoverRow = hoverRow
	r.vpHoverProgress = hoverToken
	r.vpHoverAnchor = anchorIdx
	r.paintViewportLocked()
}

// ViewportResize repaints after a terminal size change (SIGWINCH). The new
// dimensions are read fresh inside the paint, and every block's line cache keys
// on width so re-wrapping happens automatically.
func (r *Renderer) ViewportResize() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.viewportMode {
		return
	}
	r.vpHoverRow = -1
	r.vpAnchorCursor = -1
	if r.vpControlHover == hoverTargetAnchor {
		r.vpControlHover = hoverTargetNone
		r.vpHoverAnchor = -1
	}
	r.selectClearLocked()
	// A resize reflows the terminal's grid however it likes, so the shadow of
	// the pre-resize screen describes nothing: repaint every row. A SIGWINCH
	// that reports the same size gets the same treatment, since the terminal
	// may still have redrawn itself.
	r.dropPaintShadowLocked()
	// A soft-wrapped overlay reflows with the width, so the rows its focus
	// covers move under a selection that did not: aim the window at them
	// again, as the key that moved the selection would have.
	if r.overlayActive && r.overlaySoftWrap {
		r.overlayFocusPending = r.overlayFocusRow >= 0 && r.overlayFocusEnd > r.overlayFocusRow
	}
	r.paintViewportLocked()
}

// ViewportResetSession clears the retained transcript on a session switch and
// repaints an empty viewport. Caller-facing analogue of the append path's
// reliance on switchStreamSession to reset the screen.
//
// It also ends the current "screen generation": the cards that were painted on
// the old screen are gone, so the record of what has already been drawn goes
// with them and a replay may draw those cards again (see
// retainCardOnceLocked).
func (r *Renderer) ViewportResetSession() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.viewportMode {
		return
	}
	r.vm.reset()
	r.screenCards = nil
	r.syncLiveBlockAnimationLocked()
	r.perAgentVM = nil
	r.assignActiveViewLocked("")
	r.viewBrowseState = nil
	r.vpScrollOffset = 0
	r.vpFollow = true
	r.vpNewMessages = 0
	r.vpHoverRow = -1
	r.vpControlHover = hoverTargetNone
	// A new session has no plan: the drawer's frame, scroll and view all belong
	// to the conversation that just left.
	r.planDrawer = planDrawerState{}
	r.composerScrollOffset = 0
	r.overlayScrollOffset = 0
	r.selectClearLocked()
	r.paintViewportLocked()
}

// ScreenShowsOnlyBanner reports whether the retained transcript holds nothing
// but the welcome banner — the state a screen is in immediately after a reset.
// It is how a caller that would reset again (a replay right after a session
// switch) avoids a second full repaint of a screen that is already empty.
func (r *Renderer) ScreenShowsOnlyBanner() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.viewportMode {
		return false
	}
	if len(r.vm.blocks) != 1 {
		return false
	}
	return r.vm.blocks[0].frame.Kind == FrameBannerInfo
}

func stripAnsi(s string) string {
	return sanitizeTerminalInputText(s)
}

// stripTerminalBells removes ASCII BEL (0x07) characters from strings before
// they are written to the terminal. Model/tool output can legitimately contain
// raw control bytes, and emitting a BEL causes Terminal.app (and many other
// emulators) to show a bell icon on the tab and play the alert sound.
func stripTerminalBells(s string) string {
	return strings.ReplaceAll(s, "\x07", "")
}

func extractColumnRange(plain string, startCol, endCol int) string {
	if startCol < 0 {
		startCol = 0
	}
	var result strings.Builder
	visualCol := 0
	baseInRange := false
	for _, r := range plain {
		w := lipgloss.Width(string(r))
		if w <= 0 {
			// Zero-width runes (combining marks, ZWJ) share the cell of the
			// preceding base rune; emit them iff that base cell is selected.
			if baseInRange {
				result.WriteRune(r)
			}
			continue
		}
		// A rune occupying [visualCol, visualCol+w) is selected when its cell
		// range overlaps [startCol, endCol). This keeps wide runes (CJK/emoji,
		// w=2) aligned with the terminal's actual layout instead of treating
		// every rune as a single column (which drifted selections on CJK text).
		// Using lipgloss.Width instead of runewidth.RuneWidth so that East Asian
		// Ambiguous characters (e.g. ● U+25CF) are measured at their true
		// terminal display width (1) rather than the ambiguous width (2).
		baseInRange = visualCol+w > startCol && (endCol < 0 || visualCol < endCol)
		if baseInRange {
			result.WriteRune(r)
		}
		visualCol += w
	}
	return result.String()
}

// escapeSeqEnd returns the index just past the escape sequence starting at
// line[i], which must be an ESC byte. It is the renderer's own scanner: a CSI
// sequence runs to its final byte, any other escape to 'm', BEL or a
// backslash.
func escapeSeqEnd(line string, i int) int {
	j := i + 1
	if j < len(line) && line[j] == '[' {
		for j < len(line) && !((line[j] >= 'A' && line[j] <= 'Z') || (line[j] >= 'a' && line[j] <= 'z')) {
			j++
		}
	} else {
		for j < len(line) && line[j] != 'm' && line[j] != '\x07' && line[j] != '\\' {
			j++
		}
	}
	if j < len(line) {
		j++
	}
	return j
}

// sgrIsFullReset reports whether a sequence resets every attribute. Everything
// a row emitted before such a sequence is gone from the terminal, so a
// decoration that replays the row's own state must not replay across it.
func sgrIsFullReset(seq string) bool {
	if len(seq) < 3 || seq[0] != '\x1b' || seq[1] != '[' || seq[len(seq)-1] != 'm' {
		return false
	}
	params := seq[2 : len(seq)-1]
	return params == "" || params == "0"
}

// sgrSetsBackground reports whether an SGR sequence changes the background,
// including a full reset, which clears it to the terminal default.
//
// A row decoration (the selection background, the hover background) is painted
// over a row that carries its own SGR state, so it must re-assert its own
// background after every sequence that would take the background away — the
// card's fg+bg opener at a pad boundary, a chip's fg15/bg27, a bare \x1b[49m —
// otherwise the decoration stops mid-row. A foreground-only sequence leaves the
// background alone and is copied as-is.
func sgrSetsBackground(seq string) bool {
	if len(seq) < 3 || seq[0] != '\x1b' || seq[1] != '[' || seq[len(seq)-1] != 'm' {
		return false
	}
	params := seq[2 : len(seq)-1]
	if params == "" {
		return true
	}
	parts := strings.Split(params, ";")
	for i := 0; i < len(parts); i++ {
		v, err := strconv.Atoi(parts[i])
		if err != nil {
			continue
		}
		switch {
		case v == 0, v == 49:
			return true
		case v >= 40 && v <= 47, v >= 100 && v <= 107:
			// Basic and bright background colours (the chip termenv emits on a
			// 16-colour profile is \x1b[97;104m: bright fg + bright bg).
			return true
		case v == 38, v == 48:
			// Extended colour: ...;5;n or ...;2;r;g;b. Step over the colour's
			// arguments so a foreground colour's components are never read as
			// background codes.
			if i+1 < len(parts) {
				switch parts[i+1] {
				case "5":
					i += 2
				case "2":
					i += 4
				}
			}
			if v == 48 {
				return true
			}
		}
	}
	return false
}

// trackRowSGR appends one SGR op to the ordered list a row has emitted since
// its last full reset — the state a decoration restores when it stops. The list
// is deliberately not deduplicated the way selfContainedRows dedups open
// attributes: this is a sequence of ops to replay in order, and a repeated
// opener after a conflicting closer is a different state, not a duplicate.
func trackRowSGR(ops []string, seq string) []string {
	if len(seq) < 3 || seq[0] != '\x1b' || seq[1] != '[' || seq[len(seq)-1] != 'm' {
		return ops
	}
	if sgrIsFullReset(seq) {
		return ops[:0]
	}
	return append(ops, seq)
}

// applyHoverHighlight repaints one transcript row under the hover background.
//
// The row carries its own SGR state — lipgloss emits \x1b[0m after each styled
// segment, and a card row opens with its own background — so the hover
// background cannot be a fixed colour painted at the start and after \x1b[0m
// alone: any sequence that changes the background would take it away and stop
// the highlight mid-row. Each such sequence is therefore copied with the hover
// background re-asserted right after it; foreground-only sequences are copied
// verbatim. The fill to the right edge is a run of explicit spaces rather than
// \x1b[K: a terminal without back-color-erase erases to the default
// background, which would stop the highlight after the text (see
// sharedCardPad).
func applyHoverHighlight(line string, width int, hoverBgSeq string) string {
	var b strings.Builder
	b.Grow(len(line) + 16)
	for i := 0; i < len(line); {
		if line[i] != '\x1b' {
			b.WriteByte(line[i])
			i++
			continue
		}
		j := escapeSeqEnd(line, i)
		seq := line[i:j]
		b.WriteString(seq)
		if sgrSetsBackground(seq) {
			b.WriteString(hoverBgSeq)
		}
		i = j
	}
	pad := strings.Repeat(" ", max(width-lipgloss.Width(line), 0))
	return hoverBgSeq + b.String() + pad + "\x1b[0m"
}

// applySelectionHighlight paints the selection background over the cells in
// [startCol, endCol) of one rendered row.
//
// A rendered row carries its own SGR state (the card background, per-token
// foregrounds, full resets), so the highlight is not a plain background colour
// stamped at the selection's edges — it has to track the row's own ops:
//
//   - entering the selection writes the selection background;
//   - inside the selection, a sequence that would take the background away (a
//     full reset, a bare \x1b[49m, the card's fg+bg opener at a pad boundary, a
//     chip's bg) is copied and the selection background re-asserted right after
//     it, so the highlight stays continuous across a chip or the card's pad; a
//     foreground-only sequence is copied verbatim and needs no re-assertion;
//   - leaving the selection restores the row's own state by replaying, in
//     order, the ops the row emitted since its last full reset. A bare \x1b[49m
//     there would instead reset the background to the terminal default and
//     leave the rest of the row — the card's pad, a chip's background —
//     unpainted, which is the bug this replaces.
//
// Replay is deliberately used only on exit, never inside the selection: inside,
// replaying the row's list would overwrite the foreground of a token copied
// after it.
func applySelectionHighlight(line, selectBgSeq string, startCol, endCol int) string {
	if startCol < 0 {
		startCol = 0
	}
	var result strings.Builder
	var rowOps []string
	visualCol := 0
	inSelection := false
	i := 0
	for i < len(line) {
		if line[i] == '\x1b' {
			j := escapeSeqEnd(line, i)
			code := line[i:j]
			rowOps = trackRowSGR(rowOps, code)
			result.WriteString(code)
			if inSelection && sgrSetsBackground(code) {
				result.WriteString(selectBgSeq)
			}
			i = j
			continue
		}
		r, size := utf8.DecodeRuneInString(line[i:])
		w := lipgloss.Width(string(r))
		if w <= 0 {
			// Zero-width rune: inherit the current highlight state and do not
			// advance the column so combining marks stay with their base.
			result.WriteRune(r)
			i += size
			continue
		}
		// A rune's cells [visualCol, visualCol+w) are highlighted when they
		// overlap [startCol, endCol); wide runes are counted at their real
		// width so the highlight tracks the terminal layout, not rune count.
		wantSel := visualCol+w > startCol && (endCol < 0 || visualCol < endCol)
		if wantSel && !inSelection {
			result.WriteString(selectBgSeq)
			inSelection = true
		} else if !wantSel && inSelection {
			result.WriteString("\x1b[0m")
			for _, op := range rowOps {
				result.WriteString(op)
			}
			inSelection = false
		}
		result.WriteRune(r)
		visualCol += w
		i += size
	}
	return result.String()
}

const doubleClickThreshold = 400 * time.Millisecond

// shownScreen is what one paint put on the terminal, as far as a mouse event
// needs it: the transcript window, the bottom-pinned composer or modal overlay
// under it, and the floating jump-to-bottom control.
//
// A mouse event names a screen cell, and what the cell meant depends on which
// paint was showing when the user acted. While a turn runs the screen moves
// under a stationary pointer all the time: in follow mode every streamed row
// scrolls the transcript up one; a status line, queue preview or roster row
// coming or going changes the composer's height and with it where every row
// sits; a new message relabels the jump control and re-centres it; and a main
// loop busy painting reads a press only after a paint the user never saw.
// Resolving an event against the renderer's latest state hits whatever moved
// under the cell instead — the image marker the user pressed has slid up, the
// release resolves the row below it, and "click to open" opens nothing. So the
// renderer keeps the screens it last painted, every event is resolved against
// the one on the terminal when the event was read (screenAtLocked), and a click
// acts on the screen its press landed on, never on the one current at release.
type shownScreen struct {
	at              time.Time // when the paint was written; zero for the live state
	view            string    // activeView the paint showed
	render          viewportRender
	bodyHeight      int // transcript rows; the composer or overlay takes the rest
	composer        composerBlock
	overlayActive   bool
	overlayRefs     []overlayRowRef
	overlayFirstRow int
	jumpButton      screenSpan // the floating jump-to-bottom control
	// termWidth is the terminal width this paint used, and drawerLeft /
	// drawerOpen / drawerClose / progress are the split-column and control
	// geometry it drew: a click or a hover is resolved against the cells that
	// were actually painted, which is what keeps a stale screen from acting on
	// the new one's layout.
	termWidth   int
	drawerOpen  bool
	drawerLeft  int
	drawerClose screenSpan
	progress    screenSpan
	// peerCount is the cell the footer's ⇄ N entry was drawn on, when this
	// paint drew it at all: an overlay replaces the composer block, so a
	// panel's frame has no such entry.
	peerCount screenSpan
	// processes is the same for the footer's ⚙ N entry (plan 654).
	processes screenSpan
	// memories is the same for the footer's read-only `memories M/N` entry
	// (plan 585).
	memories screenSpan
	// historyProgress are the ☑N/M tokens the paint drew on the run-closing
	// rows of the view it showed, in the same screen cells; a click, a press
	// and a hover resolve against them exactly like the composer's token.
	historyProgress []screenSpan
	// overlayHits are the clickable regions the paint drew in the overlay, in
	// the overlay's own lines and columns; a click resolves against them the
	// way it resolves against the composer's token (owner 2026-12-12).
	overlayHits []panelHit
	// anchors are the anchor ticks the paint drew on the rail, in screen
	// cells; a click or hover on the rail resolves against them.
	anchors []shownAnchor
}

// shownScreensKept is how many past paints the renderer keeps for resolving
// mouse events. An event waits for at most the paint in progress when it was
// read plus whatever the loop was already doing, so a handful is plenty; the
// rest is headroom for a burst of streamed deltas.
const shownScreensKept = 16

// screenSpan is the run of cells [startCol, endCol) on one screen row; a row
// below zero means nothing is there.
type screenSpan struct{ row, startCol, endCol int }

func (s screenSpan) contains(col, row int) bool {
	return s.row >= 0 && row == s.row && col >= s.startCol && col < s.endCol
}

// absRow maps a 0-based screen row of s to the coordinate space selection
// anchors are stored in: the absolute transcript row for body rows,
// composerRowBase-offset for composer rows.
func (s shownScreen) absRow(row int) int {
	if row < s.bodyHeight {
		return s.render.firstRow + row
	}
	return composerRowBase + (row - s.bodyHeight) + s.composer.scrollOffset
}

// lineAt returns the row of s painted at a 0-based screen row, or "".
func (s shownScreen) lineAt(row int) string {
	if row < 0 {
		return ""
	}
	if row < s.bodyHeight {
		if row < len(s.render.lines) {
			return s.render.lines[row]
		}
		return ""
	}
	if ci := row - s.bodyHeight; ci < len(s.composer.lines) {
		return s.composer.lines[ci]
	}
	return ""
}

// composerCaret maps a screen cell of s to a caret position in the composer
// buffer, or false when the cell shows something other than the composer's own
// text. The composer block is bottom-pinned, so its first row is the one just
// below the transcript body; a vertically scrolled composer adds its scroll
// offset to reach the row's index in the full block.
func (s shownScreen) composerCaret(col, row int) (int, bool) {
	if s.overlayActive || row < s.bodyHeight {
		return 0, false
	}
	return s.composer.text.caretAt(row-s.bodyHeight+s.composer.scrollOffset, col)
}

// overlayPosition maps a screen cell of s to a position inside the modal
// overlay it showed: the index of the line the overlay installed and the
// display column within that line. It is what lets a modal place its own text
// caret where the user clicked — the overlay knows which of its lines is an
// input field and what precedes the text on it, and this answers where in that
// line the click landed.
func (s shownScreen) overlayPosition(col, row int) (line, column int, ok bool) {
	if !s.overlayActive {
		return 0, 0, false
	}
	// The block is bottom-pinned and its first row is the pinned separator.
	idx := row - s.bodyHeight - 1
	if idx < 0 {
		return 0, 0, false
	}
	idx += s.overlayFirstRow
	if idx >= len(s.overlayRefs) {
		return 0, 0, false
	}
	ref := s.overlayRefs[idx]
	column = ref.logicalCol + col - ref.rowCol
	if column < ref.logicalCol {
		column = ref.logicalCol
	}
	return ref.line, column, true
}

// overlayHitAt is the action of the clickable region the click landed on, or
// an empty string when it landed on none. The regions are the ones the paint
// drew, in the overlay's own lines and columns.
func (s shownScreen) overlayHitAt(line, col int) string {
	for _, hit := range s.overlayHits {
		if hit.line != line {
			continue
		}
		if col >= hit.col && col < hit.col+hit.width {
			return hit.action
		}
	}
	return ""
}

// OverlaySelection returns the text selection as two cells of the modal overlay
// on screen, in the coordinates overlayPosition reports: the logical line the
// painted row came from, and the display column within that line. The pair is
// ordered, so the first cell is the earlier one. ok is false when nothing is
// selected, when no overlay owns the screen, or when both anchors sit in the
// transcript — a transcript selection covers nothing a keyboard can edit.
//
// A selection that starts in the transcript or ends past the overlay is clamped
// to the overlay's own first and last row, so a drag from the conversation into
// a field still deletes the field's part of it.
func (r *Renderer) OverlaySelection() (startLine, startCol, endLine, endCol int, ok bool) {
	if r == nil {
		return 0, 0, 0, 0, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.overlaySelectionLocked()
}

// overlaySelectionLocked is OverlaySelection for a caller holding r.mu.
func (r *Renderer) overlaySelectionLocked() (startLine, startCol, endLine, endCol int, ok bool) {
	if !r.viewportMode || !r.overlayActive || !r.selectDidDrag {
		return 0, 0, 0, 0, false
	}
	// Both anchors in the transcript: nothing a field can delete, and clamping
	// them onto the overlay's first row would make a transcript-only selection
	// delete the first field's text.
	if r.selectStartRow < composerRowBase && r.selectEndRow < composerRowBase {
		return 0, 0, 0, 0, false
	}
	s := r.liveScreenLocked()
	if len(s.overlayRefs) == 0 {
		return 0, 0, 0, 0, false
	}
	// The block is bottom-pinned and its first row is the pinned separator, so
	// the row an anchor names is (abs - composerRowBase - 1) into the visible
	// overlay rows, plus the rows scrolled off the top. Overlay blocks never
	// scroll the block itself (composerBlock.scrollOffset stays 0), so the
	// composer's own scroll offset plays no part here.
	cell := func(abs, col int) (int, int) {
		idx := abs - composerRowBase - 1 + s.overlayFirstRow
		if idx < 0 {
			idx = 0 // the selection started in the transcript above
		}
		if idx >= len(s.overlayRefs) {
			// ...or ran on past the overlay's last row: clamp to its end. The
			// column is further right than any text, so the field's own click
			// mapping lands it at the end of the row it names.
			last := s.overlayRefs[len(s.overlayRefs)-1]
			return last.line, 1 << 30
		}
		// The body of overlayPosition, inline: this is the same row→line and
		// column translation a click goes through.
		ref := s.overlayRefs[idx]
		column := ref.logicalCol + col - ref.rowCol
		if column < ref.logicalCol {
			column = ref.logicalCol
		}
		return ref.line, column
	}
	startLine, startCol = cell(r.selectStartRow, r.selectStartCol)
	endLine, endCol = cell(r.selectEndRow, r.selectEndCol)
	if startLine > endLine || (startLine == endLine && startCol > endCol) {
		startLine, startCol, endLine, endCol = endLine, endCol, startLine, startCol
	}
	return startLine, startCol, endLine, endCol, true
}

// liveScreenLocked is the renderer's current hit-testing state as a screen:
// what a call with no read time — a direct call from a test, say — and a
// renderer that has not painted yet resolve against. Caller holds r.mu.
func (r *Renderer) liveScreenLocked() shownScreen {
	s := shownScreen{
		view:            r.activeView,
		render:          r.vpLastRender,
		bodyHeight:      r.vpBodyHeight,
		composer:        r.vpLastComposer,
		overlayActive:   r.overlayActive,
		overlayRefs:     r.vpOverlayRefs,
		overlayFirstRow: r.vpOverlayFirstRow,
		jumpButton:      r.jumpButtonSpanLocked(),
		progress:        r.vpProgressSpan,
		peerCount:       r.vpPeerSpan,
		processes:       r.vpProcessesSpan,
		memories:        r.vpMemoriesSpan,
		historyProgress: r.vpHistoryProgress,
		drawerOpen:      r.vpDrawerOpen,
		overlayHits:     r.vpOverlayHits,
		anchors:         r.vpAnchorHits,
	}
	if r.vpDrawerOpen {
		s.termWidth = r.vpDrawerLayout.width + r.vpDrawerLayout.leftWidth
		s.drawerLeft = r.vpDrawerLayout.leftWidth
		s.drawerClose = makeScreenSpan(r.vpDrawerLayout.closeSpan, r.vpDrawerLayout.leftWidth)
	} else {
		width := termWidthOrDefault()
		if width < 1 {
			width = 80
		}
		s.termWidth = width
		s.drawerLeft = width
		s.drawerClose = screenSpan{row: -1}
	}
	return s
}

// makeScreenSpan moves a drawer-local span into screen cells by offsetting its
// columns past the history region.
func makeScreenSpan(span screenSpan, colOffset int) screenSpan {
	if span.row < 0 {
		return span
	}
	return screenSpan{row: span.row, startCol: span.startCol + colOffset, endCol: span.endCol + colOffset}
}

// recordScreenLocked keeps the screen the paint just written, trimmed to what
// was on it: the off-screen transcript is what makes a render large, and no
// event can land there. Caller holds r.mu.
func (r *Renderer) recordScreenLocked() {
	s := r.liveScreenLocked()
	// Strictly after the previous paint: consecutive paints can land in one
	// clock tick (a streamed turn paints many times a millisecond), and a
	// mouse event read then must still resolve to the LAST of them — the one
	// on the terminal — not to whichever the ring scan met first.
	s.at = time.Now()
	if !s.at.After(r.lastPaintAt) {
		s.at = r.lastPaintAt.Add(time.Nanosecond)
	}
	r.lastPaintAt = s.at
	s.render = s.render.onScreen()
	r.vpScreens[r.vpScreensNext] = s
	r.vpScreensNext = (r.vpScreensNext + 1) % len(r.vpScreens)
}

// nowForEvent stamps an input event read right now, never earlier than the
// last paint: the clock can read a hair behind a paint it has already served
// (coarse ticks, clock adjustments), and an event stamped behind that paint
// would resolve against an older screen than the one on the terminal.
func (r *Renderer) nowForEvent() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	if now.Before(r.lastPaintAt) {
		return r.lastPaintAt
	}
	return now
}

// screenAtLocked returns the screen that was on the terminal at `at`: the
// newest paint written no later than it. An event read before every kept paint
// gets the oldest kept, the closest there is to what was on screen; a zero time
// or a renderer with nothing painted gets the live state. Caller holds r.mu.
func (r *Renderer) screenAtLocked(at time.Time) shownScreen {
	if at.IsZero() {
		return r.liveScreenLocked()
	}
	best, oldest := -1, -1
	for i := range r.vpScreens {
		s := &r.vpScreens[i]
		if s.at.IsZero() {
			continue
		}
		if !s.at.After(at) && (best < 0 || s.at.After(r.vpScreens[best].at)) {
			best = i
		}
		if oldest < 0 || s.at.Before(r.vpScreens[oldest].at) {
			oldest = i
		}
	}
	switch {
	case best >= 0:
		return r.vpScreens[best]
	case oldest >= 0:
		return r.vpScreens[oldest]
	}
	return r.liveScreenLocked()
}

// viewportPress is the gesture the left button is holding: the cell it went
// down on and the screen that showed it. A plain click acts on this screen at
// this cell (viewportReleaseLocked), and a press on the jump control keeps that
// control's bounds, so the release is judged against the button the user
// pressed even after a new message relabelled and re-centred it.
type viewportPress struct {
	armed        bool
	onJumpButton bool
	// onPlanDrawer marks a press on the todo drawer or one of its controls: the
	// release resolves it as a drawer gesture (toggle, close, or consumed), and
	// nothing under it — a card, the composer's caret, the jump control — sees
	// it. Drags are swallowed so they cannot select text behind the drawer.
	onPlanDrawer bool
	// onPeerCount marks a press on the footer's ⇄ N entry: the release resolves
	// it as that entry's click and nothing under it — the composer's caret, a
	// card, a selection — sees it. Drags are swallowed for the same reason.
	onPeerCount bool
	// onMemoryRecall marks the same for the footer's read-only memories entry
	// (plan 585).
	onMemoryRecall bool
	// onProcesses marks the same for the footer's ⚙ N entry (plan 654).
	onProcesses bool
	// onAnchorRail marks a press on a rail tick (anchorIndex names it): the
	// release jumps there when it lands on the same tick, and drags are
	// swallowed so they cannot select the transcript behind the rail.
	onAnchorRail bool
	anchorIndex  int
	col, row     int // 0-based screen cell of the press
	screen       shownScreen
}

// viewportClick is how a gesture ended: as a plain click or not, and, for a
// click that landed on a modal overlay's rows, where in the overlay.
type viewportClick struct {
	plain       bool
	overlay     bool
	overlayLine int
	overlayCol  int
	// peerCount marks a click on the footer's ⇄ N entry: the run loop opens the
	// same-tree agents panel for it.
	peerCount bool
	// memoryRecall marks a click on the footer's read-only memories entry: the
	// run loop opens the memory recall overlay for it (plan 585).
	memoryRecall bool
	// processes marks a click on the footer's ⚙ N entry: the run loop opens
	// the /processes panel for it (plan 654).
	processes bool
	// panelAction names what a click on the overlay's own clickable region
	// does. Empty when the click landed anywhere else.
	panelAction string
}

// composerRowBase encodes composer-block rows in a sentinel space above any
// possible transcript row. Selection anchors in the transcript are stored in
// absolute transcript-row coordinates (stable across scrolling); composer rows
// are bottom-pinned, so they live in [composerRowBase, ∞). When the composer
// content is taller than the allocated area it can be vertically scrolled
// internally; the scroll offset is stored separately and added on demand.
const composerRowBase = 1 << 20

// autoScrollInterval is how often the drag-past-edge ticker scrolls the
// transcript one row and extends the selection while the mouse is held at an
// edge without moving (so no further drag events arrive).
const autoScrollInterval = 60 * time.Millisecond

const jumpToBottomButtonLabel = " Jump to bottom (ctrl+End) ↓ "

// jumpToBottomButtonText returns the control's text for the given number of
// unseen messages. With none it stays a plain "Jump to bottom" affordance; once
// messages have arrived below the viewport it reports how many, matching the
// Claude Code badge ("1 new message (ctrl+End) ↓").
func jumpToBottomButtonText(newMessages int) string {
	if newMessages < 1 {
		return jumpToBottomButtonLabel
	}
	noun := "messages"
	if newMessages == 1 {
		noun = "message"
	}
	return fmt.Sprintf(" %d new %s (ctrl+End) ↓ ", newMessages, noun)
}

// jumpToBottomButtonLayout returns the visible label and its 0-based screen
// bounds. The control floats over the last transcript row, immediately above
// the composer's spacer, and is centered across the terminal like the Claude
// Code reference interaction. Narrow terminals receive a clipped label so the
// paint never triggers an implicit terminal wrap.
func jumpToBottomButtonLayout(width, bodyHeight, newMessages int) (label string, startCol, endCol, row int) {
	if width < 1 || bodyHeight < 1 {
		return "", 0, 0, -1
	}
	maxButtonWidth := width
	if maxButtonWidth > 2 {
		maxButtonWidth -= 2
	}
	label = runewidth.Truncate(jumpToBottomButtonText(newMessages), maxButtonWidth, "")
	buttonWidth := runewidth.StringWidth(label)
	startCol = (width - buttonWidth) / 2
	return label, startCol, startCol + buttonWidth, bodyHeight - 1
}

// jumpButtonSpanLocked returns where the floating control sits as the
// renderer's current state lays it out — the cells paintViewportLocked draws it
// on — or a span on no row while it is not shown. Caller holds r.mu.
func (r *Renderer) jumpButtonSpanLocked() screenSpan {
	if r.vpFollow || r.vpLastRender.maxScrollOffset() <= 0 {
		return screenSpan{row: -1}
	}
	// The control floats inside the history region, so it is laid out against
	// the width the last paint gave that region — with the drawer open it
	// centres on the left column and never lands on the list.
	width := r.vpRowWidth
	if width < 1 {
		width = termWidthOrDefault()
	}
	if width < 1 {
		width = 80
	}
	label, startCol, endCol, buttonRow := jumpToBottomButtonLayout(width, r.vpBodyHeight, r.vpNewMessages)
	if label == "" || buttonRow < 0 || buttonRow >= r.vpBodyHeight {
		return screenSpan{row: -1}
	}
	return screenSpan{row: buttonRow, startCol: startCol, endCol: endCol}
}

// jumpToBottomLocked restores follow mode and repaints with the newest
// transcript rows visible. Caller holds r.mu.
func (r *Renderer) jumpToBottomLocked() {
	r.vpScrollOffset = r.vpLastRender.maxScrollOffset()
	r.vpFollow = true
	r.vpHoverRow = -1
	r.vpAnchorCursor = -1
	r.vpNewMessages = 0
	r.selectClearLocked()
	r.paintViewportLocked()
}

// ViewportJumpToBottom is the keyboard/public entry point for the same action
// as clicking the floating control.
func (r *Renderer) ViewportJumpToBottom() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.viewportMode {
		return
	}
	r.jumpToBottomLocked()
}

// lineForAbsRow returns the rendered line at the given absolute selection row.
// Transcript rows index the full (un-scrolled) transcript so a selection can
// span rows currently off-screen; composer rows (>= composerRowBase) index the
// bottom-pinned composer block. Out-of-range rows yield "".
func (r *Renderer) lineForAbsRow(row int) string {
	if row >= composerRowBase {
		ci := row - composerRowBase
		lines := r.vpLastComposer.lines
		if r.vpLastComposer.fullLines != nil {
			lines = r.vpLastComposer.fullLines
		}
		if ci >= 0 && ci < len(lines) {
			return lines[ci]
		}
		return ""
	}
	all := r.vpLastRender.allLines
	if row >= 0 && row < len(all) {
		return all[row]
	}
	return ""
}

// ViewportSelectStart presses the left button at a 0-based screen cell,
// resolved against the live state. See viewportPressLocked.
func (r *Renderer) ViewportSelectStart(col, row int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.viewportPressLocked(col, row, time.Time{})
}

// viewportPressLocked starts a gesture at a screen cell of the screen shown at
// `at`: on the jump control it holds the control; otherwise it anchors a
// selection there and records the press, which is what a plain click acts on
// when it is released (viewportReleaseLocked). Caller holds r.mu.
func (r *Renderer) viewportPressLocked(col, row int, at time.Time) {
	if !r.viewportMode {
		return
	}
	r.vpPress = viewportPress{}
	s := r.screenAtLocked(at)
	if row < 0 || row >= s.bodyHeight+len(s.composer.lines) {
		return
	}
	r.stopAutoScrollLocked()
	if s.jumpButton.contains(col, row) {
		r.selectClearLocked()
		r.selectDragging = false
		r.vpPress = viewportPress{armed: true, onJumpButton: true, col: col, row: row, screen: s}
		return
	}
	if r.planDrawerPressLocked(s, col, row) {
		// The drawer's controls and the drawer itself behave like the jump
		// control: the press arms the gesture, so a drag from here cannot
		// become a text selection over the cells the drawer covers.
		r.selectClearLocked()
		r.selectDragging = false
		r.vpPress = viewportPress{armed: true, onPlanDrawer: true, col: col, row: row, screen: s}
		return
	}
	if s.peerCount.contains(col, row) {
		// The footer's ⇄ N is a control like the jump control: the press arms
		// it, so a drag from it cannot select the footer's text.
		r.selectClearLocked()
		r.selectDragging = false
		r.vpPress = viewportPress{armed: true, onPeerCount: true, col: col, row: row, screen: s}
		return
	}
	if s.memories.contains(col, row) {
		// The memories entry is the same kind of control as ⇄ N: the press
		// arms it, so a drag from it cannot select the footer's text.
		r.selectClearLocked()
		r.selectDragging = false
		r.vpPress = viewportPress{armed: true, onMemoryRecall: true, col: col, row: row, screen: s}
		return
	}
	if s.processes.contains(col, row) {
		// The ⚙ N entry is the same kind of control (plan 654).
		r.selectClearLocked()
		r.selectDragging = false
		r.vpPress = viewportPress{armed: true, onProcesses: true, col: col, row: row, screen: s}
		return
	}
	if s.view == r.activeView {
		if idx := s.anchorAt(col, row); idx >= 0 {
			r.selectClearLocked()
			r.selectDragging = false
			r.vpPress = viewportPress{armed: true, onAnchorRail: true, anchorIndex: idx, col: col, row: row, screen: s}
			return
		}
	}
	r.selectDragging = true
	// Every press starts a new selection (a word or a line for a double or
	// triple click), which its release has not copied yet.
	r.selectCopied = ""
	now := at
	if now.IsZero() {
		now = time.Now()
	}
	// Multi-click detection: consecutive presses on the same cell within the
	// threshold advance the click count 1->2->3->1. Position match is exact-cell
	// (matching the prior double-click behavior). Click 2 selects a word, click 3
	// selects the whole line; click 1 starts a fresh char-range selection. The
	// word and the line are read off the screen the sequence's first press
	// landed on, which is what the user was pointing at.
	continuing := !r.lastClickTime.IsZero() &&
		now.Sub(r.lastClickTime) <= doubleClickThreshold &&
		r.lastClickCol == col && r.lastClickRow == row
	r.lastClickTime = now
	r.lastClickCol = col
	r.lastClickRow = row
	if continuing {
		r.clickCount++
		if r.clickCount > 3 {
			r.clickCount = 1
		}
	} else {
		r.clickCount = 1
	}
	if r.clickCount == 1 {
		r.vpClickSeq = s
	}

	switch r.clickCount {
	case 2:
		r.selectWordAtLocked(r.vpClickSeq, col, row)
		return
	case 3:
		r.selectLineAtLocked(r.vpClickSeq, col, row)
		return
	}

	r.vpPress = viewportPress{armed: true, col: col, row: row, screen: s}
	abs := s.absRow(row)
	r.selectStartCol = col
	r.selectStartRow = abs
	r.selectEndCol = col
	r.selectEndRow = abs
	r.selectDidDrag = false
	r.vpHoverRow = -1
	r.paintViewportLocked()
}

// ViewportSelectDrag reports left-button motion to a 0-based screen cell,
// resolved against the live state. See viewportDragLocked.
func (r *Renderer) ViewportSelectDrag(col, row int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.viewportDragLocked(col, row, time.Time{})
}

// viewportDragLocked extends the selection to a cell of the screen shown at
// `at` — the content under the pointer when it got there. Caller holds r.mu.
func (r *Renderer) viewportDragLocked(col, row int, at time.Time) {
	if !r.viewportMode {
		return
	}
	if r.vpPress.onJumpButton {
		// Keep consuming motion until release so a drag that started on the
		// button cannot become a transcript selection/toggle underneath it. The
		// release coordinate decides whether the click still activates.
		return
	}
	if r.vpPress.onPlanDrawer {
		// Same rule for the drawer: a press on it never turns into a selection
		// of the transcript it covers, and a drag inside it is consumed.
		return
	}
	if r.vpPress.onPeerCount {
		// And for the footer's ⇄ N: its gesture is a click, never a selection
		// of the footer's text.
		return
	}
	if r.vpPress.onMemoryRecall {
		// The memories entry is the same: a click, never a selection.
		return
	}
	if r.vpPress.onProcesses {
		// The ⚙ entry is the same: a click, never a selection (plan 654).
		return
	}
	if r.vpPress.onAnchorRail {
		// A rail tick is a click target, never a selection drag over the
		// transcript it sits beside.
		return
	}
	// A drag extends only the END anchor; the START is fixed at the press
	// position (set in viewportPressLocked). Ignore motion that arrives with no
	// active press (selectStartRow<0) - e.g. a stray motion report before the
	// press event, which would otherwise seed a selection from the wrong cell.
	if r.selectStartRow < 0 {
		return
	}
	// A drag is the pointer leaving the cell it pressed. A report naming the
	// press cell itself is no motion, even when streamed rows have scrolled the
	// transcript under it since: the end anchor is an absolute row, so taking
	// that report would read the scroll as a one-row drag and turn the click
	// into a selection.
	if !r.selectDidDrag && r.vpPress.armed && col == r.vpPress.col && row == r.vpPress.row {
		return
	}
	s := r.screenAtLocked(at)
	totalHeight := s.bodyHeight + len(s.composer.lines)
	if row < 0 {
		row = 0
	}
	if row >= totalHeight {
		row = totalHeight - 1
	}

	// Edge-driven auto-scroll: while the drag sits on the top or bottom body
	// row, run a ticker that scrolls the transcript and extends the selection,
	// so the user can select content beyond the current screen without the
	// mouse having to keep moving. Drags inside the body interior or over the
	// composer stop the ticker.
	switch {
	case s.bodyHeight > 0 && row <= 0:
		r.startAutoScrollLocked(-1, col)
	case s.bodyHeight > 0 && row == s.bodyHeight-1:
		r.startAutoScrollLocked(1, col)
	default:
		r.stopAutoScrollLocked()
	}

	r.updateSelectEndLocked(s, col, row)
}

// updateSelectEndLocked moves the selection's end anchor to a screen cell of s
// (converted to absolute row space) and repaints if it changed. Caller holds
// r.mu.
func (r *Renderer) updateSelectEndLocked(s shownScreen, col, row int) {
	abs := s.absRow(row)
	if r.selectEndCol == col && r.selectEndRow == abs {
		return
	}
	r.selectEndCol = col
	r.selectEndRow = abs
	r.selectDidDrag = true
	r.vpHoverRow = -1
	r.paintViewportLocked()
}

// startAutoScrollLocked launches (or retargets) the drag auto-scroll ticker.
// dir is -1 to scroll up, +1 to scroll down. Idempotent for a running
// direction — only the drag column is refreshed. Caller holds r.mu.
func (r *Renderer) startAutoScrollLocked(dir, col int) {
	r.autoScrollCol = col
	if r.autoScrollDir == dir && r.autoScrollStop != nil {
		return
	}
	r.stopAutoScrollLocked()
	r.autoScrollDir = dir
	stop := make(chan struct{})
	r.autoScrollStop = stop
	go r.autoScrollLoop(dir, stop)
}

// stopAutoScrollLocked halts the auto-scroll ticker if running. Caller holds
// r.mu.
func (r *Renderer) stopAutoScrollLocked() {
	if r.autoScrollStop != nil {
		close(r.autoScrollStop)
		r.autoScrollStop = nil
	}
	r.autoScrollDir = 0
}

// autoScrollLoop ticks until superseded/stopped, scrolling one row per tick and
// extending the selection edge. It re-checks ownership under the lock each tick
// so a stale goroutine (after stop/retarget) exits cleanly.
func (r *Renderer) autoScrollLoop(dir int, stop chan struct{}) {
	ticker := time.NewTicker(autoScrollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			r.mu.Lock()
			if r.autoScrollStop != stop || !r.selectDidDrag {
				r.mu.Unlock()
				return
			}
			r.autoScrollStepLocked(dir)
			r.mu.Unlock()
		}
	}
}

// autoScrollStepLocked scrolls the transcript one row in dir and pins the
// selection end to the newly-exposed edge row. Caller holds r.mu.
func (r *Renderer) autoScrollStepLocked(dir int) {
	maxOffset := r.vpLastRender.maxScrollOffset()
	next := r.vpScrollOffset + dir
	if next < 0 {
		next = 0
	}
	if next > maxOffset {
		next = maxOffset
	}
	if next == r.vpScrollOffset {
		// Already at the transcript edge — nothing new to reveal.
		return
	}
	r.vpScrollOffset = next
	r.vpFollow = next >= maxOffset
	if r.vpFollow {
		r.vpNewMessages = 0
	}

	edgeAbs := next
	if dir > 0 {
		edgeAbs = next + r.vpBodyHeight - 1
	}
	if total := r.vpLastRender.totalLines; total > 0 && edgeAbs > total-1 {
		edgeAbs = total - 1
	}
	r.selectEndRow = edgeAbs
	r.selectEndCol = r.autoScrollCol
	r.selectDidDrag = true
	r.vpHoverRow = -1
	r.paintViewportLocked()
}

// ViewportSelectEnd releases the left button at a 0-based screen cell and
// reports whether the gesture was a plain click — a press and release with no
// drag between them. See viewportRelease.
func (r *Renderer) ViewportSelectEnd(col, row int) bool {
	return r.viewportRelease(col, row, time.Time{}).plain
}

// viewportRelease completes a mouse gesture released at a screen cell at `at`.
//
// A press held on the jump control jumps when the release lands on the control
// as it was when pressed. A plain click acts on the cell its press landed on,
// against the screen the press was resolved on: on the transcript it does what
// transcriptClickLocked says — opening an image step's file among them; on the
// composer's text it moves the composer caret, which is requested rather than
// written since the raw input reader owns the buffer; on a modal overlay it
// reports where in the overlay it landed, so the modal can place its own caret
// there. A click whose press was made in a view since left does nothing, and a
// release with no press on record is taken at its own cell on the screen shown
// at `at`. A drag copies the selection, unless it sits in an edit target and
// copy on select is off (see selectionIsEditTargetLocked).
func (r *Renderer) viewportRelease(col, row int, at time.Time) viewportClick {
	if r == nil {
		return viewportClick{}
	}
	r.mu.Lock()
	if !r.viewportMode {
		r.mu.Unlock()
		return viewportClick{}
	}
	press := r.vpPress
	r.vpPress = viewportPress{}
	r.stopAutoScrollLocked()
	r.selectDragging = false
	if press.onJumpButton {
		if press.screen.jumpButton.contains(col, row) {
			r.jumpToBottomLocked()
		}
		r.mu.Unlock()
		return viewportClick{}
	}
	if press.onPlanDrawer {
		// The gesture belonged to the drawer. It is resolved against the screen
		// the press landed on and consumes the click outright: closing the
		// drawer must not also fold the card, move the caret or jump.
		s := press.screen
		if s.view == r.activeView {
			r.planDrawerClickLocked(s, press.col, press.row)
		}
		r.mu.Unlock()
		return viewportClick{}
	}
	if press.onPeerCount {
		// The gesture was the entry's: it consumes the click outright — the
		// caret does not move and no card folds — and the run loop opens the
		// panel when the release landed where the press did.
		r.lastClickTime = time.Time{}
		r.lastClickCol, r.lastClickRow = -1, -1
		r.clickCount = 0
		hit := press.screen.peerCount.contains(col, row)
		r.paintViewportLocked() // the press cleared the selection; show it gone
		r.mu.Unlock()
		return viewportClick{peerCount: hit}
	}
	if press.onMemoryRecall {
		// The gesture was the memories entry's: the caret does not move and
		// no card folds, and the run loop opens the recall overlay when the
		// release landed where the press did.
		r.lastClickTime = time.Time{}
		r.lastClickCol, r.lastClickRow = -1, -1
		r.clickCount = 0
		hit := press.screen.memories.contains(col, row)
		r.paintViewportLocked() // the press cleared the selection; show it gone
		r.mu.Unlock()
		return viewportClick{memoryRecall: hit}
	}
	if press.onProcesses {
		// The gesture was the ⚙ entry's: the run loop opens the /processes
		// panel when the release landed where the press did (plan 654).
		r.lastClickTime = time.Time{}
		r.lastClickCol, r.lastClickRow = -1, -1
		r.clickCount = 0
		hit := press.screen.processes.contains(col, row)
		r.paintViewportLocked() // the press cleared the selection; show it gone
		r.mu.Unlock()
		return viewportClick{processes: hit}
	}
	if press.onAnchorRail {
		// The gesture was a rail tick's: it consumes the click outright — no
		// caret move, no card fold — and jumps when the release landed on the
		// tick the press named.
		r.lastClickTime = time.Time{}
		r.lastClickCol, r.lastClickRow = -1, -1
		r.clickCount = 0
		if press.screen.view == r.activeView && press.screen.anchorAt(col, row) == press.anchorIndex {
			r.jumpToAnchorLocked(press.anchorIndex)
		} else {
			r.paintViewportLocked() // the press cleared the selection; show it gone
		}
		r.mu.Unlock()
		return viewportClick{}
	}
	if !r.selectDidDrag {
		r.selectClearLocked()
		r.vpHoverRow = -1
		click := viewportClick{plain: true}
		s, clickCol, clickRow := r.screenAtLocked(at), col, row
		if press.armed {
			s, clickCol, clickRow = press.screen, press.col, press.row
		}
		if s.view != r.activeView {
			r.mu.Unlock()
			return click
		}
		// The drawer owns the cells it was painted on: its progress token, its
		// close control and the list itself. Every other cell is not its own,
		// so a click there resolves normally below (caret, card, jump). This is
		// the same resolution ViewportClickToggle uses, so the two paths cannot
		// disagree.
		if handled, _ := r.planDrawerClickLocked(s, clickCol, clickRow); handled {
			r.mu.Unlock()
			return click
		}
		caret, placeCaret := s.composerCaret(clickCol, clickRow)
		placeCaret = placeCaret && !r.composerSuppressed
		click.overlayLine, click.overlayCol, click.overlay = s.overlayPosition(clickCol, clickRow)
		if click.overlay {
			// A click on a panel's own clickable region is the panel's: nothing
			// under it moves, and the run loop acts on what it names.
			click.panelAction = s.overlayHitAt(click.overlayLine, click.overlayCol)
			if click.panelAction != "" {
				r.lastClickTime = time.Time{}
				r.lastClickCol, r.lastClickRow = -1, -1
				r.clickCount = 0
				r.selectClearLocked()
				r.paintViewportLocked()
				r.mu.Unlock()
				return click
			}
		}
		_, imagePath, imageLabel := r.transcriptClickLocked(s, clickCol, clickRow)
		r.mu.Unlock()
		if placeCaret {
			// The raw input reader owns the buffer, so the caret is requested
			// rather than written here; it answers with a draft event that
			// repaints the card with the caret on the clicked cell.
			requestComposerCaret(caret)
		}
		openImagePreview(r, imagePath, imageLabel)
		return click
	}
	text := r.extractSelectedTextLocked()
	if r.selectionIsEditTargetLocked() && !r.copyOnSelect {
		// features.copy_on_select off (owner ruling 2026-11-25 makes on the
		// default). Text selected in a field is the target of the edit that
		// follows — Delete, a typed key or a paste replaces it — so, as in a
		// native text field with copy on select off, selecting it leaves the
		// clipboard alone: copying here would put the selection where the
		// user's own copy was, and the paste that follows the Delete would
		// bring the deleted text back.
		text = ""
	}
	// Persist the selection: keep the anchors so the highlight stays after the
	// text is captured - matching a native terminal where a double/triple-click
	// or drag selection remains highlighted until the user clicks elsewhere. The
	// hardware cursor is restored because selectDragging is now false (cursor
	// visibility is decoupled from the highlight in paintViewportLocked). The
	// anchors are cleared by the next single-click press, or by scroll/resize/
	// session-reset/toggle. A previous version cleared here to avoid stranding
	// the caret; that is no longer needed now that cursor-hide keys off
	// selectDragging instead of the selection anchors.
	r.vpHoverRow = -1
	r.selectCopied = text
	if text != "" {
		r.setCopiedNotificationLocked(text)
	}
	r.paintViewportLocked()
	r.mu.Unlock()

	if text != "" {
		r.writeClipboard(text)
	}
	return viewportClick{}
}

// HasSelection reports whether text is selected in the viewport: a drag, or a
// double- or triple-click, left anchors that stay highlighted until a click, a
// scroll or a reset drops them.
func (r *Renderer) HasSelection() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hasSelectionLocked()
}

// hasSelectionLocked is HasSelection for a caller holding r.mu.
func (r *Renderer) hasSelectionLocked() bool {
	return r.viewportMode && r.selectDidDrag && r.selectStartRow >= 0 && r.selectEndRow >= 0
}

// CopySelectionForCtrlC is Ctrl+C with text selected, which copies instead of
// cancelling, as in Claude Code: a selection its release already copied is
// dropped and its copy announced again; any other — one in a field, which the
// release left off the clipboard when copy on select is off — is copied and
// then dropped. It reports whether there was a selection, in which case Ctrl+C
// does nothing else.
func (r *Renderer) CopySelectionForCtrlC() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	if !r.hasSelectionLocked() {
		r.mu.Unlock()
		return false
	}
	copied := r.selectCopied
	text := ""
	if copied == "" {
		text = r.extractSelectedTextLocked()
	}
	r.selectClearLocked()
	r.vpHoverRow = -1
	switch {
	case copied != "":
		r.setCopiedNotificationLocked(copied)
	case text != "":
		r.setCopiedNotificationLocked(text)
	}
	r.paintViewportLocked()
	r.mu.Unlock()

	if text != "" {
		r.writeClipboard(text)
	}
	return true
}

// writeClipboard puts text on the system clipboard, falling back to OSC 52 when
// no clipboard tool is available. It runs in the background: the helper is a
// process, and a key or a mouse release must not wait for it.
func (r *Renderer) writeClipboard(text string) {
	// The seam is read here, on the caller's goroutine, and the goroutine gets
	// the function it chose: reading it inside the goroutine made every test
	// that swaps clipboardWriteText and restores it in a cleanup race a write
	// still in flight (go test -race caught it between signInWaitRenderer's
	// cleanup and this goroutine).
	write := clipboardWriteText
	go func() {
		clipErr := write(context.Background(), text)
		if clipErr != nil {
			r.mu.Lock()
			r.writeClipboardOSC52Locked(text)
			r.mu.Unlock()
		}
	}()
}

// How long the copied notice stands in the footer, by how the copy travels —
// Claude Code's selection-copied timeouts (FJo): 2000ms native, 4000ms OSC 52.
const (
	copiedNoticeNativeTimeout = 2 * time.Second
	copiedNoticeOSC52Timeout  = 4 * time.Second
)

// setCopiedNotificationLocked announces that text went to the clipboard,
// worded and timed by how the copy will travel. Caller holds r.mu.
func (r *Renderer) setCopiedNotificationLocked(text string) {
	if clipboardTextMethod() == "osc52" {
		r.setClipNotification(osc52Notice(text), copiedNoticeOSC52Timeout)
		return
	}
	r.setClipNotification(copiedNotice(text), copiedNoticeNativeTimeout)
}

// graphemeCountUnit counts text as grapheme clusters, the way Claude Code's
// Intl.Segmenter does, with the char/chars unit for the notices.
func graphemeCountUnit(text string) (int, string) {
	n := uniseg.GraphemeClusterCount(text)
	if n == 1 {
		return n, "char"
	}
	return n, "chars"
}

// copiedNotice is the notice for text that went to the native clipboard.
func copiedNotice(text string) string {
	n, unit := graphemeCountUnit(text)
	return fmt.Sprintf("copied %d %s to clipboard", n, unit)
}

// osc52Notice is the notice for text that went out via OSC 52: Claude Code's
// osc52 branch minus its hold-Shift clause, which belongs to a modifier-key
// native-copy mechanism this codebase does not have.
func osc52Notice(text string) string {
	n, unit := graphemeCountUnit(text)
	return fmt.Sprintf("sent %d %s via OSC 52", n, unit)
}

func (r *Renderer) ViewportSelectClear() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.selectClearLocked()
}

func (r *Renderer) selectClearLocked() {
	r.selectDidDrag = false
	r.selectDragging = false
	r.selectCopied = ""
	r.selectStartRow = -1
	r.selectEndRow = -1
	r.selectStartCol = -1
	r.selectEndCol = -1
}

// clearFieldSpaceSelectionLocked drops a selection made inside the bottom block
// — the composer, or a modal overlay's field — without touching a transcript
// selection above it. Both blocks share the anchor space but not their line
// numbering, so an anchor outlives the block it was drawn in unless it is
// dropped whenever that block's content or identity changes.
func (r *Renderer) clearFieldSpaceSelectionLocked() {
	if r.selectStartRow < composerRowBase && r.selectEndRow < composerRowBase {
		return
	}
	r.selectClearLocked()
}

// composerSelectionRunesLocked resolves the composer text selection into the
// rune range of the buffer the raw input reader owns. ok is false for a
// transcript selection, for an overlay, and while the composer is hidden.
//
// Selection anchors are in the block's full (un-scrolled) row space: absRow
// adds the composer's scrollOffset, and composerTextArea.rows is indexed in that
// same space (see its doc comment and the painter's `unifiedRow`), so the row an
// anchor names is `abs - composerRowBase` — the scroll offset must NOT be
// subtracted again, or a tall scrolled composer deletes a span shifted by it.
func (r *Renderer) composerSelectionRunesLocked() (start, end int, ok bool) {
	if r.overlayActive || r.composerSuppressed || !r.selectDidDrag {
		return 0, 0, false
	}
	if r.selectStartRow < composerRowBase && r.selectEndRow < composerRowBase {
		return 0, 0, false
	}
	blockRow := func(abs int) int { return abs - composerRowBase }
	return r.vpLastComposer.text.selectionRunes(
		blockRow(r.selectStartRow), r.selectStartCol,
		blockRow(r.selectEndRow), r.selectEndCol,
	)
}

// selectionIsEditTargetLocked reports whether the selection covers text an edit
// key would take: part of the composer's draft, or of the field of the modal
// that owns the overlay. Caller holds r.mu.
func (r *Renderer) selectionIsEditTargetLocked() bool {
	if r.overlayActive {
		if r.overlayFieldTakes == nil {
			return false
		}
		startLine, startCol, endLine, endCol, ok := r.overlaySelectionLocked()
		return ok && r.overlayFieldTakes(startLine, startCol, endLine, endCol)
	}
	_, _, ok := r.composerSelectionRunesLocked()
	return ok
}

// SwapOverlayFieldProbe installs takes as the open modal's field probe and
// returns the one it replaces, which the modal puts back when it closes:
// modals nest. takes reports whether an edit key would take part of a selection
// over the overlay cells OverlaySelection reports. It is called with r.mu held,
// so it may read only the modal's own state, never the renderer's.
func (r *Renderer) SwapOverlayFieldProbe(takes func(startLine, startCol, endLine, endCol int) bool) func(startLine, startCol, endLine, endCol int) bool {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	previous := r.overlayFieldTakes
	r.overlayFieldTakes = takes
	return previous
}

// publishComposerSelectionLocked hands the composer's current selection to the
// raw input reader, and takes it back when there is none. A range the reader
// already consumed is not re-published: only a change of range is news, which
// is what makes a second Delete delete one rune instead of the same span again.
func (r *Renderer) publishComposerSelectionLocked() {
	start, end, ok := r.composerSelectionRunesLocked()
	if !ok {
		start, end = -1, -1
	}
	if start == r.publishedComposerSelection[0] && end == r.publishedComposerSelection[1] {
		return
	}
	r.publishedComposerSelection = [2]int{start, end}
	if !ok {
		composerSelectionRange.Store(nil)
		return
	}
	composerSelectionRange.Store(&[2]int{start, end})
}

// runeIndexAtVisualCol returns the index in runes of the rune whose display
// cells contain visual column col. A wide rune (CJK/emoji) occupying cells
// [c, c+1] maps both c and c+1 to itself; zero-width runes are skipped so a
// click lands on the base rune they modify. Returns len(runes) when col is
// past the last cell. This mirrors the runewidth-based wrap math in
// renderer.go so mouse columns map to the rune the terminal actually shows.
func runeIndexAtVisualCol(runes []rune, col int) int {
	if col < 0 {
		return 0
	}
	visualCol := 0
	for i, r := range runes {
		w := lipgloss.Width(string(r))
		if w > 0 {
			if col < visualCol+w {
				return i
			}
			visualCol += w
		}
	}
	return len(runes)
}

// runeIndexPastVisualCol is the end half of runeIndexAtVisualCol: a selection's
// end anchor names a cell boundary, and a boundary that falls inside a wide
// rune still selects that rune whole — the rule applySelectionHighlight and
// extractColumnRange already use (a rune is selected when its cells overlap
// [startCol, endCol)). So the offset just past the rune covering cell col-1 is
// where a cell-exclusive end anchor ends.
func runeIndexPastVisualCol(runes []rune, col int) int {
	if col <= 0 {
		return 0
	}
	idx := runeIndexAtVisualCol(runes, col-1)
	if idx >= len(runes) {
		return len(runes)
	}
	idx++ // past the base rune the cell belongs to…
	for idx < len(runes) && lipgloss.Width(string(runes[idx])) == 0 {
		idx++ // …and its trailing zero-width marks, which share its cells
	}
	return idx
}

// visualColAtRuneIndex returns the display column at the start of runes[idx],
// i.e. the summed cell width of runes[0:idx]. Used to convert rune-index word
// boundaries back into the visual-column space selection anchors are stored in.
func visualColAtRuneIndex(runes []rune, idx int) int {
	if idx < 0 {
		return 0
	}
	if idx > len(runes) {
		idx = len(runes)
	}
	visualCol := 0
	for i := 0; i < idx; i++ {
		visualCol += lipgloss.Width(string(runes[i]))
	}
	return visualCol
}

// Click-to-caret: resolving a mouse click on a rendered row back to a caret
// position inside the text field that row displays.
//
// Every editable surface in the TUI paints its text through a row of fixed
// decoration (a prompt marker, an indent, a label, an option number) followed
// by the buffer's own runes. Placing the caret where the user clicked is
// therefore always the same three steps: find the row, subtract the decoration
// that precedes the text on it, and translate the remaining display columns
// into a rune offset. The helpers below are that arithmetic, shared by the
// composer and by every modal overlay so the gesture behaves identically
// wherever the user clicks.

// caretIndexForClick maps a click at 0-based display column col on a row that
// renders prefixWidth columns of decoration followed by text to the rune offset
// in text where an insertion should happen. A click on the decoration lands at
// the start of the text; a click past the last cell lands at its end; a click on
// either cell of a wide rune lands before that rune.
func caretIndexForClick(text []rune, prefixWidth, col int) int {
	if col <= prefixWidth {
		return 0
	}
	return runeIndexAtVisualCol(text, col-prefixWidth)
}

// selectionEndIndexForClick is caretIndexForClick's end-anchor counterpart: a
// selection's end column is a cell boundary, so it resolves past the rune its
// last cell belongs to rather than to that rune's start.
func selectionEndIndexForClick(text []rune, prefixWidth, col int) int {
	if col <= prefixWidth {
		return 0
	}
	return runeIndexPastVisualCol(text, col-prefixWidth)
}

// plainWrapRowStarts returns, for each visual row that wrapping a plain
// (escape-free) line produced, the rune offset in that line where the row's
// content starts. Word wrapping consumes the whitespace it breaks at, so the
// offsets cannot be recovered by summing row lengths: the walk below skips
// exactly the runes the wrapper dropped by advancing until the source text
// matches the row that was emitted.
func plainWrapRowStarts(line string, rows []string) []int {
	source := []rune(line)
	starts := make([]int, len(rows))
	pos := 0
	for i, row := range rows {
		content := []rune(row)
		for pos < len(source) && !runesHavePrefixAt(source, pos, content) {
			pos++
		}
		starts[i] = pos
		pos += len(content)
	}
	return starts
}

// runesHavePrefixAt reports whether source, read from pos, begins with prefix.
func runesHavePrefixAt(source []rune, pos int, prefix []rune) bool {
	if pos+len(prefix) > len(source) {
		return false
	}
	for i, r := range prefix {
		if source[pos+i] != r {
			return false
		}
	}
	return true
}

// selectWordAtLocked selects the word at a screen cell of s, used for a
// double-click: s is the screen the click sequence began on, so the word is the
// one the user pointed at even if the transcript moved before the second press.
// Caller holds r.mu.
func (r *Renderer) selectWordAtLocked(s shownScreen, col, row int) {
	plain := stripAnsi(s.lineAt(row))
	runes := []rune(plain)
	if len(runes) == 0 {
		return
	}

	// Map the clicked visual column to a rune index. Wide runes occupy two
	// cells, so a click on either cell selects that rune; without this the
	// mouse column was used directly as a rune index and drifted on CJK text.
	clickIdx := runeIndexAtVisualCol(runes, col)
	if clickIdx >= len(runes) {
		clickIdx = len(runes) - 1
	}
	if clickIdx < 0 {
		clickIdx = 0
	}

	startIdx := clickIdx
	endIdx := clickIdx
	isWordChar := func(r rune) bool {
		return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
	}
	clickRune := runes[clickIdx]
	clickIsWord := isWordChar(clickRune)

	if clickIsWord {
		for startIdx > 0 && isWordChar(runes[startIdx-1]) {
			startIdx--
		}
		for endIdx < len(runes)-1 && isWordChar(runes[endIdx+1]) {
			endIdx++
		}
		endIdx++
	} else {
		for startIdx > 0 && !isWordChar(runes[startIdx-1]) && !unicode.IsSpace(runes[startIdx-1]) {
			startIdx--
		}
		for endIdx < len(runes)-1 && !isWordChar(runes[endIdx+1]) && !unicode.IsSpace(runes[endIdx+1]) {
			endIdx++
		}
		endIdx++
	}

	abs := s.absRow(row)
	r.selectStartRow = abs
	// Store visual columns (not rune indices) so extractColumnRange and
	// applySelectionHighlight - which operate in screen-cell space - extract
	// and highlight exactly the clicked word even when it contains wide runes.
	r.selectStartCol = visualColAtRuneIndex(runes, startIdx)
	r.selectEndRow = abs
	r.selectEndCol = visualColAtRuneIndex(runes, endIdx)
	r.selectDidDrag = true
	r.vpHoverRow = -1
	r.paintViewportLocked()
}

// selectLineAtLocked selects the entire visual row at (col, row) of s — the
// screen the click sequence began on — used for a triple-click. It covers the whole rendered line content: startCol=0 and
// endCol=full visual width, which both extractColumnRange and
// applySelectionHighlight honor as "through the end of the line". Like
// selectWordAtLocked it sets selectDidDrag so the subsequent release copies the
// line and persists the highlight. The transcript stores wrapped visual rows
// separately, so this selects a single visual row (not the wrapped logical
// line).
func (r *Renderer) selectLineAtLocked(s shownScreen, col, row int) {
	_ = col
	line := s.lineAt(row)
	// endCol is the visual width of the line content so the selection is an
	// explicit [0, width) range that captures every rune (wide runes counted at
	// their real cell width). An empty line yields width 0 -> zero-length
	// anchor, which still copies "" and releases cleanly.
	endCol := visualColAtRuneIndex([]rune(stripAnsi(line)), len([]rune(stripAnsi(line))))
	abs := s.absRow(row)
	r.selectStartRow = abs
	r.selectStartCol = 0
	r.selectEndRow = abs
	r.selectEndCol = endCol
	r.selectDidDrag = true
	r.vpHoverRow = -1
	r.paintViewportLocked()
}

func (r *Renderer) extractSelectedTextLocked() string {
	startRow, endRow := sortRows(r.selectStartRow, r.selectEndRow)
	if startRow < 0 {
		return ""
	}
	selStartCol := r.selectStartCol
	selEndCol := r.selectEndCol
	if r.selectStartRow > r.selectEndRow {
		selStartCol, selEndCol = selEndCol, selStartCol
	}

	var parts []string
	for row := startRow; row <= endRow; row++ {
		line := r.lineForAbsRow(row)
		plain := stripAnsi(line)
		startCol := 0
		if row == startRow {
			startCol = selStartCol
		}
		endCol := -1
		if row == endRow {
			endCol = selEndCol
		}
		if startRow == endRow {
			startCol = selStartCol
			endCol = selEndCol
			if startCol > endCol {
				startCol, endCol = endCol, startCol
			}
		}
		extracted := extractColumnRange(plain, startCol, endCol)
		parts = append(parts, strings.TrimRight(extracted, " \t"))
	}
	return strings.Join(parts, "\n")
}

func (r *Renderer) writeClipboardOSC52Locked(text string) {
	encoded := base64.StdEncoding.EncodeToString([]byte(text))
	// Terminate with ST (ESC \) rather than BEL so Terminal.app does not ring
	// the terminal bell when using OSC 52 as a clipboard fallback.
	fmt.Fprintf(r.out, "\x1b]52;c;%s\x1b\\", encoded)
}

func (r *Renderer) setClipNotification(text string, d time.Duration) {
	r.clipNotification = text
	if r.clipNotifyTimer != nil {
		r.clipNotifyTimer.Stop()
	}
	r.clipNotifyTimer = time.AfterFunc(d, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.clipNotification = ""
		r.paintViewportLocked()
	})
}

// ctrlCExitHintText replaces the footer's left side while a Ctrl+C that had
// nothing to interrupt or clear waits for the second press, which exits.
const ctrlCExitHintText = "Press Ctrl-C again to exit"

// ShowCtrlCExitHint shows ctrlCExitHintText in the footer for d, the time a
// second Ctrl+C has to exit, and takes it down when d is up.
func (r *Renderer) ShowCtrlCExitHint(d time.Duration) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ctrlCExitHint = true
	if r.ctrlCExitTimer != nil {
		r.ctrlCExitTimer.Stop()
	}
	r.ctrlCExitTimer = time.AfterFunc(d, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.ctrlCExitHint = false
		r.paintViewportLocked()
	})
	r.paintViewportLocked()
}

// clipboardImageHintText is the composer hint shown while the clipboard holds
// an image.
const clipboardImageHintText = "Image in clipboard ctrl+v to paste"

// composerHintTimeout is how long a composer hint stays up once shown,
// matching Claude Code's clipboard-image-hint (8s). A var, not a const, so
// tests can shorten it.
var composerHintTimeout = 8 * time.Second

// SetClipboardImageAvailable shows or hides the paste hint. true shows it and
// auto-expires it after composerHintTimeout even if the clipboard still holds
// the image; a repeated true while it is already up keeps the original expiry.
// false hides it at once. When to show at all — debounce, rate limit — is the
// clipboardImageWatcher's call, not the renderer's.
func (r *Renderer) SetClipboardImageAvailable(on bool) {
	if on {
		r.ShowComposerHint(clipboardImageHintText, "", composerHintTimeout)
		return
	}
	r.HideComposerHint(clipboardImageHintText)
}

// ShowComposerHint puts text on the rows above the composer for d. narrow, when
// non-empty, is what the hint becomes once text no longer fits one row: a
// message's head names the thing the user just clicked and can go, while its
// tail carries the reason.
//
// The hint carries one message at a time: a different text replaces it and
// restarts the clock, while the text already there keeps the expiry it was
// given — a caller that keeps saying the same thing (the clipboard watcher's
// poll, a user clicking the same dead row) must not pin the hint up.
//
// This is the surface's answer to "something the user just did could not
// happen, and it costs nothing to try again": it replaces no content, expires
// on its own, and never enters the transcript.
func (r *Renderer) ShowComposerHint(text, narrow string, d time.Duration) {
	if r == nil || strings.TrimSpace(text) == "" {
		return
	}
	text, narrow = oneLineHint(text), oneLineHint(narrow)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.composerHint == text && r.composerHintTimer != nil {
		return
	}
	if r.composerHintTimer != nil {
		r.composerHintTimer.Stop()
	}
	r.composerHintGen++
	gen := r.composerHintGen
	r.composerHint, r.composerHintNarrow = text, narrow
	r.composerHintTimer = time.AfterFunc(d, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		// A timer that had already fired when the next hint replaced it must
		// not take that newer hint down: the generation says whose expiry
		// this still is.
		if r.composerHintGen != gen {
			return
		}
		r.composerHint, r.composerHintNarrow, r.composerHintTimer = "", "", nil
		if r.viewportMode {
			r.paintViewportLocked()
		}
	})
	if r.viewportMode {
		r.paintViewportLocked()
	}
}

// HideComposerHint takes the hint down when it still says text — the hint its
// own caller put up. Another caller's hint is left alone.
func (r *Renderer) HideComposerHint(text string) {
	if r == nil {
		return
	}
	text = oneLineHint(text)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.composerHint == "" || r.composerHint != text {
		return
	}
	if r.composerHintTimer != nil {
		r.composerHintTimer.Stop()
		r.composerHintTimer = nil
	}
	r.composerHintGen++
	r.composerHint, r.composerHintNarrow = "", ""
	if r.viewportMode {
		r.paintViewportLocked()
	}
}

// oneLineHint is a hint as the rows can paint it: printable text with its
// whitespace runs folded to single spaces. A newline or an escape from a
// launcher's stderr would otherwise break the painted rows or write into the
// terminal; folding and stripping are the two rules the composer status row
// already follows.
func oneLineHint(s string) string {
	return strings.Join(strings.Fields(sanitizeTerminalInputText(s)), " ")
}

// composerHintRows paints the hint: no rows when there is none, otherwise the
// text (or its narrow form once it no longer fits one row) wrapped to the
// terminal width and right-aligned as one block — every row starts at the
// column the WIDEST row leaves, so the widest row ends exactly at the right
// edge and a row wider than the terminal is what this alignment exists to
// prevent (a wide rune on a one-cell-wide terminal is wrapCardLine's own
// pre-existing edge, not this row's). Nothing is ever cut: a message too long
// to fit one screen simply takes the rows it takes (owner, 2026-11-14).
// Caller holds r.mu.
func (r *Renderer) composerHintRows(termWidth int) []string {
	if r.composerHint == "" || termWidth < 1 {
		return nil
	}
	hint := r.composerHint
	if runewidth.StringWidth(hint) > termWidth && r.composerHintNarrow != "" {
		hint = r.composerHintNarrow
	}
	rows := wrapCardLine(hint, termWidth)
	widest := 0
	for _, row := range rows {
		if w := runewidth.StringWidth(row); w > widest {
			widest = w
		}
	}
	pad := termWidth - widest
	if pad < 0 {
		pad = 0
	}
	indent := strings.Repeat(" ", pad)
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = indent + sharedBlockFooterStyle + row + sharedBlockReset
	}
	return out
}

func (r *Renderer) clipNotificationText() string {
	return r.clipNotification
}

func sortRows(a, b int) (int, int) {
	if a < b {
		return a, b
	}
	return b, a
}

// Tracker accumulates per-session counters during a chat session. Producer-side
// handlers call Observe* methods on event arrival; the transient Working line
// reads SnapshotSession directly on each repaint.
//
// Concurrency: sync.RWMutex. SnapshotSession takes RLock; writers take Lock.
type Tracker struct {
	mu             sync.RWMutex
	agents         int                 // Phase 3b: incremented by ObserveAgent (locked by 2C); de-duped via agentIDs.
	agentIDs       map[string]struct{} // Phase 3b: subagent identifiers seen; dedup so re-spawn of same id doesn't double-count.
	tools          int
	toolStepIDs    map[string]struct{}
	inputTokens    int
	outputTokens   int
	runUsage       map[string]Counters
	planDone       int
	planTotal      int
	goalRound      int
	goalEvaluating bool
	activeRunID    string
	runAgentIDs    map[string]map[string]struct{} // per-run agent dedup

	// Subagent token usage lives in dedicated accumulators, separate from the
	// primary runUsage map. The primary run's authoritative Summary.Usage
	// (applied by ObserveRunEndForRun) covers only the parent agent's own LLM
	// calls, and that call *reconciles* runUsage[runID] down to the final —
	// which would wipe any subagent tokens folded into the same entry. Keeping
	// them apart lets the working/worked line and footer show parent+subagent
	// combined while the parent reconciliation stays correct. Session-lifetime
	// (not freed by EndRun) so the post-run "Worked for" line still includes
	// them; per-run map drives the live "Working" line.
	subagentIn     int
	subagentOut    int
	runSubagentIn  map[string]int
	runSubagentOut map[string]int

	// agentRuns is the same tally kept per subagent. Everything above is
	// folded into run- and session-wide totals the moment it arrives, so a
	// subagent's own view had nothing of its own to report and showed the
	// conversation's figures instead. Session-lifetime, like the views these
	// feed: a subagent's view outlives both its roster row and the run it was
	// dispatched from, and its closing "Worked for" line is read from here.
	agentRuns map[string]*agentRun

	// retries holds each agent's pending network retry — "" is the
	// conversation's own, any other key a subagent's roster key — read by the
	// Working line's retry status. Written by TransportRetryMsg alone.
	retries map[string]TransportRetryStatus
}

// agentRun is one subagent's own account of itself: the window its current
// execution ran in and what it spent inside that window. executionID is the
// run that window belongs to — the clock belongs to one execution, not to
// the agent's identity, so a continued subagent starts a fresh window and
// its Worked for line counts only the execution that just ended.
type agentRun struct {
	counters    Counters
	executionID string
	startedAt   time.Time
	endedAt     time.Time
	// paused is set while the user has the execution waiting for them.
	paused bool
}

// AgentRunSnapshot is one subagent's own working figures: how long it has been
// running — frozen at its finish — and what it has spent.
type AgentRunSnapshot struct {
	Counters Counters
	Elapsed  time.Duration
	Ended    bool
	// EndedAt is the moment the run's clock stopped — zero while it runs.
	// Any face that paints a finished run's completion time from now (a
	// replay draws runs that ended long before) reads it from here.
	EndedAt time.Time
	// Paused is an execution the user interrupted from its view that waits
	// for their next message: it is not working, so its view shows no
	// Working line.
	Paused bool
}

// NewTracker constructs a Tracker.
func NewTracker() *Tracker {
	return &Tracker{
		agentIDs:       make(map[string]struct{}),
		toolStepIDs:    make(map[string]struct{}),
		runUsage:       make(map[string]Counters),
		runAgentIDs:    make(map[string]map[string]struct{}),
		runSubagentIn:  make(map[string]int),
		runSubagentOut: make(map[string]int),
		agentRuns:      make(map[string]*agentRun),
		retries:        make(map[string]TransportRetryStatus),
	}
}

// Reset clears the current session-scoped transient counters so a new / switched
// session starts with a clean working line and no inherited tool/token totals.
func (t *Tracker) Reset() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.agents = 0
	t.agentIDs = make(map[string]struct{})
	t.tools = 0
	t.toolStepIDs = make(map[string]struct{})
	t.inputTokens = 0
	t.outputTokens = 0
	t.runUsage = make(map[string]Counters)
	t.planDone = 0
	t.planTotal = 0
	t.goalRound = 0
	t.goalEvaluating = false
	t.activeRunID = ""
	t.runAgentIDs = make(map[string]map[string]struct{})
	t.subagentIn = 0
	t.subagentOut = 0
	t.runSubagentIn = make(map[string]int)
	t.runSubagentOut = make(map[string]int)
	t.agentRuns = make(map[string]*agentRun)
	t.retries = make(map[string]TransportRetryStatus)
	t.mu.Unlock()
}

// StartRun marks the given runID as the currently active run for per-run
// counter tracking. Call with "" to clear the active run.
func (t *Tracker) StartRun(runID string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.activeRunID = strings.TrimSpace(runID)
	// A new run does not inherit the previous run's retry: whatever the last
	// turn died on, this turn starts clean.
	delete(t.retries, "")
	t.mu.Unlock()
}

// EndRun releases the per-run dedup scratch maps for runID. The accumulated
// counts already live in runUsage[runID] (read by SnapshotRun for the "Worked
// for" line), so only the dedup sets — which are useless once the run is over —
// are freed. This bounds memory across long multi-turn sessions.
func (t *Tracker) EndRun(runID string) {
	if t == nil {
		return
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	t.mu.Lock()
	delete(t.runAgentIDs, runID)
	delete(t.runSubagentIn, runID)
	delete(t.runSubagentOut, runID)
	// No check runs while no run does. The goal's round is not the run's: a
	// run parked on an approval resumes in the same round, and a goal is only
	// over when its completion says so (ObserveGoalRound(0)), which every way
	// a goal ends reports.
	t.goalEvaluating = false
	t.mu.Unlock()
}

// ObserveToolStep records one logical tool call. started/completed/approval
// notifications for the same tool carry the same StepID, so a non-empty StepID
// is counted once. agentID is the subagent that made the call, empty for the
// conversation's own: a subagent's calls count towards both the run the user is
// waiting on and that subagent's own tally.
func (t *Tracker) ObserveToolStep(agentID, stepID, toolName, filePath string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	stepID = strings.TrimSpace(stepID)
	newTool := false
	if stepID == "" {
		t.tools++
		newTool = true
	} else if _, seen := t.toolStepIDs[stepID]; !seen {
		t.toolStepIDs[stepID] = struct{}{}
		t.tools++
		newTool = true
	}
	if runID := t.activeRunID; runID != "" && newTool {
		rc := t.runUsage[runID]
		rc.Tools++
		t.runUsage[runID] = rc
	}
	if agentID = strings.TrimSpace(agentID); agentID != "" && newTool {
		t.agentRunLocked(agentID).counters.Tools++
	}
	t.mu.Unlock()
}

// ObserveAgent increments the session subagent counter the first time agentID
// is observed. Re-delivery of the same execution (a re-observed spawn event)
// is a no-op so the session "agents touched" total reflects unique subagent
// identities and a running clock is not reset by a duplicate. A different
// executionID — a continue, a user-sent message in its view — opens a new
// window: the clock restarts and any earlier end is forgotten, while the
// checklist counters carry over, because the agent's list spans its
// executions. Empty agentID is a no-op. Safe for concurrent use. Phase 3b
// (locked by 2C).
//
// at is when this execution started, which is what its view's working and
// worked lines count from.
func (t *Tracker) ObserveAgent(agentID, executionID string, at time.Time) {
	if t == nil {
		return
	}
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return
	}
	executionID = strings.TrimSpace(executionID)
	if at.IsZero() {
		at = time.Now()
	}
	t.mu.Lock()
	run := t.agentRunLocked(agentID)
	if run.executionID != executionID {
		run.executionID = executionID
		run.startedAt = at
		run.endedAt = time.Time{}
		run.paused = false
	} else if run.startedAt.IsZero() {
		run.startedAt = at
	}
	// A new execution does not inherit the previous one's retry.
	delete(t.retries, agentID)
	if _, seen := t.agentIDs[agentID]; !seen {
		t.agentIDs[agentID] = struct{}{}
		t.agents++
	}
	if runID := t.activeRunID; runID != "" {
		if t.runAgentIDs[runID] == nil {
			t.runAgentIDs[runID] = make(map[string]struct{})
		}
		if _, seen := t.runAgentIDs[runID][agentID]; !seen {
			t.runAgentIDs[runID][agentID] = struct{}{}
			rc := t.runUsage[runID]
			rc.Agents++
			t.runUsage[runID] = rc
		}
	}
	t.mu.Unlock()
}

// ObserveAgentEnded freezes a subagent's clock at the moment its run reached a
// terminal state, so its view stops counting and its closing "Worked for" line
// reports the run rather than the time since it was read.
func (t *Tracker) ObserveAgentEnded(agentID string, at time.Time) {
	if t == nil {
		return
	}
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return
	}
	if at.IsZero() {
		at = time.Now()
	}
	t.mu.Lock()
	run := t.agentRunLocked(agentID)
	run.endedAt = at
	run.paused = false
	t.mu.Unlock()
}

// ObserveAgentPaused records that the user's interrupt holds a subagent's
// execution waiting for them (paused), or that a message has resumed it.
func (t *Tracker) ObserveAgentPaused(agentID string, paused bool) {
	if t == nil {
		return
	}
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return
	}
	t.mu.Lock()
	t.agentRunLocked(agentID).paused = paused
	t.mu.Unlock()
}

// ObserveAgentPlanProgress records a subagent's own checklist progress, which
// its view reports the way the composer reports the conversation's.
func (t *Tracker) ObserveAgentPlanProgress(agentID string, done, total int) {
	if t == nil {
		return
	}
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return
	}
	t.mu.Lock()
	run := t.agentRunLocked(agentID)
	run.counters.PlanDone = done
	run.counters.PlanTotal = total
	t.mu.Unlock()
}

// agentRunLocked returns the tally for one subagent, creating it on first
// sight. Caller holds t.mu for writing.
func (t *Tracker) agentRunLocked(agentID string) *agentRun {
	if t.agentRuns == nil {
		t.agentRuns = make(map[string]*agentRun)
	}
	run := t.agentRuns[agentID]
	if run == nil {
		run = &agentRun{}
		t.agentRuns[agentID] = run
	}
	return run
}

// SnapshotAgentRun returns one subagent's own figures. ok is false for an agent
// whose start was never observed — there is nothing to report about it, and a
// caller must say nothing rather than borrow the conversation's numbers.
func (t *Tracker) SnapshotAgentRun(agentID string) (AgentRunSnapshot, bool) {
	if t == nil {
		return AgentRunSnapshot{}, false
	}
	agentID = strings.TrimSpace(agentID)
	t.mu.RLock()
	defer t.mu.RUnlock()
	run := t.agentRuns[agentID]
	if run == nil || run.startedAt.IsZero() {
		return AgentRunSnapshot{}, false
	}
	until, ended := run.endedAt, !run.endedAt.IsZero()
	if !ended {
		until = time.Now()
	}
	c := run.counters
	c.Retry = t.retries[agentID]
	return AgentRunSnapshot{Counters: c, Elapsed: until.Sub(run.startedAt), Ended: ended, EndedAt: run.endedAt, Paused: run.paused && !ended}, true
}

// HasActiveAgentRun reports whether any subagent execution is still running —
// started, not ended, and not paused waiting for the user. It is the question
// the subagents' own Working line asks of the whole set: whether it should be
// live at all, judged the way SnapshotAgentRun judges a single agent, so the
// line exists exactly while some view has something to say. Safe for concurrent
// use.
func (t *Tracker) HasActiveAgentRun() bool {
	if t == nil {
		return false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	for _, run := range t.agentRuns {
		if run == nil || run.startedAt.IsZero() || !run.endedAt.IsZero() || run.paused {
			continue
		}
		return true
	}
	return false
}

// ObserveRunEnd folds provider-reported token usage into the session.
// inputTokens and outputTokens are taken from the run's Usage summary.
// Negative values are clamped to 0. Safe for concurrent use.
func (t *Tracker) ObserveRunEnd(inputTokens, outputTokens int) {
	t.ObserveRunEndForRun("", inputTokens, outputTokens)
}

// ObserveRunEndForRun folds provider-reported token usage into the session,
// de-duping against any earlier runtime deltas already attributed to the same
// run. Empty runID keeps the legacy additive behavior.
func (t *Tracker) ObserveRunEndForRun(runID string, inputTokens, outputTokens int) {
	if t == nil {
		return
	}
	if inputTokens < 0 {
		inputTokens = 0
	}
	if outputTokens < 0 {
		outputTokens = 0
	}
	t.mu.Lock()
	runID = strings.TrimSpace(runID)
	if runID == "" {
		t.inputTokens += inputTokens
		t.outputTokens += outputTokens
		t.mu.Unlock()
		return
	}
	prev := t.runUsage[runID]
	// Fold the authoritative final into the session total. The session total
	// (composer footer, shown beside "N%") is the cross-turn
	// cumulative and only ever grows by the positive part of
	// (final - streamed-so-far). Clamping the negative keeps the footer
	// monotonic across turns: a streaming overshoot that exceeds the final is
	// left in place instead of subtracting prior turns' totals away and
	// collapsing the footer onto the current run's final. The streamed
	// deltas and the final are the same measurement now — both include every
	// retried attempt — so the clamp is a tiebreaker for rounding, not a
	// reconciliation of two different accountings.
	deltaIn := inputTokens - prev.InputTokens
	deltaOut := outputTokens - prev.OutputTokens
	if deltaIn < 0 {
		deltaIn = 0
	}
	if deltaOut < 0 {
		deltaOut = 0
	}
	t.inputTokens += deltaIn
	t.outputTokens += deltaOut
	// The per-run in/out counters are NOT modified here. They are driven
	// entirely by ObserveUsageDelta streaming accumulation - the same value
	// the "Working" line shows during the turn. The final passed in here and
	// the streamed deltas now count the same attempts (a failed attempt's
	// usage reaches both its OnUsage delta and the UsageAccumulator that
	// feeds Summary.Usage), so keeping the streamed value verbatim is now a
	// display choice — the "Worked for" line reuses the exact "Working"
	// total the user already saw — not a divergence patch.
	t.runUsage[runID] = prev
	t.mu.Unlock()
}

// ObserveUsageDelta increments transient provider usage for an active run.
// Repeated deltas for the same run are accumulated and later de-duped against
// ObserveRunEndForRun when the final total arrives.
func (t *Tracker) ObserveUsageDelta(runID string, inputTokens, outputTokens int) {
	if t == nil {
		return
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		t.ObserveRunEnd(inputTokens, outputTokens)
		return
	}
	if inputTokens < 0 {
		inputTokens = 0
	}
	if outputTokens < 0 {
		outputTokens = 0
	}
	t.mu.Lock()
	t.inputTokens += inputTokens
	t.outputTokens += outputTokens
	prev := t.runUsage[runID]
	prev.InputTokens += inputTokens
	prev.OutputTokens += outputTokens
	t.runUsage[runID] = prev
	t.mu.Unlock()
}

// ObserveSubagentUsage folds a subagent's provider usage into dedicated
// accumulators that are added on top of the parent run's tokens in every
// snapshot, and into that subagent's own tally, which is what its view reports.
// runID is the parent run the subagent belongs to (its activeRunID at spawn
// time); an empty runID contributes to the session total only. Unlike
// ObserveUsageDelta these are never reconciled away by ObserveRunEndForRun,
// because the parent's Summary.Usage does not account for subagent LLM calls.
func (t *Tracker) ObserveSubagentUsage(runID, agentID string, inputTokens, outputTokens int) {
	if t == nil {
		return
	}
	if inputTokens < 0 {
		inputTokens = 0
	}
	if outputTokens < 0 {
		outputTokens = 0
	}
	if inputTokens == 0 && outputTokens == 0 {
		return
	}
	t.mu.Lock()
	t.subagentIn += inputTokens
	t.subagentOut += outputTokens
	if runID = strings.TrimSpace(runID); runID != "" {
		t.runSubagentIn[runID] += inputTokens
		t.runSubagentOut[runID] += outputTokens
	}
	if agentID = strings.TrimSpace(agentID); agentID != "" {
		run := t.agentRunLocked(agentID)
		run.counters.InputTokens += inputTokens
		run.counters.OutputTokens += outputTokens
	}
	t.mu.Unlock()
}

// SnapshotRun returns per-run counters for the given run, with plan fields
// from the session (plan progress is current-run scoped by nature).
func (t *Tracker) SnapshotRun(runID string) Counters {
	if t == nil {
		return Counters{}
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	runID = strings.TrimSpace(runID)
	c := t.runUsage[runID]
	c.InputTokens += t.runSubagentIn[runID]
	c.OutputTokens += t.runSubagentOut[runID]
	c.PlanDone = t.planDone
	c.PlanTotal = t.planTotal
	return c
}

// SnapshotActiveRun returns per-run counters for the currently active run.
// Used by the "Working for" transient status line.
func (t *Tracker) SnapshotActiveRun() Counters {
	if t == nil {
		return Counters{}
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	c := t.runUsage[t.activeRunID]
	c.InputTokens += t.runSubagentIn[t.activeRunID]
	c.OutputTokens += t.runSubagentOut[t.activeRunID]
	c.PlanDone = t.planDone
	c.PlanTotal = t.planTotal
	c.GoalRound = t.goalRound
	c.GoalEvaluating = t.goalEvaluating
	c.Retry = t.retries[""]
	return c
}

// ObserveFirstToken records how long a run waited for the model's first
// output. It is written once: a continuation past an approval is the same run
// and keeps the wait its first answer had, the same rule the store applies to
// the persisted value, so the live line and the reloaded line never disagree.
func (t *Tracker) ObserveFirstToken(runID string, wait time.Duration) {
	if t == nil || wait <= 0 {
		return
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	t.mu.Lock()
	c := t.runUsage[runID]
	if c.FirstToken == 0 {
		c.FirstToken = wait
		t.runUsage[runID] = c
	}
	t.mu.Unlock()
}

// ObserveAgentFirstToken records how long one subagent execution waited for
// the model's first output, on that agent's own tally. Written once, by the
// same rule ObserveFirstToken applies to the conversation's run — a resumed
// attempt keeps the wait its first answer had.
func (t *Tracker) ObserveAgentFirstToken(agentID string, wait time.Duration) {
	if t == nil || wait <= 0 {
		return
	}
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return
	}
	t.mu.Lock()
	if run := t.agentRunLocked(agentID); run.counters.FirstToken == 0 {
		run.counters.FirstToken = wait
	}
	t.mu.Unlock()
}

// ObserveTransportRetry records the retry an agent is about to make: the
// countdown is derived from the deadline it stores, so the Working line walks
// it at paint time with no timer of its own. status is the failure's HTTP
// status, 0 for transport errors.
func (t *Tracker) ObserveTransportRetry(agentID string, retry, total int, wait time.Duration, status int) {
	if t == nil {
		return
	}
	agentID = strings.TrimSpace(agentID)
	t.mu.Lock()
	if t.retries == nil {
		t.retries = make(map[string]TransportRetryStatus)
	}
	t.retries[agentID] = TransportRetryStatus{
		Retry:    retry,
		Total:    total,
		Deadline: time.Now().Add(wait),
		Status:   status,
	}
	t.mu.Unlock()
}

// ClearTransportRetry drops an agent's pending retry.
func (t *Tracker) ClearTransportRetry(agentID string) {
	if t == nil {
		return
	}
	agentID = strings.TrimSpace(agentID)
	t.mu.Lock()
	delete(t.retries, agentID)
	t.mu.Unlock()
}

// ObserveGoalRound records the round a running /goal is in; 0 when it ended.
func (t *Tracker) ObserveGoalRound(round int) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.goalRound = max(round, 0)
	t.goalEvaluating = false
	t.mu.Unlock()
}

// ObserveGoalEvaluator records whether the goal's check is running.
func (t *Tracker) ObserveGoalEvaluator(running bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.goalEvaluating = running
	t.mu.Unlock()
}

// SnapshotSession returns a copy of the session-wide totals. Taken under
// RLock so the snapshot is internally consistent across multiple fields.
func (t *Tracker) SnapshotSession() Counters {
	if t == nil {
		return Counters{}
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	return Counters{
		Tools:        t.tools,
		InputTokens:  t.inputTokens + t.subagentIn,
		OutputTokens: t.outputTokens + t.subagentOut,
		Agents:       t.agents,
		PlanDone:     t.planDone,
		PlanTotal:    t.planTotal,
	}
}

func (t *Tracker) ObservePlanProgress(done int, total int) {
	if t == nil {
		return
	}
	if done < 0 {
		done = 0
	}
	if total < 0 {
		total = 0
	}
	t.mu.Lock()
	t.planDone = done
	t.planTotal = total
	t.mu.Unlock()
}

// The titles a goal's lines carry. The round's number is part of its title.
const (
	goalTitleStarted     = "Goal"
	goalTitleDone        = "Goal met"
	goalTitleStuck       = "Goal stopped: no progress"
	goalTitleCapped      = "Goal stopped: round limit reached"
	goalTitleInterrupted = "Goal stopped"
	goalTitleFailed      = "Goal stopped: error"
)

func goalStartedFrame(runID, objective string) Frame {
	return Frame{
		Kind: FrameGoal, StepID: "goal:" + strings.TrimSpace(runID) + ":start", RunID: runID, Final: true,
		Title:   goalTitleStarted,
		Summary: "works in rounds until a check of the workspace finds it met esc stops",
		Content: strings.TrimSpace(objective),
	}
}

func goalRoundFrame(runID string, round int, why, checkAgentID string) Frame {
	return withGoalEvaluator(Frame{
		Kind: FrameGoal, StepID: fmt.Sprintf("goal:%s:round:%d", strings.TrimSpace(runID), round), RunID: runID, Final: true,
		Title:   fmt.Sprintf("Round %d", round),
		Summary: "not met yet",
		Content: strings.TrimSpace(why),
	}, checkAgentID)
}

// withGoalEvaluator lets a goal line open the view of the check that decided it:
// the line is the conversation's account of that check, the way a subagent's
// card is the account of the subagent.
func withGoalEvaluator(f Frame, checkAgentID string) Frame {
	if checkAgentID = strings.TrimSpace(checkAgentID); checkAgentID == "" {
		return f
	}
	f.AgentID = checkAgentID
	f.SubagentLifecycleCard = true
	f.Summary += " click to see the check"
	return f
}

func goalCompletedFrame(runID string, p event.GoalCompletedPayload) Frame {
	f := Frame{
		Kind: FrameGoal, StepID: "goal:" + strings.TrimSpace(runID) + ":end", RunID: runID, Final: true,
		Content: strings.TrimSpace(p.Why),
	}
	rounds := "1 round"
	if p.Rounds != 1 {
		rounds = fmt.Sprintf("%d rounds", max(p.Rounds, 0))
	}
	f.Summary = rounds + " " + formatWorkingElapsed(time.Duration(p.DurationMs)*time.Millisecond)
	switch p.Status {
	case event.GoalStatusDone:
		f.Title = goalTitleDone
	case event.GoalStatusStuck:
		f.Title = goalTitleStuck
	case event.GoalStatusCapped:
		f.Title = goalTitleCapped
	case event.GoalStatusInterrupted:
		f.Title = goalTitleInterrupted
		f.Summary = fmt.Sprintf("interrupted in round %d", max(p.Rounds, 1))
	default:
		f.Title = goalTitleFailed
		// A reason is the check's own error: the check runs after a round.
		f.Summary = fmt.Sprintf("after round %d", max(p.Rounds, 1))
		if f.Content == "" {
			f.Summary = fmt.Sprintf("round %d failed", max(p.Rounds, 1))
		}
	}
	return withGoalEvaluator(f, p.CheckAgentID)
}
