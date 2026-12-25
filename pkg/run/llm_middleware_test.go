package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/openai"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// netRetryTestLLM streams part of an answer, dies with a transport error on
// the first attempt, and answers normally from the second attempt on — the
// owner's dropped-stream scenario in miniature.
type netRetryTestLLM struct {
	calls   int
	deltas  []string
	failure error
}

func (m *netRetryTestLLM) Execute(ctx context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.calls++
	sink := llm.StreamSinkFrom(ctx)
	if m.calls == 1 && m.failure != nil {
		if sink != nil && sink.OnDelta != nil {
			for _, d := range m.deltas {
				sink.OnDelta(d)
			}
		}
		return nil, m.failure
	}
	if sink != nil && sink.OnDelta != nil {
		for _, d := range m.deltas {
			sink.OnDelta(d)
		}
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("full answer")})
	return &llm.Result{Message: &msg}, nil
}

// resendCaptureLLM records the messages each attempt received and behaves
// like the owner's dropped-stream scenario: attempt 1 streams part of an
// answer and dies on the network, attempt 2 succeeds.
type resendCaptureLLM struct {
	calls    int
	received [][]llm.Message
}

func (m *resendCaptureLLM) Execute(ctx context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.calls++
	m.received = append(m.received, append([]llm.Message(nil), messages...))
	sink := llm.StreamSinkFrom(ctx)
	if m.calls == 1 {
		if sink != nil && sink.OnDelta != nil {
			sink.OnDelta("par")
		}
		return nil, &net.OpError{Op: "read", Net: "tcp", Err: errors.New("i/o timeout")}
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("full answer")})
	return &llm.Result{Message: &msg}, nil
}

func TestNetworkRetryResendsTheOriginalRequest(t *testing.T) {
	inner := &resendCaptureLLM{}
	wrapped := wrapNetworkRetryLLM(inner, 3, 0)

	var notes []llm.TransportRetry
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnTransportRetry: func(tr llm.TransportRetry) { notes = append(notes, tr) },
	})

	res, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "full answer" {
		t.Fatalf("result = %+v, want the retried attempt's answer", res)
	}
	if inner.calls != 2 {
		t.Fatalf("provider calls = %d, want 2 (dropped + re-sent)", inner.calls)
	}
	// The resend contract: attempt 2 received exactly the request attempt 1
	// did — nothing continued, nothing appended.
	if len(inner.received) != 2 {
		t.Fatalf("captured attempts = %d, want 2", len(inner.received))
	}
	for i, got := range inner.received {
		if len(got) != 1 || got[0].Role != llm.RoleUser || got[0].TextContent() != "hi" {
			t.Fatalf("attempt %d messages = %+v, want the original request unchanged", i+1, got)
		}
	}
	if len(notes) != 2 || notes[0].Retry != 1 || notes[0].Total != 3 || notes[0].Cleared {
		t.Fatalf("notifications = %+v, want retry 1/3 then its cleared notice", notes)
	}
}

func TestNetworkRetryExhaustionMessage(t *testing.T) {
	inner := &alwaysNetFailLLM{}
	wrapped := wrapNetworkRetryLLM(inner, 2, 0)

	_, err := wrapped.Execute(context.Background(), nil, nil)
	if err == nil {
		t.Fatal("expected the exhaustion error")
	}
	if !strings.HasPrefix(err.Error(), "network error, gave up after 2 retries: ") {
		t.Fatalf("error = %v, want the gave-up sentence with the retry count", err)
	}
	var ne net.Error
	if !errors.As(err, &ne) {
		t.Fatalf("error = %T, want it to still unwrap to the net.Error", err)
	}
	// The stream-failure decision table (plan 123): the shared budget pays
	// for the first call plus both streaming retries, then one non-streaming
	// attempt follows before the loop gives up.
	if inner.calls != 4 {
		t.Fatalf("provider calls = %d, want 1 + 2 streaming retries + 1 non-streaming", inner.calls)
	}
}

// A give-up before the cap names the retries the lines announced, not the
// cap: two announced network retries, then a failure the loop cannot
// classify and its one silent non-streaming resend — after 2 retries, never
// "10", and the silent resend is not counted.
func TestNetworkRetryEarlyGiveUpNamesTheAnnouncedRetries(t *testing.T) {
	reset := &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}
	inner := &scriptedErrLLM{errs: []error{reset, reset, errors.New("unclassified failure"), errors.New("unclassified failure")}}
	_, err := wrapNetworkRetryLLM(inner, 10, 0).Execute(context.Background(), nil, nil)
	if err == nil || !strings.HasPrefix(err.Error(), "network error, gave up after 2 retries: ") {
		t.Fatalf("error = %v, want the gave-up sentence counting the 2 announced retries", err)
	}
	if inner.calls != 4 {
		t.Fatalf("provider calls = %d, want 4", inner.calls)
	}

	// One retry reads in the singular.
	inner = &scriptedErrLLM{errs: []error{reset, errors.New("unclassified failure"), errors.New("unclassified failure")}}
	_, err = wrapNetworkRetryLLM(inner, 10, 0).Execute(context.Background(), nil, nil)
	if err == nil || !strings.HasPrefix(err.Error(), "network error, gave up after 1 retry: ") {
		t.Fatalf("error = %v, want the gave-up sentence counting 1 retry", err)
	}

	// Only a silent resend: no retry line was shown, so no gave-up sentence.
	inner = &scriptedErrLLM{errs: []error{errors.New("unclassified failure"), errors.New("unclassified failure")}}
	_, err = wrapNetworkRetryLLM(inner, 10, 0).Execute(context.Background(), nil, nil)
	if err == nil || strings.HasPrefix(err.Error(), "network error") {
		t.Fatalf("error = %v, want the failure as it is", err)
	}
}

// An inner layer's exhaustion passing through the network loop untouched is
// not a network give-up: the sentence belongs to the loop's own exhaustion.
func TestNetworkRetryLeavesAnInnerExhaustionAlone(t *testing.T) {
	blank := &llm.MaxAttemptsExceededError{Attempts: 4, Err: &llm.APIError{StatusCode: http.StatusBadRequest, Message: "completed without output"}}
	inner := &scriptedErrLLM{errs: []error{blank}}
	_, err := wrapNetworkRetryLLM(inner, 10, 0).Execute(context.Background(), nil, nil)
	if err == nil || strings.HasPrefix(err.Error(), "network error") {
		t.Fatalf("error = %v, want the inner exhaustion as it was, not a network give-up", err)
	}
}

// scriptedErrLLM fails each call with the next scripted error.
type scriptedErrLLM struct {
	errs  []error
	calls int
}

func (m *scriptedErrLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	err := m.errs[min(m.calls, len(m.errs)-1)]
	m.calls++
	return nil, err
}

// alwaysNetFailLLM dies on the network every call: the loop's exhaustion path
// in miniature.
type alwaysNetFailLLM struct{ calls int }

func (m *alwaysNetFailLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	m.calls++
	return nil, &net.OpError{Op: "read", Net: "tcp", Err: errors.New("i/o timeout")}
}

func TestNetworkRetryUsesConfiguredCapWithoutClamp(t *testing.T) {
	wrapped := wrapNetworkRetryLLM(&netRetryTestLLM{}, 150, 0)
	outer, ok := wrapped.(networkRetryLLM)
	if !ok {
		t.Fatalf("wrapNetworkRetryLLM returned %T, want networkRetryLLM", wrapped)
	}
	if outer.maxRetries != 150 {
		t.Fatalf("maxRetries = %d, want the configured 150", outer.maxRetries)
	}
}

