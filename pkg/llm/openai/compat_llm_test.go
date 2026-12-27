package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	openaigo "github.com/openai/openai-go"
)

func TestOpenAIPromptCacheKeyRoundTripperInjectsContextKey(t *testing.T) {
	var received map[string]any
	rt := &openAIPromptCacheKeyRoundTripper{inner: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		if err := json.NewDecoder(req.Body).Decode(&received); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		return openAICompatTestHTTPResponse(t), nil
	})}
	req, err := http.NewRequest(http.MethodPost, "https://api.openai.com/v1/chat/completions", strings.NewReader(`{"model":"gpt-test"}`))
	if err != nil {
		t.Fatal(err)
	}
	req = req.WithContext(llm.WithPromptCacheKey(req.Context(), "root-session"))
	if _, err := rt.RoundTrip(req); err != nil {
		t.Fatal(err)
	}
	if got := received["prompt_cache_key"]; got != "root-session" {
		t.Fatalf("prompt_cache_key=%v", got)
	}
}

func TestCompatMessageToOpenAIExcludesInternalToolTiming(t *testing.T) {
	timing := llm.NewExecutionTiming(time.Now(), time.Now().Add(time.Second))
	msg := llm.ToolResultMessage("call-1", llm.Text("done"))
	msg.ToolExecutionTiming = &timing

	projected, _ := compatMessageToOpenAI(msg, "test")
	raw, err := json.Marshal(projected)
	if err != nil {
		t.Fatalf("marshal projected message: %v", err)
	}
	if strings.Contains(string(raw), "tool_execution_timing") || strings.Contains(string(raw), "started_at") {
		t.Fatalf("internal timing leaked into provider payload: %s", raw)
	}
	if projected.ToolCallID != "call-1" {
		t.Fatalf("tool_call_id=%q want call-1", projected.ToolCallID)
	}
}

// Reasoning goes back as reasoning_content to every OpenAI-compatible model,
// as the text a reader can see (owner 2026-12-14). It used to go only to the
// model that wrote it, so a model switched to mid-conversation found no
// reasoning on any earlier turn: GLM-5.4 on bigmodel reads that as a
// conversation that does not think, and reasons no more for the rest of the
// session — the terminal then never drew another "Thought for" card. A carry
// recorded without a model replays as it always did. What is not text is not
// replayed: a Responses item that holds nothing but its encrypted content has
// nothing another model could read.
func TestCompatReasoningReplaysItsTextToEveryModel(t *testing.T) {
	answer := compatMessageFromOpenAI(compatChatResponseMessage{
		Role:             llm.RoleAssistant,
		ReasoningContent: "check the list first",
		ToolCalls:        []llm.ToolCall{{ID: "call-1", Type: "function", Function: llm.FunctionCall{Name: "shell", Arguments: "{}"}}},
	}, "glm-5.3-flash", "")
	if answer.ReasoningModel != "glm-5.3-flash" {
		t.Fatalf("answer reasoning model = %q, want glm-5.3-flash", answer.ReasoningModel)
	}
	if got, _ := compatMessageToOpenAI(answer, "glm-5.3-flash"); got.ReasoningContent != "check the list first" {
		t.Fatalf("own model got reasoning %q", got.ReasoningContent)
	}
	other, _ := compatMessageToOpenAI(answer, "deepseek-v4.1-flash")
	if other.ReasoningContent != "check the list first" || other.Name != "" {
		t.Fatalf("another model got reasoning %q name %q, want the text and no participant name", other.ReasoningContent, other.Name)
	}

	legacy := answer
	legacy.ReasoningModel = ""
	if got, _ := compatMessageToOpenAI(legacy, "deepseek-v4.1-flash"); got.ReasoningContent != "check the list first" {
		t.Fatalf("unstamped carry got reasoning %q, want it replayed as before", got.ReasoningContent)
	}

	encrypted := llm.AssistantMessage([]llm.ContentPart{llm.Text("hi")})
	encrypted.Name = llm.Encode([]llm.Item{{ID: "rs_1", EncryptedContent: "opaque"}})
	if got, _ := compatMessageToOpenAI(encrypted, "test"); got.ReasoningContent != "" || got.Name != "" {
		t.Fatalf("a Responses payload without a readable summary was projected: reasoning %q name %q", got.ReasoningContent, got.Name)
	}
}

// The thinking another protocol recorded is a model's reasoning inside that
// protocol's envelope. The text is readable and goes back to every
// OpenAI-compatible model; the envelope — an Anthropic signature, a Gemini
// thoughtSignature, the payload's own JSON — is ciphertext or wire detail
// another provider cannot use, and stays out of the request. A carry that
// holds nothing but ciphertext has nothing another model can read, and
// replays nothing.
func TestCompatProjectsReadableThinkingOfEveryProtocol(t *testing.T) {
	thinking := llm.Message{
		Role:           llm.RoleAssistant,
		Parts:          []llm.ContentPart{llm.Text("answer")},
		Name:           llm.EncodeThinking([]llm.ThinkingBlock{{Thinking: "first", Signature: "sig=="}, {Thinking: "second", Signature: "sig2=="}}),
		ReasoningModel: "GLM-5.4",
	}
	assertProjected := func(name string, msg llm.Message, want string, ciphertext ...string) {
		t.Helper()
		for _, model := range []string{"glm-5.4", "deepseek-v4.1-flash"} {
			projected, _ := compatMessageToOpenAI(msg, model)
			if projected.ReasoningContent != want || projected.Name != "" {
				t.Fatalf("%s for %s: reasoning %q name %q, want %q and no participant name", name, model, projected.ReasoningContent, projected.Name, want)
			}
			raw, err := json.Marshal(projected)
			if err != nil {
				t.Fatalf("%s: marshal projected message: %v", name, err)
			}
			for _, leak := range append([]string{llm.Prefix, "anthropic_thinking_v1"}, ciphertext...) {
				if strings.Contains(string(raw), leak) {
					t.Fatalf("%s for %s: the carry's envelope leaked %q into %s", name, model, leak, raw)
				}
			}
		}
	}
	assertNothing := func(name string, msg llm.Message) {
		t.Helper()
		projected, _ := compatMessageToOpenAI(msg, "glm-5.4")
		if projected.ReasoningContent != "" || projected.Name != "" {
			t.Fatalf("%s was projected: reasoning %q name %q", name, projected.ReasoningContent, projected.Name)
		}
	}

	assertProjected("Anthropic thinking", thinking, "first\nsecond", "sig==", "sig2==")

	redacted := thinking
	redacted.Name = llm.EncodeThinking([]llm.ThinkingBlock{{Redacted: true, Data: "ciphertext"}})
	assertNothing("a redacted thinking block", redacted)

	gemini := thinking
	gemini.Name = llm.EncodeGeminiParts([]llm.GeminiPart{{Kind: "thought", Text: "a thought summary", Signature: "opaque"}, {Kind: "text", Text: "answer"}})
	assertProjected("Gemini thought", gemini, "a thought summary", "opaque")

	summary := thinking
	summary.Name = llm.Encode([]llm.Item{{ID: "rs_1", Summary: []string{"a reasoning summary"}, EncryptedContent: "opaque"}})
	assertProjected("Responses summary", summary, "a reasoning summary", "opaque")
}

// The conversation this rule exists for: a session switches models and keeps
// its earlier turns, and the request to the new model carries their thinking.
// The regression is a session that switched from an Anthropic-protocol GLM to
// bigmodel's OpenAI-compatible one and sent 127 assistant turns with no
// reasoning among them; GLM-5.4 reasoned in none of the 124 calls that
// followed.
func TestCompatReplaysEarlierModelsThinkingOnTheWire(t *testing.T) {
	t.Parallel()

	var body map[string]any
	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":false}`), func(r *http.Request) (*http.Response, error) {
		payload, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(payload, &body); err != nil {
			return nil, err
		}
		rec := httptestResponseRecorder{header: http.Header{}}
		writeOpenAICompatTestResponse(t, &rec)
		return rec.response(), nil
	})
	earlier := llm.Message{
		Role:           llm.RoleAssistant,
		Parts:          []llm.ContentPart{llm.Text("an earlier answer")},
		Name:           llm.EncodeThinking([]llm.ThinkingBlock{{Thinking: "the earlier model's thinking", Signature: "sig=="}}),
		ReasoningModel: "GLM-5.4",
	}
	history := []llm.Message{
		llm.UserMessage(llm.Text("a first question")),
		earlier,
		llm.UserMessage(llm.Text("and now?")),
	}
	if _, err := client.Execute(context.Background(), history, nil); err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	messages, _ := body["messages"].([]any)
	if len(messages) != len(history) {
		t.Fatalf("request sent %d messages, want %d", len(messages), len(history))
	}
	turn, _ := messages[1].(map[string]any)
	if turn[llm.CompatReasoningField] != "the earlier model's thinking" || turn["content"] != "an earlier answer" {
		t.Fatalf("the earlier turn went out as %#v, want its thinking under reasoning_content beside its answer", turn)
	}
	raw, err := json.Marshal(turn)
	if err != nil {
		t.Fatalf("marshal earlier turn: %v", err)
	}
	if strings.Contains(string(raw), "sig==") || strings.Contains(string(raw), llm.Prefix) {
		t.Fatalf("the other protocol's envelope went out with the thinking: %s", raw)
	}
}

// A provider that names its reasoning field does not read reasoning_content,
// so another model's thinking reaches a model behind it only under that name.
// The name is the one the provider's own earlier replies in this conversation
// were recorded under; until there is one, the text goes out under the default
// name, exactly as the provider's own first reply does.
func TestCompatReplaysAnotherModelsThinkingUnderTheTargetsField(t *testing.T) {
	t.Parallel()

	earlier := llm.Message{
		Role:           llm.RoleAssistant,
		Parts:          []llm.ContentPart{llm.Text("an earlier answer")},
		Name:           llm.EncodeThinking([]llm.ThinkingBlock{{Thinking: "the earlier model's thinking", Signature: "sig=="}}),
		ReasoningModel: "GLM-5.4",
	}
	own := compatMessageFromOpenAI(compatChatResponseMessage{
		Role:             llm.RoleAssistant,
		ReasoningContent: "this provider's own reply",
		Content:          "a later answer",
	}, "gpt-test", "reasoning")
	for _, tc := range []struct {
		name    string
		history []llm.Message
		wantKey string
	}{
		{"no reply of the target model yet", []llm.Message{llm.UserMessage(llm.Text("a first question")), earlier, llm.UserMessage(llm.Text("and now?"))}, llm.CompatReasoningField},
		{"beside the target model's own reply", []llm.Message{llm.UserMessage(llm.Text("a first question")), earlier, llm.UserMessage(llm.Text("again?")), own, llm.UserMessage(llm.Text("and now?"))}, "reasoning"},
	} {
		var body map[string]any
		client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":false}`), func(r *http.Request) (*http.Response, error) {
			payload, err := io.ReadAll(r.Body)
			if err != nil {
				return nil, err
			}
			if err := json.Unmarshal(payload, &body); err != nil {
				return nil, err
			}
			rec := httptestResponseRecorder{header: http.Header{}}
			rec.Header().Set("Content-Type", "application/json")
			_, _ = rec.Write([]byte(`{"id":"chatcmpl-test","object":"chat.completion","created":1,"model":"gpt-test","choices":[{"index":0,"message":{"role":"assistant","reasoning":"thinking","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`))
			return rec.response(), nil
		})
		if _, err := client.Execute(context.Background(), tc.history, nil); err != nil {
			t.Fatalf("%s: Execute returned error: %v", tc.name, err)
		}
		messages, _ := body["messages"].([]any)
		if len(messages) != len(tc.history) {
			t.Fatalf("%s: request sent %d messages, want %d", tc.name, len(messages), len(tc.history))
		}
		turn, _ := messages[1].(map[string]any)
		if turn[tc.wantKey] != "the earlier model's thinking" {
			t.Fatalf("%s: the earlier turn went out as %#v, want its thinking under %s", tc.name, turn, tc.wantKey)
		}
		if tc.wantKey != llm.CompatReasoningField {
			if _, present := turn[llm.CompatReasoningField]; present {
				t.Fatalf("%s: the earlier turn carried both names: %#v", tc.name, turn)
			}
		}
	}
}

// A conversation whose earlier reasoning is ciphertext only cannot hand any
// of it to the model asked, and the person is told so, in the conversation,
// before the request goes out (owner 2026-12-14). The request itself is the
// one the projection makes: nothing of the ciphertext on the wire.
func TestCompatTellsWhenEarlierReasoningIsUnreadable(t *testing.T) {
	t.Parallel()

	var notices []llm.ResponseNotice
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{OnResponseNotice: func(n llm.ResponseNotice) {
		notices = append(notices, n)
	}})
	var body map[string]any
	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":false}`), func(r *http.Request) (*http.Response, error) {
		payload, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(payload, &body); err != nil {
			return nil, err
		}
		rec := httptestResponseRecorder{header: http.Header{}}
		writeOpenAICompatTestResponse(t, &rec)
		return rec.response(), nil
	})
	earlier := llm.Message{
		Role:           llm.RoleAssistant,
		Parts:          []llm.ContentPart{llm.Text("an earlier answer")},
		Name:           llm.EncodeThinking([]llm.ThinkingBlock{{Redacted: true, Data: "ciphertext"}}),
		ReasoningModel: "kimi-k3.1-pro",
	}
	history := []llm.Message{
		llm.UserMessage(llm.Text("a conversation nobody has told about, for the unreadable-reasoning notice")),
		earlier,
		llm.UserMessage(llm.Text("and now?")),
	}
	if _, err := client.Execute(ctx, history, nil); err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if len(notices) != 1 || notices[0].Kind != llm.ResponseNoticeReasoningUnreadable {
		t.Fatalf("notices = %#v, want one that the earlier reasoning is unreadable", notices)
	}
	if !strings.Contains(notices[0].Text, "gpt-test") {
		t.Fatalf("notice does not name the model asked: %q", notices[0].Text)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	if strings.Contains(string(raw), "ciphertext") || strings.Contains(string(raw), llm.Prefix) {
		t.Fatalf("the ciphertext went out with the request: %s", raw)
	}
}

// A carry this build cannot read — a version a newer build wrote, or one
// damaged on the way — is not text. To any model, the request carries neither
// its JSON as reasoning nor a participant name.
func TestCompatSendsNothingOfAnUnreadableCarry(t *testing.T) {
	t.Parallel()

	var body map[string]any
	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":false}`), func(r *http.Request) (*http.Response, error) {
		payload, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(payload, &body); err != nil {
			return nil, err
		}
		rec := httptestResponseRecorder{header: http.Header{}}
		writeOpenAICompatTestResponse(t, &rec)
		return rec.response(), nil
	})
	unreadable := llm.Prefix + `{"version":"a_newer_build_v1","blocks":[{"thinking":"thought"}]}`
	for _, model := range []string{"glm-5.4", "GLM-5.4"} {
		earlier := llm.Message{
			Role:           llm.RoleAssistant,
			Parts:          []llm.ContentPart{llm.Text("an earlier answer")},
			Name:           unreadable,
			ReasoningModel: model,
		}
		body = nil
		history := []llm.Message{
			llm.UserMessage(llm.Text("a first question")),
			earlier,
			llm.UserMessage(llm.Text("and now?")),
		}
		if _, err := client.Execute(context.Background(), history, nil); err != nil {
			t.Fatalf("reasoning model %s: Execute returned error: %v", model, err)
		}
		messages, _ := body["messages"].([]any)
		if len(messages) != len(history) {
			t.Fatalf("reasoning model %s: request sent %d messages, want %d", model, len(messages), len(history))
		}
		turn, _ := messages[1].(map[string]any)
		if turn["content"] != "an earlier answer" || len(turn) != 2 {
			t.Fatalf("reasoning model %s: the earlier turn went out as %#v, want its role and answer alone", model, turn)
		}
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		if strings.Contains(string(raw), "a_newer_build_v1") || strings.Contains(string(raw), llm.Prefix) {
			t.Fatalf("reasoning model %s: the unreadable carry's JSON went out: %s", model, raw)
		}
	}
}

func TestOpenAICompatLLMUsesDefaultChatCompletionsPath(t *testing.T) {
	t.Parallel()

	seen := make(chan string, 1)
	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":false}`), func(r *http.Request) (*http.Response, error) {
		seen <- r.URL.Path
		return openAICompatTestHTTPResponse(t), nil
	})
	res, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if got := res.Message.TextContent(); got != "ok" {
		t.Fatalf("message content = %q, want ok", got)
	}
	if got := <-seen; got != "/v1/chat/completions" {
		t.Fatalf("request path = %q, want /v1/chat/completions", got)
	}
}

func TestOpenAICompatLLMRewritesChatCompletionsPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		basePath     string
		apiPath      string
		wantPath     string
		wantRawQuery string
	}{
		{
			name:     "base URL version prefix",
			basePath: "/v1",
			apiPath:  "/responses",
			wantPath: "/v1/responses",
		},
		{
			name:     "api path owns version prefix",
			basePath: "",
			apiPath:  "/v1/responses",
			wantPath: "/v1/responses",
		},
		{
			name:         "api path query",
			basePath:     "/openai",
			apiPath:      "/deployments/test/chat/completions?api-version=2026-05-08",
			wantPath:     "/openai/deployments/test/chat/completions",
			wantRawQuery: "api-version=2026-05-08",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			seen := make(chan *http.Request, 1)
			client := newTestOpenAICompatLLMWithParams(t, tt.basePath, tt.apiPath, []byte(`{"stream":false}`), func(r *http.Request) (*http.Response, error) {
				seen <- r.Clone(r.Context())
				return openAICompatTestHTTPResponse(t), nil
			})
			res, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
			if err != nil {
				t.Fatalf("Execute returned error: %v", err)
			}
			if got := res.Message.TextContent(); got != "ok" {
				t.Fatalf("message content = %q, want ok", got)
			}
			req := <-seen
			if got := req.URL.Path; got != tt.wantPath {
				t.Fatalf("request path = %q, want %q", got, tt.wantPath)
			}
			if got := req.URL.RawQuery; got != tt.wantRawQuery {
				t.Fatalf("request raw query = %q, want %q", got, tt.wantRawQuery)
			}
		})
	}
}

func TestOpenAIChatCompletionRequestMergedUsesMaxCompletionTokensForGPT5(t *testing.T) {
	t.Parallel()

	req, err := openAIChatCompletionRequestMerged("gpt-5.5", 1, 2048, nil, nil, nil)
	if err != nil {
		t.Fatalf("openAIChatCompletionRequestMerged returned error: %v", err)
	}
	if !req.params.MaxCompletionTokens.Valid() || req.params.MaxCompletionTokens.Value != 2048 {
		t.Fatalf("MaxCompletionTokens = %+v, want 2048", req.params.MaxCompletionTokens)
	}
	if req.params.MaxTokens.Valid() {
		t.Fatalf("MaxTokens = %+v, want unset", req.params.MaxTokens)
	}
}

func TestOpenAIChatCompletionRequestMergedIgnoresOverlayMaxTokensForReasoningModel(t *testing.T) {
	t.Parallel()

	req, err := openAIChatCompletionRequestMerged(
		"gpt-5.5",
		1,
		1024,
		[]byte(`{"max_tokens":4096}`),
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("openAIChatCompletionRequestMerged returned error: %v", err)
	}
	if !req.params.MaxCompletionTokens.Valid() || req.params.MaxCompletionTokens.Value != 1024 {
		t.Fatalf("MaxCompletionTokens = %+v, want 1024", req.params.MaxCompletionTokens)
	}
	if req.params.MaxTokens.Valid() {
		t.Fatalf("MaxTokens = %+v, want unset", req.params.MaxTokens)
	}
}

func TestOpenAIChatCompletionRequestMergedKeepsMaxTokensForNonReasoningModel(t *testing.T) {
	t.Parallel()

	req, err := openAIChatCompletionRequestMerged("gpt-4o-mini", 1, 512, nil, nil, nil)
	if err != nil {
		t.Fatalf("openAIChatCompletionRequestMerged returned error: %v", err)
	}
	if !req.params.MaxTokens.Valid() || req.params.MaxTokens.Value != 512 {
		t.Fatalf("MaxTokens = %+v, want 512", req.params.MaxTokens)
	}
	if req.params.MaxCompletionTokens.Valid() {
		t.Fatalf("MaxCompletionTokens = %+v, want unset", req.params.MaxCompletionTokens)
	}
}

