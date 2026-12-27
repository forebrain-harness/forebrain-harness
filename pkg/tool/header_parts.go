package tool

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
)

// HeaderParts is a card header in its four parts, for a surface that lays the
// header out itself (the web): the action ("Read", "Running", "Failed to run"),
// what it acted on, the suffix ("lines 2-101", "matching “x”", an MCP call's
// input summary) and — apart from the suffix — the duration ("0.3s", or the
// running "12s"). DisplayParts joins the duration back into the suffix.
type HeaderParts struct {
	Action   string `json:"action"`
	Target   string `json:"target,omitempty"`
	Suffix   string `json:"suffix,omitempty"`
	Duration string `json:"duration,omitempty"`
}

// DisplayHeaderParts is DisplayParts with the duration kept apart.
func DisplayHeaderParts(f DisplayFrame, cwd string) HeaderParts {
	summary := strings.TrimSpace(f.Summary)
	title := strings.TrimSpace(f.Title)
	if title == "" {
		return HeaderParts{}
	}
	meta := f.Meta
	lower := strings.ToLower(title)
	var action, target, suffix string

	isRunning := hdrStatus(f, "running")
	isPending := (hdrStatus(f, "running") || hdrStatus(f, "awaiting approval"))
	isFailed := hdrStatus(f, "failed")
	isDenied := hdrStatus(f, "denied")
	isCanceled := hdrStatus(f, "canceled")
	durationStatus := strings.ToLower(strings.TrimSpace(meta.Status))
	isCompleted := durationStatus == "completed" || (durationStatus == "" && f.Final && !isFailed && !isDenied && !isCanceled)

	filePath := FilePathFromToolMeta(meta)
	if filePath == "" {
		filePath = f.FilePath
	}
	displayP := ""
	if filePath != "" {
		displayP = DisplayPath(filePath, cwd)
	}

	switch {
	case SkillCardStatus(f) != "":
		// The three reachable Skill states own their header. Loading says what
		// is happening; the terminal states name the skill and let the shared
		// tail below append the real duration. Everything else about this frame
		// is ordinary tool rendering.
		target = strings.TrimSpace(meta.SkillName)
		if SkillCardStatus(f) == "loading" {
			action = "Loading skill"
		} else {
			action = "Skill"
		}

	// --- Filesystem ---
	case lower == "read_file" || lower == "read":
		if isFailed {
			action = "Failed to " + FailedActionPhrase(lower)
		} else if isRunning || isPending {
			action = "Reading"
		} else {
			action = "Read"
		}
		target = displayP
		if isCompleted {
			if lo, hi, ok := ReadFileDisplayLineRange(meta); ok {
				suffix = fmt.Sprintf("lines %d-%d", lo, hi)
			}
		}

	case lower == "edit_file":
		if isFailed {
			action = "Failed to " + FailedActionPhrase(lower)
		} else if isRunning || isPending {
			action = "Editing"
		} else {
			action = "Edited"
		}
		target = displayP

	case lower == "write_file":
		if isFailed {
			action = "Failed to " + FailedActionPhrase(lower)
		} else if isRunning || isPending {
			action = "Writing"
		} else {
			_, deleted, ok := TurnDiffStats(f.Content)
			if ok {
				if deleted > 0 {
					action = "Wrote"
				} else {
					action = "Created"
				}
			} else {
				action = "Created"
			}
		}
		target = displayP

	case lower == "request_permissions":
		if isFailed {
			action = "Failed to request permissions"
		} else if isDenied {
			action = "Permission request denied"
		} else if isCanceled {
			action = "Permission request canceled"
		} else if isRunning || isPending {
			action = "Requesting permissions"
		} else {
			action = "Requested permissions"
		}

	// --- Shell ---
	case lower == "shell":
		if isFailed {
			action = "Failed to " + FailedActionPhrase(lower)
		} else if isRunning || isPending {
			action = "Running"
		} else {
			action = "Ran"
		}
		target = InputString(meta, "command")
		if target == "" {
			// The summary joins its command and its details with a space, so
			// the invocation is the only place that still holds the command
			// alone. A row that kept neither falls back to the summary.
			target = strings.TrimSpace(meta.Invocation)
		}
		if target == "" {
			target = extractShellCommand(summary)
		}

	// --- Process ---
	// The header names what the call acts on: the command a start runs, the
	// command a wait or kill drives, the process id a log drives, the registry a
	// list reads. A head that named only the tool left the user watching a timer
	// for minutes, unable to tell which command it ran.
	case lower == "process":
		act := strings.ToLower(strings.TrimSpace(InputString(meta, "action")))
		// id is a JSON number in Input (wait/log/kill require it). ToolMeta has
		// no Output field, so the facts a card needs ride Input: the engine
		// resolves the id when it dispatches a wait or kill and every live delta
		// repeats the action and the command, so the head can name them while
		// the call still runs.
		id := intFromAny(meta.Input["id"])
		proc := "process"
		if id > 0 {
			proc = fmt.Sprintf("process #%d", id)
		}
		switch act {
		case "start":
			target = InputString(meta, "command")
			if target == "" {
				target = strings.TrimSpace(meta.Invocation)
			}
			// A start that carries a readiness wait blocks this call until the
			// process is ready, so its head may not claim it returned at once:
			// a 4m48s readiness poll read as "Started background process" and
			// told the reader the opposite of what the call was doing (owner
			// 2026-11-24). While it waits it says what it is waiting for.
			if waitMode := strings.TrimSpace(InputString(meta, "wait")); waitMode != "" {
				if isFailed {
					action = "Failed to wait for"
				} else if isRunning || isPending {
					action = "Waiting for"
				} else {
					action = "Waited for"
				}
				suffix = "to be ready"
			} else {
				// The head has to say the command keeps running after the call:
				// the shell tool's card is the foreground one ("Ran <cmd>"), and
				// this word is the only thing that tells the two apart (owner
				// 2026-11-24).
				if isFailed {
					action = "Failed to start background process"
				} else if isRunning || isPending {
					action = "Starting background process"
				} else {
					action = "Started background process"
				}
			}
		case "wait":
			if isFailed {
				action = "Failed to wait for"
			} else if isRunning || isPending {
				action = "Waiting for"
			} else {
				action = "Waited for"
			}
			target = proc
			if cmd := InputString(meta, "command"); cmd != "" {
				// The command this call drives: the engine resolves the id when
				// it dispatches, and every live delta repeats the facts, so a
				// running card names its command too. A call this state cannot
				// resolve keeps its id rather than guessing.
				target = cmd
			}
		case "log":
			// A log card borrows no verb from another tool: "Read process #3
			// log" is what a read_file card says, and the reader could not
			// tell the two apart (owner 2026-11-24). The Chinese word puts the
			// process inside the sentence through HEADER_TARGET_SLOT. The
			// command is what the reader is looking at the output of, so it
			// names the target the way a wait or kill does.
			if isFailed {
				action = "Failed to read log of"
			} else if isRunning || isPending {
				action = "Reading log of"
			} else {
				action = "Read log of"
			}
			target = proc
			if cmd := InputString(meta, "command"); cmd != "" {
				// The engine resolves the id when it dispatches, and every live
				// delta repeats the facts, so the head names the command too. A
				// call this state cannot resolve keeps its id rather than
				// guessing.
				target = cmd
			}
		case "kill":
			if isFailed {
				action = "Failed to kill"
			} else if isRunning || isPending {
				action = "Killing"
			} else {
				action = "Killed"
			}
			target = proc
			if cmd := InputString(meta, "command"); cmd != "" {
				// The command this call drives: the engine resolves the id when
				// it dispatches, and every live delta repeats the facts, so a
				// running card names its command too. A call this state cannot
				// resolve keeps its id rather than guessing.
				target = cmd
			}
		case "list":
			// The verb carries the object (like peer_list's "Listed agents"), so
			// the Chinese head reads "已列出进程" instead of "已列出 processes".
			if isFailed {
				action = "Failed to list processes"
			} else if isRunning || isPending {
				action = "Listing processes"
			} else {
				action = "Listed processes"
			}
		default:
			// An action this build does not name keeps a process word rather
			// than the tool-fallback "Called process": the card still says
			// what kind of call it was.
			if isFailed {
				action = "Failed to manage background process"
			} else if isRunning || isPending {
				action = "Managing background process"
			} else {
				action = "Managed background process"
			}
			// The verb names the family, so a command still names what the
			// reader is watching without repeating "process"; an unresolved
			// call keeps the id it named.
			if cmd := InputString(meta, "command"); cmd != "" {
				target = cmd
			} else if id > 0 {
				target = fmt.Sprintf("#%d", id)
			}
		}

	// --- Capture ---
	// "capture" is the tool's name, not what happened: the head names the
	// mode in a reader's words — the screen, part of it, or a page — and a
	// page capture names the URL it loaded.
	case lower == "capture":
		mode := strings.ToLower(strings.TrimSpace(InputString(meta, "mode")))
		switch mode {
		case "screen":
			if isFailed {
				action = "Failed to capture screen"
			} else if isRunning || isPending {
				action = "Capturing screen"
			} else {
				action = "Captured screen"
			}
		case "region":
			if isFailed {
				action = "Failed to capture part of the screen"
			} else if isRunning || isPending {
				action = "Capturing part of the screen"
			} else {
				action = "Captured part of the screen"
			}
		case "browser":
			if isFailed {
				action = "Failed to capture page"
			} else if isRunning || isPending {
				action = "Capturing page"
			} else {
				action = "Captured page"
			}
			target = InputString(meta, "url")
		default:
			if isFailed {
				action = "Failed to take a screenshot"
			} else if isRunning || isPending {
				action = "Taking a screenshot"
			} else {
				action = "Took a screenshot"
			}
		}

	// --- Web ---
	case lower == "web_fetch" || lower == "webfetch":
		if isFailed {
			action = "Failed to " + FailedActionPhrase(lower)
		} else if isRunning || isPending {
			action = "Fetching"
		} else {
			action = "Fetched"
		}
		if u := InputString(meta, "url"); u != "" {
			target = u
		}

	case lower == "web_search" || lower == "websearch":
		if isFailed {
			action = "Failed to " + FailedActionPhrase(lower)
		} else if isRunning || isPending {
			action = "Searching"
		} else {
			action = "Searched"
		}
		if q := InputString(meta, "query"); q != "" {
			target = q
		}

	case lower == "lsp":
		if isFailed {
			action = "Failed to " + FailedActionPhrase(lower)
		} else if isRunning || isPending {
			action = "Looking up"
		} else {
			action = "Looked up"
		}
		target = InputString(meta, "operation")
		qualifier := ""
		if symbol := InputString(meta, "symbol"); symbol != "" {
			qualifier = symbol
		} else if query := InputString(meta, "query"); query != "" {
			qualifier = query
		} else if p := InputString(meta, "file_path"); p != "" {
			qualifier = DisplayPath(p, cwd)
			if line, ok := InputInt(meta, "line"); ok && line > 0 {
				qualifier = fmt.Sprintf("%s:%d", qualifier, line)
			}
		}
		switch {
		case target != "" && qualifier != "":
			target = target + " " + qualifier
		case qualifier != "":
			target = qualifier
		}

	case lower == "retrieve_output":
		switch {
		case isFailed:
			action = "Failed to retrieve saved output"
		case isDenied:
			action = "Output retrieval denied"
		case isCanceled:
			action = "Output retrieval canceled"
		case InputString(meta, "query") != "" && (isRunning || isPending):
			action = "Searching saved output"
		case InputString(meta, "query") != "":
			action = "Searched saved output"
		case isRunning || isPending:
			action = "Retrieving saved output"
		default:
			action = "Retrieved saved output"
		}
		if id, ok := InputInt(meta, "id"); ok && id > 0 {
			target = fmt.Sprintf("#%d", id)
		}
		if query := strings.Join(strings.Fields(InputString(meta, "query")), " "); query != "" {
			suffix = "matching “" + TruncateForDisplay(query, 72) + "”"
		} else if lines := strings.TrimSpace(InputString(meta, "lines")); lines != "" {
			suffix = "lines " + TruncateForDisplay(lines, 32)
		}

	// --- Session ---
	case lower == "session_todo":
		if isFailed {
			action = "Failed to " + FailedActionPhrase(lower)
		} else if isRunning || isPending {
			action = "Updating todo"
		} else {
			action = "Todo"
		}

	case lower == "enter_plan_mode":
		if isFailed {
			action = "Failed to " + FailedActionPhrase(lower)
		} else if isRunning || isPending {
			action = "Entering plan mode"
		} else {
			action = "Entered plan mode"
		}

	case lower == "exit_plan_mode":
		// No running/pending title on purpose: the gate's wait paints no card
		// on any surface (ToolStepHoldsNoCard, enforced where the tool
		// message enters the reducer), so no frame can arrive asking for one.
		// The settled states are all that can render.
		if isDenied {
			action = "Kept planning"
		} else if isFailed {
			action = "Failed to " + FailedActionPhrase(lower)
		} else if meta.PlanOnly {
			action = "Kept the plan"
		} else {
			action = "Exited plan mode"
		}

	case lower == "memories_add_ad_hoc_note":
		switch {
		case isFailed:
			action = "Failed to save memory note"
		case isDenied:
			action = "Memory note save denied"
		case isCanceled:
			action = "Memory note save canceled"
		case isRunning || isPending:
			action = "Saving memory note"
		default:
			action = "Saved memory note"
		}
		target = InputString(meta, "filename")
		// A saved note is named by the path it is stored at — the path it is
		// read back by — so a reader is never left guessing where it lives. The
		// states that wrote nothing keep the bare filename rather than claiming
		// a location on disk.
		if target != "" && action == "Saved memory note" {
			target = memory.AdHocNotePath(target)
		}

	// A memory query that the user denied or dismissed never touched the store,
	// so these cases name the refused action rather than falling through to the
	// past tense ("Read memory MEMORY.md") that claims it happened.
	case lower == "memories_list":
		switch {
		case isFailed:
			action = "Failed to " + FailedActionPhrase(lower)
		case isDenied:
			action = "Memory listing denied"
		case isCanceled:
			action = "Memory listing canceled"
		case isRunning || isPending:
			action = "Listing memories"
		default:
			action = "Listed memories"
		}
		target = DisplayLine(InputString(meta, "path"))

	case lower == "memories_read":
		switch {
		case isFailed:
			action = "Failed to " + FailedActionPhrase(lower)
		case isDenied:
			action = "Memory read denied"
		case isCanceled:
			action = "Memory read canceled"
		case isRunning || isPending:
			action = "Reading memory"
		default:
			action = "Read memory"
		}
		target = DisplayLine(InputString(meta, "path"))
		if isCompleted {
			if lo, hi, ok := MemoryReadLineRange(meta.Input); ok {
				suffix = fmt.Sprintf("lines %d-%d", lo, hi)
			}
		}

	case lower == "memories_search":
		switch {
		case isFailed:
			action = "Failed to " + FailedActionPhrase(lower)
		case isDenied:
			action = "Memory search denied"
		case isCanceled:
			action = "Memory search canceled"
		case isRunning || isPending:
			action = "Searching memories"
		default:
			action = "Searched memories"
		}
		// The queries are the call. They are shown in full and the header wraps;
		// where it looked rides in the suffix, so "in MEMORY.md" stays legible
		// next to a long query list, and a search of the whole store shows no
		// scope.
		target = DisplayLine(MemorySearchQueryLabel(meta.Input))
		suffix = DisplayLine(MemorySearchScopeLabel(meta.Input))

	case IsMemoryCitationTool(lower):
		// The structured citation channel's head is one fixed action word in
		// every state — counts are never part of it — and the subject names
		// what was used. The card facts (which read only the validator's
		// valid entries) word every real card; this derivation is the
		// no-facts fallback a legacy row would take.
		action = MemoryCitationCardAction
		target, suffix = memoryCitationFallbackHead(meta.Input)

	case lower == "intermediate_tool":
		action = intermediateNotesAction(meta, isFailed, isRunning || isPending)

	case lower == "user_interaction":
		if isDenied {
			// Claude Code's declined ask head: the sentence says what happened,
			// and the body lists what was asked.
			action = "User declined to answer questions"
		} else if isFailed {
			action = "Failed to " + FailedActionPhrase(lower)
		} else if isRunning || isPending {
			action = "Asking user"
		} else {
			action = "Asked user"
		}
		// The header carries the verb alone; what was asked is the body's
		// business (the engine pairs each question with its answer).

	case lower == "present_files":
		// The delivery card is its head alone (ToolStepHeadOnly): the verb
		// says what happened to the files and the target names them — the
		// first one and how many follow. Where they are listed and opened is
		// the turn's deliverables group, so the head never carries them in
		// full. "Presented" was the tool's own name, not what a reader would
		// call it; a delivery is.
		if isFailed {
			action = "Failed to " + FailedActionPhrase(lower)
		} else if isRunning || isPending {
			action = "Delivering"
		} else {
			action = "Delivered"
		}
		target = presentFilesHeaderTarget(meta.Input)

	// --- Peers ---
	case lower == "peer_send":
		// A message card reads as a sentence, so the recipient is what the verb
		// needs. A call that named no recipient — the engine refuses it and the
		// card is a failure — drops the prepositional tail instead of ending on
		// "to " with nothing after it. The message itself is the card's body.
		hasTo := strings.TrimSpace(InputString(meta, "to")) != ""
		switch {
		case isFailed && hasTo:
			action = "Could not send a message to"
		case isFailed:
			action = "Could not send a message"
		case (isRunning || isPending) && hasTo:
			action = "Sending a message to"
		case isRunning || isPending:
			action = "Sending a message"
		case hasTo:
			action = "Sent a message to"
		default:
			action = "Sent a message"
		}
		target = InputString(meta, "to")

	case lower == "peer_list":
		// No target: the call has no arguments, so the head is the verb alone.
		if isFailed {
			action = "Failed to list agents"
		} else if isRunning || isPending {
			action = "Listing agents"
		} else {
			action = "Listed agents"
		}

	case lower == "list_usable_models":
		// No target either: the answer's rows are the card body's business.
		if isFailed {
			action = "Failed to list usable models"
		} else if isRunning || isPending {
			action = "Listing usable models"
		} else {
			action = "Listed usable models"
		}

	case lower == "context_budget":
		// The gauge takes no arguments and its two numbers are the body's
		// business, so the head is the verb alone — never the bare tool name.
		if isFailed {
			action = "Failed to " + FailedActionPhrase(lower)
		} else if isRunning || isPending {
			action = "Checking context budget"
		} else {
			action = "Checked context budget"
		}

	// --- Subagents ---
	// A subagent_* call draws its own card (the subagent card); these words
	// are the shared header's own so a row that reaches it still reads as a
	// sentence instead of the generic "Called subagent_run".
	case lower == "subagent_run" || lower == "subagent_fanout":
		action = headerStateAction(isFailed, isRunning || isPending,
			"Ran subagents", "Running subagents", "Failed to run subagents")
	case lower == "subagent_send":
		action = headerStateAction(isFailed, isRunning || isPending,
			"Started background subagent", "Starting background subagent", "Failed to start background subagent")
	case lower == "subagent_continue":
		action = headerStateAction(isFailed, isRunning || isPending,
			"Continued subagent", "Continuing subagent", "Failed to continue subagent")
	case lower == "subagent_status":
		action = headerStateAction(isFailed, isRunning || isPending,
			"Checked subagent", "Checking subagent", "Failed to check subagent")
	case lower == "subagent_wait":
		action = headerStateAction(isFailed, isRunning || isPending,
			"Waited for subagent", "Waiting for subagent", "Failed to wait for subagent")
	case lower == "subagent_close":
		action = headerStateAction(isFailed, isRunning || isPending,
			"Stopped subagent", "Stopping subagent", "Failed to stop subagent")
	case lower == "subagent_list":
		action = headerStateAction(isFailed, isRunning || isPending,
			"Listed subagents", "Listing subagents", "Failed to list subagents")

	case lower == "skill":
		// SkillCardStatus owns a skill card that carries its name and source.
		// A call that never got that far (a validation refusal, a legacy row)
		// still says what happened rather than falling to "Called skill".
		action = headerStateAction(isFailed, isRunning || isPending,
			"Loaded skill", "Loading skill", "Failed to load skill")
		target = strings.TrimSpace(meta.SkillName)
		if target == "" {
			target = InputString(meta, "name")
		}

	case lower == "apply_patch":
		action = headerStateAction(isFailed, isRunning || isPending,
			"Applied patch", "Applying patch", "Failed to apply patch")

	// --- Browser (plans 547/550) ---
	// The three browser tools act on the user's own browser, so their heads say
	// so: a row that only read "Called browser_act" would name the tool instead
	// of the thing it did.
	case lower == "browser":
		action = headerStateAction(isFailed, isRunning || isPending,
			"Read the browser", "Reading the browser", "Failed to read the browser")
	case lower == "browser_act":
		action = headerStateAction(isFailed, isRunning || isPending,
			"Acted in the browser", "Acting in the browser", "Failed to act in the browser")
	case lower == "browser_evaluate":
		action = headerStateAction(isFailed, isRunning || isPending,
			"Evaluated in the page", "Evaluating in the page", "Failed to evaluate in the page")

	// --- MCP ---
	case strings.HasPrefix(lower, "mcp__"):
		action = "MCP"
		if display, ok := McpToolDisplayName(title); ok {
			target = display
		}
		suffix = MCPToolInputSummary(meta.Input)
	case lower == "skill_publish":
		// A publish card speaks of the skill, never of the tool. The name is
		// the call's own input in every state (a failure's Output is empty);
		// the version is a fact the meta projects from the output.
		switch {
		case isFailed:
			action = "Could not publish skill"
		case hdrStatus(f, "awaiting approval"):
			action = "Asking to publish skill"
		case isRunning:
			action = "Publishing skill"
		default:
			action = "Published skill"
			if v := meta.SkillVersion; v > 0 {
				suffix = "v" + strconv.Itoa(v)
			}
		}
		target = InputString(meta, "name")
	default:
		// A tool this build has no words for — in practice a row another
		// agent recorded, brought in by /migrate — is named by what happened
		// to it and by its own name: a card head reads as a sentence the
		// surface can word ("已调用 SendMessage") instead of a bare
		// identifier, and the name itself is never translated, because it is
		// another tool's identity, not one of ours.
		switch {
		case isFailed:
			action = "Failed to call"
		case isRunning || isPending:
			action = "Calling"
		default:
			action = "Called"
		}
		if name := strings.TrimSpace(title); name != "" {
			target = name
		} else {
			target = defaultToolInvocationTarget(title, meta)
		}
	}

	if isCanceled && !toolStatesOwnCanceledLabel(lower) {
		action = "Canceled"
		suffix = ""
	}
	if isDenied && !toolStatesOwnDeniedLabel(lower) {
		action = "Denied"
		suffix = ""
	}

	// Append the executor-supplied duration for terminal states that represent an
	// actual execution. Pending, denied, and canceled cards intentionally omit it.
	duration := ""
	if !isRunning && !isPending && !isDenied && !isCanceled && (isFailed || isCompleted) {
		duration = FormatCardDuration(f.Duration)
	}

	// A tool that is still executing shows how long it has been running; the
	// viewport supplies the elapsed time, and sub-second runs show nothing.
	if isRunning && f.Duration >= time.Second && !hdrStatus(f, "awaiting approval") {
		duration = FormatWorkingElapsed(f.Duration)
	}

	return HeaderParts{
		Action:   strings.TrimSpace(action),
		Target:   strings.TrimSpace(target),
		Suffix:   strings.TrimSpace(suffix),
		Duration: duration,
	}
}

