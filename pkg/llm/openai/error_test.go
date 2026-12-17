package openai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	openaigo "github.com/openai/openai-go"
	openaiclient "github.com/sashabaranov/go-openai"
)

// wrappedErr unwraps to a typed-nil error, reproducing what go-openai's stream
// reader can surface when an endpoint returns a non-SSE body: errors.As matches
// the concrete pointer type but leaves the target nil.
type wrappedErr struct{ inner error }

func (w wrappedErr) Error() string { return "wrapped" }
func (w wrappedErr) Unwrap() error { return w.inner }

func TestNormalizeErrorMapsCompatAPIError(t *testing.T) {
	t.Parallel()

	in := &openaiclient.APIError{
		HTTPStatusCode: http.StatusRequestEntityTooLarge,
		Code:           "context_length_exceeded",
		Type:           "invalid_request_error",
		Message:        "This model's maximum context length is 8192 tokens",
	}
	var got *llm.APIError
	if !errors.As(normalizeError(in), &got) || got == nil {
		t.Fatal("a go-openai APIError must normalize to *llm.APIError")
	}
	if got.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("StatusCode = %d, want 413", got.StatusCode)
	}
	if got.Code != "context_length_exceeded" {
		t.Fatalf("Code = %q", got.Code)
	}
	if got.Type != "invalid_request_error" {
		t.Fatalf("Type = %q", got.Type)
	}
	if got.Message != in.Message {
		t.Fatalf("Message = %q", got.Message)
	}
	// The classifier this feeds must reach the same verdict it did when it
	// type-asserted the SDK error directly.
	if !llm.IsExceeded(normalizeError(in)) {
		t.Fatal("a normalized context-length error must still classify as exceeded")
	}
}

func TestNormalizeErrorMapsResponsesError(t *testing.T) {
	t.Parallel()

	in := &openaigo.Error{
		StatusCode: http.StatusBadRequest,
		Code:       "context_length_exceeded",
		Type:       "invalid_request_error",
		Message:    "reduce the length of the messages",
	}
	var got *llm.APIError
	if !errors.As(normalizeError(in), &got) || got == nil {
		t.Fatal("an openai-go Error must normalize to *llm.APIError")
	}
	if got.StatusCode != http.StatusBadRequest {
		t.Fatalf("StatusCode = %d, want 400", got.StatusCode)
	}
	if got.Code != "context_length_exceeded" || got.Message != in.Message {
		t.Fatalf("Code = %q, Message = %q", got.Code, got.Message)
	}
	if !llm.IsExceeded(normalizeError(in)) {
		t.Fatal("a normalized context-length error must still classify as exceeded")
	}
}

func TestNormalizeErrorMapsCompatRequestError(t *testing.T) {
	t.Parallel()

	// go-openai builds a RequestError when a failure body is not its JSON
	// error envelope. An empty 502 body is the shape a gateway proxy sends;
	// the decoder's complaint is all the SDK keeps of it, and the HTTP status
	// is the one fact the classifiers above need.
	var decoded any
	emptyBodyErr := json.Unmarshal(nil, &decoded)
	if emptyBodyErr == nil {
		t.Fatal("decoding an empty body must fail, to mirror go-openai's RequestError")
	}
	in := &openaiclient.RequestError{
		HTTPStatusCode: http.StatusBadGateway,
		HTTPStatus:     "502 Bad Gateway",
		Err:            emptyBodyErr,
	}
	got := normalizeError(in)
	var apiErr *llm.APIError
	if !errors.As(got, &apiErr) || apiErr == nil {
		t.Fatalf("a go-openai RequestError must normalize to *llm.APIError, got %T", got)
	}
	if apiErr.StatusCode != http.StatusBadGateway {
		t.Fatalf("StatusCode = %d, want 502", apiErr.StatusCode)
	}
	if apiErr.Message != "" {
		t.Fatalf("Message = %q, want empty: the provider wrote no sentence", apiErr.Message)
	}
	if !llm.IsRetryableNetworkError(got) {
		t.Fatal("a 502 that arrived without its JSON envelope must still be retried as server trouble")
	}
	if cause := llm.ClassifyStreamFailure(got, llm.StreamProgressSnapshot{}); cause != llm.CauseServerError {
		t.Fatalf("ClassifyStreamFailure = %q, want %q: the status must outrank the decoder error", cause, llm.CauseServerError)
	}
	if explained := llm.ExplainError(got); !strings.Contains(explained, "having trouble on its side (HTTP 502 Bad Gateway)") {
		t.Fatalf("ExplainError = %q, want the provider-down sentence", explained)
	}

	// A body the SDK could not decode is the provider's own text, not the
	// decoder's message.
	htmlErr := json.Unmarshal([]byte("<html>bad gateway</html>"), &decoded)
	if htmlErr == nil {
		t.Fatal("decoding a markup body must fail, to mirror go-openai's RequestError")
	}
	withBody := &openaiclient.RequestError{
		HTTPStatusCode: http.StatusBadGateway,
		HTTPStatus:     "502 Bad Gateway",
		Err:            htmlErr,
		Body:           []byte("upstream JSON decoder failed"),
	}
	var bodyErr *llm.APIError
	if !errors.As(normalizeError(withBody), &bodyErr) || bodyErr == nil {
		t.Fatal("a RequestError carrying a body must normalize too")
	}
	if bodyErr.Message != "upstream JSON decoder failed" {
		t.Fatalf("Message = %q, want the raw provider body", bodyErr.Message)
	}
}

