package turn

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
)

type suggSink struct{ events chan event.RunEvent }

func (s suggSink) Publish(_ context.Context, evt event.RunEvent) error {
	select {
	case s.events <- evt:
	default:
	}
	return nil
}

// fakeBackoff is an in-memory SuggestionBackoffStore for tests: it records the
// global streak and a first-start time the grace period measures against.
type fakeBackoff struct {
	mu         sync.Mutex
	streak     int
	firstStart time.Time
}

func (f *fakeBackoff) Streak() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.streak
}
func (f *fakeBackoff) SetStreak(v int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.streak = v
}
func (f *fakeBackoff) FirstStart() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.firstStart
}

type suggHarness struct {
	g        *suggester
	calls    chan string
	events   chan event.RunEvent
	generate func(ctx context.Context, sessionID, runID string) (string, error)
}

func newSuggHarness(t *testing.T, surfaces []Surface, enabled bool) *suggHarness {
	t.Helper()
	h := &suggHarness{
		calls:  make(chan string, 256),
		events: make(chan event.RunEvent, 256),
	}
	h.generate = func(_ context.Context, sid, _ string) (string, error) {
		h.calls <- sid
		return "run the tests", nil
	}
	h.g = newSuggester(PromptSuggestionConfig{
		Generate: func(ctx context.Context, sid, rid string) (string, error) { return h.generate(ctx, sid, rid) },
		Events:   suggSink{events: h.events},
		Surfaces: surfaces,
		Enabled:  enabled,
	})
	return h
}

// withBackoff installs a fake store whose install is old enough to throttle and
// pins the clock, so the grace period and the throttle are deterministic.
func (h *suggHarness) withBackoff(t *testing.T, streak int, firstStart time.Time) *fakeBackoff {
	t.Helper()
	f := &fakeBackoff{streak: streak, firstStart: firstStart}
	h.g.cfg.Backoff = f
	h.g.cfg.now = func() time.Time { return time.Unix(2_000_000_000, 0) }
	return f
}

func (h *suggHarness) req() TurnRequest {
	return TurnRequest{SessionID: "s1", Origin: Origin{Surface: SurfaceTUI}, UserText: "something else"}
}

func waitCall(t *testing.T, ch chan string) string {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Generate call")
		return ""
	}
}

func waitEvent(t *testing.T, ch chan event.RunEvent, kind string) event.RunEvent {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case e := <-ch:
			if e.Type == kind {
				return e
			}
		case <-deadline:
			t.Fatalf("timed out waiting for event %s", kind)
			return event.RunEvent{}
		}
	}
}

func noCall(t *testing.T, ch chan string) {
	t.Helper()
	select {
	case v := <-ch:
		t.Fatalf("Generate called unexpectedly for %q", v)
	case <-time.After(50 * time.Millisecond):
	}
}

// ignoreOffer drives one full ignore: a turn ends and generates an offer, then
// the next submit carries different text, so the offer goes unused.
func (h *suggHarness) ignoreOffer(t *testing.T, runID string) {
	t.Helper()
	h.g.turnEnded(context.Background(), h.req(), runID)
	waitCall(t, h.calls)
	waitEvent(t, h.events, event.RunEventPromptSuggested)
	h.g.turnStarting(context.Background(), h.req()) // UserText != suggestion => ignore
}

// TestSuggestionSuppressedTurnsNeverGenerate pins the suppression gates: a
// subagent run, a batch/unattended turn, a disabled gate and an unlisted surface
// have no idle human composer, so no prediction is even attempted.
func TestSuggestionSuppressedTurnsNeverGenerate(t *testing.T) {
	variants := []struct {
		name string
		req  TurnRequest
	}{
		{"child", TurnRequest{SessionID: "s1", ParentRunID: "parent", Origin: Origin{Surface: SurfaceTUI}}},
		{"unattended", TurnRequest{SessionID: "s1", Unattended: true, Origin: Origin{Surface: SurfaceTUI}}},
		{"batch", TurnRequest{SessionID: "s1", BatchInput: &BatchTurnInput{}, Origin: Origin{Surface: SurfaceTUI}}},
		{"unlisted", TurnRequest{SessionID: "s1", Origin: Origin{Surface: SurfaceWebChat}}},
	}
	for _, v := range variants {
		h := newSuggHarness(t, []Surface{SurfaceTUI}, true)
		h.g.turnEnded(context.Background(), v.req, "r1")
		noCall(t, h.calls)
	}
	h := newSuggHarness(t, []Surface{SurfaceTUI}, false)
	h.g.turnEnded(context.Background(), h.req(), "r1")
	noCall(t, h.calls)
}