// A server's Retry-After has no duration ceiling: a wait longer than the old
// five-minute cutoff parks the attempt until the context ends instead of
// giving up early on the provider error.
func TestNetworkRetryHonoursALongRetryAfterWithoutADurationCap(t *testing.T) {
	inner := &scriptedErrLLM{errs: []error{&llm.APIError{
		StatusCode: http.StatusServiceUnavailable,
		Message:    "unavailable",
		RetryAfter: 10 * time.Minute,
	}}}
	wrapped := wrapNetworkRetryLLM(inner, 3, 0)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := wrapped.Execute(ctx, nil, nil)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want the context deadline to end the wait", err)
	}
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Fatalf("returned after %v, want the request to wait out the Retry-After", elapsed)
	}
}

func TestNetworkRetryHonoursContextCancellationDuringBackoff(t *testing.T) {
	inner := &netRetryTestLLM{failure: &net.OpError{Op: "read", Err: errors.New("i/o timeout")}}
	wrapped := wrapNetworkRetryLLM(inner, 5, 0)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	// The back-off grows past the cancel point, so the loop must observe the
	// cancellation and return it instead of sleeping on.
	start := time.Now()
	_, err := wrapped.Execute(ctx, nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Execute error = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("cancellation took %v, want an immediate return", elapsed)
	}
}

// dnsLookupError is the owner's TUI error verbatim: Go's HTTP client wrapping
// the dial's DNS lookup miss.
func dnsLookupError(host string) error {
	return &url.Error{
		Op:  "Post",
		URL: "https://" + host + "/chat/completions",
		Err: &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}},
	}
}

// A DNS lookup miss is a network failure: the main conversation and the
// subagent fork chain both wrap this middleware, so "no such host" must
// retry on the network budget instead of ending the turn on the first try.
func TestNetworkRetryRetriesDNSLookupFailure(t *testing.T) {
	inner := &netRetryTestLLM{failure: dnsLookupError("qkey.evtoken.top")}
	wrapped := wrapNetworkRetryLLM(inner, 2, 0)

	var notes []llm.TransportRetry
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnTransportRetry: func(tr llm.TransportRetry) { notes = append(notes, tr) },
	})
	if _, err := wrapped.Execute(ctx, nil, nil); err != nil {
		t.Fatalf("Execute: %v (the retry should succeed once DNS resolves)", err)
	}
	if inner.calls != 2 {
		t.Fatalf("provider calls = %d, want 2 (failed lookup + retry)", inner.calls)
	}
	if len(notes) != 2 || notes[0].Retry != 1 || notes[0].Total != 2 || notes[0].Cleared {
		t.Fatalf("notifications = %+v, want retry 1/2 then its cleared notice", notes)
	}
}

// A DNS outage that outlasts network_retry_max gives up with the network
// give-up sentence numbered by the retries shown, never the raw lookup error
// for a single attempt.
func TestNetworkRetryDNSLookupFailureExhaustionMessage(t *testing.T) {
	inner := &scriptedErrLLM{errs: []error{dnsLookupError("api.deepseek.com")}}
	wrapped := wrapNetworkRetryLLM(inner, 1, 0)

	_, err := wrapped.Execute(context.Background(), nil, nil)
	if err == nil || !strings.HasPrefix(err.Error(), "network error, gave up after 1 retry: ") {
		t.Fatalf("error = %v, want the gave-up sentence after the 1 announced retry", err)
	}
	if !strings.Contains(err.Error(), "lookup api.deepseek.com") {
		t.Fatalf("error = %v, want the DNS failure preserved", err)
	}
	if inner.calls != 3 {
		t.Fatalf("provider calls = %d, want 1 + 1 streaming retry + 1 non-streaming", inner.calls)
	}
}

func TestNetworkRetryIgnoresNonTransportErrors(t *testing.T) {
	structural := &llm.APIError{StatusCode: 400, Message: "bad shape"}
	inner := &netRetryTestLLM{failure: structural}
	wrapped := wrapNetworkRetryLLM(inner, 4, 0)

	var notes []llm.TransportRetry
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnTransportRetry: func(tr llm.TransportRetry) { notes = append(notes, tr) },
	})
	_, err := wrapped.Execute(ctx, nil, nil)
	if err == nil {
		t.Fatal("expected the structural error to surface")
	}
	if inner.calls != 1 {
		t.Fatalf("provider calls = %d, want 1 (no retry)", inner.calls)
	}
	if len(notes) != 0 {
		t.Fatalf("notifications = %+v, want none", notes)
	}
}

func TestNetworkRetryDisabledAtZero(t *testing.T) {
	inner := &netRetryTestLLM{failure: &net.OpError{Op: "read", Err: errors.New("i/o timeout")}}
	wrapped := wrapNetworkRetryLLM(inner, 0, 0)
	_, err := wrapped.Execute(context.Background(), nil, nil)
	if err == nil {
		t.Fatal("expected the transport error to surface immediately")
	}
	if inner.calls != 1 {
		t.Fatalf("provider calls = %d, want 1 (fail fast)", inner.calls)
	}
}

func TestNetworkRetryMutedContextStaysSilent(t *testing.T) {
	inner := &netRetryTestLLM{failure: &net.OpError{Op: "read", Err: errors.New("i/o timeout")}}
	wrapped := wrapNetworkRetryLLM(inner, 3, 0)

	var notes []llm.TransportRetry
	ctx := llm.WithMutedForegroundStream(llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnTransportRetry: func(tr llm.TransportRetry) { notes = append(notes, tr) },
	}))
	if _, err := wrapped.Execute(ctx, nil, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if inner.calls != 2 {
		t.Fatalf("provider calls = %d, want 2 (the muted chain still retries)", inner.calls)
	}
	if len(notes) != 0 {
		t.Fatalf("muted notifications = %+v, want none", notes)
	}
}

// The mount order is the contract: the network retry sits inside
// WrapRecoverableLLM (a network death retries through it) and the summary
// chain carries it too. Both are asserted on the layer the execute path
// actually walks.
func TestNetworkRetryMountOrder(t *testing.T) {
	recoverable := WrapRecoverableLLM(&netRetryTestLLM{
		failure: &net.OpError{Op: "read", Err: errors.New("i/o timeout")},
	}, nil, &CompactChainDeps{}, 3, 0)

	var notes []llm.TransportRetry
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnTransportRetry: func(tr llm.TransportRetry) { notes = append(notes, tr) },
	})
	if _, err := recoverable.Execute(ctx, nil, nil); err != nil {
		t.Fatalf("Execute through WrapRecoverableLLM: %v", err)
	}
	if len(notes) != 2 {
		t.Fatalf("notifications through the mounted chain = %+v, want retry 1/3 then its cleared notice", notes)
	}
	if notes[0].Retry != 1 || notes[0].Total != 3 || notes[0].Cleared {
		t.Fatalf("first notification = %+v, want retry 1/3 in flight", notes[0])
	}
	if !notes[1].Cleared {
		t.Fatalf("second notification = %+v, want the cleared notice", notes[1])
	}

	summary := wrapNetworkRetryLLM(&netRetryTestLLM{
		failure: &net.OpError{Op: "read", Err: errors.New("i/o timeout")},
	}, 3, 0)
	notes = nil
	if _, err := summary.Execute(llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnTransportRetry: func(tr llm.TransportRetry) { notes = append(notes, tr) },
	}), nil, nil); err != nil {
		t.Fatalf("Execute through the summary chain: %v", err)
	}
	if len(notes) != 2 || !notes[1].Cleared {
		t.Fatalf("summary-chain notifications = %+v, want the network retry mounted (retry then cleared)", notes)
	}
}

