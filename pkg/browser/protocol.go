// Protocol v1: the messages browser, the host and the extension exchange, the
// error codes, and the NDJSON framing of the harness↔host link.
package browser

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ProtocolVersion is the protocol this package speaks. The extension and the
// harness refuse a hello or a host frame that names another.
const ProtocolVersion = 1

// HostName is the native-messaging host name Chrome looks up in its
// NativeMessagingHosts manifest (and the registry on Windows).
const HostName = "com.forebrain_harness.browser"

// HostLinkName is the base name of the link Chrome starts as the host
// (forebrain-browser-host, or forebrain-browser-host.exe on Windows): the
// forebrain binary dispatches into host mode on it.
const HostLinkName = "forebrain-browser-host"

// Error is a structured failure carried in a Response, or returned by Call
// when nothing answered. Code is one of the Err* constants below.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if strings.TrimSpace(e.Message) == "" {
		return e.Code
	}
	return e.Code + ": " + e.Message
}

// The protocol's error codes. The extension returns them for the page-side
// failures; the harness and the host use the first three and TIMEOUT.
const (
	// ErrNotConnected: no extension is connected to this harness process.
	ErrNotConnected = "NOT_CONNECTED"
	// ErrExtNotConnected: the extension received the request but its native
	// port broke before it answered.
	ErrExtNotConnected = "EXT_NOT_CONNECTED"
	// ErrExtDisabled: the user turned the extension off.
	ErrExtDisabled = "EXT_DISABLED"
	// ErrProtectedPage: a chrome://, Web Store or other page the extension
	// refuses to touch.
	ErrProtectedPage = "PROTECTED_PAGE"
	// ErrBlockedHost: the host is on the extension's own block list.
	ErrBlockedHost = "BLOCKED_HOST"
	// ErrHostChanged: the page left the host the user approved.
	ErrHostChanged = "HOST_CHANGED"
	// ErrTabNotFound: the tab id names no open tab of this conversation.
	ErrTabNotFound = "TAB_NOT_FOUND"
	// ErrElementNotFound: the ref or selector matched no element.
	ErrElementNotFound = "ELEMENT_NOT_FOUND"
	// ErrStaleRef: the ref came from a snapshot the page has navigated past.
	ErrStaleRef = "STALE_REF"
	// ErrTimeout: no answer inside the request's timeout.
	ErrTimeout = "TIMEOUT"
	// ErrDebugger: chrome.debugger could not attach.
	ErrDebugger = "DEBUGGER_UNAVAILABLE"
	// ErrEvalDisabled: evaluation is switched off on the extension side.
	ErrEvalDisabled = "EVAL_DISABLED"
	// ErrInvalidParams: the request named an unknown action or a missing
	// argument.
	ErrInvalidParams = "INVALID_PARAMS"
	// ErrCaptureFailed: the screenshot pipeline failed.
	ErrCaptureFailed = "CAPTURE_FAILED"
	// ErrNoHistory: the page has no history entry to go back or forward to.
	ErrNoHistory = "NO_HISTORY"
	// ErrJSDialog: a JS confirm/prompt is open and blocks the page.
	ErrJSDialog = "JS_DIALOG"
	// ErrInternal: anything the host or harness could not do itself.
	ErrInternal = "INTERNAL"
)

// ExtensionInfo is an extension hello's own identity.
type ExtensionInfo struct {
	Version string `json:"version"`
	Chrome  string `json:"chrome"`
	Profile string `json:"profile"`
	ID      string `json:"id"`
}

// HarnessInfo is what a harness tells the extension about itself in a
// hello_ack: enough for the extension's status panel to name the process.
type HarnessInfo struct {
	Version string `json:"version"`
	PID     int    `json:"pid"`
	CWD     string `json:"cwd"`
	Surface string `json:"surface"`
}

// HostHello is sent by the host to a harness as soon as it connects.
type HostHello struct {
	Type     string `json:"type"`
	Protocol int    `json:"protocol"`
	Host     string `json:"host"`
	Version  string `json:"version"`
	PID      int    `json:"pid"`
}