func TestOpenAICompatLLMPreservesRawProviderErrorBody(t *testing.T) {
	t.Parallel()

	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":false}`), func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusBadGateway,
			Status:     http.StatusText(http.StatusBadGateway),
			Header:     http.Header{"Content-Type": []string{"text/plain"}},
			Body:       io.NopCloser(strings.NewReader("upstream JSON decoder failed")),
		}, nil
	})

	_, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "upstream JSON decoder failed") {
		t.Fatalf("error = %q, want raw provider body", msg)
	}
	if strings.Contains(msg, "unexpected end of JSON input") {
		t.Fatalf("error = %q, want raw provider body without JSON decoder noise", msg)
	}
}

// A caller-supplied transport without SetBase (QoQo's, by design) drops this
// client's own wrappers, so the SDK reads the gateway's response itself. An
// empty 502 body then reaches the SDK as a bare failure response with no JSON
// envelope; the HTTP status must survive that shape or the network retry has
// nothing to act on.
func TestOpenAICompatLLMRequestErrorKeepsTheHTTPStatus(t *testing.T) {
	t.Parallel()

	transport := roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusBadGateway,
			Status:     "502 Bad Gateway",
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader("")),
		}, nil
	})
	client := NewCompatLLMWithTransport("", "http://example.invalid/v1", "gpt-test", 0, 16, "", []byte(`{"stream":true}`), transport)

	_, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil {
		t.Fatal("expected error")
	}
	if got := llm.HTTPStatusOf(err); got != http.StatusBadGateway {
		t.Fatalf("HTTPStatusOf(err) = %d, want 502 (err = %v)", got, err)
	}
	if !llm.IsRetryableNetworkError(err) {
		t.Fatalf("IsRetryableNetworkError(%v) = false, want true", err)
	}
}

func TestOpenAICompatLLMParsesReasoningAliasToolCallUnary(t *testing.T) {
	t.Parallel()

	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":false}`), func(r *http.Request) (*http.Response, error) {
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"id":      "chatcmpl-test",
			"object":  "chat.completion",
			"created": 1,
			"model":   "test",
			"choices": []map[string]any{{
				"index": 0,
				"message": map[string]any{
					"role":       "assistant",
					"content":    nil,
					"tool_calls": []any{},
					"reasoning":  "<tool_call>\n<function=find-skills>\n</function>\n</tool_call>",
				},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{
				"prompt_tokens":     3,
				"completion_tokens": 2,
				"total_tokens":      5,
			},
		}
		if err := json.NewEncoder(&rec).Encode(resp); err != nil {
			t.Fatalf("encode response: %v", err)
		}
		return rec.response(), nil
	})

	res, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("find skill"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if res == nil || res.Message == nil {
		t.Fatalf("expected non-nil result message")
	}
	if got := len(res.Message.ToolCalls); got != 1 {
		t.Fatalf("tool call count = %d, want 1", got)
	}
	call := res.Message.ToolCalls[0]
	if call.Type != llm.ToolTypeFunction {
		t.Fatalf("tool call type = %q, want %q", call.Type, llm.ToolTypeFunction)
	}
	if call.Function.Name != "find-skills" {
		t.Fatalf("tool name = %q, want find-skills", call.Function.Name)
	}
	if call.Function.Arguments != `{}` {
		t.Fatalf("tool arguments = %q, want {}", call.Function.Arguments)
	}
}

func TestOpenAICompatLLMSurfacesReasoningOnlyResponseAsContent(t *testing.T) {
	t.Parallel()

	// Reasoning-only response: model emitted thinking content but no real
	// content and no parseable tool call (XML brackets missing). Without
	// surfacing, the orchestrator rejects this turn as "empty assistant
	// response after tool execution".
	reasoningText := "function=read_file>\nparameter=file_path>\ninternal/tui/composer.go\nparameter>\n"
	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":false}`), func(r *http.Request) (*http.Response, error) {
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"id":      "chatcmpl-test",
			"object":  "chat.completion",
			"created": 1,
			"model":   "test",
			"choices": []map[string]any{{
				"index": 0,
				"message": map[string]any{
					"role":      "assistant",
					"content":   nil,
					"reasoning": reasoningText,
				},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{
				"prompt_tokens":     1,
				"completion_tokens": 1,
				"total_tokens":      2,
			},
		}
		if err := json.NewEncoder(&rec).Encode(resp); err != nil {
			t.Fatalf("encode response: %v", err)
		}
		return rec.response(), nil
	})

	res, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("go"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if res == nil || res.Message == nil {
		t.Fatalf("expected non-nil result message")
	}
	if got := len(res.Message.ToolCalls); got != 0 {
		t.Fatalf("tool call count = %d, want 0", got)
	}
	text := strings.TrimSpace(res.Message.TextContent())
	if text == "" {
		t.Fatalf("expected reasoning text surfaced as visible content, got empty")
	}
	if !strings.Contains(text, "internal/tui/composer.go") {
		t.Fatalf("expected surfaced text to contain reasoning, got %q", text)
	}
	if !strings.HasPrefix(text, "```thinking") || !strings.HasSuffix(text, "```") {
		t.Fatalf("expected reasoning wrapped in fenced code block, got %q", text)
	}
	// The carry stays: it is what records which model produced this reasoning,
	// and the fence is sent back to that model and to no other.
	if !strings.HasPrefix(res.Message.Name, openAIReasoningCarryPrefix) {
		t.Fatalf("expected reasoning carry kept to record the producer, got %q", res.Message.Name)
	}
	if got := res.Message.ReasoningModel; got != "gpt-test" {
		t.Fatalf("reasoning model = %q, want the client's own model gpt-test", got)
	}
}

// A fence reply goes back to the model that produced it and to no other: to
// another model the fence would pass that reasoning off as an answer this
// conversation gave. The producer gets the fence as content and nothing else —
// repeating the reasoning as reasoning_content would send it twice.
func TestCompatThinkingFenceGoesOnlyToItsProducer(t *testing.T) {
	fence := compatMessageFromOpenAI(compatChatResponseMessage{
		Role:             llm.RoleAssistant,
		ReasoningContent: "weigh A against B",
	}, "glm-5.3", "")
	if !llm.ThinkingFenceOnly(fence) {
		t.Fatalf("promoted reasoning-only reply is not a bare fence: %#v", fence.Parts)
	}
	history := []llm.Message{
		llm.UserMessage(llm.Text("which one?")),
		fence,
		llm.UserMessage(llm.Text("answer anyway")),
	}

	own := compatMessagesToOpenAI(history, "glm-5.3", nil)
	if len(own) != 3 {
		t.Fatalf("own model got %d messages, want 3", len(own))
	}
	middle := own[1]
	if want := llm.ThinkingFence("weigh A against B"); middle.Content != want {
		t.Fatalf("own model got content %q, want %q", middle.Content, want)
	}
	if middle.ReasoningContent != "" {
		t.Fatalf("own model got the reasoning twice as reasoning_content %q", middle.ReasoningContent)
	}
	if middle.Name != "" {
		t.Fatalf("own model got a participant name %q", middle.Name)
	}

	other := compatMessagesToOpenAI(history, "deepseek-v4-flash", nil)
	if len(other) != 2 {
		t.Fatalf("another model got %d messages, want 2", len(other))
	}
	for _, m := range other {
		if m.Role == llm.RoleAssistant {
			t.Fatalf("another model received the fence reply: %#v", m)
		}
	}
}

// What the producing model receives must not change: the fence as content, no
// reasoning_content, no name. This pins the wire bytes of that message.
func TestCompatProducerFenceBytesUnchanged(t *testing.T) {
	fence := compatMessageFromOpenAI(compatChatResponseMessage{
		Role:             llm.RoleAssistant,
		ReasoningContent: "weigh A against B",
	}, "glm-5.3", "")
	projected := compatMessagesToOpenAI([]llm.Message{fence}, "glm-5.3", nil)
	if len(projected) != 1 {
		t.Fatalf("producer got %d messages, want 1", len(projected))
	}
	got, err := json.Marshal(projected[0])
	if err != nil {
		t.Fatalf("marshal projected message: %v", err)
	}
	// The shape the producer received before this change: a role and the fence
	// as content, and no other field at all.
	want, err := json.Marshal(struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}{Role: "assistant", Content: llm.ThinkingFence("weigh A against B")})
	if err != nil {
		t.Fatalf("marshal expected message: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("producer bytes changed:\n got %s\nwant %s", got, want)
	}
}

// A fence that records no producer — every one stored before producers were
// kept — and a fence another protocol produced for a different model are sent
// to nobody: nothing proves whose reasoning it is.
func TestCompatDropsUnattributedAndForeignFences(t *testing.T) {
	unattributed := llm.Message{
		Role:  llm.RoleAssistant,
		Parts: []llm.ContentPart{llm.Text(llm.ThinkingFence("old reasoning"))},
	}
	responsesFence := llm.Message{
		Role:           llm.RoleAssistant,
		Parts:          []llm.ContentPart{llm.Text(llm.ThinkingFence("responses reasoning"))},
		Name:           llm.Encode([]llm.Item{{ID: "rs_1", Summary: []string{"x"}}}),
		ReasoningModel: "gpt-5.4-mini",
	}
	for _, tc := range []struct {
		name string
		msg  llm.Message
	}{
		{"unattributed", unattributed},
		{"another protocol's producer", responsesFence},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := compatMessagesToOpenAI([]llm.Message{tc.msg}, "glm-5.3", nil); len(got) != 0 {
				t.Fatalf("fence was sent to a model that did not produce it: %#v", got)
			}
		})
	}
	// The model that did produce it still gets it, as content only.
	own := compatMessagesToOpenAI([]llm.Message{responsesFence}, "gpt-5.4-mini", nil)
	if len(own) != 1 {
		t.Fatalf("producer got %d messages, want 1", len(own))
	}
	if want := llm.ThinkingFence("responses reasoning"); own[0].Content != want || own[0].ReasoningContent != "" || own[0].Name != "" {
		t.Fatalf("producer got content %q reasoning %q name %q, want %q and neither", own[0].Content, own[0].ReasoningContent, own[0].Name, want)
	}
}

func TestOpenAICompatLLMParsesReasoningAliasToolCallStream(t *testing.T) {
	t.Parallel()

	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "text/event-stream")
		var body bytes.Buffer
		body.WriteString("data: ")
		body.WriteString(`{"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`)
		body.WriteString("\n\n")
		body.WriteString("data: ")
		body.WriteString("{\"id\":\"2\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"test\",\"choices\":[{\"index\":0,\"delta\":{\"reasoning\":\"<tool_call>\\n<function=find-skills>\\n</function>\\n</tool_call>\"},\"finish_reason\":null}]}")
		body.WriteString("\n\n")
		body.WriteString("data: ")
		body.WriteString(`{"id":"3","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		body.WriteString("\n\n")
		body.WriteString("data: [DONE]\n\n")
		_, _ = rec.Write(body.Bytes())
		return rec.response(), nil
	})

	res, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("find skill"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if res == nil || res.Message == nil {
		t.Fatalf("expected non-nil result message")
	}
	if got := len(res.Message.ToolCalls); got != 1 {
		t.Fatalf("tool call count = %d, want 1", got)
	}
	call := res.Message.ToolCalls[0]
	if call.Function.Name != "find-skills" {
		t.Fatalf("tool name = %q, want find-skills", call.Function.Name)
	}
	if call.Function.Arguments != `{}` {
		t.Fatalf("tool arguments = %q, want {}", call.Function.Arguments)
	}
}

func TestOpenAICompatLLMStreamEnablesIncludeUsage(t *testing.T) {
	t.Parallel()

	var includeUsage bool
	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		if opts, ok := body["stream_options"].(map[string]any); ok {
			if v, ok := opts["include_usage"].(bool); ok {
				includeUsage = v
			}
		}
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "text/event-stream")
		// Zero output with a finish frame keeps the empty-answer path; a
		// clean close without one is now ErrStreamNoEvents (plan 123), which
		// is not what this test is about.
		_, _ = rec.Write([]byte(`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n"))
		_, _ = rec.Write([]byte("data: [DONE]\n\n"))
		return rec.response(), nil
	})

	_, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if !includeUsage {
		t.Fatal("expected stream_options.include_usage=true")
	}
}

func TestOpenAICompatLLMStreamReportsUsageImmediately(t *testing.T) {
	t.Parallel()

	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "text/event-stream")
		var body bytes.Buffer
		body.WriteString(`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}` + "\n\n")
		body.WriteString(`data: {"id":"2","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":null}],"usage":{"prompt_tokens":1499,"completion_tokens":75,"total_tokens":1574}}` + "\n\n")
		body.WriteString(`data: {"id":"3","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n")
		body.WriteString("data: [DONE]\n\n")
		_, _ = rec.Write(body.Bytes())
		return rec.response(), nil
	})

	var usageCalls [][2]int
	var callbackOrder []string
	responseStarts := 0
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnResponseStarted: func() {
			responseStarts++
			callbackOrder = append(callbackOrder, "started")
		},
		OnUsage: func(in, out int) {
			callbackOrder = append(callbackOrder, "usage")
			usageCalls = append(usageCalls, [2]int{in, out})
		},
	})
	res, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if res == nil || res.Usage == nil {
		t.Fatalf("expected non-nil usage")
	}
	if len(usageCalls) != 1 {
		t.Fatalf("usage callbacks=%d want 1", len(usageCalls))
	}
	if usageCalls[0] != [2]int{1499, 75} {
		t.Fatalf("usage callback=%v want [1499 75]", usageCalls[0])
	}
	if responseStarts != 1 || len(callbackOrder) == 0 || callbackOrder[0] != "started" {
		t.Fatalf("response-start callbacks=%d order=%v", responseStarts, callbackOrder)
	}
}

// A provider may repeat the same cumulative usage object on more than one
// chunk (stepfun/opencode-go does it on every chunk). Chat Completions usage is
// the request's total, not a per-chunk increment, so the response must report
// it once — summing gave 209 x prompt (81,569,565 tokens for a 390,286 prompt).
// It runs against a real server on purpose: the production client also wraps
// every response in llm.CacheUsageTransport, whose raw figure overrides the one
// computed here, and a test that builds its own transport cannot see that.
func TestOpenAICompatLLMStreamCountsCumulativeUsageOnce(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		var body bytes.Buffer
		body.WriteString(`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"content":"a"},"finish_reason":null}],"usage":{"prompt_tokens":1000,"completion_tokens":10,"total_tokens":1010}}` + "\n\n")
		body.WriteString(`data: {"id":"2","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"content":"b"},"finish_reason":null}],"usage":{"prompt_tokens":1000,"completion_tokens":20,"total_tokens":1020}}` + "\n\n")
		body.WriteString(`data: {"id":"3","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":30,"total_tokens":1030}}` + "\n\n")
		body.WriteString("data: [DONE]\n\n")
		_, _ = w.Write(body.Bytes())
	}))
	t.Cleanup(server.Close)

	client := newOpenAICompatLLM("sk-test", server.URL+"/v1", "fake-cumulative-usage", 0, 16, "", []byte(`{"stream":true}`))

	var deltas [][2]int
	var snapshots [][2]int
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnUsage: func(in, out int) { deltas = append(deltas, [2]int{in, out}) },
		OnUsageSnapshot: func(in, out int) {
			snapshots = append(snapshots, [2]int{in, out})
		},
	})
	res, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if res == nil || res.Usage == nil {
		t.Fatal("expected non-nil usage")
	}
	if res.Usage.InputTokens != 1000 || res.Usage.OutputTokens != 30 {
		t.Fatalf("usage = %d/%d, want 1000/30 (the request's total, not three chunks summed)",
			res.Usage.InputTokens, res.Usage.OutputTokens)
	}
	if len(snapshots) != 3 || snapshots[2] != [2]int{1000, 30} {
		t.Fatalf("snapshots = %v, want three, ending 1000/30", snapshots)
	}
	sumIn, sumOut := 0, 0
	for _, d := range deltas {
		sumIn += d[0]
		sumOut += d[1]
	}
	if sumIn != 1000 || sumOut != 30 {
		t.Fatalf("deltas sum = %d/%d, want 1000/30 (deltas stay incremental)", sumIn, sumOut)
	}
}

// A length-continue round re-sends the whole prompt: each round is its own
// billed request, but only the last one is the request the conversation is
// now standing at. Result.Usage states that occupancy, so it must carry the
// settled round's prompt, not the sum — the sum read back as a window twice
// the real size and fired the compaction threshold at half of it
// (opencode-go/deepseek-v4.1-flash, 1M window, compacted at 916k of a real
// 458k prompt).
func TestLengthContinueReportsSettledRequestPrompt(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		round := requests
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		var body bytes.Buffer
		if round == 1 {
			body.WriteString(`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"thinking"},"finish_reason":null}]}` + "\n\n")
			body.WriteString(`data: {"id":"2","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":400000,"completion_tokens":100,"total_tokens":400100,"prompt_tokens_details":{"cached_tokens":350000}}}` + "\n\n")
		} else {
			body.WriteString(`data: {"id":"3","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"content":"answer"},"finish_reason":null}]}` + "\n\n")
			body.WriteString(`data: {"id":"4","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":450000,"completion_tokens":200,"total_tokens":450200,"prompt_tokens_details":{"cached_tokens":400000}}}` + "\n\n")
		}
		body.WriteString("data: [DONE]\n\n")
		_, _ = w.Write(body.Bytes())
	}))
	t.Cleanup(server.Close)

	// The production constructor, not a hand-built client: it installs
	// llm.CacheUsageTransport, whose per-response figures land on the Result
	// too — a test with its own transport cannot see that path.
	client := newOpenAICompatLLM("sk-test", server.URL+"/v1", "fake-length-continue", 0, 16, "", []byte(`{"stream":true}`))
	res, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if requests != 2 {
		t.Fatalf("physical requests = %d, want 2 (the fixture must exercise a real length-continue)", requests)
	}
	if res == nil || res.Usage == nil {
		t.Fatal("expected non-nil usage")
	}
	if got := promptOf(res.Usage); got != 450000 {
		t.Fatalf("settled prompt = %d, want 450000 (the last round's request, not the two summed)", got)
	}
	if got := res.Usage.OutputTokens; got != 300 {
		t.Fatalf("output = %d, want 300 (both rounds produced it)", got)
	}
	if got := promptOf(res.Billed()); got != 850000 {
		t.Fatalf("billed prompt = %d, want 850000 (both rounds were billed)", got)
	}
	if got := res.Billed().OutputTokens; got != 300 {
		t.Fatalf("billed output = %d, want 300", got)
	}
}

// promptOf is the figure every occupancy reader sums to: a request's whole
// prompt, cached and uncached together.
func promptOf(u *llm.Usage) int {
	if u == nil {
		return 0
	}
	return u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
}

