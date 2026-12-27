package run

import (
	"context"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// runeCountEstimator counts one token per rune so a test can place a history
// at a chosen occupancy without megabyte-sized strings.
type runeCountEstimator struct{}

func (runeCountEstimator) Count(text string) int { return len([]rune(text)) }
func (runeCountEstimator) Name() string          { return "rune-count-test" }

type recordingBoundLLM struct {
	bounds []int
	has    []bool
	execs  [][]llm.Message
	errs   []error
}

func (r *recordingBoundLLM) Execute(ctx context.Context, messages []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	bound, ok := llm.RequestMaxTokens(ctx)
	r.bounds = append(r.bounds, bound)
	r.has = append(r.has, ok)
	r.execs = append(r.execs, append([]llm.Message(nil), messages...))
	if i := len(r.bounds) - 1; i < len(r.errs) && r.errs[i] != nil {
		return nil, r.errs[i]
	}
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("ok")})
	return &llm.Result{Message: &msg}, nil
}

func TestRecoverableLLMBoundsOutputToRemainingWindow(t *testing.T) {
	llm.ResetObservedForTest()
	t.Cleanup(llm.ResetObservedForTest)
	const provider, model, row = "deepseek", "deepseek-flash", "row-deepseek"
	t.Cleanup(llm.SetEstimatorForTest(provider, model, runeCountEstimator{}))

	inner := &recordingBoundLLM{}
	deps := &CompactChainDeps{
		AutoCompactPercent:  90,
		ConfigContextTokens: 1000,
		ActiveModel: func(context.Context) (string, string) {
			return provider, model
		},
		ActiveModelRow: func(context.Context) string { return row },
		ModelHit: func(context.Context) (llm.Hit, bool) {
			return llm.Hit{ContextWindow: 1000, DefaultMaxTokens: 384}, true
		},
	}
	rec := WrapRecoverableLLM(inner, nil, deps, 0, 0)
	ctx := context.Background()
	messages := []llm.Message{llm.UserMessage(llm.Text(strings.Repeat("x", 666)))}
	if _, err := rec.Execute(ctx, messages, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(inner.bounds) != 1 || !inner.has[0] {
		t.Fatalf("inner received bounds %v (present %v), want one bound", inner.bounds, inner.has)
	}
	occupancy := requestOccupancy(ctx, row, provider, model, nil, messages)
	want := llm.RequestOutputRoom(1000, occupancy)
	if inner.bounds[0] != want {
		t.Fatalf("request output bound = %d, want %d (window 1000 less occupancy %d and margin)", inner.bounds[0], want, occupancy)
	}
	if want >= 384 {
		t.Fatalf("bound = %d, want less than the configured 384 cap: the prompt leaves no room for it", want)
	}
}

// After a reactive compaction replaces the history, the retry must be bounded
// against the compacted request's room, not carry the failed request's small
// bound into the smaller conversation.
func TestRecoverableLLMRecomputesOutputBoundAfterReactiveCompaction(t *testing.T) {
	llm.ResetObservedForTest()
	t.Cleanup(llm.ResetObservedForTest)
	const provider, model, row = "deepseek", "deepseek-flash", "row-deepseek"
	t.Cleanup(llm.SetEstimatorForTest(provider, model, runeCountEstimator{}))

	inner := &recordingBoundLLM{errs: []error{
		&llm.APIError{StatusCode: 400, Code: "context_length_exceeded", Message: "This model's maximum context length is 1000 tokens. However, you requested 1050 tokens."},
		nil,
	}}
	compactions := 0
	deps := &CompactChainDeps{
		AutoCompactPercent:  90,
		ConfigContextTokens: 1000,
		ActiveModel: func(context.Context) (string, string) {
			return provider, model
		},
		ActiveModelRow: func(context.Context) string { return row },
		ModelHit: func(context.Context) (llm.Hit, bool) {
			return llm.Hit{ContextWindow: 1000, DefaultMaxTokens: 384}, true
		},
		TryCompact: func(_ context.Context, messages []llm.Message, _ []*llm.Tool, reactive bool, _ int) ([]llm.Message, bool, error) {
			compactions++
			if !reactive {
				t.Fatalf("TryCompact reactive = %v, want a reactive compaction", reactive)
			}
			return []llm.Message{llm.UserMessage(llm.Text("short"))}, true, nil
		},
	}
	rec := WrapRecoverableLLM(inner, nil, deps, 0, 0)
	ctx := context.Background()
	messages := []llm.Message{llm.UserMessage(llm.Text(strings.Repeat("x", 666)))}
	if _, err := rec.Execute(ctx, messages, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if compactions != 1 {
		t.Fatalf("compactions = %d, want 1", compactions)
	}
	if len(inner.bounds) != 2 || !inner.has[0] || !inner.has[1] {
		t.Fatalf("inner received bounds %v (present %v), want two bounded requests", inner.bounds, inner.has)
	}
	if inner.bounds[1] <= inner.bounds[0] {
		t.Fatalf("retry bound = %d, want more room than the failed request's %d", inner.bounds[1], inner.bounds[0])
	}
	if len(inner.execs[1]) != 1 || inner.execs[1][0].TextContent() != "short" {
		t.Fatalf("retry sent %v, want the compacted history", inner.execs[1])
	}
}

// The wrapper used by the summary chain, side questions and prompt suggestions
// bounds their requests the same way.
func TestRequestOutputRoomWrapperBoundsRequests(t *testing.T) {
	llm.ResetObservedForTest()
	t.Cleanup(llm.ResetObservedForTest)
	const provider, model, row = "deepseek", "deepseek-flash", "row-deepseek"
	t.Cleanup(llm.SetEstimatorForTest(provider, model, runeCountEstimator{}))

	inner := &recordingBoundLLM{}
	wrapped := wrapRequestOutputRoomLLM(inner, fixedOutputRoomScope(row, provider, model, 1000))
	ctx := context.Background()
	messages := []llm.Message{llm.UserMessage(llm.Text(strings.Repeat("x", 666)))}
	if _, err := wrapped.Execute(ctx, messages, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(inner.bounds) != 1 || !inner.has[0] {
		t.Fatalf("inner received bounds %v (present %v), want one bound", inner.bounds, inner.has)
	}
	occupancy := requestOccupancy(ctx, row, provider, model, nil, messages)
	if want := llm.RequestOutputRoom(1000, occupancy); inner.bounds[0] != want {
		t.Fatalf("bound = %d, want %d", inner.bounds[0], want)
	}
}
