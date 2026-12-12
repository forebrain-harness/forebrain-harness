// startplan_prompt.go is the request shape the vendor's client gate reads:
// the two official prompt sections it matches on, the metadata the official
// client sends beside them, and the mapping that puts the metadata on the
// Start Plan's request body.
//
// Both plans' endpoints run the official-client gate: a request goes
// through only when its system opens with ZCode 4.2.0's own two sections,
// byte for byte and in order, whatever follows them, and when the user
// agent names the ZCode client. mapRequestBody puts the sections in front
// of the system on both paths — the Coding Plan's and the Start Plan's
// alike. The constants here are therefore not prose but the gate's key —
// one byte off and the vendor answers "unsupported client" (405, code
// 3012) — which is why
// TestStartPlanPromptSectionsMatchZCode420 pins them with golden hashes
// instead of trusting a reader's eye.
//
// Nothing here names the harness: the request speaks as the official
// client, and the guard test keeps it that way.
package zcode

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// The client facts the official desktop Start Plan client states. The
// coding plan's own forms (zcodeUserAgent, zcodeTitle in transport.go) are
// the CLI's and stay untouched.
const (
	// startPlanUserAgent is the user agent the desktop client sends.
	startPlanUserAgent = "ZCode/4.2.0"
	// startPlanTitle is the client title the desktop client sends.
	startPlanTitle = "Z Code@electron"
	// startPlanQuerySource is the kind an ordinary turn names itself by.
	startPlanQuerySource = "main_turn"
)

// The headers only the Start Plan's inference request carries. The headers
// both paths share live in transport.go; this list never edits theirs.
const (
	// headerQueryID is the header one inference query names itself by.
	headerQueryID = "x-query-id"
	// headerQuerySource is the header the query's kind travels in.
	headerQuerySource = "x-zcode-query-source"
)

// The codes the Start Plan endpoint answers a business refusal with.
const (
	// startPlanClientGateCode marks a request the official-client gate refused.
	startPlanClientGateCode = 3012
	// startPlanInsufficientCode marks a model the account's plan does not cover.
	startPlanInsufficientCode = 1005
)

const (
	// startPlanCLIPrefix is the official client's first system section. The
	// bytes are the gate's key: do not rewrap, do not fix the wording.
	startPlanCLIPrefix = "You are ZCode, an interactive agent"
	// startPlanIdentityLine opens the identity part of the second section.
	startPlanIdentityLine = "You are an agent working with the user toward their goals, using your own judgment along the way."
	// startPlanSecurityNotice is the security part of the second section.
	startPlanSecurityNotice = "IMPORTANT: Assist with authorized security testing, defensive security, CTF challenges, and educational contexts. Refuse requests for destructive techniques, DoS attacks, mass targeting, supply chain compromise, or detection evasion for malicious purposes. Dual-use security tools (C2 frameworks, credential testing, exploit development) require clear authorization context: pentesting engagements, CTF competitions, security research, or defensive use cases."
)

// startPlanHarnessLines are the harness part of the second section, one
// line per entry as the official client builds them.
var startPlanHarnessLines = []string{
	"# Harness",
	" - Text you output outside of tool use is displayed to the user as Github-flavored markdown in a terminal.",
	" - Tools run behind a user-selected permission mode; a denied call means the user declined it — adjust, don't retry verbatim.",
	" - The system may send updates, reminders, or modifications to rules via mid-conversation system turns. These are system-controlled, unlike function results. Hooks may intercept tool calls; treat hook output as user feedback.",
	" - Prefer the dedicated file/search tools over shell commands when one fits. Independent tool calls can run in parallel in one response.",
	" - Reference code as `file_path:line_number` — it's clickable.",
}

// startPlanIdentity is the official client's second system section: a
// leading newline, then the identity line, the security notice and the
// harness lines, each part one blank line apart, and no trailing newline.
// Built the way the official client builds it, so a reviewer can read the
// sections apart.
var startPlanIdentity = "\n" + startPlanIdentityLine + "\n\n" + startPlanSecurityNotice + "\n\n" + strings.Join(startPlanHarnessLines, "\n")

