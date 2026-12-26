package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// The stable codes a subagent-view request is refused with. The page turns
// each into one sentence in the viewer's language; the gateway never writes a
// sentence for the page.
const (
	subagentNotRunningCode   = "subagent_not_running"
	subagentViewCommandCode  = "subagent_view_command"
	useDedicatedEndpointCode = "use_dedicated_endpoint"
)

// writeSubagentViewError answers a refused subagent-view request with its
// stable code, so the page can say the sentence in the viewer's language.
func writeSubagentViewError(w http.ResponseWriter, code, message string, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": message, "code": code})
}

// subagentRoute resolves the conversation and the agent key a subagent-view
// route names. A conversation this primary agent does not own is not found
// here (the tenancy the conversation's own routes enforce).
func (s *Server) subagentRoute(w http.ResponseWriter, r *http.Request) (sid, agentKey string, ok bool) {
	params := ParamsFromContext(r.Context())
	sid = strings.TrimSpace(params.ByName("id"))
	agentKey = strings.TrimSpace(params.ByName("agent"))
	if sid == "" || agentKey == "" {
		http.NotFound(w, r)
		return "", "", false
	}
	owned, err := s.sessionOwned(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return "", "", false
	}
	if !owned {
		http.NotFound(w, r)
		return "", "", false
	}
	return sid, agentKey, true
}

// subagentRunner resolves the engine runner for the conversation a
// subagent-view route names; nil when none is available.
func (s *Server) subagentRunner(ctx context.Context, sid string) *run.Runner {
	if s == nil {
		return nil
	}
	return s.runnerFor(ctx, sid)
}

// subagentNamed reports whether this conversation names the agent key. The
// recall and interrupt engine calls answer false for a key that is not there,
// so their routes check tenancy here — the same lookup the engine's channel
// resolution does, another conversation's subagent being not found.
func (s *Server) subagentNamed(sid, agentKey string) bool {
	if s == nil {
		return false
	}
	_, ok, err := agent.GetMerged(s.stateRoot(), agent.Query{SessionID: strings.TrimSpace(sid), TaskID: strings.TrimSpace(agentKey)})
	return err == nil && ok
}

// subagentConversationSurface is how a message the user sends a subagent from
// the web is framed: the same approval and tool-step seams a detached turn
// installs (subagent steps carry their roster key on the context, so the step
// hook publishes them as canonical events itself), and the queue's boundary
// decision travels back as the conversation's queued_input_released event.
func (s *Server) subagentConversationSurface(sid string) run.SubagentSurface {
	sid = strings.TrimSpace(sid)
	return run.SubagentSurface{
		Frame: func(ctx context.Context) context.Context {
			return s.withDetachedGatewayApprovalHooks(ctx, sid, "")
		},
		OnReturned: func(agentKey string, returned []run.Input) {
			s.publishSubagentQueuedInputReleased(sid, agentKey, nil, returned)
		},
		// Every change to the subagent's queue reaches its open views: the
		// web reads the queue only from these events, so a message the model
		// took, or one the queue settled, would otherwise stay on screen as
		// queued and recallable.
		OnQueueChanged: func(agentKey string, preview run.QueuePreview) {
			s.publishSubagentPreview(context.Background(), sid, agentKey, toPendingInputPreview(preview))
		},
	}
}

// publishSubagentQueuedInputReleased hands back to every open page of the
// conversation the messages a subagent's execution ended without taking; the
// payload's Inputs carries them, and Next is always empty now that an execution
// cannot be followed by another one on the subagent's own initiative.
func (s *Server) publishSubagentQueuedInputReleased(sid, agentKey string, send, restore []run.Input) {
	if s == nil || s.RunEvents() == nil || (len(send) == 0 && len(restore) == 0) {
		return
	}
	payload := event.QueuedInputReleasedPayload{AgentID: strings.TrimSpace(agentKey)}
	for _, in := range restore {
		payload.Inputs = append(payload.Inputs, releasedInput(in))
	}
	for _, in := range send {
		payload.Next = append(payload.Next, releasedInput(in))
	}
	if err := s.RunEvents().Publish(context.Background(), event.NewRunEvent("", "", strings.TrimSpace(sid), event.RunEventQueuedInputReleased, payload, time.Now())); err != nil {
		slog.Error("publish subagent queued input release", "session_id", sid, "agent_id", agentKey, "err", err)
	}
}

