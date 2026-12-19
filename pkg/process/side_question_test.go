package process

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// The side-question request a surface installs (plan 540) runs the question on
// the conversation's own runner, through its real provider chain: the request
// the provider receives carries the earlier exchanges and the question, and
// the reply comes back in the engine's shape.
func TestSideQuestionAskerRunsTheQuestionOnTheConversationRunner(t *testing.T) {
	env, srv := envWithScriptedLLM(t, []scriptedReply{{text: "a side answer"}})
	ask := env.SideQuestionAsker()
	reply, err := ask(context.Background(), "s-btw", "why this approach?", []turn.SideExchange{{Question: "earlier?", Answer: "an earlier answer"}})
	if err != nil {
		t.Fatal(err)
	}
	if reply != (turn.SideQuestionReply{Answer: "a side answer"}) {
		t.Fatalf("reply = %+v", reply)
	}
	bodies := srv.requestBodies()
	if len(bodies) != 1 {
		t.Fatalf("the provider received %d requests, want 1", len(bodies))
	}
	for _, want := range []string{"earlier?", "an earlier answer", "why this approach?"} {
		if !strings.Contains(bodies[0], want) {
			t.Fatalf("the side request lacks %q:\n%s", want, bodies[0])
		}
	}
	// A second question reads the first one's exchange: the board keeps it,
	// and the asker carries it into the request.
	if _, err := ask(context.Background(), "s-btw", "and the second one?", []turn.SideExchange{{Question: "why this approach?", Answer: "a side answer"}}); err != nil {
		t.Fatal(err)
	}
	bodies = srv.requestBodies()
	if len(bodies) != 2 || !strings.Contains(bodies[1], "and the second one?") || !strings.Contains(bodies[1], "a side answer") {
		t.Fatalf("the second side request = %q", bodies)
	}
}

// TestSideQuestionAskerDoesNotContinueAfterAnOutputLimit goes through the
// real OpenAI-compatible client: finish_reason=length is the one response this
// side question wants, not the first of up to 100 continuation requests.
func TestSideQuestionAskerDoesNotContinueAfterAnOutputLimit(t *testing.T) {
	env, srv := envWithScriptedLLM(t, []scriptedReply{
		{text: "cut short", finishReason: "length"},
		{text: "this continuation must not be requested"},
	})
	reply, err := env.SideQuestionAsker()(context.Background(), "s-btw-length", "long answer please", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reply.CutOff || reply.Answer != "cut short" || reply.ToolCalled {
		t.Fatalf("reply = %+v", reply)
	}
	if bodies := srv.requestBodies(); len(bodies) != 1 {
		t.Fatalf("the provider received %d requests, want exactly 1: %q", len(bodies), bodies)
	}
}

// TestSideQuestionAskerRefusesWhatItCannotAsk: no environment, no runner and
// no conversation are reported, never answered from another runner.
func TestSideQuestionAskerRefusesWhatItCannotAsk(t *testing.T) {
	ask := (*Environment)(nil).SideQuestionAsker()
	if _, err := ask(context.Background(), "s", "why?", nil); err == nil || err.Error() != "side question: no runner is loaded" {
		t.Fatalf("no environment answered %v", err)
	}
	if _, err := (&Environment{}).SideQuestionAsker()(context.Background(), "s", "why?", nil); err == nil || err.Error() != "side question: no runner is loaded" {
		t.Fatalf("no runner answered %v", err)
	}
	// No conversation: refused before any runner is asked for.
	ask = (&Environment{Runner: &run.Runner{}}).SideQuestionAsker()
	if _, err := ask(context.Background(), "", "why?", nil); !errors.Is(err, run.ErrSideQuestionNotLoaded) {
		t.Fatalf("no conversation answered %v", err)
	}
	if got := sideExchangesForRun(nil); got == nil || len(got) != 0 {
		t.Fatalf("no exchanges became %#v, want an empty list", got)
	}
}

func bindSideQuestionProject(t *testing.T, env *Environment, sessionID, root string) {
	t.Helper()
	ctx := context.Background()
	if err := env.deps().SessionStore.Ensure(ctx, sessionID, sessionID); err != nil {
		t.Fatal(err)
	}
	projects := state.NewProjectStore(env.SQL, env.deps().AgentName)
	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "proj-" + sessionID, Root: root, ProjectKey: state.ProjectKeyForRoot(root)})
	if err != nil {
		t.Fatal(err)
	}
	// Bind at the store only: a bad root must reach RunnerForTurn, not be
	// rejected early by the pool's eager pre-build in this fixture.
	if err := projects.BindSession(ctx, sessionID, proj.ID); err != nil {
		t.Fatal(err)
	}
	env.EnsureRunnerPool()
}

func TestSideQuestionAskerRefusesAProjectlessGatewaySession(t *testing.T) {
	env, srv := envWithScriptedLLM(t, []scriptedReply{{text: "must not run"}})
	env.noLaunchProject = true
	if err := env.deps().SessionStore.Ensure(context.Background(), "s-no-project", "s-no-project"); err != nil {
		t.Fatal(err)
	}
	_, err := env.SideQuestionAsker()(context.Background(), "s-no-project", "why?", nil)
	if !errors.Is(err, ErrSessionHasNoProject) {
		t.Fatalf("error = %v, want ErrSessionHasNoProject", err)
	}
	if bodies := srv.requestBodies(); len(bodies) != 0 {
		t.Fatalf("provider was asked %d times: %q", len(bodies), bodies)
	}
}

func TestSideQuestionAskerRefusesAMissingProjectDirectory(t *testing.T) {
	env, srv := envWithScriptedLLM(t, []scriptedReply{{text: "must not run"}})
	root := t.TempDir()
	bindSideQuestionProject(t, env, "s-missing-dir", root)
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	_, err := env.SideQuestionAsker()(context.Background(), "s-missing-dir", "why?", nil)
	var missing ErrSessionDirectoryMissing
	if !errors.As(err, &missing) {
		t.Fatalf("error = %v, want ErrSessionDirectoryMissing", err)
	}
	if bodies := srv.requestBodies(); len(bodies) != 0 {
		t.Fatalf("provider was asked %d times: %q", len(bodies), bodies)
	}
}

func TestSideQuestionAskerRefusesABrokenProjectRunner(t *testing.T) {
	env, srv := envWithScriptedLLM(t, []scriptedReply{{text: "must not run"}})
	root := t.TempDir()
	bindSideQuestionProject(t, env, "s-broken-runner", root)
	// Force the real buildEntryLocked error branch instead of assuming a
	// regular-file root must fail (os.Stat accepts it).
	cfg := env.Deps.Config()
	env.Deps.SetConfig(nil)
	_, err := env.SideQuestionAsker()(context.Background(), "s-broken-runner", "why?", nil)
	env.Deps.SetConfig(cfg)
	if err == nil {
		t.Fatal("a project runner with no environment config answered the question")
	}
	if bodies := srv.requestBodies(); len(bodies) != 0 {
		t.Fatalf("provider was asked %d times: %q", len(bodies), bodies)
	}
}