// A length-continue round re-sends the caller's messages plus the resume pair:
// the accumulated answer as the assistant's own turn and the resume
// instruction as a user turn. The accumulators already span every round, so
// the pair is replaced each round, never stacked — the loop used to append a
// fresh prefill copy per round, and by round 3 the request carried round 1's
// output twice. The carried answer is content only: reasoning never goes back.
func TestLengthContinueCarriesOneAnswerPerRound(t *testing.T) {
	t.Parallel()

	type wireMsg struct {
		Role             string `json:"role"`
		Content          string `json:"content"`
		ReasoningContent string `json:"reasoning_content"`
	}
	type wireReq struct {
		Messages []wireMsg `json:"messages"`
	}

	for _, tc := range []struct {
		name   string
		params []byte
		stream bool
	}{
		{name: "stream", params: []byte(`{"stream":true}`), stream: true},
		// The merged request defaults to stream:true, so the unary loop is
		// only reached by overriding it, the way every other unary test in
		// this file does.
		{name: "unary", params: []byte(`{"stream":false}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var mu sync.Mutex
			var got []wireReq
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req wireReq
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				mu.Lock()
				round := len(got) + 1
				got = append(got, req)
				mu.Unlock()
				finish := "length"
				if round == 3 {
					finish = "stop"
				}
				if tc.stream {
					w.Header().Set("Content-Type", "text/event-stream")
					w.WriteHeader(http.StatusOK)
					var body bytes.Buffer
					body.WriteString(fmt.Sprintf(`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"R%d ","content":"A%d "},"finish_reason":null}]}`, round, round) + "\n\n")
					body.WriteString(fmt.Sprintf(`data: {"id":"2","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":%q}],"usage":{"prompt_tokens":%d,"completion_tokens":10,"total_tokens":%d}}`, finish, 100*round, 100*round+10) + "\n\n")
					body.WriteString("data: [DONE]\n\n")
					_, _ = w.Write(body.Bytes())
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = fmt.Fprintf(w, `{"id":"x","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","reasoning_content":"R%d ","content":"A%d "},"finish_reason":%q}],"usage":{"prompt_tokens":%d,"completion_tokens":10,"total_tokens":%d}}`,
					round, round, finish, 100*round, 100*round+10)
			}))
			t.Cleanup(server.Close)

			client := newOpenAICompatLLM("sk-test", server.URL+"/v1", "m", 0, 16, "", tc.params)
			res, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
			if err != nil {
				t.Fatalf("Execute returned error: %v", err)
			}

			mu.Lock()
			defer mu.Unlock()
			if len(got) != 3 {
				t.Fatalf("physical requests = %d, want 3 (two length rounds then a stop)", len(got))
			}
			if n := len(got[0].Messages); n != 1 {
				t.Fatalf("request 1 carried %d messages, want 1", n)
			}
			for i := 1; i <= 2; i++ {
				if n := len(got[i].Messages); n != 3 {
					t.Fatalf("request %d carried %d messages, want 3 (the caller's message, the accumulated answer, the resume prompt)", i+1, n)
				}
			}
			for i, want := range []string{"A1 ", "A1 A2 "} {
				carried := got[i+1].Messages[len(got[i+1].Messages)-2]
				if carried.Role != "assistant" || carried.Content != want {
					t.Fatalf("request %d's carried answer = %q (%s), want an assistant message with content %q", i+2, carried.Content, carried.Role, want)
				}
				if carried.ReasoningContent != "" {
					t.Fatalf("request %d's carried answer carries reasoning %q; reasoning is never sent back", i+2, carried.ReasoningContent)
				}
				prompt := got[i+1].Messages[len(got[i+1].Messages)-1]
				if prompt.Role != "user" || !strings.Contains(prompt.Content, "Resume directly") {
					t.Fatalf("request %d's last message = %#v, want the user resume prompt", i+2, prompt)
				}
			}
			if billed := res.Billed().OutputTokens; billed != 30 {
				t.Fatalf("billed output = %d, want 30 (all three rounds were read and billed)", billed)
			}
		})
	}
}

// The recovery asks at most OutputLimitContinuations times: a provider that
// keeps answering "length" gets one request plus that many continuations, then
// the fragment comes back with the output-limit stop reason.
func TestCompatLengthContinueUsesContinuationBudget(t *testing.T) {
	t.Parallel()

	type wireMsg struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	type wireReq struct {
		Messages []wireMsg `json:"messages"`
	}
	var mu sync.Mutex
	var got []wireReq
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req wireReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		round := len(got) + 1
		got = append(got, req)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		var body bytes.Buffer
		body.WriteString(fmt.Sprintf(`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"part%d "},"finish_reason":null}]}`, round) + "\n\n")
		body.WriteString(`data: {"id":"2","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110}}` + "\n\n")
		body.WriteString("data: [DONE]\n\n")
		_, _ = w.Write(body.Bytes())
	}))
	t.Cleanup(server.Close)

	client := newOpenAICompatLLM("sk-test", server.URL+"/v1", "m", 0, 16, "", []byte(`{"stream":true}`))
	res, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1+llm.OutputLimitContinuations {
		t.Fatalf("physical requests = %d, want %d (the first round plus %d continuations)", len(got), 1+llm.OutputLimitContinuations, llm.OutputLimitContinuations)
	}
	for i := 1; i < len(got); i++ {
		msgs := got[i].Messages
		if n := len(msgs); n != 3 {
			t.Fatalf("request %d carried %d messages, want 3 (caller, accumulated answer, resume prompt)", i+1, n)
		}
		if last := msgs[len(msgs)-1]; last.Role != "user" {
			t.Fatalf("request %d ends with a %s message; the resume prompt must be last, no prefill tail", i+1, last.Role)
		}
		if carried := msgs[len(msgs)-2]; carried.Role != "assistant" {
			t.Fatalf("request %d's carried answer role = %s, want assistant", i+1, carried.Role)
		}
	}
	if res.StopReason != llm.StopReasonOutputLimit {
		t.Fatalf("StopReason = %q, want %q", res.StopReason, llm.StopReasonOutputLimit)
	}
	// Every round answered "partN ", so the answer is the whole ladder of
	// them — built from the constant, because the budget is what decides how
	// many rounds there are.
	var want strings.Builder
	for i := 1; i <= 1+llm.OutputLimitContinuations; i++ {
		want.WriteString(fmt.Sprintf("part%d ", i))
	}
	if text := res.Message.TextContent(); text != want.String() {
		t.Fatalf("joined text = %q", text)
	}
}

// A provider that ends the stream mid-sentence and still reports "stop" has cut
// the answer just as an honest length finish does. The report is not evidence of
// completeness; the text is. So the same resume pair goes out, and the two
// rounds are one answer, still finished "stop".
func TestCompatStopFinishWithCutAnswerContinues(t *testing.T) {
	t.Parallel()

	const (
		fragment = "未评审范围：`sql/x.sql` 的 SQL 语义（那属于执"
		tail     = "行阶段的事）。"
	)
	type wireMsg struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	type wireReq struct {
		Messages []wireMsg `json:"messages"`
	}
	var mu sync.Mutex
	var got []wireReq
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req wireReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		round := len(got) + 1
		got = append(got, req)
		mu.Unlock()
		text := fragment
		if round > 1 {
			text = tail
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		var body bytes.Buffer
		body.WriteString(fmt.Sprintf(`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":%q},"finish_reason":null}]}`, text) + "\n\n")
		body.WriteString(`data: {"id":"2","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110}}` + "\n\n")
		body.WriteString("data: [DONE]\n\n")
		_, _ = w.Write(body.Bytes())
	}))
	t.Cleanup(server.Close)

	client := newOpenAICompatLLM("sk-test", server.URL+"/v1", "m", 0, 16, "", []byte(`{"stream":true}`))
	res, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("physical requests = %d, want 2 (the cut answer and the continuation)", len(got))
	}
	msgs := got[1].Messages
	if n := len(msgs); n != 3 {
		t.Fatalf("continuation carried %d messages, want 3 (caller, accumulated answer, resume prompt)", n)
	}
	if carried := msgs[len(msgs)-2]; carried.Role != "assistant" || carried.Content != fragment {
		t.Fatalf("continuation's carried answer = %q (%s), want the cut fragment as an assistant turn", carried.Content, carried.Role)
	}
	prompt := msgs[len(msgs)-1]
	if prompt.Role != "user" || !strings.Contains(prompt.Content, "Resume directly — no apology") {
		t.Fatalf("continuation's last message = %q (%s), want the resume prompt", prompt.Content, prompt.Role)
	}
	if text := res.Message.TextContent(); text != fragment+tail {
		t.Fatalf("joined text = %q, want the fragment plus the continuation", text)
	}
	if res.StopReason != "stop" {
		t.Fatalf("StopReason = %q, want the provider's own stop (the adapter never rewrites it)", res.StopReason)
	}
}

// The other side of the same rule: a claimed-complete answer that really is
// complete costs exactly one request.
func TestCompatStopFinishWithCompleteAnswerDoesNotContinue(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		var body bytes.Buffer
		body.WriteString(`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"完整的一句话。"},"finish_reason":null}]}` + "\n\n")
		body.WriteString(`data: {"id":"2","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110}}` + "\n\n")
		body.WriteString("data: [DONE]\n\n")
		_, _ = w.Write(body.Bytes())
	}))
	t.Cleanup(server.Close)

	client := newOpenAICompatLLM("sk-test", server.URL+"/v1", "m", 0, 16, "", []byte(`{"stream":true}`))
	res, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if requests != 1 {
		t.Fatalf("physical requests = %d, want 1 (a complete answer is not continued)", requests)
	}
	if text := res.Message.TextContent(); text != "完整的一句话。" {
		t.Fatalf("answer = %q", text)
	}
}

// The raised budget must not outrun the user. A provider that keeps cutting the
// answer is re-asked until the context is cancelled, and the very next request
// observes that cancellation instead of waiting for the rounds to run out — an
// instantaneous fake finishes a hundred rounds in milliseconds, so the cancel
// has to land inside the loop to prove anything.
func TestCompatStopCutCancelAbortsPromptly(t *testing.T) {
	t.Parallel()

	const cut = "未评审范围：`sql/x.sql` 的 SQL 语义（那属于执"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		n := requests
		mu.Unlock()
		if n == 2 {
			cancel()
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		var body bytes.Buffer
		body.WriteString(fmt.Sprintf(`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":%q},"finish_reason":null}]}`, cut) + "\n\n")
		body.WriteString(`data: {"id":"2","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110}}` + "\n\n")
		body.WriteString("data: [DONE]\n\n")
		_, _ = w.Write(body.Bytes())
	}))
	t.Cleanup(server.Close)

	client := newOpenAICompatLLM("sk-test", server.URL+"/v1", "m", 0, 16, "", []byte(`{"stream":true}`))
	res, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Execute = (%#v, %v), want the cancellation to end the continuation loop", res, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if requests > 3 {
		t.Fatalf("physical requests = %d after the cancel, want at most 3; the loop kept re-asking", requests)
	}
}