// A server error the provider normalized with a status is the network retry
// layer's business now: the request is re-sent and the notification carries
// the status so the surfaces can call it an API error.
func TestNetworkRetryRetriesServerErrors(t *testing.T) {
	inner := &netRetryTestLLM{failure: &llm.APIError{StatusCode: 503, Message: "service unavailable"}}
	wrapped := wrapNetworkRetryLLM(inner, 3, 0)

	var notes []llm.TransportRetry
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnTransportRetry: func(tr llm.TransportRetry) { notes = append(notes, tr) },
	})

	res, err := wrapped.Execute(ctx, nil, nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "full answer" {
		t.Fatalf("result = %+v, want the retried attempt's answer", res)
	}
	if inner.calls != 2 {
		t.Fatalf("provider calls = %d, want 2 (503 then re-sent)", inner.calls)
	}
	if len(notes) != 2 || notes[0].Cleared || !notes[1].Cleared {
		t.Fatalf("notifications = %+v, want retry 1 in flight then its cleared notice", notes)
	}
	if notes[0].Status != 503 {
		t.Fatalf("notification status = %d, want 503", notes[0].Status)
	}
}

// A provider failure that arrived without its JSON envelope — an empty 502
// from a gateway, which go-openai reports as a RequestError whose text is the
// JSON decoder's complaint — must still take the network-retry path: every
// retry is announced and the give-up sentence counts them. Before the status
// was kept, the stream table read a malformed body and gave up on the first
// failure with no retry line at all.
func TestNetworkRetryRetriesAProviderFailureWithoutAJSONBody(t *testing.T) {
	transport := rawStatusTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusBadGateway,
			Status:     "502 Bad Gateway",
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader("")),
		}, nil
	})
	client := openai.NewCompatLLMWithTransport("", "http://example.invalid/v1", "gpt-test", 0, 16, "", []byte(`{"stream":true}`), transport)
	wrapped := wrapNetworkRetryLLM(client, 2, 0)

	var notes []llm.TransportRetry
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnTransportRetry: func(tr llm.TransportRetry) { notes = append(notes, tr) },
	})

	_, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil || !strings.HasPrefix(err.Error(), "network error, gave up after 2 retries: ") {
		t.Fatalf("error = %v, want the gave-up sentence after 2 announced retries", err)
	}
	if got := llm.HTTPStatusOf(err); got != http.StatusBadGateway {
		t.Fatalf("HTTPStatusOf(err) = %d, want 502", got)
	}
	var live []llm.TransportRetry
	for _, note := range notes {
		if !note.Cleared {
			live = append(live, note)
		}
	}
	if len(live) != 2 || live[0].Retry != 1 || live[1].Retry != 2 || live[0].Total != 2 {
		t.Fatalf("retry lines = %+v, want 1/2 then 2/2", live)
	}
	for _, note := range live {
		if note.Status != http.StatusBadGateway {
			t.Fatalf("retry line status = %d, want 502 on every line", note.Status)
		}
	}
}

// A 502 whose body is JSON but not the OpenAI error envelope — the QoQo
// gateway's {"error":"响应体读取失败"} — must spend the whole retry budget too.
// go-openai wraps such a body in a RequestError whose Unwrap exposes a
// zero-value inner *APIError; normalizeError must read the RequestError's real
// status, not the inner zero one, or the stream table reads a bad request and
// gives up after a single silent fallback instead of retrying.
func TestNetworkRetryRetriesAProviderFailureWithANonEnvelopeJSONBody(t *testing.T) {
	transport := rawStatusTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusBadGateway,
			Status:     "502 Bad Gateway",
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":"响应体读取失败"}`)),
		}, nil
	})
	client := openai.NewCompatLLMWithTransport("", "http://example.invalid/v1", "gpt-test", 0, 16, "", []byte(`{"stream":true}`), transport)
	wrapped := wrapNetworkRetryLLM(client, 2, 0)

	var notes []llm.TransportRetry
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnTransportRetry: func(tr llm.TransportRetry) { notes = append(notes, tr) },
	})

	_, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil || !strings.HasPrefix(err.Error(), "network error, gave up after 2 retries: ") {
		t.Fatalf("error = %v, want the gave-up sentence after 2 announced retries", err)
	}
	if got := llm.HTTPStatusOf(err); got != http.StatusBadGateway {
		t.Fatalf("HTTPStatusOf(err) = %d, want 502", got)
	}
	var live []llm.TransportRetry
	for _, note := range notes {
		if !note.Cleared {
			live = append(live, note)
		}
	}
	if len(live) != 2 || live[0].Retry != 1 || live[1].Retry != 2 || live[0].Total != 2 {
		t.Fatalf("retry lines = %+v, want 1/2 then 2/2", live)
	}
	for _, note := range live {
		if note.Status != http.StatusBadGateway {
			t.Fatalf("retry line status = %d, want 502 on every line", note.Status)
		}
	}
}

// A non-5xx HTTP >= 400 (here 422) must spend the network budget too, not
// hard-fail on the first hit: every >= 400 without a dedicated recovery above
// retries up to the cap before the turn gives up.
func TestNetworkRetryRetriesANon5xxProviderFailure(t *testing.T) {
	transport := rawStatusTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusUnprocessableEntity,
			Status:     "422 Unprocessable Entity",
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader("")),
		}, nil
	})
	client := openai.NewCompatLLMWithTransport("", "http://example.invalid/v1", "gpt-test", 0, 16, "", []byte(`{"stream":true}`), transport)
	wrapped := wrapNetworkRetryLLM(client, 2, 0)

	var notes []llm.TransportRetry
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnTransportRetry: func(tr llm.TransportRetry) { notes = append(notes, tr) },
	})

	_, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil || !strings.HasPrefix(err.Error(), "network error, gave up after 2 retries: ") {
		t.Fatalf("error = %v, want the gave-up sentence after 2 announced retries", err)
	}
	if got := llm.HTTPStatusOf(err); got != http.StatusUnprocessableEntity {
		t.Fatalf("HTTPStatusOf(err) = %d, want 422", got)
	}
	var live []llm.TransportRetry
	for _, note := range notes {
		if !note.Cleared {
			live = append(live, note)
		}
	}
	if len(live) != 2 || live[0].Retry != 1 || live[1].Retry != 2 {
		t.Fatalf("retry lines = %+v, want 1/2 then 2/2", live)
	}
}

// closingErrorBody simulates qoqo unwrapQoderSSEStream's pw.CloseWithError before
// any chunk: the SSE answer is HTTP 200, then the body read fails with the
// envelope's real status.
type closingErrorBody struct{ err error }

func (e closingErrorBody) Read([]byte) (int, error) { return 0, e.err }
func (e closingErrorBody) Close() error             { return nil }

// A 504 whose body is JSON but not the OpenAI envelope — the QoQo gateway's
// {"error":"First Token Timeout or Upstream Timeout"} — must spend the budget
// like the 502, not hard-fail with its status dropped to a bad request.
func TestNetworkRetryRetriesA504WithANonEnvelopeJSONBody(t *testing.T) {
	transport := rawStatusTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusGatewayTimeout,
			Status:     "504 Gateway Timeout",
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":"First Token Timeout or Upstream Timeout"}`)),
		}, nil
	})
	client := openai.NewCompatLLMWithTransport("", "http://example.invalid/v1", "gpt-test", 0, 16, "", []byte(`{"stream":true}`), transport)
	wrapped := wrapNetworkRetryLLM(client, 2, 0)

	var notes []llm.TransportRetry
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnTransportRetry: func(tr llm.TransportRetry) { notes = append(notes, tr) },
	})

	_, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil || !strings.HasPrefix(err.Error(), "network error, gave up after 2 retries: ") {
		t.Fatalf("error = %v, want the gave-up sentence after 2 announced retries", err)
	}
	if got := llm.HTTPStatusOf(err); got != http.StatusGatewayTimeout {
		t.Fatalf("HTTPStatusOf(err) = %d, want 504", got)
	}
	var live []llm.TransportRetry
	for _, note := range notes {
		if !note.Cleared {
			live = append(live, note)
		}
	}
	if len(live) != 2 || live[0].Retry != 1 || live[1].Retry != 2 {
		t.Fatalf("retry lines = %+v, want 1/2 then 2/2", live)
	}
}

