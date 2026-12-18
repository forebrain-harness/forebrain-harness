package tui

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// TestCancelAllAgentsStopsEveryLiveConversation pins that cancel-all is
// process-wide and counts what it stopped: one press stops the turn of every
// conversation the controller holds, not just the one on screen, and a
// subagent's child run is left to the registry path that detaches it.
func TestCancelAllAgentsStopsEveryLiveConversation(t *testing.T) {
	cs := sessionEnv{Home: t.TempDir()}.session()
	cs.SetViewingSession("s1")
	ctl := cs.tuiController()
	first, second, child := 0, 0, 0
	if !ctl.Track("run-s1", "s1", func() { first++ }) ||
		!ctl.Track("run-s2", "s2", func() { second++ }) ||
		!ctl.TrackChild("child-a", "main:s1:a", "s1", func() { child++ }) {
		t.Fatal("track")
	}
	summary := cs.CancelAllAgents()
	if summary.Main != 2 {
		t.Fatalf("Main = %d, want the two conversations actually stopped", summary.Main)
	}
	if first != 1 || second != 1 {
		t.Fatalf("cancel calls = %d/%d, want both conversations stopped", first, second)
	}
	for _, sessionID := range []string{"s1", "s2"} {
		if _, phase, ok := ctl.Find(sessionID); ok && phase == run.Running {
			t.Fatalf("%s is still running after cancel-all", sessionID)
		}
	}
	if child != 0 {
		t.Fatalf("the child run was cancelled through the controller (%d calls); the registry owns it", child)
	}
	// Nothing is live anymore, so the tally says so instead of claiming one.
	if again := cs.CancelAllAgents(); again.Main != 0 {
		t.Fatalf("Main on the second press = %d, want 0", again.Main)
	}
}

// TestAgentRosterPrimaryRowReadsItsOwnConversation pins the roster's main row:
// it reports the conversation it is drawn for, so a conversation running in the
// background neither hides an idle one nor marks an unrelated one busy.
func TestAgentRosterPrimaryRowReadsItsOwnConversation(t *testing.T) {
	cs := sessionEnv{Home: t.TempDir()}.session()
	ctl := cs.tuiController()
	if !ctl.Track("run-background", "background", func() {}) {
		t.Fatal("track")
	}
	snapshot := cs.AgentRosterSnapshot("viewed")
	if len(snapshot.Rows) == 0 {
		t.Fatal("the roster has no primary row")
	}
	if row := snapshot.Rows[0]; row.Status != "idle" || row.RunID != "" {
		t.Fatalf("primary row = %+v, want an idle conversation with no run", row)
	}
	if !ctl.Track("run-viewed", "viewed", func() {}) {
		t.Fatal("track")
	}
	snapshot = cs.AgentRosterSnapshot("viewed")
	row := snapshot.Rows[0]
	if row.Status != "running" || row.RunID != "run-viewed" {
		t.Fatalf("primary row = %+v, want this conversation's own running turn", row)
	}
	// The background conversation keeps its own answer.
	if bg := cs.AgentRosterSnapshot("background").Rows[0]; bg.Status != "running" || bg.RunID != "run-background" {
		t.Fatalf("background row = %+v, want its own running turn", bg)
	}
}

// TestAgentRosterExcludesChildConversations pins that the roster lists only the
// primary agent and live subagents, not the conversation's child sessions. A
// migrated subagent transcript (or a fork) is a child conversation with source
// ” under a parent link; listing it as an "available" subagent row painted a
// ghost whose id is a session id, not an agent view key — Enter opened a phantom
// "viewing cli-" view. Those conversations stay reachable through /subagents.
func TestAgentRosterExcludesChildConversations(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	cs := sessionEnv{Home: home, SQL: db, SessStore: store}.session()

	if err := store.Ensure(ctx, "conv", "the conversation"); err != nil {
		t.Fatal(err)
	}
	if err := store.Ensure(ctx, "cli-conv-agent-a1", "Cold-read plans 484 and 485"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetParentSessionID(ctx, "cli-conv-agent-a1", "conv"); err != nil {
		t.Fatal(err)
	}

	h := agent.RegistryFor(cs.stateRoot()).Start(agent.HistoryEntry{
		AgentID: "agent-live", TaskID: "task-live", RunID: "run-live", SessionID: "conv",
		Task: "write plans", Status: agent.StatusRunning,
		StartedAt: time.Now().Unix(), UpdatedAt: time.Now().Unix(),
		AgentType: "general-purpose", RuntimeKind: "typed_subagent",
	}, func() {})
	t.Cleanup(func() {
		h.Finish(agent.HistoryEntry{AgentID: "agent-live", TaskID: "task-live", RunID: "run-live", SessionID: "conv", Status: agent.StatusCancelled, UpdatedAt: time.Now().Unix()})
	})

	snap := cs.AgentRosterSnapshot("conv")
	live := false
	for _, row := range snap.Rows {
		if row.ID == "cli-conv-agent-a1" {
			t.Fatalf("roster lists a child conversation as a row: %+v", row)
		}
		if strings.EqualFold(strings.TrimSpace(row.Status), "available") {
			t.Fatalf("roster carries an available conversation row: %+v", row)
		}
		if row.ID == "agent-live" {
			live = true
		}
	}
	if !live {
		t.Fatalf("roster lost the live subagent: %+v", snap.Rows)
	}
}
