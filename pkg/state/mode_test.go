package state

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// Switching from a UI, a slash command, or an approval must leave the plan-mode
// bookkeeping intact: a full-record Set erased the pre-plan mode that
// exit_plan_mode restores and the exited flag that makes the next
// enter_plan_mode re-read the existing plan instead of overwriting it.
func TestSwitchPreservesPlanBookkeeping(t *testing.T) {
	home := t.TempDir()
	sid := "sid-switch"

	entered, err := Switch(home, sid, ModePlan)
	if err != nil {
		t.Fatalf("Switch to plan: %v", err)
	}
	if entered.Mode != ModePlan || entered.Phase != "plan" {
		t.Fatalf("entered = %+v, want plan/plan", entered)
	}
	if entered.PrePlanMode != ModeAgent {
		t.Fatalf("PrePlanMode=%q, want agent", entered.PrePlanMode)
	}
	if entered.HasExitedPlan {
		t.Fatal("entering plan mode must clear the exited flag")
	}

	exited, err := Switch(home, sid, ModeAgent)
	if err != nil {
		t.Fatalf("Switch to agent: %v", err)
	}
	if exited.Mode != ModeAgent || exited.Phase != "" {
		t.Fatalf("exited = %+v, want agent with no phase", exited)
	}
	if !exited.HasExitedPlan {
		t.Fatal("leaving plan mode must record the exit so the next enter detects a re-entry")
	}

	stored, err := Get(home, sid)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !stored.HasExitedPlan || stored.Mode != ModeAgent {
		t.Fatalf("stored = %+v, want persisted agent mode with the exited flag", stored)
	}

	// Re-entering plan mode from a non-plan mode stashes it again.
	reentered, err := Switch(home, sid, ModePlan)
	if err != nil {
		t.Fatalf("Switch back to plan: %v", err)
	}
	if reentered.PrePlanMode != ModeAgent || reentered.HasExitedPlan {
		t.Fatalf("reentered = %+v, want stashed pre-plan mode and cleared exit flag", reentered)
	}
}

// KeepPlanOnly leaves plan mode the way an approved exit does and marks the
// plan as the deliverable itself; entering plan mode again clears the mark.
func TestKeepPlanOnlyLeavesPlanModeAndMarksIt(t *testing.T) {
	home := t.TempDir()
	sid := "sid-keep-plan-only"

	if _, err := Switch(home, sid, ModePlan); err != nil {
		t.Fatalf("Switch to plan: %v", err)
	}
	kept, err := KeepPlanOnly(home, sid, ModeAgent)
	if err != nil {
		t.Fatalf("KeepPlanOnly: %v", err)
	}
	if kept.Mode != ModeAgent || kept.Phase != "" || kept.PrePlanMode != "" {
		t.Fatalf("kept = %+v, want a plain agent state the way an approved exit leaves", kept)
	}
	if !kept.HasExitedPlan {
		t.Fatal("KeepPlanOnly must record the exit like any other leave")
	}
	if !kept.PlanKeptOnly {
		t.Fatal("KeepPlanOnly must set PlanKeptOnly")
	}
	stored, err := Get(home, sid)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !stored.PlanKeptOnly || stored.Mode != ModeAgent {
		t.Fatalf("stored = %+v, want persisted agent mode with the kept-only flag", stored)
	}
}

func TestEnteringPlanModeClearsPlanKeptOnly(t *testing.T) {
	home := t.TempDir()
	sid := "sid-keep-then-reenter"

	if _, err := Switch(home, sid, ModePlan); err != nil {
		t.Fatalf("Switch to plan: %v", err)
	}
	if _, err := KeepPlanOnly(home, sid, ModeAgent); err != nil {
		t.Fatalf("KeepPlanOnly: %v", err)
	}
	reentered, err := Switch(home, sid, ModePlan)
	if err != nil {
		t.Fatalf("Switch back to plan: %v", err)
	}
	if reentered.PlanKeptOnly {
		t.Fatal("entering plan mode must clear PlanKeptOnly")
	}
	stored, err := Get(home, sid)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if stored.PlanKeptOnly {
		t.Fatal("persisted state must not carry PlanKeptOnly after a re-entry")
	}
}

