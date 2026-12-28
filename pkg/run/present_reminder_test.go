package run

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

var presentReminderGoldenPaths = []string{"/work/report.md", "/work/data.csv"}

type presentReminderFixture struct {
	store *state.SessionStore
	sid   string
	runID string
	inner *lspRecordingLLM
	tools []*llm.Tool
	msgs  []llm.Message
}

func newPresentReminderFixture(t *testing.T) *presentReminderFixture {
	t.Helper()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	sid := "s-present"
	if err := store.Ensure(ctx, sid, sid); err != nil {
		t.Fatal(err)
	}
	run, err := (&state.RunStore{DB: db}).CreateRun(ctx, sid, "查一下")
	if err != nil {
		t.Fatal(err)
	}
	pt, err := llm.NewRawTool(tool.PresentFilesToolName, "test present tool", map[string]any{"type": "object"}, func(context.Context, string) (any, error) {
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	assistant := llm.AssistantMessage(nil, llm.ToolCall{ID: "c1", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "write_file", Arguments: `{"file_path":"/work/report.md","content":"x"}`}})
	msgs := []llm.Message{
		llm.UserMessage(llm.Text("查一下")),
		assistant,
		llm.ToolResultMessage("c1", llm.Text("wrote")),
	}
	return &presentReminderFixture{store: store, sid: sid, runID: run.ID, inner: &lspRecordingLLM{}, tools: []*llm.Tool{pt}, msgs: msgs}
}

func (f *presentReminderFixture) ctxWith(runID string, sink *reminderAdoptionSink) context.Context {
	ctx := tool.WithRunID(llm.WithAgentSessionID(context.Background(), f.sid), runID)
	if sink != nil {
		ctx = withReminderAdoptionSink(ctx, sink)
	}
	return ctx
}

func (f *presentReminderFixture) addRow(t *testing.T, path, runID string, createdMs int64, deleted bool) {
	t.Helper()
	if err := f.store.RecordFileChange(context.Background(), state.FileChange{
		SessionID: f.sid, RunID: runID, Path: path, Deleted: deleted, CreatedAtMs: createdMs,
	}); err != nil {
		t.Fatal(err)
	}
}

func presentReminderGolden(t *testing.T, projectType string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "present_files_reminder_"+projectType+".golden"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(string(raw), "\n")
}

func TestPresentReminderAppendedAtTheAnswerRequest(t *testing.T) {
	f := newPresentReminderFixture(t)
	for _, p := range presentReminderGoldenPaths {
		f.addRow(t, p, f.runID, 0, false)
	}
	inner := f.inner
	w := wrapPresentFilesReminderLLM(inner, f.store, state.ProjectTypeCoding)
	sink := &reminderAdoptionSink{}
	base := append([]llm.Message(nil), f.msgs...)
	if _, err := w.Execute(f.ctxWith(f.runID, sink), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(inner.gotMsgs) != len(base)+1 {
		t.Fatalf("inner gotMsgs=%d want %d", len(inner.gotMsgs), len(base)+1)
	}
	last := inner.gotMsgs[len(inner.gotMsgs)-1]
	want := "<system-reminder>\n" + presentReminderGolden(t, state.ProjectTypeCoding) + "\n</system-reminder>"
	if last.Role != llm.RoleUser || !last.IsMeta || llm.TextContent(last.Parts...) != want {
		t.Fatalf("reminder mismatch:\n got=%q\nwant=%q", llm.TextContent(last.Parts...), want)
	}
	if len(f.msgs) != len(base) || f.msgs[0].Role != base[0].Role || llm.TextContent(f.msgs[1].Parts...) != llm.TextContent(base[1].Parts...) {
		t.Fatalf("caller's slice mutated")
	}
	adopted := sink.take()
	if len(adopted) != 1 || adopted[0].insertAt != len(base) || !planReminderMessagesEqual(adopted[0].message, last) {
		t.Fatalf("adoptions=%+v want one identical message at %d", adopted, len(base))
	}
}

func TestPresentReminderCapsPathsAtEight(t *testing.T) {
	nine := []string{"m1.md", "m2.md", "m3.md", "m4.md", "m5.md", "m6.md", "m7.md", "m8.md", "m9.md"}
	got := presentFilesReminderText(state.ProjectTypeCoding, nine)
	wantPrefix := presentFilesReminderMarker + ": this turn you wrote or changed m1.md, m2.md, m3.md, m4.md, m5.md, m6.md, m7.md, m8.md and 1 more;"
	if !strings.HasPrefix(got, wantPrefix) {
		t.Fatalf("cap prefix mismatch:\n got=%q\nwant prefix=%q", got, wantPrefix)
	}
	if strings.Contains(got, "m9.md") {
		t.Fatalf("9th path leaked: %q", got)
	}
}

func TestPresentReminderStaysSilentOnTheFirstRequestOfATurn(t *testing.T) {
	f := newPresentReminderFixture(t)
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	f.msgs = []llm.Message{llm.UserMessage(llm.Text("查一下"))}
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeOffice)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != 1 {
		t.Fatalf("first request of turn got %d messages, want 1", len(f.inner.gotMsgs))
	}
}

func TestPresentReminderStaysSilentWhenTheTurnAlreadyPresented(t *testing.T) {
	f := newPresentReminderFixture(t)
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	f.msgs = append(f.msgs,
		llm.AssistantMessage(nil, llm.ToolCall{ID: "pf1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: tool.PresentFilesToolName, Arguments: `{"files":[]}`}}),
		llm.ToolResultMessage("pf1", llm.Text("presented")),
	)
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs) {
		t.Fatalf("already-presented gotMsgs=%d want %d", len(f.inner.gotMsgs), len(f.msgs))
	}
}

func TestPresentReminderStaysSilentWithoutWrites(t *testing.T) {
	f := newPresentReminderFixture(t)
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs) {
		t.Fatalf("empty ledger gotMsgs=%d want %d", len(f.inner.gotMsgs), len(f.msgs))
	}
}

func TestPresentReminderFiresOncePerTurn(t *testing.T) {
	f := newPresentReminderFixture(t)
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	f.msgs = append(f.msgs, planReminderMessage(presentFilesReminderText(state.ProjectTypeCoding, []string{presentReminderGoldenPaths[0]})))
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs) {
		t.Fatalf("marker already in turn gotMsgs=%d want %d", len(f.inner.gotMsgs), len(f.msgs))
	}
}

