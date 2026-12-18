package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	toolpkg "github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

func planProvenanceFixture(t *testing.T) (context.Context, *Runner, string, string, *state.RunStore) {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	const sid = "session-1"
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	if err := sessions.Ensure(ctx, sid, sid); err != nil {
		t.Fatalf("Ensure session: %v", err)
	}
	runs := &state.RunStore{DB: db}
	r := &Runner{
		Deps: &Deps{
			Home:          home,
			WorkspaceRoot: home,
			Actions:       &state.ActionService{DB: db},
			SessionStore:  sessions,
			RunRT:         runs,
		},
		permRuntime: safety.NewRuntimeWithStore(safety.NewStore()),
	}
	return ctx, r, home, sid, runs
}

func seedOwnedPlanFile(t *testing.T, home, sid, name, content string) string {
	t.Helper()
	dir := state.PlanDir("", home)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := state.RecordPlanOwnership(home, sid, path); err != nil {
		t.Fatal(err)
	}
	return path
}

func appendPlanReviewEvent(t *testing.T, runs *state.RunStore, sessionID, reviewID, outcome, text string) {
	t.Helper()
	payload, err := json.Marshal(event.PlanReviewedPayload{
		ActionID: "act-" + reviewID, ReviewID: reviewID,
		Provider: "openai", Model: "gpt-5.1",
		Text: text, Outcome: outcome,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runs.AppendSessionEvent(context.Background(), state.SessionEvent{
		ID: "plan-review:" + reviewID + ":reviewed", SessionID: sessionID,
		Type: event.RunEventPlanReviewed, Payload: payload,
	}); err != nil {
		t.Fatal(err)
	}
}

func submitExitPlan(t *testing.T, r *Runner, ctx context.Context, sid string) {
	t.Helper()
	id, pending, err := r.actionHook(ctx, "exit_plan_mode", map[string]any{
		"session_id": sid, "force_tool_approval": true,
	})
	if err != nil {
		t.Fatalf("actionHook: %v", err)
	}
	if !pending || id == "" {
		t.Fatalf("exit_plan_mode must wait for approval: id=%q pending=%v", id, pending)
	}
}

func readPlanFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read plan file: %v", err)
	}
	return string(raw)
}

// The harness itself records who delivered the plan and how its reviews went:
// the model the conversation runs on, the completed review rounds, and the
// newest completed review's verdict line — never the planning model's own
// account. Failed or stopped attempts are not concluded rounds.
func TestExitPlanSubmissionStampsModelReviewsAndLastVerdict(t *testing.T) {
	ctx, r, home, sid, runs := planProvenanceFixture(t)
	planPath := seedOwnedPlanFile(t, home, sid, "001-ship-it.md", "# Plan 001: ship it\n\n## Steps\n\n1. Do it.\n")
	appendPlanReviewEvent(t, runs, sid, "rev-1", event.PlanReviewOutcomeDone, "Verdict: rework — the step order is wrong.")
	appendPlanReviewEvent(t, runs, sid, "rev-2", event.PlanReviewOutcomeFailed, "")
	appendPlanReviewEvent(t, runs, sid, "rev-3", event.PlanReviewOutcomeDone,
		"Preamble line.\n\n**Verdict: approve with changes** — pin the test.")

	ctx = llm.WithAgentSessionID(ctx, sid)
	ctx = WithSessionModelSelection(ctx, PrimaryModelState{
		Provider: "zhipuai", Model: "glm-5.3", Effort: "max",
	})
	submitExitPlan(t, r, ctx, sid)

	got := readPlanFile(t, planPath)
	model := llm.FormatRowModelDisplay("zhipuai", "glm-5.3", "") + "@max"
	for _, want := range []string{
		"# Plan 001: ship it\n\n- **Generated and delivered by**: " + model + "\n",
		"- **Review rounds**: 2\n",
		"- **Last review conclusion**: **Verdict: approve with changes** — pin the test.\n\n## Steps\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("stamped plan file lacks %q:\n%s", want, got)
		}
	}
}

