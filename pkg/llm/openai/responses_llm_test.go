package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	openaigo "github.com/openai/openai-go"
	"github.com/openai/openai-go/option"
	"github.com/openai/openai-go/responses"
	"github.com/openai/openai-go/shared"
)

func codeModelID(version string) string {
	return "gpt-" + version + "-co" + "dex"
}

func TestOpenAIPromptCacheKeyUsesLogicalSessionAndBoundsLength(t *testing.T) {
	ctx := llm.WithAgentSessionID(context.Background(), "agent-session")
	if got := openAIPromptCacheKey(ctx); got != "agent-session" {
		t.Fatalf("fallback key=%q", got)
	}
	ctx = llm.WithPromptCacheKey(ctx, "root-session")
	if got := openAIPromptCacheKey(ctx); got != "root-session" {
		t.Fatalf("explicit key=%q", got)
	}
	ctx = llm.WithPromptCacheKey(ctx, strings.Repeat("long-session-", 20))
	first := openAIPromptCacheKey(ctx)
	second := openAIPromptCacheKey(ctx)
	if first != second || len(first) > 64 || !strings.HasPrefix(first, "forebrain:") {
		t.Fatalf("normalized long key=%q second=%q", first, second)
	}
}

func TestOpenAIUsageSeparatesCachedInput(t *testing.T) {
	usage := openAIUsage(100, 7, 60)
	if usage.InputTokens != 40 || usage.CacheReadInputTokens != 60 || usage.OutputTokens != 7 {
		t.Fatalf("usage=%+v", usage)
	}
}

func TestOpenAIResponsesCacheKeyStaysOffCompatibleEndpoints(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		// A streamed request answered with no SSE frame at all is a
		// zero-event stream — ErrStreamNoEvents since plan 123 — so the
		// mock answers with a minimal real one; the test's subject is the
		// request body, not the response.
		_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\",\"sequence_number\":1}\n\n")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_test\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}}\n\n")
	}))
	defer server.Close()

	client := NewResponsesLLMWithCache("sk-test", server.URL+"/v1", "compatible-test", 16, nil, false)
	ctx := llm.WithPromptCacheKey(context.Background(), "session-1")
	if _, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["prompt_cache_key"]; ok {
		t.Fatalf("compatible endpoint received prompt_cache_key: %#v", body)
	}
}

func TestOpenAIResponsesRemoteV2UsesTriggerAndReturnsOpaqueCheckpoint(t *testing.T) {
	var requestBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Errorf("path=%s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&requestBody); err != nil {
			t.Errorf("decode: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"resp_compact","object":"response","created_at":1,"status":"completed","model":"gpt-test","output":[{"type":"compaction","id":"cmp_1","encrypted_content":"encrypted-checkpoint"}],"parallel_tool_calls":true,"tool_choice":"auto","tools":[],"usage":{"input_tokens":25,"output_tokens":0,"input_tokens_details":{"cached_tokens":5}}}`)
	}))
	defer server.Close()
	client := newOpenAIResponsesLLM("sk-test", server.URL+"/v1", "gpt-test", 64, nil)
	compactor, ok := client.(llm.ContextCompactor)
	if !ok {
		t.Fatalf("client %T does not implement ContextCompactor", client)
	}
	result, err := compactor.Compact(context.Background(), []llm.Message{
		llm.UserMessage(llm.Text("keep me")), llm.AssistantMessage([]llm.ContentPart{llm.Text("discard me")}),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	input, _ := requestBody["input"].([]any)
	if len(input) == 0 {
		t.Fatalf("request=%#v", requestBody)
	}
	last, _ := input[len(input)-1].(map[string]any)
	if last["type"] != "compaction_trigger" {
		t.Fatalf("last input=%#v", last)
	}
	if len(result.Messages) != 2 || result.Messages[0].TextContent() != "keep me" || result.Messages[1].Compaction == nil || result.Messages[1].Compaction.EncryptedContent != "encrypted-checkpoint" {
		t.Fatalf("replacement=%+v", result.Messages)
	}
}

func TestOpenAIResponsesRemoteV2AcceptsCompactionResponseWireShape(t *testing.T) {
	var requestBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Errorf("path=%s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&requestBody); err != nil {
			t.Errorf("decode: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"resp_compact","object":"response.compaction","created_at":1,"model":"gpt-test","output":[{"type":"message","role":"user","content":[{"type":"input_text","text":"provider retained"}]},{"type":"compaction_summary","id":"cmp_sum_1","encrypted_content":"encrypted-summary"}],"usage":{"input_tokens":367969,"output_tokens":3491,"input_tokens_details":{"cached_tokens":969}}}`)
	}))
	defer server.Close()

	client := newOpenAIResponsesLLM("sk-test", server.URL+"/v1", "gpt-test", 64, nil)
	compactor := client.(llm.ContextCompactor)
	result, err := compactor.Compact(context.Background(), []llm.Message{
		llm.UserMessage(llm.Text("old oversized history")),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	input, _ := requestBody["input"].([]any)
	if len(input) == 0 {
		t.Fatalf("request=%#v", requestBody)
	}
	last, _ := input[len(input)-1].(map[string]any)
	if last["type"] != "compaction_trigger" {
		t.Fatalf("last input=%#v", last)
	}
	if len(result.Messages) != 2 || result.Messages[0].TextContent() != "provider retained" || result.Messages[1].Compaction == nil {
		t.Fatalf("replacement=%+v", result.Messages)
	}
	checkpoint := result.Messages[1].Compaction
	if checkpoint.Type != "compaction_summary" || checkpoint.ID != "cmp_sum_1" || checkpoint.EncryptedContent != "encrypted-summary" {
		t.Fatalf("checkpoint=%+v", checkpoint)
	}
	if result.Usage == nil || result.Usage.InputTokens != 367000 || result.Usage.CacheReadInputTokens != 969 || result.Usage.OutputTokens != 3491 {
		t.Fatalf("usage=%+v", result.Usage)
	}
}

func TestOpenAIResponsesReplaysOpaqueCompactionItem(t *testing.T) {
	client := &openAIResponsesLLM{model: "gpt-test", maxTokens: 64}
	params, err := client.newResponseParams(context.Background(), []llm.Message{{Compaction: &llm.CompactionState{ID: "cmp_1", EncryptedContent: "opaque"}}}, nil, false)
	if err != nil {
		t.Fatalf("newResponseParams: %v", err)
	}
	body, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"type":"compaction"`) || !strings.Contains(string(body), `"encrypted_content":"opaque"`) {
		t.Fatalf("body=%s", body)
	}
}

func TestOpenAIResponsesReplaysOpaqueCompactionSummaryItem(t *testing.T) {
	client := &openAIResponsesLLM{model: "gpt-test", maxTokens: 64}
	params, err := client.newResponseParams(context.Background(), []llm.Message{{Compaction: &llm.CompactionState{Type: "compaction_summary", ID: "cmp_1", EncryptedContent: "opaque"}}}, nil, false)
	if err != nil {
		t.Fatalf("newResponseParams: %v", err)
	}
	body, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"type":"compaction_summary"`) || !strings.Contains(string(body), `"encrypted_content":"opaque"`) {
		t.Fatalf("body=%s", body)
	}
}

func TestRemoteV2RetentionPreservesImagesAndEligibleAgentMessages(t *testing.T) {
	user := llm.UserMessage(llm.Text("look"), llm.ImageURL("https://example.test/image.png"))
	agent := llm.Message{AgentMessage: &llm.AgentMessageState{
		ID: "amsg_1", Author: "worker", Recipient: "root",
		Content: []llm.AgentMessageContent{{Type: "input_text", Text: "Message Type: MESSAGE\nresult"}},
	}}
	finalAgent := llm.Message{AgentMessage: &llm.AgentMessageState{
		ID: "amsg_2", Author: "worker", Recipient: "root",
		Content: []llm.AgentMessageContent{{Type: "input_text", Text: "Message Type: FINAL_ANSWER\ndone"}},
	}}
	retained := retainedRemoteMessages([]llm.Message{user, agent, finalAgent}, 64_000)
	if len(retained) != 2 || len(retained[0].Parts) != 2 || retained[1].AgentMessage == nil || retained[1].AgentMessage.ID != "amsg_1" {
		t.Fatalf("retained=%+v", retained)
	}
}

func TestCompactionParsesAgentMessage(t *testing.T) {
	items := []json.RawMessage{json.RawMessage(`{"type":"agent_message","id":"amsg_1","author":"worker","recipient":"root","content":[{"type":"input_text","text":"result"},{"type":"encrypted_content","encrypted_content":"opaque"}]}`)}
	got := compactWireOutputToReplacement(items)
	if len(got) != 1 || got[0].AgentMessage == nil || len(got[0].AgentMessage.Content) != 2 || got[0].AgentMessage.Content[1].EncryptedContent != "opaque" {
		t.Fatalf("replacement=%+v", got)
	}
}

func TestCompactionParsesCompactionSummary(t *testing.T) {
	items := []json.RawMessage{json.RawMessage(`{"type":"compaction_summary","id":"cmp_sum_1","encrypted_content":"opaque"}`)}
	got := compactWireOutputToReplacement(items)
	if len(got) != 1 || got[0].Compaction == nil || got[0].Compaction.Type != "compaction_summary" || got[0].Compaction.EncryptedContent != "opaque" {
		t.Fatalf("replacement=%+v", got)
	}
}

func TestOpenAIResponsesStreamingPreservesToolCallOrder(t *testing.T) {
	body := strings.Join([]string{
		`data: {"type":"response.output_item.added","item":{"id":"fc_b","type":"function_call","arguments":"{}","call_id":"call_b","name":"second"},"output_index":0}`,
		"",
		`data: {"type":"response.output_item.added","item":{"id":"fc_a","type":"function_call","arguments":"{}","call_id":"call_a","name":"first"},"output_index":1}`,
		"",
		`data: {"type":"response.completed","response":{"id":"resp_test","status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":5}}}`,
		"",
	}, "\n")
	client := newTestOpenAIResponsesLLM(t, func(*http.Request) (*http.Response, error) {
		return sseResponse(body), nil
	})
	result, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("test"))}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Message.ToolCalls) != 2 {
		t.Fatalf("tool calls=%#v", result.Message.ToolCalls)
	}
	if result.Message.ToolCalls[0].ID != "call_b" || result.Message.ToolCalls[1].ID != "call_a" {
		t.Fatalf("tool call order=%#v", result.Message.ToolCalls)
	}
}

func TestOpenAIResponsesOverlayCannotOverridePromptCacheKey(t *testing.T) {
	got := normalizeOpenAIResponsesParamsOverlay(map[string]any{
		"prompt_cache_key": "static",
		"temperature":      0.2,
	})
	if _, exists := got["prompt_cache_key"]; exists {
		t.Fatal("prompt_cache_key override was not removed")
	}
	if got["temperature"] != 0.2 {
		t.Fatalf("unrelated overlay removed: %#v", got)
	}
}

func TestExtractTextFromOutputItem_OutputText(t *testing.T) {
	// Test case: content type is "output_text" (the actual type returned by the API)
	item := responses.ResponseOutputItemUnion{
		Type: "message",
		Content: []responses.ResponseOutputMessageContentUnion{
			{
				Type: "output_text",
				Text: "Hello, I'm here to help with your code—calm, practical, and ready to dig in.",
			},
		},
	}

	result := extractTextFromOutputItem(item)
	expected := "Hello, I'm here to help with your code—calm, practical, and ready to dig in."

	if result != expected {
		t.Errorf("extractTextFromOutputItem() with output_text type failed\ngot:  %q\nwant: %q", result, expected)
	}
}

func TestExtractTextFromOutputItem_Text(t *testing.T) {
	// Test case: content type is "text" (standard type)
	item := responses.ResponseOutputItemUnion{
		Type: "message",
		Content: []responses.ResponseOutputMessageContentUnion{
			{
				Type: "text",
				Text: "Welcome — a calm, practical coding assistant.",
			},
		},
	}

	result := extractTextFromOutputItem(item)
	expected := "Welcome — a calm, practical coding assistant."

	if result != expected {
		t.Errorf("extractTextFromOutputItem() with text type failed\ngot:  %q\nwant: %q", result, expected)
	}
}

func TestExtractTextFromOutputItem_EmptyContent(t *testing.T) {
	// Test case: empty content
	item := responses.ResponseOutputItemUnion{
		Type:    "message",
		Content: []responses.ResponseOutputMessageContentUnion{},
	}

	result := extractTextFromOutputItem(item)
	if result != "" {
		t.Errorf("extractTextFromOutputItem() with empty content should return empty string, got: %q", result)
	}
}

func TestExtractTextFromOutputItem_WrongType(t *testing.T) {
	// Test case: wrong content type (refusal)
	item := responses.ResponseOutputItemUnion{
		Type: "message",
		Content: []responses.ResponseOutputMessageContentUnion{
			{
				Type: "refusal",
				Text: "This should not be extracted",
			},
		},
	}

	result := extractTextFromOutputItem(item)
	if result != "" {
		t.Errorf("extractTextFromOutputItem() with wrong type should return empty string, got: %q", result)
	}
}

func TestExtractTextFromOutputItem_MultipleContent(t *testing.T) {
	// Test case: multiple content items: every text segment is kept, refusal is not text
	item := responses.ResponseOutputItemUnion{
		Type: "message",
		Content: []responses.ResponseOutputMessageContentUnion{
			{
				Type: "refusal",
				Text: "Should skip this",
			},
			{
				Type: "output_text",
				Text: "This should be extracted",
			},
			{
				Type: "text",
				Text: "This should be skipped",
			},
		},
	}

	result := extractTextFromOutputItem(item)
	expected := "This should be extractedThis should be skipped"

	if result != expected {
		t.Errorf("extractTextFromOutputItem() with multiple content failed\ngot:  %q\nwant: %q", result, expected)
	}
}

func TestOpenAIResponsesStreamingSkipsCodexMetadataFrames(t *testing.T) {
	body := strings.Join([]string{
		"event: codex.rate_limits",
		`data: {"type":"codex.rate_limits","rate_limits":{"allowed":true}}`,
		"",
		"event: codex.response.metadata",
		`data: {"type":"codex.response.metadata","headers":{"x-codex-safety-buffering-enabled":"true"}}`,
		"",
		`data: {"type":"response.output_item.added","item":{"id":"fc_test","type":"function_call","status":"in_progress","arguments":"","call_id":"call_test","name":"test_tool"},"output_index":0,"sequence_number":1}`,
		"",
		`data: {"type":"response.function_call_arguments.done","arguments":"{\"enabled\":true}","item_id":"fc_test","output_index":0,"sequence_number":2}`,
		"",
		`data: {"type":"response.completed","response":{"id":"resp_test","status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":5}}}`,
		"",
	}, "\n")
	testLLM := newTestOpenAIResponsesLLM(t, func(req *http.Request) (*http.Response, error) {
		return sseResponse(body), nil
	})

	result, err := testLLM.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("test"))}, nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if result == nil || result.Message == nil || len(result.Message.ToolCalls) != 1 {
		t.Fatalf("tool calls = %#v, want one completed function call", result)
	}
	call := result.Message.ToolCalls[0]
	if call.ID != "call_test" || call.Function.Name != "test_tool" || call.Function.Arguments != `{"enabled":true}` {
		t.Fatalf("tool call = %+v, want test_tool with completed arguments", call)
	}
}

