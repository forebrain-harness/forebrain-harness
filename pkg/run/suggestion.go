// Prompt suggestion: the next-step prediction the idle composer offers as
// ghost text, and the model and thinking level it runs on.
package run

import (
	"context"
	"fmt"
	"strings"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// SuggestNextStep predicts one session's next user message on the model and
// thinking level agents.prompt_suggestion names. An empty row follows the
// conversation's own model. A row the install no longer carries is an error
// (the suggestion is simply absent, and turnEnded logs it) — never a silent
// swap to another model, the way a plan reviewer's pin is honoured.
//
// The prediction rides the conversation's own request chain, so it carries the
// conversation's cached prefix, its tools and the network retry. A pinned row
// cannot reuse that prefix: the other provider has no cache for it, so every
// suggestion re-bills the whole history on that model. Following the
// conversation keeps the prefix. (Owner 2026-12-06: accepted, and deliberately
// not surfaced in any UI.)
func SuggestNextStep(ctx context.Context, r *Runner, sessions *state.SessionStore, sessionID string) (string, error) {
	if r == nil {
		return "", nil
	}
	ctx, err := withPromptSuggestionModel(r, ctx)
	if err != nil {
		return "", err
	}
	return CompactionService(r, sessions).SuggestNextStep(ctx, sessionID)
}

// withPromptSuggestionModel pins the configured row onto ctx when
// agents.prompt_suggestion names one, and leaves the context alone when the
// row is empty: an unconfigured suggestion follows the conversation.
//
// The pin travels as the subagent model override, the one mechanism that
// swaps the model on the chain the request already rides — the same one the
// plan reviewer uses — so the request keeps the conversation's prefix, tools
// and retry, and a row that cannot be built fails the request instead of
// silently answering with another model.
func withPromptSuggestionModel(r *Runner, ctx context.Context) (context.Context, error) {
	cfg := r.Config()
	if cfg == nil {
		return ctx, nil
	}
	row := cfg.Agents.PromptSuggestion
	ref := strings.TrimSpace(row.Model)
	if ref == "" {
		return ctx, nil
	}
	// The model table is install-wide (plan 315): the agent name narrows
	// nothing, so this is the same view the loader's "main" check and the
	// client builder (ConfiguredModelClientWithEffort) read.
	entry, ok := appcfg.ResolveModelRef(cfg, r.activeAgentNameForModel(), ref)
	if !ok {
		return ctx, fmt.Errorf("next-step suggestion model %q is not configured", ref)
	}
	return WithSubagentModelOverride(ctx, SubagentModelOverride{
		ModelID:  strings.TrimSpace(entry.ID),
		Provider: strings.TrimSpace(entry.Provider),
		Model:    strings.TrimSpace(entry.Model),
		Effort:   strings.TrimSpace(row.ReasoningEffort),
	}), nil
}
