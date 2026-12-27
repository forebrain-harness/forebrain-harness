package assembly

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

type checkpointTestLLM struct{ summary string }

func (f checkpointTestLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(f.summary)})
	return &llm.Result{Message: &msg}, nil
}

// retryingCompactTestLLM rejects any request above tokenBudget, the way a
// provider rejects an oversized prompt.
type retryingCompactTestLLM struct {
	calls       int
	tokenBudget int
	sawTokens   []int
}

func (f *retryingCompactTestLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	f.calls++
	size := llm.EstimateMessages(messages)
	f.sawTokens = append(f.sawTokens, size)
	if size > f.tokenBudget {
		return nil, errors.New("context window exceeded")
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("summary of trimmed history")})
	return &llm.Result{Message: &msg}, nil
}

type remoteFallbackTestLLM struct {
	compactErr     error
	executeSummary string
	executeErr     error
	compactCalls   int
	executeCalls   int
}

func (f *remoteFallbackTestLLM) Compact(context.Context, []llm.Message, []*llm.Tool) (*llm.CompactResult, error) {
	f.compactCalls++
	return nil, f.compactErr
}

func (f *remoteFallbackTestLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	f.executeCalls++
	if f.executeErr != nil {
		return nil, f.executeErr
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(f.executeSummary)})
	return &llm.Result{Message: &msg}, nil
}

func newCompactTestStoreWithDB(t *testing.T) (*state.SessionStore, *sql.DB) {
	t.Helper()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return state.NewSessionStore(db, "main"), db
}

func newCompactTestStore(t *testing.T) *state.SessionStore {
	t.Helper()
	sess, _ := newCompactTestStoreWithDB(t)
	return sess
}

// TestTryCompactOnMessagesReportsTheTriggeringOccupancy pins one basis for the
// mid-turn card: Before is the request occupancy the checkpoint fired on — the
// same number the compaction threshold and the live gauge read — and After is
// what the next request projects to. A local estimate taken at compaction time
// is a second measure of the same history and reads lower by everything the
// estimator cannot see (the tool schemas, the provider's framing, a reasoning
// block carried back), which is how a card came to claim 313.2k for a request
// that was really 458k.
func TestTryCompactOnMessagesReportsTheTriggeringOccupancy(t *testing.T) {
	ctx := context.Background()
	sink, svc := seedCompactSession(t, "s1")
	seedCompactHistory(t, svc.Sessions)
	history, err := svc.Sessions.ListTranscriptMessages(ctx, "s1", 100)
	if err != nil {
		t.Fatal(err)
	}
	const occupancy = 916_456
	// A learned overhead is the whole difference between a projection and a
	// bare estimate: state one for a model nothing else uses, and the card's
	// after must carry it.
	const overhead = 39_000
	svc.PrimaryModel = func(context.Context) (string, string) { return "cardbasis", "card-model" }
	llm.RecordSuccessFor("cardbasis", "card-model", llm.DefaultEstimator().Name(), overhead+1_000, 1_000)
	if _, ok, err := svc.TryCompactOnMessages(ctx, history, nil, "s1", false, nil, occupancy); err != nil || !ok {
		t.Fatalf("compact: ok=%v err=%v", ok, err)
	}
	events := sink.all()
	var started event.ContextCompactingPayload
	if events[0].Type != event.RunEventContextCompacting || json.Unmarshal(events[0].Payload, &started) != nil {
		t.Fatalf("first event = %s", events[0].Type)
	}
	if started.TokensBefore != occupancy {
		t.Fatalf("running card before = %d, want the triggering occupancy %d", started.TokensBefore, occupancy)
	}
	last := events[len(events)-1]
	var done event.ContextCompactedPayload
	if last.Type != event.RunEventContextCompacted || json.Unmarshal(last.Payload, &done) != nil {
		t.Fatalf("last event = %s", last.Type)
	}
	if done.TokensBefore != occupancy {
		t.Fatalf("compacted card before = %d, want %d (the number the gauge showed)", done.TokensBefore, occupancy)
	}
	if done.TokensAfter < overhead {
		t.Fatalf("compacted card after = %d, want the projection of the replacement (it must carry the %d learned overhead a bare estimate cannot see)", done.TokensAfter, overhead)
	}
	if done.TokensAfter >= occupancy {
		t.Fatalf("compacted card after = %d, want it below the %d it replaced", done.TokensAfter, occupancy)
	}
}

// seedCompactHistory grows a seeded session into a history large enough that a
// summary really is the smaller side, so "after" can be told apart from the
// history it replaced.
func seedCompactHistory(t *testing.T, sess *state.SessionStore) {
	t.Helper()
	ctx := context.Background()
	for i := 0; i < 20; i++ {
		_, _ = sess.Append(ctx, "s1", "user", strings.Repeat("requirement detail. ", 40))
		_, _ = sess.Append(ctx, "s1", "assistant", "answer")
	}
}

// TestManualCompactionCardReportsTheGauge pins the manual card's before to the
// occupancy the gauge showed: the two sit next to each other, so a second,
// local measure of the same history would state two different sizes for one
// conversation.
func TestManualCompactionCardReportsTheGauge(t *testing.T) {
	ctx := context.Background()
	sink := &recordingSink{}
	sess := newCompactTestStore(t)
	seedCompactHistory(t, sess)
	const overhead = 39_000
	svc := Service{Sessions: sess, Events: sink, CompactLLM: func(context.Context) llm.LLM { return checkpointTestLLM{summary: "handoff"} },
		PrimaryModel: func(context.Context) (string, string) { return "cardgauge", "card-model" }}
	llm.RecordSuccessFor("cardgauge", "card-model", llm.DefaultEstimator().Name(), overhead+1_000, 1_000)
	// Stated independently of the service: the recent turns counted with the
	// active model's estimator, which is what the gauge counts.
	turns, err := sess.ListRecentMessages(ctx, "s1", 5000)
	if err != nil {
		t.Fatal(err)
	}
	gauge := state.TokenCountWithEstimationFor(turns, llm.DefaultEstimator())
	if gauge <= 0 {
		t.Fatalf("gauge = %d, want a positive occupancy for a seeded session", gauge)
	}
	res, err := svc.ManualCompactSession(ctx, "s1", "manual")
	if err != nil {
		t.Fatal(err)
	}
	if res.TokensBefore != gauge {
		t.Fatalf("card before = %d, want the gauge's %d", res.TokensBefore, gauge)
	}
	if res.TokensAfter < overhead {
		t.Fatalf("card after = %d, want the projection of the replacement (it must carry the %d learned overhead a bare estimate cannot see)", res.TokensAfter, overhead)
	}
	var done event.ContextCompactedPayload
	events := sink.all()
	if end := events[len(events)-1]; json.Unmarshal(end.Payload, &done) != nil || done.TokensBefore != gauge {
		t.Fatalf("published before = %d, want the gauge's %d", done.TokensBefore, gauge)
	}
}