// Switching to the mode already in effect must not overwrite the stashed
// pre-plan mode with "plan" itself.
func TestSwitchToPlanTwiceKeepsOriginalPrePlanMode(t *testing.T) {
	home := t.TempDir()
	sid := "sid-idempotent"
	if _, err := Switch(home, sid, ModePlan); err != nil {
		t.Fatalf("first: %v", err)
	}
	again, err := Switch(home, sid, ModePlan)
	if err != nil {
		t.Fatalf("second: %v", err)
	}
	if again.PrePlanMode != ModeAgent {
		t.Fatalf("PrePlanMode=%q, want agent", again.PrePlanMode)
	}
}

func TestAllModesOnlyAgentAndPlan(t *testing.T) {
	expected := []Mode{ModeAgent, ModePlan}
	got := AllModes()
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("AllModes = %#v, want %#v", got, expected)
	}
	if IsKnownMode("coordinator") {
		t.Fatal("coordinator must not be a known public mode")
	}
	if CoerceMode("COORDINATOR") != ModeAgent {
		t.Fatal("coordinator should normalize through the generic invalid-mode path to agent")
	}
}

func TestIsKnownMode_Agent(t *testing.T) {
	if !IsKnownMode("agent") {
		t.Error("expected 'agent' to be known")
	}
}

func TestIsKnownMode_Plan(t *testing.T) {
	if !IsKnownMode("plan") {
		t.Error("expected 'plan' to be known")
	}
}

func TestIsKnownMode_Uppercase(t *testing.T) {
	if !IsKnownMode("AGENT") {
		t.Error("expected 'AGENT' (uppercase) to be known")
	}
}

func TestIsKnownMode_Unknown(t *testing.T) {
	if IsKnownMode("unknown_mode") {
		t.Error("expected unknown mode to return false")
	}
}

func TestIsKnownMode_Empty(t *testing.T) {
	if IsKnownMode("") {
		t.Error("expected empty string to return false")
	}
}

func TestIsKnownMode_Whitespace(t *testing.T) {
	if IsKnownMode("   ") {
		t.Error("expected whitespace to return false")
	}
}

func TestCoerceMode_Agent(t *testing.T) {
	if CoerceMode("agent") != ModeAgent {
		t.Error("expected coerce to return ModeAgent")
	}
}

func TestCoerceMode_Plan(t *testing.T) {
	if CoerceMode("PLAN") != ModePlan {
		t.Error("expected uppercase PLAN to coerce to ModePlan")
	}
}

func TestCoerceMode_UnknownDefaultsToAgent(t *testing.T) {
	if CoerceMode("foobar") != ModeAgent {
		t.Error("expected unknown mode to default to ModeAgent")
	}
}

func TestCoerceMode_EmptyDefaultsToAgent(t *testing.T) {
	if CoerceMode("") != ModeAgent {
		t.Error("expected empty mode to default to ModeAgent")
	}
}

func TestCoerceMode_WhitespaceDefaultsToAgent(t *testing.T) {
	if CoerceMode("  ") != ModeAgent {
		t.Error("expected whitespace mode to default to ModeAgent")
	}
}

// --- Get / Set ---

func TestGet_NonExistentFile(t *testing.T) {
	tmpDir := t.TempDir()
	st, err := Get(tmpDir, "nonexistent")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if st.Mode != ModeAgent {
		t.Errorf("expected default ModeAgent, got %q", st.Mode)
	}
}

func TestGet_SetAndGet(t *testing.T) {
	tmpDir := t.TempDir()
	err := Set(tmpDir, "test1", State{Mode: ModePlan, Phase: "brainstorming"})
	if err != nil {
		t.Fatalf("Set failed: %v", err)
	}
	st, err := Get(tmpDir, "test1")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if st.Mode != ModePlan {
		t.Errorf("expected ModePlan, got %q", st.Mode)
	}
	if st.Phase != "brainstorming" {
		t.Errorf("expected phase 'brainstorming', got %q", st.Phase)
	}
	if st.UpdatedAt <= 0 {
		t.Error("expected UpdatedAt to be set")
	}
}