func TestOpenAIResponsesStreamingLargeRequestSkipsPingFrames(t *testing.T) {
	body := strings.Join([]string{
		`data: {"type":"response.output_text.delta","delta":"Hello","sequence_number":1}`,
		"",
		": PING",
		"",
		`data: {"type":"response.output_text.delta","delta":" world","sequence_number":2}`,
		"",
		`data: {"type":"response.completed","response":{"id":"resp_test","status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":5}}}`,
		"",
	}, "\n")
	testLLM := newTestOpenAIResponsesLLM(t, func(req *http.Request) (*http.Response, error) {
		if req.ContentLength <= 1<<20 {
			t.Fatalf("request ContentLength = %d, want more than 1 MiB", req.ContentLength)
		}
		resp := sseResponse(body)
		resp.ContentLength = int64(len(body))
		resp.Header.Set("Content-Length", fmt.Sprint(len(body)))
		return resp, nil
	})

	// Keep the stream flag past the old 1 MiB request-body inspection limit. The
	// transport must identify this as streaming from context, not by decoding a
	// truncated copy of the request JSON.
	input := strings.Repeat("x", (1<<20)+1024)
	result, err := testLLM.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text(input))}, nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if got := result.Message.TextContent(); got != "Hello world" {
		t.Fatalf("text = %q, want Hello world", got)
	}
	if result.Usage == nil || result.Usage.InputTokens != 10 || result.Usage.OutputTokens != 5 {
		t.Fatalf("usage = %+v, want input=10 output=5", result.Usage)
	}
}

func TestOpenAIResponsesStreamingIgnoresMalformedAndMissingDataFrames(t *testing.T) {
	body := strings.Join([]string{
		`data: {"type":"response.output_text.delta","delta":"Hello","sequence_number":1}`,
		"",
		"event: proxy.unknown",
		"data: {",
		"",
		"event: proxy.missing_data",
		"",
		`data: {"type":"response.output_text.delta","delta":" world","sequence_number":2}`,
		"",
		`data: {"type":"response.completed","response":{"id":"resp_test","status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":5}}}`,
		"",
	}, "\n")
	testLLM := newTestOpenAIResponsesLLM(t, func(req *http.Request) (*http.Response, error) {
		return sseResponse(body), nil
	})

	result, err := testLLM.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("test"))}, nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if got := result.Message.TextContent(); got != "Hello world" {
		t.Fatalf("text = %q, want Hello world", got)
	}
}

func TestOpenAIResponsesStreamingCompletedOnlySkipsEmptySSEFrames(t *testing.T) {
	body := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"\"}\n\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"Hello\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_test\",\"output\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}}\n\n"
	testLLM := newTestOpenAIResponsesLLM(t, func(req *http.Request) (*http.Response, error) {
		return sseResponse(body), nil
	})

	messages := []llm.Message{{Role: llm.RoleUser, Parts: []llm.ContentPart{llm.Text("test")}}}
	result, err := testLLM.Execute(context.Background(), messages, nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	if result.Message.TextContent() != "Hello" {
		t.Errorf("Expected 'Hello', got %q", result.Message.TextContent())
	}
}

func TestOpenAIResponsesStreamingCleanCloseZeroEventsIsNoEvents(t *testing.T) {
	body := strings.Join([]string{
		// Only telemetry frames, then a clean close: no output item, no
		// response.completed. The stream produced nothing at all and is
		// re-sent without streaming.
		"event: codex.rate_limits",
		`data: {"type":"codex.rate_limits","rate_limits":{"allowed":true}}`,
		"",
		"",
	}, "\n")
	testLLM := newTestOpenAIResponsesLLM(t, func(req *http.Request) (*http.Response, error) {
		return sseResponse(body), nil
	})

	_, err := testLLM.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("test"))}, nil)
	if !errors.Is(err, llm.ErrStreamNoEvents) {
		t.Fatalf("Execute error = %v, want ErrStreamNoEvents", err)
	}
}

func TestOpenAIResponsesStreamingEmitsDeltas(t *testing.T) {
	body := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"Hello\"}\n\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\" world\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_test\",\"output\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}}\n\n"
	testLLM := newTestOpenAIResponsesLLM(t, func(req *http.Request) (*http.Response, error) {
		return sseResponse(body), nil
	})

	messages := []llm.Message{{Role: llm.RoleUser, Parts: []llm.ContentPart{llm.Text("test")}}}
	result, err := testLLM.Execute(context.Background(), messages, nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	if result.Message.TextContent() != "Hello world" {
		t.Errorf("Expected 'Hello world', got %q", result.Message.TextContent())
	}
	if result.Usage == nil {
		t.Fatal("expected non-nil usage")
	}
	if result.Usage.InputTokens != 10 || result.Usage.OutputTokens != 5 {
		t.Fatalf("usage mismatch: got input=%d output=%d", result.Usage.InputTokens, result.Usage.OutputTokens)
	}
}

func TestOpenAIResponsesStreamsThroughTelemetryBeforeServerCompletes(t *testing.T) {
	t.Setenv("FOREBRAIN_LLM_HTTP_DEBUG", "0")

	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseServer := func() { releaseOnce.Do(func() { close(release) }) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			http.Error(w, "unexpected path", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `data: {"type":"response.output_text.delta","delta":"first","sequence_number":1}`+"\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-release
		_, _ = io.WriteString(w, `data: {"type":"response.completed","response":{"id":"resp_test","object":"response","status":"completed","model":"gpt-test","output":[],"usage":{"input_tokens":10,"output_tokens":5}}}`+"\n\n")
	}))
	t.Cleanup(func() {
		releaseServer()
		server.Close()
	})

	client := newOpenAIResponsesLLM("sk-test", server.URL+"/v1", "gpt-test", 16, nil)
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
		t.Fatal("Responses API delta did not arrive while server was still streaming")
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
		t.Fatal("timed out waiting for Responses API stream")
	}
}

func TestOpenAIResponsesStreamingReturnsResponseFailedError(t *testing.T) {
	body := strings.Join([]string{
		"event: response.failed",
		`data: {"type":"response.failed","response":{"id":"resp_test","object":"response","model":"gpt-test","status":"failed","output":[],"error":{"code":"rate_limit_exceeded","message":"Concurrency limit exceeded for user, please retry later"}}}`,
		"",
		"",
	}, "\n")
	testLLM := newTestOpenAIResponsesLLM(t, func(req *http.Request) (*http.Response, error) {
		return sseResponse(body), nil
	})

	responseStarts := 0
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnResponseStarted: func() { responseStarts++ },
	})
	messages := []llm.Message{{Role: llm.RoleUser, Parts: []llm.ContentPart{llm.Text("test")}}}
	result, err := testLLM.Execute(ctx, messages, nil)
	if err == nil {
		t.Fatalf("Execute returned result %+v, want response.failed error", result)
	}
	for _, want := range []string{"rate_limit_exceeded", "Concurrency limit exceeded for user, please retry later"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("Execute error = %q, want %q", err, want)
		}
	}
	if responseStarts != 0 {
		t.Fatalf("response-start callbacks=%d, want 0 for a failed request", responseStarts)
	}
}

// A response.failed frame that carries usage must leave that usage readable
// off the returned error: the failed attempt's tokens still belong on the
// bill, and the retry loop adds them to the request's total.
func TestOpenAIResponsesFailedAttemptCarriesItsUsage(t *testing.T) {
	body := strings.Join([]string{
		"event: response.failed",
		`data: {"type":"response.failed","response":{"id":"resp_test","object":"response","model":"gpt-test","status":"failed","output":[],"error":{"code":"server_error","message":"boom"},"usage":{"input_tokens":95,"input_tokens_details":{"cached_tokens":20},"output_tokens":3,"total_tokens":98}}}`,
		"",
		"",
	}, "\n")
	testLLM := newTestOpenAIResponsesLLM(t, func(req *http.Request) (*http.Response, error) {
		return sseResponse(body), nil
	})

	_, err := testLLM.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err == nil {
		t.Fatal("a failed response must fail")
	}
	usage := llm.UsageFromError(err)
	if usage == nil {
		t.Fatalf("error = %v, want the attempt's usage readable off it", err)
	}
	// Cached input is a disjoint bucket in llm.Usage (openAIUsage subtracts
	// it from input), so input is 75 and cache-read is 20.
	if usage.InputTokens != 75 || usage.CacheReadInputTokens != 20 || usage.OutputTokens != 3 {
		t.Fatalf("usage = %+v, want the usage the failed response carried", usage)
	}
}

func TestResponsesStreamErrorClassifiesForNetworkBudget(t *testing.T) {
	t.Parallel()

	server := newOpenAIResponsesStreamError("error", "server_error", "upstream unavailable")
	var apiErr *llm.APIError
	if !errors.As(server, &apiErr) || apiErr == nil {
		t.Fatalf("stream server error = %T, want *llm.APIError", server)
	}
	if apiErr.StatusCode != 0 || apiErr.Code != "server_error" {
		t.Fatalf("APIError = %+v, want StatusCode 0 and Code server_error", apiErr)
	}
	if cause := llm.ClassifyStreamFailure(server, llm.StreamProgressSnapshot{Kind: llm.ProgressOutput}); cause != llm.CauseServerError {
		t.Fatalf("server_error ClassifyStreamFailure = %q, want CauseServerError", cause)
	}

	rateLimit := newOpenAIResponsesStreamError("error", "rate_limit_exceeded", "slow down")
	if cause := llm.ClassifyStreamFailure(rateLimit, llm.StreamProgressSnapshot{Kind: llm.ProgressOutput}); cause == llm.CauseServerError {
		t.Fatalf("rate_limit_exceeded classified as CauseServerError: %v", rateLimit)
	}
}

func TestOpenAIResponsesStreamingReturnsErrorEvent(t *testing.T) {
	body := strings.Join([]string{
		"event: error",
		`data: {"type":"error","code":"server_error","message":"upstream unavailable","param":null,"sequence_number":1}`,
		"",
		"",
	}, "\n")
	testLLM := newTestOpenAIResponsesLLM(t, func(req *http.Request) (*http.Response, error) {
		return sseResponse(body), nil
	})

	messages := []llm.Message{{Role: llm.RoleUser, Parts: []llm.ContentPart{llm.Text("test")}}}
	result, err := testLLM.Execute(context.Background(), messages, nil)
	if err == nil {
		t.Fatalf("Execute returned result %+v, want error event", result)
	}
	for _, want := range []string{"server_error", "upstream unavailable"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("Execute error = %q, want %q", err, want)
		}
	}
}

func TestOpenAIResponsesStreamingReturnsNestedProviderErrorEvent(t *testing.T) {
	body := strings.Join([]string{
		"event: error",
		`data: {"type":"error","error":{"type":"invalid_request_error","code":"context_length_exceeded","message":"Your input exceeds the context window of this model. Please adjust your input and try again.","param":"input"},"sequence_number":2}`,
		"",
		"",
	}, "\n")
	testLLM := newTestOpenAIResponsesLLM(t, func(req *http.Request) (*http.Response, error) {
		return sseResponse(body), nil
	})

	messages := []llm.Message{{Role: llm.RoleUser, Parts: []llm.ContentPart{llm.Text("test")}}}
	result, err := testLLM.Execute(context.Background(), messages, nil)
	if err == nil {
		t.Fatalf("Execute returned result %+v, want nested provider error", result)
	}
	for _, want := range []string{
		"context_length_exceeded",
		"Your input exceeds the context window of this model. Please adjust your input and try again.",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("Execute error = %q, want %q", err, want)
		}
	}
}

func TestOpenAIResponsesStreamingPreservesRawProviderErrorEventAtEOF(t *testing.T) {
	body := `data: {"error":{"code":"upstream_stream_read_error","message":"Upstream response stream was interrupted","type":"upstream_error"}}`
	testLLM := newTestOpenAIResponsesLLM(t, func(req *http.Request) (*http.Response, error) {
		return sseResponse(body), nil
	})

	messages := []llm.Message{{Role: llm.RoleUser, Parts: []llm.ContentPart{llm.Text("test")}}}
	result, err := testLLM.Execute(context.Background(), messages, nil)
	if err == nil {
		t.Fatalf("Execute returned result %+v, want provider error", result)
	}
	msg := err.Error()
	for _, want := range []string{
		`"code":"upstream_stream_read_error"`,
		`"message":"Upstream response stream was interrupted"`,
		`"type":"upstream_error"`,
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("Execute error = %q, want %q", msg, want)
		}
	}
	if strings.Contains(msg, "unexpected end of JSON input") {
		t.Fatalf("Execute error = %q, want raw provider error without JSON decoder noise", msg)
	}
}