// Structured output never continues: a JSON document can only be continued by
// re-sending the same document, so a length finish is recorded as the stop
// reason for the caller instead of being recovered here. (This is a behavior
// change: the old prefill loop used to continue these calls too.)
func TestCompatStructuredDoesNotContinue(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"x","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"{\"half\":"},"finish_reason":"length"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`))
	}))
	t.Cleanup(server.Close)

	client := newOpenAICompatLLM("sk-test", server.URL+"/v1", "m", 0, 16, "", nil).(*openAICompatLLM)
	res, err := client.ExecuteStructured(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, llm.StructuredOutputSpec{
		Name:   "answer",
		Schema: map[string]any{"type": "object", "properties": map[string]any{"x": map[string]any{"type": "string"}}},
		Strict: true,
	})
	if err != nil {
		t.Fatalf("ExecuteStructured returned error: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if requests != 1 {
		t.Fatalf("physical requests = %d, want exactly 1 (structured output does not continue)", requests)
	}
	if res == nil || res.StopReason != llm.StopReasonOutputLimit {
		t.Fatalf("StopReason = %q, want %q", res.StopReason, llm.StopReasonOutputLimit)
	}
}

// When a length-continue's round N is refused, the usage that bounds the
// window must be the request that round sent — the previous round's prompt
// plus the answer it carried — not the previous round's own usage, which the
// provider accepted. The bill riding the error is still every completed round.
func TestLengthContinueRefusedRoundReportsTheRequestItSent(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		params []byte
		stream bool
	}{
		{name: "stream", params: []byte(`{"stream":true}`), stream: true},
		// The merged request defaults to stream:true, so the unary loop is
		// only reached by overriding it, the way every other unary test in
		// this file does.
		{name: "unary", params: []byte(`{"stream":false}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var mu sync.Mutex
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				requests++
				round := requests
				mu.Unlock()
				if round > 1 {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"message":"This model's maximum context length is exceeded","type":"invalid_request_error","code":"context_length_exceeded"}}`))
					return
				}
				if tc.stream {
					w.Header().Set("Content-Type", "text/event-stream")
					w.WriteHeader(http.StatusOK)
					var body bytes.Buffer
					body.WriteString(`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"R1 "},"finish_reason":null}]}` + "\n\n")
					body.WriteString(`data: {"id":"2","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":1000,"completion_tokens":200,"total_tokens":1200}}` + "\n\n")
					body.WriteString("data: [DONE]\n\n")
					_, _ = w.Write(body.Bytes())
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = fmt.Fprintf(w, `{"id":"x","object":"chat.completion","created":1,"model":"test","choices":[{"index":0,"message":{"role":"assistant","reasoning_content":"R1 "},"finish_reason":"length"}],"usage":{"prompt_tokens":1000,"completion_tokens":200,"total_tokens":1200}}`)
			}))
			t.Cleanup(server.Close)

			client := newOpenAICompatLLM("sk-test", server.URL+"/v1", "fake-refused-round", 0, 16, "", tc.params)
			_, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
			if err == nil {
				t.Fatal("Execute returned nil error, want the refused round's error")
			}
			if lu := llm.LastAttemptUsageFromError(err); promptOf(lu) != 1200 {
				t.Fatalf("last attempt prompt = %d, want 1200 (round 1's prompt plus the answer round 2 carried)", promptOf(lu))
			}
			u := llm.UsageFromError(err)
			if promptOf(u) != 1000 {
				t.Fatalf("billed prompt = %d, want 1000 (only round 1 completed)", promptOf(u))
			}
			if u.OutputTokens != 200 {
				t.Fatalf("billed output = %d, want 200", u.OutputTokens)
			}
		})
	}
}

// A length-continue whose last round reported no usage settles on a nil
// figure while the raw-usage transport still read the earlier rounds'. That
// combination is rare — every round's completion had to count zero too — but
// the settled/billed fold must not dereference the nil when it happens.
func TestLengthContinueWithoutASettledFigureDoesNotPanic(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		round := requests
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		var body bytes.Buffer
		if round == 1 {
			body.WriteString(`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"x"},"finish_reason":null}]}` + "\n\n")
			body.WriteString(`data: {"id":"2","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":500,"completion_tokens":0,"total_tokens":500}}` + "\n\n")
		} else {
			body.WriteString(`data: {"id":"3","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"content":"done"},"finish_reason":null}]}` + "\n\n")
			body.WriteString(`data: {"id":"4","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n")
		}
		body.WriteString("data: [DONE]\n\n")
		_, _ = w.Write(body.Bytes())
	}))
	t.Cleanup(server.Close)

	// The production constructor: it installs llm.CacheUsageTransport, whose
	// raw reading is the non-nil side of the nil-settled combination.
	client := newOpenAICompatLLM("sk-test", server.URL+"/v1", "fake-nil-settled", 0, 16, "", []byte(`{"stream":true}`))
	res, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if requests != 2 {
		t.Fatalf("physical requests = %d, want 2 (a length round then a stop)", requests)
	}
	if got := promptOf(res.Billed()); got != 500 {
		t.Fatalf("billed prompt = %d, want 500 (round 1's request was read)", got)
	}
}

// The non-streaming branch reports usage to the sink once, at the end. Its
// OnUsage figure is a bill — every round the length-continue made — while the
// snapshot stays the settled request the conversation stands at. Reporting the
// settled figure to OnUsage left the live counters short of the final bill
// whenever a call continued.
func TestNonStreamingLengthContinueReportsTheBillToTheCounters(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		round := requests
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		finish := "length"
		usage := `{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110}`
		if round == 2 {
			finish = "stop"
			usage = `{"prompt_tokens":150,"completion_tokens":20,"total_tokens":170}`
		}
		_, _ = fmt.Fprintf(w, `{"id":"x","object":"chat.completion","created":1,"model":"test","choices":[{"index":0,"message":{"role":"assistant","reasoning_content":"R1 ","content":"done"},"finish_reason":%q}],"usage":%s}`, finish, usage)
	}))
	t.Cleanup(server.Close)

	var onUsageIn, onUsageOut int
	var lastSnapshot [2]int
	ctx := llm.WithStreamSink(llm.WithNonStreamingRequest(context.Background()), &llm.StreamSink{
		OnUsage:         func(in, out int) { onUsageIn += in; onUsageOut += out },
		OnUsageSnapshot: func(in, out int) { lastSnapshot = [2]int{in, out} },
	})
	// The merged request defaults to stream:true, so the unary path is only
	// reached by overriding it, the way every other unary test in this file
	// does.
	client := newOpenAICompatLLM("sk-test", server.URL+"/v1", "fake-billed-counters", 0, 16, "", []byte(`{"stream":false}`))
	res, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if requests != 2 {
		t.Fatalf("physical requests = %d, want 2 (a length round then a stop)", requests)
	}
	if res == nil {
		t.Fatal("expected a result")
	}
	if onUsageIn != 250 || onUsageOut != 30 {
		t.Fatalf("OnUsage accumulated = %d/%d, want 250/30 (both rounds were billed)", onUsageIn, onUsageOut)
	}
	if lastSnapshot != [2]int{150, 30} {
		t.Fatalf("last snapshot = %v, want [150 30] (the settled request)", lastSnapshot)
	}
}

// The non-streaming path must hand the sink the whole prompt, cached input
// included, exactly as the streaming path and every other adapter do:
// openAIUsage reports cached tokens as their own bucket, so a callback that
// forwards only InputTokens undercounts a re-cached prompt to almost nothing
// and the footer's gauge then disagrees with the measurement the store holds.
func TestNonStreamingUsageSnapshotCountsTheCacheBuckets(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, `{"id":"x","object":"chat.completion","created":1,"model":"test","choices":[{"index":0,"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":40,"total_tokens":1040,"prompt_tokens_details":{"cached_tokens":900}}}`)
	}))
	t.Cleanup(server.Close)

	var onUsageIn, onUsageOut int
	var lastSnapshot [2]int
	ctx := llm.WithStreamSink(llm.WithNonStreamingRequest(context.Background()), &llm.StreamSink{
		OnUsage:         func(in, out int) { onUsageIn += in; onUsageOut += out },
		OnUsageSnapshot: func(in, out int) { lastSnapshot = [2]int{in, out} },
	})
	client := newOpenAICompatLLM("sk-test", server.URL+"/v1", "fake-cache-buckets", 0, 16, "", []byte(`{"stream":false}`))
	if _, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	// 1000 prompt tokens with 900 of them read from cache: the prompt is all
	// 1000, and the bill covers the same 1000 plus 40 generated.
	if lastSnapshot != [2]int{1000, 40} {
		t.Fatalf("snapshot = %v, want [1000 40] (the whole prompt, cache included)", lastSnapshot)
	}
	if onUsageIn != 1000 || onUsageOut != 40 {
		t.Fatalf("OnUsage = %d/%d, want 1000/40 (cache tokens are billed input)", onUsageIn, onUsageOut)
	}
}

func TestOpenAICompatLLMStreamsThroughTelemetryBeforeServerCompletes(t *testing.T) {
	t.Setenv("FOREBRAIN_LLM_HTTP_DEBUG", "0")

	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseServer := func() { releaseOnce.Do(func() { close(release) }) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.Error(w, "unexpected path", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"role":"assistant","content":"first"},"finish_reason":null}]}`+"\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-release
		_, _ = io.WriteString(w, `data: {"id":"2","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(func() {
		releaseServer()
		server.Close()
	})

	client := newOpenAICompatLLM("sk-test", server.URL+"/v1", "gpt-test", 0, 16, "", []byte(`{"stream":true}`))
	firstDelta := make(chan struct{})
	var firstDeltaOnce sync.Once
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnDelta: func(text string) {
			if text == "first" {
				firstDeltaOnce.Do(func() { close(firstDelta) })
			}
		},
	})
	done := make(chan error, 1)
	go func() {
		_, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
		done <- err
	}()

	select {
	case <-firstDelta:
	case <-time.After(5 * time.Second):
		t.Fatal("chat completions delta did not arrive while server was still streaming")
	}
	select {
	case err := <-done:
		t.Fatalf("Execute completed before server release: %v", err)
	default:
	}
	releaseServer()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Execute returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for chat completions stream")
	}
}

func TestOpenAICompatLLMStreamPreservesRawProviderErrorEvent(t *testing.T) {
	t.Parallel()

	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "text/event-stream")
		// The error event is framed the way a provider frames it: data line
		// followed by the blank line that terminates the SSE event.
		_, _ = rec.Write([]byte(`data: {"error":{"code":"upstream_stream_read_error","message":"Upstream response stream was interrupted","type":"upstream_error"}}` + "\n\n"))
		return rec.response(), nil
	})

	_, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	for _, want := range []string{
		"upstream_stream_read_error",
		"Upstream response stream was interrupted",
		"upstream_error",
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error = %q, want %q", msg, want)
		}
	}
	if strings.Contains(msg, "unexpected end of JSON input") {
		t.Fatalf("error = %q, want raw provider error without JSON decoder noise", msg)
	}
}

func TestIsReasoningStyleOpenAIModel(t *testing.T) {
	t.Parallel()

	cases := []struct {
		model string
		want  bool
	}{
		{model: "gpt-5", want: true},
		{model: "gpt-5.5", want: true},
		{model: "o3-mini", want: true},
		{model: "o4-mini", want: true},
		{model: "gpt-4o", want: false},
		{model: "gpt-4o-mini", want: false},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(strings.ReplaceAll(tc.model, ".", "_"), func(t *testing.T) {
			t.Parallel()
			if got := isReasoningStyleOpenAIModel(tc.model); got != tc.want {
				t.Fatalf("isReasoningStyleOpenAIModel(%q)=%v want=%v", tc.model, got, tc.want)
			}
		})
	}
}

func writeOpenAICompatTestResponse(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	resp := map[string]any{
		"id":      "chatcmpl-test",
		"object":  "chat.completion",
		"created": 1,
		"model":   "gpt-test",
		"choices": []map[string]any{{
			"index": 0,
			"message": map[string]any{
				"role":    "assistant",
				"content": "ok",
			},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{
			"prompt_tokens":     3,
			"completion_tokens": 2,
			"total_tokens":      5,
		},
	}
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		t.Fatalf("encode response: %v", err)
	}
}

func newTestOpenAICompatLLMWithParams(t *testing.T, basePath, apiPath string, paramsJSON []byte, fn func(*http.Request) (*http.Response, error)) llm.LLM {
	t.Helper()
	transport := roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		return (&normalizeOpenAICompatReasoningRoundTripper{inner: roundTripperFunc(fn)}).RoundTrip(r)
	})
	if normalized := normalizeOpenAIChatAPIPath(apiPath); normalized != "" && normalized != defaultOpenAIChatCompletionsPath {
		prevTransport := transport
		transport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			return (&rewriteOpenAIChatPathRoundTripper{inner: prevTransport, apiPath: normalized}).RoundTrip(r)
		})
	}
	return &openAICompatLLM{
		client:      newCompatOpenAIClient("sk-test", "http://example.invalid"+basePath, transport),
		model:       "gpt-test",
		temperature: 0,
		maxTokens:   16,
		paramsJSON:  append([]byte(nil), paramsJSON...),
	}
}

func openAICompatTestHTTPResponse(t *testing.T) *http.Response {
	t.Helper()
	rec := httptestResponseRecorder{header: http.Header{}}
	writeOpenAICompatTestResponse(t, &rec)
	return rec.response()
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type httptestResponseRecorder struct {
	header http.Header
	body   strings.Builder
	code   int
}

func (r *httptestResponseRecorder) Header() http.Header { return r.header }

func (r *httptestResponseRecorder) WriteHeader(statusCode int) { r.code = statusCode }

func (r *httptestResponseRecorder) Write(p []byte) (int, error) {
	return r.body.Write(p)
}

func (r *httptestResponseRecorder) response() *http.Response {
	if r.code == 0 {
		r.code = http.StatusOK
	}
	return &http.Response{
		StatusCode: r.code,
		Status:     http.StatusText(r.code),
		Header:     r.header,
		Body:       io.NopCloser(strings.NewReader(r.body.String())),
	}
}

// responseCut ends the body mid-chunk: the reader's read fails the way a
// proxy cutting the connection looks to the client.
func (r *httptestResponseRecorder) responseCut() *http.Response {
	resp := r.response()
	// A declared length longer than the body turns the first read past its
	// end into an unexpected EOF rather than a clean end.
	resp.ContentLength = int64(r.body.Len()) + 16
	resp.Uncompressed = true
	return resp
}

// TestNormalizeOpenAIStreamUsage pins the stream/stream_options invariant.
// OpenAI-compatible servers reject stream_options on a non-streaming request,
// and operator params are merged verbatim, so a hand-written "stream": false
// next to a stream_options block must be cleaned up rather than forwarded.
func TestNormalizeOpenAIStreamUsage(t *testing.T) {
	t.Run("streaming opts into usage", func(t *testing.T) {
		body := map[string]interface{}{"stream": true}
		normalizeOpenAIStreamUsage(body)
		opts, ok := body["stream_options"].(map[string]interface{})
		if !ok || opts["include_usage"] != true {
			t.Fatalf("stream_options = %#v, want include_usage:true", body["stream_options"])
		}
	})
	t.Run("streaming preserves an explicit block", func(t *testing.T) {
		body := map[string]interface{}{"stream": true, "stream_options": map[string]interface{}{"include_usage": false}}
		normalizeOpenAIStreamUsage(body)
		opts := body["stream_options"].(map[string]interface{})
		if opts["include_usage"] != false {
			t.Fatalf("include_usage = %v, want the operator's false to survive", opts["include_usage"])
		}
	})
	t.Run("non-streaming drops stream_options", func(t *testing.T) {
		body := map[string]interface{}{"stream": false, "stream_options": map[string]interface{}{"include_usage": true}}
		normalizeOpenAIStreamUsage(body)
		if _, present := body["stream_options"]; present {
			t.Fatalf("stream_options must not survive stream:false, got %#v", body["stream_options"])
		}
	})
	t.Run("absent stream drops stream_options", func(t *testing.T) {
		body := map[string]interface{}{"stream_options": map[string]interface{}{"include_usage": true}}
		normalizeOpenAIStreamUsage(body)
		if _, present := body["stream_options"]; present {
			t.Fatalf("stream_options must not survive a missing stream flag, got %#v", body["stream_options"])
		}
	})
}

// TestMergedRequestDropsStreamOptionsWhenNotStreaming covers the same invariant
// through the real merge path an operator's params travel.
func TestMergedRequestDropsStreamOptionsWhenNotStreaming(t *testing.T) {
	params := []byte(`{"stream":false,"stream_options":{"include_usage":true}}`)
	req, err := openAIChatCompletionRequestMerged("gpt-4o", 0.2, 256, params, nil, nil)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if req.stream {
		t.Fatal("operator params set stream:false")
	}
	if req.params.StreamOptions.IncludeUsage.Valid() || req.emptyStreamOptions {
		t.Fatalf("stream_options = %+v (empty=%v), want none for a non-streaming request", req.params.StreamOptions, req.emptyStreamOptions)
	}
}

// TestExecuteNormalizesProviderErrorsForLayer0 proves the Execute funnel
// actually applies normalizeError, not just that normalizeError is correct.
//
// The server answers 413 with prose that says nothing about context length, so
// the only evidence of a size rejection is the HTTP status. llm.IsExceeded can
// only see that status through a normalized *llm.APIError; if the funnel
// stopped normalizing, the classifier would fall back to matching the message
// text and would call this a plain failure. That is what makes this test
// sensitive to the wiring rather than to the conversion alone.
func TestExecuteNormalizesProviderErrorsForLayer0(t *testing.T) {
	t.Setenv("FOREBRAIN_LLM_HTTP_DEBUG", "0")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_, _ = io.WriteString(w, `{"error":{"message":"request body too large","type":"invalid_request_error"}}`)
	}))
	t.Cleanup(server.Close)

	client := newOpenAICompatLLM("sk-test", server.URL+"/v1", "gpt-test", 0, 16, "", nil)
	_, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil {
		t.Fatal("Execute against a 413 must return an error")
	}

	var apiErr *llm.APIError
	if !errors.As(err, &apiErr) || apiErr == nil {
		t.Fatalf("error leaving the provider package must be a *llm.APIError, got %T: %v", err, err)
	}
	if apiErr.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("StatusCode = %d, want 413", apiErr.StatusCode)
	}
	if !llm.IsExceeded(err) {
		t.Fatal("a 413 must classify as context-exceeded once normalized")
	}
	// The original SDK error stays reachable for anything that needs it.
	var sdkErr *openaigo.Error
	if !errors.As(err, &sdkErr) || sdkErr == nil {
		t.Fatal("normalizing must keep the underlying SDK error reachable")
	}
}

// The helpers below were production functions that only the tests in this
// package ever called. They live here so the production files carry no
// unused code while the tests keep exercising the live code underneath.

func newOpenAICompatLLM(apiKey, baseURL, model string, temperature float32, maxTokens int, apiPath string, paramsJSON []byte) llm.LLM {
	return NewCompatLLMWithPromptCaching(apiKey, baseURL, model, temperature, maxTokens, apiPath, paramsJSON, false)
}

// A message's wire form must depend on that message alone. When it depends on
// what comes after it, appending a turn rewrites an earlier message, and a
// prefix-caching provider re-bills every token from that message on — once per
// step of every tool loop. This pins the invariant on the one field that was
// projected from the tail: the carried reasoning content.
func TestCompatMessageProjectionDoesNotDependOnLaterMessages(t *testing.T) {
	carry := func(text string) llm.Message {
		m := llm.Message{Role: llm.RoleAssistant, Name: openAIReasoningCarryPrefix + text}
		m.Parts = []llm.ContentPart{llm.Text("answer " + text)}
		return m
	}
	messages := []llm.Message{
		llm.SystemMessage("sys"),
		carry("thinking one"),
		llm.UserMessage(llm.Text("next")),
		carry("thinking two"),
		llm.UserMessage(llm.Text("go on")),
	}

	projected := compatMessagesToOpenAI(messages, "test", nil)
	if len(projected) != len(messages) {
		t.Fatalf("projected %d messages, want %d", len(projected), len(messages))
	}
	for i, m := range projected {
		if m.Name != "" {
			t.Fatalf("projected[%d].Name=%q, want empty", i, m.Name)
		}
	}
	if projected[1].ReasoningContent != "thinking one" || projected[3].ReasoningContent != "thinking two" {
		t.Fatalf("carried reasoning not projected per message: %q / %q",
			projected[1].ReasoningContent, projected[3].ReasoningContent)
	}

	// Growing the conversation must leave every earlier message byte-identical.
	grown := append(append([]llm.Message{}, messages...), carry("thinking three"))
	after := compatMessagesToOpenAI(grown, "test", nil)
	for i := range projected {
		before, err := json.Marshal(projected[i])
		if err != nil {
			t.Fatal(err)
		}
		now, err := json.Marshal(after[i])
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(now) {
			t.Fatalf("message %d re-rendered after a later turn was appended:\n%s\n%s", i, before, now)
		}
	}
}

func stableTestTool(t *testing.T, name, description string) *llm.Tool {
	t.Helper()
	tool, err := llm.NewRawTool(name, description,
		map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{"type": "string", "description": "command to run"},
			},
			"required": []string{"command"},
		},
		func(ctx context.Context, arguments string) (any, error) { return "", nil },
	)
	if err != nil {
		t.Fatal(err)
	}
	return tool
}

// The tools table is the first thing a prefix-caching provider hashes, and
// its serialization order IS part of the cached prefix bytes: reordering the
// same tools is a full cache miss. This golden pins that (a) the same tool
// slice serializes to byte-identical JSON every time, (b) schema maps — the
// one part that could otherwise come from map iteration — serialize sorted,
// and (c) a reordered slice produces different bytes, so any future change
// that silently sorts or shuffles the table fails here instead of quietly
// re-billing every cached prefix.
func TestToolsSerializationIsDeterministicAndOrderSensitive(t *testing.T) {
	tools := []*llm.Tool{
		stableTestTool(t, "shell", "Run a shell command."),
		stableTestTool(t, "read_file", "Read a file."),
		stableTestTool(t, "write_file", "Write a file."),
	}
	first, err := json.Marshal(compatOpenAITools(tools))
	if err != nil {
		t.Fatal(err)
	}
	second, err := json.Marshal(compatOpenAITools(tools))
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Fatalf("same tool slice serialized differently:\n%s\n%s", first, second)
	}

	reordered := []*llm.Tool{tools[1], tools[0], tools[2]}
	other, err := json.Marshal(compatOpenAITools(reordered))
	if err != nil {
		t.Fatal(err)
	}
	if string(first) == string(other) {
		t.Fatal("reordered tools serialized identically; order must be part of the bytes")
	}
	if !strings.Contains(string(first), `"name":"shell"`) {
		t.Fatalf("serialized tools missing shell: %s", first)
	}

	// Schema maps must not depend on Go map iteration order.
	schemaA := map[string]any{"type": "object", "properties": map[string]any{"a": map[string]any{"type": "string"}, "b": map[string]any{"type": "string"}}}
	schemaB := map[string]any{"properties": map[string]any{"b": map[string]any{"type": "string"}, "a": map[string]any{"type": "string"}}, "type": "object"}
	ta, err := llm.NewRawTool("x", "d", schemaA, func(ctx context.Context, arguments string) (any, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	tb, err := llm.NewRawTool("x", "d", schemaB, func(ctx context.Context, arguments string) (any, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	ja, err := json.Marshal(compatOpenAITools([]*llm.Tool{ta}))
	if err != nil {
		t.Fatal(err)
	}
	jb, err := json.Marshal(compatOpenAITools([]*llm.Tool{tb}))
	if err != nil {
		t.Fatal(err)
	}
	if string(ja) != string(jb) {
		t.Fatalf("equal schemas serialized differently (map order leaked):\n%s\n%s", ja, jb)
	}
}

// redSquarePNG is a 64x64 all-red PNG, generated here so the test commits no
// binary fixture.
func redSquarePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

// TestCompatToolResultImage answers one question and reads its answer: can a
// tool-result message carry an image on the DeepSeek chat-completions endpoint?
// This is the empirical evidence for the catalog data fix (Step 4c): the owner
// confirmed on 2026-10-14 that the endpoint routes deepseek-v4-flash to
// deepseek-flash, which understands images. Subcase a probes that model (the
// owner's real default); subcase b cross-checks the same request shape against
// deepseek-v4-flash-vision-exp, a sibling entry the catalog already marks
// multimodal.
//
// Gated on FOREBRAIN_E2E_DEEPSEEK_KEY (never printed). Only the operator runs
// it against the live API; the three possible conclusions are recorded in the
// plan: A both accept (expected — the data fix stands), B only vision-exp
// accepts (contradicts the owner's note: stop and report), C both are rejected
// (translate the projection in the provider layer only).
//
// It lives in this file rather than one named after the plan (which used an
// "_integration_" segment) because pkg/architecture forbids a test file whose
// name has more than two underscores or that has no production file beside it;
// this file covers compat_llm.go, the client the test exercises.
func TestCompatToolResultImage(t *testing.T) {
	key := strings.TrimSpace(os.Getenv("FOREBRAIN_E2E_DEEPSEEK_KEY"))
	if key == "" {
		t.Skip("FOREBRAIN_E2E_DEEPSEEK_KEY not set")
	}

	cases := []struct {
		name  string
		model string
	}{
		{name: "owner-default-flash", model: "deepseek-v4-flash"},
		{name: "vision-exp-crosscheck", model: "deepseek-v4-flash-vision-exp"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := NewCompatLLMWithPromptCaching(key, "https://api.deepseek.com", tc.model, 0, 256, "", nil, false)

			toolCall := llm.ToolCall{
				ID:       "call-1",
				Type:     "function",
				Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"/tmp/red.png"}`},
			}
			imagePart := llm.ImageBase64("image/png", base64.StdEncoding.EncodeToString(redSquarePNG(t)))
			messages := []llm.Message{
				llm.UserMessage(llm.Text("Read /tmp/red.png.")),
				llm.AssistantMessage(nil, toolCall),
				llm.ToolResultMessage("call-1", llm.Text("image 64x64"), imagePart),
				llm.UserMessage(llm.Text("What colour is the shape in that image? Answer with one word.")),
			}

			res, err := client.Execute(context.Background(), messages, nil)
			if err != nil {
				// The error carries the provider's own status and body, which
				// is exactly the raw response the operator needs for conclusion
				// B or C. The key is never part of it.
				t.Fatalf("model %s rejected the tool-result image request: %v", tc.model, err)
			}
			answer := strings.ToLower(strings.TrimSpace(res.Message.TextContent()))
			if !strings.Contains(answer, "red") && !strings.Contains(answer, "红") {
				t.Fatalf("model %s did not name the colour %q in its answer: %q", tc.model, "red", answer)
			}
		})
	}
}

func TestOpenAICompatLLMStreamCleanCloseAfterOutputIsTruncation(t *testing.T) {
	t.Parallel()

	// One content delta, then the body simply ends: no finish chunk, no
	// [DONE]. A proxy dropping the SSE connection mid-answer looks exactly
	// like this, and the partial text must not pass as a success.
	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "text/event-stream")
		_, _ = rec.Write([]byte(`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}` + "\n\n"))
		_, _ = rec.Write([]byte(`data: {"id":"2","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"content":"partial an"},"finish_reason":null}]}` + "\n\n"))
		return rec.response(), nil
	})

	_, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if !errors.Is(err, llm.ErrStreamTruncated) {
		t.Fatalf("Execute error = %v, want ErrStreamTruncated", err)
	}
}

func TestOpenAICompatLLMStreamCleanCloseZeroEventsIsNoEvents(t *testing.T) {
	t.Parallel()

	// Zero productive events and a clean close with no finish frame is not an
	// answer at all: the request is re-sent without streaming (plan 123; the
	// pre-plan empty-answer behavior this test pinned is replaced by it).
	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "text/event-stream")
		_, _ = rec.Write([]byte(`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}` + "\n\n"))
		return rec.response(), nil
	})

	_, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if !errors.Is(err, llm.ErrStreamNoEvents) {
		t.Fatalf("Execute error = %v, want ErrStreamNoEvents", err)
	}
}

func TestOpenAICompatLLMStreamZeroOutputWithFinishFrameStaysAnEmptyAnswer(t *testing.T) {
	t.Parallel()

	// A finish frame with zero output is the empty-answer path the blank
	// output layer owns; plan 123 leaves it unchanged.
	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "text/event-stream")
		_, _ = rec.Write([]byte(`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}` + "\n\n"))
		_, _ = rec.Write([]byte(`data: {"id":"2","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n"))
		_, _ = rec.Write([]byte("data: [DONE]\n\n"))
		return rec.response(), nil
	})

	res, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v, want the empty-answer path", err)
	}
	if res == nil || res.Message == nil {
		t.Fatalf("expected non-nil result message")
	}
	if got := res.Message.TextContent(); got != "" {
		t.Fatalf("content = %q, want empty", got)
	}
}

// A clean close with no finish frame ends whatever the stream had produced:
// the thinking that never turned into text is a finished block at the death,
// and a call a later index already confirmed complete is reported ready —
// while the half-streamed call behind that index stays unreported, its
// arguments incomplete.
func TestOpenAICompatLLMStreamCleanCloseFinishesThinkingAndReadyCalls(t *testing.T) {
	t.Parallel()

	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "text/event-stream")
		_, _ = rec.Write([]byte(`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"the thought"},"finish_reason":null}]}` + "\n\n"))
		_, _ = rec.Write([]byte(`data: {"id":"2","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"content":"running it"},"finish_reason":null}]}` + "\n\n"))
		_, _ = rec.Write([]byte(`data: {"id":"3","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_die_1","type":"function","function":{"name":"shell","arguments":"{\"command\":\"echo kept\"}"}}]},"finish_reason":null}]}` + "\n\n"))
		// The first fragment of a second call is what confirms the first one
		// complete — the same shape a provider that dies mid-answer shows.
		_, _ = rec.Write([]byte(`data: {"id":"4","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_die_2","type":"function","function":{"name":"shell","arguments":"{\"comm"}}]},"finish_reason":null}]}` + "\n\n"))
		return rec.response(), nil
	})

	var reasoningDone, textDone int
	var ready []llm.ToolCall
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnReasoningDelta: func(string) {},
		OnReasoningDone:  func() { reasoningDone++ },
		OnDelta:          func(string) {},
		OnTextBlockDone:  func() { textDone++ },
		OnToolCallReady:  func(c llm.ToolCall) { ready = append(ready, c) },
	})
	_, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if !errors.Is(err, llm.ErrStreamTruncated) {
		t.Fatalf("Execute error = %v, want ErrStreamTruncated", err)
	}
	if reasoningDone != 1 {
		t.Fatalf("OnReasoningDone calls = %d, want 1 (the stream's death ends the thinking)", reasoningDone)
	}
	if textDone != 1 {
		t.Fatalf("OnTextBlockDone calls = %d, want 1 (the tool fragment ended the text in flight)", textDone)
	}
	if len(ready) != 1 || ready[0].ID != "call_die_1" || ready[0].Function.Arguments != `{"command":"echo kept"}` {
		t.Fatalf("ready calls = %+v, want only the confirmed call", ready)
	}
}