// TestSuggestionGeneratesAndPublishes checks the happy path: a completed turn
// forks a prediction and publishes it as a push-only prompt_suggested event.
func TestSuggestionGeneratesAndPublishes(t *testing.T) {
	h := newSuggHarness(t, []Surface{SurfaceTUI}, true)
	h.g.turnEnded(context.Background(), h.req(), "r1")
	waitCall(t, h.calls)
	e := waitEvent(t, h.events, event.RunEventPromptSuggested)
	if e.SessionID != "s1" || e.RunID != "r1" {
		t.Fatalf("event routing session=%q run=%q", e.SessionID, e.RunID)
	}
	if got := h.g.Current("s1"); got != "run the tests" {
		t.Fatalf("Current=%q want run the tests", got)
	}
}

// TestSuggestionUnusedStreakThrottles drives twenty ignores to the threshold:
// the global streak persists at 20 and generation drops to one turn in ten —
// not a hard pause, and no notice is ever published.
func TestSuggestionUnusedStreakThrottles(t *testing.T) {
	h := newSuggHarness(t, []Surface{SurfaceTUI}, true)
	f := h.withBackoff(t, 0, time.Unix(0, 0))
	for i := 0; i < 20; i++ {
		h.ignoreOffer(t, "r1")
	}
	if got := f.Streak(); got != 20 {
		t.Fatalf("global streak=%d want 20", got)
	}
	// Backoff active: eligibleTurns 0 generates; the submit clears the offer,
	// then the next nine turns skip (eligibleTurns 1..9).
	h.g.turnEnded(context.Background(), h.req(), "r2")
	waitCall(t, h.calls)
	waitEvent(t, h.events, event.RunEventPromptSuggested)
	h.g.turnStarting(context.Background(), h.req())
	for i := 0; i < 9; i++ {
		h.g.turnEnded(context.Background(), h.req(), "r2")
		noCall(t, h.calls)
	}
	// eligibleTurns 10 generates again: one in ten.
	h.g.turnEnded(context.Background(), h.req(), "r2")
	waitCall(t, h.calls)
	waitEvent(t, h.events, event.RunEventPromptSuggested)
	// The throttle is silent: only prompt_suggested ever reaches the sink.
	select {
	case e := <-h.events:
		t.Fatalf("unexpected event during throttle: %s", e.Type)
	case <-time.After(50 * time.Millisecond):
	}
}

// TestSuggestionAcceptResumesEveryTurn: submitting exactly the offered text is
// an acceptance — the global streak clears and every-turn generation resumes.
func TestSuggestionAcceptResumesEveryTurn(t *testing.T) {
	h := newSuggHarness(t, []Surface{SurfaceTUI}, true)
	f := h.withBackoff(t, 0, time.Unix(0, 0))
	for i := 0; i < 20; i++ {
		h.ignoreOffer(t, "r1")
	}
	if f.Streak() != 20 {
		t.Fatalf("streak=%d want 20 before accept", f.Streak())
	}
	// Re-offer so lastOffered is set, then submit it verbatim (case/space-folded).
	h.g.turnEnded(context.Background(), h.req(), "r2")
	waitCall(t, h.calls)
	waitEvent(t, h.events, event.RunEventPromptSuggested)
	accept := h.req()
	accept.UserText = "Run The Tests"
	h.g.turnStarting(context.Background(), accept)
	if got := f.Streak(); got != 0 {
		t.Fatalf("global streak after accept=%d want 0", got)
	}
	// Resumed: the next two turns both generate, no throttle.
	h.g.turnEnded(context.Background(), h.req(), "r3")
	waitCall(t, h.calls)
	waitEvent(t, h.events, event.RunEventPromptSuggested)
	h.g.turnStarting(context.Background(), h.req())
	h.g.turnEnded(context.Background(), h.req(), "r4")
	waitCall(t, h.calls)
	waitEvent(t, h.events, event.RunEventPromptSuggested)
}