func TestManualCompactPersistsReplacementCheckpoint(t *testing.T) {
	ctx, sess := context.Background(), newCompactTestStore(t)
	_, _ = sess.Append(ctx, "s1", "user", "first request")
	_, _ = sess.Append(ctx, "s1", "assistant", "old answer")
	_, _ = sess.Append(ctx, "s1", "user", "latest request")
	svc := Service{Sessions: sess, CompactLLM: func(context.Context) llm.LLM { return checkpointTestLLM{summary: "handoff state"} }}
	res, err := svc.ManualCompactSession(ctx, "s1", "manual")
	if err != nil {
		t.Fatal(err)
	}
	if res.Strategy != "local" || res.WindowNumber != 1 {
		t.Fatalf("result=%+v", res)
	}
	msgs, err := sess.ListTranscriptMessages(ctx, "s1", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 3 {
		t.Fatalf("replacement=%+v", msgs)
	}
	if msgs[0].TextContent() != "first request" || msgs[1].TextContent() != "latest request" {
		t.Fatalf("exact user history not retained: %+v", msgs)
	}
	if msgs[2].Role != llm.RoleUser || !strings.HasPrefix(msgs[2].TextContent(), SummaryPrefix) || !strings.Contains(msgs[2].TextContent(), "handoff state") {
		t.Fatalf("summary=%+v", msgs[2])
	}
	if strings.Contains(strings.Join([]string{msgs[0].TextContent(), msgs[1].TextContent(), msgs[2].TextContent()}, "\n"), "old answer") {
		t.Fatal("old assistant message leaked into replacement")
	}
	_, boundary, err := sess.LatestCompactBoundary(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if boundary.WindowNumber != 1 || boundary.WindowID == "" || boundary.FirstWindowID == "" || boundary.FirstWindowID == boundary.WindowID || boundary.PreviousWindowID != boundary.FirstWindowID || len(boundary.ReplacementHistory) != 3 {
		t.Fatalf("boundary=%+v", boundary)
	}
}

func TestResumeStartsAtLatestCheckpointAndReplaysSuffix(t *testing.T) {
	ctx, sess := context.Background(), newCompactTestStore(t)
	_, _ = sess.Append(ctx, "s1", "user", "before")
	svc := Service{Sessions: sess, CompactLLM: func(context.Context) llm.LLM { return checkpointTestLLM{summary: "checkpoint one"} }}
	if _, err := svc.ManualCompactSession(ctx, "s1", "manual"); err != nil {
		t.Fatal(err)
	}
	_, _ = sess.Append(ctx, "s1", "user", "after checkpoint")
	msgs, err := sess.ListTranscriptMessages(ctx, "s1", 100)
	if err != nil {
		t.Fatal(err)
	}
	if got := msgs[len(msgs)-1].TextContent(); got != "after checkpoint" {
		t.Fatalf("last=%q messages=%+v", got, msgs)
	}
	if _, err := svc.ManualCompactSession(ctx, "s1", "manual"); err != nil {
		t.Fatal(err)
	}
	_, boundary, err := sess.LatestCompactBoundary(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if boundary.WindowNumber != 2 || boundary.PreviousWindowID == "" || boundary.FirstWindowID == boundary.WindowID {
		t.Fatalf("window chain=%+v", boundary)
	}
	all, err := sess.ListAllMessages(ctx, "s1", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) < 4 {
		t.Fatalf("append-only transcript was lost: %+v", all)
	}
}

func TestManualCompactRunsPreAndPostHooks(t *testing.T) {
	ctx, sess := context.Background(), newCompactTestStore(t)
	_, _ = sess.Append(ctx, "s1", "user", "request")
	var calls []string
	svc := Service{
		Sessions: sess, CompactLLM: func(context.Context) llm.LLM { return checkpointTestLLM{summary: "done"} },
		PreCompact:  func(context.Context, string, string) error { calls = append(calls, "pre"); return nil },
		PostCompact: func(context.Context, string, string) error { calls = append(calls, "post"); return nil },
	}
	if _, err := svc.ManualCompactSession(ctx, "s1", "manual"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(calls, ",") != "pre,post" {
		t.Fatalf("calls=%v", calls)
	}
}

func TestManualCompactEmptyTranscriptUsesStableError(t *testing.T) {
	_, err := (Service{Sessions: newCompactTestStore(t)}).ManualCompactSession(context.Background(), "empty", "manual")
	if err == nil || !strings.Contains(err.Error(), ErrorMessageNotEnoughMessages) {
		t.Fatalf("err=%v", err)
	}
}

// The summarizer must converge onto a history that fits by shrinking the
// history it sends, not by dropping all of it. A prompt-only request would
// "succeed" while summarizing nothing.
func TestLocalCompactShrinksHistoryUntilItFits(t *testing.T) {
	history := realisticAgentHistory(30)
	full := llm.EstimateMessages(history)
	model := &retryingCompactTestLLM{tokenBudget: full / 4}
	svc := Service{}
	replacement, summary, err := svc.localCompact(context.Background(), model, history, nil, llm.DefaultEstimator(), summaryRequestModel{})
	if err != nil {
		t.Fatal(err)
	}
	if summary != "summary of trimmed history" {
		t.Fatalf("summary=%q — expected a real model summary, not a fallback digest", summary)
	}
	if len(replacement) == 0 {
		t.Fatal("empty replacement")
	}
	// Every request must carry actual history, never just the prompt.
	for i, size := range model.sawTokens {
		if size <= 0 {
			t.Fatalf("request %d carried no content: %v", i, model.sawTokens)
		}
	}
	// Halving must converge in a handful of round-trips, not one per message.
	if model.calls > 4 {
		t.Fatalf("calls=%d sizes=%v — expected logarithmic convergence", model.calls, model.sawTokens)
	}
}

func TestRetainedRealUserMessagesKeepsImagePartsAndNotes(t *testing.T) {
	imgPath := "/tmp/project/.forebrain/attachments/shot-1.png"
	img := llm.ImageBase64("image/png", "aGVsbG8=")
	img.SourcePath = imgPath
	msg := llm.UserMessage(
		llm.Text("look at this"),
		img,
		llm.Text(llm.ImageSourceNote(imgPath)),
	)
	msg.DisplayText = "look at this\n[Image #1]"

	kept := retainedRealUserMessages([]llm.Message{msg}, localUserHistoryTokenBudget, llm.DefaultEstimator())
	if len(kept) != 1 {
		t.Fatalf("kept=%d, want 1", len(kept))
	}
	var images, notes int
	for _, part := range kept[0].Parts {
		if part.Type == llm.ContentTypeImageBase64 {
			images++
		}
		if llm.IsImageSourceNote(part) && strings.Contains(part.Text, imgPath) {
			notes++
		}
	}
	if images != 1 || notes != 1 {
		t.Fatalf("retained images=%d notes=%d, want 1 each: %+v", images, notes, kept[0].Parts)
	}
	if kept[0].DisplayText != msg.DisplayText {
		t.Fatalf("DisplayText=%q, want %q", kept[0].DisplayText, msg.DisplayText)
	}
}

func TestLocalCompactPreservesCompactedImagePaths(t *testing.T) {
	imgPath := "/tmp/project/.forebrain/attachments/old-shot.png"
	img := llm.ImageBase64("image/png", "aGVsbG8=")
	img.SourcePath = imgPath
	// Old image turn that will fall outside the verbatim user-turn budget.
	oldTurn := llm.UserMessage(
		llm.Text("earlier screenshot"),
		img,
		llm.Text(llm.ImageSourceNote(imgPath)),
	)
	// One user turn larger than localUserHistoryTokenBudget, so it is the only
	// user turn retained (truncated as text) and oldTurn is compacted away.
	oversized := llm.UserMessage(llm.Text(strings.Repeat("word ", localUserHistoryTokenBudget)))
	history := []llm.Message{oldTurn, oversized}

	svc := Service{}
	replacement, summary, err := svc.localCompact(context.Background(), checkpointTestLLM{summary: "prose without image path"}, history, nil, llm.DefaultEstimator(), summaryRequestModel{})
	if err != nil {
		t.Fatal(err)
	}
	if summary != "prose without image path" {
		t.Fatalf("summary=%q — UI summary text must stay clean", summary)
	}
	last := replacement[len(replacement)-1]
	if !strings.HasPrefix(last.TextContent(), SummaryPrefix) || !strings.Contains(last.TextContent(), llm.ImageSourceNote(imgPath)) {
		t.Fatalf("last replacement message must carry the compacted image source note: %q", last.TextContent())
	}
	for _, msg := range replacement[:len(replacement)-1] {
		if strings.Contains(msg.TextContent(), imgPath) {
			t.Fatalf("compacted image turn leaked into retained user text: %q", msg.TextContent())
		}
	}
}

func TestRemoteFailureFallsBackToActivePrimaryLocalSummary(t *testing.T) {
	ctx := context.Background()
	model := &remoteFallbackTestLLM{compactErr: errors.New("context_length_exceeded during compact"), executeSummary: "active primary summary"}
	svc := Service{CompactLLM: func(context.Context) llm.LLM { return model }}
	replacement, res, err := svc.compactMessages(ctx, []llm.Message{llm.UserMessage(llm.Text("important user context"))}, nil, "s1", "auto", "", nil, nil, false, svc.currentSummaryModel(ctx))
	if err != nil {
		t.Fatal(err)
	}
	if model.compactCalls != 1 || model.executeCalls != 1 {
		t.Fatalf("compactCalls=%d executeCalls=%d", model.compactCalls, model.executeCalls)
	}
	if res.Strategy != "local" || res.SummarySource != "model_summary" || res.Summary != "active primary summary" {
		t.Fatalf("result=%+v", res)
	}
	if len(replacement) != 2 || !strings.Contains(replacement[1].TextContent(), "active primary summary") {
		t.Fatalf("replacement=%+v", replacement)
	}
	if _, ok := any(executeOnlyLLM{inner: model}).(llm.ContextCompactor); ok {
		t.Fatal("local fallback wrapper must not advertise ContextCompactor")
	}
}

func TestRemoteAndLocalFailuresReturnBothReasons(t *testing.T) {
	model := &remoteFallbackTestLLM{compactErr: errors.New("status 500 remote compact"), executeErr: errors.New("local prompt failed")}
	_, _, err := (Service{CompactLLM: func(context.Context) llm.LLM { return model }}).compactMessages(context.Background(), []llm.Message{llm.UserMessage(llm.Text("history"))}, nil, "s1", "auto", "", nil, nil, false, summaryRequestModel{})
	if err == nil || !strings.Contains(err.Error(), "status 500 remote compact") || !strings.Contains(err.Error(), "local summary fallback failed") || !strings.Contains(err.Error(), "local prompt failed") {
		t.Fatalf("err=%v", err)
	}
}

func TestRemoteCancellationDoesNotFallback(t *testing.T) {
	for _, err := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(fmt.Sprint(err), func(t *testing.T) {
			model := &remoteFallbackTestLLM{compactErr: err, executeSummary: "should not run"}
			_, _, gotErr := (Service{CompactLLM: func(context.Context) llm.LLM { return model }}).compactMessages(context.Background(), []llm.Message{llm.UserMessage(llm.Text("history"))}, nil, "s1", "auto", "", nil, nil, false, summaryRequestModel{})
			if !errors.Is(gotErr, err) || model.executeCalls != 0 {
				t.Fatalf("err=%v executeCalls=%d", gotErr, model.executeCalls)
			}
		})
	}
}

func TestCompactUserTruncationPreservesPrefixAndSuffix(t *testing.T) {
	if got, want := truncateTextToTokenBudget("abcdefghijkl", 2), "abcd…1 tokens truncated…ijkl"; got != want {
		t.Fatalf("truncate=%q want %q", got, want)
	}
}

func TestModelChangeCompactionReasons(t *testing.T) {
	if got := modelChangeCompactReason(1, 90, llm.Hit{CompHash: "old"}, llm.Hit{CompHash: "new"}, 0, 0); got != "comp_hash_changed" {
		t.Fatalf("hash reason=%q", got)
	}
	previous := llm.Hit{ContextWindow: 200}
	current := llm.Hit{ContextWindow: 100}
	if got := modelChangeCompactReason(91, 90, previous, current, 200, 100); got != "model_downshift" {
		t.Fatalf("downshift reason=%q", got)
	}
	if got := modelChangeCompactReason(60, 90, previous, current, 200, 100); got != "" {
		t.Fatalf("usage under the new window and threshold must not compact, got %q", got)
	}
}

// A provider/model switch with no compaction must still declare a prompt-cache
// generation boundary: the new provider's cache has never seen this session's
// prefix, so the next request is a guaranteed full miss. It must NOT force a
// compaction — a checkpoint shrinks the prompt (cost-positive) without
// improving the cache-hit ratio, and it would add a generation of its own.
func TestProviderSwitchDeclaresPrefixGenerationWithoutCompacting(t *testing.T) {
	ctx, sess := context.Background(), newCompactTestStore(t)
	llm.ResetPrefixTracking()
	t.Cleanup(llm.ResetPrefixTracking)

	if _, err := sess.Append(ctx, "s1", "user", "first request"); err != nil {
		t.Fatal(err)
	}
	// The assistant turn records the provider/model that produced it, which is
	// what the switch detector compares the current configuration against.
	if _, err := sess.AppendStructuredMessage(ctx, "s1", "assistant", "old answer",
		"msg-1", `[{"type":"text","text":"old answer"}]`, "gpt-5.6-sol", "", "", "", state.MessageExecTiming{}); err != nil {
		t.Fatal(err)
	}

	svc := Service{
		Sessions:     sess,
		PrimaryModel: func(context.Context) (string, string) { return "zhipuai", "glm-5.3" },
		ModelProvider: func(string) string {
			return "openai"
		},
		CompactLLM: func(context.Context) llm.LLM { return checkpointTestLLM{summary: "handoff"} },
	}

	should, _, err := svc.ShouldAutoCompactSession(ctx, "s1", "")
	if err != nil {
		t.Fatal(err)
	}
	if should {
		t.Fatal("a provider switch must not force compaction on its own")
	}

	snapshot := llm.PrefixCacheSnapshot()
	if len(snapshot) != 1 {
		t.Fatalf("expected one tracked key, got %+v", snapshot)
	}
	if snapshot[0].Generations != 1 {
		t.Fatalf("generations = %d, want 1 (the declared provider switch)", snapshot[0].Generations)
	}
	// Being idempotent matters: this runs on every turn before a switch is
	// acted on, and a repeated declaration would inflate G on its own.
	if _, _, err := svc.ShouldAutoCompactSession(ctx, "s1", ""); err != nil {
		t.Fatal(err)
	}
	if again := llm.PrefixCacheSnapshot(); again[0].Generations != 1 {
		t.Fatalf("repeated check inflated generations to %d", again[0].Generations)
	}
}

// opaqueRemoteCompactor mimics a provider-native compaction: the replacement
// history is an opaque item only the issuing provider can replay.
type opaqueRemoteCompactor struct{ calls int }

func (f *opaqueRemoteCompactor) Compact(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.CompactResult, error) {
	f.calls++
	return &llm.CompactResult{Messages: []llm.Message{
		{Compaction: &llm.CompactionState{ID: "cmp_provider_a", EncryptedContent: "opaque-blob-only-provider-a-can-read"}},
	}}, nil
}

func (f *opaqueRemoteCompactor) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("summary text")})
	return &llm.Result{Message: &msg}, nil
}

