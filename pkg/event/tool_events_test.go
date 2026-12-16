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
// card-facts contract: display_facts is raw JSON on every boundary's payload
// when the engine built facts, and absent from the bytes when it did not.
func TestToolCallPayloadsCarryOptionalDisplayFacts(t *testing.T) {
	facts := json.RawMessage(`{"v":1,"tool":"shell","status":"completed"}`)
	withFacts, err := json.Marshal(ToolCallCompletedPayload{
		Kind: RunEventToolCompleted, StepID: "s1", ToolName: "shell",
		DisplayFacts: facts,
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
		Kind: RunEventToolCompleted, StepID: "s1", ToolName: "shell",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(withoutFacts), "display_facts") {
		t.Fatalf("payload without facts must not carry the key: %s", withoutFacts)
	}
	var bare ToolCallCompletedPayload
	if err := json.Unmarshal(withoutFacts, &bare); err != nil {
		t.Fatal(err)
	}
	if len(bare.DisplayFacts) != 0 {
		t.Fatalf("a payload without facts must decode with none, got %s", bare.DisplayFacts)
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
