// transport_test.go drives the chat transport against a synthetic gateway that
// answers the gateway's SSE envelope frames, with a temp-dir home and the
// proxy transport pointed at the test server — no QoQo install, no pool card
// and no real network are touched.
package qoqo

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
)

// sseEvents reads an SSE body the way the official stream parser does: an
// event is dispatched on the blank line that closes it. A stream that appends
// only "\n" after each data line holds no events at all.
func sseEvents(t *testing.T, raw []byte) []string {
	t.Helper()
	if !strings.HasSuffix(string(raw), "\n\n") {
		t.Fatalf("stream does not end with the blank line that closes its last event:\n%q", raw)
	}
	var events []string
	for _, event := range strings.Split(strings.TrimSuffix(string(raw), "\n\n"), "\n\n") {
		if !strings.HasPrefix(event, "data: ") {
			t.Fatalf("event %q is not a data event:\n%q", event, raw)
		}
		events = append(events, strings.TrimPrefix(event, "data: "))
	}
	return events
}

// sseFrame wraps one OpenAI chunk the way the gateway does.
func sseFrame(t *testing.T, chunk string) string {
	t.Helper()
	envelope, err := json.Marshal(map[string]any{
		"headers":         map[string][]string{"Content-Type": {"application/json"}},
		"body":            chunk,
		"statusCodeValue": 200,
		"statusCode":      "OK",
	})
	if err != nil {
		t.Fatal(err)
	}
	return "data: " + string(envelope) + "\n\n"
}

