package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	"github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

func (s *Server) recoverResolvedApprovalWaits() {
	if s == nil || s.RunRT == nil || s.Actions == nil || s.Runner == nil {
		return
	}
	s.recoverResolvedApprovalWaitsOnce()
	// A crashed process may have refreshed its lease immediately before exit.
	// One delayed pass reaches those rows once their fence expires; a genuinely
	// live owner keeps heartbeating and remains protected.
	time.AfterFunc(state.WaitResumeLease+250*time.Millisecond, s.recoverResolvedApprovalWaitsOnce)
}

func (s *Server) recoverResolvedApprovalWaitsOnce() {
	if s == nil || s.RunRT == nil || s.Actions == nil || s.Runner == nil {
		return
	}
	// Every session, deliberately: this server speaks for all of them and
	// publishes each report onto the event stream of the session that owns it,
	// so a client only ever sees what belongs to the conversation it is
	// watching. A surface bound to one conversation scopes its own scan instead.
	ids, err := s.RunRT.ListResolvedWaitActionIDs(context.Background(), "", 0)
	if err != nil {
		slog.Warn("approval recovery scan failed", "err", err)
		return
	}
	uncertain, uncertainErr := s.RunRT.ListUncertainResolvedWaits(context.Background(), "", 0)
	if uncertainErr != nil {
		slog.Warn("uncertain approval recovery scan failed", "err", uncertainErr)
	} else {
		for _, wait := range uncertain {
			s.interruptUncertainGatewayApproval(wait)
		}
	}
	for _, actionID := range ids {
		s.resumeGatewayRun(actionID, false)
	}
}

func (s *Server) interruptUncertainGatewayApproval(wait state.Wait) {
	if s == nil || s.RunRT == nil || strings.TrimSpace(wait.RunID) == "" {
		return
	}
	const reason = "approval continuation was interrupted after execution began; tool outcome is uncertain and was not retried"
	ctx := context.Background()
	if err := s.RunRT.MarkWaitResumeUncertain(ctx, wait.RunID, wait.ActionID); err != nil {
		return
	}
	runRecord, _ := s.RunRT.GetRun(ctx, wait.RunID)
	sessionID := ""
	if runRecord != nil {
		sessionID = runRecord.SessionID
	}
	s.runController().Cancel(wait.RunID, errors.New(reason))
	s.finishRun(ctx, sessionID, wait.RunID, state.RunStatusFailed)
	// This run ends here, with no turn end of its own to settle it: register
	// what it wrote before the frame that lists it. (A subagent's run settles
	// nothing — the seam's own guard answers that.)
	if s.Core != nil {
		s.Core.CollectRunDeliverables(ctx, sessionID, wait.RunID)
	}
	_ = s.publishGatewayRunEvent(ctx, sessionID, wait.RunID, event.RunEventTurnError, event.TurnErrorPayload{Error: reason, Message: reason})
	if strings.TrimSpace(wait.AgentID) != "" {
		parentRunID := ""
		if runRecord != nil {
			parentRunID = runRecord.ParentRunID
		}
		_ = s.RunEvents().Publish(ctx, event.NewRunEvent(
			"approval-uncertain:"+wait.ActionID, wait.RunID, sessionID, event.RunEventSubagentEnded,
			event.SubagentEndedPayload{AgentID: wait.AgentID, AgentType: wait.SubagentType, TaskID: wait.AgentID, Status: "interrupted", Error: reason, ParentRunID: parentRunID, ExecutionID: wait.RunID}, time.Now(),
		))
	}
}

func (s *Server) handleActions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Actions == nil {
		_ = json.NewEncoder(w).Encode([]any{})
		return
	}
	st := strings.TrimSpace(r.URL.Query().Get("status"))
	limit := 500
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, parseErr := strconv.Atoi(raw); parseErr == nil && n > 0 {
			limit = min(n, 5000)
		}
	}
	sessionFilter := strings.TrimSpace(r.URL.Query().Get("session_id"))
	agentFilter := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	if sessionFilter != "" && s.Sessions != nil {
		owned, ownershipErr := s.Sessions.HasSession(r.Context(), sessionFilter)
		if ownershipErr != nil {
			http.Error(w, ownershipErr.Error(), http.StatusInternalServerError)
			return
		}
		if !owned {
			http.NotFound(w, r)
			return
		}
	}
	// One tenant-scoped query: this server's sessions store names the primary
	// agent whose conversations the list may show, and the query narrows to
	// the requested conversation and status inside the database.
	agentID := ""
	if s.Sessions != nil {
		agentID = s.Sessions.AgentID()
	}
	list, err := s.Actions.List(r.Context(), agentID, state.ActionFilter{SessionID: sessionFilter, Status: st, Requester: agentFilter}, limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	rows := make([]actionListRow, 0, len(list))
	for i := range list {
		rows = append(rows, s.actionListRow(r.Context(), list[i]))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rows)
}

type actionListRow struct {
	state.Action
	PermissionSuggestion map[string]any `json:"permission_suggestion,omitempty"`
	// AgentID and SubagentType name the worker that raised this approval when a
	// subagent did. Several fanout children can be waiting on the same person at
	// once, so the row has to say which one is blocked rather than leaving them
	// to guess from the command.
	AgentID      string `json:"agent_id,omitempty"`
	SubagentType string `json:"subagent_type,omitempty"`
}

func (s *Server) actionListRow(ctx context.Context, a state.Action) actionListRow {
	row := actionListRow{Action: a}
	if sugg := s.actionPermissionSuggestion(ctx, a); len(sugg) > 0 {
		row.PermissionSuggestion = sugg
	}
	row.AgentID, row.SubagentType = turn.ActionSubagent(&a)
	return row
}

func (s *Server) actionPermissionSuggestion(ctx context.Context, a state.Action) map[string]any {
	kind := strings.TrimSpace(a.Kind)
	if kind == "" {
		return nil
	}
	base := approvalWSData(s.sessionPermissions(ctx, a.SessionID), a.SessionID, a.ID, kind, kind, a.PayloadJSON)
	raw, _ := base["permission_suggestion"].(map[string]any)
	return raw
}