// A 504 the QoQo gateway delivers inside an SSE envelope (HTTP 200, then the
// stream closes with the envelope failure before any chunk) spends the budget
// too: the failure carries its real status, so it is server trouble, not a
// stream that ended cleanly.
func TestNetworkRetryRetriesA504SSEEnvelopeFailure(t *testing.T) {
	transport := rawStatusTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body: closingErrorBody{err: fmt.Errorf("qoqo: %w", &llm.APIError{
				StatusCode: http.StatusGatewayTimeout,
				Message:    "First Token Timeout or Upstream Timeout",
			})},
		}, nil
	})
	client := openai.NewCompatLLMWithTransport("", "http://example.invalid/v1", "gpt-test", 0, 16, "", []byte(`{"stream":true}`), transport)
	wrapped := wrapNetworkRetryLLM(client, 2, 0)

	var notes []llm.TransportRetry
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnTransportRetry: func(tr llm.TransportRetry) { notes = append(notes, tr) },
	})

	_, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil || !strings.HasPrefix(err.Error(), "network error, gave up after 2 retries: ") {
		t.Fatalf("error = %v, want the gave-up sentence after 2 announced retries", err)
	}
	if got := llm.HTTPStatusOf(err); got != http.StatusGatewayTimeout {
		t.Fatalf("HTTPStatusOf(err) = %d, want 504", got)
	}
}

// Provider error frames inside an already-open SSE stream (HTTP 200, then an
// error event) must spend the shared network_retry_max budget on the product
// chain — never give up on the first frame with a raw error or partial response.
func TestStreamErrorFramesSpendNetworkBudgetEndToEnd(t *testing.T) {
	t.Run("chat completions error frame", func(t *testing.T) {
		failedBody := strings.Join([]string{
			`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"gpt-test","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"thinking"},"finish_reason":null}]}`,
			`data: {"id":"2","object":"chat.completion.chunk","created":1,"model":"gpt-test","choices":[{"index":0,"delta":{"content":"dead partial answer"},"finish_reason":null}]}`,
			`data: {"error":{"code":"server_error","message":"upstream exploded","type":"api_error"}}`,
			"",
		}, "\n\n") + "\n"
		okBody := strings.Join([]string{
			`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"gpt-test","choices":[{"index":0,"delta":{"role":"assistant","content":"complete answer"},"finish_reason":null}]}`,
			`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			`data: [DONE]`,
			"",
		}, "\n\n") + "\n"

		runSSEErrorFrameBudget(t, failedBody, okBody, func(baseURL string) llm.LLM {
			return openai.NewCompatLLMWithTransport("sk-test", baseURL+"/v1", "gpt-test", 0, 64, "", []byte(`{"stream":true}`), nil)
		})
	})

	t.Run("responses error event", func(t *testing.T) {
		failedBody := strings.Join([]string{
			`data: {"type":"response.reasoning_summary_text.done","item_id":"rs_1","summary_index":0,"text":"thinking","sequence_number":1}`,
			`data: {"type":"response.output_text.delta","delta":"dead partial answer","sequence_number":2}`,
			"event: error\n" + `data: {"type":"error","code":"server_error","message":"upstream unavailable","param":null,"sequence_number":3}`,
		}, "\n\n") + "\n\n"
		okBody := strings.Join([]string{
			`data: {"type":"response.output_text.delta","delta":"complete answer","sequence_number":1}`,
			`data: {"type":"response.completed","response":{"id":"resp_test","object":"response","status":"completed","model":"gpt-test","output":[],"usage":{"input_tokens":10,"output_tokens":5}}}`,
		}, "\n\n") + "\n\n"

		runSSEErrorFrameBudget(t, failedBody, okBody, func(baseURL string) llm.LLM {
			return openai.NewResponsesLLMWithWebSearch("sk-test", baseURL+"/v1", "gpt-test", 64, nil, "", nil)
		})
	})
}

func runSSEErrorFrameBudget(t *testing.T, failedBody, okBody string, clientFor func(string) llm.LLM) {
	t.Helper()
	requests := 0
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests++
		bodies = append(bodies, string(body))
		out := okBody
		if requests == 1 {
			out = failedBody
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, out)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}))
	defer srv.Close()

	const sid = "stream-sse-error-budget"
	store, runID := newProgressStore(t, sid)
	st := tool.NewState(t.TempDir())
	var notices []llm.ResponseNotice
	var retries []llm.TransportRetry
	baseSink := &llm.StreamSink{
		OnDelta:          func(string) {},
		OnReasoningDelta: func(string) {},
		OnReasoningDone:  func() {},
		OnTextBlockDone:  func() {},
		OnTransportRetry: func(tr llm.TransportRetry) { retries = append(retries, tr) },
		OnResponseNotice: func(n llm.ResponseNotice) { notices = append(notices, n) },
	}
	wrapped := wrapToolOrchestrationLLMWithProgress(
		WrapRecoverableLLM(clientFor(srv.URL), nil, &CompactChainDeps{}, 3, 0),
		st, "", store, func(context.Context) string { return "gpt-test" },
	)
	ctx := llm.WithStreamSink(llm.WithAgentSessionID(tool.WithRunID(context.Background(), runID), sid), baseSink)
	res, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute failed instead of spending network budget: %v (partial=%v, requests=%d)", err, llm.IsPartialResponse(err), requests)
	}
	if res == nil || res.Message.TextContent() != "complete answer" {
		t.Fatalf("result = %+v, want the recovered answer", res)
	}
	if requests != 2 {
		t.Fatalf("HTTP requests = %d, want 2", requests)
	}
	for i, body := range bodies {
		if !strings.Contains(body, `"stream":true`) {
			t.Fatalf("request %d body = %s, want streaming on every budget attempt", i+1, body)
		}
	}
	var live []llm.TransportRetry
	for _, tr := range retries {
		if !tr.Cleared {
			live = append(live, tr)
		}
	}
	if len(live) != 1 || live[0].Retry != 1 || live[0].Total != 3 || !live[0].DropAttemptOutput {
		t.Fatalf("retry notices = %+v, want one announced 1/3 carrying DropAttemptOutput", retries)
	}
	if len(notices) != 0 {
		t.Fatalf("notices = %+v, want none on recovery", notices)
	}
	rows, listErr := store.ListAllMessages(context.Background(), sid, 0)
	if listErr != nil {
		t.Fatalf("list rows: %v", listErr)
	}
	for _, row := range rows {
		if strings.Contains(row.Content, "dead partial answer") {
			t.Fatalf("dead attempt's text reached transcript: %+v", row)
		}
	}
}

// Always failing with an SSE error frame after partial output spends exactly
// network_retry_max announced streaming retries and gives up as a network error.
func TestStreamErrorFrameExhaustsNetworkBudgetEndToEnd(t *testing.T) {
	failedBody := strings.Join([]string{
		`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"gpt-test","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"thinking"},"finish_reason":null}]}`,
		`data: {"id":"2","object":"chat.completion.chunk","created":1,"model":"gpt-test","choices":[{"index":0,"delta":{"content":"dead partial"},"finish_reason":null}]}`,
		`data: {"error":{"code":"server_error","message":"upstream exploded","type":"api_error"}}`,
		"",
	}, "\n\n") + "\n"

	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, failedBody)
	}))
	defer srv.Close()

	client := openai.NewCompatLLMWithTransport("sk-test", srv.URL+"/v1", "gpt-test", 0, 64, "", []byte(`{"stream":true}`), nil)
	wrapped := wrapNetworkRetryLLM(client, 2, 0)
	var live []llm.TransportRetry
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnDelta:          func(string) {},
		OnReasoningDelta: func(string) {},
		OnReasoningDone:  func() {},
		OnTextBlockDone:  func() {},
		OnTransportRetry: func(tr llm.TransportRetry) {
			if !tr.Cleared {
				live = append(live, tr)
			}
		},
	})
	ctx, _ = llm.WithStreamProgress(ctx)
	_, err := wrapped.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil || !strings.HasPrefix(err.Error(), "network error, gave up after 2 retries: ") {
		t.Fatalf("error = %v, want network give-up after 2 retries", err)
	}
	if requests != 3 {
		t.Fatalf("HTTP requests = %d, want 3 (1 initial + 2 budget retries)", requests)
	}
	if len(live) != 2 || live[0].Retry != 1 || live[1].Retry != 2 || live[0].Total != 2 {
		t.Fatalf("announced retries = %+v, want 1/2 and 2/2", live)
	}
}

