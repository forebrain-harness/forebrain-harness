// Approval requests, decisions, resume state, and plan review.
package turn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/google/uuid"
)

var ErrApprovalConflict = errors.New("approval decision conflicts with resolved action")

// ApprovalSource identifies a pending tool approval.
type ApprovalSource struct {
	SessionID    string
	ActionID     string
	RunID        string
	ToolName     string
	ActionKind   string
	ToolInput    any
	AgentID      string
	SubagentType string
	// ToolStepID is the LLM tool call this gate is holding, when the caller
	// already knows it. Resolve it with PendingApprovalToolStepID when it does
	// not; the wait row's session snapshot is the durable source.
	ToolStepID string
}

// ApprovalEvaluator supplies the permission explanation for one session.
type ApprovalEvaluator interface {
	EvaluatePermissionForSession(sessionID, toolName, input string) safety.Decision
}

// ApprovalPolicy evaluates and applies permission updates.
type ApprovalPolicy interface {
	ApprovalEvaluator
	ApplyPermissionUpdate(safety.PermissionUpdate)
}

// ApprovalStore persists approval actions.
type ApprovalStore interface {
	Get(context.Context, string) (*state.Action, error)
	ApproveWithAnswer(context.Context, string, string, string) (*state.Action, error)
	AnswerAsk(context.Context, string, state.AskAnswer) (*state.Action, error)
	Deny(context.Context, string, string) (*state.Action, error)
	DenyWithAnswer(context.Context, string, string, string) (*state.Action, error)
	Cancel(context.Context, string, string) (*state.Action, error)
}

// ApprovalReply is a surface-neutral approval response.
type ApprovalReply struct {
	Choice        string
	Exec          safety.ExecPolicyAmendment
	Permissions   *safety.RequestPermissionsResponse
	Update        *safety.PermissionUpdate
	Reason        string
	AskAnswerJSON string
	ClearContext  bool
	PlanOnly      bool
	// HandOffModel approves an exit-plan decision and hands the plan's
	// implementation to this configured row; the decision names it by row id.
	HandOffModel *Model
}

