package memory

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidateCitationToolArgsAcceptsValidEntries(t *testing.T) {
	args := `{"entries":[
		{"path":"MEMORY.md","line_start":234,"line_end":236,"note":"responsesapi citation extraction code pointer"},
		{"path":"memory_summary.md","line_start":1,"line_end":1,"note":""}
	],"rollout_ids":["550E8400-E29B-41D4-A716-446655440000"]}`
	valid, rolloutIDs, dropped := ValidateCitationToolArgs(json.RawMessage(args))
	if dropped != 0 {
		t.Fatalf("dropped = %d, want 0", dropped)
	}
	if len(valid) != 2 {
		t.Fatalf("valid = %#v, want 2 entries", valid)
	}
	if valid[0].Path != "MEMORY.md" || valid[0].LineStart != 234 || valid[0].LineEnd != 236 || valid[0].Note != "responsesapi citation extraction code pointer" {
		t.Fatalf("entry 0 = %#v", valid[0])
	}
	if valid[1].Note != "" {
		t.Fatalf("entry 1 note = %q, want empty", valid[1].Note)
	}
	if len(rolloutIDs) != 1 || rolloutIDs[0] != "550e8400-e29b-41d4-a716-446655440000" {
		t.Fatalf("rolloutIDs = %#v, want the canonical UUID", rolloutIDs)
	}
}

func TestValidateCitationToolArgsDropsInvalidEntries(t *testing.T) {
	cases := map[string]string{
		"blank path":          `{"entries":[{"path":"  ","line_start":1,"line_end":1,"note":""}]}`,
		"missing path":        `{"entries":[{"line_start":1,"line_end":1,"note":""}]}`,
		"zero line":           `{"entries":[{"path":"MEMORY.md","line_start":0,"line_end":1,"note":""}]}`,
		"end before start":    `{"entries":[{"path":"MEMORY.md","line_start":10,"line_end":9,"note":""}]}`,
		"note over cap":       `{"entries":[{"path":"MEMORY.md","line_start":1,"line_end":1,"note":"` + strings.Repeat("x", MaxMemoryCitationNoteBytes+1) + `"}]}`,
		"non-integer line":    `{"entries":[{"path":"MEMORY.md","line_start":"1","line_end":2,"note":""}]}`,
		"unknown entry field": `{"entries":[{"path":"MEMORY.md","line_start":1,"line_end":2,"note":"","why":"guess"}]}`,
	}
	for name, args := range cases {
		valid, _, dropped := ValidateCitationToolArgs(json.RawMessage(args))
		if len(valid) != 0 || dropped != 1 {
			t.Fatalf("%s: valid=%#v dropped=%d, want 0 valid and 1 dropped", name, valid, dropped)
		}
	}
}

func TestValidateCitationToolArgsCountsDroppedAmongValid(t *testing.T) {
	args := `{"entries":[
		{"path":"MEMORY.md","line_start":1,"line_end":2,"note":"kept"},
		{"path":"","line_start":1,"line_end":1,"note":"refused"}
	]}`
	valid, _, dropped := ValidateCitationToolArgs(json.RawMessage(args))
	if len(valid) != 1 || valid[0].Note != "kept" || dropped != 1 {
		t.Fatalf("valid=%#v dropped=%d, want the good entry kept and one dropped", valid, dropped)
	}
}

func TestValidateCitationToolArgsRejectsUnknownTopLevelField(t *testing.T) {
	args := `{"entries":[{"path":"MEMORY.md","line_start":1,"line_end":1,"note":""}],"thread_ids":["x"]}`
	valid, rolloutIDs, dropped := ValidateCitationToolArgs(json.RawMessage(args))
	if len(valid) != 0 || len(rolloutIDs) != 0 || dropped != 1 {
		t.Fatalf("valid=%#v rolloutIDs=%#v dropped=%d, want nothing valid and one dropped", valid, rolloutIDs, dropped)
	}
}

func TestValidateCitationToolArgsCanonicalizesAndDeduplicatesRolloutIDs(t *testing.T) {
	args := `{"entries":[],"rollout_ids":["not-a-uuid","550e8400-e29b-41d4-a716-446655440000","550E8400-E29B-41D4-A716-446655440000"]}`
	valid, rolloutIDs, dropped := ValidateCitationToolArgs(json.RawMessage(args))
	if len(valid) != 0 || dropped != 0 {
		t.Fatalf("valid=%#v dropped=%d, want no entries and none dropped", valid, dropped)
	}
	if len(rolloutIDs) != 1 || rolloutIDs[0] != "550e8400-e29b-41d4-a716-446655440000" {
		t.Fatalf("rolloutIDs = %#v, want one canonical id", rolloutIDs)
	}
}

func TestValidateCitationToolArgsEmptyArguments(t *testing.T) {
	for _, args := range []string{"", `{}`, `{"entries":[]}`} {
		valid, rolloutIDs, dropped := ValidateCitationToolArgs(json.RawMessage(args))
		if len(valid) != 0 || len(rolloutIDs) != 0 || dropped != 0 {
			t.Fatalf("args %q: valid=%#v rolloutIDs=%#v dropped=%d, want all empty", args, valid, rolloutIDs, dropped)
		}
	}
}

func TestMemoryCitationToolResultTextNeverEchoesEntries(t *testing.T) {
	if got := MemoryCitationToolResultText(0); got != "No valid memory citation recorded." {
		t.Fatalf("zero result text = %q", got)
	}
	if got := MemoryCitationToolResultText(2); got != "Recorded 2 memory citation(s)." {
		t.Fatalf("two result text = %q", got)
	}
}

func TestValidMemoryCitationThreadIDsFiltersCanonicalizesAndDeduplicates(t *testing.T) {
	citation := &MemoryCitation{RolloutIDs: []string{
		"not-a-uuid",
		"550E8400-E29B-41D4-A716-446655440000",
		"550e8400-e29b-41d4-a716-446655440000",
		"6ba7b8109dad11d180b400c04fd430c8",
	}}
	got := ValidMemoryCitationThreadIDs(citation)
	if len(got) != 2 || got[0] != "550e8400-e29b-41d4-a716-446655440000" || got[1] != "6ba7b810-9dad-11d1-80b4-00c04fd430c8" {
		t.Fatalf("valid ids = %#v", got)
	}
	if ids := ValidMemoryCitationThreadIDs(nil); ids != nil {
		t.Fatalf("nil citation ids = %#v, want nil", ids)
	}
}