// rawStatusTransport is a transport a client cannot chain itself through (no
// SetBase), the shape QoQo installs: the SDK reads the provider's response as
// it arrived.
type rawStatusTransport func(*http.Request) (*http.Response, error)

func (f rawStatusTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A stream the watchdog aborted for going silent reads as a dropped
// connection: the network retry layer re-sends the whole request immediately,
// exactly as it does for a stream cut mid-answer. The stall resend runs with
// no status line (plan 123), so its only announcement is the withdraw
// notification that takes the dead attempt's in-flight text back.
func TestNetworkRetryRetriesAStalledStream(t *testing.T) {
	inner := &netRetryTestLLM{failure: &llm.StreamStallError{After: time.Second}}
	wrapped := wrapNetworkRetryLLM(inner, 3, 0)

	var notes []llm.TransportRetry
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnTransportRetry: func(tr llm.TransportRetry) { notes = append(notes, tr) },
	})

	res, err := wrapped.Execute(ctx, nil, nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "full answer" {
		t.Fatalf("result = %+v, want the re-sent attempt's answer", res)
	}
	if inner.calls != 2 {
		t.Fatalf("provider calls = %d, want 2 (stalled + re-sent)", inner.calls)
	}
	if len(notes) != 1 || !notes[0].Cleared {
		t.Fatalf("notifications = %+v, want the stall resend's withdraw notice", notes)
	}
}

// 529 is the overload path's own failure and stays there: the network retry
// layer rejects it without a word, and the recoverable layer's 529 branch is
// the one that re-enters the stack — so no transport-retry notification ever
// fires for it.
func TestNetworkRetryLeaves529ToRecovery(t *testing.T) {
	inner := &netRetryTestLLM{failure: &llm.APIError{StatusCode: 529, Message: "overloaded"}}
	recoverable := WrapRecoverableLLM(inner, nil, &CompactChainDeps{}, 3, 0)

	var notes []llm.TransportRetry
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnTransportRetry: func(tr llm.TransportRetry) { notes = append(notes, tr) },
	})

	res, err := recoverable.Execute(ctx, nil, nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "full answer" {
		t.Fatalf("result = %+v, want the recovery branch's answer", res)
	}
	if len(notes) != 0 {
		t.Fatalf("transport-retry notifications = %+v, want none — 529 is recovered above this layer", notes)
	}
}

// failingLLM returns the same error from every Execute and counts the calls.
type failingLLM struct {
	err   error
	calls int
}

func (f *failingLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	f.calls++
	return nil, f.err
}

// progressCtx builds a context whose stream progress has already reached the
// given shape.
func progressCtx(t *testing.T, fire func(sink *llm.StreamSink)) context.Context {
	t.Helper()
	sink := &llm.StreamSink{
		OnResponseStarted: func() {},
		OnDelta:           func(string) {},
		OnReasoningDelta:  func(string) {},
		OnTextBlockDone:   func() {},
		OnToolCallReady:   func(llm.ToolCall) {},
		OnMessageStop:     func() {},
	}
	ctx, _ := llm.WithStreamProgress(llm.WithStreamSink(context.Background(), sink))
	fire(llm.StreamSinkFrom(ctx))
	return ctx
}

// A request whose progress already shows finished output is never re-sent by
// the blank-output layer: the error surfaces and the caller finishes from
// what completed.
func TestBlankOutputRetryHonoursTheResendGuard(t *testing.T) {
	inner := &failingLLM{err: &llm.APIError{StatusCode: 200, Message: "completed without output"}}
	wrapped := wrapBlankOutputRetryLLM(inner, nil)

	ctx := progressCtx(t, func(sink *llm.StreamSink) {
		sink.OnDelta("the partial answer")
		sink.OnTextBlockDone()
	})
	_, err := wrapped.Execute(ctx, nil, nil)
	if !errors.Is(err, inner.err) {
		t.Fatalf("Execute error = %v, want the original blank-output error", err)
	}
	if inner.calls != 1 {
		t.Fatalf("inner calls = %d, want 1 (output was already shown)", inner.calls)
	}
}

// resultSeqLLM answers by call count, stackedRetryLLM's shape with results:
// call i gets results[i], and calls past the end repeat the last one.
type resultSeqLLM struct {
	calls   int
	results []*llm.Result
}

func (m *resultSeqLLM) Execute(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	i := m.calls
	if i >= len(m.results) {
		i = len(m.results) - 1
	}
	m.calls++
	return m.results[i], nil
}

// blankBilledResult is the incident shape of plans/273: a response that
// settled empty although the provider billed output tokens for it.
func blankBilledResult(stopReason string) *llm.Result {
	msg := llm.AssistantMessage(nil)
	return &llm.Result{Message: &msg, StopReason: stopReason, Usage: &llm.Usage{InputTokens: 120, OutputTokens: 688}}
}

// A settled response that billed output yet delivered nothing is re-sent by
// the blank-output layer like the "completed without output" error always
// was; the second attempt's answer is the turn's answer.
func TestBlankBilledResultIsResentThenAnswered(t *testing.T) {
	answerMsg := llm.AssistantMessage([]llm.ContentPart{llm.Text("the answer")})
	inner := &resultSeqLLM{results: []*llm.Result{
		blankBilledResult("stop"),
		{Message: &answerMsg},
	}}
	wrapped := wrapBlankOutputRetryLLM(inner, nil)

	res, err := wrapped.Execute(context.Background(), nil, nil)
	if err != nil {
		t.Fatalf("Execute error = %v, want the resent attempt's answer", err)
	}
	if text := res.Message.TextContent(); text != "the answer" {
		t.Fatalf("answer = %q, want the second attempt's", text)
	}
	if inner.calls != 2 {
		t.Fatalf("inner calls = %d, want 2 (the blank first attempt re-sent once)", inner.calls)
	}
}

// When every attempt settles blank, the turn ends with the shared blank-output
// sentence after exactly blankOutputRetryAttempts calls — more would mean an
// outer layer (network retry, stream retry) re-sends blank outputs too.
func TestBlankBilledResultStopsWithTheBlankOutputMessage(t *testing.T) {
	inner := &resultSeqLLM{results: []*llm.Result{blankBilledResult("stop")}}
	recoverable := WrapRecoverableLLM(inner, nil, &CompactChainDeps{TryCompact: func(context.Context, []llm.Message, []*llm.Tool, bool, int) ([]llm.Message, bool, error) {
		return nil, false, nil
	}}, 3, 0)

	_, err := recoverable.Execute(context.Background(), nil, nil)
	if err == nil || err.Error() != blankOutputMessage {
		t.Fatalf("Execute error = %v, want the blank-output sentence", err)
	}
	if inner.calls != blankOutputRetryAttempts {
		t.Fatalf("inner calls = %d, want exactly %d (the blank-output resends and nothing more)", inner.calls, blankOutputRetryAttempts)
	}
}

// An empty response that billed nothing is a success as far as this layer is
// concerned: it is passed through untouched for the engine to judge.
func TestBlankUnbilledResultIsNotResent(t *testing.T) {
	msg := llm.AssistantMessage(nil)
	blank := &llm.Result{Message: &msg, Usage: &llm.Usage{}}
	inner := &resultSeqLLM{results: []*llm.Result{blank}}
	wrapped := wrapBlankOutputRetryLLM(inner, nil)

	res, err := wrapped.Execute(context.Background(), nil, nil)
	if err != nil {
		t.Fatalf("Execute error = %v, want nil", err)
	}
	if res != blank {
		t.Fatalf("result = %p, want the empty result returned as is (%p)", res, blank)
	}
	if inner.calls != 1 {
		t.Fatalf("inner calls = %d, want 1 (nothing was billed; the engine judges it)", inner.calls)
	}
}

