// The request tool table under the full-access (YOLO) posture.
package run

import (
	"context"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// fullAccessToolFilterLLM drops request_permissions from a request while the
// conversation's policy never asks: full access — the posture --yolo pins, a
// full-access preset picked for the conversation, or a machine without a
// sandbox — allows every call the tool exists to request, so the tool can only
// come back granted with nothing to ask.
//
// It sits with the tool-table shaping below the summary chain, so a compaction
// writes its summary request with the same table the conversation's own
// requests carry. The answer comes from the conversation the call belongs to
// (tool.ConversationSessionIDFromContext, falling back to the transcript's own
// session), never from the worker session a subagent runs on: a subagent asks
// its permissions under its parent's policy, so the main agent and every
// subagent are offered the same table.
type fullAccessToolFilterLLM struct {
	inner      llm.LLM
	fullAccess func(ctx context.Context) bool
}

func wrapFullAccessToolFilterLLM(inner llm.LLM, fullAccess func(ctx context.Context) bool) llm.LLM {
	if inner == nil {
		return nil
	}
	return &fullAccessToolFilterLLM{inner: inner, fullAccess: fullAccess}
}

func (w *fullAccessToolFilterLLM) Execute(ctx context.Context, msgs []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	if w.fullAccess != nil && w.fullAccess(ctx) {
		tools = withoutTool(tools, "request_permissions")
	}
	return w.inner.Execute(ctx, msgs, tools)
}