// TestSuggestionTabAcceptResumes: taking the offer into the draft (Tab/Right)
// clears the backoff at accept time, before any submit.
func TestSuggestionTabAcceptResumes(t *testing.T) {
	h := newSuggHarness(t, []Surface{SurfaceTUI}, true)
	f := h.withBackoff(t, 20, time.Unix(0, 0))
	h.g.Accept("s1")
	if got := f.Streak(); got != 0 {
		t.Fatalf("global streak after Tab accept=%d want 0", got)
	}
	h.g.turnEnded(context.Background(), h.req(), "r1")
	waitCall(t, h.calls)
	waitEvent(t, h.events, event.RunEventPromptSuggested)
}

// TestSuggestionReEnableResumes: the config toggle path (bgi) clears the global
// streak and the session count, so re-enabling is a fresh start.
func TestSuggestionReEnableResumes(t *testing.T) {
	h := newSuggHarness(t, []Surface{SurfaceTUI}, true)
	f := h.withBackoff(t, 20, time.Unix(0, 0))
	h.g.setEnabled(false)
	h.g.setEnabled(true)
	if got := f.Streak(); got != 0 {
		t.Fatalf("global streak after re-enable=%d want 0", got)
	}
	h.g.turnEnded(context.Background(), h.req(), "r1")
	waitCall(t, h.calls)
	waitEvent(t, h.events, event.RunEventPromptSuggested)
}

// TestSuggestionEnvOverrideBypassesBackoff: FOREBRAIN_ENABLE_PROMPT_SUGGESTION=true
// forces the feature on regardless of the streak (CC's env bypass of v7r).
func TestSuggestionEnvOverrideBypassesBackoff(t *testing.T) {
	t.Setenv(suggestionEnvOverride, "true")
	h := newSuggHarness(t, []Surface{SurfaceTUI}, true)
	h.withBackoff(t, 20, time.Unix(0, 0))
	// Streak is 20 but the override lifts the throttle: every turn generates.
	for i := 0; i < 3; i++ {
		h.g.turnEnded(context.Background(), h.req(), "r1")
		waitCall(t, h.calls)
		waitEvent(t, h.events, event.RunEventPromptSuggested)
		h.g.turnStarting(context.Background(), h.req())
	}
}

// TestSuggestionGracePeriodBlocksBackoff: a fresh install (inside the 14-day
// grace) never throttles, even with the streak already at the threshold.
func TestSuggestionGracePeriodBlocksBackoff(t *testing.T) {
	h := newSuggHarness(t, []Surface{SurfaceTUI}, true)
	now := time.Unix(2_000_000_000, 0)
	// First start one day before now: well inside the grace period.
	h.withBackoff(t, 20, now.Add(-24*time.Hour))
	for i := 0; i < 3; i++ {
		h.g.turnEnded(context.Background(), h.req(), "r1")
		waitCall(t, h.calls)
		waitEvent(t, h.events, event.RunEventPromptSuggested)
		h.g.turnStarting(context.Background(), h.req())
	}
}

// TestSuggestionDismissHidesAndBlocks: typing dismisses the offer; a dismissed
// session neither shows nor regenerates until a new turn boundary.
func TestSuggestionDismissHidesAndBlocks(t *testing.T) {
	h := newSuggHarness(t, []Surface{SurfaceTUI}, true)
	h.g.turnEnded(context.Background(), h.req(), "r1")
	waitCall(t, h.calls)
	waitEvent(t, h.events, event.RunEventPromptSuggested)
	h.g.Dismiss("s1")
	if got := h.g.Current("s1"); got != "" {
		t.Fatalf("Current after dismiss=%q want empty", got)
	}
	h.g.turnEnded(context.Background(), h.req(), "r2")
	noCall(t, h.calls)
}

// TestSuggestionStaleGenerationDropped: a prediction that arrives after a newer
// turn boundary must not overwrite the newer state.
func TestSuggestionStaleGenerationDropped(t *testing.T) {
	h := newSuggHarness(t, []Surface{SurfaceTUI}, true)
	release := make(chan struct{})
	h.generate = func(_ context.Context, sid, _ string) (string, error) {
		h.calls <- sid
		<-release
		return "run the tests", nil
	}
	h.g.turnEnded(context.Background(), h.req(), "r1")
	waitCall(t, h.calls)
	h.g.turnStarting(context.Background(), h.req()) // bumps gen, invalidates r1
	close(release)
	select {
	case e := <-h.events:
		t.Fatalf("stale generation published %s", e.Type)
	case <-time.After(50 * time.Millisecond):
	}
	if got := h.g.Current("s1"); got != "" {
		t.Fatalf("stale generation set Current=%q", got)
	}
}