// A response cut by the output budget is plans/272's continuation, not a blank
// output: it must pass through here whatever it billed.
func TestOutputLimitResultIsNotResent(t *testing.T) {
	inner := &resultSeqLLM{results: []*llm.Result{blankBilledResult(llm.StopReasonOutputLimit)}}
	wrapped := wrapBlankOutputRetryLLM(inner, nil)

	res, err := wrapped.Execute(context.Background(), nil, nil)
	if err != nil {
		t.Fatalf("Execute error = %v, want nil", err)
	}
	if res.StopReason != llm.StopReasonOutputLimit {
		t.Fatalf("StopReason = %q, want it preserved for plans/272's engine branch", res.StopReason)
	}
	if inner.calls != 1 {
		t.Fatalf("inner calls = %d, want 1 (output-limit recovery owns it)", inner.calls)
	}
}

// A partial response is already a decision about how this response ends: the
// compaction and 529 resends of the recoverable layer must not re-ask the
// question, not even when the wrapped error looks like theirs.
func TestRecoverableLayerPassesPartialResponsesThrough(t *testing.T) {
	partialErr := &llm.PartialResponseError{
		Err:   &llm.APIError{StatusCode: 400, Message: "context window exceeded: maximum context length"},
		Cause: llm.CauseBadRequest,
	}
	inner := &failingLLM{err: partialErr}
	recoverable := WrapRecoverableLLM(inner, nil, &CompactChainDeps{TryCompact: func(context.Context, []llm.Message, []*llm.Tool, bool, int) ([]llm.Message, bool, error) {
		return []llm.Message{llm.UserMessage(llm.Text("compacted"))}, true, nil
	}}, 3, 0)

	_, err := recoverable.Execute(context.Background(), nil, nil)
	var partial *llm.PartialResponseError
	if !errors.As(err, &partial) || partial != partialErr {
		t.Fatalf("Execute error = %v, want the PartialResponseError untouched", err)
	}
	if inner.calls != 1 {
		t.Fatalf("inner calls = %d, want 1 (no compaction or 529 resend)", inner.calls)
	}
}

// The 529 recovery re-asks only a request that had produced nothing; one that
// already showed anything keeps the error. The stream-retry layer inside owns
// a 529 that arrives mid-flight, so this pins the recoverable layer's own
// gate directly.
func TestStatus529AfterStartedOutputIsReturnedAsIs(t *testing.T) {
	inner := &failingLLM{err: &llm.APIError{StatusCode: 529, Message: "overloaded"}}
	recoverable := recoverableLLM{inner: inner, compactDeps: &CompactChainDeps{}, runGuard: newCompactRunGuard()}

	ctx := progressCtx(t, func(sink *llm.StreamSink) { sink.OnResponseStarted() })
	_, err := recoverable.Execute(ctx, nil, nil)
	var got *llm.APIError
	if !errors.As(err, &got) || got.StatusCode != 529 {
		t.Fatalf("Execute error = %v, want the original 529", err)
	}
	if inner.calls != 1 {
		t.Fatalf("inner calls = %d, want 1 (529 recovery only handles a request that produced nothing)", inner.calls)
	}
}

// A mid-flight compaction resend is refused the same way: a request whose
// context-length rejection arrived after output stays with its caller.
func TestCompactionResendHonoursTheResendGuard(t *testing.T) {
	inner := &failingLLM{err: &llm.APIError{StatusCode: 400, Message: "maximum context length exceeded"}}
	deps := &CompactChainDeps{
		TryCompact: func(context.Context, []llm.Message, []*llm.Tool, bool, int) ([]llm.Message, bool, error) {
			return []llm.Message{llm.UserMessage(llm.Text("compacted"))}, true, nil
		},
	}
	recoverable := WrapRecoverableLLM(inner, nil, deps, 3, 0)

	ctx := progressCtx(t, func(sink *llm.StreamSink) {
		sink.OnDelta("partial")
		sink.OnTextBlockDone()
	})
	_, err := recoverable.Execute(ctx, nil, nil)
	if !errors.Is(err, inner.err) {
		t.Fatalf("Execute error = %v, want the original overflow error", err)
	}
	if inner.calls != 1 {
		t.Fatalf("inner calls = %d, want 1 (no compacted resend after output)", inner.calls)
	}
}

// failedUsageLLM fails every call with the usage of that attempt attached,
// the way a provider adapter reports a death after the billing frame.
type failedUsageLLM struct {
	usages []llm.Usage
	calls  int
}

func (f *failedUsageLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	u := f.usages[f.calls%len(f.usages)]
	f.calls++
	return nil, llm.NewExecuteError(errors.New("attempt failed"), &u)
}

// The accounting wrapper sits inside the retry loops, so every physical
// attempt's usage — the dead ones' included — reaches the run's accumulator
// the moment the attempt dies. That is the billing view: a retried attempt's
// tokens are spent whether the request eventually succeeds or not.
func TestFailedAttemptUsageReachesTheAccumulator(t *testing.T) {
	acc := &internalLLMUsageAccumulator{}
	ctx := WithInternalLLMUsageAccumulator(context.Background(), acc)
	retryMW, err := llm.NewRetry(2, llm.WithMaxBackoff(0))
	if err != nil {
		t.Fatalf("NewRetry: %v", err)
	}
	inner := &failedUsageLLM{usages: []llm.Usage{
		{InputTokens: 100, OutputTokens: 10},
		{InputTokens: 110, OutputTokens: 12},
	}}
	wrapped := llm.Use(WrapUsageAccountingLLMForTest(inner), retryMW)
	_, execErr := wrapped.Execute(ctx, nil, nil)
	if execErr == nil {
		t.Fatal("both attempts fail, the call must fail")
	}
	snap := acc.Snapshot()
	if snap.InputTokens != 210 || snap.OutputTokens != 22 {
		t.Fatalf("accumulator = %+v, want both attempts' usage (210/22)", snap)
	}
	// The exhaustion error carries the same total, plus the count and the
	// last attempt's own usage.
	if u := llm.UsageFromError(execErr); u == nil || u.InputTokens != 210 || u.OutputTokens != 22 {
		t.Fatalf("UsageFromError = %+v, want the merged total (210/22)", u)
	}
	if n := llm.AttemptsFromError(execErr); n != 2 {
		t.Fatalf("AttemptsFromError = %d, want 2", n)
	}
	if last := llm.LastAttemptUsageFromError(execErr); last == nil || last.InputTokens != 110 || last.OutputTokens != 12 {
		t.Fatalf("LastAttemptUsageFromError = %+v, want the last attempt's own usage (110/12)", last)
	}
}

// Overflow calibration learns from the rejected attempt's input — what the
// provider actually refused — not from the merged total a retried request's
// error carries, which sums dead attempts and would inflate the bound.
func TestObserveOverflowLearnsTheRejectedAttemptNotTheMergedTotal(t *testing.T) {
	retryMW, err := llm.NewRetry(2, llm.WithMaxBackoff(0))
	if err != nil {
		t.Fatalf("NewRetry: %v", err)
	}
	inner := &failedUsageLLM{usages: []llm.Usage{
		{InputTokens: 120, OutputTokens: 14},
		{InputTokens: 210, OutputTokens: 22},
	}}
	_, execErr := llm.Use(inner, retryMW).Execute(context.Background(), nil, nil)
	if execErr == nil {
		t.Fatal("both attempts fail, the call must fail")
	}
	if u := llm.UsageFromError(execErr); u == nil || u.InputTokens != 330 {
		t.Fatalf("UsageFromError = %+v, want the merged total (330 in) as the precondition", u)
	}
	r := recoverableLLM{compactDeps: &CompactChainDeps{
		ActiveModel: func(context.Context) (string, string) { return "m175prov", "m175model" },
	}}
	r.observeOverflow(context.Background(), execErr, llm.EstimatorFor("m175prov", "m175model"), 400_000)
	obs, ok := llm.Get("m175prov", "m175model")
	if !ok {
		t.Fatal("the overflow was not recorded")
	}
	if obs.RejectedInput != 210 {
		t.Fatalf("RejectedInput = %d, want the rejected attempt's own input (210), not the merged total (330)", obs.RejectedInput)
	}
}