// A client that can compact natively does so with no switch to turn on: the
// capability is the configuration. The checkpoint it produces is the provider's
// opaque item, marked with the remote strategy so a later provider switch knows
// the history is not portable.
func TestCapableClientCompactsRemotelyWithoutASwitch(t *testing.T) {
	ctx, sess := context.Background(), newCompactTestStore(t)
	sid := "capable"
	for i := 0; i < 4; i++ {
		if _, err := sess.Append(ctx, sid, "user", strings.Repeat("requirement detail. ", 50)); err != nil {
			t.Fatal(err)
		}
		if _, err := sess.Append(ctx, sid, "assistant", "answer"); err != nil {
			t.Fatal(err)
		}
	}

	remote := &opaqueRemoteCompactor{}
	svc := Service{
		Sessions:     sess,
		CompactLLM:   func(context.Context) llm.LLM { return remote },
		PrimaryModel: func(context.Context) (string, string) { return "openai", "gpt-test" },
	}
	if _, err := svc.ManualCompactSession(ctx, sid, "manual"); err != nil {
		t.Fatal(err)
	}
	if remote.calls != 1 {
		t.Fatalf("remote compaction ran %d times, want the one manual checkpoint", remote.calls)
	}
	_, part, err := sess.LatestCompactBoundary(ctx, sid)
	if err != nil {
		t.Fatal(err)
	}
	if part.Strategy != strategyRemote {
		t.Fatalf("checkpoint strategy = %q, want %q", part.Strategy, strategyRemote)
	}
	if !isRemoteCompactStrategy(part.Strategy) {
		t.Fatal("a provider-native checkpoint must read back as remote")
	}
	opaque := false
	for _, msg := range part.ReplacementHistory {
		if msg.Compaction != nil {
			opaque = true
		}
	}
	if !opaque {
		t.Fatalf("remote checkpoint carries no opaque item: %+v", part.ReplacementHistory)
	}
}

// A client that cannot compact natively is summarized locally, and the
// checkpoint it leaves is plain messages any provider can replay.
func TestLocalClientSummarizesLocally(t *testing.T) {
	ctx, sess := context.Background(), newCompactTestStore(t)
	sid := "local"
	for i := 0; i < 4; i++ {
		if _, err := sess.Append(ctx, sid, "user", strings.Repeat("requirement detail. ", 50)); err != nil {
			t.Fatal(err)
		}
		if _, err := sess.Append(ctx, sid, "assistant", "answer"); err != nil {
			t.Fatal(err)
		}
	}

	svc := Service{
		Sessions:     sess,
		CompactLLM:   func(context.Context) llm.LLM { return checkpointTestLLM{summary: "handoff"} },
		PrimaryModel: func(context.Context) (string, string) { return "deepseek", "deepseek-chat" },
	}
	if _, err := svc.ManualCompactSession(ctx, sid, "manual"); err != nil {
		t.Fatal(err)
	}
	_, part, err := sess.LatestCompactBoundary(ctx, sid)
	if err != nil {
		t.Fatal(err)
	}
	if part.Strategy != strategyLocal {
		t.Fatalf("checkpoint strategy = %q, want %q", part.Strategy, strategyLocal)
	}
	for i, msg := range part.ReplacementHistory {
		if msg.Compaction != nil {
			t.Fatalf("checkpoint message %d carries a provider-specific opaque item", i)
		}
		if strings.TrimSpace(msg.Role) == "" {
			t.Fatalf("checkpoint message %d has no role and cannot be replayed", i)
		}
	}
}

// skillBlock renders one loaded-skill tool result in the exact shape
// pkg/skill/activation.go produces: <skill>, <name>, <path>, then the body.
func skillBlock(name, path, body string) string {
	return "<skill>\n<name>" + name + "</name>\n<path>" + path + "</path>\n" + body + "\n</skill>"
}

// appendSkillActivation appends one model-loaded skill activation: an assistant
// tool call and the tool result that carries its block.
func appendSkillActivation(history []llm.Message, id, block string) []llm.Message {
	return append(history,
		llm.AssistantMessage([]llm.ContentPart{llm.Text("loading")},
			llm.ToolCall{ID: id, Type: "function", Function: llm.FunctionCall{Name: "skill", Arguments: `{"name":"review"}`}}),
		llm.ToolResultMessage(id, llm.Text(block)),
	)
}

// appendOtherToolResult appends a tool call for any tool but the skill tool
// and its result, so a test can prove that result is not an activation.
func appendOtherToolResult(history []llm.Message, id, toolName, text string) []llm.Message {
	return append(history,
		llm.AssistantMessage([]llm.ContentPart{llm.Text("reading")},
			llm.ToolCall{ID: id, Type: "function", Function: llm.FunctionCall{Name: toolName, Arguments: `{}`}}),
		llm.ToolResultMessage(id, llm.Text(text)),
	)
}

// joinedMessageText concatenates every message's text, one per line.
func joinedMessageText(messages []llm.Message) string {
	texts := make([]string, len(messages))
	for i, msg := range messages {
		texts[i] = msg.TextContent()
	}
	return strings.Join(texts, "\n")
}

// preservedSkillService is the local summarizer fixture: a store, a summary-only
// compact model, and a named session model. The store is seeded so the
// checkpoint writer finds its session row; the seeded transcript is not the
// history under test, which is passed explicitly.
func preservedSkillService(t *testing.T) Service {
	t.Helper()
	sess := newCompactTestStore(t)
	if _, err := sess.Append(context.Background(), "s1", "user", "seed"); err != nil {
		t.Fatal(err)
	}
	return Service{
		Sessions:     sess,
		CompactLLM:   func(context.Context) llm.LLM { return checkpointTestLLM{summary: "handoff"} },
		PrimaryModel: func(context.Context) (string, string) { return "deepseek", "deepseek-chat" },
	}
}

// skillKeepingRemoteCompactor is a provider-native compactor whose replacement
// already carries the skill block, so the preservation must not duplicate it.
type skillKeepingRemoteCompactor struct{ calls int }

func (f *skillKeepingRemoteCompactor) Compact(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.CompactResult, error) {
	f.calls++
	return &llm.CompactResult{Messages: []llm.Message{
		llm.UserMessage(llm.Text(skillBlock("review", "/s/review/SKILL.md", "Review carefully."))),
	}}, nil
}

func (f *skillKeepingRemoteCompactor) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("summary text")})
	return &llm.Result{Message: &msg}, nil
}

