// Processes API (plan 520): the processes panel's control plane — what is
// running in this harness process, the stop, and the bounded log.
//
// Scope: the background processes of THIS harness process — the base runner
// and every pooled project runner it built, across conversations, subagents
// included (they ride their conversation's runner). Another harness process or
// another gateway replica is not reached: list, stop and log answer for this
// process only, and the panel states that limit. Authentication stays the
// control plane's own (the /api prefix through ControlPlaneHTTPMiddleware);
// there is no second ACL here.
package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

const (
	// processStopBodyLimit bounds the stop request's wire body: the reason
	// ceiling at the worst JSON escaping ratio — an encoder that spells a
	// 3-byte rune as "\uXXXX" spends 6 bytes, and one that escapes ASCII too
	// spends 6 on a single byte — plus its framing. The reason ceiling itself
	// is still checked below, on the decoded length.
	processStopBodyLimit = 6*processStopReasonLimit + (1 << 16)
	// processStopReasonLimit is the most bytes a stop reason may carry.
	processStopReasonLimit = 4 << 10
	// processLogDefaultTail is the line count the log view returns when the
	// request names none.
	processLogDefaultTail = 200
)

var (
	// errProcessReasonRequired refuses an explicitly empty reason: a caller
	// that names a reason gives one; a caller that has none omits the field
	// and gets the panel's default sentence.
	errProcessReasonRequired = errors.New("reason must not be blank when given")
	// errProcessReasonTooLong refuses a reason past processStopReasonLimit.
	errProcessReasonTooLong = fmt.Errorf("reason is longer than %d bytes", processStopReasonLimit)
	// errProcessBodyTooLarge and errProcessTrailingJSON keep the wire contract
	// the settings and memory endpoints hold: a body past its budget is too
	// large, and nothing follows the one JSON document.
	errProcessBodyTooLarge = errors.New("request body too large")
	errProcessTrailingJSON = errors.New("trailing JSON content")
)

// writeProcessError writes one processes-API refusal in the one shape the API
// uses: a machine code in "error", a reader sentence in "message", and any
// extra fields a specific refusal carries (the 409's process snapshot).
func writeProcessError(w http.ResponseWriter, status int, code, message string, extra map[string]any) {
	body := map[string]any{"error": code, "message": message}
	for key, value := range extra {
		body[key] = value
	}
	writeJSONStatus(w, status, body)
}

// writeProcessStopFailure maps a failed stop onto its status: 404 for an id
// this harness does not hold, 409 for a process that survived the bounded
// settle (the row must stay, marked stopping), 500 for anything else.
func writeProcessStopFailure(w http.ResponseWriter, id int, info tool.ProcessInfo, err error) {
	switch {
	case errors.Is(err, tool.ErrProcessNotFound):
		writeProcessError(w, http.StatusNotFound, "process_not_found",
			fmt.Sprintf("no background process with id %d in this harness", id), nil)
	case errors.Is(err, tool.ErrProcessStillRunning):
		writeProcessError(w, http.StatusConflict, "process_still_running",
			fmt.Sprintf("process %d is still running after the stop", id),
			map[string]any{"process": info})
	default:
		writeProcessError(w, http.StatusInternalServerError, "process_stop_failed", err.Error(), nil)
	}
}

// processAPIEnv is the Environment the processes API reads, or a 503 when the
// gateway has none. The server is never serving without one in production; a
// bare Server in a test is the reason this answers instead of panicking.
func (s *Server) processAPIEnv(w http.ResponseWriter) (*process.Environment, bool) {
	if s == nil || s.Env == nil {
		writeProcessError(w, http.StatusServiceUnavailable, "environment_unavailable",
			"the gateway environment is not available", nil)
		return nil, false
	}
	return s.Env, true
}

// processIDParam reads the route's :id: a positive integer, nothing else.
func processIDParam(r *http.Request) (int, error) {
	raw := pathParam(r, "id")
	id, err := strconv.Atoi(raw)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("process id %q is not a positive integer", raw)
	}
	return id, nil
}

// handleProcessesList answers GET /api/v1/processes: every background process
// running in this harness process right now, ordered by start time and id,
// each with the reason a stop gave it when one did. Exited processes are not
// history this endpoint shows — `process list` still carries that, and the log
// endpoint can still read an exited process's log.
func (s *Server) handleProcessesList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	env, ok := s.processAPIEnv(w)
	if !ok {
		return
	}
	infos := env.ListBackgroundProcesses()
	if infos == nil {
		infos = []tool.ProcessInfo{}
	}
	writeJSON(w, map[string]any{"processes": infos, "count": len(infos)})
}