// The successful path's persistRunUsage writes the summary's model-call time
// beside the tokens: the denominator of the output rate, from the same run
// the tokens describe. The failed path writes no time (it has no Result),
// which leaves that run on the "no denominator" side of the rate query.
func TestPersistRunUsageWritesTheModelCallTime(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	rt := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "sid", "sid"); err != nil {
		t.Fatal(err)
	}
	rr, err := rt.CreateRun(ctx, "sid", "turn")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}

	persistRunUsage(rt, rr.ID, &agent.Result{Summary: &agent.RunSummary{
		LLMCalls: 3,
		Usage:    agent.UsageSummary{InputTokens: 90, OutputTokens: 120},
		Latency:  agent.LatencySummary{LLM: 12_345 * time.Millisecond},
	}})
	if err := rt.SetStatus(ctx, rr.ID, state.RunStatusDone); err != nil {
		t.Fatal(err)
	}

	last, err := rt.LastRunUsageForSession(ctx, "sid")
	if err != nil {
		t.Fatalf("LastRunUsageForSession error: %v", err)
	}
	if last.LLMMs != 12_345 {
		t.Fatalf("usage_llm_ms = %d, want the summary's Latency.LLM (12345 ms)", last.LLMMs)
	}
	if last.CompletionTokens != 120 || last.LLMCalls != 3 {
		t.Fatalf("tokens beside the time = %+v, want 120 tokens over 3 calls", last)
	}

	// The rate pairs the two: this run alone yields 120 tokens / 12.345 s.
	tokens, ms, err := rt.SessionOutputRate(ctx, "sid")
	if err != nil {
		t.Fatalf("SessionOutputRate error: %v", err)
	}
	if tokens != 120 || ms != 12_345 {
		t.Fatalf("SessionOutputRate = %d / %d, want 120 / 12345", tokens, ms)
	}
}

type recordingRailLLM struct{ calls int }

func (r *recordingRailLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	r.calls++
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("ok")})
	return &llm.Result{Message: &msg}, nil
}

func railTestCtx() context.Context {
	ctx := WithQuerySource(context.Background(), "repl_main_thread")
	return tool.WithRunID(ctx, "run-rail")
}

func metaEnvMessage(text string) llm.Message {
	msg := llm.UserMessage(llm.Text(text))
	msg.IsMeta = true
	return msg
}

// The rail must judge what the person typed. The environment block the
// runtime injects rides as a user message after it (IsMeta), so scanning the
// last user row unchecked scanned the wrong text.
func TestInputRailBlocksWhatThePersonSent(t *testing.T) {
	cfg := &appcfg.Root{}
	cfg.Agents.Defaults.Guardrails.Input.BlockSubstrings = []string{"zzz-blocked-needle"}
	inner := &recordingRailLLM{}
	wrapped := wrapGuardrailsLLM(inner, cfg, newGuardrailRunDedup())

	messages := []llm.Message{
		llm.UserMessage(llm.Text("please run zzz-blocked-needle")),
		metaEnvMessage("<forebrain_environment_context>\nproject=/work\nplain text\n</forebrain_environment_context>"),
	}
	_, err := wrapped.Execute(railTestCtx(), messages, nil)
	if !errors.Is(err, safety.ErrInputBlocked) {
		t.Fatalf("err = %v, want the person's blocked input to stop the request", err)
	}
	if inner.calls != 0 {
		t.Fatalf("inner calls = %d, want 0: the request was rejected before the model", inner.calls)
	}
}

func TestInputRailIgnoresTheRuntimeEnvironmentBlock(t *testing.T) {
	cfg := &appcfg.Root{}
	cfg.Agents.Defaults.Guardrails.Input.BlockSubstrings = []string{"zzz-blocked-needle"}
	inner := &recordingRailLLM{}
	wrapped := wrapGuardrailsLLM(inner, cfg, newGuardrailRunDedup())

	messages := []llm.Message{
		llm.UserMessage(llm.Text("please explain the installer")),
		metaEnvMessage("<forebrain_environment_context>\nzzz-blocked-needle\n</forebrain_environment_context>"),
	}
	if _, err := wrapped.Execute(railTestCtx(), messages, nil); err != nil {
		t.Fatalf("err = %v, want the runtime environment block not to block the request", err)
	}
	if inner.calls != 1 {
		t.Fatalf("inner calls = %d, want 1", inner.calls)
	}
}

// recordingGuardLLM answers every request with text and keeps each one.
type recordingGuardLLM struct{ calls [][]llm.Message }

func (m *recordingGuardLLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls = append(m.calls, append([]llm.Message(nil), messages...))
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
	return &llm.Result{Message: &msg}, nil
}

// The run guard exists to serve a replacement the loop adopted. When a call
// compacts and nobody adopts the result — a failed call, a stop-hook re-ask, a
// resume under the same run id — the next request for that history does not
// start with the cached checkpoint, and splicing it in repeats the checkpoint's
// head inside the request. The guard must forget the entry and compact this
// call on its own history.
func TestRunGuardSplicesOnlyAnAdoptedBase(t *testing.T) {
	inner := &recordingGuardLLM{}
	var compacted [][]llm.Message
	recoverable := WrapRecoverableLLM(inner, nil, &CompactChainDeps{
		ConfigContextTokens: 500,
		TryCompact: func(_ context.Context, messages []llm.Message, _ []*llm.Tool, _ bool, _ int) ([]llm.Message, bool, error) {
			compacted = append(compacted, append([]llm.Message(nil), messages...))
			return []llm.Message{llm.UserMessage(llm.Text("checkpoint"))}, true, nil
		},
	}, 0, 0)
	// The sink is installed and never taken: the call compacts, and nobody
	// adopts the replacement.
	ctx := withCompactionAdoptionSink(
		llm.WithAgentSessionID(tool.WithRunID(context.Background(), "guard-run"), "guard-session"),
		&compactionAdoptionSink{},
	)

	first := []llm.Message{
		llm.UserMessage(llm.Text("one")),
		llm.UserMessage(llm.Text(strings.Repeat("large history\n", 300))),
	}
	if _, err := recoverable.Execute(ctx, first, nil); err != nil {
		t.Fatal(err)
	}
	// The caller never adopted the checkpoint, so it sends its own history
	// again — the same run id, the same conversation.
	second := []llm.Message{
		llm.UserMessage(llm.Text("one")),
		llm.UserMessage(llm.Text("two")),
		llm.UserMessage(llm.Text(strings.Repeat("large history\n", 300))),
	}
	if _, err := recoverable.Execute(ctx, second, nil); err != nil {
		t.Fatal(err)
	}
	if len(compacted) != 2 {
		t.Fatalf("compactions = %d, want one per call", len(compacted))
	}
	got := compacted[1]
	if len(got) != len(second) || got[0].TextContent() != "one" || got[1].TextContent() != "two" {
		t.Fatalf("the second compaction saw %v, want the caller's own history untouched", roles(got))
	}
	for _, msg := range got {
		if msg.TextContent() == "checkpoint" {
			t.Fatalf("a checkpoint nobody adopted was spliced into the request: %v", roles(got))
		}
	}
}