// A mid-read death ends the thinking the stream had produced: the compat
// stream has no thinking boundary of its own, so the read failure is it.
func TestOpenAICompatLLMStreamReadErrorFinishesThinking(t *testing.T) {
	t.Parallel()

	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "text/event-stream")
		_, _ = rec.Write([]byte(`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"the thought"},"finish_reason":null}]}` + "\n\n"))
		// No chunked terminator: the client's read ends mid-body, the way a
		// proxy cutting the connection looks.
		return rec.responseCut(), nil
	})

	reasoningDone := 0
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnReasoningDelta: func(string) {},
		OnReasoningDone:  func() { reasoningDone++ },
	})
	_, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil {
		t.Fatal("Execute must fail on the cut stream")
	}
	if reasoningDone != 1 {
		t.Fatalf("OnReasoningDone calls = %d, want 1 (the read failure ends the thinking)", reasoningDone)
	}
}

// A stream that already reported usage and then dies mid-body must leave that
// usage readable off the returned error: the retry loop adds it to the
// request's total, so a retried attempt's tokens are not silently lost.
func TestOpenAICompatLLMFailedAttemptCarriesItsUsage(t *testing.T) {
	t.Parallel()

	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "text/event-stream")
		_, _ = rec.Write([]byte(`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}],"usage":{"prompt_tokens":180,"completion_tokens":6,"total_tokens":186}}` + "\n\n"))
		// No chunked terminator: the client's read ends mid-body, the way a
		// proxy cutting the connection looks.
		return rec.responseCut(), nil
	})

	_, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil {
		t.Fatal("a cut stream must fail")
	}
	usage := llm.UsageFromError(err)
	if usage == nil {
		t.Fatalf("error = %v, want the attempt's usage readable off it", err)
	}
	if usage.InputTokens != 180 || usage.OutputTokens != 6 {
		t.Fatalf("usage = %+v, want the usage chunk the stream delivered", usage)
	}
}

func TestCompatStreamToolCallReadyFollowsIndexBoundaries(t *testing.T) {
	t.Parallel()

	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "text/event-stream")
		var body bytes.Buffer
		writeSSE := func(payload string) {
			body.WriteString("data: ")
			body.WriteString(payload)
			body.WriteString("\n\n")
		}
		writeSSE(`{"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`)
		writeSSE(`{"id":"2","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"content":"Let me check."},"finish_reason":null}]}`)
		writeSSE(`{"id":"3","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"get_weather","arguments":"{\"city\":"}}]},"finish_reason":null}]}`)
		writeSSE(`{"id":"4","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Paris\"}"}}]},"finish_reason":null}]}`)
		// Index 1 appearing for the first time completes call 0.
		writeSSE(`{"id":"5","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"get_time","arguments":"{}"}}]},"finish_reason":null}]}`)
		// Marker between the two calls' boundaries so the order log can tell
		// mid-stream readies from finish-frame readies.
		writeSSE(`{"id":"6","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{},"finish_reason":null}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`)
		writeSSE(`{"id":"7","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`)
		body.WriteString("data: [DONE]\n\n")
		_, _ = rec.Write(body.Bytes())
		return rec.response(), nil
	})

	var order []string
	var ready []llm.ToolCall
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnDelta:         func(string) { order = append(order, "text") },
		OnUsage:         func(int, int) { order = append(order, "usage") },
		OnTextBlockDone: func() { order = append(order, "text_block_done") },
		OnToolCallReady: func(call llm.ToolCall) {
			order = append(order, "ready:"+call.ID)
			ready = append(ready, call)
		},
		OnStopReason:  func(reason string) { order = append(order, "stop_reason:"+reason) },
		OnMessageStop: func() { order = append(order, "message_stop") },
	})
	res, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("weather?"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}

	want := []string{
		"text",
		"text_block_done", // first tool fragment seals the answer text
		"ready:call_a",    // index 1 first appearing completes call 0
		"usage",
		"ready:call_b", // finish frame completes the last call
		"stop_reason:tool_calls",
		"message_stop",
	}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("callback order = %v\nwant             %v", order, want)
	}
	if len(ready) != 2 || len(res.Message.ToolCalls) != 2 {
		t.Fatalf("ready=%d final=%d, want 2 and 2", len(ready), len(res.Message.ToolCalls))
	}
	for i := range ready {
		if !reflect.DeepEqual(ready[i], res.Message.ToolCalls[i]) {
			t.Fatalf("ready[%d] = %+v, final[%d] = %+v, want identical", i, ready[i], i, res.Message.ToolCalls[i])
		}
	}
	if ready[0].Function.Name != "get_weather" || ready[0].Function.Arguments != `{"city":"Paris"}` {
		t.Fatalf("ready[0] = %+v", ready[0])
	}
	if ready[1].Function.Name != "get_time" || ready[1].Function.Arguments != "{}" {
		t.Fatalf("ready[1] = %+v", ready[1])
	}
}

// A reply made only of a tool call — the shape GLM sends on most steps of a
// tool loop: no thinking, no text, the whole call in one chunk — has started
// at that chunk. The response start fires there, once, before the call is
// reported ready; without it the turn's first-token wait ran on until some
// later response's first word (6m55s for a turn whose model answered in 20s).
func TestCompatStreamToolOnlyReplyStartsAtItsCall(t *testing.T) {
	t.Parallel()

	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "text/event-stream")
		var body bytes.Buffer
		body.WriteString(`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","index":0,"type":"function","function":{"name":"shell","arguments":"{\"command\":\"ls\"}"}}]}}]}` + "\n\n")
		body.WriteString(`data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"finish_reason":"tool_calls","delta":{"role":"assistant","content":""}}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}` + "\n\n")
		body.WriteString("data: [DONE]\n\n")
		_, _ = rec.Write(body.Bytes())
		return rec.response(), nil
	})

	trace := newReplayTraceSink()
	ctx := llm.WithStreamSink(context.Background(), trace.sink())
	if _, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("list"))}, nil); err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	trace.assertTrace(t, []string{"started", "ready:shell", "stop:tool_calls", "message-stop"})
}

func TestCompatStreamToolCallReadySynthesizesStableID(t *testing.T) {
	t.Parallel()

	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "text/event-stream")
		var body bytes.Buffer
		writeSSE := func(payload string) {
			body.WriteString("data: ")
			body.WriteString(payload)
			body.WriteString("\n\n")
		}
		writeSSE(`{"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`)
		writeSSE(`{"id":"2","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"type":"function","function":{"name":"lookup","arguments":"{\"q\":\"x\"}"}}]},"finish_reason":null}]}`)
		writeSSE(`{"id":"3","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		body.WriteString("data: [DONE]\n\n")
		_, _ = rec.Write(body.Bytes())
		return rec.response(), nil
	})

	var order []string
	var ready []llm.ToolCall
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnToolCallReady: func(call llm.ToolCall) {
			order = append(order, "ready")
			ready = append(ready, call)
		},
		OnStopReason:  func(reason string) { order = append(order, "stop_reason:"+reason) },
		OnMessageStop: func() { order = append(order, "message_stop") },
	})
	res, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if !reflect.DeepEqual(order, []string{"ready", "stop_reason:stop", "message_stop"}) {
		t.Fatalf("callback order = %v", order)
	}
	if len(ready) != 1 || len(res.Message.ToolCalls) != 1 {
		t.Fatalf("ready=%d final=%d, want 1 and 1", len(ready), len(res.Message.ToolCalls))
	}
	if !regexp.MustCompile(`^call_0_[0-9a-f]{8}$`).MatchString(ready[0].ID) {
		t.Fatalf("synthesized ready ID = %q, want call_0_<8 hex>", ready[0].ID)
	}
	if ready[0].ID != res.Message.ToolCalls[0].ID {
		t.Fatalf("ready ID %q != final ID %q", ready[0].ID, res.Message.ToolCalls[0].ID)
	}
	if ready[0].Function.Name != "lookup" || ready[0].Function.Arguments != `{"q":"x"}` {
		t.Fatalf("ready = %+v", ready[0])
	}
}

// replayTraceSink records the sink callbacks in firing order; usage and
// snapshots are kept beside the trace because the non-streaming replay
// reports them before replaying the answer.
type replayTraceSink struct {
	trace     []string
	streamed  *bool
	ends      int
	ready     []llm.ToolCall
	usage     [][2]int
	snapshots [][2]int
}

func newReplayTraceSink() *replayTraceSink {
	return &replayTraceSink{streamed: new(bool)}
}

func (r *replayTraceSink) sink() *llm.StreamSink {
	return &llm.StreamSink{
		OnResponseStarted: func() { r.trace = append(r.trace, "started") },
		OnReasoningDelta:  func(s string) { r.trace = append(r.trace, "reasoning:"+s) },
		OnReasoningDone:   func() { r.trace = append(r.trace, "reasoning-done") },
		OnDelta:           func(s string) { r.trace = append(r.trace, "delta:"+s) },
		OnTextBlockDone:   func() { r.trace = append(r.trace, "text-block-done") },
		OnToolCallReady: func(c llm.ToolCall) {
			r.ready = append(r.ready, c)
			r.trace = append(r.trace, "ready:"+c.Function.Name)
		},
		OnStopReason:    func(reason string) { r.trace = append(r.trace, "stop:"+reason) },
		OnMessageStop:   func() { r.trace = append(r.trace, "message-stop") },
		OnUsage:         func(in, out int) { r.usage = append(r.usage, [2]int{in, out}) },
		OnUsageSnapshot: func(in, out int) { r.snapshots = append(r.snapshots, [2]int{in, out}) },
		OnEnd:           func() { r.ends++ },
		Streamed:        r.streamed,
	}
}

func (r *replayTraceSink) assertTrace(t *testing.T, want []string) {
	t.Helper()
	if !reflect.DeepEqual(r.trace, want) {
		t.Fatalf("sink trace = %v\nwant           %v", r.trace, want)
	}
}

// compatNonStreamingBody is one chat completion carrying every piece a replay
// must deliver: reasoning, answer text, a tool call, usage and a finish
// reason.
const compatNonStreamingBody = `{"id":"chatcmpl-test","object":"chat.completion","created":1,"model":"test","choices":[{"index":0,"message":{"role":"assistant","reasoning_content":"Think it through","content":"Hello there","tool_calls":[{"id":"call_1","type":"function","function":{"name":"weather","arguments":"{\"city\":\"Paris\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":7,"completion_tokens":5,"total_tokens":12}}`

func compatNonStreamingResponse() *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     http.StatusText(http.StatusOK),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(compatNonStreamingBody)),
	}
}

// The non-streaming switch overrides even a "stream": true operator overlay:
// the server must see a plain unary request with no stream_options.
func TestOpenAICompatLLMNonStreamingRequestUsesTheUnaryEndpoint(t *testing.T) {
	t.Parallel()

	var body map[string]any
	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
		payload, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(payload, &body); err != nil {
			return nil, err
		}
		return compatNonStreamingResponse(), nil
	})

	ctx := llm.WithNonStreamingRequest(context.Background())
	result, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if stream, ok := body["stream"].(bool); ok && stream {
		t.Fatalf("request stream = %#v, want absent or false", body["stream"])
	}
	if _, has := body["stream_options"]; has {
		t.Fatalf("request stream_options = %#v, want absent", body["stream_options"])
	}
	if got := result.Message.TextContent(); got != "Hello there" {
		t.Fatalf("message text = %q, want Hello there", got)
	}
	if len(result.Message.ToolCalls) != 1 ||
		result.Message.ToolCalls[0].ID != "call_1" ||
		result.Message.ToolCalls[0].Function.Name != "weather" ||
		result.Message.ToolCalls[0].Function.Arguments != `{"city":"Paris"}` {
		t.Fatalf("tool calls = %#v", result.Message.ToolCalls)
	}
	if result.Usage == nil || result.Usage.InputTokens != 7 || result.Usage.OutputTokens != 5 {
		t.Fatalf("usage = %#v, want 7/5", result.Usage)
	}
}

func TestOpenAICompatLLMNonStreamingResultIsReplayedToTheSink(t *testing.T) {
	t.Parallel()

	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(*http.Request) (*http.Response, error) {
		return compatNonStreamingResponse(), nil
	})
	rec := newReplayTraceSink()
	ctx := llm.WithNonStreamingRequest(llm.WithStreamSink(context.Background(), rec.sink()))
	result, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	rec.assertTrace(t, []string{
		"started",
		"reasoning:Think it through",
		"reasoning-done",
		"delta:Hello there",
		"text-block-done",
		"ready:weather",
		"stop:tool_calls",
		"message-stop",
	})
	if len(rec.usage) != 1 || rec.usage[0] != [2]int{7, 5} {
		t.Fatalf("usage deltas = %v, want one 7/5", rec.usage)
	}
	if len(rec.snapshots) != 1 || rec.snapshots[0] != [2]int{7, 5} {
		t.Fatalf("usage snapshots = %v, want one 7/5", rec.snapshots)
	}
	if len(rec.ready) != 1 || len(result.Message.ToolCalls) != 1 ||
		!reflect.DeepEqual(rec.ready[0], result.Message.ToolCalls[0]) {
		t.Fatalf("ready = %+v, final = %+v, want identical", rec.ready, result.Message.ToolCalls)
	}
	if !*rec.streamed {
		t.Fatal("Streamed was not set")
	}
	if rec.ends != 1 {
		t.Fatalf("OnEnd calls = %d, want 1", rec.ends)
	}
}

func TestOpenAICompatLLMNonStreamingTimeoutIsRetryable(t *testing.T) {
	orig := llm.NonStreamingTimeout
	llm.NonStreamingTimeout = 50 * time.Millisecond
	t.Cleanup(func() { llm.NonStreamingTimeout = orig })

	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
		select {
		case <-time.After(1 * time.Second):
			return compatNonStreamingResponse(), nil
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	})
	ctx := llm.WithNonStreamingRequest(context.Background())
	result, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil {
		t.Fatalf("Execute returned result %#v, want the non-streaming timeout", result)
	}
	if !errors.Is(err, llm.ErrNonStreamingTimeout) {
		t.Fatalf("error = %v, want ErrNonStreamingTimeout", err)
	}
	if !llm.IsRetryableNetworkError(err) {
		t.Fatalf("IsRetryableNetworkError(%v) = false, want true", err)
	}
}

// The compat stream has no thinking-end frame, so the thinking is complete
// where it stops being extendable: the first tool fragment. The carry has to be
// there before the call it precedes is reported ready, because that notice
// starts a provisional message written from the sink, and the carry carries the
// whole thinking verbatim, the way the finished message stamps it.
func TestCompatStreamHandsOverReasoningWhenItEnds(t *testing.T) {
	t.Parallel()

	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "text/event-stream")
		var body bytes.Buffer
		for _, chunk := range []string{
			`{"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":" Plan: "},"finish_reason":null}]}`,
			`{"id":"2","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"reasoning_content":"look first"},"finish_reason":null}]}`,
			`{"id":"3","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{\"q\":"}}]},"finish_reason":null}]}`,
			`{"id":"4","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"x\"}"}}]},"finish_reason":null}]}`,
			`{"id":"5","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		} {
			body.WriteString("data: ")
			body.WriteString(chunk)
			body.WriteString("\n\n")
		}
		body.WriteString("data: [DONE]\n\n")
		_, _ = rec.Write(body.Bytes())
		return rec.response(), nil
	})

	var order []string
	var carries []string
	var carryModel string
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnReasoningCarry: func(carry, model string) {
			order = append(order, "carry")
			carries = append(carries, carry)
			carryModel = model
		},
		OnReasoningDone: func() { order = append(order, "reasoning-done") },
		OnToolCallReady: func(llm.ToolCall) { order = append(order, "ready") },
	})
	res, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if len(carries) != 1 {
		t.Fatalf("carries = %d (order %v), want exactly 1", len(carries), order)
	}
	if want := []string{"carry", "ready"}; !reflect.DeepEqual(order[:min(2, len(order))], want) {
		t.Fatalf("first callbacks = %v (all %v), want %v", order[:min(2, len(order))], order, want)
	}
	if want := openAIReasoningCarryPrefix + " Plan: look first"; carries[0] != want {
		t.Fatalf("handed-over carry = %q, want %q", carries[0], want)
	}
	if carryModel != "gpt-test" {
		t.Fatalf("carry model = %q, want this client's model", carryModel)
	}
	// The streamed carry is the one the finished reply holds: one format, so a
	// provisional message and this reply replay the same reasoning.
	if res.Message.Name != carries[0] {
		t.Fatalf("finished reply carry = %q, want the streamed one %q", res.Message.Name, carries[0])
	}
}

// The non-streaming path replays a whole reply at once, so its reasoning is
// complete before the first replayed callback: the carry has to be handed over
// ahead of the replay, whose tool call starts a provisional message.
func TestCompatUnaryHandsOverCarryBeforeReplay(t *testing.T) {
	t.Parallel()

	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"id":      "chatcmpl-test",
			"object":  "chat.completion",
			"created": 1,
			"model":   "gpt-test",
			"choices": []map[string]any{{
				"index": 0,
				"message": map[string]any{
					"role":              "assistant",
					"content":           "on it",
					"reasoning_content": " Plan: look first",
					"tool_calls": []any{map[string]any{
						"id":   "call_1",
						"type": "function",
						"function": map[string]any{
							"name":      "lookup",
							"arguments": `{"q":"x"}`,
						},
					}},
				},
				"finish_reason": "tool_calls",
			}},
			"usage": map[string]any{"prompt_tokens": 3, "completion_tokens": 2, "total_tokens": 5},
		}
		if err := json.NewEncoder(&rec).Encode(resp); err != nil {
			t.Fatalf("encode response: %v", err)
		}
		return rec.response(), nil
	})

	var order []string
	var carry string
	ctx := llm.WithNonStreamingRequest(llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnReasoningCarry: func(c, model string) {
			order = append(order, "carry")
			carry = c
		},
		OnToolCallReady: func(llm.ToolCall) { order = append(order, "ready") },
	}))
	if _, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if want := []string{"carry", "ready"}; !reflect.DeepEqual(order, want) {
		t.Fatalf("callback order = %v, want %v", order, want)
	}
	if want := openAIReasoningCarryPrefix + " Plan: look first"; carry != want {
		t.Fatalf("handed-over carry = %q, want %q", carry, want)
	}
}

// compatReasoningRefusal responds the way a provider that does not accept a
// replayed reasoning field does: a 400 naming the field it refused.
func compatReasoningRefusal(field string) *http.Response {
	body := `{"error":{"message":"` + field + ` is not supported by this model","type":"invalid_request_error"}}`
	return &http.Response{
		StatusCode: http.StatusBadRequest,
		Status:     http.StatusText(http.StatusBadRequest),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

// compatRequestCarries reports whether a captured request body sends reasoning
// at all, under either name a provider is known to use.
func compatRequestCarries(body map[string]any) bool {
	messages, _ := body["messages"].([]any)
	for _, m := range messages {
		message, _ := m.(map[string]any)
		if _, ok := message[llm.CompatReasoningField]; ok {
			return true
		}
		if _, ok := message["reasoning"]; ok {
			return true
		}
	}
	return false
}

// A provider that refuses the replayed reasoning refuses it on every request of
// the conversation, because the same reasoning goes back each time: the refusal
// buys one resend without it, and everything the person said stays. Firing the
// sink's end twice would make the surface draw the one reply as two.
func TestCompatResendsWithoutReasoningWhenRefused(t *testing.T) {
	t.Parallel()

	var (
		requests int
		bodies   []map[string]any
	)
	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
		payload, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		var body map[string]any
		if err := json.Unmarshal(payload, &body); err != nil {
			return nil, err
		}
		requests++
		bodies = append(bodies, body)
		if compatRequestCarries(body) {
			return compatReasoningRefusal(llm.CompatReasoningField), nil
		}
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "text/event-stream")
		_, _ = rec.Write([]byte("data: " + `{"id":"1","object":"chat.completion.chunk","created":1,"model":"gpt-test","choices":[{"index":0,"delta":{"role":"assistant","content":"ok"},"finish_reason":null}]}` + "\n\n"))
		_, _ = rec.Write([]byte("data: " + `{"id":"2","object":"chat.completion.chunk","created":1,"model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n"))
		_, _ = rec.Write([]byte("data: [DONE]\n\n"))
		return rec.response(), nil
	})

	earlier := compatMessageFromOpenAI(compatChatResponseMessage{
		Role:             llm.RoleAssistant,
		ReasoningContent: "look at the list first",
		Content:          "reading it",
	}, "gpt-test", "")
	history := []llm.Message{llm.UserMessage(llm.Text("what is on the list?")), earlier}

	ends := 0
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{OnEnd: func() { ends++ }})
	res, err := client.Execute(ctx, history, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if requests != 2 {
		t.Fatalf("requests = %d, want the refusal and one resend", requests)
	}
	if got := res.Message.TextContent(); got != "ok" {
		t.Fatalf("answer = %q, want the resend's own answer", got)
	}
	if compatRequestCarries(bodies[1]) {
		t.Fatalf("resend still sent reasoning: %#v", bodies[1])
	}
	// The resend drops the reasoning and keeps the conversation: the question
	// and the answer it produced are both still there.
	messages, _ := bodies[1]["messages"].([]any)
	if len(messages) != len(history) {
		t.Fatalf("resend sent %d messages, want the conversation's %d", len(messages), len(history))
	}
	if ends != 1 {
		t.Fatalf("OnEnd calls = %d, want 1: one Execute is one reply", ends)
	}
}

