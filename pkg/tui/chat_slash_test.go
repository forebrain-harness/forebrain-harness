package tui

import (
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/run"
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