func (s *Server) handleActionsAsk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Actions == nil {
		http.Error(w, "actions disabled", http.StatusServiceUnavailable)
		return
	}
	var form state.AskForm
	if err := json.NewDecoder(r.Body).Decode(&form); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(form.SessionID) == "" {
		http.Error(w, "session_id is required to ask a question", http.StatusBadRequest)
		return
	}
	owned, ownershipErr := s.sessionOwned(r.Context(), form.SessionID)
	if ownershipErr != nil {
		http.Error(w, ownershipErr.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	a, err := s.Actions.CreateAsk(r.Context(), form)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(a)
}

func (s *Server) handleActionsAnswer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Actions == nil {
		http.Error(w, "actions disabled", http.StatusServiceUnavailable)
		return
	}
	id := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(id) == "" {
		http.NotFound(w, r)
		return
	}
	var ans state.AskAnswer
	if err := json.NewDecoder(r.Body).Decode(&ans); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	raw, err := json.Marshal(ans)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	err = s.resolveGatewayApproval(r.Context(), id, turn.ApprovalReply{AskAnswerJSON: string(raw)})
	if err != nil {
		if errors.Is(err, turn.ErrApprovalConflict) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if errors.Is(err, state.ErrRunNotFound) || errors.Is(err, state.ErrActionNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a, err := s.Actions.Get(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(a)
}

func (s *Server) handleActionsApprove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Actions == nil {
		http.Error(w, "actions disabled", http.StatusServiceUnavailable)
		return
	}
	id := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(id) == "" {
		http.NotFound(w, r)
		return
	}
	var body struct {
		Reason                     string                             `json:"reason"`
		Update                     *safety.PermissionUpdate           `json:"update,omitempty"`
		ClearContext               bool                               `json:"clear_context,omitempty"`
		PlanOnly                   bool                               `json:"plan_only,omitempty"`
		Decision                   string                             `json:"decision,omitempty"`
		ExecPolicyAmendment        safety.ExecPolicyAmendment         `json:"execpolicy_amendment,omitempty"`
		RequestPermissionsResponse *safety.RequestPermissionsResponse `json:"request_permissions_response,omitempty"`
		HandOffModel               *struct {
			ID       string `json:"id"`
			Provider string `json:"provider"`
			Model    string `json:"model"`
			Effort   string `json:"effort,omitempty"`
		} `json:"hand_off_model,omitempty"`
	}
	decoder := json.NewDecoder(r.Body)
	decodeErr := decoder.Decode(&body)
	if decodeErr != nil && !errors.Is(decodeErr, io.EOF) {
		http.Error(w, decodeErr.Error(), http.StatusBadRequest)
		return
	}
	if decodeErr == nil {
		var trailing json.RawMessage
		if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
			http.Error(w, "approval request must contain exactly one JSON value", http.StatusBadRequest)
			return
		}
	}
	decision := strings.ToLower(strings.TrimSpace(body.Decision))
	if decision == "" {
		decision = "accept"
	}
	reply := turn.ApprovalReply{
		Choice: decision, Exec: body.ExecPolicyAmendment,
		Permissions: body.RequestPermissionsResponse, Update: body.Update, Reason: body.Reason, ClearContext: body.ClearContext, PlanOnly: body.PlanOnly,
	}
	// A hand-off is validated against the gate before it resolves anything: the row must still be offered (a model that is not the conversation's own), exactly as the terminal's picker offers it.
	if body.HandOffModel != nil {
		act, err := s.Actions.Get(r.Context(), id)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req, err := s.approvalGate().Pending(r.Context(), strings.TrimSpace(act.SessionID))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if req == nil || !req.HandOffAvailable {
			http.Error(w, "hand off needs another configured model", http.StatusBadRequest)
			return
		}
		allowed := false
		effort := strings.ToLower(strings.TrimSpace(body.HandOffModel.Effort))
		for _, option := range req.PlanReviewModels {
			if option.MatchesSelection(body.HandOffModel.ID, body.HandOffModel.Provider, body.HandOffModel.Model) {
				// The level is validated against the row the request names, not
				// against a global scale: a level this row does not offer is a
				// request the picker could never have made.
				if effort != "" && !effortOffered(option.Efforts, effort) {
					http.Error(w, "reasoning effort is not offered for this model", http.StatusBadRequest)
					return
				}
				allowed = true
				break
			}
		}
		if !allowed {
			http.Error(w, "the model is not configured for this session", http.StatusBadRequest)
			return
		}
		reply.HandOffModel = &turn.Model{
			ID:       strings.TrimSpace(body.HandOffModel.ID),
			Provider: strings.TrimSpace(body.HandOffModel.Provider),
			Model:    strings.TrimSpace(body.HandOffModel.Model),
			Effort:   effort,
		}
	}
	err := s.resolveGatewayApproval(r.Context(), id, reply)
	if err != nil {
		if errors.Is(err, turn.ErrApprovalConflict) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if errors.Is(err, state.ErrNotPending) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if errors.Is(err, state.ErrRunNotFound) || errors.Is(err, state.ErrActionNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a, err := s.Actions.Get(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(a)
}

// handleSessionApprovalRequest answers "what is this session parked on" with
// the typed approval request the web's exit-plan card is drawn from — the
// same request the TUI's overlay is prompted with, plan text, review models
// and collected reviews included. Nothing parked is not an error: 204.
func (s *Server) handleSessionApprovalRequest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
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
	req, err := s.approvalGate().Pending(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if req == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// The plan the gate is asking about, resolved by ownership from the same
	// store the gate reads: the card shows the document itself — a set's phases
	// concatenated — never a pointer to it, and never the shared README index.
	planText := req.PlanText
	if strings.TrimSpace(planText) == "" {
		planText = state.PlanSetForSession(s.sessionProjectRoot(r.Context(), sid), s.stateRoot(), sid).Document()
	}
	models := make([]planReviewModelWire, 0, len(req.PlanReviewModels))
	for _, option := range req.PlanReviewModels {
		models = append(models, planReviewModelWire{
			ID:       option.ID,
			Provider: option.Provider, Model: option.Model, ModelName: option.ModelName, Current: option.Current,
			CatalogProvider: option.CatalogProvider,
			Label:           llm.FormatRowModelDisplay(option.Provider, option.Model, option.CatalogProvider),
			Preferred:       option.Preferred,
			Endpoint:        option.Endpoint,
			Efforts:         option.Efforts, DefaultEffort: option.DefaultEffort,
		})
	}
	reviews := make([]planReviewNoteWire, 0, len(req.PlanReviews))
	for _, note := range req.PlanReviews {
		reviews = append(reviews, planReviewNoteWire{
			Provider: note.Provider, Model: note.Model, ModelName: note.ModelName, Text: note.Text, DurationMs: note.Duration.Milliseconds(),
			CatalogProvider: note.CatalogProvider,
			Label:           llm.FormatRowModelDisplay(note.Provider, note.Model, note.CatalogProvider),
		})
	}
	out := sessionApprovalRequestWire{
		ActionID: req.ActionID, Kind: req.ActionKind, ToolName: req.ToolName,
		PlanText: planText, PlanReviewModels: models, PlanReviews: reviews,
		HandOffAvailable: req.HandOffAvailable,
	}
	if v := req.LatestReviewVerdict; v != nil {
		out.LatestReviewVerdict = &planReviewVerdictWire{
			Provider: v.Provider, Model: v.Model, ModelName: v.ModelName, Line: v.Line,
			CatalogProvider: v.CatalogProvider,
			Label:           llm.FormatRowModelDisplay(v.Provider, v.Model, v.CatalogProvider),
		}
	}
	if prev := req.PreviousPlanReview; prev != nil {
		out.PreviousPlanReview = &previousPlanReviewWire{
			ReviewID: prev.ReviewID, AgentID: prev.AgentID,
			Model: planReviewModelWire{
				ID: prev.Model.ID, Provider: prev.Model.Provider, Model: prev.Model.Model, ModelName: prev.Model.ModelName,
				CatalogProvider: prev.Model.CatalogProvider,
				Label:           llm.FormatRowModelDisplay(prev.Model.Provider, prev.Model.Model, prev.Model.CatalogProvider),
				Current:         prev.Model.Current, Endpoint: prev.Model.Endpoint,
				Efforts: prev.Model.Efforts, DefaultEffort: prev.Model.DefaultEffort,
			},
		}
	}
	// A review in flight is a fact of the conversation's events, the only
	// source every surface and every replica can agree on without sharing
	// memory: a started review whose closing event has not arrived.
	if active, open := turn.ActivePlanReview(r.Context(), s.RunRT, sid, req.ActionID); open {
		out.PlanReviewActive = &planReviewInFlightWire{
			ReviewID: active.ReviewID, Provider: active.Provider, Model: active.Model, ModelName: active.ModelName,
			CatalogProvider: active.CatalogProvider,
			Label:           llm.FormatRowModelDisplay(active.Provider, active.Model, active.CatalogProvider),
			AgentID:         active.AgentID,
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// The approval-request wire shapes: the card reads these fields alone, in the
// snake_case the gateway's API speaks, with durations in milliseconds.
type sessionApprovalRequestWire struct {
	ActionID           string                  `json:"action_id"`
	Kind               string                  `json:"kind"`
	ToolName           string                  `json:"tool_name"`
	PlanText           string                  `json:"plan_text"`
	PlanReviewModels   []planReviewModelWire   `json:"plan_review_models"`
	PlanReviews        []planReviewNoteWire    `json:"plan_reviews"`
	PlanReviewActive   *planReviewInFlightWire `json:"plan_review_active"`
	PreviousPlanReview *previousPlanReviewWire `json:"previous_plan_review"`
	// LatestReviewVerdict is the conclusion line of the review a re-submitted
	// plan answers, when that approval collected no review of its own.
	LatestReviewVerdict *planReviewVerdictWire `json:"latest_review_verdict,omitempty"`
	HandOffAvailable    bool                   `json:"hand_off_available"`
}

// previousPlanReviewWire is the review a "review it again" would continue:
// the review it names and the model that ran it. The task id stays off the
// wire — the engine resolves the reviewer from the review id alone.
type previousPlanReviewWire struct {
	ReviewID string              `json:"review_id"`
	AgentID  string              `json:"agent_id,omitempty"`
	Model    planReviewModelWire `json:"model"`
}

type planReviewModelWire struct {
	// ID names the configured row this offer is, and Endpoint where its
	// requests go: two rows of one provider/model differ by these alone, so a
	// card that shows neither offers two identical buttons.
	ID        string `json:"id,omitempty"`
	Provider  string `json:"provider"`
	Model     string `json:"model"`
	ModelName string `json:"model_name,omitempty"`
	// CatalogProvider is the provider whose data describes the row, for a
	// custom row, and Label the reviewer as one line, named by it: a page
	// shows Label, and joins provider and model itself only without one
	// (owner 2026-12-14).
	CatalogProvider string `json:"catalog_provider,omitempty"`
	Label           string `json:"label,omitempty"`
	Current         bool   `json:"current,omitempty"`
	Endpoint        string `json:"endpoint,omitempty"`
	// Efforts and DefaultEffort are the row's thinking levels and the one it
	// is configured with: the card's second screen offers them, and the one
	// matching DefaultEffort opens with the setting gear. Absent for a row
	// that offers none, which is what closes the picker on the model alone.
	Efforts       []string `json:"efforts,omitempty"`
	DefaultEffort string   `json:"default_effort,omitempty"`
	// Preferred marks the reviewer the install configured
	// (agents.plan_reviewer): the card opens its picker on that row, the way
	// the terminal's cursor does. At most one offer carries it, and none does
	// when the setting names no row of the table (plan 320).
	Preferred bool `json:"preferred,omitempty"`
}

type planReviewNoteWire struct {
	Provider   string `json:"provider"`
	Model      string `json:"model"`
	ModelName  string `json:"model_name,omitempty"`
	Text       string `json:"text"`
	DurationMs int64  `json:"duration_ms,omitempty"`
	// CatalogProvider is the provider whose data describes the reviewer's
	// row; Label names the reviewer as one line (owner 2026-12-14).
	CatalogProvider string `json:"catalog_provider,omitempty"`
	Label           string `json:"label,omitempty"`
}

// planReviewVerdictWire is the latest completed review's conclusion line,
// shown on a re-submitted approval; absent when there is none.
type planReviewVerdictWire struct {
	Provider  string `json:"provider"`
	Model     string `json:"model"`
	ModelName string `json:"model_name,omitempty"`
	Line      string `json:"line"`
	// CatalogProvider is the provider whose data describes the reviewer's
	// row; Label names the reviewer as one line (owner 2026-12-14).
	CatalogProvider string `json:"catalog_provider,omitempty"`
	Label           string `json:"label,omitempty"`
}

type planReviewInFlightWire struct {
	ReviewID  string `json:"review_id"`
	Provider  string `json:"provider,omitempty"`
	Model     string `json:"model"`
	ModelName string `json:"model_name,omitempty"`
	AgentID   string `json:"agent_id,omitempty"`
	// CatalogProvider is the provider whose data describes the reviewer's
	// row; Label names the reviewer as one line (owner 2026-12-14).
	CatalogProvider string `json:"catalog_provider,omitempty"`
	Label           string `json:"label,omitempty"`
}

// effortOffered reports whether a row offers one thinking level. Both sides are
// lower-cased and trimmed because the catalog's ids are lower case while a
// request's may not be, and because pkg/config's WithReasoningEffort normalizes
// the value the same way before it reaches a client.
func effortOffered(efforts []string, want string) bool {
	for _, e := range efforts {
		if strings.ToLower(strings.TrimSpace(e)) == want {
			return true
		}
	}
	return false
}

// handleActionPlanReview starts one second-opinion review of a parked
// exit-plan approval, in the background, through the same shared flow the
// TUI's overlay uses. The request is accepted before the review runs: the
// review's own events are its progress and its result, on the conversation.
func (s *Server) handleActionPlanReview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Actions == nil {
		http.Error(w, "actions disabled", http.StatusServiceUnavailable)
		return
	}
	id := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if id == "" {
		http.NotFound(w, r)
		return
	}
	var body struct {
		// ModelID names the configured row the user picked; a client that
		// predates ids sends the pair alone, which resolves to its first row.
		ModelID  string `json:"model_id"`
		Provider string `json:"provider"`
		Model    string `json:"model"`
		// Effort is the thinking level the user picked after the model: absent
		// (or empty) leaves the row's own configuration in charge. A pointer so
		// "not sent" and "sent empty" are the same thing, as they are for the
		// pair above.
		Effort *string `json:"effort,omitempty"`
		// Again asks the previous review's own subagent to look at the revised
		// plan (语义 6): the model fields are ignored — the reviewer that ran
		// the first review runs this one, in its own conversation.
		Again bool `json:"again,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	act, err := s.Actions.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, state.ErrActionNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if act == nil || act.Status != state.ActionPending || !strings.EqualFold(strings.TrimSpace(act.Kind), "exit_plan_mode") {
		http.Error(w, "plan review requires a pending exit_plan_mode approval", http.StatusBadRequest)
		return
	}
	sid := strings.TrimSpace(act.SessionID)
	if sid != "" {
		owned, ownershipErr := s.sessionOwned(r.Context(), sid)
		if ownershipErr != nil {
			http.Error(w, ownershipErr.Error(), http.StatusInternalServerError)
			return
		}
		if !owned {
			http.NotFound(w, r)
			return
		}
	}
	// "Review it again" continues the previous review in its own subagent
	// conversation: the reviewer that ran it stays, and the gate — not the
	// request body — says which review that is, so a stale page cannot
	// continue the wrong one.
	var again *turn.PlanReviewAgain
	var req *turn.ToolApprovalRequest
	if body.Again {
		pending, err := s.approvalGate().Pending(r.Context(), sid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		req = pending
		if req == nil || req.PreviousPlanReview == nil {
			http.Error(w, "there is no earlier review to continue", http.StatusBadRequest)
			return
		}
		again = &req.PreviousPlanReview.PlanReviewAgain
	}
	// The model must be one the session is configured with: a reviewer has to
	// run on credentials the session already has. An again-request runs on the
	// previous review's model — the reviewer that wrote it continues it.
	model := turn.Model{ID: strings.TrimSpace(body.ModelID), Provider: strings.TrimSpace(body.Provider), Model: strings.TrimSpace(body.Model)}
	if body.Effort != nil {
		model.Effort = strings.ToLower(strings.TrimSpace(*body.Effort))
	}
	if again != nil && req.PreviousPlanReview != nil {
		// A continuation carries the reviewer, not the request's fields: the
		// level the body names is ignored here exactly as its pair is.
		model = turn.Model{
			ID:       req.PreviousPlanReview.Model.ID,
			Provider: req.PreviousPlanReview.Model.Provider,
			Model:    req.PreviousPlanReview.Model.Model,
		}
	}
	allowed := false
	for _, option := range s.approvalGate().ReviewModels(sid) {
		if option.MatchesSelection(model.ID, model.Provider, model.Model) {
			// The level is checked against the row that matched, not a global
			// scale: the picker only ever offers this row's own levels.
			if model.Effort != "" && !effortOffered(option.Efforts, model.Effort) {
				http.Error(w, "reasoning effort is not offered for this model", http.StatusBadRequest)
				return
			}
			// The data provider comes from the offer that matched, never from
			// the request: it is what the review's cards and events name the
			// reviewer by (owner 2026-12-14).
			model.CatalogProvider = strings.TrimSpace(option.CatalogProvider)
			allowed = true
			break
		}
	}
	if !allowed {
		http.Error(w, "the model is not configured for this session", http.StatusBadRequest)
		return
	}
	runID := ""
	if s.RunRT != nil {
		runID, _, _ = s.RunRT.FindRunByAction(r.Context(), id)
	}
	// The review's tool steps and its own tool approvals flow through the same
	// detached seams a resumed gateway run uses, so the reviewer's cards and
	// gates reach every page watching the conversation.
	detached := s.withDetachedGatewayApprovalHooks(
		process.AgentContextForProject(context.Background(), s.stateRoot(), sid, s.sessionProjectKey(context.Background(), sid), s.sessionProjectRoot(context.Background(), sid)), sid, runID,
	)
	review := turn.PlanReviewRun{
		ActionID: id, Model: model, SessionID: sid, RunID: runID,
		StateRoot: s.stateRoot(), ProjectRoot: s.sessionProjectRoot(context.Background(), sid),
		Again: again,
		Reviewer: &process.PlanReviewer{
			Runner: s.Runner, Model: model, Config: s.modelConfig(),
			StepHook: tool.StepHookFromContext(detached, nil),
			Approve:  tool.SubagentApprovalHookFromContext(detached, nil),
		},
		Publish: func(ctx context.Context, evt event.RunEvent) error {
			bus := s.RunEvents()
			if bus == nil {
				return nil
			}
			return bus.Publish(ctx, evt)
		},
	}
	go func() {
		if err := turn.RunPlanReview(detached, review); err != nil {
			return
		}
		s.deliverGatewayPlanReview(detached, id)
	}()
	w.WriteHeader(http.StatusAccepted)
}

// deliverGatewayPlanReview hands a finished review to the planning model on
// the web's path: the approval closes as the marker denial, the resolution
// event lands on the conversation, and the denied resume — the same resume a
// user's deny dispatches — carries the review into the parked run. An
// approval the user already decided on reports ErrNotPending and the delivery
// stops there: the user's decision keeps the last word.
func (s *Server) deliverGatewayPlanReview(ctx context.Context, actionID string) {
	if s == nil || s.Actions == nil {
		return
	}
	act, err := turn.DeliverPlanReview(ctx, s.Actions, actionID)
	if errors.Is(err, state.ErrNotPending) {
		// ErrNotPending is the race the user won: their decision stands.
		return
	}
	if err != nil || act == nil {
		slog.Error("deliver plan review to planner failed",
			"action_id", actionID, "err", err)
		return
	}
	sid := strings.TrimSpace(act.SessionID)
	runID := ""
	if s.RunRT != nil {
		runID, _, _ = s.RunRT.FindRunByAction(ctx, act.ID)
	}
	agentID, subagentType := turn.ActionSubagent(act)
	_ = s.RunEvents().Publish(ctx, event.NewRunEvent(
		"approval-resolved:"+act.ID+":"+string(act.Status), runID, sid,
		event.RunEventApprovalResolved, event.ApprovalResolvedPayload{
			ActionID: act.ID, ActionKind: act.Kind, Decision: string(act.Status),
			Reason: act.Error, AgentID: agentID, SubagentType: subagentType,
		}, time.Now(),
	))
	go s.resumeGatewayRun(act.ID, false)
}

// cancelInFlightPlanReview stops the review an exit-plan approval is still
// waiting on: approving the plan ends the second opinion, because its result
// has no decision left to inform. Best-effort by design — a review that
// finishes first delivers against a closed gate and the delivery stops there.
func (s *Server) cancelInFlightPlanReview(ctx context.Context, sessionID, actionID string) {
	if s == nil || s.RunRT == nil {
		return
	}
	open, ok := turn.ActivePlanReview(ctx, s.RunRT, sessionID, actionID)
	if !ok || strings.TrimSpace(open.AgentID) == "" {
		return
	}
	if _, err := s.cancelSubagent(open.AgentID); err != nil {
		slog.Error("cancel in-flight plan review", "action_id", actionID, "agent_id", open.AgentID, "err", err)
	}
}

func (s *Server) clearContextForAction(ctx context.Context, actionID string) {
	if s.Actions == nil {
		return
	}
	act, err := s.Actions.Get(ctx, actionID)
	if err != nil || act == nil || strings.TrimSpace(act.PayloadJSON) == "" {
		return
	}
	var p struct {
		SessionID string `json:"session_id"`
	}
	if json.Unmarshal([]byte(act.PayloadJSON), &p) != nil {
		return
	}
	sid := strings.TrimSpace(p.SessionID)
	if sid == "" {
		return
	}
	if s.Sessions != nil {
		_, _ = s.Sessions.SetSessionContextResetToLatest(ctx, sid)
	}
}

func (s *Server) handleActionsDeny(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Actions == nil {
		http.Error(w, "actions disabled", http.StatusServiceUnavailable)
		return
	}
	id := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(id) == "" {
		http.NotFound(w, r)
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	err := s.resolveGatewayApproval(r.Context(), id, turn.ApprovalReply{Choice: "deny", Reason: body.Reason})
	if err != nil {
		if errors.Is(err, turn.ErrApprovalConflict) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if errors.Is(err, state.ErrRunNotFound) || errors.Is(err, state.ErrActionNotFound) {
			http.NotFound(w, r)
			return
		}
		if errors.Is(err, state.ErrNotPending) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a, err := s.Actions.Get(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(a)
}

func (s *Server) resolveGatewayApproval(ctx context.Context, actionID string, reply turn.ApprovalReply) error {
	if s == nil || s.Actions == nil {
		return state.ErrActionNotFound
	}
	pending, err := s.Actions.Get(ctx, actionID)
	if err != nil {
		return err
	}
	sid := strings.TrimSpace(pending.SessionID)
	if s.Sessions != nil && sid == "" {
		return state.ErrActionNotFound
	}
	if sid != "" {
		owned, ownershipErr := s.sessionOwned(ctx, sid)
		if ownershipErr != nil {
			return ownershipErr
		}
		if !owned {
			return state.ErrActionNotFound
		}
	}
	result, err := s.approvalService().Decide(ctx, actionID, reply)
	if err != nil {
		return err
	}
	if result.Idempotent {
		// The first response may have committed the decision and then failed to
		// dispatch its continuation. An exact HTTP/WS retry is the recovery
		// signal; the durable claim below still guarantees only one execution.
		// A retried approval is still an approval: it ends any review still
		// running against the plan, exactly as the first response did.
		if result.Approved && strings.EqualFold(strings.TrimSpace(pending.Kind), "exit_plan_mode") {
			s.cancelInFlightPlanReview(ctx, sid, actionID)
		}
		if result.Cancelled {
			s.abortGatewayRunForAction(result.Action)
		} else {
			s.resumeGatewayRunIfParked(ctx, actionID, turn.ActionClearedContext(result.Action))
		}
		return nil
	}
	if result.Approved && turn.ActionClearedContext(result.Action) {
		s.clearContextForAction(ctx, actionID)
	}
	// Approving the plan ends any review still running against it: the
	// approval is the decision, and a second opinion with no decision left to
	// inform should not keep burning a model.
	if result.Approved && strings.EqualFold(strings.TrimSpace(pending.Kind), "exit_plan_mode") {
		s.cancelInFlightPlanReview(ctx, sid, actionID)
	}
	if result.Action != nil {
		runID := ""
		if s.RunRT != nil {
			runID, _, _ = s.RunRT.FindRunByAction(ctx, result.Action.ID)
		}
		agentID, subagentType := turn.ActionSubagent(result.Action)
		_ = s.RunEvents().Publish(ctx, event.NewRunEvent(
			"approval-resolved:"+result.Action.ID+":"+string(result.Action.Status), runID, sid,
			event.RunEventApprovalResolved, event.ApprovalResolvedPayload{
				ActionID: result.Action.ID, ActionKind: result.Action.Kind, Decision: string(result.Action.Status),
				Reason: result.Action.Error, AgentID: agentID, SubagentType: subagentType,
			}, time.Now(),
		))
	}
	if result.Cancelled {
		s.abortGatewayRunForAction(result.Action)
		return nil
	}
	s.resumeGatewayRunIfParked(ctx, actionID, turn.ActionClearedContext(result.Action))
	return nil
}

// gatewayResumeState projects one canonical approval resume into the resume
// state the parked run executes under. Field-for-field: anything the engine
// adds to turn.ApprovalResume must land here, or the surface silently drops
// it — the DeliveredReview copy is exactly such a field.
func gatewayResumeState(resume turn.ApprovalResume) *tool.ToolApprovalResumeState {
	return &tool.ToolApprovalResumeState{
		Session:         resume.Session,
		Denied:          resume.Denied,
		DenyReason:      resume.Reason,
		DenyFeedback:    resume.Feedback,
		DeliveredReview: resume.DeliveredReview,
	}
}

// dispatchGatewayResume starts the continuation of an answered action. It is a
// variable only so a test can observe the dispatch without running the run.
var dispatchGatewayResume = func(s *Server, actionID string, clearedContext bool) {
	go s.resumeGatewayRun(actionID, clearedContext)
}

// resumeGatewayRunIfParked dispatches the continuation for an answered action,
// but only while a wait row still parks a run on it. A run with no wait row has
// nothing to continue: resumeGatewayRun looks one up, finds none and returns. A
// goroutine dispatched anyway would outlive the response that started it and
// reach the stores after the surface may already be shutting them down, so the
// decision to dispatch is taken here, while the request is still open, and the
// resume keeps its own check for the row being retired in between.
func (s *Server) resumeGatewayRunIfParked(ctx context.Context, actionID string, clearedContext bool) {
	if s == nil || s.RunRT == nil {
		return
	}
	// The answer is already stored by the time this runs; whether to continue the
	// run must not depend on the client still being connected. WithoutCancel keeps
	// the request's values and drops its cancellation — the lookup is one short read.
	_, w, err := s.RunRT.FindRunByAction(context.WithoutCancel(ctx), actionID)
	if err != nil || w == nil {
		return
	}
	dispatchGatewayResume(s, actionID, clearedContext)
}

// resumeGatewayRun resumes the paused run for actionID. When
// clearedContext is true (exit_plan_mode option 1), the pre-clear session
// snapshot is trimmed to a minimal anchor so the cleared history is not replayed
// back into the model, consistent with the store-side context reset.
func (s *Server) resumeGatewayRun(actionID string, clearedContext bool) {
	if s == nil || s.RunRT == nil || s.Runner == nil {
		return
	}
	ctx := context.Background()
	runID, w, err := s.RunRT.FindRunByAction(ctx, actionID)
	if err != nil || runID == "" || w == nil {
		return
	}
	rn, err := s.RunRT.GetRun(ctx, runID)
	if err != nil || rn == nil {
		return
	}
	var action *state.Action
	if s.Actions != nil {
		if act, aerr := s.Actions.Get(ctx, actionID); aerr == nil && act != nil {
			action = act
			clearedContext = clearedContext || turn.ActionClearedContext(act)
			if mode, ok := turn.PlanModeForAction(act); ok {
				_, _ = state.Switch(s.stateRoot(), rn.SessionID, mode)
			}
		}
	}
	if action == nil || action.Status == state.ActionPending {
		return
	}
	switch action.Status {
	case state.ActionCancelled:
		s.abortGatewayRunForAction(action)
		return
	case state.ActionExpired:
		s.expireGatewayApproval(ctx, action.ID)
		return
	case state.ActionError:
		_ = s.RunRT.ClearWait(ctx, runID)
		reason := firstNonEmptyString(action.Error, "approval action failed")
		s.finishRun(ctx, rn.SessionID, runID, state.RunStatusFailed)
		// The continuation failed, so no turn end will follow: settle the
		// deliverables before the error frame that lists them.
		if s.Core != nil {
			s.Core.CollectRunDeliverables(ctx, rn.SessionID, runID)
		}
		_ = s.publishGatewayRunEvent(ctx, rn.SessionID, runID, event.RunEventTurnError, event.TurnErrorPayload{Error: reason, Message: reason})
		return
	case state.ActionApproved, state.ActionAnswered, state.ActionDenied:
		// These are the only decisions with continuation semantics.
	default:
		return
	}
	claimed, claimErr := s.RunRT.ClaimWaitResume(ctx, runID, actionID, s.approvalResumeOwner())
	if claimErr != nil || !claimed {
		return
	}
	if action != nil && action.Status == state.ActionApproved {
		if effectErr := s.approvalService().ApplyResolvedEffect(action, runID); effectErr != nil {
			_ = s.RunRT.ClearWait(ctx, runID)
			s.finishRun(ctx, rn.SessionID, runID, state.RunStatusFailed)
			_ = s.publishGatewayRunEvent(ctx, rn.SessionID, runID, event.RunEventTurnError, event.TurnErrorPayload{Error: effectErr.Error(), Message: effectErr.Error()})
			slog.Error("restore approval policy effect", "run_id", runID, "action_id", actionID, "err", effectErr)
			return
		}
	}
	if !s.runController().ClaimResume(runID, rn.SessionID) {
		_ = s.RunRT.ReleaseWaitResumeOwner(ctx, runID, actionID, s.approvalResumeOwner())
		return
	}
	_ = s.RunRT.SetStatus(ctx, runID, state.RunStatusRunning)

	resumeCh := "webchat"
	sid := strings.TrimSpace(rn.SessionID)
	if sid == "" {
		sid = "default"
	}
	// A gate raised inside a subagent's own tool call is resumed under that
	// subagent's own WorkerSessionID, not the top-level chat session: state-
	// scoped tools (intermediate_tool, session_todo, mode) are keyed by
	// AgentSessionID, and the subagent wrote them under its own worker
	// session before the gate paused it. w.SubagentRunID (persisted
	// alongside AgentID/SubagentType when the gate fired) names that
	// subagent's run; agent.GetMerged reads both the live registry and the
	// durable subagent-history ledger, so this recovers the correct scope
	// even after a process restart. No match falls back to sid, same as
	// before.
	agentSessionID := sid
	if subRunID := strings.TrimSpace(w.SubagentRunID); subRunID != "" {
		if entry, ok, err := agent.GetMerged(s.stateRoot(), agent.Query{RunID: subRunID}); err == nil && ok {
			if wsid := strings.TrimSpace(entry.WorkerSessionID); wsid != "" {
				agentSessionID = wsid
			}
		}
	}
	ctx2 := llm.WithAgentSessionID(ctx, agentSessionID)
	ctx2 = tool.WithConversationSessionID(ctx2, sid)
	ctx2 = tool.WithRunID(ctx2, runID)
	if q, _, ok := s.runController().Queue(runID); ok && q.Runtime() != nil {
		ctx2 = run.WithTurnInputRuntime(ctx2, q.Runtime())
	}
	// Same wiring as every other surface: a denied exit-plan approval carries
	// the reviews it collected, composed here from the conversation's events
	// — the same guidance the TUI's resume composes — while the user's own
	// words stay what everything displays.
	resume := turn.BuildApprovalResumeWithPlanReviews(ctx, s.RunRT, action, w.SessionSnapshot, w.ToolName, clearedContext)
	if resume.Approved {
		ctx2 = tool.WithApprovedActionID(ctx2, actionID)
	}
	if len(resume.Session) > 0 {
		if resume.Cleared && !resume.Denied {
			// The user cleared context: do not replay the pre-clear history.
			// Persist the post-reset anchor before replay. The gateway's normal
			// success path later appends the full assistant outcome, but the
			// orchestration replay may persist/emit a tool result first; anchoring
			// the assistant tool_call here keeps the retained transcript valid.
			if s.Sessions != nil {
				_ = s.Sessions.AppendMessageSequence(ctx, sid, resume.Session, "", "")
			}
		}
		resumeState := gatewayResumeState(resume)
		// The durable fence is crossed by the replay itself, not here: this
		// path still has prompt assembly, pre-hooks and possibly a compaction
		// ahead of it, and a process that dies in that preamble has executed
		// nothing to be uncertain about.
		turn.BindApprovalContinuationFence(resumeState, s.RunRT, runID, actionID, s.approvalResumeOwner())
		ctx2 = tool.WithToolApprovalResume(ctx2, resumeState)
	}
	// Same wiring as every other surface; a hand-rolled variant here allowed
	// writes to a plan directory other than the one the model is told to write.
	ctx2 = process.AgentContextForProject(ctx2, s.stateRoot(), agentSessionID, s.sessionProjectKey(ctx2, agentSessionID), s.sessionProjectRoot(ctx2, agentSessionID))
	ctx2 = s.withDetachedGatewayApprovalHooks(ctx2, sid, runID)
	var streamed bool
	ctx2 = s.withAnswerStream(ctx2, runID, sid, &streamed, &turn.StreamPartial{})
	startedAt := time.Unix(rn.CreatedAt, 0)
	if stored, ok := s.runStartedAt.Load(runID); ok {
		if value, valid := stored.(time.Time); valid && !value.IsZero() {
			startedAt = value
		}
	}
	// P5-12/P5-13: continuing past an approval gate is a turn like any other,
	// so it goes through the canonical path. ExistingRunID names the gated run,
	// which also leaves the finished transition to this function -- it
	// finalises the queued input before finishing, and Controller.Finish clears
	// that queue.
	outcome, runErr := s.Core.Submit(ctx2, turn.TurnRequest{
		SessionID:     rn.SessionID,
		Origin:        turn.Origin{Surface: turn.SurfaceWebChat, ChannelID: resumeCh},
		Trigger:       "resume",
		UserText:      rn.InputText,
		ExistingRunID: runID,
	}, nil)
	res := outcome.Result
	if outcome.Status == turn.TurnWaitingApproval && outcome.Resume != nil {
		runErr = &tool.RequiresActionError{
			RunID:           outcome.RunID,
			ActionID:        outcome.Resume.ActionID,
			ToolName:        outcome.Resume.ToolName,
			SessionSnapshot: outcome.Resume.SessionSnapshot,
		}
	}
	finishedAt := time.Now()
	elapsed := finishedAt.Sub(startedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	if runErr != nil {
		var rae *tool.RequiresActionError
		if errors.As(runErr, &rae) {
			// Another approval gate: the turn is still open, so the queue stays
			// as it is and waits for the run that resumes past this gate too.
			s.publishDetachedGatewayApprovalRequest(ctx, sid, rae)
			return
		}
		_ = s.RunRT.ClearWait(ctx, runID)
		errText := llm.ExplainError(runErr)
		s.finishRun(ctx, sid, runID, state.RunStatusFailed)
		_ = s.publishGatewayRunEvent(ctx, sid, runID, event.RunEventTurnError, event.TurnErrorPayload{Error: errText, Message: errText, Detail: newTurnErrorDetail(runErr)})
		slog.Error("resume run after action", "run_id", runID, "action_id", actionID, "err", runErr)
		return
	}
	ans := ""
	if res != nil {
		ans = res.TextContent()
	}
	if strings.TrimSpace(ans) != "" {
		if !streamed {
			// Not streamed — sent whole by the provider — so it reaches the
			// page once, as the event its stream would have been.
			_ = s.RunEvents().Publish(ctx, event.NewRunEvent("", runID, sid, event.RunEventAssistantDelta, event.AssistantDeltaPayload{Text: ans}, time.Now()))
		}
	}
	s.finishSuccessfulTurn(ctx, gatewayPostTurnOptions{
		SessionID:       rn.SessionID,
		ChannelID:       resumeCh,
		RunID:           runID,
		AssistantText:   ans,
		RunStartedAt:    startedAt,
		RunFinishedAt:   finishedAt,
		WorkedMs:        elapsed.Milliseconds(),
		AssistantResult: res,
		AppendAssistant: true,
	})
	// What the resumed run never took goes back before its end is reported,
	// the same way the webchat turn loop closes out a run it owns.
	_ = s.RunRT.ClearWait(ctx, runID)
	s.finishRun(ctx, sid, runID, state.RunStatusDone)
	// No answer on the completion record: the run's words are in the transcript,
	// written as each block ends, and this durable event only says the run ended.
	_ = s.publishGatewayRunEvent(ctx, sid, runID, event.RunEventTurnCompleted, event.TurnCompletedPayload{
		ElapsedMS: elapsed.Milliseconds(),
	})
}

// --- Approval presets --------------------------------------------------------

type approvalDefaultAnswer struct {
	Current     *string `json:"current"`
	Description string  `json:"description,omitempty"`
	// Effective is the preset actually executing. Nothing narrows a stored
	// preset any more (plan 203): full access runs wherever it was picked, so
	// Effective equals Current except for the batch posture. Source is who set
	// the stored row (picker | yolo | observed) — backend and logs only, the
	// surfaces never label it.
	Effective *string `json:"effective,omitempty"`
	Source    string  `json:"source,omitempty"`
}

// handleApprovalDefaultGet reports the global approval preset: the setting a
// new conversation starts from (plan 203 §2b). It is the stored value itself
// rather than a guess matched from a mode and a sandbox mode that used to be
// configured apart, so the page shows exactly what the next session will copy.
func (s *Server) handleApprovalDefaultGet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	presetID := config.ApprovalPresetWorkspaceWrite
	if cfg := s.liveCfg(); cfg != nil { // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
		presetID = cfg.ApprovalPreset.Effective()
	}
	preset, ok := safety.ApprovalPresetByID(string(presetID))
	if !ok {
		writeJSON(w, approvalDefaultAnswer{Current: nil})
		return
	}
	id := preset.ID
	writeJSON(w, approvalDefaultAnswer{Current: &id, Description: preset.Description})
}

func (s *Server) handleApprovalDefaultPut(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	// A machine with no sandbox has one preset and no choice to store, so the
	// write is answered as a route that does not exist rather than as a
	// setting that would silently stop applying (plan 215 §3.4).
	if !safety.SandboxAvailable() {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Preset string `json:"preset"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	preset, ok := safety.ApprovalPresetByID(req.Preset)
	if !ok {
		http.Error(w, "unknown approval preset", http.StatusBadRequest)
		return
	}
	// One section, one value: the preset is the setting, and the approval
	// policy and sandbox mode it used to be written to are derived from it at
	// runtime (plan 203), so there is no pair to keep in step.
	if err := s.withConfigSection(r.Context(), "approval_preset", func(cfg *config.Root) error {
		cfg.ApprovalPreset = config.ApprovalPresetID(preset.ID)
		return nil
	}); err != nil {
		failConfigSection(w, err)
		return
	}
	id := preset.ID
	writeJSON(w, approvalDefaultAnswer{Current: &id, Description: preset.Description})
}

// batchSandboxDefaultAnswer is the batch project group's setting as the
// settings page reads it.
type batchSandboxDefaultAnswer struct {
	// SandboxDefault is what a new batch project's sandbox switch starts at.
	SandboxDefault bool `json:"sandbox_default"`
}

// handleBatchSandboxDefaultGet answers the install's batch.sandbox_default
// (plans/216 §3.6): the value a new batch project copies when it is created,
// and the one a project takes when it becomes a batch project.
func (s *Server) handleBatchSandboxDefaultGet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, batchSandboxDefaultAnswer{SandboxDefault: s.batchSandboxDefault()})
}

// handleBatchSandboxDefaultPut stores the same setting, through the one
// section-writing path every stored setting goes through. A machine with no
// sandbox keeps storing and answering it: the value is what a new project
// copies, and a machine that acquires a sandbox later should find the choice it
// was given rather than a default somebody else picked. What the machine
// without a sandbox hides is the page, not the row.
func (s *Server) handleBatchSandboxDefaultPut(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		SandboxDefault *bool `json:"sandbox_default"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.SandboxDefault == nil {
		http.Error(w, "sandbox_default required", http.StatusBadRequest)
		return
	}
	if err := s.withConfigSection(r.Context(), "batch", func(cfg *config.Root) error {
		cfg.Batch.SandboxDefault = config.BoolPtr(*req.SandboxDefault)
		return nil
	}); err != nil {
		failConfigSection(w, err)
		return
	}
	writeJSON(w, batchSandboxDefaultAnswer{SandboxDefault: s.batchSandboxDefault()})
}

// handleSessionPreset switches one conversation to a built-in preset for its
// remaining lifetime. Both halves are scoped to that conversation in the
// permission store and nothing is written to disk or to the live config — the
// same rule the terminal's /permissions follows: a preset picked to get
// through one task governs neither the other conversations, channels and
// scheduled jobs of this gateway nor the next session.
func (s *Server) handleSessionPreset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	// No sandbox, no preset to choose: every conversation already runs in full
	// access, and a stored choice would describe a posture nothing reads (plan
	// 215 §3.4). The route answers as missing, which is what the page that no
	// longer offers it expects.
	if !safety.SandboxAvailable() {
		http.NotFound(w, r)
		return
	}
	// --yolo outranks every conversation's row for the life of the process: a
	// row stored here would be answered as picked while nothing changed.
	if safety.RuntimeYOLOEnabled() {
		http.Error(w, "yolo_preset_fixed", http.StatusConflict)
		return
	}
	var req struct {
		SessionID string `json:"session_id"`
		Preset    string `json:"preset"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		http.Error(w, "session_id required", http.StatusBadRequest)
		return
	}
	// A preset is part of the conversation it is set on, so the endpoint
	// answers only for a session this agent owns: another agent's is
	// indistinguishable from missing, and its permission store is never
	// written.
	owned, err := s.sessionOwned(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	preset, ok := safety.ApprovalPresetByID(req.Preset)
	if !ok {
		http.Error(w, "unknown approval preset", http.StatusBadRequest)
		return
	}
	runner := s.runnerFor(r.Context(), sid)
	if runner == nil {
		http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
		return
	}
	// A batch task's posture is the task sandbox with no approvals, which its
	// project type decides (plans/150). Storing a picker row for it would
	// describe a session that never runs that way, so the choice is refused.
	if runner.ProjectType() == state.ProjectTypeBatch {
		http.Error(w, "batch_preset_fixed", http.StatusConflict)
		return
	}
	// Persist first, apply second: the row is what the other surface and the
	// next process restore, so a choice that failed to persist never ran
	// only in memory either.
	s.saveSessionPresetRow(r.Context(), sid, preset.ID)
	for _, update := range preset.SessionUpdatesForLaunch(sid, runner.Config(), runner.LaunchProject) {
		runner.ApplyPermissionUpdate(update)
	}
	writeJSON(w, map[string]any{"ok": true, "description": preset.Description})
}

// saveSessionPresetRow persists a picker preset choice for one session. The
// store is the gateway runner's own; a session another agent owns reads as
// no row, which the ownership check above has already ruled out.
func (s *Server) saveSessionPresetRow(ctx context.Context, sid, presetID string) {
	if s == nil || s.Runner == nil || s.Runner.Deps == nil || s.Runner.Deps.SessionStore == nil {
		return
	}
	if _, err := s.Runner.Deps.SessionStore.SaveSessionPermissionPreset(ctx, sid, presetID, state.SessionPresetSourcePicker); err != nil {
		slog.Warn("persist session approval preset", "session_id", sid, "err", err)
	}
}

// handleSessionPresetGet names the preset one conversation is running under —
// the shared reading (Runner.SessionPresetFor): the persisted row first (with
// lazy YOLO inference), the live in-process preset when no row exists, the
// configuration default last. current is the row's choice, effective what
// actually executes, and null when nothing matches.
func (s *Server) handleSessionPresetGet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(r.URL.Query().Get("session_id"))
	if sid == "" {
		http.Error(w, "session_id required", http.StatusBadRequest)
		return
	}
	runner := s.runnerFor(r.Context(), sid)
	if runner == nil {
		http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
		return
	}
	st := runner.SessionPresetFor(r.Context(), sid)
	if st.Current == "" {
		writeJSON(w, approvalDefaultAnswer{Current: nil})
		return
	}
	current := st.Current
	effective := st.Effective
	answer := approvalDefaultAnswer{Current: &current, Effective: &effective, Source: st.Source}
	if preset, ok := safety.ApprovalPresetByID(st.Current); ok {
		answer.Description = preset.Description
	}
	writeJSON(w, answer)
}

// --- Project permission rules ------------------------------------------------
//
// A project space manages that project's own rules (its .forebrain/safety.json),
// whichever project the gateway process itself was launched in. Each request
// loads a permission runtime from exactly the files a session of that project
// reads — the agent's local settings plus the project's settings — so the
// listing, the write and the explanation all answer for that project.

type projectPermissionScope struct {
	permissionScope
	project state.Project
}

func (s *Server) loadProjectPermissionScope(w http.ResponseWriter, r *http.Request) (projectPermissionScope, bool) {
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return projectPermissionScope{}, false
	}
	p, err := store.Get(r.Context(), pathParam(r, "id"))
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return projectPermissionScope{}, false
	}
	scope, ok := s.loadPermissionScope(p.Root, p.ProjectType)
	if !ok {
		http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
		return projectPermissionScope{}, false
	}
	return projectPermissionScope{permissionScope: scope, project: p}, true
}

// handleProjectPermissionRules lists the project's own rules. applies says
// whether the engine honors project rules for it at all — only a trusted,
// version-controlled project has any — so the page can say why it is empty
// rather than offer a form whose writes would be dropped.
func (s *Server) handleProjectPermissionRules(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	scope, ok := s.loadProjectPermissionScope(w, r)
	if !ok {
		return
	}
	_, applies := safety.ProjectSettingsPath(scope.paths)
	rules := permissionRuleRows(scope.rt.Snapshot(scope.cfg), string(safety.SourceProjectSettings), "")
	q := readListQuery(r)
	if !q.Paged {
		writeJSON(w, map[string]any{
			"applies": applies,
			"rules":   rules,
		})
		return
	}
	// The search box reads the tool the rule names and the rule's own text, the
	// same two fields the agent's permission table searches.
	needle := strings.ToLower(q.Q)
	matched := make([]permissionRuleRow, 0, len(rules))
	for _, rule := range rules {
		if q.Q != "" &&
			!strings.Contains(strings.ToLower(rule.ToolName), needle) &&
			!strings.Contains(strings.ToLower(rule.RuleContent), needle) {
			continue
		}
		matched = append(matched, rule)
	}
	page, servedPage := pageOf(matched, q)
	// applies travels with the page: it is why an empty table is empty, and it
	// is not a row of the table.
	writeListPage(w, "rules", page, len(matched), servedPage, q, map[string]any{"applies": applies})
}

// handleProjectPermissionUpdate adds, replaces or removes rules in the
// project's own settings file, then has every running session of that project
// read the file again.
func (s *Server) handleProjectPermissionUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	scope, ok := s.loadProjectPermissionScope(w, r)
	if !ok {
		return
	}
	var u safety.PermissionUpdate
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&u); err != nil {
		http.Error(w, "json", http.StatusBadRequest)
		return
	}
	switch u.Type {
	case safety.UpdateAddRules, safety.UpdateReplaceRules, safety.UpdateRemoveRules:
	default:
		http.Error(w, "type must be addRules, replaceRules or removeRules", http.StatusBadRequest)
		return
	}
	u.Destination = safety.DestinationProjectSettings
	if refusal := safety.ExplainRefusedUpdate(u.Destination, u.Behavior); refusal != "" {
		http.Error(w, refusal, http.StatusBadRequest)
		return
	}
	if _, applies := safety.ProjectSettingsPath(scope.paths); !applies {
		http.Error(w, "project rules apply only to a trusted, version-controlled project", http.StatusConflict)
		return
	}
	scope.rt.ApplyUpdate(u, scope.cfg, scope.paths)
	s.propagateProjectPermissionUpdate(scope, u)
	writeJSON(w, map[string]any{
		"ok":    true,
		"rules": permissionRuleRows(scope.rt.Snapshot(scope.cfg), string(safety.SourceProjectSettings), ""),
	})
}