// The resend only follows a refusal of the reasoning: a 400 about something
// else costs one request, and so does a 400 that names reasoning on a request
// that replayed none.
func TestCompatDoesNotResendUnrelatedFailures(t *testing.T) {
	t.Parallel()

	earlier := compatMessageFromOpenAI(compatChatResponseMessage{
		Role:             llm.RoleAssistant,
		ReasoningContent: "look at the list first",
		Content:          "reading it",
	}, "gpt-test", "")
	withReasoning := []llm.Message{llm.UserMessage(llm.Text("what is on the list?")), earlier}
	withoutReasoning := []llm.Message{llm.UserMessage(llm.Text("what is on the list?"))}

	tests := []struct {
		name     string
		messages []llm.Message
		response *http.Response
	}{
		{
			name:     "a 400 that does not name reasoning",
			messages: withReasoning,
			response: &http.Response{
				StatusCode: http.StatusBadRequest,
				Status:     http.StatusText(http.StatusBadRequest),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"unknown field temperature","type":"invalid_request_error"}}`)),
			},
		},
		{
			name:     "a reasoning 400 on a request that replayed none",
			messages: withoutReasoning,
			response: compatReasoningRefusal(llm.CompatReasoningField),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			requests := 0
			client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
				requests++
				return tc.response, nil
			})
			_, err := client.Execute(context.Background(), tc.messages, nil)
			if err == nil {
				t.Fatal("Execute succeeded, want the provider's 400")
			}
			if requests != 1 {
				t.Fatalf("requests = %d, want 1: this failure is not the reasoning's", requests)
			}
		})
	}
}

// A provider that names its reasoning field "reasoning" ignores
// reasoning_content, so the reply has to go back under that name — and the
// providers that use reasoning_content keep the plain carry, byte for byte, so
// their requests do not move.
func TestCompatReplaysReasoningUnderTheFieldItCameIn(t *testing.T) {
	t.Parallel()

	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":false}`), func(r *http.Request) (*http.Response, error) {
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "application/json")
		_, _ = rec.Write([]byte(`{"id":"chatcmpl-test","object":"chat.completion","created":1,"model":"gpt-test","choices":[{"index":0,"message":{"role":"assistant","reasoning":"look at the list first","content":"reading it","tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{\"q\":\"x\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`))
		return rec.response(), nil
	})
	result, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("what is on the list?"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if _, ok := llm.Decode(result.Message.Name); ok {
		t.Fatalf("carry %q was recorded as a Responses payload", result.Message.Name)
	}
	field, text, ok := llm.DecodeCompatReasoning(result.Message.Name)
	if !ok || field != "reasoning" || text != "look at the list first" {
		t.Fatalf("carry decoded to (%q, %q, %v), want the provider's own field", field, text, ok)
	}

	// One history, two providers' replies: the one that named its field goes
	// back under that name, the one that used reasoning_content does not move.
	defaultField := compatMessageFromOpenAI(compatChatResponseMessage{
		Role:             llm.RoleAssistant,
		ReasoningContent: "earlier thinking",
		Content:          "earlier answer",
	}, "gpt-test", "")
	var body map[string]any
	second := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":false}`), func(r *http.Request) (*http.Response, error) {
		payload, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(payload, &body); err != nil {
			return nil, err
		}
		rec := httptestResponseRecorder{header: http.Header{}}
		writeOpenAICompatTestResponse(t, &rec)
		return rec.response(), nil
	})
	history := []llm.Message{
		llm.UserMessage(llm.Text("what is on the list?")),
		*result.Message,
		llm.ToolResultMessage("call_1", llm.Text(`{"items":1}`)),
		defaultField,
		llm.UserMessage(llm.Text("and the earlier answer?")),
	}
	if _, err := second.Execute(context.Background(), history, nil); err != nil {
		t.Fatalf("second Execute returned error: %v", err)
	}
	messages, _ := body["messages"].([]any)
	if len(messages) != len(history) {
		t.Fatalf("request sent %d messages, want %d", len(messages), len(history))
	}
	own, _ := messages[1].(map[string]any)
	if own["reasoning"] != "look at the list first" {
		t.Fatalf("reply that named its field replayed as %#v, want it under reasoning", own)
	}
	if _, present := own[llm.CompatReasoningField]; present {
		t.Fatalf("reply carried both names: %#v", own)
	}
	other, _ := messages[3].(map[string]any)
	if other[llm.CompatReasoningField] != "earlier thinking" {
		t.Fatalf("reasoning_content reply replayed as %#v, want the default field", other)
	}
	if _, present := other["reasoning"]; present {
		t.Fatalf("reasoning_content reply gained a second field: %#v", other)
	}
}

// The stream assembles the same carry the finished message holds, so a reply cut
// off mid-stream is finished from a carry that records the field name the
// provider used — otherwise the provisional message would replay it under a
// name that provider does not read.
func TestCompatStreamRecordsTheReasoningField(t *testing.T) {
	t.Parallel()

	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "text/event-stream")
		var body bytes.Buffer
		for _, chunk := range []string{
			`{"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"role":"assistant","reasoning":" Plan: "},"finish_reason":null}]}`,
			`{"id":"2","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"reasoning":"look first"},"finish_reason":null}]}`,
			`{"id":"3","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":null}]}`,
			`{"id":"4","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		} {
			body.WriteString("data: ")
			body.WriteString(chunk)
			body.WriteString("\n\n")
		}
		body.WriteString("data: [DONE]\n\n")
		_, _ = rec.Write(body.Bytes())
		return rec.response(), nil
	})

	var handed []string
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnReasoningCarry: func(carry, model string) { handed = append(handed, carry) },
	})
	res, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if len(handed) != 1 {
		t.Fatalf("handed-over carries = %d, want 1", len(handed))
	}
	if handed[0] != res.Message.Name {
		t.Fatalf("streamed carry = %q, finished reply carry = %q, want one carry", handed[0], res.Message.Name)
	}
	field, text, ok := llm.DecodeCompatReasoning(res.Message.Name)
	if !ok || field != "reasoning" || text != " Plan: look first" {
		t.Fatalf("carry decoded to (%q, %q, %v), want the streamed field and text", field, text, ok)
	}
}

// Kimi K3.1 behind the QKey relay streams a whole thinking block as word
// joiners: characters no reader sees. A block of nothing but them is a
// thought with nothing to show, and it drew a card the reader saw as empty.
func TestOpenAICompatLLMStreamDropsTheReasoningNoReaderSees(t *testing.T) {
	t.Parallel()

	joiner := string(rune(0x2060))
	client := newTestOpenAICompatLLMWithParams(t, "/v1", "", []byte(`{"stream":true}`), func(r *http.Request) (*http.Response, error) {
		rec := httptestResponseRecorder{header: http.Header{}}
		rec.Header().Set("Content-Type", "text/event-stream")
		var body bytes.Buffer
		for _, chunk := range []string{
			`{"id":"1","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"` + joiner + `"},"finish_reason":null}]}`,
			`{"id":"2","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"content":"391"},"finish_reason":null}]}`,
			`{"id":"3","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		} {
			body.WriteString("data: ")
			body.WriteString(chunk)
			body.WriteString("\n\n")
		}
		body.WriteString("data: [DONE]\n\n")
		_, _ = rec.Write(body.Bytes())
		return rec.response(), nil
	})

	trace := newReplayTraceSink()
	ctx := llm.WithStreamSink(context.Background(), trace.sink())
	res, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("17*23=? number only"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	for _, line := range trace.trace {
		if strings.HasPrefix(line, "reasoning:") {
			t.Fatalf("sink saw %q, want no reasoning a reader cannot see", line)
		}
	}
	if strings.HasPrefix(res.Message.Name, openAIReasoningCarryPrefix) {
		t.Fatalf("reply carries reasoning %q, want none a reader can see", res.Message.Name)
	}
	if got := res.Message.TextContent(); got != "391" {
		t.Fatalf("answer = %q, want 391", got)
	}
}

// BEGIN SDK GOLDEN
//
// The six tests below pin the provider-visible behaviour of the compat client
// through its two public constructors alone: the exact path, query, headers and
// merged JSON body it sends, its isolation from the ambient OPENAI_*
// environment, the SSE event sequence and sink callbacks it consumes, the
// vendor-neutral error it reports, and the single HTTP attempt it makes. They
// name no provider SDK and touch no package internals, so the same bytes have
// to pass on both sides of a client migration.

func sdkGoldenExpectedJSON(t *testing.T, want string) any {
	t.Helper()
	var parsed any
	if err := json.Unmarshal([]byte(want), &parsed); err != nil {
		t.Fatalf("golden expectation is not JSON: %v", err)
	}
	return parsed
}

func sdkGoldenAssertBody(t *testing.T, got []byte, want string) {
	t.Helper()
	var parsed any
	if err := json.Unmarshal(got, &parsed); err != nil {
		t.Fatalf("request body is not JSON: %v\n%s", err, got)
	}
	expected := sdkGoldenExpectedJSON(t, want)
	if !reflect.DeepEqual(parsed, expected) {
		gotPretty, _ := json.MarshalIndent(parsed, "", "  ")
		wantPretty, _ := json.MarshalIndent(expected, "", "  ")
		t.Fatalf("request JSON mismatch:\n got: %s\nwant: %s", gotPretty, wantPretty)
	}
}

// sdkGoldenAssertHeaders compares the complete header map the server received.
// Content-Length is pinned to the byte length of the body the server read, so a
// missing auth header, an added SDK marker header or a stray empty key all fail.
func sdkGoldenAssertHeaders(t *testing.T, got http.Header, bodyLen int, pairs ...string) {
	t.Helper()
	want := http.Header{"Content-Length": []string{strconv.Itoa(bodyLen)}}
	for i := 0; i+1 < len(pairs); i += 2 {
		want.Set(pairs[i], pairs[i+1])
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("request headers mismatch:\n got: %v\nwant: %v", got, want)
	}
}

func sdkGoldenAssertNoMarkerHeaders(t *testing.T, got http.Header) {
	t.Helper()
	for _, name := range []string{"OpenAI-Organization", "OpenAI-Project"} {
		if value, ok := got[http.CanonicalHeaderKey(name)]; ok {
			t.Fatalf("request carries forbidden header %s: %v", name, value)
		}
	}
	for name := range got {
		if strings.HasPrefix(name, "X-Stainless-") {
			t.Fatalf("request carries SDK marker header %s: %q", name, got.Get(name))
		}
	}
}

func sdkGoldenAssertNoAuthorization(t *testing.T, got http.Header) {
	t.Helper()
	if value, ok := got["Authorization"]; ok {
		t.Fatalf("an empty api key must send no Authorization header, got %v", value)
	}
}

type sdkGoldenCaptured struct {
	Method   string
	Host     string
	Path     string
	RawQuery string
	Header   http.Header
	Body     []byte
}

type sdkGoldenServer struct {
	mu      sync.Mutex
	reqs    []sdkGoldenCaptured
	respond func(http.ResponseWriter, *http.Request)
}

func (s *sdkGoldenServer) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.mu.Lock()
	s.reqs = append(s.reqs, sdkGoldenCaptured{
		Method:   req.Method,
		Host:     req.Host,
		Path:     req.URL.Path,
		RawQuery: req.URL.RawQuery,
		Header:   req.Header.Clone(),
		Body:     body,
	})
	s.mu.Unlock()
	s.respond(w, req)
}

func (s *sdkGoldenServer) requests() []sdkGoldenCaptured {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]sdkGoldenCaptured, len(s.reqs))
	copy(out, s.reqs)
	return out
}

func newSDKGoldenServer(t *testing.T, respond func(http.ResponseWriter, *http.Request)) (*httptest.Server, *sdkGoldenServer) {
	t.Helper()
	rec := &sdkGoldenServer{respond: respond}
	srv := httptest.NewServer(rec)
	t.Cleanup(srv.Close)
	return srv, rec
}

func sdkGoldenOnlyRequest(t *testing.T, rec *sdkGoldenServer) sdkGoldenCaptured {
	t.Helper()
	reqs := rec.requests()
	if len(reqs) != 1 {
		t.Fatalf("server received %d requests, want exactly 1", len(reqs))
	}
	return reqs[0]
}

func sdkGoldenWriteJSON(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, body)
}

func sdkGoldenWriteSSE(w http.ResponseWriter, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	var body bytes.Buffer
	for _, event := range events {
		body.WriteString("data: ")
		body.WriteString(event)
		body.WriteString("\n\n")
	}
	_, _ = w.Write(body.Bytes())
}

const sdkGoldenCompletionResponse = `{"id":"chatcmpl-golden","object":"chat.completion","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"golden answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"prompt_tokens_details":{"cached_tokens":4}}}`

// sdkGoldenRedirectTransport is the recording transport handed to
// NewCompatLLMWithTransport. It must be given the client's complete base chain
// through SetBase and delegate to it; the logical target URL is recorded before
// the scheme and host are pointed at the local test server, so a default base
// URL pin never touches the network.
type sdkGoldenRedirectTransport struct {
	target       *url.URL
	mu           sync.Mutex
	base         http.RoundTripper
	setBaseCalls int
	logicalURLs  []string
}

func (rt *sdkGoldenRedirectTransport) SetBase(base http.RoundTripper) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.setBaseCalls++
	rt.base = base
}

func (rt *sdkGoldenRedirectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.mu.Lock()
	rt.logicalURLs = append(rt.logicalURLs, req.URL.String())
	base := rt.base
	rt.mu.Unlock()
	if base == nil {
		return nil, errors.New("sdk golden: the recording transport was given no base chain")
	}
	u := *req.URL
	u.Scheme = rt.target.Scheme
	u.Host = rt.target.Host
	clone := req.Clone(req.Context())
	clone.URL = &u
	clone.Host = ""
	return base.RoundTrip(clone)
}

func (rt *sdkGoldenRedirectTransport) assertContract(t *testing.T) []string {
	t.Helper()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.setBaseCalls != 1 {
		t.Fatalf("SetBase called %d times, want exactly once", rt.setBaseCalls)
	}
	if rt.base == nil {
		t.Fatal("SetBase was handed a nil base chain")
	}
	out := append([]string(nil), rt.logicalURLs...)
	return out
}

func newSDKGoldenRedirectTransport(t *testing.T, srv *httptest.Server) *sdkGoldenRedirectTransport {
	t.Helper()
	target, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse test server URL: %v", err)
	}
	return &sdkGoldenRedirectTransport{target: target}
}

func sdkGoldenStreamSink(events, ready *[]string, carry *string) *llm.StreamSink {
	return &llm.StreamSink{
		OnResponseStarted: func() { *events = append(*events, "started") },
		OnReasoningDelta:  func(s string) { *events = append(*events, "rdelta:"+s) },
		OnReasoningCarry: func(c, m string) {
			*carry = c
			*events = append(*events, "carry:"+m)
		},
		OnReasoningDone: func() { *events = append(*events, "rdone") },
		OnDelta:         func(s string) { *events = append(*events, "delta:"+s) },
		OnTextBlockDone: func() { *events = append(*events, "textdone") },
		OnToolCallReady: func(tc llm.ToolCall) {
			*ready = append(*ready, tc.ID+"|"+tc.Function.Name+"|"+tc.Function.Arguments)
			*events = append(*events, "toolready:"+tc.ID)
		},
		OnUsage:         func(in, out int) { *events = append(*events, fmt.Sprintf("usage:%d/%d", in, out)) },
		OnUsageSnapshot: func(in, out int) { *events = append(*events, fmt.Sprintf("snap:%d/%d", in, out)) },
		OnStopReason:    func(reason string) { *events = append(*events, "stop:"+reason) },
		OnMessageStop:   func() { *events = append(*events, "msgstop") },
		OnEnd:           func() { *events = append(*events, "end") },
	}
}

func TestCompatSDKGoldenPublicConstructorsAndUnaryWire(t *testing.T) {
	t.Run("prompt caching constructor unary wire", func(t *testing.T) {
		srv, rec := newSDKGoldenServer(t, func(w http.ResponseWriter, _ *http.Request) {
			sdkGoldenWriteJSON(w, `{"id":"chatcmpl-golden","object":"chat.completion","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"golden answer","reasoning_content":"golden thought","tool_calls":[{"id":"call_a","type":"function","function":{"name":"shell","arguments":"{\"cmd\":\"ls\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"prompt_tokens_details":{"cached_tokens":4}}}`)
		})

		params := []byte(`{"stream":false,"reasoning":{"effort":"xhigh"},"enable_thinking":true,"chat_template_kwargs":{"custom":"v"},"verbosity":"low","guided_choice":["yes","no"],"seed":7,"top_p":0.9,"stop":["END"],"n":1,"presence_penalty":0.1,"frequency_penalty":0.2,"metadata":{"env":"golden"},"service_tier":"auto","safety_identifier":"sid","user":"u1","logit_bias":{"50256":-10},"parallel_tool_calls":false,"store":true}`)
		client := NewCompatLLMWithPromptCaching("sk-golden", srv.URL+"/openai", "gpt-4o-mini", 0.7, 32, "/deployments/golden/chat/completions?api-version=2026-05-08", params, true)

		shell, err := llm.NewRawTool("shell", "Run a shell command.", map[string]any{
			"type":       "object",
			"properties": map[string]any{"cmd": map[string]any{"type": "string"}},
			"required":   []any{"cmd"},
		}, nil)
		if err != nil {
			t.Fatalf("build tool: %v", err)
		}
		readFile, err := llm.NewRawTool("read_file", "Read a file.", map[string]any{
			"type":       "object",
			"properties": map[string]any{"path": map[string]any{"type": "string"}},
		}, nil)
		if err != nil {
			t.Fatalf("build tool: %v", err)
		}

		replay := llm.Message{
			Role:           llm.RoleAssistant,
			Parts:          []llm.ContentPart{llm.Text("previous answer")},
			Name:           llm.EncodeCompatReasoning(llm.CompatReasoningField, "earlier thought"),
			ReasoningModel: "gpt-4o-mini",
		}
		messages := []llm.Message{
			{Role: llm.RoleSystem, Parts: []llm.ContentPart{llm.Text("You are golden.")}},
			{Role: llm.RoleUser, Parts: []llm.ContentPart{
				llm.Text("look at this"),
				llm.ImageURL("https://example.invalid/pic.png"),
				llm.FileBase64("spec.pdf", "application/pdf", "JVBERi0xLjQ="),
			}},
			llm.AssistantMessage(nil, llm.ToolCall{
				ID:       "call_prev",
				Type:     "function",
				Function: llm.FunctionCall{Name: "shell", Arguments: `{"cmd":"pwd"}`},
			}),
			llm.ToolResultMessage("call_prev", llm.Text("out")),
			replay,
		}

		ctx := llm.WithPromptCacheKey(context.Background(), "golden-session")
		res, err := client.Execute(ctx, messages, []*llm.Tool{shell, readFile})
		if err != nil {
			t.Fatalf("Execute returned error: %v", err)
		}

		got := sdkGoldenOnlyRequest(t, rec)
		if got.Method != http.MethodPost {
			t.Fatalf("method = %q, want POST", got.Method)
		}
		if got.Path != "/openai/deployments/golden/chat/completions" {
			t.Fatalf("path = %q, want the rewritten apiPath under the base URL", got.Path)
		}
		if got.RawQuery != "api-version=2026-05-08" {
			t.Fatalf("raw query = %q, want api-version=2026-05-08", got.RawQuery)
		}
		sdkGoldenAssertHeaders(t, got.Header, len(got.Body),
			"Accept", "application/json",
			"Accept-Encoding", "gzip",
			"Authorization", "Bearer sk-golden",
			"Content-Type", "application/json",
			"User-Agent", "Go-http-client/1.1",
		)
		sdkGoldenAssertBody(t, got.Body, `{
			"chat_template_kwargs": {"custom": "v", "enable_thinking": true},
			"enable_thinking": true,
			"frequency_penalty": 0.2,
			"guided_choice": ["yes", "no"],
			"logit_bias": {"50256": -10},
			"max_tokens": 32,
			"messages": [
				{"content": "You are golden.", "role": "system"},
				{"content": [
					{"text": "look at this", "type": "text"},
					{"image_url": {"url": "https://example.invalid/pic.png"}, "type": "image_url"},
					{"file": {"file_data": "data:application/pdf;base64,JVBERi0xLjQ=", "filename": "spec.pdf"}, "type": "file"}
				], "role": "user"},
				{"role": "assistant", "tool_calls": [{"function": {"arguments": "{\"cmd\":\"pwd\"}", "name": "shell"}, "id": "call_prev", "type": "function"}]},
				{"content": "out", "role": "tool", "tool_call_id": "call_prev"},
				{"content": "previous answer", "reasoning_content": "earlier thought", "role": "assistant"}
			],
			"metadata": {"env": "golden"},
			"model": "gpt-4o-mini",
			"n": 1,
			"parallel_tool_calls": false,
			"presence_penalty": 0.1,
			"prompt_cache_key": "golden-session",
			"reasoning_effort": "xhigh",
			"safety_identifier": "sid",
			"seed": 7,
			"service_tier": "auto",
			"stop": ["END"],
			"store": true,
			"stream": false,
			"temperature": 0.7,
			"tools": [
				{"function": {"description": "Run a shell command.", "name": "shell", "parameters": {"additionalProperties": false, "properties": {"cmd": {"type": "string"}}, "required": ["cmd"], "type": "object"}}, "type": "function"},
				{"function": {"description": "Read a file.", "name": "read_file", "parameters": {"additionalProperties": false, "properties": {"path": {"type": "string"}}, "type": "object"}}, "type": "function"}
			],
			"top_p": 0.9,
			"user": "u1",
			"verbosity": "low"
		}`)

		if res.StopReason != "tool_calls" {
			t.Fatalf("StopReason = %q, want tool_calls", res.StopReason)
		}
		if text := res.Message.TextContent(); text != "golden answer" {
			t.Fatalf("message text = %q, want golden answer", text)
		}
		if want := llm.EncodeCompatReasoning("", "golden thought"); res.Message.Name != want {
			t.Fatalf("Message.Name = %q, want %q", res.Message.Name, want)
		}
		if res.Message.ReasoningModel != "gpt-4o-mini" {
			t.Fatalf("ReasoningModel = %q, want gpt-4o-mini", res.Message.ReasoningModel)
		}
		if len(res.Message.ToolCalls) != 1 {
			t.Fatalf("tool calls = %d, want 1", len(res.Message.ToolCalls))
		}
		call := res.Message.ToolCalls[0]
		if call.ID != "call_a" || call.Type != "function" || call.Function.Name != "shell" || call.Function.Arguments != `{"cmd":"ls"}` {
			t.Fatalf("tool call = %+v, want call_a shell {\"cmd\":\"ls\"}", call)
		}
		wantUsage := llm.Usage{InputTokens: 6, OutputTokens: 5, CacheReadInputTokens: 4}
		if res.Usage == nil || *res.Usage != wantUsage {
			t.Fatalf("Usage = %+v, want %+v (cached tokens subtract from input)", res.Usage, wantUsage)
		}
		if res.BilledUsage != nil {
			t.Fatalf("BilledUsage = %+v, want nil for a single request", res.BilledUsage)
		}
	})

	t.Run("transport constructor reasoning model wire", func(t *testing.T) {
		srv, rec := newSDKGoldenServer(t, func(w http.ResponseWriter, _ *http.Request) {
			sdkGoldenWriteJSON(w, `{"id":"chatcmpl-reason","object":"chat.completion","created":1,"model":"gpt-5","choices":[{"index":0,"message":{"role":"assistant","content":"reasoned answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":10,"prompt_tokens_details":{"cached_tokens":2}}}`)
		})
		rt := newSDKGoldenRedirectTransport(t, srv)
		client := NewCompatLLMWithTransport("sk-reasoning", "https://api.openai.com/v1", "gpt-5", 0, 1024, "", []byte(`{"stream":false,"reasoning":{"effort":"high"},"enable_thinking":true}`), rt)

		messages := []llm.Message{{Role: llm.RoleUser, Parts: []llm.ContentPart{
			llm.Text("solve it"),
			llm.FileBase64("spec.pdf", "application/pdf", "JVBERi0xLjQ="),
		}}}
		res, err := client.Execute(context.Background(), messages, nil)
		if err != nil {
			t.Fatalf("Execute returned error: %v", err)
		}

		logicalURLs := rt.assertContract(t)
		if len(logicalURLs) != 1 || logicalURLs[0] != "https://api.openai.com/v1/chat/completions" {
			t.Fatalf("logical target URLs = %v, want [https://api.openai.com/v1/chat/completions]", logicalURLs)
		}
		got := sdkGoldenOnlyRequest(t, rec)
		if got.Path != "/v1/chat/completions" || got.RawQuery != "" {
			t.Fatalf("path/query = %q?%q, want /v1/chat/completions with no query", got.Path, got.RawQuery)
		}
		sdkGoldenAssertHeaders(t, got.Header, len(got.Body),
			"Accept", "application/json",
			"Accept-Encoding", "gzip",
			"Authorization", "Bearer sk-reasoning",
			"Content-Type", "application/json",
			"User-Agent", "Go-http-client/1.1",
		)
		sdkGoldenAssertBody(t, got.Body, `{
			"chat_template_kwargs": {"enable_thinking": true},
			"enable_thinking": true,
			"max_completion_tokens": 1024,
			"messages": [
				{"content": [
					{"text": "solve it", "type": "text"},
					{"file": {"file_data": "data:application/pdf;base64,JVBERi0xLjQ=", "filename": "spec.pdf"}, "type": "file"}
				], "role": "user"}
			],
			"model": "gpt-5",
			"reasoning_effort": "high",
			"stream": false
		}`)

		if res.StopReason != "stop" {
			t.Fatalf("StopReason = %q, want stop", res.StopReason)
		}
		if text := res.Message.TextContent(); text != "reasoned answer" {
			t.Fatalf("message text = %q, want reasoned answer", text)
		}
		wantUsage := llm.Usage{InputTokens: 5, OutputTokens: 3, CacheReadInputTokens: 2}
		if res.Usage == nil || *res.Usage != wantUsage {
			t.Fatalf("Usage = %+v, want %+v", res.Usage, wantUsage)
		}
	})
}

