package event

import (
	"encoding/json"
	"testing"
	"time"
)

func TestSessionRateEventDurableAndSnakeCasePayload(t *testing.T) {
	if RunEventSessionRate != "session_rate_updated" {
		t.Fatalf("RunEventSessionRate = %q, want session_rate_updated", RunEventSessionRate)
	}
	if IsPushOnlyStreamEvent(RunEventSessionRate) {
		t.Fatal("session_rate_updated must be durable, not push-only")
	}
	want := SessionRatePayload{CompletionTokens: 120, LLMMs: 3_000, OutputTokensPerSecond: 40}
	evt := NewRunEvent("evt-rate", "run-1", "s1", RunEventSessionRate, want, time.Now())
	var fields map[string]any
	if err := json.Unmarshal(evt.Payload, &fields); err != nil {
		t.Fatalf("unmarshal payload map: %v", err)
	}
	if len(fields) != 3 {
		t.Fatalf("payload keys = %v, want only the three snake_case keys", fields)
	}
	if fields["completion_tokens"] != float64(120) || fields["llm_ms"] != float64(3000) || fields["output_tokens_per_second"] != float64(40) {
		t.Fatalf("payload fields = %v, want snake_case rate fields", fields)
	}
	var got SessionRatePayload
	if err := json.Unmarshal(evt.Payload, &got); err != nil {
		t.Fatalf("unmarshal SessionRatePayload: %v", err)
	}
	if got != want {
		t.Fatalf("round-trip payload = %+v, want %+v", got, want)
	}
}

func TestSubagentRateEventDurableAndSnakeCasePayload(t *testing.T) {
	if RunEventSubagentRate != "subagent_rate_updated" {
		t.Fatalf("RunEventSubagentRate = %q, want subagent_rate_updated", RunEventSubagentRate)
	}
	if IsPushOnlyStreamEvent(RunEventSubagentRate) {
		t.Fatal("subagent_rate_updated must be durable, not push-only")
	}
	want := SubagentRatePayload{AgentID: "subagent-x", CompletionTokens: 120, LLMMs: 3_000, OutputTokensPerSecond: 40}
	evt := NewRunEvent("evt-sub-rate", "run-child", "s1", RunEventSubagentRate, want, time.Now())
	var fields map[string]any
	if err := json.Unmarshal(evt.Payload, &fields); err != nil {
		t.Fatalf("unmarshal payload map: %v", err)
	}
	if len(fields) != 4 {
		t.Fatalf("payload keys = %v, want the agent id beside the three snake_case rate keys", fields)
	}
	if fields["agent_id"] != "subagent-x" || fields["completion_tokens"] != float64(120) || fields["llm_ms"] != float64(3000) || fields["output_tokens_per_second"] != float64(40) {
		t.Fatalf("payload fields = %v, want snake_case rate fields", fields)
	}
	var got SubagentRatePayload
	if err := json.Unmarshal(evt.Payload, &got); err != nil {
		t.Fatalf("unmarshal SubagentRatePayload: %v", err)
	}
	if got != want {
		t.Fatalf("round-trip payload = %+v, want %+v", got, want)
	}
}