// A failure body that is JSON but not the OpenAI error envelope — the QoQo
// gateway's {"error":"响应体读取失败"} — still carries its HTTP status. go-openai
// builds a RequestError for it and, because the envelope decode allocated a
// zero-value inner *APIError before failing, attaches that inner error as the
// RequestError's Unwrap. normalizeError must read the RequestError's status, not
// the inner zero one: losing it turns a 502 into a status-less bad request the
// network retry gives up on without spending its budget. This drives the real
// SDK against a live 502 so the guard tracks go-openai's actual error shape.
func TestNormalizeErrorKeepsStatusOfNonEnvelopeJSONBody(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":"响应体读取失败"}`))
	}))
	defer srv.Close()

	cfg := openaiclient.DefaultConfig("test-token")
	cfg.BaseURL = srv.URL
	_, err := openaiclient.NewClientWithConfig(cfg).CreateChatCompletion(context.Background(),
		openaiclient.ChatCompletionRequest{
			Model:    "auto",
			Messages: []openaiclient.ChatCompletionMessage{{Role: "user", Content: "hi"}},
		})
	if err == nil {
		t.Fatal("the 502 must surface as an error")
	}
	var reqErr *openaiclient.RequestError
	if !errors.As(err, &reqErr) || reqErr.HTTPStatusCode != http.StatusBadGateway {
		t.Fatalf("SDK error = %T (%v), want a 502 RequestError", err, err)
	}

	got := normalizeError(err)
	var apiErr *llm.APIError
	if !errors.As(got, &apiErr) || apiErr == nil {
		t.Fatalf("normalizeError must produce *llm.APIError, got %T", got)
	}
	if apiErr.StatusCode != http.StatusBadGateway {
		t.Fatalf("StatusCode = %d, want 502: the RequestError's status must outrank the inner zero APIError", apiErr.StatusCode)
	}
	if !llm.IsRetryableNetworkError(got) {
		t.Fatal("a 502 with a non-envelope JSON body must still be retried as server trouble")
	}
	if cause := llm.ClassifyStreamFailure(got, llm.StreamProgressSnapshot{}); cause != llm.CauseServerError {
		t.Fatalf("ClassifyStreamFailure = %q, want %q", cause, llm.CauseServerError)
	}
}

func TestNormalizeErrorLeavesForeignErrorsAlone(t *testing.T) {
	t.Parallel()

	if normalizeError(nil) != nil {
		t.Fatal("nil must stay nil")
	}
	plain := errors.New("connection refused")
	if got := normalizeError(plain); got != plain {
		t.Fatalf("a non-SDK error must pass through untouched, got %#v", got)
	}
	// errors.As matches the SDK pointer type but leaves it nil; normalizing
	// must not dereference it or claim a status it never saw.
	var typedNil *openaiclient.APIError
	in := wrappedErr{inner: typedNil}
	if got := normalizeError(in); got != error(in) {
		t.Fatalf("a typed-nil SDK error must pass through untouched, got %#v", got)
	}
}

