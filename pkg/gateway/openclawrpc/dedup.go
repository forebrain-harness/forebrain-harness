package openclawrpc

import (
	"context"
	"errors"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// runDedupWindow is the idempotency replay window from finished_at_ms (DB
// truth, identical on every replica). After it, reusing the same idempotencyKey
// is refused with INVALID_REQUEST + details.reason. Java mints a fresh UUID
// per round so only accidental cross-round key reuse can ever hit this.
const runDedupWindow = 5 * time.Minute

const execApprovalFollowupPrefix = "exec-approval-followup:"

type admitKind int

const (
	// admitExecute: this request inserted the row and must run the turn.
	admitExecute admitKind = iota
	// admitLive: row is running/waiting_action (on this or another replica);
	// do not run it again.
	admitLive
	admitReplayDone
	admitReplayCancelled
	admitReplayFailed
	// admitReject: admission refused; rpcErr carries the closed code.
	admitReject
	// admitSessionBusy: this id has no row yet, but a different live run holds
	// the session. Caller serializes (DB poll) and retries admission.
	admitSessionBusy
)

type runAdmission struct {
	kind   admitKind
	run    *state.Run
	rpcErr *ErrorBody
}

func isRunLiveStatus(st state.RunStatus) bool {
	return st == state.RunStatusRunning || st == state.RunStatusWaitingAction
}

// classifyExistingRun maps an existing run row to its dedup decision (N9
// status enumeration: done/cancelled/failed terminal, running/waiting_action
// live).
func classifyExistingRun(ctx context.Context, rs *state.RunStore, r *state.Run, now time.Time) runAdmission {
	if r == nil {
		return runAdmission{kind: admitSessionBusy}
	}
	if isRunLiveStatus(r.Status) {
		return runAdmission{kind: admitLive, run: r}
	}
	finMs := int64(0)
	if rs != nil {
		if v, err := rs.RunFinishedAtMillis(ctx, r.ID); err == nil {
			finMs = v
		}
	}
	if finMs <= 0 {
		finMs = r.UpdatedAt * 1000
	}
	if finMs > 0 && now.UnixMilli() > finMs+runDedupWindow.Milliseconds() {
		return runAdmission{kind: admitReject, run: r, rpcErr: ReasonErr(CodeInvalidRequest, "idempotency_expired", "idempotency key replay window (5m) has expired")}
	}
	switch r.Status {
	case state.RunStatusDone:
		return runAdmission{kind: admitReplayDone, run: r}
	case state.RunStatusCancelled:
		return runAdmission{kind: admitReplayCancelled, run: r}
	case state.RunStatusFailed:
		return runAdmission{kind: admitReplayFailed, run: r}
	default:
		// Schema CHECK constrains the five known statuses; treat any unknown
		// future value as live rather than replaying or double-running.
		return runAdmission{kind: admitLive, run: r}
	}
}

// admitRunByID is the DB-truth idempotency admission (plan 649 Step 3.2):
//   - existing row: live / replay / expired, never a second execution;
//   - no row: CreateRunWithID with run id = idempotencyKey.
//
// Both ways a concurrent same-key loser can land (PK unique violation handled
// inside CreateRunWithID, or INSERT...WHERE NOT EXISTS affecting 0 rows with a
// busy refusal) re-read GetRun and enter the live/replay branch instead of
// returning an error. Only a busy caused by a *different* run on the session
// returns admitSessionBusy (caller serializes on session liveness).
func admitRunByID(ctx context.Context, rs *state.RunStore, id, sessionID, inputText string, now time.Time) (runAdmission, error) {
	existing, err := rs.GetRun(ctx, id)
	if err == nil && existing != nil {
		return classifyExistingRun(ctx, rs, existing, now), nil
	}
	if err != nil && !errors.Is(err, state.ErrRunNotFound) {
		return runAdmission{}, err
	}

	_, created, cerr := rs.CreateRunWithID(ctx, id, sessionID, inputText)
	if cerr == nil && created {
		r, gerr := rs.GetRun(ctx, id)
		if gerr != nil {
			return runAdmission{}, gerr
		}
		return runAdmission{kind: admitExecute, run: r}, nil
	}
	if cerr == nil || state.SessionBusyCode(cerr) != "" {
		// Race loser: a row for this id now exists (either returned by
		// CreateRunWithID's unique-conflict path or visible after NOT EXISTS).
		r, gerr := rs.GetRun(ctx, id)
		if gerr == nil && r != nil {
			return classifyExistingRun(ctx, rs, r, now), nil
		}
		if cerr == nil {
			// PK conflict row existed at re-read time but vanished (deleted
			// session cascade): report busy rather than double-inserting.
			return runAdmission{kind: admitSessionBusy}, nil
		}
		if gerr != nil && !errors.Is(gerr, state.ErrRunNotFound) {
			return runAdmission{}, gerr
		}
		// A different run is live on this session.
		return runAdmission{kind: admitSessionBusy}, nil
	}
	return runAdmission{}, cerr
}

// terminalFrames builds the (lifecycle terminal, res terminal frame payload
// or error) pair for a terminal run row, keeping the two in the contract's
// order (lifecycle end/error first, same-id res second). text is the answer
// text (from outcome or LastAssistantTextForRun); errText is the failure
// message for failed runs.
func terminalFrames(runID string, status state.RunStatus, text, errText string) (lifecycle map[string]any, resPayload any, resErr *ErrorBody) {
	switch status {
	case state.RunStatusDone:
		lifecycle = map[string]any{"phase": "end", "aborted": false, "stopReason": "stop"}
		resPayload = map[string]any{
			"runId": runID, "status": "ok", "summary": "completed",
			"result": map[string]any{
				"payloads": []any{map[string]any{"text": text, "mediaUrl": nil}},
			},
		}
		return lifecycle, resPayload, nil
	case state.RunStatusCancelled:
		lifecycle = map[string]any{"phase": "end", "status": "cancelled", "aborted": true, "stopReason": "rpc"}
		resPayload = map[string]any{
			"runId": runID, "status": "cancelled", "summary": "cancelled",
			"result": map[string]any{
				"payloads": []any{map[string]any{"text": text, "mediaUrl": nil}},
			},
		}
		return lifecycle, resPayload, nil
	default: // failed
		if errText == "" {
			errText = "run failed"
		}
		lifecycle = map[string]any{"phase": "error", "error": errText}
		return lifecycle, nil, Errf(CodeUnavailable, errText, nil)
	}
}