func TestOpenAIResponsesStreamingWaitsForFunctionCallArgumentsDone(t *testing.T) {
	body := strings.Join([]string{
		`data: {"type":"response.output_item.added","item":{"id":"fc_test","type":"function_call","status":"in_progress","arguments":"","call_id":"call_test","name":"test_tool"},"output_index":1,"sequence_number":4}`,
		"",
		`data: {"type":"response.function_call_arguments.delta","delta":"{\"","item_id":"fc_test","output_index":1,"sequence_number":5}`,
		"",
		`data: {"type":"response.function_call_arguments.delta","delta":"enabled\":true}","item_id":"fc_test","output_index":1,"sequence_number":6}`,
		"",
		`data: {"type":"response.function_call_arguments.done","arguments":"{\"enabled\":true}","item_id":"fc_test","output_index":1,"sequence_number":7}`,
		"",
		`data: {"type":"response.completed","response":{"id":"resp_test","output":[],"usage":{"input_tokens":10,"output_tokens":5}}}`,
		"",
	}, "\n")
	testLLM := newTestOpenAIResponsesLLM(t, func(req *http.Request) (*http.Response, error) {
		return sseResponse(body), nil
	})

	messages := []llm.Message{{Role: llm.RoleUser, Parts: []llm.ContentPart{llm.Text("test")}}}
	result, err := testLLM.Execute(context.Background(), messages, nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if result == nil || result.Message == nil {
		t.Fatalf("missing result message")
	}
	if got := len(result.Message.ToolCalls); got != 1 {
		t.Fatalf("tool calls = %d, want 1", got)
	}
	call := result.Message.ToolCalls[0]
	if call.ID != "call_test" || call.Function.Name != "test_tool" {
		t.Fatalf("tool call = %+v, want test_tool call_test", call)
	}
	if call.Function.Arguments != `{"enabled":true}` {
		t.Fatalf("tool arguments = %q, want final arguments", call.Function.Arguments)
	}
}

func TestOpenAIResponsesSyncAcceptsJSONBodyWithEventStreamContentType(t *testing.T) {
	testLLM := newTestOpenAIResponsesLLMWithStream(t, false, func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode:    200,
			ContentLength: int64(len(syncResponsesBody("test response"))),
			Header:        http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:          io.NopCloser(strings.NewReader(syncResponsesBody("test response"))),
		}, nil
	})

	messages := []llm.Message{{Role: llm.RoleUser, Parts: []llm.ContentPart{llm.Text("test")}}}
	result, err := testLLM.Execute(context.Background(), messages, nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	if result.Message.TextContent() != "test response" {
		t.Errorf("Expected 'test response', got %q", result.Message.TextContent())
	}
}

func TestOpenAIResponsesLLMPassesTools(t *testing.T) {
	var capturedBody map[string]any

	testLLM := newTestOpenAIResponsesLLMWithStream(t, false, func(req *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(body, &capturedBody)

		respBody := `{"id":"resp_123","object":"response","created":1234567890,"model":"gpt-4o-mini","output":[{"type":"message","content":[{"type":"output_text","text":"Tool call result"}]}],"usage":{"input_tokens":10,"output_tokens":5}}`
		return &http.Response{
			StatusCode: 200,
			Body:       io.NopCloser(strings.NewReader(respBody)),
			Header:     http.Header{"Content-Type": []string{"application/json"}},
		}, nil
	})

	type TestToolInput struct {
		Query string `json:"query"`
	}

	tool, err := llm.NewTool("test_tool", "A test tool", func(ctx context.Context, args TestToolInput) (string, error) {
		return "result", nil
	})
	if err != nil {
		t.Fatalf("Failed to create tool: %v", err)
	}

	messages := []llm.Message{{Role: llm.RoleUser, Parts: []llm.ContentPart{llm.Text("test")}}}
	_, err = testLLM.Execute(context.Background(), messages, []*llm.Tool{tool})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	tools, ok := capturedBody["tools"].([]any)
	if !ok || len(tools) == 0 {
		t.Fatalf("Tools not passed to API. Body: %+v", capturedBody)
	}

	toolMap := tools[0].(map[string]any)
	if toolMap["name"] != "test_tool" {
		t.Errorf("Tool name mismatch: got %v, want test_tool", toolMap["name"])
	}
	if toolMap["description"] != "A test tool" {
		t.Errorf("Tool description mismatch: got %v, want 'A test tool'", toolMap["description"])
	}
}

func TestNativeWebSearchUsesPublicResponsesWireShape(t *testing.T) {
	var capturedBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request: %v", err)
			return
		}
		if err := json.Unmarshal(body, &capturedBody); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, syncResponsesBody("ok"))
	}))
	defer server.Close()
	testLLM := NewResponsesLLMWithWebSearch(
		"sk-test", server.URL+"/v1", "gpt-test", 16,
		[]byte(`{"web_search":{"mode":"live","search_context_size":"high","allowed_domains":["openaigo.com"],"user_location":{"country":"US","city":"San Francisco"}},"stream":false}`),
		"", nil,
	)
	responsesLLM := testLLM.(*openAIResponsesLLM)
	if _, err := responsesLLM.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("latest OpenAI news"))}, nil); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	tools, ok := capturedBody["tools"].([]any)
	if !ok || len(tools) != 1 {
		t.Fatalf("tools = %#v, want one provider web search tool", capturedBody["tools"])
	}
	tool, _ := tools[0].(map[string]any)
	if tool["type"] != "web_search" {
		t.Fatalf("web search tool = %#v, want stable Responses wire shape", tool)
	}
	if _, ok := tool["external_web_access"]; ok {
		t.Fatalf("public Responses tool unexpectedly has access controls: %#v", tool)
	}
	if tool["search_context_size"] != "high" {
		t.Fatalf("search_context_size = %#v, want high", tool["search_context_size"])
	}
	filters, _ := tool["filters"].(map[string]any)
	if got := filters["allowed_domains"]; fmt.Sprint(got) != "[openaigo.com]" {
		t.Fatalf("filters = %#v, want allowed_domains", filters)
	}
	location, _ := tool["user_location"].(map[string]any)
	if location["type"] != "approximate" || location["country"] != "US" {
		t.Fatalf("user_location = %#v", location)
	}
}

func TestNativeWebSearchModeAccessControls(t *testing.T) {
	for _, tc := range []struct {
		mode     string
		external any
		indexed  any
	}{
		{mode: "cached", external: false},
		{mode: "indexed", external: true, indexed: true},
		{mode: "live", external: true},
	} {
		payload := map[string]any{"tools": []any{map[string]any{"type": "web_search_preview"}}}
		body, _ := json.Marshal(payload)
		rt := &nativeWebSearchRequestRewriter{next: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			got, _ := io.ReadAll(req.Body)
			var wire map[string]any
			if err := json.Unmarshal(got, &wire); err != nil {
				return nil, err
			}
			tool := wire["tools"].([]any)[0].(map[string]any)
			if tool["type"] != "web_search" || tool["external_web_access"] != tc.external {
				t.Fatalf("mode %s tool = %#v", tc.mode, tool)
			}
			if tc.indexed == nil {
				if _, ok := tool["indexed_web_access"]; ok {
					t.Fatalf("mode %s unexpectedly sets indexed_web_access", tc.mode)
				}
			} else if tool["indexed_web_access"] != tc.indexed {
				t.Fatalf("mode %s indexed_web_access = %#v", tc.mode, tool["indexed_web_access"])
			}
			return nil, nil
		}), config: nativeWebSearchConfig{mode: tc.mode, codexAccessControls: true}}
		req, _ := http.NewRequest(http.MethodPost, "http://example.invalid/v1/responses", bytes.NewReader(body))
		if _, err := rt.RoundTrip(req); err != nil {
			t.Fatalf("mode %s: %v", tc.mode, err)
		}
	}
}

func TestNativeWebSearchReplacesLocalWebSearchFunction(t *testing.T) {
	var capturedBody map[string]any
	testLLM := newTestOpenAIResponsesLLMWithStream(t, false, func(req *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(body, &capturedBody)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(syncResponsesBody("ok"))),
		}, nil
	})
	responsesLLM := testLLM.(*openAIResponsesLLM)
	responsesLLM.webSearch = nativeWebSearchConfig{mode: "live"}

	webSearch, err := llm.NewTool("web_search", "local search", func(context.Context, struct{}) (string, error) {
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	other, err := llm.NewTool("other_tool", "other", func(context.Context, struct{}) (string, error) {
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := responsesLLM.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("test"))}, []*llm.Tool{nil, webSearch, other}); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	tools, _ := capturedBody["tools"].([]any)
	if len(tools) != 2 {
		t.Fatalf("tools = %#v, want provider search and other_tool", tools)
	}
	if builtin, _ := tools[0].(map[string]any); builtin["type"] != "web_search_preview" {
		t.Fatalf("provider tool = %#v", builtin)
	}
	if function, _ := tools[1].(map[string]any); function["name"] != "other_tool" {
		t.Fatalf("function tool = %#v", function)
	}
}

func TestParseNativeWebSearchConfigBooleanOverride(t *testing.T) {
	if got := parseNativeWebSearchConfig([]byte(`{"web_search":false}`), "live"); got.enabled() {
		t.Fatalf("web_search=false did not disable default mode: %+v", got)
	}
	if got := parseNativeWebSearchConfig([]byte(`{"web_search":true}`), ""); !got.enabled() || got.mode != "live" {
		t.Fatalf("web_search=true did not enable live mode: %+v", got)
	}
}

func TestWebSearchActionDetailSupportsFindAction(t *testing.T) {
	got := webSearchActionDetail(`{"action":{"type":"find","url":"https://example.com","pattern":"needle"}}`)
	if got != "'needle' in https://example.com" {
		t.Fatalf("detail = %q", got)
	}
}

func TestOpenAIResponsesLLMEncodesMCPDelegatingToolWithoutArgumentsWrapper(t *testing.T) {
	var capturedBody map[string]any

	testLLM := newTestOpenAIResponsesLLMWithStream(t, false, func(req *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(body, &capturedBody)

		respBody := `{"id":"resp_123","object":"response","created":1234567890,"model":"gpt-4o-mini","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":10,"output_tokens":5}}`
		return &http.Response{
			StatusCode: 200,
			Body:       io.NopCloser(strings.NewReader(respBody)),
			Header:     http.Header{"Content-Type": []string{"application/json"}},
		}, nil
	})

	// Built here rather than via pkg/run's newMCPDelegatingTool: this package
	// is Layer 0 and cannot import run. What the test actually needs is a tool
	// flagged as carrying external context, which is one call.
	tool, err := newExternalContextTool("mcp__codegraph__codegraph_explore", "Codegraph explore", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"projectPath": map[string]any{"type": "string"},
			"query":       map[string]any{"type": "string"},
		},
		"required": []any{"query"},
	}, func(context.Context, json.RawMessage) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("newMCPDelegatingTool: %v", err)
	}

	messages := []llm.Message{{Role: llm.RoleUser, Parts: []llm.ContentPart{llm.Text("test")}}}
	if _, err := testLLM.Execute(context.Background(), messages, []*llm.Tool{tool}); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	tools, ok := capturedBody["tools"].([]any)
	if !ok || len(tools) != 1 {
		t.Fatalf("tools payload = %#v, want single tool", capturedBody["tools"])
	}
	toolMap, _ := tools[0].(map[string]any)
	parameters, _ := toolMap["parameters"].(map[string]any)
	props, _ := parameters["properties"].(map[string]any)
	if _, ok := props["arguments"]; ok {
		t.Fatalf("parameters unexpectedly wrapped in arguments property: %#v", parameters)
	}
	if _, ok := props["projectPath"]; !ok {
		t.Fatalf("parameters missing projectPath: %#v", parameters)
	}
	if _, ok := props["query"]; !ok {
		t.Fatalf("parameters missing query: %#v", parameters)
	}
}

func TestOpenAIResponsesLLMEncodesToolHistoryAsFunctionCallItems(t *testing.T) {
	var capturedBody map[string]any

	testLLM := newTestOpenAIResponsesLLMWithStream(t, false, func(req *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(body, &capturedBody)

		respBody := `{"id":"resp_123","object":"response","created":1234567890,"model":"gpt-4o-mini","output":[{"type":"message","content":[{"type":"output_text","text":"done"}]}],"usage":{"input_tokens":10,"output_tokens":5}}`
		return &http.Response{
			StatusCode: 200,
			Body:       io.NopCloser(strings.NewReader(respBody)),
			Header:     http.Header{"Content-Type": []string{"application/json"}},
		}, nil
	})

	messages := []llm.Message{
		llm.UserMessage(llm.Text("Structured skill invocation")),
		{
			Role: llm.RoleAssistant,
			ToolCalls: []llm.ToolCall{{
				ID:       "call-review",
				Type:     llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "review", Arguments: `{}`},
			}},
		},
		llm.ToolResultMessage("call-review", llm.Text("# Review\nbody")),
	}
	if _, err := testLLM.Execute(context.Background(), messages, nil); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	inputItems, ok := capturedBody["input"].([]any)
	if !ok || len(inputItems) != 3 {
		t.Fatalf("input items = %#v, want 3 entries", capturedBody["input"])
	}
	userMsg, _ := inputItems[0].(map[string]any)
	if userMsg["role"] != "user" {
		t.Fatalf("first input role = %v, want user", userMsg["role"])
	}
	funcCall, _ := inputItems[1].(map[string]any)
	if funcCall["type"] != "function_call" || funcCall["call_id"] != "call-review" || funcCall["name"] != "review" {
		t.Fatalf("second input item = %#v, want function_call for review", inputItems[1])
	}
	funcOut, _ := inputItems[2].(map[string]any)
	if funcOut["type"] != "function_call_output" || funcOut["call_id"] != "call-review" {
		t.Fatalf("third input item = %#v, want function_call_output for review result", inputItems[2])
	}
	if output := funcOut["output"]; output != "# Review\nbody" {
		t.Fatalf("function_call_output = %q, want skill body", output)
	}
}

func TestOpenAIResponsesLLMEncodesUserImagesAsInputImageContent(t *testing.T) {
	var capturedBody map[string]any
	testLLM := newTestOpenAIResponsesLLMWithStream(t, false, func(req *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(body, &capturedBody)
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(syncResponsesBody("seen"))),
			Header:     http.Header{"Content-Type": []string{"application/json"}},
		}, nil
	})

	messages := []llm.Message{
		llm.UserMessage(
			llm.Text("[Image #1] identify this"),
			llm.ImageBase64("image/png", "AQID"),
			llm.ImageURL("https://example.test/screenshot.jpg"),
		),
	}
	if _, err := testLLM.Execute(context.Background(), messages, nil); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	inputItems, ok := capturedBody["input"].([]any)
	if !ok || len(inputItems) != 1 {
		t.Fatalf("input items = %#v, want one user message", capturedBody["input"])
	}
	userMsg, _ := inputItems[0].(map[string]any)
	content, ok := userMsg["content"].([]any)
	if !ok || len(content) != 3 {
		t.Fatalf("user content = %#v, want text and two images", userMsg["content"])
	}
	textPart, _ := content[0].(map[string]any)
	if textPart["type"] != "input_text" || textPart["text"] != "[Image #1] identify this" {
		t.Fatalf("text content = %#v", content[0])
	}
	base64Part, _ := content[1].(map[string]any)
	if base64Part["type"] != "input_image" ||
		base64Part["image_url"] != "data:image/png;base64,AQID" ||
		base64Part["detail"] != "auto" {
		t.Fatalf("base64 image content = %#v", content[1])
	}
	urlPart, _ := content[2].(map[string]any)
	if urlPart["type"] != "input_image" ||
		urlPart["image_url"] != "https://example.test/screenshot.jpg" {
		t.Fatalf("URL image content = %#v", content[2])
	}
}

