package state

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// newArtifactStoreForTest opens one store pair the artifact tests share: a
// session store under its own agent plus, where a test needs another tenant,
// a second one over the same database.
func newArtifactStoreForTest(t *testing.T, agent string) *SessionStore {
	t.Helper()
	db, err := OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return NewSessionStore(db, agent)
}

func TestAddArtifactRequiresOwnedSession(t *testing.T) {
	ctx := context.Background()
	mine := newArtifactStoreForTest(t, "main")
	theirs := newArtifactStoreForTest(t, "other")
	if err := theirs.Ensure(ctx, "s-other", "their conversation"); err != nil {
		t.Fatal(err)
	}
	if _, err := mine.AddArtifact(ctx, Artifact{SessionID: "s-other", Path: "/tmp/a.docx", Name: "a.docx", MIME: "text/plain", Kind: "document"}); err == nil {
		t.Fatal("an artifact under another agent's session was written")
	}
	rows, total, err := mine.ListArtifactsPage(ctx, "s-other", 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 || total != 0 {
		t.Fatalf("other agent's session holds %d rows (total %d), want none", len(rows), total)
	}
}

func TestListArtifactsPageOrdersAndCounts(t *testing.T) {
	ctx := context.Background()
	s := newArtifactStoreForTest(t, "main")
	if err := s.Ensure(ctx, "s", "conversation"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.docx", "b.pptx", "c.pdf"} {
		if _, err := s.AddArtifact(ctx, Artifact{SessionID: "s", Path: "/tmp/" + name, RelPath: name, Name: name, MIME: "application/octet-stream", Kind: "document"}); err != nil {
			t.Fatal(err)
		}
	}
	page, total, err := s.ListArtifactsPage(ctx, "s", 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 2 || total != 3 {
		t.Fatalf("page = %d rows (total %d), want 2 of 3", len(page), total)
	}
	if page[0].Name != "a.docx" || page[1].Name != "b.pptx" {
		t.Fatalf("page order = %s, %s; want delivery order a.docx, b.pptx", page[0].Name, page[1].Name)
	}
	// An offset past the end reads the last page, not an empty list.
	last, total, err := s.ListArtifactsPage(ctx, "s", 2, 100)
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 || len(last) != 1 || last[0].Name != "c.pdf" {
		t.Fatalf("offset 100 read %d rows (total %d), want the last page holding c.pdf", len(last), total)
	}
}

func TestListArtifactsForRun(t *testing.T) {
	ctx := context.Background()
	s := newArtifactStoreForTest(t, "main")
	if err := s.Ensure(ctx, "s", "conversation"); err != nil {
		t.Fatal(err)
	}
	for _, row := range []Artifact{
		{SessionID: "s", RunID: "run-1", Path: "/tmp/a.docx", Name: "a.docx", Kind: "document"},
		{SessionID: "s", RunID: "run-2", Path: "/tmp/b.pptx", Name: "b.pptx", Kind: "presentation"},
	} {
		if _, err := s.AddArtifact(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.ListArtifactsForRun(ctx, "run-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].RunID != "run-1" || got[0].Name != "a.docx" {
		t.Fatalf("run-1 artifacts = %+v, want only a.docx", got)
	}
	if empty, err := s.ListArtifactsForRun(ctx, ""); err != nil || len(empty) != 0 {
		t.Fatalf("empty run id = %d rows, err %v; want none", len(empty), err)
	}
}

// TestLatestArtifactByPath pins the read the batch outputs scan's version
// check makes: the newest row a path already holds (same-second deliveries
// ordered by row, so the version the caller compares against is the one just
// written).
func TestLatestArtifactByPath(t *testing.T) {
	ctx := context.Background()
	s := newArtifactStoreForTest(t, "main")
	if err := s.Ensure(ctx, "s", "conversation"); err != nil {
		t.Fatal(err)
	}
	first, err := s.AddArtifact(ctx, Artifact{SessionID: "s", RunID: "run-1", Path: "/tmp/report.pdf", Name: "report.pdf", Kind: "document", SHA256: "one"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddArtifact(ctx, Artifact{SessionID: "s", RunID: "run-1", Path: "/tmp/scratch.zip", Name: "scratch.zip", Kind: "archive", Origin: ArtifactOriginFallback}); err != nil {
		t.Fatal(err)
	}
	// A second version of the same path, same second: row order decides.
	second, err := s.AddArtifact(ctx, Artifact{SessionID: "s", RunID: "run-2", Path: "/tmp/report.pdf", Name: "report.pdf", Kind: "document", SHA256: "two"})
	if err != nil {
		t.Fatal(err)
	}
	latest, found, err := s.LatestArtifactByPath(ctx, "s", "/tmp/report.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("a delivered path must read as found")
	}
	if latest.ID != second.ID || latest.SHA256 != "two" {
		t.Fatalf("latest = id %s sha %s; want the second version (id %s, sha two)", latest.ID, latest.SHA256, second.ID)
	}
	if latest.ID == first.ID {
		t.Fatal("the same-second tie must be broken by row order, not by id text")
	}
	if _, found, err := s.LatestArtifactByPath(ctx, "s", "/tmp/never-delivered"); err != nil || found {
		t.Fatalf("undelivered path found = %v, err %v; want not found", found, err)
	}
}

// TestHasDeliveredVersion pins what "delivered" means to the coding top-up
// (owner 2026-11-23, 2026-12-05): a version is delivered by a row of its
// bytes under a run that ended done, under a run still parked on an approval,
// or under the run settling now. The same bytes under a turn that failed or
// was cancelled were never drawn and do not count, nor does a row under any
// other run still running, nor other bytes of the path.
func TestHasDeliveredVersion(t *testing.T) {
	ctx := context.Background()
	s := newArtifactStoreForTest(t, "main")
	if err := s.Ensure(ctx, "s", "conversation"); err != nil {
		t.Fatal(err)
	}
	runs := &RunStore{DB: s.DB()}
	// A conversation waiting for an approval takes no new run, so the parked
	// run is created last.
	statuses := []RunStatus{RunStatusDone, RunStatusFailed, RunStatusCancelled, RunStatusRunning}
	runIDs := map[RunStatus]string{}
	for _, status := range statuses {
		run, err := runs.CreateRun(ctx, "s", string(status))
		if err != nil {
			t.Fatal(err)
		}
		if err := runs.SetStatus(ctx, run.ID, status); err != nil {
			t.Fatal(err)
		}
		runIDs[status] = run.ID
		if _, err := s.AddArtifact(ctx, Artifact{SessionID: "s", RunID: run.ID, Path: "/repo/" + string(status) + ".go", Name: string(status) + ".go", Kind: "code", SHA256: "v-" + string(status)}); err != nil {
			t.Fatal(err)
		}
	}
	parked, err := runs.CreateRun(ctx, "s", "parked")
	if err != nil {
		t.Fatal(err)
	}
	if err := runs.SetStatus(ctx, parked.ID, RunStatusWaitingAction); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddArtifact(ctx, Artifact{SessionID: "s", RunID: parked.ID, Path: "/repo/waiting_action.go", Name: "waiting_action.go", Kind: "code", SHA256: "v-waiting_action"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, sha, settling string
		want                bool
	}{
		{"/repo/done.go", "v-done", "settling", true},
		{"/repo/waiting_action.go", "v-waiting_action", "settling", true},
		{"/repo/failed.go", "v-failed", "settling", false},
		{"/repo/cancelled.go", "v-cancelled", "settling", false},
		{"/repo/running.go", "v-running", "settling", false},
		{"/repo/running.go", "v-running", "", false},
		// The row of a run still running counts once that run is the one settling.
		{"/repo/running.go", "v-running", runIDs[RunStatusRunning], true},
		{"/repo/done.go", "other-bytes", "settling", false},
		{"/repo/never.go", "v-done", "settling", false},
	} {
		got, err := s.HasDeliveredVersion(ctx, "s", tc.path, tc.sha, tc.settling)
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Fatalf("HasDeliveredVersion(%s, %s, settling %q) = %v, want %v", tc.path, tc.sha, tc.settling, got, tc.want)
		}
	}
}

// TestUndeliveredTrackedPaths pins the candidate set of the top-up's second
// half: every path the ledger holds a live write of, plus every path
// registered under a turn that failed or was cancelled — the only place a
// shell step's file is found by, it having no ledger row. A deleted write and
// a path registered only under a completed turn are not candidates.
func TestUndeliveredTrackedPaths(t *testing.T) {
	ctx := context.Background()
	s := newArtifactStoreForTest(t, "main")
	if err := s.Ensure(ctx, "s", "conversation"); err != nil {
		t.Fatal(err)
	}
	runs := &RunStore{DB: s.DB()}
	var ids []string
	for _, status := range []RunStatus{RunStatusDone, RunStatusFailed, RunStatusCancelled} {
		run, err := runs.CreateRun(ctx, "s", string(status))
		if err != nil {
			t.Fatal(err)
		}
		if err := runs.SetStatus(ctx, run.ID, status); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, run.ID)
	}
	for _, row := range []FileChange{
		{SessionID: "s", RunID: ids[0], Path: "/repo/live.go"},
		{SessionID: "s", RunID: ids[0], Path: "/repo/gone.go", Deleted: true},
	} {
		if err := s.RecordFileChange(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	for i, path := range []string{"/repo/done-shell.go", "/repo/failed-shell.go", "/repo/cancelled-shell.go"} {
		if _, err := s.AddArtifact(ctx, Artifact{SessionID: "s", RunID: ids[i], Path: path, Name: filepath.Base(path), Kind: "code", Origin: ArtifactOriginFallback}); err != nil {
			t.Fatal(err)
		}
	}
	paths, err := s.UndeliveredTrackedPaths(ctx, "s")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(paths)
	if got, want := strings.Join(paths, ","), "/repo/cancelled-shell.go,/repo/failed-shell.go,/repo/live.go"; got != want {
		t.Fatalf("UndeliveredTrackedPaths = %q, want %q", got, want)
	}
	if paths, err := s.UndeliveredTrackedPaths(ctx, ""); err != nil || len(paths) != 0 {
		t.Fatalf("an empty session read %d paths, err %v; want none", len(paths), err)
	}
}

func TestArtifactsGoWithTheirSession(t *testing.T) {
	ctx := context.Background()
	s := newArtifactStoreForTest(t, "main")
	if err := s.Ensure(ctx, "s", "conversation"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddArtifact(ctx, Artifact{SessionID: "s", Path: "/tmp/a.docx", Name: "a.docx", Kind: "document"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteSessions(ctx, []string{"s"}); err != nil {
		t.Fatal(err)
	}
	rows, total, err := s.ListArtifactsPage(ctx, "s", 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 || total != 0 {
		t.Fatalf("artifacts survived their session: %d rows (total %d)", len(rows), total)
	}
	if _, err := s.GetArtifact(ctx, "s", "whatever"); err != ErrArtifactNotFound {
		t.Fatalf("get after session delete = %v, want ErrArtifactNotFound", err)
	}
}

func TestSessionProjectScope(t *testing.T) {
	ctx := context.Background()
	db, err := OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := NewSessionStore(db, "main")
	projects := NewProjectStore(db, "main")
	root := t.TempDir()
	p, err := projects.Create(ctx, CreateProjectInput{Name: "office", Root: root, ProjectType: ProjectTypeOffice})
	if err != nil {
		t.Fatal(err)
	}
	if err := sessions.EnsureAt(ctx, "bound", "bound", SessionBirth{ProjectID: p.ID}); err != nil {
		t.Fatal(err)
	}
	if err := sessions.Ensure(ctx, "loose", "loose"); err != nil {
		t.Fatal(err)
	}
	pt, gotRoot, err := sessions.SessionProjectScope(ctx, "bound")
	if err != nil {
		t.Fatal(err)
	}
	if pt != ProjectTypeOffice || gotRoot != root {
		t.Fatalf("bound session scope = (%q, %q); want (office, %s)", pt, gotRoot, root)
	}
	pt, gotRoot, err = sessions.SessionProjectScope(ctx, "loose")
	if err != nil {
		t.Fatal(err)
	}
	if pt != ProjectTypeCoding || gotRoot != "" {
		t.Fatalf("project-less session scope = (%q, %q); want (coding, \"\")", pt, gotRoot)
	}
	pt, gotRoot, err = sessions.SessionProjectScope(ctx, "unknown")
	if err != nil {
		t.Fatal(err)
	}
	if pt != ProjectTypeCoding || gotRoot != "" {
		t.Fatalf("unknown session scope = (%q, %q); want the coding default", pt, gotRoot)
	}
}