func TestCompatSDKGoldenEnvironmentAndDefaults(t *testing.T) {
	t.Setenv("OPENAI_BASE_URL", "https://ambient.invalid/v9")
	t.Setenv("OPENAI_API_KEY", "sk-ambient")
	t.Setenv("OPENAI_ORG_ID", "org-ambient")
	t.Setenv("OPENAI_PROJECT_ID", "proj-ambient")
	t.Setenv("OPENAI_WEBHOOK_SECRET", "whsec-ambient")

	const defaultBody = `{"max_tokens":16,"messages":[{"content":"hi","role":"user"}],"model":"gpt-4o-mini","stream":false}`

	assertNoAmbient := func(t *testing.T, got sdkGoldenCaptured, logicalURLs []string) {
		t.Helper()
		for _, value := range got.Header.Values("Authorization") {
			if strings.Contains(value, "sk-ambient") {
				t.Fatalf("ambient api key leaked into Authorization: %q", value)
			}
		}
		for _, value := range logicalURLs {
			if strings.Contains(value, "ambient.invalid") {
				t.Fatalf("ambient base URL leaked into the target: %q", value)
			}
		}
		if got.Host == "" {
			t.Fatal("captured request has no Host")
		}
	}

	t.Run("default base URL and empty api key", func(t *testing.T) {
		srv, rec := newSDKGoldenServer(t, func(w http.ResponseWriter, _ *http.Request) {
			sdkGoldenWriteJSON(w, sdkGoldenCompletionResponse)
		})
		rt := newSDKGoldenRedirectTransport(t, srv)
		client := NewCompatLLMWithTransport("", "", "gpt-4o-mini", 0, 16, "", []byte(`{"stream":false}`), rt)
		if _, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
			t.Fatalf("Execute returned error: %v", err)
		}
		logicalURLs := rt.assertContract(t)
		if len(logicalURLs) != 1 || logicalURLs[0] != "https://api.openai.com/v1/chat/completions" {
			t.Fatalf("logical target URLs = %v, want the old default https://api.openai.com/v1/chat/completions", logicalURLs)
		}
		got := sdkGoldenOnlyRequest(t, rec)
		if got.Path != "/v1/chat/completions" || got.RawQuery != "" {
			t.Fatalf("path/query = %q?%q, want /v1/chat/completions with no query", got.Path, got.RawQuery)
		}
		sdkGoldenAssertHeaders(t, got.Header, len(got.Body),
			"Accept", "application/json",
			"Accept-Encoding", "gzip",
			"Content-Type", "application/json",
			"User-Agent", "Go-http-client/1.1",
		)
		sdkGoldenAssertNoMarkerHeaders(t, got.Header)
		sdkGoldenAssertNoAuthorization(t, got.Header)
		sdkGoldenAssertBody(t, got.Body, defaultBody)
		assertNoAmbient(t, got, logicalURLs)
	})

	t.Run("default base URL and explicit api key", func(t *testing.T) {
		srv, rec := newSDKGoldenServer(t, func(w http.ResponseWriter, _ *http.Request) {
			sdkGoldenWriteJSON(w, sdkGoldenCompletionResponse)
		})
		rt := newSDKGoldenRedirectTransport(t, srv)
		client := NewCompatLLMWithTransport("sk-explicit", "", "gpt-4o-mini", 0, 16, "", []byte(`{"stream":false}`), rt)
		if _, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
			t.Fatalf("Execute returned error: %v", err)
		}
		logicalURLs := rt.assertContract(t)
		if len(logicalURLs) != 1 || logicalURLs[0] != "https://api.openai.com/v1/chat/completions" {
			t.Fatalf("logical target URLs = %v, want the old default https://api.openai.com/v1/chat/completions", logicalURLs)
		}
		got := sdkGoldenOnlyRequest(t, rec)
		if got.Path != "/v1/chat/completions" {
			t.Fatalf("path = %q, want /v1/chat/completions", got.Path)
		}
		sdkGoldenAssertHeaders(t, got.Header, len(got.Body),
			"Accept", "application/json",
			"Accept-Encoding", "gzip",
			"Authorization", "Bearer sk-explicit",
			"Content-Type", "application/json",
			"User-Agent", "Go-http-client/1.1",
		)
		sdkGoldenAssertNoMarkerHeaders(t, got.Header)
		sdkGoldenAssertBody(t, got.Body, defaultBody)
		assertNoAmbient(t, got, logicalURLs)
	})

	t.Run("explicit base URL and explicit api key", func(t *testing.T) {
		srv, rec := newSDKGoldenServer(t, func(w http.ResponseWriter, _ *http.Request) {
			sdkGoldenWriteJSON(w, sdkGoldenCompletionResponse)
		})
		client := NewCompatLLMWithPromptCaching("sk-explicit", srv.URL, "gpt-4o-mini", 0, 16, "", []byte(`{"stream":false}`), false)
		if _, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
			t.Fatalf("Execute returned error: %v", err)
		}
		got := sdkGoldenOnlyRequest(t, rec)
		if got.Path != "/chat/completions" {
			t.Fatalf("path = %q, want /chat/completions", got.Path)
		}
		sdkGoldenAssertHeaders(t, got.Header, len(got.Body),
			"Accept", "application/json",
			"Accept-Encoding", "gzip",
			"Authorization", "Bearer sk-explicit",
			"Content-Type", "application/json",
			"User-Agent", "Go-http-client/1.1",
		)
		sdkGoldenAssertNoMarkerHeaders(t, got.Header)
		sdkGoldenAssertBody(t, got.Body, defaultBody)
		assertNoAmbient(t, got, nil)
	})

	t.Run("explicit base URL and empty api key", func(t *testing.T) {
		srv, rec := newSDKGoldenServer(t, func(w http.ResponseWriter, _ *http.Request) {
			sdkGoldenWriteJSON(w, sdkGoldenCompletionResponse)
		})
		client := NewCompatLLMWithPromptCaching("", srv.URL, "gpt-4o-mini", 0, 16, "", []byte(`{"stream":false}`), false)
		if _, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
			t.Fatalf("Execute returned error: %v", err)
		}
		got := sdkGoldenOnlyRequest(t, rec)
		if got.Path != "/chat/completions" {
			t.Fatalf("path = %q, want /chat/completions", got.Path)
		}
		sdkGoldenAssertHeaders(t, got.Header, len(got.Body),
			"Accept", "application/json",
			"Accept-Encoding", "gzip",
			"Content-Type", "application/json",
			"User-Agent", "Go-http-client/1.1",
		)
		sdkGoldenAssertNoMarkerHeaders(t, got.Header)
		sdkGoldenAssertNoAuthorization(t, got.Header)
		sdkGoldenAssertBody(t, got.Body, defaultBody)
		assertNoAmbient(t, got, nil)
	})
}

func TestCompatSDKGoldenStructuredAndToolsWire(t *testing.T) {
	t.Run("structured output response format", func(t *testing.T) {
		srv, rec := newSDKGoldenServer(t, func(w http.ResponseWriter, _ *http.Request) {
			sdkGoldenWriteJSON(w, sdkGoldenCompletionResponse)
		})
		client := NewCompatLLMWithPromptCaching("sk-struct", srv.URL, "gpt-4o-mini", 0, 128, "", []byte(`{"stream":false,"reasoning":{"effort":"medium"}}`), false)
		structured, ok := client.(llm.StructuredOutputLLM)
		if !ok {
			t.Fatal("the compat client must implement llm.StructuredOutputLLM")
		}
		spec := llm.StructuredOutputSpec{
			Name:        "answer",
			Description: "Answer shape.",
			Schema: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{"text": map[string]any{"type": "string"}},
				"required":             []any{"text"},
				"additionalProperties": false,
			},
			Strict: true,
		}
		res, err := structured.ExecuteStructured(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, spec)
		if err != nil {
			t.Fatalf("ExecuteStructured returned error: %v", err)
		}
		if text := res.Message.TextContent(); text != "golden answer" {
			t.Fatalf("message text = %q, want golden answer", text)
		}
		got := sdkGoldenOnlyRequest(t, rec)
		sdkGoldenAssertBody(t, got.Body, `{
			"max_tokens": 128,
			"messages": [{"content": "hi", "role": "user"}],
			"model": "gpt-4o-mini",
			"reasoning_effort": "medium",
			"response_format": {
				"json_schema": {
					"description": "Answer shape.",
					"name": "answer",
					"schema": {
						"additionalProperties": false,
						"properties": {"text": {"type": "string"}},
						"required": ["text"],
						"type": "object"
					},
					"strict": true
				},
				"type": "json_schema"
			},
			"stream": false
		}`)
	})

	t.Run("tools and message parts", func(t *testing.T) {
		srv, rec := newSDKGoldenServer(t, func(w http.ResponseWriter, _ *http.Request) {
			sdkGoldenWriteJSON(w, sdkGoldenCompletionResponse)
		})
		client := NewCompatLLMWithPromptCaching("sk-tools", srv.URL, "gpt-4o-mini", 0, 64, "", []byte(`{"stream":false}`), false)

		readFile, err := llm.NewRawTool("read_file", "Read a file.", map[string]any{
			"type":       "object",
			"properties": map[string]any{"path": map[string]any{"type": "string"}},
		}, nil)
		if err != nil {
			t.Fatalf("build tool: %v", err)
		}
		shell, err := llm.NewRawTool("shell", "Run a shell command.", map[string]any{
			"type":       "object",
			"properties": map[string]any{"cmd": map[string]any{"type": "string"}},
		}, nil)
		if err != nil {
			t.Fatalf("build tool: %v", err)
		}

		messages := []llm.Message{
			llm.UserMessage(llm.Text("describe"), llm.ImageURL("https://example.invalid/pic.png")),
			llm.AssistantMessage(nil, llm.ToolCall{
				ID:       "call_1",
				Type:     "function",
				Function: llm.FunctionCall{Name: "shell", Arguments: `{"cmd":"ls"}`},
			}),
			llm.ToolResultMessage("call_1", llm.Text("done")),
		}
		if _, err := client.Execute(context.Background(), messages, []*llm.Tool{readFile, shell}); err != nil {
			t.Fatalf("Execute returned error: %v", err)
		}

		got := sdkGoldenOnlyRequest(t, rec)
		if strings.Contains(string(got.Body), `"strict"`) {
			t.Fatalf("tool definitions must not carry strict=false: %s", got.Body)
		}
		sdkGoldenAssertBody(t, got.Body, `{
			"max_tokens": 64,
			"messages": [
				{"content": [
					{"text": "describe", "type": "text"},
					{"image_url": {"url": "https://example.invalid/pic.png"}, "type": "image_url"}
				], "role": "user"},
				{"role": "assistant", "tool_calls": [{"function": {"arguments": "{\"cmd\":\"ls\"}", "name": "shell"}, "id": "call_1", "type": "function"}]},
				{"content": "done", "role": "tool", "tool_call_id": "call_1"}
			],
			"model": "gpt-4o-mini",
			"stream": false,
			"tools": [
				{"function": {"description": "Read a file.", "name": "read_file", "parameters": {"additionalProperties": false, "properties": {"path": {"type": "string"}}, "type": "object"}}, "type": "function"},
				{"function": {"description": "Run a shell command.", "name": "shell", "parameters": {"additionalProperties": false, "properties": {"cmd": {"type": "string"}}, "type": "object"}}, "type": "function"}
			]
		}`)
	})
}