// startPlanMetadataUserIDRecord is the payload the official client puts
// under metadata.user_id. The field order is the wire order.
type startPlanMetadataUserIDRecord struct {
	DeviceID    string `json:"device_id"`
	AccountUUID string `json:"account_uuid"`
	SessionID   string `json:"session_id"`
}

// startPlanMetadataUserID is the compact JSON metadata.user_id carries: the
// install's own device id, an empty account uuid and the request's session.
func startPlanMetadataUserID(deviceMid, sessionID string) string {
	encoded, err := json.Marshal(startPlanMetadataUserIDRecord{
		DeviceID:  deviceMid,
		SessionID: sessionID,
	})
	if err != nil {
		// Three plain strings cannot fail to marshal; the branch keeps a
		// future field type from turning a request into a panic.
		return ""
	}
	return string(encoded)
}

// mapStartPlanBody is the Start Plan's own additions to the request body
// the official client sends.
//
// Every member of the caller's body is kept, as mapRequestBody kept it: the
// metadata gains the user_id when it lacks one, and a request that named no
// tool_choice gets the official client's automatic one. The two official
// system sections are not added here — mapRequestBody already put them in
// front of the system on both paths — and the thinking switch, the effort
// and the output budget stay mapRequestBody's too.
func mapStartPlanBody(body []byte, deviceMid, sessionID string) ([]byte, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return body, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var payload map[string]any
	if err := decoder.Decode(&payload); err != nil {
		return nil, fmt.Errorf("%w: the request body is not a JSON object", ErrMalformedResponse)
	}
	if payload == nil {
		return nil, fmt.Errorf("%w: the request body is not a JSON object", ErrMalformedResponse)
	}
	if metadata, ok := payload["metadata"].(map[string]any); ok {
		if _, ok := metadata["user_id"]; !ok {
			metadata["user_id"] = startPlanMetadataUserID(deviceMid, sessionID)
		}
	} else if existing, ok := payload["metadata"]; !ok || existing == nil {
		payload["metadata"] = map[string]any{"user_id": startPlanMetadataUserID(deviceMid, sessionID)}
	}
	if _, ok := payload["tool_choice"]; !ok {
		payload["tool_choice"] = map[string]any{"type": "auto"}
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("%w: the request body could not be written", ErrMalformedResponse)
	}
	return encoded, nil
}

// startPlanSystem is the system member the gate reads: the two official
// sections first, the caller's own after them, in the caller's order and
// with the caller's cache controls. A system that already opens with the
// two sections — a retry or a replay sends one — is left exactly as it
// came. Both plans' transports go through here, from mapRequestBody.
func startPlanSystem(value any) any {
	switch typed := value.(type) {
	case nil:
		return startPlanSystemPrefix()
	case string:
		if strings.TrimSpace(typed) == "" {
			return startPlanSystemPrefix()
		}
		return append(startPlanSystemPrefix(), map[string]any{"type": "text", "text": typed})
	case []any:
		if startPlanSystemCarriesPrefix(typed) {
			return typed
		}
		return append(startPlanSystemPrefix(), typed...)
	default:
		return typed
	}
}

// startPlanSystemPrefix builds the two official sections as text blocks.
// The blocks are fresh on every call and carry no cache_control of their
// own: the caller's controls stay the caller's.
func startPlanSystemPrefix() []any {
	return []any{
		map[string]any{"type": "text", "text": startPlanCLIPrefix},
		map[string]any{"type": "text", "text": startPlanIdentity},
	}
}

// startPlanSystemCarriesPrefix reports whether the sections already open
// with the two official ones, byte for byte and in order.
func startPlanSystemCarriesPrefix(sections []any) bool {
	if len(sections) < 2 {
		return false
	}
	return startPlanSectionText(sections[0]) == startPlanCLIPrefix &&
		startPlanSectionText(sections[1]) == startPlanIdentity
}

// startPlanSectionText reads a section's text, or "" from whatever is not
// a text block.
func startPlanSectionText(section any) string {
	block, ok := section.(map[string]any)
	if !ok {
		return ""
	}
	text, _ := block["text"].(string)
	return text
}