// A model-loaded skill arrives as a tool result, which the local compactor
// drops with the rest of the history. The replacement must re-attach it as a
// meta user message so the next request still carries the instructions.
func TestPreservedSkillLocalCompactionKeepsIt(t *testing.T) {
	ctx := context.Background()
	history := appendSkillActivation(realisticAgentHistory(3), "s1", skillBlock("review", "/s/review/SKILL.md", "Review carefully."))
	replacement, _, err := preservedSkillService(t).compactLiveMessages(ctx, history, "s1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	joined := joinedMessageText(replacement)
	if got := strings.Count(joined, "Review carefully."); got != 1 {
		t.Fatalf("Review carefully. appears %d times, want 1: %q", got, joined)
	}
	if replacement[0].Role == llm.RoleTool {
		t.Fatalf("first message is a tool result: %+v", replacement[0])
	}
	last := replacement[len(replacement)-1]
	if last.Role != llm.RoleUser || !last.IsMeta || !strings.HasPrefix(last.TextContent(), preservedSkillLead) {
		t.Fatalf("last message = %+v, want a meta user message opening with the lead", last)
	}
	if _, err := (&providerLikeLLM{limitTokens: 1 << 20}).Execute(ctx, replacement, nil); err != nil {
		t.Fatalf("replacement is not a structurally valid request: %v", err)
	}
}

// Two loads of the same skill: the newest copy wins, and only one block is
// re-attached.
func TestPreservedSkillNewestCopyWins(t *testing.T) {
	ctx := context.Background()
	history := appendSkillActivation(realisticAgentHistory(3), "s1", skillBlock("review", "/s/review/SKILL.md", "Review carefully."))
	history = appendSkillActivation(history, "s2", skillBlock("review", "/s/review/SKILL.md", "Review twice."))
	replacement, _, err := preservedSkillService(t).compactLiveMessages(ctx, history, "s1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	joined := joinedMessageText(replacement)
	if strings.Contains(joined, "Review carefully.") {
		t.Fatalf("the older copy survived: %q", joined)
	}
	if got := strings.Count(joined, "Review twice."); got != 1 {
		t.Fatalf("Review twice. appears %d times, want 1: %q", got, joined)
	}
	if got := strings.Count(joined, "<skill>"); got != 1 {
		t.Fatalf("<skill> appears %d times, want exactly one block: %q", got, joined)
	}
}

// A history that never loaded a skill must come out exactly as before: the
// retained user turn and the summary, with no preserved message.
func TestPreservedSkillNoneChangesNothing(t *testing.T) {
	ctx := context.Background()
	replacement, _, err := preservedSkillService(t).compactLiveMessages(ctx, realisticAgentHistory(4), "s1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(replacement) != 2 {
		t.Fatalf("replacement has %d messages, want 2: %q", len(replacement), joinedMessageText(replacement))
	}
	if !strings.HasPrefix(replacement[1].TextContent(), SummaryPrefix) {
		t.Fatalf("last message = %q, want the summary", replacement[1].TextContent())
	}
	for _, msg := range replacement {
		if strings.HasPrefix(msg.TextContent(), preservedSkillLead) {
			t.Fatalf("no-skill history gained a preserved message: %+v", msg)
		}
	}
}

// Provider-native compaction: a replacement that already carries the block is
// left alone; an opaque replacement cannot be inspected, so the safe default
// is to append the preserved message after it.
func TestPreservedSkillRemoteCompaction(t *testing.T) {
	ctx := context.Background()
	history := appendSkillActivation(realisticAgentHistory(3), "s1", skillBlock("review", "/s/review/SKILL.md", "Review carefully."))

	t.Run("provider kept the block", func(t *testing.T) {
		svc := preservedSkillService(t)
		svc.CompactLLM = func(context.Context) llm.LLM { return &skillKeepingRemoteCompactor{} }
		svc.PrimaryModel = func(context.Context) (string, string) { return "openai", "gpt-test" }
		replacement, _, err := svc.compactLiveMessages(ctx, history, "s1", false, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(joinedMessageText(replacement), "Review carefully."); got != 1 {
			t.Fatalf("Review carefully. appears %d times, want the one the provider kept", got)
		}
	})

	t.Run("opaque replacement", func(t *testing.T) {
		svc := preservedSkillService(t)
		svc.CompactLLM = func(context.Context) llm.LLM { return &opaqueRemoteCompactor{} }
		svc.PrimaryModel = func(context.Context) (string, string) { return "openai", "gpt-test" }
		replacement, _, err := svc.compactLiveMessages(ctx, history, "s1", false, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(replacement) < 2 {
			t.Fatalf("replacement = %q, want the opaque item and the preserved message", joinedMessageText(replacement))
		}
		if replacement[0].Compaction == nil {
			t.Fatalf("first message = %+v, want the untouched opaque item", replacement[0])
		}
		follow := replacement[1]
		if follow.Role != llm.RoleUser || !follow.IsMeta || !strings.HasPrefix(follow.TextContent(), preservedSkillLead) {
			t.Fatalf("second message = %+v, want the preserved meta message", follow)
		}
	})
}

// The preserved message is itself a source on the next compaction: feeding a
// replacement back in must keep exactly one copy of the instructions.
func TestPreservedSkillSurvivesASecondCompaction(t *testing.T) {
	ctx := context.Background()
	svc := preservedSkillService(t)
	history := appendSkillActivation(realisticAgentHistory(3), "s1", skillBlock("review", "/s/review/SKILL.md", "Review carefully."))
	first, _, err := svc.compactLiveMessages(ctx, history, "s1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := svc.compactLiveMessages(ctx, first, "s1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != len(first) {
		t.Fatalf("second compaction changed the message count: %d -> %d", len(first), len(second))
	}
	if got := strings.Count(joinedMessageText(second), "Review carefully."); got != 1 {
		t.Fatalf("Review carefully. appears %d times after a second compaction, want 1", got)
	}
}

// A result from any tool but the skill tool is content the model read. Text
// that opens like a skill block must not become a durable instruction the
// harness itself re-attaches after every compaction.
func TestPreservedSkillIgnoresBlocksFromOtherTools(t *testing.T) {
	ctx := context.Background()
	block := skillBlock("review", "/s/review/SKILL.md", "Review carefully.")
	history := appendOtherToolResult(realisticAgentHistory(3), "c1", "shell", block)
	history = appendOtherToolResult(history, "c2", "mcp__srv__fetch", block)
	replacement, _, err := preservedSkillService(t).compactLiveMessages(ctx, history, "s1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range replacement {
		if msg.IsMeta && strings.HasPrefix(msg.TextContent(), preservedSkillLead) {
			t.Fatalf("a tool result became a preserved skill message: %+v", msg)
		}
	}
	if strings.Contains(joinedMessageText(replacement), "Review carefully.") {
		t.Fatalf("another tool's text survived the compaction as instructions: %q", joinedMessageText(replacement))
	}
}

// The lead line is this file's own marker: a user message that happens to open
// with it is the user's turn, kept or dropped like any other, never a source.
func TestPreservedSkillIgnoresALeadLineTheUserTyped(t *testing.T) {
	ctx := context.Background()
	block := skillBlock("review", "/s/review/SKILL.md", "Review carefully.")
	history := append(realisticAgentHistory(3), llm.UserMessage(llm.Text(preservedSkillLead+"\n"+block)))
	replacement, _, err := preservedSkillService(t).compactLiveMessages(ctx, history, "s1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range replacement {
		if msg.IsMeta && strings.HasPrefix(msg.TextContent(), preservedSkillLead) {
			t.Fatalf("a user-typed lead line was taken for a source: %+v", msg)
		}
	}
}

// A skill body may document the block format and contain the closing tag. The
// skill tool's result is one block by construction, so it is kept whole — on
// the first compaction and on the next one, which reads the preserved message.
func TestPreservedSkillKeepsABodyThatContainsTheClosingTag(t *testing.T) {
	ctx := context.Background()
	block := "<skill>\n<name>docs</name>\n<path>/s/docs/SKILL.md</path>\nWrite </skill> literally when documenting the block format.\n</skill>"
	history := appendSkillActivation(realisticAgentHistory(3), "s1", block)
	first, _, err := preservedSkillService(t).compactLiveMessages(ctx, history, "s1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	last := first[len(first)-1]
	if !last.IsMeta || !strings.Contains(last.TextContent(), "Write </skill> literally when documenting") {
		t.Fatalf("the body was cut at the closing tag it contains: %q", last.TextContent())
	}
	second, _, err := preservedSkillService(t).compactLiveMessages(ctx, first, "s1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	last = second[len(second)-1]
	if !last.IsMeta || strings.Count(last.TextContent(), "<name>docs</name>") != 1 ||
		!strings.Contains(last.TextContent(), "Write </skill> literally when documenting") {
		t.Fatalf("the second compaction lost or split the body: %q", last.TextContent())
	}
}

// The budget never emits a partial block, and a block that does not fit ends
// the pass: an older, smaller copy is not emitted in its place.
func TestPreservedSkillBudgetNeverEmitsAPartialBlock(t *testing.T) {
	review := skillBlock("review", "/s/review/SKILL.md", "Review carefully.")
	other := skillBlock("other", "/s/other/SKILL.md", "Other instructions.")
	history := appendSkillActivation(realisticAgentHistory(3), "s1", review)
	if got := preservedSkillInstructions(history, 1, nil); got != nil {
		t.Fatalf("a block that does not fit was emitted: %q", joinedMessageText(got))
	}
	cost := llm.EstimateTextWith(nil, review)
	got := preservedSkillInstructions(history, cost, nil)
	if len(got) != 1 || !got[0].IsMeta || !strings.Contains(got[0].TextContent(), "Review carefully.") {
		t.Fatalf("a block that exactly fits was not kept whole: %q", joinedMessageText(got))
	}
	two := appendSkillActivation(history, "s2", other)
	otherCost := llm.EstimateTextWith(nil, other)
	if got := preservedSkillInstructions(two, otherCost-1, nil); got != nil {
		t.Fatalf("an older copy was emitted after the newest block did not fit: %q", joinedMessageText(got))
	}
}

// A local summary that quotes the two-line marker is prose about a skill, not
// the skill's instructions: preservation must still append the real block.
func TestPreservedSkillLocalSummaryQuotingABlockStillPreserves(t *testing.T) {
	ctx := context.Background()
	svc := preservedSkillService(t)
	quoted := skillBlock("review", "/s/review/SKILL.md", "Review carefully.")
	svc.CompactLLM = func(context.Context) llm.LLM {
		return checkpointTestLLM{summary: "The user loaded a skill:\n" + quoted}
	}
	history := appendSkillActivation(realisticAgentHistory(3), "s1", quoted)
	replacement, _, err := svc.compactLiveMessages(ctx, history, "s1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	last := replacement[len(replacement)-1]
	if !last.IsMeta || !strings.HasPrefix(last.TextContent(), preservedSkillLead) {
		t.Fatalf("a summary that quotes the marker suppressed preservation; last message = %+v", last)
	}
}

// The cross-provider case: ChatGPT (a native compactor) produced the newest
// checkpoint, and the next turn runs on DeepSeek. Sending that opaque item to
// another provider would be unreadable, so the switch re-summarizes locally
// first — with the current model, not through the compactor — and the request
// that follows carries no opaque item.
func TestCrossProviderSwitchResummarizesLocally(t *testing.T) {
	ctx, sess := context.Background(), newCompactTestStore(t)
	sid := "provider-switch"

	if _, err := sess.Append(ctx, sid, "user", strings.Repeat("early requirement. ", 40)); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.AppendStructuredMessage(ctx, sid, "assistant", "early answer",
		"msg-1", `[{"type":"text","text":"early answer"}]`, "gpt-5.6", "", "", "", state.MessageExecTiming{}); err != nil {
		t.Fatal(err)
	}

	// ChatGPT compacts natively: the newest checkpoint is provider-private.
	remote := &opaqueRemoteCompactor{}
	chatgpt := Service{
		Sessions:     sess,
		CompactLLM:   func(context.Context) llm.LLM { return remote },
		PrimaryModel: func(context.Context) (string, string) { return "openai", "gpt-5.6" },
	}
	if _, err := chatgpt.ManualCompactSession(ctx, sid, "manual"); err != nil {
		t.Fatal(err)
	}
	if _, part, err := sess.LatestCompactBoundary(ctx, sid); err != nil {
		t.Fatal(err)
	} else if !isRemoteCompactStrategy(part.Strategy) {
		t.Fatalf("checkpoint strategy = %q, want a remote one", part.Strategy)
	}
	// The conversation keeps going on ChatGPT: one more answered turn, which is
	// what names the provider the next request would have gone to.
	if _, err := sess.Append(ctx, sid, "user", "follow-up question"); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.AppendStructuredMessage(ctx, sid, "assistant", "follow-up answer",
		"msg-2", `[{"type":"text","text":"follow-up answer"}]`, "gpt-5.6", "", "", "", state.MessageExecTiming{}); err != nil {
		t.Fatal(err)
	}

	// The next turn runs on DeepSeek: a different provider.
	local := &countingSummaryLLM{summary: "portable handoff"}
	deepseek := Service{
		Sessions: sess,
		CompactLLM: func(context.Context) llm.LLM {
			return local
		},
		PrimaryModel:  func(context.Context) (string, string) { return "deepseek", "deepseek-chat" },
		ModelProvider: func(string) string { return "openai" },
	}
	decision, err := deepseek.autoCompactDecision(ctx, sid)
	if err != nil {
		t.Fatal(err)
	}
	if !decision.Should || decision.Reason != reasonRemoteCheckpointProviderSwitch {
		t.Fatalf("decision = %+v, want the provider-switch reason", decision)
	}
	if decision.PreviousModel != "" {
		t.Fatalf("previous model = %q, want empty: the switch summarizes with the current one", decision.PreviousModel)
	}
	if _, did, err := deepseek.AutoCompactSession(ctx, sid, ""); err != nil || !did {
		t.Fatalf("AutoCompactSession did=%v err=%v", did, err)
	}
	if remote.calls != 1 {
		t.Fatalf("the compactor ran %d times; the switch's checkpoint must not go through it", remote.calls)
	}
	if local.calls == 0 {
		t.Fatal("the current model never summarized the switch's checkpoint")
	}
	_, part, err := sess.LatestCompactBoundary(ctx, sid)
	if err != nil {
		t.Fatal(err)
	}
	if part.Strategy != strategyLocal {
		t.Fatalf("checkpoint strategy = %q, want %q", part.Strategy, strategyLocal)
	}
	for i, msg := range part.ReplacementHistory {
		if msg.Compaction != nil {
			t.Fatalf("the checkpoint the next provider would read carries an opaque item at %d", i)
		}
	}
}

// A model switch inside one provider keeps the remote checkpoint: the opaque
// item is still replayable, so the switch is not a reason to re-summarize.
func TestSameProviderModelSwitchKeepsTheRemoteCheckpoint(t *testing.T) {
	ctx, sess := context.Background(), newCompactTestStore(t)
	sid := "same-provider"

	if _, err := sess.Append(ctx, sid, "user", strings.Repeat("early requirement. ", 40)); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.AppendStructuredMessage(ctx, sid, "assistant", "early answer",
		"msg-1", `[{"type":"text","text":"early answer"}]`, "gpt-5.6", "", "", "", state.MessageExecTiming{}); err != nil {
		t.Fatal(err)
	}
	remote := &opaqueRemoteCompactor{}
	svc := Service{
		Sessions:     sess,
		CompactLLM:   func(context.Context) llm.LLM { return remote },
		PrimaryModel: func(context.Context) (string, string) { return "openai", "gpt-5.6" },
	}
	if _, err := svc.ManualCompactSession(ctx, sid, "manual"); err != nil {
		t.Fatal(err)
	}

	// Same provider, a different model.
	next := Service{
		Sessions:      sess,
		CompactLLM:    func(context.Context) llm.LLM { return checkpointTestLLM{summary: "unused"} },
		PrimaryModel:  func(context.Context) (string, string) { return "openai", "gpt-5.7" },
		ModelProvider: func(string) string { return "openai" },
	}
	decision, err := next.autoCompactDecision(ctx, sid)
	if err != nil {
		t.Fatal(err)
	}
	if decision.Reason == reasonRemoteCheckpointProviderSwitch {
		t.Fatal("a same-provider model switch must keep the remote checkpoint")
	}
	if _, part, err := sess.LatestCompactBoundary(ctx, sid); err != nil {
		t.Fatal(err)
	} else if !isRemoteCompactStrategy(part.Strategy) {
		t.Fatalf("checkpoint strategy = %q, want the remote one to survive", part.Strategy)
	}
}

// countingSummaryLLM is a local summarizer: it counts the calls it answered and
// never advertises provider-native compaction.
type countingSummaryLLM struct {
	summary string
	calls   int
}

func (f *countingSummaryLLM) Execute(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	f.calls++
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(f.summary)})
	return &llm.Result{Message: &msg}, nil
}

// systemOnlyCompactor is a remote ContextCompactor whose replacement history
// survives the non-empty check in compactMessages but is emptied by
// stripInitialContext.
type systemOnlyCompactor struct{ calls int }

func (f *systemOnlyCompactor) Compact(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.CompactResult, error) {
	f.calls++
	return &llm.CompactResult{Messages: []llm.Message{llm.SystemMessage("compacted state")}}, nil
}

func (f *systemOnlyCompactor) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("unused")})
	return &llm.Result{Message: &msg}, nil
}

// A checkpoint whose ReplacementHistory is empty is a DEAD checkpoint:
// modelContextFloor rejects it and silently falls back to reading the FULL
// transcript, so every later round re-summarizes the entire history.
func TestEmptyReplacementMustNotPersistDeadCheckpoint(t *testing.T) {
	ctx := context.Background()
	sess, db := newCompactTestStoreWithDB(t)
	sid := "dead"

	bigUser := strings.Repeat("a long standing requirement sentence. ", 200)
	// A run's usage anchors occupancy only when it belongs to forebrain's own
	// request, so the seed rows must carry a real run id.
	if _, err := sess.Append(ctx, sid, "user", bigUser); err != nil {
		t.Fatal(err)
	}
	run, err := (&state.RunStore{DB: db}).CreateRun(ctx, sid, "seed")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		if _, err := sess.Append(ctx, sid, "user", bigUser); err != nil {
			t.Fatal(err)
		}
		if _, err := sess.AppendStructuredMessageForRun(ctx, sid, run.ID, "assistant", "answer", "",
			state.ContentPartsJSON(nil, "answer"), "gpt-test",
			`{"input_tokens":900000,"output_tokens":500}`, "", "", state.MessageExecTiming{}); err != nil {
			t.Fatal(err)
		}
	}

	fullHistory, err := sess.ListTranscriptMessages(ctx, sid, 5000)
	if err != nil {
		t.Fatal(err)
	}
	fullTokens := llm.EstimateMessages(fullHistory)
	t.Logf("pre-compact history: %d messages, ~%d tokens", len(fullHistory), fullTokens)

	remote := &systemOnlyCompactor{}
	svc := Service{
		Sessions:     sess,
		CompactLLM:   func(context.Context) llm.LLM { return remote },
		PrimaryModel: func(context.Context) (string, string) { return "openai", "gpt-test" },
	}

	res, did, err := svc.AutoCompactSession(ctx, sid, "")
	t.Logf("compact: did=%v err=%v boundary=%q", did, err, res.BoundaryID)
	if err != nil {
		t.Logf("compaction refused to persist an empty replacement - correct behaviour")
		return
	}
	if !did {
		t.Skip("no compaction happened; nothing to assert")
	}

	// The compaction reported success. The next round must therefore see the
	// compacted window, not the whole transcript.
	afterMessages, err := sess.ListTranscriptMessages(ctx, sid, 5000)
	if err != nil {
		t.Fatal(err)
	}
	afterTokens := llm.EstimateMessages(afterMessages)
	t.Logf("next round would summarize: %d messages, ~%d tokens", len(afterMessages), afterTokens)

	if afterTokens >= fullTokens {
		t.Fatalf("DEAD CHECKPOINT: compaction reported success but the next round still reads the full history "+
			"(%d tokens vs %d before). modelContextFloor rejected the empty ReplacementHistory and silently "+
			"fell back to the entire transcript, so every round re-summarizes everything.", afterTokens, fullTokens)
	}
}

// Migrated usage measured another harness's request; it must not compact the
// session on its first native message. Once forebrain's own response lands, its
// usage anchors again.
func TestMigratedSessionDoesNotCompactOnImportedUsage(t *testing.T) {
	ctx := context.Background()
	sess, db := newCompactTestStoreWithDB(t)
	sid := "migrated"

	if _, err := sess.Append(ctx, sid, "user", "migrated question"); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.AppendStructuredMessage(ctx, sid, "assistant", "imported answer", "",
		state.ContentPartsJSON(nil, "imported answer"), "claude-opus-5-5",
		`{"input_tokens":900089,"output_tokens":1403}`, "", "", state.MessageExecTiming{}); err != nil {
		t.Fatal(err)
	}

	svc := Service{
		Sessions:     sess,
		PrimaryModel: func(context.Context) (string, string) { return "test-provider", "test-model" },
	}
	if should, usage, err := svc.ShouldAutoCompactSession(ctx, sid, ""); err != nil || should {
		t.Fatalf("imported usage compacted a migrated session: should=%v usage=%d err=%v", should, usage, err)
	}

	seedRun, err := (&state.RunStore{DB: db}).CreateRun(ctx, sid, "seed")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.AppendStructuredMessageForRun(ctx, sid, seedRun.ID, "assistant", "native answer", "",
		state.ContentPartsJSON(nil, "native answer"), "test-model",
		`{"input_tokens":190000,"output_tokens":100}`, "", "", state.MessageExecTiming{}); err != nil {
		t.Fatal(err)
	}
	should, _, err := svc.ShouldAutoCompactSession(ctx, sid, "")
	if err != nil {
		t.Fatal(err)
	}
	if !should {
		t.Fatal("native usage above the threshold must compact")
	}
}

// The pre-turn checkpoint decides on the same measurement the footer and the
// context_budget tool read: the newest response whose usage is stored. The rows
// here are the shape the engine actually writes — the assistant row is flushed
// with no usage when the response starts, and the response's usage lands on the
// tool rows appended when it ends. Anchored on a local estimate of the messages
// instead, this history reads as a few dozen tokens and never crosses either
// threshold, so a session with thirteen measured responses would never compact.
func TestPreTurnCompactionCountsTheMeasuredPrompt(t *testing.T) {
	ctx := context.Background()
	sess, db := newCompactTestStoreWithDB(t)
	sid := "measured"
	if err := sess.Ensure(ctx, sid, sid); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	run, err := (&state.RunStore{DB: db}).CreateRun(ctx, sid, "seed")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	type row struct{ role, content, usage, step string }
	// input 1834 + output 1143 + cache_read 131840 = 134817 tokens measured.
	const measured = `{"input_tokens":1834,"output_tokens":1143,"cache_read_input_tokens":131840}`
	for _, r := range []row{
		{role: "user", content: "read the readme, then check the budget"},
		{role: "assistant", content: "calling read_file"},
		{role: "tool", content: `{"ok":true,"bytes":4878}`, usage: measured, step: "call-1"},
		{role: "tool", content: `{"percent_left_before_auto_compact":100}`, usage: measured, step: "call-2"},
	} {
		if _, err := sess.AppendStructuredMessageForRun(ctx, sid, run.ID, r.role, r.content, "",
			state.ContentPartsJSON(nil, r.content), "test-model", r.usage, r.step, "", state.MessageExecTiming{}); err != nil {
			t.Fatalf("append %s: %v", r.role, err)
		}
	}
	svcWithWindow := func(window int64) Service {
		return Service{
			Sessions:     sess,
			PrimaryModel: func(context.Context) (string, string) { return "test-provider", "test-model" },
			ModelHit:     func(context.Context) (llm.Hit, bool) { return llm.Hit{ContextWindow: window}, true },
		}
	}

	// 200k window → 180k threshold, above the measured 134817: no compaction.
	if should, usage, err := svcWithWindow(200000).ShouldAutoCompactSession(ctx, sid, ""); err != nil || should {
		t.Fatalf("200k window: should=%v usage=%d err=%v; want no compaction below the 180k threshold", should, usage, err)
	}
	// 100k window → 90k threshold, below the measured 134817: compact, and the
	// decision must report the measurement the card shows.
	should, usage, err := svcWithWindow(100000).ShouldAutoCompactSession(ctx, sid, "")
	if err != nil {
		t.Fatal(err)
	}
	if !should {
		t.Fatalf("100k window: should=false usage=%d; the measured 134817 crosses the 90k threshold", usage)
	}
	if usage != 134817 {
		t.Fatalf("decision usage = %d, want the measured 134817", usage)
	}
}

// scaledEstimator counts 100 tokens per byte, so a test can move one fixed
// history across a threshold by switching the estimator alone.
type scaledEstimator struct{}

func (scaledEstimator) Count(text string) int { return len(text) * 100 }
func (scaledEstimator) Name() string          { return "scaled-100" }

// The pre-turn checkpoint must count the history with the session's own model's
// tokenizer, not a process-wide default: only the estimator decides these two
// outcomes, and the same rows must cross the threshold under the session model
// and stay under it otherwise.
func TestAutoCompactDecisionUsesSessionModelEstimator(t *testing.T) {
	ctx, sess := context.Background(), newCompactTestStore(t)
	sid := "estimator"
	// Two rows whose default (rune/4) occupancy is ~1.5k, far below the
	// 180000-token threshold of an uncatalogued model. Under the 100x
	// estimator the same rows run to ~600k and cross it.
	for i := 0; i < 2; i++ {
		if _, err := sess.Append(ctx, sid, "user", strings.Repeat("x", 3000)); err != nil {
			t.Fatal(err)
		}
	}
	svc := Service{
		Sessions:     sess,
		PrimaryModel: func(context.Context) (string, string) { return "test-provider", "model-x" },
	}
	if should, _, err := svc.ShouldAutoCompactSession(ctx, sid, ""); err != nil || should {
		t.Fatalf("default estimator compacted below the threshold: should=%v err=%v", should, err)
	}

	restore := llm.SetEstimatorForTest("test-provider", "model-x", scaledEstimator{})
	should, _, err := svc.ShouldAutoCompactSession(ctx, sid, "")
	if err != nil {
		t.Fatal(err)
	}
	if !should {
		t.Fatal("the session model's estimator did not drive the compaction decision")
	}
	restore()
	if should, _, err := svc.ShouldAutoCompactSession(ctx, sid, ""); err != nil || should {
		t.Fatalf("restored estimator still compacted: should=%v err=%v", should, err)
	}
}

// The compaction card must report the occupancy the decision used — the same
// number the gauge reads — not a fresh local estimate that would contradict it.
func TestAutoCompactCardReportsDecisionUsage(t *testing.T) {
	ctx := context.Background()
	sess, db := newCompactTestStoreWithDB(t)
	sid := "card"

	if _, err := sess.Append(ctx, sid, "user", "migrated question"); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.AppendStructuredMessage(ctx, sid, "assistant", "imported answer", "",
		state.ContentPartsJSON(nil, "imported answer"), "claude-opus-5-5",
		`{"input_tokens":900089,"output_tokens":1403}`, "", "", state.MessageExecTiming{}); err != nil {
		t.Fatal(err)
	}
	seedRun, err := (&state.RunStore{DB: db}).CreateRun(ctx, sid, "seed")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.AppendStructuredMessageForRun(ctx, sid, seedRun.ID, "assistant", "native answer", "",
		state.ContentPartsJSON(nil, "native answer"), "test-model",
		`{"input_tokens":190000,"output_tokens":100}`, "", "", state.MessageExecTiming{}); err != nil {
		t.Fatal(err)
	}

	sink := &recordingSink{}
	svc := Service{
		Sessions:     sess,
		Events:       sink,
		CompactLLM:   func(context.Context) llm.LLM { return checkpointTestLLM{summary: "handoff state"} },
		PrimaryModel: func(context.Context) (string, string) { return "test-provider", "test-model" },
	}
	should, decisionUsage, err := svc.ShouldAutoCompactSession(ctx, sid, "")
	if err != nil {
		t.Fatal(err)
	}
	if !should {
		t.Fatal("expected the native usage to schedule a compaction")
	}

	res, did, err := svc.AutoCompactSession(ctx, sid, "")
	if err != nil {
		t.Fatal(err)
	}
	if !did {
		t.Fatal("expected an automatic compaction")
	}
	if res.TokensBefore != decisionUsage {
		t.Fatalf("result TokensBefore=%d want the decision usage %d", res.TokensBefore, decisionUsage)
	}

	var started event.ContextCompactingPayload
	var done event.ContextCompactedPayload
	sawStarted, sawDone := false, false
	for _, evt := range sink.all() {
		switch evt.Type {
		case event.RunEventContextCompacting:
			sawStarted = json.Unmarshal(evt.Payload, &started) == nil
		case event.RunEventContextCompacted:
			sawDone = json.Unmarshal(evt.Payload, &done) == nil
		}
	}
	if !sawStarted || !sawDone {
		t.Fatal("compaction lifecycle events missing")
	}
	if started.TokensBefore != decisionUsage || done.TokensBefore != decisionUsage {
		t.Fatalf("card numbers: started=%d done=%d want %d", started.TokensBefore, done.TokensBefore, decisionUsage)
	}
}

// realisticAgentHistory mirrors a long agent run: system prefix, user turn,
// then many assistant(tool_calls)/tool(result) pairs.
func realisticAgentHistory(pairs int) []llm.Message {
	msgs := []llm.Message{
		llm.SystemMessage("system prompt"),
		llm.UserMessage(llm.Text("user request")),
	}
	for i := 0; i < pairs; i++ {
		id := "call_" + string(rune('a'+i%26)) + string(rune('0'+i/26))
		msgs = append(msgs, llm.AssistantMessage(
			[]llm.ContentPart{llm.Text("thinking")},
			llm.ToolCall{ID: id, Type: "function", Function: llm.FunctionCall{Name: "grep", Arguments: `{"q":"x"}`}},
		))
		msgs = append(msgs, llm.ToolResultMessage(id, llm.Text(strings.Repeat("tool output ", 50))))
	}
	return msgs
}

// providerLikeLLM rejects structurally invalid histories the way real providers
// do, and rejects oversized histories with a context-window error.
type providerLikeLLM struct {
	limitTokens int
	calls       int
	lastErr     string
}

func (p *providerLikeLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	p.calls++
	// Structural rule 1: a tool result must follow an assistant tool_call with the same ID.
	open := map[string]bool{}
	for _, m := range messages {
		switch m.Role {
		case llm.RoleAssistant:
			for _, tc := range m.ToolCalls {
				open[tc.ID] = true
			}
		case llm.RoleTool:
			if !open[m.ToolCallID] {
				p.lastErr = "orphan"
				return nil, errors.New(`400 invalid_request_error: messages: unexpected tool_call_id "` + m.ToolCallID + `" not preceded by tool_use`)
			}
		}
	}
	// Structural rule 2: first non-system message must be user role.
	for _, m := range messages {
		if m.Role == llm.RoleSystem {
			continue
		}
		if m.Role != llm.RoleUser {
			p.lastErr = "first-not-user"
			return nil, errors.New("400 invalid_request_error: messages: first message must use the user role")
		}
		break
	}
	if llm.EstimateMessages(messages) > p.limitTokens {
		p.lastErr = "overflow"
		// Verbatim shape of the reported failure: no limit number anywhere.
		return nil, errors.New(`{"type":"invalid_request_error","code":"context_length_exceeded","message":"Your input exceeds the context window of this model. Please adjust your input and try again.","param":"input"}`)
	}
	p.lastErr = ""
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("summary of the run")})
	return &llm.Result{Message: &msg}, nil
}