// TestSuggestionOutlivesTurnContext: the prediction starts once the turn has
// ended, and a surface may cancel its turn context the moment the turn loop
// returns — the terminal does, in executeComposerSubmission. That cancellation
// must not reach the generation, or every offer dies before the model answers.
func TestSuggestionOutlivesTurnContext(t *testing.T) {
	h := newSuggHarness(t, []Surface{SurfaceTUI}, true)
	turnCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelled := make(chan struct{})
	seen := make(chan error, 1)
	h.generate = func(ctx context.Context, sid, _ string) (string, error) {
		h.calls <- sid
		<-cancelled
		seen <- ctx.Err()
		return "run the tests", nil
	}
	h.g.turnEnded(turnCtx, h.req(), "r1")
	waitCall(t, h.calls)
	cancel() // the turn loop returned: its context is gone
	close(cancelled)
	if err := <-seen; err != nil {
		t.Fatalf("generation inherited the turn's cancellation: %v", err)
	}
	waitEvent(t, h.events, event.RunEventPromptSuggested)
	if got := h.g.Current("s1"); got != "run the tests" {
		t.Fatalf("Current=%q want run the tests", got)
	}
}

// warnCapture collects the warning-level records the default logger emits, so
// a test can assert on the log a failure leaves behind.
type warnCapture struct {
	recs chan slog.Record
}

func (h *warnCapture) Enabled(_ context.Context, level slog.Level) bool {
	return level >= slog.LevelWarn
}

func (h *warnCapture) Handle(_ context.Context, r slog.Record) error {
	select {
	case h.recs <- r:
	default:
	}
	return nil
}

func (h *warnCapture) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *warnCapture) WithGroup(string) slog.Handler      { return h }

// attrValue reads one attribute of a record as a string.
func attrValue(r slog.Record, key string) string {
	out := ""
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == key {
			out = a.Value.String()
			return false
		}
		return true
	})
	return out
}

// TestSuggestionFailureIsLogged: a failed prediction used to vanish — the
// offer simply never appeared and the reader could not tell a silent model
// from a broken one. The failure must leave exactly one warning naming the
// session and the run, and must publish nothing.
func TestSuggestionFailureIsLogged(t *testing.T) {
	h := newSuggHarness(t, []Surface{SurfaceTUI}, true)
	h.generate = func(_ context.Context, sid, _ string) (string, error) {
		h.calls <- sid
		return "", errors.New("boom")
	}

	logs := &warnCapture{recs: make(chan slog.Record, 16)}
	previous := slog.Default()
	slog.SetDefault(slog.New(logs))
	t.Cleanup(func() { slog.SetDefault(previous) })

	h.g.turnEnded(context.Background(), h.req(), "r1")
	waitCall(t, h.calls)

	var rec slog.Record
	select {
	case rec = <-logs.recs:
	case <-time.After(2 * time.Second):
		t.Fatal("no warning logged for the failed suggestion")
	}
	if rec.Level != slog.LevelWarn {
		t.Fatalf("warning level = %v, want warn", rec.Level)
	}
	if rec.Message != "prompt suggestion failed" {
		t.Fatalf("warning message = %q, want %q", rec.Message, "prompt suggestion failed")
	}
	if got := attrValue(rec, "err"); !strings.Contains(got, "boom") {
		t.Fatalf("warning err attribute = %q, want it to mention boom", got)
	}
	if got := attrValue(rec, "session"); got != "s1" {
		t.Fatalf("warning session attribute = %q, want s1", got)
	}
	if got := attrValue(rec, "run"); got != "r1" {
		t.Fatalf("warning run attribute = %q, want r1", got)
	}
	// Exactly one warning: the failure is logged once, not once per reader.
	select {
	case extra := <-logs.recs:
		t.Fatalf("unexpected second warning: %q", extra.Message)
	case <-time.After(50 * time.Millisecond):
	}
	// A failed generation publishes nothing.
	select {
	case e := <-h.events:
		t.Fatalf("unexpected event %s after a failed generation", e.Type)
	case <-time.After(50 * time.Millisecond):
	}
}