// handleProjectPermissionExplain answers how a call would be judged inside
// the project: by the agent's local rules and the project's own.
func (s *Server) handleProjectPermissionExplain(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	scope, ok := s.loadProjectPermissionScope(w, r)
	if !ok {
		return
	}
	toolName := strings.TrimSpace(r.URL.Query().Get("tool_name"))
	if toolName == "" {
		http.Error(w, "tool_name required", http.StatusBadRequest)
		return
	}
	input := strings.TrimSpace(r.URL.Query().Get("input"))
	writeJSON(w, scope.rt.Explain("", toolName, input, scope.cfg, fullAccessInForce(scope.cfg)))
}

// propagateProjectPermissionUpdate hands a project-settings update to every
// live runner that reads that very file — the project's pooled runners and,
// when its launch project is the same one, the gateway's own — so sessions
// already running judge by the rules just written. Each applies it to its
// in-memory store; the file it re-persists already holds the same rules.
func (s *Server) propagateProjectPermissionUpdate(scope projectPermissionScope, u safety.PermissionUpdate) {
	target, _ := safety.ProjectSettingsPath(scope.paths)
	var runners []*run.Runner
	if s.Env != nil {
		if pool := s.Env.RunnerPool(); pool != nil {
			runners = append(runners, pool.RunnersForProject(scope.project.ID)...)
		}
	}
	if s.Runner != nil {
		own := safety.Paths{Home: scope.paths.Home, WorkspaceRoot: scope.paths.WorkspaceRoot, ProjectRoot: s.Runner.ProjectRoot,
			ProjectTrusted: s.Runner.ProjectType() == state.ProjectTypeBatch}
		if path, ok := safety.ProjectSettingsPath(own); ok && path == target {
			runners = append(runners, s.Runner)
		}
	}
	for _, runner := range runners {
		runner.ApplyPermissionUpdate(u)
	}
	if len(runners) > 0 && s.Env != nil {
		s.Env.RefreshSandboxRuntime()
	}
}