func TestPresentReminderSkipsWhenTheToolIsNotOffered(t *testing.T) {
	f := newPresentReminderFixture(t)
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs) {
		t.Fatalf("nil tools gotMsgs=%d want %d", len(f.inner.gotMsgs), len(f.msgs))
	}
	f.inner.gotMsgs = nil
	readTool, err := llm.NewRawTool("read_file", "read", map[string]any{"type": "object"}, func(context.Context, string) (any, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, []*llm.Tool{readTool}); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs) {
		t.Fatalf("other tool gotMsgs=%d want %d", len(f.inner.gotMsgs), len(f.msgs))
	}
}

func TestPresentReminderNoRunIDNoReminder(t *testing.T) {
	f := newPresentReminderFixture(t)
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
	noRun := llm.WithAgentSessionID(context.Background(), f.sid)
	if _, err := w.Execute(noRun, f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs) {
		t.Fatalf("no run id gotMsgs=%d want %d", len(f.inner.gotMsgs), len(f.msgs))
	}
	f.inner.gotMsgs = nil
	noSid := tool.WithRunID(context.Background(), f.runID)
	if _, err := w.Execute(noSid, f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs) {
		t.Fatalf("no sid gotMsgs=%d want %d", len(f.inner.gotMsgs), len(f.msgs))
	}
}

func TestPresentReminderIgnoresPreviousTurns(t *testing.T) {
	f := newPresentReminderFixture(t)
	r, err := (&state.RunStore{DB: f.store.DB()}).GetRun(context.Background(), f.runID)
	if err != nil || r == nil {
		t.Fatalf("GetRun: %v", err)
	}
	f.addRow(t, "/work/old.md", "other-run", (r.CreatedAt-60)*1000, false)
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs) {
		t.Fatalf("old ledger row leaked: gotMsgs=%d want %d", len(f.inner.gotMsgs), len(f.msgs))
	}
	f.inner.gotMsgs = nil
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs)+1 {
		t.Fatalf("control row did not fire: gotMsgs=%d want %d", len(f.inner.gotMsgs), len(f.msgs)+1)
	}
}

func TestPresentReminderExcludesDeletedFiles(t *testing.T) {
	f := newPresentReminderFixture(t)
	f.addRow(t, "/work/deleted.md", f.runID, 0, true)
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs) {
		t.Fatalf("only deleted row fired: gotMsgs=%d want %d", len(f.inner.gotMsgs), len(f.msgs))
	}
	f.inner.gotMsgs = nil
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	body := llm.TextContent(f.inner.gotMsgs[len(f.inner.gotMsgs)-1].Parts...)
	if !strings.Contains(body, presentReminderGoldenPaths[0]) || strings.Contains(body, "/work/deleted.md") {
		t.Fatalf("deleted filtering body=%q", body)
	}
}