// qoqoChatRequest builds the Chat Completions request the compat client would
// hand the transport.
func qoqoChatRequest(body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "https://qoqo.example/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestTransportRewritesToRemoteChatAskAndUnwrapsSSE(t *testing.T) {
	t.Cleanup(func() { installBuiltinModels(staticQoQoModels()) })
	installBuiltinModels(staticQoQoModels())
	home := t.TempDir()
	storedSignIn(t, nil, home)
	identity := LoadOrCreateMachineIdentity(home)

	var gotAsk remoteChatAsk
	var gotHeaders http.Header
	var gotBodyRaw []byte
	var gotQuery string
	withGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/algo/api/v2/service/pro/sse/agent_chat_generation" {
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		gotQuery = r.URL.RawQuery
		gotHeaders = r.Header.Clone()
		gotBodyRaw, _ = io.ReadAll(r.Body)
		// The chat body is the RemoteChatAsk itself: the api.qoder.sh endpoint
		// reads plain JSON, and an Encode=1 envelope is what the retired
		// openapi endpoint answered with a canned 504.
		if err := json.Unmarshal(gotBodyRaw, &gotAsk); err != nil {
			t.Errorf("the RemoteChatAsk does not parse: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		write := func(s string) { _, _ = w.Write([]byte(s)); flusher.Flush() }
		// A keep-alive the client must drop…
		write("data: [NOT_EXCEED_QUOTA]\n\n")
		// …reasoning…
		write(sseFrame(t, `{"id":"c1","created":1700000000,"model":"qmodel_38max","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"checking the forecast"}}]}`))
		// …content in two parts…
		write(sseFrame(t, `{"id":"c1","model":"qmodel_38max","choices":[{"index":0,"delta":{"content":"It is sunny"}}]}`))
		write(sseFrame(t, `{"id":"c1","model":"qmodel_38max","choices":[{"index":0,"delta":{"content":" in Paris."}}]}`))
		// …a tool call…
		write(sseFrame(t, `{"id":"c1","model":"qmodel_38max","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]}}]}`))
		write(sseFrame(t, `{"id":"c1","model":"qmodel_38max","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":12,"completion_tokens":7,"total_tokens":19}}`))
		write("data: [DONE]\n\n")
	}))

	transport := &Transport{Home: home}
	resp, err := transport.RoundTrip(qoqoChatRequest(`{"model":"qmodel_38max","stream":true,"messages":[{"role":"system","content":"be brief"},{"role":"user","content":"weather in Paris?"}]}`))
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	events := sseEvents(t, raw)
	if len(events) != 6 {
		t.Fatalf("stream carried %d events, want 6:\n%s", len(events), raw)
	}
	for i, chunk := range events[:len(events)-1] {
		if strings.Contains(chunk, "statusCodeValue") {
			t.Fatalf("event %d still carries the gateway envelope: %s", i, chunk)
		}
		var parsed map[string]json.RawMessage
		if err := json.Unmarshal([]byte(chunk), &parsed); err != nil {
			t.Fatalf("event %d is not an OpenAI chunk: %v (%s)", i, err, chunk)
		}
		if _, ok := parsed["choices"]; !ok {
			t.Fatalf("event %d carries no choices: %s", i, chunk)
		}
	}
	if events[len(events)-1] != "[DONE]" {
		t.Fatalf("stream did not end with [DONE]: %q", events[len(events)-1])
	}

	if auth := gotHeaders.Get("Authorization"); !strings.HasPrefix(auth, "Bearer COSY.") {
		t.Fatalf("Authorization = %q, want Bearer COSY.", auth)
	}
	b64, sig, ok := strings.Cut(strings.TrimPrefix(gotHeaders.Get("Authorization"), "Bearer COSY."), ".")
	if !ok {
		t.Fatalf("Authorization = %q, want two COSY parts", gotHeaders.Get("Authorization"))
	}
	if want := signPreimageMD5(b64, gotHeaders.Get("Cosy-Key"), gotHeaders.Get("Cosy-Date"), string(gotBodyRaw), inferSignPath); sig != want {
		t.Fatalf("COSY signature = %q, want %q", sig, want)
	}
	if gotHeaders.Get("X-Model-Key") != "qmodel_38max" || gotHeaders.Get("X-Model-Source") != "system" {
		t.Fatalf("model headers = %q %q", gotHeaders.Get("X-Model-Key"), gotHeaders.Get("X-Model-Source"))
	}
	if gotHeaders.Get("Cosy-User") != identity.MachineID || gotHeaders.Get("Cosy-MachineId") != identity.MachineID {
		t.Fatalf("identity headers = user %q machine %q, want %q", gotHeaders.Get("Cosy-User"), gotHeaders.Get("Cosy-MachineId"), identity.MachineID)
	}
	if gotHeaders.Get("Cosy-Version") != CosyVersion || gotHeaders.Get("User-Agent") != UserAgent {
		t.Fatalf("client headers = %q %q", gotHeaders.Get("Cosy-Version"), gotHeaders.Get("User-Agent"))
	}
	if gotHeaders.Get("Cosy-Key") == "" || gotHeaders.Get("Cosy-Date") == "" {
		t.Fatalf("COSY key/date headers are missing: key=%q date=%q", gotHeaders.Get("Cosy-Key"), gotHeaders.Get("Cosy-Date"))
	}
	if gotQuery != "" {
		t.Fatalf("query = %q, want none: the chat call carries no query string", gotQuery)
	}
	if got := gotHeaders.Get("X-Qoder-Region"); got != RegionGlobal {
		t.Fatalf("X-Qoder-Region = %q, want %q: api.qoder.sh answers 404 Region Not Found without it", got, RegionGlobal)
	}
	if !gotAsk.Stream || gotAsk.SessionType != "qoderclicn" || gotAsk.ChatTask != "FREE_INPUT" {
		t.Fatalf("ask = stream:%v session_type:%q chat_task:%q", gotAsk.Stream, gotAsk.SessionType, gotAsk.ChatTask)
	}
	if gotAsk.ModelConfig.Key != "qmodel_38max" || gotAsk.ModelConfig.MaxInputTokens != 180000 {
		t.Fatalf("model_config = %+v", gotAsk.ModelConfig)
	}
	if gotAsk.Parameters.ContextLength != 1_000_000 || gotAsk.Parameters.MaxTokens != defaultMaxOutputTokens {
		t.Fatalf("parameters = %+v", gotAsk.Parameters)
	}
	if gotAsk.System != "be brief" || gotAsk.ChatContext.Text != "weather in Paris?" {
		t.Fatalf("system/context = %q / %q", gotAsk.System, gotAsk.ChatContext.Text)
	}
}