func TestOpenAIResponsesSyncCompletedWithoutOutputReturnsError(t *testing.T) {
	testLLM := newTestOpenAIResponsesLLMWithStream(t, false, func(req *http.Request) (*http.Response, error) {
		respBody := fmt.Sprintf(`{"id":"resp_123","object":"response","status":"completed","model":"%s","output":[],"usage":{"input_tokens":8311,"output_tokens":99,"total_tokens":8410}}`, codeModelID("5.3"))
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(respBody)),
			Header:     http.Header{"Content-Type": []string{"application/json"}},
		}, nil
	})

	messages := []llm.Message{{Role: llm.RoleUser, Parts: []llm.ContentPart{llm.Text("test")}}}
	result, err := testLLM.Execute(context.Background(), messages, nil)
	if err == nil {
		t.Fatalf("Execute returned result %+v, want completed-without-output error", result)
	}
	for _, want := range []string{
		"completed without output",
		"resp_123",
		codeModelID("5.3"),
		"input_tokens=8311",
		"output_tokens=99",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("Execute error = %q, want substring %q", err, want)
		}
	}
}

func TestOpenAIResponsesSyncSurfacesReasoningOnlyOutput(t *testing.T) {
	testLLM := newTestOpenAIResponsesLLMWithStream(t, false, func(req *http.Request) (*http.Response, error) {
		respBody := `{"id":"resp_reasoning","object":"response","status":"completed","model":"gpt-5.4","output":[{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"Need one more pass over the tool results."}]}],"usage":{"input_tokens":10,"output_tokens":5}}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(respBody)),
			Header:     http.Header{"Content-Type": []string{"application/json"}},
		}, nil
	})

	messages := []llm.Message{{Role: llm.RoleUser, Parts: []llm.ContentPart{llm.Text("test")}}}
	result, err := testLLM.Execute(context.Background(), messages, nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if result == nil || result.Message == nil {
		t.Fatalf("missing result message")
	}
	text := strings.TrimSpace(result.Message.TextContent())
	if text == "" {
		t.Fatalf("expected surfaced reasoning text, got empty")
	}
	if !strings.Contains(text, "Need one more pass over the tool results.") {
		t.Fatalf("expected surfaced reasoning content, got %q", text)
	}
	if !strings.HasPrefix(text, "```thinking\n") || !strings.HasSuffix(text, "\n```") {
		t.Fatalf("expected reasoning wrapped in fenced code block, got %q", text)
	}
	payload, ok := llm.Decode(result.Message.Name)
	if !ok {
		t.Fatalf("expected structured reasoning carry, got %q", result.Message.Name)
	}
	if got := llm.SummaryText(payload.Items); !strings.Contains(got, "Need one more pass over the tool results.") {
		t.Fatalf("carry summary = %q", got)
	}
}

func TestOpenAIResponsesLLMPreservesRawProviderErrorBody(t *testing.T) {
	t.Parallel()

	testLLM := newTestOpenAIResponsesLLMWithStream(t, false, func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusServiceUnavailable,
			Status:     http.StatusText(http.StatusServiceUnavailable),
			Header:     http.Header{"Content-Type": []string{"text/plain"}},
			Body:       io.NopCloser(strings.NewReader("provider gateway returned truncated body")),
		}, nil
	})

	_, err := testLLM.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("test"))}, nil)
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "provider gateway returned truncated body") {
		t.Fatalf("error = %q, want raw provider body", msg)
	}
	if strings.Contains(msg, "unexpected end of JSON input") {
		t.Fatalf("error = %q, want raw provider body without JSON decoder noise", msg)
	}
}

func TestOpenAIResponsesLLMIncludesConfiguredParamsInRequestBody(t *testing.T) {
	var capturedBody map[string]any
	testLLM, ok := newOpenAIResponsesLLM("sk-test", "http://example.invalid", "gpt-test", 16, []byte(`{
		"reasoning": {"effort": "none"},
		"text": {"verbosity": "low"},
		"temperature": 0.2,
		"stream": false,
		"max_output_tokens": 2048,
		"prompt_cache_key": "ignored-static-key",
		"input": "ignored",
		"tools": [{"type": "web_search_preview"}]
	}`)).(*openAIResponsesLLM)
	if !ok {
		t.Fatalf("newOpenAIResponsesLLM returned %T, want *openAIResponsesLLM", testLLM)
	}
	testLLM.client = openaigo.NewClient(
		option.WithAPIKey("sk-test"),
		option.WithBaseURL("http://example.invalid"),
		option.WithHTTPClient(&http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			if !strings.HasSuffix(req.URL.Path, "/responses") {
				t.Errorf("request path = %q, want suffix /responses", req.URL.Path)
			}
			body, err := io.ReadAll(req.Body)
			if err != nil {
				return nil, err
			}
			if err := json.Unmarshal(body, &capturedBody); err != nil {
				return nil, err
			}
			respBody := `{"id":"resp_123","object":"response","created":1234567890,"model":"gpt-test","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":10,"output_tokens":5}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(respBody)),
			}, nil
		})}),
	)
	messages := []llm.Message{{Role: llm.RoleUser, Parts: []llm.ContentPart{llm.Text("test")}}}
	ctx := llm.WithPromptCacheKey(context.Background(), "root-session")
	if _, err := testLLM.Execute(ctx, messages, nil); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	reasoning, ok := capturedBody["reasoning"].(map[string]any)
	if !ok || reasoning["effort"] != "none" {
		t.Fatalf("reasoning = %v, want effort none; body=%+v", capturedBody["reasoning"], capturedBody)
	}
	text, ok := capturedBody["text"].(map[string]any)
	if !ok || text["verbosity"] != "low" {
		t.Fatalf("text = %v, want verbosity low; body=%+v", capturedBody["text"], capturedBody)
	}
	if capturedBody["temperature"] != 0.2 {
		t.Fatalf("temperature = %v, want 0.2; body=%+v", capturedBody["temperature"], capturedBody)
	}
	if capturedBody["stream"] != false {
		t.Fatalf("stream = %v, want false; body=%+v", capturedBody["stream"], capturedBody)
	}
	if capturedBody["max_output_tokens"] != float64(2048) {
		t.Fatalf("max_output_tokens = %v, want 2048; body=%+v", capturedBody["max_output_tokens"], capturedBody)
	}
	if capturedBody["input"] == "ignored" {
		t.Fatalf("params input overrode runtime input; body=%+v", capturedBody)
	}
	if _, ok := capturedBody["tools"]; ok {
		t.Fatalf("params tools should not be sent without runtime tools; body=%+v", capturedBody)
	}
	if capturedBody["prompt_cache_key"] != "root-session" {
		t.Fatalf("prompt_cache_key=%v, want root-session; body=%+v", capturedBody["prompt_cache_key"], capturedBody)
	}
}

// "Default" means no effort parameter on every protocol. This client used to be
// handed a hardcoded medium, so the same row that sent nothing on
// chat/completions sent medium here, decided only by the endpoint (plan 318 F3).
// The automatic summary stays, because it is what brings reasoning summaries
// back, and an empty level names nothing rather than sending "".
func TestOpenAIResponsesSendsOnlyTheRowsOwnReasoningEffort(t *testing.T) {
	for _, tc := range []struct {
		name   string
		params string
		want   string // "" means the body carries no effort key at all
	}{
		{name: "a row that names no level sends none", params: `{"stream": false}`},
		{name: "the row's level is sent verbatim", params: `{"stream": false, "reasoning": {"effort": "high"}}`, want: "high"},
		{name: "an empty level names nothing", params: `{"stream": false, "reasoning": {"effort": ""}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			capturedBody := captureResponsesRequestBody(t, tc.params)
			reasoning, ok := capturedBody["reasoning"].(map[string]any)
			if !ok {
				t.Fatalf("reasoning = %v, want an object; body=%+v", capturedBody["reasoning"], capturedBody)
			}
			if reasoning["summary"] != "auto" {
				t.Fatalf("reasoning.summary = %v, want auto; body=%+v", reasoning["summary"], capturedBody)
			}
			effort, present := reasoning["effort"]
			if tc.want == "" {
				if present {
					t.Fatalf("reasoning.effort = %v, want no effort key; body=%+v", effort, capturedBody)
				}
				return
			}
			if !present || effort != tc.want {
				t.Fatalf("reasoning.effort = %v (present=%v), want %q; body=%+v", effort, present, tc.want, capturedBody)
			}
		})
	}
}

// captureResponsesRequestBody runs one execute with the given configured params
// and returns the JSON body that reached the wire.
func captureResponsesRequestBody(t *testing.T, paramsJSON string) map[string]any {
	t.Helper()
	var capturedBody map[string]any
	testLLM, ok := newOpenAIResponsesLLM("sk-test", "http://example.invalid", "gpt-test", 16, []byte(paramsJSON)).(*openAIResponsesLLM)
	if !ok {
		t.Fatalf("newOpenAIResponsesLLM returned %T, want *openAIResponsesLLM", testLLM)
	}
	testLLM.client = openaigo.NewClient(
		option.WithAPIKey("sk-test"),
		option.WithBaseURL("http://example.invalid"),
		option.WithHTTPClient(&http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			body, err := io.ReadAll(req.Body)
			if err != nil {
				return nil, err
			}
			if err := json.Unmarshal(body, &capturedBody); err != nil {
				return nil, err
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(syncResponsesBody("ok"))),
			}, nil
		})}),
	)
	if _, err := testLLM.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("test"))}, nil); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if capturedBody == nil {
		t.Fatal("no request body was captured")
	}
	return capturedBody
}

func TestOpenAIResponsesStreamingSurfacesReasoningOnlyOutput(t *testing.T) {
	body := strings.Join([]string{
		`data: {"type":"response.reasoning_summary_text.delta","delta":"Need ","item_id":"rs_1","output_index":0,"summary_index":0,"sequence_number":1}`,
		"",
		`data: {"type":"response.reasoning_summary_text.delta","delta":"another tool pass.","item_id":"rs_1","output_index":0,"summary_index":0,"sequence_number":2}`,
		"",
		`data: {"type":"response.completed","response":{"id":"resp_test","output":[{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"Need another tool pass."}]}],"usage":{"input_tokens":10,"output_tokens":5}}}`,
		"",
	}, "\n")
	testLLM := newTestOpenAIResponsesLLM(t, func(req *http.Request) (*http.Response, error) {
		return sseResponse(body), nil
	})

	messages := []llm.Message{{Role: llm.RoleUser, Parts: []llm.ContentPart{llm.Text("test")}}}
	result, err := testLLM.Execute(context.Background(), messages, nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if result == nil || result.Message == nil {
		t.Fatalf("missing result message")
	}
	text := strings.TrimSpace(result.Message.TextContent())
	if text == "" {
		t.Fatalf("expected surfaced reasoning text, got empty")
	}
	if !strings.Contains(text, "Need another tool pass.") {
		t.Fatalf("expected surfaced reasoning content, got %q", text)
	}
	if !strings.HasPrefix(text, "```thinking\n") || !strings.HasSuffix(text, "\n```") {
		t.Fatalf("expected reasoning wrapped in fenced code block, got %q", text)
	}
	payload, ok := llm.Decode(result.Message.Name)
	if !ok {
		t.Fatalf("expected structured reasoning carry, got %q", result.Message.Name)
	}
	if got := llm.SummaryText(payload.Items); !strings.Contains(got, "Need another tool pass.") {
		t.Fatalf("carry summary = %q", got)
	}
}

func TestOpenAIResponsesStreamingCallsReasoningDoneOnSummaryDone(t *testing.T) {
	body := strings.Join([]string{
		`data: {"type":"response.reasoning_summary_text.delta","delta":"Need ","item_id":"rs_1","output_index":0,"summary_index":0,"sequence_number":1}`,
		"",
		`data: {"type":"response.reasoning_summary_text.done","text":"Need another pass.","item_id":"rs_1","output_index":0,"summary_index":0,"sequence_number":2}`,
		"",
		`data: {"type":"response.completed","response":{"id":"resp_test","output":[{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"Need another pass."}]}],"usage":{"input_tokens":10,"output_tokens":5}}}`,
		"",
	}, "\n")
	testLLM := newTestOpenAIResponsesLLM(t, func(req *http.Request) (*http.Response, error) {
		return sseResponse(body), nil
	})

	var deltas []string
	reasoningDoneCalls := 0
	responseStarts := 0
	var callbackOrder []string
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnResponseStarted: func() {
			responseStarts++
			callbackOrder = append(callbackOrder, "started")
		},
		OnReasoningDelta: func(text string) {
			callbackOrder = append(callbackOrder, "reasoning")
			deltas = append(deltas, text)
		},
		OnReasoningDone: func() {
			reasoningDoneCalls++
		},
	})
	_, err := testLLM.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("test"))}, nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if strings.Join(deltas, "") != "Need " {
		t.Fatalf("reasoning deltas = %#v", deltas)
	}
	if reasoningDoneCalls != 1 {
		t.Fatalf("reasoning done calls = %d, want 1", reasoningDoneCalls)
	}
	if responseStarts != 1 || len(callbackOrder) == 0 || callbackOrder[0] != "started" {
		t.Fatalf("response-start callbacks=%d order=%v", responseStarts, callbackOrder)
	}
}

func TestOpenAIResponsesSyncCarriesEncryptedReasoningItems(t *testing.T) {
	var capturedBody map[string]any
	testLLM := newTestOpenAIResponsesLLMWithStream(t, false, func(req *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(body, &capturedBody)
		respBody := `{"id":"resp_reasoning","object":"response","status":"completed","model":"gpt-5.4","output":[{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"Need one more pass over the tool results."}],"encrypted_content":"enc_sync"}],"usage":{"input_tokens":10,"output_tokens":5}}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(respBody)),
			Header:     http.Header{"Content-Type": []string{"application/json"}},
		}, nil
	})

	result, err := testLLM.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("test"))}, nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	includeVals, _ := capturedBody["include"].([]any)
	if !slices.Contains(includeVals, any("reasoning.encrypted_content")) {
		t.Fatalf("include = %#v, want reasoning.encrypted_content", capturedBody["include"])
	}
	payload, ok := llm.Decode(result.Message.Name)
	if !ok {
		t.Fatalf("expected structured reasoning carry, got %q", result.Message.Name)
	}
	if len(payload.Items) != 1 {
		t.Fatalf("payload items = %#v, want 1", payload.Items)
	}
	if payload.Items[0].EncryptedContent != "enc_sync" {
		t.Fatalf("encrypted_content = %q, want enc_sync", payload.Items[0].EncryptedContent)
	}
}

