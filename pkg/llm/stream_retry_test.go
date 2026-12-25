package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"testing"
	"time"
)

// streamRetryRecorder collects what the retry loop announced on the sink.
type streamRetryRecorder struct {
	retries []TransportRetry
	notices []ResponseNotice
}

func (r *streamRetryRecorder) cleared() int {
	n := 0
	for _, tr := range r.retries {
		if tr.Cleared {
			n++
		}
	}
	return n
}

func (r *streamRetryRecorder) live() []TransportRetry {
	var out []TransportRetry
	for _, tr := range r.retries {
		if !tr.Cleared {
			out = append(out, tr)
		}
	}
	return out
}

func (r *streamRetryRecorder) droppedThinking() int {
	n := 0
	for _, tr := range r.retries {
		if tr.DropFinishedThinking {
			n++
		}
	}
	return n
}

// scriptedStreamLLM runs one scripted attempt per Execute call, recording
// what the attempt's context carried.
type scriptedStreamLLM struct {
	attempts       []func(ctx context.Context) (*Result, error)
	calls          int
	nonStreaming   []bool
	progressAtCall []StreamProgressKind
}

func (s *scriptedStreamLLM) Execute(ctx context.Context, messages []Message, tools []*Tool) (*Result, error) {
	call := s.calls
	s.calls++
	s.nonStreaming = append(s.nonStreaming, NonStreamingRequestFrom(ctx))
	kind := ProgressNothing
	if p := StreamProgressFrom(ctx); p != nil {
		kind = p.Snapshot().Kind
	}
	s.progressAtCall = append(s.progressAtCall, kind)
	if call >= len(s.attempts) {
		return nil, errors.New("script exhausted")
	}
	return s.attempts[call](ctx)
}

// runStreamRetry drives one streamRetry Execute over the scripted attempts.
func runStreamRetry(t *testing.T, maxRetries int, attempts ...func(ctx context.Context) (*Result, error)) (*Result, error, *scriptedStreamLLM, *streamRetryRecorder) {
	t.Helper()
	rec := &streamRetryRecorder{}
	sink := &StreamSink{
		OnDelta:          func(string) {},
		OnReasoningDelta: func(string) {},
		OnReasoningDone:  func() {},
		OnTextBlockDone:  func() {},
		OnToolCallReady:  func(ToolCall) {},
		OnMessageStop:    func() {},
		OnTransportRetry: func(tr TransportRetry) { rec.retries = append(rec.retries, tr) },
		OnResponseNotice: func(n ResponseNotice) { rec.notices = append(rec.notices, n) },
	}
	ctx, _ := WithStreamProgress(WithStreamSink(context.Background(), sink))
	inner := &scriptedStreamLLM{attempts: attempts}
	mw := NewStreamRetry(maxRetries, WithInitialBackoff(0), WithRetryNotify(func(ctx context.Context, tr TransportRetry) {
		if s := StreamSinkFrom(ctx); s != nil && s.OnTransportRetry != nil {
			s.OnTransportRetry(tr)
		}
	}))
	result, err := Use(inner, mw).Execute(ctx, []Message{UserMessage(Text("hi"))}, nil)
	return result, err, inner, rec
}

func connDropped() error {
	return &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}
}

// dnsLookupMiss is the error the owner saw in the TUI: the Go HTTP client's
// Post wrapping the dial's DNS lookup miss.
func dnsLookupMiss(host string) error {
	return &url.Error{
		Op:  "Post",
		URL: "https://" + host + "/chat/completions",
		Err: &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}},
	}
}

func okResult(text string) (*Result, error) {
	msg := AssistantMessage([]ContentPart{Text(text)})
	return &Result{Message: &msg}, nil
}

func streamFire(ctx context.Context, fire func(sink *StreamSink)) {
	if sink := StreamSinkFrom(ctx); sink != nil {
		fire(sink)
	}
}

// Thinking turned into answer text, then the connection dropped: the answer
// that happened is finished, never re-sent.
func TestStreamRetryKeepsPartialAfterThinkingAndText(t *testing.T) {
	result, err, inner, rec := runStreamRetry(t, 10, func(ctx context.Context) (*Result, error) {
		streamFire(ctx, func(sink *StreamSink) {
			sink.OnReasoningDelta("thinking")
			sink.OnDelta("answer text")
		})
		return nil, connDropped()
	})
	var partial *PartialResponseError
	if !errors.As(err, &partial) {
		t.Fatalf("error = %v, want a PartialResponseError", err)
	}
	if partial.Complete || partial.Failed {
		t.Fatalf("partial = complete:%v failed:%v, want plain keep-partial", partial.Complete, partial.Failed)
	}
	if partial.Cause != CauseConnectionLost {
		t.Fatalf("cause = %q, want connection_lost", partial.Cause)
	}
	if inner.calls != 1 {
		t.Fatalf("inner calls = %d, want 1 (no resend)", inner.calls)
	}
	if rec.cleared() != 1 || rec.droppedThinking() != 0 {
		t.Fatalf("notices = %+v, want exactly one Cleared without DropFinishedThinking", rec.retries)
	}
	if result != nil {
		t.Fatalf("result = %#v, want nil", result)
	}
}

// Only answer text was streaming when the connection dropped: the request is
// re-sent, and the second attempt succeeds.
func TestStreamFailureWithOnlyTextIsResent(t *testing.T) {
	result, err, inner, rec := runStreamRetry(t, 10,
		func(ctx context.Context) (*Result, error) {
			streamFire(ctx, func(sink *StreamSink) { sink.OnDelta("partial an") })
			return nil, connDropped()
		},
		func(ctx context.Context) (*Result, error) { return okResult("Worked for the resend") },
	)
	if err != nil {
		t.Fatalf("Execute error = %v, want success on the second attempt", err)
	}
	if result == nil || result.Message.TextContent() != "Worked for the resend" {
		t.Fatalf("result = %#v, want the second attempt's answer", result)
	}
	if inner.calls != 2 {
		t.Fatalf("inner calls = %d, want 2", inner.calls)
	}
	if live := rec.live(); len(live) != 1 || live[0].Retry != 1 || live[0].Total != 10 {
		t.Fatalf("non-Cleared notices = %+v, want one retry 1/10", rec.live())
	}
	// The resend began from no progress.
	if inner.progressAtCall[1] != ProgressNothing {
		t.Fatalf("second attempt progress = %v, want Nothing (reset before the resend)", inner.progressAtCall[1])
	}
}