func TestTransportFoldsTheStreamForANonStreamingRequest(t *testing.T) {
	home := t.TempDir()
	storedSignIn(t, nil, home)
	withGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		write := func(s string) { _, _ = w.Write([]byte(s)); flusher.Flush() }
		write(sseFrame(t, `{"id":"c1","created":1700000000,"model":"qmodel_38max","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"checking the forecast"}}]}`))
		write(sseFrame(t, `{"id":"c1","model":"qmodel_38max","choices":[{"index":0,"delta":{"content":"It is sunny"}}]}`))
		write(sseFrame(t, `{"id":"c1","model":"qmodel_38max","choices":[{"index":0,"delta":{"content":" in Paris."}}]}`))
		write(sseFrame(t, `{"id":"c1","model":"qmodel_38max","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":"}}]}}]}`))
		write(sseFrame(t, `{"id":"c1","model":"qmodel_38max","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Paris\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":12,"completion_tokens":7,"total_tokens":19}}`))
		write("data: [DONE]\n\n")
	}))

	transport := &Transport{Home: home}
	resp, err := transport.RoundTrip(qoqoChatRequest(`{"model":"qmodel_38max","stream":false,"messages":[{"role":"user","content":"weather in Paris?"}]}`))
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	var completion assembledCompletion
	if err := json.NewDecoder(resp.Body).Decode(&completion); err != nil {
		t.Fatalf("decode the completion: %v", err)
	}
	if completion.ID != "c1" || completion.Object != "chat.completion" || completion.Model != "qmodel_38max" || completion.Created != 1700000000 {
		t.Fatalf("completion = %+v", completion)
	}
	if len(completion.Choices) != 1 {
		t.Fatalf("choices = %+v", completion.Choices)
	}
	choice := completion.Choices[0]
	if choice.Message.Role != "assistant" || choice.Message.Content != "It is sunny in Paris." {
		t.Fatalf("message = %+v", choice.Message)
	}
	if choice.Message.ReasoningContent != "checking the forecast" || choice.FinishReason != "tool_calls" {
		t.Fatalf("message reasoning/finish = %+v / %q", choice.Message, choice.FinishReason)
	}
	if len(choice.Message.ToolCalls) != 1 {
		t.Fatalf("tool calls = %+v", choice.Message.ToolCalls)
	}
	call := choice.Message.ToolCalls[0]
	if call.ID != "call_1" || call.Type != "function" || call.Function.Name != "get_weather" || call.Function.Arguments != `{"city":"Paris"}` {
		t.Fatalf("tool call = %+v", call)
	}
	if !strings.Contains(string(completion.Usage), `"total_tokens":19`) {
		t.Fatalf("usage = %s", completion.Usage)
	}
}

func TestTransportGivesToolOnlyAssistantTurnAContentString(t *testing.T) {
	home := t.TempDir()
	storedSignIn(t, nil, home)
	var gotMessages []map[string]json.RawMessage
	var gotTools json.RawMessage
	withGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		plain, err := DecodePayload(string(raw))
		if err != nil {
			t.Errorf("decode payload: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var ask remoteChatAsk
		if err := json.Unmarshal(plain, &ask); err != nil {
			t.Errorf("decode ask: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := json.Unmarshal(ask.Messages, &gotMessages); err != nil {
			t.Errorf("decode messages: %v", err)
		}
		gotTools = ask.Tools
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseFrame(t, `{"id":"c1","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`)))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))

	request := `{"model":"auto","stream":true,"messages":[
		{"role":"user","content":"weather?"},
		{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]},
		{"role":"assistant","content":null,"tool_calls":[{"id":"call_2","type":"function","function":{"name":"get_weather","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"call_1","content":"sunny"}
	],"tools":[{"type":"function","function":{"name":"get_weather","parameters":{"type":"object"}}}]}`
	transport := &Transport{Home: home}
	resp, err := transport.RoundTrip(qoqoChatRequest(request))
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	if len(gotMessages) != 4 {
		t.Fatalf("messages = %d, want 4", len(gotMessages))
	}
	for _, index := range []int{1, 2} {
		raw, ok := gotMessages[index]["content"]
		if !ok {
			t.Fatalf("assistant message %d carries no content", index)
		}
		var content string
		if err := json.Unmarshal(raw, &content); err != nil {
			t.Fatalf("assistant message %d content = %s, want an empty string: %v", index, raw, err)
		}
		if content != "" {
			t.Fatalf("assistant message %d content = %q, want empty", index, content)
		}
	}
	if got := string(gotMessages[0]["content"]); got != `"weather?"` {
		t.Fatalf("user content = %s, want the original bytes", got)
	}
	if !strings.Contains(string(gotTools), "get_weather") {
		t.Fatalf("tools = %s", gotTools)
	}
}