func TestOpenAIResponsesStreamingCollectsReasoningFromAddedAndDoneEvents(t *testing.T) {
	body := strings.Join([]string{
		`data: {"type":"response.output_item.added","item":{"id":"rs_1","type":"reasoning","encrypted_content":"enc_added","summary":[]},"output_index":0,"sequence_number":1}`,
		"",
		`data: {"type":"response.reasoning_summary_text.delta","delta":"Need ","item_id":"rs_1","output_index":0,"summary_index":0,"sequence_number":2}`,
		"",
		`data: {"type":"response.reasoning_summary_text.done","item_id":"rs_1","output_index":0,"summary_index":0,"text":"Need another pass.","sequence_number":3}`,
		"",
		`data: {"type":"response.output_item.done","item":{"id":"rs_1","type":"reasoning","encrypted_content":"enc_done","summary":[{"type":"summary_text","text":"Need another pass."}],"status":"completed"},"output_index":0,"sequence_number":4}`,
		"",
		`data: {"type":"response.completed","response":{"id":"resp_test","output":[{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"Need another pass."}],"encrypted_content":"enc_done"}],"usage":{"input_tokens":10,"output_tokens":5}}}`,
		"",
	}, "\n")
	testLLM := newTestOpenAIResponsesLLM(t, func(req *http.Request) (*http.Response, error) {
		return sseResponse(body), nil
	})

	result, err := testLLM.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("test"))}, nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	text := strings.TrimSpace(result.Message.TextContent())
	if !strings.Contains(text, "Need another pass.") {
		t.Fatalf("visible reasoning = %q", text)
	}
	payload, ok := llm.Decode(result.Message.Name)
	if !ok {
		t.Fatalf("expected structured reasoning carry, got %q", result.Message.Name)
	}
	if len(payload.Items) != 1 {
		t.Fatalf("payload items = %#v, want 1", payload.Items)
	}
	if payload.Items[0].EncryptedContent != "enc_done" {
		t.Fatalf("encrypted_content = %q, want enc_done", payload.Items[0].EncryptedContent)
	}
	if got := llm.SummaryText(payload.Items); got != "Need another pass." {
		t.Fatalf("carry summary = %q, want exact summary", got)
	}
}

func TestOpenAIResponsesLLMReplaysReasoningCarryAsReasoningInputItems(t *testing.T) {
	var capturedBody map[string]any
	testLLM := newTestOpenAIResponsesLLMWithStream(t, false, func(req *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(body, &capturedBody)
		respBody := `{"id":"resp_123","object":"response","created":1234567890,"model":"gpt-test","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":10,"output_tokens":5}}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(respBody)),
			Header:     http.Header{"Content-Type": []string{"application/json"}},
		}, nil
	})

	carry := llm.Encode([]llm.Item{{
		ID:               "rs_prev",
		Summary:          []string{"Step one", "Step two"},
		EncryptedContent: "enc_prev",
	}})
	messages := []llm.Message{
		llm.UserMessage(llm.Text("test")),
		{Role: llm.RoleAssistant, Name: carry},
	}
	if _, err := testLLM.Execute(context.Background(), messages, nil); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	inputItems, ok := capturedBody["input"].([]any)
	if !ok || len(inputItems) != 2 {
		t.Fatalf("input items = %#v, want 2", capturedBody["input"])
	}
	reasoning, _ := inputItems[1].(map[string]any)
	if reasoning["type"] != "reasoning" || reasoning["id"] != "rs_prev" {
		t.Fatalf("second input item = %#v, want reasoning item", inputItems[1])
	}
	if reasoning["encrypted_content"] != "enc_prev" {
		t.Fatalf("encrypted_content = %v, want enc_prev", reasoning["encrypted_content"])
	}
	summary, ok := reasoning["summary"].([]any)
	if !ok || len(summary) != 2 {
		t.Fatalf("summary = %#v, want 2 items", reasoning["summary"])
	}
}

// Encrypted reasoning items are bound to the model that produced them: they
// replay to it, and another model is never sent them.
func TestOpenAIResponsesReasoningCarryReplaysOnlyToItsOwnModel(t *testing.T) {
	msg := llm.Message{Role: llm.RoleAssistant, Name: llm.Encode([]llm.Item{{ID: "rs_prev", EncryptedContent: "enc_prev"}})}
	msg.ReasoningModel = "gpt-test"
	if items := responseReasoningInputItemsFromMessage(msg, "gpt-test"); len(items) != 1 {
		t.Fatalf("own model got %d reasoning items, want 1", len(items))
	}
	if items := responseReasoningInputItemsFromMessage(msg, "gpt-other"); len(items) != 0 {
		t.Fatalf("another model got %d reasoning items, want none", len(items))
	}
}

// Thinking blocks belong to the Anthropic protocol: the Responses client
// replays only the items of its own payload version, so a thinking carry is
// never sent — not even to the model that wrote it.
func TestOpenAIResponsesNeverReplaysAnthropicThinking(t *testing.T) {
	msg := llm.Message{Role: llm.RoleAssistant, Name: llm.EncodeThinking([]llm.ThinkingBlock{{Thinking: "thought", Signature: "sig=="}})}
	msg.ReasoningModel = "gpt-test"
	if items := responseReasoningInputItemsFromMessage(msg, "gpt-test"); len(items) != 0 {
		t.Fatalf("own model got %d reasoning items from a thinking carry, want none", len(items))
	}
}

func TestOpenAIResponsesParamsOverlayDoesNotTranslateLegacyReasoningEffort(t *testing.T) {
	overlay := normalizeOpenAIResponsesParamsOverlay(map[string]any{
		"reasoning_effort": "high",
		"input":            "ignored",
		"tools":            []any{map[string]any{"type": "web_search_preview"}},
	})

	if _, ok := overlay["reasoning"]; ok {
		t.Fatalf("legacy reasoning_effort should not be translated, got overlay=%+v", overlay)
	}
	if overlay["reasoning_effort"] != "high" {
		t.Fatalf("reasoning_effort should remain untouched if configured, got overlay=%+v", overlay)
	}
	if _, ok := overlay["input"]; ok {
		t.Fatalf("input should be reserved for runtime request construction, got overlay=%+v", overlay)
	}
	if _, ok := overlay["tools"]; ok {
		t.Fatalf("tools should be reserved for runtime request construction, got overlay=%+v", overlay)
	}
}

func TestOpenAIResponsesLLMSuppressesUserAgent(t *testing.T) {
	req, err := http.NewRequest(http.MethodPost, "http://example.invalid/v1/responses", nil)
	if err != nil {
		t.Fatalf("NewRequest failed: %v", err)
	}
	req.Header.Set("User-Agent", "OpenAI/Go 1.0")

	var wire bytes.Buffer
	rt := &suppressUserAgentRoundTripper{next: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		if err := req.Write(&wire); err != nil {
			t.Fatalf("Write failed: %v", err)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader("{}")),
		}, nil
	})}

	_, err = rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip failed: %v", err)
	}
	if strings.Contains(wire.String(), "\r\nUser-Agent:") {
		t.Fatalf("User-Agent header was sent:\n%s", wire.String())
	}
}

// authTransportInstallingUserAgent is an injected auth transport that builds
// its own request, the way the OpenCode transport does: it attaches a token and
// announces the client. owningUserAgent decides whether it also declares the
// User-Agent as its own — the capability the responses chain asks about before
// blanking the header.
type authTransportInstallingUserAgent struct {
	agent string
	owns  bool
	base  http.RoundTripper
}

func (t *authTransportInstallingUserAgent) SetBase(base http.RoundTripper) { t.base = base }

func (t *authTransportInstallingUserAgent) OwnsUserAgent() bool { return t.owns }

func (t *authTransportInstallingUserAgent) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header = req.Header.Clone()
	clone.Header.Set("Authorization", "Bearer test-token")
	clone.Header.Set("User-Agent", t.agent)
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(clone)
}

// A gateway that admits clients by the agent they announce cannot have that
// header blanked. The Codex default stays exactly as it was for every
// transport that does not claim the header, including the ChatGPT one.
func TestOpenAIResponsesLLMUserAgentFollowsTheAuthTransport(t *testing.T) {
	const agent = "forebrain-harness/test-1.2.3"
	run := func(t *testing.T, auth *authTransportInstallingUserAgent) string {
		t.Helper()
		var sent string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sent = r.Header.Get("User-Agent")
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, syncResponsesBody("ok"))
		}))
		t.Cleanup(srv.Close)
		client := NewResponsesLLMWithWebSearchCache("sk-test", srv.URL+"/v1", "gpt-test", 16,
			[]byte(`{"stream":false}`), "", auth, true)
		if _, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		return sent
	}

	t.Run("an owning transport keeps its User-Agent", func(t *testing.T) {
		if sent := run(t, &authTransportInstallingUserAgent{agent: agent, owns: true}); sent != agent {
			t.Fatalf("User-Agent on the wire = %q, want %q", sent, agent)
		}
	})

	t.Run("a transport that does not claim it keeps the Codex default", func(t *testing.T) {
		if sent := run(t, &authTransportInstallingUserAgent{agent: agent, owns: false}); sent != "" {
			t.Fatalf("User-Agent on the wire = %q, want it blanked", sent)
		}
	})
}

func newTestOpenAIResponsesLLM(t *testing.T, fn func(*http.Request) (*http.Response, error)) llm.LLM {
	t.Helper()
	return newTestOpenAIResponsesLLMWithStream(t, true, fn)
}

func newTestOpenAIResponsesLLMWithStream(t *testing.T, stream bool, fn func(*http.Request) (*http.Response, error)) llm.LLM {
	t.Helper()
	client := openaigo.NewClient(
		option.WithAPIKey("sk-test"),
		option.WithBaseURL("http://example.invalid"),
		option.WithHTTPClient(&http.Client{Transport: &responsesContentTypeFixer{next: &responsesSSEFrameFilter{next: roundTripperFunc(fn)}}}),
	)
	return &openAIResponsesLLM{
		client:    client,
		model:     shared.ResponsesModel("gpt-test"),
		maxTokens: 16,
		stream:    stream,
	}
}

func sseResponse(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     http.StatusText(http.StatusOK),
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func syncResponsesBody(text string) string {
	return "{\"id\":\"resp_test\",\"object\":\"response\",\"status\":\"completed\",\"model\":\"gpt-test\",\"output\":[{\"type\":\"message\",\"id\":\"msg_test\",\"role\":\"assistant\",\"status\":\"completed\",\"content\":[{\"type\":\"output_text\",\"text\":\"" + text + "\"}]}]}"
}

// newExternalContextTool builds a raw tool flagged as carrying external
// context, which is the only property of pkg/run's MCP delegating tool that
// the responses client branches on.
func newExternalContextTool(name, description string, schema map[string]any, call func(context.Context, json.RawMessage) (string, error)) (*llm.Tool, error) {
	tool, err := llm.NewRawTool(name, description, schema, func(ctx context.Context, arguments string) (any, error) {
		arguments = strings.TrimSpace(arguments)
		if arguments == "" {
			arguments = "{}"
		}
		return call(ctx, json.RawMessage(arguments))
	})
	if err != nil {
		return nil, err
	}
	return tool.SetContainsExternalContext(true), nil
}

// captureResponsesRequest runs one Execute against a stub and returns the JSON
// body that was sent.
func captureResponsesRequest(t *testing.T, client llm.LLM) map[string]any {
	t.Helper()
	var body map[string]any
	_, err := client.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	_ = err // the stub server records the body regardless of how decoding ends
	return body
}

// Both of these were found by running a real turn against the ChatGPT/Codex
// backend, which rejects the request outright rather than ignoring a field it
// does not accept. Before the fixes every single Codex request failed — first
// with "Store must be set to false", then with "Unsupported parameter:
// max_output_tokens" — so the provider was completely unusable and no test
// noticed, because every test in this package points at a stub that accepts
// anything.
func TestResponsesRequestShapeForCodexAndForOpenAI(t *testing.T) {
	newClientAgainst := func(t *testing.T, baseURL string) (llm.LLM, *map[string]any) {
		t.Helper()
		body := map[string]any{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode request: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, syncResponsesBody("ok"))
		}))
		t.Cleanup(srv.Close)
		// The client keys off the configured base URL, so the Codex case has to
		// be built with the real prefix; the stub is reached by overriding the
		// transport to redirect there.
		effective := srv.URL + "/v1"
		if baseURL == CodexBaseURL {
			effective = CodexBaseURL
		}
		client := NewResponsesLLMWithWebSearchCache("sk-test", effective, "gpt-test", 16,
			[]byte(`{"stream":false}`), "", redirectTo(srv.URL), true)
		return client, &body
	}

	t.Run("codex omits max_output_tokens", func(t *testing.T) {
		client, body := newClientAgainst(t, CodexBaseURL)
		captureResponsesRequest(t, client)
		if _, present := (*body)["max_output_tokens"]; present {
			t.Fatal("max_output_tokens was sent to the Codex backend, which rejects the whole request for it")
		}
		if store, ok := (*body)["store"].(bool); !ok || store {
			t.Fatalf("store = %v, want false: the Codex backend refuses anything else", (*body)["store"])
		}
	})

	t.Run("openai keeps max_output_tokens and still does not store", func(t *testing.T) {
		client, body := newClientAgainst(t, "https://api.openai.com/v1")
		captureResponsesRequest(t, client)
		if _, present := (*body)["max_output_tokens"]; !present {
			t.Fatal("max_output_tokens is missing for a non-Codex endpoint, which supports and needs it")
		}
		if store, ok := (*body)["store"].(bool); !ok || store {
			t.Fatalf("store = %v, want false: forebrain never reads a stored response back", (*body)["store"])
		}
	})
}

// redirectTo sends every request to the stub server regardless of the base URL
// the client was configured with, so the Codex code path can be exercised
// without talking to ChatGPT.
func redirectTo(target string) http.RoundTripper {
	return roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		u, err := url.Parse(target)
		if err != nil {
			return nil, err
		}
		clone := req.Clone(req.Context())
		clone.URL.Scheme, clone.URL.Host = u.Scheme, u.Host
		return http.DefaultTransport.RoundTrip(clone)
	})
}

// captureResponsesRequestMessages runs one Execute with the given messages
// against a stub and returns the JSON body that was sent. It is the
// message-parameterized form of captureResponsesRequest, for tests that need a
// specific transcript.
func captureResponsesRequestMessages(t *testing.T, messages []llm.Message) map[string]any {
	t.Helper()
	body := map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, syncResponsesBody("ok"))
	}))
	t.Cleanup(srv.Close)
	client := NewResponsesLLMWithCache("sk-test", srv.URL+"/v1", "gpt-test", 16, []byte(`{"stream":false}`), false)
	_, _ = client.Execute(context.Background(), messages, nil)
	return body
}

// TestResponsesToolResultImageProjectsAsFollowingUserMessage pins the fix for
// the one provider that dropped a tool result's pixels: the Responses API's
// function_call_output is text-only, so an image part used to vanish silently
// (plan 053 Step 6, conclusion A / finding on responses_llm.go). A tool result
// carrying an image must project to TWO input items — the function_call_output
// and a following user message holding the image — while a text-only tool
// result keeps projecting to exactly one item, so no existing session's prompt
// prefix shifts.
func TestResponsesToolResultImageProjectsAsFollowingUserMessage(t *testing.T) {
	t.Run("image tool result projects two items", func(t *testing.T) {
		messages := []llm.Message{
			llm.UserMessage(llm.Text("read the image")),
			llm.AssistantMessage(nil, llm.ToolCall{ID: "call-1", Type: "function", Function: llm.FunctionCall{Name: "read_file", Arguments: "{}"}}),
			llm.ToolResultMessage("call-1", llm.Text("image 4x4"), llm.ImageBase64("image/png", "iVBORw0KGgo=")),
		}
		items := responsesInputItems(t, captureResponsesRequestMessages(t, messages))
		// user, assistant(function_call), function_call_output, user(image)
		if len(items) != 4 {
			t.Fatalf("input items = %d, want 4: %#v", len(items), items)
		}
		last := responsesItemMap(t, items[len(items)-1])
		// The easy-input user message serializes without a "type" field: it is
		// identified by role + content, exactly the default branch's shape.
		if got := testString(last["role"]); got != "user" {
			t.Fatalf("last item = %#v, want a user message", last)
		}
		if _, isOutput := last["call_id"]; isOutput {
			t.Fatalf("last item is a function_call_output, not the image message: %#v", last)
		}
		content, _ := last["content"].([]any)
		if !itemContentHasImage(t, content) {
			t.Fatalf("the trailing user message carries no image: %#v", content)
		}
		// The image message leads with the shared note text.
		if len(content) < 2 || testString(responsesItemMap(t, content[0])["text"]) != "image read from tool result" {
			t.Fatalf("the image message does not lead with the note text: %#v", content)
		}
		// The item before it is the text-only function_call_output.
		prev := responsesItemMap(t, items[len(items)-2])
		if got := testString(prev["type"]); got != "function_call_output" {
			t.Fatalf("the item before the image = %q, want function_call_output", got)
		}
	})

	t.Run("text-only tool result projects one item", func(t *testing.T) {
		messages := []llm.Message{
			llm.UserMessage(llm.Text("read the file")),
			llm.AssistantMessage(nil, llm.ToolCall{ID: "call-1", Type: "function", Function: llm.FunctionCall{Name: "read_file", Arguments: "{}"}}),
			llm.ToolResultMessage("call-1", llm.Text("a line of text")),
		}
		items := responsesInputItems(t, captureResponsesRequestMessages(t, messages))
		// user, assistant(function_call), function_call_output — no trailing user message.
		if len(items) != 3 {
			t.Fatalf("input items = %d, want 3 (no trailing user message): %#v", len(items), items)
		}
		last := responsesItemMap(t, items[len(items)-1])
		if got := testString(last["type"]); got != "function_call_output" {
			t.Fatalf("last item = %q, want function_call_output", got)
		}
	})
}

// responsesInputItems returns the request's input array as decoded items.
func responsesInputItems(t *testing.T, body map[string]any) []any {
	t.Helper()
	items, ok := body["input"].([]any)
	if !ok {
		t.Fatalf("input is not an array: %#v", body["input"])
	}
	return items
}

// responsesItemMap casts one decoded input item to a map.
func responsesItemMap(t *testing.T, item any) map[string]any {
	t.Helper()
	m, ok := item.(map[string]any)
	if !ok {
		t.Fatalf("input item is not an object: %#v", item)
	}
	return m
}

// itemContentHasImage reports whether a projected message content list holds an
// input_image entry carrying base64 image data.
func itemContentHasImage(t *testing.T, content []any) bool {
	t.Helper()
	for _, raw := range content {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if testString(entry["type"]) != "input_image" {
			continue
		}
		if strings.HasPrefix(testString(entry["image_url"]), "data:image/") {
			return true
		}
	}
	return false
}

// testString reads a JSON string field, tolerating a missing or non-string one.
func testString(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

// The helpers below were production functions that only the tests in this
// package ever called. They live here so the production files carry no
// unused code while the tests keep exercising the live code underneath.

func newOpenAIResponsesLLM(apiKey, baseURL, model string, maxTokens int, paramsJSON []byte) llm.LLM {
	return NewResponsesLLMWithCache(apiKey, baseURL, model, maxTokens, paramsJSON, true)
}

func TestOpenAIResponsesStreamBlockSignals(t *testing.T) {
	body := strings.Join([]string{
		`data: {"type":"response.output_item.added","item":{"id":"msg_1","type":"message","status":"in_progress","role":"assistant","content":[]},"output_index":0}`,
		"",
		`data: {"type":"response.output_text.delta","delta":"Answer text."}`,
		"",
		`data: {"type":"response.output_item.done","item":{"id":"msg_1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"Answer text."}]},"output_index":0}`,
		"",
		`data: {"type":"response.output_item.added","item":{"id":"fc_1","type":"function_call","status":"in_progress","arguments":"","call_id":"call_1","name":"lookup"},"output_index":1}`,
		"",
		`data: {"type":"response.function_call_arguments.delta","item_id":"fc_1","delta":"{\"q\":"}`,
		"",
		`data: {"type":"response.function_call_arguments.delta","item_id":"fc_1","delta":"\"x\"}"}`,
		"",
		`data: {"type":"response.function_call_arguments.done","item_id":"fc_1","arguments":"{\"q\":\"x\"}"}`,
		"",
		`data: {"type":"response.output_item.done","item":{"id":"fc_1","type":"function_call","status":"completed","arguments":"{\"q\":\"x\"}","call_id":"call_1","name":"lookup"},"output_index":1}`,
		"",
		`data: {"type":"response.completed","response":{"id":"resp_test","status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":5}}}`,
		"",
	}, "\n")
	testLLM := newTestOpenAIResponsesLLM(t, func(req *http.Request) (*http.Response, error) {
		return sseResponse(body), nil
	})

	var order []string
	var ready []llm.ToolCall
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnTextBlockDone: func() { order = append(order, "text_block_done") },
		OnToolCallReady: func(call llm.ToolCall) {
			order = append(order, "ready")
			ready = append(ready, call)
		},
		OnStopReason:  func(reason string) { order = append(order, "stop_reason:"+reason) },
		OnMessageStop: func() { order = append(order, "message_stop") },
	})
	result, err := testLLM.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("test"))}, nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	want := []string{"text_block_done", "ready", "stop_reason:completed", "message_stop"}
	if !slices.Equal(order, want) {
		t.Fatalf("callback order = %v\nwant             %v", order, want)
	}
	if len(ready) != 1 || len(result.Message.ToolCalls) != 1 {
		t.Fatalf("ready=%d final=%d, want 1 and 1", len(ready), len(result.Message.ToolCalls))
	}
	if !reflect.DeepEqual(ready[0], result.Message.ToolCalls[0]) {
		t.Fatalf("ready = %+v, final = %+v, want identical", ready[0], result.Message.ToolCalls[0])
	}
	if ready[0].ID != "call_1" || ready[0].Function.Name != "lookup" || ready[0].Function.Arguments != `{"q":"x"}` {
		t.Fatalf("ready call = %+v", ready[0])
	}
}