// intermediateNotesAction words a card of the built-in notes tool by the
// operation it ran. The tool has three (append, read, clear), and the head
// carries the operation inside the verb — "Saved notes", "Read notes" — so the
// card never reads as the bare noun ("Notes") nor repeats the raw operation
// beside the verb ("Notes read"), and no state claims a write it did not do.
// The operation comes from the call's own action, lowercased and trimmed; a
// call that named none, or one a later build adds, is the tool's own default,
// append.
func intermediateNotesAction(meta ToolMeta, isFailed, isProgressive bool) string {
	failed, progressive, settled := "Failed to save notes", "Saving notes", "Saved notes"
	switch strings.ToLower(strings.TrimSpace(InputString(meta, "action"))) {
	case "read":
		failed, progressive, settled = "Failed to read notes", "Reading notes", "Read notes"
	case "clear":
		failed, progressive, settled = "Failed to clear notes", "Clearing notes", "Cleared notes"
	}
	switch {
	case isFailed:
		return failed
	case isProgressive:
		return progressive
	default:
		return settled
	}
}

// headerStateAction picks the action word for a tool whose three states share
// one subject: settled, in flight (including a call parked at approval), and
// failed.
func headerStateAction(isFailed, isPending bool, done, progressive, failed string) string {
	switch {
	case isFailed:
		return failed
	case isPending:
		return progressive
	default:
		return done
	}
}

