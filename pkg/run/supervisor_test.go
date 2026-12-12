package run

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/hook"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// A session the database already holds a live primary run in refuses a second
// one — from any process — and the refusal reaches the caller as the sentence
// the store wrote for the person. Wrapping it in a "create run:" prefix would
// bury both the sentence and the code a surface localises it by.
func TestRunReturnsTheSessionBusyRefusalAsItIs(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "sid", "sid"); err != nil {
		t.Fatal(err)
	}
	// Another live process: it holds a lease and its run is in flight.
	other := &state.RunStore{DB: db, Owner: "other-process"}
	stop, err := other.HoldOwnerLease(ctx)
	if err != nil {
		t.Fatalf("HoldOwnerLease error: %v", err)
	}
	defer stop()
	if _, err := other.CreateRun(ctx, "sid", "in flight"); err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}

	mine := &state.RunStore{DB: db, Owner: "this-process"}
	_, _, err = Run(Options{
		RunRT:  mine,
		Runner: &Runner{},
		Hooks:  hook.NewAgentPipeline(),
		HC:     hook.HookContext{SessionID: "sid"},
		Input:  "hello",
	})
	if !errors.Is(err, state.ErrSessionBusy) {
		t.Fatalf("error = %v, want the session-busy family", err)
	}
	if !errors.Is(err, state.ErrSessionRunningElsewhere) {
		t.Fatalf("error = %v, want the running-elsewhere member", err)
	}
	const sentence = "This conversation is running on another surface (the terminal or the web); send again when it finishes there."
	if err.Error() != sentence {
		t.Fatalf("error text = %q, want the store's own sentence %q", err.Error(), sentence)
	}
}

// A hook's agent is a nested call, not a turn of this conversation: what it
// says is the hook's result, and the conversation never shows it. The hook
// runs on the dispatching turn's context, so without a muted stream the
// foreground sink would paint the hook's thinking and its answer as the
// conversation's own — the same cross-talk a subagent causes when it inherits
// that sink.
func TestRunAgentHookDoesNotStreamIntoTheDispatchingTurn(t *testing.T) {
	home := t.TempDir()
	forkLLM := &speakingLLMForTest{}
	owner := &Runner{
		Deps:    &Deps{Home: home, WorkspaceRoot: home, AgentName: "main"},
		forkLLM: forkLLM,
		mainCfg: AgentConfigYAML{Description: "main system"},
	}

	// The dispatching turn's own sink, the one the conversation paints from.
	turn := &dispatchingTurnSinkProbe{}
	turnCtx := llm.WithStreamSink(context.Background(), turn.sink())

	out, err := owner.RunAgentHook(turnCtx, "summarize the change")
	if err != nil {
		t.Fatalf("RunAgentHook: %v", err)
	}
	if out != "the fork's answer" {
		t.Fatalf("hook result = %q, want the hook agent's own answer", out)
	}
	if forkLLM.reasoned == 0 {
		t.Fatal("the hook's agent was never called")
	}

	reasoning, deltas := turn.seen()
	if len(reasoning) != 0 || len(deltas) != 0 {
		t.Fatalf("the hook's stream reached the dispatching turn's sink: reasoning=%v deltas=%v, want none", reasoning, deltas)
	}
}
