package openai

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	openaigo "github.com/openai/openai-go"
	"github.com/openai/openai-go/option"
)

func TestNormalizeCompatErrorStreamErrorFrames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		payload   string
		wantType  string
		wantCode  string
		wantMsg   string
		wantCause llm.StreamFailureCause
	}{
		{
			name:      "compat pre-processor envelope with raw body in message",
			payload:   `{"code":"server_error","message":"{\"error\":{\"code\":\"server_error\",\"message\":\"upstream exploded\",\"type\":\"api_error\"}}","type":"api_error"}`,
			wantType:  "api_error",
			wantCode:  "server_error",
			wantMsg:   "upstream exploded",
			wantCause: llm.CauseServerError,
		},
		{
			name:      "api_error type",
			payload:   `{"code":"server_error","message":"upstream exploded","type":"api_error"}`,
			wantType:  "api_error",
			wantCode:  "server_error",
			wantMsg:   "upstream exploded",
			wantCause: llm.CauseServerError,
		},
		{
			name:      "code only server error without type",
			payload:   `{"code":"server_error","message":"bad gateway mid-stream"}`,
			wantCode:  "server_error",
			wantMsg:   "bad gateway mid-stream",
			wantCause: llm.CauseServerError,
		},
		{
			name:      "upstream error type without status",
			payload:   `{"code":"upstream_stream_read_error","message":"Upstream response stream was interrupted","type":"upstream_error"}`,
			wantType:  "upstream_error",
			wantCode:  "upstream_stream_read_error",
			wantMsg:   "Upstream response stream was interrupted",
			wantCause: llm.CauseServerError,
		},
		{
			name:      "non-JSON error payload",
			payload:   `Bad Gateway: upstream closed connection`,
			wantMsg:   `Bad Gateway: upstream closed connection`,
			wantCause: llm.CauseServerError,
		},
		{
			name:      "overloaded error type",
			payload:   `{"type":"overloaded_error","message":"overloaded"}`,
			wantType:  "overloaded_error",
			wantMsg:   "overloaded",
			wantCause: llm.CauseOverloaded,
		},
		{
			name:      "invalid request type stays out of server budget",
			payload:   `{"type":"invalid_request_error","code":"bad_param","message":"bad parameter"}`,
			wantType:  "invalid_request_error",
			wantCode:  "bad_param",
			wantMsg:   "bad parameter",
			wantCause: llm.CauseBadRequest,
		},
		{
			name:      "rate limit type stays out of network budget",
			payload:   `{"type":"rate_limit_error","message":"too many requests"}`,
			wantType:  "rate_limit_error",
			wantMsg:   "too many requests",
			wantCause: llm.CauseBadRequest,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inner := errors.New("received error while streaming: " + tt.payload)
			for _, in := range []error{inner, wrappedErr{inner: inner}} {
				got := normalizeCompatError(in)
				var apiErr *llm.APIError
				if !errors.As(got, &apiErr) || apiErr == nil {
					t.Fatalf("normalizeCompatError(%T) = %T (%v), want *llm.APIError", in, got, got)
				}
				if apiErr.StatusCode != 0 {
					t.Fatalf("StatusCode = %d, want 0 for an SSE error event (no HTTP error status)", apiErr.StatusCode)
				}
				if apiErr.Type != tt.wantType || apiErr.Code != tt.wantCode || apiErr.Message != tt.wantMsg {
					t.Fatalf("normalized fields = type %q code %q msg %q, want %q/%q/%q", apiErr.Type, apiErr.Code, apiErr.Message, tt.wantType, tt.wantCode, tt.wantMsg)
				}
				if cause := llm.ClassifyStreamFailure(got, llm.StreamProgressSnapshot{Kind: llm.ProgressOutput}); cause != tt.wantCause {
					t.Fatalf("ClassifyStreamFailure = %q, want %q", cause, tt.wantCause)
				}
				if !errors.Is(got, inner) {
					t.Fatalf("original stream error not reachable through Unwrap: %v", got)
				}
			}
		})
	}
}

// wrappedErr unwraps to a typed-nil error, reproducing what an SDK error
// wrapper can surface when errors.As matches the concrete pointer type but
// leaves the target nil.
type wrappedErr struct{ inner error }

func (w wrappedErr) Error() string { return "wrapped" }
func (w wrappedErr) Unwrap() error { return w.inner }