func TestTransportRefusalIsTypedAndDoesNotLeak(t *testing.T) {
	home := t.TempDir()
	storedSignIn(t, nil, home)
	var calls int32
	withGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"should-not-leak pool card detail"}}`))
	}))

	transport := &Transport{Home: home}
	resp, err := transport.RoundTrip(qoqoChatRequest(`{"model":"auto","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	if resp != nil {
		_ = resp.Body.Close()
		t.Fatal("a refused request returned a response")
	}
	if err == nil {
		t.Fatal("a refused request must fail")
	}
	var apiErr *llm.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v (%T), want *llm.APIError", err, err)
	}
	if apiErr.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", apiErr.StatusCode)
	}
	if strings.Contains(err.Error(), "should-not-leak") {
		t.Fatalf("the refused response body leaked into the error: %v", err)
	}
	if !strings.Contains(apiErr.Message, "号池") {
		t.Fatalf("error message = %q, want the pool-card wording", apiErr.Message)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("the gateway was called %d times, want 1 (no refresh retry)", got)
	}
}

func TestTransportWithoutASignInAsksToConnect(t *testing.T) {
	t.Setenv("QOQO_STATE", t.TempDir())
	home := t.TempDir()
	withGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the transport called the gateway without a sign-in: %s", r.URL.Path)
	}))
	transport := &Transport{Home: home}
	_, err := transport.RoundTrip(qoqoChatRequest(`{"model":"auto","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	if err == nil || !strings.Contains(err.Error(), "no QoQo sign-in is stored") {
		t.Fatalf("error = %v, want the no-sign-in message", err)
	}
}

// TestExecuteStreamsTheUnwrappedAnswerViaTheOfficialSDK drives one turn from
// the configured client down through the transport: the configured factory
// builds the compat LLM, whose stream parser (the official openai-go
// ssestream) only dispatches an event once its blank line arrives. A transport
// that closes each data line with a single newline therefore ends with
// "stream closed before any event" even though the chunks were written.
func TestExecuteStreamsTheUnwrappedAnswerViaTheOfficialSDK(t *testing.T) {
	t.Cleanup(func() { llm.SetBuiltinModels("qoqo", nil) })
	installBuiltinModels(staticQoQoModels())
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	storedSignIn(t, nil, home)

	withGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/algo/api/v2/service/pro/sse/agent_chat_generation" {
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		write := func(s string) { _, _ = w.Write([]byte(s)); flusher.Flush() }
		// A keep-alive the client must drop…
		write("data: [NOT_EXCEED_QUOTA]\n\n")
		// …reasoning…
		write(sseFrame(t, `{"id":"c1","created":1700000000,"model":"qmodel_38max","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"checking the forecast"}}]}`))
		// …content in two parts…
		write(sseFrame(t, `{"id":"c1","model":"qmodel_38max","choices":[{"index":0,"delta":{"content":"It is sunny"}}]}`))
		write(sseFrame(t, `{"id":"c1","model":"qmodel_38max","choices":[{"index":0,"delta":{"content":" in Paris."}}]}`))
		// …a tool call…
		write(sseFrame(t, `{"id":"c1","model":"qmodel_38max","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]}}]}`))
		write(sseFrame(t, `{"id":"c1","model":"qmodel_38max","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":12,"completion_tokens":7,"total_tokens":19}}`))
		write("data: [DONE]\n\n")
	}))

	client, err := run.NewLLMFromYAML(&run.LLMProviderYAML{Provider: "qoqo", Model: "qmodel_38max"})
	if err != nil {
		t.Fatalf("build the client: %v", err)
	}
	tool, err := llm.NewTool("get_weather", "Get the weather of a city",
		func(context.Context, struct {
			City string `json:"city"`
		}) (string, error) {
			return "", nil
		})
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.Execute(context.Background(), []llm.Message{
		llm.SystemMessage("You are precise."),
		llm.UserMessage(llm.Text("What is the weather in Paris?")),
	}, []*llm.Tool{tool})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.Message == nil || len(result.Message.Parts) == 0 {
		t.Fatalf("result message = %+v", result.Message)
	}
	if text := result.Message.Parts[0].Text; text != "It is sunny in Paris." {
		t.Fatalf("content = %q", text)
	}
	if len(result.Message.ToolCalls) != 1 || result.Message.ToolCalls[0].Function.Name != "get_weather" ||
		!strings.Contains(result.Message.ToolCalls[0].Function.Arguments, "Paris") {
		t.Fatalf("tool calls = %+v", result.Message.ToolCalls)
	}
	if result.Usage == nil || result.Usage.InputTokens != 12 || result.Usage.OutputTokens != 7 {
		t.Fatalf("usage = %+v", result.Usage)
	}
}
