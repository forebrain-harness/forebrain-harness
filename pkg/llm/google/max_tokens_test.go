package google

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

// The request's maxOutputTokens takes the smaller of the configured cap and
// the context bound, and a continuation round shrinks it by the tokens the
// earlier round added to the conversation.
func TestGoogleRequestClipsMaxOutputTokensAndContinuationGrowth(t *testing.T) {
	responses := []string{
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"Half "}]},"finishReason":"MAX_TOKENS"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":200}}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"there."}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":3}}`,
	}
	var mu sync.Mutex
	var maxOutput []int64
	next := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			GenerationConfig struct {
				MaxOutputTokens int64 `json:"maxOutputTokens"`
			} `json:"generationConfig"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		i := next
		next++
		maxOutput = append(maxOutput, body.GenerationConfig.MaxOutputTokens)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, responses[i])
	}))
	defer server.Close()

	client := NewAgentLLM("test-key", server.URL, "gemini-3.5-pro", 384_000, nil)
	ctx := llm.WithNonStreamingRequest(llm.WithRequestMaxTokens(context.Background(), 1000))
	if _, err := client.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("hi"))}, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(maxOutput) != 2 {
		t.Fatalf("requests = %d, want 2", len(maxOutput))
	}
	if maxOutput[0] != 1000 {
		t.Fatalf("round 1 maxOutputTokens = %d, want the 1000 request bound", maxOutput[0])
	}
	wantSecond := int64(1000 - (&llm.OutputLimitRecovery{}).GrowthTokens(200))
	if maxOutput[1] != wantSecond {
		t.Fatalf("round 2 maxOutputTokens = %d, want %d", maxOutput[1], wantSecond)
	}
}
