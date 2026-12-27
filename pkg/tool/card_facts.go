// Structured card facts: the versioned record of what a tool call did, built
// once from its step event and carried on the call's events and stored row
// (plans 521A/521E). Facts are what a card is *about* — the tool, the status,
// the header's parts, the result's per-family facts — never the engine-joined
// Markdown the surfaces render. Each surface words and lays the card out;
// these facts make every surface say the same thing about the same call.
package tool

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
)

// CardFactsVersion is the schema version of a CardFacts document. A reader
// that sees any other version — a future one it does not know, or the zero of
// a malformed document — treats the facts as absent: a card without facts
// draws no body (plan 521E).
const CardFactsVersion = 1

// The budgets one CardFacts document lives under. MaxCardFactsJSONBytes caps
// the whole document; the others cap its largest pieces so the total can never
// be approached through one field. A value that overruns its cap is rebuilt —
// cut on a rune boundary, or replaced by smaller legal facts — never cut out
// of the JSON bytes; every cut marks the facts truncated and records how much
// was left out, with a retrieve id when the full output was spooled.
const (
	// MaxCardFactsJSONBytes is the total cap on one facts document. An overrun
	// is rebuilt into smaller legal facts (see marshalCardFacts), not
	// truncated in place.
	MaxCardFactsJSONBytes = 1 << 20
	// MaxCardFactsContentBytes caps a card's largest single payload — a read's
	// content, a fetched page, notes, notes of a diff. It is the same budget
	// the card's display body lived under (DefaultMaxFormattedBody), so a
	// card's facts never grow past what its body could hold.
	MaxCardFactsContentBytes = DefaultMaxFormattedBody
	// MaxCardFactsFieldBytes caps one scalar field: a path, a command, a
	// query, a question, a row value. Headers fold, not truncate; facts stay
	// inside a bounded field instead.
	MaxCardFactsFieldBytes = 4096
	// MaxCardFactsInputBytes caps the encoded ToolMeta.Input the facts carry.
	MaxCardFactsInputBytes = 8192
	// MaxCardFactsItems caps every list: answer rows, search results, todo
	// items, changed files, questions, answers, tasks, deliverables.
	MaxCardFactsItems = 100
)

// CardFacts is one tool call's card, as facts. The optional-pointer Result
// holds one branch per tool family (no interface union); the fields it does
// not restate — a subagent call's tasks, a present_files delivery's rows —
// ride Result.Meta, the same ToolMeta the canonical event already carries, so
// the facts reuse one fact type per concept instead of restating any.
type CardFacts struct {
	// V is CardFactsVersion. A reader that does not know it reads nothing.
	V int `json:"v"`
	// Tool is the call's tool name ("read_file", "shell", "mcp__fs__list").
	Tool string `json:"tool,omitempty"`
	// Status is the same word ToolMeta.Status carries: "running", "completed",
	// "failed", "denied", "canceled", "awaiting approval", "not_run".
	Status string `json:"status,omitempty"`
	// Reason names why a call holds the status it does, for the statuses a
	// surface drops or words specially. One of the CardReason* keys, empty on
	// every ordinary call.
	Reason string `json:"reason,omitempty"`
	// Action, Target and Suffix are the card head's three parts in the shared
	// vocabulary DisplayHeaderParts derives (the golden copy every surface's
	// locale table reads). The action word is a fixed label the surface
	// translates; the target — a path, a command, a query — is never
	// translated.
	Action string `json:"action,omitempty"`
	Target string `json:"target,omitempty"`
	Suffix string `json:"suffix,omitempty"`
	// DurationMs is how long the call ran; StartedAtMs is when a
	// still-executing call began (Unix milliseconds), the same fact and unit
	// ToolMeta.StartedAtMs carries.
	DurationMs  int64 `json:"duration_ms,omitempty"`
	StartedAtMs int64 `json:"started_at_ms,omitempty"`
	// ErrorReason classifies a failed call's error (the event.ErrorType
	// vocabulary), so a surface words the failure without the raw error text,
	// which stays on the event for the audit.
	ErrorReason string `json:"error_reason,omitempty"`
	// ErrorText is the raw failure text bounded to the content budget: the
	// fact the failure card's fence prints and a failed skill load appends to
	// its source line. The model still receives the same error on its result.
	ErrorText string `json:"error_text,omitempty"`
	// DenyFeedback is the user's own words from refusing the call, verbatim.
	DenyFeedback string `json:"deny_feedback,omitempty"`
	// Truncated marks facts a budget cut — a field capped, a list capped, a
	// payload halved or dropped to fit MaxCardFactsJSONBytes. The branches
	// that hold one big payload mark their own cuts beside it.
	Truncated bool `json:"truncated,omitempty"`
	// OmittedBytes is how many bytes of payload the budgets left out, when
	// facts were rebuilt to fit.
	OmittedBytes int `json:"omitted_bytes,omitempty"`
	// RetrieveID is the full output's retrieval id, when the engine spooled
	// one (a shell card's spool, a governed output's stored file).
	RetrieveID int64 `json:"retrieve_id,omitempty"`
	// Result is the call's per-family facts; nil while the call runs (a
	// delta's text chunk rides the payload's own field) and for calls that
	// never ran.
	Result *CardFactsResult `json:"result,omitempty"`
}

// CardFactsResult carries the result half of a card: the call's shared meta
// plus one branch per tool family. At most one family branch is set; the
// branch types reuse the engine's existing fact types rather than restating
// them.
type CardFactsResult struct {
	// Meta is the call's shared structured metadata — the same ToolMeta the
	// canonical event and the persisted row carry. A subagent_* call's facts
	// live in its SubagentCall and a present_files delivery's rows in its
	// Deliverables, exactly where they do today.
	Meta *ToolMeta `json:"meta,omitempty"`
	// File is a read/write/edit call's file facts: the previewed content for
	// a read, the turn diff for a write or an edit.
	File *CardFactsFile `json:"file,omitempty"`
	// Shell is a shell or apply_patch call's card: streams, exit code,
	// changed files, omission notes.
	Shell *ShellCard `json:"shell,omitempty"`
	// Process is a process call's readable answer rows.
	Process *ReadableAnswer `json:"process,omitempty"`
	// Web is a web_fetch or web_search call's facts.
	Web *CardFactsWeb `json:"web,omitempty"`
	// LSP is an lsp lookup's facts.
	LSP *CardFactsLSP `json:"lsp,omitempty"`
	// Retrieve is a retrieve_output call's facts.
	Retrieve *CardFactsRetrieve `json:"retrieve,omitempty"`
	// Memory is a memories_* call's readable answer.
	Memory *ReadableAnswer `json:"memory,omitempty"`
	// MemoryCitations is a report_memory_citations call's facts: the valid
	// entries it recorded, one card row each. Invalid entries never reach it.
	MemoryCitations *CardFactsMemoryCitations `json:"memory_citations,omitempty"`
	// Todo is a session_todo call's list.
	Todo *CardFactsTodo `json:"todo,omitempty"`
	// Plan is an enter/exit plan-mode call's facts.
	Plan *CardFactsPlan `json:"plan,omitempty"`
	// Ask is a user_interaction call's questions and answers.
	Ask *CardFactsAsk `json:"ask,omitempty"`
	// Permissions is a request_permissions call's facts.
	Permissions *CardFactsPermissions `json:"permissions,omitempty"`
	// Notes is an intermediate_tool call's notes.
	Notes *CardFactsNotes `json:"notes,omitempty"`
	// Skill is a skill load or publish's identity.
	Skill *CardFactsSkill `json:"skill,omitempty"`
	// Capture is a screenshot call's target.
	Capture *CardFactsCapture `json:"capture,omitempty"`
	// Browser is a browser, browser_act or browser_evaluate call's facts.
	Browser *CardFactsBrowser `json:"browser,omitempty"`
	// Budget is a context_budget call's reading.
	Budget *CardFactsBudget `json:"budget,omitempty"`
	// Peers is a peer_list, peer_send or list_usable_models call's readable
	// roster or receipt.
	Peers *ReadableAnswer `json:"peers,omitempty"`
	// Generic is an MCP call's, a migrated row's, or an unknown tool's raw
	// answer, carried verbatim; whether it renders as Markdown is the
	// surface's call.
	Generic *ReadableAnswer `json:"generic,omitempty"`
	// Diagnostics is the lsp_diagnostics summary an edit, shell or generic
	// result reported; the card prints it below its own section.
	Diagnostics *CardFactsDiagnostics `json:"diagnostics,omitempty"`
	// GenericCard is the generic card layout's structured input: the
	// previews, omissions and remaining output fields an unknown or
	// not-specially-formatted tool's card prints.
	GenericCard *CardFactsGeneric `json:"generic_card,omitempty"`
	// MemoryDetail is a memories_* call's structured result: the fields the
	// memory card prints, and the validity flags its unreadable sentences
	// come from.
	MemoryDetail *CardFactsMemory `json:"memory_detail,omitempty"`
}

// CardFactsMemory is a memories_* call's structured result for the memory card
// layout. Unreadable marks a payload the tool's own validators refused;
// MissingNote marks a note write whose input carried no note.
type CardFactsMemory struct {
	Unreadable  bool                   `json:"unreadable,omitempty"`
	MissingNote bool                   `json:"missing_note,omitempty"`
	Path        string                 `json:"path,omitempty"`
	NextCursor  string                 `json:"next_cursor,omitempty"`
	Truncated   bool                   `json:"truncated,omitempty"`
	Entries     []CardFactsMemoryEntry `json:"entries,omitempty"`
	StartLine   int                    `json:"start_line,omitempty"`
	Content     string                 `json:"content,omitempty"`
	Queries     []string               `json:"queries,omitempty"`
	Matches     []CardFactsMemoryMatch `json:"matches,omitempty"`
}

// CardFactsMemoryCitations is a report_memory_citations call's structured
// result: what the call recorded, as the citation card prints it. Citations
// holds the validator's valid entries only — the card is about what was
// recorded, and a refused entry never becomes a row.
type CardFactsMemoryCitations struct {
	Recorded  int                      `json:"recorded,omitempty"`
	Citations []CardFactsCitationEntry `json:"citations,omitempty"`
}

// CardFactsCitationEntry is one recorded memory citation, as a card row reads
// it: the model-visible path, the inclusive 1-indexed original line range,
// and the short note on how the memory was used.
type CardFactsCitationEntry struct {
	Path      string `json:"path,omitempty"`
	LineStart int    `json:"line_start,omitempty"`
	LineEnd   int    `json:"line_end,omitempty"`
	Note      string `json:"note,omitempty"`
}