// publishSubagentPendingInputUpdated reports a subagent's queue as its own view
// shows it, read from the live channel.
func (s *Server) publishSubagentPendingInputUpdated(ctx context.Context, sid, agentKey string, runner *run.Runner) {
	if runner == nil {
		return
	}
	s.publishSubagentPreview(ctx, sid, agentKey, subagentInputPreview(runner, sid, agentKey))
}

// publishSubagentPreview reports a subagent's queue as its own view shows it,
// tagged with its roster key so it lands there and nowhere else.
func (s *Server) publishSubagentPreview(ctx context.Context, sid, agentKey string, preview turn.PendingInputPreview) {
	if s == nil || s.RunEvents() == nil {
		return
	}
	payload := event.PendingInputUpdatedPayload{
		AgentID:        strings.TrimSpace(agentKey),
		PendingSteers:  preview.PendingSteers,
		RejectedSteers: preview.RejectedSteers,
		QueuedMessages: preview.QueuedMessages,
	}
	if err := s.RunEvents().Publish(ctx, event.NewRunEvent("", "", strings.TrimSpace(sid), event.RunEventPendingInputUpdated, payload, time.Now())); err != nil {
		slog.Error("publish subagent pending input", "session_id", sid, "agent_id", agentKey, "err", err)
	}
}

// subagentInputPreview is a subagent's queued input as its own view shows it.
// Every lane is a display copy, so it is read the same way the conversation's
// own queue is: a peer letter waiting for a subagent is the sender's words, and
// the page would otherwise paint the envelope the model will read (plan 420).
func subagentInputPreview(r *run.Runner, sid, agentKey string) turn.PendingInputPreview {
	p := run.SubagentInputPreview(r, sid, agentKey)
	return turn.PendingInputPreview{
		PendingSteers:  peerQueuedLines(p.Steers),
		RejectedSteers: peerQueuedLines(p.Rejected),
		QueuedMessages: peerQueuedLines(p.FollowUp),
	}
}

// subagentInputRequest is the body of POST .../subagents/:agent/input.
type subagentInputRequest struct {
	Message       string   `json:"message"`
	Attachments   []string `json:"attachments"`
	MentionImages []string `json:"mention_images"`
}

func (s *Server) handleSubagentInput(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, agentKey, ok := s.subagentRoute(w, r)
	if !ok {
		return
	}
	runner := s.subagentRunner(r.Context(), sid)
	if runner == nil {
		http.Error(w, "subagent input unavailable", http.StatusServiceUnavailable)
		return
	}
	var req subagentInputRequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	in := run.Input{
		Text:          strings.TrimSpace(req.Message),
		Display:       strings.TrimSpace(req.Message),
		Attachments:   req.Attachments,
		MentionImages: req.MentionImages,
	}
	modelText := ""
	if strings.HasPrefix(in.Text, "/") {
		expanded, code, ok := s.subagentCommandInput(&in)
		if !ok {
			writeSubagentViewError(w, code, "this command belongs to the conversation", http.StatusBadRequest)
			return
		}
		modelText = expanded
	}
	applyInlineSkillReferences(&in)
	if in.Text == "" && len(in.Attachments) == 0 && len(in.MentionImages) == 0 {
		http.Error(w, "empty message", http.StatusBadRequest)
		return
	}
	in, err := s.withWebInputParts(r.Context(), runner, sid, in, modelText)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	delivery, err := run.SendToSubagent(r.Context(), runner, s.subagentConversationSurface(sid), sid, agentKey, in)
	if err != nil {
		switch {
		case errors.Is(err, run.ErrSubagentNotFound):
			http.NotFound(w, r)
		case errors.Is(err, run.ErrSubagentNotRunning):
			// The subagent is idle: its view takes no messages, because the
			// agent that dispatched it decides what it does next.
			writeSubagentViewError(w, subagentNotRunningCode, "the subagent is not running", http.StatusConflict)
		case errors.Is(err, run.ErrBatchTakesNoInput):
			// A batch task's subagent view is read-only for the same reason
			// its conversation is: nobody joins an unattended execution.
			writeSubagentViewError(w, "batch_takes_no_input", "a batch task takes no input", http.StatusConflict)
		default:
			http.Error(w, err.Error(), http.StatusBadRequest)
		}
		return
	}
	s.publishSubagentPendingInputUpdated(r.Context(), sid, agentKey, runner)
	writeJSON(w, map[string]any{"delivery": string(delivery), "preview": subagentInputPreview(runner, sid, agentKey)})
}

