// Side questions API (/btw, plan 540): ask one beside a conversation, read the
// ones it kept, and clear them. The web page and the VS Code panel both call
// these — a side question is asked while the conversation's turn may still be
// running, when the chat socket's inbox is busy for the whole run, so it rides
// REST.
//
// Authentication is the control plane's own (the /api prefix through
// ControlPlaneHTTPMiddleware); there is no second ACL here.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

const (
	// sideQuestionBodyLimit bounds the ask request's wire body: the content
	// ceiling at the worst JSON escaping ratio — an encoder that spells a
	// 3-byte rune as "\uXXXX" spends 6 bytes, and one that escapes ASCII too
	// spends 6 on a single byte — plus its framing. The content ceiling itself
	// is still checked below, on the decoded length, with the answer it has
	// always given.
	sideQuestionBodyLimit = 6*sideQuestionMaxBytes + (1 << 16)
	// sideQuestionMaxBytes is the most a question may carry.
	sideQuestionMaxBytes = 16 << 10
)

var (
	// errSideQuestionRequired refuses a missing or blank question.
	errSideQuestionRequired = errors.New("question must not be blank")
	// errSideQuestionBodyTooLarge and errSideQuestionTrailingJSON keep the
	// wire contract the settings and memory-file endpoints hold: a body past
	// its budget is too large, and nothing follows the one JSON document.
	errSideQuestionBodyTooLarge = errors.New("request body too large")
	errSideQuestionTrailingJSON = errors.New("trailing JSON content")
)

// sideQuestionAPIReady answers the route's conversation id and the engine, or
// writes the refusal. The engine is nil only in a test that built none.
func (s *Server) sideQuestionAPIReady(w http.ResponseWriter, r *http.Request) (string, bool) {
	if s == nil || s.Core == nil {
		writeJSONStatus(w, http.StatusServiceUnavailable, map[string]any{
			"error": "engine_unavailable", "message": "the turn engine is not available",
		})
		return "", false
	}
	sid := pathParam(r, "id")
	if sid == "" {
		http.NotFound(w, r)
		return "", false
	}
	return sid, true
}

// handleSideQuestionAsk answers POST /api/chat/sessions/:id/side-questions with
// {"question": "…"}. It returns when the question is answered, fails or is
// withdrawn — a client abandons it by cancelling the request — with the
// outcome the engine settled on: status answered, synthetic, failed, cancelled
// or busy, and the text to show for it. A batch conversation's viewer is
// refused by the route (batchReadOnly).
func (s *Server) handleSideQuestionAsk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, ok := s.sideQuestionAPIReady(w, r)
	if !ok {
		return
	}
	question, err := readSideQuestion(w, r)
	if err != nil {
		status := http.StatusBadRequest
		code := "invalid_body"
		switch {
		case errors.Is(err, errSideQuestionBodyTooLarge):
			status, code = http.StatusRequestEntityTooLarge, "body_too_large"
		case errors.Is(err, errSideQuestionRequired):
			code = "invalid_question"
		}
		writeJSONStatus(w, status, map[string]any{"error": code, "message": err.Error()})
		return
	}
	writeJSON(w, s.Core.AskSideQuestion(r.Context(), sid, question))
}

// readSideQuestion decodes the ask body. question must be present, non-blank
// after trimming, and at most sideQuestionMaxBytes long.
func readSideQuestion(w http.ResponseWriter, r *http.Request) (string, error) {
	var body struct {
		Question *string `json:"question"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, sideQuestionBodyLimit))
	var tooLarge *http.MaxBytesError
	if err := dec.Decode(&body); err != nil {
		if errors.Is(err, io.EOF) {
			return "", errSideQuestionRequired
		}
		if errors.As(err, &tooLarge) {
			return "", errSideQuestionBodyTooLarge
		}
		return "", fmt.Errorf("request body is not a JSON object: %v", err)
	}
	// One JSON document and nothing after it, the rule the settings endpoint
	// keeps: trailing content is refused instead of silently dropped.
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		if errors.As(err, &tooLarge) {
			return "", errSideQuestionBodyTooLarge
		}
		return "", errSideQuestionTrailingJSON
	}
	if body.Question == nil {
		return "", errSideQuestionRequired
	}
	question := strings.TrimSpace(*body.Question)
	if question == "" {
		return "", errSideQuestionRequired
	}
	if len(question) > sideQuestionMaxBytes {
		return "", fmt.Errorf("question is longer than %d bytes", sideQuestionMaxBytes)
	}
	return question, nil
}

// handleSideQuestionsList answers GET /api/chat/sessions/:id/side-questions
// with the conversation's kept exchanges — oldest first — and the question
// still being answered, if any: what a page that opens, or reopens, starts
// its panel from. exchanges is always a list.
func (s *Server) handleSideQuestionsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, ok := s.sideQuestionAPIReady(w, r)
	if !ok {
		return
	}
	snap := s.Core.SideQuestions(sid)
	if snap.Exchanges == nil {
		snap.Exchanges = []turn.SideExchange{}
	}
	writeJSON(w, snap)
}

// handleSideQuestionsClear answers DELETE /api/chat/sessions/:id/side-questions:
// the conversation's kept exchanges are dropped. A question still being
// answered is not touched; only what was kept is dropped.
func (s *Server) handleSideQuestionsClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, ok := s.sideQuestionAPIReady(w, r)
	if !ok {
		return
	}
	s.Core.ClearSideQuestions(sid)
	writeJSON(w, map[string]any{"ok": true})
}

// AskSideQuestion is the side-question port the engine's /btw calls on this
// surface (turn.SideQuestionHandler): a /btw line that reached the chat
// socket as a message — a client with no panel of its own — is answered in
// its slash reply.
func (s *Server) AskSideQuestion(ctx context.Context, sessionID, question string) turn.SideQuestionOutcome {
	if s == nil || s.Core == nil {
		return turn.SideQuestionOutcome{Status: turn.SideQuestionFailed, Question: question, Response: turn.SideQuestionNoService}
	}
	return s.Core.AskSideQuestion(ctx, sessionID, question)
}
