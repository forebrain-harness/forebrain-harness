package openai

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	openaigo "github.com/openai/openai-go"
)

// normalizeError converts an official OpenAI SDK error leaving the Responses
// boundary into the vendor-neutral shape pkg/llm classifies, so that Layer 0
// never has to import the SDK. The compat (Chat Completions) boundary calls
// normalizeCompatError instead: the two boundaries report Retry-After
// differently on purpose.
//
// Errors that are not from the SDK pass through untouched; wrapping them would
// claim an HTTP status this layer never saw.
func normalizeError(err error) error {
	if err == nil {
		return nil
	}
	receivedAt := time.Now()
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

// normalizeCompatError normalizes an error leaving the Chat Completions compat
// boundary. Its observable differences from the Responses boundary are
// deliberate and pinned by the SDK golden tests: the compat path reads the
// rate-limit detail from the provider message, never from a Retry-After header,
// and leaves llm.APIError.RetryAfter zero; and its Code is only a provider
// string code — a numeric code (including the status code the transport writes
// into its normalized envelope) carries no code semantics, exactly as the old
// untyped code field never did.
func normalizeCompatError(err error) error {
	if err == nil {
		return nil
	}
	receivedAt := time.Now()
	var respErr *openaigo.Error
	if errors.As(err, &respErr) && respErr != nil {
		return &llm.APIError{
			StatusCode: respErr.StatusCode,
			Code:       compatProviderErrorCode(respErr.RawJSON()),
			Type:       respErr.Type,
			Message:    respErr.Message,
			Err:        err,
			RateLimit:  llm.ParseRateLimit(respErr.StatusCode, respErr.Message, "", receivedAt),
		}
	}
	if streamErr, ok := compatStreamEventAPIError(err); ok {
		return streamErr
	}
	return err
}

// compatProviderErrorCode extracts the provider error code only when the JSON
// carried a string; a number, boolean, object or null code carries no code
// semantics.
func compatProviderErrorCode(rawJSON string) string {
	if rawJSON == "" {
		return ""
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rawJSON), &payload); err != nil {
		return ""
	}
	raw, ok := payload["code"]
	if !ok {
		return ""
	}
	var code string
	if err := json.Unmarshal(raw, &code); err != nil {
		return ""
	}
	return code
}

// sseStreamErrorPrefix is the fixed template openai-go's SSE decoder formats
// an {"error":...} event with (fmt.Errorf("received error while streaming: %s",
// errorValue)), which drops the structured fields into plain text.
const sseStreamErrorPrefix = "received error while streaming: "

// compatStreamEventAPIError turns an SDK SSE error-frame string back into a
// typed stream-event APIError so retry/recovery layers classify it like the
// provider error event it is, instead of an untyped CauseUnknown. Code, Type
// and Message are read from the frame's error object; Code keeps string codes
// only, matching normalizeCompatError's rule.
func compatStreamEventAPIError(err error) (*llm.APIError, bool) {
	var frame string
	for cur := err; cur != nil; {
		// A typed-nil SDK error in the chain must never have Error/Unwrap called.
		rv := reflect.ValueOf(cur)
		if rv.Kind() == reflect.Pointer && rv.IsNil() {
			break
		}
		if s := cur.Error(); strings.HasPrefix(s, sseStreamErrorPrefix) {
			frame = strings.TrimSpace(strings.TrimPrefix(s, sseStreamErrorPrefix))
			break
		}
		cur = errors.Unwrap(cur)
	}
	if frame == "" {
		return nil, false
	}
	var payload struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal([]byte(frame), &payload) // non-JSON frame keeps raw frame as message
	typ := strings.TrimSpace(payload.Type)
	msg := strings.TrimSpace(payload.Message)
	if msg == "" {
		msg = frame
	} else {
		msg = streamEventInnerMessage(msg)
	}
	return &llm.APIError{
		StatusCode:  0,
		Type:        typ,
		Code:        compatProviderErrorCode(frame),
		Message:     msg,
		Err:         err,
		StreamEvent: true,
	}, true
}

// streamEventInnerMessage unwraps the raw request body that the compat
// pre-processor (normalizeOpenAIProviderErrorForSDK) placed inside the frame's
// message field, so Message carries the human sentence rather than raw JSON.
func streamEventInnerMessage(msg string) string {
	trimmed := strings.TrimSpace(msg)
	if !strings.HasPrefix(trimmed, "{") {
		return msg
	}
	var nested struct {
		Message string `json:"message"`
		Error   struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(trimmed), &nested); err != nil {
		return msg
	}
	if inner := strings.TrimSpace(nested.Message); inner != "" {
		return inner
	}
	if inner := strings.TrimSpace(nested.Error.Message); inner != "" {
		return inner
	}
	return msg
}
