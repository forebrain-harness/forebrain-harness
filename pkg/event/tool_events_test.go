package event

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestClassifyToolError(t *testing.T) {
	tests := []struct {
		name string
		msg  string
		want string
	}{
		{name: "empty", msg: "", want: ToolErrorNone},
		{name: "permission", msg: "tool request previously denied", want: ToolErrorPermissionDenied},
		{name: "policy", msg: "classifier blocked: risky command", want: ToolErrorPolicyBlocked},
		{name: "auth", msg: "mcp server returned insufficient_scope", want: ToolErrorMCPAuth},
		{name: "session", msg: `{"error":{"code": -32001}} session expired`, want: ToolErrorMCPSessionExpired},
		{name: "validation", msg: "invalid tool arguments: json unmarshal failed", want: ToolErrorValidation},
		{name: "execution", msg: "open file: no such file", want: ToolErrorExecution},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ClassifyToolError(tt.msg); got != tt.want {
				t.Fatalf("ClassifyToolError(%q)=%q want %q", tt.msg, got, tt.want)
			}
		})
	}
}

// TestToolCallPayloadsCarryOptionalDisplayFacts pins the wire half of the
// card-facts double write: display_facts is raw JSON on every boundary's
// payload when the engine built facts, absent from the bytes when it did not,
// and a payload stored before facts existed still decodes — with no facts, the
// same way every legacy reader has always read it.
func TestToolCallPayloadsCarryOptionalDisplayFacts(t *testing.T) {
	facts := json.RawMessage(`{"v":1,"tool":"shell","status":"completed"}`)
	withFacts, err := json.Marshal(ToolCallCompletedPayload{
		Kind: RunEventToolCompleted, StepID: "s1", ToolName: "shell",
		Summary: "ran make", DisplayFacts: facts,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(withFacts), `"display_facts"`) {
		t.Fatalf("completed payload lost display_facts: %s", withFacts)
	}
	var decoded ToolCallCompletedPayload
	if err := json.Unmarshal(withFacts, &decoded); err != nil {
		t.Fatal(err)
	}
	if string(decoded.DisplayFacts) != string(facts) {
		t.Fatalf("display_facts = %s, want the engine's own bytes %s", decoded.DisplayFacts, facts)
	}

	withoutFacts, err := json.Marshal(ToolCallCompletedPayload{
		Kind: RunEventToolCompleted, StepID: "s1", ToolName: "shell", Summary: "ran make",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(withoutFacts), "display_facts") {
		t.Fatalf("payload without facts must not carry the key: %s", withoutFacts)
	}
	var legacy ToolCallCompletedPayload
	if err := json.Unmarshal(withoutFacts, &legacy); err != nil {
		t.Fatal(err)
	}
	if len(legacy.DisplayFacts) != 0 {
		t.Fatalf("legacy payload must decode with no facts, got %s", legacy.DisplayFacts)
	}

	for _, payload := range []any{
		ToolCallStartedPayload{Kind: RunEventToolStarted, ToolName: "shell", DisplayFacts: facts},
		ToolCallOutputDeltaPayload{StepID: "s1", ToolName: "shell", Text: "chunk", DisplayFacts: facts},
	} {
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), `"display_facts"`) {
			t.Fatalf("%T must carry display_facts when set: %s", payload, b)
		}
	}
}