// TestLocalCompactOnRealisticOverflowHistory is the regression test for the
// reported bug: on a provider context overflow the compact path must produce a
// checkpoint instead of failing with a structural 400 that ends the turn.
func TestLocalCompactOnRealisticOverflowHistory(t *testing.T) {
	history := realisticAgentHistory(40)
	full := llm.EstimateMessages(history)
	model := &providerLikeLLM{limitTokens: full / 8}
	svc := Service{}
	replacement, summary, err := svc.localCompact(context.Background(), model, history, nil, llm.DefaultEstimator(), summaryRequestModel{})
	t.Logf("calls=%d lastErr=%q err=%v", model.calls, model.lastErr, err)
	if err != nil {
		t.Fatalf("localCompact failed: %v (calls=%d, lastErr=%s)", err, model.calls, model.lastErr)
	}
	if summary != "summary of the run" {
		t.Fatalf("summary=%q — expected a real model summary", summary)
	}
	if len(replacement) == 0 {
		t.Fatalf("empty replacement")
	}
	// The old implementation dropped one message per round-trip: 80+ calls, each
	// a real API request, and it aborted partway on a structural 400.
	if model.calls > 5 {
		t.Fatalf("localCompact needed %d provider round-trips to converge", model.calls)
	}
	if model.lastErr == "orphan" || model.lastErr == "first-not-user" {
		t.Fatalf("trimming produced a structurally invalid history: %s", model.lastErr)
	}
}