func TestOpenAIResponsesStreamToolReadyFallsBackToItemDone(t *testing.T) {
	body := strings.Join([]string{
		`data: {"type":"response.output_item.added","item":{"id":"fc_9","type":"function_call","status":"in_progress","arguments":"{}","call_id":"call_9","name":"noop"},"output_index":0}`,
		"",
		`data: {"type":"response.output_item.done","item":{"id":"fc_9","type":"function_call","status":"completed","arguments":"{}","call_id":"call_9","name":"noop"},"output_index":0}`,
		"",
		`data: {"type":"response.completed","response":{"id":"resp_test","status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":5}}}`,
		"",
	}, "\n")
	testLLM := newTestOpenAIResponsesLLM(t, func(req *http.Request) (*http.Response, error) {
		return sseResponse(body), nil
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
	result, err := testLLM.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("test"))}, nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	want := []string{"ready", "stop_reason:completed", "message_stop"}
	if !slices.Equal(order, want) {
		t.Fatalf("callback order = %v\nwant             %v", order, want)
	}
	if len(ready) != 1 || len(result.Message.ToolCalls) != 1 {
		t.Fatalf("ready=%d final=%d, want 1 and 1", len(ready), len(result.Message.ToolCalls))
	}
	if !reflect.DeepEqual(ready[0], result.Message.ToolCalls[0]) {
		t.Fatalf("ready = %+v, final = %+v, want identical", ready[0], result.Message.ToolCalls[0])
	}
	if ready[0].ID != "call_9" || ready[0].Function.Name != "noop" || ready[0].Function.Arguments != "{}" {
		t.Fatalf("ready call = %+v", ready[0])
	}
}

// A reply made only of a function call has started when that call's item is
// added: the response start fires there, once, before the call is ready.
func TestOpenAIResponsesStreamToolOnlyReplyStartsAtItsCall(t *testing.T) {
	body := strings.Join([]string{
		`data: {"type":"response.output_item.added","item":{"id":"fc_9","type":"function_call","status":"in_progress","arguments":"","call_id":"call_9","name":"noop"},"output_index":0}`,
		"",
		`data: {"type":"response.function_call_arguments.delta","item_id":"fc_9","output_index":0,"delta":"{}"}`,
		"",
		`data: {"type":"response.output_item.done","item":{"id":"fc_9","type":"function_call","status":"completed","arguments":"{}","call_id":"call_9","name":"noop"},"output_index":0}`,
		"",
		`data: {"type":"response.completed","response":{"id":"resp_test","status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":5}}}`,
		"",
	}, "\n")
	testLLM := newTestOpenAIResponsesLLM(t, func(req *http.Request) (*http.Response, error) {
		return sseResponse(body), nil
	})

	var order []string
	ctx := llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnResponseStarted: func() { order = append(order, "started") },
		OnToolCallReady:   func(call llm.ToolCall) { order = append(order, "ready:"+call.Function.Name) },
		OnMessageStop:     func() { order = append(order, "message_stop") },
	})
	if _, err := testLLM.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("test"))}, nil); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	want := []string{"started", "ready:noop", "message_stop"}
	if !slices.Equal(order, want) {
		t.Fatalf("callback order = %v\nwant             %v", order, want)
	}
}

// responsesNonStreamingBody is one completed response carrying every piece a
// replay must deliver: a reasoning summary, answer text, a function call and
// usage with a cached share.
const responsesNonStreamingBody = `{"id":"resp_test","object":"response","status":"completed","model":"gpt-test","output":[{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"Thinking it over."}]},{"type":"message","id":"msg_test","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Hello there"}]},{"type":"function_call","id":"fc_1","call_id":"call_test","name":"weather","arguments":"{\"city\":\"Paris\"}"}],"usage":{"input_tokens":10,"output_tokens":5,"input_tokens_details":{"cached_tokens":4}}}`

func responsesNonStreamingResponse() *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     http.StatusText(http.StatusOK),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(responsesNonStreamingBody)),
	}
}

// A streaming-configured client asked to go non-streaming must send a plain
// unary request: no "stream" in the body.
func TestOpenAIResponsesLLMNonStreamingRequestUsesTheUnaryEndpoint(t *testing.T) {
	t.Parallel()

	var body map[string]any
	testLLM := newTestOpenAIResponsesLLMWithStream(t, true, func(r *http.Request) (*http.Response, error) {
		payload, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(payload, &body); err != nil {
			return nil, err
		}
		return responsesNonStreamingResponse(), nil
	})

	ctx := llm.WithNonStreamingRequest(context.Background())
	result, err := testLLM.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if stream, ok := body["stream"].(bool); ok && stream {
		t.Fatalf("request stream = %#v, want absent or false", body["stream"])
	}
	if got := result.Message.TextContent(); got != "Hello there" {
		t.Fatalf("message text = %q, want Hello there", got)
	}
	if len(result.Message.ToolCalls) != 1 ||
		result.Message.ToolCalls[0].ID != "call_test" ||
		result.Message.ToolCalls[0].Function.Name != "weather" ||
		result.Message.ToolCalls[0].Function.Arguments != `{"city":"Paris"}` {
		t.Fatalf("tool calls = %#v", result.Message.ToolCalls)
	}
	if result.Usage == nil || result.Usage.InputTokens != 6 || result.Usage.OutputTokens != 5 ||
		result.Usage.CacheReadInputTokens != 4 {
		t.Fatalf("usage = %#v, want input 6 (uncached) + 4 cached, output 5", result.Usage)
	}
}

