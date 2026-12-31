package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/forebrain-harness/forebrain-harness/pkg/assembly"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/peer"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/mattn/go-runewidth"
	"github.com/muesli/termenv"
	"github.com/stretchr/testify/require"
)

func newSessionRateFooterRenderer(t *testing.T) *Renderer {
	t.Helper()
	r := NewRenderer(nil, nil)
	r.SetComposerFooter(ComposerFooter{Model: "deepseek/deepseek-v4-flash", ReasoningEffort: "medium"})
	r.SetComposerTokenStats("", ComposerTokenStats{Active: true, PercentLeft: 94, ContextWindow: 1000000})
	return r
}

func TestSessionOutputRateComposerFooter(t *testing.T) {
	t.Run("shown before budget with two spaces", func(t *testing.T) {
		r := newSessionRateFooterRenderer(t)
		r.SetSessionOutputRate("", 18.4)
		footer := stripANSI(r.composerFooterText(140))
		require.Contains(t, footer, "18.4 tok/s  94%/1M")
		require.NotContains(t, footer, "·")
		require.Contains(t, footer, "deepseek/deepseek-v4-flash medium")
	})

	t.Run("no reading is byte-identical to baseline", func(t *testing.T) {
		r := newSessionRateFooterRenderer(t)
		baseline := stripANSI(r.composerFooterText(140))
		for _, v := range []float64{0, -1, math.NaN(), math.Inf(1), math.Inf(-1)} {
			r.SetSessionOutputRate("", 18.4)
			r.SetSessionOutputRate("", v)
			require.Equal(t, baseline, stripANSI(r.composerFooterText(140)), "rate %v", v)
		}
	})

	t.Run("rate alone when budget is inactive", func(t *testing.T) {
		r := NewRenderer(nil, nil)
		r.SetComposerFooter(ComposerFooter{Model: "deepseek/deepseek-v4-flash", ReasoningEffort: "medium"})
		r.SetSessionOutputRate("", 18.4)
		footer := stripANSI(r.composerFooterText(140))
		require.Contains(t, footer, "deepseek/deepseek-v4-flash medium")
		require.Contains(t, footer, "18.4 tok/s")
		require.NotContains(t, footer, "tok/s  ")
	})

	t.Run("subagent view shows its own rate before its own budget", func(t *testing.T) {
		const agentID = "subagent-bbfae04b-820d-421c-bf30-e67c406c0dda"
		r := newSessionRateFooterRenderer(t)
		r.SetSessionOutputRate("", 18.4)
		r.SetSessionOutputRate(agentID, 42.0)
		r.NoteSubagentSpawned(agentID, "explore", ComposerFooter{Model: "openai/gpt-4.1-mini", ReasoningEffort: "low"})
		r.SetComposerTokenStats(agentID, ComposerTokenStats{Active: true, PercentLeft: 87, ContextWindow: 1000000})
		r.setActiveViewLocked(agentID)
		footer := stripANSI(r.composerFooterText(140))
		require.Contains(t, footer, "42.0 tok/s  87%/1M")
		require.NotContains(t, footer, "18.4 tok/s")
		require.Contains(t, footer, "viewing explore")
		// Narrow width still yields the rate before squeezing existing content.
		r.SetSessionOutputRate(agentID, 0)
		narrowBaseline := stripANSI(r.composerFooterText(40))
		r.SetSessionOutputRate(agentID, 42.0)
		require.Equal(t, narrowBaseline, stripANSI(r.composerFooterText(40)))
		// Leaving the subagent view brings the main agent's own budget back.
		r.setActiveViewLocked("")
		require.Contains(t, stripANSI(r.composerFooterText(140)), "18.4 tok/s  94%/1M")
	})

	t.Run("subagent view without its own rate shows none", func(t *testing.T) {
		const agentID = "subagent-bbfae04b-820d-421c-bf30-e67c406c0dda"
		r := newSessionRateFooterRenderer(t)
		r.SetSessionOutputRate("", 18.4)
		r.NoteSubagentSpawned(agentID, "explore", ComposerFooter{Model: "openai/gpt-4.1-mini", ReasoningEffort: "low"})
		r.SetComposerTokenStats(agentID, ComposerTokenStats{Active: true, PercentLeft: 87, ContextWindow: 1000000})
		r.setActiveViewLocked(agentID)
		footer := stripANSI(r.composerFooterText(140))
		require.NotContains(t, footer, "tok/s")
		require.Contains(t, footer, "87%/1M")
	})

	t.Run("ctrl+c exit hint omits rate", func(t *testing.T) {
		r := newSessionRateFooterRenderer(t)
		r.SetSessionOutputRate("", 18.4)
		r.ctrlCExitHint = true
		footer := stripANSI(r.composerFooterText(140))
		require.NotContains(t, footer, "tok/s")
	})

	t.Run("narrow width yields rate before touching existing content", func(t *testing.T) {
		for _, width := range []int{50, 45, 40, 30} {
			r := newSessionRateFooterRenderer(t)
			baseline := stripANSI(r.composerFooterText(width))
			r.SetSessionOutputRate("", 18.4)
			withRate := stripANSI(r.composerFooterText(width))
			require.Equal(t, baseline, withRate, "width %d", width)
			require.NotContains(t, withRate, "tok/s", "width %d", width)
		}
	})

	t.Run("notification clip omits rate", func(t *testing.T) {
		r := newSessionRateFooterRenderer(t)
		r.SetSessionOutputRate("", 18.4)
		r.clipNotification = "copied to clipboard"
		footer := stripANSI(r.composerFooterText(140))
		require.Contains(t, footer, "copied to clipboard")
		require.NotContains(t, footer, "tok/s")
	})

	t.Run("formatSessionOutputRate rejects non-positive and non-finite", func(t *testing.T) {
		for _, v := range []float64{0, -0.01, math.NaN(), math.Inf(1), math.Inf(-1)} {
			require.Empty(t, formatSessionOutputRate(v))
		}
		require.Equal(t, "18.4 tok/s", formatSessionOutputRate(18.4))
	})

	t.Run("nil renderer accessors are safe", func(t *testing.T) {
		var nilR *Renderer
		nilR.SetSessionOutputRate("", 18.4)
		require.Zero(t, nilR.SessionOutputRate(""))
	})
}

func TestSessionOutputRateReducer(t *testing.T) {
	res := (&Reducer{}).Reduce(SessionRateUpdatedMsg{RunID: "r1", Rate: 18.4})
	require.NotNil(t, res.SessionOutputRate)
	require.Equal(t, 18.4, *res.SessionOutputRate)
	require.Empty(t, res.SessionOutputRateAgent)

	for _, rate := range []float64{0, -1, math.NaN(), math.Inf(-1)} {
		res := (&Reducer{}).Reduce(SessionRateUpdatedMsg{RunID: "r1", Rate: rate})
		require.Nil(t, res.SessionOutputRate, "rate %v", rate)
	}

	sub := (&Reducer{}).Reduce(SubagentRateUpdatedMsg{AgentID: "subagent-x", RunID: "r1", Rate: 42})
	require.NotNil(t, sub.SessionOutputRate)
	require.Equal(t, 42.0, *sub.SessionOutputRate)
	require.Equal(t, "subagent-x", sub.SessionOutputRateAgent)
	// A subagent reading without its agent cannot be routed anywhere.
	require.Nil(t, (&Reducer{}).Reduce(SubagentRateUpdatedMsg{RunID: "r1", Rate: 42}).SessionOutputRate)
	require.Nil(t, (&Reducer{}).Reduce(SubagentRateUpdatedMsg{AgentID: "subagent-x", Rate: 0}).SessionOutputRate)
}

// Every LLM request is streamed, and the answer must appear as it arrives
// rather than all at once when the run ends. Each chunk emits a live frame
// carrying the FULL accumulated text so the renderer redraws one block in
// place; RunEnded seals that same block with the Final frame.
func TestReducerStreamsAssistantAndFinalizesOnRunEnd(t *testing.T) {
	var r Reducer
	_ = r.Reduce(RunStartedMsg{RunID: "r1"})
	got := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindAssistant,
		Content: "hello",
	}}).Frames
	if len(got) != 1 || got[0].Kind != FrameAssistant || got[0].Content != "hello" || got[0].Final {
		t.Fatalf("first chunk must stream as a live assistant frame, got %#v", got)
	}
	got = r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindAssistant,
		Content: "world",
	}}).Frames
	if len(got) != 1 || got[0].Content != "helloworld" || got[0].Final {
		t.Fatalf("later chunks must carry the full accumulated text, not the delta: %#v", got)
	}
	if got[0].RunID != "r1" {
		t.Fatalf("live assistant frame must carry its run id: %#v", got[0])
	}
	ev := r.Reduce(RunEndedMsg{RunID: "r1", WorkedDuration: 2 * time.Minute})
	if len(ev.Frames) != 1 {
		t.Fatalf("expected only assistant frame (worked status moved to WorkedStatus field), got %#v", ev.Frames)
	}
	if ev.Frames[0].Content != "helloworld" || !ev.Frames[0].Final {
		t.Fatalf("unexpected final assistant frame: %#v", ev.Frames[0])
	}
	if !strings.HasPrefix(ev.WorkedStatus, "Worked for 2m 00s ") || !workedCompletionSuffix.MatchString(ev.WorkedStatus) {
		t.Fatalf("worked status = %q, want the run's own duration and completion time", ev.WorkedStatus)
	}
}

// The live frames and the sealing frame must land on ONE block: the view model
// coalesces consecutive live frames of the same kind and lets the Final frame
// replace the live one, so a streamed answer does not stack one block per token.
func TestViewModelCoalescesStreamedAssistantIntoOneBlock(t *testing.T) {
	var vm viewModel
	vm.append(Frame{Kind: FrameAssistant, Content: "hel"})
	vm.append(Frame{Kind: FrameAssistant, Content: "hello"})
	vm.append(Frame{Kind: FrameAssistant, Content: "hello world"})
	if len(vm.blocks) != 1 {
		t.Fatalf("streamed answer stacked %d blocks, want 1", len(vm.blocks))
	}
	vm.append(Frame{Kind: FrameAssistant, Content: "hello world", Final: true})
	if len(vm.blocks) != 1 || !vm.blocks[0].frame.Final {
		t.Fatalf("sealing frame must replace the live block, got %d blocks: %#v", len(vm.blocks), vm.blocks[0].frame)
	}
	// Text resumed after an interleaved tool call is a new block, not a
	// continuation of the answer that was already sealed before the tool.
	vm.append(Frame{Kind: FrameTool, Content: "ran something"})
	vm.append(Frame{Kind: FrameAssistant, Content: "and now the rest"})
	if len(vm.blocks) != 3 {
		t.Fatalf("post-tool answer must start its own block, got %d", len(vm.blocks))
	}
}

func TestReducerAccumulatesLiveShellOutputInRunningFrame(t *testing.T) {
	var r Reducer
	base := Message{
		Kind:            MsgKindTool,
		StepID:          "shell-live",
		ToolName:        "shell",
		Summary:         "running test command",
		ToolMeta:        tool.ToolMeta{ToolName: "shell", Status: "running"},
		ToolPhase:       event.RunEventToolOutputDelta,
		ToolOutputDelta: true,
	}
	base.Content = "first\r\n"
	first := r.Reduce(NewMessageMsg{Msg: base}).Frames
	if len(first) != 1 || first[0].Content != "first" || !first[0].StreamingOutput {
		t.Fatalf("unexpected first live frame: %#v", first)
	}

	base.Content = "second\n"
	second := r.Reduce(NewMessageMsg{Msg: base}).Frames
	if len(second) != 1 || second[0].Content != "first\nsecond" || !second[0].StreamingOutput {
		t.Fatalf("unexpected accumulated live frame: %#v", second)
	}

	completed := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:      MsgKindTool,
		StepID:    "shell-live",
		ToolName:  "shell",
		Content:   "final result",
		ToolMeta:  tool.ToolMeta{ToolName: "shell", Status: "completed"},
		ToolPhase: event.RunEventToolCompleted,
	}}).Frames
	if len(completed) != 1 || completed[0].Content != "final result" || completed[0].StreamingOutput {
		t.Fatalf("completion did not replace live output: %#v", completed)
	}
}

// workedCompletionSuffix matches the " HH:MM" the closing line ends with.
// The minute is read off the wall clock at format time, so assertions pin the
// shape, not the value.
var workedCompletionSuffix = regexp.MustCompile(`\d{2}:\d{2}$`)

func TestReducerAppendsCountersToWorkedStatus(t *testing.T) {
	tracker := NewTracker()
	var r Reducer
	r.WithTracker(tracker)
	_ = r.Reduce(RunStartedMsg{RunID: "r1"})
	tracker.ObserveAgent("agent-1", "", time.Time{})
	tracker.ObserveToolStep("", "read-1", "read_file", "")
	tracker.ObserveUsageDelta("r1", 1500, 300)
	tracker.ObservePlanProgress(1, 2)
	_ = r.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindTool, StepID: "read-1"}})
	_ = r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindAssistant,
		Content: "done",
	}})
	ev := r.Reduce(RunEndedMsg{
		RunID:          "r1",
		WorkedDuration: 62 * time.Second,
		InputTokens:    1500,
		OutputTokens:   300,
	})
	if len(ev.Frames) != 1 {
		t.Fatalf("expected assistant frame, got %#v", ev.Frames)
	}
	got := ev.WorkedStatus
	if !strings.HasPrefix(got, "Worked for 1m 02s ☑1/2 ") || !workedCompletionSuffix.MatchString(got) {
		t.Fatalf("unexpected worked status: %q", ev.WorkedStatus)
	}
}

// The run's "Worked for" line says nothing about the first-token wait,
// measured or not: the terminal shows the figure nowhere, so the closing line
// reports the duration, counters and clock alone. The tracker still records
// the measurement — the persisted run line and the web surface read it.
func TestReducerWorkedStatusOmitsFirstToken(t *testing.T) {
	tracker := NewTracker()
	var r Reducer
	r.WithTracker(tracker)
	_ = r.Reduce(RunStartedMsg{RunID: "r1"})
	_ = r.Reduce(FirstTokenMsg{RunID: "r1", Wait: 1200 * time.Millisecond})
	ev := r.Reduce(RunEndedMsg{RunID: "r1", WorkedDuration: 12 * time.Second})
	if strings.Contains(ev.WorkedStatus, "first token") {
		t.Fatalf("worked status = %q, want no first-token segment", ev.WorkedStatus)
	}
	if !strings.HasPrefix(ev.WorkedStatus, "Worked for 12s ") || !workedCompletionSuffix.MatchString(ev.WorkedStatus) {
		t.Fatalf("worked status = %q, want the duration and completion clock alone", ev.WorkedStatus)
	}
	if got := tracker.SnapshotRun("r1").FirstToken; got != 1200*time.Millisecond {
		t.Fatalf("first token = %v, want the measured 1.2s kept on the tracker", got)
	}
}

// The wait is kept once per run: a continuation past an approval reports the
// same run again with a later, shorter wait, and that must not overwrite the
// first — the same rule the store applies to the persisted value.
func TestFirstTokenIsKeptOncePerRun(t *testing.T) {
	tracker := NewTracker()
	var r Reducer
	r.WithTracker(tracker)
	_ = r.Reduce(RunStartedMsg{RunID: "r1"})
	_ = r.Reduce(FirstTokenMsg{RunID: "r1", Wait: 1200 * time.Millisecond})
	_ = r.Reduce(FirstTokenMsg{RunID: "r1", Wait: 300 * time.Millisecond})
	if got := tracker.SnapshotRun("r1").FirstToken; got != 1200*time.Millisecond {
		t.Fatalf("first token = %v, want the first measured 1.2s", got)
	}
}

// A subagent execution's own first-token wait no longer closes that subagent's
// view — the segment is gone from the terminal's worked-for lines — but the
// wait still lands on its tally, and a wait that names no agent keeps writing
// the run's, never an agent's.
func TestSubagentWorkedFrameOmitsFirstToken(t *testing.T) {
	tracker := NewTracker()
	r := (&Reducer{}).WithTracker(tracker)
	tracker.ObserveAgent("task-ft-2", "exec-ft-2", time.Now().Add(-5*time.Second))
	_ = r.Reduce(FirstTokenMsg{AgentID: "task-ft-2", Wait: 950 * time.Millisecond})
	frames := r.subagentWorkedFrames("task-ft-2")
	if len(frames) != 1 {
		t.Fatalf("worked frames = %#v, want the closing line alone", frames)
	}
	if strings.Contains(frames[0].Title, "first token") {
		t.Fatalf("worked title = %q, want no first-token segment", frames[0].Title)
	}
	if snap, ok := tracker.SnapshotAgentRun("task-ft-2"); !ok || snap.Counters.FirstToken != 950*time.Millisecond {
		t.Fatalf("agent counters = %+v, want the wait on that agent's tally", snap)
	}
	// The conversation's own wait stays off every agent's tally.
	_ = r.Reduce(RunStartedMsg{RunID: "r2"})
	_ = r.Reduce(FirstTokenMsg{RunID: "r2", Wait: 700 * time.Millisecond})
	if snap, _ := tracker.SnapshotAgentRun("task-ft-2"); snap.Counters.FirstToken != 950*time.Millisecond {
		t.Fatalf("agent counters after the run's own wait = %+v, must keep the agent's 0.9s", snap)
	}
}

// A turn the user interrupted still worked for as long as it ran, and its
// transcript still needs the boundary that says so. The old rule showed the
// line only for a normally completed turn, which left an interrupted one
// running into whatever came next.
func TestReducerShowsWorkedStatusForInterruptedToolRun(t *testing.T) {
	var r Reducer
	_ = r.Reduce(RunStartedMsg{RunID: "r1"})
	_ = r.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindTool, StepID: "read-1"}})
	_ = r.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "partial"}})
	ev := r.Reduce(RunEndedMsg{RunID: "r1", WorkedDuration: 2 * time.Minute})
	if !strings.HasPrefix(ev.WorkedStatus, "Worked for 2m 00s ") || !workedCompletionSuffix.MatchString(ev.WorkedStatus) {
		t.Fatalf("interrupted turn = %q, want it closed by its own worked status and completion time", ev.WorkedStatus)
	}
}

// The old rule hid the line for any turn of 60 seconds or less, which is most
// of them. A quick turn is now closed exactly like a long one, counters and all.
func TestReducerShowsWorkedStatusForShortRun(t *testing.T) {
	tracker := NewTracker()
	var r Reducer
	r.WithTracker(tracker)
	_ = r.Reduce(RunStartedMsg{RunID: "r1"})
	tracker.ObserveToolStep("", "read-1", "read_file", "")
	tracker.ObserveUsageDelta("r1", 1200, 80)
	ev := r.Reduce(RunEndedMsg{RunID: "r1", WorkedDuration: 2 * time.Second, InputTokens: 1200, OutputTokens: 80})
	got := ev.WorkedStatus
	if !strings.HasPrefix(got, "Worked for 2s ") || !workedCompletionSuffix.MatchString(got) {
		t.Fatalf("short turn = %q", ev.WorkedStatus)
	}
}

// The completion minute is the local wall clock at format time, HH:MM.
func TestWorkedCompletionTimeFormatsLocalHourMinute(t *testing.T) {
	if got := workedCompletionTime(time.Date(2026, 9, 18, 11, 35, 12, 0, time.Local)); got != "11:35" {
		t.Fatalf("workedCompletionTime() = %q, want 11:35", got)
	}
}

// A failure ends a run too, and reports the same figures.
func TestReducerShowsWorkedStatusForFailedRun(t *testing.T) {
	var r Reducer
	_ = r.Reduce(RunStartedMsg{RunID: "r1"})
	ev := r.Reduce(RunEndedMsg{RunID: "r1", WorkedDuration: 3 * time.Second, Error: "provider rejected max_tokens"})
	if !strings.HasPrefix(ev.WorkedStatus, "Worked for 3s ") || !workedCompletionSuffix.MatchString(ev.WorkedStatus) {
		t.Fatalf("failed turn = %q, want it closed by its own worked status and completion time", ev.WorkedStatus)
	}
}

func TestReducerFoldsRuntimeUsageDeltaBeforeRunEnd(t *testing.T) {
	tracker := NewTracker()
	var r Reducer
	r.WithTracker(tracker)

	_ = r.Reduce(RunStartedMsg{RunID: "r1"})
	out := r.Reduce(TokenUsageDeltaMsg{RunID: "r1", InputTokens: 1499, OutputTokens: 84})
	if len(out.Frames) != 0 {
		t.Fatalf("usage delta should not render frames, got %#v", out.Frames)
	}

	snap := tracker.SnapshotSession()
	if snap.InputTokens != 1499 || snap.OutputTokens != 84 {
		t.Fatalf("tracker snapshot = %+v, want input=1499 output=84", snap)
	}

	_ = r.Reduce(RunEndedMsg{RunID: "r1", InputTokens: 1499, OutputTokens: 84})
	snap = tracker.SnapshotSession()
	if snap.InputTokens != 1499 || snap.OutputTokens != 84 {
		t.Fatalf("run end should not double count usage, got %+v", snap)
	}
}

func TestReducerBuffersAssistantChunksVerbatim(t *testing.T) {
	var r Reducer
	_ = r.Reduce(RunStartedMsg{RunID: "r1"})
	_ = r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindAssistant,
		Content: "Hello",
	}})
	_ = r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindAssistant,
		Content: "!\r\nSecond line",
	}})
	got := r.Reduce(RunEndedMsg{RunID: "r1"}).Frames
	if len(got) == 0 || got[0].Kind != FrameAssistant {
		t.Fatalf("expected final assistant frame, got %#v", got)
	}
	if got[0].Content != "Hello!\nSecond line" {
		t.Fatalf("unexpected buffered assistant content: %q", got[0].Content)
	}
}

func TestReducerStreamsReasoningIncrementallyThenFinalizes(t *testing.T) {
	var r Reducer
	_ = r.Reduce(RunStartedMsg{RunID: "r1"})

	first := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindReasoning,
		Content: "**Reviewing",
	}}).Frames
	if len(first) != 1 || first[0].Kind != FrameThinking {
		t.Fatalf("expected incremental thinking frame, got %#v", first)
	}
	if first[0].Final {
		t.Fatalf("incremental thinking frame must not be final: %#v", first[0])
	}
	if first[0].Content != "**Reviewing" {
		t.Fatalf("first thinking content = %q", first[0].Content)
	}

	second := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindReasoning,
		Content: " tool functionality**",
	}}).Frames
	if len(second) != 1 || second[0].Kind != FrameThinking {
		t.Fatalf("expected second incremental thinking frame, got %#v", second)
	}
	// Streaming frames carry the full accumulated reasoning (not just the
	// delta) so the renderer re-wraps and redraws the whole block. Passing
	// only the delta makes token-level streaming print one fragment per line.
	if second[0].Content != "**Reviewing tool functionality**" {
		t.Fatalf("second thinking content = %q", second[0].Content)
	}

	final := r.Reduce(RunEndedMsg{RunID: "r1", WorkedDuration: time.Second}).Frames
	if len(final) == 0 || final[0].Kind != FrameThinking || !final[0].Final {
		t.Fatalf("run end must finalize streamed reasoning, got %#v", final)
	}
	if final[0].Content != "**Reviewing tool functionality**" {
		t.Fatalf("final thinking content = %q", final[0].Content)
	}
}

func TestReducerFinalizesReasoningOnReasoningDone(t *testing.T) {
	var r Reducer
	_ = r.Reduce(RunStartedMsg{RunID: "r1"})
	_ = r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindReasoning,
		Content: "Need another tool pass.",
	}})

	done := r.Reduce(ReasoningDoneMsg{}).Frames
	if len(done) != 1 || done[0].Kind != FrameThinking || !done[0].Final {
		t.Fatalf("reasoning done must finalize thinking, got %#v", done)
	}
	if done[0].Content != "Need another tool pass." {
		t.Fatalf("final thinking content = %q", done[0].Content)
	}

	runEnd := r.Reduce(RunEndedMsg{RunID: "r1"}).Frames
	for _, frame := range runEnd {
		if frame.Kind == FrameThinking {
			t.Fatalf("run end must not duplicate reasoning after done, got %#v", runEnd)
		}
	}
}

func TestReducerSealsAssistantBlockOnAssistantDone(t *testing.T) {
	var r Reducer
	_ = r.Reduce(RunStartedMsg{RunID: "r1"})
	streaming := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindAssistant,
		Content: "First block.",
	}}).Frames
	if len(streaming) != 1 || streaming[0].Kind != FrameAssistant || streaming[0].Final {
		t.Fatalf("expected a live streaming assistant frame, got %#v", streaming)
	}

	done := r.Reduce(AssistantDoneMsg{}).Frames
	if len(done) != 1 || done[0].Kind != FrameAssistant || !done[0].Final {
		t.Fatalf("assistant done must seal the streamed block, got %#v", done)
	}
	if done[0].Content != "First block." {
		t.Fatalf("sealed content = %q", done[0].Content)
	}

	next := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindAssistant,
		Content: "Second block.",
	}}).Frames
	if len(next) != 1 || next[0].Kind != FrameAssistant || next[0].Final {
		t.Fatalf("text after the seal must open a new streamed block, got %#v", next)
	}
	if next[0].Content != "Second block." {
		t.Fatalf("second block must restart from its own text, got %q", next[0].Content)
	}

	runEnd := r.Reduce(RunEndedMsg{RunID: "r1"}).Frames
	assistantFrames := 0
	for _, frame := range runEnd {
		if frame.Kind != FrameAssistant {
			continue
		}
		assistantFrames++
		if !frame.Final || frame.Content != "Second block." {
			t.Fatalf("run end must finalize only the second block, got %#v", frame)
		}
	}
	if assistantFrames != 1 {
		t.Fatalf("run end produced %d assistant frames, want exactly the second block: %#v", assistantFrames, runEnd)
	}
}

func TestReducerReasoningFramesDoNotCarrySyntheticTitle(t *testing.T) {
	var r Reducer
	_ = r.Reduce(RunStartedMsg{RunID: "r1"})

	first := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindReasoning,
		Content: "Reviewing internal/tui/reducer.go.",
	}})
	if len(first.Frames) != 1 || first.Frames[0].Kind != FrameThinking {
		t.Fatalf("expected thinking frame, got %#v", first.Frames)
	}
	if first.Frames[0].Title != "" {
		t.Fatalf("thinking frame must not carry synthetic title: %#v", first.Frames[0])
	}
}

func TestReducerStreamResetClearsAssistantBuffer(t *testing.T) {
	var r Reducer
	_ = r.Reduce(RunStartedMsg{RunID: "r1"})
	_ = r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindAssistant,
		Content: "draft",
	}})
	_ = r.Reduce(StreamResetMsg{})
	got := r.Reduce(RunEndedMsg{RunID: "r1"}).Frames
	if len(got) != 0 {
		t.Fatalf("unexpected frames after reset: %#v", got)
	}
}

func TestReducerSuppressesInternalStatusEvents(t *testing.T) {
	var r Reducer
	if out := r.Reduce(TokenBudgetUpdatedMsg{Model: "gpt-5"}); len(out.Frames) != 0 {
		t.Fatalf("expected no token budget frames, got %#v", out.Frames)
	}
}

func TestReducerContextCompactedEmitsBanner(t *testing.T) {
	var r Reducer
	out := r.Reduce(ContextCompactedMsg{Payload: event.ContextCompactedPayload{
		CompactionID: "c1", Trigger: "auto", Strategy: "remote_v2", SummarySource: "remote_compaction",
		Reason: "context budget", BoundaryID: "window-3", WindowNumber: 3,
		ReplacedItems: 12, TokensBefore: 182_400, TokensAfter: 64_000,
		Summary:  "# Context Checkpoint\n\n- kept the plan",
		Duration: "14.2s",
	}})
	if len(out.Frames) != 1 {
		t.Fatalf("want one remote compact frame, got %d: %#v", len(out.Frames), out.Frames)
	}
	f := out.Frames[0]
	if f.Kind != FrameMemoryCompact || !f.Final || f.StepID != "compact-c1" || f.Title != compactTitleDone {
		t.Fatalf("frame = %#v", f)
	}
	if f.Summary != "182.4k → 64k tokens (−64%) 14s" {
		t.Errorf("Summary = %q", f.Summary)
	}
	// The body is the checkpoint alone; debug fields stay out of the transcript.
	if f.Content != "# Context Checkpoint\n\n- kept the plan" {
		t.Errorf("Content = %q, want the checkpoint summary verbatim", f.Content)
	}
}

// TestReducerCompactionCardFollowsItsLifecycle pins the one card a
// compaction draws: started with its size, advancing with each report, and
// replaced in place by how it ended.
func TestReducerCompactionCardFollowsItsLifecycle(t *testing.T) {
	var r Reducer
	started := r.Reduce(ContextCompactingMsg{CompactionID: "c1", Trigger: "auto", TokensBefore: 182_400})
	if len(started.Frames) != 1 {
		t.Fatalf("started frames = %#v", started.Frames)
	}
	f := started.Frames[0]
	if f.Kind != FrameMemoryCompact || f.Final || f.StepID != "compact-c1" || f.Title != compactTitleRunning || f.Summary != "starting 182.4k tokens" || f.Progress != 0 {
		t.Fatalf("running frame = %#v", f)
	}
	if started.ComposerTokenStats != nil {
		t.Fatal("a starting compaction must leave the footer alone, not read it as 0% left")
	}
	progress := r.Reduce(ContextCompactProgressMsg{CompactionID: "c1", Percent: 42, Phase: event.CompactPhaseSummarizing})
	if len(progress.Frames) != 1 || progress.Frames[0].Progress != 42 || progress.Frames[0].Summary != "summarizing 182.4k tokens" || progress.Frames[0].StepID != "compact-c1" {
		t.Fatalf("progress frames = %#v", progress.Frames)
	}
	saving := r.Reduce(ContextCompactProgressMsg{CompactionID: "c1", Percent: 95, Phase: event.CompactPhaseSaving})
	if saving.Frames[0].Summary != "saving checkpoint 182.4k tokens" {
		t.Fatalf("saving frame = %#v", saving.Frames[0])
	}
	done := r.Reduce(ContextCompactedMsg{Payload: event.ContextCompactedPayload{CompactionID: "c1", Strategy: "local", TokensBefore: 182_400, TokensAfter: 12_300}})
	if len(done.Frames) != 2 || done.Frames[0].StepID != "compact-c1" || !done.Frames[0].Final {
		t.Fatalf("done frames = %#v", done.Frames)
	}
	if done.Frames[1].Kind != FrameSystem || done.Frames[1].Content != assembly.WarningMessage {
		t.Fatalf("local compact warning=%#v", done.Frames[1])
	}
	if len(r.compactions) != 0 {
		t.Fatal("a finished compaction's card state must be released")
	}
}

func TestReducerCompactionFailureAndCancellation(t *testing.T) {
	var r Reducer
	r.Reduce(ContextCompactingMsg{CompactionID: "c1"})
	out := r.Reduce(ContextCompactFailedMsg{CompactionID: "c1", Error: "provider unavailable"})
	f := out.Frames[0]
	if f.Kind != FrameMemoryCompact || !f.Final || f.StepID != "compact-c1" || f.Title != compactTitleFailed || f.Content != "provider unavailable" {
		t.Fatalf("failed compact frame=%#v", f)
	}
	r.Reduce(ContextCompactingMsg{CompactionID: "c2"})
	out = r.Reduce(ContextCompactFailedMsg{CompactionID: "c2", Cancelled: true})
	if f := out.Frames[0]; f.Title != compactTitleCancelled || f.Content != "" || !f.Final {
		t.Fatalf("cancelled compact frame=%#v", f)
	}
}

// TestReducerSubagentCompactionStaysInItsView pins that a subagent's
// compaction card names the subagent, which routes it to that view.
func TestReducerSubagentCompactionStaysInItsView(t *testing.T) {
	var r Reducer
	for _, msg := range []any{
		ContextCompactingMsg{CompactionID: "c1", AgentID: "explorer-1"},
		ContextCompactProgressMsg{CompactionID: "c1", AgentID: "explorer-1", Percent: 10},
		ContextCompactedMsg{Payload: event.ContextCompactedPayload{CompactionID: "c1", AgentID: "explorer-1"}},
	} {
		for _, f := range r.Reduce(msg).Frames {
			if f.AgentID != "explorer-1" {
				t.Fatalf("%T drew %#v outside the subagent's view", msg, f)
			}
		}
	}
}

func TestReducerContextCompactedFlushesAssistantFirst(t *testing.T) {
	var r Reducer
	r.Reduce(RunStartedMsg{RunID: "r1"})
	r.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "thinking..."}})
	out := r.Reduce(ContextCompactedMsg{Payload: event.ContextCompactedPayload{CompactionID: "c1", ReplacedItems: 3, TokensBefore: 100, TokensAfter: 40, Duration: "50ms"}})
	if len(out.Frames) != 2 {
		t.Fatalf("want assistant flush and compact frames, got %d: %#v", len(out.Frames), out.Frames)
	}
	if out.Frames[0].Kind != FrameAssistant {
		t.Fatalf("first frame must be FrameAssistant, got %v", out.Frames[0].Kind)
	}
	if out.Frames[1].Kind != FrameMemoryCompact {
		t.Fatalf("second frame must be FrameMemoryCompact, got %v", out.Frames[1].Kind)
	}
}

func TestReducerFlushesReasoningBeforeAssistant(t *testing.T) {
	var r Reducer
	_ = r.Reduce(RunStartedMsg{RunID: "r1"})
	_ = r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindReasoning,
		Content: "I need to fix all the return statements.",
	}})
	assistantStart := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindAssistant,
		Content: "done",
	}}).Frames
	// Reasoning is sealed first, then the answer starts streaming in the same
	// batch: the thinking block closes before the answer block opens.
	if len(assistantStart) != 2 || assistantStart[0].Kind != FrameThinking || !assistantStart[0].Final {
		t.Fatalf("assistant start must finalize reasoning, got %#v", assistantStart)
	}
	if assistantStart[1].Kind != FrameAssistant || assistantStart[1].Content != "done" || assistantStart[1].Final {
		t.Fatalf("assistant start must also stream the first chunk, got %#v", assistantStart[1])
	}
	got := r.Reduce(RunEndedMsg{RunID: "r1", WorkedDuration: 4 * time.Second}).Frames
	if len(got) < 1 {
		t.Fatalf("expected assistant frame, got %#v", got)
	}
	if got[0].Kind != FrameAssistant {
		t.Fatalf("first frame kind=%v want FrameAssistant", got[0].Kind)
	}
	if assistantStart[0].Title != "" {
		t.Fatalf("assistant-start thinking frame must not carry synthetic title: %#v", assistantStart[0])
	}
}

func TestReducerSealsAgentTextWhenReasoningStarts(t *testing.T) {
	var r Reducer
	_ = r.Reduce(RunStartedMsg{RunID: "r1"})
	_ = r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindAssistant,
		Content: "step one.",
		AgentID: "task-r",
	}})
	thinkingStart := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindReasoning,
		Content: "think",
		AgentID: "task-r",
	}}).Frames
	// A block of one kind ends when a block of the other kind starts, in
	// either direction: the reasoning that follows text seals that text as a
	// final frame, the way reasoning is sealed when text starts.
	if len(thinkingStart) != 2 || thinkingStart[0].Kind != FrameAssistant ||
		!thinkingStart[0].Final || thinkingStart[0].Content != "step one." {
		t.Fatalf("reasoning start must seal the streamed text, got %#v", thinkingStart)
	}
	if thinkingStart[1].Kind != FrameThinking || thinkingStart[1].Final {
		t.Fatalf("reasoning start must stream its own block live, got %#v", thinkingStart[1])
	}
	next := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindAssistant,
		Content: "step two.",
		AgentID: "task-r",
	}}).Frames
	if len(next) != 2 || next[0].Kind != FrameThinking || !next[0].Final {
		t.Fatalf("text after thinking must seal the thinking block, got %#v", next)
	}
	if next[1].Kind != FrameAssistant || next[1].Content != "step two." || next[1].Final {
		t.Fatalf("the next text block must start from empty, not repeat what came before: %#v", next[1])
	}
}

func TestReducerMapsToolAndErrorMessages(t *testing.T) {
	var r Reducer
	tool := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:     MsgKindTool,
		StepID:   "call-123",
		ToolName: "shell",
		Content:  "done",
	}}).Frames
	if len(tool) != 1 || tool[0].Kind != FrameTool || tool[0].Title != "shell" {
		t.Fatalf("unexpected tool frame: %#v", tool)
	}
	if tool[0].StepID != "call-123" {
		t.Fatalf("tool StepID = %q, want call-123", tool[0].StepID)
	}
	errFrame := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindError,
		Content: "failed",
	}}).Frames
	if len(errFrame) != 1 || errFrame[0].Kind != FrameError {
		t.Fatalf("unexpected error frame: %#v", errFrame)
	}
}

// The executor's duration is the batch's wall clock on a multi-task card's
// header; a single dispatched task carries its own final elapsed on its row,
// so its header does not repeat one.
func TestReducerFanoutCompletionPreservesExecutorDuration(t *testing.T) {
	input := map[string]any{"tasks": []any{
		map[string]any{"prompt": "inspect durations", "subagent_type": "explore"},
		map[string]any{"prompt": "inspect the renderer", "subagent_type": "explore"},
	}}
	var r Reducer
	start := r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fanout-duration", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_fanout", Input: input,
	})}).Frames
	if len(start) != 1 || start[0].Kind != FrameFanout || start[0].Duration != 0 {
		t.Fatalf("unexpected fanout start: %#v", start)
	}

	completed := r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fanout-duration", tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: "subagent_fanout", Input: input,
		Output:   map[string]any{"output": `{"results":[{"index":0,"ok":true},{"index":1,"ok":true}]}`},
		Duration: 1750 * time.Millisecond,
	})}).Frames
	if len(completed) != 1 || completed[0].Kind != FrameFanout {
		t.Fatalf("unexpected fanout completion: %#v", completed)
	}
	if completed[0].Duration != 1750*time.Millisecond {
		t.Fatalf("duration=%s want 1.75s", completed[0].Duration)
	}
}

// A dispatch that failed leaves its tasks waiting — no subagent ever spawned to
// report an end — and the card must report the failure the run recorded. Live
// reduces a started message and then the completion; a replay reduces the
// completed row alone. Both arrival orders have to settle the waiting task the
// same way, or the same conversation shows a failure after a resume that the
// live surface never painted (or the reverse).
func TestReducerFanoutFailedDispatchSettlesWaitingTasksBothOrders(t *testing.T) {
	input := map[string]any{"task": "verify the diff quickly"}
	const why = "unknown tool \"subagent_run\""
	newStarted := func() Message {
		return subagentStepMessage("fanout-fail", tool.StepEvent{
			Kind: tool.StepKindToolStarted, ToolName: "subagent_run", Input: input,
		})
	}
	completed := subagentStepMessage("fanout-fail", tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: "subagent_run", Input: input, Error: why,
	})

	// Live order: started, then the failed completion.
	var live Reducer
	live.Reduce(NewMessageMsg{Msg: newStarted()})
	got := live.Reduce(NewMessageMsg{Msg: completed}).Frames
	if len(got) != 1 || got[0].Kind != FrameFanout {
		t.Fatalf("live completion frames=%#v", got)
	}
	if s := got[0].Summary; s != "Failed to run 1 fork task" {
		t.Fatalf("live summary = %q, want the dispatch failure reported", s)
	}
	if got[0].FanoutCallError != why {
		t.Fatalf("live call error = %q, want %q", got[0].FanoutCallError, why)
	}
	if strings.Contains(got[0].Content, why) {
		t.Fatalf("the call's failure must not be copied onto the task rows: %q", got[0].Content)
	}

	// Replay order: the completed row alone.
	var replay Reducer
	got = replay.Reduce(NewMessageMsg{Msg: completed}).Frames
	if len(got) != 1 || got[0].Kind != FrameFanout {
		t.Fatalf("replay frames=%#v", got)
	}
	if got[0].Summary != "Failed to run 1 fork task" {
		t.Fatalf("replay summary = %q, want the same card live drew", got[0].Summary)
	}
	if liveSummary := liveSummaryOf(t, &live, "fanout-fail"); liveSummary != got[0].Summary {
		t.Fatalf("live summary %q != replay summary %q", liveSummary, got[0].Summary)
	}
}

func liveSummaryOf(t *testing.T, r *Reducer, stepID string) string {
	t.Helper()
	fs := r.findFanoutByStepID(stepID)
	if fs == nil {
		t.Fatal("fanout state missing")
	}
	return fanoutCardHeader(fs)
}

func TestReducerKeepsRunningToolFramesVisible(t *testing.T) {
	var r Reducer
	got := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:     MsgKindTool,
		StepID:   "call-fanout",
		ToolName: "subagent_fanout",
		Summary:  "running subagent_fanout",
	}}).Frames
	if len(got) != 1 {
		t.Fatalf("expected one running tool frame, got %#v", got)
	}
	if got[0].Kind != FrameTool || got[0].Title != "subagent_fanout" {
		t.Fatalf("unexpected running tool frame: %#v", got[0])
	}
	if got[0].Summary != "running subagent_fanout" {
		t.Fatalf("running tool summary = %q, want running subagent_fanout", got[0].Summary)
	}
}

func TestReducerSubagentSpawnedAddsRosterRow(t *testing.T) {
	var r Reducer
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID:   "task-1",
		AgentType: "verification",
		TaskID:    "task-1",
	})
	snap := r.AgentRosterSnapshot()
	if len(snap.Rows) != 1 {
		t.Fatalf("expected one roster row, got %#v", snap.Rows)
	}
	if snap.Rows[0].ID != "task-1" || snap.Rows[0].Status != "running" {
		t.Fatalf("unexpected roster row: %#v", snap.Rows[0])
	}
}

func TestReducerSubagentContinueKeepsRepeatedPromptPerExecution(t *testing.T) {
	r := &Reducer{}
	first := r.Reduce(SubagentSpawnedMsg{AgentID: "task-1", TaskID: "task-1", Task: "check again", ExecutionID: "exec-1"})
	duplicate := r.Reduce(SubagentSpawnedMsg{AgentID: "task-1", TaskID: "task-1", Task: "check again", ExecutionID: "exec-1"})
	_ = r.Reduce(SubagentEndedMsg{AgentID: "task-1", TaskID: "task-1", Status: "done", ExecutionID: "exec-1"})
	continued := r.Reduce(SubagentSpawnedMsg{AgentID: "task-1", TaskID: "task-1", Task: "check again", ExecutionID: "exec-2"})
	if len(first.Frames) != 2 || len(continued.Frames) != 2 {
		t.Fatalf("frame counts first=%d continued=%d", len(first.Frames), len(continued.Frames))
	}
	// The duplicate spawn repeats no prompt; it re-emits the card it already
	// opened, which replaces that block in place rather than adding one.
	if len(duplicate.Frames) != 1 || duplicate.Frames[0].Kind != FrameFanout {
		t.Fatalf("duplicate spawn frames = %#v, want just the card it already opened", duplicate.Frames)
	}
	if duplicate.Frames[0].StepID != first.Frames[len(first.Frames)-1].StepID {
		t.Fatalf("duplicate spawn opened a second card: %#v", duplicate.Frames)
	}
	if continued.Frames[0].Kind != FrameUser || continued.Frames[0].Content != "check again" {
		t.Fatalf("continued prompt frame = %+v", continued.Frames[0])
	}
}

func TestReducerCountsToolStepOnceAcrossLifecycleMessages(t *testing.T) {
	tracker := NewTracker()
	var r Reducer
	r.WithTracker(tracker)
	for _, content := range []string{"running git status", "awaiting approval", "ran git status"} {
		_ = r.Reduce(NewMessageMsg{Msg: Message{
			Kind:     MsgKindTool,
			StepID:   "call-git-status",
			ToolName: "shell",
			Content:  content,
		}})
	}
	if got := tracker.SnapshotSession().Tools; got != 1 {
		t.Fatalf("expected one logical tool call, got %d", got)
	}
}

func TestReducerFlushesAssistantBufferBeforeToolFrame(t *testing.T) {
	var r Reducer
	_ = r.Reduce(RunStartedMsg{RunID: "r1"})
	_ = r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindAssistant,
		Content: "Now let me check whether there are other new files to include:",
	}})
	got := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:     MsgKindTool,
		ToolName: "shell",
		Content:  "clean",
	}}).Frames
	if len(got) != 2 {
		t.Fatalf("expected buffered assistant frame followed by tool frame, got %#v", got)
	}
	if got[0].Kind != FrameAssistant || got[0].Content != "Now let me check whether there are other new files to include:" || !got[0].Final {
		t.Fatalf("unexpected leading assistant frame: %#v", got[0])
	}
	if got[1].Kind != FrameTool || got[1].Title != "shell" {
		t.Fatalf("unexpected trailing tool frame: %#v", got[1])
	}

	// Continued assistant text after a tool call should buffer fresh and
	// flush at RunEnded without re-emitting the prior text.
	_ = r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindAssistant,
		Content: "Continue output",
	}})
	end := r.Reduce(RunEndedMsg{RunID: "r1"}).Frames
	if len(end) == 0 || end[0].Kind != FrameAssistant || end[0].Content != "Continue output" {
		t.Fatalf("expected only new assistant text on run end, got %#v", end)
	}
}

// A subagent's todo list belongs to that subagent's view, not the
// conversation, and it must not overwrite the composer's plan progress for the
// primary agent's own plan.
func TestReducerRoutesSubagentPlanIntoItsOwnView(t *testing.T) {
	tracker := NewTracker()
	var r Reducer
	r.WithTracker(tracker)
	r.Reduce(PlanUpdatedMsg{Payload: event.PlanUpdatedPayload{
		Title: "Updated Plan", Completed: 1, Total: 2,
		Items: []event.PlanUpdateItem{{Content: "Write tests", Status: "in_progress"}},
	}})

	out := r.Reduce(PlanUpdatedMsg{Payload: event.PlanUpdatedPayload{
		Title: "Updated Plan", Completed: 0, Total: 5,
		Items:   []event.PlanUpdateItem{{Content: "Read source", Status: "in_progress"}},
		AgentID: "task-1",
	}})
	if len(out.Frames) != 1 || out.Frames[0].Kind != FramePlan {
		t.Fatalf("expected a plan frame, got %#v", out.Frames)
	}
	if out.Frames[0].AgentID != "task-1" {
		t.Fatalf("plan frame agent = %q, want the subagent that emitted it", out.Frames[0].AgentID)
	}
	if !strings.Contains(out.Frames[0].Content, "▣ Read source") {
		t.Fatalf("unexpected plan content: %q", out.Frames[0].Content)
	}
	snap := tracker.SnapshotSession()
	if snap.PlanDone != 1 || snap.PlanTotal != 2 {
		t.Fatalf("a subagent's plan overwrote the conversation's progress: %+v", snap)
	}
}

func TestReducerMapsPlanUpdatedMessage(t *testing.T) {
	tracker := NewTracker()
	var r Reducer
	r.WithTracker(tracker)
	out := r.Reduce(PlanUpdatedMsg{Payload: event.PlanUpdatedPayload{
		Title:     "Updated Plan",
		Completed: 1,
		Total:     2,
		Items: []event.PlanUpdateItem{
			{Content: "Write tests", Status: "in_progress"},
			{Content: "Ship", Status: "pending"},
		},
	}})
	if len(out.Frames) != 1 || out.Frames[0].Kind != FramePlan {
		t.Fatalf("expected plan frame, got %#v", out.Frames)
	}
	if out.Frames[0].Title != "Updated Plan" {
		t.Fatalf("expected Updated Plan title, got %q", out.Frames[0].Title)
	}
	if !strings.Contains(out.Frames[0].Content, "▣ Write tests") || !strings.Contains(out.Frames[0].Content, "□ Ship") {
		t.Fatalf("unexpected plan content: %q", out.Frames[0].Content)
	}
	snap := tracker.SnapshotSession()
	if snap.PlanDone != 1 || snap.PlanTotal != 2 {
		t.Fatalf("unexpected tracker plan progress: %+v", snap)
	}
}

func TestReducerSystemMessageRendersFullReport(t *testing.T) {
	var r Reducer
	body := make([]string, 0, 10)
	for i := 1; i <= 10; i++ {
		body = append(body, fmt.Sprintf("report line %d", i))
	}
	out := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindSystem,
		Content: strings.Join(body, "\n"),
	}})
	if len(out.Frames) != 1 {
		t.Fatalf("expected one frame, got %#v", out.Frames)
	}
	frame := out.Frames[0]
	if frame.Kind != FrameSystem {
		t.Fatalf("expected system frame, got %#v", frame.Kind)
	}
	for _, line := range body {
		if !strings.Contains(frame.Content, line) {
			t.Fatalf("expected full report content, missing %q in %q", line, frame.Content)
		}
	}

	// The viewport renders every line (no folding) and no row of the report is
	// clickable: a user-requested report is never collapsed behind a header.
	vm := &viewModel{}
	vm.append(frame)
	vr := renderViewport(vm, 80, 200, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	for _, line := range body {
		if !strings.Contains(plain, line) {
			t.Fatalf("expected rendered report to contain %q, got:\n%s", line, plain)
		}
	}
	for row := 0; row < len(vr.lines); row++ {
		if vr.isClickableRow(row, vm) {
			t.Fatalf("system report row %d should not be clickable", row)
		}
	}
}

func TestReducerTokenBudgetUpdatedReturnsComposerStats(t *testing.T) {
	var r Reducer
	out := r.Reduce(TokenBudgetUpdatedMsg{
		TokenUsage:    9000,
		ContextWindow: 128000,
		PercentLeft:   93,
	})
	if out.ComposerTokenStats == nil {
		t.Fatalf("expected composer token stats")
	}
	if !out.ComposerTokenStats.Active {
		t.Fatalf("expected active composer token stats: %#v", out.ComposerTokenStats)
	}
	if out.ComposerTokenStats.PercentLeft != 93 {
		t.Fatalf("unexpected percent left: %#v", out.ComposerTokenStats)
	}
}

func TestReducerSessionSwitch(t *testing.T) {
	var r Reducer
	switched := r.Reduce(SessionSwitchedMsg{SessionID: "s2", Title: "two"})
	if switched.SwitchSessionID != "s2" {
		t.Fatalf("unexpected switch id: %#v", switched)
	}
}

// A run's duration is reported however short it is: the label closes the
// transcript, so suppressing it for a quick turn left the reader with no
// boundary and no account of what the turn cost.
func TestWorkedForLabel(t *testing.T) {
	if got := workedForLabel(2 * time.Second); got != "Worked for 2s" {
		t.Fatalf("unexpected label for a short run: %q", got)
	}
	if got := workedForLabel(61 * time.Second); got != "Worked for 1m 01s" {
		t.Fatalf("unexpected minutes label: %q", got)
	}
	if got := workedForLabel(9*time.Minute + 9*time.Second); got != "Worked for 9m 09s" {
		t.Fatalf("unexpected minutes label: %q", got)
	}
	if got := workedForLabel(time.Hour + 2*time.Minute + 3*time.Second); got != "Worked for 1h 02m 03s" {
		t.Fatalf("unexpected hours label: %q", got)
	}
}

// The terminal reads an elapsed time the way the engine does, so a card's
// clock, the "Worked for" line and the web's clock cannot drift apart: the
// hours are in the reading, and a duration that is not positive says nothing
// rather than spelling itself "-5s".
func TestFormatElapsedDurationReadsOneWay(t *testing.T) {
	if got := formatElapsedDuration(90 * time.Second); got != "1m 30s" {
		t.Fatalf("minutes label = %q, want 1m 30s", got)
	}
	if got := formatElapsedDuration(8*time.Hour + 32*time.Minute + 48*time.Second); got != "8h 32m 48s" {
		t.Fatalf("hours label = %q, want 8h 32m 48s", got)
	}
	if got := formatElapsedDuration(0); got != "" {
		t.Fatalf("zero label = %q, want nothing", got)
	}
	if got := formatElapsedDuration(-5 * time.Second); got != "" {
		t.Fatalf("negative label = %q, want nothing", got)
	}
}

func TestFormatThoughtDurationLabel(t *testing.T) {
	if got := formatThoughtDurationLabel(0); got != "" {
		t.Fatalf("expected empty thought label for zero duration, got %q", got)
	}
	if got := formatThoughtDurationLabel(42 * time.Second); got != "Thought for 42s" {
		t.Fatalf("unexpected seconds-only label: %q", got)
	}
	if got := formatThoughtDurationLabel(time.Minute + 10*time.Second); got != "Thought for 1m 10s" {
		t.Fatalf("unexpected minutes label: %q", got)
	}
	if got := formatThoughtDurationLabel(time.Hour + 2*time.Minute + 3*time.Second); got != "Thought for 1h 02m 03s" {
		t.Fatalf("unexpected hours label: %q", got)
	}
}

// TestReducerReasoningDurationSetOnFinal verifies that the reducer records the
// thinking-block duration on the finalized FrameThinking and resets it for the
// next block so each block shows its own elapsed time, not a cumulative total.
func TestReducerReasoningDurationSetOnFinal(t *testing.T) {
	var r Reducer
	_ = r.Reduce(RunStartedMsg{RunID: "r1"})

	// First reasoning delta stamps the start.
	r1 := r.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindReasoning, Content: "first thought"}})
	if len(r1.Frames) != 1 || r1.Frames[0].Kind != FrameThinking || r1.Frames[0].Final {
		t.Fatalf("expected one non-final thinking frame, got %#v", r1.Frames)
	}

	// Flush via an interleaved assistant message: produces the final thinking
	// frame carrying Duration > 0, then the assistant frame. The gap outlasts
	// the clock's tick (Windows can return the same reading twice a few
	// milliseconds apart), so the elapsed time cannot round to zero here.
	time.Sleep(10 * time.Millisecond)
	a := r.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "answer"}})
	var finalThinking *Frame
	for i := range a.Frames {
		if a.Frames[i].Kind == FrameThinking && a.Frames[i].Final {
			finalThinking = &a.Frames[i]
			break
		}
	}
	if finalThinking == nil {
		t.Fatalf("expected a final thinking frame, got %#v", a.Frames)
	}
	if finalThinking.Duration <= 0 {
		t.Fatalf("expected final thinking Duration > 0, got %v", finalThinking.Duration)
	}

	// Second reasoning block: a NEW start time, so its duration is independent.
	time.Sleep(5 * time.Millisecond)
	r2 := r.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindReasoning, Content: "second thought"}})
	_ = r2
	// Outlast the clock's tick again: equal readings would round the block's
	// elapsed time to zero.
	time.Sleep(10 * time.Millisecond)
	a2 := r.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "answer2"}})
	var secondThinking *Frame
	for i := range a2.Frames {
		if a2.Frames[i].Kind == FrameThinking && a2.Frames[i].Final {
			secondThinking = &a2.Frames[i]
			break
		}
	}
	if secondThinking == nil {
		t.Fatalf("expected a second final thinking frame, got %#v", a2.Frames)
	}
	if secondThinking.Duration <= 0 {
		t.Fatalf("expected second thinking Duration > 0, got %v", secondThinking.Duration)
	}
}

func TestReducerComputesWorkedDurationFromLocalRunTimingFallback(t *testing.T) {
	var r Reducer
	_ = r.Reduce(RunStartedMsg{RunID: "r1"})
	r.activeRunStartedAt = time.Now().Add(-62*time.Second - 200*time.Millisecond)
	_ = r.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindTool, StepID: "read-1"}})
	_ = r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindAssistant,
		Content: "ok",
	}})
	ev := r.Reduce(RunEndedMsg{RunID: "r1"})
	if len(ev.Frames) != 1 {
		t.Fatalf("expected only assistant frame, got %#v", ev.Frames)
	}
	if !strings.HasPrefix(ev.WorkedStatus, "Worked for 1m 02s") {
		t.Fatalf("expected fallback worked duration around 62s, got %q", ev.WorkedStatus)
	}
}

// A picker a command asked for opens at once, with no line announcing it.
func TestReducerPickerRequestsOpenWithoutAFrame(t *testing.T) {
	var r Reducer
	picker := &turn.Picker{Command: "model"}
	if out := r.Reduce(SlashPickerRequestedMsg{Picker: picker}); out.RequestPicker != picker || len(out.Frames) != 0 {
		t.Fatalf("picker request = %#v", out)
	}
	if perm := r.Reduce(PermissionManagementRequestedMsg{}); !perm.RequestPermissionMgmt || len(perm.Frames) != 0 {
		t.Fatalf("permissions request = %#v", perm)
	}
	if skill := r.Reduce(SkillSelectionRequestedMsg{}); !skill.RequestSkillSelect || len(skill.Frames) != 0 {
		t.Fatalf("skills request = %#v", skill)
	}
	if sessions := r.Reduce(SessionSelectionRequestedMsg{}); !sessions.RequestSessionSelect || len(sessions.Frames) != 0 {
		t.Fatalf("sessions request = %#v", sessions)
	}
}

func TestReducerSubagentSpawnedEmitsStatusFrameWithAgentID(t *testing.T) {
	var r Reducer
	_ = r.Reduce(RunStartedMsg{RunID: "parent-1"})
	out := r.Reduce(SubagentSpawnedMsg{
		AgentID:   "task-7",
		AgentType: "general-purpose",
		TaskID:    "task-7",
	})
	if len(out.Frames) != 1 {
		t.Fatalf("expected one frame, got %#v", out.Frames)
	}
	f := out.Frames[0]
	// The dispatch with no call opens a card of its own: the conversation's
	// account of this agent, and its task row is the way into its view.
	if f.Kind != FrameFanout {
		t.Fatalf("expected FrameFanout, got %s", f.Kind)
	}
	if got := f.FanoutLineAgents[0]; got != "task-7" {
		t.Fatalf("expected the task row to open task-7's view, got %q", got)
	}
	if f.AgentID != "" {
		t.Fatalf("the card belongs to the conversation, got AgentID=%q", f.AgentID)
	}
	if f.RunID != "parent-1" {
		t.Fatalf("expected RunID=parent-1, got %q", f.RunID)
	}
	if !strings.Contains(f.Summary, "general-purpose") {
		t.Fatalf("unexpected title %q", f.Title)
	}
	if !strings.Contains(f.Content, "general-purpose") {
		t.Fatalf("the card must name the agent by its type when nothing else did, got %q", f.Content)
	}
}

func TestReducerMaintainsSubagentRosterRows(t *testing.T) {
	var r Reducer
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID:   "agent-1",
		AgentType: "review",
		TaskID:    "task-1",
	})
	snap := r.AgentRosterSnapshot()
	if len(snap.Rows) != 1 {
		t.Fatalf("expected one roster row, got %#v", snap.Rows)
	}
	if snap.Rows[0].ID != "agent-1" {
		t.Fatalf("expected ID agent-1, got %#v", snap.Rows[0])
	}
	if snap.Rows[0].Kind != "subagent" {
		t.Fatalf("expected subagent row, got %#v", snap.Rows[0])
	}
	if snap.Rows[0].Label != "review" {
		t.Fatalf("expected label review, got %#v", snap.Rows[0])
	}
	if snap.Rows[0].Status != "running" {
		t.Fatalf("expected running status, got %#v", snap.Rows[0])
	}

	// Finished subagents are removed from the roster.
	_ = r.Reduce(SubagentEndedMsg{
		AgentID:   "agent-1",
		AgentType: "review",
		TaskID:    "task-1",
		Status:    "cancelled",
	})
	snap = r.AgentRosterSnapshot()
	if len(snap.Rows) != 0 {
		t.Fatalf("expected zero roster rows after end, got %#v", snap.Rows)
	}
}

// Stored lifecycle events of the deleted subagent types (guardian,
// cavecrew-*) must replay by their stored title and type: the reducer draws
// what the event says and never consults the live registry, so an old
// transcript keeps its account of runs that happened instead of skipping or
// erroring on them.
func TestReducerReplaysDeletedSubagentTypesByStoredFacts(t *testing.T) {
	for _, agentType := range []string{"guardian", "cavecrew-investigator", "cavecrew-builder", "cavecrew-reviewer"} {
		t.Run(agentType, func(t *testing.T) {
			var r Reducer
			_ = r.Reduce(RunStartedMsg{RunID: "parent-1"})
			spawned := r.Reduce(SubagentSpawnedMsg{
				AgentID:     "task-old",
				AgentType:   agentType,
				TaskID:      "task-old",
				Title:       "stored title",
				Task:        "inspect the old run",
				ExecutionID: "exec-old",
			})
			card := lastFanoutFrame(t, spawned)
			if !strings.Contains(card.Content, "stored title") {
				t.Fatalf("the card must show the stored title, got %q", card.Content)
			}
			if !strings.Contains(card.Summary, agentType) {
				t.Fatalf("the card header must name the stored type %q, got %q", agentType, card.Summary)
			}
			if rows := r.AgentRosterSnapshot().Rows; len(rows) != 1 || rows[0].Label != agentType {
				t.Fatalf("the roster must label the row by the stored type, got %#v", rows)
			}
			ended := r.Reduce(SubagentEndedMsg{
				AgentID:     "task-old",
				AgentType:   agentType,
				TaskID:      "task-old",
				Status:      "done",
				ExecutionID: "exec-old",
			})
			final := lastFanoutFrame(t, ended)
			if !strings.Contains(final.Content, "stored title") || !strings.Contains(final.Summary, agentType) {
				t.Fatalf("the settled card must keep the stored facts, got content=%q summary=%q", final.Content, final.Summary)
			}
			if rows := r.AgentRosterSnapshot().Rows; len(rows) != 0 {
				t.Fatalf("the ended replay must clear the roster row, got %#v", rows)
			}
		})
	}
}

func TestReducerSubagentEndedRemovesRosterRow(t *testing.T) {
	var r Reducer
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID:   "agent-1",
		AgentType: "explore",
	})
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID:   "agent-2",
		AgentType: "explore",
	})
	snap := r.AgentRosterSnapshot()
	if len(snap.Rows) != 2 {
		t.Fatalf("expected two roster rows, got %d", len(snap.Rows))
	}
	// End one; only the other should survive.
	_ = r.Reduce(SubagentEndedMsg{
		AgentID: "agent-1",
		Status:  "done",
	})
	snap = r.AgentRosterSnapshot()
	if len(snap.Rows) != 1 {
		t.Fatalf("expected one roster row after partial end, got %d", len(snap.Rows))
	}
	if snap.Rows[0].ID != "agent-2" {
		t.Fatalf("expected agent-2, got %q", snap.Rows[0].ID)
	}
	// End the last one; roster should be empty.
	_ = r.Reduce(SubagentEndedMsg{
		AgentID: "agent-2",
		Status:  "done",
	})
	snap = r.AgentRosterSnapshot()
	if len(snap.Rows) != 0 {
		t.Fatalf("expected zero roster rows after both ended, got %d", len(snap.Rows))
	}
}

func TestReducerSubagentEndedEmitsStatusFrameWithError(t *testing.T) {
	var r Reducer
	out := r.Reduce(SubagentEndedMsg{
		AgentID:   "task-9",
		AgentType: "verification",
		TaskID:    "task-9",
		Status:    "failed",
		Error:     "tool timed out",
	})
	// Two frames: the error the subagent's own view ends on, and the card the
	// primary transcript keeps as the way back into that view.
	if len(out.Frames) != 2 {
		t.Fatalf("expected two frames, got %#v", out.Frames)
	}
	closing := out.Frames[0]
	if closing.Kind != FrameError {
		t.Fatalf("expected FrameError first, got %s", closing.Kind)
	}
	if closing.AgentID != "task-9" {
		t.Fatalf("expected AgentID=task-9 on the closing frame, got %q", closing.AgentID)
	}
	if !strings.Contains(closing.Content, "tool timed out") {
		t.Fatalf("expected error text in the closing frame, got %q", closing.Content)
	}
	f := out.Frames[1]
	if f.Kind != FrameFanout {
		t.Fatalf("expected the card, got %s", f.Kind)
	}
	if f.AgentID != "" {
		t.Fatalf("the card belongs to the conversation, got AgentID=%q", f.AgentID)
	}
	if got := f.FanoutLineAgents[0]; got != "task-9" {
		t.Fatalf("expected the task row to open task-9's view, got %q", got)
	}
	if f.Summary != "Ran 1 verification task 0 done, 1 failed" {
		t.Fatalf("expected the failure counted on the card, got %q", f.Summary)
	}
	if !strings.Contains(f.Content, "tool timed out") {
		t.Fatalf("expected error text in content, got %q", f.Content)
	}
}

// A subagent that finishes cleanly needs no closing error frame: its own final
// answer is the ending its view shows.
func TestReducerSubagentEndedOKEmitsNoClosingErrorFrame(t *testing.T) {
	var r Reducer
	out := r.Reduce(SubagentEndedMsg{
		AgentID:   "task-ok",
		AgentType: "verification",
		TaskID:    "task-ok",
		Status:    "ok",
	})
	for _, f := range out.Frames {
		if f.Kind == FrameError {
			t.Fatalf("a clean subagent must not emit an error frame, got %#v", f)
		}
	}
}

// The plan reviewer's view closes the way every subagent's does: a "Worked
// for" line in its own view, stating how long this execution ran. It is the
// same code path any other agent takes — the reviewer differs only in who
// dispatched it — so this pins the equality the owner asked for.
func TestPlanReviewerViewClosesWithWorkedFor(t *testing.T) {
	tracker := NewTracker()
	var red Reducer
	red.WithTracker(tracker)
	started := time.Now().Add(-2 * time.Minute)
	red.Reduce(SubagentSpawnedMsg{
		AgentID: "subagent-e358", AgentType: "plan-reviewer", TaskID: "subagent-e358",
		Title: "Plan review", Task: "review the plan", ExecutionID: "exec-1", Timestamp: started,
	})
	var worked *Frame
	for _, f := range red.Reduce(SubagentEndedMsg{
		AgentID: "subagent-e358", AgentType: "plan-reviewer", TaskID: "subagent-e358",
		Status: "ok", ExecutionID: "exec-1", Timestamp: started.Add(90 * time.Second),
	}).Frames {
		if f.Kind == FrameStatus && strings.HasPrefix(f.Title, "Worked for") {
			worked = &f
		}
	}
	if worked == nil {
		t.Fatal("the plan reviewer's view must close with a Worked for line")
	}
	if worked.AgentID != "subagent-e358" {
		t.Fatalf("the Worked for line belongs to the reviewer's own view, got agent %q", worked.AgentID)
	}
	if !strings.Contains(worked.Title, "1m 30s") {
		t.Fatalf("worked line = %q, want the duration of this execution", worked.Title)
	}
}

// A subagent's clock belongs to one execution, not to its identity: a second
// execution (a continue, a user-sent message in its view) must run with a
// Working line of its own and close with a Worked for line whose duration
// counts only that execution, leaving the idle gap between the two out.
func TestContinuedSubagentGetsAClockPerExecution(t *testing.T) {
	const agentID = "subagent-77"
	tracker := NewTracker()
	var red Reducer
	red.WithTracker(tracker)
	base := time.Now().Add(-11*time.Minute - 5*time.Second)

	red.Reduce(SubagentSpawnedMsg{AgentID: agentID, AgentType: "explore", TaskID: agentID, ExecutionID: "exec-1", Timestamp: base})
	red.Reduce(SubagentEndedMsg{AgentID: agentID, AgentType: "explore", TaskID: agentID, Status: "ok", ExecutionID: "exec-1", Timestamp: base.Add(time.Minute)})

	// The checklist spans executions: it belongs to the agent, not the run.
	red.Reduce(PlanUpdatedMsg{Payload: event.PlanUpdatedPayload{
		AgentID: agentID, Completed: 2, Total: 5,
		Items: []event.PlanUpdateItem{{Content: "list files", Status: "in_progress"}},
	}})

	secondStart := base.Add(11 * time.Minute)
	red.Reduce(SubagentSpawnedMsg{AgentID: agentID, AgentType: "explore", TaskID: agentID, ExecutionID: "exec-2", Timestamp: secondStart})

	snap, ok := tracker.SnapshotAgentRun(agentID)
	if !ok {
		t.Fatal("the second execution must have a working snapshot")
	}
	if snap.Ended {
		t.Fatal("the second execution must report the agent as running, not still ended from the first")
	}
	if elapsed := snap.Elapsed; elapsed > time.Minute {
		t.Fatalf("second execution clock = %v, want it counted from the second start", elapsed)
	}
	if counters := formatWorkingCounters(snap.Counters); !strings.Contains(counters, "☑2/5") {
		t.Fatalf("the working line's counters = %q, want the agent's own checklist progress", counters)
	}

	var worked *Frame
	for _, f := range red.Reduce(SubagentEndedMsg{
		AgentID: agentID, AgentType: "explore", TaskID: agentID, Status: "ok", ExecutionID: "exec-2",
		Timestamp: secondStart.Add(30 * time.Second),
	}).Frames {
		if f.Kind == FrameStatus && strings.HasPrefix(f.Title, "Worked for") {
			worked = &f
		}
	}
	if worked == nil {
		t.Fatal("the second execution must close with its own Worked for line")
	}
	if !strings.Contains(worked.Title, "Worked for 30s") {
		t.Fatalf("worked line = %q, want only the second execution's 30s", worked.Title)
	}
	if !strings.Contains(worked.Title, "☑2/5") {
		t.Fatalf("worked line = %q, want the checklist progress it ended with", worked.Title)
	}
}

func TestReducerSubagentSpawnedIncrementsTrackerAgents(t *testing.T) {
	tr := NewTracker()
	r := (&Reducer{}).WithTracker(tr)
	_ = r.Reduce(SubagentSpawnedMsg{AgentID: "a-1", AgentType: "general"})
	_ = r.Reduce(SubagentSpawnedMsg{AgentID: "a-2", AgentType: "general"})
	_ = r.Reduce(SubagentSpawnedMsg{AgentID: "a-1", AgentType: "general"}) // dedup
	snap := tr.SnapshotSession()
	if snap.Agents != 2 {
		t.Fatalf("expected 2 unique agents, got %d", snap.Agents)
	}
}

func TestReducerFanoutTaskToolFolding(t *testing.T) {
	var r Reducer
	// Step 1: start a subagent_run (fanout-of-1) with a task.
	got := r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fanout-step-1", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_run",
		Input: map[string]any{
			"task":  "investigate auth bug",
			"title": "Auth Bug Investigation",
		},
	})}).Frames
	if len(got) != 1 || got[0].Kind != FrameFanout {
		t.Fatalf("expected FrameFanout, got %#v", got)
	}
	// Check the tasks were parsed.
	if got[0].Summary != "Running 1 fork task…" {
		t.Fatalf("summary = %q, want Running 1 fork task…", got[0].Summary)
	}

	// Step 2: spawn the subagent the dispatching call names.
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID:          "task-agent-1",
		AgentType:        "explore",
		TaskID:           "task-agent-1",
		ParentToolCallID: "fanout-step-1",
		TaskIndex:        0,
	})

	// Step 3: send a tool_started event for the subagent that belongs to the fanout.
	got2 := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:      MsgKindTool,
		StepID:    "tool-step-1",
		ToolName:  "example_tool",
		ToolMeta:  tool.ToolMeta{Invocation: "example auth"},
		AgentID:   "task-agent-1",
		ToolPhase: "tool_call_started",
	}}).Frames
	// Should emit: a FrameTool (for per-agent VM) + FrameFanout (for main surface).
	if len(got2) != 2 {
		t.Fatalf("expected 2 frames (FrameTool + FrameFanout), got %d", len(got2))
	}
	fanoutIdx := 0
	if got2[0].Kind != FrameFanout {
		fanoutIdx = 1
	}
	if got2[fanoutIdx].Kind != FrameFanout {
		t.Fatalf("expected FrameFanout in result, got %#v", got2)
	}
	if !strings.Contains(got2[fanoutIdx].Content, "Called example_tool") {
		t.Fatalf("FrameFanout.Content missing tool label: %q", got2[fanoutIdx].Content)
	}

	// Step 4: send tool_completed for same step → label should be in content, not double-counted.
	got3 := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:      MsgKindTool,
		StepID:    "tool-step-1",
		ToolName:  "example_tool",
		ToolMeta:  tool.ToolMeta{Invocation: "example auth"},
		AgentID:   "task-agent-1",
		ToolPhase: "tool_call_completed",
	}}).Frames
	if len(got3) != 2 {
		t.Fatalf("expected 2 frames on completed, got %d", len(got3))
	}
	fanoutIdx3 := 0
	if got3[0].Kind != FrameFanout {
		fanoutIdx3 = 1
	}
	if strings.Count(got3[fanoutIdx3].Content, "Called example_tool") != 1 {
		t.Fatalf("expected single tool entry after started+completed dedup: %q", got3[fanoutIdx3].Content)
	}
}

// A paused subagent's card row says it waits for the user instead of naming
// the call the pause stopped, and names its calls again once a message has
// resumed it.
func TestReducerFanoutTaskRowShowsThePause(t *testing.T) {
	var r Reducer
	_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fanout-step-p", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_run",
		Input: map[string]any{"task": "probe the network", "title": "Network Probe"},
	})})
	_ = r.Reduce(SubagentSpawnedMsg{AgentID: "task-p", AgentType: "explore", TaskID: "task-p", ParentToolCallID: "fanout-step-p", TaskIndex: 0})
	_ = r.Reduce(NewMessageMsg{Msg: Message{
		Kind: MsgKindTool, StepID: "tool-step-p", ToolName: "shell",
		ToolMeta: tool.ToolMeta{Invocation: "sleep 60"}, AgentID: "task-p", ToolPhase: "tool_call_started",
	}})
	card := func(frames []Frame) Frame {
		t.Helper()
		for _, f := range frames {
			if f.Kind == FrameFanout {
				return f
			}
		}
		t.Fatalf("no card redrawn in %#v", frames)
		return Frame{}
	}

	paused := card(r.Reduce(SubagentPausedMsg{AgentID: "task-p", RunID: "run-p"}).Frames)
	if !strings.Contains(paused.Content, subagentPausedCardLine) || strings.Contains(paused.Content, "sleep 60") {
		t.Fatalf("paused card = %q, want the pause in place of the stopped call", paused.Content)
	}

	resumed := card(r.Reduce(SubagentInputDeliveredMsg{AgentID: "task-p", RunID: "run-p", Text: "go on"}).Frames)
	if strings.Contains(resumed.Content, subagentPausedCardLine) || !strings.Contains(resumed.Content, "sleep 60") {
		t.Fatalf("resumed card = %q, want its calls named again", resumed.Content)
	}
}

func TestReducerFanoutTaskToolRingBufferCap(t *testing.T) {
	var r Reducer
	// Start a fanout.
	_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fanout-step-buf", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_run",
		Input: map[string]any{
			"task":  "investigate",
			"title": "Investigation",
		},
	})})
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID: "agent-buf-1", AgentType: "explore", TaskID: "agent-buf-1",
		ParentToolCallID: "fanout-step-buf", TaskIndex: 0,
	})

	// Send 6 started events. Ring buffer caps at 4; ToolTotal should be 6.
	for i := 0; i < 6; i++ {
		_ = r.Reduce(NewMessageMsg{Msg: Message{
			Kind:      MsgKindTool,
			StepID:    fmt.Sprintf("tool-step-%d", i),
			ToolName:  "example_tool",
			ToolMeta:  tool.ToolMeta{Invocation: fmt.Sprintf("example %d", i)},
			AgentID:   "agent-buf-1",
			ToolPhase: "tool_call_started",
		}})
	}
	// Now send completed for the first 2 tools (displaced from ring buffer).
	_ = r.Reduce(NewMessageMsg{Msg: Message{
		Kind:      MsgKindTool,
		StepID:    "tool-step-0",
		ToolName:  "example_tool",
		ToolMeta:  tool.ToolMeta{Invocation: "example 0"},
		AgentID:   "agent-buf-1",
		ToolPhase: "tool_call_completed",
	}})
	_ = r.Reduce(NewMessageMsg{Msg: Message{
		Kind:      MsgKindTool,
		StepID:    "tool-step-1",
		ToolName:  "example_tool",
		ToolMeta:  tool.ToolMeta{Invocation: "example 1"},
		AgentID:   "agent-buf-1",
		ToolPhase: "tool_call_completed",
	}})

	// Find the fanout state to verify ToolTotal.
	fs := r.findFanoutByStepID("fanout-step-buf")
	if fs == nil {
		t.Fatal("fanout state not found")
	}
	if len(fs.Tasks) != 1 {
		t.Fatalf("expected 1 task, got %d", len(fs.Tasks))
	}
	task := fs.Tasks[0]
	if task.ToolTotal != 6 {
		t.Fatalf("ToolTotal = %d, want 6 (no double-count from displaced completed)", task.ToolTotal)
	}
	if len(task.RecentTools) != 1 {
		t.Fatalf("RecentTools len = %d, want 1 (ring buffer cap)", len(task.RecentTools))
	}
}

// A reload rebuilds a subagent's call from its result row, so the card sees
// only the call's completion. It counts all the same — the card names the
// subagent's last call as the live card did — and once only.
func TestReducerFanoutTaskCountsACallSeenOnlyByItsCompletion(t *testing.T) {
	var r Reducer
	_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fanout-done-only", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_run",
		Input: map[string]any{"task": "investigate", "title": "Investigation"},
	})})
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID: "agent-done-only", AgentType: "explore", TaskID: "agent-done-only",
		ParentToolCallID: "fanout-done-only", TaskIndex: 0,
	})
	completed := Message{
		Kind: MsgKindTool, StepID: "call-1", ToolName: "shell",
		ToolMeta: tool.ToolMeta{Invocation: "sleep 600"}, AgentID: "agent-done-only", ToolPhase: "tool_call_completed",
	}
	_ = r.Reduce(NewMessageMsg{Msg: completed})
	_ = r.Reduce(NewMessageMsg{Msg: completed})
	task := r.findFanoutByStepID("fanout-done-only").Tasks[0]
	if task.ToolTotal != 1 || len(task.RecentTools) != 1 || task.RecentTools[0].Label != "Ran sleep 600" {
		t.Fatalf("task tools = %d %+v, want the one call, named", task.ToolTotal, task.RecentTools)
	}
}

// A subagent card's third layer names a call with the very words its own card
// header says — one wording source, the engine's header, feeds both. A process
// call's row read "process {…raw json…}" while its card head said "Started
// background process <cmd>" (owner 2026-11-27).
func TestReducerFanoutTaskToolLabelMatchesTheToolCardHeader(t *testing.T) {
	command := "cd /repo/.worktrees/plan-review-420422479 && go test ./pkg/tool"
	var r Reducer
	_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fanout-label", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_run",
		Input: map[string]any{"task": "review the plan", "title": "Plan review"},
	})})
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID: "agent-label", AgentType: "explore", TaskID: "agent-label",
		ParentToolCallID: "fanout-label", TaskIndex: 0,
	})

	// One reduction, two readers: the tool frame the subagent's own view draws
	// and the card row the dispatcher sees must say the same words.
	assertRowMatchesHead := func(t *testing.T, msg Message) {
		t.Helper()
		frames := r.Reduce(NewMessageMsg{Msg: msg}).Frames
		var toolFrame Frame
		var card Frame
		for _, f := range frames {
			switch f.Kind {
			case FrameTool:
				toolFrame = f
			case FrameFanout:
				card = f
			}
		}
		if toolFrame.Kind != FrameTool || card.Kind != FrameFanout {
			t.Fatalf("reduction drew no tool frame and card: %#v", frames)
		}
		head := ToolDisplayHeader(toolFrame, "")
		if head == "" || !strings.Contains(card.Content, head) {
			t.Fatalf("card row does not say the card head %q:\n%s", head, card.Content)
		}
	}

	started := subagentStepMessage("proc-start", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "process",
		Input: map[string]any{"action": "start", "command": command},
	})
	started.AgentID = "agent-label"
	assertRowMatchesHead(t, started)
	task := r.findFanoutByStepID("fanout-label").Tasks[0]
	if len(task.RecentTools) != 1 || task.RecentTools[0].Label != "Starting background process "+command {
		t.Fatalf("running process row = %+v, want the card head naming the command", task.RecentTools)
	}
	if strings.Contains(task.RecentTools[0].Label, "{") {
		t.Fatalf("process row carries raw JSON: %q", task.RecentTools[0].Label)
	}

	completed := subagentStepMessage("proc-start", tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: "process",
		Input:    map[string]any{"action": "start", "command": command},
		Output:   map[string]any{"output": `{"id":1,"command":` + quoteJSON(t, command) + `,"pid":42,"running":true}`},
		Duration: 2 * time.Second,
	})
	completed.AgentID = "agent-label"
	assertRowMatchesHead(t, completed)

	// A wait's facts ride every event of the call (plan 380): the row names the
	// command the wait drives, exactly as its card head does.
	waited := subagentStepMessage("proc-wait", tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: "process",
		Input:    map[string]any{"action": "wait", "id": 1, "command": command},
		Output:   map[string]any{"output": `{"id":1,"command":` + quoteJSON(t, command) + `,"ready":true,"elapsed_ms":12}`},
		Duration: 12 * time.Millisecond,
	})
	waited.AgentID = "agent-label"
	assertRowMatchesHead(t, waited)
	task = r.findFanoutByStepID("fanout-label").Tasks[0]
	if len(task.RecentTools) != 1 || !strings.HasPrefix(task.RecentTools[0].Label, "Waited for "+command) {
		t.Fatalf("waited process row = %+v, want the card head naming the command", task.RecentTools)
	}
}

func TestReducerFanoutTaskTokenUsageFolding(t *testing.T) {
	tracker := NewTracker()
	var r Reducer
	r.WithTracker(tracker)
	_ = r.Reduce(RunStartedMsg{RunID: "run-tok"})
	_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fanout-tok", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_run",
		Input: map[string]any{"task": "investigate", "title": "Investigation"},
	})})
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID: "agent-tok-1", AgentType: "explore", TaskID: "agent-tok-1",
		ParentToolCallID: "fanout-tok", TaskIndex: 0,
	})

	// Subagent-tagged usage deltas fold into the parent run's token totals
	// through the tracker's subagent accumulator. They repaint nothing: the
	// card shows no token count, so a delta has nothing to add to it.
	got := r.Reduce(TokenUsageDeltaMsg{AgentID: "agent-tok-1", InputTokens: 1200, OutputTokens: 300}).Frames
	if len(got) != 0 {
		t.Fatalf("a usage delta must not repaint the card, got %#v", got)
	}
	_ = r.Reduce(TokenUsageDeltaMsg{AgentID: "agent-tok-1", InputTokens: 500, OutputTokens: 0})

	fs := r.findFanoutByStepID("fanout-tok")
	if fs == nil || len(fs.Tasks) != 1 {
		t.Fatalf("fanout state missing: %#v", fs)
	}

	// Subagent tokens must land on the parent run's Working line and the
	// footer session total.
	if live := tracker.SnapshotActiveRun(); live.InputTokens != 1700 || live.OutputTokens != 300 {
		t.Fatalf("active-run = %+v, want in=1700 out=300 (subagent folded into parent run)", live)
	}
	if sess := tracker.SnapshotSession(); sess.InputTokens != 1700 || sess.OutputTokens != 300 {
		t.Fatalf("session = %+v, want in=1700 out=300 (subagent folded into footer total)", sess)
	}

	// After the task completes, its own view is closed by a "Worked for" line
	// (the token spend is tracked but not painted on the card). This task saw
	// no observed tool call, so the card body has no third-layer rows at all.
	end := r.Reduce(SubagentEndedMsg{
		AgentID: "agent-tok-1", AgentType: "explore", TaskID: "agent-tok-1", Status: "done",
		ParentToolCallID: "fanout-tok", TaskIndex: 0,
	}).Frames
	if len(end) != 2 || end[0].Kind != FrameStatus || end[0].AgentID != "agent-tok-1" || end[1].Kind != FrameFanout {
		t.Fatalf("expected the subagent's closing status then the card on end, got %#v", end)
	}
	if !strings.HasPrefix(end[0].Title, "Worked for ") || !workedCompletionSuffix.MatchString(end[0].Title) {
		t.Fatalf("closing status = %q, want duration and completion time", end[0].Title)
	}
	if strings.Contains(end[1].Content, "tokens") || strings.Contains(end[1].Content, "tool uses") {
		t.Fatalf("fanout body = %q, want no stats line (no tool uses, no token count)", end[1].Content)
	}

	// An untagged (primary) delta folds into the run, not a task.
	_ = r.Reduce(TokenUsageDeltaMsg{RunID: "run-tok", InputTokens: 10, OutputTokens: 10})
	if live := tracker.SnapshotActiveRun(); live.InputTokens != 1710 {
		t.Fatalf("primary delta missing from the run: %+v", live)
	}
}

func TestReducerMapsSubagentLifecycleSystemMessage(t *testing.T) {
	var r Reducer
	out := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindSystem,
		Content: "subagent_completed: verification [task-1] status=ok",
	}})
	if len(out.Frames) != 1 {
		t.Fatalf("expected one frame, got %#v", out.Frames)
	}
	if out.Frames[0].Kind != FrameSystem {
		t.Fatalf("expected system frame, got %#v", out.Frames[0])
	}
	if out.Frames[0].Content != "subagent_completed: verification [task-1] status=ok" {
		t.Fatalf("unexpected subagent lifecycle content: %#v", out.Frames[0])
	}
}

// ---- plan 013: every subagent_* call draws the same card ----

// subagentStepMessage builds the MsgKindTool message the live step hook emits
// for one subagent_* call, so a test's ToolMeta carries the facts the
// production path derives (012's SubagentCallFromStep inside BuildToolMeta).
func subagentStepMessage(stepID string, evt tool.StepEvent) Message {
	evt.StepID = strings.TrimSpace(stepID)
	meta := tool.BuildToolMeta(evt)
	body, _ := cardBodyForTest(evt, tool.DefaultMaxFormattedBody)
	return Message{
		Kind:      MsgKindTool,
		StepID:    stepID,
		ToolName:  evt.ToolName,
		ToolMeta:  meta,
		Content:   body,
		ToolPhase: evt.Kind,
		Duration:  evt.Duration,
	}
}

// lastFanoutFrame returns the last FrameFanout of a reduction, the card the
// later asserts read.
func lastFanoutFrame(t *testing.T, ev EventResult) Frame {
	t.Helper()
	var out Frame
	for _, f := range ev.Frames {
		if f.Kind == FrameFanout {
			out = f
		}
	}
	if out.Kind != FrameFanout {
		t.Fatalf("no FrameFanout in %#v", ev.Frames)
	}
	return out
}

// fanoutContentLines splits a card's content into ANSI-stripped lines.
func fanoutContentLines(content string) []string {
	raw := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	out := make([]string, 0, len(raw))
	for _, line := range raw {
		out = append(out, stripANSI(line))
	}
	return out
}

// assertNoStatsLine guards T21: no content line is a "· N tool uses" stats row.
func assertNoStatsLine(t *testing.T, content string) {
	t.Helper()
	for _, line := range fanoutContentLines(content) {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "· ") && strings.HasSuffix(trimmed, "tool uses") {
			t.Fatalf("stats row must not appear: %q in\n%s", line, content)
		}
	}
}

// renderFanoutForTest paints one card and returns its ANSI-stripped lines.
func renderFanoutForTest(f Frame) []string {
	var buf bytes.Buffer
	r := NewRenderer(&buf, &buf)
	r.renderFanout(f)
	return strings.Split(strings.TrimRight(stripANSI(buf.String()), "\n"), "\n")
}

func TestSendCardFollowsItsAgentToTheEnd(t *testing.T) {
	t0 := time.Unix(1790000000, 0).UTC()
	input := map[string]any{
		"title": "计划001 Go车道实施", "task": "执行 docs/plan/SRT/001 的 Go 部分",
		"subagent_type": "general-purpose",
	}
	var r Reducer
	var frames []Frame
	collect := func(ev EventResult) {
		frames = append(frames, ev.Frames...)
	}
	collect(r.Reduce(NewMessageMsg{Msg: subagentStepMessage("send-1", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_send", Input: input,
	})}))
	collect(r.Reduce(SubagentSpawnedMsg{
		AgentID: "subagent-6e5c", AgentType: "general-purpose", TaskID: "subagent-6e5c",
		Title: "计划001 Go车道实施", Task: "执行 docs/plan/SRT/001 的 Go 部分",
		ParentToolCallID: "send-1", TaskIndex: 0, ExecutionID: "exec-1", Timestamp: t0,
	}))
	for i, label := range []string{"read README.md", "shell gofmt -l pkg cmd"} {
		collect(r.Reduce(NewMessageMsg{Msg: Message{
			Kind: MsgKindTool, StepID: fmt.Sprintf("agent-step-%d", i), ToolName: "shell",
			ToolMeta: tool.ToolMeta{Invocation: label}, AgentID: "subagent-6e5c",
			ToolPhase: tool.StepKindToolStarted,
		}}))
	}
	collect(r.Reduce(NewMessageMsg{Msg: subagentStepMessage("send-1", tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: "subagent_send", Input: input, Duration: 20 * time.Millisecond,
		Output: map[string]any{"output": `{"task_id":"subagent-6e5c","run_id":"exec-1","status":"running","started_at":1790000000,"agent_type":"general-purpose"}`},
	})}))
	collect(r.Reduce(SubagentEndedMsg{
		AgentID: "subagent-6e5c", AgentType: "general-purpose", TaskID: "subagent-6e5c",
		Status: "ok", ParentToolCallID: "send-1", TaskIndex: 0, ExecutionID: "exec-1",
		FinishedAt: t0.Add(843 * time.Second), Timestamp: t0.Add(843 * time.Second),
	}))

	for _, f := range frames {
		if f.Kind == FrameStatus {
			t.Fatalf("the card replaces the lifecycle text lines, got %#v", f)
		}
	}
	card := Frame{}
	for _, f := range frames {
		if f.Kind == FrameFanout {
			card = f
		}
	}
	if card.Kind != FrameFanout {
		t.Fatalf("no send card was drawn: %#v", frames)
	}
	if card.Summary != "Ran 1 general-purpose task in background" {
		t.Fatalf("summary = %q, want Ran 1 general-purpose task in background", card.Summary)
	}
	if !strings.Contains(stripANSI(card.Content), "计划001 Go车道实施") {
		t.Fatalf("card body lacks the task name:\n%s", card.Content)
	}
	if !strings.Contains(card.Content, "… +1 tool uses") {
		t.Fatalf("card body lacks the tool overflow row:\n%s", card.Content)
	}
	if strings.Contains(card.Content, "{") {
		t.Fatalf("card body must not contain JSON:\n%s", card.Content)
	}
	assertNoStatsLine(t, card.Content)
	// The single task's clock came from the lifecycle events, not the 20ms call.
	clock := fanoutClockOfLine(card, fanoutContentLines(card.Content), "计划001 Go车道实施")
	if !clock.Start.Equal(t0) || !clock.End.Equal(t0.Add(843*time.Second)) {
		t.Fatalf("task clock = %+v, want the execution's start and stop", clock)
	}
}

func fanoutClockOfLine(f Frame, plainLines []string, needle string) fanoutLineClock {
	var zero fanoutLineClock
	for i, line := range plainLines {
		if strings.Contains(line, needle) && i < len(f.FanoutLineClocks) {
			return f.FanoutLineClocks[i]
		}
	}
	return zero
}

func TestQueryCardsShowTaskRowsNotJSON(t *testing.T) {
	record := func(status string, started, finished int64) string {
		return `{"task_id":"subagent-6e5c","agent_type":"general-purpose","agent_kind":"typed",` +
			`"title":"计划001 Go车道实施","task":"你在仓库执行 docs/plan 的 Go 部分。先完整阅读该计划文件。",` +
			`"status":"` + status + `","execution_id":"exec-1","started_at":` + strconv.FormatInt(started, 10) +
			`,"finished_at":` + strconv.FormatInt(finished, 10) + `}`
	}
	cases := []struct {
		name    string
		tool    string
		input   map[string]any
		output  string
		running string
		done    string
		rows    []string
		noJSON  string
	}{
		{
			name: "status", tool: "subagent_status", input: map[string]any{"task_id": "subagent-6e5c"},
			output:  record("ok", 1790000000, 1790000843),
			running: "Checking 1 task…", done: "Checked 1 general-purpose task",
			rows: []string{"✓ 计划001 Go车道实施"},
		},
		{
			name: "wait timed out", tool: "subagent_wait", input: map[string]any{"task_id": "subagent-6e5c", "timeout_ms": 1000},
			output:  `{"record":` + record("running", 1790000000, 0) + `,"timed_out":true}`,
			running: "Waiting for 1 task…", done: "Waited for 1 general-purpose task",
			rows: []string{"计划001 Go车道实施", "still running when the wait ended"},
		},
		{
			name: "close", tool: "subagent_close", input: map[string]any{"task_id": "subagent-6e5c"},
			output:  `{"status":"cancel_requested","record":` + record("running", 1790000000, 0) + `}`,
			running: "Stopping 1 task…", done: "Stopped 1 general-purpose task",
			rows: []string{"计划001 Go车道实施", "stop requested"},
		},
		{
			name: "list", tool: "subagent_list", input: map[string]any{"limit": 20},
			output: `{"records":[` + record("ok", 1790000000, 1790000843) + `,` +
				record("running", 1790000100, 0) + `,` +
				record("failed", 1790000000, 1790000128) + `]}`,
			running: "Listing tasks…", done: "Listed 3 tasks",
			rows: []string{
				"✓ 计划001 Go车道实施 14m 03s", "general-purpose",
				"计划001 Go车道实施", "general-purpose",
				"✗ 计划001 Go车道实施 2m 08s", "general-purpose",
			},
		},
		{
			name: "empty list", tool: "subagent_list", input: map[string]any{"limit": 20},
			output: `{"records":[]}`, running: "Listing tasks…", done: "Listed 0 tasks",
			rows: []string{"(no output)"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var r Reducer
			start := lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: subagentStepMessage("q-1", tool.StepEvent{
				Kind: tool.StepKindToolStarted, ToolName: tc.tool, Input: tc.input,
			})}))
			if start.Summary != tc.running {
				t.Fatalf("running header = %q, want %q", start.Summary, tc.running)
			}
			card := lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: subagentStepMessage("q-1", tool.StepEvent{
				Kind: tool.StepKindToolCompleted, ToolName: tc.tool, Input: tc.input,
				Output: map[string]any{"output": tc.output}, Duration: 4100 * time.Millisecond,
			})}))
			if card.Summary != tc.done {
				t.Fatalf("settled header = %q, want %q", card.Summary, tc.done)
			}
			if !card.Final {
				t.Fatalf("a settled query card must be Final")
			}
			painted := renderFanoutForTest(card)
			for _, want := range tc.rows {
				found := false
				for _, line := range painted {
					if strings.TrimSpace(line) == want || strings.Contains(strings.TrimSpace(line), want) {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("card lacks row %q:\n%s", want, strings.Join(painted, "\n"))
				}
			}
			for _, line := range append(fanoutContentLines(card.Content), painted...) {
				if strings.Contains(line, "{") || strings.Contains(line, `"agent_id"`) {
					t.Fatalf("card row is JSON: %q", line)
				}
				if strings.Contains(line, "先完整阅读该计划文件") {
					t.Fatalf("card row leaks the record's prompt: %q", line)
				}
			}
		})
	}
}

// A wait card names the task it waits on however the call names it: a call
// that gives only a run id still names the execution, and the card resolves it
// to the task the reducer holds — so the header counts the task's type and the
// output area shows its row, exactly as for a wait that gave the task id. A
// call whose task nothing knows yet keeps its header alone — no row, as before
// the id was carried (owner 2026-12-25).
func TestWaitCardNamesItsTaskHoweverTheCallNamesIt(t *testing.T) {
	t0 := time.Unix(1790000000, 0).UTC()
	input := map[string]any{"title": "Cold-review plan 002", "task": "核对 002 的交货", "subagent_type": "plan"}
	dispatch := func(t *testing.T) *Reducer {
		t.Helper()
		r := &Reducer{}
		_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("send-1", tool.StepEvent{
			Kind: tool.StepKindToolStarted, ToolName: "subagent_send", Input: input,
		})})
		_ = r.Reduce(SubagentSpawnedMsg{
			AgentID: "subagent-6e5c", AgentType: "plan", TaskID: "subagent-6e5c",
			Title: "Cold-review plan 002", Task: "核对 002 的交货",
			ParentToolCallID: "send-1", TaskIndex: 0, ExecutionID: "exec-1", Timestamp: t0,
		})
		return r
	}
	cases := []struct {
		name    string
		input   map[string]any
		header  string
		rowName string
	}{
		{name: "task id", input: map[string]any{"task_id": "subagent-6e5c", "timeout_ms": 300000},
			header: "Waiting for 1 plan task…", rowName: "Cold-review plan 002"},
		{name: "run id", input: map[string]any{"run_id": "exec-1", "timeout_ms": 300000},
			header: "Waiting for 1 plan task…", rowName: "Cold-review plan 002"},
		{name: "unknown run id", input: map[string]any{"run_id": "exec-9", "timeout_ms": 300000},
			header: "Waiting for 1 task…"},
	}
	restore := fanoutClockNow
	fanoutClockNow = func() time.Time { return t0 }
	defer func() { fanoutClockNow = restore }()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := dispatch(t)
			card := lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: subagentStepMessage("wait-1", tool.StepEvent{
				Kind: tool.StepKindToolStarted, ToolName: "subagent_wait", Input: tc.input,
				StartedAt: t0,
			})}))
			if card.Summary != tc.header {
				t.Fatalf("running header = %q, want %q", card.Summary, tc.header)
			}
			if got, want := card.FanoutWaitDeadline, t0.Add(300*time.Second); !got.Equal(want) {
				t.Fatalf("wait deadline = %s, want %s", got, want)
			}
			painted := renderFanoutForTest(card)
			if want := tc.header + " 5m 00s left"; !strings.Contains(painted[0], want) {
				t.Fatalf("header line = %q, want it to carry %q", strings.TrimSpace(painted[0]), want)
			}
			// A task the reducer cannot name yet is the header alone: the row
			// waits for the result that names it, as it always did.
			if tc.rowName == "" {
				if len(painted) != 1 {
					t.Fatalf("an unnamed wait card must draw its header alone:\n%s", strings.Join(painted, "\n"))
				}
			} else {
				if len(painted) < 2 {
					t.Fatalf("card draws no task row:\n%s", strings.Join(painted, "\n"))
				}
				if row := strings.TrimSpace(painted[1]); row != "└ "+tc.rowName {
					t.Fatalf("task row = %q, want %q", row, "└ "+tc.rowName)
				}
			}
			// The countdown is the call's own limit: once the wait answers
			// there is no limit left to count to.
			settled := lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: subagentStepMessage("wait-1", tool.StepEvent{
				Kind: tool.StepKindToolCompleted, ToolName: "subagent_wait", Input: tc.input,
				Output: map[string]any{"output": `{"record":{"task_id":"subagent-6e5c","agent_type":"plan",` +
					`"title":"Cold-review plan 002","status":"running","execution_id":"exec-1","started_at":1790000000},` +
					`"timed_out":true}`},
				Duration: 300 * time.Second,
			})}))
			if !settled.FanoutWaitDeadline.IsZero() {
				t.Fatalf("a settled wait card still counts down to %s", settled.FanoutWaitDeadline)
			}
		})
	}
	// The default budget is the tool's own: a wait that names none still
	// counts down, to the moment the tool answers at (60s).
	r := dispatch(t)
	card := lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: subagentStepMessage("wait-1", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_wait",
		Input: map[string]any{"task_id": "subagent-6e5c"}, StartedAt: t0,
	})}))
	if got, want := card.FanoutWaitDeadline, t0.Add(60*time.Second); !got.Equal(want) {
		t.Fatalf("default wait deadline = %s, want %s", got, want)
	}
}

// A running wait's countdown is read at paint time, so the header walks down to
// the deadline the call answers at, and the block's own cache ticks with it. A
// card that carries no deadline neither counts nor ticks.
func TestWaitCountdownWalksWithTheClock(t *testing.T) {
	start := time.Unix(1790000000, 0).UTC()
	card := Frame{Kind: FrameFanout, Summary: "Waiting for 1 plan task…", FanoutWaitDeadline: start.Add(300 * time.Second)}
	restore := fanoutClockNow
	defer func() { fanoutClockNow = restore }()
	fanoutClockNow = func() time.Time { return start }
	if got := renderFanoutForTest(card)[0]; !strings.Contains(got, "Waiting for 1 plan task… 5m 00s left") {
		t.Fatalf("header at the wait's start = %q", got)
	}
	fanoutClockNow = func() time.Time { return start.Add(time.Second) }
	if got := renderFanoutForTest(card)[0]; !strings.Contains(got, "Waiting for 1 plan task… 4m 59s left") {
		t.Fatalf("header one second later = %q", got)
	}
	if blockClockSec(card) == 0 {
		t.Fatal("a running wait's countdown must tick the block")
	}
	settled := Frame{Kind: FrameFanout, Summary: "Waiting for 1 plan task…", Final: true}
	if blockClockSec(settled) != 0 {
		t.Fatal("a card with no clock and no countdown must not tick")
	}
}

func TestRunCardNamesOneTaskInTheSingular(t *testing.T) {
	input := map[string]any{"task": "追踪模型选择器", "subagent_type": "general-purpose"}
	var r Reducer
	start := lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: subagentStepMessage("run-1", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_run", Input: input,
	})}))
	if start.Summary != "Running 1 general-purpose task…" {
		t.Fatalf("running header = %q, want Running 1 general-purpose task…", start.Summary)
	}
	done := lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: subagentStepMessage("run-1", tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: "subagent_run", Input: input,
		Output: map[string]any{"output": `{"task_id":"subagent-1a2b","status":"ok","finished_at":1790000182,"agent_type":"general-purpose"}`},
	})}))
	if done.Summary != "Ran 1 general-purpose task" {
		t.Fatalf("settled header = %q, want Ran 1 general-purpose task", done.Summary)
	}
}

func TestFanoutCardTakesSkippedOutcomesFromTheCallFacts(t *testing.T) {
	t0 := time.Unix(1790000000, 0).UTC()
	input := map[string]any{"tasks": []any{
		map[string]any{"prompt": "迁移导入", "subagent_type": "general-purpose"},
		map[string]any{"prompt": "", "subagent_type": "general-purpose"},
	}}
	var r Reducer
	_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fan-1", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_fanout", Input: input,
	})})
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID: "subagent-8c5c", AgentType: "general-purpose", TaskID: "subagent-8c5c",
		ParentToolCallID: "fan-1", TaskIndex: 0, ExecutionID: "exec-a", Timestamp: t0,
	})
	_ = r.Reduce(SubagentEndedMsg{
		AgentID: "subagent-8c5c", TaskID: "subagent-8c5c", Status: "ok",
		ParentToolCallID: "fan-1", TaskIndex: 0, ExecutionID: "exec-a", Timestamp: t0.Add(time.Minute),
	})
	card := lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fan-1", tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: "subagent_fanout", Input: input,
		Output: map[string]any{"output": `{"results":[{"index":0,"ok":true},{"index":1,"error":"skipped: empty prompt"}]}`},
	})}))
	if card.Summary != "Ran 2 general-purpose tasks 1 done, 1 skipped" {
		t.Fatalf("summary = %q, want Ran 2 general-purpose tasks 1 done, 1 skipped", card.Summary)
	}
	lines := fanoutContentLines(card.Content)
	sawEmpty, sawReason := false, false
	for _, line := range lines {
		if strings.TrimSpace(line) == "! (empty task)" {
			sawEmpty = true
		}
		if strings.TrimSpace(line) == "skipped: empty prompt" {
			sawReason = true
		}
	}
	if !sawEmpty || !sawReason {
		t.Fatalf("card lacks the skipped row or its reason:\n%s", card.Content)
	}
}

func TestFanoutCardCountsInterruptedAsItsOwnOutcome(t *testing.T) {
	t0 := time.Unix(1790000000, 0).UTC()
	const reason = "approval continuation was interrupted after execution began; tool outcome is uncertain and was not retried"
	input := map[string]any{"tasks": []any{
		map[string]any{"prompt": "迁移导入", "subagent_type": "general-purpose"},
		map[string]any{"prompt": "扩展目录", "subagent_type": "general-purpose"},
	}}
	var r Reducer
	_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fan-257", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_fanout", Input: input,
	})})
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID: "subagent-ok", AgentType: "general-purpose", TaskID: "subagent-ok",
		ParentToolCallID: "fan-257", TaskIndex: 0, ExecutionID: "exec-ok", Timestamp: t0,
	})
	_ = r.Reduce(SubagentEndedMsg{
		AgentID: "subagent-ok", TaskID: "subagent-ok", Status: "ok",
		ParentToolCallID: "fan-257", TaskIndex: 0, ExecutionID: "exec-ok", Timestamp: t0.Add(time.Minute),
	})
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID: "subagent-int", AgentType: "general-purpose", TaskID: "subagent-int",
		ParentToolCallID: "fan-257", TaskIndex: 1, ExecutionID: "exec-int", Timestamp: t0,
	})
	_ = r.Reduce(SubagentEndedMsg{
		AgentID: "subagent-int", TaskID: "subagent-int", Status: "interrupted", Error: reason,
		ParentToolCallID: "fan-257", TaskIndex: 1, ExecutionID: "exec-int", Timestamp: t0.Add(time.Minute),
	})
	card := lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fan-257", tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: "subagent_fanout", Input: input,
		Output: map[string]any{"output": `{"results":[{"index":0,"ok":true}]}`},
	})}))
	if !strings.HasSuffix(card.Summary, " 1 done, 1 interrupted") {
		t.Fatalf("summary = %q, want it to end with 1 done, 1 interrupted", card.Summary)
	}
	sawStop := false
	for _, line := range fanoutContentLines(card.Content) {
		if strings.HasPrefix(strings.TrimSpace(line), "×") {
			sawStop = true
		}
	}
	if !sawStop {
		t.Fatalf("card lacks the interrupted row:\n%s", card.Content)
	}
	if !strings.Contains(card.Content, "\x1b[90m×") {
		t.Fatalf("the interrupted row must carry the muted grey ×:\n%s", card.Content)
	}
	if strings.Contains(card.Content, reason) {
		t.Fatalf("a stop's reason belongs to the agent's own view, not the card:\n%s", card.Content)
	}
}

func TestStoppedSubagentClosesItsViewQuietly(t *testing.T) {
	const reason = "approval continuation was interrupted after execution began; tool outcome is uncertain and was not retried"
	for _, tc := range []struct {
		name   string
		status string
		err    string
		title  string
		want   string
	}{
		{name: "cancelled without a reason", status: "cancelled", title: subagentStoppedLine},
		// The engine names its own status word in the run's error field, so a
		// cancelled subagent always arrives with one. It is a state name, not a
		// reason: the line is drawn once, without it.
		{name: "cancelled with the status word as its reason", status: "cancelled", err: "cancelled", title: subagentStoppedLine},
		{name: "interrupted with its reason", status: "interrupted", err: reason, title: subagentInterruptedLine, want: reason},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r Reducer
			agentID := "subagent-stop-" + tc.status
			res := r.Reduce(SubagentEndedMsg{AgentID: agentID, TaskID: agentID, Status: tc.status, Error: tc.err})
			var closing Frame
			for _, f := range res.Frames {
				if f.Kind == FrameError {
					t.Fatalf("a stop must not close on an error frame: %#v", f)
				}
				if f.AgentID == agentID && f.Final {
					closing = f
				}
			}
			if closing.Kind != FrameStatus {
				t.Fatalf("closing frame kind = %v, want FrameStatus", closing.Kind)
			}
			if closing.Title != tc.title || closing.Content != tc.want {
				t.Fatalf("closing frame = %q / %q, want %q / %q", closing.Title, closing.Content, tc.title, tc.want)
			}
		})
	}
}

func TestFanoutCardShowsWhyTheCallFailed(t *testing.T) {
	input := map[string]any{"tasks": []any{
		map[string]any{"prompt": "迁移导入", "subagent_type": "general-purpose"},
		map[string]any{"prompt": "扩展目录", "subagent_type": "general-purpose"},
	}}
	const why = "subagent capacity is 0; main agent must execute this fanout directly"
	var r Reducer
	_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fan-fail", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_fanout", Input: input,
	})})
	card := lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fan-fail", tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: "subagent_fanout", Input: input, Error: why,
	})}))
	if card.Summary != "Failed to run 2 general-purpose tasks" {
		t.Fatalf("summary = %q, want Failed to run 2 general-purpose tasks", card.Summary)
	}
	if card.FanoutCallError != why {
		t.Fatalf("call error = %q, want %q", card.FanoutCallError, why)
	}
	painted := renderFanoutForTest(card)
	if len(painted) < 2 || painted[1] != "  └ "+why {
		t.Fatalf("first body line must be the corner plus the call error:\n%s", strings.Join(painted, "\n"))
	}
}

// A failed subagent_close draws its header and then the call error on a body
// row opening on "  └ ", like every other tool card's output block — never a
// bare four-space line detached from the header.
func TestFailedSubagentCloseCardDrawsCorner(t *testing.T) {
	input := map[string]any{"task_id": "subagent-dead"}
	var r Reducer
	_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("close-fail", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_close", Input: input,
	})})
	card := lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: subagentStepMessage("close-fail", tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: "subagent_close", Input: input,
		Error: "running subagent not found",
	})}))
	if card.Summary != "Failed to stop 1 task" {
		t.Fatalf("summary = %q, want Failed to stop 1 task", card.Summary)
	}
	painted := renderFanoutForTest(card)
	if len(painted) < 2 || painted[1] != "  └ running subagent not found" {
		t.Fatalf("body must open with the └ corner:\n%s", strings.Join(painted, "\n"))
	}

	multi := renderFanoutForTest(Frame{
		Kind: FrameFanout, Final: true, Summary: "Failed to stop 1 task",
		FanoutCallStatus: "failed", FanoutCallError: "first reason\nsecond detail",
	})
	if len(multi) < 3 || multi[1] != "  └ first reason" || multi[2] != "    second detail" {
		t.Fatalf("multi-line call error must keep continuation indent under the corner:\n%s", strings.Join(multi, "\n"))
	}

	empty := renderFanoutForTest(Frame{
		Kind: FrameFanout, Final: true, Summary: "Listed 0 tasks", FanoutQuery: true,
	})
	if len(empty) < 2 || empty[1] != "  └ (no output)" {
		t.Fatalf("empty body placeholder must also open with the └ corner:\n%s", strings.Join(empty, "\n"))
	}
}

// A dispatched subagent that ran and then failed: its row carries the
// described reason, and the call's own failure — the same failure, as the raw
// error text the tool returned — must not be said a second time under the
// header. The header still says the call failed.
func TestFailedDispatchCardSaysWhyOnceOnTheTaskRow(t *testing.T) {
	t0 := time.Unix(1790000000, 0).UTC()
	input := map[string]any{
		"title": "执行计划 137 shell 正文", "task": "执行 plans/137",
		"subagent_type": "general-purpose",
	}
	const described = "The usage limit has been reached (HTTP 429 Too Many Requests)"
	const raw = `tool subagent_run: error, status code: 429, status: 429 Too Many Requests, message: {"error":{"message":"The usage limit has been reached"}}`
	var r Reducer
	_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("run-fail", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_run", Input: input,
	})})
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID: "subagent-137", AgentType: "general-purpose", TaskID: "subagent-137",
		Title: "执行计划 137 shell 正文", Task: "执行 plans/137",
		ParentToolCallID: "run-fail", TaskIndex: 0, ExecutionID: "exec-137", Timestamp: t0,
	})
	_ = r.Reduce(SubagentEndedMsg{
		AgentID: "subagent-137", AgentType: "general-purpose", TaskID: "subagent-137",
		Status: "failed", Error: described,
		ParentToolCallID: "run-fail", TaskIndex: 0, ExecutionID: "exec-137",
		FinishedAt: t0.Add(754 * time.Second), Timestamp: t0.Add(754 * time.Second),
	})
	card := lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: subagentStepMessage("run-fail", tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: "subagent_run", Input: input, Error: raw,
		Duration: 754 * time.Second,
	})}))

	if card.Summary != "Failed to run 1 general-purpose task" {
		t.Fatalf("summary = %q, want the call still reported as failed", card.Summary)
	}
	if card.FanoutCallError != "" {
		t.Fatalf("call error = %q, want none: the task row already says why", card.FanoutCallError)
	}
	painted := strings.Join(renderFanoutForTest(card), "\n")
	if strings.Contains(painted, "status code: 429") {
		t.Fatalf("the raw call error is still painted:\n%s", painted)
	}
	if n := strings.Count(painted, "The usage limit has been reached"); n != 1 {
		t.Fatalf("the reason is painted %d times, want exactly once:\n%s", n, painted)
	}
}

// A subagent_* call recorded before plan 425 D1 kept the same prefix in its
// stored body. Its replayed fanout card draws the call error from that body, so
// the prefix reaches the card through this path too: the reason the card draws
// is bare, exactly as the web draws the same row.
func TestReplayFailedFanoutCallErrorIsBare(t *testing.T) {
	const why = `No agent named "x". Run peer_list to see who is reachable.`
	var r Reducer
	fs := &fanoutState{}
	r.applySubagentCallCompletion(fs, Message{
		ToolName: "subagent_send",
		Content:  "**error** (subagent_send)\n\n```\ntool subagent_send: " + why + "\n```",
		ToolMeta: tool.ToolMeta{ToolName: "subagent_send", Status: "failed"},
	})
	if got := fanoutDrawnCallError(fs); got != why {
		t.Fatalf("drawn call error = %q, want the bare reason %q", got, why)
	}
}

// A subagent card's header follows how its own call ended, the way a tool
// card's follows its status (toolHeaderColor): failed is red, canceled is
// gray, a call that ended well keeps the amber. "Failed to check 1 task" in
// amber read as one more finished call (owner 2026-11-25, who also asked for
// the canceled card to match a canceled tool card's gray). The colour follows
// the frame's own status, never the drawn call error — a dispatch whose agent
// failed says why on its task row and draws no call error, and its head is red
// all the same. Live reduces the started and the completed message; a replay
// reduces the completed row alone.
func TestSubagentCardHeaderColourFollowsItsCallStatus(t *testing.T) {
	forceColorProfile(t)
	statusInput := map[string]any{"task_id": "nope"}
	const notFound = "tool subagent_status: subagent not found"
	statusDone := func(err string) Message {
		return subagentStepMessage("status", tool.StepEvent{
			Kind: tool.StepKindToolCompleted, ToolName: "subagent_status", Input: statusInput, Error: err,
			Duration: 200 * time.Millisecond,
		})
	}
	runInput := map[string]any{
		"title": "执行计划 137 shell 正文", "task": "执行 plans/137",
		"subagent_type": "general-purpose",
	}
	const described = "The usage limit has been reached (HTTP 429 Too Many Requests)"
	const raw = `tool subagent_run: error, status code: 429`
	agentFailed := func(t *testing.T) Frame {
		t0 := time.Unix(1790000000, 0).UTC()
		var r Reducer
		_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("run", tool.StepEvent{
			Kind: tool.StepKindToolStarted, ToolName: "subagent_run", Input: runInput,
		})})
		_ = r.Reduce(SubagentSpawnedMsg{
			AgentID: "subagent-137", AgentType: "general-purpose", TaskID: "subagent-137",
			Title: "执行计划 137 shell 正文", Task: "执行 plans/137",
			ParentToolCallID: "run", TaskIndex: 0, ExecutionID: "exec-137", Timestamp: t0,
		})
		_ = r.Reduce(SubagentEndedMsg{
			AgentID: "subagent-137", AgentType: "general-purpose", TaskID: "subagent-137",
			Status: "failed", Error: described,
			ParentToolCallID: "run", TaskIndex: 0, ExecutionID: "exec-137",
			FinishedAt: t0.Add(754 * time.Second), Timestamp: t0.Add(754 * time.Second),
		})
		return lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: subagentStepMessage("run", tool.StepEvent{
			Kind: tool.StepKindToolCompleted, ToolName: "subagent_run", Input: runInput, Error: raw,
			Duration: 754 * time.Second,
		})}))
	}
	cases := []struct {
		name   string
		status string
		// header is the text the head must start with; the canceled label
		// names a task the started row never titled, so only its verb is pinned.
		header string
		sgr    string
		card   func(t *testing.T) Frame
	}{
		{"status failed, live", "failed", "Failed to check 1 task", "1;38;5;203", func(t *testing.T) Frame {
			var r Reducer
			_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("status", tool.StepEvent{
				Kind: tool.StepKindToolStarted, ToolName: "subagent_status", Input: statusInput,
			})})
			return lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: statusDone(notFound)}))
		}},
		{"status failed, replay", "failed", "Failed to check 1 task", "1;38;5;203", func(t *testing.T) Frame {
			var r Reducer
			return lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: statusDone(notFound)}))
		}},
		{"agent failed, reason on the row", "failed", "Failed to run 1 general-purpose task", "1;38;5;203", agentFailed},
		{"call canceled", "canceled", "Canceled ", "1;38;5;244", func(t *testing.T) Frame {
			var r Reducer
			_ = r.Reduce(RunStartedMsg{RunID: "run-c"})
			_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("wait-c", tool.StepEvent{
				Kind: tool.StepKindToolStarted, ToolName: "subagent_wait",
				Input: map[string]any{"task_id": "subagent-6e5c"},
			})})
			return lastFanoutFrame(t, r.Reduce(RunEndedMsg{RunID: "run-c"}))
		}},
		{"call completed", "", "Checked 1 task", "1;38;5;214", func(t *testing.T) Frame {
			var r Reducer
			return lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: statusDone("")}))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			card := tc.card(t)
			if card.FanoutCallStatus != tc.status {
				t.Fatalf("FanoutCallStatus = %q, want %q", card.FanoutCallStatus, tc.status)
			}
			if !card.Final || !strings.HasPrefix(card.Summary, tc.header) {
				t.Fatalf("summary = %q final=%v, want a settled card starting %q", card.Summary, card.Final, tc.header)
			}
			vm := viewModel{}
			vm.append(card)
			vr := renderViewport(&vm, 120, 42, 0, DiffThemeDark)
			for _, row := range vr.lines {
				if !strings.HasPrefix(stripANSI(row), "● "+tc.header) {
					continue
				}
				cells, _ := rowColumnStates(row, "")
				colored := 0
				for i, c := range cells {
					switch c {
					case "":
					case tc.sgr:
						colored++
					default:
						t.Fatalf("cell %d wears SGR %q, want only %q on this row: %q", i, c, tc.sgr, row)
					}
				}
				// The marker and every rune of the head wear the state colour.
				if cells[0] != tc.sgr || colored < 1+len([]rune(tc.header)) {
					t.Fatalf("marker SGR %q, %d colored cells for %q, want the marker and the whole head in %q: %q",
						cells[0], colored, tc.header, tc.sgr, row)
				}
				return
			}
			t.Fatalf("header row %q not found:\n%s", tc.header, stripANSI(strings.Join(vr.lines, "\n")))
		})
	}
}

func TestCancelledTasksAreCountedOnTheCard(t *testing.T) {
	t0 := time.Unix(1790000000, 0).UTC()
	input := map[string]any{"tasks": []any{
		map[string]any{"prompt": "任务16", "subagent_type": "general-purpose"},
		map[string]any{"prompt": "任务17", "subagent_type": "general-purpose"},
		map[string]any{"prompt": "任务18", "subagent_type": "general-purpose"},
	}}
	var r Reducer
	_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fan-3", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_fanout", Input: input,
	})})
	for i, status := range []string{"ok", "cancelled", "cancelled"} {
		agent := fmt.Sprintf("subagent-%d", i)
		_ = r.Reduce(SubagentSpawnedMsg{
			AgentID: agent, AgentType: "general-purpose", TaskID: agent,
			ParentToolCallID: "fan-3", TaskIndex: i, ExecutionID: fmt.Sprintf("exec-%d", i), Timestamp: t0,
		})
		_ = r.Reduce(SubagentEndedMsg{
			AgentID: agent, TaskID: agent, Status: status,
			ParentToolCallID: "fan-3", TaskIndex: i, ExecutionID: fmt.Sprintf("exec-%d", i), Timestamp: t0.Add(time.Minute),
		})
	}
	card := lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fan-3", tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: "subagent_fanout", Input: input,
		Output: map[string]any{"output": `{"results":[{"index":0,"ok":true},{"index":1,"ok":true},{"index":2,"ok":true}]}`},
	})}))
	if card.Summary != "Ran 3 general-purpose tasks 1 done, 2 cancelled" {
		t.Fatalf("summary = %q, want Ran 3 general-purpose tasks 1 done, 2 cancelled", card.Summary)
	}
	for _, line := range fanoutContentLines(card.Content) {
		if strings.Contains(line, "任务17") || strings.Contains(line, "任务18") {
			if !strings.HasPrefix(strings.TrimSpace(line), "×") {
				t.Fatalf("cancelled row must carry ×: %q", line)
			}
		}
	}
}

func TestSpawnWithoutItsCallNeverJoinsAnotherCard(t *testing.T) {
	input := map[string]any{"tasks": []any{
		map[string]any{"prompt": "任务16 migrate 导入", "subagent_type": "general-purpose"},
		map[string]any{"prompt": "任务17 扩展目录", "subagent_type": "general-purpose"},
	}}
	var r Reducer
	before := lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fan-2", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_fanout", Input: input,
	})}))
	ev := r.Reduce(SubagentSpawnedMsg{
		AgentID: "subagent-77c0", AgentType: "explore", TaskID: "subagent-77c0",
		Title: "查找所有调用点", ParentToolCallID: "other-call", TaskIndex: 0, ExecutionID: "exec-x",
		Timestamp: time.Unix(1790000000, 0).UTC(),
	})
	var foreign *Frame
	for i := range ev.Frames {
		if ev.Frames[i].Kind == FrameFanout {
			foreign = &ev.Frames[i]
		}
	}
	if foreign == nil {
		t.Fatalf("a dispatch without its call must open its own card: %#v", ev.Frames)
	}
	if !strings.HasPrefix(foreign.StepID, "subagent-exec:") {
		t.Fatalf("standalone card StepID = %q, want the subagent-exec: prefix", foreign.StepID)
	}
	if foreign.Summary != "Running 1 explore task…" {
		t.Fatalf("standalone card header = %q", foreign.Summary)
	}
	after := r.findFanoutByStepID("fan-2")
	if after == nil {
		t.Fatal("the fanout card vanished")
	}
	for i, task := range after.Tasks {
		if task.AgentID == "subagent-77c0" {
			t.Fatalf("the foreign agent joined task %d: %#v", i, task)
		}
	}
	for i, line := range fanoutContentLines(before.Content) {
		want := []string{"任务16 migrate 导入", "任务17 扩展目录"}
		if i < len(want) && strings.TrimSpace(line) != want[i] {
			t.Fatalf("fanout row %d = %q, want %q", i, line, want[i])
		}
	}
	for _, agent := range before.FanoutLineAgents {
		if agent == "subagent-77c0" {
			t.Fatalf("the foreign agent owns a fanout row: %#v", before.FanoutLineAgents)
		}
	}
}

func TestContinueLeavesTheOriginalCardAlone(t *testing.T) {
	t0 := time.Unix(1790000000, 0).UTC()
	input := map[string]any{"tasks": []any{
		map[string]any{"prompt": "任务16 migrate 导入", "subagent_type": "general-purpose"},
		map[string]any{"prompt": "任务17 扩展目录", "subagent_type": "general-purpose"},
	}}
	var r Reducer
	_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fan-4", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_fanout", Input: input,
	})})
	for i := range [2]int{} {
		agent := fmt.Sprintf("subagent-%d", i)
		_ = r.Reduce(SubagentSpawnedMsg{
			AgentID: agent, AgentType: "general-purpose", TaskID: agent,
			ParentToolCallID: "fan-4", TaskIndex: i, ExecutionID: fmt.Sprintf("exec-%d", i), Timestamp: t0,
		})
		_ = r.Reduce(SubagentEndedMsg{
			AgentID: agent, TaskID: agent, Status: "ok",
			ParentToolCallID: "fan-4", TaskIndex: i, ExecutionID: fmt.Sprintf("exec-%d", i), Timestamp: t0.Add(time.Minute),
		})
	}
	settled := lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fan-4", tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: "subagent_fanout", Input: input,
		Output: map[string]any{"output": `{"results":[{"index":0,"ok":true},{"index":1,"ok":true}]}`},
	})}))

	// Continue the second task through its own call.
	contInput := map[string]any{"task_id": "subagent-1", "message": "继续做扩展目录"}
	_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("cont-1", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_continue", Input: contInput,
	})})
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID: "subagent-1", AgentType: "general-purpose", TaskID: "subagent-1", Title: "任务17 扩展目录",
		ParentToolCallID: "cont-1", TaskIndex: 0, ExecutionID: "exec-cont", Timestamp: t0.Add(2 * time.Minute),
	})
	_ = r.Reduce(SubagentEndedMsg{
		AgentID: "subagent-1", TaskID: "subagent-1", Status: "ok",
		ParentToolCallID: "cont-1", TaskIndex: 0, ExecutionID: "exec-cont", Timestamp: t0.Add(3 * time.Minute),
	})
	contCard := lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: subagentStepMessage("cont-1", tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: "subagent_continue", Input: contInput,
		Output:   map[string]any{"output": `{"record":{"task_id":"subagent-1","agent_type":"general-purpose","title":"任务17 扩展目录","status":"ok","execution_id":"exec-cont","started_at":1790000120,"finished_at":1790000180}}`},
		Duration: time.Minute,
	})}))
	if contCard.Summary != "Continued 1 general-purpose task" {
		t.Fatalf("continue header = %q, want Continued 1 general-purpose task", contCard.Summary)
	}
	if after := r.findFanoutByStepID("fan-4"); after == nil || emitFanoutContent(after) != settled.Content {
		t.Fatalf("the original card changed:\n%s\nvs\n%s", emitFanoutContent(after), settled.Content)
	}
}

// emitFanoutContent re-renders a fanout state's content for comparison.
func emitFanoutContent(fs *fanoutState) string {
	if fs == nil {
		return ""
	}
	content, _, _ := renderFanoutContent(fs)
	return content
}

// fanoutStateIDsOf lists the open card ids, for assertions about which cards
// exist.
func fanoutStateIDsOf(r *Reducer) []string {
	ids := make([]string, 0, len(r.fanoutStates))
	for id := range r.fanoutStates {
		ids = append(ids, id)
	}
	return ids
}

func TestNestedDispatchCardBelongsToItsAgentView(t *testing.T) {
	var r Reducer
	card := lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: Message{
		Kind: MsgKindTool, StepID: "nested-1", ToolName: "subagent_run", AgentID: "task-a",
		ToolMeta: tool.BuildToolMeta(tool.StepEvent{
			Kind: tool.StepKindToolStarted, ToolName: "subagent_run",
			Input: map[string]any{"task": "查找所有调用点", "subagent_type": "explore"},
		}),
		ToolPhase: tool.StepKindToolStarted,
	}}))
	if card.AgentID != "task-a" {
		t.Fatalf("nested card AgentID = %q, want task-a", card.AgentID)
	}
}

// A subagent's own subagent_* call reaches the surface through the run-event
// mirror, whose meta conversion once dropped the card facts: the nested
// dispatch then fell back to a generic tool card in the subagent's view
// instead of the subagent card the preview shows.
func TestNestedDispatchMirroredThroughRunEventsKeepsItsCard(t *testing.T) {
	evt := event.NewRunEvent("r-1", "run-n", "s1", event.RunEventToolCompleted,
		event.ToolCallCompletedPayload{
			StepID: "nested-2", ToolName: "subagent_run", DurationSeconds: 0.03,
			Data: "tool subagent_run: persist subagent run: FOREIGN KEY constraint failed",
			DisplayFacts: tool.CardFactsJSON(tool.StepEvent{
				Kind: tool.StepKindToolCompleted, ToolName: "subagent_run",
				Error: "tool subagent_run: persist subagent run: FOREIGN KEY constraint failed",
			}),
			ToolMeta: event.ToolCallMeta{
				ToolName: "subagent_run", Status: "failed", AgentID: "task-a",
				SubagentCall: &event.SubagentCall{
					Verb: "run",
					Tasks: []event.SubagentCallTask{{
						Index: 0, Title: "总结 README 内容", AgentType: "explore", Status: "failed",
					}},
				},
			},
		}, time.Unix(100, 0).UTC())
	var p event.ToolCallCompletedPayload
	if err := json.Unmarshal(evt.Payload, &p); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	msg := subagentToolStepMsg(evt, p.StepID, p.ToolName, "", p.ToolMeta, evt.Type)
	msg.Msg.Facts = p.DisplayFacts
	msg.Msg.Content = renderStepBodyWithCards(testStepCards, p.DisplayFacts, tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: p.ToolName, Error: "tool subagent_run: persist subagent run: FOREIGN KEY constraint failed",
	})
	msg.Msg.Duration = time.Duration(p.DurationSeconds * float64(time.Second))

	var r Reducer
	card := lastFanoutFrame(t, r.Reduce(msg))
	if card.AgentID != "task-a" {
		t.Fatalf("nested card AgentID = %q, want task-a", card.AgentID)
	}
	if card.Summary != "Failed to run 1 explore task" {
		t.Fatalf("nested card summary = %q, want Failed to run 1 explore task", card.Summary)
	}
	if !strings.Contains(card.FanoutCallError, "FOREIGN KEY constraint failed") {
		t.Fatalf("nested card lost the call's error: %q", card.FanoutCallError)
	}
}

func TestRuntimeDispatchedAgentGetsACardNotStatusLines(t *testing.T) {
	t0 := time.Unix(1790000000, 0).UTC()
	var r Reducer
	spawn := r.Reduce(SubagentSpawnedMsg{
		AgentID: "plan-review-4f1a", AgentType: "plan-reviewer", TaskID: "plan-review-4f1a",
		Title: "Plan review", ExecutionID: "exec-r", Timestamp: t0,
	})
	end := r.Reduce(SubagentEndedMsg{
		AgentID: "plan-review-4f1a", TaskID: "plan-review-4f1a", Status: "ok",
		ExecutionID: "exec-r", Timestamp: t0.Add(2 * time.Minute),
	})
	for _, ev := range []EventResult{spawn, end} {
		for _, f := range ev.Frames {
			if f.Kind == FrameStatus {
				t.Fatalf("the lifecycle text lines are gone, got %#v", f)
			}
		}
	}
	card := lastFanoutFrame(t, end)
	if card.Summary != "Ran 1 plan-reviewer task" {
		t.Fatalf("summary = %q, want Ran 1 plan-reviewer task", card.Summary)
	}
	if !strings.HasPrefix(strings.TrimSpace(fanoutContentLines(card.Content)[0]), "✓ Plan review") {
		t.Fatalf("card row = %q, want ✓ Plan review", fanoutContentLines(card.Content)[0])
	}
}

func TestSettledTaskHasNoToolUseStatsLine(t *testing.T) {
	t0 := time.Unix(1790000000, 0).UTC()
	input := map[string]any{"tasks": []any{
		map[string]any{"prompt": "任务16 migrate 导入", "subagent_type": "general-purpose"},
		map[string]any{"prompt": "任务17 扩展目录", "subagent_type": "general-purpose"},
	}}
	var r Reducer
	_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fan-5", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_fanout", Input: input,
	})})
	statuses := []string{"ok", "failed"}
	for i, status := range statuses {
		agent := fmt.Sprintf("subagent-f%d", i)
		_ = r.Reduce(SubagentSpawnedMsg{
			AgentID: agent, AgentType: "general-purpose", TaskID: agent,
			ParentToolCallID: "fan-5", TaskIndex: i, ExecutionID: fmt.Sprintf("exec-f%d", i), Timestamp: t0,
		})
		for j := 0; j < 3; j++ {
			_ = r.Reduce(NewMessageMsg{Msg: Message{
				Kind: MsgKindTool, StepID: fmt.Sprintf("step-%d-%d", i, j), ToolName: "shell",
				ToolMeta: tool.ToolMeta{Invocation: fmt.Sprintf("tool %d of %d", j, i)}, AgentID: agent,
				ToolPhase: tool.StepKindToolStarted,
			}})
		}
		_ = r.Reduce(SubagentEndedMsg{
			AgentID: agent, TaskID: agent, Status: status, Error: map[bool]string{true: "上游连接中断（EOF）", false: ""}[status == "failed"],
			ParentToolCallID: "fan-5", TaskIndex: i, ExecutionID: fmt.Sprintf("exec-f%d", i), Timestamp: t0.Add(time.Minute),
		})
	}
	card := lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fan-5", tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: "subagent_fanout", Input: input,
		Output: map[string]any{"output": `{"results":[{"index":0,"ok":true},{"index":1,"error":"upstream EOF"}]}`},
	})}))
	assertNoStatsLine(t, card.Content)
	if !strings.Contains(card.Content, "上游连接中断（EOF）") {
		t.Fatalf("card lost the failed task's reason:\n%s", card.Content)
	}
	if got := strings.Count(card.Content, "… +2 tool uses"); got != 2 {
		t.Fatalf("overflow rows = %d, want one per task:\n%s", got, card.Content)
	}
}

func TestTaskRowsShowLiveAndFinalElapsed(t *testing.T) {
	t0 := time.Unix(1790000000, 0).UTC()
	input := map[string]any{"tasks": []any{
		map[string]any{"prompt": "任务16 migrate 导入", "subagent_type": "general-purpose"},
		map[string]any{"prompt": "任务17 扩展目录", "subagent_type": "general-purpose"},
	}}
	var r Reducer
	_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("fan-6", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_fanout", Input: input,
	})})
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID: "subagent-t1", AgentType: "general-purpose", TaskID: "subagent-t1",
		ParentToolCallID: "fan-6", TaskIndex: 0, ExecutionID: "exec-t1", Timestamp: t0,
	})
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID: "subagent-t2", AgentType: "general-purpose", TaskID: "subagent-t2",
		ParentToolCallID: "fan-6", TaskIndex: 1, ExecutionID: "exec-t2", Timestamp: t0.Add(time.Second),
	})
	card := lastFanoutFrame(t, r.Reduce(SubagentEndedMsg{
		AgentID: "subagent-t2", TaskID: "subagent-t2", Status: "ok",
		ParentToolCallID: "fan-6", TaskIndex: 1, ExecutionID: "exec-t2",
		FinishedAt: t0.Add(75 * time.Second), Timestamp: t0.Add(75 * time.Second),
	}))
	lines := fanoutContentLines(card.Content)
	ended := fanoutClockOfLine(card, lines, "任务17 扩展目录")
	if !ended.Start.Equal(t0.Add(time.Second)) || !ended.End.Equal(t0.Add(75*time.Second)) {
		t.Fatalf("ended clock = %+v, want t0+1s..t0+75s", ended)
	}
	if live := fanoutClockOfLine(card, lines, "任务16 migrate 导入"); !live.End.IsZero() {
		t.Fatalf("still-running clock already ended: %+v", live)
	}

	restore := fanoutClockNow
	fanoutClockNow = func() time.Time { return t0.Add(200 * time.Second) }
	defer func() { fanoutClockNow = restore }()
	painted := renderFanoutForTest(card)
	sawFinal, sawLive := false, false
	for _, line := range painted {
		switch {
		case strings.Contains(line, "任务17 扩展目录"):
			if !strings.HasSuffix(strings.TrimSpace(line), "1m 14s") {
				t.Fatalf("ended row = %q, want the 1m 14s final elapsed", line)
			}
			sawFinal = true
		case strings.Contains(line, "任务16 migrate 导入"):
			if !strings.HasSuffix(strings.TrimSpace(line), "3m 20s") {
				t.Fatalf("running row = %q, want the 3m 20s live clock", line)
			}
			sawLive = true
		}
	}
	if !sawFinal || !sawLive {
		t.Fatalf("card lost a task row:\n%s", strings.Join(painted, "\n"))
	}

	// A single-task dispatch card names its duration on the task row alone.
	single := map[string]any{"task": "追踪", "subagent_type": "explore"}
	var r2 Reducer
	_ = r2.Reduce(NewMessageMsg{Msg: subagentStepMessage("run-2", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_run", Input: single,
	})})
	singleCard := lastFanoutFrame(t, r2.Reduce(NewMessageMsg{Msg: subagentStepMessage("run-2", tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: "subagent_run", Input: single,
		Output:   map[string]any{"output": `{"task_id":"subagent-z","status":"ok","finished_at":1790000182,"agent_type":"explore"}`},
		Duration: 182 * time.Second,
	})}))
	if singleCard.Summary != "Ran 1 explore task" {
		t.Fatalf("single-task header = %q, want Ran 1 explore task without a duration", singleCard.Summary)
	}
	for _, line := range renderFanoutForTest(singleCard) {
		if strings.HasPrefix(strings.TrimSpace(line), "●") && strings.Contains(line, formatWorkingElapsed(182*time.Second)) {
			t.Fatalf("single-task header repeats the duration: %q", line)
		}
	}
}

func TestQueryRowFollowsItsExecutionToTheEnd(t *testing.T) {
	t0 := time.Unix(1790000000, 0).UTC()
	var r Reducer
	sendInput := map[string]any{"title": "计划001 Go车道实施", "task": "读 README", "subagent_type": "general-purpose"}
	_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("send-9", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_send", Input: sendInput,
	})})
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID: "subagent-9a", AgentType: "general-purpose", TaskID: "subagent-9a", Title: "计划001 Go车道实施",
		ParentToolCallID: "send-9", TaskIndex: 0, ExecutionID: "exec-9", Timestamp: t0,
	})
	closeCard := lastFanoutFrame(t, r.Reduce(NewMessageMsg{Msg: subagentStepMessage("close-9", tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: "subagent_close",
		Input:    map[string]any{"task_id": "subagent-9a"},
		Output:   map[string]any{"output": `{"status":"cancel_requested","record":{"task_id":"subagent-9a","agent_type":"general-purpose","title":"计划001 Go车道实施","status":"running","execution_id":"exec-9","started_at":1790000000}}`},
		Duration: 30 * time.Millisecond,
	})}))
	lines := fanoutContentLines(closeCard.Content)
	if got := strings.TrimSpace(lines[0]); !strings.HasPrefix(got, "计划001") {
		t.Fatalf("query row = %q, want the running task without an icon", got)
	}
	if !strings.Contains(closeCard.Content, "stop requested") {
		t.Fatalf("query row lost its phrase:\n%s", closeCard.Content)
	}

	// The execution the row follows ends later: the row settles with it, and
	// the settled card is re-emitted — state no frame carries never repaints
	// the screen, whose row would keep walking its running clock past the end.
	endedFrames := r.Reduce(SubagentEndedMsg{
		AgentID: "subagent-9a", TaskID: "subagent-9a", Status: "cancelled",
		ParentToolCallID: "send-9", TaskIndex: 0, ExecutionID: "exec-9",
		FinishedAt: t0.Add(302 * time.Second), Timestamp: t0.Add(302 * time.Second),
	})
	var settledCard Frame
	for _, f := range endedFrames.Frames {
		if f.Kind == FrameFanout && f.StepID == "close-9" {
			settledCard = f
		}
	}
	if settledCard.StepID == "" {
		t.Fatalf("the ended execution did not re-emit the close card it settled: %d frames", len(endedFrames.Frames))
	}
	lines = fanoutContentLines(settledCard.Content)
	if got := strings.TrimSpace(lines[0]); !strings.HasPrefix(got, "×") {
		t.Fatalf("settled query row = %q, want the cancelled icon", got)
	}
	if !strings.Contains(settledCard.Content, "\x1b[90m×") {
		t.Fatalf("the cancelled row must carry the muted grey ×:\n%s", settledCard.Content)
	}
	if !strings.Contains(settledCard.Content, "stop requested") {
		t.Fatalf("settled query row lost its phrase:\n%s", settledCard.Content)
	}
	if clock := fanoutClockOfLine(settledCard, lines, "计划001"); !clock.End.Equal(t0.Add(302 * time.Second)) {
		t.Fatalf("settled query clock = %+v, want the execution's stop", clock)
	}
}

func TestAbandonedExecutionEndsAtItsRealStopTime(t *testing.T) {
	t0 := time.Unix(1790000000, 0).UTC()
	const reason = "The process running this turn stopped before it finished."
	var r Reducer
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID: "subagent-ab", AgentType: "general-purpose", TaskID: "subagent-ab", Title: "核对迁移",
		Timestamp: t0,
	})
	card := lastFanoutFrame(t, r.Reduce(SubagentEndedMsg{
		AgentID: "subagent-ab", TaskID: "subagent-ab", Status: "failed", Error: reason,
		FinishedAt: t0.Add(30 * time.Second), Timestamp: t0.Add(2 * time.Hour),
	}))
	lines := fanoutContentLines(card.Content)
	if got := strings.TrimSpace(lines[0]); !strings.HasPrefix(got, "✗ 核对迁移") {
		t.Fatalf("row = %q, want the failed icon and the task name", got)
	}
	if !strings.Contains(card.Content, reason) {
		t.Fatalf("row lost the reaper's reason:\n%s", card.Content)
	}
	if clock := fanoutClockOfLine(card, lines, "核对迁移"); !clock.End.Equal(t0.Add(30 * time.Second)) {
		t.Fatalf("clock = %+v, want the execution's real stop at t0+30s", clock)
	}
	restore := fanoutClockNow
	fanoutClockNow = func() time.Time { return t0.Add(2 * time.Hour) }
	defer func() { fanoutClockNow = restore }()
	for _, line := range renderFanoutForTest(card) {
		if strings.Contains(line, "核对迁移") && !strings.HasSuffix(strings.TrimSpace(line), "30s") {
			t.Fatalf("row = %q, want the 30s final elapsed, not two hours", line)
		}
	}
}

func TestPlanReviewCardUsesTheDispatchVerbs(t *testing.T) {
	t0 := time.Unix(1790000000, 0).UTC()
	var r Reducer
	started := lastFanoutFrame(t, r.Reduce(PlanReviewStartedMsg{ReviewID: "rv-1", Provider: "zhipuai", Model: "glm-5.3-flash"}))
	if started.Summary != "Starting 1 plan-reviewer task…" {
		t.Fatalf("header = %q, want Starting 1 plan-reviewer task…", started.Summary)
	}
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID: "plan-review-4f1a", AgentType: "plan-reviewer", TaskID: "plan-review-4f1a",
		Title: "Plan review", ParentToolCallID: "rv-1", TaskIndex: 0, ExecutionID: "exec-rv1", Timestamp: t0,
	})
	running := lastFanoutFrame(t, r.Reduce(SubagentSpawnedMsg{
		AgentID: "plan-review-4f1a", AgentType: "plan-reviewer", TaskID: "plan-review-4f1a",
		Title: "Plan review", ParentToolCallID: "rv-1", TaskIndex: 0, ExecutionID: "exec-rv1", Timestamp: t0,
	}))
	if running.Summary != "Running 1 plan-reviewer task…" {
		t.Fatalf("header = %q, want Running 1 plan-reviewer task…", running.Summary)
	}
	for _, id := range fanoutStateIDsOf(&r) {
		if strings.HasPrefix(id, "subagent-exec:") {
			t.Fatalf("the reviewer opened a standalone card beside its review card: %v", fanoutStateIDsOf(&r))
		}
	}
	done := lastFanoutFrame(t, r.Reduce(SubagentEndedMsg{
		AgentID: "plan-review-4f1a", TaskID: "plan-review-4f1a", Status: "ok",
		ParentToolCallID: "rv-1", TaskIndex: 0, ExecutionID: "exec-rv1", Timestamp: t0.Add(2 * time.Minute),
	}))
	if done.Summary != "Ran 1 plan-reviewer task" {
		t.Fatalf("header = %q, want Ran 1 plan-reviewer task", done.Summary)
	}

	// A review that never started reports the failure it was stopped by.
	var r2 Reducer
	_ = r2.Reduce(PlanReviewStartedMsg{ReviewID: "rv-2", Provider: "zhipuai", Model: "glm-5.3-flash"})
	const why = "model zhipuai/glm-5.3-flash is not configured for this session"
	failed := lastFanoutFrame(t, r2.Reduce(PlanReviewReviewedMsg{ReviewID: "rv-2", Provider: "zhipuai", Model: "glm-5.3-flash", Outcome: "failed", Error: why}))
	if failed.Summary != "Failed to start 1 plan-reviewer task" {
		t.Fatalf("header = %q, want Failed to start 1 plan-reviewer task", failed.Summary)
	}
	if failed.FanoutCallError != why {
		t.Fatalf("call error = %q, want %q", failed.FanoutCallError, why)
	}
	painted := renderFanoutForTest(failed)
	if len(painted) < 2 || painted[1] != "  └ "+why {
		t.Fatalf("first body line must be the corner plus the error:\n%s", strings.Join(painted, "\n"))
	}
}

// The exit-plan gate's wait holds no card on any surface, and the reducer's
// tool-message entry is the one place that rule is enforced: the main agent's
// own step hook, the published-event funnel and replay all hand their tool
// messages to it. The wait's settled answers — the exit itself, the denial,
// the failure — are ordinary cards and must keep painting, and so must every
// other tool's running frame.
func TestReducerHoldsNoCardForTheExitGateWait(t *testing.T) {
	for _, tc := range []struct {
		name     string
		tool     string
		status   string
		feedback string
		wantCard bool
	}{
		{name: "running", tool: "exit_plan_mode", status: "running"},
		{name: "awaiting approval", tool: "exit_plan_mode", status: "awaiting approval"},
		{name: "canceled", tool: "exit_plan_mode", status: "canceled"},
		{name: "completed", tool: "exit_plan_mode", status: "completed", wantCard: true},
		// A refusal the surface already answered in words of its own — the
		// TUI's "✗ You canceled …" line — leaves no card behind; only the
		// user's own words are worth drawing.
		{name: "denied without the user's words", tool: "exit_plan_mode", status: "denied"},
		{name: "denied in the user's words", tool: "exit_plan_mode", status: "denied", feedback: "split the milestones first", wantCard: true},
		{name: "failed", tool: "exit_plan_mode", status: "failed", wantCard: true},
		{name: "other tools keep their running card", tool: "shell", status: "running", wantCard: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r Reducer
			got := r.Reduce(NewMessageMsg{Msg: Message{
				Kind:     MsgKindTool,
				StepID:   "call-exit",
				ToolName: tc.tool,
				ToolMeta: tool.ToolMeta{ToolName: tc.tool, Status: tc.status, DenyFeedback: tc.feedback},
			}}).Frames
			cards := 0
			for _, f := range got {
				if f.Kind == FrameTool {
					cards++
				}
			}
			if tc.wantCard && cards != 1 {
				t.Fatalf("a settled answer must paint exactly one card, got %d: %#v", cards, got)
			}
			if !tc.wantCard && cards != 0 {
				t.Fatalf("the gate's wait must hold no card, got %d: %#v", cards, got)
			}
		})
	}

	// A held call still ends the response that issued it: the streamed text
	// is sealed exactly as a drawn card would have sealed it, so the wait
	// leaves one final assistant frame and nothing of its own.
	var r Reducer
	_ = r.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "calling exit_plan_mode"}})
	got := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:     MsgKindTool,
		StepID:   "call-exit",
		ToolName: "exit_plan_mode",
		ToolMeta: tool.ToolMeta{ToolName: "exit_plan_mode", Status: "running"},
	}}).Frames
	if len(got) != 1 || got[0].Kind != FrameAssistant || got[0].Content != "calling exit_plan_mode" || !got[0].Final {
		t.Fatalf("the held call must seal the streamed text as one final assistant frame, got %#v", got)
	}
}

// A call a stop settled as canceled whose card would name no subject and carry
// no output is not drawn at all: the surface already says the run stopped (the
// conversation's "You stopped this run", a subagent's "Run stopped"), so such a
// card repeats it (owner 2026-11-23). A card that names its call or carries
// real output stays. The call still ends the response that issued it, exactly
// as a held gate does.
func TestReducerHoldsAStoppedCardThatSaysNothing(t *testing.T) {
	for _, tc := range []struct {
		name     string
		tool     string
		status   string
		content  string
		input    map[string]any
		wantCard bool
	}{
		{name: "a canceled ask has nothing to say", tool: "user_interaction", status: "canceled"},
		{name: "a canceled todo has nothing to say", tool: "session_todo", status: "canceled"},
		{name: "a canceled shell names its command", tool: "shell", status: "canceled", input: map[string]any{"command": "sleep 30"}, wantCard: true},
		{name: "a completed ask is the record of what was asked", tool: "user_interaction", status: "completed", wantCard: true},
		{name: "a failed ask is the record of what went wrong", tool: "user_interaction", status: "failed", wantCard: true},
		{name: "an ask that is still waiting keeps its card", tool: "user_interaction", status: "awaiting approval", wantCard: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r Reducer
			evt := tool.StepEvent{Kind: tool.StepKindToolCompleted, StepID: "call-1", ToolName: tc.tool, Input: tc.input}
			switch tc.status {
			case "canceled":
				evt.Canceled = true
			case "failed":
				evt.Error = "boom"
			case "awaiting approval":
				evt.ActionID = "act-1"
			}
			got := r.Reduce(NewMessageMsg{Msg: Message{
				Kind:      MsgKindTool,
				StepID:    "call-1",
				ToolName:  tc.tool,
				Content:   tc.content,
				Facts:     tool.CardFactsJSON(evt),
				ToolMeta:  tool.ToolMeta{ToolName: tc.tool, Status: tc.status, Input: tc.input},
				ToolPhase: tool.StepKindToolCompleted,
			}}).Frames
			cards := 0
			for _, f := range got {
				if f.Kind == FrameTool {
					cards++
				}
			}
			if tc.wantCard && cards != 1 {
				t.Fatalf("card count = %d, want the call's one card: %#v", cards, got)
			}
			if !tc.wantCard && cards != 0 {
				t.Fatalf("a stopped card that says nothing was drawn: %#v", got)
			}
		})
	}

	// Held back, it still seals the response that issued it — the same contract
	// the gate's wait keeps, so streamed text never runs into the next frame.
	var r Reducer
	_ = r.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "asking before continuing"}})
	got := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:     MsgKindTool,
		StepID:   "ask-1",
		ToolName: "user_interaction",
		Facts: tool.CardFactsJSON(tool.StepEvent{
			Kind: tool.StepKindToolCompleted, StepID: "ask-1", ToolName: "user_interaction", Canceled: true,
		}),
		ToolMeta: tool.ToolMeta{ToolName: "user_interaction", Status: "canceled"},
	}}).Frames
	if len(got) != 1 || got[0].Kind != FrameAssistant || got[0].Content != "asking before continuing" || !got[0].Final {
		t.Fatalf("the held call must seal the streamed text as one final assistant frame, got %#v", got)
	}
}

// The rule above is about a tool card and only a tool card: a subagent_* call
// is a card of its own built from the facts on its meta (before it becomes a
// task row), and an approval moves the roster and draws nothing. Neither may be
// swallowed by the "says nothing" test on the way to its own branch.
func TestReducerHoldsAStoppedCardOnlyForToolCards(t *testing.T) {
	// A query call carries no target worth drawing, so the "says nothing" test
	// alone would drop it — but its card is the task row the call settles.
	t.Run("a subagent call still reaches its own card", func(t *testing.T) {
		var r Reducer
		_ = r.Reduce(RunStartedMsg{RunID: "run-w"})
		msg := subagentStepMessage("wait-canceled", tool.StepEvent{
			Kind:     tool.StepKindToolCompleted,
			ToolName: "subagent_wait",
			Input:    map[string]any{"task_id": "subagent-6e5c"},
		})
		if msg.ToolMeta.SubagentCall == nil {
			t.Fatalf("this test needs a subagent call meta: %#v", msg.ToolMeta)
		}
		msg.ToolMeta.Status = "canceled"
		msg.Content = ""
		frames := r.Reduce(NewMessageMsg{Msg: msg}).Frames
		fanout := false
		for _, f := range frames {
			if f.Kind == FrameFanout {
				fanout = true
			}
		}
		if !fanout {
			t.Fatalf("the subagent call never reached its card: %#v", frames)
		}
	})

	// An approval is not a call: it moves the roster row and draws nothing. It
	// must not be read as a stopped tool card, whose branch would seal the
	// streamed text instead.
	t.Run("an approval moves the roster and seals nothing", func(t *testing.T) {
		var r Reducer
		r.upsertSubagentRoster("agent-a", "general-purpose", "", "", "waiting_approval", "exec-1")
		_ = r.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "answering the gate"}})
		frames := r.Reduce(NewMessageMsg{Msg: Message{
			Kind:     MsgKindTool,
			StepID:   "approval-1",
			ToolName: "shell",
			AgentID:  "agent-a",
			ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "canceled", Category: "approval"},
		}}).Frames
		if len(frames) != 0 {
			t.Fatalf("an approval must draw nothing, got %#v", frames)
		}
		if got := r.agentRoster["agent-a"].Status; got == "waiting_approval" {
			t.Fatalf("the approval never reached its own branch: roster status = %q", got)
		}
	})
}

// The two halves of one stopped ask must both hold, and neither alone is
// enough: the pending card the call drew while it waited is settled away by the
// ending, and the completion the stop published drew no card of its own. A fix
// that only taught one of them to skip would leave the other on screen.
func TestStoppedAskLeavesNeitherStaleNorEmptyCard(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	const agentID = "subagent-ask-1"
	var reducer Reducer
	live := func(msg Message) {
		for _, f := range reducer.Reduce(NewMessageMsg{Msg: msg}).Frames {
			r.RenderFrame(f)
		}
	}
	// The call starts: its pending card is drawn, the way live draws it.
	startedEvt := tool.StepEvent{Kind: tool.StepKindToolStarted, StepID: "ask-1", ToolName: "user_interaction"}
	startedMsg := Message{
		Kind:      MsgKindTool,
		StepID:    "ask-1",
		ToolName:  "user_interaction",
		AgentID:   agentID,
		Facts:     tool.CardFactsJSON(startedEvt),
		ToolMeta:  tool.BuildToolMeta(startedEvt),
		ToolPhase: tool.StepKindToolStarted,
	}
	live(startedMsg)
	if vm := r.perAgentVM[agentID]; vm == nil || len(vm.blocks) != 1 || !toolStatusPending(vm.blocks[0].frame) {
		t.Fatalf("the ask's pending card must be on screen while it waits: %#v", vm)
	}

	// The stop settles the same call as canceled with nothing to say: the
	// reducer draws no card for that completion.
	completedEvt := tool.StepEvent{Kind: tool.StepKindToolCompleted, StepID: "ask-1", ToolName: "user_interaction", Canceled: true}
	live(Message{
		Kind:      MsgKindTool,
		StepID:    "ask-1",
		ToolName:  "user_interaction",
		AgentID:   agentID,
		Facts:     tool.CardFactsJSON(completedEvt),
		ToolMeta:  tool.BuildToolMeta(completedEvt),
		ToolPhase: tool.StepKindToolCompleted,
	})
	if vm := r.perAgentVM[agentID]; len(vm.blocks) != 1 {
		t.Fatalf("the dropped completion must not add a card: %#v", vm.blocks)
	}

	// The ending settles whatever was still pending in that view.
	r.FinalizeAgentPendingTools(agentID)
	vm := r.perAgentVM[agentID]
	if len(vm.blocks) != 0 {
		t.Fatalf("a stopped ask must leave no card behind, got %#v", vm.blocks)
	}
}
func TestCanceledExitGateLeavesOnlyItsConfirmationLine(t *testing.T) {
	r := newComposerRenderer(t, 100, 40)
	reducer := &Reducer{}
	r.RenderFrame(Frame{
		Kind: FrameTool, StepID: "call-enter", Title: "enter_plan_mode",
		ToolMeta: tool.ToolMeta{ToolName: "enter_plan_mode", Status: "completed"}, Final: true,
	})
	for _, f := range reducer.Reduce(NewMessageMsg{Msg: Message{
		Kind: MsgKindAssistant, Content: "calling exit_plan_mode",
	}}).Frames {
		r.RenderFrame(f)
	}
	for _, status := range []string{"running", "awaiting approval"} {
		for _, f := range reducer.Reduce(NewMessageMsg{Msg: Message{
			Kind: MsgKindTool, StepID: "call-exit", ToolName: "exit_plan_mode",
			ToolMeta: tool.ToolMeta{ToolName: "exit_plan_mode", Status: status},
		}}).Frames {
			r.RenderFrame(f)
		}
	}
	r.PrintApprovalConfirmation("", "✗ You canceled forebrain's request to exit plan mode", approvalConfirmationMaxLines, false)
	for _, f := range reducer.Reduce(StreamResetMsg{}).Frames {
		r.RenderFrame(f)
	}
	r.FinalizePendingTools()

	if len(r.vm.blocks) != 3 {
		t.Fatalf("the transcript must hold the enter card, the sealed text and the line, got %d blocks: %#v", len(r.vm.blocks), r.vm.blocks)
	}
	enter := r.vm.blocks[0].frame
	if enter.Kind != FrameTool || enter.Title != "enter_plan_mode" {
		t.Fatalf("first block must be the settled enter card, got %#v", enter)
	}
	assistant := r.vm.blocks[1].frame
	if assistant.Kind != FrameAssistant || assistant.Content != "calling exit_plan_mode" || !assistant.Final {
		t.Fatalf("second block must be the sealed response, got %#v", assistant)
	}
	line := r.vm.blocks[2].frame
	if line.Kind != FrameStatus || !strings.Contains(line.Content, "You canceled") {
		t.Fatalf("last block must be the cancellation line, got %#v", line)
	}
	for _, b := range r.vm.blocks {
		if b.frame.ToolMeta.Status == "canceled" {
			t.Fatalf("a block was stamped canceled: %#v", b.frame)
		}
	}
}

// The plan review happens while the exit-plan approval still holds it, and
// that gate parks no card while it waits. The records of the exchange — the
// ask, the review card, the answer — therefore keep the order they were
// produced in: after the response that issued the call and the plan file it
// wrote, before the settled exit card the answer allows.
func TestPlanReviewKeepsProducerOrderAroundTheCardlessGate(t *testing.T) {
	r := newComposerRenderer(t, 100, 40)
	const asked = "✔ You asked zhipuai/glm-5.3-flash to review the plan"
	const approved = "✔ You approved forebrain to exit plan mode"

	reducer := &Reducer{}
	r.RenderFrame(Frame{
		Kind: FrameTool, StepID: "call-write", Title: "write_file",
		ToolMeta: tool.ToolMeta{ToolName: "write_file", Status: "completed"}, Final: true,
	})
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "the plan is written", Final: true})
	r.RenderFrame(Frame{Kind: FrameStatus, Content: asked, Final: true})
	for _, f := range reducer.Reduce(PlanReviewStartedMsg{
		ReviewID: "rv-1", Provider: "zhipuai", Model: "glm-5.3-flash",
	}).Frames {
		r.RenderFrame(f)
	}
	r.RenderFrame(Frame{Kind: FrameStatus, Content: approved, Final: true})
	r.RenderFrame(Frame{
		Kind: FrameTool, StepID: "call-exit", Title: "exit_plan_mode",
		ToolMeta: tool.ToolMeta{ToolName: "exit_plan_mode", Status: "completed"}, Final: true,
	})

	got := make([]string, 0, len(r.vm.blocks))
	for _, block := range r.vm.blocks {
		switch block.frame.Kind {
		case FrameAssistant:
			got = append(got, "assistant")
		case FrameTool:
			got = append(got, block.frame.Title+" card")
		case FrameFanout:
			got = append(got, "card:"+block.frame.StepID)
		case FrameStatus:
			got = append(got, "status:"+strings.TrimSpace(stripANSI(block.frame.Content)))
		default:
			got = append(got, string(block.frame.Kind))
		}
	}
	want := []string{"write_file card", "assistant", "status:" + asked, "card:rv-1", "status:" + approved, "exit_plan_mode card"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("transcript order:\n%v\nwant:\n%v", got, want)
	}

	// A card already carrying this review's StepID updates in place: the
	// reviewer finishing must not append a second block.
	for _, f := range reducer.Reduce(PlanReviewReviewedMsg{
		ReviewID: "rv-1", Provider: "zhipuai", Model: "glm-5.3-flash", Outcome: "done",
	}).Frames {
		r.RenderFrame(f)
	}
	if n := len(r.vm.blocks); n != len(want) {
		t.Fatalf("the review's update added a block: %d blocks, want %d", n, len(want))
	}
}

// The card's headers and the transcript summaries 012 derives are the same
// words in different cases: one table feeds both, so they cannot disagree.
func TestSubagentCardHeadersMatchTheStepSummaries(t *testing.T) {
	input := map[string]any{"task": "读 README", "subagent_type": "general-purpose"}
	cases := []struct {
		tool  string
		phase string
	}{
		{"subagent_run", tool.StepKindToolStarted},
		{"subagent_run", tool.StepKindToolCompleted},
		{"subagent_continue", tool.StepKindToolStarted},
		{"subagent_continue", tool.StepKindToolCompleted},
		{"subagent_status", tool.StepKindToolStarted},
		{"subagent_status", tool.StepKindToolCompleted},
		{"subagent_wait", tool.StepKindToolStarted},
		{"subagent_wait", tool.StepKindToolCompleted},
		{"subagent_close", tool.StepKindToolStarted},
		{"subagent_close", tool.StepKindToolCompleted},
		{"subagent_list", tool.StepKindToolStarted},
		{"subagent_list", tool.StepKindToolCompleted},
	}
	for _, tc := range cases {
		evt := tool.StepEvent{Kind: tc.phase, ToolName: tc.tool, Input: input,
			Output: map[string]any{"output": `{"task_id":"subagent-1","agent_type":"general-purpose","title":"读 README","status":"ok","started_at":1790000000,"finished_at":1790000042}`}}
		summary := strings.TrimSpace(tool.SummarizeToolStep(evt))
		var r Reducer
		start := r.Reduce(NewMessageMsg{Msg: subagentStepMessage("s", evt)})
		if tc.phase == tool.StepKindToolStarted {
			evt2 := evt
			evt2.Kind = tool.StepKindToolCompleted
			_ = r.Reduce(NewMessageMsg{Msg: subagentStepMessage("s", evt2)})
		}
		card := Frame{}
		for _, f := range start.Frames {
			if f.Kind == FrameFanout {
				card = f
			}
		}
		if card.Kind != FrameFanout {
			t.Fatalf("%s %s: no card", tc.tool, tc.phase)
		}
		want := strings.ToUpper(summary[:1]) + summary[1:]
		if tc.phase == tool.StepKindToolStarted {
			want += "…"
		}
		if card.Summary != want {
			t.Fatalf("%s %s: header = %q, want the summary's words %q", tc.tool, tc.phase, card.Summary, want)
		}
	}
}

// TestReducerFanoutAgentReasoningNotDropped guards that a fanout subagent's
// reasoning deltas are emitted as AgentID-tagged FrameThinking (routed only to
// the per-agent view), not silently suppressed. Previously reduceMessage
// dropped assistant/reasoning for any fanout agent, starving the subagent view.
func TestReducerFanoutAgentReasoningNotDropped(t *testing.T) {
	var r Reducer
	_ = r.Reduce(NewMessageMsg{Msg: Message{
		Kind:     MsgKindTool,
		StepID:   "fanout-reason",
		ToolName: "subagent_run",
		ToolMeta: tool.ToolMeta{
			Input: map[string]any{"task": "investigate", "title": "Investigation"},
		},
	}})
	_ = r.Reduce(SubagentSpawnedMsg{AgentID: "agent-reason-1", AgentType: "explore", TaskID: "agent-reason-1"})

	got := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindReasoning,
		Content: "considering the auth flow",
		AgentID: "agent-reason-1",
	}}).Frames
	if len(got) != 1 {
		t.Fatalf("expected one thinking frame for fanout subagent, got %#v", got)
	}
	if got[0].Kind != FrameThinking {
		t.Fatalf("expected FrameThinking, got %#v", got[0])
	}
	if got[0].AgentID != "agent-reason-1" {
		t.Fatalf("thinking frame must be AgentID-tagged for per-agent routing, got %q", got[0].AgentID)
	}
	if !strings.Contains(got[0].Content, "considering the auth flow") {
		t.Fatalf("thinking frame missing reasoning text: %q", got[0].Content)
	}
}

// TestReducerSubagentEndedFlushesBufferedAssistant guards that a subagent's
// buffered assistant text is flushed as an AgentID-tagged final FrameAssistant
// when the subagent ends. RunEndedMsg only flushes the primary buffer, so
// without this the subagent's final answer never reaches its per-agent view.
func TestReducerSubagentEndedFlushesBufferedAssistant(t *testing.T) {
	var r Reducer
	_ = r.Reduce(NewMessageMsg{Msg: Message{
		Kind:     MsgKindTool,
		StepID:   "fanout-flush",
		ToolName: "subagent_run",
		ToolMeta: tool.ToolMeta{
			Input: map[string]any{"task": "investigate", "title": "Investigation"},
		},
	}})
	_ = r.Reduce(SubagentSpawnedMsg{AgentID: "agent-flush-1", AgentType: "explore", TaskID: "agent-flush-1"})

	// A subagent's answer streams too, tagged with its AgentID so the live
	// frame is routed to that subagent's own view rather than the conversation.
	if got := r.Reduce(NewMessageMsg{Msg: Message{
		Kind:    MsgKindAssistant,
		Content: "Here is what I found.",
		AgentID: "agent-flush-1",
	}}).Frames; len(got) != 1 || got[0].AgentID != "agent-flush-1" || got[0].Final {
		t.Fatalf("subagent assistant text must stream into its own view, got %#v", got)
	}

	end := r.Reduce(SubagentEndedMsg{
		AgentID:   "agent-flush-1",
		AgentType: "explore",
		TaskID:    "agent-flush-1",
		Status:    "done",
	}).Frames

	var flushed *Frame
	for i := range end {
		if end[i].Kind == FrameAssistant {
			flushed = &end[i]
			break
		}
	}
	if flushed == nil {
		t.Fatalf("expected a flushed FrameAssistant on subagent end, got %#v", end)
	}
	if flushed.AgentID != "agent-flush-1" {
		t.Fatalf("flushed assistant must be AgentID-tagged for per-agent routing, got %q", flushed.AgentID)
	}
	if flushed.Content != "Here is what I found." {
		t.Fatalf("flushed assistant content = %q, want %q", flushed.Content, "Here is what I found.")
	}
	if !flushed.Final {
		t.Fatalf("flushed assistant frame must be Final")
	}
}

// truncateForDisplay is fed user- and model-authored text (search queries,
// commands, task titles) and spends maxLen as a terminal-column budget.
func TestTruncateForDisplayCutsToAColumnBudget(t *testing.T) {
	for _, tc := range []struct {
		name   string
		input  string
		maxLen int
		want   string
	}{
		{name: "short input is returned whole", input: "go test ./...", maxLen: 96, want: "go test ./..."},
		{name: "ascii spends one column per char", input: "abcdefghij", maxLen: 5, want: "abcd…"},
		{name: "wide chars cost two columns each", input: "重构 approval 文案", maxLen: 8, want: "重构 ap…"},
		{name: "budget below one wide char", input: "重构", maxLen: 1, want: "…"},
		{name: "budget of zero", input: "重构", maxLen: 0, want: "…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := truncateForDisplay(tc.input, tc.maxLen)
			if got != tc.want {
				t.Fatalf("truncateForDisplay(%q, %d) = %q, want %q", tc.input, tc.maxLen, got, tc.want)
			}
		})
	}
}

// Display text arrives from tools and models that may have byte-sliced it
// already, so the damage is often done before truncation gets a say.
func TestTruncateForDisplayRepairsInvalidUTF8(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
	}{
		{name: "truncated lead byte at the end", input: "ok \xe4\xb8"},
		{name: "stray bytes at the start", input: "\xff\xfe" + strings.Repeat("a", 40)},
		{name: "invalid byte mid-string", input: "before \x80 after"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, maxLen := range []int{1, 5, 20, 1000} {
				got := truncateForDisplay(tc.input, maxLen)
				if !utf8.ValidString(got) {
					t.Fatalf("maxLen=%d passed invalid UTF-8 through: %q", maxLen, got)
				}
				if w := runewidth.StringWidth(got); w > maxLen {
					t.Fatalf("maxLen=%d produced %d columns: %q", maxLen, w, got)
				}
			}
		})
	}
}

// Sweeping every budget catches the boundaries a table misses: the result must
// always fit the columns it was given and never end mid-character.
func TestTruncateForDisplayNeverOverflowsOrSplitsRunes(t *testing.T) {
	input := "git commit -m \"重构 approval 文案 with a 长 message\""
	for maxLen := 1; maxLen <= runewidth.StringWidth(input)+2; maxLen++ {
		got := truncateForDisplay(input, maxLen)
		if !utf8.ValidString(got) {
			t.Fatalf("maxLen=%d produced invalid UTF-8: %q", maxLen, got)
		}
		if w := runewidth.StringWidth(got); w > maxLen {
			t.Fatalf("maxLen=%d produced %d columns: %q", maxLen, w, got)
		}
	}
}

// A fanout child's ending must reach both places: the task row on the fanout
// card, and the child's own view. Before this, the fanout branch returned as
// soon as it had rebuilt the card, so the subagent's view never learned that
// its run had failed.
func TestReducerFanoutChildEndedEmitsClosingFrameForItsOwnView(t *testing.T) {
	var r Reducer
	_ = r.Reduce(NewMessageMsg{Msg: Message{
		Kind:      MsgKindTool,
		ToolName:  "subagent_fanout",
		StepID:    "step-1",
		ToolPhase: event.RunEventToolStarted,
		ToolMeta: tool.ToolMeta{
			ToolName: "subagent_fanout",
			Status:   "running",
			Input: map[string]any{
				"tasks": []any{map[string]any{"prompt": "inspect the client", "subagent_type": "plan"}},
			},
		},
	}})
	_ = r.Reduce(SubagentSpawnedMsg{AgentID: "task-1", AgentType: "plan", TaskID: "task-1", Task: "inspect the client"})
	out := r.Reduce(SubagentEndedMsg{
		AgentID:   "task-1",
		AgentType: "plan",
		TaskID:    "task-1",
		Status:    "failed",
		Error:     "the sandbox blocked git grep",
	})

	var closing, fanout *Frame
	for i := range out.Frames {
		switch out.Frames[i].Kind {
		case FrameError:
			closing = &out.Frames[i]
		case FrameFanout:
			fanout = &out.Frames[i]
		}
	}
	if fanout == nil {
		t.Fatalf("the fanout card must still be rebuilt, got %#v", out.Frames)
	}
	if closing == nil {
		t.Fatalf("the child's view must be told why it stopped, got %#v", out.Frames)
	}
	if closing.AgentID != "task-1" {
		t.Fatalf("closing frame AgentID = %q, want the child's roster key", closing.AgentID)
	}
	if !strings.Contains(closing.Content, "the sandbox blocked git grep") {
		t.Fatalf("closing frame content = %q, want the failure reason", closing.Content)
	}
}

// The helpers below were production functions that only the tests ever
// called: each is a thin composition of live code. They live here so the
// production files carry no unused code while the tests keep exercising
// the live functions underneath.

// renderFrameLines renders one frame to its display lines by REUSING the legacy
// renderers. Width-aware primitives are called directly where they exist
// (thinking); the remaining card/status/markdown paths are captured from a
// scratch buffer-backed Renderer driven exactly as the live RenderFrame drives
// them, with fullBodyMode on so nothing is truncated before the viewport folds
// it. The package-level terminal-size override pins width for the
// width-deriving helpers (termWidthOrDefault / maxCardContentWidth) during the
// capture; it is saved and restored so live composer rendering is unaffected.
func renderFrameLines(f Frame, width int, theme DiffTheme, spinnerPhase int, cwdOpt ...string) []string {
	lines, _ := renderFrameLinesWithAgents(f, width, theme, spinnerPhase, cwdOpt...)
	return lines
}

// ObserveTool increments the session tool counter.
func (t *Tracker) ObserveTool(toolName string) {
	t.ObserveToolStep("", "", toolName, "")
}

// drainCaretRequest returns the caret position a click posted for the raw input
// reader, or -1 when none was posted.
func drainCaretRequest() int {
	select {
	case caret := <-interactiveInputCaretCh:
		return caret
	default:
		return -1
	}
}

// clickAt performs the press/release pair a single mouse click produces.
func clickAt(r *Renderer, col, row int) {
	r.ViewportSelectStart(col, row)
	r.ViewportSelectEnd(col, row)
}

// composerTextRowScreen returns the screen row of the composer's nth text row.
func composerTextRowScreen(r *Renderer, textRow int) int {
	return r.vpBodyHeight + r.vpLastComposer.text.firstLine - r.vpLastComposer.scrollOffset + textRow
}

func newComposerRenderer(t *testing.T, width, height int) *Renderer {
	t.Helper()
	setForcedTermSize(width, height)
	t.Cleanup(func() { setForcedTermSize(0, 0) })
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	t.Cleanup(func() { drainCaretRequest() })
	return r
}

// TestComposerClickPlacesCaretAtClickedRune is the reported bug: clicking in the
// composer did nothing, so the caret could only be moved with the arrow keys.
func TestComposerClickPlacesCaretAtClickedRune(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	cursor := len("hello world")
	r.RenderComposerState(ComposerRenderState{Text: "hello world", Cursor: &cursor})

	row := composerTextRowScreen(r, 0)
	prefix := r.vpLastComposer.text.rows[0].prefixWidth
	drainCaretRequest()
	clickAt(r, prefix+6, row) // the "w" of "world"

	if got := drainCaretRequest(); got != 6 {
		t.Fatalf("click on the 7th column of the composer text should request caret 6, got %d", got)
	}
}

// TestComposerClickOnWideRunesUsesDisplayColumns guards the CJK case: a wide
// rune covers two cells, and a click on either of them lands before it.
func TestComposerClickOnWideRunesUsesDisplayColumns(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "你好世界", Cursor: &cursor})

	row := composerTextRowScreen(r, 0)
	prefix := r.vpLastComposer.text.rows[0].prefixWidth
	for _, tc := range []struct{ col, want int }{{0, 0}, {1, 0}, {2, 1}, {3, 1}, {4, 2}, {99, 4}} {
		drainCaretRequest()
		clickAt(r, prefix+tc.col, row)
		if got := drainCaretRequest(); got != tc.want {
			t.Fatalf("click at text column %d should request caret %d, got %d", tc.col, tc.want, got)
		}
	}
}

// TestComposerClickOnWrappedRowResolvesThroughTheWrap checks a click on the
// second visual row of a soft-wrapped composer, where the caret offset is the
// row's own start plus the clicked column rather than the column alone.
func TestComposerClickOnWrappedRowResolvesThroughTheWrap(t *testing.T) {
	r := newComposerRenderer(t, 40, 24)
	text := strings.Repeat("word ", 20)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})

	rows := r.vpLastComposer.text.rows
	if len(rows) < 2 {
		t.Fatalf("expected the composer text to wrap onto several rows, got %d", len(rows))
	}
	second := rows[1]
	drainCaretRequest()
	clickAt(r, second.prefixWidth+3, composerTextRowScreen(r, 1))

	want := second.startRune + 3
	if got := drainCaretRequest(); got != want {
		t.Fatalf("click on the second wrapped row should request caret %d, got %d", want, got)
	}
	if []rune(text)[want] != []rune(text)[second.startRune+3] {
		t.Fatalf("caret must index the buffer, not the row")
	}
}

// TestComposerClickPastEndOfLineLandsAtItsEnd covers clicking in the empty
// space to the right of a hard line: the caret goes to the end of that line's
// text, never into the next one.
func TestComposerClickPastEndOfLineLandsAtItsEnd(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "ab\ncdef", Cursor: &cursor})

	rows := r.vpLastComposer.text.rows
	if len(rows) != 2 {
		t.Fatalf("expected two composer text rows, got %d", len(rows))
	}
	drainCaretRequest()
	clickAt(r, rows[0].prefixWidth+40, composerTextRowScreen(r, 0))
	if got := drainCaretRequest(); got != 2 {
		t.Fatalf("click past the end of the first line should request caret 2, got %d", got)
	}
}

// TestComposerClickLeadingNewlinesAddsBackTheTrimmedPrefix guards the offset
// translation: the card trims leading newlines before drawing, so a caret
// resolved against the drawing has to be shifted back into the buffer.
func TestComposerClickLeadingNewlinesAddsBackTheTrimmedPrefix(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "\n\nhello", Cursor: &cursor})

	row := composerTextRowScreen(r, 0)
	prefix := r.vpLastComposer.text.rows[0].prefixWidth
	drainCaretRequest()
	clickAt(r, prefix+3, row)

	if got := drainCaretRequest(); got != 5 { // 2 trimmed newlines + 3
		t.Fatalf("caret must refer to the buffer the reader owns, got %d", got)
	}
}

// TestComposerClickAfterAnImageChipLandsOnTheClickedRune is the reported bug:
// with a pasted image in the draft the composer lays out a styled chip, and the
// click-to-caret mapping used that styled string as its rune space, so every
// escape byte counted as a column and every escape rune as a caret offset.
func TestComposerClickAfterAnImageChipLandsOnTheClickedRune(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	attachments := []InputAttachment{{Path: "/tmp/priv.png", Label: "priv.png"}}
	draft := imageAttachmentPlaceholder(0) + " 现在用浏览器打开打不开 妃"
	display := buildComposerDisplayText(draft, nil, attachments)
	cursor := len([]rune(display))
	r.RenderComposerState(ComposerRenderState{Text: display, Cursor: &cursor})

	plain := []rune(draft)
	want := -1
	for i, ch := range plain {
		if ch == '妃' {
			want = i
			break
		}
	}
	if want < 0 {
		t.Fatal("fixture: the draft lost its 妃")
	}
	rows := r.vpLastComposer.text.rows
	if len(rows) != 1 {
		t.Fatalf("expected one composer text row, got %d", len(rows))
	}
	col := rows[0].prefixWidth + displayLineWidth(string(plain[:want]))
	drainCaretRequest()
	clickAt(r, col, composerTextRowScreen(r, 0))
	if got := drainCaretRequest(); got != want {
		t.Fatalf("clicking 妃 (buffer rune %d) must request that caret, got %d", want, got)
	}
}

// TestComposerClickOnAnImageChipLandsOnItsOwnRune pins the same mapping on the
// chip's own cells: the chip is plain text in the buffer, so a click on it lands
// on the rune under the pointer, exactly as the keyboard can reach it.
func TestComposerClickOnAnImageChipLandsOnItsOwnRune(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	attachments := []InputAttachment{{Path: "/tmp/priv.png", Label: "priv.png"}}
	draft := imageAttachmentPlaceholder(0) + " tail"
	display := buildComposerDisplayText(draft, nil, attachments)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: display, Cursor: &cursor})

	rows := r.vpLastComposer.text.rows
	row := composerTextRowScreen(r, 0)
	for _, want := range []int{2, 7, 9} { // the "m", the "#", the "]"
		drainCaretRequest()
		clickAt(r, rows[0].prefixWidth+want, row)
		if got := drainCaretRequest(); got != want {
			t.Fatalf("clicking chip cell %d must request caret %d, got %d", want, want, got)
		}
	}
}

// TestComposerCaretInsideAnImageChipPaintsOnItsOwnCell closes the other half of
// the same mapping: the caret the buffer holds inside a chip must be drawn on the
// cell of the rune it sits on, not at the chip's start.
func TestComposerCaretInsideAnImageChipPaintsOnItsOwnCell(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	attachments := []InputAttachment{{Path: "/tmp/priv.png", Label: "priv.png"}}
	draft := imageAttachmentPlaceholder(0) + " tail"
	display := buildComposerDisplayText(draft, nil, attachments)
	state := &streamState{composer: ComposerState{DraftText: draft, Cursor: 4, Attachments: attachments}}

	cursor := state.composerDisplayCursor()
	r.RenderComposerState(ComposerRenderState{Text: display, Cursor: &cursor})

	want := r.vpLastComposer.text.rows[0].prefixWidth + 4 // the "g" of "[Image #1]"
	if got := r.vpLastComposer.cursorCol; got != want {
		t.Fatalf("a caret inside the chip must be drawn on cell %d, got %d", want, got)
	}
}

// TestComposerCaretInsideARetypedChipPaintsOnItsOwnCell pins WHICH copy of the
// literal the caret is in: the card styles every occurrence — including one the
// user retyped by hand — so the copy holding the caret is the one whose opening
// escapes the display offset has to add.
func TestComposerCaretInsideARetypedChipPaintsOnItsOwnCell(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	attachments := []InputAttachment{{Path: "/tmp/priv.png", Label: "priv.png"}}
	chip := imageAttachmentPlaceholder(0)
	draft := chip + " then " + chip + " tail"
	display := buildComposerDisplayText(draft, nil, attachments)
	inside := len([]rune(chip+" then ")) + 4 // the "g" of the second copy
	state := &streamState{composer: ComposerState{DraftText: draft, Cursor: inside, Attachments: attachments}}

	cursor := state.composerDisplayCursor()
	r.RenderComposerState(ComposerRenderState{Text: display, Cursor: &cursor})

	// The draft is ASCII up to that rune, so its display column is its rune offset.
	want := r.vpLastComposer.text.rows[0].prefixWidth + inside
	if got := r.vpLastComposer.cursorCol; got != want {
		t.Fatalf("a caret in the second copy of the chip must be drawn on cell %d, got %d", want, got)
	}
}

// TestComposerClickOffTheTextRowsRequestsNothing keeps the gesture confined to
// the text: the card's borders, footer and the transcript above stay
// selection/toggle surfaces.
func TestComposerClickOffTheTextRowsRequestsNothing(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "hello", Cursor: &cursor})

	textRow := composerTextRowScreen(r, 0)
	for _, row := range []int{textRow - 1, textRow + 1, 0} {
		drainCaretRequest()
		clickAt(r, 4, row)
		if got := drainCaretRequest(); got != -1 {
			t.Fatalf("click on row %d must not move the composer caret, got request %d", row, got)
		}
	}
}

// TestComposerDragSelectionDoesNotMoveTheCaret keeps copy-by-drag intact: only
// a plain click places the caret.
func TestComposerDragSelectionDoesNotMoveTheCaret(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "hello world", Cursor: &cursor})

	row := composerTextRowScreen(r, 0)
	prefix := r.vpLastComposer.text.rows[0].prefixWidth
	drainCaretRequest()
	r.ViewportSelectStart(prefix, row)
	r.ViewportSelectDrag(prefix+5, row)
	r.ViewportSelectEnd(prefix+5, row)
	if got := drainCaretRequest(); got != -1 {
		t.Fatalf("a drag selection must not move the caret, got request %d", got)
	}
}

// TestComposerClickWhileScrolledUsesFullBlockRows checks a composer tall enough
// to scroll: the visible rows are a window onto the full block, and a click
// still resolves through the row it actually shows.
func TestComposerClickWhileScrolledUsesFullBlockRows(t *testing.T) {
	r := newComposerRenderer(t, 40, 12)
	text := strings.Repeat("word ", 60)
	cursor := len([]rune(text))
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})

	if r.vpLastComposer.scrollOffset == 0 {
		t.Fatalf("expected the composer to be scrolled with %d runes of text", len([]rune(text)))
	}
	// The first visible text row, wherever the scroll put it.
	firstVisible := r.vpLastComposer.scrollOffset
	if firstVisible < r.vpLastComposer.text.firstLine {
		firstVisible = r.vpLastComposer.text.firstLine
	}
	row := firstVisible - r.vpLastComposer.text.firstLine
	drainCaretRequest()
	clickAt(r, r.vpLastComposer.text.rows[row].prefixWidth+2, r.vpBodyHeight+firstVisible-r.vpLastComposer.scrollOffset)

	want := r.vpLastComposer.text.rows[row].startRune + 2
	if got := drainCaretRequest(); got != want {
		t.Fatalf("click on a scrolled composer row should request caret %d, got %d", want, got)
	}
}

// TestSlashComposerClickPlacesCaret covers the composer's other shape: while
// the draft starts with "/" the card collapses to a single prompt line.
func TestSlashComposerClickPlacesCaret(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "/model gpt", Cursor: &cursor})

	rows := r.vpLastComposer.text.rows
	if len(rows) != 1 {
		t.Fatalf("expected a single slash-composer text row, got %d", len(rows))
	}
	drainCaretRequest()
	clickAt(r, rows[0].prefixWidth+6, composerTextRowScreen(r, 0))
	if got := drainCaretRequest(); got != 6 {
		t.Fatalf("click on the slash composer should request caret 6, got %d", got)
	}
}

// TestComposerClickIgnoredWhileAModalOwnsTheScreen keeps the two surfaces
// apart: while an overlay is up its own field owns the caret.
func TestComposerClickIgnoredWhileAModalOwnsTheScreen(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "hello", Cursor: &cursor})
	textRow := composerTextRowScreen(r, 0)

	r.BeginComposerOverlay()
	r.SetOverlayComposer([]string{"pick one"}, -1, 0)
	drainCaretRequest()
	clickAt(r, 4, textRow)
	if got := drainCaretRequest(); got != -1 {
		t.Fatalf("a click during a modal must not move the composer caret, got %d", got)
	}
}

// TestOverlayClickPositionResolvesRowsAndColumns covers the position a modal is
// handed for a click: which of the lines it wrote, and where along it.
func TestOverlayClickPositionResolvesRowsAndColumns(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	r.BeginComposerOverlay()
	r.SetOverlayComposer([]string{"first line", "second line", "third line"}, -1, 0)

	// Row 0 of the painted block is the pinned separator.
	if _, _, ok := r.liveScreenLocked().overlayPosition(3, r.vpBodyHeight); ok {
		t.Fatal("the separator row is not part of the overlay's own lines")
	}
	line, col, ok := r.liveScreenLocked().overlayPosition(4, r.vpBodyHeight+2)
	if !ok || line != 1 || col != 4 {
		t.Fatalf("expected line 1 column 4, got line %d column %d ok=%v", line, col, ok)
	}
}

// TestOverlayClickPositionThroughSoftWrap checks the reflowed case: a
// user_interaction overlay keeps logical rows and the paint wraps them, so a
// click on a continuation row must come back as a column inside the logical
// line, past the words the earlier rows showed.
func TestOverlayClickPositionThroughSoftWrap(t *testing.T) {
	r := newComposerRenderer(t, 40, 24)
	long := strings.Repeat("word ", 12)
	r.BeginComposerOverlay()
	r.SetSoftWrappingOverlayComposer([]string{"header", long}, -1, 0, overlayKeepScroll, softWrapFocus{})

	// Find the second painted row of the wrapped logical line.
	var rows []int
	for i, ref := range r.vpOverlayRefs {
		if ref.line == 1 {
			rows = append(rows, i)
		}
	}
	if len(rows) < 2 {
		t.Fatalf("expected the long line to wrap, got %d rows", len(rows))
	}
	ref := r.vpOverlayRefs[rows[1]]
	line, col, ok := r.liveScreenLocked().overlayPosition(2, r.vpBodyHeight+1+rows[1])
	if !ok || line != 1 {
		t.Fatalf("expected the wrapped row to resolve to logical line 1, got %d ok=%v", line, ok)
	}
	if want := ref.logicalCol + 2; col != want {
		t.Fatalf("expected column %d inside the logical line, got %d", want, col)
	}
	// The column must name the same rune the row actually showed, which is what
	// makes the click land on the character under the pointer rather than on
	// whatever summing row widths would have suggested.
	wrapped := softWrapOverlayLine(long, 40-viewportRightPadding)
	if got, want := []rune(long)[col], []rune(wrapped[1])[2]; got != want {
		t.Fatalf("column %d points at %q, the clicked cell shows %q", col, string(got), string(want))
	}
}

// TestComposerClickLandsTheCaretOnTheClickedCell closes the loop the user
// actually sees: the click is resolved to an offset, the reader adopts it and
// re-renders, and the paint puts the hardware caret back on exactly the cell
// that was clicked.
func TestComposerClickLandsTheCaretOnTheClickedCell(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	cursor := len("hello world")
	r.RenderComposerState(ComposerRenderState{Text: "hello world", Cursor: &cursor})

	row := composerTextRowScreen(r, 0)
	col := r.vpLastComposer.text.rows[0].prefixWidth + 6
	drainCaretRequest()
	clickAt(r, col, row)
	caret := drainCaretRequest()
	if caret < 0 {
		t.Fatal("click on the composer text should request a caret")
	}

	// What the raw input reader answers with, through run.go's draft handler.
	out := r.out.(*bytes.Buffer)
	out.Reset()
	r.RenderComposerState(ComposerRenderState{Text: "hello world", Cursor: &caret})

	want := fmt.Sprintf("\x1b[%d;%dH", row+1, col+1)
	if !strings.Contains(out.String(), want) {
		t.Fatalf("expected the caret to be repainted at the clicked cell %q, output:\n%q", want, out.String())
	}
}

// TestComposerClickActsOnTheScreenItsPressLandedOn pins the composer half of
// "a click acts on its press": while a turn runs the composer block changes
// height — a subagent's roster row joins it under the footer and lifts the card
// — so between press and release the text row the user pressed moves off the
// pointer's row. Resolved at release, the click read the row that moved under
// the pointer and placed no caret at all.
func TestComposerClickActsOnTheScreenItsPressLandedOn(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	cursor := len("hello world")
	r.RenderComposerState(ComposerRenderState{Text: "hello world", Cursor: &cursor})

	row := composerTextRowScreen(r, 0)
	col := r.vpLastComposer.text.rows[0].prefixWidth + 6 // the "w" of "world"
	drainCaretRequest()
	r.ViewportSelectStart(col, row)
	r.RenderComposerState(ComposerRenderState{Text: "hello world", Cursor: &cursor, AgentRoster: AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "primary", Kind: "primary", Label: "primary", Status: "running"},
		{ID: "sub-1", Kind: "subagent", Label: "review", Status: "running", Title: "working"},
	}}})
	if composerTextRowScreen(r, 0) == row {
		t.Fatalf("the roster did not move the composer text off row %d; the fixture proves nothing", row)
	}
	r.ViewportSelectEnd(col, row)
	if got := drainCaretRequest(); got != 6 {
		t.Fatalf("the click must place the caret where its press landed (6), got %d", got)
	}
}

// TestJumpControlClickSurvivesARelabel pins the jump control's half: a message
// that arrives while the user is scrolled away relabels the control ("1 new
// message"), which changes its width and re-centres it, so the cell the press
// landed on can fall just outside the control's new bounds. The release is
// judged against the control as pressed, and still jumps.
func TestJumpControlClickSurvivesARelabel(t *testing.T) {
	r, _ := newScrolledJumpToBottomRenderer(t)
	_, startCol, _, row := jumpToBottomButtonLayout(forcedTermWidth, r.vpBodyHeight, r.vpNewMessages)

	r.ViewportSelectStart(startCol, row)
	r.RenderFrame(Frame{Kind: FrameSystem, Title: "note", Content: "a message arrives", Final: true})
	if r.vpNewMessages == 0 {
		t.Fatal("the message was not counted as unseen; the fixture proves nothing")
	}
	if r.liveScreenLocked().jumpButton.contains(startCol, row) {
		t.Fatalf("the relabelled control still covers column %d; the fixture proves nothing", startCol)
	}
	r.ViewportSelectEnd(startCol, row)
	if !r.vpFollow {
		t.Fatal("a release on the control as it was pressed must jump to the bottom")
	}
}

// A withdrawn turn is the one turn that does not close with a "Worked for …"
// line, and the exception stops there: the request went out and was billed, so
// its tokens still have to reach the session totals the composer footer and the
// prompt-cache hit-rate numbers are computed from.
func TestReducerWithdrawnRunIsSilentButStillAccounted(t *testing.T) {
	tracker := NewTracker()
	var r Reducer
	r.WithTracker(tracker)
	turn := &foregroundTurn{}
	if ev := r.Reduce(RunStartedMsg{RunID: "r1", turn: turn}); len(ev.Frames) != 0 {
		t.Fatalf("run start produced frames: %#v", ev.Frames)
	}
	if !turn.withdraw() {
		t.Fatal("withdrawal refused before any response")
	}
	ev := r.Reduce(RunEndedMsg{RunID: "r1", turn: turn, WorkedDuration: 3 * time.Second, InputTokens: 1200, OutputTokens: 80})
	if len(ev.Frames) != 0 || ev.WorkedStatus != "" {
		t.Fatalf("withdrawn turn left residue: frames=%#v status=%q", ev.Frames, ev.WorkedStatus)
	}
	if got := tracker.SnapshotSession(); got.InputTokens != 1200 || got.OutputTokens != 80 {
		t.Fatalf("withdrawn run was not billed to the session: %+v", got)
	}
	// The next turn must be unaffected by the suppression that preceded it.
	_ = r.Reduce(RunStartedMsg{RunID: "r2"})
	if ev := r.Reduce(RunEndedMsg{RunID: "r2", WorkedDuration: 2 * time.Second}); ev.WorkedStatus == "" {
		t.Fatal("suppression leaked into the following turn")
	}
}

// Esc can land before the run-started notification is even dequeued, and the
// withdrawn turn's end can arrive after a whole new turn is under way. Neither
// ordering may disturb the turn that is actually running.
func TestReducerWithdrawnRunOutOfOrderLifecycle(t *testing.T) {
	tracker := NewTracker()
	var r Reducer
	r.WithTracker(tracker)

	withdrawn := &foregroundTurn{}
	withdrawn.withdraw()
	// Start arrives already withdrawn: nothing is rendered, and ending a run the
	// tracker never started must not throw or corrupt the session totals.
	if ev := r.Reduce(RunStartedMsg{RunID: "r1", turn: withdrawn}); len(ev.Frames) != 0 {
		t.Fatalf("withdrawn run start rendered: %#v", ev.Frames)
	}

	// A new turn begins and is genuinely running.
	live := &foregroundTurn{}
	_ = r.Reduce(RunStartedMsg{RunID: "r2", turn: live})

	// Now the withdrawn turn's end finally arrives, out of order.
	if ev := r.Reduce(RunEndedMsg{RunID: "r1", turn: withdrawn, WorkedDuration: 9 * time.Second, InputTokens: 700, OutputTokens: 20}); len(ev.Frames) != 0 || ev.WorkedStatus != "" {
		t.Fatalf("late withdrawn end produced residue: %#v / %q", ev.Frames, ev.WorkedStatus)
	}
	// Its tokens are still real and still counted.
	if got := tracker.SnapshotSession(); got.InputTokens != 700 || got.OutputTokens != 20 {
		t.Fatalf("withdrawn run lost its billing: %+v", got)
	}
	// The running turn must be untouched by that late message.
	if r.activeRunID != "r2" || r.activeTurn != live {
		t.Fatalf("late withdrawn end stole the live turn: activeRunID=%q activeTurn==live? %v", r.activeRunID, r.activeTurn == live)
	}
	ev := r.Reduce(RunEndedMsg{RunID: "r2", turn: live, WorkedDuration: 2 * time.Second})
	if ev.WorkedStatus == "" {
		t.Fatal("the live turn lost its Worked for line to the withdrawn one")
	}
}

// Everything the withdrawn turn produces late is addressed to that turn, so a
// notification still in the queue when it is withdrawn is dropped rather than
// rendered into whatever turn is current by the time it is processed.
func TestReducerDropsLateFramesFromAWithdrawnTurn(t *testing.T) {
	var r Reducer
	turn := &foregroundTurn{}
	turn.withdraw()
	for _, msg := range []any{
		NewMessageMsg{turn: turn, Msg: Message{Kind: MsgKindAssistant, Content: "late answer"}},
		NewMessageMsg{turn: turn, Msg: Message{Kind: MsgKindReasoning, Content: "late thinking"}},
		ReasoningDoneMsg{turn: turn},
		StreamResetMsg{turn: turn},
	} {
		if ev := r.Reduce(msg); len(ev.Frames) != 0 || ev.WorkedStatus != "" {
			t.Fatalf("%T from a withdrawn turn rendered: %#v", msg, ev)
		}
	}
}

// The retained user block is found by the turn identity it was rendered with,
// never by its text: two identical submissions must not be confusable.
func TestRendererWithdrawSubmissionRemovesOnlyItsOwnBlock(t *testing.T) {
	r := &Renderer{}
	first := &foregroundTurn{}
	second := &foregroundTurn{}
	r.vm.append(Frame{Kind: FrameUser, Title: "you", Content: "same text", turn: first})
	r.vm.append(Frame{Kind: FrameAssistant, Content: "an answer"})
	r.vm.append(Frame{Kind: FrameUser, Title: "you", Content: "same text", turn: second})
	r.withdrawSubmission(second)
	var kept []string
	for _, block := range r.vm.blocks {
		kept = append(kept, block.frame.Content)
	}
	if strings.Join(kept, "|") != "same text|an answer" {
		t.Fatalf("blocks after withdrawal = %v", kept)
	}
	if r.vm.blocks[0].frame.turn != first {
		t.Fatal("removed the wrong submission")
	}
	// A turn with no retained block (non-TTY, or already removed) is a no-op.
	r.withdrawSubmission(second)
	if len(r.vm.blocks) != 2 {
		t.Fatalf("repeat withdrawal changed the transcript: %d blocks", len(r.vm.blocks))
	}
}

// The painter used to rewrite the whole screen on every frame: each row was
// addressed, erased with EL and written again, whether or not anything about
// it had changed. Repaints are frequent — one per streamed delta, one per
// keystroke, plus the 200ms status, 500ms caret-blink and 120ms compact
// tickers — and a terminal presents whenever it likes inside that byte stream,
// so it could sample a row after the erase and before the rewrite. Static
// content (the composer's rules, transcript text already on screen) therefore
// blanked and reappeared many times a second. The tests below pin the
// properties that make that impossible.

// paintFrame repaints the viewport and returns the bytes it wrote.
func paintFrame(t *testing.T, r *Renderer, out *bytes.Buffer) string {
	t.Helper()
	out.Reset()
	r.mu.Lock()
	r.paintViewportLocked()
	r.mu.Unlock()
	return out.String()
}

// erasedRows lists the 1-based screen rows a paint erased and rewrote.
func erasedRows(paint string) []int {
	var rows []int
	for _, m := range regexp.MustCompile(`\x1b\[(\d+);1H\x1b\[2K`).FindAllStringSubmatch(paint, -1) {
		n, _ := strconv.Atoi(m[1])
		rows = append(rows, n)
	}
	return rows
}

func TestViewportRepaintOfAnUnchangedScreenTouchesNoRow(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	out := r.out.(*bytes.Buffer)
	cursor := len("hello")
	r.RenderComposerState(ComposerRenderState{Text: "hello", Cursor: &cursor})
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "already on screen", Final: true})

	// Two repaints of identical state: the second must find nothing to do.
	paintFrame(t, r, out)
	if rows := erasedRows(paintFrame(t, r, out)); len(rows) != 0 {
		t.Fatalf("a repaint with nothing changed must not erase any row, erased %v", rows)
	}
}

func TestViewportTypingLeavesTheComposerRulesAndTranscriptAlone(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	out := r.out.(*bytes.Buffer)
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "already on screen", Final: true})
	cursor := len("hell")
	r.RenderComposerState(ComposerRenderState{Text: "hell", Cursor: &cursor})
	paintFrame(t, r, out)

	// One more keystroke. Only the row carrying the composer text may move.
	cursor++
	out.Reset()
	r.RenderComposerState(ComposerRenderState{Text: "hello", Cursor: &cursor})
	rows := erasedRows(out.String())
	textRow := composerTextRowScreen(r, 0) + 1 // erasedRows reports 1-based rows
	if len(rows) != 1 || rows[0] != textRow {
		t.Fatalf("typing one character must repaint only the composer text row %d, repainted %v\npaint: %q",
			textRow, rows, out.String())
	}
}

// addressedRows lists the 1-based screen rows a paint moved the cursor to the
// start of: every row it erased and rewrote, and every row it rewrote in place.
func addressedRows(paint string) map[int]bool {
	rows := map[int]bool{}
	for _, m := range regexp.MustCompile(`\x1b\[(\d+);1H`).FindAllStringSubmatch(paint, -1) {
		n, _ := strconv.Atoi(m[1])
		rows[n] = true
	}
	return rows
}

// addressedRowsInOrder lists the rows a paint addresses at column 1, in the
// order it addresses them, each once.
func addressedRowsInOrder(paint string) []int {
	var rows []int
	for _, m := range regexp.MustCompile(`\x1b\[(\d+);1H`).FindAllStringSubmatch(paint, -1) {
		n, _ := strconv.Atoi(m[1])
		if !slices.Contains(rows, n) {
			rows = append(rows, n)
		}
	}
	return rows
}

// TestIMECommitRewritesTheRowsItsMarkedTextShifted is the square bitten out of
// the composer card's bottom-right corner. In Terminal.app, pinyin typed with
// the caret near the right edge is inserted into the terminal's own screen at
// the caret and runs on into the bottom rule, pushing the rule's last cells
// off the edge; choosing a candidate takes it out again and leaves those
// cells blank. The paint that follows the commit only knew to rewrite rows
// whose bytes changed, and the bottom rule had not changed.
func TestIMECommitRewritesTheRowsItsMarkedTextShifted(t *testing.T) {
	const height = 12
	r := newComposerRenderer(t, 40, height)
	out := r.out.(*bytes.Buffer)
	// 17 wide runes fill 34 of the 36 text columns, so the caret, and the
	// marked text drawn at it, sit two columns short of the right edge.
	text := strings.Repeat("中", 17)
	cursor := utf8.RuneCountInString(text)
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})
	anchor := composerTextRowScreen(r, 0) + 1
	rule := anchor + 1
	r.mu.Lock()
	ruleBefore := r.vpPainted[rule-1]
	r.mu.Unlock()

	// The candidate is chosen: two runes that no longer fit, so the composer
	// grows a row upwards and the rule stays where it was, unchanged.
	committed := text + "修复"
	cursor = utf8.RuneCountInString(committed)
	r.mu.Lock()
	before := slices.Clone(r.vpPainted)
	r.mu.Unlock()
	out.Reset()
	r.RenderComposerState(ComposerRenderState{Text: committed, Cursor: &cursor})
	paint := out.String()
	r.mu.Lock()
	ruleAfter := r.vpPainted[rule-1]
	r.mu.Unlock()
	if ruleAfter != ruleBefore {
		t.Fatalf("the bottom rule should not have moved: row %d was %q, now %q", rule, ruleBefore, ruleAfter)
	}

	addressed := addressedRows(paint)
	for row := anchor; row <= height; row++ {
		if !addressed[row] {
			t.Fatalf("row %d is below the caret the marked text sat at (row %d) and must be rewritten, got %q", row, anchor, paint)
		}
	}
	if slices.Contains(erasedRows(paint), rule) {
		t.Fatalf("the unchanged bottom rule must be rewritten in place, not erased, got %q", paint)
	}

	// A commit is no whole-screen repaint. Above the caret only a row whose
	// bytes changed is addressed — the composer grew, so its rule and first
	// text row moved up one row — never a row that still shows its shadow.
	r.mu.Lock()
	caret := r.vpIMEAnchor + 1
	var unchangedAbove, written []int
	for i, had := range before {
		if i+1 >= caret || i >= len(r.vpPainted) || r.vpPainted[i] != had {
			continue
		}
		unchangedAbove = append(unchangedAbove, i+1)
		if addressed[i+1] {
			written = append(written, i+1)
		}
	}
	r.mu.Unlock()
	if len(unchangedAbove) == 0 {
		t.Fatalf("the test needs a row above the caret that kept its bytes")
	}
	if len(written) != 0 {
		t.Fatalf("rows %v above the caret still show their shadow bytes and must not be written, got %q", written, paint)
	}
}

// TestIMECancelledCompositionIsRepairedOnTheNextBlink covers the composition
// that ends without a commit: Terminal.app sends nothing at all when pinyin
// is cancelled, so the caret-blink tick is the only paint left to put the
// shifted rows back.
func TestIMECancelledCompositionIsRepairedOnTheNextBlink(t *testing.T) {
	const height = 12
	r := newComposerRenderer(t, 40, height)
	out := r.out.(*bytes.Buffer)
	cursor := len("hello")
	r.RenderComposerState(ComposerRenderState{Text: "hello", Cursor: &cursor})
	anchor := composerTextRowScreen(r, 0) + 1

	if rows := addressedRows(paintFrame(t, r, out)); len(rows) != 0 {
		t.Fatalf("a repaint with nothing changed must not rewrite any row, rewrote %v", rows)
	}

	r.mu.Lock()
	r.vpIMERepairDue = true
	r.mu.Unlock()
	paint := paintFrame(t, r, out)
	addressed := addressedRows(paint)
	for row := 1; row <= height; row++ {
		if want := row >= anchor; addressed[row] != want {
			t.Fatalf("the blink repair must rewrite exactly rows %d..%d; row %d rewritten=%v\npaint: %q",
				anchor, height, row, addressed[row], paint)
		}
	}
	if rows := erasedRows(paint); len(rows) != 0 {
		t.Fatalf("the blink repair must not erase a row, erased %v", rows)
	}

	if rows := addressedRows(paintFrame(t, r, out)); len(rows) != 0 {
		t.Fatalf("the repair is one paint, but the next repaint rewrote %v", rows)
	}
}

// TestIMEAnchorWithoutACaretIsTheStartOfTheLastRow covers the screens with no
// caret, an approval among them. The hardware cursor used to stay where the
// paint's last byte left it, at the right edge of the full-width footer, and
// pinyin typed there ran past the bottom row and scrolled the whole screen.
func TestIMEAnchorWithoutACaretIsTheStartOfTheLastRow(t *testing.T) {
	const height = 24
	r := newComposerRenderer(t, 80, height)
	out := r.out.(*bytes.Buffer)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "hi", Cursor: &cursor})

	out.Reset()
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"ls"}`}
	overlay := newApprovalOverlay(context.Background(), out, newRawSelector(nil, r), req, nil)
	overlay.renderViewport()
	paint := out.String()

	// The park is the frame's last act: every row goes out before it, so only
	// what follows the final row write counts.
	if !strings.HasSuffix(strings.TrimSuffix(paint, "\x1b[?2026l"), fmt.Sprintf("\x1b[%d;1H", height)) {
		t.Fatalf("a frame without a caret must leave the hardware cursor at the start of row %d, got %q", height, paint)
	}
	r.mu.Lock()
	anchor := r.vpIMEAnchor
	r.mu.Unlock()
	if anchor != height-1 {
		t.Fatalf("the repair anchor should be the last row (%d), got %d", height-1, anchor)
	}
}

func TestIMERepairStart(t *testing.T) {
	painted := []string{"a", "b", "c", "d"}
	cases := []struct {
		name   string
		anchor int
		rows   []string
		due    bool
		want   int
	}{
		{"nothing changed", 1, []string{"a", "b", "c", "d"}, false, -1},
		{"a row above the anchor changed", 2, []string{"A", "b", "c", "d"}, false, -1},
		{"the anchor row changed", 1, []string{"a", "B", "c", "d"}, false, 1},
		{"a row below the anchor changed", 1, []string{"a", "b", "c", "D"}, false, 1},
		{"the frame grew past the shadow", 3, []string{"a", "b", "c", "d", "e"}, false, 3},
		{"the blink asks for it", 2, []string{"a", "b", "c", "d"}, true, 2},
		{"unknown anchor", -1, []string{"a", "b", "c", "D"}, true, -1},
		{"anchor past the frame", 4, []string{"a", "b", "c", "d"}, true, -1},
	}
	for _, tc := range cases {
		if got := imeRepairStart(tc.anchor, painted, tc.rows, tc.due); got != tc.want {
			t.Errorf("%s: imeRepairStart = %d, want %d", tc.name, got, tc.want)
		}
	}
	if got := imeRepairStart(0, nil, painted, true); got != -1 {
		t.Errorf("with no shadow the whole frame is written anyway, want -1, got %d", got)
	}
}

// TestViewportWritesTheLastRowFirst is the composer's prompt row copied above
// the card, once per scroll, while pinyin was being composed. macOS hands a
// write of more than 1024 bytes to the terminal in 1024-byte pieces and the
// terminal acts on each piece as it arrives, so between two pieces of one
// frame the hardware cursor rests where the first piece's last byte left it.
// An input method inserts its marked text at that cursor, and on the screen's
// last row the insertion runs past the bottom of the screen and scrolls all of
// it. The blink repair ended with the full-width footer, so in a layout whose
// 1024th byte fell in the footer's last cells the cursor was parked exactly
// there twice a second. The last row now goes out first, well inside the first
// piece, and no frame ends its row writes on the last row.
func TestViewportWritesTheLastRowFirst(t *testing.T) {
	const height = 24
	r := newComposerRenderer(t, 80, height)
	out := r.out.(*bytes.Buffer)
	cursor := len("hello")
	out.Reset()
	r.RenderComposerState(ComposerRenderState{Text: "hello", Cursor: &cursor})

	// A frame that has forgotten the screen addresses every row, the last one
	// first.
	want := make([]int, 0, height)
	for row := height; row >= 1; row-- {
		want = append(want, row)
	}
	r.mu.Lock()
	r.dropPaintShadowLocked()
	r.mu.Unlock()
	first := paintFrame(t, r, out)
	if rows := addressedRowsInOrder(first); !slices.Equal(rows, want) {
		t.Fatalf("a whole-screen frame must address every row from the last up, addressed %v\npaint: %q", rows, first)
	}

	// The blink repair is the frame that scrolled the screen: it rewrites the
	// rows from the caret down, and the caret row is the last of its writes.
	caret := composerTextRowScreen(r, 0) + 1
	r.mu.Lock()
	r.vpIMERepairDue = true
	r.mu.Unlock()
	if rows := addressedRowsInOrder(paintFrame(t, r, out)); !slices.Equal(rows, []int{height, height - 1, caret}) {
		t.Fatalf("the blink repair must write the rows from the last one up to the caret row %d, addressed %v\npaint: %q", caret, rows, out.String())
	}

	// A frame that changes the transcript as well keeps that order.
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "an answer", Final: true})
	paint := paintFrame(t, r, out)
	if rows := addressedRowsInOrder(paint); !slices.IsSortedFunc(rows, func(a, b int) int { return b - a }) {
		t.Fatalf("every frame must address rows from the last up, addressed %v\npaint: %q", rows, paint)
	}
}

func TestViewportStreamingScrollsTheTranscriptInsteadOfRewritingIt(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	out := r.out.(*bytes.Buffer)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "", Cursor: &cursor})
	// Fill the transcript past the bottom so follow mode is scrolling.
	lines := make([]string, 0, 40)
	for i := 0; i < 40; i++ {
		lines = append(lines, fmt.Sprintf("- line %02d", i))
	}
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: strings.Join(lines, "\n"), Final: false})
	paintFrame(t, r, out)

	// One more streamed line shifts the whole visible transcript up by one.
	out.Reset()
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: strings.Join(append(lines, "- line 40"), "\n"), Final: false})
	paint := out.String()

	if !strings.Contains(paint, "\x1b[1S") {
		t.Fatalf("a streamed line that shifts the transcript up must scroll the region (\\x1b[1S), got %q", paint)
	}
	if !strings.Contains(paint, "\x1b[r") {
		t.Fatalf("the scrolling region must be restored after the scroll, got %q", paint)
	}
	if rows := erasedRows(paint); len(rows) > 3 {
		t.Fatalf("a one-row shift must repaint only the rows it exposed, repainted %d rows %v\npaint: %q",
			len(rows), rows, paint)
	}
	// The screen must still be exactly the frame it was asked to paint.
	r.mu.Lock()
	defer r.mu.Unlock()
	vr := renderViewport(r.activeVMLocked(), 80-viewportRightPadding, r.vpBodyHeight, 1<<30, r.diffTheme, r.cwd)
	for i, want := range vr.lines {
		if r.vpPainted[i] != want {
			t.Fatalf("after the scroll, screen row %d is %q, want %q", i+1, r.vpPainted[i], want)
		}
	}
}

func TestViewportFrameIsWrittenInsideSynchronizedOutput(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	out := r.out.(*bytes.Buffer)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "", Cursor: &cursor})

	out.Reset()
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "a new reply", Final: true})
	paint := out.String()
	// Synchronized output (DEC private mode 2026) makes the terminal present
	// the whole frame at once instead of sampling the screen part-way through
	// it. Terminals that do not implement it ignore the unknown private mode.
	if !strings.HasPrefix(paint, "\x1b[?2026h") || !strings.HasSuffix(paint, "\x1b[?2026l") {
		t.Fatalf("a frame must be written as one synchronized update, got %q", paint)
	}
	if n := strings.Count(paint, "\x1b[?2026h"); n != 1 {
		t.Fatalf("a frame must be one synchronized update, got %d, paint %q", n, paint)
	}
}

// TestViewportPaintedRowsAreSelfContained pins the invariant the damage
// comparison rests on: a row's bytes must not depend on the rows painted
// before it, or skipping an unchanged row could change how a later one looks.
// Colour is forced on because below a TTY lipgloss renders colourless
// strings, which would let every SGR assertion here pass vacuously.
func TestViewportPaintedRowsAreSelfContained(t *testing.T) {
	forceColorProfile(t)
	r := newComposerRenderer(t, 100, 40)
	out := r.out.(*bytes.Buffer)
	cursor := len("hello")
	r.RenderComposerState(ComposerRenderState{Text: "hello", Cursor: &cursor})
	for _, f := range []Frame{
		{Kind: FrameUser, Content: "please refactor the painter"},
		{Kind: FrameAssistant, Content: "**bold**, `code` and a block:\n\n```go\nfunc main() {}\n```\n", Final: true},
		{Kind: FrameThinking, Content: "thinking\nabout it", Final: true},
		{Kind: FrameTool, Title: "read_file", Content: "one\ntwo\nthree\nfour\nfive", Final: true},
		{Kind: FrameError, Content: "something failed"},
		{Kind: FrameSystem, Content: "a system note"},
		// A shell header whose command wraps the coloured span across several
		// rows: the exact shape that used to repaint continuations white.
		{Kind: FrameTool, Title: "shell", Content: "ok", Final: true,
			ToolMeta: tool.ToolMeta{Input: map[string]any{"command": longShellCommand}}},
		// Inline styles the paragraph wrapper breaks mid-span.
		{Kind: FrameAssistant, Final: true,
			Content: "Please check `readFileContentsForTheLongRunningMigrationToolAndReportProgressEverywhere` and " +
				"**a very bold statement that rambles on long enough to cross the wrap boundary of this row for sure**."},
	} {
		r.RenderFrame(f)
	}
	paintFrame(t, r, out)

	func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		assertRowsDrawIndependently(t, r.vpPainted)
		for i, row := range r.vpPainted {
			if state := sgrStateAfter(row); state != "" {
				t.Fatalf("screen row %d leaves SGR %q in effect, so the row after it is not self-contained: %q",
					i+1, state, row)
			}
		}
	}()

	// A modal overlay reflows and re-slices its line table on every paint and
	// every scroll, so its rows answer the same invariant — including the
	// first row a scroll exposes, which no earlier row precedes on screen.
	drainCaretRequest()
	r.BeginComposerOverlay()
	options := make([]string, 0, 16)
	for i := 0; i < 16; i++ {
		options = append(options, lipgloss.NewStyle().Foreground(lipgloss.Color("214")).
			Render(fmt.Sprintf("option %d — a long enough description that it wraps onto more than one row of the overlay area at this width", i)))
	}
	r.SetSoftWrappingOverlayComposer(options, -1, 0, overlayKeepScroll, softWrapFocus{})
	drainCaretRequest()
	r.mu.Lock()
	assertRowsDrawIndependently(t, r.vpPainted)
	r.mu.Unlock()

	if !r.ViewportScrollOverlay(5) {
		t.Fatal("the overlay should have had room to scroll")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	assertRowsDrawIndependently(t, r.vpPainted)
}

// A soft-wrapped overlay names its focus in logical lines, and the width
// decides how many rows one line covers: the paint must bring those rows, not
// the line's number, on screen — the way an unwrapped overlay's rows are
// brought.
func TestSoftWrappedOverlayFocusMapsLogicalLinesOntoRows(t *testing.T) {
	r := newComposerRenderer(t, 40, 16)
	// Each long line wraps onto two rows at this width (38 columns hold seven
	// of its twelve words), so the table runs: the head at row 0, six long
	// lines over rows 1-12, the focus line at row 13. Its number in the
	// table, 7, is no row at all.
	long := strings.Repeat("word ", 12)
	lines := []string{"head", long, long, long, long, long, long, "focus line", "tail line", "tail line"}
	painted := func() []string {
		r.mu.Lock()
		defer r.mu.Unlock()
		return append([]string(nil), r.vpPainted...)
	}

	// The window ends on the focused line's last row, whatever row that is.
	r.BeginComposerOverlay()
	r.SetSoftWrappingOverlayComposer(lines, -1, 0, overlayKeepScroll, softWrapFocus{Start: 7, End: 8})
	rows := painted()
	if screen := paintedScreen(r); !strings.Contains(screen, "focus line") {
		t.Fatalf("the focused line is off screen:\n%s", screen)
	}
	if last := strings.TrimSpace(stripANSI(rows[len(rows)-1])); last != "focus line" {
		t.Fatalf("the focused line must end the window (minimal scroll), got %q:\n%s", last, paintedScreen(r))
	}

	// A range taller than the window keeps its start, as a panel's does: line
	// 1's first row opens the window and the head is scrolled away. Ten rows
	// are the overlay area of a 16-row terminal, so the row ten from the end
	// is the window's first.
	r.SetSoftWrappingOverlayComposer(lines, -1, 0, overlayKeepScroll, softWrapFocus{Start: 1, End: 15})
	rows = painted()
	screen := paintedScreen(r)
	if strings.Contains(screen, "head") {
		t.Fatalf("a range taller than the window must scroll its start, not the head, to the top:\n%s", screen)
	}
	if first := strings.TrimSpace(stripANSI(rows[len(rows)-10])); !strings.HasPrefix(first, "word") {
		t.Fatalf("the window must open on the focused range's first row, got %q:\n%s", first, screen)
	}
}

// The queued-approval note is chrome, not content: it must stay under the
// window however far the overlay scrolls, and a click on it belongs to no line.
func TestQueuedApprovalNoteStaysOutOfTheScrolledWindow(t *testing.T) {
	r := newComposerRenderer(t, 40, 16)
	// Short enough to stay one row at this width: the note takes the rows it
	// needs, and a wrapped one would split the very string being looked for.
	const note = "approval waiting"
	lines := make([]string, 40)
	for i := range lines {
		lines[i] = fmt.Sprintf("row %02d", i)
	}
	r.BeginComposerOverlay()
	r.SetOverlayNote(note)

	// Following a focus at the top and at the bottom both keep the note.
	r.SetSoftWrappingOverlayComposer(lines, -1, 0, overlayKeepScroll, softWrapFocus{Start: 0, End: 1})
	if screen := paintedScreen(r); !strings.Contains(screen, note) || !strings.Contains(screen, "row 00") {
		t.Fatalf("the note or the focused row scrolled away at the top:\n%s", screen)
	}
	r.SetSoftWrappingOverlayComposer(lines, -1, 0, overlayKeepScroll, softWrapFocus{Start: 39, End: 40})
	screen := paintedScreen(r)
	if !strings.Contains(screen, note) || !strings.Contains(screen, "row 39") {
		t.Fatalf("the note or the focused row scrolled away at the bottom:\n%s", screen)
	}

	// The note's row is not part of the line table: nothing to click.
	r.mu.Lock()
	rows := append([]string(nil), r.vpPainted...)
	r.mu.Unlock()
	noteRow := -1
	for i, row := range rows {
		if strings.Contains(stripANSI(row), note) {
			noteRow = i
		}
	}
	if noteRow < 0 {
		t.Fatalf("the note is not painted:\n%s", paintedScreen(r))
	}
	// The content row directly above the note resolves, so the probe below is
	// measuring the note and not an empty screen.
	if line, _, ok := r.liveScreenLocked().overlayPosition(2, noteRow-1); !ok || line != 39 {
		t.Fatalf("the row above the note should be content line 39, got line %d ok=%v:\n%s", line, ok, paintedScreen(r))
	}
	if line, col, ok := r.liveScreenLocked().overlayPosition(2, noteRow); ok {
		t.Fatalf("a click on the note mapped to line %d col %d", line, col)
	}
}

// TestSlashComposerChipLeavesTheCardBackgroundOff is the slash command typed
// around an image chip: the chip used to put the composer card's style back
// after itself, so on the slash row, which has no card, everything typed after
// it came out on the card's grey, and the row ended with that background in
// effect for the footer painted right after it.
func TestSlashComposerChipLeavesTheCardBackgroundOff(t *testing.T) {
	forceColorProfile(t)
	r := newComposerRenderer(t, 80, 12)
	display := buildComposerDisplayText("/improve [Image #1] 如截图所示", nil, []InputAttachment{{Path: "/tmp/a.png"}})
	cursor := utf8.RuneCountInString(display)
	r.RenderComposerState(ComposerRenderState{Text: display, Cursor: &cursor})

	r.mu.Lock()
	defer r.mu.Unlock()
	row := r.vpPainted[paintedRowContaining(t, r.vpPainted, "/improve")]
	cells := rowCellBackgrounds(row)
	for c := displayLineWidth("› /improve [Image #1]"); c < len(cells); c++ {
		if cells[c] != "" {
			t.Fatalf("cell %d after the chip must be on the terminal background, got %q: %q", c, cells[c], row)
		}
	}
	assertRowsDrawIndependently(t, r.vpPainted)
	for i, row := range r.vpPainted {
		if state := sgrStateAfter(row); state != "" {
			t.Fatalf("screen row %d leaves SGR %q in effect for the row painted after it: %q", i+1, state, row)
		}
	}
}

// TestCanvasRowClosesTheStyleARowLeavesOpen: which row the painter writes
// next depends on what changed, and an erase there fills with whatever
// background is still in effect, so a row on the canvas never hands its style
// on. Capture cleaning keeps it open for selfContainedRows to carry.
func TestCanvasRowClosesTheStyleARowLeavesOpen(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"\x1b[38;5;252;48;5;238mafter the chip", "\x1b[38;5;252;48;5;238mafter the chip\x1b[0m"},
		{"\x1b[1mbold\x1b[0m tail", "\x1b[1mbold\x1b[0m tail"},
		{"\x1b[1mbold\x1b[m", "\x1b[1mbold\x1b[m"},
		{"plain", "plain"},
	} {
		if got := canvasRow(tc.in, 40); got != tc.want {
			t.Errorf("canvasRow(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if open := "\x1b[1mcarried"; fitPaintRow(open, 40) != open {
		t.Errorf("capture cleaning must leave the style open for the next row, got %q", fitPaintRow(open, 40))
	}
}

// longShellCommand is long enough that its coloured header span must wrap
// onto at least three rows at the tests' viewport width.
const longShellCommand = "CGO_ENABLED=1 go test -tags fts5 ./pkg/tui ./pkg/turn ./pkg/agent ./pkg/assembly " +
	"./pkg/run ./pkg/tool ./pkg/llm ./pkg/mcp ./pkg/state ./pkg/skill ./pkg/memory " +
	"-run TestSomethingVeryLongIndeed -count=1 -v ./internal/... ./pkg/... ./cmd/..."

// forceColorProfile turns the global lipgloss profile up to ANSI256 for the
// duration of the test. Below a TTY lipgloss renders colourless strings, so
// styled rows would carry no SGR bytes and every colour assertion would pass
// vacuously. The profile is process global: a test using this helper must not
// call t.Parallel().
func forceColorProfile(t *testing.T) {
	t.Helper()
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
}

// rowColumnStates walks row and reports, for every visible rune, the SGR state
// in effect at that cell when the row is drawn starting from state. SGR
// sequences update the state; every other rune is a visible cell. The end
// state is what a row drawn after this one inherits.
func rowColumnStates(row, state string) (cells []string, end string) {
	end = state
	for i := 0; i < len(row); {
		if row[i] == 0x1b {
			seq, n := paintEscapeSequence(row[i:])
			if n == 0 {
				i++
				continue
			}
			if seq[len(seq)-1] == 'm' {
				params := seq[2 : len(seq)-1]
				if params == "" || params == "0" {
					end = ""
				} else {
					if end != "" {
						end += ";"
					}
					end += params
				}
			}
			i += n
			continue
		}
		_, size := utf8.DecodeRuneInString(row[i:])
		i += size
		cells = append(cells, end)
	}
	return cells, end
}

// assertRowsDrawIndependently pins the invariant the damage comparison rests
// on: drawing each row alone from the default SGR state must put the same
// style on every visible cell as drawing all rows in sequence does. This
// catches both halves of the wrapped-white-header bug — a row that leaves a
// style open and a row that relies on the row above it to open one.
func assertRowsDrawIndependently(t *testing.T, rows []string) {
	t.Helper()
	carry := ""
	for i, row := range rows {
		inSequence, next := rowColumnStates(row, carry)
		alone, _ := rowColumnStates(row, "")
		if !slices.Equal(inSequence, alone) {
			t.Fatalf("screen row %d is not self-contained: drawn alone its cells carry %q, drawn in sequence they carry %q: %q",
				i+1, strings.Join(alone, "|"), strings.Join(inSequence, "|"), row)
		}
		carry = next
	}
}

// sgrStateAfter returns the SGR parameters still in effect at the end of s,
// empty when it ends in the default state.
func sgrStateAfter(s string) string {
	state := ""
	for _, m := range regexp.MustCompile(`\x1b\[([0-9;]*)m`).FindAllStringSubmatch(s, -1) {
		if m[1] == "" || m[1] == "0" {
			state = ""
			continue
		}
		if state != "" {
			state += ";"
		}
		state += m[1]
	}
	return state
}

func TestVerticalShiftPicksTheScrollThatSavesTheMostRows(t *testing.T) {
	rows := func(from, n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("row %02d", from+i)
		}
		return out
	}
	old := rows(0, 10)

	// The transcript grew by two rows at the bottom: content moved up by two.
	up := append(rows(2, 8), "new A", "new B")
	if got := verticalShift(old, up, 10); got != 2 {
		t.Fatalf("a two-row advance should scroll up by 2, got %d", got)
	}
	// The reader scrolled back by two: content moved down by two.
	down := append([]string{"older A", "older B"}, rows(0, 8)...)
	if got := verticalShift(old, down, 10); got != -2 {
		t.Fatalf("a two-row scroll back should scroll down by 2, got %d", got)
	}
	// Unrelated content shares no rows, so there is nothing to save.
	if got := verticalShift(old, rows(100, 10), 10); got != 0 {
		t.Fatalf("an unrelated frame must not scroll, got %d", got)
	}
	// A shift that rescues fewer rows than it costs is not worth issuing.
	if got := verticalShift(old, append(rows(9, 1), rows(100, 9)...), 10); got != 0 {
		t.Fatalf("a shift saving one row must not scroll, got %d", got)
	}
}

// rewrittenInPlace lists the 1-based screen rows a paint addressed and wrote
// without erasing them first.
func rewrittenInPlace(paint string) []int {
	var rows []int
	for _, m := range regexp.MustCompile(`\x1b\[(\d+);1H`).FindAllStringSubmatchIndex(paint, -1) {
		if strings.HasPrefix(paint[m[1]:], "\x1b[2K") {
			continue
		}
		n, _ := strconv.Atoi(paint[m[2]:m[3]])
		rows = append(rows, n)
	}
	return rows
}

// paintedRowContaining returns the 0-based screen row whose text holds s.
func paintedRowContaining(t *testing.T, rows []string, s string) int {
	t.Helper()
	for i, row := range rows {
		if strings.Contains(stripANSI(row), s) {
			return i
		}
	}
	t.Fatalf("no painted row holds %q: %q", s, rows)
	return -1
}

// A box-drawing glyph draws past its own row: in Terminal.app with Fira Code a
// card's │ reaches into the row below it, and the terminal redraws only the
// rows it is sent. Replacing such a row left the foot of the old │ on the
// unchanged row under it — the dot reported under a scrolled subagent view.
// The rows around a replaced box-drawing row are therefore written again, in
// place and never erased; around a row of plain text nothing else is touched.
func TestViewportRewritesTheRowsAReplacedBoxGlyphDrewOver(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	out := r.out.(*bytes.Buffer)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "", Cursor: &cursor})
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "- alpha\n- bravo\n- charlie", Final: true})
	paintFrame(t, r, out)

	r.mu.Lock()
	row := paintedRowContaining(t, r.vpPainted, "bravo")
	above, below := r.vpPainted[row-1], r.vpPainted[row+1]
	if !strings.Contains(above, "alpha") || !strings.Contains(below, "charlie") {
		r.mu.Unlock()
		t.Fatalf("rows around bravo are %q and %q", above, below)
	}
	// The screen last showed other plain text there.
	r.vpPainted[row] = "an old line"
	r.mu.Unlock()
	paint := paintFrame(t, r, out)
	if rows := erasedRows(paint); !slices.Equal(rows, []int{row + 1}) {
		t.Fatalf("only the changed row %d may be repainted, repainted %v", row+1, rows)
	}
	if rows := rewrittenInPlace(paint); len(rows) != 0 {
		t.Fatalf("replacing plain text must leave its neighbours alone, rewrote %v\npaint: %q", rows, paint)
	}

	// The screen last showed a card border there.
	r.mu.Lock()
	r.vpPainted[row] = "  │ an old card border"
	r.mu.Unlock()
	paint = paintFrame(t, r, out)
	if rows := erasedRows(paint); !slices.Equal(rows, []int{row + 1}) {
		t.Fatalf("only the changed row %d may be erased, erased %v", row+1, rows)
	}
	// Bottom row first, like every frame (see TestViewportWritesTheLastRowFirst).
	if rows := rewrittenInPlace(paint); !slices.Equal(rows, []int{row + 2, row}) {
		t.Fatalf("the rows around the replaced border (%d and %d) must be written again, rewrote %v\npaint: %q",
			row, row+2, rows, paint)
	}
	for i, content := range map[int]string{row: above, row + 2: below} {
		if !strings.Contains(paint, fmt.Sprintf("\x1b[%d;1H%s", i, content)) {
			t.Fatalf("row %d must be written over itself with its unchanged bytes %q\npaint: %q", i, content, paint)
		}
	}
	if rows := append(erasedRows(paintFrame(t, r, out)), rewrittenInPlace(out.String())...); len(rows) != 0 {
		t.Fatalf("the screen is settled, a repaint must touch nothing, touched %v", rows)
	}
}

// A region scroll is redrawn by the terminal row by row inside the region, but
// the row under it — the composer's blank spacer, whose bytes never change —
// keeps whatever the region's old bottom row drew over it, so a card border
// scrolled off the bottom left its foot there for good.
func TestViewportScrollRewritesTheRowUnderTheRegionAfterABoxGlyph(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	out := r.out.(*bytes.Buffer)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "", Cursor: &cursor})
	lines := make([]string, 0, 40)
	for i := 0; i < 40; i++ {
		lines = append(lines, fmt.Sprintf("- line %02d", i))
	}
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: strings.Join(lines, "\n"), Final: false})
	paintFrame(t, r, out)

	out.Reset()
	lines = append(lines, "- line 40 │")
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: strings.Join(lines, "\n"), Final: false})
	if !strings.Contains(out.String(), "\x1b[1S") {
		t.Fatalf("the streamed line must scroll the region, got %q", out.String())
	}
	if rows := rewrittenInPlace(out.String()); len(rows) != 0 {
		t.Fatalf("plain text scrolled off the bottom must leave the composer alone, rewrote %v", rows)
	}

	// The bottom row now carries a │; the next line scrolls it up.
	out.Reset()
	lines = append(lines, "- line 41")
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: strings.Join(lines, "\n"), Final: false})
	paint := out.String()
	if !strings.Contains(paint, "\x1b[1S") {
		t.Fatalf("the streamed line must scroll the region, got %q", paint)
	}
	r.mu.Lock()
	under := r.vpBodyHeight + 1
	r.mu.Unlock()
	if rows := rewrittenInPlace(paint); !slices.Equal(rows, []int{under}) {
		t.Fatalf("the row under the region (%d) must be written again after a │ left the bottom row, rewrote %v\npaint: %q",
			under, rows, paint)
	}
}

// TestViewportResizeRepaintsEveryRow guards the one thing damage tracking must
// not get wrong: after the terminal reflows its own grid, nothing the painter
// remembers about the screen still holds.
func TestViewportResizeRepaintsEveryRow(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	out := r.out.(*bytes.Buffer)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "", Cursor: &cursor})
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "already on screen", Final: true})

	out.Reset()
	r.ViewportResize()
	got := erasedRows(out.String())
	if len(got) != 24 {
		t.Fatalf("a resize must repaint all 24 rows, repainted %d: %v", len(got), got)
	}
}

// TestViewportResizeErasesTheDisplayFirst covers the residue a narrowed
// terminal left behind: macOS Terminal keeps each row's cells past the new
// right edge out of sight, and erasing a row drops only its visible part, so
// the hidden tail of the wider layout slid into view on the rows the narrower
// frame left short. The repaint after a geometry change must erase the whole
// display before it writes any row; an ordinary repaint must not, or every
// keystroke would blank the screen.
func TestViewportResizeErasesTheDisplayFirst(t *testing.T) {
	r := newComposerRenderer(t, 120, 24)
	out := r.out.(*bytes.Buffer)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "", Cursor: &cursor})
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "already on screen", Final: true})

	out.Reset()
	r.RenderComposerState(ComposerRenderState{Text: "h", Cursor: &cursor})
	if strings.Contains(out.String(), "\x1b[2J") {
		t.Fatalf("an ordinary repaint must not erase the display, got %q", out.String())
	}

	setForcedTermSize(80, 24)
	out.Reset()
	r.ViewportResize()
	paint := out.String()
	erase := strings.Index(paint, "\x1b[2J")
	if erase < 0 {
		t.Fatalf("the repaint after narrowing must erase the display, got %q", paint)
	}
	if row := regexp.MustCompile(`\x1b\[\d+;1H`).FindStringIndex(paint); row == nil || row[0] < erase {
		t.Fatalf("the display must be erased before any row is written, got %q", paint)
	}
}

// TestSoftwareCaretMoveLeavesNoSecondCaret covers the other half of painting
// the caret as one cell: when it moves without the line changing, the cell it
// left must be put back, or the screen shows two carets.
func TestSoftwareCaretMoveLeavesNoSecondCaret(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	out := r.out.(*bytes.Buffer)
	cursor := len("hello")
	r.RenderComposerState(ComposerRenderState{Text: "hello", Cursor: &cursor})
	r.EnableSoftwareCursor()

	// Arrow left: the composer text is untouched, only the caret moves.
	cursor--
	out.Reset()
	r.RenderComposerState(ComposerRenderState{Text: "hello", Cursor: &cursor})
	paint := out.String()

	if strings.Contains(paint, "\x1b[2K") {
		t.Fatalf("moving the caret must not erase the line being typed on, got %q", paint)
	}
	// Exactly two cells are addressed: the one the caret left, put back without
	// reverse video, and the one it moved to, painted with it.
	cells := regexp.MustCompile(`\x1b\[(\d+);(\d+)H`).FindAllStringSubmatchIndex(paint, -1)
	if len(cells) < 2 {
		t.Fatalf("a caret move must address the cell it left and the cell it took, got %q", paint)
	}
	left, took := paint[cells[0][0]:cells[1][0]], paint[cells[1][0]:]
	if strings.Contains(left, "\x1b[7m") {
		t.Fatalf("the cell the caret left must be restored without reverse video, got %q", left)
	}
	if !strings.Contains(left, " ") {
		t.Fatalf("the cell the caret left must be repainted with its own content, got %q", left)
	}
	if !strings.Contains(took, "\x1b[7mo\x1b[0m") {
		t.Fatalf("the caret must be painted over the rune at its new cell, got %q", took)
	}
	caretRow := composerTextRowScreen(r, 0) + 1
	// The prompt marker is two columns wide, so the caret sat one column past
	// "hello" and moves one column back; both are 1-based screen columns.
	wantLeft := fmt.Sprintf("\x1b[%d;%dH", caretRow, 2+len("hello")+1)
	wantTook := fmt.Sprintf("\x1b[%d;%dH", caretRow, 2+len("hell")+1)
	if !strings.HasPrefix(left, wantLeft) || !strings.HasPrefix(took, wantTook) {
		t.Fatalf("caret move should restore %q and paint %q, got %q then %q", wantLeft, wantTook, left, took)
	}
}

// hasCursorMovingByte reports whether s carries any byte the terminal acts on
// beyond printing a glyph inside the current row: a C0 control (tab, newline,
// carriage return, bell, …) or a CSI sequence that is neither SGR (…)m nor EL
// (…)K. One row of a damage-tracked canvas must never contain one.
func hasCursorMovingByte(s string) bool {
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			seq, n := paintEscapeSequence(s[i:])
			if n == 0 || !paintKeepsSequence(seq) {
				return true
			}
			i += n
			continue
		}
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
		i++
	}
	return false
}

// paintedRowDisplayWidth measures the columns a row's bytes occupy, skipping
// the SGR and EL sequences a row may carry. Same model as fitPaintRow.
func paintedRowDisplayWidth(s string) int {
	col := 0
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			_, n := paintEscapeSequence(s[i:])
			i += max(n, 1)
			continue
		}
		if s[i] < 0x20 {
			i++
			continue
		}
		rn, size := utf8.DecodeRuneInString(s[i:])
		col += runewidth.RuneWidth(rn)
		i += size
	}
	return col
}

func TestFitPaintRowKeepsOnePhysicalRow(t *testing.T) {
	const reset = "\x1b[0m"
	cases := []struct {
		name  string
		in    string
		width int
		want  string
	}{
		{"plain ascii", "hello world", 80, "hello world"},
		{"cjk fits", "你好世界", 80, "你好世界"},
		{"cjk exact budget", "你好", 4, "你好"},
		{"cjk cut before a wide rune", "你好", 3, "你" + reset},
		{"east asian ambiguous is one cell", "a±b│", 80, "a±b│"},
		{"tab after one column", "a\tb", 80, "a       b"},
		{"tab after two columns", "ab\tc", 80, "ab      c"},
		{"tab at column zero", "\tx", 80, "        x"},
		{"newline dropped", "a\nb", 80, "ab"},
		{"carriage return dropped", "a\rb", 80, "ab"},
		{"vertical tab dropped", "a\x0bb", 80, "ab"},
		{"form feed dropped", "a\x0cb", 80, "ab"},
		{"backspace dropped", "a\bb", 80, "ab"},
		{"bell dropped", "a\x07b", 80, "ab"},
		{"sgr kept", "\x1b[2mhi\x1b[0m", 80, "\x1b[2mhi\x1b[0m"},
		{"el kept", "hi\x1b[K", 80, "hi\x1b[K"},
		{"el2 kept", "\x1b[2Khi", 80, "\x1b[2Khi"},
		{"erase display dropped", "a\x1b[2Jb", 80, "ab"},
		{"cursor address dropped", "a\x1b[1;2Hb", 80, "ab"},
		{"cursor hide dropped", "a\x1b[?25hb", 80, "ab"},
		{"scroll dropped", "a\x1b[1Sb", 80, "ab"},
		{"one under the budget", "abcde", 6, "abcde"},
		{"exact budget", "abcde", 5, "abcde"},
		{"one over the budget", "abcde", 4, "abcd" + reset},
		{"cut drops the tail including its el", "hello\x1b[K", 4, "hell" + reset},
		{"cut closes an open sgr", "\x1b[2mabcdef\x1b[0m", 4, "\x1b[2mabcd" + reset},
		{"empty row", "", 80, ""},
		{"width floor", "abc", 0, "a" + reset},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := fitPaintRow(tc.in, tc.width)
			if got != tc.want {
				t.Fatalf("fitPaintRow(%q, %d) = %q, want %q", tc.in, tc.width, got, tc.want)
			}
			if again := fitPaintRow(got, tc.width); again != got {
				t.Fatalf("fitPaintRow is not a fixed point: %q became %q", got, again)
			}
			if hasCursorMovingByte(got) {
				t.Fatalf("result still carries a cursor-moving byte: %q", got)
			}
			if w := paintedRowDisplayWidth(got); w > max(tc.width, 1) {
				t.Fatalf("result paints %d columns on a %d-column row: %q", w, tc.width, got)
			}
		})
	}
}

// TestFitPaintRowKeepsAFlushFooterRowIntact pins the canvas budget decision:
// layoutComposerFooter lays the footer out to exactly the terminal width
// (sharedBlockFooterTruncateExtraRoom is zero on purpose, so the token stats
// sit flush against the right edge), and a row of exactly the terminal width
// occupies one physical row — the deferred autowrap is cleared by the next
// absolute CUP. Clipping the canvas at width-1 would slice one column off the
// token stats on every frame, so the canvas budget is the full width and the
// one-column courtesy margin stays with the producers.
func TestFitPaintRowKeepsAFlushFooterRowIntact(t *testing.T) {
	footer := layoutComposerFooter("glm high", "177 tools 33510k in / 162k out", 80)
	if w := lipgloss.Width(footer); w != 80 {
		t.Fatalf("the fixture must be a flush footer, got %d columns", w)
	}
	// The production footer row carries no trailing \x1b[K: the row spans the
	// full width, and an EL would erase the last painted cell on terminals
	// that keep the deferred wrap pending through it.
	row := "\x1b[2m" + footer + "\x1b[0m"
	if got := fitPaintRow(row, 80); got != row {
		t.Fatalf("a flush footer row must pass through the canvas unchanged, got %q", got)
	}
}

// canvasRowSegments splits one paint's bytes into the content written per
// \x1b[row;1H\x1b[2K row write: everything before the first write is frame
// setup, and a write runs until the next write, a caret address or the frame
// trailer.
func canvasRowSegments(paint string) []string {
	parts := regexp.MustCompile(`\x1b\[\d+;1H\x1b\[2K`).Split(paint, -1)
	parts = parts[1:]
	end := regexp.MustCompile(`\x1b\[\?\d+[hl]|\x1b\[\d+;\d+H`)
	for i, seg := range parts {
		if loc := end.FindStringIndex(seg); loc != nil {
			parts[i] = seg[:loc[0]]
		}
	}
	return parts
}

// assertPaintedCanvas is the invariant the damage comparison rests on, checked
// two ways: the shadow rows (what the painter believes is on screen) and the
// raw bytes of this paint's row writes must both stay inside one physical row
// each — no byte the terminal acts on beyond printing, no row wider than the
// terminal.
func assertPaintedCanvas(t *testing.T, r *Renderer, paint string, width int) {
	t.Helper()
	for i, seg := range canvasRowSegments(paint) {
		if hasCursorMovingByte(seg) {
			t.Fatalf("row write %d carries bytes the terminal acts on beyond one row: %q", i+1, seg)
		}
		if w := paintedRowDisplayWidth(seg); w > width {
			t.Fatalf("row write %d paints %d columns on a %d-column terminal: %q", i+1, w, width, seg)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, row := range r.vpPainted {
		if hasCursorMovingByte(row) {
			t.Fatalf("screen row %d carries a cursor-moving byte: %q", i+1, row)
		}
		if w := paintedRowDisplayWidth(row); w > width {
			t.Fatalf("screen row %d paints %d columns on a %d-column terminal: %q", i+1, w, width, row)
		}
	}
}

// TestCanvasRowsNeverBreakTheirPhysicalRow drives the real paint path with
// exactly the content that used to spill — tabs and newlines in a model-written
// status label, tabbed tool output — and holds the canvas to one physical row
// per synthesized row. The second frame shrinks the status row, the exact
// sequence that used to leave the spilled tail on a spacer row no write ever
// touched again.
func TestCanvasRowsNeverBreakTheirPhysicalRow(t *testing.T) {
	const width = 60
	r := newComposerRenderer(t, width, 24)
	out := r.out.(*bytes.Buffer)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "", Cursor: &cursor})
	for _, f := range []Frame{
		{Kind: FrameUser, Content: "请把表格整理一下"},
		{Kind: FrameAssistant, Content: "**bold** and a table:\n\n| a | b |\n|---|---|\n| 你好 | world |\n", Final: true},
		{Kind: FrameThinking, Content: "thinking\nabout it", Final: true},
		{Kind: FrameTool, Title: "shell", Content: "col1\tcol2\ncrlf\r\nline\rbell\x07", Final: true},
		{Kind: FrameError, Content: "something failed"},
	} {
		r.RenderFrame(f)
	}
	r.RenderTransientStatus("test", "Tasks 0/2 implement\tregistry\nand more 177 tools 33510k in / 162k out")
	assertPaintedCanvas(t, r, paintFrame(t, r, out), width)

	r.RenderTransientStatus("test", "Tasks 1/2 done")
	assertPaintedCanvas(t, r, paintFrame(t, r, out), width)
}

// TestComposerVariantsStayWithinOnePhysicalRow walks the composer's block
// variants through the same canvas invariant: the plain card, a wrapped draft,
// the slash variant, option overlay rows (whose text is producer-built and may
// carry tabs) and the queued-input preview.
func TestComposerVariantsStayWithinOnePhysicalRow(t *testing.T) {
	const width = 60
	r := newComposerRenderer(t, width, 24)
	out := r.out.(*bytes.Buffer)
	cursor := 0
	variants := []struct {
		name string
		cs   ComposerRenderState
	}{
		{"empty", ComposerRenderState{Text: "", Cursor: &cursor}},
		{"long wrapped draft", ComposerRenderState{Text: strings.Repeat("type and wrap ", 20), Cursor: &cursor}},
		{"slash command", ComposerRenderState{Text: "/help me write a very long slash command", Cursor: &cursor}},
		{"overlay rows", ComposerRenderState{Text: "/x", Cursor: &cursor, OverlayRows: []OverlayRow{
			{Text: "plain option with\ttab"},
			{Text: "selected option", Selected: true},
		}}},
		{"slash menu", ComposerRenderState{Text: "/x", Cursor: &cursor, SlashMenu: &slashPanel{
			body: []panelLine{
				{lead: panelIndent, text: "Commands", style: &panelAccentStyle},
				{lead: panelCursor + "/x    ", text: "a description with\ttab long enough to wrap under its own column"},
			},
			focusStart: 0, focusEnd: 2,
			hint: "↑/↓ to navigate tab to complete enter to run esc to close",
		}}},
		{"queued preview", ComposerRenderState{Text: "", Cursor: &cursor, PendingInput: ComposerPendingInputPreview{QueuedMessages: []string{"queued\tfollow-up"}}}},
	}
	for _, v := range variants {
		t.Run(v.name, func(t *testing.T) {
			r.RenderComposerState(v.cs)
			assertPaintedCanvas(t, r, paintFrame(t, r, out), width)
		})
	}
}

// TestForceRepaintRealignsTheShadow is Ctrl+L's contract: whatever the shadow
// believed, the next paint after a forced repaint addresses every row.
func TestForceRepaintRealignsTheShadow(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	out := r.out.(*bytes.Buffer)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "", Cursor: &cursor})
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "already on screen", Final: true})
	paintFrame(t, r, out)

	out.Reset()
	r.ForceRepaint()
	rows := erasedRows(out.String())
	if len(rows) != 24 {
		t.Fatalf("a forced repaint must address all 24 rows, addressed %v", rows)
	}
	// And it must settle: a repaint of the unchanged screen afterwards finds
	// nothing to do, so the free flicker-free behavior is intact.
	if rows := erasedRows(paintFrame(t, r, out)); len(rows) != 0 {
		t.Fatalf("after a forced repaint an unchanged screen must not erase any row, erased %v", rows)
	}
}

// A /goal draws its own lines: the objective it opened with, each further
// round with the check's reason for it, and how it ended. A line the check
// decided opens that check's view. Each line closes whatever the round before
// said, so rounds never run together into one paragraph.
func TestReducerDrawsAGoalsLines(t *testing.T) {
	tracker := NewTracker()
	r := (&Reducer{}).WithTracker(tracker)
	_ = r.Reduce(RunStartedMsg{RunID: "r1"})

	started := r.Reduce(GoalStartedMsg{RunID: "r1", Objective: "make the tests pass"})
	if len(started.Frames) != 1 {
		t.Fatalf("started frames = %#v", started.Frames)
	}
	if f := started.Frames[0]; f.Kind != FrameGoal || !f.Final || f.Title != goalTitleStarted || f.Content != "make the tests pass" || !strings.Contains(f.Summary, "esc stops") || f.AgentID != "" {
		t.Fatalf("started frame = %#v", f)
	}
	if c := tracker.SnapshotActiveRun(); c.GoalRound != 1 || c.GoalEvaluating {
		t.Fatalf("counters after the goal started = %+v", c)
	}

	_ = r.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, RunID: "r1", Content: "fixed the parser"}})
	spawned := r.Reduce(SubagentSpawnedMsg{AgentID: "check-1", AgentType: "goal-evaluator", Title: "Goal Evaluator", Task: "Objective: make the tests pass"})
	for _, f := range spawned.Frames {
		if f.SubagentLifecycleCard {
			t.Fatalf("the goal's check drew a card of its own: %#v", f)
		}
	}
	if c := tracker.SnapshotActiveRun(); !c.GoalEvaluating || c.GoalRound != 1 {
		t.Fatalf("counters while the check runs = %+v", c)
	}
	ended := r.Reduce(SubagentEndedMsg{AgentID: "check-1", AgentType: "goal-evaluator", Status: "ok", Output: `{"status":"continue"}`})
	for _, f := range ended.Frames {
		if f.SubagentLifecycleCard {
			t.Fatalf("the goal's check drew a closing card: %#v", f)
		}
	}
	if c := tracker.SnapshotActiveRun(); c.GoalEvaluating {
		t.Fatalf("counters after the check = %+v", c)
	}

	round := r.Reduce(GoalRoundStartedMsg{RunID: "r1", Round: 2, Why: "two tests still fail", CheckAgentID: "check-1"})
	if len(round.Frames) != 2 || round.Frames[0].Kind != FrameAssistant || !round.Frames[0].Final || round.Frames[0].Content != "fixed the parser" {
		t.Fatalf("round 2 must first close round 1's answer: %#v", round.Frames)
	}
	if f := round.Frames[1]; f.Kind != FrameGoal || f.Title != "Round 2" || f.Content != "two tests still fail" || f.AgentID != "check-1" || !f.SubagentLifecycleCard || !strings.Contains(f.Summary, "click to see the check") {
		t.Fatalf("round frame = %#v", f)
	}
	if c := tracker.SnapshotActiveRun(); c.GoalRound != 2 {
		t.Fatalf("counters in round 2 = %+v", c)
	}

	_ = r.Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, RunID: "r1", Content: "all green"}})
	done := r.Reduce(GoalCompletedMsg{RunID: "r1", Payload: event.GoalCompletedPayload{Status: event.GoalStatusDone, Rounds: 2, Why: "42 tests pass", DurationMs: 7_000, CheckAgentID: "check-2"}})
	if len(done.Frames) != 2 || done.Frames[0].Content != "all green" {
		t.Fatalf("the goal's end must first close the last round's answer: %#v", done.Frames)
	}
	if f := done.Frames[1]; f.Title != goalTitleDone || f.Summary != "2 rounds 7s click to see the check" || f.Content != "42 tests pass" || f.AgentID != "check-2" {
		t.Fatalf("done frame = %#v", f)
	}
	if c := tracker.SnapshotActiveRun(); c.GoalRound != 0 || c.GoalEvaluating {
		t.Fatalf("counters after the goal ended = %+v", c)
	}
}

func TestGoalCompletedFrameSaysHowTheGoalEnded(t *testing.T) {
	tests := []struct {
		payload event.GoalCompletedPayload
		title   string
		summary string
	}{
		{event.GoalCompletedPayload{Status: event.GoalStatusDone, Rounds: 1, DurationMs: 3_000}, goalTitleDone, "1 round 3s"},
		{event.GoalCompletedPayload{Status: event.GoalStatusStuck, Rounds: 4, DurationMs: 72_000, Why: "the same edit twice"}, goalTitleStuck, "4 rounds 1m 12s"},
		{event.GoalCompletedPayload{Status: event.GoalStatusCapped, Rounds: 100, DurationMs: 1_000}, goalTitleCapped, "100 rounds 1s"},
		{event.GoalCompletedPayload{Status: event.GoalStatusInterrupted, Rounds: 3}, goalTitleInterrupted, "interrupted in round 3"},
		{event.GoalCompletedPayload{Status: event.GoalStatusFailed, Rounds: 2, Why: "529 overloaded"}, goalTitleFailed, "after round 2"},
		{event.GoalCompletedPayload{Status: event.GoalStatusFailed, Rounds: 2}, goalTitleFailed, "round 2 failed"},
	}
	for _, tt := range tests {
		f := goalCompletedFrame("r1", tt.payload)
		if f.Title != tt.title || f.Summary != tt.summary || f.Content != tt.payload.Why {
			t.Errorf("%s: frame = %q / %q / %q, want %q / %q", tt.payload.Status, f.Title, f.Summary, f.Content, tt.title, tt.summary)
		}
	}
}

// A goal line reads at the brightness of the conversation around it: its
// marker and title in the goal's colour, the rest never dimmed, and the whole
// of what it is about below it.
func TestRenderGoalLine(t *testing.T) {
	useANSI256ColorProfile(t)
	objective := strings.Repeat("make every package build and every test pass ", 6)
	lines := renderFrameLines(goalStartedFrame("r1", objective), 60, DiffThemeDark, 0)
	painted := stripAllANSI(strings.Join(lines, "\n"))
	squeeze := func(s string) string { return strings.Join(strings.Fields(strings.ReplaceAll(s, "└", "")), "") }
	if !strings.HasPrefix(squeeze(painted), squeeze("◎ Goal works in rounds until a check of the workspace finds it met esc stops")) {
		t.Fatalf("goal header:\n%s", painted)
	}
	if !strings.Contains(squeeze(painted), squeeze(objective)) {
		t.Fatalf("the objective must be shown whole:\n%s", painted)
	}
	joined := strings.Join(lines, "\n")
	if strings.Contains(joined, "\x1b[2m") {
		t.Fatalf("a goal line must not be dimmed: %q", joined)
	}
	if !strings.Contains(joined, "38;5;214") || !strings.Contains(joined, "38;5;252") {
		t.Fatalf("goal line colours: %q", joined)
	}

	for _, tt := range []struct {
		frame  Frame
		marker string
	}{
		{goalRoundFrame("r1", 2, "why", ""), "↻ Round 2"},
		{goalCompletedFrame("r1", event.GoalCompletedPayload{Status: event.GoalStatusDone, Rounds: 1}), "✓ Goal met"},
		{goalCompletedFrame("r1", event.GoalCompletedPayload{Status: event.GoalStatusStuck, Rounds: 1}), "■ Goal stopped: no progress"},
		{goalCompletedFrame("r1", event.GoalCompletedPayload{Status: event.GoalStatusInterrupted, Rounds: 1}), "○ Goal stopped"},
		{goalCompletedFrame("r1", event.GoalCompletedPayload{Status: event.GoalStatusFailed, Rounds: 1}), "✗ Goal stopped: error"},
	} {
		got := stripAllANSI(strings.Join(renderFrameLines(tt.frame, 80, DiffThemeDark, 0), "\n"))
		if !strings.Contains(got, tt.marker) {
			t.Errorf("want %q in:\n%s", tt.marker, got)
		}
	}
}

func TestWorkingLineNamesTheGoalsRound(t *testing.T) {
	for _, tt := range []struct {
		counters Counters
		want     string
	}{
		{Counters{}, " Working ("},
		{Counters{GoalRound: 3}, " Working toward the goal round 3 ("},
		{Counters{GoalRound: 3, GoalEvaluating: true}, " Checking whether the goal is met after round 3 ("},
	} {
		counters := tt.counters
		status := workingStatusFormatter(func() Counters { return counters })
		if got := stripAllANSI(status(time.Second, 0, "")); !strings.Contains(got, tt.want) {
			t.Errorf("working line = %q, want %q", got, tt.want)
		}
	}
}

// A wrapped overlay row hangs under its text: the continuation lines up after
// the indentation and the bullet.
func TestSoftWrapOverlayLineHangsUnderTheText(t *testing.T) {
	rows := softWrapOverlayLine("    · /a/very/long/project/path — will not load: not a version-controlled project", 40)
	if len(rows) < 2 {
		t.Fatalf("rows = %q", rows)
	}
	if !strings.HasPrefix(rows[0], "    · /a/very") {
		t.Fatalf("first row = %q", rows[0])
	}
	for _, row := range rows[1:] {
		if !strings.HasPrefix(row, "      ") || strings.HasPrefix(row, "       ") {
			t.Fatalf("continuation %q does not hang under the text", row)
		}
		if runewidth.StringWidth(row) > 40 {
			t.Fatalf("row %q is wider than 40", row)
		}
	}
	// Rows without a gutter keep their plain indentation, as before.
	plain := softWrapOverlayLine("    an option description that is long enough to wrap twice here", 30)
	for _, row := range plain[1:] {
		if !strings.HasPrefix(row, "    ") {
			t.Fatalf("indented continuation = %q", row)
		}
	}
}

// A goal's round outlives a run that parks on an approval — the resumed run
// works in the same round — and ends only when the goal's completion says so.
func TestGoalRoundSurvivesAParkedRun(t *testing.T) {
	tracker := NewTracker()
	r := Reducer{tracker: tracker}
	r.Reduce(RunStartedMsg{RunID: "r1"})
	r.Reduce(GoalStartedMsg{RunID: "r1", Objective: "ship it"})
	r.Reduce(GoalRoundStartedMsg{RunID: "r1", Round: 3})
	r.Reduce(RunEndedMsg{RunID: "r1"})   // parked on an approval
	r.Reduce(RunStartedMsg{RunID: "r1"}) // resumed after it
	if got := tracker.SnapshotActiveRun().GoalRound; got != 3 {
		t.Fatalf("the resumed run's working line reads round %d, want 3", got)
	}
	r.Reduce(GoalCompletedMsg{RunID: "r1"})
	if got := tracker.SnapshotActiveRun().GoalRound; got != 0 {
		t.Fatalf("round after the goal ended = %d, want 0", got)
	}
}

// Every slash overlay takes the same rows at the bottom of the screen — half
// the terminal, its rule included — however much it holds: the slash menu
// under the composer, a picker with one option, a report longer than the
// screen. A body too long for them scrolls inside, with the head and the key
// hint kept on screen.
func TestSlashOverlaysShareOneHeight(t *testing.T) {
	const width, height = 80, 40
	r := newComposerRenderer(t, width, height)
	want := slashPanelHeight(height)
	blockHeight := func() int {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.paintViewportLocked()
		return height - r.vpBodyHeight
	}

	cursor := 1
	menu := slashMenuPanel(&SlashOverlay{Visible: []turn.Command{{Name: "connect", Description: "configure or switch LLM provider"}}})
	r.RenderComposerState(ComposerRenderState{Text: "/c", Cursor: &cursor, SlashMenu: &menu})
	if got := blockHeight(); got != want {
		t.Fatalf("slash menu takes %d rows, want %d", got, want)
	}

	r.BeginComposerOverlay()
	one := &selectState{options: []string{"deepseek-chat"}, label: "Model\nThe model this agent runs on"}
	one.applyFilter()
	r.SetOverlayPanel(one.panel(), true, true)
	if got := blockHeight(); got != want {
		t.Fatalf("one-option picker takes %d rows, want %d", got, want)
	}

	report := strings.Repeat("a line of the report\n", 60)
	r.SetOverlayPanel(infoPanel("Migration preview", report, "import"), true, false)
	if got := blockHeight(); got != want {
		t.Fatalf("long report takes %d rows, want %d", got, want)
	}
	r.mu.Lock()
	painted := append([]string(nil), r.vpPainted[height-want:]...)
	r.mu.Unlock()
	if !strings.Contains(stripAnsi(painted[1]), "Migration preview") || !strings.Contains(stripAnsi(painted[len(painted)-1]), "enter to import") {
		t.Fatalf("head or hint scrolled away: %q", painted)
	}
	if !r.ViewportScrollOverlay(5) {
		t.Fatal("a report longer than the panel must scroll")
	}
	r.EndOverlay()
}

// A caret painted in a tall overlay's field must not come back once the
// overlay closes. Closing it hands its rows to the transcript, which the
// painter moves with a region scroll; the caret's cell moves with them, so
// the painter must not restore it at the row it used to be on — that wrote a
// stray glyph from the old field (the "T" of "Type to filter") into whatever
// the next overlay drew there.
func TestClosedOverlayCaretIsNotRestoredAfterAScroll(t *testing.T) {
	const width, height = 80, 40
	r := newComposerRenderer(t, width, height)
	out := r.out.(*bytes.Buffer)
	for i := 0; i < 60; i++ {
		r.RenderFrame(Frame{Kind: FrameAssistant, Content: fmt.Sprintf("transcript line %02d", i), Final: true})
	}
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "", Cursor: &cursor})
	r.EnableSoftwareCursor()

	r.BeginComposerOverlay()
	// The caret shows only while the keyboard is in the filter.
	picker := &selectState{options: []string{"low", "medium", "high"}, label: "Reasoning effort", inFilter: true}
	picker.applyFilter()
	r.SetOverlayPanel(picker.panel(), true, true)
	r.mu.Lock()
	r.cursorBlinkVisible = true
	r.paintViewportLocked()
	caretRow := r.vpCursor.row
	r.mu.Unlock()
	if caretRow < 0 {
		t.Fatal("the picker's filter shows no caret")
	}

	out.Reset()
	r.EndOverlay() // paints the frame that closes the overlay
	paint := out.String() + paintFrame(t, r, out)
	if stale := fmt.Sprintf("\x1b[%d;3H", caretRow+1); strings.Contains(paint, stale) {
		t.Fatalf("closing the overlay restored the old caret cell at row %d: %q", caretRow+1, paint)
	}
}

// The painted caret follows a region scroll the way the shadow does: moved
// with its cell while it stays in the region, gone once it scrolls off, and
// untouched below the region.
func TestPaintedCursorScrollsWithTheShadow(t *testing.T) {
	c := paintedCursor{row: 10, col: 3, paint: "P", clear: "C"}
	if got := c.scrolled(20, 4); got.row != 6 || got.at(got.clear) != "\x1b[7;3HC" {
		t.Fatalf("scrolled up 4: %+v, restores with %q", got, got.at(got.clear))
	}
	if got := c.scrolled(20, 11); got.row != -1 || got.at(got.clear) != "" {
		t.Fatalf("scrolled off: %+v", got)
	}
	if got := c.scrolled(20, -3); got.row != 13 {
		t.Fatalf("scrolled down 3: %+v", got)
	}
	if got := c.scrolled(8, 4); got != c {
		t.Fatalf("a caret below the region moved: %+v", got)
	}
}

func TestRunningToolHeaderShowsElapsed(t *testing.T) {
	f := Frame{Kind: FrameTool, Title: "shell", Summary: "node x.mjs", ToolMeta: tool.ToolMeta{Status: "running"}}
	f.ToolMeta.StartedAtMs = time.Now().Add(-75 * time.Second).UnixMilli()
	b := &viewBlock{frame: f}
	if got := ToolDisplayHeader(b.displayFrame(), ""); !strings.Contains(got, "1m 15s") {
		t.Fatalf("running header lacks elapsed time: %q", got)
	}
	b.frame.ToolMeta.StartedAtMs = time.Now().UnixMilli()
	if got := ToolDisplayHeader(b.displayFrame(), ""); strings.Contains(got, "0s") {
		t.Fatalf("sub-second run shows elapsed: %q", got)
	}
}

func TestSlashComposerSoftWrapsLongArgument(t *testing.T) {
	r := NewRenderer(nil, nil)
	const width = 60
	text := "/improve plan forebrain有一个问题需要解决：通过slash命令/model或者/connect命令修改当前生效的primary agent的模型后，FOREBRAIN_HOME/forebrain.yaml配置文件里的llm"
	cursor := len([]rune(text))
	block := r.buildComposerBlock(ComposerRenderState{Text: text, Cursor: &cursor}, width)
	rows := 0
	for _, line := range block.lines {
		if w := runewidth.StringWidth(stripANSI(line)); w >= width {
			t.Fatalf("row is %d cells wide on a %d-cell terminal, the terminal would autowrap it: %q", w, width, line)
		}
		if strings.Contains(line, "improve") || strings.Contains(line, "llm") {
			rows++
		}
	}
	if rows < 2 {
		t.Fatalf("long slash text was not wrapped across rows: %q", block.lines)
	}
	last := block.lines[block.cursorRow]
	if !strings.Contains(last, "llm") {
		t.Fatalf("caret row %d is not the last text row: %q", block.cursorRow, last)
	}
}

// A query call the run was interrupted on never completes: its card settles as
// canceled with the turn, instead of waiting forever.
func TestInterruptedWaitCardSettlesAsCanceled(t *testing.T) {
	var r Reducer
	_ = r.Reduce(RunStartedMsg{RunID: "run-w"})
	started := r.Reduce(NewMessageMsg{Msg: subagentStepMessage("wait-x", tool.StepEvent{
		Kind: tool.StepKindToolStarted, ToolName: "subagent_wait",
		Input: map[string]any{"task_id": "subagent-6e5c"},
	})})
	if got := lastFanoutFrame(t, started); got.Final {
		t.Fatalf("the wait card must be live while the call runs: %#v", got)
	}
	ended := r.Reduce(RunEndedMsg{RunID: "run-w"})
	card := lastFanoutFrame(t, ended)
	if !strings.HasPrefix(card.Summary, "Canceled ") {
		t.Fatalf("summary = %q, want the canceled label", card.Summary)
	}
	if !card.Final {
		t.Fatalf("the interrupted wait card must settle, got %#v", card)
	}
	if got := r.findFanoutByStepID("wait-x"); got == nil || got.CallStatus != "canceled" {
		t.Fatalf("card state = %#v, want canceled", got)
	}
}

// dragComposer selects from one cell of the composer to another with the real
// press/drag/release path, so the anchors are the ones a mouse actually sets.
func dragComposer(r *Renderer, startCol, startRow, endCol, endRow int) {
	r.ViewportSelectStart(startCol, startRow)
	r.ViewportSelectDrag(endCol, endRow)
	r.ViewportSelectEnd(endCol, endRow)
}

// publishedSelection reads the composer range the renderer handed to the raw
// input reader, or [-1,-1] when it published none.
func publishedSelection() [2]int {
	if pub := composerSelectionRange.Load(); pub != nil {
		return *pub
	}
	return [2]int{-1, -1}
}

// TestComposerSelectionRunesCoverTheDraggedCells is the mapping behind the
// reported bug: the cells a drag covers must become the rune range of the
// buffer the raw input reader owns.
func TestComposerSelectionRunesCoverTheDraggedCells(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "hello world foo", Cursor: &cursor})
	t.Cleanup(func() { composerSelectionRange.Store(nil) })

	row := composerTextRowScreen(r, 0)
	prefix := r.vpLastComposer.text.rows[0].prefixWidth
	dragComposer(r, prefix+6, row, prefix+11, row)

	r.mu.Lock()
	start, end, ok := r.composerSelectionRunesLocked()
	r.mu.Unlock()
	if !ok || start != 6 || end != 11 {
		t.Fatalf("dragging \"world\" should map to runes [6,11), got [%d,%d) ok=%v", start, end, ok)
	}
	if got := publishedSelection(); got != [2]int{6, 11} {
		t.Fatalf("the paint should publish the composer selection, got %v", got)
	}
}

// copyNotice is the notice a released drag left: set exactly when the release
// starts copying the selection, empty when it copied nothing.
func copyNotice(r *Renderer) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.clipNotification
}

// pinNativeClipboardTextMethod pins copied-notice wording to the native
// branch, whatever clipboard tools the host running the tests happens to
// have: the wording is chosen at copy time by clipboardTextMethod.
func pinNativeClipboardTextMethod(t *testing.T) {
	t.Helper()
	prev := clipboardTextMethod
	clipboardTextMethod = func() string { return "native" }
	t.Cleanup(func() { clipboardTextMethod = prev })
}

// TestComposerDragSelectionLeavesTheClipboardAlone keeps the 2026-11-07 bug's
// behavior available as features.copy_on_select's off state: with the switch
// off and text copied elsewhere, a drag over the draft, Delete, then a paste
// must not bring back the deleted text, because releasing the drag would have
// copied it over the user's own copy. A selection in the draft is the next
// edit's target, as in a native text field, so it is not copied; one in the
// conversation still is.
func TestComposerDragSelectionLeavesTheClipboardAlone(t *testing.T) {
	pinNativeClipboardTextMethod(t)
	r := newComposerRenderer(t, 80, 24)
	r.SetCopyOnSelect(false)
	r.RenderFrame(Frame{Kind: FrameStatus, Content: "transcript line", Final: true})
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "hello world foo", Cursor: &cursor})
	t.Cleanup(func() { composerSelectionRange.Store(nil) })

	row := composerTextRowScreen(r, 0)
	prefix := r.vpLastComposer.text.rows[0].prefixWidth
	dragComposer(r, prefix+6, row, prefix+11, row)
	if got := publishedSelection(); got != [2]int{6, 11} {
		t.Fatalf("the drag should still hand \"world\" to the next edit, got %v", got)
	}
	if notice := copyNotice(r); notice != "" {
		t.Fatalf("a drag over the draft must leave the clipboard alone, got %q", notice)
	}

	// A drag from the conversation into the draft reaches text Delete would
	// take, so it is not copied either.
	transcriptRow := -1
	for i, line := range r.vpLastRender.lines {
		if strings.Contains(stripANSI(line), "transcript line") {
			transcriptRow = i
		}
	}
	if transcriptRow < 0 {
		t.Fatalf("no transcript row painted:\n%s", stripANSI(strings.Join(r.vpLastRender.lines, "\n")))
	}
	dragComposer(r, 0, transcriptRow, prefix+5, row)
	if notice := copyNotice(r); notice != "" {
		t.Fatalf("a drag reaching into the draft must leave the clipboard alone, got %q", notice)
	}

	dragComposer(r, 0, transcriptRow, 20, transcriptRow)
	if notice := copyNotice(r); !strings.HasPrefix(notice, "copied ") {
		t.Fatalf("a drag over the conversation should still copy it, got notice %q", notice)
	}
}

// clipboardCapture swaps clipboardWriteText for a stub that records the text
// of every write. writeClipboard copies on a background goroutine, so a test
// must wait for the write to land before asserting, and the seam is restored
// by cleanup only after the test had its chance to wait (the seam is read on
// the caller's goroutine, so a write started before the restore stays safe).
type clipboardCapture struct {
	writes chan string
}

func captureClipboardWrites(t *testing.T) *clipboardCapture {
	t.Helper()
	cap := &clipboardCapture{writes: make(chan string, 8)}
	prev := clipboardWriteText
	clipboardWriteText = func(_ context.Context, text string) error {
		cap.writes <- text
		return nil
	}
	t.Cleanup(func() { clipboardWriteText = prev })
	return cap
}

// wait returns the next write's text, failing the test if none lands in time.
func (c *clipboardCapture) wait(t *testing.T) string {
	t.Helper()
	select {
	case text := <-c.writes:
		return text
	case <-time.After(2 * time.Second):
		t.Fatal("no clipboard write landed")
		return ""
	}
}

// pending reports writes recorded but not yet waited for, so a test can
// assert that a step copied nothing.
func (c *clipboardCapture) pending() int {
	return len(c.writes)
}

// TestComposerDragSelectionCopiesByDefault pins features.copy_on_select's
// default: releasing a drag over the composer's text copies it to the
// clipboard and still hands the range to the next edit — the copy and the edit
// target are decoupled. A drag over the conversation keeps copying as before.
func TestComposerDragSelectionCopiesByDefault(t *testing.T) {
	pinNativeClipboardTextMethod(t)
	clip := captureClipboardWrites(t)
	r := newComposerRenderer(t, 80, 24)
	r.RenderFrame(Frame{Kind: FrameStatus, Content: "transcript line", Final: true})
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "hello world foo", Cursor: &cursor})
	t.Cleanup(func() { composerSelectionRange.Store(nil) })

	row := composerTextRowScreen(r, 0)
	prefix := r.vpLastComposer.text.rows[0].prefixWidth
	dragComposer(r, prefix+6, row, prefix+11, row)
	if notice := copyNotice(r); notice != "copied 5 chars to clipboard" {
		t.Fatalf("the default release should copy \"world\", got notice %q", notice)
	}
	if got := clip.wait(t); got != "world" {
		t.Fatalf("the default release should write \"world\" to the clipboard, got %q", got)
	}
	if got := publishedSelection(); got != [2]int{6, 11} {
		t.Fatalf("the copied selection should still be the next edit's target, got %v", got)
	}

	transcriptRow := -1
	for i, line := range r.vpLastRender.lines {
		if strings.Contains(stripANSI(line), "transcript line") {
			transcriptRow = i
		}
	}
	if transcriptRow < 0 {
		t.Fatalf("no transcript row painted:\n%s", stripANSI(strings.Join(r.vpLastRender.lines, "\n")))
	}
	dragComposer(r, 0, transcriptRow, 20, transcriptRow)
	if notice := copyNotice(r); !strings.HasPrefix(notice, "copied ") {
		t.Fatalf("a drag over the conversation should still copy it, got notice %q", notice)
	}
}

// TestCtrlCCopiesTheSelection pins Claude Code's rule for Ctrl+C with text
// selected: it copies instead of cancelling, in both copy_on_select states.
// Off: a selection in the draft, which its release left off the clipboard, is
// copied by Ctrl+C. On: the release already copied it, so Ctrl+C only drops
// the selection and announces the copy again, without writing a second time.
// Either way the selection is gone afterwards, so the next Ctrl+C is an
// ordinary one.
func TestCtrlCCopiesTheSelection(t *testing.T) {
	pinNativeClipboardTextMethod(t)

	// Off: the release leaves a draft selection off the clipboard, and Ctrl+C
	// copies it.
	captureClipboardWrites(t)
	r := newComposerRenderer(t, 80, 24)
	r.SetCopyOnSelect(false)
	r.RenderFrame(Frame{Kind: FrameStatus, Content: "transcript line", Final: true})
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "hello world foo", Cursor: &cursor})
	t.Cleanup(func() { composerSelectionRange.Store(nil) })

	if r.CopySelectionForCtrlC() {
		t.Fatal("with nothing selected Ctrl+C must stay Ctrl+C")
	}

	row := composerTextRowScreen(r, 0)
	prefix := r.vpLastComposer.text.rows[0].prefixWidth
	dragComposer(r, prefix+6, row, prefix+11, row)
	if !r.HasSelection() {
		t.Fatal("the drag should leave \"world\" selected")
	}
	if !r.CopySelectionForCtrlC() {
		t.Fatal("Ctrl+C over a selection in the draft should copy it")
	}
	if notice := copyNotice(r); notice != "copied 5 chars to clipboard" {
		t.Fatalf("Ctrl+C should copy \"world\", got notice %q", notice)
	}
	if r.HasSelection() {
		t.Fatal("the copy should drop the selection")
	}
	if got := publishedSelection(); got != [2]int{-1, -1} {
		t.Fatalf("a copied selection is no longer the next edit's target, got %v", got)
	}
	if r.CopySelectionForCtrlC() {
		t.Fatal("the next Ctrl+C has nothing selected and must stay Ctrl+C")
	}

	transcriptRow := -1
	for i, line := range r.vpLastRender.lines {
		if strings.Contains(stripANSI(line), "transcript line") {
			transcriptRow = i
		}
	}
	if transcriptRow < 0 {
		t.Fatalf("no transcript row painted:\n%s", stripANSI(strings.Join(r.vpLastRender.lines, "\n")))
	}
	dragComposer(r, 0, transcriptRow, 20, transcriptRow)
	r.mu.Lock()
	copied := r.selectCopied
	r.clipNotification = "" // the release's own notice; what follows is Ctrl+C's
	r.mu.Unlock()
	if copied == "" {
		t.Fatal("the release should have copied the conversation's text")
	}
	if !r.CopySelectionForCtrlC() {
		t.Fatal("Ctrl+C over a copied selection should still be the copy")
	}
	if want := copiedNotice(copied); copyNotice(r) != want {
		t.Fatalf("Ctrl+C should announce the release's copy again: got %q, want %q", copyNotice(r), want)
	}
	if r.HasSelection() {
		t.Fatal("Ctrl+C should drop the copied selection")
	}

	// On: the release already copied the draft selection, so Ctrl+C only
	// drops it and announces the copy again — without writing a second time.
	clip := captureClipboardWrites(t)
	r2 := newComposerRenderer(t, 80, 24)
	r2.RenderFrame(Frame{Kind: FrameStatus, Content: "transcript line", Final: true})
	cursor2 := 0
	r2.RenderComposerState(ComposerRenderState{Text: "hello world foo", Cursor: &cursor2})
	t.Cleanup(func() { composerSelectionRange.Store(nil) })

	row2 := composerTextRowScreen(r2, 0)
	prefix2 := r2.vpLastComposer.text.rows[0].prefixWidth
	dragComposer(r2, prefix2+6, row2, prefix2+11, row2)
	if got := clip.wait(t); got != "world" {
		t.Fatalf("with copy on select on, the release should write \"world\", got %q", got)
	}
	if !r2.CopySelectionForCtrlC() {
		t.Fatal("Ctrl+C over a release-copied selection should still be the copy")
	}
	if notice := copyNotice(r2); notice != "copied 5 chars to clipboard" {
		t.Fatalf("Ctrl+C should announce the release's copy again, got notice %q", notice)
	}
	if pending := clip.pending(); pending != 0 {
		t.Fatalf("Ctrl+C over a release-copied selection must not write again, got %d pending writes", pending)
	}
	if r2.HasSelection() {
		t.Fatal("Ctrl+C should drop the selection")
	}
}

// TestCopiedNoticeCountsCharacters: the notice counts grapheme clusters, the
// way Claude Code's Intl.Segmenter does — not bytes, not runes — and says
// "char" for one.
func TestCopiedNoticeCountsCharacters(t *testing.T) {
	for text, want := range map[string]string{
		"a":       "copied 1 char to clipboard",
		"原":       "copied 1 char to clipboard",
		"ab":      "copied 2 chars to clipboard",
		"原始数据":    "copied 4 chars to clipboard",
		"hello":   "copied 5 chars to clipboard",
		"👨‍👩‍👧‍👦": "copied 1 char to clipboard",
		"a\u0301": "copied 1 char to clipboard",
	} {
		if got := copiedNotice(text); got != want {
			t.Errorf("copiedNotice(%q) = %q, want %q", text, got, want)
		}
	}
}

// TestCopiedNoticeFollowsClipboardMethod pins Claude Code's selection-copied
// rule: the notice is worded by how the copy travels — copied … to clipboard
// through a native tool, sent … via OSC 52 when none is — chosen ahead of the
// write, not from its outcome.
func TestCopiedNoticeFollowsClipboardMethod(t *testing.T) {
	prev := clipboardTextMethod
	t.Cleanup(func() { clipboardTextMethod = prev })

	r := newComposerRenderer(t, 80, 24)
	clipboardTextMethod = func() string { return "native" }
	r.mu.Lock()
	r.setCopiedNotificationLocked("ab")
	r.mu.Unlock()
	if got, want := copyNotice(r), "copied 2 chars to clipboard"; got != want {
		t.Fatalf("native notice = %q, want %q", got, want)
	}

	clipboardTextMethod = func() string { return "osc52" }
	r.mu.Lock()
	r.setCopiedNotificationLocked("ab")
	r.mu.Unlock()
	if got, want := copyNotice(r), "sent 2 chars via OSC 52"; got != want {
		t.Fatalf("osc52 notice = %q, want %q", got, want)
	}
}

// TestClipNotificationLastsItsDuration pins the parameterized timer: the
// notice stands for the duration its channel asks for (2s native, 4s OSC 52
// in production) and a later notice replaces an earlier one.
func TestClipNotificationLastsItsDuration(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	r.mu.Lock()
	r.setClipNotification("stands", time.Hour)
	r.mu.Unlock()
	time.Sleep(10 * time.Millisecond)
	if got := copyNotice(r); got != "stands" {
		t.Fatalf("a fresh notice must stand, got %q", got)
	}
	r.mu.Lock()
	r.setClipNotification("brief", time.Millisecond)
	r.mu.Unlock()
	eventually(t, "the brief notice to clear", func() bool { return copyNotice(r) == "" })
}

// TestComposerSelectionRunesOnWideRunes guards the CJK case: a wide rune covers
// two cells, so both cells of a character resolve to its own boundary.
func TestComposerSelectionRunesOnWideRunes(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "你好世界", Cursor: &cursor})

	row := composerTextRowScreen(r, 0)
	prefix := r.vpLastComposer.text.rows[0].prefixWidth
	dragComposer(r, prefix+2, row, prefix+6, row) // 好 and 世, two cells each

	r.mu.Lock()
	start, end, ok := r.composerSelectionRunesLocked()
	r.mu.Unlock()
	if !ok || start != 1 || end != 3 {
		t.Fatalf("dragging 好世 should map to runes [1,3), got [%d,%d) ok=%v", start, end, ok)
	}
}

// TestComposerSelectionRunesEndOnAWideRuneTrailingCell is the reported bug: a
// drag that stopped on the trailing cell of 世 highlighted that character, but
// the range handed to the buffer stopped short of it, so one character outlived
// the Delete that was supposed to take the whole selection.
func TestComposerSelectionRunesEndOnAWideRuneTrailingCell(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "你好世界", Cursor: &cursor})
	t.Cleanup(func() { composerSelectionRange.Store(nil) })

	row := composerTextRowScreen(r, 0)
	prefix := r.vpLastComposer.text.rows[0].prefixWidth
	dragComposer(r, prefix+2, row, prefix+5, row) // 好's first cell → 世's trailing cell

	r.mu.Lock()
	start, end, ok := r.composerSelectionRunesLocked()
	r.mu.Unlock()
	if !ok || start != 1 || end != 3 {
		t.Fatalf("a drag over 好世 must select both whole, got [%d,%d) ok=%v", start, end, ok)
	}
}

// TestComposerSelectionRunesOnAReverseWideRuneDrag covers the same drag made
// from the other end: the anchors arrive right to left, and the same wide rune
// must still come out whole.
func TestComposerSelectionRunesOnAReverseWideRuneDrag(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "你好世界", Cursor: &cursor})
	t.Cleanup(func() { composerSelectionRange.Store(nil) })

	row := composerTextRowScreen(r, 0)
	prefix := r.vpLastComposer.text.rows[0].prefixWidth
	dragComposer(r, prefix+5, row, prefix+2, row) // 世's trailing cell → back to 好

	r.mu.Lock()
	start, end, ok := r.composerSelectionRunesLocked()
	r.mu.Unlock()
	if !ok || start != 1 || end != 3 {
		t.Fatalf("a reverse drag over 好世 must select both whole, got [%d,%d) ok=%v", start, end, ok)
	}
}

// TestComposerDragOverWideRunesDeletesTheWholeSelection chains the gesture: the
// drag publishes a range, and deleting that range leaves exactly the text
// outside what the drag highlighted.
func TestComposerDragOverWideRunesDeletesTheWholeSelection(t *testing.T) {
	const text = "原始数据 tail"
	r := newComposerRenderer(t, 80, 24)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})
	t.Cleanup(func() { composerSelectionRange.Store(nil) })

	row := composerTextRowScreen(r, 0)
	prefix := r.vpLastComposer.text.rows[0].prefixWidth
	dragComposer(r, prefix, row, prefix+7, row) // 原's first cell → 据's trailing cell

	sel := publishedSelection()
	if sel[0] != 0 || sel[1] != 4 {
		t.Fatalf("dragging over 原始数据 should publish runes [0,4), got %v", sel)
	}
	if got := string(deleteRuneRange([]rune(text), sel[0], sel[1])); got != " tail" {
		t.Fatalf("deleting the selection should leave %q, got %q", " tail", got)
	}
}

// TestRuneIndexPastVisualColResolvesWideRuneCells pins the end half of the
// cell→rune mapping: a boundary inside a wide rune ends past that rune, and a
// zero-width mark travels with the base rune whose cells it shares.
func TestRuneIndexPastVisualColResolvesWideRuneCells(t *testing.T) {
	cases := []struct {
		name  string
		runes string
		col   int
		want  int
	}{
		{"before the text", "abc", 0, 0},
		{"inside the first cell", "abc", 1, 1},
		{"on a row boundary", "abc", 3, 3},
		{"past the row", "abc", 9, 3},
		{"wide rune's first cell", "原始", 1, 1},
		{"wide rune's trailing cell", "原始", 2, 1},
		{"just past a wide rune", "原始", 3, 2},
		{"combining mark shares its base's cell", "e\u0301x", 1, 2},
		{"past a base and its mark", "e\u0301x", 2, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := runeIndexPastVisualCol([]rune(tc.runes), tc.col); got != tc.want {
				t.Fatalf("runeIndexPastVisualCol(%q, %d) = %d, want %d", tc.runes, tc.col, got, tc.want)
			}
		})
	}
}

// TestSelectionEndIndexForClickResolvesWideRuneCells pins the prefix arithmetic
// on top of that mapping: a field's own decoration is not text, and a drag that
// ends on it selects nothing after it.
func TestSelectionEndIndexForClickResolvesWideRuneCells(t *testing.T) {
	cases := []struct {
		name string
		col  int
		want int
	}{
		{"on the decoration", 2, 0},
		{"before the text", 0, 0},
		{"first rune's first cell", 3, 1},
		{"first rune's trailing cell", 4, 1},
		{"third rune's trailing cell", 8, 3},
		{"past the text", 12, 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := selectionEndIndexForClick([]rune("你好世界"), 2, tc.col); got != tc.want {
				t.Fatalf("selectionEndIndexForClick(col %d) = %d, want %d", tc.col, got, tc.want)
			}
		})
	}
}

// TestComposerSelectionRunesWithAChip keeps the chip case honest: the chip is
// plain text in the buffer, so a selection over it deletes its runes.
func TestComposerSelectionRunesWithAChip(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	attachments := []InputAttachment{{Path: "/tmp/priv.png", Label: "priv.png"}}
	placeholder := imageAttachmentPlaceholder(0)
	display := buildComposerDisplayText(placeholder+" tail", nil, attachments)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: display, Cursor: &cursor})

	row := composerTextRowScreen(r, 0)
	prefix := r.vpLastComposer.text.rows[0].prefixWidth
	dragComposer(r, prefix, row, prefix+displayLineWidth(placeholder), row)

	r.mu.Lock()
	start, end, ok := r.composerSelectionRunesLocked()
	r.mu.Unlock()
	want := len([]rune(placeholder))
	if !ok || start != 0 || end != want {
		t.Fatalf("dragging the chip should map to runes [0,%d), got [%d,%d) ok=%v", want, start, end, ok)
	}
}

// TestComposerSelectionOnScrolledComposer pins the offset arithmetic for a tall
// composer: anchors are stored in the full block's row space, which already
// includes the scroll offset, so subtracting it again would shift every range.
func TestComposerSelectionOnScrolledComposer(t *testing.T) {
	r := newComposerRenderer(t, 40, 12)
	text := strings.Repeat("word ", 60)
	cursor := len([]rune(text))
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})

	if r.vpLastComposer.scrollOffset == 0 {
		t.Fatal("fixture: the composer should have scrolled")
	}
	// Drag across the first two visible text rows.
	firstVisible := r.vpLastComposer.scrollOffset
	if firstVisible < r.vpLastComposer.text.firstLine {
		firstVisible = r.vpLastComposer.text.firstLine
	}
	row := firstVisible - r.vpLastComposer.text.firstLine
	above := r.vpBodyHeight + firstVisible - r.vpLastComposer.scrollOffset
	rows := r.vpLastComposer.text.rows
	if len(rows) < row+2 {
		t.Fatalf("fixture: expected two visible text rows below %d, got %d", row, len(rows))
	}
	dragComposer(r, rows[row].prefixWidth+1, above, rows[row+1].prefixWidth+2, above+1)

	r.mu.Lock()
	start, end, ok := r.composerSelectionRunesLocked()
	r.mu.Unlock()
	wantStart := rows[row].startRune + 1
	wantEnd := rows[row+1].startRune + 2
	if !ok || start != wantStart || end != wantEnd {
		t.Fatalf("a scrolled composer should map to runes [%d,%d), got [%d,%d) ok=%v",
			wantStart, wantEnd, start, end, ok)
	}
}

// TestOverlaySelectionMapsToLogicalLines covers a modal's field: a drag over a
// soft-wrapped overlay row must come back as a cell of the logical line, which
// is the space the modal resolves its own field in.
func TestOverlaySelectionMapsToLogicalLines(t *testing.T) {
	r := newComposerRenderer(t, 40, 24)
	long := strings.Repeat("word ", 12)
	r.BeginComposerOverlay()
	r.SetSoftWrappingOverlayComposer([]string{"header", long}, -1, 0, overlayKeepScroll, softWrapFocus{})

	// Find the second painted row of the wrapped logical line.
	var rows []int
	for i, ref := range r.vpOverlayRefs {
		if ref.line == 1 {
			rows = append(rows, i)
		}
	}
	if len(rows) < 2 {
		t.Fatalf("expected the long line to wrap, got %d rows", len(rows))
	}
	second := rows[1]
	r.ViewportSelectStart(1, r.vpBodyHeight+1+second)
	r.ViewportSelectDrag(5, r.vpBodyHeight+1+second)
	r.ViewportSelectEnd(5, r.vpBodyHeight+1+second)

	startLine, startCol, endLine, endCol, ok := r.OverlaySelection()
	if !ok {
		t.Fatal("a drag inside the overlay should report a selection")
	}
	if startLine != 1 || endLine != 1 {
		t.Fatalf("both cells belong to logical line 1, got %d..%d", startLine, endLine)
	}
	if startCol < r.vpOverlayRefs[second].logicalCol || endCol <= startCol {
		t.Fatalf("columns must be inside the logical line, got %d..%d", startCol, endCol)
	}
}

// TestOverlaySelectionIgnoresATranscriptOnlySelection keeps a copied
// conversation passage from deleting a field's text.
func TestOverlaySelectionIgnoresATranscriptOnlySelection(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "hello", Cursor: &cursor})
	r.BeginComposerOverlay()
	r.SetOverlayComposer([]string{"pick one", "pick two"}, -1, 0)

	// Both anchors well above the overlay block: a transcript selection.
	r.ViewportSelectStart(0, 0)
	r.ViewportSelectDrag(4, 1)
	r.ViewportSelectEnd(4, 1)

	if _, _, _, _, ok := r.OverlaySelection(); ok {
		t.Fatal("a selection that never reached the overlay must not report one")
	}
}

// TestComposerSelectionDroppedWhenTextOrCaretChanges covers the two triggers a
// native editor also uses to collapse a selection: the text changed, or the
// caret moved by keyboard.
func TestComposerSelectionDroppedWhenTextOrCaretChanges(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "hello world", Cursor: &cursor})
	t.Cleanup(func() { composerSelectionRange.Store(nil) })

	row := composerTextRowScreen(r, 0)
	prefix := r.vpLastComposer.text.rows[0].prefixWidth
	selected := func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.selectDidDrag
	}

	dragComposer(r, prefix, row, prefix+5, row)
	if !selected() {
		t.Fatal("fixture: the drag should have left a selection")
	}
	r.RenderComposerState(ComposerRenderState{Text: "hello world!", Cursor: &cursor})
	if selected() {
		t.Fatal("an edit of the draft must drop the selection")
	}
	if got := publishedSelection(); got != [2]int{-1, -1} {
		t.Fatalf("the published range must be withdrawn, got %v", got)
	}

	dragComposer(r, prefix, row, prefix+5, row)
	moved := 3
	r.RenderComposerState(ComposerRenderState{Text: "hello world!", Cursor: &moved})
	if selected() {
		t.Fatal("moving the caret by keyboard must drop the selection")
	}
}

// TestComposerSelectionDroppedAcrossOverlayOpenAndClose stops an overlay's
// anchors from landing on the composer text that takes the block back.
func TestComposerSelectionDroppedAcrossOverlayOpenAndClose(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "hello", Cursor: &cursor})

	row := composerTextRowScreen(r, 0)
	prefix := r.vpLastComposer.text.rows[0].prefixWidth
	dragComposer(r, prefix, row, prefix+3, row)
	r.BeginComposerOverlay()
	if r.selectDidDrag {
		t.Fatal("opening an overlay must drop the composer's selection")
	}

	r.SetOverlayComposer([]string{"pick one", "pick two"}, -1, 0)
	r.ViewportSelectStart(2, r.vpBodyHeight+1)
	r.ViewportSelectDrag(6, r.vpBodyHeight+1)
	r.ViewportSelectEnd(6, r.vpBodyHeight+1)
	r.EndOverlay()
	if r.selectDidDrag {
		t.Fatal("closing an overlay must drop its selection")
	}
}

// The reducer half of the transport retry: the dead attempt's buffered text
// goes, no frame is emitted, and the tracker holds the payload's progress for
// the Working line.
func TestTransportRetryMsgSetsTrackerAndEmitsNoFrames(t *testing.T) {
	tracker := NewTracker()
	var r Reducer
	r.WithTracker(tracker)
	// Seed the primary agent buffer with the dead attempt's in-flight text:
	// an assistant tail and a reasoning block that never ended.
	buf := r.agentBuf("")
	buf.assistant.WriteString("half an answer")
	buf.reasoning.WriteString("late thought")

	ev := r.Reduce(TransportRetryMsg{
		Retry: 1,
		Total: 10,
		Wait:  8 * time.Second,
		Err:   errors.New("read tcp 10.0.0.1:1->10.0.0.2:2: read: operation timed out"),
	})
	if len(ev.Frames) != 0 {
		t.Fatalf("frames = %+v, want none — the retry lives on the Working line", ev.Frames)
	}
	buf = r.agentBuf("")
	if buf == nil || buf.assistant.Len() != 0 || buf.reasoning.Len() != 0 {
		t.Fatal("the dead attempt's buffered text survived the retry")
	}
	snap := tracker.SnapshotActiveRun()
	if snap.Retry.Retry != 1 || snap.Retry.Total != 10 {
		t.Fatalf("tracker retry = %d/%d, want 1/10 from the payload", snap.Retry.Retry, snap.Retry.Total)
	}
	if !snap.Retry.Active() {
		t.Fatal("the recorded retry must read as active")
	}
	if remaining := time.Until(snap.Retry.Deadline); remaining <= 0 || remaining > 8*time.Second {
		t.Fatalf("tracker retry deadline = %v away, want about 8s", remaining)
	}
}

// The renderer half of the boundary: the dead stream's trailing live blocks
// are withdrawn (removed), while the finished block below them stays sealed
// as history, and a zero-output death changes nothing.
func TestWithdrawDeadStreamBlocksRemovesOnlyLiveBlocks(t *testing.T) {
	r := &Renderer{}
	r.vm.append(Frame{Kind: FrameThinking, Content: "sealed thought", Final: true})
	r.vm.append(Frame{Kind: FrameAssistant, Content: "dead half-answer"})
	r.WithdrawDeadStreamBlocks("", false)
	if len(r.vm.blocks) != 1 {
		t.Fatalf("blocks after withdrawal = %d, want only the finished thinking block", len(r.vm.blocks))
	}
	if got := r.vm.blocks[0].frame; got.Kind != FrameThinking || !got.Final || got.Content != "sealed thought" {
		t.Fatalf("surviving block = %+v, want the sealed thinking kept", got)
	}
	// A zero-output death has no live blocks: no-op.
	r.WithdrawDeadStreamBlocks("", false)
	if len(r.vm.blocks) != 1 {
		t.Fatalf("repeat withdrawal changed the transcript: %d blocks", len(r.vm.blocks))
	}
	// The retried attempt's first delta opens its own block.
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "fresh answer"})
	if len(r.vm.blocks) != 2 {
		t.Fatalf("blocks = %d, want the sealed one plus the fresh live one", len(r.vm.blocks))
	}
	fresh := r.vm.blocks[1].frame
	if fresh.Content != "fresh answer" || fresh.Final {
		t.Fatalf("the retried delta must start its own live block, got %+v", fresh)
	}
}

// A resend that takes the finished thinking blocks with it withdraws them
// from the view as well; a notice without the flag keeps them — that is the
// finish path, where what completed stays.
func TestWithdrawDeadStreamBlocksDropsFinishedThinkingWhenAsked(t *testing.T) {
	r := &Renderer{}
	r.vm.append(Frame{Kind: FrameThinking, Content: "finished thought", Final: true})
	r.vm.append(Frame{Kind: FrameThinking, Content: "half-streamed thought"})

	r.WithdrawDeadStreamBlocks("", true)
	if len(r.vm.blocks) != 0 {
		t.Fatalf("blocks = %d after a thinking withdraw, want both gone", len(r.vm.blocks))
	}

	// Without the flag the finished block stays, and the walk stops there.
	r.vm.append(Frame{Kind: FrameSystem, Content: "a status line"})
	r.vm.append(Frame{Kind: FrameThinking, Content: "sealed thought", Final: true})
	r.vm.append(Frame{Kind: FrameAssistant, Content: "dead half-answer"})
	r.WithdrawDeadStreamBlocks("", false)
	if len(r.vm.blocks) != 2 {
		t.Fatalf("blocks = %d, want the status line and the sealed thought", len(r.vm.blocks))
	}
	if r.vm.blocks[1].frame.Kind != FrameThinking || !r.vm.blocks[1].frame.Final {
		t.Fatalf("surviving block = %+v, want the sealed thinking kept", r.vm.blocks[1].frame)
	}
}

// The retry's Cleared notice drops the status AND withdraws whatever the
// final dead attempt left behind. At exhaustion no further non-Cleared notice
// comes — the final attempt dies after the last announcement, and the only
// notice that follows is the deferred Cleared — so it must clear the buffer
// too. On a successful retry the notice lands before the retried stream's
// first token, when the buffer is already empty: a no-op there.
func TestTransportRetryClearedClearsTheStatus(t *testing.T) {
	tracker := NewTracker()
	var r Reducer
	r.WithTracker(tracker)
	r.Reduce(TransportRetryMsg{Retry: 2, Total: 2, Wait: time.Second, Err: errors.New("x")})
	if !tracker.SnapshotActiveRun().Retry.Active() {
		t.Fatal("sanity: the retry must be pending before the clear")
	}
	// The final dead attempt streamed after the last retry was announced;
	// its words are still buffered when the Cleared notice arrives.
	buf := r.agentBuf("")
	buf.assistant.WriteString("partial answer that never")
	buf.reasoning.WriteString("dead thought")

	ev := r.Reduce(TransportRetryMsg{Retry: 2, Total: 2, Cleared: true})
	if len(ev.Frames) != 0 {
		t.Fatalf("frames = %+v, want none", ev.Frames)
	}
	if tracker.SnapshotActiveRun().Retry.Active() {
		t.Fatal("the cleared notice left the retry status pending")
	}
	buf = r.agentBuf("")
	if buf == nil || buf.assistant.Len() != 0 || buf.reasoning.Len() != 0 {
		t.Fatal("the cleared notice left the final dead attempt's text buffered")
	}
}

// A new run does not inherit the previous run's retry status.
func TestStartRunClearsAStaleRetry(t *testing.T) {
	tracker := NewTracker()
	tracker.ObserveTransportRetry("", 1, 10, time.Second, 0)
	if !tracker.SnapshotActiveRun().Retry.Active() {
		t.Fatal("sanity: the retry must be pending before the new run")
	}
	tracker.StartRun("run-2")
	if tracker.SnapshotActiveRun().Retry.Active() {
		t.Fatal("StartRun left the previous run's retry status pending")
	}
}

// A response notice is a line of the conversation: an answer finished from
// what completed draws an error frame titled "Response incomplete", and a
// stream retried without streaming draws a plain system line — both final.
func TestResponseNoticeMsgDrawsItsFrame(t *testing.T) {
	var r Reducer
	incomplete := r.Reduce(ResponseNoticeMsg{Kind: "incomplete", Text: "Connection lost mid-response. The response above may be incomplete."})
	if len(incomplete.Frames) != 1 {
		t.Fatalf("frames = %+v, want one", incomplete.Frames)
	}
	f := incomplete.Frames[0]
	if f.Kind != FrameError || f.Title != "Response incomplete" || !f.Final {
		t.Fatalf("frame = %+v, want a final error frame with the title", f)
	}
	if f.Content != "Connection lost mid-response. The response above may be incomplete." {
		t.Fatalf("frame content = %q", f.Content)
	}

	fallback := r.Reduce(ResponseNoticeMsg{Kind: "streaming_fallback", Text: llm.StreamingFallbackWarning})
	if len(fallback.Frames) != 1 {
		t.Fatalf("frames = %+v, want one", fallback.Frames)
	}
	f = fallback.Frames[0]
	if f.Kind != FrameSystem || f.Title != "" || !f.Final {
		t.Fatalf("frame = %+v, want a final untitled system frame", f)
	}
	if f.Content != llm.StreamingFallbackWarning {
		t.Fatalf("frame content = %q, want the warning sentence", f.Content)
	}

	// A notice naming a subagent lands in that agent's view, not the
	// conversation's.
	named := r.Reduce(ResponseNoticeMsg{AgentID: "task-7", Kind: "incomplete", Text: "Server error mid-response. The response above may be incomplete."})
	if len(named.Frames) != 1 || named.Frames[0].AgentID != "task-7" {
		t.Fatalf("frames = %+v, want one routed to the named agent", named.Frames)
	}
}

// The replay path produces the same frame the live conversation saw: one
// reduction, not a parallel rendering.
func TestReplayResponseNoticeMessageProducesTheSameFrame(t *testing.T) {
	var r Reducer
	live := r.Reduce(ResponseNoticeMsg{Kind: "incomplete", Text: "Connection lost mid-response. The response above may be incomplete."})

	payload, err := json.Marshal(event.ResponseNoticePayload{Kind: "incomplete", Text: "Connection lost mid-response. The response above may be incomplete."})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	evt := event.RunEvent{ID: "evt-1", Type: event.RunEventResponseNotice, Payload: payload}
	msg, ok := replayResponseNoticeMessage(evt)
	if !ok {
		t.Fatal("a response_notice event must replay")
	}
	replayed := r.Reduce(msg)
	if len(replayed.Frames) != len(live.Frames) {
		t.Fatalf("replay frames = %+v, live = %+v", replayed.Frames, live.Frames)
	}
	got, want := replayed.Frames[0], live.Frames[0]
	if got.Kind != want.Kind || got.Title != want.Title || got.Content != want.Content || got.Final != want.Final {
		t.Fatalf("replayed frame = %+v, want the live frame %+v", got, want)
	}

	if _, ok := replayResponseNoticeMessage(event.RunEvent{ID: "evt-2", Type: event.RunEventImageRejected}); ok {
		t.Fatal("another event type must not replay as a response notice")
	}
}

// A batch execution's footer says the terminal is read-only, and Plan mode —
// which is fixed there — never takes that segment over.
func TestBatchFooterLabel(t *testing.T) {
	renderer := NewRenderer(io.Discard, io.Discard)
	renderer.SetComposerFooter(ComposerFooter{Model: "openai/gpt-5"})
	renderer.SetBatchReadOnly(true)

	footer := func() string {
		renderer.mu.Lock()
		defer renderer.mu.Unlock()
		return stripANSI(renderer.composerFooterText(120))
	}
	if got := footer(); !strings.HasPrefix(got, batchReadOnlyFooterLabel) {
		t.Fatalf("batch footer = %q, want it to start with %q", got, batchReadOnlyFooterLabel)
	}

	renderer.SetPlanMode(true)
	if got := footer(); strings.Contains(got, planModeFooterLabel) {
		t.Fatalf("batch footer still shows plan mode: %q", got)
	}

	// Leaving the batch conversation gives the footer back to the mode.
	renderer.SetBatchReadOnly(false)
	if got := footer(); strings.HasPrefix(got, batchReadOnlyFooterLabel) || !strings.Contains(got, planModeFooterLabel) {
		t.Fatalf("footer after the batch conversation = %q", got)
	}
}

// The footer names how many other agents are working in this tree, and says
// nothing at all when nobody else is: the ordinary case is not a fact worth a
// line (plan 199 §3.5).
func TestFooterSaysHowManyAgentsShareTheTree(t *testing.T) {
	renderer := NewRenderer(io.Discard, io.Discard)
	renderer.SetComposerFooter(ComposerFooter{Model: "opencode-go/deepseek-v4.1-flash"})

	footer := func() string {
		renderer.mu.Lock()
		defer renderer.mu.Unlock()
		return stripANSI(renderer.composerFooterText(120))
	}
	if got := footer(); strings.Contains(got, "⇄") {
		t.Fatalf("footer with nobody else in the tree = %q, want no count", got)
	}

	renderer.SetPeerCount(2)
	if got := footer(); !strings.Contains(got, "⇄ 2") {
		t.Fatalf("footer = %q, want the same-tree count", got)
	}
	// The count is a segment like the model: it does not replace one.
	if got := footer(); !strings.Contains(got, "opencode-go/deepseek-v4.1-flash") {
		t.Fatalf("footer = %q, want the model kept beside the count", got)
	}

	renderer.SetPeerCount(0)
	if got := footer(); strings.Contains(got, "⇄") {
		t.Fatalf("footer after the other agents left = %q, want the count gone", got)
	}
}

// The footer writes a thinking level all lowercase — the one label table's
// name lowercased, never the capitalized display form — so a conversation
// pinned to xhigh reads xhigh and one pinned to none reads off, in the
// conversation's own footer and in a subagent view alike (owner 2026-11-18;
// /model and the web chip keep the display names). A row that pins no level
// has no segment at all rather than saying "Default": a conversation that
// pins nothing has nothing to report.
func TestComposerFooterUsesTheOneEffortLabelTable(t *testing.T) {
	renderer := NewRenderer(io.Discard, io.Discard)
	primary := func() string {
		renderer.mu.Lock()
		defer renderer.mu.Unlock()
		return stripANSI(renderer.composerFooterText(140))
	}

	renderer.SetComposerFooter(ComposerFooter{Model: "zhipuai/glm-5.3", ReasoningEffort: "xhigh"})
	if got := primary(); !strings.Contains(got, "zhipuai/glm-5.3 xhigh") {
		t.Fatalf("footer = %q, want the wire value the request carries", got)
	}

	renderer.SetComposerFooter(ComposerFooter{Model: "zhipuai/glm-5.3", ReasoningEffort: "none"})
	got := primary()
	if !strings.Contains(got, "zhipuai/glm-5.3 none") {
		t.Fatalf("footer = %q, want the wire value the request carries", got)
	}

	renderer.SetComposerFooter(ComposerFooter{Model: "zhipuai/glm-5.3"})
	if got := primary(); strings.Contains(got, "default") || !strings.Contains(got, "zhipuai/glm-5.3") {
		t.Fatalf("footer = %q, want the level segment gone when nothing is pinned", got)
	}

	// The subagent view reads the same table for the level its spawn announced.
	const agentID = "subagent-bbfae04b-820d-421c-bf30-e67c406c0dda"
	renderer.NoteSubagentSpawned(agentID, "explore", ComposerFooter{
		Model: "openai/gpt-4.1-mini", ReasoningEffort: "none",
	})
	renderer.setActiveViewLocked(agentID)
	view := strings.TrimRight(strings.TrimSpace(stripANSI(renderer.composerFooterText(140))), " ")
	if !strings.HasSuffix(view, "openai/gpt-4.1-mini none") {
		t.Fatalf("subagent footer = %q, want the wire value the request carries", view)
	}
}

// A folded card rebuilds its head from statusMarker, so a peer send card must
// answer there with the same glyph its expanded card draws: the collapsed head
// is the same card. A call that has not gone out — running, parked at its gate,
// refused, or abandoned — must never answer ↗.
func TestPeerSendCardKeepsItsMarkerWhenFolded(t *testing.T) {
	send := func(status string) Frame {
		return Frame{
			Kind: FrameTool, Title: "peer_send", Final: true,
			ToolMeta: tool.ToolMeta{ToolName: "peer_send", Status: status,
				Input: map[string]any{"to": "builder", "message": "hello"}},
		}
	}
	cases := []struct{ status, want string }{
		{"completed", "↗"},
		{"failed", "✗"},
		{"running", spinnerGlyphs[0]},
		{"awaiting approval", "○"},
		{"canceled", "○"},
		{"denied", "●"},
	}
	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			if got := statusMarker(send(tc.status), 0); got != tc.want {
				t.Fatalf("folded marker for a %s send = %q, want %q", tc.status, got, tc.want)
			}
		})
	}
}

// A roster read off the loop paints the composer without disturbing anything
// else, and any other message stays with the reducer.
func TestPeerTreeCountNotificationPaintsTheFooter(t *testing.T) {
	renderer := NewRenderer(io.Discard, io.Discard)
	state := &streamState{}

	if handlePeerTreeCountNotification(renderer, state, TokenUsageDeltaMsg{}) {
		t.Fatal("an unrelated message must fall through to the reducer")
	}
	if !handlePeerTreeCountNotification(renderer, state, PeerTreeCountMsg{Peers: make([]tool.WorkTreePeer, 3)}) {
		t.Fatal("a tree roster is handled here")
	}
	renderer.mu.Lock()
	count := renderer.peerCount
	renderer.mu.Unlock()
	if count != 3 {
		t.Fatalf("renderer peer count = %d, want 3", count)
	}
	if len(state.peerTree) != 3 {
		t.Fatalf("state roster = %d rows, want 3", len(state.peerTree))
	}
}

// peerTreeTestSession is a conversation whose same-tree roster only changes
// when it says so: what the footer needs is the read after each signal.
type peerTreeTestSession struct {
	Session
	mu   sync.Mutex
	rows []tool.WorkTreePeer
	feed chan struct{}
	done chan struct{}
	once sync.Once
}

func (s *peerTreeTestSession) PeerWorkTreePeers(context.Context) []tool.WorkTreePeer {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]tool.WorkTreePeer, len(s.rows))
	copy(out, s.rows)
	return out
}

func (s *peerTreeTestSession) SubscribePeerTree(context.Context) (<-chan struct{}, func()) {
	return s.feed, func() { s.once.Do(func() { close(s.done) }) }
}

// TestPeerTreeCountFollowsTheDirectory pins the change-driven read: one roster
// at start, one after each change, and a goroutine that leaves with its
// context. Nothing here is on a clock.
func TestPeerTreeCountFollowsTheDirectory(t *testing.T) {
	session := &peerTreeTestSession{
		rows: []tool.WorkTreePeer{{Name: "peer-a"}, {Name: "peer-b"}},
		feed: make(chan struct{}, 1),
		done: make(chan struct{}),
	}
	queue := event.New[any]()
	ctx, cancel := context.WithCancel(context.Background())
	out := queue.Start(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		watchPeerTreeCount(ctx, session, queue)
	}()

	first, ok := nextPeerTreeMsg(t, out)
	if !ok || len(first.Peers) != 2 {
		t.Fatalf("first roster = %+v, want the two rows", first.Peers)
	}
	session.feed <- struct{}{}
	if msg, ok := nextPeerTreeMsg(t, out); !ok || len(msg.Peers) != 2 {
		t.Fatalf("roster after the first change = %+v, want the two rows", msg.Peers)
	}
	session.feed <- struct{}{}
	if msg, ok := nextPeerTreeMsg(t, out); !ok || len(msg.Peers) != 2 {
		t.Fatalf("roster after the second change = %+v, want the two rows", msg.Peers)
	}

	cancel()
	exited := make(chan struct{})
	go func() {
		wg.Wait()
		close(exited)
	}()
	select {
	case <-exited:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("the watch did not leave with its context")
	}
	select {
	case <-session.done:
	default:
		t.Fatal("the subscription was not cancelled")
	}
}

// nextPeerTreeMsg takes the next roster the queue delivered, waiting a moment
// for the loop to produce it.
func nextPeerTreeMsg(t *testing.T, out <-chan any) (PeerTreeCountMsg, bool) {
	t.Helper()
	deadline := time.After(time.Second)
	for {
		select {
		case raw, ok := <-out:
			if !ok {
				return PeerTreeCountMsg{}, false
			}
			if msg, ok := raw.(PeerTreeCountMsg); ok {
				return msg, true
			}
		case <-deadline:
			return PeerTreeCountMsg{}, false
		}
	}
}

// The deliverable card and its per-turn group (moved from the orphan test file
// deliverables_test.go, which had no deliverables.go to sit beside).

// rows is the delivered set these tests share: two files of different classes.
func deliverableRows() []tool.Deliverable {
	return []tool.Deliverable{
		{Title: "2026 Q3 review", Name: "q3.md", Kind: "markdown", RelPath: "out/q3.md", Size: 2048},
		{Title: "ddl.sql", Name: "ddl.sql", Kind: "text", RelPath: "db/ddl.sql", Size: 288994},
	}
}

// manyDeliverables builds n rows, every other one with a name long enough to
// wrap at the test width.
func manyDeliverables(n int) []tool.Deliverable {
	rows := make([]tool.Deliverable, 0, n)
	for i := 0; i < n; i++ {
		rel := fmt.Sprintf("out/f%02d.txt", i)
		if i%2 == 0 {
			// The label is the path, so this is the row that wraps.
			rel = fmt.Sprintf("out/f%02d-%s.txt", i, strings.Repeat("很长的文件名", 6))
		}
		name := fmt.Sprintf("file-%02d.txt", i)
		rows = append(rows, tool.Deliverable{
			Title: name, Name: name, Kind: "text",
			RelPath: rel, Size: int64(1000 + i),
		})
	}
	return rows
}

// deliverableToolMessage is one completed present_files step as the live
// surface hands it to the reducer.
func deliverableToolMessage(rows []tool.Deliverable, status, content string) NewMessageMsg {
	return NewMessageMsg{Msg: Message{
		Kind: MsgKindTool, StepID: "call_1", ToolName: "present_files",
		Content:   content,
		ToolMeta:  tool.ToolMeta{ToolName: "present_files", Status: status, Deliverables: rows},
		Timestamp: time.Unix(1700000000, 0),
	}}
}

// TestPresentFilesDrawsItsHeadAloneAndKeepsDeliverables pins the delivery
// card's rule (owner 2026-12-02): a present_files call draws its card in
// every state — its head alone, never its body (TestPresentFilesCardIsItsHeadAlone
// pins the rendering) — while the structured rows it reported still reach the
// turn's group at the turn's close. A record with no rows (a legacy
// "Presented files." card) draws its head too and gives the turn no files.
func TestPresentFilesDrawsItsHeadAloneAndKeepsDeliverables(t *testing.T) {
	for _, tc := range []struct {
		status  string
		content string
	}{
		{status: "running", content: ""},
		{status: "awaiting approval", content: ""},
		{status: "completed", content: "- **q3.md** markdown 2.0 KB `out/q3.md`"},
		{status: "failed", content: "**error** (present_files)\n\n```\npermission denied\n```"},
		{status: "cancelled", content: "Presented files."},
	} {
		r := &Reducer{}
		frames := r.Reduce(deliverableToolMessage(deliverableRows(), tc.status, tc.content)).Frames
		if len(frames) != 1 || frames[0].Kind != FrameTool {
			t.Fatalf("%s: frames = %#v, want the one head-only card", tc.status, frames)
		}
	}
	// The card's rows survive: the turn closes with one group holding both
	// files.
	r := &Reducer{}
	r.Reduce(deliverableToolMessage(deliverableRows(), "completed", ""))
	ev := r.Reduce(RunEndedMsg{RunID: "run-1", ClosesTurn: true, EndedNormally: true})
	if len(ev.Frames) != 1 || ev.Frames[0].Kind != FrameDeliverables || len(ev.Frames[0].Deliverables) != 2 {
		t.Fatalf("closing frames = %#v, want the call's two rows in one group", ev.Frames)
	}
	// A step recorded before the tool reported rows draws its head and gives
	// the turn no deliverables at all.
	r2 := &Reducer{}
	if frames := r2.Reduce(deliverableToolMessage(nil, "completed", "Presented files.")).Frames; len(frames) != 1 || frames[0].Kind != FrameTool {
		t.Fatalf("legacy rowless card = %#v, want its head drawn", frames)
	}
	if got := r2.Reduce(RunEndedMsg{RunID: "run-1", ClosesTurn: true, EndedNormally: true}).Frames; len(got) != 0 {
		t.Fatalf("a turn that presented no rows drew %#v", got)
	}
}

// TestDeliverablesGroupClosesTheTurnOnce covers the turn boundary the group
// hangs on: a turn resumed by an approval runs twice and still presents one
// group, drawn at the run-end that closes the turn, after the turn's text.
func TestDeliverablesGroupClosesTheTurnOnce(t *testing.T) {
	r := &Reducer{}
	r.Reduce(deliverableToolMessage(deliverableRows()[:1], "completed", ""))
	// The first run ends, the turn continues: no group yet.
	if got := r.Reduce(RunEndedMsg{RunID: "run-1"}).Frames; len(got) != 0 {
		t.Fatalf("a continuing run closed the turn with %#v", got)
	}
	// The resumed run presents the second file and closes the turn.
	r.Reduce(deliverableToolMessage(deliverableRows()[1:], "completed", ""))
	ev := r.Reduce(RunEndedMsg{RunID: "run-2", ClosesTurn: true, EndedNormally: true})
	if len(ev.Frames) != 1 || ev.Frames[0].Kind != FrameDeliverables {
		t.Fatalf("closing frames = %#v, want one deliverables group", ev.Frames)
	}
	group := ev.Frames[0]
	if len(group.Deliverables) != 2 {
		t.Fatalf("group rows = %#v, want both runs' files", group.Deliverables)
	}
	if group.EventID != "" {
		t.Fatalf("group event id = %q, want none: one turn has one producer", group.EventID)
	}
	if ev.WorkedStatus == "" {
		t.Fatal("the closing run drew no Worked for line")
	}
	// The rows are taken, not copied: a second close cannot draw them again.
	if got := r.Reduce(RunEndedMsg{RunID: "run-3", ClosesTurn: true, EndedNormally: true}).Frames; len(got) != 0 {
		t.Fatalf("the same turn's rows were drawn twice: %#v", got)
	}
}

// TestDeliverablesGroupDedupesRows pins that a row list reaching the reducer
// twice does not double a line in the group.
func TestDeliverablesGroupDedupesRows(t *testing.T) {
	r := &Reducer{}
	r.Reduce(deliverableToolMessage(deliverableRows(), "completed", ""))
	r.Reduce(deliverableToolMessage(deliverableRows(), "completed", ""))
	ev := r.Reduce(RunEndedMsg{RunID: "run-1", ClosesTurn: true, EndedNormally: true})
	if len(ev.Frames) != 1 || len(ev.Frames[0].Deliverables) != 2 {
		t.Fatalf("group = %#v, want the two files once each", ev.Frames)
	}
}

// TestDeliverablesGroupOneRowPerFile pins the group's key: one row per file,
// including when a turn presented the same path twice. present_files records a
// new artifact row per presentation, so two versions of one path carry two
// ids — keying by id drew the file twice (the owner's screenshot). The later
// row's content holds the first presentation's place.
func TestDeliverablesGroupOneRowPerFile(t *testing.T) {
	v1 := tool.Deliverable{ID: "art-1", Title: "q3.md", Name: "q3.md", Kind: "markdown", RelPath: "out/q3.md", Size: 2048}
	v2 := tool.Deliverable{ID: "art-2", Title: "q3.md", Name: "q3.md", Kind: "markdown", RelPath: "out/q3.md", Size: 4096}
	other := tool.Deliverable{ID: "art-3", Title: "logo.png", Name: "logo.png", Kind: "image", RelPath: "assets/logo.png", Size: 521}
	r := &Reducer{}
	r.Reduce(deliverableToolMessage([]tool.Deliverable{v1, other, v2}, "completed", ""))
	ev := r.Reduce(RunEndedMsg{RunID: "run-1", ClosesTurn: true, EndedNormally: true})
	rows := ev.Frames[0].Deliverables
	if len(rows) != 2 {
		t.Fatalf("group rows = %#v, want one row per file", rows)
	}
	if rows[0].ID != "art-2" || rows[0].Size != 4096 || rows[1].ID != "art-3" {
		t.Fatalf("group = %#v, want the latest version of out/q3.md in its first place", rows)
	}
	// The same row reaching the reducer twice (a republished step) is one row.
	r2 := &Reducer{}
	r2.Reduce(deliverableToolMessage([]tool.Deliverable{v1, v1}, "completed", ""))
	ev = r2.Reduce(RunEndedMsg{RunID: "run-1", ClosesTurn: true, EndedNormally: true})
	if rows := ev.Frames[0].Deliverables; len(rows) != 1 || rows[0].ID != "art-1" {
		t.Fatalf("republished rows = %#v, want one", rows)
	}
	// A legacy row without an id keys by its path too, and the later version
	// wins even when its size and title differ from the first.
	legacy := tool.Deliverable{Title: "q3.md", Name: "q3.md", Kind: "markdown", RelPath: "out/q3.md", Size: 2048}
	legacyLater := tool.Deliverable{Title: "q3.md", Name: "q3.md", Kind: "markdown", RelPath: "out/q3.md", Size: 4096}
	r3 := &Reducer{}
	r3.Reduce(deliverableToolMessage([]tool.Deliverable{legacy, legacyLater}, "completed", ""))
	ev = r3.Reduce(RunEndedMsg{RunID: "run-1", ClosesTurn: true, EndedNormally: true})
	if rows := ev.Frames[0].Deliverables; len(rows) != 1 || rows[0].Size != 4096 {
		t.Fatalf("legacy path rows = %#v, want one holding the later version", rows)
	}
	// One file name in two directories is two files.
	first := tool.Deliverable{ID: "art-4", Title: "report.md", Name: "report.md", Kind: "markdown", RelPath: "reports/report.md"}
	second := tool.Deliverable{ID: "art-5", Title: "report.md", Name: "report.md", Kind: "markdown", RelPath: "archive/report.md"}
	r4 := &Reducer{}
	r4.Reduce(deliverableToolMessage([]tool.Deliverable{first, second}, "completed", ""))
	ev = r4.Reduce(RunEndedMsg{RunID: "run-1", ClosesTurn: true, EndedNormally: true})
	if rows := ev.Frames[0].Deliverables; len(rows) != 2 {
		t.Fatalf("one name in two directories = %#v, want two rows", rows)
	}
}

// TestDeliverablesGroupUnionsFrameArtifacts pins the turn close's union: the
// closing run-end's artifact rows join what the present_files steps showed
// live, one row per file — a file only the batch collection registered arrives
// in the frame's rows and still appears, and a file that is both presented and
// framed shows once, in its presented place.
func TestDeliverablesGroupUnionsFrameArtifacts(t *testing.T) {
	presented := tool.Deliverable{ID: "art-1", Title: "2026 Q3 review", Name: "q3.md", Kind: "markdown", RelPath: "out/q3.md", Size: 2048}
	r := &Reducer{}
	r.Reduce(deliverableToolMessage([]tool.Deliverable{presented}, "completed", ""))
	ev := r.Reduce(RunEndedMsg{RunID: "run-1", ClosesTurn: true, EndedNormally: true, RunArtifacts: event.RunArtifacts{Artifacts: []event.Artifact{
		// The same file the step presented: same id, one row.
		{ID: "art-1", Name: "q3.md", Title: "2026 Q3 review", Kind: "markdown", RelPath: "out/q3.md", Size: 2048},
		// A file only the top-up registered: frame-only, after the presented.
		{ID: "art-2", Name: "logo.png", Title: "logo.png", Kind: "image", RelPath: "assets/logo.png", Size: 521, Origin: state.ArtifactOriginFallback},
	}}})
	if len(ev.Frames) != 1 || ev.Frames[0].Kind != FrameDeliverables {
		t.Fatalf("frames = %#v, want one deliverables group", ev.Frames)
	}
	rows := ev.Frames[0].Deliverables
	if len(rows) != 2 {
		t.Fatalf("group rows = %#v, want presented + top-up once each", rows)
	}
	if rows[0].ID != "art-1" || rows[1].ID != "art-2" {
		t.Fatalf("group order = %#v, want the presented row first, frame-only after", rows)
	}
	// A turn that presented nothing still closes with the frame's rows.
	r2 := &Reducer{}
	ev = r2.Reduce(RunEndedMsg{RunID: "run-1", ClosesTurn: true, EndedNormally: true, RunArtifacts: event.RunArtifacts{Artifacts: []event.Artifact{
		{ID: "art-2", Name: "logo.png", Title: "logo.png", Kind: "image", RelPath: "assets/logo.png", Size: 521},
	}}})
	if len(ev.Frames) != 1 || len(ev.Frames[0].Deliverables) != 1 || ev.Frames[0].Deliverables[0].ID != "art-2" {
		t.Fatalf("top-up-only group = %#v", ev.Frames)
	}
}

// TestDeliverablesGroupLiveReplayParity pins the two paths draw the identical
// group: live reduces the closing run-end's RunArtifacts, replay reads the
// same rows out of the stored terminal event — a turn whose only deliverable
// was the engine's top-up looks the same resumed as it did live.
func TestDeliverablesGroupLiveReplayParity(t *testing.T) {
	artifacts := event.RunArtifacts{Artifacts: []event.Artifact{{
		ID: "art-9", Name: "logo.png", Title: "logo.png", Kind: "image",
		RelPath: "assets/logo.png", Size: 521, Origin: state.ArtifactOriginFallback,
	}}}
	// Live: the closing run-end carries the rows; the turn presented nothing.
	live := (&Reducer{}).Reduce(RunEndedMsg{RunID: "run-1", ClosesTurn: true, EndedNormally: true, RunArtifacts: artifacts})
	if len(live.Frames) != 1 || live.Frames[0].Kind != FrameDeliverables {
		t.Fatalf("live frames = %#v, want the top-up group", live.Frames)
	}
	liveLines, _ := renderFrameLinesWithAgents(live.Frames[0], 80, DiffThemeDark, 0)
	if len(liveLines) == 0 {
		t.Fatal("the live group rendered no lines")
	}
	// Replay: the same rows as the stored terminal run-end event carries
	// them, unioned exactly the way the replay group draws them.
	evt := event.NewRunEvent("", "run-1", "s-1", event.RunEventTurnCompleted,
		event.TurnCompletedPayload{RunArtifacts: artifacts}, time.Unix(1700000000, 0))
	replayRows := replayFrameDeliverables([]event.RunEvent{evt})["run-1"].rows
	if len(replayRows) != 1 || replayRows[0].ID != "art-9" {
		t.Fatalf("replay frame rows = %#v", replayRows)
	}
	replayLines, _ := renderFrameLinesWithAgents(Frame{Kind: FrameDeliverables, Deliverables: replayRows, Final: true}, 80, DiffThemeDark, 0)
	if strings.Join(liveLines, "\n") != strings.Join(replayLines, "\n") {
		t.Fatalf("live and replay groups differ:\nlive:   %q\nreplay: %q", liveLines, replayLines)
	}
}

// TestDeliverablesLongPathGlyphLeadsFirstRow pins the layout a long path takes:
// the class glyph stays on the path's first row (the word wrap used to push it
// onto a row of its own whenever the path did not fit beside it), the path
// breaks after its slashes so a file name never parts mid-word, and every
// continuation hangs under the path's left edge — the indent the fold reads
// back to count files.
func TestDeliverablesLongPathGlyphLeadsFirstRow(t *testing.T) {
	long := "/Users/doudou/workspace/hundsun/guangfa/chatibsagent/chatibs_audit_agent/src/main/java/com/hundsun/ai/chatibs/agent/openclaw/OpenclawSkillRouting.java"
	rows := []tool.Deliverable{
		{Title: "OpenclawSkillRouting.java", Name: "OpenclawSkillRouting.java", Kind: "text", RelPath: long, Size: 1024},
		{Title: "q3.md", Name: "q3.md", Kind: "markdown", RelPath: "out/q3.md", Size: 2048},
	}
	diffs := []event.TurnDiffFile{{Path: long, Added: 59, Deleted: 0}, {Path: "out/q3.md", Added: 7, Deleted: 5}}
	glyph := tool.ArtifactKindGlyph("text")
	for _, width := range []int{150, 40} {
		lines := renderFrameLines(Frame{Kind: FrameDeliverables, Deliverables: rows, TurnDiffs: diffs, Final: true}, width, DiffThemeDark, 0)
		plain := stripANSIAll(lines)
		if !strings.HasPrefix(plain[0], "  "+glyph+" /") {
			t.Fatalf("width %d: first row = %q, want the glyph leading the path", width, plain[0])
		}
		for i, row := range plain {
			if row == "  "+glyph {
				t.Fatalf("width %d: row %d is the glyph alone:\n%s", width, i, strings.Join(plain, "\n"))
			}
		}
		// The file name stays whole on one row; at a width that can hold them,
		// its counts ride beside it.
		nameRow := -1
		for i, row := range plain {
			if strings.Contains(row, "OpenclawSkillRouting.java") {
				nameRow = i
			}
		}
		if nameRow < 0 {
			t.Fatalf("width %d: the file name is split across rows:\n%s", width, strings.Join(plain, "\n"))
		}
		if width == 150 && !strings.Contains(plain[nameRow], "+59") {
			t.Fatalf("width %d: counts not beside the file name: %q", width, plain[nameRow])
		}
		if width == 150 {
			want := []string{
				"  " + glyph + " " + strings.TrimSuffix(long, "OpenclawSkillRouting.java"),
				"    OpenclawSkillRouting.java +59 -0",
				"  ¶ out/q3.md +7 -5",
			}
			if len(plain) != len(want) {
				t.Fatalf("width %d rows = %q, want %q", width, plain, want)
			}
			for i := range want {
				if plain[i] != want[i] {
					t.Fatalf("width %d row %d = %q, want %q", width, i, plain[i], want[i])
				}
			}
		}
		for i := 1; i < nameRow; i++ {
			if !strings.HasPrefix(plain[i], "    ") || startsDeliverableRow(plain[i]) {
				t.Fatalf("width %d: continuation %d = %q, want the four-cell hang", width, i, plain[i])
			}
		}
		if got := deliverableGroupsIn(lines); got != len(rows) {
			t.Fatalf("width %d: fold counts %d files, want %d:\n%s", width, got, len(rows), strings.Join(plain, "\n"))
		}
	}
	// A row that fits keeps one line, its counts at the end.
	short := renderFrameLines(Frame{Kind: FrameDeliverables, Deliverables: rows[1:], TurnDiffs: diffs[1:], Final: true}, 80, DiffThemeDark, 0)
	if len(short) != 1 || stripANSI(short[0]) != "  ¶ out/q3.md +7 -5" {
		t.Fatalf("short row = %q, want one line with its counts", short)
	}
}

// TestWithdrawnTurnDropsItsDeliverables pins that a withdrawn turn is a turn
// that never happened: its files do not leak into the next turn's group.
func TestWithdrawnTurnDropsItsDeliverables(t *testing.T) {
	live := &foregroundTurn{}
	withdrawn := &foregroundTurn{}
	withdrawn.withdraw()
	r := &Reducer{}
	r.Reduce(RunStartedMsg{RunID: "run-1", turn: live})
	r.Reduce(deliverableToolMessage(deliverableRows(), "completed", ""))
	if ev := r.Reduce(RunEndedMsg{RunID: "run-1", turn: withdrawn, ClosesTurn: true, EndedNormally: true}); len(ev.Frames) != 0 {
		t.Fatalf("a withdrawn turn drew %#v", ev.Frames)
	}
	// The next turn presents nothing of its own: it inherits nothing either.
	ev := r.Reduce(RunEndedMsg{RunID: "run-2", turn: &foregroundTurn{}, ClosesTurn: true, EndedNormally: true})
	if len(ev.Frames) != 0 {
		t.Fatalf("a later turn inherited %#v", ev.Frames)
	}
}

// deliverableGroupsIn counts the files a rendered (or folded) body lists,
// skipping any trailing hint row the caller cut off.
func deliverableGroupsIn(lines []string) int {
	plain := make([]string, len(lines))
	for i, line := range lines {
		plain[i] = sgrPattern.ReplaceAllString(line, "")
	}
	return len(deliverableLineGroups(plain))
}

// TestDeliverablesFoldByFile covers the fold both ways: four files fold to
// three rows plus a hint, and a click unfolds them and folds them back.
func TestDeliverablesFoldByFile(t *testing.T) {
	four := []tool.Deliverable{
		{Title: "q3.md", Name: "q3.md", Kind: "markdown", RelPath: "out/q3.md", Size: 2048},
		{Title: "ddl.sql", Name: "ddl.sql", Kind: "text", RelPath: "db/ddl.sql", Size: 288},
		{Title: "deck.pptx", Name: "deck.pptx", Kind: "presentation", RelPath: "out/deck.pptx", Size: 512},
		{Title: "shot.png", Name: "shot.png", Kind: "image", RelPath: "out/shot.png", Size: 1024},
	}
	vm := viewModel{}
	block := vm.append(Frame{Kind: FrameDeliverables, Deliverables: four, Final: true})
	if !block.collapsible {
		t.Fatal("four files must fold")
	}
	full, _ := renderFrameLinesWithAgents(block.displayFrame(), 80, DiffThemeDark, 0)
	if len(full) != len(four) {
		t.Fatalf("four short rows rendered %d rows: %q", len(full), full)
	}
	// A row is the file's path and nothing else (owner rulings): the glyph
	// carries the class and the suffix repeats it, so neither the class nor
	// the size is drawn, and no separator appears between facts.
	if got, want := stripANSI(full[0]), "  ¶ out/q3.md"; got != want {
		t.Fatalf("row = %q, want %q", got, want)
	}
	for _, row := range full {
		plain := stripANSI(row)
		if strings.Contains(plain, " · ") {
			t.Fatalf("row %q draws a separator", plain)
		}
		for _, redundant := range []string{"markdown", "B", "KB"} {
			if strings.Contains(plain, redundant) {
				t.Fatalf("row %q repeats %q", plain, redundant)
			}
		}
	}
	folded, headerLocal := foldBlockLines(block, full, 80, 0, "")
	if headerLocal != 0 {
		t.Fatalf("collapsed header row = %d, want 0 so the hint row is clickable", headerLocal)
	}
	if len(folded) != toolOutputMaxLines+1 {
		t.Fatalf("collapsed rows = %d, want %d files + hint:\n%s", len(folded), toolOutputMaxLines, strings.Join(folded, "\n"))
	}
	if plain := stripANSI(folded[len(folded)-1]); !strings.Contains(plain, "··· 1 more deliverable click to show") {
		t.Fatalf("hint = %q", plain)
	}
	if got := deliverableGroupsIn(folded[:len(folded)-1]); got != toolOutputMaxLines {
		t.Fatalf("collapsed body lists %d files, want %d", got, toolOutputMaxLines)
	}

	// Clicking the hint unfolds; the rows come back whole and the hint says how
	// to fold again.
	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	hintRow := -1
	for i, line := range vr.lines {
		if strings.Contains(stripANSI(line), "more deliverable") {
			hintRow = i
			break
		}
	}
	if hintRow < 0 {
		t.Fatalf("no fold hint on screen:\n%s", stripANSI(strings.Join(vr.lines, "\n")))
	}
	if !vm.toggleAtScreenRow(vr, hintRow) {
		t.Fatal("clicking the hint did not toggle the group")
	}
	expanded := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	expandedPlain := stripANSI(strings.Join(expanded.lines, "\n"))
	if !strings.Contains(expandedPlain, "··· click to hide") {
		t.Fatalf("expanded screen lacks the hide hint:\n%s", expandedPlain)
	}
	if strings.Contains(expandedPlain, "more deliverable") {
		t.Fatalf("expanded screen still shows the fold hint:\n%s", expandedPlain)
	}
	if got := deliverableGroupsIn(expanded.lines[:len(expanded.lines)-1]); got != len(four) {
		t.Fatalf("expanded body lists %d files, want %d:\n%s", got, len(four), expandedPlain)
	}
	// Clicking the "click to hide" row folds it back to three files.
	hideRow := -1
	for i, line := range expanded.lines {
		if strings.Contains(stripANSI(line), "click to hide") {
			hideRow = i
		}
	}
	if hideRow < 0 || !vm.toggleAtScreenRow(expanded, hideRow) {
		t.Fatalf("clicking %q did not fold the group back", "click to hide")
	}
	again := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	if plain := stripANSI(strings.Join(again.lines, "\n")); !strings.Contains(plain, "··· 1 more deliverable click to show") {
		t.Fatalf("folded-back screen:\n%s", plain)
	}
}

// TestDeliverablesFoldCountsFilesNotRows is the resource and wrapping case: 50
// files fold to 3 + a hint counting 47, and unfolding lists all 50 even though
// half of the titles wrap. Counting rendered rows instead of files would fold
// away a file's own wrapped tail and report the wrong remainder.
func TestDeliverablesFoldCountsFilesNotRows(t *testing.T) {
	rows := manyDeliverables(50)
	block := (&viewModel{}).append(Frame{Kind: FrameDeliverables, Deliverables: rows, Final: true})
	full, _ := renderFrameLinesWithAgents(block.displayFrame(), 80, DiffThemeDark, 0)
	if len(full) <= len(rows) {
		t.Fatalf("expected wrapped rows, got %d rows for %d files", len(full), len(rows))
	}
	if got := deliverableGroupsIn(full); got != len(rows) {
		t.Fatalf("groups = %d, want %d files", got, len(rows))
	}
	folded, _ := foldBlockLines(block, full, 80, 0, "")
	if plain := stripANSI(folded[len(folded)-1]); !strings.Contains(plain, "··· 47 more deliverables click to show") {
		t.Fatalf("hint = %q", plain)
	}
	if got := deliverableGroupsIn(folded[:len(folded)-1]); got != toolOutputMaxLines {
		t.Fatalf("collapsed body lists %d files, want %d:\n%s", got, toolOutputMaxLines, strings.Join(folded, "\n"))
	}
	block.expanded = true
	expanded, headerLocal := foldBlockLines(block, full, 80, 0, "")
	if headerLocal != 0 {
		t.Fatalf("expanded header row = %d, want 0", headerLocal)
	}
	if len(expanded) != len(full)+1 {
		t.Fatalf("expanded rows = %d, want %d + the hide hint", len(expanded), len(full))
	}
	if got := deliverableGroupsIn(expanded[:len(expanded)-1]); got != len(rows) {
		t.Fatalf("expanded body lists %d files, want %d", got, len(rows))
	}
}

// TestDeliverableRowsAreClickable pins the hover highlight: every row of the
// group is a click target, the first one included, because the group has no
// header. A group too short to fold is clickable the same way — its rows open
// files, they do not need a fold to be worth clicking. How far along the row
// each target reaches is textOnlyTarget's answer: see
// TestDeliverableRowsAreTargetsOnlyOnTheirText.
func TestDeliverableRowsAreClickable(t *testing.T) {
	vm := viewModel{}
	vm.append(Frame{Kind: FrameDeliverables, Deliverables: manyDeliverables(5), Final: true})
	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	if len(vr.lines) < toolOutputMaxLines+1 {
		t.Fatalf("rows on screen = %d", len(vr.lines))
	}
	for row := 0; row < toolOutputMaxLines+1; row++ {
		if !vr.isClickableRow(row, &vm) {
			t.Fatalf("row %d of the group is not clickable", row)
		}
	}

	small := viewModel{}
	small.append(Frame{Kind: FrameDeliverables, Deliverables: deliverableRows(), Final: true})
	svr := renderViewport(&small, 80, 20, 0, DiffThemeDark)
	for row := 0; row < 2; row++ {
		if !svr.isClickableRow(row, &small) {
			t.Fatalf("row %d of the small group is not clickable", row)
		}
	}
}

// deliverableClickRenderer builds a renderer the way the TUI launches: a
// project root cached for path-relative work, viewport mode on, one
// deliverables group painted. The opener is stubbed and returned with what it
// was asked to open.
func deliverableClickRenderer(t *testing.T, rows []tool.Deliverable, cwd string, scrollOffset int) (*Renderer, *[]string) {
	t.Helper()
	opened := stubImageOpener(t)
	r := NewRenderer(io.Discard, io.Discard).WithWorkingDir(cwd)
	r.viewportMode = true
	r.vm.append(Frame{Kind: FrameDeliverables, Deliverables: rows, Final: true})
	r.vpHeight, r.vpBodyHeight = 10, 10
	r.vpLastRender = renderViewport(&r.vm, 80, 10, scrollOffset, DiffThemeDark, cwd)
	return r, opened
}

// deliverableRowOf returns the 0-based screen row of the painted line naming
// needle, skipping hint rows, or -1.
func deliverableRowOf(lines []string, needle string) int {
	for i, line := range lines {
		plain := stripANSI(line)
		if strings.Contains(plain, needle) && !strings.HasPrefix(strings.TrimSpace(plain), "···") {
			return i
		}
	}
	return -1
}

// TestDeliverableClickOpensTheClickedFile pins what a click on the group now
// does: the file row opens its file with the OS viewer (a relative label is
// joined against the project root), a wrapped continuation opens the same
// file, the fold hint row keeps toggling and opens nothing, a group too short
// to fold opens on any of its rows, a modal overlay leaves it all inert, a
// double click opens once, and a group scrolled so its top is off the screen
// still opens the clicked file — not an earlier one.
func TestDeliverableClickOpensTheClickedFile(t *testing.T) {
	cwd := t.TempDir()
	t.Run("relative rows open joined against the project root", func(t *testing.T) {
		rows := []tool.Deliverable{
			{ID: "a1", Name: "report.md", Kind: "markdown", RelPath: "out/report.md"},
			{ID: "a2", Name: "data.json", Kind: "text", RelPath: "data.json"},
		}
		r, opened := deliverableClickRenderer(t, rows, cwd, 0)
		row := deliverableRowOf(r.vpLastRender.lines, "out/report.md")
		if row < 0 {
			t.Fatalf("no painted row for out/report.md:\n%s", stripANSI(strings.Join(r.vpLastRender.lines, "\n")))
		}
		clickRow(t, r, row)
		if len(*opened) != 1 || (*opened)[0] != filepath.Join(cwd, "out", "report.md") {
			t.Fatalf("opened = %v, want [%s]", *opened, filepath.Join(cwd, "out", "report.md"))
		}
		row = deliverableRowOf(r.vpLastRender.lines, "data.json")
		clickRow(t, r, row)
		if len(*opened) != 2 || (*opened)[1] != filepath.Join(cwd, "data.json") {
			t.Fatalf("opened = %v, want the second file too", *opened)
		}
	})

	t.Run("a wrapped continuation opens the same file", func(t *testing.T) {
		r, opened := deliverableClickRenderer(t, manyDeliverables(2), cwd, 0)
		// The glyph leads the path's first row; a label longer than the row
		// hangs its rest under the path's left edge. Clicking either row opens
		// that file.
		firstRow := deliverableRowOf(r.vpLastRender.lines, "out/f00-")
		if firstRow < 0 || !startsDeliverableRow(stripANSI(r.vpLastRender.lines[firstRow])) {
			t.Fatalf("the wrapping fixture painted no glyph-led first row for f00:\n%s", stripANSI(strings.Join(r.vpLastRender.lines, "\n")))
		}
		labelRow := firstRow + 1
		if labelRow >= len(r.vpLastRender.lines) || startsDeliverableRow(stripANSI(r.vpLastRender.lines[labelRow])) {
			t.Fatalf("the wrapping fixture painted no continuation row for f00:\n%s", stripANSI(strings.Join(r.vpLastRender.lines, "\n")))
		}
		want := filepath.Join(cwd, "out", "f00-很长的文件名很长的文件名很长的文件名很长的文件名很长的文件名很长的文件名.txt")
		clickRow(t, r, firstRow)
		clickRow(t, r, labelRow)
		if len(*opened) != 2 || (*opened)[0] != want || (*opened)[1] != want {
			t.Fatalf("opened = %v, want the first file twice", *opened)
		}
	})

	t.Run("the hint row toggles and opens nothing; a file row opens and stays", func(t *testing.T) {
		r, opened := deliverableClickRenderer(t, manyDeliverables(5), cwd, 0)
		hint := -1
		for i, line := range r.vpLastRender.lines {
			if strings.Contains(stripANSI(line), "more deliverable") {
				hint = i
				break
			}
		}
		if hint < 0 {
			t.Fatalf("no fold hint painted:\n%s", stripANSI(strings.Join(r.vpLastRender.lines, "\n")))
		}
		clickRow(t, r, hint)
		if len(*opened) != 0 {
			t.Fatalf("the hint row opened %v", *opened)
		}
		if !strings.Contains(stripANSI(strings.Join(r.vpLastRender.lines, "\n")), "click to hide") {
			t.Fatal("clicking the hint row did not expand the group")
		}
		row := deliverableRowOf(r.vpLastRender.lines, "out/f01.txt")
		clickRow(t, r, row)
		if len(*opened) != 1 || (*opened)[0] != filepath.Join(cwd, "out", "f01.txt") {
			t.Fatalf("opened = %v, want [%s]", *opened, filepath.Join(cwd, "out", "f01.txt"))
		}
		if !strings.Contains(stripANSI(strings.Join(r.vpLastRender.lines, "\n")), "click to hide") {
			t.Fatal("opening a file row folded the group")
		}
	})

	t.Run("a modal overlay leaves the rows inert", func(t *testing.T) {
		r, opened := deliverableClickRenderer(t, deliverableRows(), cwd, 0)
		row := deliverableRowOf(r.vpLastRender.lines, "out/q3.md")
		if row < 0 {
			t.Fatal("no painted row for out/q3.md")
		}
		r.mu.Lock()
		r.overlayActive = true
		r.mu.Unlock()
		clickRow(t, r, row)
		if len(*opened) != 0 {
			t.Fatalf("a modal overlay must not open files: %v", *opened)
		}
		r.mu.Lock()
		r.overlayActive = false
		r.mu.Unlock()
		clickRow(t, r, row)
		if len(*opened) != 1 || (*opened)[0] != filepath.Join(cwd, "out", "q3.md") {
			t.Fatalf("after the overlay closed, opened = %v", *opened)
		}
	})

	t.Run("a double click opens once", func(t *testing.T) {
		r, opened := deliverableClickRenderer(t, deliverableRows(), cwd, 0)
		row := deliverableRowOf(r.vpLastRender.lines, "out/q3.md")
		clickRow(t, r, row) // clickRow resets the multi-click clock: a single click
		if len(*opened) != 1 {
			t.Fatalf("the first click opened %v", *opened)
		}
		// The second press lands within the threshold on the same cell, so it
		// advances to word selection and never arms a plain click.
		r.ViewportSelectStart(0, row)
		r.ViewportSelectEnd(0, row)
		if len(*opened) != 1 {
			t.Fatalf("the second click of a double click opened %v", *opened)
		}
	})

	t.Run("a scrolled group opens the clicked file, not an earlier one", func(t *testing.T) {
		// Expanded 50-file group painted with the block's top scrolled off:
		// the window opens on a wrapped continuation, so a count over the
		// painted window alone loses the file above it and lands one early.
		r, opened := deliverableClickRenderer(t, manyDeliverables(50), cwd, 13)
		r.mu.Lock()
		for _, b := range r.vm.blocks {
			b.expanded = true
		}
		r.mu.Unlock()
		r.vpLastRender = renderViewport(&r.vm, 80, 10, 13, DiffThemeDark, cwd)
		if top := stripANSI(r.vpLastRender.lines[0]); startsDeliverableRow(top) {
			t.Fatalf("the fixture wants the window to open mid-file, got a file start: %q", top)
		}
		row := deliverableRowOf(r.vpLastRender.lines, "out/f09.txt")
		if row < 0 {
			t.Fatalf("f09 not on the scrolled screen:\n%s", stripANSI(strings.Join(r.vpLastRender.lines, "\n")))
		}
		clickRow(t, r, row)
		if len(*opened) != 1 || (*opened)[0] != filepath.Join(cwd, "out", "f09.txt") {
			t.Fatalf("opened = %v, want [%s]", *opened, filepath.Join(cwd, "out", "f09.txt"))
		}
	})
}

// TestDeliverableGroupScopeFollowsProjectType pins the owner rulings of
// 2026-11-19 and 2026-12-15 together: an office conversation's group drops a
// row outside the project workspace (a kept plan is the one artifact that
// lands there), while a coding conversation's group keeps every changed file
// — inside and outside the project directory alike — the outside one drawn
// by its absolute path and the in-project absolute one relativized.
func TestDeliverableGroupScopeFollowsProjectType(t *testing.T) {
	cwd := t.TempDir()
	inside := filepath.Join(cwd, "out", "report.md")
	// The paths are absolute in the host's own spelling: "/outside/plan.md"
	// has no volume on Windows and would read as project-relative there.
	outsideDir := t.TempDir()
	planOutside := filepath.Join(outsideDir, "plans", "plan.md")
	changedOutside := filepath.Join(outsideDir, "application-local.yml")
	renderGroup := func(projectType string) string {
		r := NewRenderer(io.Discard, io.Discard).WithWorkingDir(cwd)
		r.SetProjectType(projectType)
		r.viewportMode = true
		r.vpHeight, r.vpBodyHeight = 20, 20
		ev := (&Reducer{}).Reduce(RunEndedMsg{
			RunID:      "run-1",
			ClosesTurn: true, EndedNormally: true,
			RunArtifacts: event.RunArtifacts{Artifacts: []event.Artifact{
				{ID: "p1", Path: planOutside, Name: "plan.md", Kind: "markdown", Origin: "plan"},
				{ID: "a1", Path: inside, Name: "report.md", Kind: "markdown"},
				{ID: "a2", Path: changedOutside, RelPath: filepath.ToSlash(changedOutside), Name: "application-local.yml", Kind: "text"},
			}},
		})
		if len(ev.Frames) != 1 || ev.Frames[0].Kind != FrameDeliverables {
			t.Fatalf("%s: closing frames = %#v, want one deliverables group", projectType, ev.Frames)
		}
		for _, f := range ev.Frames {
			r.RenderFrame(f)
		}
		return stripANSI(strings.Join(r.vpLastRender.lines, "\n"))
	}

	office := renderGroup(state.ProjectTypeOffice)
	if strings.Contains(office, "plan.md") || strings.Contains(office, "application-local.yml") {
		t.Fatalf("an office group must not paint out-of-project rows:\n%s", office)
	}
	if !strings.Contains(office, "out/report.md") || strings.Contains(office, inside) {
		t.Fatalf("the in-project row must paint once, by its relative path:\n%s", office)
	}

	coding := renderGroup(state.ProjectTypeCoding)
	if !strings.Contains(coding, "out/report.md") || strings.Contains(coding, inside) {
		t.Fatalf("the in-project row must paint once, by its relative path:\n%s", coding)
	}
	// The long temp path may wrap across painted lines; dropping the padding
	// and newlines rebuilds the label the row drew.
	compact := strings.Join(strings.Fields(coding), "")
	if !strings.Contains(compact, filepath.ToSlash(changedOutside)) {
		t.Fatalf("a coding group must paint the out-of-project file by its absolute path:\n%s", coding)
	}
}

// replayedDeliverableTurns builds the stored transcript of one turn: the
// person's message and a completed present_files row carrying the rows in its
// facts and tool meta (which is what BuildToolMeta stored live).
func replayedDeliverableTurns(worked bool, rows []tool.Deliverable) []state.Message {
	presented := make([]any, 0, len(rows))
	for _, row := range rows {
		presented = append(presented, map[string]any{
			"id": row.ID, "title": row.Title, "name": row.Name, "kind": row.Kind,
			"rel_path": row.RelPath, "size": row.Size,
		})
	}
	evt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call_1", ToolName: "present_files",
		Input:  map[string]any{"files": presented},
		Output: map[string]any{"presented": presented},
	}
	call := factsToolRow(2, "call_1", evt, "")
	call.RunID = "run-1"
	call.CreatedAt = 1700000100
	if worked {
		call.RunStartedAtMs = 1700000000000
		call.RunFinishedAtMs = 1700000120000
		call.RunWorkedMs = 12000
	}
	return []state.Message{
		{RowID: 1, RunID: "run-1", Role: "user", Content: "present the files", CreatedAt: 1700000000},
		call,
	}
}

// replayDeliverableBlocks replays the turns and returns the block frames in
// order, so the group's position can be asserted against the line it closes.
func replayDeliverableBlocks(t *testing.T, turns []state.Message) []Frame {
	t.Helper()
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	replayTimelineWithWorkers(renderer, turns, nil, &Reducer{}, nil, nil, testStepCards)
	var frames []Frame
	for _, block := range renderer.vm.blocks {
		frames = append(frames, block.frame)
	}
	return frames
}

// TestReplayDrawsTheGroupAboveItsWorkedLine pins the replayed position: the
// turn's files are drawn after its text and immediately before its "Worked for"
// line, never after it.
func TestReplayDrawsTheGroupAboveItsWorkedLine(t *testing.T) {
	frames := replayDeliverableBlocks(t, replayedDeliverableTurns(true, deliverableRows()))
	group, worked := -1, -1
	for i, f := range frames {
		switch {
		case f.Kind == FrameDeliverables:
			if group >= 0 {
				t.Fatalf("replay drew %d groups", 2)
			}
			group = i
		case f.Kind == FrameStatus && strings.HasPrefix(strings.TrimSpace(f.Title), "Worked for"):
			worked = i
		}
	}
	if group < 0 || worked < 0 {
		t.Fatalf("group at %d, worked line at %d (frames %#v)", group, worked, frames)
	}
	if group+1 != worked {
		t.Fatalf("group at %d, worked line at %d: the group must sit right above it", group, worked)
	}
	if len(frames[group].Deliverables) != 2 {
		t.Fatalf("replayed group rows = %#v", frames[group].Deliverables)
	}
	// Replay draws the delivery's card too, as its head alone: one card for
	// the call, and the group remains the one place the files are listed.
	cards := 0
	for _, f := range frames {
		if f.Kind != FrameTool {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(f.ToolMeta.ToolName), "present_files") || strings.EqualFold(strings.TrimSpace(f.Title), "present_files") {
			cards++
		}
	}
	if cards != 1 {
		t.Fatalf("replay drew %d present_files cards, want exactly one head-only card (frames %#v)", cards, frames)
	}
}

// TestReplayDrawsTheGroupWithoutARunEnd is the crashed-turn case: a turn that
// recorded no run-end line still ends where the next person's message begins,
// and its files are not lost.
func TestReplayDrawsTheGroupWithoutARunEnd(t *testing.T) {
	turns := replayedDeliverableTurns(false, deliverableRows())
	frames := replayDeliverableBlocks(t, turns)
	group := -1
	for i, f := range frames {
		if f.Kind == FrameDeliverables {
			group = i
		}
	}
	if group < 0 {
		t.Fatalf("a turn with no run-end lost its group (frames %#v)", frames)
	}
	if len(frames[group].Deliverables) != 2 {
		t.Fatalf("replayed group rows = %#v", frames[group].Deliverables)
	}
}

// TestReplayKeepsOneGroupPerTurnAcrossRuns pins the merge: two runs of one turn
// (an approval resumed it) present one group, at the turn's last run-end.
func TestReplayKeepsOneGroupPerTurnAcrossRuns(t *testing.T) {
	turns := replayedDeliverableTurns(true, deliverableRows()[:1])
	second := state.Message{
		RowID: 3, RunID: "run-2", Role: "tool", ToolStepID: "call_2",
		PartsJSON: turns[1].PartsJSON, CreatedAt: 1700000200,
		RunStartedAtMs: 1700000100000, RunFinishedAtMs: 1700000130000, RunWorkedMs: 30000,
	}
	turns = append(turns, second)
	frames := replayDeliverableBlocks(t, turns)
	group, lastWorked := -1, -1
	groups := 0
	for i, f := range frames {
		if f.Kind == FrameDeliverables {
			groups++
			group = i
		}
		if f.Kind == FrameStatus && strings.HasPrefix(strings.TrimSpace(f.Title), "Worked for") {
			lastWorked = i
		}
	}
	if groups != 1 {
		t.Fatalf("replay drew %d groups for one turn, want 1", groups)
	}
	if group < 0 || group+1 != lastWorked {
		t.Fatalf("group at %d, last worked line at %d", group, lastWorked)
	}
	// The same file presented by both runs is one row, not two.
	if len(frames[group].Deliverables) != 1 {
		t.Fatalf("group rows = %#v", frames[group].Deliverables)
	}
}

// TestReplayFrameDeliverablesOneRowPerFile pins the replay half of the group's
// key: a terminal event carrying two presented versions of one path — what a
// turn that presented a file twice stored — replays as one row, the later
// version's, in the first place, not two.
func TestReplayFrameDeliverablesOneRowPerFile(t *testing.T) {
	payload, err := json.Marshal(event.TurnCompletedPayload{RunArtifacts: event.RunArtifacts{Artifacts: []event.Artifact{
		{ID: "art-1", Name: "README.md", Title: "plans/README.md", Kind: "markdown", RelPath: "plans/README.md", Size: 869854},
		{ID: "art-2", Name: "README.md", Title: "plans/README.md", Kind: "markdown", RelPath: "plans/README.md", Size: 871486},
		{ID: "art-3", Name: "logo.png", Title: "logo.png", Kind: "image", RelPath: "assets/logo.png", Size: 521},
	}}})
	if err != nil {
		t.Fatalf("marshal turn-completed payload: %v", err)
	}
	rows := replayFrameDeliverables([]event.RunEvent{{Type: event.RunEventTurnCompleted, RunID: "run-1", Payload: payload}})["run-1"].rows
	if len(rows) != 2 {
		t.Fatalf("replayed frame rows = %#v, want one row per file", rows)
	}
	if rows[0].ID != "art-2" || rows[0].Size != 871486 {
		t.Fatalf("replayed rows = %#v, want the later version of plans/README.md first", rows)
	}
	if rows[1].ID != "art-3" {
		t.Fatalf("replayed rows = %#v, want the other file after it", rows)
	}
}

// fileToolDiffMessage is a main-agent file tool's completed card, its facts
// carrying the turn diff the deliverables' counts read.
func fileToolDiffMessage(stepID, path string, added, deleted int) NewMessageMsg {
	evt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: stepID, ToolName: "write_file",
		Input: map[string]any{"file_path": path},
		Output: map[string]any{"turn_diff": map[string]any{
			"path": path, "added": added, "deleted": deleted, "unified_diff": "+line",
		}},
	}
	body, _ := cardBodyForTest(evt)
	return NewMessageMsg{Msg: Message{
		Kind: MsgKindTool, StepID: stepID, ToolName: "write_file",
		Content:   body,
		Facts:     tool.CardFactsJSON(evt),
		ToolMeta:  tool.BuildToolMeta(evt),
		Timestamp: time.Unix(1700000000, 0),
	}}
}

// shellToolDiffMessage is a main-agent shell call's completed card whose facts
// carry the changed-file blocks.
func shellToolDiffMessage(stepID string, files ...[3]any) NewMessageMsg {
	entries := make([]any, 0, len(files))
	for _, f := range files {
		path := fmt.Sprintf("%v", f[0])
		entries = append(entries, map[string]any{
			"path": path, "display_path": path, "status": "updated",
			"added": f[1], "deleted": f[2],
		})
	}
	evt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: stepID, ToolName: "shell",
		Input: map[string]any{"command": "go test"},
		Output: map[string]any{
			"exit_code":       0,
			"shell_edit_diff": map[string]any{"files": entries},
		},
	}
	body, _ := cardBodyForTest(evt)
	return NewMessageMsg{Msg: Message{
		Kind: MsgKindTool, StepID: stepID, ToolName: "shell",
		Content:   body,
		Facts:     tool.CardFactsJSON(evt),
		ToolMeta:  tool.BuildToolMeta(evt),
		Timestamp: time.Unix(1700000000, 0),
	}}
}

// TestTurnDiffRowsCollectFromMainAgentToolBodies pins the collection: the
// counts a deliverable row shows come from the turn's own tool bodies — one
// file tool's diff section and a shell call's changed-file blocks — with a
// republished step (started/completed, live/canonical) overwriting its own
// counts instead of doubling them, and two different steps touching the same
// path adding up, the way one turn's net change reads.
func TestTurnDiffRowsCollectFromMainAgentToolBodies(t *testing.T) {
	r := &Reducer{}
	r.Reduce(fileToolDiffMessage("call_w", "docs/result.md", 2, 0))
	r.Reduce(shellToolDiffMessage("call_s", [3]any{"docs/result.md", 3, 1}, [3]any{"other.txt", 9, 9}))
	// The same step republished with new counts replaces its own row.
	r.Reduce(fileToolDiffMessage("call_w", "docs/result.md", 4, 2))
	ev := r.Reduce(RunEndedMsg{RunID: "run-1", ClosesTurn: true, EndedNormally: true})
	var group *Frame
	for i := range ev.Frames {
		if ev.Frames[i].Kind == FrameDeliverables {
			group = &ev.Frames[i]
		}
	}
	// No deliverables were presented: the counts are still collected and
	// cleared at the close even when no group is drawn.
	if group != nil {
		t.Fatalf("a turn with no deliverables drew %#v", group)
	}
	// Ask again with a presented row so the group carries them.
	r2 := &Reducer{}
	r2.Reduce(fileToolDiffMessage("call_w", "docs/result.md", 4, 2))
	r2.Reduce(shellToolDiffMessage("call_s", [3]any{"docs/result.md", 3, 1}, [3]any{"other.txt", 9, 9}))
	r2.Reduce(deliverableToolMessage([]tool.Deliverable{{Title: "result", Name: "result.md", Kind: "markdown", RelPath: "docs/result.md"}}, "completed", ""))
	ev = r2.Reduce(RunEndedMsg{RunID: "run-1", ClosesTurn: true, EndedNormally: true})
	if len(ev.Frames) != 1 || ev.Frames[0].Kind != FrameDeliverables {
		t.Fatalf("frames = %#v, want the deliverables group", ev.Frames)
	}
	diffs := ev.Frames[0].TurnDiffs
	var resultAdded, resultDeleted, otherAdded, otherDeleted int
	seenResult, seenOther := false, false
	for _, d := range diffs {
		switch filepath.ToSlash(filepath.Clean(d.Path)) {
		case "docs/result.md":
			seenResult = true
			resultAdded += d.Added
			resultDeleted += d.Deleted
		case "other.txt":
			seenOther = true
			otherAdded += d.Added
			otherDeleted += d.Deleted
		}
	}
	// call_w overwrote to (+4/-2), call_s added (+3/-1): the turn's net for
	// the delivered path is +7/-3; the undelivered path is collected too.
	if !seenResult || resultAdded != 7 || resultDeleted != 3 {
		t.Fatalf("result.md counts = +%d/-%d (seen %v), want +7/-3", resultAdded, resultDeleted, seenResult)
	}
	if !seenOther || otherAdded != 9 || otherDeleted != 9 {
		t.Fatalf("other.txt counts = +%d/-%d (seen %v), want +9/-9", otherAdded, otherDeleted, seenOther)
	}
	// The close took them: a second close draws nothing.
	if ev := r2.Reduce(RunEndedMsg{RunID: "run-2", ClosesTurn: true, EndedNormally: true}); len(ev.Frames) != 0 {
		t.Fatalf("counts survived the close: %#v", ev.Frames)
	}
}

// TestTurnDiffRowsNeedSettledBodies pins the boundary: output deltas (a
// running call's fragments) and subagent calls contribute no counts — the
// subagent's files are not this conversation's deliverables.
func TestTurnDiffRowsNeedSettledBodies(t *testing.T) {
	r := &Reducer{}
	delta := fileToolDiffMessage("call_d", "docs/a.md", 5, 5)
	delta.Msg.ToolOutputDelta = true
	r.Reduce(delta)
	sub := fileToolDiffMessage("call_sub", "docs/b.md", 6, 6)
	sub.Msg.AgentID = "agent-1"
	r.Reduce(sub)
	r.Reduce(deliverableToolMessage([]tool.Deliverable{{Name: "a.md", Kind: "markdown", RelPath: "docs/a.md"}}, "completed", ""))
	ev := r.Reduce(RunEndedMsg{RunID: "run-1", ClosesTurn: true, EndedNormally: true})
	if len(ev.Frames) != 1 || len(ev.Frames[0].TurnDiffs) != 0 {
		t.Fatalf("turn diffs = %#v, want none from deltas or subagent calls", ev.Frames[0].TurnDiffs)
	}
}

// TestWithdrawnTurnDropsItsTurnDiffs pins that a withdrawn turn is a turn that
// never happened: its counts do not leak into the next turn's group.
func TestWithdrawnTurnDropsItsTurnDiffs(t *testing.T) {
	live := &foregroundTurn{}
	withdrawn := &foregroundTurn{}
	withdrawn.withdraw()
	r := &Reducer{}
	r.Reduce(RunStartedMsg{RunID: "run-1", turn: live})
	r.Reduce(fileToolDiffMessage("call_w", "docs/result.md", 2, 0))
	if ev := r.Reduce(RunEndedMsg{RunID: "run-1", turn: withdrawn, ClosesTurn: true, EndedNormally: true}); len(ev.Frames) != 0 {
		t.Fatalf("a withdrawn turn drew %#v", ev.Frames)
	}
	r.Reduce(deliverableToolMessage([]tool.Deliverable{{Name: "result.md", Kind: "markdown", RelPath: "docs/result.md"}}, "completed", ""))
	ev := r.Reduce(RunEndedMsg{RunID: "run-2", turn: &foregroundTurn{}, ClosesTurn: true, EndedNormally: true})
	if len(ev.Frames) != 1 || len(ev.Frames[0].TurnDiffs) != 0 {
		t.Fatalf("the next turn inherited counts: %#v", ev.Frames[0].TurnDiffs)
	}
}

// replayedDeliverableTurnsWithEvents builds a stored transcript of one turn
// whose tool rows carry the given step events as facts, so replayed diff
// collection can be pinned against the same facts the live path wrote.
func replayedDeliverableTurnsWithEvents(t *testing.T, worked bool, rows []tool.Deliverable, events map[string]tool.StepEvent) []state.Message {
	t.Helper()
	turns := replayedDeliverableTurns(worked, rows)
	out := make([]state.Message, 0, len(turns)+len(events))
	out = append(out, turns[0])
	row := 2
	for stepID, evt := range events {
		evt.StepID = stepID
		call := factsToolRow(int64(row), stepID, evt, "")
		call.RunID = "run-1"
		call.CreatedAt = 1700000101
		if worked {
			call.RunStartedAtMs = 1700000000000
			call.RunFinishedAtMs = 1700000120000
			call.RunWorkedMs = 12000
		}
		out = append(out, call)
		row++
	}
	out = append(out, turns[len(turns)-1])
	return out
}

// replayedTurnDiffEvents is one file write and one shell edit as facts.
func replayedTurnDiffEvents(includeShell bool) map[string]tool.StepEvent {
	events := map[string]tool.StepEvent{
		"call_w": {
			Kind: tool.StepKindToolCompleted, ToolName: "write_file",
			Input: map[string]any{"file_path": "docs/result.md"},
			Output: map[string]any{"turn_diff": map[string]any{
				"path": "docs/result.md", "added": 2, "deleted": 0, "unified_diff": "+line",
			}},
		},
	}
	if includeShell {
		events["call_s"] = tool.StepEvent{
			Kind: tool.StepKindToolCompleted, ToolName: "shell",
			Input: map[string]any{"command": "go test"},
			Output: map[string]any{
				"exit_code": 0,
				"shell_edit_diff": map[string]any{"files": []any{map[string]any{
					"path": "docs/result.md", "display_path": "docs/result.md",
					"status": "updated", "added": 3, "deleted": 1,
				}}},
			},
		}
	}
	return events
}

// TestReplayAttachesTurnDiffsToTheGroup pins the replay seam: the counts are
// read back from the same stored facts, attached to the group at the turn's
// last worked line, kept across an approval resume's two runs, and not leaked
// into the next turn.
func TestReplayAttachesTurnDiffsToTheGroup(t *testing.T) {
	events := replayedTurnDiffEvents(true)
	turns := replayedDeliverableTurnsWithEvents(t, true, []tool.Deliverable{{Name: "result.md", Kind: "markdown", RelPath: "docs/result.md"}}, events)
	frames := replayDeliverableBlocks(t, turns)
	var group *Frame
	for i := range frames {
		if frames[i].Kind == FrameDeliverables {
			if group != nil {
				t.Fatalf("replay drew %d groups", 2)
			}
			group = &frames[i]
		}
	}
	if group == nil {
		t.Fatalf("replay lost the group (frames %#v)", frames)
	}
	var added, deleted int
	for _, d := range group.TurnDiffs {
		if filepath.ToSlash(filepath.Clean(d.Path)) == "docs/result.md" {
			added += d.Added
			deleted += d.Deleted
		}
	}
	if added != 5 || deleted != 1 {
		t.Fatalf("replayed counts = +%d/-%d, want +5/-1 from both facts", added, deleted)
	}
}

// TestReplayAttachesTurnDiffsWithoutARunEnd pins the crashed-turn case: a turn
// that recorded no run-end line still ends where the next person's message
// begins, and the counts it earned are not lost.
func TestReplayAttachesTurnDiffsWithoutARunEnd(t *testing.T) {
	events := replayedTurnDiffEvents(false)
	turns := replayedDeliverableTurnsWithEvents(t, false, []tool.Deliverable{{Name: "result.md", Kind: "markdown", RelPath: "docs/result.md"}}, events)
	frames := replayDeliverableBlocks(t, turns)
	var group *Frame
	for i := range frames {
		if frames[i].Kind == FrameDeliverables {
			group = &frames[i]
		}
	}
	if group == nil {
		t.Fatalf("a turn with no run-end lost its group (frames %#v)", frames)
	}
	if len(group.TurnDiffs) != 1 || group.TurnDiffs[0].Added != 2 {
		t.Fatalf("replayed diffs = %#v, want the stored facts' +2", group.TurnDiffs)
	}
}

// TestReplayKeepsTheNextTurnsTurnDiffsSeparate pins the turn boundary on
// replay: the next person's message closes the turn, and its counts do not
// leak into that next turn's group.
func TestReplayKeepsTheNextTurnsTurnDiffsSeparate(t *testing.T) {
	events := replayedTurnDiffEvents(false)
	turns := replayedDeliverableTurnsWithEvents(t, true, []tool.Deliverable{{Name: "result.md", Kind: "markdown", RelPath: "docs/result.md"}}, events)
	next := append([]state.Message{}, turns...)
	next = append(next,
		state.Message{RowID: 9, RunID: "run-2", Role: "user", Content: "next turn", CreatedAt: 1700000300},
		state.Message{RowID: 10, RunID: "run-2", Role: "assistant", Content: "answer", CreatedAt: 1700000400},
	)
	frames := replayDeliverableBlocks(t, next)
	groups := 0
	for i := range frames {
		if frames[i].Kind == FrameDeliverables {
			groups++
			if len(frames[i].TurnDiffs) != 1 {
				t.Fatalf("group diffs = %#v", frames[i].TurnDiffs)
			}
		}
	}
	if groups != 1 {
		t.Fatalf("replay drew %d groups, want 1", groups)
	}
}

// TestReplayToolStepMetaKeepsDeliverables pins the replay seam: the meta a
// stored row is rebuilt into must keep the delivered rows, or a card that had
// them live comes back empty after /resume.
func TestReplayToolStepMetaKeepsDeliverables(t *testing.T) {
	meta := tool.ToolMeta{ToolName: "present_files", Status: "completed", Deliverables: deliverableRows()}
	got := replayToolStepMeta("present_files", `{"files":[{"path":"ddl.sql"}]}`, meta, tool.StepKindToolCompleted)
	if len(got.Deliverables) != len(meta.Deliverables) {
		t.Fatalf("deliverables = %#v, want %#v", got.Deliverables, meta.Deliverables)
	}
	if got.Deliverables[1].RelPath != "db/ddl.sql" || got.Deliverables[1].Size != 288994 {
		t.Fatalf("replayed row = %+v", got.Deliverables[1])
	}
}

// The roster row says what its execution is doing. A pause is what the reader
// most needs to see — that agent is waiting for them — and the message that
// resumes it takes the row back to working; without both the row read "running"
// whether the subagent was busy or parked on the user.
func TestSubagentPauseUpdatesRosterStatus(t *testing.T) {
	const agentID = "agent-roster-pause"
	tracker := NewTracker()
	var red Reducer
	red.WithTracker(tracker)
	red.Reduce(SubagentSpawnedMsg{AgentID: agentID, AgentType: "general-purpose", TaskID: agentID, Task: "probe", Timestamp: time.Now()})

	status := func() string {
		for _, row := range red.AgentRosterSnapshot().Rows {
			if row.ID == agentID {
				return row.Status
			}
		}
		return "<no row>"
	}
	if got := status(); got != "running" {
		t.Fatalf("a freshly spawned subagent's row says %q", got)
	}

	red.Reduce(SubagentPausedMsg{AgentID: agentID})
	if got := status(); got != "paused" {
		t.Fatalf("the paused subagent's row says %q, want \"paused\"", got)
	}

	red.Reduce(SubagentInputDeliveredMsg{AgentID: agentID, Text: "go on"})
	if got := status(); got != "running" {
		t.Fatalf("the resumed subagent's row says %q, want \"running\"", got)
	}
}

// A peer message handed to a running subagent draws in that subagent's own
// view the card the conversation draws for the same letter — the sender named,
// the words inside the envelope, Markdown as it was written — instead of the
// person's own user row. Both envelope shapes are covered, the one a socket
// delivers and the in-process one; a message the person typed keeps their own
// card, and so does a replayed event from before the payload named an origin.
func TestSubagentPeerDeliveryDrawsTheSenderCard(t *testing.T) {
	crossSession := peer.Build(peer.Envelope{From: "uds:/tmp/a.sock", FromName: "builder", Body: "please review a.go\nsecond line"})
	inProcess := `<agent-message from="parent">
line one
line two
</agent-message>`
	cases := []struct {
		name      string
		origin    string
		text      string
		wantKind  FrameKind
		wantTitle string
		wantBody  string
	}{
		{
			name:      "another session's letter",
			origin:    state.MessageOriginPeer,
			text:      crossSession,
			wantKind:  FrameSystem,
			wantTitle: "Received a message from builder",
			wantBody:  "please review a.go\nsecond line",
		},
		{
			name:      "the dispatcher's message",
			origin:    state.MessageOriginPeer,
			text:      inProcess,
			wantKind:  FrameSystem,
			wantTitle: "Received a message from parent",
			wantBody:  "line one\nline two",
		},
		{
			name:      "the person's own message",
			text:      "go on",
			wantKind:  FrameUser,
			wantTitle: "you",
			wantBody:  "go on",
		},
		{
			name:      "an event from before the payload named an origin",
			text:      crossSession,
			wantKind:  FrameUser,
			wantTitle: "you",
			wantBody:  crossSession,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var r Reducer
			frames := r.Reduce(SubagentInputDeliveredMsg{
				AgentID: "task-peer", RunID: "run-peer", Origin: tc.origin, Text: tc.text,
			}).Frames
			if len(frames) == 0 {
				t.Fatal("no frame drawn for the delivered message")
			}
			card := frames[0]
			if card.Kind != tc.wantKind || card.Title != tc.wantTitle {
				t.Fatalf("card = %s %q, want %s %q", card.Kind, card.Title, tc.wantKind, tc.wantTitle)
			}
			if card.Content != tc.wantBody {
				t.Fatalf("card content = %q, want %q", card.Content, tc.wantBody)
			}
			if card.AgentID != "task-peer" || card.RunID != "run-peer" || !card.Final {
				t.Fatalf("card = %#v, want it retained in task-peer's view as a final frame", card)
			}
			if tc.wantKind != FrameSystem {
				return
			}
			if card.Marker != "↘" || !card.MarkdownBody {
				t.Fatalf("card mark = %q markdown = %v, want the peer card's own mark and Markdown", card.Marker, card.MarkdownBody)
			}
			if strings.Contains(card.Content, "<cross-session-message") || strings.Contains(card.Content, "<agent-message") {
				t.Fatalf("card content = %q, want the envelope gone and only its words left", card.Content)
			}
		})
	}
}

// rowTextEnd is the printed width of a painted row's text: its cells up to
// and including the last non-blank one.
func rowTextEnd(line string) int {
	return displayLineWidth(strings.TrimRight(stripANSI(line), " "))
}

// clickCell drives one fresh single click — the multi-click clock reset, then
// clickAt's press/release pair — so two calls in a row never read as a
// double-click (clickRow does the same for column 0).
func clickCell(r *Renderer, col, row int) {
	r.lastClickTime = time.Time{}
	clickAt(r, col, row)
}

// textTargetScreen paints frame into a renderer with a real terminal size and
// returns it with the opener stub's record. The rows a click resolves against
// are the painted ones: a hand-made vpLastRender is re-laid-out by the first
// paint at the live width, so a text end measured on it is wrong for the
// click (a wrapped continuation row ends two columns earlier there).
func textTargetScreen(t *testing.T, cwd string, frame Frame) (*Renderer, *[]string) {
	t.Helper()
	opened := stubImageOpener(t)
	r, _ := newPlanDrawerScreenWithOut(t, 80, 20)
	r.WithWorkingDir(cwd)
	r.RenderFrame(frame)
	return r, opened
}

// paintedRowOf returns the 0-based screen row whose painted text carries needle.
func paintedRowOf(t *testing.T, r *Renderer, needle string) int {
	t.Helper()
	for i, painted := range r.vpPainted {
		if strings.Contains(stripANSI(painted), needle) {
			return i
		}
	}
	t.Fatalf("no painted row carries %q", needle)
	return -1
}

// TestDeliverableRowsAreTargetsOnlyOnTheirText is the owner's report of
// 2026-11-26: every row of the group was a click target across the whole
// terminal row, so a click meant for the transcript beside a short path
// opened a file. A file row, its wrapped continuation and the fold hint now
// act only from the cells their text is painted on — the diff counts
// included — and the hover highlights exactly those cells.
func TestDeliverableRowsAreTargetsOnlyOnTheirText(t *testing.T) {
	cwd := t.TempDir()
	countsFrame := Frame{Kind: FrameDeliverables, Final: true,
		Deliverables: []tool.Deliverable{{ID: "a", Name: "a.go", Kind: "text", RelPath: "pkg/a.go"}},
		TurnDiffs:    []event.TurnDiffFile{{Path: filepath.Join(cwd, "pkg", "a.go"), Added: 3}},
	}

	t.Run("a file row: the last text cell opens, the first blank cell and the far right do not", func(t *testing.T) {
		r, opened := textTargetScreen(t, cwd, countsFrame)
		row := paintedRowOf(t, r, "pkg/a.go")
		plain := stripANSI(r.vpPainted[row])
		// Both counts are always painted (render.go:6315-6319), so the row's
		// last text cells are the pair.
		if !strings.HasSuffix(plain, "+3 -0") {
			t.Fatalf("the fixture must paint the counts as part of the text, got %q", plain)
		}
		end := rowTextEnd(r.vpPainted[row])
		want := filepath.Join(cwd, "pkg", "a.go")
		clickCell(r, end-1, row)
		if len(*opened) != 1 || (*opened)[0] != want {
			t.Fatalf("the last text cell opened %v, want [%s]", *opened, want)
		}
		clickCell(r, end, row)
		clickCell(r, 79, row)
		if len(*opened) != 1 {
			t.Fatalf("a click right of the text opened %v", *opened)
		}
		if changed := r.ViewportClickToggle(79, row); changed || len(*opened) != 1 {
			t.Fatalf("the single-click event path opened %v (changed=%v) right of the text", *opened, changed)
		}
	})

	t.Run("a wrapped continuation is a target on its own text", func(t *testing.T) {
		r, opened := textTargetScreen(t, cwd, Frame{Kind: FrameDeliverables, Deliverables: manyDeliverables(2), Final: true})
		first := paintedRowOf(t, r, "out/f00-")
		row := first + 1
		if row >= len(r.vpPainted) || startsDeliverableRow(stripANSI(r.vpPainted[row])) {
			t.Fatalf("the wrapping fixture painted no continuation row for f00:\n%s", stripANSI(strings.Join(r.vpPainted, "\n")))
		}
		end := rowTextEnd(r.vpPainted[row])
		if end >= 80 {
			t.Fatalf("the fixture wants a continuation that ends short of the row, got end=%d", end)
		}
		clickCell(r, end, row)
		if len(*opened) != 0 {
			t.Fatalf("a click right of the continuation's text opened %v", *opened)
		}
		clickCell(r, end-1, row)
		want := filepath.Join(cwd, "out", "f00-很长的文件名很长的文件名很长的文件名很长的文件名很长的文件名很长的文件名.txt")
		if len(*opened) != 1 || (*opened)[0] != want {
			t.Fatalf("opened = %v, want [%s]", *opened, want)
		}
	})

	t.Run("the fold hint toggles from its text and from nowhere else", func(t *testing.T) {
		r, opened := textTargetScreen(t, cwd, Frame{Kind: FrameDeliverables, Deliverables: manyDeliverables(5), Final: true})
		hint := paintedRowOf(t, r, "more deliverable")
		end := rowTextEnd(r.vpPainted[hint])
		shown := func() string { return stripANSI(strings.Join(r.vpPainted, "\n")) }
		clickCell(r, end, hint)
		if changed := r.ViewportClickToggle(79, hint); changed {
			t.Fatal("the single-click event path toggled the fold right of the hint's text")
		}
		if strings.Contains(shown(), "click to hide") {
			t.Fatal("a click right of the hint's text folded the group")
		}
		clickCell(r, end-1, hint)
		if !strings.Contains(shown(), "click to hide") {
			t.Fatal("the last cell of the hint's text did not expand the group")
		}
		if len(*opened) != 0 {
			t.Fatalf("the hint row opened %v", *opened)
		}
	})

	t.Run("hover highlights the text alone, and only while the pointer is on it", func(t *testing.T) {
		cases := []struct {
			name   string
			frame  Frame
			needle string
		}{
			// The owner's screenshot: the counts end the text, each closed by
			// a reset the highlight must survive.
			{"a file row with diff counts", countsFrame, "pkg/a.go"},
			{"the fold hint", Frame{Kind: FrameDeliverables, Deliverables: manyDeliverables(5), Final: true}, "more deliverable"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				r, _ := textTargetScreen(t, cwd, tc.frame)
				row := paintedRowOf(t, r, tc.needle)
				before := r.vpPainted[row]
				end := rowTextEnd(before)
				hoverSeq := "\x1b[48;5;" + hoverBackgroundColor + "m"
				move := func(col, row int) {
					// The report names the screen on the terminal when it was
					// read: the last paint's own timestamp, which the clock
					// cannot read behind.
					r.HandleMouse(inputEvent{kind: inputEventMouseMove, mouseCol: col, mouseRow: row, at: latestPaintTime(r)})
				}
				move(end-1, row)
				cells := rowCellBackgrounds(r.vpPainted[row])
				if len(cells) != end {
					t.Fatalf("the hover painted %d cells, want the row's %d text cells only: %q", len(cells), end, r.vpPainted[row])
				}
				for col, bg := range cells {
					if bg != hoverSeq {
						t.Fatalf("cell %d carries background %q, want the hover background: %q", col, bg, r.vpPainted[row])
					}
				}
				if stripANSI(r.vpPainted[row]) != stripANSI(before) {
					t.Fatalf("the hover changed the row's text:\n%s\n%s", before, r.vpPainted[row])
				}
				move(end, row)
				if r.vpHoverRow != -1 || r.vpPainted[row] != before {
					t.Fatalf("the highlight stayed once the pointer left the text (vpHoverRow=%d):\n%s", r.vpHoverRow, r.vpPainted[row])
				}
				move(70, row)
				if r.vpPainted[row] != before {
					t.Fatalf("hovering the blank cells right of the text painted a highlight:\n%s", r.vpPainted[row])
				}
				move(end-1, row)
				if r.vpPainted[row] == before {
					t.Fatal("moving back onto the text did not restore the highlight")
				}
			})
		}
	})
}

// A peer letter names its own mark, and the folded header keeps it — the same
// rule the full render applies (plan 397). A system card without one keeps the
// complete-state dot.
func TestPeerLetterKeepsArrowWhenFolded(t *testing.T) {
	if got := statusMarker(Frame{Kind: FrameSystem, Marker: "↘", Final: true}, 0); got != "↘" {
		t.Fatalf("folded peer letter marker = %q, want ↘", got)
	}
	if got := statusMarker(Frame{Kind: FrameSystem, Final: true}, 0); got != toolComplete {
		t.Fatalf("a system card with no mark = %q, want %q", got, toolComplete)
	}
}

// --- the footer's ⇄ N and the same-tree agents panel it opens (plan 463) ---
// repaintPeerPanelScreen draws the current frame again, so a test reads what the
// last change painted rather than the frame before it.
func repaintPeerPanelScreen(r *Renderer) {
	r.mu.Lock()
	r.paintViewportLocked()
	r.mu.Unlock()
}

// peerCountSpanCells reads the cells a footer span covers off the painted row,
// the way the user sees them: one entry per display column.
func peerCountSpanCells(row string, span screenSpan) string {
	var b strings.Builder
	for col := span.startCol; col < span.endCol; col++ {
		b.WriteString(drawnCellAt(row, col))
	}
	return b.String()
}

// The footer's ⇄ N is an entry: the hit zone is the token that was drawn —
// the ⇄, the space and the count — and nothing on either side of it.
func TestFooterPeerCountIsAnEntry(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	r.SetComposerFooter(ComposerFooter{Model: "opencode-go/deepseek-v4.1-flash"})
	r.SetComposerTokenStats("", ComposerTokenStats{Active: true, PercentLeft: 75, ContextWindow: 1_000_000})
	r.SetPeerCount(3)
	repaintPeerPanelScreen(r)

	span := r.vpPeerSpan
	if span.row < r.vpBodyHeight {
		t.Fatalf("the ⇄ entry is on row %d, inside the %d-row transcript", span.row, r.vpBodyHeight)
	}
	if got := drawnCellAt(r.vpPainted[span.row], span.startCol); got != "⇄" {
		t.Fatalf("the entry starts on %q, not the ⇄ of the drawn token: %q", got, r.vpPainted[span.row])
	}
	if got, want := peerCountSpanCells(r.vpPainted[span.row], span), "⇄ 3"; got != want {
		t.Fatalf("the entry covers %q, want %q: %q", got, want, r.vpPainted[span.row])
	}
	// The count is the whole entry; the token budget on the right is not part
	// of it.
	if got := drawnCellAt(r.vpPainted[span.row], span.endCol); got != " " {
		t.Fatalf("the entry runs into %q past the token: %q", got, r.vpPainted[span.row])
	}
}

// A token the terminal width cut is not on screen, so it is not an entry: the
// hit zone is only ever the whole token the user can see.
func TestFooterPeerCountTruncatedHasNoEntry(t *testing.T) {
	if _, end, ok := footerPeerToken("… ⇄ 1…"); ok {
		t.Fatalf("a token the line cut in half (%q) registered an entry ending at %d", "… ⇄ 1…", end)
	}
	r := newPlanDrawerScreen(t, 40, 24)
	r.SetComposerFooter(ComposerFooter{Model: "opencode-go/deepseek-v4.1-flash-extended-preview"})
	r.SetPeerCount(1)
	repaintPeerPanelScreen(r)
	if r.vpPeerSpan.row >= 0 {
		t.Fatalf("a token the 40-column footer cut off registered an entry at %+v", r.vpPeerSpan)
	}
	// The whole token registers where it fits.
	if start, end, ok := footerPeerToken("m ⇄ 12"); !ok || start != 2 || end != 6 {
		t.Fatalf("footerPeerToken(m ⇄ 12) = (%d,%d,%v), want (2,6,true)", start, end, ok)
	}
}

// Nobody else in the tree draws no segment, and a subagent's view has no
// segment of its own: neither has an entry.
func TestFooterPeerCountAbsentHasNoEntry(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	r.SetComposerFooter(ComposerFooter{Model: "opencode-go/deepseek-v4.1-flash"})
	r.SetPeerCount(0)
	repaintPeerPanelScreen(r)
	if r.vpPeerSpan.row >= 0 {
		t.Fatalf("nobody else in the tree registered an entry at %+v", r.vpPeerSpan)
	}

	r.SetPeerCount(3)
	repaintPeerPanelScreen(r)
	if r.vpPeerSpan.row < 0 {
		t.Fatal("the conversation view lost its entry when the count came back")
	}
	r.SetActiveView("agent-1")
	if r.vpPeerSpan.row >= 0 {
		t.Fatalf("the subagent view registered an entry at %+v", r.vpPeerSpan)
	}
}

// peerFooterScreen is a viewport renderer whose footer carries the ⇄ N entry:
// one other agent in the tree, the conversation's own model and token budget.
func peerFooterScreen(t *testing.T, width, height int) *Renderer {
	t.Helper()
	r := newPlanDrawerScreen(t, width, height)
	r.SetComposerFooter(ComposerFooter{Model: "opencode-go/deepseek-v4.1-flash"})
	r.SetComposerTokenStats("", ComposerTokenStats{Active: true, PercentLeft: 75, ContextWindow: 1_000_000})
	r.SetPeerCount(1)
	repaintPeerPanelScreen(r)
	if r.vpPeerSpan.row < 0 {
		t.Fatalf("the fixture painted no ⇄ entry; rows: %#v", r.vpPainted)
	}
	return r
}

// A press on the entry arms the entry rather than a text selection, and only a
// release that lands where the press did reports the click — the same gesture
// the jump control and the drawer's controls take.
func TestFooterPeerCountPressArmsAndReleaseReports(t *testing.T) {
	r := peerFooterScreen(t, 120, 40)
	span := r.vpPeerSpan
	col, row := span.startCol+1, span.row

	r.ViewportSelectStart(col, row)
	if r.selectStartRow >= 0 {
		t.Fatalf("pressing the ⇄ entry started a text selection at row %d", r.selectStartRow)
	}
	if !r.vpPress.onPeerCount {
		t.Fatal("pressing the ⇄ entry did not arm the entry")
	}
	click := r.HandleMouse(inputEvent{kind: inputEventMouseRelease, mouseCol: col, mouseRow: row})
	if !click.peerCount {
		t.Fatalf("releasing on the entry reported %+v, want the entry's click", click)
	}

	// A release past the token is not the entry's click.
	r.ViewportSelectStart(col, row)
	click = r.HandleMouse(inputEvent{kind: inputEventMouseRelease, mouseCol: span.endCol, mouseRow: row})
	if click.peerCount {
		t.Fatalf("a release past the token reported %+v, want no entry click", click)
	}

	// The footer's other cells still select text: the entry is the token.
	r.ViewportSelectStart(4, row)
	if r.selectStartRow < 0 {
		t.Fatal("pressing the footer beside the entry started no selection")
	}
	r.mu.Lock()
	r.selectClearLocked()
	r.mu.Unlock()
}

// A click reported as one event reaches the entry too: the reader the run loop
// uses never produces one, but a test and a future protocol may.
func TestFooterPeerCountSingleEventClick(t *testing.T) {
	r := peerFooterScreen(t, 120, 40)
	span := r.vpPeerSpan
	click := r.HandleMouse(inputEvent{kind: inputEventMouseClick, mouseCol: span.startCol + 1, mouseRow: span.row})
	if !click.peerCount {
		t.Fatalf("a click on the ⇄ entry reported %+v, want the entry's click", click)
	}
	click = r.HandleMouse(inputEvent{kind: inputEventMouseClick, mouseCol: 2, mouseRow: span.row})
	if click.peerCount {
		t.Fatalf("a click beside the entry reported %+v, want no entry click", click)
	}
}

// Hovering the entry highlights the token and nothing else on the row.
func TestFooterPeerCountHoverHighlightsTheToken(t *testing.T) {
	r := peerFooterScreen(t, 120, 40)
	span := r.vpPeerSpan
	before := r.vpPainted[span.row]
	drainCaretRequest()

	r.ViewportHover(span.startCol+1, span.row)
	if r.vpControlHover != hoverTargetPeerCount {
		t.Fatalf("hovering the ⇄ entry = target %d, want the entry (%d)", r.vpControlHover, hoverTargetPeerCount)
	}
	hoverSeq := "\x1b[48;5;" + hoverBackgroundColor + "m"
	token := "⇄ 1"
	confined := "\x1b[22m" + hoverSeq + token + "\x1b[49m\x1b[2m"
	hovered := r.vpPainted[span.row]
	if !strings.Contains(hovered, confined) {
		t.Fatalf("hovering the entry painted no background confined to it: %q", hovered)
	}
	if got := strings.Replace(hovered, confined, token, 1); got != before {
		t.Fatalf("the hover changed cells outside the entry:\n hovered %q\n before  %q", got, before)
	}

	// Off the entry the highlight goes away with it.
	r.ViewportHover(2, span.row)
	if r.vpControlHover == hoverTargetPeerCount {
		t.Fatal("moving off the entry kept it highlighted")
	}
	if got := r.vpPainted[span.row]; got != before {
		t.Fatalf("moving off the entry left it painted as %q, want %q", got, before)
	}
}

// Two clicks on the entry are two openings, never a double-click: the gesture
// ends the multi-click sequence the transcript's words use.
func TestFooterPeerCountGestureEndsTheMultiClickSequence(t *testing.T) {
	r := peerFooterScreen(t, 120, 40)
	span := r.vpPeerSpan
	for i := 0; i < 2; i++ {
		r.ViewportSelectStart(span.startCol+1, span.row)
		r.ViewportSelectEnd(span.startCol+1, span.row)
		if r.clickCount != 0 {
			t.Fatalf("press %d on the ⇄ entry left the click count at %d, want the sequence reset", i+1, r.clickCount)
		}
		if !r.lastClickTime.IsZero() || r.lastClickCol != -1 || r.lastClickRow != -1 {
			t.Fatalf("press %d on the ⇄ entry left the next press looking like a continuation: %v %d %d",
				i+1, r.lastClickTime, r.lastClickCol, r.lastClickRow)
		}
	}
	var zero time.Time
	if r.lastClickTime != zero {
		t.Fatalf("last click time = %v, want the zero time", r.lastClickTime)
	}
}

// A panel replaces the composer block, so its frame has no footer at all: the
// ⇄ N is neither clickable nor highlighted while it is open (owner 2026-12-08).
// The construction guarantees it; this pins it.
func TestFooterPeerCountHasNoHitZoneUnderAnOverlay(t *testing.T) {
	r := peerFooterScreen(t, 120, 40)
	span := r.vpPeerSpan
	r.SetOverlayPanel(slashPanel{body: []panelLine{{lead: panelIndent, text: "Listed agents"}}}, true, false)
	if r.vpPeerSpan.row >= 0 {
		t.Fatalf("the panel's frame registered the footer's entry at %+v", r.vpPeerSpan)
	}
	r.ViewportHover(span.startCol+1, span.row)
	if r.vpControlHover == hoverTargetPeerCount {
		t.Fatal("hovering the footer's cell under the panel highlighted the entry")
	}
	r.ViewportSelectStart(span.startCol+1, span.row)
	click := r.HandleMouse(inputEvent{kind: inputEventMouseRelease, mouseCol: span.startCol + 1, mouseRow: span.row})
	if click.peerCount {
		t.Fatalf("a click under the panel reported the entry: %+v", click)
	}
}

// peerPanelFixture is three agents of one tree: at work, waiting on an
// approval, and idle.
func peerPanelFixture() []tool.WorkTreePeer {
	return []tool.WorkTreePeer{
		{Name: "terminal-a1b2", Kind: "terminal", Status: "busy", Task: "修改 pkg/tui 的鼠标交互"},
		{Name: "vscode-c3d4", Kind: "vscode conversation", Status: "waiting", Task: "等待审批"},
		{Name: "terminal-e5f6", Kind: "terminal", Status: "idle", Task: "归档计划"},
	}
}

// peerPanelLines lays the peers panel out whole at a terminal width, the way
// the overlay does: contentWidth = termWidth - viewportRightPadding.
func peerPanelLines(peers []tool.WorkTreePeer, termWidth int) []string {
	lines, _ := panelTestLines(&uiPanel{kind: "peers", peers: peers}, termWidth-viewportRightPadding, "⠋")
	return lines
}

// The panel draws each same-tree agent as the peer_list card draws it: the
// identity line — the mark, the name, the state — then one labelled line per
// fact, and a blank line between the cards.
func TestPeerTreePanelListsEachAgentAsACard(t *testing.T) {
	lines := peerPanelLines(peerPanelFixture(), 112)
	plain := stripANSIAll(lines)
	if got := len(plain); got != 18 {
		t.Fatalf("the panel laid out %d rows, want the head, three cards and the hint: %#v", got, plain)
	}
	if got := stripANSI(lines[0]); !strings.Contains(got, peerListHeaderWord) {
		t.Fatalf("the panel's head is %q, want the card's own header word %q", got, peerListHeaderWord)
	}
	peers := peerPanelFixture()
	states := []string{"busy", "waiting", "idle"}
	marks := []string{"●", "●", "○"}
	row := 2
	for i, peer := range peers {
		head := plain[row]
		if got := strings.TrimPrefix(head, panelIndent); !strings.HasPrefix(got, marks[i]+" ") {
			t.Fatalf("card %d starts %q, want the %s mark of a %s agent", i, head, marks[i], states[i])
		}
		if !strings.Contains(head, peer.Name) || !strings.Contains(head, states[i]) {
			t.Fatalf("card %d head = %q, want its name and its state", i, head)
		}
		// One line per fact, each labelled, hanging under the name.
		for j, label := range []string{"task", "session", "place"} {
			fact := plain[row+1+j]
			want := strings.Repeat(" ", peerListFactIndent) + label
			if got := strings.TrimPrefix(fact, panelIndent); !strings.HasPrefix(got, want) {
				t.Fatalf("card %d line %d = %q, want it to open with %q", i, j, fact, want)
			}
		}
		if !strings.Contains(plain[row+1], peer.Task) {
			t.Fatalf("card %d does not carry its task: %q", i, plain[row+1])
		}
		if !strings.Contains(plain[row+3], "same tree") {
			t.Fatalf("card %d does not carry where it works: %q", i, plain[row+3])
		}
		row += 4
		if i < len(peers)-1 {
			if plain[row] != "" {
				t.Fatalf("card %d is not followed by a blank line: %q", i, plain[row])
			}
			row++
		}
	}
	hint := plain[len(plain)-1]
	if !strings.Contains(hint, "esc to close") || !strings.Contains(hint, "pgup/pgdn to scroll") {
		t.Fatalf("the panel's hint is %q, want the slash panels' lowercase key hint", hint)
	}
	if hint != strings.ToLower(hint) {
		t.Fatalf("the hint is not lowercase: %q", hint)
	}
}

// The state word sits in one column across the cards, one gap after the
// longest name: a roster is scanned down that column, and a card folded or
// squeezed to one space would move it.
func TestPeerTreePanelStateColumnLinesUp(t *testing.T) {
	peers := peerPanelFixture()
	lines := peerPanelLines(peers, 112)
	longest := 0
	for _, peer := range peers {
		longest = maxInt(longest, runewidth.StringWidth(peer.Name))
	}
	want := displayLineWidth(panelIndent) + peerListFactIndent + longest + peerListStateGap
	for i, state := range []string{"busy", "waiting", "idle"} {
		row := stripANSI(lines[2+i*5])
		idx := strings.Index(row, state)
		if idx < 0 {
			t.Fatalf("card %d does not carry the state word %q: %q", i, state, row)
		}
		if got := runewidth.StringWidth(row[:idx]); got != want {
			t.Fatalf("card %d puts %q at column %d, want %d (the longest name's column plus the gap): %q",
				i, state, got, want, row)
		}
	}
}

// A long task is cut, never wrapped and never pushed past the overlay's
// width: a card is as tall as its facts, and no line of it grows past the
// width.
func TestPeerTreePanelRowsNeverWrap(t *testing.T) {
	peers := []tool.WorkTreePeer{{
		Name:   "terminal-a1b2",
		Kind:   "terminal",
		Status: "busy",
		Task:   strings.Repeat("很长的任务描述 ", 12),
	}}
	for _, termWidth := range []int{60, 30} {
		for _, row := range stripANSIAll(peerPanelLines(peers, termWidth)) {
			if got, limit := displayLineWidth(row), termWidth-viewportRightPadding; got > limit {
				t.Fatalf("at %d columns a row is %d cells wide, want at most %d: %q", termWidth, got, limit, row)
			}
		}
	}
	// Wide enough for the name, the cut is the task's own, marked with an
	// ellipsis exactly as the card cuts it.
	cut := false
	for _, row := range stripANSIAll(peerPanelLines(peers, 60)) {
		if strings.Contains(row, "很长的任务描述") && strings.Contains(row, "…") {
			cut = true
		}
	}
	if !cut {
		t.Fatalf("a task too long for the card was not cut with an ellipsis: %#v", stripANSIAll(peerPanelLines(peers, 60)))
	}
}

// An agent's card names the files it wrote lately and how many are left, and
// the count is the click that opens the whole list (owner 2026-12-12).
func TestPeerTreePanelNamesTheFilesAndOffersTheRest(t *testing.T) {
	peers := []tool.WorkTreePeer{{
		Name:   "terminal-a1b2",
		Kind:   "terminal",
		Status: "busy",
		Task:   "改鼠标交互",
		RecentFiles: []string{
			"pkg/tui/render.go", "pkg/tui/reducer.go", "pkg/tui/overlays.go",
			"pkg/tui/run.go", "pkg/tui/setup.go",
		},
		MoreFiles: 3,
	}}
	plain := strings.Join(stripANSIAll(peerPanelLines(peers, 112)), "\n")
	if !strings.Contains(plain, "edited") {
		t.Fatalf("the card does not carry the files it wrote:\n%s", plain)
	}
	if !strings.Contains(plain, "pkg/tui/render.go, pkg/tui/reducer.go") {
		t.Fatalf("the card does not name the files it shows:\n%s", plain)
	}
	// Five files and three more the port left out, two of them shown: six
	// are left.
	if !strings.Contains(plain, "(+6 more)") {
		t.Fatalf("the card does not say how many files are left:\n%s", plain)
	}
}

// The count is a click: the panel hands the click the agent whose list it
// opens, on the columns the count is drawn in.
func TestPeerTreePanelOffersTheRestAsAClick(t *testing.T) {
	peers := []tool.WorkTreePeer{{
		Name:        "terminal-a1b2",
		Kind:        "terminal",
		Status:      "busy",
		RecentFiles: []string{"pkg/tui/render.go", "pkg/tui/reducer.go", "pkg/tui/overlays.go"},
		MoreFiles:   3,
	}}
	panel := buildUIPanel(&uiPanel{kind: "peers", peers: peers}, "⠋", 112)
	layout := panel.layout(110, 0, 0, false)
	if len(layout.hits) != 1 {
		t.Fatalf("the panel declares %d clickable regions, want the one count: %+v", len(layout.hits), layout.hits)
	}
	hit := layout.hits[0]
	if hit.action != "terminal-a1b2" {
		t.Fatalf("the click names %q, want the agent whose list it opens", hit.action)
	}
	row := stripANSIAll(layout.lines)[hit.line]
	if hit.col+hit.width > len(row) {
		t.Fatalf("the hit is at columns %d..%d of a row of %d cells: %q", hit.col, hit.col+hit.width, len(row), row)
	}
	if got := row[hit.col : hit.col+hit.width]; got != "(+4 more)" {
		t.Fatalf("the hit covers %q, want the count of what is left", got)
	}
}

// An opened list shows every file on a line of its own, and the label is the
// way back to the closed one.
func TestPeerTreePanelOpensTheFilesItOffered(t *testing.T) {
	peers := []tool.WorkTreePeer{{
		Name:   "terminal-a1b2",
		Kind:   "terminal",
		Status: "busy",
		RecentFiles: []string{
			"pkg/tui/render.go", "pkg/tui/reducer.go", "pkg/tui/overlays.go",
		},
		MoreFiles: 3,
	}}
	panel := buildUIPanel(&uiPanel{kind: "peers", peers: peers, expanded: map[string]bool{"terminal-a1b2": true}}, "⠋", 112)
	layout := panel.layout(110, 0, 0, false)
	plain := strings.Join(stripANSIAll(layout.lines), "\n")
	for _, file := range peers[0].RecentFiles {
		if !strings.Contains(plain, file) {
			t.Fatalf("the opened list does not name %q:\n%s", file, plain)
		}
	}
	if strings.Contains(plain, "more)") {
		t.Fatalf("the opened list still counts what is left:\n%s", plain)
	}
	if len(layout.hits) != 1 || layout.hits[0].action != "terminal-a1b2" {
		t.Fatalf("the opened list has %d clickable regions, want the one that closes it: %+v", len(layout.hits), layout.hits)
	}
	row := stripANSIAll(layout.lines)[layout.hits[0].line]
	if got := row[layout.hits[0].col : layout.hits[0].col+layout.hits[0].width]; got != "edited" {
		t.Fatalf("the click covers %q, want the label that closes the list", got)
	}
}

// A click on the panel's own clickable region is the panel's: the release
// reports what the region names, and nothing under it moves (owner
// 2026-12-12).
func TestOverlayHitClickReportsThePanelAction(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	panel := buildUIPanel(&uiPanel{kind: "peers", peers: []tool.WorkTreePeer{{
		Name:   "terminal-a1b2",
		Status: "busy",
		RecentFiles: []string{
			"pkg/tui/render.go", "pkg/tui/reducer.go", "pkg/tui/overlays.go",
		},
	}}}, "⠋", 120)
	r.SetOverlayPanel(panel, true, false)
	repaintPeerPanelScreen(r)
	layout := panel.layout(120, 0, 0, false)
	if len(layout.hits) != 1 {
		t.Fatalf("the panel declares %d clickable regions, want the one count: %+v", len(layout.hits), layout.hits)
	}
	hit := layout.hits[0]
	row := r.vpBodyHeight + 1 + hit.line
	col := hit.col + 1
	r.ViewportSelectStart(col, row)
	click := r.HandleMouse(inputEvent{kind: inputEventMouseRelease, mouseCol: col, mouseRow: row})
	if click.panelAction != "terminal-a1b2" {
		t.Fatalf("the release reported %+v, want the action the region names", click)
	}
	// The count is drawn where the hit says it is.
	if got := drawnCellAt(r.vpPainted[row], hit.col); got != "(" {
		t.Fatalf("the cell the hit names is %q, want the count's opening bracket; row=%q", got, r.vpPainted[row])
	}
	// A cell beside the region is the panel's text, not its region.
	r.ViewportSelectStart(hit.col-1, row)
	click = r.HandleMouse(inputEvent{kind: inputEventMouseRelease, mouseCol: hit.col - 1, mouseRow: row})
	if click.panelAction != "" {
		t.Fatalf("a click beside the region reported %+v, want no action", click)
	}
}

// Every agent's card carries how long since it last said anything, whatever
// its state: the roster shows the same thing for a busy agent as for an idle
// one (owner 2026-12-12).
func TestPeerTreePanelNamesEveryAgentsAge(t *testing.T) {
	peers := []tool.WorkTreePeer{
		{Name: "terminal-a1b2", Kind: "terminal", Status: "busy", Task: "改鼠标交互", ActiveAgo: "just now"},
		{Name: "vscode-c3d4", Kind: "vscode conversation", Status: "waiting", Task: "等待审批", ActiveAgo: "45m"},
	}
	plain := strings.Join(stripANSIAll(peerPanelLines(peers, 112)), "\n")
	for _, want := range []string{"busy just now", "waiting 45m"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("the panel does not say %q:\n%s", want, plain)
		}
	}
}

// The panel's head is the card's own header word, not a second name for the
// same list.
func TestPeerTreePanelTitleIsTheCardHeaderWord(t *testing.T) {
	if !slices.Contains(tool.HeaderActions(), peerListHeaderWord) {
		t.Fatalf("%q is not the peer_list card's header word: %v", peerListHeaderWord, tool.HeaderActions())
	}
}

// The panel shows the roster the last change delivered: a change updates the
// open panel in place, and the list emptying closes it rather than leaving an
// empty page for a count the footer no longer shows.
func TestPeerTreePanelFollowsTheRoster(t *testing.T) {
	renderer := NewRenderer(io.Discard, io.Discard)
	state := &streamState{panel: &uiPanel{kind: "peers", peers: peerPanelFixture()[:2]}}
	setUIPanelActive(true)
	t.Cleanup(func() { setUIPanelActive(false) })

	if !handlePeerTreeCountNotification(renderer, state, PeerTreeCountMsg{Peers: peerPanelFixture()}) {
		t.Fatal("a tree roster is handled here")
	}
	if got := len(state.panel.peers); got != 3 {
		t.Fatalf("the open panel shows %d rows, want the 3 the change delivered", got)
	}
	if got := len(state.peerTree); got != 3 {
		t.Fatalf("the state's roster is %d rows, want 3", got)
	}

	handlePeerTreeCountNotification(renderer, state, PeerTreeCountMsg{})
	if state.panel != nil {
		t.Fatalf("the panel outlived the roster: %+v", state.panel)
	}
	if uiPanelActive.Load() {
		t.Fatal("the panel's active flag outlived it")
	}
}

// The footer's ⇄ N is the panel's entry: a click on it opens the panel, and Esc
// closes it.
func TestFooterPeerCountClickOpensThePanel(t *testing.T) {
	r := peerFooterScreen(t, 120, 40)
	t.Cleanup(func() { setUIPanelActive(false) })
	span := r.vpPeerSpan
	state := &streamState{session: &fakeSession{}, sessionID: "s1"}
	state.peerTree = peerPanelFixture()

	state.handleMouse(r, inputEvent{kind: inputEventMousePress, mouseCol: span.startCol + 1, mouseRow: span.row})
	state.handleMouse(r, inputEvent{kind: inputEventMouseRelease, mouseCol: span.startCol + 1, mouseRow: span.row})
	if state.panel == nil || state.panel.kind != "peers" {
		t.Fatalf("clicking the ⇄ entry opened %+v, want the peers panel", state.panel)
	}
	if !uiPanelActive.Load() {
		t.Fatal("the peers panel is open but not marked active")
	}
	if got := len(state.panel.peers); got != 3 {
		t.Fatalf("the panel opened with %d rows, want the roster's 3", got)
	}

	if handleUIPanelKey(r, state, inputEvent{kind: inputEventHotkey, hotkey: hotkeyEscapeInterrupt}) {
		t.Fatal("Esc kept the peers panel open")
	}
	closeUIPanel(r, state)
	if state.panel != nil {
		t.Fatalf("the peers panel outlived Esc: %+v", state.panel)
	}
}

// While a modal owns the input the click must not open a panel behind it.
func TestFooterPeerCountClickOpensNothingWhileAModalOwnsTheInput(t *testing.T) {
	r := peerFooterScreen(t, 120, 40)
	t.Cleanup(func() { setUIPanelActive(false) })
	span := r.vpPeerSpan
	state := &streamState{session: &fakeSession{}, sessionID: "s1"}
	state.peerTree = peerPanelFixture()

	interactiveInputPauseDepth.Add(1)
	defer interactiveInputPauseDepth.Add(-1)
	state.handleMouse(r, inputEvent{kind: inputEventMousePress, mouseCol: span.startCol + 1, mouseRow: span.row})
	state.handleMouse(r, inputEvent{kind: inputEventMouseRelease, mouseCol: span.startCol + 1, mouseRow: span.row})
	if state.panel != nil {
		t.Fatalf("a click under a modal opened the peers panel: %+v", state.panel)
	}
	if uiPanelActive.Load() {
		t.Fatal("a click under a modal marked a panel active")
	}
}

// A command panel that was already open keeps the composer area: the footer's
// hit zone a click was read against is gone, and the click must neither close
// nor replace the panel that replaced it (owner 2026-12-08).
func TestFooterPeerCountClickIsSilentWhileAPanelIsOpen(t *testing.T) {
	r := peerFooterScreen(t, 120, 40)
	t.Cleanup(func() { setUIPanelActive(false) })
	state := &streamState{session: &fakeSession{}, sessionID: "s1"}
	state.peerTree = peerPanelFixture()
	cancelled := false
	state.panel = &uiPanel{kind: "mcp", cancelMCP: func() { cancelled = true }}
	span := r.vpPeerSpan

	state.handleMouse(r, inputEvent{kind: inputEventMousePress, mouseCol: span.startCol + 1, mouseRow: span.row})
	state.handleMouse(r, inputEvent{kind: inputEventMouseRelease, mouseCol: span.startCol + 1, mouseRow: span.row})
	if state.panel == nil || state.panel.kind != "mcp" {
		t.Fatalf("a click beside the open panel replaced it with %+v", state.panel)
	}
	if cancelled {
		t.Fatal("a click beside the open panel canceled its MCP subscription")
	}

	// With that panel closed the entry works again.
	closeUIPanel(r, state)
	span = r.vpPeerSpan
	if span.row < 0 {
		t.Fatal("the footer lost its entry when the panel closed")
	}
	state.handleMouse(r, inputEvent{kind: inputEventMousePress, mouseCol: span.startCol + 1, mouseRow: span.row})
	state.handleMouse(r, inputEvent{kind: inputEventMouseRelease, mouseCol: span.startCol + 1, mouseRow: span.row})
	if state.panel == nil || state.panel.kind != "peers" {
		t.Fatalf("after the panel closed the entry opened %+v, want the peers panel", state.panel)
	}
	closeUIPanel(r, state)
}

// The roster belongs to one conversation: leaving it must not leave its
// subagents behind, and the reducer must still take rows afterwards (plan
// 472).
func TestReducerResetSessionClearsTheRoster(t *testing.T) {
	var r Reducer
	_ = r.Reduce(SubagentSpawnedMsg{AgentID: "agent-1", AgentType: "review", TaskID: "task-1"})
	_ = r.Reduce(SubagentSpawnedMsg{AgentID: "agent-2", AgentType: "review", TaskID: "task-2"})
	if rows := r.AgentRosterSnapshot().Rows; len(rows) != 2 {
		t.Fatalf("expected two roster rows before the reset, got %#v", rows)
	}

	r.ResetSession()
	if rows := r.AgentRosterSnapshot().Rows; len(rows) != 0 {
		t.Fatalf("expected no roster rows after the reset, got %#v", rows)
	}

	// The reducer takes rows again afterwards: the reset leaves it ready for
	// the next conversation's subagents.
	_ = r.Reduce(SubagentSpawnedMsg{AgentID: "agent-3", AgentType: "review", TaskID: "task-3"})
	rows := r.AgentRosterSnapshot().Rows
	if len(rows) != 1 || rows[0].ID != "agent-3" {
		t.Fatalf("expected one fresh roster row after the reset, got %#v", rows)
	}
}

// The roster row names the run its subagent runs in. The session's own roster
// lists the same subagent by that run, so the two have to name it the same
// way — otherwise the roster lists one subagent twice (plan 472).
func TestReducerRosterRowCarriesTheExecutionRun(t *testing.T) {
	var r Reducer
	_ = r.Reduce(SubagentSpawnedMsg{
		AgentID:     "task-1",
		AgentType:   "explore",
		TaskID:      "task-1",
		ExecutionID: "exec-1",
	})
	rows := r.AgentRosterSnapshot().Rows
	if len(rows) != 1 {
		t.Fatalf("expected one roster row, got %#v", rows)
	}
	if rows[0].RunID != "exec-1" {
		t.Fatalf("the roster row must carry the execution's run, got %#v", rows[0])
	}
}

// TestReduceToolMessageCarriesFactsIntoItsFrame pins the reducer's half of the
// facts carriage (plan 521C): a tool message's facts document is parsed once
// onto the frame, a message written without one parses as no facts, and a
// malformed document never becomes a card that renders from nothing.
func TestReduceToolMessageCarriesFactsIntoItsFrame(t *testing.T) {
	r := &Reducer{}
	evt := tool.StepEvent{
		Kind: event.RunEventToolCompleted, StepID: "step-1", ToolName: "read_file",
		Input:  map[string]any{"file_path": "/tmp/reduce/a.go"},
		Output: map[string]any{"preview_text": "1|package main", "preview_kind": "file"},
	}
	msg := Message{
		Kind: MsgKindTool, StepID: "step-1", ToolName: "read_file",
		Content: "path: `/tmp/reduce/a.go`", Summary: "done",
		Facts:    tool.CardFactsJSON(evt),
		ToolMeta: tool.BuildToolMeta(evt),
	}
	frames := r.Reduce(NewMessageMsg{Msg: msg}).Frames
	require.NotEmpty(t, frames)
	frame := frames[len(frames)-1]
	require.Equal(t, FrameTool, frame.Kind)
	require.NotNil(t, frame.Facts, "a facts-carrying message parses its facts onto the frame")
	require.Equal(t, "read_file", frame.Facts.Tool)
	require.Equal(t, "completed", frame.Facts.Status)

	legacy := msg
	legacy.Facts = nil
	frames = r.Reduce(NewMessageMsg{Msg: legacy}).Frames
	frame = frames[len(frames)-1]
	require.Nil(t, frame.Facts, "a legacy message parses as no facts")

	broken := msg
	broken.Facts = json.RawMessage(`{"v":99,"tool":"read_file"}`)
	frames = r.Reduce(NewMessageMsg{Msg: broken}).Frames
	frame = frames[len(frames)-1]
	require.Nil(t, frame.Facts, "an unknown facts version parses as no facts")
}

// The ⚙ segment is the count alone, and nothing at zero (plan 654).
func TestProcessesFooterSegment(t *testing.T) {
	if got := processesFooterSegment(0); got != "" {
		t.Fatalf("processesFooterSegment(0) = %q, want empty", got)
	}
	if got := processesFooterSegment(-1); got != "" {
		t.Fatalf("processesFooterSegment(-1) = %q, want empty", got)
	}
	if got := processesFooterSegment(3); got != "⚙ 3" {
		t.Fatalf("processesFooterSegment(3) = %q, want ⚙ 3", got)
	}
}

// The ⚙ token's hit zone is the whole token on the final line: a token the
// width cut, a glyph without a count, and a line without the glyph are not
// entries (plan 654, mirroring footerPeerToken).
func TestFooterProcessesToken(t *testing.T) {
	cases := []struct {
		text       string
		start, end int
		ok         bool
	}{
		{"m ⚙ 12", 2, 6, true},
		{"model ⚙ 2  75%/1M", 6, 9, true},
		{"… ⚙ 1…", 0, 0, false},
		{"m ⇄ 3", 0, 0, false},
		{"⚙", 0, 0, false},
		{"⚙ x", 0, 0, false},
	}
	for _, tc := range cases {
		start, end, ok := footerProcessesToken(tc.text)
		if ok != tc.ok || (ok && (start != tc.start || end != tc.end)) {
			t.Fatalf("footerProcessesToken(%q) = (%d,%d,%v), want (%d,%d,%v)", tc.text, start, end, ok, tc.start, tc.end, tc.ok)
		}
	}
}

// The painted ⚙ N is an entry: the hit zone covers the glyph, the space and
// the count, and nothing on either side (plan 654).
func TestFooterProcessesIsAnEntry(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	r.SetComposerFooter(ComposerFooter{Model: "opencode-go/deepseek-v4.1-flash"})
	r.SetComposerTokenStats("", ComposerTokenStats{Active: true, PercentLeft: 75, ContextWindow: 1_000_000})
	r.SetProcessCount(3)
	repaintPeerPanelScreen(r)

	span := r.vpProcessesSpan
	if span.row < r.vpBodyHeight {
		t.Fatalf("the ⚙ entry is on row %d, inside the %d-row transcript", span.row, r.vpBodyHeight)
	}
	if got := drawnCellAt(r.vpPainted[span.row], span.startCol); got != "⚙" {
		t.Fatalf("the entry starts on %q, not the ⚙ of the drawn token: %q", got, r.vpPainted[span.row])
	}
	if got, want := peerCountSpanCells(r.vpPainted[span.row], span), "⚙ 3"; got != want {
		t.Fatalf("the entry covers %q, want %q: %q", got, want, r.vpPainted[span.row])
	}
	if got := drawnCellAt(r.vpPainted[span.row], span.endCol); got != " " {
		t.Fatalf("the entry runs into %q past the token: %q", got, r.vpPainted[span.row])
	}

	// Zero removes the entry entirely.
	r.SetProcessCount(0)
	repaintPeerPanelScreen(r)
	if r.vpProcessesSpan.row >= 0 {
		t.Fatalf("a zero count registered an entry at %+v", r.vpProcessesSpan)
	}
}

// A press on the ⚙ entry arms the entry rather than a selection; only a
// release where the press landed reports the click, and a single-event click
// reaches it too (plan 654, mirroring the ⇄ entry's gesture).
func TestFooterProcessesPressArmsAndReleaseReports(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	r.SetComposerFooter(ComposerFooter{Model: "opencode-go/deepseek-v4.1-flash"})
	r.SetProcessCount(1)
	repaintPeerPanelScreen(r)
	span := r.vpProcessesSpan
	if span.row < 0 {
		t.Fatal("the fixture painted no ⚙ entry")
	}
	col, row := span.startCol+1, span.row

	r.ViewportSelectStart(col, row)
	if r.selectStartRow >= 0 {
		t.Fatalf("pressing the ⚙ entry started a text selection at row %d", r.selectStartRow)
	}
	if !r.vpPress.onProcesses {
		t.Fatal("pressing the ⚙ entry did not arm the entry")
	}
	click := r.HandleMouse(inputEvent{kind: inputEventMouseRelease, mouseCol: col, mouseRow: row})
	if !click.processes {
		t.Fatalf("releasing on the entry reported %+v, want the entry's click", click)
	}

	// A release past the token is not the entry's click.
	r.ViewportSelectStart(col, row)
	click = r.HandleMouse(inputEvent{kind: inputEventMouseRelease, mouseCol: span.endCol, mouseRow: row})
	if click.processes {
		t.Fatalf("a release past the token reported %+v, want no entry click", click)
	}

	// A click reported as one event reaches the entry too.
	click = r.HandleMouse(inputEvent{kind: inputEventMouseClick, mouseCol: span.startCol + 1, mouseRow: span.row})
	if !click.processes {
		t.Fatalf("a single-event click on the entry reported %+v, want the entry's click", click)
	}
	click = r.HandleMouse(inputEvent{kind: inputEventMouseClick, mouseCol: 2, mouseRow: span.row})
	if click.processes {
		t.Fatalf("a single-event click beside the entry reported %+v, want no entry click", click)
	}
}