func TestCodeStringOnlyKeepsRealCodes(t *testing.T) {
	t.Parallel()

	if got := codeString("context_length_exceeded"); got != "context_length_exceeded" {
		t.Fatalf("codeString(string) = %q", got)
	}
	// go-openai types Code as any, so a numeric code is possible; it carries no
	// code semantics to preserve.
	if got := codeString(429); got != "" {
		t.Fatalf("codeString(int) = %q, want empty", got)
	}
	if got := codeString(nil); got != "" {
		t.Fatalf("codeString(nil) = %q, want empty", got)
	}
}

// codexUsageLimitResponse is the body ChatGPT's Codex endpoint returns once a
// subscription's allowance is spent.
const codexUsageLimitResponse = `{"error":{"type":"usage_limit_reached","message":"The usage limit has been reached","plan_type":"plus","resets_at":1788543035,"eligible_promo":null,"resets_in_seconds":8899}}`

// TestResponsesUsageLimitExplainsInsteadOfDumpingJSON walks the whole path a
// subscription quota failure takes -- the provider's 429 body, the transport's
// error normalizer, the SDK's error type, this package's normalizeError -- and
// asserts the surfaces get the provider's own sentence and the status rather
// than the transport dump they used to print.
func TestResponsesUsageLimitExplainsInsteadOfDumpingJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, codexUsageLimitResponse)
	}))
	defer server.Close()

	client := newOpenAIResponsesLLM("sk-test", server.URL+"/v1", "gpt-test", 64, nil)
	_, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil {
		t.Fatal("a 429 response must fail the call")
	}

	limit := llm.RateLimitFromError(err)
	if limit == nil {
		t.Fatalf("the 429 carried no rate limit detail: %v", err)
	}
	if !limit.Quota || limit.Plan != "plus" {
		t.Errorf("limit = %+v, want a spent quota on the plus plan", limit)
	}
	if want := time.Unix(1788543035, 0); !limit.ResetAt.Equal(want) {
		t.Errorf("reset at = %v, want %v", limit.ResetAt, want)
	}

	explained := llm.ExplainError(err)
	if want := "The usage limit has been reached (HTTP 429 Too Many Requests)"; explained != want {
		t.Errorf("explanation =\n%s\nwant:\n%s", explained, want)
	}
	if strings.Contains(explained, "usage_limit_reached") || strings.Contains(explained, "{") {
		t.Errorf("explanation still leaks the raw payload:\n%s", explained)
	}
}

// TestResponsesRateLimitUsesRetryAfterHeader covers the wait a provider states
// only in the header. The wording is the provider's own sentence, so the wait
// travels as a fact the surfaces can count down from, not inside the line.
func TestResponsesRateLimitUsesRetryAfterHeader(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// Kept small: the SDK honours Retry-After between its own retries, so
		// a larger value would only make this test sleep.
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"message":"Rate limit reached for gpt-test in organization org-1 on requests per min","type":"requests"}}`)
	}))
	defer server.Close()

	client := newOpenAIResponsesLLM("sk-test", server.URL+"/v1", "gpt-test", 64, nil)
	_, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil {
		t.Fatal("a 429 response must fail the call")
	}
	limit := llm.RateLimitFromError(err)
	if limit == nil {
		t.Fatalf("the 429 carried no rate limit detail: %v", err)
	}
	if limit.Quota {
		t.Errorf("a 20 second wait is a throttle, not a spent quota: %+v", limit)
	}
	if limit.RetryAfter != time.Second {
		t.Errorf("retry after = %v, want 1s", limit.RetryAfter)
	}
	explained := llm.ExplainError(err)
	want := "Rate limit reached for gpt-test in organization org-1 on requests per min (HTTP 429 Too Many Requests)"
	if explained != want {
		t.Errorf("explanation =\n%s\nwant:\n%s", explained, want)
	}
}

func TestNormalizeErrorAttachesRateLimitFromCompatError(t *testing.T) {
	t.Parallel()

	in := &openaiclient.APIError{
		HTTPStatusCode: http.StatusTooManyRequests,
		Type:           "insufficient_quota",
		Message:        `{"error":{"type":"insufficient_quota","message":"You exceeded your current quota"}}`,
	}
	limit := llm.RateLimitFromError(normalizeError(in))
	if limit == nil {
		t.Fatal("a compat 429 must carry rate limit detail")
	}
	if !limit.Quota {
		t.Errorf("an exhausted quota must be classified as one: %+v", limit)
	}
	if limit.Message != "You exceeded your current quota" {
		t.Errorf("message = %q, want the provider's sentence", limit.Message)
	}
}