// skillCommandPrompt resolves a leading skill command on a message about to
// steer a running turn or subagent — one rule for both views: the trusted
// selection rides on the input, and the prompt the command expanded into is
// what the model reads, while Text and Display keep the line as typed — the
// queue previews it and the transcript draws it, the way the terminal does for
// either view. A built-in command is left alone (it belongs to the
// conversation, and the caller decides what that means for its view), and a
// line that is no skill is the message itself: both come back empty, meaning
// "nothing to expand — the message is its own model text". Never runs a
// built-in here: parseSlashCommandWithOptions executes what it parses.
func gatewayRunSkillSelections(skills []turn.SkillSelection) []run.SkillSelection {
	var out []run.SkillSelection
	seen := make(map[string]struct{}, len(skills))
	for _, sel := range skills {
		name := strings.TrimSpace(sel.Name)
		path := strings.TrimSpace(sel.Path)
		if name == "" || path == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, run.SkillSelection{Name: name, Path: path})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func leadingBuiltinSlash(text string) bool {
	line := strings.TrimSpace(text)
	if !strings.HasPrefix(line, "/") {
		return false
	}
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return false
	}
	name := strings.ToLower(strings.TrimPrefix(fields[0], "/"))
	return name != "" && turn.IsBuiltinName(name)
}

// For a message whose leading token is not a built-in, every "/name" at a
// token boundary names a skill. Leading slash commands have already been
// resolved into in.Skills by skillCommandPrompt.
func applyInlineSkillReferences(in *run.Input) {
	if in == nil || len(in.Skills) > 0 || leadingBuiltinSlash(in.Text) {
		return
	}
	in.Skills = gatewayRunSkillSelections(turn.SkillReferences(in.Text))
}

func (s *Server) skillCommandPrompt(in *run.Input) string {
	line := strings.TrimSpace(in.Text)
	if !strings.HasPrefix(line, "/") {
		return ""
	}
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return ""
	}
	name := strings.ToLower(strings.TrimPrefix(fields[0], "/"))
	if name == "" || turn.IsBuiltinName(name) {
		return ""
	}
	outcome := parseSlashCommandWithOptions(s, "", "webchat", line, turn.Context{}, nil)
	if strings.TrimSpace(outcome.SkillName) == "" && strings.TrimSpace(outcome.SkillPath) == "" {
		return ""
	}
	in.SkillName = strings.TrimSpace(outcome.SkillName)
	in.SkillPath = strings.TrimSpace(outcome.SkillPath)
	skills := gatewayRunSkillSelections(outcome.Skills)
	if len(skills) == 0 {
		skills = gatewayRunSkillSelections([]turn.SkillSelection{{Name: in.SkillName, Path: in.SkillPath}})
	}
	in.Skills = skills
	return strings.TrimSpace(outcome.ContinueInput)
}

// subagentCommandInput turns a slash line the user typed in a subagent's view
// into what is sent, and reports the stable code of a command that belongs to
// the conversation (the caller writes it). The line itself stays on the input:
// the queue previews it and the view draws it, while the expansion is only what
// the model reads.
func (s *Server) subagentCommandInput(in *run.Input) (modelText, code string, ok bool) {
	fields := strings.Fields(strings.TrimSpace(in.Text))
	name := strings.ToLower(strings.TrimPrefix(fields[0], "/"))
	switch name {
	case "context":
		return "", useDedicatedEndpointCode, false
	}
	// The registry lists skill commands beside the built-ins, so a name it
	// finds may still be a skill: only the built-in table itself says
	// otherwise. A built-in that acts on the conversation (hidden, or global)
	// is not sent here; the page runs it in the main view instead.
	if turn.IsBuiltinName(name) {
		return "", subagentViewCommandCode, false
	}
	modelText = s.skillCommandPrompt(in)
	if strings.TrimSpace(in.SkillName) == "" && strings.TrimSpace(in.SkillPath) == "" {
		return "", subagentViewCommandCode, false
	}
	return modelText, "", true
}