// CardFactsMemoryEntry is one memories_list entry.
type CardFactsMemoryEntry struct {
	Path      string `json:"path,omitempty"`
	EntryType string `json:"entry_type,omitempty"`
}

// CardFactsMemoryMatch is one memories_search match.
type CardFactsMemoryMatch struct {
	Path           string   `json:"path,omitempty"`
	Line           int      `json:"line,omitempty"`
	Content        string   `json:"content,omitempty"`
	MatchedQueries []string `json:"matched_queries,omitempty"`
	MatchedTerms   []string `json:"matched_terms,omitempty"`
}

// CardFactsDiagnostics is one lsp_diagnostics summary, structured.
type CardFactsDiagnostics struct {
	New          int                   `json:"new,omitempty"`
	Files        int                   `json:"files,omitempty"`
	Items        []CardFactsDiagnostic `json:"items,omitempty"`
	PendingFiles []string              `json:"pending_files,omitempty"`
}

// CardFactsDiagnostic is one problem the diagnostics summary lists.
type CardFactsDiagnostic struct {
	Path     string `json:"path,omitempty"`
	Severity string `json:"severity,omitempty"`
	Line     int    `json:"line,omitempty"`
	Column   int    `json:"column,omitempty"`
	Message  string `json:"message,omitempty"`
	Source   string `json:"source,omitempty"`
	Code     string `json:"code,omitempty"`
}

// CardFactsGeneric is the generic card's layout input: what an unknown, MCP
// or not-specially-formatted tool's card prints from its result.
type CardFactsGeneric struct {
	StdoutPreview      string             `json:"stdout_preview,omitempty"`
	PreviewText        string             `json:"preview_text,omitempty"`
	OmittedBytes       int                `json:"omitted_bytes,omitempty"`
	StdoutOmittedBytes int                `json:"stdout_omitted_bytes,omitempty"`
	StderrOmittedBytes int                `json:"stderr_omitted_bytes,omitempty"`
	FullPath           string             `json:"full_path,omitempty"`
	TurnDiff           *CardFactsTurnDiff `json:"turn_diff,omitempty"`
	Output             map[string]any     `json:"output,omitempty"`
}

// CardFactsTurnDiff is a generic result's turn-diff summary.
type CardFactsTurnDiff struct {
	Path        string `json:"path,omitempty"`
	Added       int    `json:"added,omitempty"`
	Deleted     int    `json:"deleted,omitempty"`
	UnifiedDiff string `json:"unified_diff,omitempty"`
}

// CardFactsFile is a read/write/edit call's file facts.
type CardFactsFile struct {
	Path string `json:"path,omitempty"`
	// Content is a read's previewed lines — the text the card shows, already
	// the page the engine returned (read_file's 200-line ceiling), never the
	// whole file.
	Content string `json:"content,omitempty"`
	// Diff is a write or an edit's turn diff.
	Diff *FileDiff `json:"diff,omitempty"`
	// PDFPageCount, PDFRendered and PDFPages are a PDF read's page facts, the
	// same keys the tool reported (an image read's preview facts ride
	// Result.Meta's Preview* fields).
	PDFPageCount int   `json:"pdf_page_count,omitempty"`
	PDFRendered  int   `json:"pdf_rendered,omitempty"`
	PDFPages     []int `json:"pdf_pages,omitempty"`
	// Truncated marks a Content cut by MaxCardFactsContentBytes.
	Truncated bool `json:"truncated,omitempty"`
	// OmittedBytes is how much of the read content the budget left out.
	OmittedBytes int `json:"omitted_bytes,omitempty"`
	// RetrieveID is the full output's retrieval id, when one was spooled.
	RetrieveID int64 `json:"retrieve_id,omitempty"`
	// NoOp marks an edit that changed nothing: the card body is empty.
	NoOp bool `json:"no_op,omitempty"`
	// Rest is the fallback reading of a write or edit whose result carried
	// neither a turn diff nor diagnostics.
	Rest *ReadableAnswer `json:"rest,omitempty"`
}

// CardFactsWeb is a web call's facts: a fetch's page or a search's results.
type CardFactsWeb struct {
	// URL is what a fetch asked for; FinalURL is where it landed.
	URL      string `json:"url,omitempty"`
	FinalURL string `json:"final_url,omitempty"`
	// Query is what a search asked for.
	Query string `json:"query,omitempty"`
	// Status is the HTTP status; ContentType the page's type.
	Status      int    `json:"status,omitempty"`
	ContentType string `json:"content_type,omitempty"`
	// Error is the failure the tool itself reported (a blocked redirect, an
	// unsupported content type), not the transport error — that rides the
	// event and ErrorReason.
	Error string `json:"error,omitempty"`
	// Results are a search's rows, in the provider's own order.
	Results []CardFactsWebResult `json:"results,omitempty"`
	// Text is a fetch's page text, or a search's raw answer when its results
	// could not be parsed into rows.
	Text string `json:"text,omitempty"`
	// Parsed marks a fetch or search whose payload this build recognized;
	// an unrecognized one renders the family's fixed failure sentence.
	Parsed bool `json:"parsed,omitempty"`
	// Truncated marks a Text cut by MaxCardFactsContentBytes, or results the
	// provider itself truncated.
	Truncated bool `json:"truncated,omitempty"`
	// OmittedBytes is how much of Text the budget left out.
	OmittedBytes int `json:"omitted_bytes,omitempty"`
}

// CardFactsWebResult is one row of a search.
type CardFactsWebResult struct {
	Title     string `json:"title,omitempty"`
	URL       string `json:"url,omitempty"`
	Snippet   string `json:"snippet,omitempty"`
	Published string `json:"published,omitempty"`
}

// CardFactsLSP is an lsp lookup's facts.
type CardFactsLSP struct {
	Operation string `json:"operation,omitempty"`
	// ResultCount is how many locations the lookup found.
	ResultCount int    `json:"result_count,omitempty"`
	Text        string `json:"text,omitempty"`
	Truncated   bool   `json:"truncated,omitempty"`
}

// CardFactsRetrieve is a retrieve_output call's facts.
type CardFactsRetrieve struct {
	// ID is the retrieval id the call asked for; Query the search it ran.
	ID    int64  `json:"id,omitempty"`
	Query string `json:"query,omitempty"`
	// Text is the recovered output.
	Text      string `json:"text,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// CardFactsTodo is a session_todo call's list.
type CardFactsTodo struct {
	Title string              `json:"title,omitempty"`
	Items []CardFactsTodoItem `json:"items,omitempty"`
}

// CardFactsTodoItem is one row of that list.
type CardFactsTodoItem struct {
	ID      string `json:"id,omitempty"`
	Content string `json:"content,omitempty"`
	Status  string `json:"status,omitempty"`
}

// CardFactsPlan is an enter/exit plan-mode call's facts.
type CardFactsPlan struct {
	Mode     string `json:"mode,omitempty"`
	PlanFile string `json:"plan_file,omitempty"`
	// PlanOnly marks an exit approved as "keep the plan only" — the same fact
	// ToolMeta.PlanOnly carries, repeated on the branch that names it.
	PlanOnly bool   `json:"plan_only,omitempty"`
	Message  string `json:"message,omitempty"`
	// HandOffProvider and HandOffModel name the row a hand-off pinned.
	HandOffProvider string `json:"hand_off_provider,omitempty"`
	HandOffModel    string `json:"hand_off_model,omitempty"`
}

// CardFactsAsk is a user_interaction call's questions and answers.
type CardFactsAsk struct {
	// Received marks an output whose answers object this build recognized;
	// an unrecognized one still has the questions but no answer entries.
	Received  bool                   `json:"received,omitempty"`
	Questions []CardFactsAskQuestion `json:"questions,omitempty"`
	// Answers are in the questions' order; an answer may name a header the
	// questions did not, when the reply carried one.
	Answers []CardFactsAskAnswer `json:"answers,omitempty"`
}

// CardFactsAskQuestion is one question the call asked.
type CardFactsAskQuestion struct {
	Header   string   `json:"header,omitempty"`
	Question string   `json:"question,omitempty"`
	Options  []string `json:"options,omitempty"`
}

// CardFactsAskAnswer is the person's answer to one question.
type CardFactsAskAnswer struct {
	Header     string   `json:"header,omitempty"`
	Selections []string `json:"selections,omitempty"`
	Other      string   `json:"other,omitempty"`
}

// CardFactsPermissions is a request_permissions call's facts.
type CardFactsPermissions struct {
	// Status is the call's approval_status: approved, auto_approved or
	// denied; Reason the policy's why.
	Status string `json:"status,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Scope names the grant's reach (turn, session).
	Scope string `json:"scope,omitempty"`
	// Permissions is the profile that was requested, the same safety type the
	// event carries.
	Permissions *safety.RequestPermissionProfile `json:"permissions,omitempty"`
}