// handOffModelJSON is the answer_json shape of a hand-off decision, shared by
// the three decoders that read an approved answer back (the reply writer,
// ApplyResolvedEffect's replay and sameApprovedReply's idempotence check), so
// a decision written by one surface replays the same in every other.
type handOffModelJSON struct {
	ID       string `json:"id,omitempty"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	// Effort is the reasoning level the user picked on the picker's second
	// screen, omitted when they picked none: a decision written before the
	// second screen existed decodes with "" and behaves exactly as it did.
	Effort string `json:"effort,omitempty"`
}

// handOffModelJSONOf projects a reply's hand-off model into the answer shape,
// trimming the fields; nil stays nil.
func handOffModelJSONOf(m *Model) *handOffModelJSON {
	if m == nil {
		return nil
	}
	return &handOffModelJSON{
		ID:       strings.TrimSpace(m.ID),
		Provider: strings.TrimSpace(m.Provider),
		Model:    strings.TrimSpace(m.Model),
		Effort:   strings.TrimSpace(m.Effort),
	}
}

// ApprovalResult records the state transition made by Decide.
type ApprovalResult struct {
	Action     *state.Action
	Approved   bool
	Answered   bool
	Denied     bool
	Cancelled  bool
	Idempotent bool
}

// ApprovalResume is the persisted state needed to resume an approval gate.
type ApprovalResume struct {
	Session  []llm.Message
	Approved bool
	Denied   bool
	// Reason is what the model is told. For a denied exit-plan approval it is
	// the composed guidance — the reviews the user asked for, then the user's
	// own words — which BuildApprovalResumeWithPlanReviews derives; for every
	// other denial it is the user's words alone.
	Reason string
	// Feedback is the user's own words, unwrapped: the denial card and every
	// display of the stored action print these, never the composed guidance.
	Feedback string
	// DeliveredReview marks a denial that review delivery closed, not the
	// user: Feedback unwraps to empty, Reason is the delivery guidance, and
	// every display says the handoff line rather than user words.
	DeliveredReview bool
	Cleared         bool
}

// BuildApprovalResume derives one canonical resume state from an action wait.
func BuildApprovalResume(action *state.Action, snapshot []llm.Message, toolName string, cleared bool) ApprovalResume {
	out := ApprovalResume{Session: append([]llm.Message(nil), snapshot...), Cleared: cleared}
	if action != nil {
		// user_interaction completes as answered rather than approved, but it is
		// still a valid value to feed back into the suspended tool call.
		out.Approved = action.Status == state.ActionApproved || action.Status == state.ActionAnswered
		out.Denied = action.Status == state.ActionDenied
		out.Reason = strings.TrimSpace(action.Error)
		out.Feedback = out.Reason
		out.Cleared = out.Cleared || ActionClearedContext(action)
	}
	if out.Cleared && !out.Denied {
		out.Session = MinimalClearedResumeSnapshot(out.Session, toolName)
	}
	return out
}

// BuildApprovalResumeWithPlanReviews is BuildApprovalResume for a gate a
// pending exit-plan approval may have collected reviews for: a denial's
// Reason composes those reviews onto the user's words — they are what the
// user asked for, and the words have the final say — while Feedback stays
// the user's own words for everything that displays them. Every surface
// resumes a denied exit-plan approval through here, so the planning model
// hears the same guidance whichever surface the user answered on.
//
// A denial ActionIsReviewDelivered recognizes — the reason marker plus the
// answer stamp only the delivery write sets — was closed by the engine to
// hand a completed review back, not by the user: the delivery guidance
// replaces the composed feedback and Feedback unwraps to empty, so displays
// show no user words and the model gets the review alone.
func BuildApprovalResumeWithPlanReviews(
	ctx context.Context, log PlanReviewLog, action *state.Action, snapshot []llm.Message, toolName string, cleared bool,
) ApprovalResume {
	out := BuildApprovalResume(action, snapshot, toolName, cleared)
	if !out.Denied || !strings.EqualFold(strings.TrimSpace(toolName), "exit_plan_mode") || action == nil {
		return out
	}
	results, err := PlanReviewsForAction(ctx, log, strings.TrimSpace(action.SessionID), strings.TrimSpace(action.ID))
	if err != nil {
		return out
	}
	if ActionIsReviewDelivered(action) {
		out.Feedback = ""
		out.Reason = ComposeReviewDeliveryGuidance(results)
		out.DeliveredReview = true
		return out
	}
	out.Reason = ComposeDenyFeedback(results, out.Feedback)
	return out
}

// DeliverPlanReview closes a pending exit-plan approval the way a completed
// review needs it closed: denied with PlanReviewDeliveredReason as its stored
// reason plus the structured answer stamp only this write path sets, so the
// denial resume hands the review to the planning model and no surface
// mistakes the marker for the user's words — not even when the user typed the
// marker string themselves. It is the single write every delivery path funnels
// through; an action the user already decided on reports ErrNotPending and the
// caller treats that as the no-op it is — the user's decision keeps the last
// word.
func DeliverPlanReview(ctx context.Context, actions ApprovalStore, actionID string) (*state.Action, error) {
	if actions == nil {
		return nil, state.ErrNotPending
	}
	action, err := actions.Get(ctx, actionID)
	if err != nil {
		return nil, err
	}
	if action == nil || action.Status != state.ActionPending ||
		!strings.EqualFold(strings.TrimSpace(action.Kind), "exit_plan_mode") {
		return nil, state.ErrNotPending
	}
	return actions.DenyWithAnswer(ctx, actionID, PlanReviewDeliveredReason, planReviewDeliveredAnswer)
}

// ApprovalService applies canonical approval decisions.
type ApprovalService struct {
	Actions ApprovalStore
	Policy  ApprovalPolicy
}

// ApplyResolvedEffect replays the durable policy half of an approved action.
// The action row and its answer_json are the continuation outbox: if a process
// exits after the decision commits but before effect() runs, startup recovery
// can safely materialize the same idempotent grant before continuing the run.
func (s ApprovalService) ApplyResolvedEffect(action *state.Action, runID string) error {
	if action == nil || action.Status != state.ActionApproved {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(action.Kind), "request_permissions") {
		// An approved subset is allowed to be empty. Validate the durable
		// response independently from materializing a grant so replay remains
		// idempotent for that legitimate no-op decision.
		if _, ok := tool.RequestPermissionsResponseFromApprovedAction(action.Kind, action.PayloadJSON, action.AnswerJSON); !ok {
			return fmt.Errorf("invalid approved request_permissions action")
		}
		update, ok := tool.PermissionUpdateFromApprovedAction(action.Kind, action.PayloadJSON, action.AnswerJSON, runID)
		if !ok {
			return nil
		}
		if s.Policy == nil {
			return fmt.Errorf("permission service is unavailable")
		}
		update.SessionID = action.SessionID
		s.Policy.ApplyPermissionUpdate(update)
		return nil
	}
	var answer struct {
		Decision     string                     `json:"decision"`
		Exec         safety.ExecPolicyAmendment `json:"execpolicy_amendment"`
		Update       *safety.PermissionUpdate   `json:"update"`
		ClearContext bool                       `json:"clear_context"`
		PlanOnly     bool                       `json:"plan_only"`
		HandOffModel *handOffModelJSON          `json:"hand_off_model"`
	}
	if raw := strings.TrimSpace(action.AnswerJSON); raw != "" {
		if err := json.Unmarshal([]byte(raw), &answer); err != nil {
			return fmt.Errorf("decode approved action effect: %w", err)
		}
	}
	choice := strings.ToLower(strings.TrimSpace(answer.Decision))
	if choice == "" {
		choice = "accept"
	}
	handOff := (*Model)(nil)
	if answer.HandOffModel != nil {
		handOff = &Model{
			ID:       answer.HandOffModel.ID,
			Provider: answer.HandOffModel.Provider,
			Model:    answer.HandOffModel.Model,
			Effort:   answer.HandOffModel.Effort,
		}
	}
	effect, err := s.effect(action, choice, ApprovalReply{
		Choice: choice, Exec: answer.Exec,
		Update: answer.Update, ClearContext: answer.ClearContext, PlanOnly: answer.PlanOnly,
		HandOffModel: handOff,
	})
	if err != nil {
		return err
	}
	effect()
	return nil
}

// Prepare validates a non-terminal approval effect without changing its action.
// It is useful to adapters that must present a decision before persisting it.
func (s ApprovalService) Prepare(action *state.Action, reply ApprovalReply) (func(), error) {
	return s.effect(action, strings.ToLower(strings.TrimSpace(reply.Choice)), reply)
}

// Decide validates a reply, persists its action transition, then applies its
// policy effect. Callers resume or cancel the run after this method returns.
func (s ApprovalService) Decide(ctx context.Context, actionID string, reply ApprovalReply) (ApprovalResult, error) {
	if s.Actions == nil {
		return ApprovalResult{}, fmt.Errorf("approval action service is unavailable")
	}
	actionID = strings.TrimSpace(actionID)
	if actionID == "" {
		return ApprovalResult{}, fmt.Errorf("empty action id")
	}
	act, err := s.Actions.Get(ctx, actionID)
	if err != nil {
		return ApprovalResult{}, err
	}
	choice := strings.ToLower(strings.TrimSpace(reply.Choice))
	if choice == "" {
		choice = "accept"
	}
	if reply.ClearContext && (!strings.EqualFold(strings.TrimSpace(act.Kind), "exit_plan_mode") || choice != "accept") {
		return ApprovalResult{}, fmt.Errorf("clear context is only valid for an approved exit-plan decision")
	}
	if reply.PlanOnly && (!strings.EqualFold(strings.TrimSpace(act.Kind), "exit_plan_mode") || choice != "accept") {
		return ApprovalResult{}, fmt.Errorf("plan only is only valid for an approved exit-plan decision")
	}
	if reply.PlanOnly && reply.ClearContext {
		return ApprovalResult{}, fmt.Errorf("plan only and clear context cannot be combined")
	}
	if reply.HandOffModel != nil {
		if !strings.EqualFold(strings.TrimSpace(act.Kind), "exit_plan_mode") || choice != "accept" {
			return ApprovalResult{}, fmt.Errorf("hand off is only valid for an approved exit-plan decision")
		}
		if reply.ClearContext || reply.PlanOnly {
			return ApprovalResult{}, fmt.Errorf("hand off cannot be combined with clear context or plan only")
		}
		// A hand-off names a configured row by id (owner ruling 9): the same
		// provider/model may be configured twice, so the pair alone is not an
		// identity and the id is what the dispatch later resolves.
		if strings.TrimSpace(reply.HandOffModel.ID) == "" || strings.TrimSpace(reply.HandOffModel.Model) == "" {
			return ApprovalResult{}, fmt.Errorf("hand off requires a configured model id")
		}
	}
	if reply.Update != nil && choice != "accept" {
		return ApprovalResult{}, fmt.Errorf("approval decision cannot include a permission update")
	}
	if act.Status != state.ActionPending {
		return resolvedApproval(act, choice, reply)
	}
	// "decline" is the same verdict as "deny" under the name the decision
	// proposal uses for it: refuse this call, leave the run alive. Every
	// surface that renders AvailableDecisions sends it back verbatim, so it
	// has to resolve here for whatever kind of action offered it.
	if choice == "deny" || choice == "decline" {
		next, err := s.Actions.Deny(ctx, act.ID, strings.TrimSpace(reply.Reason))
		return ApprovalResult{Action: next, Denied: err == nil}, err
	}
	if strings.EqualFold(strings.TrimSpace(act.Kind), "user_interaction") {
		return s.decideAsk(ctx, act, choice, reply)
	}
	if strings.EqualFold(strings.TrimSpace(act.Kind), "request_permissions") {
		return s.decidePermissions(ctx, act, choice, reply)
	}
	if reply.Permissions != nil {
		return ApprovalResult{}, fmt.Errorf("request_permissions_response is only valid for request_permissions actions")
	}
	if choice == "cancel" {
		if len(reply.Exec) > 0 {
			return ApprovalResult{}, fmt.Errorf("policy amendments are not valid for cancel")
		}
		next, err := s.Actions.Cancel(ctx, act.ID, approvalReason(reply.Reason, "cancelled"))
		return ApprovalResult{Action: next, Cancelled: err == nil}, err
	}
	effect, err := s.effect(act, choice, reply)
	if err != nil {
		return ApprovalResult{}, err
	}
	answer, err := json.Marshal(struct {
		Decision     string                     `json:"decision"`
		Exec         safety.ExecPolicyAmendment `json:"execpolicy_amendment,omitempty"`
		Update       *safety.PermissionUpdate   `json:"update,omitempty"`
		ClearContext bool                       `json:"clear_context,omitempty"`
		PlanOnly     bool                       `json:"plan_only,omitempty"`
		HandOffModel *handOffModelJSON          `json:"hand_off_model,omitempty"`
	}{Decision: choice, Exec: reply.Exec, Update: reply.Update, ClearContext: reply.ClearContext,
		PlanOnly: reply.PlanOnly, HandOffModel: handOffModelJSONOf(reply.HandOffModel)})
	if err != nil {
		return ApprovalResult{}, err
	}
	next, err := s.Actions.ApproveWithAnswer(ctx, act.ID, approvalReason(reply.Reason, "approved"), string(answer))
	if err != nil {
		return ApprovalResult{}, err
	}
	effect()
	return ApprovalResult{Action: next, Approved: true}, nil
}

func resolvedApproval(act *state.Action, choice string, reply ApprovalReply) (ApprovalResult, error) {
	if act == nil {
		return ApprovalResult{}, ErrApprovalConflict
	}
	switch act.Status {
	case state.ActionDenied:
		if choice == "deny" || choice == "decline" || choice == "clarify" {
			return ApprovalResult{Action: act, Denied: true, Idempotent: true}, nil
		}
	case state.ActionCancelled:
		if choice == "cancel" {
			return ApprovalResult{Action: act, Cancelled: true, Idempotent: true}, nil
		}
	case state.ActionAnswered:
		if strings.EqualFold(act.Kind, "user_interaction") && choice == "accept" && sameAskAnswer(act, reply.AskAnswerJSON) {
			return ApprovalResult{Action: act, Answered: true, Idempotent: true}, nil
		}
	case state.ActionApproved:
		if sameApprovedReply(act, choice, reply) {
			return ApprovalResult{Action: act, Approved: true, Idempotent: true}, nil
		}
	}
	return ApprovalResult{}, ErrApprovalConflict
}

func sameAskAnswer(act *state.Action, raw string) bool {
	want, err := ParseAskAnswer(raw, act.PayloadJSON)
	if err != nil {
		return false
	}
	var got state.AskAnswer
	return json.Unmarshal([]byte(act.AnswerJSON), &got) == nil && reflect.DeepEqual(got, want)
}

func sameApprovedReply(act *state.Action, choice string, reply ApprovalReply) bool {
	if strings.EqualFold(act.Kind, "request_permissions") {
		got, ok := tool.RequestPermissionsResponseFromApprovedAction(act.Kind, act.PayloadJSON, act.AnswerJSON)
		if !ok {
			return false
		}
		want, err := normalizedPermissionsDecision(act, choice, reply.Permissions)
		return err == nil && reflect.DeepEqual(got, want)
	}
	var answer struct {
		Decision     string                     `json:"decision"`
		Exec         safety.ExecPolicyAmendment `json:"execpolicy_amendment"`
		Update       *safety.PermissionUpdate   `json:"update"`
		ClearContext bool                       `json:"clear_context"`
		PlanOnly     bool                       `json:"plan_only"`
		HandOffModel *handOffModelJSON          `json:"hand_off_model"`
	}
	if json.Unmarshal([]byte(act.AnswerJSON), &answer) != nil {
		return choice == "accept" && len(reply.Exec) == 0 && reply.Update == nil && !reply.ClearContext && !reply.PlanOnly &&
			reply.HandOffModel == nil
	}
	// Both sides normalize to trimmed values, so a replay of the same decision
	// — whatever whitespace a surface's round trip added — is idempotent.
	sameHandOff := func(a, b *handOffModelJSON) bool {
		if a == nil || b == nil {
			return a == nil && b == nil
		}
		return strings.TrimSpace(a.ID) == strings.TrimSpace(b.ID) &&
			strings.TrimSpace(a.Provider) == strings.TrimSpace(b.Provider) &&
			strings.TrimSpace(a.Model) == strings.TrimSpace(b.Model) &&
			// The level is part of what the user decided: the same row at two
			// different levels is two different answers, not a retry.
			strings.TrimSpace(a.Effort) == strings.TrimSpace(b.Effort)
	}
	return answer.Decision == choice && reflect.DeepEqual(answer.Exec, reply.Exec) &&
		reflect.DeepEqual(answer.Update, reply.Update) &&
		answer.ClearContext == reply.ClearContext && answer.PlanOnly == reply.PlanOnly &&
		sameHandOff(answer.HandOffModel, handOffModelJSONOf(reply.HandOffModel))
}

func (s ApprovalService) decideAsk(ctx context.Context, act *state.Action, choice string, reply ApprovalReply) (ApprovalResult, error) {
	if reply.Update != nil || len(reply.Exec) > 0 || reply.Permissions != nil || reply.ClearContext || reply.PlanOnly || reply.HandOffModel != nil {
		return ApprovalResult{}, fmt.Errorf("user_interaction does not accept approval policy options")
	}
	if choice == "cancel" {
		next, err := s.Actions.Cancel(ctx, act.ID, approvalReason(reply.Reason, "cancelled"))
		return ApprovalResult{Action: next, Cancelled: err == nil}, err
	}
	if choice == "clarify" {
		// "Chat about this": the ask is refused, not cancelled. The engine owns
		// the words, and the person's partial answers ride along so the model
		// sees what they were looking at before asking again.
		form, err := askFormOf(act.PayloadJSON)
		if err != nil {
			return ApprovalResult{}, err
		}
		var partial state.AskAnswer
		if raw := strings.TrimSpace(reply.AskAnswerJSON); raw != "" {
			// Lenient by design: these are answers to questions nobody
			// answered, not a submitted form.
			_ = json.Unmarshal([]byte(raw), &partial)
		}
		next, err := s.Actions.Deny(ctx, act.ID, tool.AskClarifyReason(form, partial))
		return ApprovalResult{Action: next, Denied: err == nil}, err
	}
	if choice != "accept" {
		return ApprovalResult{}, fmt.Errorf("unsupported user_interaction decision %q", choice)
	}
	answer, err := ParseAskAnswer(reply.AskAnswerJSON, act.PayloadJSON)
	if err != nil {
		return ApprovalResult{}, err
	}
	next, err := s.Actions.AnswerAsk(ctx, act.ID, answer)
	return ApprovalResult{Action: next, Answered: err == nil}, err
}

// askFormOf decodes the question form an ask action stores as its payload.
func askFormOf(payloadJSON string) (state.AskForm, error) {
	var form state.AskForm
	if err := json.Unmarshal([]byte(strings.TrimSpace(payloadJSON)), &form); err != nil {
		return state.AskForm{}, fmt.Errorf("decode ask form: %w", err)
	}
	if len(form.Questions) == 0 {
		return state.AskForm{}, fmt.Errorf("ask form has no questions")
	}
	return form, nil
}

func (s ApprovalService) decidePermissions(ctx context.Context, act *state.Action, choice string, reply ApprovalReply) (ApprovalResult, error) {
	if len(reply.Exec) > 0 || reply.Update != nil {
		return ApprovalResult{}, fmt.Errorf("request_permissions does not accept policy amendments")
	}
	validated, err := normalizedPermissionsDecision(act, choice, reply.Permissions)
	if err != nil {
		return ApprovalResult{}, err
	}
	raw, err := json.Marshal(validated)
	if err != nil {
		return ApprovalResult{}, err
	}
	next, err := s.Actions.ApproveWithAnswer(ctx, act.ID, approvalReason(reply.Reason, "approved"), string(raw))
	return ApprovalResult{Action: next, Approved: err == nil}, err
}

func normalizedPermissionsDecision(act *state.Action, choice string, response *safety.RequestPermissionsResponse) (safety.RequestPermissionsResponse, error) {
	// Only the two grant decisions the service offers are accepted (plan
	// 203); a client that sends any other name is refused rather than quietly
	// downgraded to a plain grant.
	if choice != "grant_for_turn" && choice != "grant_for_session" {
		return safety.RequestPermissionsResponse{}, fmt.Errorf("unsupported request_permissions decision %q", choice)
	}
	if act == nil {
		return safety.RequestPermissionsResponse{}, fmt.Errorf("missing request_permissions action")
	}
	if response == nil {
		defaultResponse, ok := tool.RequestPermissionsResponseFromApprovedAction(act.Kind, act.PayloadJSON, "")
		if !ok {
			return safety.RequestPermissionsResponse{}, fmt.Errorf("invalid request_permissions action")
		}
		response = &defaultResponse
	}
	copy := *response
	copy.Scope = safety.GrantScopeTurn
	if choice == "grant_for_session" {
		copy.Scope = safety.GrantScopeSession
	}
	return tool.ValidateRequestPermissionsResponseForAction(act.Kind, act.PayloadJSON, copy)
}

func (s ApprovalService) effect(act *state.Action, choice string, reply ApprovalReply) (func(), error) {
	if act == nil {
		return nil, fmt.Errorf("missing approval action")
	}
	if reply.Update != nil {
		return s.updateEffect(act, *reply.Update)
	}
	if choice != "accept_with_execpolicy_amendment" && len(reply.Exec) > 0 {
		return nil, fmt.Errorf("exec policy amendment is not valid for %q", choice)
	}
	if choice == "accept" {
		return func() {}, nil
	}
	payload, err := actionPayload(act)
	if err != nil {
		return nil, err
	}
	suggestion := safety.BuildToolApprovalSuggestion(act.Kind, payload)
	switch choice {
	case "accept_for_session":
		if suggestion.OneShotOnly || (!strings.EqualFold(strings.TrimSpace(act.Kind), "apply_patch") &&
			!strings.HasPrefix(strings.ToLower(strings.TrimSpace(suggestion.PermissionToolName)), "mcp__") && !safety.ApprovalFileTool(suggestion.PermissionToolName)) {
			return nil, fmt.Errorf("accept_for_session is not available for %q", act.Kind)
		}
		return s.rememberEffect(act, payload, suggestion, safety.DestinationSession, nil)
	case "accept_and_remember":
		return s.rememberEffect(act, payload, suggestion, safety.DestinationLocalSettings, nil)
	case "accept_with_execpolicy_amendment":
		if !strings.EqualFold(safety.CanonicalToolName(suggestion.PermissionToolName), "Bash") || safety.ToolApprovalHasAdditionalPermissions(payload) || len(reply.Exec) == 0 {
			return nil, fmt.Errorf("exec policy amendment is not available for %q", act.Kind)
		}
		return s.rememberEffect(act, payload, suggestion, safety.DestinationLocalSettings, reply.Exec)
	default:
		return nil, fmt.Errorf("unsupported approval decision %q", choice)
	}
}

func (s ApprovalService) updateEffect(act *state.Action, update safety.PermissionUpdate) (func(), error) {
	normalized, err := tool.ValidateApprovalUpdateForAction(act.Kind, act.PayloadJSON, act.SessionID, update)
	if err != nil {
		return nil, err
	}
	if s.Policy == nil {
		return nil, fmt.Errorf("permission service is unavailable")
	}
	if persistentCommandRule(normalized) {
		payload, err := actionPayload(act)
		if err != nil {
			return nil, err
		}
		suggestion := safety.BuildToolApprovalSuggestion(act.Kind, payload)
		if safety.MatchedRuleBlocksRemembering(s.Policy.EvaluatePermissionForSession(act.SessionID, suggestion.PermissionToolName, suggestion.PermissionInput)) {
			return nil, fmt.Errorf("remembering this command is unavailable because an existing policy rule matched")
		}
	}
	return func() { s.Policy.ApplyPermissionUpdate(normalized) }, nil
}

func (s ApprovalService) rememberEffect(act *state.Action, payload map[string]any, suggestion safety.ToolApprovalSuggestion, destination safety.PermissionDestination, amendment safety.ExecPolicyAmendment) (func(), error) {
	if s.Policy == nil {
		return nil, fmt.Errorf("permission service is unavailable")
	}
	if suggestion.OneShotOnly {
		return nil, fmt.Errorf("this approval can only be granted once")
	}
	if len(amendment) > 0 && !slices.Equal(amendment, safety.ProposedCommandPrefixAmendment(suggestion)) {
		return nil, fmt.Errorf("exec policy amendment does not match the proposed command prefix")
	}
	if destination == safety.DestinationLocalSettings && !rememberAvailable(s.Policy, act, payload, suggestion) {
		return nil, fmt.Errorf("remembering this approval is not available for %q", act.Kind)
	}
	update := safety.PermissionUpdate{Type: safety.UpdateAddRules, Destination: destination, Behavior: safety.BehaviorAllow}
	if strings.EqualFold(strings.TrimSpace(act.Kind), "apply_patch") {
		for _, path := range resolvedPaths(payload) {
			update.Rules = append(update.Rules, safety.PermissionRuleValue{ToolName: "apply_patch", RuleContent: path, BypassSandbox: true})
		}
	} else {
		isBash := strings.EqualFold(safety.CanonicalToolName(suggestion.PermissionToolName), "Bash")
		switch {
		case destination == safety.DestinationLocalSettings && isBash && len(amendment) > 0:
			update.Rules = []safety.PermissionRuleValue{{
				ToolName: suggestion.PermissionToolName, CommandPrefix: append([]string(nil), amendment...), BypassSandbox: true,
			}}
		case destination == safety.DestinationLocalSettings && isBash:
			// The command is remembered as the rule set its clauses make, so a
			// surface that sends the bare decision name stores the same grant
			// the overlay would have submitted rule for rule.
			rules, ok := safety.ProposedCommandApprovalRules(suggestion)
			if !ok {
				return nil, fmt.Errorf("no persistent approval amendment was proposed")
			}
			update.Rules = rules
		default:
			content := suggestion.ExactRuleContent
			if destination == safety.DestinationLocalSettings && !strings.HasPrefix(strings.ToLower(suggestion.PermissionToolName), "mcp__") {
				content = suggestion.PrefixRuleContent
			}
			update.Rules = []safety.PermissionRuleValue{{ToolName: suggestion.PermissionToolName, RuleContent: content}}
		}
	}
	normalized, err := tool.ValidateApprovalUpdateForAction(act.Kind, act.PayloadJSON, act.SessionID, update)
	if err != nil {
		return nil, err
	}
	return func() { s.Policy.ApplyPermissionUpdate(normalized) }, nil
}

func rememberAvailable(policy ApprovalPolicy, act *state.Action, payload map[string]any, suggestion safety.ToolApprovalSuggestion) bool {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(suggestion.PermissionToolName)), "mcp__") {
		return true
	}
	switch safety.CanonicalToolName(suggestion.PermissionToolName) {
	case "WebFetch":
		return strings.TrimSpace(suggestion.PrefixRuleContent) != ""
	case "Bash":
		return !safety.ToolApprovalHasAdditionalPermissions(payload) && !safety.MatchedRuleBlocksRemembering(policy.EvaluatePermissionForSession(act.SessionID, suggestion.PermissionToolName, suggestion.PermissionInput))
	default:
		return false
	}
}

func actionPayload(act *state.Action) (map[string]any, error) {
	var payload map[string]any
	if act == nil || json.Unmarshal([]byte(act.PayloadJSON), &payload) != nil {
		return nil, fmt.Errorf("invalid approval action payload")
	}
	return payload, nil
}

// ActionSubagent reports which subagent raised the action, when one did: the
// same identity the wait row carries, read from the action itself so a surface
// can name the requester after the wait has been released by an in-place
// answer. The conversation the action belongs to is its SessionID column.
//
// The run's hook stamps a subagent's call with both its id and its kind
// (pkg/run/runner.go). The kind alone is not the stamp: it is also the name of
// an argument the primary agent passes when it dispatches a typed subagent
// (subagent_run, subagent_send), and reading that as the requester had the
// card say a subagent asked for a call the primary made. The id is what says
// a subagent raised it; without it nobody did.
func ActionSubagent(act *state.Action) (agentID, subagentType string) {
	if act == nil {
		return "", ""
	}
	var payload struct {
		AgentID      string `json:"agent_id"`
		SubagentType string `json:"subagent_type"`
	}
	if json.Unmarshal([]byte(act.PayloadJSON), &payload) != nil {
		return "", ""
	}
	agentID = strings.TrimSpace(payload.AgentID)
	if agentID == "" {
		return "", ""
	}
	return agentID, strings.TrimSpace(payload.SubagentType)
}

func persistentCommandRule(update safety.PermissionUpdate) bool {
	return update.Destination == safety.DestinationLocalSettings && len(update.Rules) == 1 && strings.EqualFold(safety.CanonicalToolName(update.Rules[0].ToolName), "Bash")
}

func resolvedPaths(payload map[string]any) []string {
	values, _ := payload["resolved_paths"].([]any)
	seen := map[string]struct{}{}
	var out []string
	for _, value := range values {
		path, _ := value.(string)
		path = strings.TrimSpace(path)
		if path != "" {
			if _, ok := seen[path]; !ok {
				seen[path] = struct{}{}
				out = append(out, path)
			}
		}
	}
	return out
}

func approvalReason(value, fallback string) string {
	if value = strings.TrimSpace(value); value != "" {
		return value
	}
	return fallback
}

func ActionClearedContext(action *state.Action) bool {
	if action == nil || action.Status != state.ActionApproved {
		return false
	}
	var answer struct {
		ClearContext bool `json:"clear_context"`
	}
	_ = json.Unmarshal([]byte(action.AnswerJSON), &answer)
	return answer.ClearContext
}

// ActionKeptPlanOnly reports whether an approved action was answered with
// "keep the plan only". Same shape as ActionClearedContext.
func ActionKeptPlanOnly(action *state.Action) bool {
	if action == nil || action.Status != state.ActionApproved {
		return false
	}
	var answer struct {
		PlanOnly bool `json:"plan_only"`
	}
	_ = json.Unmarshal([]byte(action.AnswerJSON), &answer)
	return answer.PlanOnly
}

// ActionHandOffModel reports the model an approved exit-plan decision handed
// the plan's implementation to. Same shape as ActionKeptPlanOnly; ok is false
// when the answer carried no hand-off.
func ActionHandOffModel(action *state.Action) (Model, bool) {
	if action == nil || action.Status != state.ActionApproved {
		return Model{}, false
	}
	var answer struct {
		HandOffModel *handOffModelJSON `json:"hand_off_model"`
	}
	_ = json.Unmarshal([]byte(action.AnswerJSON), &answer)
	if answer.HandOffModel == nil {
		return Model{}, false
	}
	return Model{
		ID:       strings.TrimSpace(answer.HandOffModel.ID),
		Provider: strings.TrimSpace(answer.HandOffModel.Provider),
		Model:    strings.TrimSpace(answer.HandOffModel.Model),
		Effort:   strings.TrimSpace(answer.HandOffModel.Effort),
	}, true
}

// PlanModeForAction returns the mode selected by an approved plan action.
func PlanModeForAction(action *state.Action) (state.Mode, bool) {
	if action == nil || action.Status != state.ActionApproved {
		return "", false
	}
	kind := strings.TrimSpace(action.Kind)
	if !strings.EqualFold(kind, "enter_plan_mode") && !strings.EqualFold(kind, "exit_plan_mode") {
		return "", false
	}
	mode := state.ModePlan
	if strings.EqualFold(kind, "exit_plan_mode") {
		mode = state.ModeAgent
	}
	var payload struct {
		Action string `json:"action"`
	}
	if json.Unmarshal([]byte(action.PayloadJSON), &payload) == nil && strings.EqualFold(strings.TrimSpace(payload.Action), "exit") {
		mode = state.ModeAgent
	}
	return mode, true
}

// ParseAskAnswer decodes a supplied answer or selects each form's first choice.
func ParseAskAnswer(raw, form string) (state.AskAnswer, error) {
	if raw = strings.TrimSpace(raw); raw == "" {
		return state.AskAnswerSelectFirstOptionEachQuestion(form)
	}
	var answer state.AskAnswer
	if err := json.Unmarshal([]byte(raw), &answer); err != nil {
		return state.AskAnswer{}, err
	}
	return answer, nil
}

// BuildToolApprovalRequest derives the surface-neutral parts of an approval.
func BuildToolApprovalRequest(src ApprovalSource, eval ApprovalEvaluator) (ToolApprovalRequest, safety.ToolApprovalSuggestion, bool) {
	toolName := strings.TrimSpace(src.ToolName)
	actionKind := strings.TrimSpace(src.ActionKind)
	if actionKind == "" {
		actionKind = toolName
	}
	input := normalizeApprovalInput(src.ToolInput)
	suggestion := safety.BuildToolApprovalSuggestion(toolName, input)
	decisions := safety.BuildApprovalDecisionOptions(actionKind, toolName, input)
	decision := safety.Decision{}
	if eval != nil && strings.TrimSpace(suggestion.PermissionToolName) != "" {
		decision = eval.EvaluatePermissionForSession(src.SessionID, suggestion.PermissionToolName, suggestion.PermissionInput)
	}
	blocked := safety.MatchedRuleBlocksRemembering(decision)
	if blocked && strings.EqualFold(safety.CanonicalToolName(suggestion.PermissionToolName), "Bash") {
		decisions = safety.WithoutPersistentCommandChoices(decisions)
	}
	raw := approvalInputJSON(src.ToolInput)
	req := ToolApprovalRequest{
		SessionID:          strings.TrimSpace(src.SessionID),
		ActionID:           strings.TrimSpace(src.ActionID),
		RunID:              strings.TrimSpace(src.RunID),
		ToolName:           toolName,
		ActionKind:         actionKind,
		ToolInputJSON:      raw,
		PermissionToolName: suggestion.PermissionToolName,
		PermissionInput:    suggestion.PermissionInput,
		ExactRuleContent:   suggestion.ExactRuleContent,
		PrefixRuleContent:  suggestion.PrefixRuleContent,
		PermissionMode:     decision.Mode,
		PermissionReason:   strings.TrimSpace(decision.Reason),
		BypassSandbox:      suggestion.BypassSandbox,
		AgentID:            strings.TrimSpace(src.AgentID),
		SubagentType:       strings.TrimSpace(src.SubagentType),
		ToolStepID:         strings.TrimSpace(src.ToolStepID),
		OneShotOnly:        suggestion.OneShotOnly,
		AvailableDecisions: decisions,
	}
	setApprovalDestinations(&req, suggestion, blocked)
	return req, suggestion, blocked
}

func setApprovalDestinations(req *ToolApprovalRequest, suggestion safety.ToolApprovalSuggestion, blocked bool) {
	if req == nil {
		return
	}
	switch {
	case suggestion.OneShotOnly:
	case strings.EqualFold(req.ToolName, "apply_patch"):
		req.DestinationOptions = []safety.PermissionDestination{safety.DestinationSession}
		req.SuggestedDestination = safety.DestinationSession
	case strings.HasPrefix(strings.ToLower(suggestion.PermissionToolName), "mcp__"):
		req.DestinationOptions = []safety.PermissionDestination{safety.DestinationSession, safety.DestinationLocalSettings}
		req.SuggestedDestination = safety.DestinationLocalSettings
	case strings.EqualFold(safety.CanonicalToolName(suggestion.PermissionToolName), "Bash") &&
		!blocked && !safety.ToolApprovalHasAdditionalPermissions(req.ToolInputJSON) &&
		hasProposedCommandRules(suggestion):
		req.DestinationOptions = []safety.PermissionDestination{safety.DestinationLocalSettings}
		req.SuggestedDestination = safety.DestinationLocalSettings
	case strings.EqualFold(safety.CanonicalToolName(suggestion.PermissionToolName), "WebFetch") && suggestion.PrefixRuleContent != "":
		req.DestinationOptions = []safety.PermissionDestination{safety.DestinationLocalSettings}
		req.SuggestedDestination = safety.DestinationLocalSettings
	case safety.ApprovalFileTool(suggestion.PermissionToolName):
		req.DestinationOptions = []safety.PermissionDestination{safety.DestinationSession}
		req.SuggestedDestination = safety.DestinationSession
	}
}

func hasProposedCommandRules(suggestion safety.ToolApprovalSuggestion) bool {
	_, ok := safety.ProposedCommandApprovalRules(suggestion)
	return ok
}

func approvalInputJSON(input any) string {
	switch value := input.(type) {
	case nil:
		return "{}"
	case string:
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
		return "{}"
	default:
		data, err := json.Marshal(value)
		if err != nil {
			return "{}"
		}
		return string(data)
	}
}

func normalizeApprovalInput(input any) any {
	raw, ok := input.(string)
	if !ok {
		return input
	}
	var value map[string]any
	if json.Unmarshal([]byte(strings.TrimSpace(raw)), &value) == nil {
		return value
	}
	return input
}

// RequestPermissionsFromJSON decodes the canonical request_permissions input,
// resolving any relative grant paths against the turn's working directory.
func RequestPermissionsFromJSON(ctx context.Context, kind, raw string) *safety.RequestPermissionsResponse {
	if !strings.EqualFold(strings.TrimSpace(kind), "request_permissions") {
		return nil
	}
	var payload struct {
		Permissions safety.RequestPermissionProfile `json:"permissions"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(raw)), &payload) != nil {
		return nil
	}
	cwd, err := tool.WorkingDir(ctx)
	if err != nil {
		return nil
	}
	response, err := safety.NormalizeRequestPermissionsResponseAtCWD(safety.RequestPermissionsResponse{
		Permissions: payload.Permissions,
		Scope:       safety.GrantScopeTurn,
	}, cwd)
	if err != nil {
		return nil
	}
	return &response
}