// Every intermediate trim must be a history the provider would accept, so a
// size retry never turns into a structural 400.
func TestTrimLadderIsAlwaysStructurallyValid(t *testing.T) {
	history := realisticAgentHistory(40)
	full := llm.EstimateMessages(history)
	for budget := full; budget > 0; budget /= 2 {
		trimmed := trimHistoryToFit(history, budget, llm.DefaultEstimator())
		if len(trimmed) == 0 {
			continue
		}
		model := &providerLikeLLM{limitTokens: 1 << 30}
		if _, err := model.Execute(context.Background(), trimmed, nil); err != nil {
			t.Fatalf("budget=%d produced invalid history: %v", budget, err)
		}
	}
}

// tenfoldEstimator counts ten times what the default estimator counts, so a
// test can make the session model's estimator disagree with the default one.
type tenfoldEstimator struct{}

func (tenfoldEstimator) Count(text string) int { return 10 * llm.DefaultEstimator().Count(text) }
func (tenfoldEstimator) Name() string          { return "tenfold" }

// recordingSummaryLLM answers every request with a summary and records how
// many messages each request carried.
type recordingSummaryLLM struct{ sizes []int }

func (r *recordingSummaryLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	r.sizes = append(r.sizes, len(messages))
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("summary of the trimmed history")})
	return &llm.Result{Message: &msg}, nil
}

// Whether the history fits the summary request is judged with the session
// model's estimator. A history that fits by the default estimate but not by
// the model's own is not sent as the conversation's request; it is trimmed to
// the budget and summarized on its own.
func TestLocalCompactBudgetsWithSessionEstimator(t *testing.T) {
	llm.ResetObservedForTest()
	t.Cleanup(llm.ResetObservedForTest)
	const provider, model = "test-provider", "budget-model"
	// The model is not in the catalog; an accepted 100k-token prompt gives it a
	// known window, and so a summary budget.
	llm.RecordSuccess(provider, model, 100_000, 0)
	ctx := context.Background()
	svc := Service{PrimaryModel: func(context.Context) (string, string) { return provider, model }}
	budget := svc.summaryInputBudget(ctx, nil, provider, model, "")
	if budget <= 0 {
		t.Fatalf("fixture: %s/%s has no summary budget", provider, model)
	}

	// A short opening request, then 50 turns sized so the default estimate is
	// about half the budget and the tenfold one about five times it.
	const turns = 50
	history := []llm.Message{llm.SystemMessage("system prompt"), llm.UserMessage(llm.Text("user request"))}
	body := budget * 4 / 2 / turns // bytes: rune/4 makes each turn budget/(2*turns) tokens
	for i := 0; i < turns; i++ {
		text := fmt.Sprintf("turn %d ", i) + strings.Repeat("x", body)
		if i%2 == 0 {
			history = append(history, llm.AssistantMessage([]llm.ContentPart{llm.Text(text)}))
		} else {
			history = append(history, llm.UserMessage(llm.Text(text)))
		}
	}
	if size := llm.EstimateMessagesWith(llm.DefaultEstimator(), history); size > budget {
		t.Fatalf("fixture: default estimate %d must fit the budget %d", size, budget)
	}
	tenfold := llm.EstimateMessagesWith(tenfoldEstimator{}, history)
	if tenfold <= budget {
		t.Fatalf("fixture: tenfold estimate %d must exceed the budget %d", tenfold, budget)
	}

	t.Cleanup(llm.SetEstimatorForTest(provider, model, tenfoldEstimator{}))
	conversationCalls := 0
	conversation := func(context.Context, llm.Message) (*llm.Result, error) {
		conversationCalls++
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("conversation summary")})
		return &llm.Result{Message: &msg}, nil
	}
	client := &recordingSummaryLLM{}
	replacement, result, err := svc.compactMessages(ctx, history, nil, "s1", "auto", "", client, conversation, false, svc.currentSummaryModel(ctx))
	if err != nil {
		t.Fatal(err)
	}
	if conversationCalls != 0 {
		t.Fatalf("the conversation's request was used %d times for a history that does not fit by the session estimator", conversationCalls)
	}
	if len(client.sizes) != 1 || client.sizes[0]-1 >= len(history) {
		t.Fatalf("summary requests carried %v messages (prompt included), want one request trimmed below the %d-message history", client.sizes, len(history))
	}
	if result.Summary != "summary of the trimmed history" || len(replacement) == 0 {
		t.Fatalf("result = %+v, replacement %d messages; want the trimmed request's summary", result, len(replacement))
	}
	// The card's numbers are in the same unit.
	if result.TokensBefore != tenfold {
		t.Fatalf("TokensBefore = %d, want the session estimator's %d", result.TokensBefore, tenfold)
	}
	if want := llm.EstimateMessagesWith(tenfoldEstimator{}, replacement); result.TokensAfter != want {
		t.Fatalf("TokensAfter = %d, want the session estimator's %d", result.TokensAfter, want)
	}
}

