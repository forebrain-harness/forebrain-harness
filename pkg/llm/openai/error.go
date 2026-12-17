package openai

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	openaigo "github.com/openai/openai-go"
	openaiclient "github.com/sashabaranov/go-openai"
)

// normalizeError converts an OpenAI SDK error into the vendor-neutral shape
// pkg/llm classifies, so that Layer 0 never has to import either SDK.
//
// Two SDKs are in play: go-openai for chat-completions-compatible endpoints
// and openai-go for the Responses API. Both are handled here because both are
// this package's business and neither is anyone else's.
//
// Errors that are not from either SDK pass through untouched; wrapping them
// would claim an HTTP status this layer never saw.
func normalizeError(err error) error {
	if err == nil {
		return nil
	}
	receivedAt := time.Now()
	// A RequestError is checked before the APIError it may wrap. When a failure
	// body is JSON but not the OpenAI error envelope (e.g. {"error":"…"} with a
	// string where the envelope object belongs), go-openai attaches a zero-value
	// inner *APIError to the RequestError, and errors.As reaches that inner error
	// through RequestError.Unwrap. Reading it first would drop the RequestError's
	// real status — a 502 then normalizes to 0 and the retry table reads a bad
	// request instead of server trouble, giving up without spending the budget.
	// The outer RequestError carries the authoritative HTTP status.
	var reqErr *openaiclient.RequestError
	if errors.As(err, &reqErr) && reqErr != nil {
		// The provider wrote no sentence when the body is empty; leaving
		// Message empty lets the explainer say what happened and the status,
		// rather than repeating the status line as if it were prose.
		return &llm.APIError{
			StatusCode: reqErr.HTTPStatusCode,
			Message:    strings.TrimSpace(string(reqErr.Body)),
			Err:        err,
			RateLimit:  llm.ParseRateLimit(reqErr.HTTPStatusCode, string(reqErr.Body), "", receivedAt),
		}
	}
	var compatErr *openaiclient.APIError
	if errors.As(err, &compatErr) && compatErr != nil {
		// go-openai keeps no copy of the response, so the body this package
		// folded into Message is the only payload left to read.
		return &llm.APIError{
			StatusCode: compatErr.HTTPStatusCode,
			Code:       codeString(compatErr.Code),
			Type:       compatErr.Type,
			Message:    compatErr.Message,
			Err:        err,
			RateLimit:  llm.ParseRateLimit(compatErr.HTTPStatusCode, compatErr.Message, "", receivedAt),
		}
	}
	var respErr *openaigo.Error
	if errors.As(err, &respErr) && respErr != nil {
		return &llm.APIError{
			StatusCode: respErr.StatusCode,
			Code:       respErr.Code,
			Type:       respErr.Type,
			Message:    respErr.Message,
			Err:        err,
			RateLimit: llm.ParseRateLimit(
				respErr.StatusCode,
				respErr.RawJSON(),
				retryAfterHeader(respErr.Response),
				receivedAt,
			),
			RetryAfter: llm.ParseRetryAfter(retryAfterHeader(respErr.Response), receivedAt),
		}
	}
	return err
}

// retryAfterHeader reads Retry-After off a response the SDK kept. The response
// is the SDK's to populate, so it may legitimately be absent on an error the
// SDK built by hand.
func retryAfterHeader(resp *http.Response) string {
	if resp == nil {
		return ""
	}
	return resp.Header.Get("Retry-After")
}

// codeString renders go-openai's untyped Code field. Only a string or a
// Stringer can carry a provider error code; anything else (a number, say) has
// no code semantics to preserve and normalizes to empty.
func codeString(code any) string {
	switch v := code.(type) {
	case string:
		return v
	case fmt.Stringer:
		return v.String()
	default:
		return ""
	}
}