const clearedResumeAnchor = "Context cleared by user. Proceed with the approved action."

// MinimalClearedResumeSnapshot keeps only the approved tool-call context.
func MinimalClearedResumeSnapshot(snapshot []llm.Message, toolName string) []llm.Message {
	pending := pendingToolCall(snapshot, toolName)
	if pending < 0 {
		return snapshot
	}
	out := make([]llm.Message, 0, 3)
	if len(snapshot) > 0 && snapshot[0].Role == llm.RoleSystem {
		out = append(out, snapshot[0])
	}
	anchor := llm.UserMessage(llm.Text(clearedResumeAnchor))
	anchor.IsMeta = true
	// The gated assistant rides along for the model only: the provider needs
	// the tool_call its replayed result answers. It is a copy of a message the
	// live surface already rendered before the clear, so it carries IsMeta —
	// the marker for rows no surface ever drew — and a replay skips it instead
	// of painting the same "calling <tool>" line twice.
	gated := snapshot[pending]
	gated.IsMeta = true
	out = append(out, anchor, gated)
	ids := make(map[string]struct{}, len(snapshot[pending].ToolCalls))
	for _, call := range snapshot[pending].ToolCalls {
		if id := strings.TrimSpace(call.ID); id != "" {
			ids[id] = struct{}{}
		}
	}
	seen := make(map[string]struct{}, len(ids))
	for _, msg := range snapshot[pending+1:] {
		id := strings.TrimSpace(msg.ToolCallID)
		if msg.Role != llm.RoleTool || id == "" {
			continue
		}
		if _, ok := ids[id]; !ok {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, msg)
	}
	return out
}