func (s *Server) handleSubagentQueuedInput(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, agentKey, ok := s.subagentRoute(w, r)
	if !ok {
		return
	}
	runner := s.subagentRunner(r.Context(), sid)
	if runner == nil {
		http.Error(w, "subagent input unavailable", http.StatusServiceUnavailable)
		return
	}
	if !s.subagentNamed(sid, agentKey) {
		http.NotFound(w, r)
		return
	}
	var req runInputRequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if !strings.EqualFold(strings.TrimSpace(req.Action), "edit_last") {
		http.Error(w, "unsupported action", http.StatusBadRequest)
		return
	}
	item, accepted := run.RecallSubagentInput(runner, sid, agentKey)
	s.publishSubagentPendingInputUpdated(r.Context(), sid, agentKey, runner)
	if !accepted {
		writeJSON(w, map[string]any{"accepted": false, "preview": subagentInputPreview(runner, sid, agentKey)})
		return
	}
	writeJSON(w, map[string]any{
		"accepted":       true,
		"message":        firstNonBlank(item.Display, item.Text),
		"attachments":    item.Attachments,
		"mention_images": item.MentionImages,
		"preview":        subagentInputPreview(runner, sid, agentKey),
	})
}

func (s *Server) handleSubagentInterruptSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, agentKey, ok := s.subagentRoute(w, r)
	if !ok {
		return
	}
	runner := s.subagentRunner(r.Context(), sid)
	if runner == nil {
		http.Error(w, "subagent input unavailable", http.StatusServiceUnavailable)
		return
	}
	if !s.subagentNamed(sid, agentKey) {
		http.NotFound(w, r)
		return
	}
	interrupted := run.InterruptSubagentToSend(runner, sid, agentKey)
	writeJSON(w, map[string]any{"interrupted": interrupted})
}

// handleSubagentPause serves POST .../subagents/:agent/pause: the terminal's
// Ctrl+C in a subagent's view. The running attempt stops and the execution
// waits for the user's next message, which continues the same dispatch; the
// agent that dispatched it keeps waiting. paused is the engine's answer: false
// when nothing is running or the subagent already waits, which is the surface's
// cue that the next press stops it instead.
func (s *Server) handleSubagentPause(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, agentKey, ok := s.subagentRoute(w, r)
	if !ok {
		return
	}
	runner := s.subagentRunner(r.Context(), sid)
	if runner == nil {
		http.Error(w, "subagent input unavailable", http.StatusServiceUnavailable)
		return
	}
	if !s.subagentNamed(sid, agentKey) {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, map[string]any{"paused": run.PauseSubagent(runner, sid, agentKey)})
}