// A call that names a run but carries no adoption sink has nobody to take the
// replacement a compaction produces. Compacting anyway commits a boundary no
// session adopts, and the conversation keeps the pre-compaction history while
// every reader projects from the checkpoint — the two stop describing one
// conversation. Neither the proactive checkpoint nor the reactive overflow
// recovery may compact for such a call.
func TestNoAdopterMeansNoCompaction(t *testing.T) {
	inner := &failingLLM{err: &llm.APIError{StatusCode: 400, Message: "maximum context length exceeded"}}
	compactions := 0
	recoverable := WrapRecoverableLLM(inner, nil, &CompactChainDeps{
		ConfigContextTokens: 500,
		TryCompact: func(context.Context, []llm.Message, []*llm.Tool, bool, int) ([]llm.Message, bool, error) {
			compactions++
			return []llm.Message{llm.UserMessage(llm.Text("checkpoint"))}, true, nil
		},
	}, 0, 0)
	ctx := llm.WithAgentSessionID(tool.WithRunID(context.Background(), "no-adopter-run"), "no-adopter-session")
	history := []llm.Message{llm.UserMessage(llm.Text(strings.Repeat("large history\n", 300)))}

	if _, err := recoverable.Execute(ctx, history, nil); err == nil {
		t.Fatal("Execute must surface the provider's overflow error")
	}
	if compactions != 0 {
		t.Fatalf("compactions = %d, want none: a call with no adopter must not compact", compactions)
	}
	if inner.calls != 1 {
		t.Fatalf("inner calls = %d, want the one request, never a compacted resend", inner.calls)
	}
	if _, _, ok := recoverable.(recoverableLLM).runGuard.get(historyKey(ctx)); ok {
		t.Fatal("a call with no adopter cached a checkpoint nobody will adopt")
	}
}

// The guard above is scoped to calls that name a run. A direct caller with no
// run id keeps the behaviour it always had: its slice is compacted whole.
func TestAdopterlessCallStillCompactsWithoutARunID(t *testing.T) {
	inner := &recordingGuardLLM{}
	compactions := 0
	recoverable := WrapRecoverableLLM(inner, nil, &CompactChainDeps{
		ConfigContextTokens: 500,
		TryCompact: func(context.Context, []llm.Message, []*llm.Tool, bool, int) ([]llm.Message, bool, error) {
			compactions++
			return []llm.Message{llm.UserMessage(llm.Text("checkpoint"))}, true, nil
		},
	}, 0, 0)
	history := []llm.Message{llm.UserMessage(llm.Text(strings.Repeat("large history\n", 300)))}

	if _, err := recoverable.Execute(context.Background(), history, nil); err != nil {
		t.Fatal(err)
	}
	if compactions != 1 {
		t.Fatalf("compactions = %d, want the call's own compaction", compactions)
	}
	if len(inner.calls) != 1 || len(inner.calls[0]) != 1 || inner.calls[0][0].TextContent() != "checkpoint" {
		t.Fatalf("inner request = %v, want the compacted history", roles(inner.calls[0]))
	}
}

// overflowThen529LLM rejects the first request as too large, the second as
// overloaded, and answers the third.
type overflowThen529LLM struct {
	calls int
	seen  [][]llm.Message
}

func (m *overflowThen529LLM) Execute(_ context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	m.seen = append(m.seen, append([]llm.Message(nil), messages...))
	switch m.calls {
	case 1:
		return nil, &llm.APIError{StatusCode: 400, Message: "maximum context length exceeded"}
	case 2:
		return nil, &llm.APIError{StatusCode: 529, Message: "overloaded"}
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("answered")})
	return &llm.Result{Message: &msg}, nil
}

// A reactive compaction replaces the request; every later retry of that turn
// must send the replacement. Re-sending the original list throws the checkpoint
// away and asks the provider for the pre-compaction history again.
func TestReactiveCompactionResendsTheCheckpointOn529(t *testing.T) {
	inner := &overflowThen529LLM{}
	checkpoint := []llm.Message{llm.UserMessage(llm.Text("checkpoint"))}
	recoverable := WrapRecoverableLLM(inner, nil, &CompactChainDeps{
		TryCompact: func(context.Context, []llm.Message, []*llm.Tool, bool, int) ([]llm.Message, bool, error) {
			return checkpoint, true, nil
		},
	}, 0, 0)
	ctx := withCompactionAdoptionSink(tool.WithRunID(context.Background(), "run-529"), &compactionAdoptionSink{})

	res, err := recoverable.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("oversized history"))}, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "answered" {
		t.Fatalf("result = %+v, want the 529 retry's answer", res)
	}
	if inner.calls != 3 {
		t.Fatalf("inner calls = %d, want the overflow, the compacted resend and the 529 retry", inner.calls)
	}
	if len(inner.seen[2]) != 1 || inner.seen[2][0].TextContent() != "checkpoint" {
		t.Fatalf("the 529 retry sent %v, want the compacted checkpoint", roles(inner.seen[2]))
	}
}

const citationOnlyMarkup = "<oai-mem-citation>\n<citation_entries>\nMEMORY.md:1180-1181|note=[citation contract]\n</citation_entries>\n<rollout_ids>\n</rollout_ids>\n</oai-mem-citation>"

// citationOnlyAttempt returns the script entry of the model response that
// carries nothing but hidden citation markup after reasoning — the real shape
// observed on call 72 of session cli-8cc2090a-7e69-401d-b7ad-e3dcbce7cb22.
func citationOnlyAttempt(thought string) func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
	return func(ctx context.Context, sink *llm.StreamSink) (*llm.Result, error) {
		if sink != nil {
			if sink.OnReasoningDelta != nil {
				sink.OnReasoningDelta(thought)
			}
			if sink.OnReasoningDone != nil {
				sink.OnReasoningDone()
			}
			if sink.OnDelta != nil {
				// Stream in pieces so the citation stream filter's partial-tag
				// buffering is exercised like the real SSE chunks.
				sink.OnDelta(citationOnlyMarkup[:18])
				sink.OnDelta(citationOnlyMarkup[18:])
			}
		}
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(citationOnlyMarkup)})
		return &llm.Result{Message: &msg, StopReason: "stop", Usage: &llm.Usage{InputTokens: 294912, OutputTokens: 243}}, nil
	}
}

func citationTestConfig() *appcfg.Root {
	cfg := &appcfg.Root{}
	cfg.Features.Memories = boolPtr(true)
	return cfg
}

// Production chain slice from runner.go: wrapMemoryCitationLLM sits inside
// WrapRecoverableLLM, and wrapBlankOutputRetryLLM wraps it from outside. A
// response whose only content was hidden citation markup must not be re-sent.
func TestBlankOutputRetryDoesNotResendCitationOnlyResponse(t *testing.T) {
	provider := &streamFailLLM{attempts: []func(context.Context, *llm.StreamSink) (*llm.Result, error){
		citationOnlyAttempt("only the citation block is left"),
	}}
	inner := wrapMemoryCitationLLM(provider, citationTestConfig(), newCitationTestStore(t))
	wrapped := wrapBlankOutputRetryLLM(inner, nil)

	var streamedVisible strings.Builder
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnDelta: func(s string) { streamedVisible.WriteString(s) },
	})
	res, err := wrapped.Execute(ctx, nil, nil)
	if err != nil {
		t.Fatalf("Execute error = %v, want nil", err)
	}
	if provider.calls != 1 {
		t.Fatalf("provider calls = %d, want 1 (no blank-output resend of a citation-only answer)", provider.calls)
	}
	if strings.Contains(streamedVisible.String(), "oai-mem-citation") {
		t.Fatalf("hidden citation markup leaked to the user stream: %q", streamedVisible.String())
	}
	if res.Message == nil || res.Message.MemoryCitation == nil || len(res.Message.MemoryCitation.Entries) != 1 {
		t.Fatalf("MemoryCitation = %+v, want the parsed entry preserved", res.Message)
	}
}