func TestGet_DefaultsToAgentOnEmptyMode(t *testing.T) {
	tmpDir := t.TempDir()
	// Write a JSON with empty mode
	p := filepath.Join(tmpDir, "state", "modes", "empty_mode.json")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(`{"mode":"","phase":"test"}`), 0o600)
	st, err := Get(tmpDir, "empty_mode")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if st.Mode != ModeAgent {
		t.Errorf("expected empty mode to default to ModeAgent, got %q", st.Mode)
	}
}

func TestGet_DefaultsToAgentOnInvalidJSON(t *testing.T) {
	tmpDir := t.TempDir()
	p := filepath.Join(tmpDir, "state", "modes", "bad_json.json")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(`not valid json`), 0o600)
	st, err := Get(tmpDir, "bad_json")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if st.Mode != ModeAgent {
		t.Errorf("expected invalid JSON to default to ModeAgent, got %q", st.Mode)
	}
}

func TestGet_DefaultSessionID(t *testing.T) {
	tmpDir := t.TempDir()
	err := Set(tmpDir, "", State{Mode: ModePlan})
	if err != nil {
		t.Fatalf("Set failed: %v", err)
	}
	st, err := Get(tmpDir, "")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if st.Mode != ModePlan {
		t.Errorf("expected ModePlan, got %q", st.Mode)
	}
}

func TestGet_NormalizesRemovedModesToAgent(t *testing.T) {
	tmpDir := t.TempDir()
	p := filepath.Join(tmpDir, "state", "modes", "old.json")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(`{"mode":"review","phase":"legacy"}`), 0o600)
	st, err := Get(tmpDir, "old")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if st.Mode != ModeAgent {
		t.Errorf("expected removed mode to normalize to ModeAgent, got %q", st.Mode)
	}
}

func TestSet_NormalizesUnknownMode(t *testing.T) {
	tmpDir := t.TempDir()
	err := Set(tmpDir, "norm_test", State{Mode: Mode("foobar")})
	if err != nil {
		t.Fatalf("Set failed: %v", err)
	}
	st, err := Get(tmpDir, "norm_test")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if st.Mode != ModeAgent {
		t.Errorf("expected unknown mode normalized to ModeAgent, got %q", st.Mode)
	}
}

func TestGet_ReturnsReadError(t *testing.T) {
	tmpDir := t.TempDir()
	p := filepath.Join(tmpDir, "state", "modes", "dir_session.json")
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatalf("mkdir mode path: %v", err)
	}
	if _, err := Get(tmpDir, "dir_session"); err == nil {
		t.Fatal("expected read error for directory mode path")
	}
}

func TestSet_DefaultsEmptyMode(t *testing.T) {
	tmpDir := t.TempDir()
	if err := Set(tmpDir, "empty_set", State{}); err != nil {
		t.Fatalf("Set failed: %v", err)
	}
	st, err := Get(tmpDir, "empty_set")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if st.Mode != ModeAgent {
		t.Fatalf("empty mode stored as %q, want %q", st.Mode, ModeAgent)
	}
}

// A mode write replaces the file through a sibling temp file, so the directory
// must hold no temp file once Set has returned, and a Set that cannot be
// written must leave the mode file that was already there untouched.
func TestSetLeavesNoTempFileBehind(t *testing.T) {
	tmp := t.TempDir()
	if err := Set(tmp, "tmp_clean", State{Mode: ModePlan}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	dir := filepath.Dir(modePath(tmp, "tmp_clean"))
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read mode dir: %v", err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp") {
			t.Fatalf("temp file left behind after Set: %s", e.Name())
		}
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(modePath(tmp, "tmp_clean")) {
		t.Fatalf("mode dir holds %v, want only the mode file", entries)
	}
}

func TestSetFailsAndKeepsTheOldFileWhenTheModeDirIsUnwritable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("0o500 does not stop writes on Windows")
	}
	tmp := t.TempDir()
	sid := "unwritable"
	if err := Set(tmp, sid, State{Mode: ModePlan}); err != nil {
		t.Fatalf("seed Set: %v", err)
	}
	p := modePath(tmp, sid)
	before, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read mode file: %v", err)
	}
	dir := filepath.Dir(p)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatalf("chmod mode dir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	if err := Set(tmp, sid, State{Mode: ModeAgent}); err == nil {
		t.Fatal("Set into a read-only mode directory reported success")
	}
	after, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("the failed write lost the mode file: %v", err)
	}
	if string(after) != string(before) {
		t.Fatalf("mode file changed under a failed write:\n%s\nwant:\n%s", after, before)
	}
}