func TestOpenAIResponsesLLMNonStreamingResultIsReplayedToTheSink(t *testing.T) {
	t.Parallel()

	testLLM := newTestOpenAIResponsesLLMWithStream(t, true, func(*http.Request) (*http.Response, error) {
		return responsesNonStreamingResponse(), nil
	})
	rec := newReplayTraceSink()
	ctx := llm.WithNonStreamingRequest(llm.WithStreamSink(context.Background(), rec.sink()))
	result, err := testLLM.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	rec.assertTrace(t, []string{
		"started",
		"reasoning:Thinking it over.",
		"reasoning-done",
		"delta:Hello there",
		"text-block-done",
		"ready:weather",
		"stop:completed",
		"message-stop",
	})
	// Usage follows the streaming path's conversion: uncached input plus the
	// cached share counts as occupied context (6 + 4 of 10 raw input tokens).
	if len(rec.usage) != 1 || rec.usage[0] != [2]int{10, 5} {
		t.Fatalf("usage deltas = %v, want one 10/5", rec.usage)
	}
	if len(rec.snapshots) != 1 || rec.snapshots[0] != [2]int{10, 5} {
		t.Fatalf("usage snapshots = %v, want one 10/5", rec.snapshots)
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

func TestOpenAIResponsesLLMNonStreamingTimeoutIsRetryable(t *testing.T) {
	orig := llm.NonStreamingTimeout
	llm.NonStreamingTimeout = 50 * time.Millisecond
	t.Cleanup(func() { llm.NonStreamingTimeout = orig })

	testLLM := newTestOpenAIResponsesLLMWithStream(t, true, func(r *http.Request) (*http.Response, error) {
		select {
		case <-time.After(1 * time.Second):
			return responsesNonStreamingResponse(), nil
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	})
	ctx := llm.WithNonStreamingRequest(context.Background())
	result, err := testLLM.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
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

// A streaming response that ends on response.incomplete with
// max_output_tokens is re-asked once; the two rounds' text is one answer and
// the usage keeps the settled round's prompt with every round's output.
func TestResponsesStreamingIncompleteContinues(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	requests := 0
	cut := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"Half of \"}\n\n" +
		"data: {\"type\":\"response.incomplete\",\"response\":{\"id\":\"resp_1\",\"object\":\"response\",\"status\":\"incomplete\",\"incomplete_details\":{\"reason\":\"max_output_tokens\"},\"output\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":50}}}\n\n"
	settled := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"the rest.\"}\n\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_2\",\"object\":\"response\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":20,\"output_tokens\":7}}}\n\n"
	testLLM := newTestOpenAIResponsesLLM(t, func(*http.Request) (*http.Response, error) {
		mu.Lock()
		requests++
		round := requests
		mu.Unlock()
		if round == 1 {
			return sseResponse(cut), nil
		}
		return sseResponse(settled), nil
	})

	res, err := testLLM.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if requests != 2 {
		t.Fatalf("physical requests = %d, want 2", requests)
	}
	if text := res.Message.TextContent(); text != "Half of the rest." {
		t.Fatalf("joined text = %q", text)
	}
	if res.Usage == nil {
		t.Fatal("expected non-nil usage")
	}
	if res.Usage.InputTokens != 20 || res.Usage.OutputTokens != 57 {
		t.Fatalf("usage = %#v, want the settled round's input (20) and both rounds' output (57)", res.Usage)
	}
	if billed := res.Billed(); billed.InputTokens != 30 || billed.OutputTokens != 57 {
		t.Fatalf("billed = %#v, want both rounds summed (30/57)", billed)
	}
	if res.StopReason != "completed" {
		t.Fatalf("StopReason = %q, want completed", res.StopReason)
	}
}

// The same continuation under the non-streaming switch: the replay round is a
// loop round like the streaming one.
func TestResponsesSyncIncompleteContinues(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	requests := 0
	cut := `{"id":"resp_1","object":"response","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"model":"gpt-test","output":[{"type":"message","id":"msg_1","role":"assistant","status":"incomplete","content":[{"type":"output_text","text":"Half "}]}],"usage":{"input_tokens":10,"output_tokens":5}}`
	settled := `{"id":"resp_2","object":"response","status":"completed","model":"gpt-test","output":[{"type":"message","id":"msg_2","role":"assistant","status":"completed","content":[{"type":"output_text","text":"there."}]}],"usage":{"input_tokens":20,"output_tokens":3}}`
	testLLM := newTestOpenAIResponsesLLMWithStream(t, true, func(*http.Request) (*http.Response, error) {
		mu.Lock()
		requests++
		round := requests
		mu.Unlock()
		if round == 1 {
			return jsonResponseBody(cut), nil
		}
		return jsonResponseBody(settled), nil
	})

	ctx := llm.WithNonStreamingRequest(context.Background())
	res, err := testLLM.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if requests != 2 {
		t.Fatalf("physical requests = %d, want 2", requests)
	}
	if text := res.Message.TextContent(); text != "Half there." {
		t.Fatalf("joined text = %q", text)
	}
}

// A response cut by the content filter is also incomplete, but re-asking it
// is wrong: exactly one request, and the filter is the recorded reason.
func TestResponsesContentFilterDoesNotContinue(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	requests := 0
	filtered := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"Filtered\"}\n\n" +
		"data: {\"type\":\"response.incomplete\",\"response\":{\"id\":\"resp_1\",\"object\":\"response\",\"status\":\"incomplete\",\"incomplete_details\":{\"reason\":\"content_filter\"},\"output\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}}\n\n"
	testLLM := newTestOpenAIResponsesLLM(t, func(*http.Request) (*http.Response, error) {
		mu.Lock()
		requests++
		mu.Unlock()
		return sseResponse(filtered), nil
	})

	res, err := testLLM.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if requests != 1 {
		t.Fatalf("physical requests = %d, want exactly 1", requests)
	}
	if res.StopReason != "content_filter" {
		t.Fatalf("StopReason = %q, want content_filter", res.StopReason)
	}
	if text := res.Message.TextContent(); text != "Filtered" {
		t.Fatalf("text = %q, want the single round's text", text)
	}
}

func jsonResponseBody(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     http.StatusText(http.StatusOK),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

// responsesProjectedInput runs one request through a non-streaming client and
// returns the input items its body carried. The stub's answer is irrelevant
// here; only the projection of the history is under test.
func responsesProjectedInput(t *testing.T, messages []llm.Message) []map[string]any {
	t.Helper()
	var capturedBody map[string]any
	testLLM := newTestOpenAIResponsesLLMWithStream(t, false, func(req *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(body, &capturedBody)
		return jsonResponseBody(`{"id":"resp_1","object":"response","status":"completed","model":"gpt-test","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":1,"output_tokens":1}}`), nil
	})
	if _, err := testLLM.Execute(context.Background(), messages, nil); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	raw, ok := capturedBody["input"].([]any)
	if !ok {
		t.Fatalf("input = %#v, want a list", capturedBody["input"])
	}
	items := make([]map[string]any, 0, len(raw))
	for _, entry := range raw {
		item, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("input item = %#v, want an object", entry)
		}
		items = append(items, item)
	}
	return items
}

// responsesReasoningCarry is the carry one reasoning item leaves on a message.
// Every item carries encrypted content because the client always asks for it;
// an item without it cannot be replayed.
func responsesReasoningCarry(id string) string {
	return llm.Encode([]llm.Item{{ID: id, Summary: []string{"why " + id}, EncryptedContent: "enc_" + id}})
}

func assertResponsesReasoningItem(t *testing.T, item map[string]any, id, encrypted string) {
	t.Helper()
	if item["type"] != "reasoning" || item["id"] != id {
		t.Fatalf("input item = %#v, want the reasoning item %s", item, id)
	}
	if item["encrypted_content"] != encrypted {
		t.Fatalf("reasoning %s encrypted_content = %v, want %s", id, item["encrypted_content"], encrypted)
	}
}

// A tool step is one assistant message holding reasoning, text and a call at
// once. All three go back, in the order the model produced them, so the model
// reading the history sees what it thought, wrote and called on every earlier
// step instead of re-deriving them.
func TestResponsesHistoryKeepsEveryAssistantItem(t *testing.T) {
	call := llm.AssistantMessage([]llm.ContentPart{llm.Text("I will run ls")}, llm.ToolCall{
		ID:       "call_1",
		Type:     llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "shell", Arguments: `{"cmd":"ls"}`},
	})
	call.Name, call.ReasoningModel = responsesReasoningCarry("rs_call"), "gpt-test"
	answer := llm.AssistantMessage([]llm.ContentPart{llm.Text("Final answer of turn one")})
	answer.Name, answer.ReasoningModel = responsesReasoningCarry("rs_answer"), "gpt-test"

	items := responsesProjectedInput(t, []llm.Message{
		llm.UserMessage(llm.Text("turn one")),
		call,
		llm.ToolResultMessage("call_1", llm.Text("a.txt")),
		answer,
		llm.UserMessage(llm.Text("turn two")),
	})
	if len(items) != 8 {
		t.Fatalf("input items = %d (%#v), want 8", len(items), items)
	}
	if items[0]["role"] != "user" {
		t.Fatalf("input[0] = %#v, want the first user message", items[0])
	}
	assertResponsesReasoningItem(t, items[1], "rs_call", "enc_rs_call")
	if items[2]["role"] != "assistant" || items[2]["content"] != "I will run ls" {
		t.Fatalf("input[2] = %#v, want the tool step's text", items[2])
	}
	if items[3]["type"] != "function_call" || items[3]["call_id"] != "call_1" ||
		items[3]["name"] != "shell" || items[3]["arguments"] != `{"cmd":"ls"}` {
		t.Fatalf("input[3] = %#v, want the tool step's call", items[3])
	}
	if items[4]["type"] != "function_call_output" || items[4]["call_id"] != "call_1" || items[4]["output"] != "a.txt" {
		t.Fatalf("input[4] = %#v, want the tool result", items[4])
	}
	assertResponsesReasoningItem(t, items[5], "rs_answer", "enc_rs_answer")
	if items[6]["role"] != "assistant" || items[6]["content"] != "Final answer of turn one" {
		t.Fatalf("input[6] = %#v, want the previous answer's text", items[6])
	}
	if items[7]["role"] != "user" {
		t.Fatalf("input[7] = %#v, want the second user message", items[7])
	}
}

// Encrypted reasoning items belong to the model that produced them, so another
// model gets the text and the calls only — never the reasoning.
func TestResponsesHistoryToAnotherModelKeepsTextAndCalls(t *testing.T) {
	call := llm.AssistantMessage([]llm.ContentPart{llm.Text("I will run ls")}, llm.ToolCall{
		ID:       "call_1",
		Type:     llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "shell", Arguments: `{"cmd":"ls"}`},
	})
	call.Name, call.ReasoningModel = responsesReasoningCarry("rs_call"), "gpt-other"
	answer := llm.AssistantMessage([]llm.ContentPart{llm.Text("Final answer of turn one")})
	answer.Name, answer.ReasoningModel = responsesReasoningCarry("rs_answer"), "gpt-other"

	items := responsesProjectedInput(t, []llm.Message{
		llm.UserMessage(llm.Text("turn one")),
		call,
		llm.ToolResultMessage("call_1", llm.Text("a.txt")),
		answer,
		llm.UserMessage(llm.Text("turn two")),
	})
	if len(items) != 6 {
		t.Fatalf("input items = %d (%#v), want 6", len(items), items)
	}
	if items[1]["role"] != "assistant" || items[1]["content"] != "I will run ls" {
		t.Fatalf("input[1] = %#v, want the tool step's text", items[1])
	}
	if items[2]["type"] != "function_call" || items[2]["call_id"] != "call_1" {
		t.Fatalf("input[2] = %#v, want the tool step's call", items[2])
	}
	if items[3]["type"] != "function_call_output" {
		t.Fatalf("input[3] = %#v, want the tool result", items[3])
	}
	if items[4]["role"] != "assistant" || items[4]["content"] != "Final answer of turn one" {
		t.Fatalf("input[4] = %#v, want the previous answer's text", items[4])
	}
	if items[5]["role"] != "user" {
		t.Fatalf("input[5] = %#v, want the second user message", items[5])
	}
}

// The thinking fence is a display form of the reasoning, not an answer: the
// same model already gets the reasoning items, and another model must never be
// handed this model's reasoning as text.
func TestResponsesReasoningOnlyMessageNeverSendsItsFence(t *testing.T) {
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(llm.ThinkingFence("why"))})
	msg.Name, msg.ReasoningModel = responsesReasoningCarry("rs_1"), "gpt-test"

	items := responsesProjectedInput(t, []llm.Message{llm.UserMessage(llm.Text("hi")), msg})
	if len(items) != 2 {
		t.Fatalf("own model input items = %d (%#v), want the user message and the reasoning item", len(items), items)
	}
	assertResponsesReasoningItem(t, items[1], "rs_1", "enc_rs_1")

	msg.ReasoningModel = "gpt-other"
	items = responsesProjectedInput(t, []llm.Message{llm.UserMessage(llm.Text("hi")), msg})
	if len(items) != 1 || items[0]["role"] != "user" {
		t.Fatalf("another model input items = %#v, want only the user message", items)
	}
}

// A history with no carry at all projects byte for byte as it did before the
// fix, so no existing session's prompt prefix shifts and its cache survives.
// The expectation below is written from the old rule by hand.
func TestResponsesPlainHistoryProjectionIsUnchanged(t *testing.T) {
	plain := llm.AssistantMessage([]llm.ContentPart{llm.Text("line one"), llm.Text("line two")})
	call := llm.AssistantMessage(nil, llm.ToolCall{
		ID:       "call_1",
		Type:     llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "shell", Arguments: `{"cmd":"ls"}`},
	})
	items := responsesProjectedInput(t, []llm.Message{
		llm.UserMessage(llm.Text("turn one")),
		plain,
		call,
		llm.ToolResultMessage("call_1", llm.Text("a.txt")),
		llm.UserMessage(llm.Text("turn two")),
	})
	got, err := json.Marshal(items)
	if err != nil {
		t.Fatalf("marshal input: %v", err)
	}
	const want = `[{"content":[{"text":"turn one","type":"input_text"}],"role":"user"},{"content":"line one\nline two","role":"assistant"},{"arguments":"{\"cmd\":\"ls\"}","call_id":"call_1","name":"shell","type":"function_call"},{"call_id":"call_1","output":"a.txt","type":"function_call_output"},{"content":[{"text":"turn two","type":"input_text"}],"role":"user"}]`
	if string(got) != want {
		t.Fatalf("plain history projection = %s\nwant (old rule)                 %s", got, want)
	}
}

// A message with text and calls but no reasoning used to send the calls only
// and drop its text, which is the shape of every tool step the model writes
// while explaining itself.
func TestResponsesAssistantTextAndCallsWithoutReasoning(t *testing.T) {
	call := llm.AssistantMessage([]llm.ContentPart{llm.Text("I will run ls")}, llm.ToolCall{
		ID:       "call_1",
		Type:     llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "shell", Arguments: `{"cmd":"ls"}`},
	})
	items := responsesProjectedInput(t, []llm.Message{
		llm.UserMessage(llm.Text("hi")),
		call,
		llm.ToolResultMessage("call_1", llm.Text("a.txt")),
	})
	if len(items) != 4 {
		t.Fatalf("input items = %d (%#v), want 4", len(items), items)
	}
	if items[1]["role"] != "assistant" || items[1]["content"] != "I will run ls" {
		t.Fatalf("input[1] = %#v, want the text before the call", items[1])
	}
	if items[2]["type"] != "function_call" || items[2]["call_id"] != "call_1" {
		t.Fatalf("input[2] = %#v, want the call after the text", items[2])
	}
	if items[3]["type"] != "function_call_output" {
		t.Fatalf("input[3] = %#v, want the tool result", items[3])
	}
}

// Every request sets Store false, so the service keeps nothing to resolve an
// item's id and summary against: an item without encrypted content cannot be
// replayed and would make the whole request fail.
func TestResponsesNeverReplaysReasoningWithoutEncryptedContent(t *testing.T) {
	msg := llm.AssistantMessage(nil)
	msg.Name = llm.Encode([]llm.Item{
		{ID: "rs_a", Summary: []string{"x"}},
		{ID: "rs_b", Summary: []string{"y"}, EncryptedContent: "enc_b"},
	})
	msg.ReasoningModel = "gpt-test"

	items := responsesProjectedInput(t, []llm.Message{llm.UserMessage(llm.Text("hi")), msg})
	if len(items) != 2 {
		t.Fatalf("input items = %d (%#v), want the user message and rs_b only", len(items), items)
	}
	assertResponsesReasoningItem(t, items[1], "rs_b", "enc_b")
}