func (s *Server) handleSubagentContext(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, agentKey, ok := s.subagentRoute(w, r)
	if !ok {
		return
	}
	runner := s.subagentRunner(r.Context(), sid)
	if runner == nil {
		http.Error(w, "context unavailable", http.StatusServiceUnavailable)
		return
	}
	workerSessionID, modelID, provider, model, used, budget, err := run.SubagentContextGauge(r.Context(), runner, sid, agentKey)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if s.Env.Tools() == nil {
		http.Error(w, "context unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.subagentContextBody(r.Context(), workerSessionID, modelID, provider, model, used, budget))
}

// subagentContextBody is /context for a subagent: the same report the
// conversation's own /context returns, fed the subagent's worker session, its
// model and its own occupancy, so the page draws it with the same component.
func (s *Server) subagentContextBody(ctx context.Context, workerSessionID, modelID, provider, model string, used int, budget state.TokenBudgetOptions) map[string]any {
	workerSessionID = strings.TrimSpace(workerSessionID)
	body := map[string]any{}
	var compactions []event.ContextCompactedPayload
	if s.RunRT != nil {
		read, err := turn.ConversationCompactions(ctx, s.RunRT, workerSessionID)
		if err == nil {
			compactions = read
		}
	}
	if st := s.Env.Tools(); st != nil {
		snapshot, ok := st.GetContextSnapshotForRun(workerSessionID, tool.RunIDFromContext(ctx), compactions)
		if ok && len(snapshot) > 0 {
			_ = json.Unmarshal(snapshot, &body)
			if body == nil {
				body = map[string]any{}
			}
		}
	}
	gauge := turn.ContextGaugeOf(modelID, provider, model, used, budget)
	body["model_context_tokens"] = gauge.WindowTokens
	body["available_window_tokens"] = gauge.WindowTokens
	// remaining_context_tokens keeps the snapshot's meaning — what is left — and
	// is only filled in when the snapshot carries none (plan 452). It used to be
	// overwritten with the used token count, so a consumer reading it as
	// remaining was handed the opposite of the truth.
	if _, present := body["remaining_context_tokens"]; !present {
		body["remaining_context_tokens"] = max(0, gauge.WindowTokens-gauge.UsedTokens)
	}
	body["percent_left"] = gauge.PercentLeft
	if s.Sessions != nil {
		if boundaryID, part, err := s.Sessions.LatestCompactBoundary(ctx, workerSessionID); err == nil && boundaryID > 0 {
			body["window_number"] = part.WindowNumber
			body["active_boundary_id"] = strings.TrimSpace(formatOptionalBoundaryRowID(boundaryID))
			body["active_window_id"] = strings.TrimSpace(part.WindowID)
		}
	}
	if timeline, ok := body["context_timeline"].([]any); ok && len(timeline) > 0 {
		body["compact_audit"] = map[string]any{
			"session_id": workerSessionID,
			"run_id":     tool.RunIDFromContext(ctx),
			"timeline":   timeline,
		}
		body["compact_diff"] = buildCompactDiff(timeline)
	}
	if spills, ok := body["tool_result_spills"].([]any); ok {
		body["tool_result_spill_count"] = len(spills)
	}
	return body
}

func (s *Server) handleSubagentBudget(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, agentKey, ok := s.subagentRoute(w, r)
	if !ok {
		return
	}
	runner := s.subagentRunner(r.Context(), sid)
	if runner == nil {
		http.Error(w, "budget unavailable", http.StatusServiceUnavailable)
		return
	}
	payload, ok := run.SubagentContextBudget(r.Context(), runner, sid, agentKey)
	if !ok {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, payload)
}

// rewindStore assembles the shared rewind engine's dependencies for one
// request: the conversation store, the run store for the busy check, and the
// tool state whose snapshot writer saves a rewind's undo copies. ResolveScope
// answers the conversation's project scope so the engine can gate the file
// half: a batch conversation, a rootless one, or one whose root directory is
// gone rewinds the conversation alone.
func (s *Server) rewindStore(sessionID string) *turn.RewindStore {
	if s == nil || s.Sessions == nil {
		return nil
	}
	var snap turn.SnapshotWriter
	if s.Env != nil && s.Env.Tools() != nil {
		snap = s.Env.Tools()
	}
	return &turn.RewindStore{
		Store: s.Sessions,
		Runs:  s.RunRT,
		Snap:  snap,
		ResolveScope: func(ctx context.Context, sid string) (string, string, error) {
			ps := s.projectStore()
			if ps == nil {
				return "", "", nil
			}
			pt, err := ps.SessionProjectType(ctx, sid)
			if err != nil {
				return "", "", err
			}
			root := ""
			if p, ok, err := ps.ProjectForSession(ctx, sid); err == nil && ok {
				root = strings.TrimSpace(p.Root)
			}
			if root != "" && !hostDirExists(root) {
				return pt, "", nil
			}
			return pt, root, nil
		},
	}
}

// rewindRoute resolves the session id and ownership every rewind route needs.
func (s *Server) rewindRoute(w http.ResponseWriter, r *http.Request) (string, bool) {
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.NotFound(w, r)
		return "", false
	}
	owned, err := s.sessionOwned(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return "", false
	}
	if !owned {
		http.NotFound(w, r)
		return "", false
	}
	return sid, true
}

func (s *Server) handleSessionRewindPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, ok := s.rewindRoute(w, r)
	if !ok {
		return
	}
	store := s.rewindStore(sid)
	if store == nil {
		http.Error(w, "rewind unavailable", http.StatusServiceUnavailable)
		return
	}
	messageID, _ := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("message_id")), 10, 64)
	preview, err := turn.PreviewRewind(r.Context(), store, sid, messageID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, preview)
}

type rewindRequest struct {
	MessageID int64    `json:"message_id"`
	Mode      string   `json:"mode"`
	KeepPaths []string `json:"keep_paths"`
}

func (s *Server) handleSessionRewind(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, ok := s.rewindRoute(w, r)
	if !ok {
		return
	}
	store := s.rewindStore(sid)
	if store == nil {
		http.Error(w, "rewind unavailable", http.StatusServiceUnavailable)
		return
	}
	var req rewindRequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	result, err := turn.Rewind(r.Context(), store, sid, req.MessageID, req.Mode, req.KeepPaths)
	if errors.Is(err, turn.ErrRewindBusy) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "session_busy"})
		return
	}
	if errors.Is(err, turn.ErrSavepointUnsupported) {
		// A file rewind this conversation cannot run (no root, batch
		// project, root directory gone): a distinct conflict the surfaces
		// translate into their own copy, not the busy signal.
		http.Error(w, "savepoint_unsupported", http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, result)
}