func TestPresentReminderIdentityWithoutStore(t *testing.T) {
	inner := &lspRecordingLLM{}
	f := newPresentReminderFixture(t)
	if got := wrapPresentFilesReminderLLM(inner, nil, state.ProjectTypeCoding); got != inner {
		t.Fatalf("nil sessions wrapper = %T, want original inner", got)
	}
	if got := wrapPresentFilesReminderLLM(nil, f.store, state.ProjectTypeCoding); got != nil {
		t.Fatalf("nil inner wrapper = %T, want nil", got)
	}
}

func TestPresentReminderCopyGoldenPerProjectType(t *testing.T) {
	for _, pt := range []string{state.ProjectTypeCoding, state.ProjectTypeOffice} {
		got := presentFilesReminderText(pt, presentReminderGoldenPaths)
		want := presentReminderGolden(t, pt)
		if got != want {
			t.Fatalf("golden mismatch for %s:\n got=%q\nwant=%q", pt, got, want)
		}
	}
}

func TestPresentReminderSilentAfterMidTurnCompaction(t *testing.T) {
	for _, scenario := range []string{"after_reminder", "after_presented"} {
		f := newPresentReminderFixture(t)
		f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
		w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
		before := append([]llm.Message(nil), f.msgs...)
		if scenario == "after_presented" {
			before = append(before,
				llm.AssistantMessage(nil, llm.ToolCall{ID: "pf1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: tool.PresentFilesToolName, Arguments: `{"files":[]}`}}),
				llm.ToolResultMessage("pf1", llm.Text("presented")),
			)
		}
		if _, err := w.Execute(f.ctxWith(f.runID, nil), before, f.tools); err != nil {
			t.Fatal(err)
		}
		if scenario == "after_reminder" && len(f.inner.gotMsgs) != len(before)+1 {
			t.Fatalf("precondition: first request should remind, got %d", len(f.inner.gotMsgs))
		}
		if scenario == "after_presented" && len(f.inner.gotMsgs) != len(before) {
			t.Fatalf("precondition: presented request should be silent, got %d", len(f.inner.gotMsgs))
		}
		summaryMsg := llm.UserMessage(llm.Text(state.CompactSummaryPrefix + "\nEarlier writes summarized."))
		if !state.IsCompactSummaryMessage(summaryMsg) {
			t.Fatalf("summary must satisfy IsCompactSummaryMessage")
		}
		compacted := []llm.Message{
			summaryMsg,
			llm.AssistantMessage(nil, llm.ToolCall{ID: "r2", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"b.md"}`}}),
			llm.ToolResultMessage("r2", llm.Text("read")),
		}
		if len(currentTurnMessages(compacted)) == 0 {
			t.Fatalf("precondition: compacted tail turn must be non-empty")
		}
		f.inner.gotMsgs = nil
		sink2 := &reminderAdoptionSink{}
		if _, err := w.Execute(f.ctxWith(f.runID, sink2), compacted, f.tools); err != nil {
			t.Fatal(err)
		}
		if len(f.inner.gotMsgs) != len(compacted) || len(sink2.take()) != 0 {
			t.Fatalf("scenario %s: compaction re-fired reminder (gotMsgs=%d want %d)", scenario, len(f.inner.gotMsgs), len(compacted))
		}
	}
}

func TestPresentReminderNewRunAfterPresentedTurnStillReminds(t *testing.T) {
	f := newPresentReminderFixture(t)
	runs := &state.RunStore{DB: f.store.DB()}
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
	// Turn 1 (run 1): the model presented; the conversation history keeps
	// that call forever.
	first := append(append([]llm.Message(nil), f.msgs...),
		llm.AssistantMessage(nil, llm.ToolCall{ID: "pf1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: tool.PresentFilesToolName, Arguments: `{"files":[]}`}}),
		llm.ToolResultMessage("pf1", llm.Text("presented")),
	)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), first, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(first) {
		t.Fatalf("turn 1 must be silent: got %d", len(f.inner.gotMsgs))
	}
	if err := runs.SetStatus(context.Background(), f.runID, state.RunStatusDone); err != nil {
		t.Fatal(err)
	}
	// Turn 2 is a new run in the same conversation and the same wrapper
	// instance: new writes, nothing presented in this turn -> remind again.
	secondRun, err := runs.CreateRun(context.Background(), f.sid, "再做一个")
	if err != nil {
		t.Fatal(err)
	}
	f.addRow(t, presentReminderGoldenPaths[0], secondRun.ID, 0, false)
	second := append(append([]llm.Message(nil), first...),
		llm.UserMessage(llm.Text("再做一个")),
		llm.AssistantMessage(nil, llm.ToolCall{ID: "c2", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "write_file", Arguments: `{"file_path":"/work/report.md","content":"y"}`}}),
		llm.ToolResultMessage("c2", llm.Text("wrote")),
	)
	f.inner.gotMsgs = nil
	sink := &reminderAdoptionSink{}
	if _, err := w.Execute(f.ctxWith(secondRun.ID, sink), second, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(second)+1 || len(sink.take()) != 1 {
		t.Fatalf("a new run after a presented turn must be reminded again: gotMsgs=%d want %d", len(f.inner.gotMsgs), len(second)+1)
	}
}

// presentReminderRespondingLLM answers every request with a present_files tool
// call, the way a model that delivers in its response does.
type presentReminderRespondingLLM struct{ lspRecordingLLM }

func (m *presentReminderRespondingLLM) Execute(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	m.lspRecordingLLM.Execute(ctx, msgs, tools)
	return &llm.Result{Message: &llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{
		ID: "pf9", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: tool.PresentFilesToolName, Arguments: `{"files":[]}`},
	}}}}, nil
}

// TestPresentReminderPresentedInResponseThenCompactionStaysSilent: the model's
// present_files call arrives in the RESPONSE, then it writes a file, and
// compaction folds the call into the summary before the next request. Only the
// response-side record can keep that request from saying "you have not called".
func TestPresentReminderPresentedInResponseThenCompactionStaysSilent(t *testing.T) {
	f := newPresentReminderFixture(t)
	inner := &presentReminderRespondingLLM{}
	w := wrapPresentFilesReminderLLM(inner, f.store, state.ProjectTypeCoding)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(inner.gotMsgs) != len(f.msgs) {
		t.Fatalf("precondition: first request must carry no reminder, got %d", len(inner.gotMsgs))
	}
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	inner.gotMsgs = nil
	compacted := []llm.Message{
		llm.UserMessage(llm.Text(state.CompactSummaryPrefix + "\nEarlier: presented files, then continued.")),
		llm.AssistantMessage(nil, llm.ToolCall{ID: "r3", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"b.md"}`}}),
		llm.ToolResultMessage("r3", llm.Text("read")),
	}
	if _, err := w.Execute(f.ctxWith(f.runID, nil), compacted, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(inner.gotMsgs) != len(compacted) {
		t.Fatalf("response-side present_files lost across compaction: gotMsgs=%d want %d", len(inner.gotMsgs), len(compacted))
	}
}

// TestPresentReminderListsAPathOnce: write_file then edit_file leaves two
// ledger rows for one path; the reminder lists it once.
func TestPresentReminderListsAPathOnce(t *testing.T) {
	f := newPresentReminderFixture(t)
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	f.addRow(t, presentReminderGoldenPaths[1], f.runID, 0, false)
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	body := llm.TextContent(f.inner.gotMsgs[len(f.inner.gotMsgs)-1].Parts...)
	if n := strings.Count(body, presentReminderGoldenPaths[0]); n != 1 {
		t.Fatalf("path listed %d times: %q", n, body)
	}
}

func TestPresentReminderRetriesAfterFailedCall(t *testing.T) {
	f := newPresentReminderFixture(t)
	f.addRow(t, presentReminderGoldenPaths[0], f.runID, 0, false)
	w := wrapPresentFilesReminderLLM(f.inner, f.store, state.ProjectTypeCoding)
	f.inner.err = errors.New("provider unavailable")
	if _, err := w.Execute(f.ctxWith(f.runID, nil), f.msgs, f.tools); err == nil {
		t.Fatal("expected inner error")
	}
	if len(f.inner.gotMsgs) != len(f.msgs)+1 {
		t.Fatalf("failed attempt still sent reminder to inner: got %d", len(f.inner.gotMsgs))
	}
	f.inner.err = nil
	f.inner.gotMsgs = nil
	sink := &reminderAdoptionSink{}
	if _, err := w.Execute(f.ctxWith(f.runID, sink), f.msgs, f.tools); err != nil {
		t.Fatal(err)
	}
	if len(f.inner.gotMsgs) != len(f.msgs)+1 || len(sink.take()) != 1 {
		t.Fatalf("retry after failed call did not re-offer reminder: gotMsgs=%d", len(f.inner.gotMsgs))
	}
}