// A response may answer in several message items, each with several text
// segments, and the streamed path appends every delta it receives. The unary
// path must read the same answer, so the interface replay shows all of it.
func TestResponsesSyncKeepsEveryTextSegment(t *testing.T) {
	const body = `{"id":"resp_1","object":"response","status":"completed","model":"gpt-test","output":[{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"thinking"}]},{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"A"},{"type":"refusal","text":"R"},{"type":"output_text","text":"B"}]},{"type":"message","id":"msg_2","role":"assistant","content":[{"type":"output_text","text":"C"}]}],"usage":{"input_tokens":1,"output_tokens":1}}`
	testLLM := newTestOpenAIResponsesLLMWithStream(t, true, func(*http.Request) (*http.Response, error) {
		return jsonResponseBody(body), nil
	})
	var deltas []string
	ctx := llm.WithNonStreamingRequest(llm.WithStreamSink(context.Background(), &llm.StreamSink{
		OnDelta: func(text string) { deltas = append(deltas, text) },
	}))
	res, err := testLLM.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if got := res.Message.TextContent(); got != "ABC" {
		t.Fatalf("message text = %q, want ABC", got)
	}
	if got := strings.Join(deltas, ""); got != "ABC" {
		t.Fatalf("replayed text = %q, want ABC", got)
	}
}

// The terminal frames are the fallback for a stream that carried no text
// delta at all. They must read the same answer the deltas would have.
func TestResponsesStreamingFallbackKeepsEveryTextSegment(t *testing.T) {
	const output = `[{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"A"}]},{"type":"message","id":"msg_2","role":"assistant","content":[{"type":"output_text","text":"BC"}]}]`
	for name, frame := range map[string]string{
		"completed":  `data: {"type":"response.completed","response":{"id":"resp_1","object":"response","status":"completed","output":` + output + `,"usage":{"input_tokens":1,"output_tokens":1}}}` + "\n\n",
		"incomplete": `data: {"type":"response.incomplete","response":{"id":"resp_1","object":"response","status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":` + output + `,"usage":{"input_tokens":1,"output_tokens":1}}}` + "\n\n",
	} {
		t.Run(name, func(t *testing.T) {
			testLLM := newTestOpenAIResponsesLLM(t, func(*http.Request) (*http.Response, error) {
				return sseResponse(frame), nil
			})
			res, err := testLLM.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
			if err != nil {
				t.Fatalf("Execute failed: %v", err)
			}
			if got := res.Message.TextContent(); got != "ABC" {
				t.Fatalf("message text = %q, want ABC", got)
			}
		})
	}
}

// One response must read the same however it arrived: the deltas the stream
// appends and the segments the unary body lists are joined the same way.
func TestResponsesStreamingAndSyncReadTheSameText(t *testing.T) {
	const output = `[{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"A"},{"type":"output_text","text":"B"}]},{"type":"message","id":"msg_2","role":"assistant","content":[{"type":"output_text","text":"C"}]}]`
	streamBody := strings.Join([]string{
		`data: {"type":"response.output_text.delta","delta":"A"}`,
		"",
		`data: {"type":"response.output_text.delta","delta":"B"}`,
		"",
		`data: {"type":"response.output_text.delta","delta":"C"}`,
		"",
		`data: {"type":"response.completed","response":{"id":"resp_1","object":"response","status":"completed","output":` + output + `,"usage":{"input_tokens":1,"output_tokens":1}}}`,
		"",
	}, "\n")
	streamLLM := newTestOpenAIResponsesLLM(t, func(*http.Request) (*http.Response, error) {
		return sseResponse(streamBody), nil
	})
	streamed, err := streamLLM.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("streaming Execute failed: %v", err)
	}

	syncBody := `{"id":"resp_1","object":"response","status":"completed","model":"gpt-test","output":` + output + `,"usage":{"input_tokens":1,"output_tokens":1}}`
	syncLLM := newTestOpenAIResponsesLLMWithStream(t, false, func(*http.Request) (*http.Response, error) {
		return jsonResponseBody(syncBody), nil
	})
	sync, err := syncLLM.Execute(context.Background(), []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil)
	if err != nil {
		t.Fatalf("unary Execute failed: %v", err)
	}

	if got := streamed.Message.TextContent(); got != "ABC" {
		t.Fatalf("streamed text = %q, want ABC", got)
	}
	if got, want := sync.Message.TextContent(), streamed.Message.TextContent(); got != want {
		t.Fatalf("unary text = %q, streamed text = %q, want the same", got, want)
	}
}

// A reply's reasoning has to reach the sink while it streams: a reasoning item
// is complete at its done frame, where the encrypted content arrives, and the
// call that follows starts a provisional message, so the carry must be there
// first. The added frame carries no encrypted content this model can replay.
func TestResponsesStreamHandsOverReasoningItemsWhenDone(t *testing.T) {
	body := strings.Join([]string{
		`data: {"type":"response.output_item.added","item":{"id":"rs_1","type":"reasoning","encrypted_content":"enc_added","summary":[]},"output_index":0,"sequence_number":1}`,
		"",
		`data: {"type":"response.reasoning_summary_text.delta","delta":"Need another pass.","item_id":"rs_1","output_index":0,"summary_index":0,"sequence_number":2}`,
		"",
		`data: {"type":"response.output_item.done","item":{"id":"rs_1","type":"reasoning","encrypted_content":"enc_done","summary":[{"type":"summary_text","text":"Need another pass."}],"status":"completed"},"output_index":0,"sequence_number":3}`,
		"",
		`data: {"type":"response.output_item.added","item":{"id":"fc_1","type":"function_call","status":"in_progress","arguments":"","call_id":"call_1","name":"lookup"},"output_index":1}`,
		"",
		`data: {"type":"response.function_call_arguments.done","item_id":"fc_1","arguments":"{\"q\":\"x\"}"}`,
		"",
		`data: {"type":"response.output_item.done","item":{"id":"fc_1","type":"function_call","status":"completed","arguments":"{\"q\":\"x\"}","call_id":"call_1","name":"lookup"},"output_index":2}`,
		"",
		`data: {"type":"response.completed","response":{"id":"resp_test","status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":5}}}`,
		"",
	}, "\n")
	testLLM := newTestOpenAIResponsesLLM(t, func(req *http.Request) (*http.Response, error) {
		return sseResponse(body), nil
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
		OnToolCallReady: func(llm.ToolCall) { order = append(order, "ready") },
	})
	result, err := testLLM.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("test"))}, nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if want := []string{"carry", "ready"}; !reflect.DeepEqual(order, want) {
		t.Fatalf("callback order = %v, want %v", order, want)
	}
	if len(carries) != 1 {
		t.Fatalf("carries = %d, want exactly 1: only the done item is complete", len(carries))
	}
	payload, ok := llm.Decode(carries[0])
	if !ok {
		t.Fatalf("handed-over carry is not a Responses payload: %q", carries[0])
	}
	if len(payload.Items) != 1 || payload.Items[0].EncryptedContent != "enc_done" {
		t.Fatalf("handed-over items = %#v, want the done item with its encrypted content", payload.Items)
	}
	// The streamed carry is the one the finished reply holds: one format, so a
	// provisional message and this reply replay the same reasoning.
	if carries[0] != result.Message.Name {
		t.Fatalf("finished reply carry = %q, want the streamed one %q", result.Message.Name, carries[0])
	}
	if carryModel != result.Message.ReasoningModel {
		t.Fatalf("carry model = %q, want the reply's own %q", carryModel, result.Message.ReasoningModel)
	}
}

// The non-streaming path replays a whole response at once, so its reasoning is
// complete before the first replayed callback: the carry has to be handed over
// ahead of the replay, whose tool call starts a provisional message.
func TestResponsesUnaryHandsOverCarryBeforeReplay(t *testing.T) {
	const body = `{"id":"resp_1","object":"response","status":"completed","model":"gpt-test","output":[{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"thinking"}],"encrypted_content":"enc_sync"},{"type":"function_call","id":"fc_1","status":"completed","arguments":"{\"q\":\"x\"}","call_id":"call_1","name":"lookup"}],"usage":{"input_tokens":1,"output_tokens":1}}`
	testLLM := newTestOpenAIResponsesLLMWithStream(t, true, func(*http.Request) (*http.Response, error) {
		return jsonResponseBody(body), nil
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
	if _, err := testLLM.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if want := []string{"carry", "ready"}; !reflect.DeepEqual(order, want) {
		t.Fatalf("callback order = %v, want %v", order, want)
	}
	payload, ok := llm.Decode(carry)
	if !ok || len(payload.Items) != 1 || payload.Items[0].EncryptedContent != "enc_sync" {
		t.Fatalf("handed-over carry = %q (ok=%v), want the reply's reasoning item", carry, ok)
	}
}

// responsesReasoningRefusal answers the way an endpoint that cannot resolve a
// replayed reasoning item does: a status and a message naming the item.
func responsesReasoningRefusal(status int, message string) *http.Response {
	payload, _ := json.Marshal(map[string]any{"error": map[string]any{
		"message": message,
		"type":    "invalid_request_error",
	}})
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(payload)),
	}
}

// responsesRequestReplaysReasoning reports whether a captured request body
// sends reasoning items back to the model.
func responsesRequestReplaysReasoning(body map[string]any) bool {
	input, _ := body["input"].([]any)
	for _, item := range input {
		entry, _ := item.(map[string]any)
		if entry["type"] == "reasoning" {
			return true
		}
	}
	return false
}

// An encrypted reasoning item that the endpoint no longer accepts — another
// account, an endpoint that never stored it — fails every request of the
// conversation, because the same item goes back each time. The refusal buys one
// resend without it, and the sink's end still fires once.
func TestResponsesResendsWithoutReasoningWhenRefused(t *testing.T) {
	t.Parallel()

	var (
		requests int
		bodies   []map[string]any
	)
	client := newTestOpenAIResponsesLLMWithStream(t, false, func(req *http.Request) (*http.Response, error) {
		payload, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		var body map[string]any
		if err := json.Unmarshal(payload, &body); err != nil {
			return nil, err
		}
		requests++
		bodies = append(bodies, body)
		if responsesRequestReplaysReasoning(body) {
			return responsesReasoningRefusal(http.StatusNotFound, "Item with id 'rs_prev' not found"), nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     http.StatusText(http.StatusOK),
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(syncResponsesBody("ok"))),
		}, nil
	})

	carry := llm.Encode([]llm.Item{{ID: "rs_prev", Summary: []string{"step one"}, EncryptedContent: "enc_prev"}})
	earlier := llm.Message{Role: llm.RoleAssistant, Parts: []llm.ContentPart{llm.Text("reading it")}, Name: carry, ReasoningModel: "gpt-test"}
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
	if responsesRequestReplaysReasoning(bodies[1]) {
		t.Fatalf("resend still sent reasoning items: %#v", bodies[1]["input"])
	}
	input, _ := bodies[1]["input"].([]any)
	if len(input) != len(history) {
		t.Fatalf("resend sent %d input items, want the conversation's %d", len(input), len(history))
	}
	if ends != 1 {
		t.Fatalf("OnEnd calls = %d, want 1: one Execute is one reply", ends)
	}
}

// Only a refusal of the replayed reasoning buys a resend: any other failure, and
// a reasoning-shaped failure on a request that replayed no reasoning, is the
// provider's answer as it stands.
func TestResponsesDoesNotResendUnrelatedFailures(t *testing.T) {
	t.Parallel()

	carry := llm.Encode([]llm.Item{{ID: "rs_prev", EncryptedContent: "enc_prev"}})
	earlier := llm.Message{Role: llm.RoleAssistant, Parts: []llm.ContentPart{llm.Text("reading it")}, Name: carry, ReasoningModel: "gpt-test"}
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
			response: responsesReasoningRefusal(http.StatusBadRequest, "unknown parameter: temperature"),
		},
		{
			name:     "a reasoning 404 on a request that replayed none",
			messages: withoutReasoning,
			response: responsesReasoningRefusal(http.StatusNotFound, "Item with id 'rs_prev' not found"),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			requests := 0
			client := newTestOpenAIResponsesLLMWithStream(t, false, func(*http.Request) (*http.Response, error) {
				requests++
				return tc.response, nil
			})
			_, err := client.Execute(context.Background(), tc.messages, nil)
			if err == nil {
				t.Fatal("Execute succeeded, want the provider's error")
			}
			if requests != 1 {
				t.Fatalf("requests = %d, want 1: this failure is not the reasoning's", requests)
			}
		})
	}
}

// A PDF is the Responses API's own `input_file` item: the bytes as a data URL
// and the name the model can read. Audio and video have no input item at all,
// so they are refused instead of being sent as an image.
func TestResponsesUserContentCarriesAPDFNatively(t *testing.T) {
	content, err := openAIResponsesUserContent([]llm.ContentPart{
		llm.Text("read this"),
		llm.FileBase64("demo.pdf", "application/pdf", "JVBERi0xLjcK"),
	})
	if err != nil {
		t.Fatalf("openAIResponsesUserContent: %v", err)
	}
	raw, err := json.Marshal(content)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	got := string(raw)
	for _, want := range []string{`"type":"input_file"`, `"file_data":"data:application/pdf;base64,JVBERi0xLjcK"`, `"filename":"demo.pdf"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("content = %s, want it to carry %s", got, want)
		}
	}
}

func TestResponsesUserContentRefusesNonPDFFiles(t *testing.T) {
	for _, mime := range []string{"audio/mpeg", "video/mp4"} {
		if _, err := openAIResponsesUserContent([]llm.ContentPart{llm.FileBase64("clip", mime, "AAAA")}); err == nil {
			t.Fatalf("%s must be refused: the Responses API has no input item for it", mime)
		}
	}
}

func TestResponsesRequestClipsMaxOutputTokensToRequestBound(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\",\"sequence_number\":1}\n\n")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_test\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}}\n\n")
	}))
	defer server.Close()

	client := NewResponsesLLMWithCache("sk-test", server.URL+"/v1", "gpt-test", 384_000, []byte(`{"max_output_tokens":999999}`), false)
	ctx := llm.WithRequestMaxTokens(context.Background(), 12_345)
	if _, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got := body["max_output_tokens"]; got != float64(12_345) {
		t.Fatalf("wire max_output_tokens = %#v, want the 12345 request bound", got)
	}
}