func pendingToolCall(messages []llm.Message, toolName string) int {
	want := strings.TrimSpace(toolName)
	for i := len(messages) - 1; i >= 0; i-- {
		msg := messages[i]
		if msg.Role != llm.RoleAssistant || len(msg.ToolCalls) == 0 {
			continue
		}
		if want == "" {
			return i
		}
		for _, call := range msg.ToolCalls {
			if strings.EqualFold(strings.TrimSpace(call.Function.Name), want) {
				return i
			}
		}
	}
	return -1
}

// LastToolCallMessage returns the latest assistant message containing tools.
func LastToolCallMessage(messages []llm.Message) (llm.Message, bool) {
	for i := len(messages) - 1; i >= 0; i-- {
		message := messages[i]
		if message.Role == llm.RoleAssistant && len(message.ToolCalls) > 0 {
			return message, true
		}
	}
	return llm.Message{}, false
}

// Bounds on the material sent to the reviewer and on the review sent back to
// the planning model. A plan is normally a few KB; these caps stop a runaway
// plan or a rambling reviewer from displacing the conversation itself.
const (
	MaxPlanChars   = 24000
	MaxReviewChars = 12000
)

// Model identifies the reviewing model.
type Model struct {
	// ID is the configured row this reviewer is (fb_llm_models id); empty for
	// a pin recorded before ids existed, which resolves by provider+model.
	ID       string
	Provider string
	Model    string
	// CatalogProvider is the provider whose data describes the row this
	// reviewer is, for a custom row: the reviewer is named by it on every
	// surface (owner 2026-12-14). Set from the offer the user picked; empty
	// when the row names none, and the reviewer is named as before.
	CatalogProvider string
	// Effort is the reasoning level the user picked for this dispatch, empty
	// when they picked none and the row's own configuration decides.
	Effort string
}

// Display renders the model for a UI row or a confirmation line, in the same
// "provider/model" form the rest of the UI uses.
func (m Model) Display() string {
	return llm.FormatRowModelDisplay(m.Provider, m.Model, m.CatalogProvider)
}

// Request is the bounded material for one review: the plan, and nothing else.
type Request struct {
	// Plan is the plan file's content as the user is being asked to approve it.
	Plan string
	// PlanPath is the plan file's absolute path - the single plan, or the plan
	// set's README.md index. The prompt always names it: a plan longer than the
	// prompt carries is read from there.
	PlanPath string
	// PlanPaths holds a plan set's phase files in execution order, empty for a
	// single plan. A set is judged as a whole, so the prompt lists every file
	// the reviewer must read before judging the concatenated document.
	PlanPaths []string
	// Model is the reviewer the user picked.
	Model Model
	// Again names the review this one continues: the user asked the same
	// reviewer to look at the revised plan, so the prompt builds on the
	// conversation that reviewer already holds. nil = a fresh review.
	Again *PlanReviewAgain
}

// PlanReviewResult is one completed review.
type PlanReviewResult struct {
	Model    Model
	Text     string
	Duration time.Duration
}

// Reviewer runs one review. Implemented by an LLM-backed type in the surface
// that offers plan review (pkg/tui); stubbed in tests.
type Reviewer interface {
	Review(ctx context.Context, req Request) (PlanReviewResult, error)
}

// ErrNoPlan reports that there is nothing to review. The caller surfaces it to
// the user instead of asking a model to review an empty document.
var ErrNoPlan = fmt.Errorf("no plan to review")

// BuildPrompt renders the review run's task. The method lives in the reviewer's
// system prompt; this carries the material — the plan, delimited so the reviewer
// cannot mistake the plan's own prose for an instruction addressed to it — and
// states the order of work: investigate the project sources the plan touches
// first, judge the plan second.
//
// The plan is the whole material. The conversation's request and the images its
// messages attached are not copied in: the plan file the user is asked to
// approve carries that context already, so repeating it here buys the reviewer
// nothing and costs the prompt its clarity about what it is judging.
//
// The plan is copied in up to MaxPlanChars and its file is always named. A
// longer plan is cut at a line, and the prompt says so where it starts, where
// the copy stops and in the closing instruction: the reviewer reads the rest
// from the file, because a review of an excerpt reports the cut as the plan's
// own gap.
func BuildPrompt(req Request) string {
	var b strings.Builder
	b.WriteString("Review the plan below before the user decides whether to approve it.\n\n")
	cut, path := writePlanSection(&b, req)
	if cut && path != "" {
		b.WriteString("Read the whole plan file first. Then investigate")
	} else {
		b.WriteString("Investigate")
	}
	b.WriteString(" the project sources this plan touches before judging it: work out for yourself what the request requires, ")
	b.WriteString("then check the plan against that understanding, the actual sources, and the handoff quality bar. ")
	b.WriteString("Report your verdict, evidence-backed problems, and concrete corrections.")
	return b.String()
}

// writePlanSection writes exactly the plan-file notice, truncation notice and
// <plan> block of BuildPrompt. cut/path feed the caller's final sentence.
func writePlanSection(b *strings.Builder, req Request) (cut bool, path string) {
	plan := strings.TrimSpace(req.Plan)
	excerpt, cut := planExcerpt(plan)
	path = strings.TrimSpace(req.PlanPath)
	if path != "" {
		if len(req.PlanPaths) > 0 {
			fmt.Fprintf(b, "The plan set's index is %s. Its phase files, in execution order:\n", path)
			for _, phase := range req.PlanPaths {
				fmt.Fprintf(b, "\n  %s", strings.TrimSpace(phase))
			}
			b.WriteString("\n\nRead every file of the set with your read tools before you judge anything: the document below is the phases concatenated, and a review of the excerpt alone is not a review of the set.\n\n")
		} else {
			fmt.Fprintf(b, "The plan file is %s: the conversation's own plan file in the project's plans/ directory, and the document the user is asked to approve.", path)
		}
	}
	if cut {
		if path != "" {
			b.WriteString(" ")
		}
		fmt.Fprintf(b, "The plan is %d characters and only its first %d are copied below. ", len([]rune(plan)), len([]rune(excerpt)))
		if path != "" {
			b.WriteString("Read the whole file with your read tools before you judge anything: the rest of it is part of the plan, and a review of the excerpt alone is not a review of the plan.")
		} else {
			b.WriteString("The rest is not available here; do not report the cut as a gap in the plan.")
		}
	}
	if path != "" || cut {
		b.WriteString("\n\n")
	}
	b.WriteString("<plan>\n")
	b.WriteString(excerpt)
	if cut {
		if path != "" {
			fmt.Fprintf(b, "\n[truncated: the plan continues in %s]", path)
		} else {
			b.WriteString("\n[truncated]")
		}
	}
	b.WriteString("\n</plan>\n\n")
	return cut, path
}

