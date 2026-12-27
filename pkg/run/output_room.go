package run

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// Providers count the requested completion against the context window
// together with the prompt. A large configured output cap (a row's max output
// can be close to the window, and a model's catalog output limit often is)
// therefore makes a request whose prompt alone fits fail once input +
// max_tokens crosses the window — the provider answers with a context-length
// error, which the runtime can only recover from by a reactive compaction the
// user sees at a usage the footer said had room left. Every request path that
// knows the model's window therefore resolves the room left after the
// request's occupancy and hands that bound to the client through the context;
// the client sends the smaller of it and its configured cap.

// bindRequestOutputRoom bounds the output budget ctx carries for one request.
func bindRequestOutputRoom(ctx context.Context, window int, rowID, provider, model string, messages []llm.Message, tools []*llm.Tool) context.Context {
	if window <= 0 {
		return ctx
	}
	occupancy := requestOccupancy(ctx, rowID, provider, model, tools, messages)
	room := llm.RequestOutputRoom(window, occupancy)
	if room <= 0 {
		return ctx
	}
	return llm.WithRequestMaxTokens(ctx, room)
}

// outputRoomScope resolves the row, provider, model and effective input window
// for one request context.
type outputRoomScope func(ctx context.Context) (rowID, provider, model string, window int)

func fixedOutputRoomScope(rowID, provider, model string, window int) outputRoomScope {
	return func(context.Context) (string, string, string, int) {
		return rowID, provider, model, window
	}
}

// requestOutputRoomLLM bounds each request's max_tokens to the room left in
// its model's context window. It is for the request chains that do not pass
// through the conversation's recoverable middleware: summary requests, side
// questions, prompt suggestions and the background memory clients.
type requestOutputRoomLLM struct {
	inner llm.LLM
	scope outputRoomScope
}

func wrapRequestOutputRoomLLM(inner llm.LLM, scope outputRoomScope) llm.LLM {
	if inner == nil || scope == nil {
		return inner
	}
	w := &requestOutputRoomLLM{inner: inner, scope: scope}
	if _, ok := inner.(llm.ContextCompactor); ok {
		return &requestOutputRoomCompactor{requestOutputRoomLLM: w}
	}
	return w
}

func (w *requestOutputRoomLLM) withRoom(ctx context.Context, messages []llm.Message, tools []*llm.Tool) context.Context {
	if w == nil || w.scope == nil {
		return ctx
	}
	rowID, provider, model, window := w.scope(ctx)
	return bindRequestOutputRoom(ctx, window, rowID, provider, model, messages, tools)
}

func (w *requestOutputRoomLLM) Execute(ctx context.Context, messages []llm.Message, tools []*llm.Tool) (*llm.Result, error) {
	if w == nil || w.inner == nil {
		return nil, nil
	}
	return w.inner.Execute(w.withRoom(ctx, messages, tools), messages, tools)
}

func (w *requestOutputRoomLLM) ExecuteStructured(ctx context.Context, messages []llm.Message, spec llm.StructuredOutputSpec) (*llm.Result, error) {
	if w == nil || w.inner == nil {
		return nil, nil
	}
	structured, ok := w.inner.(llm.StructuredOutputLLM)
	if !ok {
		return nil, fmt.Errorf("provider does not support strict structured output")
	}
	return structured.ExecuteStructured(w.withRoom(ctx, messages, nil), messages, spec)
}

// requestOutputRoomCompactor is returned only when the wrapped client really
// supports provider-side compaction, so the capability check still selects
// remote versus local compaction.
type requestOutputRoomCompactor struct {
	*requestOutputRoomLLM
}

func (w *requestOutputRoomCompactor) Compact(ctx context.Context, messages []llm.Message, tools []*llm.Tool) (*llm.CompactResult, error) {
	if w == nil || w.requestOutputRoomLLM == nil || w.inner == nil {
		return nil, nil
	}
	compactor := w.inner.(llm.ContextCompactor)
	return compactor.Compact(w.withRoom(ctx, messages, tools), messages, tools)
}

// summaryRequestRoom resolves the window for a request on a runner's summary
// chain, which serves side questions, prompt suggestions and conversation
// summaries and can therefore run on a session-selected or overridden model.
func (r *Runner) summaryRequestRoom(ctx context.Context) (rowID, provider, model string, window int) {
	provider, model = r.agentModelFor(ctx)
	rowID = r.agentModelRowFor(ctx)
	hit, known := r.modelHitFor(ctx)
	if !known {
		hit, _ = llm.Lookup(provider, model)
	}
	fallback := 0
	if cfg := r.Config(); cfg != nil {
		fallback = cfg.Agents.Defaults.ContextInject.ModelContextTokens
	}
	return rowID, provider, model, state.ResolveEffectiveWindow(rowID, provider, model, hit, fallback)
}

// withOutputRoom bounds the next request of the conversation's recoverable
// middleware to the room left in its model's effective window. It resolves the
// window the same way compactModelLimit does, so the output bound and the
// compaction threshold measure one number.
func (r recoverableLLM) withOutputRoom(ctx context.Context, messages []llm.Message, tools []*llm.Tool) context.Context {
	if r.compactDeps == nil {
		return ctx
	}
	provider, model := r.compactDeps.activeModel(ctx)
	rowID := r.compactDeps.activeModelRow(ctx)
	hit, known := r.compactDeps.modelHit(ctx)
	var snapshotRaw json.RawMessage
	if r.snapshot != nil {
		if raw, ok := r.snapshot(ctx); ok {
			snapshotRaw = raw
		}
	}
	window := compactModelLimit(snapshotRaw, rowID, provider, model, r.compactDeps.ConfigContextTokens, hit, known)
	return bindRequestOutputRoom(ctx, window, rowID, provider, model, messages, tools)
}