func (s *Server) handleSessionRewindUndo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, ok := s.rewindRoute(w, r)
	if !ok {
		return
	}
	store := s.rewindStore(sid)
	if store == nil {
		http.Error(w, "rewind unavailable", http.StatusServiceUnavailable)
		return
	}
	if err := turn.UndoRewind(r.Context(), store, sid); err != nil {
		if errors.Is(err, turn.ErrNoPendingRewind) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"status": "ok"})
}

func (s *Server) handleSessionFileChanges(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, ok := s.rewindRoute(w, r)
	if !ok {
		return
	}
	store := s.rewindStore(sid)
	if store == nil {
		http.Error(w, "file changes unavailable", http.StatusServiceUnavailable)
		return
	}
	files, err := turn.SessionFileChanges(r.Context(), store, sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	supported, err := turn.SavepointSupported(r.Context(), store, sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	gaps, err := store.Store.SavepointGapsForSession(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"files": files, "gaps": gaps, "savepoint_supported": supported})
}

func (s *Server) handleSessionFileChangesRevert(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, ok := s.rewindRoute(w, r)
	if !ok {
		return
	}
	store := s.rewindStore(sid)
	if store == nil {
		http.Error(w, "file changes unavailable", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if err := turn.RevertFile(r.Context(), store, sid, req.Path); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"status": "ok"})
}

func (s *Server) handleSessionFileChangesDiff(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, ok := s.rewindRoute(w, r)
	if !ok {
		return
	}
	store := s.rewindStore(sid)
	if store == nil {
		http.Error(w, "file changes unavailable", http.StatusServiceUnavailable)
		return
	}
	path := strings.TrimSpace(r.URL.Query().Get("path"))
	diff, err := turn.FileChangeDiff(r.Context(), store, sid, path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"path": path, "diff": diff})
}