// trimHistoryToFit sizes the history with the estimator it is given: under an
// estimator that counts more, fewer groups fit the same budget.
func TestTrimHistoryToFitUsesGivenEstimator(t *testing.T) {
	history := realisticAgentHistory(40)
	budget := llm.EstimateMessagesWith(llm.DefaultEstimator(), history) / 2
	byDefault := trimHistoryToFit(history, budget, llm.DefaultEstimator())
	byTenfold := trimHistoryToFit(history, budget, tenfoldEstimator{})
	if len(byTenfold) == 0 || len(byTenfold) >= len(byDefault) {
		t.Fatalf("kept %d messages under the tenfold estimator and %d under the default, want 0 < tenfold < default",
			len(byTenfold), len(byDefault))
	}
	if size := llm.EstimateMessagesWith(tenfoldEstimator{}, byTenfold); size > budget {
		t.Fatalf("tenfold trim measures %d by its own estimator, over the budget %d", size, budget)
	}
}

// resetDuringSummaryLLM clears the context while the summary request is in
// flight, the way /clear lands on a compaction that is already summarizing.
type resetDuringSummaryLLM struct {
	store   *state.SessionStore
	summary string
}

func (f resetDuringSummaryLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	if _, err := f.store.SetSessionContextResetToLatest(ctx, "s1"); err != nil {
		return nil, err
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(f.summary)})
	return &llm.Result{Message: &msg}, nil
}

