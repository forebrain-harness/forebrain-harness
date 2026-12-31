// Package agentws implements the external agent WS 2026.11.6 WS RPC subset that
// chatibs_audit_agent's AgentWSWebsocketService speaks. The Java client is
// the authoritative contract: Java changes zero lines of code.
package agentws

import (
	"encoding/json"
	"fmt"
)

// Protocol and policy values advertised in hello-ok (plan 649 §B).
const (
	ProtocolVersion    = 4
	MaxPayloadBytes    = 26214400 // 25 MiB; enforced with SetReadLimit
	TickIntervalMs     = 30000
	DefaultAgentWSPath = "/ws/agent"
)

// Error codes: the closed set the external agent WS wire contract allows. There is no
// NOT_FOUND and no TOO_LARGE — callers discriminate through details.reason.
const (
	CodeInvalidRequest   = "INVALID_REQUEST"
	CodeForbidden        = "FORBIDDEN"
	CodeUnavailable      = "UNAVAILABLE"
	CodeNotLinked        = "NOT_LINKED"
	CodeNotPaired        = "NOT_PAIRED"
	CodeAgentTimeout     = "AGENT_TIMEOUT"
	CodeApprovalNotFound = "APPROVAL_NOT_FOUND"
)

// details.reason values for the error codes above.
const (
	ReasonNotFound         = "not_found"
	ReasonOutsideWorkspace = "outside_workspace"
	ReasonTooLarge         = "too_large"
	ReasonAlreadyExists    = "already_exists"
	ReasonInvalidContent   = "invalid_content"
)

// MaxUploadBytes is the workspace fs upload/download ceiling (1 GiB; plans/048
// client limit).
const MaxUploadBytes int64 = 1 << 30

// ErrorBody is the error object of a failed res frame.
type ErrorBody struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

func (e *ErrorBody) Error() string {
	if e == nil {
		return ""
	}
	return e.Code + ": " + e.Message
}

// Errf builds a protocol error with optional details (e.g. reason).
func Errf(code, message string, details map[string]any) *ErrorBody {
	return &ErrorBody{Code: code, Message: message, Details: details}
}

// ReasonErr builds a protocol error carrying details.reason.
func ReasonErr(code, reason, message string) *ErrorBody {
	d := map[string]any{}
	if reason != "" {
		d["reason"] = reason
	}
	return &ErrorBody{Code: code, Message: message, Details: d}
}

// Frame is a generic inbound or outbound frame. ID is kept raw so the peer's
// id (string, number, whatever JSON value) is echoed back verbatim.
type Frame struct {
	Type    string          `json:"type"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	OK      *bool           `json:"ok,omitempty"`
	Payload any             `json:"payload,omitempty"`
	Error   *ErrorBody      `json:"error,omitempty"`
	Event   string          `json:"event,omitempty"`
}

// EventFrame builds an event frame.
func EventFrame(event string, payload any) Frame {
	return Frame{Type: "event", Event: event, Payload: payload}
}

// ResponseFrame builds a successful response frame for id.
func ResponseFrame(id json.RawMessage, payload any) Frame {
	ok := true
	return Frame{Type: "res", ID: normalizeID(id), OK: &ok, Payload: payload}
}

// ErrorResponseFrame builds a failed response frame for id.
func ErrorResponseFrame(id json.RawMessage, rpcErr *ErrorBody) Frame {
	ok := false
	if rpcErr == nil {
		rpcErr = Errf(CodeUnavailable, "unknown error", nil)
	}
	return Frame{Type: "res", ID: normalizeID(id), OK: &ok, Error: rpcErr}
}

func normalizeID(id json.RawMessage) json.RawMessage {
	if len(id) == 0 {
		return json.RawMessage("null")
	}
	return id
}

// parseRequest decodes a req frame and validates its type tag.
func parseRequest(raw []byte) (Frame, error) {
	var f Frame
	if err := json.Unmarshal(raw, &f); err != nil {
		return Frame{}, fmt.Errorf("invalid JSON frame: %w", err)
	}
	if f.Type != "req" {
		return f, fmt.Errorf("frame type must be req, got %q", f.Type)
	}
	return f, nil
}

// RawJSONOrNull marshals v, or returns JSON null on marshal failure.
func RawJSONOrNull(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("null")
	}
	return b
}