// DisplayParts maps a card's tool title and summary to three user-facing
// parts: action (past/progressive verb), target (the thing acted on), and
// suffix (extra metadata like duration or exit status).
func DisplayParts(f DisplayFrame, cwd string) (action, target, suffix string) {
	p := DisplayHeaderParts(f, cwd)
	suffix = p.Suffix
	if p.Duration != "" {
		if suffix == "" {
			suffix = p.Duration
		} else {
			suffix = suffix + " " + p.Duration
		}
	}
	return p.Action, p.Target, suffix
}

// HeaderActions is every action DisplayHeaderParts can produce for a known
// tool, in English. The web words each one in the reader's language from a
// table keyed by these strings (frontend/src/locales, plan 136); the golden
// copy in testdata/header_actions.json is what the frontend's test reads, so
// a new action here fails both sides until the table has it.
func HeaderActions() []string {
	actions := []string{
		// Filesystem
		"Read", "Reading", "Failed to read",
		"Edited", "Editing", "Failed to edit",
		"Created", "Wrote", "Writing", "Failed to write",
		// Permissions
		"Requested permissions", "Requesting permissions", "Failed to request permissions",
		"Permission request denied", "Permission request canceled",
		// Shell
		"Ran", "Running", "Failed to run",
		// Process
		"Started background process", "Starting background process", "Failed to start background process",
		"Read log of", "Reading log of", "Failed to read log of",
		"Waited for", "Waiting for", "Failed to wait for",
		"Killed", "Killing", "Failed to kill",
		"Listed processes", "Listing processes", "Failed to list processes",
		// Capture
		"Captured screen", "Capturing screen", "Failed to capture screen",
		"Captured part of the screen", "Capturing part of the screen", "Failed to capture part of the screen",
		"Captured page", "Capturing page", "Failed to capture page",
		"Took a screenshot", "Taking a screenshot", "Failed to take a screenshot",
		// Process fallback for an action this build does not name
		"Managed background process", "Managing background process", "Failed to manage background process",
		// Subagents
		"Ran subagents", "Running subagents", "Failed to run subagents",
		"Started background subagent", "Starting background subagent", "Failed to start background subagent",
		"Continued subagent", "Continuing subagent", "Failed to continue subagent",
		"Checked subagent", "Checking subagent", "Failed to check subagent",
		"Waited for subagent", "Waiting for subagent", "Failed to wait for subagent",
		"Stopped subagent", "Stopping subagent", "Failed to stop subagent",
		"Listed subagents", "Listing subagents", "Failed to list subagents",
		// Skill fallback states (the skill card owns its named states)
		"Loaded skill", "Failed to load skill",
		// apply_patch approval/shell kind
		"Applied patch", "Applying patch", "Failed to apply patch",
		// Web
		"Fetched", "Fetching", "Failed to fetch",
		"Searched", "Searching", "Failed to search",
		// LSP
		"Looked up", "Looking up", "Failed to look up",
		// retrieve_output
		"Retrieved saved output", "Retrieving saved output", "Failed to retrieve saved output",
		"Searched saved output", "Searching saved output",
		"Output retrieval denied", "Output retrieval canceled",
		// Session
		"Todo", "Updating todo", "Failed to update todo",
		"Entered plan mode", "Entering plan mode", "Failed to enter plan mode",
		"Exited plan mode", "Failed to exit plan mode", "Kept planning", "Kept the plan",
		// Memories
		"Saved memory note", "Saving memory note", "Failed to save memory note",
		"Memory note save denied", "Memory note save canceled",
		"Listed memories", "Listing memories", "Failed to list memories",
		"Memory listing denied", "Memory listing canceled",
		"Read memory", "Reading memory", "Failed to read memory",
		"Memory read denied", "Memory read canceled",
		"Searched memories", "Searching memories", "Failed to search memories",
		"Memory search denied", "Memory search canceled",
		// The structured memory citation tool: one fixed action, no count.
		"Used memory",
		// Deliverables
		"Delivered", "Delivering", "Failed to deliver",
		// Notes and questions
		"Saved notes", "Saving notes", "Failed to save notes",
		"Read notes", "Reading notes", "Failed to read notes",
		"Cleared notes", "Clearing notes", "Failed to clear notes",
		"Asked user", "Asking user", "Failed to ask user",
		"User declined to answer questions",
		// Peers
		"Sent a message to", "Sending a message to", "Could not send a message to",
		"Sent a message", "Sending a message", "Could not send a message",
		"Listed agents", "Listing agents", "Failed to list agents",
		// The model picker for subagents (283)
		"Listed usable models", "Listing usable models", "Failed to list usable models",
		// The caller's own context gauge
		"Checked context budget", "Checking context budget", "Failed to check context budget",
		// Skill and MCP cards
		"Loading skill", "Skill",
		"Published skill", "Publishing skill", "Could not publish skill", "Asking to publish skill",
		"MCP",
		// Tools this build has no words for (migrated rows)
		"Called", "Calling", "Failed to call",
		// The generic refused and dismissed labels
		"Denied", "Canceled",
	}
	sort.Strings(actions)
	out := actions[:0]
	for i, a := range actions {
		if i > 0 && actions[i-1] == a {
			continue
		}
		out = append(out, a)
	}
	return out
}