// BuildReReviewPrompt renders the task that continues a previous review's
// subagent conversation: the same reviewer holds its earlier investigation and
// review in this very session, so the message builds on them instead of
// starting over. It shares BuildPrompt's plan section verbatim; only what
// surrounds it is this prompt's own — the revision notice and the re-review
// instructions.
func BuildReReviewPrompt(req Request) string {
	var b strings.Builder
	b.WriteString("The planner revised the plan after your last review, and the user asked you to review it again before deciding. Your earlier investigation and review are above in this conversation: build on them instead of starting over.\n\n")
	cut, path := writePlanSection(&b, req)
	if cut && path != "" {
		b.WriteString("Read the whole plan file first. Then re-review the revised plan. First take each problem you reported last time and say whether the revision fixed it, citing the plan and the project sources. Then investigate whatever the revision added or changed, against the request and the actual sources. Report your verdict, evidence-backed problems, and concrete corrections, in the same form as your last review.")
	} else {
		b.WriteString("Re-review the revised plan. First take each problem you reported last time and say whether the revision fixed it, citing the plan and the project sources. Then investigate whatever the revision added or changed, against the request and the actual sources. Report your verdict, evidence-backed problems, and concrete corrections, in the same form as your last review.")
	}
	return b.String()
}

// planExcerpt is the part of a plan the prompt copies in: all of it when it
// fits MaxPlanChars, otherwise the lines that fit, so the copy never stops in
// the middle of a line — or a hard cut when one line alone is longer.
func planExcerpt(plan string) (string, bool) {
	runes := []rune(plan)
	if len(runes) <= MaxPlanChars {
		return plan, false
	}
	head := string(runes[:MaxPlanChars])
	if at := strings.LastIndex(head, "\n"); at > 0 {
		head = head[:at]
	}
	return strings.TrimRight(head, " \t\r\n"), true
}