// handleProcessesStop answers POST /api/v1/processes/:id/stop with an optional
// {"reason": "…"} body. 200 answers the final process snapshot — running:false
// for a process that ended, and the same for one that had already exited
// (stopping is idempotent). 409 carries the still-running snapshot: the caller
// keeps the row and shows it as stopping. The stop is the shared engine helper:
// it kills the process group, suppresses the exit wake and waits bounded.
func (s *Server) handleProcessesStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	env, ok := s.processAPIEnv(w)
	if !ok {
		return
	}
	id, err := processIDParam(r)
	if err != nil {
		writeProcessError(w, http.StatusBadRequest, "invalid_process_id", err.Error(), nil)
		return
	}
	reason, err := readProcessStopReason(w, r)
	if err != nil {
		// A body past its wire budget answers too large, not a malformed
		// body; the rest keep the shape they have always had, with trailing
		// content riding the invalid_body code.
		if errors.Is(err, errProcessBodyTooLarge) {
			writeProcessError(w, http.StatusRequestEntityTooLarge, "body_too_large", err.Error(), nil)
			return
		}
		code := "invalid_body"
		if errors.Is(err, errProcessReasonRequired) || errors.Is(err, errProcessReasonTooLong) {
			code = "invalid_reason"
		}
		writeProcessError(w, http.StatusBadRequest, code, err.Error(), nil)
		return
	}
	if reason == "" {
		reason = process.DefaultStopReason
	}
	info, stopErr := env.KillBackgroundProcess(id, reason)
	if stopErr != nil {
		writeProcessStopFailure(w, id, info, stopErr)
		return
	}
	writeJSON(w, info)
}

// readProcessStopReason decodes the stop body. An empty body — or an object
// without "reason" — answers "", which the caller turns into the panel's
// default sentence. A reason that is present must be non-blank after trimming
// and at most processStopReasonLimit bytes.
func readProcessStopReason(w http.ResponseWriter, r *http.Request) (string, error) {
	var body struct {
		Reason *string `json:"reason"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, processStopBodyLimit))
	var tooLarge *http.MaxBytesError
	if err := dec.Decode(&body); err != nil {
		if errors.Is(err, io.EOF) {
			return "", nil
		}
		if errors.As(err, &tooLarge) {
			return "", errProcessBodyTooLarge
		}
		return "", fmt.Errorf("request body is not a JSON object: %v", err)
	}
	// One JSON document and nothing after it, the rule the settings endpoint
	// keeps: trailing content is refused instead of silently dropped.
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		if errors.As(err, &tooLarge) {
			return "", errProcessBodyTooLarge
		}
		return "", errProcessTrailingJSON
	}
	if body.Reason == nil {
		return "", nil
	}
	reason := strings.TrimSpace(*body.Reason)
	if reason == "" {
		return "", errProcessReasonRequired
	}
	if len(reason) > processStopReasonLimit {
		return "", errProcessReasonTooLong
	}
	return reason, nil
}

// handleProcessesLog answers GET /api/v1/processes/:id/log?tail=N with the
// bounded log tail of one process — running or already exited. tail defaults
// to 200 and must be an integer in 1..tool.ProcessLogMaxTailLines; the body is
// bounded by both that line count and tool.ProcessLogTailBytes.
func (s *Server) handleProcessesLog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	env, ok := s.processAPIEnv(w)
	if !ok {
		return
	}
	id, err := processIDParam(r)
	if err != nil {
		writeProcessError(w, http.StatusBadRequest, "invalid_process_id", err.Error(), nil)
		return
	}
	tail := processLogDefaultTail
	if raw := strings.TrimSpace(r.URL.Query().Get("tail")); raw != "" {
		n, convErr := strconv.Atoi(raw)
		if convErr != nil || n < 1 || n > tool.ProcessLogMaxTailLines {
			writeProcessError(w, http.StatusBadRequest, "invalid_tail",
				fmt.Sprintf("tail must be an integer between 1 and %d", tool.ProcessLogMaxTailLines), nil)
			return
		}
		tail = n
	}
	view, logErr := env.BackgroundProcessLog(id, tail)
	if logErr != nil {
		if errors.Is(logErr, tool.ErrProcessNotFound) {
			writeProcessError(w, http.StatusNotFound, "process_not_found",
				fmt.Sprintf("no background process with id %d in this harness", id), nil)
			return
		}
		writeProcessError(w, http.StatusInternalServerError, "process_log_failed", logErr.Error(), nil)
		return
	}
	writeJSON(w, view)
}
