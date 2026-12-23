package anthropic

import (
	"errors"
	"net/http"
	"testing"

	anthropicapi "github.com/anthropics/anthropic-sdk-go"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

func TestNormalizeErrorMapsStatusWithoutRenderingText(t *testing.T) {
	t.Parallel()

	// Request and Response are deliberately left nil: the SDK's Error() panics
	// without them, which is exactly why normalizing must not stringify the
	// error eagerly.
	in := &anthropicapi.Error{StatusCode: http.StatusRequestEntityTooLarge}
	var got *llm.APIError
	if !errors.As(normalizeError(in), &got) || got == nil {
		t.Fatal("an anthropic Error must normalize to *llm.APIError")
	}
	if got.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("StatusCode = %d, want 413", got.StatusCode)
	}
	if got.Message != "" {
		t.Fatalf("Message = %q, want empty: the SDK text must stay lazy", got.Message)
	}
	if !errors.Is(normalizeError(in), error(in)) {
		t.Fatal("the original SDK error must stay reachable")
	}
	// 413 is decidable from the status alone, so this must classify without
	// ever rendering the SDK's text.
	if !llm.IsExceeded(normalizeError(in)) {
		t.Fatal("a 413 must still classify as exceeded after normalizing")
	}
}

func TestNormalizeErrorStreamEventClassifiesForNetworkBudget(t *testing.T) {
	t.Parallel()

	tests := []struct {
		body      string
		wantType  string
		wantCause llm.StreamFailureCause
	}{
		{body: `{"type":"error","error":{"type":"api_error","message":"Internal server error"}}`, wantType: "api_error", wantCause: llm.CauseServerError},
		{body: `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`, wantType: "overloaded_error", wantCause: llm.CauseOverloaded},
		{body: `{"type":"error","error":{"type":"rate_limit_error","message":"Rate limit exceeded"}}`, wantType: "rate_limit_error", wantCause: llm.CauseBadRequest},
		{body: `{"type":"error","error":{"type":"invalid_request_error","message":"bad request shape"}}`, wantType: "invalid_request_error", wantCause: llm.CauseBadRequest},
	}
	for _, tt := range tests {
		req, err := http.NewRequest(http.MethodPost, "https://api.example.com/v1/messages", nil)
		if err != nil {
			t.Fatal(err)
		}
		in := &anthropicapi.Error{
			StatusCode: http.StatusOK, // HTTP 200 stream carrying an error event
			Request:    req,
			Response:   &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: req},
		}
		if err := in.UnmarshalJSON([]byte(tt.body)); err != nil {
			t.Fatalf("UnmarshalJSON: %v", err)
		}
		got := normalizeError(in)
		var apiErr *llm.APIError
		if !errors.As(got, &apiErr) || apiErr == nil {
			t.Fatalf("normalizeError = %T, want *llm.APIError", got)
		}
		if apiErr.StatusCode != 0 || apiErr.Type != tt.wantType {
			t.Fatalf("normalized status/type = %d/%q, want 0/%q", apiErr.StatusCode, apiErr.Type, tt.wantType)
		}
		if cause := llm.ClassifyStreamFailure(got, llm.StreamProgressSnapshot{Kind: llm.ProgressOutput}); cause != tt.wantCause {
			t.Fatalf("ClassifyStreamFailure(%s) = %q, want %q", tt.body, cause, tt.wantCause)
		}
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
}