// A plan set is stamped phase by phase; the shared README.md index belongs to
// the whole project's backlog and keeps its bytes.
func TestExitPlanSubmissionStampsEachPhaseFileButNotTheSharedIndex(t *testing.T) {
	ctx, r, home, sid, runs := planProvenanceFixture(t)
	readme := "# Plans\n\n| Plan | Status |\n|---|---|\n"
	readmePath := filepath.Join(state.PlanDir("", home), "README.md")
	if err := os.MkdirAll(filepath.Dir(readmePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(readmePath, []byte(readme), 0o600); err != nil {
		t.Fatal(err)
	}
	first := seedOwnedPlanFile(t, home, sid, "001-first.md", "# Plan 001: first\n\nBody one.\n")
	second := seedOwnedPlanFile(t, home, sid, "002-second.md", "# Plan 002: second\n\nBody two.\n")
	appendPlanReviewEvent(t, runs, sid, "rev-1", event.PlanReviewOutcomeDone, "Verdict: approve.")

	ctx = llm.WithAgentSessionID(ctx, sid)
	ctx = WithSessionModelSelection(ctx, PrimaryModelState{Provider: "openai", Model: "gpt-5.1"})
	submitExitPlan(t, r, ctx, sid)

	for _, path := range []string{first, second} {
		got := readPlanFile(t, path)
		if !strings.Contains(got, "- **Generated and delivered by**: openai/gpt-5.1\n") ||
			!strings.Contains(got, "- **Review rounds**: 1\n") ||
			!strings.Contains(got, "- **Last review conclusion**: Verdict: approve.\n") {
			t.Fatalf("phase file %s was not stamped:\n%s", path, got)
		}
	}
	if got := readPlanFile(t, readmePath); got != readme {
		t.Fatalf("shared README index was modified:\n%s", got)
	}
}

// Every resubmission rewrites the same block with the facts as they stand
// now: the latest model, the grown review count, the newest conclusion.
func TestExitPlanResubmissionUpdatesProvenanceInPlace(t *testing.T) {
	ctx, r, home, sid, runs := planProvenanceFixture(t)
	planPath := seedOwnedPlanFile(t, home, sid, "001-ship-it.md", "# Plan 001\n\nBody.\n")
	appendPlanReviewEvent(t, runs, sid, "rev-1", event.PlanReviewOutcomeDone, "Verdict: rework — fix it.")
	ctx = llm.WithAgentSessionID(ctx, sid)
	ctx = WithSessionModelSelection(ctx, PrimaryModelState{Provider: "openai", Model: "gpt-5.1"})
	submitExitPlan(t, r, ctx, sid)

	appendPlanReviewEvent(t, runs, sid, "rev-2", event.PlanReviewOutcomeDone, "Verdict: approve — sound.")
	ctx = WithSessionModelSelection(ctx, PrimaryModelState{Provider: "zhipuai", Model: "glm-5.3", Effort: "high"})
	submitExitPlan(t, r, ctx, sid)

	got := readPlanFile(t, planPath)
	if strings.Count(got, "- **Generated and delivered by**: ") != 1 {
		t.Fatalf("provenance block duplicated:\n%s", got)
	}
	for _, want := range []string{
		"- **Generated and delivered by**: " + llm.FormatRowModelDisplay("zhipuai", "glm-5.3", "") + "@high\n",
		"- **Review rounds**: 2\n",
		"- **Last review conclusion**: Verdict: approve — sound.\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("resubmitted plan file lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Verdict: rework") {
		t.Fatalf("stale verdict stayed behind:\n%s", got)
	}
}

func TestExitPlanSubmissionWithoutReviewsRecordsZeroRounds(t *testing.T) {
	ctx, r, home, sid, _ := planProvenanceFixture(t)
	planPath := seedOwnedPlanFile(t, home, sid, "001-ship-it.md", "# Plan 001\n")
	ctx = llm.WithAgentSessionID(ctx, sid)
	ctx = WithSessionModelSelection(ctx, PrimaryModelState{Provider: "openai", Model: "gpt-5.1"})
	submitExitPlan(t, r, ctx, sid)

	got := readPlanFile(t, planPath)
	if !strings.Contains(got, "- **Review rounds**: 0\n") ||
		!strings.Contains(got, "- **Last review conclusion**: none\n") {
		t.Fatalf("no-review plan file:\n%s", got)
	}
}

// The stamp is a harness-side change to the model's file: the conversation's
// write baseline must follow it, or the next edit_file would be refused as an
// external change.
func TestExitPlanStampingRefreshesTheConversationWriteBaseline(t *testing.T) {
	ctx, r, home, sid, _ := planProvenanceFixture(t)
	planPath := seedOwnedPlanFile(t, home, sid, "001-ship-it.md", "# Plan 001\n\nBody.\n")
	r.tools = toolpkg.NewState(home)
	before, err := os.Stat(planPath)
	if err != nil {
		t.Fatal(err)
	}
	beforeRaw, err := os.ReadFile(planPath)
	if err != nil {
		t.Fatal(err)
	}
	r.tools.RememberWrite(planPath, before.ModTime(), before.Size(), beforeRaw)

	ctx = llm.WithAgentSessionID(ctx, sid)
	ctx = WithSessionModelSelection(ctx, PrimaryModelState{Provider: "openai", Model: "gpt-5.1"})
	submitExitPlan(t, r, ctx, sid)

	stamped := readPlanFile(t, planPath)
	rs, ok := r.tools.GetReadState(planPath)
	if !ok {
		t.Fatal("no write baseline after the stamp")
	}
	if rs.Size != int64(len(stamped)) {
		t.Fatalf("write baseline size = %d, want the stamped size %d", rs.Size, len(stamped))
	}
	sha := sha256.Sum256([]byte(stamped))
	if !strings.EqualFold(rs.SHA256Hex, hex.EncodeToString(sha[:])) {
		t.Fatalf("write baseline hash %s does not match the stamped file", rs.SHA256Hex)
	}
}

// Plans written outside plan mode (the audit skill) are stamped by the runner's
// tool hook with the same facts.
func TestRunnerStampsAnAgentModePlanFileThroughItsHook(t *testing.T) {
	ctx, r, home, sid, runs := planProvenanceFixture(t)
	planDir := state.PlanDir("", home)
	if err := os.MkdirAll(planDir, 0o755); err != nil {
		t.Fatal(err)
	}
	planPath := filepath.Join(planDir, "527-ship-it.md")
	if err := os.WriteFile(planPath, []byte("# Plan 527\n\nBody.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	appendPlanReviewEvent(t, runs, sid, "rev-1", event.PlanReviewOutcomeDone, "Verdict: approve — good.")
	ctx = llm.WithAgentSessionID(ctx, sid)
	ctx = WithSessionModelSelection(ctx, PrimaryModelState{Provider: "zhipuai", Model: "glm-5.3", Effort: "high"})

	r.stampPlanProvenanceFile(ctx, planPath)

	got := readPlanFile(t, planPath)
	model := llm.FormatRowModelDisplay("zhipuai", "glm-5.3", "") + "@high"
	for _, want := range []string{
		"- **Generated and delivered by**: " + model + "\n",
		"- **Review rounds**: 1\n",
		"- **Last review conclusion**: Verdict: approve — good.\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("agent-mode plan file lacks %q:\n%s", want, got)
		}
	}
}