// The resend answers with a tool call alone, so no delta ever arrives: the
// retry is over at that call's response start, while the response is still
// streaming — not when it returns.
func TestStreamRetryResendThatAnswersWithACallClearsAtTheCall(t *testing.T) {
	rec := &streamRetryRecorder{}
	clearedAtCall := -1
	sink := &StreamSink{
		OnDelta:          func(string) {},
		OnToolCallReady:  func(ToolCall) {},
		OnMessageStop:    func() {},
		OnTransportRetry: func(tr TransportRetry) { rec.retries = append(rec.retries, tr) },
	}
	ctx, _ := WithStreamProgress(WithStreamSink(context.Background(), sink))
	inner := &scriptedStreamLLM{attempts: []func(ctx context.Context) (*Result, error){
		func(ctx context.Context) (*Result, error) {
			streamFire(ctx, func(sink *StreamSink) { sink.OnDelta("partial an") })
			return nil, connDropped()
		},
		func(ctx context.Context) (*Result, error) {
			call := ToolCall{ID: "call_1", Type: ToolTypeFunction, Function: FunctionCall{Name: "shell", Arguments: "{}"}}
			streamFire(ctx, func(sink *StreamSink) {
				sink.OnResponseStarted()
				clearedAtCall = rec.cleared()
				sink.OnToolCallReady(call)
				sink.OnMessageStop()
			})
			msg := AssistantMessage(nil, call)
			return &Result{Message: &msg}, nil
		},
	}}
	mw := NewStreamRetry(10, WithInitialBackoff(0), WithRetryNotify(func(ctx context.Context, tr TransportRetry) {
		if s := StreamSinkFrom(ctx); s != nil && s.OnTransportRetry != nil {
			s.OnTransportRetry(tr)
		}
	}))
	_, err := Use(inner, mw).Execute(ctx, []Message{UserMessage(Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute error = %v, want success on the second attempt", err)
	}
	if inner.calls != 2 {
		t.Fatalf("inner calls = %d, want 2", inner.calls)
	}
	if clearedAtCall != 1 {
		t.Fatalf("Cleared notices when the resend's call started = %d, want 1", clearedAtCall)
	}
	if rec.cleared() != 1 {
		t.Fatalf("notices = %+v, want exactly one Cleared", rec.retries)
	}
}

// Only thinking finished, every time: two silent resends withdraw the
// finished thinking; past them the budget pays for announced retries, 1/2 and
// 2/2, each withdrawing it too; only then does the turn finish from nothing.
func TestThinkingOnlyFailureRetriesSilentlyThenAnnouncedUntilTheCapThenEnds(t *testing.T) {
	attempt := func(ctx context.Context) (*Result, error) {
		streamFire(ctx, func(sink *StreamSink) {
			sink.OnReasoningDelta("thinking")
			sink.OnReasoningDone()
		})
		return nil, connDropped()
	}
	err, inner, rec := runFastStreamRetry(t, 2, attempt, attempt, attempt, attempt, attempt)
	var partial *PartialResponseError
	if !errors.As(err, &partial) {
		t.Fatalf("error = %v, want a PartialResponseError", err)
	}
	if partial.Complete || partial.Failed {
		t.Fatalf("partial = complete:%v failed:%v, want keep-partial", partial.Complete, partial.Failed)
	}
	if inner.calls != 5 {
		t.Fatalf("inner calls = %d, want 1 + 2 silent resends + 2 announced retries", inner.calls)
	}
	live := rec.live()
	if len(live) != 2 || live[0].Retry != 1 || live[1].Retry != 2 || live[1].Total != 2 {
		t.Fatalf("announced retries = %+v, want 1/2 then 2/2 after the silent resends", live)
	}
	// Every resend withdraws the finished thinking: the two silent ones'
	// Cleared notices and the two announcements.
	if rec.droppedThinking() != 4 {
		t.Fatalf("DropFinishedThinking notices = %d, want 4", rec.droppedThinking())
	}
}

// A truncation twice in a row falls back to a non-streaming resend, and the
// fallback warning is shown once per process.
func TestTruncatedTwiceFallsBackToNonStreaming(t *testing.T) {
	truncated := func(ctx context.Context) (*Result, error) {
		streamFire(ctx, func(sink *StreamSink) { sink.OnDelta("partial an") })
		return nil, ErrStreamTruncated
	}
	result, err, inner, rec := runStreamRetry(t, 10,
		truncated, truncated,
		func(ctx context.Context) (*Result, error) { return okResult("after fallback") },
	)
	if err != nil {
		t.Fatalf("Execute error = %v, want the non-streaming attempt to succeed", err)
	}
	if result == nil || result.Message.TextContent() != "after fallback" {
		t.Fatalf("result = %#v, want the non-streaming answer", result)
	}
	if inner.calls != 3 || !inner.nonStreaming[2] {
		t.Fatalf("calls = %d nonStreaming = %v, want the third attempt non-streaming", inner.calls, inner.nonStreaming)
	}
	fallbacks := 0
	for _, n := range rec.notices {
		if n.Kind == ResponseNoticeStreamingFallback {
			fallbacks++
		}
	}
	if fallbacks != 1 {
		t.Fatalf("streaming_fallback notices = %d, want exactly 1", fallbacks)
	}

	// The same scenario again in the same process stays quiet.
	_, _, _, rec2 := runStreamRetry(t, 10,
		truncated, truncated,
		func(ctx context.Context) (*Result, error) { return okResult("after fallback") },
	)
	for _, n := range rec2.notices {
		if n.Kind == ResponseNoticeStreamingFallback {
			t.Fatal("the streaming fallback warning fired a second time in the same process")
		}
	}
}

// A stream that closed before any event is re-sent without streaming on the
// very next attempt.
func TestStreamNoEventsFallsBackToNonStreamingImmediately(t *testing.T) {
	result, err, inner, _ := runStreamRetry(t, 10,
		func(ctx context.Context) (*Result, error) {
			return nil, ErrStreamNoEvents
		},
		func(ctx context.Context) (*Result, error) { return okResult("after fallback") },
	)
	if err != nil {
		t.Fatalf("Execute error = %v", err)
	}
	if result == nil || result.Message.TextContent() != "after fallback" {
		t.Fatalf("result = %#v", result)
	}
	if inner.calls != 2 || !inner.nonStreaming[1] {
		t.Fatalf("calls = %d nonStreaming = %v, want the second attempt non-streaming", inner.calls, inner.nonStreaming)
	}
}

func TestRequestLevelStatusesAtNothing(t *testing.T) {
	t.Run("503 retries", func(t *testing.T) {
		srvErr := func(ctx context.Context) (*Result, error) {
			return nil, &APIError{StatusCode: http.StatusServiceUnavailable, Message: "try later"}
		}
		_, err, inner, rec := runStreamRetry(t, 10, srvErr, func(ctx context.Context) (*Result, error) { return okResult("ok") })
		if err != nil {
			t.Fatalf("Execute error = %v", err)
		}
		if inner.calls != 2 {
			t.Fatalf("inner calls = %d, want 2", inner.calls)
		}
		if live := rec.live(); len(live) != 1 || live[0].Status != http.StatusServiceUnavailable {
			t.Fatalf("non-Cleared notices = %+v, want one 503 retry", rec.live())
		}
	})
	t.Run("404 falls back without streaming", func(t *testing.T) {
		_, err, inner, _ := runStreamRetry(t, 10,
			func(ctx context.Context) (*Result, error) {
				return nil, &APIError{StatusCode: http.StatusNotFound, Message: "no such model"}
			},
			func(ctx context.Context) (*Result, error) { return okResult("ok") },
		)
		if err != nil {
			t.Fatalf("Execute error = %v", err)
		}
		if inner.calls != 2 || !inner.nonStreaming[1] {
			t.Fatalf("calls = %d nonStreaming = %v, want the second attempt non-streaming", inner.calls, inner.nonStreaming)
		}
	})
	t.Run("400 is returned untouched", func(t *testing.T) {
		bad := &APIError{StatusCode: http.StatusBadRequest, Message: "unexpected role"}
		_, err, inner, _ := runStreamRetry(t, 10, func(ctx context.Context) (*Result, error) { return nil, bad })
		if !errors.Is(err, bad) || errors.As(err, &bad) == false {
			t.Fatalf("error = %v, want the original 400", err)
		}
		if inner.calls != 1 {
			t.Fatalf("inner calls = %d, want 1", inner.calls)
		}
	})
	t.Run("529 is returned untouched", func(t *testing.T) {
		overloaded := &APIError{StatusCode: 529, Message: "overloaded"}
		_, err, inner, _ := runStreamRetry(t, 10, func(ctx context.Context) (*Result, error) { return nil, overloaded })
		var got *APIError
		if !errors.As(err, &got) || got.StatusCode != 529 {
			t.Fatalf("error = %v, want the original 529", err)
		}
		if inner.calls != 1 {
			t.Fatalf("inner calls = %d, want 1", inner.calls)
		}
	})
}

// Output that arrived, then a request-level rejection: the text stays and the
// turn's error is the provider's own.
func TestBadRequestAfterOutputFailsButKeepsTheText(t *testing.T) {
	bad := &APIError{StatusCode: http.StatusBadRequest, Message: "unexpected role"}
	_, err, _, rec := runStreamRetry(t, 10, func(ctx context.Context) (*Result, error) {
		streamFire(ctx, func(sink *StreamSink) {
			sink.OnDelta("the answer that arrived")
			sink.OnTextBlockDone()
		})
		return nil, bad
	})
	var partial *PartialResponseError
	if !errors.As(err, &partial) || !partial.Failed {
		t.Fatalf("error = %v, want a failed PartialResponseError", err)
	}
	if !errors.Is(partial.Err, bad) {
		t.Fatalf("partial.Err = %v, want the original 400", partial.Err)
	}
	if len(rec.notices) != 0 {
		t.Fatalf("notices = %+v, want none (the error itself is the notice)", rec.notices)
	}
}

// The response had fully arrived before the connection dropped: it finishes
// as a success, with no notice.
func TestCompleteResponseSurvivesAConnectionError(t *testing.T) {
	_, err, inner, rec := runStreamRetry(t, 10, func(ctx context.Context) (*Result, error) {
		streamFire(ctx, func(sink *StreamSink) {
			sink.OnDelta("complete answer")
			sink.OnTextBlockDone()
			sink.OnMessageStop()
		})
		return nil, connDropped()
	})
	var partial *PartialResponseError
	if !errors.As(err, &partial) || !partial.Complete {
		t.Fatalf("error = %v, want a complete PartialResponseError", err)
	}
	if inner.calls != 1 {
		t.Fatalf("inner calls = %d, want 1", inner.calls)
	}
	if len(rec.notices) != 0 {
		t.Fatalf("notices = %+v, want none", rec.notices)
	}
}

// Cancellation is returned exactly as it arrived, even when a tool call had
// already been dispatched.
func TestStreamRetryCancellationIsReturnedAsIs(t *testing.T) {
	sink := &StreamSink{
		OnDelta:          func(string) {},
		OnReasoningDelta: func(string) {},
		OnTextBlockDone:  func() {},
		OnToolCallReady:  func(ToolCall) {},
		OnMessageStop:    func() {},
	}
	base, cancel := context.WithCancel(context.Background())
	ctx, _ := WithStreamProgress(WithStreamSink(base, sink))
	inner := &scriptedStreamLLM{attempts: []func(ctx context.Context) (*Result, error){func(ctx context.Context) (*Result, error) {
		streamFire(ctx, func(sink *StreamSink) {
			sink.OnDelta("started answering")
			sink.OnTextBlockDone()
		})
		if p := StreamProgressFrom(ctx); p != nil {
			p.MarkToolDispatched()
		}
		cancel()
		return nil, context.Canceled
	}}}
	mw := NewStreamRetry(10, WithRetryNotify(func(ctx context.Context, tr TransportRetry) {
		if s := StreamSinkFrom(ctx); s != nil && s.OnTransportRetry != nil {
			s.OnTransportRetry(tr)
		}
	}))
	_, err := Use(inner, mw).Execute(ctx, []Message{UserMessage(Text("hi"))}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want the cancellation as it arrived", err)
	}
	if IsPartialResponse(err) {
		t.Fatal("cancellation must not be wrapped as a partial response")
	}
	var exhausted *MaxAttemptsExceededError
	if errors.As(err, &exhausted) {
		t.Fatal("cancellation must not be wrapped as exhaustion")
	}
}

// runFastStreamRetry is runStreamRetry with no back-off, for scripts long
// enough that the real back-off would dominate the test.
func runFastStreamRetry(t *testing.T, maxRetries int, attempts ...func(ctx context.Context) (*Result, error)) (error, *scriptedStreamLLM, *streamRetryRecorder) {
	t.Helper()
	rec := &streamRetryRecorder{}
	sink := &StreamSink{
		OnDelta:          func(string) {},
		OnReasoningDelta: func(string) {},
		OnReasoningDone:  func() {},
		OnTextBlockDone:  func() {},
		OnToolCallReady:  func(ToolCall) {},
		OnMessageStop:    func() {},
		OnTransportRetry: func(tr TransportRetry) { rec.retries = append(rec.retries, tr) },
		OnResponseNotice: func(n ResponseNotice) { rec.notices = append(rec.notices, n) },
	}
	ctx, _ := WithStreamProgress(WithStreamSink(context.Background(), sink))
	inner := &scriptedStreamLLM{attempts: attempts}
	mw := NewStreamRetry(maxRetries, WithInitialBackoff(0),
		WithRetryNotify(func(ctx context.Context, tr TransportRetry) {
			if s := StreamSinkFrom(ctx); s != nil && s.OnTransportRetry != nil {
				s.OnTransportRetry(tr)
			}
		}))
	_, err := Use(inner, mw).Execute(ctx, []Message{UserMessage(Text("hi"))}, nil)
	return err, inner, rec
}

// The outage from the field: every dial times out, the two errors net's
// connect race hands back interleaved. Each is a dropped connection, so the
// retries are announced 1..N with nothing silent in between, the budget runs
// out at N/N, the one non-streaming attempt follows, and the give-up counts
// the N retries the last retry line showed.
func TestDialTimeoutsRetryAsAnnouncedStreamsUntilTheCap(t *testing.T) {
	const maxRetries = 10
	shapes := []error{
		realDialTimeout(t),
		&url.Error{Op: "Post", URL: "https://api.example/v1/chat/completions",
			Err: &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}},
	}
	var attempts []func(ctx context.Context) (*Result, error)
	for i := range maxRetries + 2 {
		err := shapes[i%2]
		attempts = append(attempts, func(context.Context) (*Result, error) { return nil, err })
	}
	err, inner, rec := runFastStreamRetry(t, maxRetries, attempts...)

	live := rec.live()
	if len(live) != maxRetries {
		t.Fatalf("announced retries = %+v, want %d", live, maxRetries)
	}
	for i, tr := range live {
		if tr.Retry != i+1 || tr.Total != maxRetries {
			t.Fatalf("announcement %d = %d/%d, want %d/%d", i, tr.Retry, tr.Total, i+1, maxRetries)
		}
	}
	if inner.calls != maxRetries+2 {
		t.Fatalf("inner calls = %d, want %d (first + %d streaming retries + 1 non-streaming)", inner.calls, maxRetries+2, maxRetries)
	}
	for i, ns := range inner.nonStreaming {
		if ns != (i == maxRetries+1) {
			t.Fatalf("nonStreaming per call = %v, want only the last call without streaming", inner.nonStreaming)
		}
	}
	var exhausted *MaxAttemptsExceededError
	if !errors.As(err, &exhausted) || exhausted.Attempts-1 != maxRetries {
		t.Fatalf("error = %v, want exhaustion after %d retries", err, maxRetries)
	}
}

// A give-up before the cap counts the retries the lines announced — the
// number the last one showed — never the cap it did not reach, and never the
// silent non-streaming resend that followed.
func TestEarlyGiveUpCountsTheAnnouncedRetriesNotTheCap(t *testing.T) {
	drop := func(context.Context) (*Result, error) { return nil, connDropped() }
	odd := func(context.Context) (*Result, error) { return nil, errors.New("unclassified failure") }
	err, inner, rec := runFastStreamRetry(t, 10, drop, odd, odd)

	if live := rec.live(); len(live) != 1 || live[0].Retry != 1 || live[0].Total != 10 {
		t.Fatalf("announced retries = %+v, want retry 1/10 alone", live)
	}
	if inner.calls != 3 || !inner.nonStreaming[2] {
		t.Fatalf("calls = %d nonStreaming = %v, want 3 with the last one non-streaming", inner.calls, inner.nonStreaming)
	}
	var exhausted *MaxAttemptsExceededError
	if !errors.As(err, &exhausted) || exhausted.Attempts != 2 {
		t.Fatalf("error = %v, want a give-up after the 1 announced retry", err)
	}
}

// Silent resends are not charged to the budget: a stalled first attempt is
// re-sent with no line, and the retries that follow are still announced 1/2,
// 2/2 with no gap; only then does the one non-streaming attempt go out.
func TestSilentResendsLeaveTheBudgetToTheAnnouncedRetries(t *testing.T) {
	stall := func(context.Context) (*Result, error) {
		return nil, &StreamStallError{Headers: true, After: time.Second}
	}
	drop := func(context.Context) (*Result, error) { return nil, connDropped() }
	err, inner, rec := runFastStreamRetry(t, 2, stall, drop, drop, drop, drop)

	live := rec.live()
	if len(live) != 2 || live[0].Retry != 1 || live[1].Retry != 2 || live[1].Total != 2 {
		t.Fatalf("announced retries = %+v, want 1/2 then 2/2", live)
	}
	if inner.calls != 5 || !inner.nonStreaming[4] {
		t.Fatalf("calls = %d nonStreaming = %v, want stall + silent resend + 2 announced retries + 1 non-streaming", inner.calls, inner.nonStreaming)
	}
	var exhausted *MaxAttemptsExceededError
	if !errors.As(err, &exhausted) || exhausted.Attempts != 3 {
		t.Fatalf("error = %v, want a give-up after the 2 announced retries", err)
	}
}

// The field case behind the rule: a stall is re-sent silently, the second
// stall goes out once without streaming, and that attempt times out. The
// table's silent fallbacks are spent, but the budget is not — every later
// stall is an announced retry, 1/3 through 3/3, and only then does the loop
// give up, after 3.
func TestStallsPastTheSilentFallbacksRetryAnnouncedUntilTheCap(t *testing.T) {
	stall := func(context.Context) (*Result, error) {
		return nil, &StreamStallError{Headers: true, After: time.Second}
	}
	nonStreamingTimeout := func(context.Context) (*Result, error) { return nil, fmt.Errorf("deepseek: %w", ErrNonStreamingTimeout) }
	err, inner, rec := runFastStreamRetry(t, 3, stall, stall, nonStreamingTimeout, stall, stall, stall)

	live := rec.live()
	if len(live) != 3 {
		t.Fatalf("announced retries = %+v, want 1/3, 2/3, 3/3", live)
	}
	for i, tr := range live {
		if tr.Retry != i+1 || tr.Total != 3 {
			t.Fatalf("announcement %d = %d/%d, want %d/3", i, tr.Retry, tr.Total, i+1)
		}
	}
	want := []bool{false, false, true, false, false, false}
	if inner.calls != len(want) || !reflect.DeepEqual(inner.nonStreaming, want) {
		t.Fatalf("calls = %d nonStreaming = %v, want %v", inner.calls, inner.nonStreaming, want)
	}
	var exhausted *MaxAttemptsExceededError
	if !errors.As(err, &exhausted) || exhausted.Attempts != 4 {
		t.Fatalf("error = %v, want a give-up after the 3 announced retries", err)
	}
}

// After thinking finished, a server error is re-sent silently twice; past
// that the budget still pays for announced retries, each withdrawing the
// dead attempt's finished thinking, until N/N.
func TestThinkingOnlyServerErrorPastTheSilentResendsRetriesAnnounced(t *testing.T) {
	attempt := func(ctx context.Context) (*Result, error) {
		streamFire(ctx, func(sink *StreamSink) {
			sink.OnReasoningDelta("thinking")
			sink.OnReasoningDone()
		})
		return nil, &APIError{Type: "server_error", Message: "upstream failed"}
	}
	err, inner, rec := runFastStreamRetry(t, 2, attempt, attempt, attempt, attempt, attempt)

	live := rec.live()
	if len(live) != 2 || live[0].Retry != 1 || live[1].Retry != 2 {
		t.Fatalf("announced retries = %+v, want 1/2 then 2/2", live)
	}
	for _, tr := range live {
		if !tr.DropFinishedThinking {
			t.Fatalf("announcement %+v must withdraw the finished thinking", tr)
		}
	}
	if inner.calls != 5 {
		t.Fatalf("calls = %d, want 1 + 2 silent resends + 2 announced retries", inner.calls)
	}
	var exhausted *MaxAttemptsExceededError
	if !errors.As(err, &exhausted) || exhausted.Attempts != 3 {
		t.Fatalf("error = %v, want a give-up after the 2 announced retries", err)
	}
}

// A server-side failure after answer text started — the case that used to end
// the turn on "Server error mid-response. The response above may be incomplete."
// — spends the shared network retry budget and recovers on a fresh stream.
func TestServerMidResponseRetriesOnTheNetworkBudget(t *testing.T) {
	tests := []struct {
		name string
		fail func(sink *StreamSink) error
	}{
		{
			name: "reasoning then partial answer text",
			fail: func(sink *StreamSink) error {
				sink.OnReasoningDelta("thinking")
				sink.OnReasoningDone()
				sink.OnDelta("dead partial")
				return &APIError{Type: "api_error", Message: "provider exploded"}
			},
		},
		{
			name: "sealed text block then api error",
			fail: func(sink *StreamSink) error {
				sink.OnDelta("dead partial")
				sink.OnTextBlockDone()
				return &APIError{StatusCode: http.StatusInternalServerError, Message: "upstream 500"}
			},
		},
		{
			name: "sealed text block then timeout error",
			fail: func(sink *StreamSink) error {
				sink.OnDelta("dead partial")
				sink.OnTextBlockDone()
				return &APIError{Type: "timeout_error", Message: "upstream timeout"}
			},
		},
		{
			name: "sealed text block then overloaded error",
			fail: func(sink *StreamSink) error {
				sink.OnDelta("dead partial")
				sink.OnTextBlockDone()
				return &APIError{StatusCode: 529, Type: "overloaded_error", Message: "overloaded"}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err, inner, rec := runStreamRetry(t, 3,
				func(ctx context.Context) (*Result, error) {
					sink := StreamSinkFrom(ctx)
					return nil, tt.fail(sink)
				},
				func(ctx context.Context) (*Result, error) { return okResult("recovered answer") },
			)
			if err != nil {
				t.Fatalf("Execute error = %v, want recovery on the retry", err)
			}
			if result == nil || result.Message.TextContent() != "recovered answer" {
				t.Fatalf("result = %+v, want the retried attempt's answer", result)
			}
			if inner.calls != 2 {
				t.Fatalf("calls = %d, want 2 (failure + one budget retry)", inner.calls)
			}
			if inner.nonStreaming[0] || inner.nonStreaming[1] {
				t.Fatalf("nonStreaming = %v, want budget retries to stay streaming", inner.nonStreaming)
			}
			live := rec.live()
			if len(live) != 1 || live[0].Retry != 1 || live[0].Total != 3 {
				t.Fatalf("retry notices = %+v, want one announced retry 1/3", live)
			}
			if !live[0].DropAttemptOutput || !live[0].DropFinishedThinking {
				t.Fatalf("retry notice = %+v, want whole-attempt withdrawal flags", live[0])
			}
			if inner.progressAtCall[1] != ProgressNothing {
				t.Fatalf("second attempt progress = %v, want Nothing after reset", inner.progressAtCall[1])
			}
		})
	}
}

// Spending the budget on mid-response server errors gives up through the
// standard network-retry exhaustion path after N/N, with no extra silent
// non-streaming attempts.
func TestServerMidResponseExhaustsTheNetworkBudget(t *testing.T) {
	const maxRetries = 3
	var attempts []func(ctx context.Context) (*Result, error)
	for range maxRetries + 1 {
		attempts = append(attempts, func(ctx context.Context) (*Result, error) {
			streamFire(ctx, func(sink *StreamSink) {
				sink.OnDelta("dead partial")
				sink.OnTextBlockDone()
			})
			return nil, &APIError{StatusCode: http.StatusBadGateway, Message: "bad gateway"}
		})
	}
	err, inner, rec := runFastStreamRetry(t, maxRetries, attempts...)
	live := rec.live()
	if len(live) != maxRetries {
		t.Fatalf("announced retries = %+v, want %d", live, maxRetries)
	}
	for i, tr := range live {
		if tr.Retry != i+1 || tr.Total != maxRetries {
			t.Fatalf("announcement %d = %d/%d, want %d/%d", i, tr.Retry, tr.Total, i+1, maxRetries)
		}
	}
	if inner.calls != maxRetries+1 {
		t.Fatalf("calls = %d, want %d (initial + %d budget retries, no silent fallback)", inner.calls, maxRetries+1, maxRetries)
	}
	for i, ns := range inner.nonStreaming {
		if ns {
			t.Fatalf("attempt %d went non-streaming (%v), want all budget retries streaming", i, inner.nonStreaming)
		}
	}
	var exhausted *MaxAttemptsExceededError
	if !errors.As(err, &exhausted) || exhausted.Attempts-1 != maxRetries {
		t.Fatalf("error = %v, want MaxAttemptsExceededError after %d retries", err, maxRetries)
	}
	var withdrewFinal bool
	for _, tr := range rec.retries {
		if tr.Cleared && tr.DropAttemptOutput && tr.DropFinishedThinking {
			withdrewFinal = true
		}
	}
	if !withdrewFinal {
		t.Fatalf("notices = %+v, want a final withdrawal of the last dead attempt", rec.retries)
	}
}

// A zero retry budget never resends a mid-response server error after output.
func TestServerMidResponseRespectsZeroBudget(t *testing.T) {
	err, inner, rec := runFastStreamRetry(t, 0, func(ctx context.Context) (*Result, error) {
		streamFire(ctx, func(sink *StreamSink) {
			sink.OnDelta("dead partial")
			sink.OnTextBlockDone()
		})
		return nil, &APIError{Type: "api_error", Message: "provider exploded"}
	})
	if inner.calls != 1 || len(rec.live()) != 0 {
		t.Fatalf("calls = %d live = %+v, want one call and no retries at budget 0", inner.calls, rec.live())
	}
	if !IsPartialResponse(err) {
		t.Fatalf("error = %v, want the failure surfaced without resending", err)
	}
}

// Once a tool call is ready (let alone dispatched), a whole-request resend
// could duplicate or drop it: keep the completed part instead.
func TestServerMidResponseAfterToolCallReadyIsNotResent(t *testing.T) {
	for _, dispatch := range []bool{false, true} {
		name := "ready but not dispatched"
		if dispatch {
			name = "dispatched"
		}
		t.Run(name, func(t *testing.T) {
			_, err, inner, rec := runStreamRetry(t, 3, func(ctx context.Context) (*Result, error) {
				streamFire(ctx, func(sink *StreamSink) {
					sink.OnDelta("text before tool")
					sink.OnToolCallReady(ToolCall{ID: "call_1", Type: ToolTypeFunction, Function: FunctionCall{Name: "probe", Arguments: "{}"}})
				})
				if dispatch {
					if p := StreamProgressFrom(ctx); p != nil {
						p.MarkToolDispatched()
					}
				}
				return nil, &APIError{Type: "api_error", Message: "provider exploded"}
			})
			if !IsPartialResponse(err) {
				t.Fatalf("error = %v, want a PartialResponseError", err)
			}
			if inner.calls != 1 || len(rec.live()) != 0 {
				t.Fatalf("calls = %d live notices = %+v, want 1 call and no whole-request resend", inner.calls, rec.live())
			}
		})
	}
}

// A response that already delivered its terminal message-stop frame is complete;
// a trailing server error still finishes from it without resending.
func TestServerErrorAfterMessageStopDoesNotResend(t *testing.T) {
	_, err, inner, rec := runStreamRetry(t, 3, func(ctx context.Context) (*Result, error) {
		streamFire(ctx, func(sink *StreamSink) {
			sink.OnDelta("complete answer")
			sink.OnTextBlockDone()
			sink.OnMessageStop()
		})
		return nil, &APIError{StatusCode: http.StatusInternalServerError, Message: "late error"}
	})
	var partial *PartialResponseError
	if !errors.As(err, &partial) || !partial.Complete {
		t.Fatalf("error = %v, want a complete PartialResponseError", err)
	}
	if inner.calls != 1 || len(rec.live()) != 0 {
		t.Fatalf("calls = %d live notices = %+v, want no resend after completion", inner.calls, rec.live())
	}
}

// An error that is not the network's is never retried past the table, budget
// or not: the one non-streaming resend, then the error as it is.
func TestNonNetworkFailureIsNotRetriedPastTheFallbacks(t *testing.T) {
	malformed := func(context.Context) (*Result, error) {
		return nil, fmt.Errorf("decode: %w", &json.SyntaxError{})
	}
	err, inner, rec := runFastStreamRetry(t, 10, malformed, malformed)
	if len(rec.live()) != 0 || inner.calls != 2 || !inner.nonStreaming[1] {
		t.Fatalf("live = %+v calls = %d nonStreaming = %v, want the attempt and its one silent non-streaming resend", rec.live(), inner.calls, inner.nonStreaming)
	}
	var syntaxErr *json.SyntaxError
	if !errors.As(err, &syntaxErr) {
		t.Fatalf("error = %v, want the malformed failure as it is", err)
	}
}

// When only silent resends happened no retry line was ever shown, so the
// failure is returned as it is — not as a give-up after some count.
func TestOnlySilentResendsReturnTheErrorAsItIs(t *testing.T) {
	odd := func(context.Context) (*Result, error) { return nil, errors.New("unclassified failure") }
	err, inner, rec := runFastStreamRetry(t, 10, odd, odd)

	if live := rec.live(); len(live) != 0 {
		t.Fatalf("announced retries = %+v, want none", live)
	}
	if inner.calls != 2 || !inner.nonStreaming[1] {
		t.Fatalf("calls = %d nonStreaming = %v, want the attempt and its one non-streaming resend", inner.calls, inner.nonStreaming)
	}
	var exhausted *MaxAttemptsExceededError
	if errors.As(err, &exhausted) || err == nil || err.Error() != "unclassified failure" {
		t.Fatalf("error = %v, want the failure as it is", err)
	}
}

// A DNS lookup miss ("no such host") is a network failure like any other dial
// error: a resolver/libc hiccup or a machine waking before its network is back
// must be retried on the shared network budget, not surface as an immediate
// error card. Once resolution recovers the retry succeeds.
func TestDNSLookupFailureRetriesAndRecovers(t *testing.T) {
	dnsFail := func(context.Context) (*Result, error) { return nil, dnsLookupMiss("qkey.evtoken.top") }
	recovered := func(context.Context) (*Result, error) { return okResult("recovered") }
	err, inner, rec := runFastStreamRetry(t, 3, dnsFail, recovered)
	if err != nil {
		t.Fatalf("Execute: %v (the retry should succeed once DNS recovers)", err)
	}
	live := rec.live()
	if len(live) != 1 || live[0].Retry != 1 || live[0].Total != 3 {
		t.Fatalf("announced retries = %+v, want retry 1/3 alone", live)
	}
	if inner.calls != 2 {
		t.Fatalf("inner calls = %d, want 2 (failed lookup + retry)", inner.calls)
	}
}

// A DNS outage that outlasts the budget spends every announced retry and the
// one non-streaming attempt, then gives up as exhaustion numbered by the
// retries shown — exactly like a dropped connection.
func TestDNSLookupFailureSpendsTheNetworkBudget(t *testing.T) {
	const maxRetries = 3
	dnsFail := func(context.Context) (*Result, error) { return nil, dnsLookupMiss("api.deepseek.com") }
	var attempts []func(ctx context.Context) (*Result, error)
	for range maxRetries + 2 {
		attempts = append(attempts, dnsFail)
	}
	err, inner, rec := runFastStreamRetry(t, maxRetries, attempts...)
	live := rec.live()
	if len(live) != maxRetries {
		t.Fatalf("announced retries = %+v, want %d", live, maxRetries)
	}
	for i, tr := range live {
		if tr.Retry != i+1 || tr.Total != maxRetries {
			t.Fatalf("announcement %d = %d/%d, want %d/%d", i, tr.Retry, tr.Total, i+1, maxRetries)
		}
	}
	if inner.calls != maxRetries+2 {
		t.Fatalf("inner calls = %d, want %d (first + %d retries + 1 non-streaming)", inner.calls, maxRetries+2, maxRetries)
	}
	var exhausted *MaxAttemptsExceededError
	if !errors.As(err, &exhausted) || exhausted.Attempts-1 != maxRetries {
		t.Fatalf("error = %v, want exhaustion after %d retries", err, maxRetries)
	}
}

// A connection that keeps dying before any output spends the whole budget as
// streams, then gets exactly one non-streaming attempt, then gives up.
func TestConnectionLostAtNothingSpendsTheBudgetThenFallsBack(t *testing.T) {
	drop := func(ctx context.Context) (*Result, error) { return nil, connDropped() }
	attempts := []func(ctx context.Context) (*Result, error){drop, drop, drop} // maxRetries=1: first call + 1 retry + 1 non-streaming
	_, err, inner, _ := runStreamRetry(t, 1, attempts...)
	var exhausted *MaxAttemptsExceededError
	if !errors.As(err, &exhausted) {
		t.Fatalf("error = %v, want MaxAttemptsExceededError", err)
	}
	if inner.calls != 3 {
		t.Fatalf("inner calls = %d, want 3 (first + 1 streaming retry + 1 non-streaming)", inner.calls)
	}
	if !inner.nonStreaming[2] || inner.nonStreaming[0] || inner.nonStreaming[1] {
		t.Fatalf("nonStreaming per call = %v, want [false false true]", inner.nonStreaming)
	}
}

// After the fallback attempt fails, the next attempt streams again: a
// non-streaming request has no watchdog, so staying on it multiplies a
// 5-minute blind wait by the retry budget.
func TestNonStreamingFallbackReturnsToStreamingAfterOneAttempt(t *testing.T) {
	_, err, inner, _ := runStreamRetry(t, 10,
		func(ctx context.Context) (*Result, error) {
			return nil, &APIError{StatusCode: http.StatusNotFound} // picks the fallback
		},
		func(ctx context.Context) (*Result, error) {
			return nil, fmt.Errorf("%w: %v", ErrNonStreamingTimeout, context.DeadlineExceeded)
		},
		func(ctx context.Context) (*Result, error) { return okResult("streamed again") },
	)
	if err != nil {
		t.Fatalf("Execute: %v (a streaming attempt after the fallback should succeed)", err)
	}
	want := []bool{false, true, false}
	if !reflect.DeepEqual(inner.nonStreaming, want) {
		t.Fatalf("non-streaming per attempt = %v, want %v", inner.nonStreaming, want)
	}
}

// Every announced failure carries whether the attempt that died was sent
// without streaming — the attempt ledger's streaming column reads it. The
// sequence below (a streaming failure, the one-shot fallback's failure, then
// another streaming failure) pins the capture at the top of the loop: taken
// inside the fallback branch instead, the last announcement would report a
// stale true.
func TestTransportRetryCarriesTheNonStreamingBit(t *testing.T) {
	_, err, inner, rec := runStreamRetry(t, 4,
		func(ctx context.Context) (*Result, error) {
			return nil, connDropped() // streamed failure, retried as a stream
		},
		func(ctx context.Context) (*Result, error) {
			return nil, &APIError{StatusCode: http.StatusNotFound} // picks the fallback
		},
		func(ctx context.Context) (*Result, error) {
			return nil, connDropped() // the non-streaming fallback attempt dies
		},
		func(ctx context.Context) (*Result, error) {
			return nil, connDropped() // back on a stream, and it dies too
		},
		func(ctx context.Context) (*Result, error) { return okResult("fifth time lucky") },
	)
	if err != nil {
		t.Fatalf("Execute: %v (the fifth attempt should succeed)", err)
	}
	wantAttempts := []bool{false, false, true, false, false}
	if !reflect.DeepEqual(inner.nonStreaming, wantAttempts) {
		t.Fatalf("non-streaming per attempt = %v, want %v", inner.nonStreaming, wantAttempts)
	}
	var bits []bool
	for _, tr := range rec.live() {
		bits = append(bits, tr.NonStreaming)
	}
	if !reflect.DeepEqual(bits, []bool{false, true, false}) {
		t.Fatalf("NonStreaming per announced failure = %v, want [false true false]", bits)
	}
}

// Even when everything fails, there is only one non-streaming blind wait:
// the decision table never asks for the fallback twice.
func TestRetryGivesUpAfterOneNonStreamingAttempt(t *testing.T) {
	fail := func(ctx context.Context) (*Result, error) {
		return nil, fmt.Errorf("%w: %v", ErrNonStreamingTimeout, context.DeadlineExceeded)
	}
	_, err, inner, _ := runStreamRetry(t, 10,
		func(ctx context.Context) (*Result, error) {
			return nil, &APIError{StatusCode: http.StatusNotFound}
		}, fail, fail, fail, fail, fail, fail, fail, fail, fail, fail, fail)
	if err == nil {
		t.Fatal("every attempt failed: an error is expected")
	}
	n := 0
	for _, nonStreaming := range inner.nonStreaming {
		if nonStreaming {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("non-streaming attempts = %d, want exactly 1 (each one is a 5-minute blind wait)", n)
	}
}

// A retried logical request reports the settled attempt's own usage as
// Result.Usage — the every-attempt billing is the accumulator's business —
// while Attempts says how many physical requests it took.
func TestRetriedAttemptsAreCountedNotMergedIntoUsage(t *testing.T) {
	result, err, inner, _ := runStreamRetry(t, 10,
		func(ctx context.Context) (*Result, error) {
			streamFire(ctx, func(sink *StreamSink) { sink.OnDelta("partial an") })
			return nil, NewExecuteError(connDropped(), &Usage{InputTokens: 100, OutputTokens: 10})
		},
		func(ctx context.Context) (*Result, error) {
			res, _ := okResult("Worked for the resend")
			res.Usage = &Usage{InputTokens: 120, OutputTokens: 8}
			return res, nil
		},
	)
	if err != nil {
		t.Fatalf("Execute error = %v, want success on the second attempt", err)
	}
	if result == nil || result.Usage == nil {
		t.Fatalf("result = %#v, want the settled attempt's usage", result)
	}
	if result.Usage.InputTokens != 120 || result.Usage.OutputTokens != 8 {
		t.Fatalf("result.Usage = %+v, want the settled attempt's own usage (120/8), not a merged total", result.Usage)
	}
	if result.Attempts != 2 {
		t.Fatalf("result.Attempts = %d, want 2 (the dead attempt still happened)", result.Attempts)
	}
	if inner.calls != 2 {
		t.Fatalf("inner calls = %d, want 2", inner.calls)
	}
}

// Every attempt of an exhausted request rides its error out: the merged
// usage of all of them, the physical count, and the last attempt's own
// usage (which is not the merged total).
func TestExhaustedRetryCarriesEveryAttempt(t *testing.T) {
	usages := []Usage{
		{InputTokens: 100, OutputTokens: 10},
		{InputTokens: 110, OutputTokens: 12},
		{InputTokens: 120, OutputTokens: 14},
	}
	drop := func(i int) func(ctx context.Context) (*Result, error) {
		return func(ctx context.Context) (*Result, error) {
			return nil, NewExecuteError(connDropped(), &usages[i])
		}
	}
	// maxRetries=1: two stream attempts plus the non-streaming fallback.
	_, err, inner, _ := runStreamRetry(t, 1, drop(0), drop(1), drop(2))
	var exhausted *MaxAttemptsExceededError
	if !errors.As(err, &exhausted) {
		t.Fatalf("error = %v, want MaxAttemptsExceededError", err)
	}
	if inner.calls != 3 {
		t.Fatalf("inner calls = %d, want 3", inner.calls)
	}
	usage := UsageFromError(err)
	if usage == nil || usage.InputTokens != 330 || usage.OutputTokens != 36 {
		t.Fatalf("UsageFromError = %+v, want the sum of every attempt (330/36)", usage)
	}
	if n := AttemptsFromError(err); n != 3 {
		t.Fatalf("AttemptsFromError = %d, want 3", n)
	}
	last := LastAttemptUsageFromError(err)
	if last == nil || last.InputTokens != 120 || last.OutputTokens != 14 {
		t.Fatalf("LastAttemptUsageFromError = %+v, want the last attempt's own usage (120/14)", last)
	}
}

// The streamed retry loop doubles its wait on every retry with upward jitter
// and caps it at the configured step ceiling.
func TestStreamRetryBackoffCapsWithUpwardJitter(t *testing.T) {
	var notes []TransportRetry
	inner := &scriptedStreamLLM{}
	for range 5 {
		inner.attempts = append(inner.attempts, func(context.Context) (*Result, error) { return nil, connDropped() })
	}
	mw := NewStreamRetry(3, WithInitialBackoff(time.Millisecond), WithMaxBackoff(2*time.Millisecond), WithUpwardJitter(),
		WithRetryNotify(func(_ context.Context, tr TransportRetry) { notes = append(notes, tr) }))
	if _, err := Use(inner, mw).Execute(context.Background(), []Message{UserMessage(Text("hi"))}, nil); err == nil {
		t.Fatal("every attempt failed: an error is expected")
	}
	var live []TransportRetry
	for _, tr := range notes {
		if !tr.Cleared {
			live = append(live, tr)
		}
	}
	if len(live) != 3 {
		t.Fatalf("announced retries = %+v, want 3", live)
	}
	steps := []time.Duration{time.Millisecond, 2 * time.Millisecond, 2 * time.Millisecond}
	for i, tr := range live {
		lo, hi := steps[i], steps[i]+steps[i]/4
		if tr.Wait < lo || tr.Wait > hi {
			t.Fatalf("wait %d = %v, want it within [%v, %v]", i, tr.Wait, lo, hi)
		}
	}
}

// The waitFor computation is shared with the plain retry loop.
func TestWaitForComputesJitterAndRetryAfter(t *testing.T) {
	t.Parallel()

	cfg := &retryConfig{maxBackoff: 30 * time.Second}
	sleep, giveUp := cfg.waitFor(500*time.Millisecond, connDropped())
	if giveUp || sleep < 375*time.Millisecond {
		t.Fatalf("waitFor = %v/%v, want a jittered 500ms step", sleep, giveUp)
	}
	cfg.upwardJitter = true
	sleep, giveUp = cfg.waitFor(500*time.Millisecond, connDropped())
	if giveUp || sleep < 500*time.Millisecond {
		t.Fatalf("upward waitFor = %v/%v, want at least the step", sleep, giveUp)
	}
	cfg.retryAfter = func(error) time.Duration { return 10 * time.Minute }
	cfg.maxRetryAfter = 5 * time.Minute
	if _, giveUp := cfg.waitFor(time.Second, connDropped()); !giveUp {
		t.Fatal("a Retry-After past the limit must give up")
	}
	cfg.maxRetryAfter = 10 * time.Minute
	sleep, giveUp = cfg.waitFor(time.Second, connDropped())
	if giveUp || sleep != 10*time.Minute {
		t.Fatalf("waitFor = %v/%v, want the server's own wait", sleep, giveUp)
	}
}

// A machine that slept through the request is retried without spending the
// shared budget, and that retry still has to announce a number the status line
// can show and the pending bookkeeping can clear: 0 is what downstream reads as
// "no retry at all", so the notice would arm nothing and its Cleared would
// never fire — the line would outlive the recovery, stuck on "attempt 0/10".
func TestSleptThroughRetryAnnouncesItsFirstAttempt(t *testing.T) {
	t.Parallel()

	policy := streamRetryPolicy{maxRetries: 10, maxSleptThrough: 10, maxOverloaded: 3, allowNonStreaming: true}
	dec := decideStreamFailure(CauseSuspended, StreamProgressSnapshot{Kind: ProgressNothing}, false, streamRetryCounts{}, policy)
	if dec.d != DecideRetry {
		t.Fatalf("decision = %v, want DecideRetry", dec.d)
	}
	if dec.c.retries != 0 || dec.c.sleptThrough != 1 {
		t.Fatalf("counts = %+v, want a slept-through retry that spends no shared budget", dec.c)
	}
	if got := retryAnnounceNumber(dec.c, policy.maxRetries); got != 1 {
		t.Fatalf("announced retry = %d, want 1", got)
	}
}

// Every retry the decision table decides to take announces a 1-based number no
// larger than the cap the status line divides by — the invariant the pending
// notice and the attempt ledger both rely on.
func TestRetryAnnouncementsAreOneBasedAndCapped(t *testing.T) {
	t.Parallel()

	policy := streamRetryPolicy{maxRetries: 10, maxSleptThrough: 10, maxOverloaded: 3, allowNonStreaming: true}
	causes := []StreamFailureCause{
		CauseOverloaded, CauseServerError, CauseTimedOut, CauseStalled, CauseTruncated,
		CauseSuspended, CauseConnectionLost, CauseMalformed, CauseBadRequest, CauseUnknown,
	}
	kinds := []StreamProgressKind{ProgressNothing, ProgressStarted, ProgressPartialOutput, ProgressThinkingOnly, ProgressOutput}
	histories := []streamRetryCounts{
		{},
		{retries: 1},
		{retries: 10},
		{sleptThrough: 5},
		{retries: 3, sleptThrough: 5},
		{retries: 10, sleptThrough: 10},
	}
	for _, cause := range causes {
		for _, kind := range kinds {
			for _, outlasted := range []bool{false, true} {
				for _, stop := range []bool{false, true} {
					for _, counts := range histories {
						snap := StreamProgressSnapshot{Kind: kind, StopReasonReceived: stop}
						dec := decideStreamFailure(cause, snap, outlasted, counts, policy)
						if dec.d != DecideRetry {
							continue
						}
						got := retryAnnounceNumber(dec.c, policy.maxRetries)
						if got < 1 || got > policy.maxRetries {
							t.Fatalf("%v/%v outlasted=%v stop=%v from %+v: announced retry = %d, want 1..%d",
								cause, kind, outlasted, stop, counts, got, policy.maxRetries)
						}
					}
				}
			}
		}
	}
}