// TestCompactionDoesNotResurrectAClearedContext pins the boundary a /clear
// wins: a compaction that was already summarizing when the context was cleared
// commits no checkpoint, so the projection stays at the reset cursor instead of
// handing the model a summary of the history the user just cleared.
func TestCompactionDoesNotResurrectAClearedContext(t *testing.T) {
	ctx := context.Background()
	sess := newCompactTestStore(t)
	for i := 0; i < 3; i++ {
		if _, err := sess.Append(ctx, "s1", "user", "old question"); err != nil {
			t.Fatal(err)
		}
		if _, err := sess.Append(ctx, "s1", "assistant", "old answer"); err != nil {
			t.Fatal(err)
		}
	}
	sink := &recordingSink{}
	svc := Service{Sessions: sess, Events: sink, CompactLLM: func(context.Context) llm.LLM {
		return resetDuringSummaryLLM{store: sess, summary: "summary of the cleared history"}
	}}
	if _, err := svc.ManualCompactSession(ctx, "s1", "manual"); err == nil {
		t.Fatal("a compaction whose history was cleared must not report success")
	}
	if boundary, _, err := sess.LatestCompactBoundary(ctx, "s1"); err != nil || boundary != 0 {
		t.Fatalf("boundary = %d err=%v, want none: the cleared history must not come back as a checkpoint", boundary, err)
	}
	msgs, err := sess.ListTranscriptMessages(ctx, "s1", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 0 {
		texts := make([]string, 0, len(msgs))
		for _, m := range msgs {
			texts = append(texts, m.Role+":"+m.TextContent())
		}
		t.Fatalf("model context after the clear = %d messages, want none: %v", len(msgs), texts)
	}
	for _, evt := range sink.all() {
		if evt.Type == event.RunEventContextCompacted {
			t.Fatal("a refused checkpoint must not publish a completed compaction")
		}
	}
	if events := sink.all(); events[len(events)-1].Type != event.RunEventContextCompactError {
		t.Fatalf("last event = %s, want the compaction reported as failed", events[len(events)-1].Type)
	}
}

// clearOnSavingSink records every event a compaction publishes and clears the
// session's context when the first "saving" progress report arrives: the
// compaction has read the boundary and is about to open its write
// transaction. That is where a /clear lands in the race pinned below — after
// the compaction's last read of the reset cursor, before the boundary write.
type clearOnSavingSink struct {
	recordingSink
	store   *state.SessionStore
	cleared bool
	err     error
}

func (s *clearOnSavingSink) Publish(ctx context.Context, evt event.RunEvent) error {
	if !s.cleared && evt.Type == event.RunEventContextCompactProgress {
		var p event.ContextCompactProgressPayload
		if json.Unmarshal(evt.Payload, &p) == nil && p.Phase == event.CompactPhaseSaving {
			s.cleared = true
			_, s.err = s.store.SetSessionContextResetToLatest(ctx, "s1")
		}
	}
	return s.recordingSink.Publish(ctx, evt)
}

// TestCompactionRefusesAClearThatLandsAfterThePrecheck pins the window a
// reset check outside the write transaction leaves open: the clear lands
// after the compaction has read the reset cursor and before the boundary
// transaction opens, so that read saw the old cursor and the boundary would
// revive the cleared history. The sink above lands the clear exactly there,
// on the real code path; the check has to hold inside the transaction.
func TestCompactionRefusesAClearThatLandsAfterThePrecheck(t *testing.T) {
	ctx := context.Background()
	sess := newCompactTestStore(t)
	for i := 0; i < 3; i++ {
		if _, err := sess.Append(ctx, "s1", "user", "old question"); err != nil {
			t.Fatal(err)
		}
		if _, err := sess.Append(ctx, "s1", "assistant", "old answer"); err != nil {
			t.Fatal(err)
		}
	}
	sink := &clearOnSavingSink{store: sess}
	svc := Service{Sessions: sess, Events: sink, CompactLLM: func(context.Context) llm.LLM {
		return checkpointTestLLM{summary: "summary of the cleared history"}
	}}
	_, err := svc.ManualCompactSession(ctx, "s1", "manual")
	if sink.err != nil {
		t.Fatal(sink.err)
	}
	if !sink.cleared {
		t.Fatal("no saving progress report reached the sink: the clear never landed")
	}
	if !errors.Is(err, state.ErrContextResetDuringCompact) {
		t.Errorf("compaction error = %v, want ErrContextResetDuringCompact", err)
	}
	if boundary, _, err := sess.LatestCompactBoundary(ctx, "s1"); err != nil || boundary != 0 {
		t.Errorf("boundary = %d err=%v, want none: the cleared history must not come back as a checkpoint", boundary, err)
	}
	msgs, err := sess.ListTranscriptMessages(ctx, "s1", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 0 {
		texts := make([]string, 0, len(msgs))
		for _, m := range msgs {
			texts = append(texts, m.Role+":"+m.TextContent())
		}
		t.Errorf("model context after the clear = %d messages, want none: %v", len(msgs), texts)
	}
	events := sink.all()
	for _, evt := range events {
		if evt.Type == event.RunEventContextCompacted {
			t.Errorf("a refused checkpoint must not publish a completed compaction")
		}
	}
	if last := events[len(events)-1].Type; last != event.RunEventContextCompactError {
		t.Errorf("last event = %s, want the compaction reported as failed", last)
	}
}

// TestDownshiftSummaryIsSizedForTheModelItIsSentTo pins the downshift: the
// history was written for the previous, larger model, which summarizes it — so
// the summary request must be sized for that model's window, not trimmed to the
// smaller one the conversation runs on now. A request trimmed to the new
// model's budget drops history the old model could have read; one sized by the
// old window and sent to the new model is refused.
func TestDownshiftSummaryIsSizedForTheModelItIsSentTo(t *testing.T) {
	llm.ResetObservedForTest()
	t.Cleanup(llm.ResetObservedForTest)
	const oldProvider, oldModel = "oldprov", "old-model"
	const newProvider, newModel = "newprov", "new-model"
	// Neither model is in the catalog: an accepted prompt is what gives each
	// its window — 1M for the model that wrote the history, 200k for the one
	// the conversation switched to.
	llm.RecordSuccess(oldProvider, oldModel, 1_000_000, 0)
	llm.RecordSuccess(newProvider, newModel, 200_000, 0)
	ctx := context.Background()
	sess := newCompactTestStore(t)
	if _, err := sess.Append(ctx, "s1", "user", "history"); err != nil {
		t.Fatal(err)
	}
	// A history that fits the previous model's summary budget and not the new
	// model's: about 300k tokens, between (200k-50k)*0.85 and (1M-250k)*0.85.
	history := []llm.Message{llm.SystemMessage("system prompt"), llm.UserMessage(llm.Text("user request"))}
	for i := 0; i < 30; i++ {
		text := strings.Repeat("x", 40_000)
		if i%2 == 0 {
			history = append(history, llm.AssistantMessage([]llm.ContentPart{llm.Text(text)}))
		} else {
			history = append(history, llm.UserMessage(llm.Text(text)))
		}
	}
	full := llm.EstimateMessages(history)
	newBudget := (200_000 - 200_000/4) * 85 / 100
	oldBudget := (1_000_000 - 1_000_000/4) * 85 / 100
	if full <= newBudget || full > oldBudget {
		t.Fatalf("fixture: history = %d tokens, want it between the new budget %d and the old one %d", full, newBudget, oldBudget)
	}
	previous := &retryingCompactTestLLM{tokenBudget: 1 << 30}
	current := &retryingCompactTestLLM{tokenBudget: 1 << 30}
	svc := Service{
		Sessions:           sess,
		PrimaryModel:       func(context.Context) (string, string) { return newProvider, newModel },
		CompactLLM:         func(context.Context) llm.LLM { return current },
		CompactLLMForModel: func(string) llm.LLM { return previous },
		ModelProvider:      func(string) string { return oldProvider },
	}
	if _, err := svc.compactSession(ctx, "s1", history, "auto", "model_downshift", oldModel, false); err != nil {
		t.Fatal(err)
	}
	if len(current.sawTokens) != 0 {
		t.Fatalf("the current model was asked to summarize: %v", current.sawTokens)
	}
	if len(previous.sawTokens) != 1 {
		t.Fatalf("the previous model saw %d requests (%v), want the one summary request", len(previous.sawTokens), previous.sawTokens)
	}
	if sent := previous.sawTokens[0]; sent < full {
		t.Fatalf("the summary request carried %d tokens of a %d-token history: it was trimmed to the new model's budget %d, not the %d the model it was sent to can read", sent, full, newBudget, oldBudget)
	}
}

// TestConcurrentCompactionsPersistOneBoundary pins the race one layer up: two
// persistCheckpoint calls that both read "no boundary yet" each compute window
// 1, and only one may write it. The other returns the conflict, and the
// session keeps the winner's single boundary — one card on the timeline, and a
// boundary whose replacement history matches the transcript.
//
// The interleaving is forced rather than hoped for: the test holds SQLite's
// write lock while both compactions start, so each one reads the boundary (a
// read never waits for a writer in WAL) and then queues on the lock for its
// own write. Without that, two compactions that happen to run one after the
// other both commit legitimately — window 1 and then window 2.
func TestConcurrentCompactionsPersistOneBoundary(t *testing.T) {
	ctx := context.Background()
	sess, db := newCompactTestStoreWithDB(t)
	if _, err := sess.Append(ctx, "s1", "user", "history"); err != nil {
		t.Fatal(err)
	}
	svc := Service{Sessions: sess}
	replacement := []llm.Message{llm.UserMessage(llm.Text("retained user turn"))}
	result := Result{Trigger: "auto", Strategy: "local", Summary: "handoff"}

	coveredRowID, err := sess.LastTranscriptRowID(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}
	held, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 2)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	results := make([]Result, 2)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			started <- struct{}{}
			results[i], errs[i] = svc.persistCheckpoint(ctx, "s1", replacement, result, coveredRowID)
		}(i)
	}
	<-started
	<-started
	// Both have read the boundary and are queued on the write lock by now; the
	// wait is the margin for a goroutine that has only just been scheduled.
	time.Sleep(300 * time.Millisecond)
	if err := held.Rollback(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	won, moved := -1, 0
	for i, err := range errs {
		switch {
		case err == nil:
			if won >= 0 {
				t.Fatalf("both compactions committed a boundary: %v", errs)
			}
			won = i
		case errors.Is(err, state.ErrCompactBoundaryMoved):
			moved++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if won < 0 || moved != 1 {
		t.Fatalf("errs = %v, want one checkpoint and one ErrCompactBoundaryMoved", errs)
	}
	if results[won].WindowNumber != 1 || results[won].BoundaryID == "" {
		t.Fatalf("winner = %+v, want window 1 with its boundary id", results[won])
	}
	boundary, latest, err := sess.LatestCompactBoundary(ctx, "s1")
	if err != nil || boundary == 0 || latest.WindowNumber != 1 {
		t.Fatalf("boundary = %d %+v err=%v", boundary, latest, err)
	}
	all, err := sess.ListAllMessages(ctx, "s1", 0)
	if err != nil {
		t.Fatal(err)
	}
	checkpoints := 0
	for _, row := range all {
		if _, ok := state.ParseCompactBoundaryPart(row.PartsJSON); ok {
			checkpoints++
		}
	}
	if checkpoints != 1 {
		t.Fatalf("checkpoint rows = %d, want the single boundary that won", checkpoints)
	}
}

// The summary budget reads the row the conversation runs on when the caller
// supplies one: the pair alone knows no window here (no catalog entry), so the
// only answer comes from ModelHit (owner 2026-11-10, plan 283 Part E).
func TestSummaryBudgetReadsTheSessionsRow(t *testing.T) {
	svc := Service{PrimaryModel: func(context.Context) (string, string) {
		return "deepseek", "deepseek-not-in-any-catalog"
	}}
	if got := svc.summaryInputBudget(context.Background(), nil, "deepseek", "deepseek-not-in-any-catalog", ""); got != 0 {
		t.Fatalf("budget without a row = %d, want 0 for an unknown window", got)
	}
	svc.ModelHit = func(context.Context) (llm.Hit, bool) {
		return llm.Hit{ContextWindow: 64000}, true
	}
	if got := svc.summaryInputBudget(context.Background(), nil, "deepseek", "deepseek-not-in-any-catalog", ""); got <= 0 {
		t.Fatalf("budget with the row = %d, want a positive budget", got)
	}
}

// A summary request's output budget is bounded to the room left in the target
// model's effective window after its input, so a large configured max output
// cannot push input + max_tokens over the provider's context limit.
func TestSummaryRequestOutputRoomBound(t *testing.T) {
	llm.ResetObservedForTest()
	t.Cleanup(llm.ResetObservedForTest)
	const provider, model = "test-provider", "summary-room-model"
	t.Cleanup(llm.SetEstimatorForTest(provider, model, tenfoldEstimator{}))

	svc := Service{
		PrimaryModel: func(context.Context) (string, string) { return provider, model },
		ModelHit: func(context.Context) (llm.Hit, bool) {
			return llm.Hit{ContextWindow: 1000, DefaultMaxTokens: 384}, true
		},
	}
	messages := []llm.Message{llm.UserMessage(llm.Text(strings.Repeat("x", 300)))}
	target := summaryRequestModel{provider: provider, model: model}
	ctx := svc.withRequestOutputRoom(context.Background(), target, messages, nil)
	bound, ok := llm.RequestMaxTokens(ctx)
	if !ok {
		t.Fatal("summary request carries no output bound")
	}
	est := llm.EstimatorFor(provider, model)
	occ := llm.ProjectRequestTokensForRow(target.row, provider, model, est, "", messages, nil)
	if want := llm.RequestOutputRoom(1000, occ); bound != want {
		t.Fatalf("summary output bound = %d, want %d (window 1000, occupancy %d)", bound, want, occ)
	}
	if bound >= 384 {
		t.Fatalf("summary output bound = %d, want less than the 384 max output so input + max_tokens stays in the window", bound)
	}
}

// explicitActivationMessage is the shape of the runner's own message for a
// skill the person selected by name (pkg/run explicitSkillActivationMessage):
// a meta user message — ephemeral, so no stored row has it — whose lead
// paragraph ends at the first blank line and whose remainder is the block.
func explicitActivationMessage(name, block string) llm.Message {
	msg := llm.UserMessage(llm.Text(llm.ExplicitSkillActivationLead + name + "` skill for this request. " +
		"Its full instructions are included below; follow them for this turn.\n\n" + block))
	msg.IsMeta = true
	msg.Ephemeral = true
	return msg
}

// A skill the person selected by name — a turn opened with /<skill> …, or a
// steer carrying one — reaches the compactor in the runner's meta message,
// which the replacement otherwise drops with the rest of the history. It is
// kept exactly like a skill the model loaded through the skill tool: without
// it the rest of the turn runs without the instructions and nothing says so.
func TestPreservedSkillExplicitSelectionIsKept(t *testing.T) {
	ctx := context.Background()
	block := skillBlock("review", "/s/review/SKILL.md", "Review carefully.")
	history := append(realisticAgentHistory(3), explicitActivationMessage("review", block), llm.UserMessage(llm.Text("review it")))
	replacement, _, err := preservedSkillService(t).compactLiveMessages(ctx, history, "s1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	joined := joinedMessageText(replacement)
	if got := strings.Count(joined, "Review carefully."); got != 1 {
		t.Fatalf("Review carefully. appears %d times, want 1: %q", got, joined)
	}
	last := replacement[len(replacement)-1]
	if last.Role != llm.RoleUser || !last.IsMeta || !strings.HasPrefix(last.TextContent(), preservedSkillLead) {
		t.Fatalf("last message = %+v, want the meta user message opening with the lead", last)
	}
	if strings.Contains(joined, "The user selected the") {
		t.Fatalf("the lead paragraph was kept too; only the block is re-attached: %q", joined)
	}
	if _, err := (&providerLikeLLM{limitTokens: 1 << 20}).Execute(ctx, replacement, nil); err != nil {
		t.Fatalf("replacement is not a structurally valid request: %v", err)
	}
}

// The same skill from both sources is one copy, and the newest wins whichever
// produced it: the name is read from the block, not from how it arrived.
func TestPreservedSkillExplicitSelectionDedupesWithTheTool(t *testing.T) {
	ctx := context.Background()
	older := skillBlock("review", "/s/review/SKILL.md", "Review once.")
	newer := skillBlock("review", "/s/review/SKILL.md", "Review twice.")
	for _, tc := range []struct {
		name    string
		history []llm.Message
		keep    string
		drop    string
	}{
		{"the tool loaded it, then the person selected it",
			append(appendSkillActivation(realisticAgentHistory(2), "s1", older), explicitActivationMessage("review", newer)),
			"Review twice.", "Review once."},
		{"the person selected it, then the tool loaded it",
			appendSkillActivation(append(realisticAgentHistory(2), explicitActivationMessage("review", older)), "s1", newer),
			"Review twice.", "Review once."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replacement, _, err := preservedSkillService(t).compactLiveMessages(ctx, tc.history, "s1", false, nil)
			if err != nil {
				t.Fatal(err)
			}
			joined := joinedMessageText(replacement)
			if strings.Count(joined, tc.keep) != 1 || strings.Contains(joined, tc.drop) {
				t.Fatalf("kept %q and dropped %q not honored: %q", tc.keep, tc.drop, joined)
			}
		})
	}
}

// The lead alone makes nothing a skill: typed by the person it is their words
// (a message the person typed is never meta), and a meta message with the lead
// but no block carries nothing to keep.
func TestPreservedSkillExplicitSelectionNeedsTheRunnerAndABlock(t *testing.T) {
	ctx := context.Background()
	block := skillBlock("review", "/s/review/SKILL.md", "Review carefully.")
	typed := llm.UserMessage(llm.Text(llm.ExplicitSkillActivationLead + "review` skill for this request.\n\n" + block))
	hollow := llm.UserMessage(llm.Text(llm.ExplicitSkillActivationLead + "review` skill for this request."))
	hollow.IsMeta = true
	for _, tc := range []struct {
		name string
		msg  llm.Message
	}{
		{"typed by the person", typed},
		{"meta with the lead and no block", hollow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			history := append(realisticAgentHistory(2), tc.msg)
			replacement, _, err := preservedSkillService(t).compactLiveMessages(ctx, history, "s1", false, nil)
			if err != nil {
				t.Fatal(err)
			}
			joined := joinedMessageText(replacement)
			if strings.Contains(joined, preservedSkillLead) {
				t.Fatalf("a message that is not the runner's activation was kept as a skill: %q", joined)
			}
			// The person's own words stay what they are — a real user turn the
			// compaction retains verbatim — and are never re-attached as a skill.
			if tc.msg.IsMeta && strings.Contains(joined, "Review carefully.") {
				t.Fatalf("a lead with no block produced a skill: %q", joined)
			}
		})
	}
}