// Hello is the extension's announcement, relayed to every harness.
type Hello struct {
	Type      string        `json:"type"`
	Protocol  int           `json:"protocol"`
	Extension ExtensionInfo `json:"extension"`
}

// HelloAck is the harness's answer to a Hello, relayed to the extension.
type HelloAck struct {
	Type     string      `json:"type"`
	Protocol int         `json:"protocol"`
	Harness  HarnessInfo `json:"harness"`
}

// Request is one tool call for the extension. Session, SessionTitle and
// TimeoutMs are envelope fields the extension reads from req.*, never from
// Args; Args holds the camelCase action arguments; Profile picks which
// connected extension answers it and is ignored by the extension itself.
type Request struct {
	Type         string          `json:"type"`
	ID           string          `json:"id"`
	Session      string          `json:"session"`
	SessionTitle string          `json:"sessionTitle,omitempty"`
	Tool         string          `json:"tool"`
	Args         json.RawMessage `json:"args,omitempty"`
	TimeoutMs    int             `json:"timeoutMs,omitempty"`
	Profile      string          `json:"profile,omitempty"`
}

// Response is the extension's answer to one Request.
type Response struct {
	Type   string          `json:"type"`
	ID     string          `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// Ping is the keep-alive both directions answer: {"type":"ping"} and
// {"type":"pong"}.
type Ping struct {
	Type string `json:"type"`
}

// MaxFrameBytes bounds one line on the harness↔host link and one message the
// host reads from Chrome (Chrome's own limit: 64 MiB).
const MaxFrameBytes = 64 << 20

// MaxChromeFrameBytes bounds one message the host writes to Chrome. Chrome's
// documented limit for host→browser messages is 1 MB, mainly to protect Chrome
// from misbehaving native applications; a screenshot travels the other way and
// is bounded by MaxFrameBytes instead.
const MaxChromeFrameBytes = 1 << 20

// ErrTooLarge is a frame past the limit of the link it was about to travel.
var ErrTooLarge = errors.New("browser: frame too large")

// Encode writes v to w as one NDJSON line: the JSON, then '\n'. A frame
// larger than MaxFrameBytes is refused rather than written.
func Encode(w io.Writer, v any) error {
	if w == nil {
		return errors.New("browser: nil writer")
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(data) > MaxFrameBytes {
		return ErrTooLarge
	}
	data = append(data, '\n')
	_, err = w.Write(data)
	return err
}

// Decode reads one NDJSON line from r and returns it as a JSON object: a line
// longer than MaxFrameBytes is refused, and so is anything that is not a JSON
// object. The error is io.EOF when the stream ended cleanly between frames.
func Decode(r *bufio.Reader) (map[string]json.RawMessage, error) {
	if r == nil {
		return nil, errors.New("browser: nil reader")
	}
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(buf)+len(chunk) > MaxFrameBytes+1 {
			return nil, ErrTooLarge
		}
		buf = append(buf, chunk...)
		if err == nil {
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) && len(bytes.TrimSpace(buf)) > 0 {
			break
		}
		return nil, err
	}
	line := bytes.TrimSpace(buf)
	if len(line) == 0 {
		return nil, errors.New("browser: empty frame")
	}
	var msg map[string]json.RawMessage
	if err := json.Unmarshal(line, &msg); err != nil {
		return nil, fmt.Errorf("browser: frame is not a JSON object: %w", err)
	}
	if msg == nil {
		return nil, errors.New("browser: frame is not a JSON object")
	}
	return msg, nil
}

// FrameType reads a decoded frame's "type" field.
func FrameType(msg map[string]json.RawMessage) string {
	raw, ok := msg["type"]
	if !ok {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// FrameInto decodes a frame into one of the protocol's message types.
func FrameInto[T any](msg map[string]json.RawMessage) (T, error) {
	var out T
	data, err := json.Marshal(msg)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return out, err
	}
	return out, nil
}