// officialChatCompletionError drives one real official-SDK request against a
// local server answering status and body, returning the SDK error. It is the
// HTTP-level way the old go-openai RequestError cases are reproduced now that
// the compat path speaks the official SDK.
func officialChatCompletionError(t *testing.T, status int, body string) error {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)

	client := openaigo.NewClient(
		option.WithBaseURL(server.URL+"/v1/"),
		option.WithAPIKey("test-token"),
		option.WithMaxRetries(0),
	)
	_, err := client.Chat.Completions.New(context.Background(), openaigo.ChatCompletionNewParams{
		Model:    "gpt-test",
		Messages: []openaigo.ChatCompletionMessageParamUnion{openaigo.UserMessage("hi")},
	})
	if err == nil {
		t.Fatalf("the %d response must surface as an error", status)
	}
	return err
}

func TestNormalizeErrorMapsCompatAPIError(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_, _ = io.WriteString(w, `{"error":{"code":"context_length_exceeded","type":"invalid_request_error","message":"This model's maximum context length is 8192 tokens"}}`)
	}))
	defer server.Close()

	client := NewCompatLLMWithPromptCaching("sk-test", server.URL, "gpt-4o-mini", 0, 16, "", []byte(`{"stream":false}`), false)
	_, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil {
		t.Fatal("a 413 response must fail the call")
	}
	var got *llm.APIError
	if !errors.As(err, &got) || got == nil {
		t.Fatalf("a compat HTTP error must normalize to *llm.APIError, got %T: %v", err, err)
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
	// The compat transport folds the whole provider body into the message, so
	// the raw body is what a reader sees.
	wantMessage := `{"error":{"code":"context_length_exceeded","type":"invalid_request_error","message":"This model's maximum context length is 8192 tokens"}}`
	if got.Message != wantMessage {
		t.Fatalf("Message = %q, want the raw provider body %q", got.Message, wantMessage)
	}
	// The classifier this feeds must reach the same verdict it did when it
	// type-asserted the SDK error directly.
	if !llm.IsExceeded(err) {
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

// A failure body the provider did not write as the JSON error envelope — an
// empty 502 body, a raw text body, a non-envelope JSON body — still carries
// its HTTP status on the official SDK error, and the compat boundary must keep
// it: the network retry and the stream-failure classifier both act on it.
func TestNormalizeErrorMapsCompatRequestError(t *testing.T) {
	t.Parallel()

	t.Run("empty 502 body", func(t *testing.T) {
		t.Parallel()
		err := officialChatCompletionError(t, http.StatusBadGateway, "")
		var respErr *openaigo.Error
		if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusBadGateway {
			t.Fatalf("SDK error = %T (%v), want a 502 *openaigo.Error", err, err)
		}
		got := normalizeCompatError(err)
		var apiErr *llm.APIError
		if !errors.As(got, &apiErr) || apiErr == nil {
			t.Fatalf("a 502 must normalize to *llm.APIError, got %T", got)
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
	})

	t.Run("raw text body", func(t *testing.T) {
		t.Parallel()
		err := officialChatCompletionError(t, http.StatusBadGateway, "upstream JSON decoder failed")
		got := normalizeCompatError(err)
		var apiErr *llm.APIError
		if !errors.As(got, &apiErr) || apiErr == nil {
			t.Fatalf("a text failure body must normalize to *llm.APIError, got %T", got)
		}
		if apiErr.StatusCode != http.StatusBadGateway {
			t.Fatalf("StatusCode = %d, want 502", apiErr.StatusCode)
		}
		if !llm.IsRetryableNetworkError(got) {
			t.Fatal("a 502 with a text body must still be retried as server trouble")
		}
	})

	t.Run("provider envelope message", func(t *testing.T) {
		t.Parallel()
		err := officialChatCompletionError(t, http.StatusBadGateway, `{"error":{"message":"upstream JSON decoder failed","type":"provider_error"}}`)
		got := normalizeCompatError(err)
		var apiErr *llm.APIError
		if !errors.As(got, &apiErr) || apiErr == nil {
			t.Fatalf("an envelope must normalize to *llm.APIError, got %T", got)
		}
		if apiErr.Message != "upstream JSON decoder failed" {
			t.Fatalf("Message = %q, want the provider's sentence", apiErr.Message)
		}
		if apiErr.Type != "provider_error" {
			t.Fatalf("Type = %q, want provider_error", apiErr.Type)
		}
	})
}

// A failure body that is JSON but not the OpenAI error envelope — the QoQo
// gateway's {"error":"响应体读取失败"} — still carries its HTTP status. The
// official SDK reads the error field off the body and keeps the status even
// when that field is a string rather than the envelope object; normalizeCompatError
// must keep both, because losing the status turns a 502 into a status-less bad
// request the network retry gives up on without spending its budget.
func TestNormalizeErrorKeepsStatusOfNonEnvelopeJSONBody(t *testing.T) {
	t.Parallel()

	err := officialChatCompletionError(t, http.StatusBadGateway, `{"error":"响应体读取失败"}`)
	var respErr *openaigo.Error
	if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusBadGateway {
		t.Fatalf("SDK error = %T (%v), want a 502 *openaigo.Error", err, err)
	}

	got := normalizeCompatError(err)
	var apiErr *llm.APIError
	if !errors.As(got, &apiErr) || apiErr == nil {
		t.Fatalf("normalizeCompatError must produce *llm.APIError, got %T", got)
	}
	if apiErr.StatusCode != http.StatusBadGateway {
		t.Fatalf("StatusCode = %d, want 502", apiErr.StatusCode)
	}
	if apiErr.Code != "" {
		t.Fatalf("Code = %q, want empty: the body carried no provider code", apiErr.Code)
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

	for name, normalize := range map[string]func(error) error{
		"responses": normalizeError,
		"compat":    normalizeCompatError,
	} {
		if normalize(nil) != nil {
			t.Fatalf("%s: nil must stay nil", name)
		}
		plain := errors.New("connection refused")
		if got := normalize(plain); got != plain {
			t.Fatalf("%s: a non-SDK error must pass through untouched, got %#v", name, got)
		}
		// errors.As matches the SDK pointer type but leaves it nil; normalizing
		// must not dereference it or claim a status it never saw.
		var typedNil *openaigo.Error
		in := wrappedErr{inner: typedNil}
		if got := normalize(in); got != error(in) {
			t.Fatalf("%s: a typed-nil SDK error must pass through untouched, got %#v", name, got)
		}
	}
}

func TestCompatProviderErrorCodeOnlyKeepsStringCodes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"string code", `{"message":"m","code":"context_length_exceeded"}`, "context_length_exceeded"},
		{"numeric code", `{"message":"m","code":502}`, ""},
		{"null code", `{"message":"m","code":null}`, ""},
		{"bool code", `{"message":"m","code":true}`, ""},
		{"object code", `{"message":"m","code":{"x":1}}`, ""},
		{"missing code", `{"message":"m"}`, ""},
		{"empty raw", ``, ""},
		{"non-object raw", `"响应体读取失败"`, ""},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := compatProviderErrorCode(tc.raw); got != tc.want {
				t.Fatalf("compatProviderErrorCode(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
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

// The compat boundary reads the throttling detail out of the provider's
// message and deliberately never from the Retry-After header: its
// llm.APIError.RetryAfter stays zero even when the provider sent one. The
// Responses boundary keeps filling it (see the two responses tests above).
func TestNormalizeErrorAttachesRateLimitFromCompatError(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "3")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"type":"insufficient_quota","message":"You exceeded your current quota"}}`)
	}))
	defer server.Close()

	client := NewCompatLLMWithPromptCaching("sk-test", server.URL, "gpt-4o-mini", 0, 16, "", []byte(`{"stream":false}`), false)
	_, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil {
		t.Fatal("a 429 response must fail the call")
	}
	limit := llm.RateLimitFromError(err)
	if limit == nil {
		t.Fatal("a compat 429 must carry rate limit detail")
	}
	if !limit.Quota {
		t.Errorf("an exhausted quota must be classified as one: %+v", limit)
	}
	if limit.Message != "You exceeded your current quota" {
		t.Errorf("message = %q, want the provider's sentence", limit.Message)
	}
	if limit.Reason != "insufficient_quota" {
		t.Errorf("reason = %q, want insufficient_quota", limit.Reason)
	}
	var apiErr *llm.APIError
	if !errors.As(err, &apiErr) || apiErr == nil {
		t.Fatalf("error = %T %v, want *llm.APIError", err, err)
	}
	if apiErr.RetryAfter != 0 {
		t.Errorf("RetryAfter = %v, want zero: the compat boundary never read the header", apiErr.RetryAfter)
	}
}