func (s *Server) handleSessionToolAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.RunRT == nil {
		http.Error(w, "runrt disabled", http.StatusServiceUnavailable)
		return
	}
	sid := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(sid) == "" {
		http.NotFound(w, r)
		return
	}
	owned, ownershipErr := s.sessionOwned(r.Context(), sid)
	if ownershipErr != nil {
		http.Error(w, ownershipErr.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	limit := 200
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	rows, err := s.RunRT.ListSessionToolCalls(r.Context(), sid,
		r.URL.Query().Get("run_id"), r.URL.Query().Get("tool_name"), limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rows)
}

func (s *Server) handleSessionCostSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.RunRT == nil {
		http.Error(w, "runrt disabled", http.StatusServiceUnavailable)
		return
	}
	sid := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(sid) == "" {
		http.NotFound(w, r)
		return
	}
	owned, ownershipErr := s.sessionOwned(r.Context(), sid)
	if ownershipErr != nil {
		http.Error(w, ownershipErr.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	byTool, total, err := s.RunRT.CountSessionToolCalls(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	usage, err := s.RunRT.SessionUsageForSession(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// What the session spent, in the same figures /status reports: the
	// requests' input and output, the cache split and its hit rate, and the
	// tool calls made. The output rate comes from the same paired query and
	// the same algorithm /status uses, so the two surfaces cannot disagree.
	totals := turn.SessionUsageTotalsOf(usage)
	var rate float64
	var generationMs int64
	if tokens, ms, rerr := s.RunRT.SessionOutputRate(r.Context(), sid); rerr == nil {
		generationMs = ms
		rate = turn.OutputTokensPerSecond(tokens, ms)
	}
	// The latest turn's attempt ledger (plan 165 prototype): every physical
	// model request its run made, failures and the settling attempt alike, so
	// "how many times did this answer try" outlives the stream that showed
	// it. The tree includes the subagents' runs; each row's run_id names
	// whose request it was.
	attempts := []state.LLMAttempt{}
	if rows, aerr := s.RunRT.LatestPrimaryRunTreeAttempts(r.Context(), sid, 200); aerr != nil {
		http.Error(w, aerr.Error(), http.StatusInternalServerError)
		return
	} else if len(rows) > 0 {
		attempts = rows
	}
	writeJSON(w, map[string]any{
		"session_id":               sid,
		"input_tokens":             totals.InputTokens,
		"output_tokens":            totals.OutputTokens,
		"cache_read":               totals.CacheRead,
		"cache_written":            totals.CacheWritten,
		"uncached":                 totals.Uncached,
		"requests":                 totals.Requests,
		"cache_hit_percent":        totals.CacheHitPercent,
		"output_tokens_per_second": rate,
		"generation_ms":            generationMs,
		"tool_calls":               total,
		"by_tool":                  byTool,
		"attempts":                 attempts,
	})
}

func (s *Server) handleSessionSubagentHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(sid) == "" {
		http.NotFound(w, r)
		return
	}
	owned, ownershipErr := s.sessionOwned(r.Context(), sid)
	if ownershipErr != nil {
		http.Error(w, ownershipErr.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	out := []agent.HistoryEntry{}
	if s.Core != nil {
		records, err := s.Core.ListSubagentHistory(turn.SubagentHistoryQuery{
			SessionID: sid,
			// This endpoint is the compatibility source for sessions created
			// before the canonical paged event log. Returning only the newest
			// 200 made older cards permanently unreachable after a refresh.
			Limit: -1,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		out = records
	} else {
		records, err := agent.ListMerged(s.stateRoot(), agent.Query{
			SessionID: sid,
			Limit:     -1,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		out = records
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"session_id": sid,
		"records":    out,
	})
}

func (s *Server) handleRunSubagents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	runID := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if runID == "" {
		http.NotFound(w, r)
		return
	}
	if s.RunRT != nil {
		rn, runErr := s.RunRT.GetRun(r.Context(), runID)
		if runErr != nil || rn == nil {
			http.NotFound(w, r)
			return
		}
		owned, ownershipErr := s.sessionOwned(r.Context(), rn.SessionID)
		if ownershipErr != nil {
			http.Error(w, ownershipErr.Error(), http.StatusInternalServerError)
			return
		}
		if !owned {
			http.NotFound(w, r)
			return
		}
	}
	limit := 200
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	statuses := parseRunStatusFilter(r.URL.Query().Get("status"))
	if s.Core != nil {
		listing, err := s.Core.ListRunSubagents(r.Context(), runID, limit, statuses...)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"run_id":  runID,
			"runs":    listing.Runs,
			"records": listing.Records,
		})
		return
	}
	runs := []state.Run{}
	if s.RunRT != nil {
		list, err := s.RunRT.ListChildRuns(r.Context(), runID, limit, statuses...)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		runs = list
	}
	records, err := agent.ListMerged(s.stateRoot(), agent.Query{
		ParentRunID: runID,
		Limit:       limit,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"run_id":  runID,
		"runs":    runs,
		"records": records,
	})
}

func parseRunStatusFilter(raw string) []state.RunStatus {
	parts := strings.Split(strings.TrimSpace(raw), ",")
	out := make([]state.RunStatus, 0, len(parts))
	for _, part := range parts {
		switch st := state.RunStatus(strings.TrimSpace(part)); st {
		case state.RunStatusRunning, state.RunStatusWaitingAction, state.RunStatusDone, state.RunStatusFailed, state.RunStatusCancelled:
			out = append(out, st)
		}
	}
	return out
}

func (s *Server) handleRunEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	runID := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if runID == "" {
		http.NotFound(w, r)
		return
	}
	if s.RunRT != nil {
		rn, runErr := s.RunRT.GetRun(r.Context(), runID)
		if runErr != nil || rn == nil {
			http.NotFound(w, r)
			return
		}
		owned, ownershipErr := s.sessionOwned(r.Context(), rn.SessionID)
		if ownershipErr != nil {
			http.Error(w, ownershipErr.Error(), http.StatusInternalServerError)
			return
		}
		if !owned {
			http.NotFound(w, r)
			return
		}
	}
	limit := 500
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	if s.Core == nil {
		http.Error(w, "run events unavailable", http.StatusServiceUnavailable)
		return
	}
	events, err := s.Core.ListRunEvents(r.Context(), runID, limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	sessionID := ""
	if len(events) > 0 {
		sessionID = events[0].SessionID
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"run_id":     runID,
		"session_id": sessionID,
		"events":     events,
	})
}