func TestPath_DefaultSessionID(t *testing.T) {
	p := modePath("", "")
	if filepath.Base(p) != "default.json" {
		t.Errorf("expected base 'default.json', got %q", filepath.Base(p))
	}
}

func TestPath_SessionWithSpaces(t *testing.T) {
	p := modePath("", "  test  ")
	if filepath.Base(p) != "test.json" {
		t.Errorf("expected base 'test.json', got %q", filepath.Base(p))
	}
}

func TestPrePlanModeRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	if err := Set(tmp, "ppm", State{Mode: ModePlan, PrePlanMode: ModeAgent}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	st, err := Get(tmp, "ppm")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if st.PrePlanMode != ModeAgent {
		t.Errorf("PrePlanMode=%q want agent", st.PrePlanMode)
	}
}

func TestBackCompatReadMissingPrePlanMode(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "state", "modes", "old.json")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(`{"mode":"agent"}`), 0o600)
	st, err := Get(tmp, "old")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if st.PrePlanMode != "" {
		t.Errorf("PrePlanMode=%q want empty", st.PrePlanMode)
	}
}

func TestPlanTurnCountRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	if err := Set(tmp, "ptc", State{Mode: ModePlan, PlanTurnCount: 7}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	st, _ := Get(tmp, "ptc")
	if st.PlanTurnCount != 7 {
		t.Errorf("PlanTurnCount=%d want 7", st.PlanTurnCount)
	}
}

func TestSetNormalizesPrePlanMode(t *testing.T) {
	tmp := t.TempDir()
	if err := Set(tmp, "npp", State{Mode: ModePlan, PrePlanMode: Mode("FoOBaR")}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	st, _ := Get(tmp, "npp")
	if st.PrePlanMode != ModeAgent {
		t.Errorf("PrePlanMode=%q want agent (normalized)", st.PrePlanMode)
	}
}

// The helpers below were production functions that only the tests in this
// package ever called. They live here so the production files carry no
// unused code while the tests keep exercising the live code underneath.

func AllModes() []Mode {
	return []Mode{ModeAgent, ModePlan}
}

func IsKnownMode(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	for _, m := range AllModes() {
		if s == string(m) {
			return true
		}
	}
	return false
}

// TestRemoveSessionStateFiles pins the whole on-disk footprint a session
// keeps under one agent's state root: all three files go, and a session that
// never wrote some of them still deletes cleanly — removal must be
// repeatable, not a mirror of how the session happened to be used.
func TestRemoveSessionStateFiles(t *testing.T) {
	root := t.TempDir()
	sid := "sid-remove"

	if err := Set(root, sid, State{Mode: ModePlan}); err != nil {
		t.Fatal(err)
	}
	if err := Save(root, sid, List{Items: []Item{{ID: "1", Content: "step"}}}); err != nil {
		t.Fatal(err)
	}
	if err := Append(root, sid, "a note"); err != nil {
		t.Fatal(err)
	}

	if err := RemoveSessionStateFiles(root, sid); err != nil {
		t.Fatalf("RemoveSessionStateFiles: %v", err)
	}
	for _, p := range []string{modePath(root, sid), todoPath(root, sid), intermediatePath(root, sid)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s still exists after removal", p)
		}
	}

	// A session that never wrote any of the files is not an error.
	if err := RemoveSessionStateFiles(root, "never-existed"); err != nil {
		t.Fatalf("removing a file-less session = %v, want nil", err)
	}
}

