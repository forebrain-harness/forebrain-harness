package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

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
