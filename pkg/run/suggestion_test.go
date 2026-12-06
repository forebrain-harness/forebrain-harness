package run

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// suggestionCalls records what each of an install's two model rows was asked:
// how many requests landed on it and what those requests carried.
type suggestionCalls struct {
	mu     sync.Mutex
	calls  map[string]int
	bodies map[string][]map[string]any
}

func (c *suggestionCalls) record(name string, body map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls[name]++
	c.bodies[name] = append(c.bodies[name], body)
}

func (c *suggestionCalls) count(name string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls[name]
}

func (c *suggestionCalls) bodiesOf(name string) []map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]map[string]any(nil), c.bodies[name]...)
}

// suggestionInstall is the fixture the suggestion's model routing is proved
// on: an install with two model rows (llm-1 is the agent's default, llm-2 is
// the other one), a server per row, and a session that runs on one of them.
type suggestionInstall struct {
	runner   *Runner
	sessions *state.SessionStore
	sid      string
	calls    *suggestionCalls
}

// suggestionInstallFor builds the fixture. sessionModelID is the row the
// session itself runs on; the agents section carries the caller's own
// prompt_suggestion row.
func suggestionInstallFor(t *testing.T, sessionModelID string, agents appcfg.AgentsSection) *suggestionInstall {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	const sid = "sugg-model"
	_, _ = sessions.Append(ctx, sid, "user", "what does the service do?")
	_, _ = sessions.Append(ctx, sid, "assistant", "it predicts the next message")
	sessionModel := "gpt-default"
	if sessionModelID == "llm-2" {
		sessionModel = "gpt-session"
	}
	if stored, err := sessions.SaveSessionModelSelection(ctx, sid, state.SessionModelSelection{
		ModelID: sessionModelID, Provider: "openai", Model: sessionModel,
	}); err != nil || !stored {
		t.Fatalf("store the session's own model row: stored=%v err=%v", stored, err)
	}

	calls := &suggestionCalls{calls: map[string]int{}, bodies: map[string][]map[string]any{}}
	answer := func(name string) http.HandlerFunc {
		return func(rw http.ResponseWriter, req *http.Request) {
			var parsed map[string]any
			if raw, err := io.ReadAll(req.Body); err == nil {
				_ = json.Unmarshal(raw, &parsed)
			}
			calls.record(name, parsed)
			rw.Header().Set("Content-Type", "application/json")
			resp := map[string]any{
				"id":      "chatcmpl-test",
				"object":  "chat.completion",
				"created": 1,
				"model":   name,
				"choices": []map[string]any{{
					"index":         0,
					"message":       map[string]any{"role": "assistant", "content": "run the tests"},
					"finish_reason": "stop",
				}},
			}
			if err := json.NewEncoder(rw).Encode(resp); err != nil {
				t.Errorf("encode response: %v", err)
			}
		}
	}
	defaultSrv := httptest.NewServer(answer("gpt-default"))
	t.Cleanup(defaultSrv.Close)
	sessionSrv := httptest.NewServer(answer("gpt-session"))
	t.Cleanup(sessionSrv.Close)

	agents.Definitions = map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(
		appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-default", APIKey: "k", BaseURL: defaultSrv.URL + "/v1"},
		appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-session", APIKey: "k", BaseURL: sessionSrv.URL + "/v1"},
	), Agents: agents}
	r := &Runner{Deps: (&Deps{Home: home, AgentName: "main", SessionStore: sessions}).WithConfig(cfg), FileResolver: PathResolver{}}
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	return &suggestionInstall{runner: r, sessions: sessions, sid: sid, calls: calls}
}

// TestSuggestNextStepRunsOnTheConfiguredRow pins the configured row's win: the
// suggestion runs on agents.prompt_suggestion's model, not on the
// conversation's, and carries that row's thinking level on the wire.
func TestSuggestNextStepRunsOnTheConfiguredRow(t *testing.T) {
	install := suggestionInstallFor(t, "llm-1", appcfg.AgentsSection{
		PromptSuggestion: appcfg.SubagentConfig{Model: "llm-2", ReasoningEffort: "low"},
	})
	got, err := SuggestNextStep(context.Background(), install.runner, install.sessions, install.sid)
	if err != nil {
		t.Fatal(err)
	}
	if got != "run the tests" {
		t.Fatalf("the suggestion = %q, want the model's answer", got)
	}
	if n := install.calls.count("gpt-default"); n != 0 {
		t.Fatalf("the conversation's own model was asked %d times, want none: the configured row wins", n)
	}
	if n := install.calls.count("gpt-session"); n == 0 {
		t.Fatal("the configured row was never asked")
	}
	for _, body := range install.calls.bodiesOf("gpt-session") {
		if body["reasoning_effort"] != "low" {
			t.Fatalf("the request body = %v, want a flat reasoning_effort of low", body)
		}
		if _, ok := body["reasoning"]; ok {
			t.Fatalf("the request body = %v, want no nested reasoning block", body)
		}
	}
}

// TestSuggestNextStepFollowsTheConversationWhenUnset pins the default: an
// unconfigured suggestion runs on the conversation's own model, the way it
// always has.
func TestSuggestNextStepFollowsTheConversationWhenUnset(t *testing.T) {
	install := suggestionInstallFor(t, "llm-2", appcfg.AgentsSection{})
	got, err := SuggestNextStep(context.Background(), install.runner, install.sessions, install.sid)
	if err != nil {
		t.Fatal(err)
	}
	if got != "run the tests" {
		t.Fatalf("the suggestion = %q, want the model's answer", got)
	}
	if n := install.calls.count("gpt-default"); n != 0 {
		t.Fatalf("the agent's default model was asked %d times, want none: the session's own model answers", n)
	}
	if n := install.calls.count("gpt-session"); n == 0 {
		t.Fatal("the conversation's own model was never asked")
	}
}

// TestSuggestNextStepRefusesADanglingRow pins the failure: a row the install
// no longer carries is an error, not a silent fall back to another model —
// and no request is made at all.
func TestSuggestNextStepRefusesADanglingRow(t *testing.T) {
	install := suggestionInstallFor(t, "llm-1", appcfg.AgentsSection{
		PromptSuggestion: appcfg.SubagentConfig{Model: "llm-gone"},
	})
	got, err := SuggestNextStep(context.Background(), install.runner, install.sessions, install.sid)
	if err == nil {
		t.Fatalf("the suggestion = %q, want an error for a row nothing carries", got)
	}
	if install.calls.count("gpt-default") != 0 || install.calls.count("gpt-session") != 0 {
		t.Fatalf("the request reached %v, want none at all", install.calls.calls)
	}
}