// HandOffPlan leaves plan mode the way an approved exit does and records the
// row the implementation was handed to; entering plan mode again clears it,
// and a state file written before the field existed reads back without one.
func TestHandOffPlanRecordsTheRowAndReentryClearsIt(t *testing.T) {
	home := t.TempDir()
	sid := "sid-hand-off"

	if _, err := Switch(home, sid, ModePlan); err != nil {
		t.Fatalf("Switch to plan: %v", err)
	}
	handed, err := HandOffPlan(home, sid, ModeAgent, PlanHandOff{
		ModelID: "llm_row2", Provider: "zhipuai", Model: "glm-5.3",
	})
	if err != nil {
		t.Fatalf("HandOffPlan: %v", err)
	}
	if handed.Mode != ModeAgent || handed.Phase != "" || handed.PrePlanMode != "" || !handed.HasExitedPlan {
		t.Fatalf("handed = %+v, want a plain agent state the way an approved exit leaves", handed)
	}
	if handed.PlanHandOff == nil || handed.PlanHandOff.ModelID != "llm_row2" || handed.PlanHandOff.Model != "glm-5.3" {
		t.Fatalf("handed = %+v, want the chosen row recorded", handed)
	}
	stored, err := Get(home, sid)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if stored.PlanHandOff == nil || stored.PlanHandOff.Provider != "zhipuai" {
		t.Fatalf("stored = %+v, want the hand-off persisted", stored)
	}

	reentered, err := Switch(home, sid, ModePlan)
	if err != nil {
		t.Fatalf("Switch back to plan: %v", err)
	}
	if reentered.PlanHandOff != nil {
		t.Fatal("entering plan mode must clear PlanHandOff")
	}
	stored, err = Get(home, sid)
	if err != nil {
		t.Fatalf("Get after re-entry: %v", err)
	}
	if stored.PlanHandOff != nil {
		t.Fatal("persisted state must not carry PlanHandOff after a re-entry")
	}

	// A file from before the field existed reads back with no hand-off.
	legacy := filepath.Join(home, "state", "modes", "sid-legacy.json")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte(`{"mode":"agent","has_exited_plan":true}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old, err := Get(home, "sid-legacy")
	if err != nil {
		t.Fatalf("Get legacy: %v", err)
	}
	if old.PlanHandOff != nil || old.Mode != ModeAgent || !old.HasExitedPlan {
		t.Fatalf("legacy state = %+v, want agent mode with no hand-off", old)
	}
}

// The level the user picked rides in the same file as the row: it is what the
// executor dispatch later reads to run the subagent at that level, and entering
// plan mode again clears it with the rest of the hand-off.
func TestHandOffPlanRecordsTheEffort(t *testing.T) {
	home := t.TempDir()
	sid := "sid-hand-off-effort"

	if _, err := Switch(home, sid, ModePlan); err != nil {
		t.Fatalf("Switch to plan: %v", err)
	}
	if _, err := HandOffPlan(home, sid, ModeAgent, PlanHandOff{
		ModelID: "llm_row2", Provider: "zhipuai", Model: "glm-5.3", Effort: "xhigh",
	}); err != nil {
		t.Fatalf("HandOffPlan: %v", err)
	}
	stored, err := Get(home, sid)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if stored.PlanHandOff == nil || stored.PlanHandOff.Effort != "xhigh" {
		t.Fatalf("stored = %+v, want the picked level on the hand-off", stored.PlanHandOff)
	}
	raw, err := os.ReadFile(filepath.Join(home, "state", "modes", sid+".json"))
	if err != nil {
		t.Fatalf("read mode file: %v", err)
	}
	if !strings.Contains(string(raw), `"effort": "xhigh"`) {
		t.Fatalf("mode file = %s, want the level in it", raw)
	}

	// Re-entering plan mode clears the whole hand-off, level included.
	reentered, err := Switch(home, sid, ModePlan)
	if err != nil {
		t.Fatalf("Switch back to plan: %v", err)
	}
	if reentered.PlanHandOff != nil {
		t.Fatalf("reentered = %+v, want no hand-off", reentered.PlanHandOff)
	}

	// A file written before the level existed reads back with an empty one.
	legacy := filepath.Join(home, "state", "modes", "sid-legacy-effort.json")
	if err := os.WriteFile(legacy, []byte(`{"mode":"agent","has_exited_plan":true,`+
		`"plan_hand_off":{"model_id":"llm_row2","provider":"zhipuai","model":"glm-5.3"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old, err := Get(home, "sid-legacy-effort")
	if err != nil {
		t.Fatalf("Get legacy: %v", err)
	}
	if old.PlanHandOff == nil || old.PlanHandOff.ModelID != "llm_row2" || old.PlanHandOff.Effort != "" {
		t.Fatalf("legacy hand-off = %+v, want the row with no level", old.PlanHandOff)
	}
}

// Where the executor works rides in the same file as the row (plan 439): a
// hand-off approved outside any repository runs in place, and the recurring
// reminder reads the recorded fact back instead of probing again. A file
// written before the field existed reads back with false, which is right —
// those hand-offs could only be approved inside a repository.
func TestHandOffPlanRecordsWhereTheExecutorRuns(t *testing.T) {
	home := t.TempDir()
	sid := "sid-hand-off-inplace"

	if _, err := Switch(home, sid, ModePlan); err != nil {
		t.Fatalf("Switch to plan: %v", err)
	}
	if _, err := HandOffPlan(home, sid, ModeAgent, PlanHandOff{
		ModelID: "llm_row2", Provider: "zhipuai", Model: "glm-5.3", InPlace: true,
	}); err != nil {
		t.Fatalf("HandOffPlan: %v", err)
	}
	stored, err := Get(home, sid)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if stored.PlanHandOff == nil || !stored.PlanHandOff.InPlace {
		t.Fatalf("stored = %+v, want the hand-off recorded as in place", stored.PlanHandOff)
	}
	raw, err := os.ReadFile(filepath.Join(home, "state", "modes", sid+".json"))
	if err != nil {
		t.Fatalf("read mode file: %v", err)
	}
	if !strings.Contains(string(raw), `"in_place": true`) {
		t.Fatalf("mode file = %s, want the in-place fact in it", raw)
	}

	// A file written before the field existed reads back without it.
	legacy := filepath.Join(home, "state", "modes", "sid-legacy-inplace.json")
	if err := os.WriteFile(legacy, []byte(`{"mode":"agent","has_exited_plan":true,`+
		`"plan_hand_off":{"model_id":"llm_row2","provider":"zhipuai","model":"glm-5.3"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old, err := Get(home, "sid-legacy-inplace")
	if err != nil {
		t.Fatalf("Get legacy: %v", err)
	}
	if old.PlanHandOff == nil || old.PlanHandOff.InPlace {
		t.Fatalf("legacy hand-off = %+v, want the row recorded as not in place", old.PlanHandOff)
	}
}

// T12b/T43: plan ownership is the episode's set. Starting an episode
// (agent -> plan) clears it; a stray enter_plan_mode inside plan mode
// (plan -> plan) must not erase the set the conversation already wrote.
func TestPlanOwnershipLifecycle(t *testing.T) {
	home := t.TempDir()
	sid := "sid-ownership"
	plans := []string{"/proj/plans/001-foundation.md", "/proj/plans/002-storage.md"}

	if err := Set(home, sid, State{Mode: ModeAgent, PlanFiles: plans}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	entered, err := Switch(home, sid, ModePlan)
	if err != nil {
		t.Fatalf("Switch to plan: %v", err)
	}
	if len(entered.PlanFiles) != 0 {
		t.Fatalf("agent->plan kept ownership: %v", entered.PlanFiles)
	}

	// The episode's own writes are recorded, then survive a plan -> plan switch.
	if err := Set(home, sid, State{Mode: ModePlan, PlanFiles: plans}); err != nil {
		t.Fatalf("Set ownership: %v", err)
	}
	again, err := Switch(home, sid, ModePlan)
	if err != nil {
		t.Fatalf("Switch plan->plan: %v", err)
	}
	if got := again.PlanFiles; !reflect.DeepEqual(got, plans) {
		t.Fatalf("plan->plan PlanFiles=%v want %v", got, plans)
	}
	stored, err := Get(home, sid)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !reflect.DeepEqual(stored.PlanFiles, plans) {
		t.Fatalf("persisted PlanFiles=%v want %v", stored.PlanFiles, plans)
	}

	// Cleaning up a session removes the record that carried the ownership;
	// the plan files themselves are project artifacts and stay on disk.
	if err := RemoveSessionStateFiles(home, sid); err != nil {
		t.Fatalf("RemoveSessionStateFiles: %v", err)
	}
	after, _ := Get(home, sid)
	if len(after.PlanFiles) != 0 {
		t.Fatalf("ownership survived session cleanup: %v", after.PlanFiles)
	}
}