// CardFactsNotes is an intermediate_tool call's notes.
type CardFactsNotes struct {
	// Action is the operation: append, read or clear.
	Action string `json:"action,omitempty"`
	// Text is the notes themselves — the model's own Markdown, carried
	// verbatim.
	Text      string `json:"text,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// CardFactsSkill is a skill load or publish's identity.
type CardFactsSkill struct {
	Name    string `json:"name,omitempty"`
	Path    string `json:"path,omitempty"`
	Version int    `json:"version,omitempty"`
}

// CardFactsCapture is a screenshot call's target. The pixels' facts — path,
// size, MIME — ride Result.Meta's Preview* fields, where every image read's
// already live.
type CardFactsCapture struct {
	Mode string `json:"mode,omitempty"`
	URL  string `json:"url,omitempty"`
}

// CardFactsBrowser is a browser, browser_act or browser_evaluate call's facts:
// what the agent did in the user's own browser, on which tab and site.
type CardFactsBrowser struct {
	Tool       string `json:"tool,omitempty"`
	Action     string `json:"action,omitempty"`
	TabID      int    `json:"tab_id,omitempty"`
	Target     string `json:"target,omitempty"`
	Site       string `json:"site,omitempty"`
	Expression string `json:"expression,omitempty"`
}

// CardFactsBudget is a context_budget call's reading: the gauge's two numbers.
type CardFactsBudget struct {
	PercentLeft         int `json:"percent_left,omitempty"`
	AutoCompactAtTokens int `json:"auto_compact_at_tokens,omitempty"`
}

// BuildCardFacts builds a step's card facts. Facts describe the call — the
// header's parts, the family's result facts — and nothing the surfaces word
// themselves.
func BuildCardFacts(evt StepEvent) CardFacts {
	evt = NormalizeToolStepForDisplay(evt)
	meta := BuildToolMeta(evt)
	facts := CardFacts{
		V:            CardFactsVersion,
		Tool:         meta.ToolName,
		Status:       meta.Status,
		DenyFeedback: meta.DenyFeedback,
		DurationMs:   evt.Duration.Milliseconds(),
		StartedAtMs:  meta.StartedAtMs,
	}
	if errText := strings.TrimSpace(evt.Error); errText != "" {
		facts.ErrorReason = event.ClassifyToolError(errText)
		kept, _ := truncateCardContent(errText, MaxCardFactsContentBytes)
		facts.ErrorText = kept
	}
	facts.RetrieveID = int64(intFromAny(evt.Output["retrieve_id"]))
	facts.Action, facts.Target, facts.Suffix = cardFactsHeader(evt, meta)
	// A start and a delta carry no result: the start has none yet, and a
	// delta's text chunk rides the payload's own field, so its facts are the
	// running call's identity alone.
	if stepHasResult(evt) {
		facts.Result = buildCardFactsResult(evt, meta)
	}
	return facts
}

// CardFactsJSON builds a step's facts and marshals them once, within the
// budgets. nil when the step names no tool — such a step draws no card.
func CardFactsJSON(evt StepEvent) json.RawMessage {
	evt = NormalizeToolStepForDisplay(evt)
	if strings.TrimSpace(evt.ToolName) == "" {
		return nil
	}
	return marshalCardFacts(BuildCardFacts(evt))
}

// CardFactsFromMeta builds facts for a call that has no step event of its
// own: a provider-executed web search, a cancelled call's synthetic answer, a
// migrated row. meta is the ToolMeta the call's card already carries; final
// says whether the call has settled.
func CardFactsFromMeta(meta ToolMeta, final bool) CardFacts {
	meta.ToolName = strings.TrimSpace(meta.ToolName)
	facts := CardFacts{
		V:            CardFactsVersion,
		Tool:         meta.ToolName,
		Status:       meta.Status,
		DenyFeedback: meta.DenyFeedback,
		StartedAtMs:  meta.StartedAtMs,
	}
	action, target, suffix := cardFactsHeaderFromMeta(meta, final)
	facts.Action, facts.Target, facts.Suffix = action, target, suffix
	if meta.ToolName == "" && meta.SubagentCall == nil && len(meta.Deliverables) == 0 {
		return facts
	}
	facts.Result = &CardFactsResult{Meta: &meta}
	// The one family a meta-only call can still name: a provider web search's
	// query. Every other meta-only call — a cancelled answer, a migrated row —
	// has no result facts this layer can vouch for, and inventing them would
	// put words in a row that never said them.
	if isWebSearchTool(meta.ToolName) {
		if query := strings.TrimSpace(InputString(meta, "query")); query != "" {
			facts.Result.Web = &CardFactsWeb{Query: query}
		}
	}
	return facts
}

// CardFactsJSONFromMeta is CardFactsFromMeta marshaled once, within the
// budgets. nil when the meta names no tool.
func CardFactsJSONFromMeta(meta ToolMeta, final bool) json.RawMessage {
	if strings.TrimSpace(meta.ToolName) == "" {
		return nil
	}
	return marshalCardFacts(CardFactsFromMeta(meta, final))
}

// NotRunCardFacts is the facts of a call that never ran — a steer-preempted
// call, a turn cancelled before it started, a refusal that stopped the turn,
// a gate closed by a delivered review. No surface draws these rows (every
// replay projection drops them), so they carry the status and the reason and
// deliberately no header facts: a header would word a call nothing saw.
func NotRunCardFacts(toolName, status, reason string) CardFacts {
	return CardFacts{
		V:      CardFactsVersion,
		Tool:   strings.TrimSpace(toolName),
		Status: strings.TrimSpace(status),
		Reason: strings.TrimSpace(reason),
	}
}

// NotRunCardFactsJSON is NotRunCardFacts marshaled once.
func NotRunCardFactsJSON(toolName, status, reason string) json.RawMessage {
	raw, err := json.Marshal(NotRunCardFacts(toolName, status, reason))
	if err != nil {
		return nil
	}
	return raw
}

// ParseCardFacts reads a facts document back. Missing, malformed and
// unknown-version documents all read as no facts: a card without facts draws
// no body (plan 521E).
func ParseCardFacts(raw []byte) (CardFacts, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return CardFacts{}, false
	}
	var facts CardFacts
	if err := json.Unmarshal(trimmed, &facts); err != nil {
		return CardFacts{}, false
	}
	if facts.V != CardFactsVersion || strings.TrimSpace(facts.Tool) == "" {
		return CardFacts{}, false
	}
	return facts, true
}

// stepHasResult reports whether a step's kind carries a result to derive facts
// from: a completion, including a refused call's own completion (its card is
// the refusal).
func stepHasResult(evt StepEvent) bool {
	switch strings.TrimSpace(evt.Kind) {
	case StepKindToolCompleted, StepKindToolParallelCompleted:
		return true
	default:
		return false
	}
}

// buildCardFactsResult derives the family facts of a completed step. Exactly
// one branch is set; a tool this build does not name falls to the generic
// branch, whose facts are its raw answer.
func buildCardFactsResult(evt StepEvent, meta ToolMeta) *CardFactsResult {
	name := strings.ToLower(strings.TrimSpace(meta.ToolName))
	res := &CardFactsResult{Meta: &meta}
	switch {
	case func() bool { _, _, ok := skillStepMetadata(evt); return ok }() && name == "read_file":
		// A skill read's card names the skill, never the file body: the
		// semantic body said "Loaded from …", and so do the facts.
		res.Skill = buildSkillFacts(evt, meta)
	case isFileTool(name):
		res.File = buildFileFacts(evt, name)
	case isShellTool(name):
		res.Shell = buildShellFacts(evt)
	case name == "process":
		res.Process = buildProcessFacts(evt)
	case name == "web_fetch" || name == "webfetch":
		res.Web = buildWebFetchFacts(evt)
	case isWebSearchTool(name):
		res.Web = buildWebSearchFacts(evt)
	case name == "lsp":
		res.LSP = buildLSPFacts(evt)
	case name == "retrieve_output":
		res.Retrieve = buildRetrieveFacts(evt)
	case IsMemoryQueryTool(name) || name == "memories_add_ad_hoc_note":
		res.Memory = buildMemoryFacts(evt, name)
	case IsMemoryCitationTool(name):
		res.MemoryCitations = buildMemoryCitationFacts(evt)
	case name == "session_todo":
		res.Todo = buildTodoFacts(evt)
	case name == "enter_plan_mode" || name == "exit_plan_mode":
		res.Plan = buildPlanFacts(evt, name)
	case name == "user_interaction":
		res.Ask = buildAskFacts(evt)
	case name == "request_permissions":
		res.Permissions = buildPermissionsFacts(evt)
	case name == "intermediate_tool":
		res.Notes = buildNotesFacts(evt)
	case name == "skill" || name == "skill_publish":
		res.Skill = buildSkillFacts(evt, meta)
	case name == "capture":
		res.Capture = buildCaptureFacts(evt)
	case name == "browser" || name == "browser_act" || name == "browser_evaluate":
		res.Browser = buildBrowserFacts(evt, name)
	case name == "context_budget":
		res.Budget = buildBudgetFacts(evt)
	case name == "peer_list" || name == "peer_send" || name == "list_usable_models":
		res.Peers = buildPeersFacts(evt, name)
	case name == "present_files" || subagentCallTool(name):
		// Both families' facts ride the shared meta — a delivery's rows in
		// Deliverables, a subagent call's tasks in SubagentCall — and both
		// cards are the head alone (or the subagent card), so no result
		// branch belongs to them.
	default:
		// MCP tools, migrated rows and anything this build does not name:
		// the raw answer is the fact a surface can render.
		res.Generic = buildGenericFacts(evt, name)
	}
	if isMemoryCardTool(name) {
		res.MemoryDetail = buildMemoryDetail(evt, name)
	}
	res.Diagnostics = buildDiagnosticsFacts(evt.Output)
	if genericCardNeeded(name, res, evt) {
		res.GenericCard = buildGenericCardFacts(evt.Output)
	}
	return res
}

// genericCardNeeded reports whether the old generic body layout is the one a
// step's card renders: tools without a formatter of their own, plus the
// malformed-payload fallbacks the specialized formatters hand to the generic
// layout.
func genericCardNeeded(name string, res *CardFactsResult, evt StepEvent) bool {
	switch name {
	case "read_file", "write_file", "edit_file", "shell", "web_fetch", "web_search",
		"subagent_run", "subagent_fanout", "subagent_send", "subagent_status",
		"subagent_wait", "subagent_continue", "subagent_close", "subagent_list",
		"present_files", "request_permissions", "retrieve_output", "lsp",
		"memories_list", "memories_read", "memories_search", "memories_add_ad_hoc_note",
		"skill_publish", "browser", "browser_act", "browser_evaluate",
		MemoryCitationToolName:
		return false
	case "intermediate_tool":
		action := strings.ToLower(strings.TrimSpace(firstString(evt.Input, "action")))
		if action == "" {
			action = strings.ToLower(strings.TrimSpace(stringFromAny(evt.Output["action"])))
		}
		return action != "" && action != "append" && action != "read" && action != "clear"
	case "user_interaction":
		if res.Ask != nil && (len(res.Ask.Questions) > 0 || len(res.Ask.Answers) > 0) {
			return false
		}
		return len(evt.Output) > 0
	case "exit_plan_mode":
		if _, ok := exitPlanModeResult(evt); ok {
			return false
		}
		return strings.TrimSpace(firstString(evt.Output, "output")) != ""
	case "skill":
		if res.Skill != nil && res.Meta != nil && strings.EqualFold(strings.TrimSpace(res.Meta.Category), "skill") {
			return false
		}
		return true
	}
	return true
}

// buildDiagnosticsFacts structures the lsp_diagnostics summary an output
// carries, or nil when there is none.
func buildDiagnosticsFacts(output map[string]any) *CardFactsDiagnostics {
	if len(output) == 0 {
		return nil
	}
	summary, ok := extractLSPDiagnosticsSummary(output["lsp_diagnostics"])
	if !ok || (summary.New == 0 && len(summary.PendingFiles) == 0) {
		return nil
	}
	d := &CardFactsDiagnostics{New: summary.New, Files: summary.Files, PendingFiles: summary.PendingFiles}
	if len(d.Items) > MaxCardFactsItems {
		d.Items = d.Items[:MaxCardFactsItems]
	}
	for _, item := range summary.Items {
		if len(d.Items) >= MaxCardFactsItems {
			break
		}
		d.Items = append(d.Items, CardFactsDiagnostic{
			Path: truncateCardField(item.Path), Severity: truncateCardField(item.Severity),
			Line: item.Line, Column: item.Column,
			Message: truncateCardField(item.Message), Source: truncateCardField(item.Source), Code: truncateCardField(item.Code),
		})
	}
	if len(d.PendingFiles) > MaxCardFactsItems {
		d.PendingFiles = d.PendingFiles[:MaxCardFactsItems]
	}
	return d
}

// buildGenericCardFacts structures a generic result for the generic card
// layout: previews, omissions, a turn-diff section and the remaining output
// fields the layout's JSON block prints.
func buildGenericCardFacts(output map[string]any) *CardFactsGeneric {
	if len(output) == 0 {
		return nil
	}
	g := &CardFactsGeneric{
		StdoutPreview:      truncateCardFieldString(trimBlankEdgeLines(stringFromAny(output["stdout_preview"]))),
		PreviewText:        truncateCardFieldString(trimBlankEdgeLines(stringFromAny(output["preview_text"]))),
		OmittedBytes:       intFromAny(output["omitted_bytes"]),
		StdoutOmittedBytes: intFromAny(output["stdout_omitted_bytes"]),
		StderrOmittedBytes: intFromAny(output["stderr_omitted_bytes"]),
		FullPath:           truncateCardField(stringFromAny(output["full_path"])),
	}
	if summary, ok := extractTurnDiff(output["turn_diff"]); ok {
		diff := &CardFactsTurnDiff{Path: truncateCardField(summary.Path), Added: summary.Added, Deleted: summary.Deleted}
		if summary.UnifiedDiff != "" {
			diff.UnifiedDiff, _ = truncateCardContent(summary.UnifiedDiff, MaxCardFactsContentBytes)
		}
		g.TurnDiff = diff
	}
	rest := compactExplainableOutput(outputWithout(output, "lsp_diagnostics"))
	if len(rest) > 0 {
		g.Output = boundGenericOutput(rest)
	}
	return g
}

func truncateCardFieldString(s string) string {
	if len(s) <= MaxCardFactsFieldBytes {
		return s
	}
	kept, _ := truncateCardText(s, MaxCardFactsFieldBytes)
	return kept
}

// boundGenericOutput bounds one generic output map for the facts document:
// string values are capped at the content budget and nested maps/slices are
// walked so a hostile payload cannot outgrow the field limits before the JSON
// budget sheds it.
func boundGenericOutput(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[truncateCardField(k)] = boundGenericValue(v, 0)
	}
	return out
}

func boundGenericValue(v any, depth int) any {
	if depth > 6 {
		return nil
	}
	switch x := v.(type) {
	case string:
		kept, _ := truncateCardText(x, MaxCardFactsContentBytes)
		return kept
	case []any:
		if len(x) > MaxCardFactsItems {
			x = x[:MaxCardFactsItems]
		}
		out := make([]any, len(x))
		for i := range x {
			out[i] = boundGenericValue(x[i], depth+1)
		}
		return out
	case map[string]any:
		return boundGenericOutputDepth(x, depth+1)
	}
	return v
}

func boundGenericOutputDepth(m map[string]any, depth int) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = boundGenericValue(v, depth)
	}
	return out
}

func isFileTool(name string) bool {
	switch name {
	case "read_file", "read", "write_file", "write", "edit_file", "edit":
		return true
	}
	return false
}

func isShellTool(name string) bool {
	switch name {
	case "shell", "bash", "sh", "apply_patch":
		return true
	}
	return false
}

func isWebSearchTool(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	return name == "web_search" || name == "websearch"
}

func buildFileFacts(evt StepEvent, name string) *CardFactsFile {
	f := &CardFactsFile{}
	if name == "read_file" || name == "read" {
		f.Path = readFilePathHint(evt)
	}
	if f.Path == "" {
		f.Path = firstString(evt.Input, "file_path", "path")
	}
	if f.Path == "" {
		f.Path = firstString(evt.Output, "file_path", "abs_path")
	}
	f.NoOp = isNoOpEditFileStep(evt, name)
	if text, ok := evt.Output["preview_text"].(string); ok && strings.TrimSpace(text) != "" {
		kept, omitted := truncateCardContent(text, MaxCardFactsContentBytes)
		f.Content, f.Truncated, f.OmittedBytes = kept, omitted > 0, omitted
	}
	if summary, ok := extractTurnDiff(evt.Output["turn_diff"]); ok {
		diff := &FileDiff{Path: summary.Path, Added: summary.Added, Deleted: summary.Deleted}
		if summary.UnifiedDiff != "" {
			kept, _ := truncateCardText(summary.UnifiedDiff, MaxCardFactsContentBytes)
			diff.UnifiedDiff = kept
		}
		f.Diff = diff
	}
	f.PDFPageCount = intFromAny(evt.Output["pdf_page_count"])
	f.PDFRendered = intFromAny(evt.Output["pdf_rendered"])
	f.PDFPages = intsFromAny(evt.Output["pdf_pages"])
	if len(f.PDFPages) > MaxCardFactsItems {
		f.PDFPages = f.PDFPages[:MaxCardFactsItems]
	}
	if (name == "write_file" || name == "edit_file") && f.Diff == nil && buildDiagnosticsFacts(evt.Output) == nil {
		rest := compactExplainableOutput(outputWithout(evt.Output, "turn_diff", "lsp_diagnostics"))
		if len(rest) > 0 {
			if b, err := json.Marshal(rest); err == nil {
				if answer, ok := ReadToolAnswer(string(b)); ok {
					f.Rest = &answer
				}
			}
		}
	}
	return f
}

func buildShellFacts(evt StepEvent) *ShellCard {
	out := evt.Output
	card := &ShellCard{}
	card.ApplyPatch = boolFromAny(out["apply_patch"])
	card.FullPath = truncateCardField(stringFromAny(out["full_path"]))
	if meta := shellOutputMetadataOnly(out); len(meta) > 0 {
		card.OutputMeta = boundGenericOutput(meta)
	}
	if text := stringFromAny(out["stdout"]); strings.TrimSpace(text) != "" {
		kept, _ := truncateCardText(trimBlankEdgeLines(text), MaxCardFactsContentBytes)
		card.Stdout = kept
	}
	if text := stringFromAny(out["stderr"]); strings.TrimSpace(text) != "" {
		kept, _ := truncateCardText(trimBlankEdgeLines(text), MaxCardFactsContentBytes)
		card.Stderr = kept
	}
	if _, exists := out["exit_code"]; exists {
		code := intFromAny(out["exit_code"])
		card.ExitCode = &code
	}
	card.StdoutOmittedBytes = intFromAny(out["stdout_omitted_bytes"])
	card.StderrOmittedBytes = intFromAny(out["stderr_omitted_bytes"])
	card.SpoolOmittedBytes = intFromAny(out["spool_omitted_bytes"])
	if n := intFromAny(out["omitted_bytes"]); n > 0 && card.StdoutOmittedBytes == 0 && card.StderrOmittedBytes == 0 {
		card.OmittedBytes = n
	}
	card.RetrieveID = int64(intFromAny(out["retrieve_id"]))
	if blocks, ok := shellDiffBlocks(out); ok {
		files := blocks.Files
		if len(files) > MaxCardFactsItems {
			files = files[:MaxCardFactsItems]
		}
		for _, f := range files {
			diff := f.UnifiedDiff
			if diff != "" {
				diff, _ = truncateCardText(diff, MaxCardFactsContentBytes)
			}
			card.Files = append(card.Files, ShellCardFile{
				Verb: f.Verb, Path: f.Path,
				Added: f.Added, Deleted: f.Deleted, UnifiedDiff: diff,
			})
		}
		card.Notes = blocks.Notes
	}
	return card
}

func buildProcessFacts(evt StepEvent) *ReadableAnswer {
	answer, ok := readableAnswerFromRaw(evt, "process")
	if !ok {
		return nil
	}
	return &answer
}

func buildWebFetchFacts(evt StepEvent) *CardFactsWeb {
	w := &CardFactsWeb{URL: firstString(evt.Input, "url", "uri")}
	if payload := cardJSONMap(rawAnswerText(evt.Output)); payload != nil {
		w.FinalURL = stringFromAny(payload["final_url"])
		w.Status = intFromAny(payload["status"])
		w.ContentType = stringFromAny(payload["content_type"])
		w.Error = stringFromAny(payload["error"])
		w.Truncated = boolFromAny(payload["truncated"])
	}
	if raw, err := json.Marshal(evt.Output); err == nil {
		if body, ok := FormatWebFetchResult(string(raw)); ok {
			w.Parsed = true
			kept, omitted := truncateCardContent(body, MaxCardFactsContentBytes)
			w.Text, w.OmittedBytes = kept, omitted
			if omitted > 0 {
				w.Truncated = true
			}
		}
	}
	return w
}

func buildWebSearchFacts(evt StepEvent) *CardFactsWeb {
	w := &CardFactsWeb{Query: firstString(evt.Input, "query", "q")}
	if content, err := json.Marshal(evt.Output); err == nil {
		if body, recognized := FormatWebSearchResult(string(content)); recognized && strings.TrimSpace(body) != "" {
			w.Parsed = true
		}
	}
	raw := rawAnswerText(evt.Output)
	payload, ok := decodeWebSearchPayload(raw)
	if !ok {
		// A body this build cannot parse as results stays the raw answer: the
		// fact a surface can still render.
		w.Text, _ = truncateCardText(raw, MaxCardFactsContentBytes)
		return w
	}
	display, ok := webSearchDisplayFromValue(payload, 0)
	if !ok {
		w.Text, _ = truncateCardText(raw, MaxCardFactsContentBytes)
		return w
	}
	w.Status = display.Status
	w.Truncated = display.Truncated
	w.Error = display.Error
	if len(display.Results) > MaxCardFactsItems {
		display.Results = display.Results[:MaxCardFactsItems]
		w.Truncated = true
	}
	for _, item := range display.Results {
		w.Results = append(w.Results, CardFactsWebResult{
			Title:     item.Title,
			URL:       item.URL,
			Snippet:   item.Snippet,
			Published: item.Published,
		})
	}
	return w
}

func buildLSPFacts(evt StepEvent) *CardFactsLSP {
	operation := firstString(evt.Output, "operation")
	if operation == "" {
		operation = firstString(evt.Input, "operation")
	}
	count, _ := firstInt(evt.Output, "result_count")
	text := stringFromAny(evt.Output["output"])
	if text == "" && operation == "" && count == 0 {
		return nil
	}
	kept, cut := truncateCardText(text, MaxCardFactsContentBytes)
	return &CardFactsLSP{Operation: operation, ResultCount: count, Text: kept, Truncated: cut > 0}
}

func buildRetrieveFacts(evt StepEvent) *CardFactsRetrieve {
	text := stringFromAny(evt.Output["output"])
	if text == "" {
		return nil
	}
	kept, cut := truncateCardText(text, MaxCardFactsContentBytes)
	return &CardFactsRetrieve{
		ID:        int64(intFromAny(evt.Input["id"])),
		Query:     firstString(evt.Input, "query"),
		Text:      kept,
		Truncated: cut > 0,
	}
}

func buildMemoryFacts(evt StepEvent, name string) *ReadableAnswer {
	if name == "memories_add_ad_hoc_note" {
		note := stringFromAny(evt.Input["note"])
		if strings.TrimSpace(note) == "" {
			return nil
		}
		kept, _ := truncateCardText(note, MaxCardFactsContentBytes)
		return &ReadableAnswer{Text: kept}
	}
	answer, ok := readableAnswerFromRaw(evt, name)
	if !ok {
		return nil
	}
	return &answer
}

func isMemoryCardTool(name string) bool {
	switch name {
	case "memories_list", "memories_read", "memories_search", "memories_add_ad_hoc_note":
		return true
	}
	return false
}

// buildMemoryCitationFacts structures a report_memory_citations result the way
// the citation card reads it: the recorded count and the valid entries the
// tool's own validator accepted. A call that recorded nothing yields nil —
// its card is the head alone, over an empty body.
func buildMemoryCitationFacts(evt StepEvent) *CardFactsMemoryCitations {
	recorded := intFromAny(evt.Output["recorded"])
	items := sliceFromAny(evt.Output["citations"])
	if recorded == 0 && len(items) == 0 {
		return nil
	}
	out := &CardFactsMemoryCitations{Recorded: recorded}
	if len(items) > MaxCardFactsItems {
		items = items[:MaxCardFactsItems]
	}
	for _, item := range items {
		entry := mapFromAny(item)
		if entry == nil {
			continue
		}
		out.Citations = append(out.Citations, CardFactsCitationEntry{
			Path:      truncateCardField(stringFromAny(entry["path"])),
			LineStart: intFromAny(entry["line_start"]),
			LineEnd:   intFromAny(entry["line_end"]),
			Note:      truncateCardField(stringFromAny(entry["note"])),
		})
	}
	return out
}

// buildMemoryDetail structures a memories_* result the way the memory card
// layout reads it, with the same validators the tool's card has always used.
func buildMemoryDetail(evt StepEvent, name string) *CardFactsMemory {
	d := &CardFactsMemory{}
	if name == "memories_add_ad_hoc_note" {
		if len(evt.Output) == 0 {
			d.Unreadable = true
			return d
		}
		result, ok := memoryResultPayload(evt.Output)
		if !ok || !validMemoryAddNoteResult(mapFromAny(result)) {
			d.Unreadable = true
			return d
		}
		if strings.TrimSpace(stringFromAny(evt.Input["note"])) == "" {
			d.MissingNote = true
		}
		return d
	}
	result, ok := memoryResultPayload(evt.Output)
	if !ok {
		d.Unreadable = true
		return d
	}
	data := mapFromAny(result)
	switch name {
	case "memories_list":
		if !validMemoryListResult(data) {
			d.Unreadable = true
			return d
		}
		d.Path = stringFromAny(data["path"])
		d.NextCursor = stringFromAny(data["next_cursor"])
		d.Truncated = boolFromAny(data["truncated"])
		entries := sliceFromAny(data["entries"])
		if len(entries) > MaxCardFactsItems {
			entries = entries[:MaxCardFactsItems]
		}
		for _, entry := range entries {
			item := mapFromAny(entry)
			d.Entries = append(d.Entries, CardFactsMemoryEntry{
				Path:      stringFromAny(item["path"]),
				EntryType: stringFromAny(item["entry_type"]),
			})
		}
	case "memories_read":
		if !validMemoryReadResult(data) {
			d.Unreadable = true
			return d
		}
		d.Path = stringFromAny(data["path"])
		d.StartLine = intFromAny(data["start_line_number"])
		d.Content = stringFromAny(data["content"])
		d.Truncated = boolFromAny(data["truncated"])
	case "memories_search":
		if !validMemorySearchResult(data) {
			d.Unreadable = true
			return d
		}
		d.Queries = stringSliceFromAny(data["queries"])
		matches := sliceFromAny(data["matches"])
		if len(matches) > MaxCardFactsItems {
			matches = matches[:MaxCardFactsItems]
		}
		for _, match := range matches {
			item := mapFromAny(match)
			d.Matches = append(d.Matches, CardFactsMemoryMatch{
				Path:           stringFromAny(item["path"]),
				Line:           intFromAny(item["match_line_number"]),
				Content:        stringFromAny(item["content"]),
				MatchedQueries: stringSliceFromAny(item["matched_queries"]),
				MatchedTerms:   stringSliceFromAny(item["matched_terms"]),
			})
		}
	default:
		d.Unreadable = true
	}
	return d
}

func buildTodoFacts(evt StepEvent) *CardFactsTodo {
	title := stringFromAny(evt.Output["title"])
	items := cardTodoItems(evt.Output["items"])
	if title == "" && len(items) == 0 {
		return nil
	}
	if len(items) > MaxCardFactsItems {
		items = items[:MaxCardFactsItems]
	}
	return &CardFactsTodo{Title: title, Items: items}
}

func cardTodoItems(raw any) []CardFactsTodoItem {
	entries, ok := raw.([]any)
	if !ok {
		return nil
	}
	items := make([]CardFactsTodoItem, 0, len(entries))
	for _, entry := range entries {
		m := mapFromAny(entry)
		if m == nil {
			continue
		}
		items = append(items, CardFactsTodoItem{
			ID:      stringFromAny(m["id"]),
			Content: stringFromAny(m["content"]),
			Status:  stringFromAny(m["status"]),
		})
	}
	return items
}

func buildPlanFacts(evt StepEvent, name string) *CardFactsPlan {
	p := &CardFactsPlan{Mode: firstString(evt.Input, "mode")}
	if name == "exit_plan_mode" {
		if parsed, ok := exitPlanModeResult(evt); ok {
			p.Mode = parsed.Mode
			p.PlanFile = parsed.PlanFile
			p.PlanOnly = parsed.PlanOnly
			p.Message = truncateCardField(parsed.Message)
			if parsed.HandOffModel != nil {
				p.HandOffProvider = parsed.HandOffModel.Provider
				p.HandOffModel = parsed.HandOffModel.Model
			}
			return p
		}
		p.PlanFile = firstString(evt.Output, "plan_file")
		return p
	}
	// An enter reports the mode it switched to as the tool's own JSON answer.
	if m := cardJSONMap(rawAnswerText(evt.Output)); m != nil {
		p.Mode = stringFromAny(m["mode"])
		p.PlanFile = stringFromAny(m["plan_file"])
	}
	if p.Mode == "" && p.PlanFile == "" {
		return nil
	}
	return p
}

func buildAskFacts(evt StepEvent) *CardFactsAsk {
	questions := userInteractionQuestions(evt.Input)
	ask := &CardFactsAsk{}
	if len(questions) > MaxCardFactsItems {
		questions = questions[:MaxCardFactsItems]
	}
	for _, q := range questions {
		options := make([]string, 0, len(q.Options))
		for _, opt := range q.Options {
			if label := truncateCardField(opt.Label); label != "" {
				options = append(options, label)
			}
		}
		ask.Questions = append(ask.Questions, CardFactsAskQuestion{
			Header:   truncateCardField(q.Header),
			Question: truncateCardField(q.Question),
			Options:  options,
		})
	}
	if payload, err := json.Marshal(evt.Output); err == nil {
		if answers, ok := parseUserInteractionAnswers(string(payload), 0); ok {
			ask.Received = true
			// The reply's keys are the headers as written; the lookup is the
			// header, case-folded — the same normalization the card body uses.
			byHeader := make(map[string]userInteractionAnswer, len(answers))
			for header, answer := range answers {
				byHeader[strings.ToLower(strings.TrimSpace(header))] = answer
			}
			for _, q := range questions {
				answer, found := byHeader[strings.ToLower(q.Header)]
				if !found {
					continue
				}
				selections := make([]string, 0, len(answer.Selections))
				for _, s := range answer.Selections {
					if v := truncateCardField(s); v != "" {
						selections = append(selections, v)
					}
				}
				ask.Answers = append(ask.Answers, CardFactsAskAnswer{
					Header:     truncateCardField(q.Header),
					Selections: selections,
					Other:      truncateCardField(answer.Other),
				})
			}
		}
	}
	if payload, err := json.Marshal(evt.Output); err == nil {
		if answers, ok := parseUserInteractionAnswers(string(payload), 0); ok {
			ask.Received = true
			asked := make(map[string]bool, len(questions))
			for _, q := range questions {
				asked[strings.ToLower(strings.TrimSpace(q.Header))] = true
			}
			extra := make([]string, 0, len(answers))
			for header := range answers {
				if !asked[strings.ToLower(strings.TrimSpace(header))] {
					extra = append(extra, header)
				}
			}
			sort.Slice(extra, func(i, j int) bool {
				return strings.ToLower(strings.TrimSpace(extra[i])) < strings.ToLower(strings.TrimSpace(extra[j]))
			})
			for _, header := range extra {
				answer := answers[header]
				selections := make([]string, 0, len(answer.Selections))
				for _, s := range answer.Selections {
					if v := truncateCardField(s); v != "" {
						selections = append(selections, v)
					}
				}
				ask.Answers = append(ask.Answers, CardFactsAskAnswer{
					Header:     truncateCardField(header),
					Selections: selections,
					Other:      truncateCardField(answer.Other),
				})
			}
		}
	}
	if len(ask.Questions) == 0 && len(ask.Answers) == 0 {
		return nil
	}
	return ask
}

func buildPermissionsFacts(evt StepEvent) *CardFactsPermissions {
	p := &CardFactsPermissions{
		Status: strings.TrimSpace(stringFromAny(evt.Output["approval_status"])),
		Reason: truncateCardField(stringFromAny(evt.Output["approval_reason"])),
		Scope:  truncateCardField(stringFromAny(evt.Output["scope"])),
	}
	if profile, ok := requestPermissionProfileFromAny(evt.Output["permissions"]); ok {
		p.Permissions = &profile
	}
	if p.Status == "" && p.Reason == "" && p.Permissions == nil && p.Scope == "" {
		return nil
	}
	return p
}

func buildNotesFacts(evt StepEvent) *CardFactsNotes {
	action := strings.ToLower(firstString(evt.Input, "action"))
	if action == "" {
		action = strings.ToLower(firstString(evt.Output, "action"))
	}
	if action == "" {
		action = "append"
	}
	n := &CardFactsNotes{Action: action}
	text := stringFromAny(evt.Input["content"])
	if text == "" {
		text = stringFromAny(evt.Output["content"])
	}
	if text != "" {
		kept, cut := truncateCardText(text, MaxCardFactsContentBytes)
		n.Text, n.Truncated = kept, cut > 0
	}
	return n
}

func buildSkillFacts(evt StepEvent, meta ToolMeta) *CardFactsSkill {
	s := &CardFactsSkill{Name: strings.TrimSpace(meta.SkillName), Path: strings.TrimSpace(meta.SkillPath)}
	if s.Name == "" {
		s.Name = firstString(evt.Input, "name")
	}
	s.Version = meta.SkillVersion
	if s.Name == "" && s.Path == "" && s.Version == 0 {
		return nil
	}
	return s
}

func buildCaptureFacts(evt StepEvent) *CardFactsCapture {
	c := &CardFactsCapture{
		Mode: firstString(evt.Input, "mode"),
		URL:  firstString(evt.Input, "url"),
	}
	if c.Mode == "" && c.URL == "" {
		return nil
	}
	return c
}

// browserExpressionChars is how much of a browser_evaluate expression the card
// quotes: enough to recognise it, short of a wall of JavaScript.
const browserExpressionChars = 80

// buildBrowserFacts reads what the call named: the action, the tab, the
// element or point it addressed, the site it was about (from the URL the
// navigate named or, for the rest, from the URL line the extension reported
// back) and the first characters of an evaluation.
func buildBrowserFacts(evt StepEvent, name string) *CardFactsBrowser {
	b := &CardFactsBrowser{Tool: name}
	b.Action = strings.ToLower(strings.TrimSpace(firstString(evt.Input, "action")))
	if tabID, ok := firstInt(evt.Input, "tab_id"); ok {
		b.TabID = tabID
	}
	switch name {
	case "browser_evaluate":
		b.Expression = browserExpressionQuote(firstString(evt.Input, "expression"))
		b.Site = browserFactsSite(evt)
		return b
	case "browser":
		b.Site = browserFactsSite(evt)
		return b
	}
	if ref := firstString(evt.Input, "ref"); ref != "" {
		b.Target = ref
	} else if x, xok := firstInt(evt.Input, "x"); xok {
		if y, yok := firstInt(evt.Input, "y"); yok {
			b.Target = fmt.Sprintf("(%d, %d)", x, y)
		}
	}
	b.Site = browserFactsSite(evt)
	return b
}

// browserFactsSite is the site a call was about: the URL it named (or the
// domain it cleared), else the URL line the extension's answer starts with.
func browserFactsSite(evt StepEvent) string {
	if url := strings.TrimSpace(firstString(evt.Input, "url")); url != "" {
		return url
	}
	if domain := strings.TrimSpace(firstString(evt.Input, "domain")); domain != "" {
		return "https://" + domain
	}
	for _, line := range strings.Split(rawAnswerText(evt.Output), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "URL: ") {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, "URL: "))
		}
	}
	return ""
}

// browserExpressionQuote is the first browserExpressionChars characters of an
// expression.
func browserExpressionQuote(expression string) string {
	trimmed := strings.TrimSpace(expression)
	runes := []rune(trimmed)
	if len(runes) <= browserExpressionChars {
		return trimmed
	}
	return string(runes[:browserExpressionChars-1]) + "…"
}

func buildBudgetFacts(evt StepEvent) *CardFactsBudget {
	percent, _ := firstInt(evt.Output, "percent_left_before_auto_compact")
	tokens, _ := firstInt(evt.Output, "auto_compact_at_tokens")
	if percent == 0 && tokens == 0 {
		return nil
	}
	return &CardFactsBudget{PercentLeft: percent, AutoCompactAtTokens: tokens}
}

func buildPeersFacts(evt StepEvent, name string) *ReadableAnswer {
	answer, ok := ReadableToolAnswer(name, rawAnswerText(evt.Output), evt.Input)
	if !ok {
		return nil
	}
	return &answer
}

func buildGenericFacts(evt StepEvent, name string) *ReadableAnswer {
	raw := rawAnswerText(evt.Output)
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	if answer, ok := ReadableToolAnswer(name, raw, evt.Input); ok {
		return &answer
	}
	kept, _ := truncateCardText(raw, MaxCardFactsContentBytes)
	return &ReadableAnswer{Text: kept}
}

// readableAnswerFromRaw reads a call's raw answer as the readable rows every
// surface lists — the same reading the live card's answer goes through, taken
// from the tool's own answer rather than from any display body.
func readableAnswerFromRaw(evt StepEvent, name string) (ReadableAnswer, bool) {
	raw := rawAnswerText(evt.Output)
	if strings.TrimSpace(raw) == "" {
		return ReadableAnswer{}, false
	}
	if name == "process" {
		if answer, ok := readProcessAnswer(evt.Input, raw); ok {
			return answer, true
		}
		return ReadableAnswer{}, false
	}
	return ReadToolAnswer(raw)
}

// rawAnswerText is where a tool's answer text sits in a completed step's
// output: the "output" key a string result lands under, or the output map
// itself when the tool returned structured data.
func rawAnswerText(output map[string]any) string {
	if output == nil {
		return ""
	}
	if s, ok := output["output"].(string); ok {
		return s
	}
	if len(output) > 0 {
		if b, err := json.Marshal(output); err == nil {
			return string(b)
		}
	}
	return ""
}

func cardJSONMap(raw string) map[string]any {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var m map[string]any
	if json.Unmarshal([]byte(raw), &m) != nil {
		return nil
	}
	return m
}

// marshalCardFacts bounds a facts document to the budgets and marshals it.
// Every cut is a rebuild into smaller legal facts; the JSON is never cut in
// place, and a rebuild marks the facts truncated and records what was left
// out.
func marshalCardFacts(facts CardFacts) json.RawMessage {
	facts = boundCardFacts(facts)
	if b, ok := cardFactsWithinBudget(facts); ok {
		return b
	}
	// Rebuild smaller, dropping the largest payloads first. Each step keeps
	// the document legal; the omitted byte count grows by what each step left
	// out, so a reader can always tell that facts were shed and how much.
	facts.Truncated = true
	for _, shed := range []func(*CardFacts){
		halveCardFactsPayloads,
		dropCardFactsPayloads,
		dropCardFactsMeta,
		dropCardFactsResult,
	} {
		shed(&facts)
		if b, ok := cardFactsWithinBudget(facts); ok {
			return b
		}
	}
	b, _ := json.Marshal(facts)
	return b
}

func cardFactsWithinBudget(facts CardFacts) (json.RawMessage, bool) {
	b, err := json.Marshal(facts)
	if err != nil || len(b) > MaxCardFactsJSONBytes {
		return nil, false
	}
	return b, true
}

// boundCardFacts caps every field and list. A cut anywhere marks the facts
// truncated; the big payloads record their own cut beside them.
func boundCardFacts(facts CardFacts) CardFacts {
	facts.Tool = truncateCardField(facts.Tool)
	facts.Status = truncateCardField(facts.Status)
	facts.Reason = truncateCardField(facts.Reason)
	facts.Action = truncateCardField(facts.Action)
	facts.Target = truncateCardField(facts.Target)
	facts.Suffix = truncateCardField(facts.Suffix)
	facts.ErrorReason = truncateCardField(facts.ErrorReason)
	keptErr, cutErr := truncateCardText(facts.ErrorText, MaxCardFactsContentBytes)
	if cutErr > 0 {
		facts.ErrorText, facts.Truncated = keptErr, true
	}
	facts.DenyFeedback = truncateCardField(facts.DenyFeedback)
	if facts.Result == nil {
		return facts
	}
	res := facts.Result
	if res.Meta != nil {
		meta := boundToolMeta(*res.Meta, &facts)
		res.Meta = &meta
	}
	if res.File != nil {
		boundCardFile(res.File, &facts)
	}
	if res.Shell != nil {
		boundShellCard(res.Shell, &facts)
	}
	if res.Process != nil {
		*res.Process = boundReadableAnswer(*res.Process, &facts)
	}
	if res.Web != nil {
		boundCardWeb(res.Web, &facts)
	}
	if res.LSP != nil {
		kept, cut := truncateCardText(res.LSP.Text, MaxCardFactsContentBytes)
		if cut > 0 {
			res.LSP.Text, res.LSP.Truncated, facts.Truncated = kept, true, true
		}
		res.LSP.Operation = truncateCardField(res.LSP.Operation)
	}
	if res.Retrieve != nil {
		kept, cut := truncateCardText(res.Retrieve.Text, MaxCardFactsContentBytes)
		if cut > 0 {
			res.Retrieve.Text, res.Retrieve.Truncated, facts.Truncated = kept, true, true
		}
		res.Retrieve.Query = truncateCardField(res.Retrieve.Query)
	}
	if res.Memory != nil {
		*res.Memory = boundReadableAnswer(*res.Memory, &facts)
	}
	if res.Todo != nil {
		if len(res.Todo.Items) > MaxCardFactsItems {
			res.Todo.Items, facts.Truncated = res.Todo.Items[:MaxCardFactsItems], true
		}
		res.Todo.Title = truncateCardField(res.Todo.Title)
		for i := range res.Todo.Items {
			res.Todo.Items[i].Content = truncateCardField(res.Todo.Items[i].Content)
			res.Todo.Items[i].Status = truncateCardField(res.Todo.Items[i].Status)
			res.Todo.Items[i].ID = truncateCardField(res.Todo.Items[i].ID)
		}
	}
	if res.Plan != nil {
		res.Plan.Mode = truncateCardField(res.Plan.Mode)
		res.Plan.PlanFile = truncateCardField(res.Plan.PlanFile)
		res.Plan.Message = truncateCardField(res.Plan.Message)
		res.Plan.HandOffProvider = truncateCardField(res.Plan.HandOffProvider)
		res.Plan.HandOffModel = truncateCardField(res.Plan.HandOffModel)
	}
	if res.Ask != nil {
		boundCardAsk(res.Ask, &facts)
	}
	if res.Permissions != nil {
		res.Permissions.Status = truncateCardField(res.Permissions.Status)
		res.Permissions.Reason = truncateCardField(res.Permissions.Reason)
		res.Permissions.Scope = truncateCardField(res.Permissions.Scope)
		res.Permissions.Permissions = boundRequestPermissions(res.Permissions.Permissions, &facts)
	}
	if res.Notes != nil {
		kept, cut := truncateCardText(res.Notes.Text, MaxCardFactsContentBytes)
		if cut > 0 {
			res.Notes.Text, res.Notes.Truncated, facts.Truncated = kept, true, true
		}
		res.Notes.Action = truncateCardField(res.Notes.Action)
	}
	if res.Skill != nil {
		res.Skill.Name = truncateCardField(res.Skill.Name)
		res.Skill.Path = truncateCardField(res.Skill.Path)
	}
	if res.Capture != nil {
		res.Capture.Mode = truncateCardField(res.Capture.Mode)
		res.Capture.URL = truncateCardField(res.Capture.URL)
	}
	if res.Peers != nil {
		*res.Peers = boundReadableAnswer(*res.Peers, &facts)
	}
	if res.Generic != nil {
		*res.Generic = boundReadableAnswer(*res.Generic, &facts)
	}
	if res.MemoryDetail != nil {
		boundCardMemoryDetail(res.MemoryDetail, &facts)
	}
	if res.Diagnostics != nil {
		boundCardDiagnostics(res.Diagnostics, &facts)
	}
	if res.GenericCard != nil {
		boundCardGeneric(res.GenericCard, &facts)
	}
	return facts
}

func boundCardMemoryDetail(d *CardFactsMemory, facts *CardFacts) {
	d.Path = truncateCardField(d.Path)
	d.NextCursor = truncateCardField(d.NextCursor)
	kept, cut := truncateCardText(d.Content, MaxCardFactsContentBytes)
	if cut > 0 {
		d.Content, facts.Truncated = kept, true
	}
	if len(d.Queries) > MaxCardFactsItems {
		d.Queries, facts.Truncated = d.Queries[:MaxCardFactsItems], true
	}
	if len(d.Entries) > MaxCardFactsItems {
		d.Entries, facts.Truncated = d.Entries[:MaxCardFactsItems], true
	}
	for i := range d.Entries {
		d.Entries[i].Path = truncateCardField(d.Entries[i].Path)
		d.Entries[i].EntryType = truncateCardField(d.Entries[i].EntryType)
	}
	if len(d.Matches) > MaxCardFactsItems {
		d.Matches, facts.Truncated = d.Matches[:MaxCardFactsItems], true
	}
	for i := range d.Matches {
		d.Matches[i].Path = truncateCardField(d.Matches[i].Path)
		kept, cut := truncateCardText(d.Matches[i].Content, MaxCardFactsContentBytes)
		if cut > 0 {
			d.Matches[i].Content, facts.Truncated = kept, true
		}
	}
}

func boundCardDiagnostics(d *CardFactsDiagnostics, facts *CardFacts) {
	if len(d.Items) > MaxCardFactsItems {
		d.Items, facts.Truncated = d.Items[:MaxCardFactsItems], true
	}
	for i := range d.Items {
		d.Items[i].Path = truncateCardField(d.Items[i].Path)
		d.Items[i].Severity = truncateCardField(d.Items[i].Severity)
		d.Items[i].Message = truncateCardField(d.Items[i].Message)
		d.Items[i].Source = truncateCardField(d.Items[i].Source)
		d.Items[i].Code = truncateCardField(d.Items[i].Code)
	}
	if len(d.PendingFiles) > MaxCardFactsItems {
		d.PendingFiles, facts.Truncated = d.PendingFiles[:MaxCardFactsItems], true
	}
}

func boundCardGeneric(g *CardFactsGeneric, facts *CardFacts) {
	g.StdoutPreview = truncateCardFieldString(g.StdoutPreview)
	g.PreviewText = truncateCardFieldString(g.PreviewText)
	g.FullPath = truncateCardField(g.FullPath)
	if g.TurnDiff != nil {
		g.TurnDiff.Path = truncateCardField(g.TurnDiff.Path)
		kept, cut := truncateCardText(g.TurnDiff.UnifiedDiff, MaxCardFactsContentBytes)
		if cut > 0 {
			g.TurnDiff.UnifiedDiff, facts.Truncated = kept, true
		}
	}
	if g.Output != nil {
		g.Output = boundGenericOutput(g.Output)
	}
}

func boundCardFile(f *CardFactsFile, facts *CardFacts) {
	f.Path = truncateCardField(f.Path)
	if f.Rest != nil {
		*f.Rest = boundReadableAnswer(*f.Rest, facts)
	}
	if f.Diff != nil {
		kept, cut := truncateCardText(f.Diff.UnifiedDiff, MaxCardFactsContentBytes)
		if cut > 0 {
			f.Diff.UnifiedDiff, facts.Truncated = kept, true
		}
		f.Diff.Path = truncateCardField(f.Diff.Path)
		f.Diff.Rest = truncateCardField(f.Diff.Rest)
	}
	if len(f.PDFPages) > MaxCardFactsItems {
		f.PDFPages, facts.Truncated = f.PDFPages[:MaxCardFactsItems], true
	}
}

func boundShellCard(card *ShellCard, facts *CardFacts) {
	kept, cut := truncateCardText(card.Stdout, MaxCardFactsContentBytes)
	if cut > 0 {
		card.Stdout, facts.Truncated = kept, true
	}
	kept, cut = truncateCardText(card.Stderr, MaxCardFactsContentBytes)
	if cut > 0 {
		card.Stderr, facts.Truncated = kept, true
	}
	if len(card.Files) > MaxCardFactsItems {
		card.Files, facts.Truncated = card.Files[:MaxCardFactsItems], true
	}
	for i := range card.Files {
		kept, cut := truncateCardText(card.Files[i].UnifiedDiff, MaxCardFactsContentBytes)
		if cut > 0 {
			card.Files[i].UnifiedDiff, facts.Truncated = kept, true
		}
		card.Files[i].Path = truncateCardField(card.Files[i].Path)
		card.Files[i].Verb = truncateCardField(card.Files[i].Verb)
	}
	for i := range card.Notes {
		card.Notes[i] = truncateCardField(card.Notes[i])
	}
}

func boundCardWeb(w *CardFactsWeb, facts *CardFacts) {
	w.URL = truncateCardField(w.URL)
	w.FinalURL = truncateCardField(w.FinalURL)
	w.Query = truncateCardField(w.Query)
	w.ContentType = truncateCardField(w.ContentType)
	w.Error = truncateCardField(w.Error)
	if len(w.Results) > MaxCardFactsItems {
		w.Results, facts.Truncated, w.Truncated = w.Results[:MaxCardFactsItems], true, true
	}
	for i := range w.Results {
		w.Results[i].Title = truncateCardField(w.Results[i].Title)
		w.Results[i].URL = truncateCardField(w.Results[i].URL)
		w.Results[i].Snippet = truncateCardField(w.Results[i].Snippet)
		w.Results[i].Published = truncateCardField(w.Results[i].Published)
	}
	if w.Text != "" {
		kept, omitted := truncateCardContent(w.Text, MaxCardFactsContentBytes)
		if omitted > 0 {
			w.Text, w.Truncated, w.OmittedBytes, facts.Truncated = kept, true, omitted, true
		}
	}
}

func boundCardAsk(ask *CardFactsAsk, facts *CardFacts) {
	if len(ask.Questions) > MaxCardFactsItems {
		ask.Questions, facts.Truncated = ask.Questions[:MaxCardFactsItems], true
	}
	if len(ask.Answers) > MaxCardFactsItems {
		ask.Answers, facts.Truncated = ask.Answers[:MaxCardFactsItems], true
	}
	for i := range ask.Questions {
		ask.Questions[i].Header = truncateCardField(ask.Questions[i].Header)
		ask.Questions[i].Question = truncateCardField(ask.Questions[i].Question)
		if len(ask.Questions[i].Options) > MaxCardFactsItems {
			ask.Questions[i].Options, facts.Truncated = ask.Questions[i].Options[:MaxCardFactsItems], true
		}
		for j := range ask.Questions[i].Options {
			ask.Questions[i].Options[j] = truncateCardField(ask.Questions[i].Options[j])
		}
	}
	for i := range ask.Answers {
		ask.Answers[i].Header = truncateCardField(ask.Answers[i].Header)
		ask.Answers[i].Other = truncateCardField(ask.Answers[i].Other)
		if len(ask.Answers[i].Selections) > MaxCardFactsItems {
			ask.Answers[i].Selections, facts.Truncated = ask.Answers[i].Selections[:MaxCardFactsItems], true
		}
		for j := range ask.Answers[i].Selections {
			ask.Answers[i].Selections[j] = truncateCardField(ask.Answers[i].Selections[j])
		}
	}
}

func boundReadableAnswer(answer ReadableAnswer, facts *CardFacts) ReadableAnswer {
	if len(answer.Rows) > MaxCardFactsItems {
		answer.Rows, facts.Truncated = answer.Rows[:MaxCardFactsItems], true
	}
	for i := range answer.Rows {
		answer.Rows[i].Label = truncateCardField(answer.Rows[i].Label)
		answer.Rows[i].Value = truncateCardField(answer.Rows[i].Value)
	}
	if text := answer.Text; text != "" {
		kept, _ := truncateCardText(text, MaxCardFactsContentBytes)
		if kept != text {
			answer.Text, facts.Truncated = kept, true
		}
	}
	if note := answer.Note; note != "" {
		answer.Note = truncateCardField(note)
	}
	if len(answer.Peers) > MaxCardFactsItems {
		answer.Peers, facts.Truncated = answer.Peers[:MaxCardFactsItems], true
	}
	for i := range answer.Peers {
		answer.Peers[i].Name = truncateCardField(answer.Peers[i].Name)
		answer.Peers[i].Ref = truncateCardField(answer.Peers[i].Ref)
		answer.Peers[i].Task = truncateCardField(answer.Peers[i].Task)
		answer.Peers[i].Display = truncateCardField(answer.Peers[i].Display)
	}
	if send := answer.Send; send != nil {
		send.Message = truncateCardField(send.Message)
		send.To = truncateCardField(send.To)
		send.Status = truncateCardField(send.Status)
		send.PeerStatus = truncateCardField(send.PeerStatus)
		send.Hint = truncateCardField(send.Hint)
	}
	if len(answer.Models) > MaxCardFactsItems {
		answer.Models, facts.Truncated = answer.Models[:MaxCardFactsItems], true
	}
	for i := range answer.Models {
		answer.Models[i].Provider = truncateCardField(answer.Models[i].Provider)
		answer.Models[i].Model = truncateCardField(answer.Models[i].Model)
		answer.Models[i].DefaultEffort = truncateCardField(answer.Models[i].DefaultEffort)
	}
	return answer
}

func boundRequestPermissions(profile *safety.RequestPermissionProfile, facts *CardFacts) *safety.RequestPermissionProfile {
	if profile == nil {
		return nil
	}
	capEntries := func(paths []string) []string {
		if len(paths) > MaxCardFactsItems {
			facts.Truncated = true
			return paths[:MaxCardFactsItems]
		}
		return paths
	}
	if profile.FileSystem != nil {
		for i, p := range profile.FileSystem.Read {
			profile.FileSystem.Read[i] = truncateCardField(p)
		}
		for i, p := range profile.FileSystem.Write {
			profile.FileSystem.Write[i] = truncateCardField(p)
		}
		profile.FileSystem.Read = capEntries(profile.FileSystem.Read)
		profile.FileSystem.Write = capEntries(profile.FileSystem.Write)
	}
	return profile
}

// boundToolMeta caps the shared meta the facts carry: its strings, its input
// and its lists.
func boundToolMeta(meta ToolMeta, facts *CardFacts) ToolMeta {
	meta.ToolName = truncateCardField(meta.ToolName)
	meta.Status = truncateCardField(meta.Status)
	meta.Purpose = truncateCardField(meta.Purpose)
	meta.Invocation = truncateCardField(meta.Invocation)
	meta.DenyFeedback = truncateCardField(meta.DenyFeedback)
	meta.AgentID = truncateCardField(meta.AgentID)
	meta.AgentType = truncateCardField(meta.AgentType)
	meta.AgentKind = truncateCardField(meta.AgentKind)
	meta.Category = truncateCardField(meta.Category)
	meta.SkillName = truncateCardField(meta.SkillName)
	meta.SkillPath = truncateCardField(meta.SkillPath)
	meta.PreviewKind = truncateCardField(meta.PreviewKind)
	meta.PreviewPath = truncateCardField(meta.PreviewPath)
	meta.PreviewMIME = truncateCardField(meta.PreviewMIME)
	if len(meta.Input) > 0 {
		meta.Input = boundCardFactsInput(meta.Input, facts)
	}
	if len(meta.Deliverables) > MaxCardFactsItems {
		meta.Deliverables, facts.Truncated = meta.Deliverables[:MaxCardFactsItems], true
	}
	for i := range meta.Deliverables {
		meta.Deliverables[i].Title = truncateCardField(meta.Deliverables[i].Title)
		meta.Deliverables[i].Name = truncateCardField(meta.Deliverables[i].Name)
		meta.Deliverables[i].RelPath = truncateCardField(meta.Deliverables[i].RelPath)
	}
	if call := meta.SubagentCall; call != nil {
		if len(call.Tasks) > MaxCardFactsItems {
			call.Tasks, facts.Truncated = call.Tasks[:MaxCardFactsItems], true
		}
		for i := range call.Tasks {
			call.Tasks[i].Title = truncateCardField(call.Tasks[i].Title)
			call.Tasks[i].Error = truncateCardField(call.Tasks[i].Error)
			call.Tasks[i].Key = truncateCardField(call.Tasks[i].Key)
			call.Tasks[i].AgentType = truncateCardField(call.Tasks[i].AgentType)
		}
	}
	return meta
}

// boundCardFactsInput rebuilds an over-budget call input into smaller legal
// facts: each string value is cut to the field cap, and the largest values are
// dropped last until the whole input fits. The JSON is never cut in place.
func boundCardFactsInput(input map[string]any, facts *CardFacts) map[string]any {
	if withinBytes(input, MaxCardFactsInputBytes) {
		return input
	}
	facts.Truncated = true
	rebuilt := make(map[string]any, len(input))
	for key, value := range input {
		rebuilt[key] = cardInputValue(value)
	}
	if withinBytes(rebuilt, MaxCardFactsInputBytes) {
		return rebuilt
	}
	keys := make([]string, 0, len(rebuilt))
	for key := range rebuilt {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for i := 0; i < len(keys); i++ {
		delete(rebuilt, keys[len(keys)-1-i])
		if len(rebuilt) == 0 || withinBytes(rebuilt, MaxCardFactsInputBytes) {
			break
		}
	}
	return rebuilt
}

// cardInputValue folds one input value into a bounded fact: scalars stay,
// strings are cut to the field cap, and anything structured becomes the
// bounded JSON text of itself.
func cardInputValue(value any) any {
	switch v := value.(type) {
	case nil, bool, int, int32, int64, float32, float64, json.Number:
		return v
	case string:
		kept, _ := truncateCardText(v, MaxCardFactsFieldBytes)
		return kept
	default:
		b, err := json.Marshal(v)
		if err != nil {
			kept, _ := truncateCardText(fmt.Sprintf("%v", v), MaxCardFactsFieldBytes)
			return kept
		}
		kept, _ := truncateCardText(string(b), MaxCardFactsFieldBytes)
		return kept
	}
}

func withinBytes(v any, max int) bool {
	b, err := json.Marshal(v)
	return err == nil && len(b) <= max
}

// halveCardFactsPayloads halves every big payload once — the first rung of the
// total-budget ladder, before whole payloads are dropped.
func halveCardFactsPayloads(facts *CardFacts) {
	if facts.Result == nil {
		return
	}
	res := facts.Result
	halve := func(s string) string {
		kept, _ := truncateCardText(s, len(s)/2)
		return kept
	}
	if res.File != nil && res.File.Content != "" {
		before := len(res.File.Content)
		res.File.Content = halve(res.File.Content)
		res.File.Truncated = true
		facts.OmittedBytes += before - len(res.File.Content)
	}
	if res.Shell != nil {
		if res.Shell.Stdout != "" {
			before := len(res.Shell.Stdout)
			res.Shell.Stdout = halve(res.Shell.Stdout)
			facts.OmittedBytes += before - len(res.Shell.Stdout)
		}
		if res.Shell.Stderr != "" {
			before := len(res.Shell.Stderr)
			res.Shell.Stderr = halve(res.Shell.Stderr)
			facts.OmittedBytes += before - len(res.Shell.Stderr)
		}
	}
	if res.Web != nil && res.Web.Text != "" {
		before := len(res.Web.Text)
		res.Web.Text = halve(res.Web.Text)
		res.Web.Truncated = true
		facts.OmittedBytes += before - len(res.Web.Text)
	}
	if res.LSP != nil && res.LSP.Text != "" {
		res.LSP.Text = halve(res.LSP.Text)
		res.LSP.Truncated = true
	}
	if res.Retrieve != nil && res.Retrieve.Text != "" {
		res.Retrieve.Text = halve(res.Retrieve.Text)
		res.Retrieve.Truncated = true
	}
	if res.Memory != nil && res.Memory.Text != "" {
		res.Memory.Text = halve(res.Memory.Text)
	}
	if res.Notes != nil && res.Notes.Text != "" {
		res.Notes.Text = halve(res.Notes.Text)
		res.Notes.Truncated = true
	}
	if res.Generic != nil && res.Generic.Text != "" {
		res.Generic.Text = halve(res.Generic.Text)
	}
}

// dropCardFactsPayloads drops every result payload, keeping the card's
// identity and the meta. Facts that lose their payload say so, and account
// for the bytes they left out.
func dropCardFactsPayloads(facts *CardFacts) {
	if facts.Result == nil {
		return
	}
	res := facts.Result
	if res.File != nil && res.File.Content != "" {
		facts.OmittedBytes += len(res.File.Content)
	}
	if res.Shell != nil {
		facts.OmittedBytes += len(res.Shell.Stdout) + len(res.Shell.Stderr)
		for _, f := range res.Shell.Files {
			facts.OmittedBytes += len(f.UnifiedDiff)
		}
	}
	if res.Web != nil {
		facts.OmittedBytes += len(res.Web.Text)
	}
	if res.Generic != nil {
		facts.OmittedBytes += len(res.Generic.Text)
	}
	res.File = nil
	res.Shell = nil
	res.Process = nil
	res.Web = nil
	res.LSP = nil
	res.Retrieve = nil
	res.Memory = nil
	res.Todo = nil
	res.Plan = nil
	res.Ask = nil
	res.Permissions = nil
	res.Notes = nil
	res.Skill = nil
	res.Capture = nil
	res.Budget = nil
	res.Peers = nil
	res.Generic = nil
}

func dropCardFactsMeta(facts *CardFacts) {
	if facts.Result != nil {
		facts.Result.Meta = nil
	}
}

func dropCardFactsResult(facts *CardFacts) {
	facts.Result = nil
}

// truncateCardField caps one scalar field at MaxCardFactsFieldBytes, cutting
// on a rune boundary.
func truncateCardField(s string) string {
	kept, _ := truncateCardText(s, MaxCardFactsFieldBytes)
	return kept
}

// truncateCardText cuts s to at most max bytes on a rune boundary and reports
// how many bytes were left out.
func truncateCardText(s string, max int) (string, int) {
	if len(s) <= max {
		return s, 0
	}
	if max <= 0 {
		return "", len(s)
	}
	cut := max
	for cut > 0 && !isRuneStart(s[cut]) {
		cut--
	}
	return s[:cut], len(s) - cut
}

// truncateCardContent is truncateCardText for the content budget; it reports
// the omitted byte count a branch records beside its truncated flag.
func truncateCardContent(s string, max int) (string, int) {
	return truncateCardText(s, max)
}

func isRuneStart(b byte) bool {
	return b&0xC0 != 0x80
}