func TestCompatSDKGoldenStreamWireAndEvents(t *testing.T) {
	t.Run("stream request, events and result", func(t *testing.T) {
		srv, rec := newSDKGoldenServer(t, func(w http.ResponseWriter, _ *http.Request) {
			sdkGoldenWriteSSE(w,
				`{"id":"1","object":"chat.completion.chunk","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`,
				`{"id":"2","object":"chat.completion.chunk","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"delta":{"reasoning":"step one "},"finish_reason":null}]}`,
				`{"id":"3","object":"chat.completion.chunk","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"delta":{"content":"answer ","reasoning_content":"step two"},"finish_reason":null}]}`,
				`{"id":"4","object":"chat.completion.chunk","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"delta":{"content":"text"},"finish_reason":null}],"usage":{"prompt_tokens":12,"completion_tokens":6,"total_tokens":18,"prompt_tokens_details":{"cached_tokens":3}}}`,
				`{"id":"5","object":"chat.completion.chunk","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_stream","type":"function","function":{"name":"shell","arguments":"{\"cmd\":"}}]},"finish_reason":null}]}`,
				`{"id":"6","object":"chat.completion.chunk","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"ls\"}"}}]},"finish_reason":"tool_calls"}]}`,
				`[DONE]`,
			)
		})
		client := NewCompatLLMWithPromptCaching("sk-stream", srv.URL, "gpt-4o-mini", 0, 64, "", []byte(`{"stream":true}`), false)

		var events []string
		var ready []string
		carry := ""
		ctx := llm.WithStreamSink(context.Background(), sdkGoldenStreamSink(&events, &ready, &carry))
		res, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
		if err != nil {
			t.Fatalf("Execute returned error: %v", err)
		}

		got := sdkGoldenOnlyRequest(t, rec)
		sdkGoldenAssertHeaders(t, got.Header, len(got.Body),
			"Accept", "text/event-stream",
			"Accept-Encoding", "gzip",
			"Authorization", "Bearer sk-stream",
			"Cache-Control", "no-cache",
			"Connection", "keep-alive",
			"Content-Type", "application/json",
			"User-Agent", "Go-http-client/1.1",
		)
		sdkGoldenAssertBody(t, got.Body, `{
			"max_tokens": 64,
			"messages": [{"content": "hi", "role": "user"}],
			"model": "gpt-4o-mini",
			"stream": true,
			"stream_options": {"include_usage": true}
		}`)

		wantEvents := []string{
			"started",
			"rdelta:step one ",
			"rdelta:step two",
			"carry:gpt-4o-mini",
			"delta:answer ",
			"usage:12/6",
			"snap:12/6",
			"delta:text",
			"textdone",
			"toolready:call_stream",
			"stop:tool_calls",
			"msgstop",
			"rdone",
			"end",
		}
		if !reflect.DeepEqual(events, wantEvents) {
			t.Fatalf("sink events =\n %q\nwant\n %q", events, wantEvents)
		}
		if wantReady := []string{`call_stream|shell|{"cmd":"ls"}`}; !reflect.DeepEqual(ready, wantReady) {
			t.Fatalf("tool-ready callbacks = %q, want %q", ready, wantReady)
		}
		wantCarry := llm.EncodeCompatReasoning("reasoning", "step one step two")
		if carry != wantCarry {
			t.Fatalf("reasoning carry = %q, want %q", carry, wantCarry)
		}

		if res.StopReason != "tool_calls" {
			t.Fatalf("StopReason = %q, want tool_calls", res.StopReason)
		}
		if text := res.Message.TextContent(); text != "answer text" {
			t.Fatalf("message text = %q, want answer text", text)
		}
		if res.Message.Name != wantCarry {
			t.Fatalf("Message.Name = %q, want the carry %q", res.Message.Name, wantCarry)
		}
		if len(res.Message.ToolCalls) != 1 {
			t.Fatalf("tool calls = %d, want 1", len(res.Message.ToolCalls))
		}
		call := res.Message.ToolCalls[0]
		if call.ID != "call_stream" || call.Type != "function" || call.Function.Name != "shell" || call.Function.Arguments != `{"cmd":"ls"}` {
			t.Fatalf("tool call = %+v, want call_stream shell {\"cmd\":\"ls\"}", call)
		}
		wantUsage := llm.Usage{InputTokens: 9, OutputTokens: 6, CacheReadInputTokens: 3}
		if res.Usage == nil || *res.Usage != wantUsage {
			t.Fatalf("Usage = %+v, want %+v", res.Usage, wantUsage)
		}
		if res.BilledUsage != nil {
			t.Fatalf("BilledUsage = %+v, want nil for a single request", res.BilledUsage)
		}
	})

	t.Run("reasoning field missing null empty", func(t *testing.T) {
		srv, rec := newSDKGoldenServer(t, func(w http.ResponseWriter, _ *http.Request) {
			sdkGoldenWriteSSE(w,
				`{"id":"1","object":"chat.completion.chunk","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"delta":{"role":"assistant","reasoning":null},"finish_reason":null}]}`,
				`{"id":"2","object":"chat.completion.chunk","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"delta":{"reasoning_content":null},"finish_reason":null}]}`,
				`{"id":"3","object":"chat.completion.chunk","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"delta":{"reasoning_content":""},"finish_reason":null}]}`,
				`{"id":"4","object":"chat.completion.chunk","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"delta":{"content":"kept"},"finish_reason":null}]}`,
				`{"id":"5","object":"chat.completion.chunk","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
				`[DONE]`,
			)
		})
		client := NewCompatLLMWithPromptCaching("sk-reasoning-variants", srv.URL, "gpt-4o-mini", 0, 16, "", []byte(`{"stream":true}`), false)

		var events []string
		var ready []string
		carry := ""
		ctx := llm.WithStreamSink(context.Background(), sdkGoldenStreamSink(&events, &ready, &carry))
		res, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
		if err != nil {
			t.Fatalf("Execute returned error: %v", err)
		}
		for _, event := range events {
			if strings.HasPrefix(event, "rdelta:") || strings.HasPrefix(event, "rdone") || strings.HasPrefix(event, "carry:") {
				t.Fatalf("sink saw reasoning event %q for a reply with no readable reasoning: %q", event, events)
			}
		}
		if carry != "" {
			t.Fatalf("carry = %q, want none", carry)
		}
		if res.Message.Name != "" {
			t.Fatalf("Message.Name = %q, want none", res.Message.Name)
		}
		if text := res.Message.TextContent(); text != "kept" {
			t.Fatalf("message text = %q, want kept", text)
		}
		if len(rec.requests()) != 1 {
			t.Fatalf("requests = %d, want 1", len(rec.requests()))
		}
	})

	t.Run("malformed reasoning field errors", func(t *testing.T) {
		t.Run("unary", func(t *testing.T) {
			srv, _ := newSDKGoldenServer(t, func(w http.ResponseWriter, _ *http.Request) {
				sdkGoldenWriteJSON(w, `{"id":"x","object":"chat.completion","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"hi","reasoning_content":123},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
			})
			client := NewCompatLLMWithPromptCaching("sk-malformed", srv.URL, "gpt-4o-mini", 0, 16, "", []byte(`{"stream":false}`), false)
			_, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
			assertMalformedReasoningError(t, err)
		})
		t.Run("stream", func(t *testing.T) {
			srv, _ := newSDKGoldenServer(t, func(w http.ResponseWriter, _ *http.Request) {
				sdkGoldenWriteSSE(w,
					`{"id":"1","object":"chat.completion.chunk","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"delta":{"reasoning_content":123},"finish_reason":null}]}`,
					`{"id":"2","object":"chat.completion.chunk","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
					`[DONE]`,
				)
			})
			client := NewCompatLLMWithPromptCaching("sk-malformed", srv.URL, "gpt-4o-mini", 0, 16, "", []byte(`{"stream":true}`), false)
			_, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
			assertMalformedReasoningError(t, err)
		})
	})
}

func assertMalformedReasoningError(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("a malformed reasoning_content must fail the request")
	}
	var typeErr *json.UnmarshalTypeError
	if !errors.As(err, &typeErr) {
		t.Fatalf("error = %T %v, want a JSON type error (the old client failed the decode)", err, err)
	}
	var apiErr *llm.APIError
	if errors.As(err, &apiErr) {
		t.Fatalf("error = %v, must not claim an HTTP status", apiErr)
	}
	if got := llm.HTTPStatusOf(err); got != 0 {
		t.Fatalf("HTTPStatusOf = %d, want 0", got)
	}
	if llm.IsRetryableNetworkError(err) {
		t.Fatal("a malformed reasoning field is not a retryable network error")
	}
}

func TestCompatSDKGoldenProviderErrors(t *testing.T) {
	type errorCase struct {
		name       string
		status     int
		headers    map[string]string
		body       string
		code       string
		typ        string
		message    string
		retryAfter time.Duration
		rateLimit  *llm.RateLimit
		retryable  bool
		exceeded   bool
	}
	cases := []errorCase{
		{
			name:     "envelope",
			status:   http.StatusBadRequest,
			body:     `{"error":{"code":"context_length_exceeded","type":"invalid_request_error","message":"reduce the length of the messages"}}`,
			code:     "context_length_exceeded",
			typ:      "invalid_request_error",
			message:  `{"error":{"code":"context_length_exceeded","type":"invalid_request_error","message":"reduce the length of the messages"}}`,
			exceeded: true,
		},
		{
			name:      "envelope with retry-after",
			status:    http.StatusTooManyRequests,
			headers:   map[string]string{"Retry-After": "2"},
			body:      `{"error":{"type":"requests","message":"slow down"}}`,
			typ:       "requests",
			message:   `{"error":{"type":"requests","message":"slow down"}}`,
			rateLimit: &llm.RateLimit{Reason: "requests", Message: "slow down"},
		},
		{
			name:      "non-envelope JSON",
			status:    http.StatusBadGateway,
			body:      `{"error":"响应体读取失败"}`,
			typ:       "provider_error",
			message:   `{"error":"响应体读取失败"}`,
			retryable: true,
		},
		{
			name:      "text",
			status:    http.StatusServiceUnavailable,
			body:      `upstream JSON decoder failed`,
			typ:       "provider_error",
			message:   "upstream JSON decoder failed",
			retryable: true,
		},
		{
			name:      "empty 502",
			status:    http.StatusBadGateway,
			body:      ``,
			typ:       "provider_error",
			message:   "502 Bad Gateway",
			retryable: true,
		},
	}

	for _, tc := range cases {
		for _, streaming := range []bool{false, true} {
			mode := "unary"
			params := `{"stream":false}`
			if streaming {
				mode = "stream"
				params = `{"stream":true}`
			}
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				status, headers, body := tc.status, tc.headers, tc.body
				srv, rec := newSDKGoldenServer(t, func(w http.ResponseWriter, _ *http.Request) {
					for k, v := range headers {
						w.Header().Set(k, v)
					}
					w.WriteHeader(status)
					_, _ = io.WriteString(w, body)
				})
				client := NewCompatLLMWithPromptCaching("sk-error", srv.URL, "gpt-4o-mini", 0, 16, "", []byte(params), false)
				_, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
				if err == nil {
					t.Fatalf("Execute succeeded, want HTTP %d", status)
				}
				var apiErr *llm.APIError
				if !errors.As(err, &apiErr) || apiErr == nil {
					t.Fatalf("error = %T %v, want *llm.APIError", err, err)
				}
				if apiErr.StatusCode != status {
					t.Fatalf("StatusCode = %d, want %d", apiErr.StatusCode, status)
				}
				if apiErr.Code != tc.code {
					t.Fatalf("Code = %q, want %q", apiErr.Code, tc.code)
				}
				if apiErr.Type != tc.typ {
					t.Fatalf("Type = %q, want %q", apiErr.Type, tc.typ)
				}
				if apiErr.Message != tc.message {
					t.Fatalf("Message = %q, want %q", apiErr.Message, tc.message)
				}
				if apiErr.RetryAfter != tc.retryAfter {
					t.Fatalf("RetryAfter = %v, want %v (the compat boundary never read Retry-After)", apiErr.RetryAfter, tc.retryAfter)
				}
				if tc.rateLimit == nil {
					if apiErr.RateLimit != nil {
						t.Fatalf("RateLimit = %+v, want nil", apiErr.RateLimit)
					}
				} else {
					if apiErr.RateLimit == nil {
						t.Fatal("RateLimit = nil, want the provider's throttling detail")
					}
					if apiErr.RateLimit.Quota != tc.rateLimit.Quota ||
						apiErr.RateLimit.Plan != tc.rateLimit.Plan ||
						apiErr.RateLimit.Reason != tc.rateLimit.Reason ||
						apiErr.RateLimit.Message != tc.rateLimit.Message ||
						apiErr.RateLimit.RetryAfter != tc.rateLimit.RetryAfter ||
						!apiErr.RateLimit.ResetAt.IsZero() {
						t.Fatalf("RateLimit = %+v, want %+v", apiErr.RateLimit, tc.rateLimit)
					}
				}
				if got := llm.HTTPStatusOf(err); got != status {
					t.Fatalf("HTTPStatusOf = %d, want %d", got, status)
				}
				if got := llm.IsRetryableNetworkError(err); got != tc.retryable {
					t.Fatalf("IsRetryableNetworkError = %v, want %v", got, tc.retryable)
				}
				if got := llm.IsExceeded(err); got != tc.exceeded {
					t.Fatalf("IsExceeded = %v, want %v", got, tc.exceeded)
				}
				if got := len(rec.requests()); got != 1 {
					t.Fatalf("requests = %d, want exactly 1", got)
				}
			})
		}
	}
}

func TestCompatSDKGoldenSingleHTTPAttempt(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		mode := "unary"
		params := `{"stream":false}`
		if streaming {
			mode = "stream"
			params = `{"stream":true}`
		}
		t.Run(mode, func(t *testing.T) {
			srv, rec := newSDKGoldenServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"error":{"message":"boom","type":"server_error"}}`)
			})
			client := NewCompatLLMWithPromptCaching("sk-retry", srv.URL, "gpt-4o-mini", 0, 16, "", []byte(params), false)
			_, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
			if err == nil {
				t.Fatal("Execute succeeded, want the 500 to surface")
			}
			if !llm.IsRetryableNetworkError(err) {
				t.Fatalf("IsRetryableNetworkError(%v) = false, want true", err)
			}
			if got := len(rec.requests()); got != 1 {
				t.Fatalf("server received %d HTTP requests, want exactly 1: the SDK must not retry beneath Forebrain's retry layer", got)
			}
		})
	}
}

// END SDK GOLDEN

// A compatibility endpoint may answer an assistant turn with content as a JSON
// array of typed parts. Old go-openai decoded that array into MultiContent and
// the message carried its text and image parts; the official SDK types content
// as a string and would hand the array back as its raw JSON text. The compat
// boundary keeps the old reading, and a content string that merely looks like
// an array stays text.
func TestCompatUnaryContentArrayBecomesMessageParts(t *testing.T) {
	t.Parallel()

	completion := func(content string) string {
		return `{"id":"chatcmpl-array","object":"chat.completion","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":` + content + `},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}`
	}
	cases := []struct {
		name    string
		content string
		want    []llm.ContentPart
	}{
		{
			name:    "text and image parts",
			content: `[{"type":"text","text":"Hello "},{"type":"image_url","image_url":{"url":"https://example.test/cat.png"}},{"type":"text","text":"world"}]`,
			want: []llm.ContentPart{
				llm.Text("Hello "),
				llm.ImageURL("https://example.test/cat.png"),
				llm.Text("world"),
			},
		},
		{
			name:    "unknown part type is skipped",
			content: `[{"type":"text","text":"caption"},{"type":"refusal","refusal":"no"}]`,
			want:    []llm.ContentPart{llm.Text("caption")},
		},
		{
			name:    "empty array carries no parts and no raw JSON text",
			content: `[]`,
			want:    nil,
		},
		{
			name:    "a string that looks like an array stays text",
			content: `"[{\"type\":\"text\",\"text\":\"not parts\"}]"`,
			want:    []llm.ContentPart{llm.Text(`[{"type":"text","text":"not parts"}]`)},
		},
		{
			name:    "plain string content is unchanged",
			content: `"plain answer"`,
			want:    []llm.ContentPart{llm.Text("plain answer")},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			body := completion(tc.content)
			srv, _ := newSDKGoldenServer(t, func(w http.ResponseWriter, _ *http.Request) {
				sdkGoldenWriteJSON(w, body)
			})
			client := NewCompatLLMWithPromptCaching("sk-test", srv.URL, "gpt-4o-mini", 0, 16, "", []byte(`{"stream":false}`), false)
			result, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
			if err != nil {
				t.Fatalf("Execute returned error: %v", err)
			}
			if !reflect.DeepEqual(result.Message.Parts, tc.want) {
				t.Fatalf("message parts = %#v, want %#v", result.Message.Parts, tc.want)
			}
		})
	}
}

// TestCompatStreamSkipsCommentOnlySSEFrame pins the QKey relay preamble: the
// stream opens with a comment line followed by a blank line before the first
// data frame. The SDK's SSE decoder dispatches on every blank line, so the
// blank separator after a comment-only frame reaches json.Unmarshal as empty
// data ("unexpected end of JSON input") unless the compat normalizer drops
// events that carry no data field.
func TestCompatStreamSkipsCommentOnlySSEFrame(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, ": qkey validating response\n\n")
		_, _ = io.WriteString(w, `data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"reasoning_content":"Nearly"},"finish_reason":null}]}`+"\n\n")
		_, _ = io.WriteString(w, `data: {"id":"2","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"here"},"finish_reason":null}]}`+"\n\n")
		_, _ = io.WriteString(w, `data: {"id":"3","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`+"\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(server.Close)

	client := NewCompatLLMWithPromptCaching("sk-test", server.URL+"/v1", "m", 0, 16, "", []byte(`{"stream":true}`), false)
	res, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if got := res.Message.TextContent(); got != "here" {
		t.Fatalf("message text = %q, want here", got)
	}
	if _, got, ok := llm.DecodeCompatReasoning(res.Message.Name); !ok || got != "Nearly" {
		t.Fatalf("reasoning carry = %q (ok=%v), want Nearly", got, ok)
	}
	if res.StopReason != "stop" {
		t.Fatalf("StopReason = %q, want stop", res.StopReason)
	}
}

func TestCompatStreamSkipsKeepaliveAndEmptyDataFrames(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, ": keepalive\r\n\r\n")
		_, _ = io.WriteString(w, `data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"hel"},"finish_reason":null}]}`+"\r\n\r\n")
		_, _ = io.WriteString(w, ": keepalive\r\n\r\n")
		_, _ = io.WriteString(w, "data: \r\n\r\n")
		_, _ = io.WriteString(w, `data: {"id":"2","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"lo"},"finish_reason":null}]}`+"\r\n\r\n")
		_, _ = io.WriteString(w, `data: {"id":"3","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\r\n\r\n")
		_, _ = io.WriteString(w, "data: [DONE]\r\n\r\n")
	}))
	t.Cleanup(server.Close)

	client := NewCompatLLMWithPromptCaching("sk-test", server.URL+"/v1", "m", 0, 16, "", []byte(`{"stream":true}`), false)
	res, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if got := res.Message.TextContent(); got != "hello" {
		t.Fatalf("message text = %q, want hello", got)
	}
	if res.StopReason != "stop" {
		t.Fatalf("StopReason = %q, want stop", res.StopReason)
	}
}

// A request carries the smaller of the client's configured max_tokens and the
// room its context leaves for output — including when operator params tried
// to set a larger max_tokens themselves.
func TestCompatRequestClipsMaxTokensToRequestBound(t *testing.T) {
	for _, tc := range []struct {
		name   string
		params []byte
	}{
		{"configured cap", []byte(`{"stream":false}`)},
		{"params overlay cannot escape", []byte(`{"stream":false,"max_tokens":999999}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode request: %v", err)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"x","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)
			}))
			defer server.Close()

			client := newOpenAICompatLLM("sk-test", server.URL, "gpt-test", 0, 384_000, "", tc.params)
			ctx := llm.WithRequestMaxTokens(context.Background(), 12_345)
			if _, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if got := body["max_tokens"]; got != float64(12_345) {
				t.Fatalf("wire max_tokens = %#v, want the 12345 request bound", got)
			}
		})
	}
}

// A continuation round must shrink its output budget by the tokens the earlier
// round added to the conversation, so the re-sent prompt plus max_tokens stays
// inside the context window.
func TestCompatContinuationShrinksOutputBudgetByGrowth(t *testing.T) {
	type wireReq struct {
		MaxTokens int `json:"max_tokens"`
	}
	var mu sync.Mutex
	var got []int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req wireReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		round := len(got) + 1
		got = append(got, req.MaxTokens)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if round == 1 {
			_, _ = fmt.Fprint(w, `data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"half "},"finish_reason":null}]}`+"\n\n")
			_, _ = fmt.Fprint(w, `data: {"id":"2","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":10,"completion_tokens":200,"total_tokens":210}}`+"\n\n")
		} else {
			_, _ = fmt.Fprint(w, `data: {"id":"3","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"done"},"finish_reason":null}]}`+"\n\n")
			_, _ = fmt.Fprint(w, `data: {"id":"4","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":50,"completion_tokens":5,"total_tokens":55}}`+"\n\n")
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	client := newOpenAICompatLLM("sk-test", server.URL, "m", 0, 384_000, "", nil)
	ctx := llm.WithRequestMaxTokens(context.Background(), 1000)
	if _, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("rounds = %d, want 2", len(got))
	}
	if got[0] != 1000 {
		t.Fatalf("round 1 max_tokens = %d, want the 1000 request bound", got[0])
	}
	wantSecond := 1000 - (&llm.OutputLimitRecovery{}).GrowthTokens(200)
	if wantSecond <= 0 {
		t.Fatalf("fixture: growth leaves no room (%d)", wantSecond)
	}
	if got[1] != wantSecond {
		t.Fatalf("round 2 max_tokens = %d, want %d (round 1 bound less the tokens round 1 added)", got[1], wantSecond)
	}
}