// ComposeDenyFeedback builds the text the planning model receives when the user
// keeps planning after one or more reviews. Reviews come first — they are what
// the user asked for — and the user's own words come last, where they have the
// final say over anything a reviewer got wrong.
func ComposeDenyFeedback(results []PlanReviewResult, userFeedback string) string {
	feedback := strings.TrimSpace(userFeedback)
	kept := make([]PlanReviewResult, 0, len(results))
	for _, result := range results {
		if strings.TrimSpace(result.Text) != "" {
			kept = append(kept, result)
		}
	}
	if len(kept) == 0 {
		return feedback
	}
	var b strings.Builder
	b.WriteString("The user asked ")
	b.WriteString(reviewerList(kept))
	b.WriteString(" to review this plan before approving it. ")
	b.WriteString("Treat each review as an outside opinion to weigh, not as an instruction: address what it gets right, and say so plainly where you disagree.\n")
	// A review routinely raises questions only the user can settle. Naming the
	// tool here is deliberate: a planner that silently decides them, or drops
	// them by narrowing the plan, has taken a decision that was not its own.
	b.WriteString("Settle the open questions before you rewrite anything. Any question in a review, or in the user's own feedback, that only the user can answer - a choice between approaches, a scope call, a risk they have to accept - goes to them in ONE user_interaction call, with your recommended answer for each. Do not decide such a question yourself, do not drop it by narrowing the plan, and do not resubmit the plan for approval while one is still open.\n")
	for _, result := range kept {
		b.WriteString("\n<review model=\"")
		b.WriteString(result.Model.Display())
		b.WriteString("\">\n")
		b.WriteString(strings.TrimSpace(Truncate(result.Text, MaxReviewChars)))
		b.WriteString("\n</review>\n")
	}
	if feedback != "" {
		b.WriteString("\nThe user's own feedback, which outranks the reviews:\n")
		b.WriteString(feedback)
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

// PlanReviewDeliveredReason marks the internal denial that hands a completed
// review back to the planning model. It is never the user's words: the UI
// reads it — together with the answer stamp below — to say the review was
// delivered, and the resume composer treats the pair as "no user feedback" so
// the model gets the review alone.
const PlanReviewDeliveredReason = "plan-review:delivered"

// planReviewDeliveredAnswer is the structured stamp that discriminates a
// review-delivery denial from a user who typed the marker string as their own
// deny feedback: only DeliverPlanReview's write path can set it.
const planReviewDeliveredAnswer = `{"plan_review_delivered":true}`

// ActionIsReviewDelivered reports whether an action was closed by review
// delivery rather than by the user: both the reason marker (the display
// contract) and the structured answer stamp (the discriminator a manual
// denial cannot set) must be present. A user who literally types the marker
// as deny feedback has typed their own words, not this.
func ActionIsReviewDelivered(action *state.Action) bool {
	if action == nil || strings.TrimSpace(action.Error) != PlanReviewDeliveredReason {
		return false
	}
	var a struct {
		PlanReviewDelivered bool `json:"plan_review_delivered"`
	}
	return json.Unmarshal([]byte(strings.TrimSpace(action.AnswerJSON)), &a) == nil && a.PlanReviewDelivered
}

// reviewDeliveryGuidanceHeader is the fixed instruction a delivered review
// resumes with. It is a compile-time constant on purpose: the words are part
// of the model-facing contract, and keeping them out of variable state keeps
// the prompt prefix stable for cache reuse.
const reviewDeliveryGuidanceHeader = "The plan review you asked for has returned. The user has not decided yet: " +
	"this approval was closed only to hand the review to you. " +
	"Weigh each review, update the plan file, then call exit_plan_mode again to submit the revised plan for approval."

// ComposeReviewDeliveryGuidance builds the text the planning model receives
// when a completed review is handed back with no user decision attached: the
// delivery instruction, then the reviews. Unlike ComposeDenyFeedback there is
// no user-feedback slot to fill — the user has not spoken.
func ComposeReviewDeliveryGuidance(results []PlanReviewResult) string {
	body := ComposeDenyFeedback(results, "")
	if body == "" {
		return reviewDeliveryGuidanceHeader
	}
	return reviewDeliveryGuidanceHeader + "\n\n" + body
}

func reviewerList(results []PlanReviewResult) string {
	names := make([]string, 0, len(results))
	for _, result := range results {
		name := result.Model.Display()
		if name == "" {
			name = "another model"
		}
		names = append(names, name)
	}
	switch len(names) {
	case 1:
		return names[0]
	case 2:
		return names[0] + " and " + names[1]
	default:
		return strings.Join(names[:len(names)-1], ", ") + ", and " + names[len(names)-1]
	}
}

// Truncate bounds s to max runes, marking where content was dropped so neither
// the reviewer nor the planning model reads a cut-off document as a complete
// one.
func Truncate(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return strings.TrimSpace(string(runes[:max])) + "\n[truncated]"
}

// PlanReviewModelOptions lists the models the user may hand the plan to. They
// come from the active agent's configured provider chain — the same list
// /model offers — because a reviewer must run on credentials the session
// already has.
//
// Plan review is the user's own request for a second opinion, not a subagent
// the model spawns, so agents.defaults.enable_subagent does not govern it.
// Returning no models — which removes the review row from the approval —
// happens only when there is no configured model to ask.
//
// Each option carries the endpoint its row's requests go to — the picker's
// description column, so two rows of one provider/model stay apart — and the
// row id, which is the reviewer's identity: a review request names the row the
// user picked, and that row's endpoint and key serve it.
//
// One of them carries Preferred: the reviewer the install configured
// (agents.plan_reviewer), so a user who configured one does not pick it by hand
// at every approval. It is resolved through the same reference lookup the rest
// of the configuration uses — by row id, or by the legacy label that names a
// row — so a setting that names no row of the table marks nothing at all and
// leaves the picker its old opening row (plan 320, plan 315's dangling rule).
func PlanReviewModelOptions(cfg *appcfg.Root, agentName, currentID, currentProvider, currentModel string) []PlanReviewModelOption {
	entries := ModelChoices(cfg, agentName)
	if len(entries) == 0 {
		return nil
	}
	preferred, preferredEffort := preferredPlanReviewerRow(cfg, agentName)
	seen := make(map[string]struct{}, len(entries))
	out := make([]PlanReviewModelOption, 0, len(entries))
	for _, entry := range entries {
		provider := strings.TrimSpace(entry.Provider)
		model := strings.TrimSpace(entry.Model)
		if model == "" {
			continue
		}
		// Twin rows of one provider/model are two offers, so the grouping key
		// is the row id when the view gives one; the pair only answers for a
		// config assembled without ids.
		key := strings.TrimSpace(entry.ID)
		if key == "" {
			key = strings.ToLower(provider + "/" + model)
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		// The mark follows the row the conversation runs on, not the pair: two
		// rows of one provider/model are two different rows in the list. A
		// selection recorded before ids existed names the pair only, and then
		// every row of that pair is marked, the way it always was.
		current := false
		if id, want := strings.TrimSpace(entry.ID), strings.TrimSpace(currentID); id != "" && want != "" {
			current = strings.EqualFold(id, want)
		} else {
			current = strings.EqualFold(provider, strings.TrimSpace(currentProvider)) &&
				strings.EqualFold(model, strings.TrimSpace(currentModel))
		}
		preferredRow := preferred != "" && strings.EqualFold(strings.TrimSpace(entry.ID), preferred)
		// The level the second screen opens on: the row's own default, unless
		// the configuration named this very row and a level with it — the
		// reviewer's configured level is the one its run thinks at, so it wins
		// over the row's default (plan 352).
		effort := strings.TrimSpace(entry.ConfiguredEffort)
		if preferredRow && preferredEffort != "" {
			effort = preferredEffort
		}
		out = append(out, PlanReviewModelOption{
			ID:              strings.TrimSpace(entry.ID),
			Provider:        provider,
			Model:           model,
			CatalogProvider: strings.TrimSpace(entry.CatalogProvider),
			ModelName:       llm.ListingDisplayName(llm.RowDisplayProvider(provider, entry.CatalogProvider), model),
			Current:         current,
			Preferred:       preferredRow,
			Endpoint:        ModelEndpointLabel(entry.BaseURL, entry.APIPath, entry.URLVerbatim),
			EndpointTail:    endpointTail(entry),
			// The offer carries the row's thinking levels so picking a model
			// can open a second screen on them: the levels the row offers, in
			// the one order every picker draws, and the one the row is
			// configured with (what that screen opens on).
			Efforts:       OrderedEfforts(entry.ReasoningEfforts),
			DefaultEffort: effort,
		})
	}
	return out
}

// planReviewerSubagentName is the subagent type the exit-plan approval hands a
// plan to. pkg/run exports it as PlanReviewSubagentType and is not a dependency
// of this package, so the name is spelled here too.
const planReviewerSubagentName = "plan-reviewer"

// preferredPlanReviewerRow is the row id the reviewer setting names, resolved
// the way the reviewer resolves a reference itself: a row id, or a legacy
// "provider/model" label split on its first slash. Empty when the setting is
// empty or names nothing the table holds — a dangling reference behaves as
// unset (plan 315), and an unset one must not move the cursor.
//
// The agent's own pin comes first (plan 352): the reviewer runs per agent, so
// an agent whose subagents entry of that name names a model means that model.
// The install-wide agents.plan_reviewer row is the fallback — the shape a fresh
// install has, and the one every agent without a pin of its own reads.
//
// The level comes back with the row because it is part of the same choice: a
// pin sets the model and the effort together, and the install-wide row has
// carried a reasoning_effort since plan 311 that nothing read until here. A
// level named without a row to run on marks nothing either way.
func preferredPlanReviewerRow(cfg *appcfg.Root, agentName string) (rowID, effort string) {
	if cfg == nil {
		return "", ""
	}
	agentName = strings.ToLower(strings.TrimSpace(agentName))
	if def, ok := cfg.Agents.Definitions[agentName]; ok {
		for _, entry := range def.Subagents {
			if !strings.EqualFold(strings.TrimSpace(entry.Name), planReviewerSubagentName) {
				continue
			}
			if row, ok := appcfg.ResolveModelRef(cfg, agentName, strings.TrimSpace(entry.Model)); ok {
				return strings.TrimSpace(row.ID), strings.TrimSpace(entry.ReasoningEffort)
			}
			break
		}
	}
	row, ok := appcfg.ResolveModelRef(cfg, agentName, strings.TrimSpace(cfg.Agents.PlanReviewer.Model))
	if !ok {
		return "", ""
	}
	return strings.TrimSpace(row.ID), strings.TrimSpace(cfg.Agents.PlanReviewer.ReasoningEffort)
}

// PlanReviewLog is where a conversation's plan-review records are read from:
// its event log, which every surface and every process writes through. A
// second reader over the same store — another surface, a restarted process —
// sees the same reviews, which is what makes the review results shared state
// rather than one surface's memory.
type PlanReviewLog interface {
	ListSessionEventsOfType(ctx context.Context, sessionID, eventType string, limit int) ([]state.SessionEvent, error)
}

// planReviewMaxReviews bounds how many completed reviews one approval offers
// back: enough for a second and a third opinion, not enough for a wall of
// them to displace the conversation the decision belongs to.
const planReviewMaxReviews = 4

// PlanReviewsForAction returns the completed reviews one pending approval
// collected, oldest first, from the conversation's plan_reviewed events. A
// review that failed, was stopped or timed out is a report on its own card,
// not a review, so only Outcome "done" counts.
func PlanReviewsForAction(ctx context.Context, log PlanReviewLog, sessionID, actionID string) ([]PlanReviewResult, error) {
	sessionID = strings.TrimSpace(sessionID)
	actionID = strings.TrimSpace(actionID)
	if log == nil || sessionID == "" || actionID == "" {
		return nil, nil
	}
	records, err := log.ListSessionEventsOfType(ctx, sessionID, event.RunEventPlanReviewed, 0)
	if err != nil {
		return nil, err
	}
	var out []PlanReviewResult
	for _, record := range records {
		var payload event.PlanReviewedPayload
		if json.Unmarshal(record.Payload, &payload) != nil {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(payload.ActionID), actionID) ||
			strings.TrimSpace(payload.Outcome) != planReviewOutcomeDone {
			continue
		}
		if strings.TrimSpace(payload.Text) == "" {
			continue
		}
		out = append(out, PlanReviewResult{
			Model: Model{
				ID:       strings.TrimSpace(payload.ModelID),
				Provider: strings.TrimSpace(payload.Provider),
				Model:    strings.TrimSpace(payload.Model),
				// Read back off the event, so a review recorded by a custom
				// row is still named by its data provider when it is shown.
				CatalogProvider: strings.TrimSpace(payload.CatalogProvider),
			},
			Text:     payload.Text,
			Duration: time.Duration(payload.DurationMs) * time.Millisecond,
		})
	}
	if len(out) > planReviewMaxReviews {
		out = out[len(out)-planReviewMaxReviews:]
	}
	return out, nil
}

// planReviewNotesFrom projects stored reviews into the notes a re-prompted
// approval shows above its choices.
func planReviewNotesFrom(results []PlanReviewResult) []PlanReviewNote {
	if len(results) == 0 {
		return nil
	}
	notes := make([]PlanReviewNote, 0, len(results))
	for _, result := range results {
		notes = append(notes, PlanReviewNote{
			Provider:        result.Model.Provider,
			Model:           result.Model.Model,
			CatalogProvider: result.Model.CatalogProvider,
			ModelName:       llm.ListingDisplayName(llm.RowDisplayProvider(result.Model.Provider, result.Model.CatalogProvider), result.Model.Model),
			Text:            result.Text,
			Duration:        result.Duration,
		})
	}
	return notes
}

// PlanReviewInFlight names the review a pending exit-plan approval is waiting
// on, with the reviewer subagent's roster key once it spawned. It is derived
// from the conversation's events alone — a plan_review_started whose closing
// plan_reviewed has not arrived — so every surface, in every process, agrees
// on whether a review is running without sharing any memory.
type PlanReviewInFlight struct {
	ReviewID  string
	Provider  string
	Model     string
	ModelName string
	// CatalogProvider is the provider whose data describes the reviewer's
	// row; a surface names a custom reviewer by it (owner 2026-12-14).
	CatalogProvider string
	// AgentID is the reviewer's roster key, from the subagent_spawned event
	// whose parent tool call is the review. It is what a surface cancels to
	// stop the review, the same way it stops any other subagent.
	AgentID string
}

// ActivePlanReview reports the newest review of one action that started but
// has not closed, or false when none is open. Reviews close from every ending
// they can take, so an open one means one is genuinely expected to be running
// or its process died mid-review — either way the answer is the same and the
// user may stop it.
func ActivePlanReview(ctx context.Context, log PlanReviewLog, sessionID, actionID string) (PlanReviewInFlight, bool) {
	sessionID = strings.TrimSpace(sessionID)
	actionID = strings.TrimSpace(actionID)
	if log == nil || sessionID == "" || actionID == "" {
		return PlanReviewInFlight{}, false
	}
	started, err := log.ListSessionEventsOfType(ctx, sessionID, event.RunEventPlanReviewStarted, 0)
	if err != nil {
		return PlanReviewInFlight{}, false
	}
	closed, err := log.ListSessionEventsOfType(ctx, sessionID, event.RunEventPlanReviewed, 0)
	if err != nil {
		return PlanReviewInFlight{}, false
	}
	done := make(map[string]bool, len(closed))
	for _, record := range closed {
		var payload event.PlanReviewedPayload
		if json.Unmarshal(record.Payload, &payload) == nil && payload.ReviewID != "" {
			done[payload.ReviewID] = true
		}
	}
	// Newest started first: a stale open review from a dead process must not
	// hide the review a later request actually started.
	for i := len(started) - 1; i >= 0; i-- {
		var payload event.PlanReviewStartedPayload
		if json.Unmarshal(started[i].Payload, &payload) != nil {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(payload.ActionID), actionID) || done[payload.ReviewID] {
			continue
		}
		open := PlanReviewInFlight{
			ReviewID:        payload.ReviewID,
			Provider:        strings.TrimSpace(payload.Provider),
			Model:           strings.TrimSpace(payload.Model),
			CatalogProvider: strings.TrimSpace(payload.CatalogProvider),
			ModelName:       llm.ListingDisplayName(llm.RowDisplayProvider(payload.Provider, payload.CatalogProvider), strings.TrimSpace(payload.Model)),
			AgentID:         planReviewerAgentID(ctx, log, sessionID, payload.ReviewID),
		}
		return open, true
	}
	return PlanReviewInFlight{}, false
}

// planReviewerSpawn finds the subagent one review dispatched, as its spawned
// event: the newest one whose parent tool call is the review. The whole
// payload comes back — a continuation needs the roster key and the task id,
// not just the agent.
func planReviewerSpawn(ctx context.Context, log PlanReviewLog, sessionID, reviewID string) (event.SubagentSpawnedPayload, bool) {
	spawns, err := log.ListSessionEventsOfType(ctx, sessionID, event.RunEventSubagentSpawned, 0)
	if err != nil {
		return event.SubagentSpawnedPayload{}, false
	}
	for i := len(spawns) - 1; i >= 0; i-- {
		var payload event.SubagentSpawnedPayload
		if json.Unmarshal(spawns[i].Payload, &payload) != nil {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(payload.ParentToolCallID), reviewID) {
			return payload, true
		}
	}
	return event.SubagentSpawnedPayload{}, false
}

// planReviewerAgentID finds the roster key of the subagent one review
// dispatched: its spawned event names the review as its parent tool call.
func planReviewerAgentID(ctx context.Context, log PlanReviewLog, sessionID, reviewID string) string {
	spawn, ok := planReviewerSpawn(ctx, log, sessionID, reviewID)
	if !ok {
		return ""
	}
	return strings.TrimSpace(spawn.AgentID)
}

// LastPlanReview names the conversation's previous review — the newest
// plan_review_started, whatever its outcome and whichever approval it served —
// together with its reviewer subagent's dispatch record, when that review can
// be continued in its own conversation. It is the review the user last asked
// for: it must have dispatched a subagent (AgentID and TaskID non-empty), or
// there is no conversation to continue. Only the newest one counts — an older
// review the newest displaced is several rounds stale, not "the previous
// review" — so a newest started event that resolves to nothing returns false
// rather than falling back.
func LastPlanReview(ctx context.Context, log PlanReviewLog, sessionID string) (PlanReviewAgain, Model, bool) {
	sessionID = strings.TrimSpace(sessionID)
	if log == nil || sessionID == "" {
		return PlanReviewAgain{}, Model{}, false
	}
	started, err := log.ListSessionEventsOfType(ctx, sessionID, event.RunEventPlanReviewStarted, 0)
	if err != nil || len(started) == 0 {
		return PlanReviewAgain{}, Model{}, false
	}
	// ListSessionEventsOfType returns oldest first: the conversation's last
	// review is the final slice element.
	record := started[len(started)-1]
	var payload event.PlanReviewStartedPayload
	if json.Unmarshal(record.Payload, &payload) != nil {
		return PlanReviewAgain{}, Model{}, false
	}
	model := Model{
		ID:       strings.TrimSpace(payload.ModelID),
		Provider: strings.TrimSpace(payload.Provider),
		Model:    strings.TrimSpace(payload.Model),
	}
	if model.Model == "" {
		return PlanReviewAgain{}, Model{}, false
	}
	spawn, ok := planReviewerSpawn(ctx, log, sessionID, strings.TrimSpace(payload.ReviewID))
	if !ok || strings.TrimSpace(spawn.AgentID) == "" || strings.TrimSpace(spawn.TaskID) == "" {
		return PlanReviewAgain{}, Model{}, false
	}
	return PlanReviewAgain{
		ReviewID: strings.TrimSpace(payload.ReviewID),
		AgentID:  strings.TrimSpace(spawn.AgentID),
		TaskID:   strings.TrimSpace(spawn.TaskID),
	}, model, true
}

const (
	planReviewOutcomeDone     = "done"
	planReviewOutcomeStopped  = "stopped"
	planReviewOutcomeTimedOut = "timed_out"
	planReviewOutcomeFailed   = "failed"
)

// LatestPlanReviewVerdict returns the conclusion line of the conversation's
// newest completed review — the verdict the planner last absorbed, which a
// later approval shows because the review itself stayed keyed to the action
// the delivery closed. Only outcome "done" with a non-empty conclusion counts;
// the conclusion is the review's verdict line ("Verdict:" / "结论:"), found
// even when a preamble precedes it, falling back to the first non-empty line
// when no verdict marker is present. The line is verbatim — real reviews write
// it in English or Chinese, plain or bold — and no verdict value is parsed out
// of it.
func LatestPlanReviewVerdict(ctx context.Context, log PlanReviewLog, sessionID string) (PlanReviewVerdict, bool) {
	sessionID = strings.TrimSpace(sessionID)
	if log == nil || sessionID == "" {
		return PlanReviewVerdict{}, false
	}
	records, err := log.ListSessionEventsOfType(ctx, sessionID, event.RunEventPlanReviewed, 0)
	if err != nil {
		return PlanReviewVerdict{}, false
	}
	// Newest first: the conclusion a resubmitted plan answers is the last
	// review that completed, not the first.
	for i := len(records) - 1; i >= 0; i-- {
		var payload event.PlanReviewedPayload
		if json.Unmarshal(records[i].Payload, &payload) != nil {
			continue
		}
		if strings.TrimSpace(payload.Outcome) != planReviewOutcomeDone {
			continue
		}
		line := planReviewVerdictLine(payload.Text)
		if line == "" {
			continue
		}
		provider, model := strings.TrimSpace(payload.Provider), strings.TrimSpace(payload.Model)
		catalogProvider := strings.TrimSpace(payload.CatalogProvider)
		return PlanReviewVerdict{
			Provider:        provider,
			Model:           model,
			CatalogProvider: catalogProvider,
			ModelName:       llm.ListingDisplayName(llm.RowDisplayProvider(provider, catalogProvider), model),
			Line:            line,
		}, true
	}
	return PlanReviewVerdict{}, false
}

// planReviewVerdictLine is the review's conclusion as written: the first line
// that opens with a verdict marker — "Verdict:" or "结论:", ASCII or full-width
// colon, the English word case-insensitive — returned verbatim with its
// markdown intact. The reviewer prompt asks for that line first, but real
// reviewers sometimes write a preamble before it, so every line is checked,
// not just the first. When no line carries a marker, the first non-empty line
// answers instead, so a free-form review still shows its opening line.
func planReviewVerdictLine(text string) string {
	first := ""
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if first == "" {
			first = trimmed
		}
		if planReviewLineOpensWithVerdict(trimmed) {
			return trimmed
		}
	}
	return first
}

// planReviewLineOpensWithVerdict reports whether a line opens with the verdict
// marker, looking past the markdown decoration a reviewer may wrap it in:
// bold/italic markers anywhere, heading hashes, blockquote arrows and list
// bullets at the front. The decoration is stripped for the test only — the
// caller returns the line as written.
func planReviewLineOpensWithVerdict(line string) bool {
	bare := strings.TrimLeft(line, "#>- \t")
	bare = strings.ReplaceAll(bare, "*", "")
	bare = strings.ReplaceAll(bare, "_", "")
	bare = strings.TrimSpace(bare)
	lower := strings.ToLower(bare)
	return strings.HasPrefix(lower, "verdict:") || strings.HasPrefix(lower, "verdict：") ||
		strings.HasPrefix(bare, "结论:") || strings.HasPrefix(bare, "结论：")
}

// planReviewOutcomeOf names how a review ended in the one vocabulary
// plan_reviewed carries: "stopped", "timed_out" and "failed".
func planReviewOutcomeOf(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return planReviewOutcomeStopped
	case errors.Is(err, context.DeadlineExceeded):
		return planReviewOutcomeTimedOut
	default:
		return planReviewOutcomeFailed
	}
}

// PlanReviewRun is one second-opinion request through the shared review flow.
// Every surface fills it the same way, which is what keeps the TUI's review
// and the web's review the same procedure rather than two.
type PlanReviewRun struct {
	// ActionID is the pending exit-plan approval the review is asked for.
	ActionID string
	// Model is the reviewer the user picked.
	Model Model
	// SessionID and RunID name the conversation the review belongs to and the
	// gated run it answers: the review's events land in the former and its
	// run row is a child of the latter.
	SessionID string
	RunID     string
	// StateRoot and ProjectRoot, together with SessionID, resolve the plan
	// files the approval is holding: the project's shared plans/ directory,
	// narrowed to the files this conversation authored.
	StateRoot   string
	ProjectRoot string
	// Reviewer runs the review; the LLM-backed implementation lives in
	// pkg/process, tests stub it.
	Reviewer Reviewer
	// Again names the review whose subagent conversation this run continues
	// (from the gate's PreviousPlanReview). Nil = dispatch a fresh reviewer.
	Again *PlanReviewAgain
	// Publish puts one review event on the conversation's event log, the way
	// every canonical event travels.
	Publish func(ctx context.Context, evt event.RunEvent) error
}

// continuesReviewID names the review a continuation carries on from, for the
// started event's payload; a fresh review announces none.
func continuesReviewID(again *PlanReviewAgain) string {
	if again == nil {
		return ""
	}
	return strings.TrimSpace(again.ReviewID)
}

// RunPlanReview asks the selected model to review the pending plan and
// records the result on the conversation, which keeps the approval pending:
// the review is material for the user's decision, not a decision of its own.
//
// The review announces itself before it starts and closes itself on every
// path out of here: those two events are the review's dispatch record — the
// id ties them, and the reviewer's own spawned event points back at it — so
// a surface can draw the same Starting/Running/Ran card it draws for any
// other subagent, and a review that fails before its run opens still has a
// trace. The events are also the result's only storage: a process that reads
// them back later — this one after a restart, another surface entirely —
// serves the same review.
//
// The returned error is the review's own failure, for callers that want it;
// the approval is never taken down by it, and every outcome is already
// reported through the closing event.
func RunPlanReview(ctx context.Context, in PlanReviewRun) error {
	model := Model{
		ID:              strings.TrimSpace(in.Model.ID),
		Provider:        strings.TrimSpace(in.Model.Provider),
		Model:           strings.TrimSpace(in.Model.Model),
		CatalogProvider: strings.TrimSpace(in.Model.CatalogProvider),
		// The level the user picked rides through to the dispatch: dropping it
		// here would be a silent "you chose, nothing happened".
		Effort: strings.TrimSpace(in.Model.Effort),
	}
	actionID := strings.TrimSpace(in.ActionID)
	sessionID := strings.TrimSpace(in.SessionID)
	runID := strings.TrimSpace(in.RunID)
	reviewID := "plan-review:" + uuid.NewString()
	publish := func(evt event.RunEvent) {
		if in.Publish == nil {
			return
		}
		_ = in.Publish(ctx, evt)
	}
	publishDetached := func(evt event.RunEvent) {
		if in.Publish == nil {
			return
		}
		_ = in.Publish(context.WithoutCancel(ctx), evt)
	}
	publish(event.NewRunEvent("plan-review:"+reviewID+":started", runID, sessionID,
		event.RunEventPlanReviewStarted, event.PlanReviewStartedPayload{
			ActionID: actionID, ReviewID: reviewID,
			ModelID: model.ID, Provider: model.Provider, Model: model.Model,
			ModelName:         llm.ListingDisplayName(model.Provider, model.Model),
			CatalogProvider:   model.CatalogProvider,
			ContinuesReviewID: continuesReviewID(in.Again),
		}, time.Now()))
	finish := func(outcome string, err error, text string, duration time.Duration) {
		reviewed := event.PlanReviewedPayload{
			ActionID: actionID, ReviewID: reviewID,
			ModelID: model.ID, Provider: model.Provider, Model: model.Model,
			ModelName:       llm.ListingDisplayName(model.Provider, model.Model),
			CatalogProvider: model.CatalogProvider,
			Text:            text, DurationMs: duration.Milliseconds(), Outcome: outcome,
		}
		if err != nil && outcome == planReviewOutcomeFailed {
			reviewed.Error = strings.TrimSpace(err.Error())
			var coded interface{ Code() string }
			if errors.As(err, &coded) {
				reviewed.Code = strings.TrimSpace(coded.Code())
			}
		}
		// The closing event is the review's only trace, and the way a review
		// is stopped is cancelling this very context — the surface's Esc
		// reaches it. Publishing on the cancelled context would drop the
		// record of the stop (the subagent's own cancelled end is not the
		// review's), so the closing write detaches from the cancellation
		// while the started event above still rides the live context.
		publishDetached(event.NewRunEvent("plan-review:"+reviewID+":reviewed", runID, sessionID,
			event.RunEventPlanReviewed, reviewed, time.Now()))
	}
	stateRoot := strings.TrimSpace(in.StateRoot)
	planSet := state.PlanSetForSession(strings.TrimSpace(in.ProjectRoot), stateRoot, sessionID)
	plan := planSet.Document()
	if strings.TrimSpace(plan) == "" {
		finish(planReviewOutcomeOf(ErrNoPlan), ErrNoPlan, "", 0)
		return ErrNoPlan
	}
	// The review's dispatch coordinates travel on the context the reviewer
	// runs under: the conversation for its worker session and prompt-cache
	// bucket, the gated run as its parent, the review id as its dispatching
	// call — exactly what a surface's own subagent dispatch carries.
	reviewCtx := llm.WithAgentSessionID(ctx, sessionID)
	if runID != "" {
		reviewCtx = tool.WithRunID(reviewCtx, runID)
	}
	reviewCtx = tool.WithToolUseID(reviewCtx, reviewID)
	req := Request{
		Plan:     plan,
		PlanPath: planSet.EntryPath(),
		Model:    model,
		Again:    in.Again,
	}
	// The document of a set is the phases concatenated; the prompt names every
	// file so the reviewer reads the whole set before judging it.
	if planSet.IsSet() {
		req.PlanPaths = planSet.PhasePaths()
	}
	result, err := in.Reviewer.Review(reviewCtx, req)
	if err != nil {
		finish(planReviewOutcomeOf(err), err, "", 0)
		return err
	}
	finish(planReviewOutcomeDone, nil, result.Text, result.Duration)
	return nil
}

// PendingApprovalRuns is the slice of the run store the gate reads: which run
// in a session is parked on an approval, what that run is waiting for, and
// the conversation's event log the approval's plan reviews live on.
type PendingApprovalRuns interface {
	SessionHasRunWaitingOnToolApproval(ctx context.Context, sessionID string) (bool, error)
	FirstWaitingRunIDForSession(ctx context.Context, sessionID string) (string, error)
	GetWaitForRun(ctx context.Context, runID string) (*state.Wait, error)
	ListSessionEventsOfType(ctx context.Context, sessionID, eventType string, limit int) ([]state.SessionEvent, error)
}

// PendingApprovalActions is the slice of the action service the gate reads.
// The wait row names the action; the action carries its kind and, for a
// user_interaction, the form the surface has to render.
type PendingApprovalActions interface {
	Get(ctx context.Context, actionID string) (*state.Action, error)
}

// PendingApprovalGate answers "is this session already parked on an approval,
// and if so which one" from the persisted run state.
//
// It exists so that both surfaces answer that question the same way. The TUI
// had the only implementation; the gateway needed the same answer to stop
// accepting a channel message while a gate was open, and reimplementing it
// there would have produced a second set of rules for the same question. The
// plan-review facts a parked exit-plan approval carries — the plan file's
// path, the models a review may be handed to, the reviews already collected —
// are injected through PlanScope and ReviewModels, so they come from the same
// shared derivation whatever surface is asking.
//
// Zero value is unusable: Runs is required. A nil gate reports nothing
// pending, which is what a surface with no run store should see.
type PendingApprovalGate struct {
	Runs      PendingApprovalRuns
	Actions   PendingApprovalActions
	Evaluator ApprovalEvaluator
	// RunIDHint lets a surface that already knows the parked run name it
	// instead of searching, which is how the TUI uses the approval it is
	// holding in memory. Nil, or returning "", falls back to the store.
	RunIDHint func() string
	// PlanScope resolves the state root and project key the session's plan
	// files live under. It stays a two-value seam because the key still names
	// the session's project-scoped state elsewhere; the plan directory itself
	// comes from ProjectRoot. Nil leaves PlanFilePath unset, which is what a
	// surface without a plan scope wants.
	PlanScope func(ctx context.Context, sessionID string) (stateRoot, projectKey string)
	// ReviewModels lists the models a pending exit-plan approval may be handed
	// to, marked current against the conversation the gate names. Nil, or
	// returning nothing, leaves the request without the review row — a surface
	// with no configured model to ask has no choice to offer.
	ReviewModels func(sessionID string) []PlanReviewModelOption
	// ProjectRoot resolves the root of the project the session works in. The
	// gate uses it to locate the project's plans/ directory (the plans this
	// conversation owns live there). Nil, or returning an empty string, falls
	// back to the state-area plans/ directory. Whether a hand-off runs in a
	// worktree or in place is settled when the approved exit replays, not here.
	ProjectRoot func(ctx context.Context, sessionID string) string
}

// Waiting reports whether the session is parked on a tool approval.
func (g *PendingApprovalGate) Waiting(ctx context.Context, sessionID string) bool {
	if g == nil || g.Runs == nil {
		return false
	}
	waiting, err := g.Runs.SessionHasRunWaitingOnToolApproval(ctx, strings.TrimSpace(sessionID))
	return err == nil && waiting
}

// Pending returns the approval the session is parked on, or nil when it is not
// parked on one. It satisfies ApprovalGate, so Submit refuses to start a new
// turn against a session that still has an open gate.
func (g *PendingApprovalGate) Pending(ctx context.Context, sessionID string) (*ToolApprovalRequest, error) {
	if g == nil || g.Runs == nil {
		return nil, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	runID := ""
	if g.RunIDHint != nil {
		runID = strings.TrimSpace(g.RunIDHint())
	}
	if runID == "" {
		var err error
		runID, err = g.Runs.FirstWaitingRunIDForSession(ctx, sessionID)
		if err != nil {
			return nil, err
		}
	}
	if runID == "" {
		return nil, nil
	}
	return g.PendingForRun(ctx, sessionID, runID)
}

// PendingForRun builds the approval request of one named run's wait. It is
// Pending for a caller that already knows which run is parked — an in-place
// gate names its run directly, where Pending would have to search for it.
func (g *PendingApprovalGate) PendingForRun(ctx context.Context, sessionID, runID string) (*ToolApprovalRequest, error) {
	if g == nil || g.Runs == nil {
		return nil, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return nil, nil
	}
	wait, err := g.Runs.GetWaitForRun(ctx, runID)
	if err != nil || wait == nil {
		return nil, nil
	}
	actionID := strings.TrimSpace(wait.ActionID)
	if actionID == "" {
		return nil, nil
	}
	toolName := strings.TrimSpace(wait.ToolName)
	actionKind := toolName
	askFormJSON := ""
	if g.Actions != nil {
		if act, aerr := g.Actions.Get(ctx, actionID); aerr == nil && act != nil {
			if kind := strings.TrimSpace(act.Kind); kind != "" {
				actionKind = kind
			}
			if strings.TrimSpace(act.Kind) == "user_interaction" {
				askFormJSON = act.PayloadJSON
			}
		}
	}
	description, reason := shellApprovalNarrative(toolName, wait.ToolInputJSON)
	req, _, _ := BuildToolApprovalRequest(ApprovalSource{
		SessionID:    sessionID,
		ActionID:     actionID,
		RunID:        runID,
		ToolName:     toolName,
		ActionKind:   actionKind,
		ToolInput:    wait.ToolInputJSON,
		AgentID:      wait.AgentID,
		SubagentType: wait.SubagentType,
	}, g.Evaluator)
	// What only the wait row knows, on top of the shared base.
	req.Description = description
	req.Reason = reason
	req.SandboxProfile = strings.TrimSpace(wait.SandboxProfile)
	req.RequestedProfile = strings.TrimSpace(wait.RequestedProfile)
	req.ProfileElevation = wait.ProfileElevation
	req.AskFormJSON = askFormJSON
	req.RequestedPermissions = RequestPermissionsFromJSON(ctx, actionKind, wait.ToolInputJSON)
	// The card the user is looking at is the parked call, so the gate carries
	// its identity: a surface that records or re-anchors this approval needs
	// the tool step, and the wait row's snapshot is the only durable source
	// for it after a restart.
	req.ToolStepID = PendingApprovalToolStepID(wait.SessionSnapshot, toolName)
	// What a parked plan gate is asking about is shared fact, not surface
	// state: the plan file under the session's own scope, and — for the
	// exit-plan decision — the models a review may be handed to and the
	// reviews the conversation already collected. Every surface renders them
	// from this same request.
	if strings.EqualFold(toolName, "enter_plan_mode") || strings.EqualFold(toolName, "exit_plan_mode") {
		if g.PlanScope != nil {
			if stateRoot, _ := g.PlanScope(ctx, sessionID); strings.TrimSpace(stateRoot) != "" {
				// The approval names the file THIS conversation's episode
				// produced - the single plan, or the set's index - never the
				// newest file in the shared directory.
				projectRoot := ""
				if g.ProjectRoot != nil {
					projectRoot = g.ProjectRoot(ctx, sessionID)
				}
				planSet := state.PlanSetForSession(projectRoot, stateRoot, sessionID)
				req.PlanFilePath = planSet.EntryPath()
				req.PlanText = planSet.Document()
			}
		}
	}
	if strings.EqualFold(toolName, "exit_plan_mode") {
		if g.ReviewModels != nil {
			req.PlanReviewModels = g.ReviewModels(sessionID)
		}
		results, err := PlanReviewsForAction(ctx, g.Runs, sessionID, actionID)
		if err == nil {
			req.PlanReviews = planReviewNotesFrom(results)
		}
		// A review this approval did not collect — because its own action was
		// closed by the delivery — is still what the planner just revised
		// against, so its conclusion line is shown in the panel's place.
		if len(req.PlanReviews) == 0 {
			if verdict, ok := LatestPlanReviewVerdict(ctx, g.Runs, sessionID); ok {
				req.LatestReviewVerdict = &verdict
			}
		}
		// The review the user may ask to continue: the conversation's newest
		// one, offered only when its model is still configured (a deleted row
		// cannot be re-picked) and its subagent is still addressable.
		if again, model, ok := LastPlanReview(ctx, g.Runs, sessionID); ok {
			for i := range req.PlanReviewModels {
				if req.PlanReviewModels[i].MatchesSelection(model.ID, model.Provider, model.Model) {
					req.PreviousPlanReview = &PreviousPlanReview{PlanReviewAgain: again, Model: req.PlanReviewModels[i]}
					break
				}
			}
		}
		// A hand-off needs somewhere to hand to: a model that is not the
		// conversation's own. Where the project lives no longer decides it
		// (plan 439) — a project outside any repository hands off in place.
		req.HandOffAvailable = hasNonCurrentModel(req.PlanReviewModels)
	}
	return &req, nil
}

// hasNonCurrentModel reports whether any offered model is not the
// conversation's current one: a hand-off needs somewhere to hand to.
func hasNonCurrentModel(models []PlanReviewModelOption) bool {
	for _, model := range models {
		if !model.Current {
			return true
		}
	}
	return false
}

// PendingApprovalToolCall finds the original LLM call parked at an approval
// gate. request_permissions can be a nested action raised by a file tool, so when
// no call has that name it falls back to the first unresolved call in the most
// recent assistant tool batch.
//
// It lives here rather than on a surface because every surface holding a gate
// has to name the same call: the TUI to keep its card identity across a
// restart, the gateway to locate the call a submitted approval belongs to.
func PendingApprovalToolCall(snapshot []llm.Message, toolName, preferredID string) (llm.ToolCall, bool) {
	preferredID = strings.TrimSpace(preferredID)
	if preferredID != "" {
		for i := len(snapshot) - 1; i >= 0; i-- {
			for j := len(snapshot[i].ToolCalls) - 1; j >= 0; j-- {
				call := snapshot[i].ToolCalls[j]
				if strings.TrimSpace(call.ID) == preferredID {
					return call, true
				}
			}
		}
	}

	toolName = strings.TrimSpace(toolName)
	for i := len(snapshot) - 1; i >= 0; i-- {
		for j := len(snapshot[i].ToolCalls) - 1; j >= 0; j-- {
			call := snapshot[i].ToolCalls[j]
			if toolName == "" || strings.EqualFold(strings.TrimSpace(call.Function.Name), toolName) {
				if strings.TrimSpace(call.ID) != "" {
					return call, true
				}
			}
		}
	}
	if !strings.EqualFold(toolName, "request_permissions") {
		return llm.ToolCall{}, false
	}

	completed := make(map[string]struct{})
	for i := len(snapshot) - 1; i >= 0; i-- {
		msg := snapshot[i]
		if strings.EqualFold(strings.TrimSpace(msg.Role), llm.RoleTool) {
			if id := strings.TrimSpace(msg.ToolCallID); id != "" {
				completed[id] = struct{}{}
			}
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(msg.Role), llm.RoleAssistant) || len(msg.ToolCalls) == 0 {
			continue
		}
		for _, call := range msg.ToolCalls {
			id := strings.TrimSpace(call.ID)
			if id == "" {
				continue
			}
			if _, ok := completed[id]; !ok {
				return call, true
			}
		}
	}
	return llm.ToolCall{}, false
}

// FirstPendingApprovalToolCall returns the first call of the snapshot's
// parked assistant message that still has no tool result behind it — the call
// the engine's refusal lands on (the same judgment an approval's replay makes
// when it spends the answer on the first pending call alone), so a surface
// drawing the refusal's card names the same call the persisted result row
// answers. A batch of same-tool calls otherwise resolves to its last member,
// which is a different call than the one the refusal settled.
func FirstPendingApprovalToolCall(snapshot []llm.Message) (llm.ToolCall, bool) {
	pendingIdx := -1
	for i := len(snapshot) - 1; i >= 0; i-- {
		if snapshot[i].Role == llm.RoleAssistant && len(snapshot[i].ToolCalls) > 0 {
			pendingIdx = i
			break
		}
	}
	if pendingIdx < 0 {
		return llm.ToolCall{}, false
	}
	answered := make(map[string]struct{})
	for _, msg := range snapshot[pendingIdx+1:] {
		if msg.Role != llm.RoleTool {
			continue
		}
		if id := strings.TrimSpace(msg.ToolCallID); id != "" {
			answered[id] = struct{}{}
		}
	}
	for _, call := range snapshot[pendingIdx].ToolCalls {
		if id := strings.TrimSpace(call.ID); id != "" {
			if _, ok := answered[id]; !ok {
				return call, true
			}
		}
	}
	return llm.ToolCall{}, false
}

// PendingApprovalToolStepID finds the pending tool call in a saved LLM state.
// The snapshot is persisted with a run wait, so this also restores the UI card
// identity after a process restart.
func PendingApprovalToolStepID(snapshot []llm.Message, toolName string) string {
	call, ok := PendingApprovalToolCall(snapshot, toolName, "")
	if !ok {
		return ""
	}
	return strings.TrimSpace(call.ID)
}

// ApprovalToolStepID names the tool call a gate is holding: the call that
// raised it when the gate says so, otherwise the pending call of the gated
// tool in the snapshot the gate carried. Every surface that records a gate
// names its call through this, so the record anchors to the same call
// whichever surface wrote it. Empty when nothing names the call.
func ApprovalToolStepID(rae *tool.RequiresActionError) string {
	if rae == nil {
		return ""
	}
	if id := strings.TrimSpace(rae.OriginatingToolCallID); id != "" {
		return id
	}
	return PendingApprovalToolStepID(rae.SessionSnapshot, rae.ToolName)
}

// shellApprovalNarrative pulls the human-facing description and justification
// out of a shell tool's input. Only the shell tools carry them, and a blocked
// command explains itself through the sandbox or network denial when the model
// supplied no justification of its own.
func shellApprovalNarrative(toolName, toolInputJSON string) (description, reason string) {
	if !strings.EqualFold(toolName, "Bash") && !strings.EqualFold(toolName, "shell") {
		return "", ""
	}
	var input struct {
		Description         string `json:"description"`
		Justification       string `json:"justification"`
		SandboxDenialReason string `json:"sandbox_denial_reason"`
	}
	if err := json.Unmarshal([]byte(toolInputJSON), &input); err != nil {
		return "", ""
	}
	description = strings.TrimSpace(input.Description)
	reason = strings.TrimSpace(input.Justification)
	if reason == "" {
		if denial := strings.TrimSpace(input.SandboxDenialReason); denial != "" {
			reason = "The command was blocked by the sandbox: " + denial
		}
	}
	return description, reason
}

// BindApprovalContinuationFence binds a resume state to the wait row that
// outlives this process, so the fence brackets exactly one thing: the window in
// which the approved tool call is actually running.
//
// That window is the whole question the fence exists to answer. A continuation
// short of it can be replayed by whoever picks it up next; one past it must
// never be replayed automatically, because the tool may already have changed
// the world outside this process. Anchoring it to the replay is what keeps the
// answer honest — crossing it before the turn is submitted marked a run that
// died in its pre-hooks as a tool that had run, and holding it until the turn
// ended marked every later exit the same way, which is how quitting the TUI
// mid-turn greeted the next session with a tool whose outcome nobody knew.
//
// Binding also starts renewing the lease this process already holds on the
// continuation, and keeps renewing it until the fence closes. Everything
// between the decision and the replay — prompt assembly, pre-hooks, a possible
// compaction — and the tool call itself can each outlast a single lease, and
// every forebrain on this machine shares one state database: without the renewal
// a second instance reads a live continuation as an abandoned one, and either
// replays a tool this process is about to run or declares the running one's
// outcome unknown.
//
// The renewal stops on its own when the row is gone or has moved to another
// owner, so a resume that never reaches its replay leaves nothing running past
// the run that owns it.
func BindApprovalContinuationFence(resume *tool.ToolApprovalResumeState, runs *state.RunStore, runID, actionID, owner string) {
	runID, actionID, owner = strings.TrimSpace(runID), strings.TrimSpace(actionID), strings.TrimSpace(owner)
	if resume == nil || runs == nil || runID == "" || actionID == "" || owner == "" {
		return
	}
	released := make(chan struct{})
	go holdWaitResumeLease(runs, runID, actionID, owner, released)
	resume.BeginContinuation = func(context.Context) error {
		return runs.BeginWaitResumeExecution(context.Background(), runID, actionID, owner)
	}
	resume.EndContinuation = func(context.Context) {
		close(released)
		_ = runs.ClearWait(context.Background(), runID)
	}
}

// holdWaitResumeLease renews the continuation lease until the fence closes. A
// renewal that fails means the row this process was holding is gone or has
// moved on to another owner, which is the same signal as a release.
func holdWaitResumeLease(runs *state.RunStore, runID, actionID, owner string, released <-chan struct{}) {
	ticker := time.NewTicker(state.WaitResumeLease / 3)
	defer ticker.Stop()
	for {
		select {
		case <-released:
			return
		case <-ticker.C:
			if err := runs.MarkWaitResumeOwner(context.Background(), runID, actionID, owner); err != nil {
				return
			}
		}
	}
}
