package anthropic

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// The request's max_tokens takes the smaller of the configured cap and the
// context bound, and a continuation round shrinks it by the tokens the earlier
// round added to the conversation.
func TestAnthropicRequestClipsMaxTokensAndContinuationGrowth(t *testing.T) {
	responses := []string{
		`{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"Half "}],"stop_reason":"max_tokens","stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":200,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}}`,
		`{"id":"msg_2","type":"message","role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"there."}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":20,"output_tokens":3,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}}`,
	}
	var mu sync.Mutex
	var maxTokens []int
	next := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		i := next
		next++
		if v, ok := body["max_tokens"].(float64); ok {
			maxTokens = append(maxTokens, int(v))
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, responses[i])
	}))
	defer server.Close()

	client := NewAgentLLM("test-key", server.URL, "claude-opus-4-6", 384_000)
	ctx := llm.WithNonStreamingRequest(llm.WithRequestMaxTokens(context.Background(), 1000))
	if _, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(maxTokens) != 2 {
		t.Fatalf("requests = %d, want 2", len(maxTokens))
	}
	if maxTokens[0] != 1000 {
		t.Fatalf("round 1 max_tokens = %d, want the 1000 request bound", maxTokens[0])
	}
	wantSecond := 1000 - (&llm.OutputLimitRecovery{}).GrowthTokens(200)
	if maxTokens[1] != wantSecond {
		t.Fatalf("round 2 max_tokens = %d, want %d", maxTokens[1], wantSecond)
	}
}
