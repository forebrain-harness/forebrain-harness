package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	state "github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/testkit"
	"github.com/stretchr/testify/require"
)

func TestMemoriesResetRequiresStoreAndLeavesFilesUntouched(t *testing.T) {
	home := t.TempDir()
	marker := filepath.Join(home, memory.MemoryDirName, "MEMORY.md")
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := &Server{Home: home}
	recorder := httptest.NewRecorder()
	server.handleMemoriesReset(recorder, httptest.NewRequest(http.MethodPost, "/memories/reset", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	if body, err := os.ReadFile(marker); err != nil || string(body) != "keep" {
		t.Fatalf("memory file changed: body=%q err=%v", body, err)
	}
}

func TestMemoriesResetClearsStoreAndFiles(t *testing.T) {
	home := t.TempDir()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := memory.NewStore(db, "main")
	// The default reset clears the calling conversation's own project, so the
	// session must be bound to a project: the gateway process has no launch
	// project of its own to fall back to.
	projects := state.NewProjectStore(db, "main")
	projectRoot := t.TempDir()
	project, err := projects.Create(ctx, state.CreateProjectInput{Name: "memreset", Root: projectRoot})
	if err != nil {
		t.Fatal(err)
	}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "s-mem", "s-mem"); err != nil {
		t.Fatal(err)
	}
	if err := projects.BindSession(ctx, "s-mem", project.ID); err != nil {
		t.Fatal(err)
	}
	key := state.ProjectKeyForRoot(projectRoot)

	runner := &run.Runner{Deps: &run.Deps{Home: home, WorkspaceRoot: filepath.Join(home, "workspace")}}
	roots, err := memory.ResolveRootsForAgent(runner.StateRoot())
	if err != nil {
		t.Fatal(err)
	}
	projectRoot2 := roots.Scope(memory.Scope{Kind: memory.ScopeProject, Key: key})
	marker := filepath.Join(projectRoot2.MemoryRoot, "MEMORY.md")
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("clear"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := &Server{Home: home, MemoryStore: store, Projects: projects, Runner: runner}
	recorder := httptest.NewRecorder()
	// The default reset (no ?scope=all) clears only the calling session's own
	// project — the common "forget what you learned about this repo" ask.
	server.handleMemoriesReset(recorder, httptest.NewRequest(http.MethodPost, "/memories/reset?session_id=s-mem", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	entries, err := os.ReadDir(projectRoot2.MemoryRoot)
	if err != nil || len(entries) != 0 {
		t.Fatalf("project memory root entries=%#v err=%v", entries, err)
	}
}

func TestMemoriesSettingsValidRequestUpdatesConfig(t *testing.T) {
	home := t.TempDir()
	configPath := filepath.Join(home, "forebrain.yaml")
	const document = "features:\n  memories: true\nmemories:\n  max_unused_days: 30\n"
	if err := os.WriteFile(configPath, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	seedConfigDocument(t, db, document)
	env := (&process.Environment{Deps: &run.Deps{}, Root: home, ConfigPath: configPath, SQL: db}).WithDepsConfig(&appcfg.Root{})
	server := &Server{Home: home, Env: env}
	recorder := httptest.NewRecorder()
	server.handleMemoriesSettings(recorder, httptest.NewRequest(http.MethodPost, "/memories/settings", strings.NewReader(`{"feature_enabled":false}`)))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	loaded, err := server.Env.ComposedPersistedConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if loaded.EffectiveFeatures().Memories {
		t.Fatal("valid request did not turn the memory switch off")
	}
	if row := configSectionRow(t, db, "memories"); !strings.Contains(row, `"max_unused_days":30`) {
		t.Fatalf("a setting the request did not carry must keep its stored value: %s", row)
	}
}

func TestMemoriesSettingsStrictJSONAndStorePrecondition(t *testing.T) {
	home := t.TempDir()
	configPath := filepath.Join(home, "forebrain.yaml")
	original := "features:\n  memories: true\nmemories:\n  max_unused_days: 30\n"
	if err := os.WriteFile(configPath, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	seedConfigDocument(t, db, original)
	server := &Server{Home: home, Env: (&process.Environment{Root: home, ConfigPath: configPath, SQL: db, Deps: &run.Deps{}}).WithDepsConfig(&appcfg.Root{})}
	for _, body := range []string{`{"unknown":true}`, `{} {}`} {
		recorder := httptest.NewRecorder()
		server.handleMemoriesSettings(recorder, httptest.NewRequest(http.MethodPost, "/memories/settings", strings.NewReader(body)))
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("body=%q status=%d response=%q", body, recorder.Code, recorder.Body.String())
		}
	}
	recorder := httptest.NewRecorder()
	server.handleMemoriesSettings(recorder, httptest.NewRequest(http.MethodPost, "/memories/settings", strings.NewReader(`{"thread_id":"thread","feature_enabled":false}`)))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing store status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	if raw, err := os.ReadFile(configPath); err != nil || string(raw) != original {
		t.Fatalf("config file changed before store precondition: %q (%v)", raw, err)
	}
	if row := configSectionRow(t, db, "memories"); !strings.Contains(row, `"max_unused_days":30`) {
		t.Fatalf("stored section changed before store precondition: %s", row)
	}
}

// memoriesFilesServer builds a server with a real memory store, FTS index and
// one registered project, plus the roots its two scopes live at.
func memoriesFilesServer(t *testing.T) (*Server, memory.Root, memory.Root, string) {
	t.Helper()
	home := t.TempDir()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	const projectKey = "-Test-memfiles"
	runner := &run.Runner{Deps: &run.Deps{Home: home, WorkspaceRoot: filepath.Join(home, "workspace"), ProjectKey: projectKey}}
	roots, err := memory.ResolveRootsForAgent(runner.StateRoot())
	require.NoError(t, err)
	globalRoot := roots.Scope(memory.GlobalScope())
	projectRoot := roots.Scope(memory.Scope{Kind: memory.ScopeProject, Key: projectKey})
	require.NoError(t, os.MkdirAll(globalRoot.MemoryRoot, 0o755))
	require.NoError(t, os.MkdirAll(projectRoot.MemoryRoot, 0o755))

	store := memory.NewStore(db, "main")
	server := &Server{
		Home:        home,
		MemoryStore: store,
		Runner:      runner,
		Projects:    state.NewProjectStore(db, "main"),
	}
	project, err := server.Projects.Create(context.Background(), state.CreateProjectInput{
		Name: "memfiles", Root: t.TempDir(), ProjectKey: projectKey,
	})
	require.NoError(t, err)
	return server, globalRoot, projectRoot, project.ID
}

func writeMemoryFile(t *testing.T, root memory.Root, rel string, content string, modTime time.Time) string {
	t.Helper()
	path := filepath.Join(root.MemoryRoot, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	if !modTime.IsZero() {
		require.NoError(t, os.Chtimes(path, modTime, modTime))
	}
	return path
}

func memoriesGet(t *testing.T, s *Server, path string) *httptest.ResponseRecorder {
	t.Helper()
	rr := httptest.NewRecorder()
	s.handleMemoriesFilesList(rr, httptest.NewRequest(http.MethodGet, path, nil))
	return rr
}

func memoriesFileGet(t *testing.T, s *Server, path string) *httptest.ResponseRecorder {
	t.Helper()
	rr := httptest.NewRecorder()
	s.handleMemoriesFileRead(rr, httptest.NewRequest(http.MethodGet, path, nil))
	return rr
}

func memoriesFilePut(t *testing.T, s *Server, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, path, strings.NewReader(body))
	s.handleMemoriesFileWrite(rr, req)
	return rr
}

func memoriesFilesDelete(t *testing.T, s *Server, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	s.handleMemoriesFilesDelete(rr, req)
	return rr
}

func TestMemoriesFilesListPaginatesAndSorts(t *testing.T) {
	s, global, _, _ := memoriesFilesServer(t)
	base := time.Now().Add(-time.Hour)
	writeMemoryFile(t, global, "MEMORY.md", "# core", base)
	writeMemoryFile(t, global, "notes/older.md", "older", base.Add(time.Minute))
	writeMemoryFile(t, global, "notes/newest.md", "newest", base.Add(2*time.Minute))

	rr := memoriesGet(t, s, "/api/memories/files?scope=global&page_size=2")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	body := rr.Body.String()
	require.Contains(t, body, `"total":3`)
	require.Contains(t, body, `"page":1`)
	require.Contains(t, body, `"page_size":2`)
	// Default order: updated desc — the newest two files fill the first
	// page, and the second page carries what the first left out.
	require.Less(t, strings.Index(body, "notes/newest.md"), strings.Index(body, "notes/older.md"))
	require.NotContains(t, body, "MEMORY.md")

	// Ascending: the oldest two (MEMORY.md, notes/older.md) fill page one
	// and the newest file carries over to page two.
	rr = memoriesGet(t, s, "/api/memories/files?scope=global&page_size=2&page=2&sort=updated&order=asc")
	require.Equal(t, http.StatusOK, rr.Code)
	body = rr.Body.String()
	require.Contains(t, body, `"total":3`)
	require.Contains(t, body, "notes/newest.md")
	require.NotContains(t, body, "MEMORY.md")
	require.NotContains(t, body, "notes/older.md")
	// The core files carry their badge for the UI's lock column.
	rr = memoriesGet(t, s, "/api/memories/files?scope=global&page_size=50")
	require.Contains(t, rr.Body.String(), `"path":"MEMORY.md","size_bytes":6`)
	require.Contains(t, rr.Body.String(), `"core":true`)
}

func TestMemoriesFilesListSearchByContentAndName(t *testing.T) {
	s, global, _, _ := memoriesFilesServer(t)
	writeMemoryFile(t, global, "notes/in-body.md", "nothing special here except xylophone-unique-prose", time.Time{})
	writeMemoryFile(t, global, "notes/zebra-named.md", "plain prose", time.Time{})
	writeMemoryFile(t, global, "MEMORY.md", "# core", time.Time{})

	rr := memoriesGet(t, s, "/api/memories/files?scope=global&q=xylophone-unique-prose")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "notes/in-body.md")
	require.NotContains(t, rr.Body.String(), "zebra-named.md")

	// A keyword that only appears in a file's own name still finds the file —
	// FTS sees inside files, the name match keeps name-only hits reachable.
	rr = memoriesGet(t, s, "/api/memories/files?scope=global&q=zebra-named")
	require.Equal(t, http.StatusOK, rr.Code)
	require.Contains(t, rr.Body.String(), "notes/zebra-named.md")
}

// The table's 内容 column is the server's own read-only field: the first
// non-empty line, cut to a cell, and only for the rows on the page.
func TestMemoriesFilesListCarriesTheOpeningLineOfThePage(t *testing.T) {
	s, global, _, _ := memoriesFilesServer(t)
	writeMemoryFile(t, global, "notes/habit.md", "\n\nprefers short answers\nsecond line", time.Time{})
	writeMemoryFile(t, global, "notes/empty.md", "", time.Time{})
	writeMemoryFile(t, global, "notes/long.md", strings.Repeat("九", memoryFilePreviewRunes+10), time.Time{})

	previews := func(body string) map[string]string {
		var answer struct {
			Files []struct {
				Path    string `json:"path"`
				Preview string `json:"preview"`
			} `json:"files"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &answer))
		out := map[string]string{}
		for _, file := range answer.Files {
			out[file.Path] = file.Preview
		}
		return out
	}

	rr := memoriesGet(t, s, "/api/memories/files?scope=global&page_size=50")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	all := previews(rr.Body.String())
	require.Equal(t, "prefers short answers", all["notes/habit.md"])
	require.Equal(t, strings.Repeat("九", memoryFilePreviewRunes)+"…", all["notes/long.md"])
	require.Equal(t, "", all["notes/empty.md"])

	// Only the served page pays for a read: the rows on the other page carry
	// no line at all.
	rr = memoriesGet(t, s, "/api/memories/files?scope=global&page_size=1&sort=updated&order=desc")
	require.Equal(t, http.StatusOK, rr.Code)
	one := previews(rr.Body.String())
	require.Len(t, one, 1)
	for path, preview := range one {
		require.NotEqual(t, "notes/habit.md", path)
		require.Empty(t, preview)
	}
}

func TestMemoriesFileReadGuards(t *testing.T) {
	s, global, _, _ := memoriesFilesServer(t)
	writeMemoryFile(t, global, "MEMORY.md", "# core content", time.Time{})
	outside := writeMemoryFile(t, memory.Root{MemoryRoot: t.TempDir()}, "secret.md", "x", time.Time{})
	testkit.SymlinkOrSkip(t, outside, filepath.Join(global.MemoryRoot, "linked.md"))

	rr := memoriesFileGet(t, s, "/api/memories/file?scope=global&path=MEMORY.md")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "# core content")
	require.Contains(t, rr.Body.String(), `"core":true`)

	rr = memoriesFileGet(t, s, "/api/memories/file?scope=global&path=..%2F..%2Fsecret.md")
	require.Equal(t, http.StatusBadRequest, rr.Code)

	rr = memoriesFileGet(t, s, "/api/memories/file?scope=global&path=linked.md")
	require.Equal(t, http.StatusBadRequest, rr.Code)
}

func TestMemoriesFileWriteWhitelistAndGuards(t *testing.T) {
	s, global, _, _ := memoriesFilesServer(t)

	rr := memoriesFilePut(t, s, "/api/memories/file?scope=global&path=notes/fresh.md", `{"content":"new note"}`)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	raw, err := os.ReadFile(filepath.Join(global.MemoryRoot, "notes", "fresh.md"))
	require.NoError(t, err)
	require.Equal(t, "new note", string(raw))

	// Anything outside the memory-prose whitelist cannot be created here.
	rr = memoriesFilePut(t, s, "/api/memories/file?scope=global&path=notes/run.sh", `{"content":"#!/bin/sh"}`)
	require.Equal(t, http.StatusBadRequest, rr.Code)
	require.NoFileExists(t, filepath.Join(global.MemoryRoot, "notes", "run.sh"))

	// Overwriting an existing file needs no whitelist — it is already memory.
	writeMemoryFile(t, global, "MEMORY.md", "# before", time.Time{})
	rr = memoriesFilePut(t, s, "/api/memories/file?scope=global&path=MEMORY.md", `{"content":"# after"}`)
	require.Equal(t, http.StatusOK, rr.Code)
	raw, err = os.ReadFile(filepath.Join(global.MemoryRoot, "MEMORY.md"))
	require.NoError(t, err)
	require.Equal(t, "# after", string(raw))

	rr = memoriesFilePut(t, s, "/api/memories/file?scope=global&path=../escape.md", `{"content":"x"}`)
	require.Equal(t, http.StatusBadRequest, rr.Code)
}

func TestMemoriesFilesDeleteRefusesCoreAndEscapes(t *testing.T) {
	s, global, _, _ := memoriesFilesServer(t)
	writeMemoryFile(t, global, "MEMORY.md", "# core", time.Time{})
	writeMemoryFile(t, global, "notes/disposable.md", "bye", time.Time{})

	post := func(body string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/memories/files/delete?scope=global", strings.NewReader(body))
		s.handleMemoriesFilesDelete(rr, req)
		return rr
	}
	rr := post(`{"paths":["MEMORY.md"]}`)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Contains(t, rr.Body.String(), "core memory files can be edited or cleared, not deleted")
	require.FileExists(t, filepath.Join(global.MemoryRoot, "MEMORY.md"))

	// The core rule holds for the file, however the path is spelled: a "./"
	// prefix or a second link to the same file is still the core file.
	require.NoError(t, os.Link(filepath.Join(global.MemoryRoot, "MEMORY.md"), filepath.Join(global.MemoryRoot, "alias.md")))
	rr = post(`{"paths":["./MEMORY.md","alias.md"]}`)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Contains(t, rr.Body.String(), `"deleted":0`)
	require.FileExists(t, filepath.Join(global.MemoryRoot, "MEMORY.md"))
	require.FileExists(t, filepath.Join(global.MemoryRoot, "alias.md"))

	// Only regular files are deleted one at a time; a directory is not one.
	rr = post(`{"paths":["notes"]}`)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Contains(t, rr.Body.String(), "not a regular file")
	require.DirExists(t, filepath.Join(global.MemoryRoot, "notes"))

	rr = post(`{"paths":["notes/disposable.md","../escape.md"]}`)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Contains(t, rr.Body.String(), `"deleted":1`)
	require.NoFileExists(t, filepath.Join(global.MemoryRoot, "notes", "disposable.md"))

	rr = post(`{"paths":[]}`)
	require.Equal(t, http.StatusBadRequest, rr.Code)
}

func TestMemoriesFilesProjectScopeBoundaries(t *testing.T) {
	s, _, projectRoot, projectID := memoriesFilesServer(t)
	writeMemoryFile(t, projectRoot, "project-only.md", "mine", time.Time{})

	rr := memoriesGet(t, s, "/api/memories/files?scope=project&project_id="+projectID)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "project-only.md")

	// Another agent's project is not addressable from this one.
	db2 := s.MemoryStore.DB
	other, err := state.NewProjectStore(db2, "someone-else").Create(context.Background(), state.CreateProjectInput{Name: "theirs", Root: t.TempDir(), ProjectKey: "-Test-theirs"})
	require.NoError(t, err)
	rr = memoriesGet(t, s, "/api/memories/files?scope=project&project_id="+other.ID)
	require.Equal(t, http.StatusNotFound, rr.Code)

	// A project with no independent memory scope has nothing to list.
	empty, err := s.Projects.Create(context.Background(), state.CreateProjectInput{Name: "nokey", Root: t.TempDir()})
	require.NoError(t, err)
	rr = memoriesGet(t, s, "/api/memories/files?scope=project&project_id="+empty.ID)
	require.Equal(t, http.StatusBadRequest, rr.Code)

	rr = memoriesGet(t, s, "/api/memories/files")
	require.Equal(t, http.StatusBadRequest, rr.Code)
}

func TestMemoriesResetGlobalAndProjectScopes(t *testing.T) {
	s, globalRoot, projectRoot, projectID := memoriesFilesServer(t)
	writeMemoryFile(t, globalRoot, "MEMORY.md", "# global", time.Time{})
	writeMemoryFile(t, projectRoot, "MEMORY.md", "# project", time.Time{})

	reset := func(body string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/memories/reset", strings.NewReader(body))
		s.handleMemoriesReset(rr, req)
		return rr
	}

	// scope=global clears only the agent's cross-project memory.
	rr := reset(`{"scope":"global"}`)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), `"scope":"global"`)
	entries, err := os.ReadDir(globalRoot.MemoryRoot)
	require.NoError(t, err)
	require.Empty(t, entries)
	require.FileExists(t, filepath.Join(projectRoot.MemoryRoot, "MEMORY.md"))

	// scope=project clears the named project; the caller's own project key
	// is what the memory engine keys on, not the route's session.
	rr = reset(`{"scope":"project","project_id":"` + projectID + `"}`)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Contains(t, rr.Body.String(), `"scope":"project"`)
	entries, err = os.ReadDir(projectRoot.MemoryRoot)
	require.NoError(t, err)
	require.Empty(t, entries)

	// Malformed asks are refused, not guessed.
	for _, body := range []string{`{"scope":"bogus"}`, `{"scope":"project"}`, `{"unknown":1}`} {
		rr = reset(body)
		require.Equal(t, http.StatusBadRequest, rr.Code, body)
	}
}

// TestMemoriesFilesSkipHiddenEntries pins the rule that a memory root's hidden
// entries — its own .git bookkeeping above all, since a root is a git
// repository by design — are not memory: they are neither listed nor readable,
// writable or deletable through the file manager. The agent-side walker in
// pkg/memory/backend.go applies the same rule.
func TestMemoriesFilesSkipHiddenEntries(t *testing.T) {
	s, global, _, _ := memoriesFilesServer(t)
	writeMemoryFile(t, global, "MEMORY.md", "# core", time.Time{})
	writeMemoryFile(t, global, "notes/x.md", "note body", time.Time{})
	writeMemoryFile(t, global, "extensions/ad_hoc/notes/y.md", "adhoc", time.Time{})
	// The root's own git metadata, laid out exactly as resetGitBaseline leaves it.
	writeMemoryFile(t, global, ".git/config", "[core]\n\trepositoryformatversion = 0", time.Time{})
	writeMemoryFile(t, global, ".git/objects/0a/bcdef", "blob", time.Time{})

	rr := memoriesGet(t, s, "/api/memories/files?scope=global&page_size=50")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	body := rr.Body.String()
	require.Contains(t, body, `"total":3`)
	require.Contains(t, body, "MEMORY.md")
	require.Contains(t, body, "notes/x.md")
	require.Contains(t, body, "extensions/ad_hoc/notes/y.md")
	require.NotContains(t, body, ".git")

	// Read and write refuse a hidden path, whether the first segment is the
	// .git directory or any other dot-named entry.
	for _, rel := range []string{".git/config", ".git/objects/0a/bcdef"} {
		rr = memoriesFileGet(t, s, "/api/memories/file?scope=global&path="+rel)
		require.Equal(t, http.StatusBadRequest, rr.Code, rel)
		rr = memoriesFilePut(t, s, "/api/memories/file?scope=global&path="+rel, `{"content":"x"}`)
		require.Equal(t, http.StatusBadRequest, rr.Code, rel)
	}

	// Delete refuses them too, and the metadata survives untouched.
	rr = memoriesFilesDelete(t, s, "/api/memories/files/delete?scope=global", `{"paths":[".git/config",".git/objects/0a/bcdef"]}`)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), `"deleted":0`)
	require.FileExists(t, filepath.Join(global.MemoryRoot, ".git", "config"))
	require.FileExists(t, filepath.Join(global.MemoryRoot, ".git", "objects", "0a", "bcdef"))

	// Ordinary memory files are unaffected: list, read and write still work.
	rr = memoriesFileGet(t, s, "/api/memories/file?scope=global&path=notes/x.md")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "note body")
	rr = memoriesFilePut(t, s, "/api/memories/file?scope=global&path=extensions/ad_hoc/notes/y.md", `{"content":"updated"}`)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	raw, err := os.ReadFile(filepath.Join(global.MemoryRoot, "extensions", "ad_hoc", "notes", "y.md"))
	require.NoError(t, err)
	require.Equal(t, "updated", string(raw))
}

// The file service refuses a new note whose name is not the store's own
// stamped shape: a hand-spelled name under the notes directory would be listed
// but never injected or consolidated. The answer keeps the path-rejection
// shape every other refusal under that endpoint has.
func TestMemoriesFileWriteRefusesMalformedNoteName(t *testing.T) {
	s, global, _, _ := memoriesFilesServer(t)
	rr := memoriesFilePut(t, s, "/api/memories/file?scope=global&path=extensions/ad_hoc/notes/my-note.md", `{"content":"x"}`)
	require.Equal(t, http.StatusBadRequest, rr.Code)
	require.Contains(t, rr.Body.String(), "path must stay inside the memory root")
	require.NoFileExists(t, filepath.Join(global.MemoryRoot, "extensions", "ad_hoc", "notes", "my-note.md"))
}

// newSessionMemoriesServer builds a server whose session store and memory
// roots share one state home: the shape the route runs under in production.
func newSessionMemoriesServer(t *testing.T) (*Server, string) {
	t.Helper()
	home := t.TempDir()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	workspace := filepath.Join(home, "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	roots, err := memory.ResolveRootsForAgent(workspace)
	if err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	projectKey := state.ProjectKeyForRoot(cwd)
	root := roots.Scope(memory.Scope{Kind: memory.ScopeProject, Key: projectKey})
	if err := os.MkdirAll(root.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureAt(ctx, "s-web", "s-web", state.SessionBirth{Cwd: cwd}); err != nil {
		t.Fatal(err)
	}
	runner := &run.Runner{Deps: &run.Deps{Home: home, WorkspaceRoot: workspace}}
	return &Server{Home: home, Sessions: store, Runner: runner}, root.MemoryRoot
}

func freezeSessionManifest(t *testing.T, server *Server, session, instruction string, manifest *memory.InstructionManifest) {
	t.Helper()
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	key := memory.MemoryInstructionStateKey + "|rc00|manifest-test"
	if _, ok, err := server.Sessions.FreezeSessionPromptStateWithManifest(context.Background(), session, key, instruction, key+memory.MemoryInstructionManifestSuffix, string(encoded)); err != nil || !ok {
		t.Fatalf("freeze: ok=%v err=%v", ok, err)
	}
}

// TestSessionMemoriesServesRecallShape runs the route against a session with
// an injected manifest and one read: the response is the shared collector's
// MemoryRecall JSON, not a gateway-local dialect.
func TestSessionMemoriesServesRecallShape(t *testing.T) {
	server, memoryRoot := newSessionMemoriesServer(t)
	freezeSessionManifest(t, server, "s-web", "instruction", &memory.InstructionManifest{Entries: []memory.ManifestEntry{{
		Scope:  "project",
		Path:   "memory_summary.md",
		Kind:   memory.RecallKindSummary,
		Source: memory.RecallSourceInjected,
		Tokens: 9,
		Snapshot: &memory.RecallSnapshot{StartLine: 1, Lines: []memory.RecallSnapshotLine{
			{Number: 1, Text: "rule one"},
			{Number: 2, Text: "rule two"},
		}},
	}}})
	// One memories_read on the same file, plus a citation naming it.
	args := `{"path":"extensions/ad_hoc/notes/read.md"}`
	call := llm.AssistantMessage(nil, llm.ToolCall{ID: "c1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "memories_read", Arguments: args}})
	if _, err := server.Sessions.AppendStructuredMessageForRun(context.Background(), "s-web", "", "assistant", "calling", "", state.MessagePartsJSON(call, ""), "", "", "", "", state.MessageExecTiming{}); err != nil {
		t.Fatal(err)
	}
	result, err := json.Marshal(memory.ReadResponse{Path: "extensions/ad_hoc/notes/read.md", StartLineNumber: 1, Content: "read line"})
	if err != nil {
		t.Fatal(err)
	}
	toolMsg := llm.ToolResultMessage("c1", llm.Text(string(result)))
	if _, err := server.Sessions.AppendStructuredMessageForRun(context.Background(), "s-web", "", "tool", "", "", state.MessagePartsJSON(toolMsg, ""), "", "", "", "", state.MessageExecTiming{}); err != nil {
		t.Fatal(err)
	}
	answer := llm.AssistantMessage([]llm.ContentPart{llm.Text("answer")})
	answer.MemoryCitation = &llm.MemoryCitation{Entries: []llm.MemoryCitationEntry{{Path: "memory_summary.md", LineStart: 1, LineEnd: 2, Note: "used"}}}
	if _, err := server.Sessions.AppendStructuredMessageForRun(context.Background(), "s-web", "", "assistant", "answer", "", state.MessagePartsJSON(answer, ""), "", "", "", "", state.MessageExecTiming{}); err != nil {
		t.Fatal(err)
	}
	_ = memoryRoot

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/chat/sessions/s-web/memories", nil)
	request = request.WithContext(context.WithValue(request.Context(), ParamsKey, Params{{Key: "id", Value: "s-web"}}))
	server.handleSessionMemories(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	var recall memory.MemoryRecall
	if err := json.Unmarshal(recorder.Body.Bytes(), &recall); err != nil {
		t.Fatalf("response is not MemoryRecall JSON: %v: %s", err, recorder.Body.String())
	}
	if len(recall.Recalled) != 2 {
		t.Fatalf("recalled = %d, want the injected summary and the read note", len(recall.Recalled))
	}
	if len(recall.Cited) != 1 || !recall.Cited[0].Available {
		t.Fatalf("cited = %+v, want the matched available citation", recall.Cited)
	}
	if recall.Counts.Recalled != 2 || recall.Counts.Cited != 1 || recall.Counts.CitedPercent != 50 {
		t.Fatalf("counts wrong: %+v", recall.Counts)
	}
}

// TestSessionMemoriesEmptyForNewSession keeps the new-session contract: a
// session with no manifest and no memory tools is an empty recall with zero
// counts — never an "unavailable" state.
func TestSessionMemoriesEmptyForNewSession(t *testing.T) {
	server, _ := newSessionMemoriesServer(t)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/chat/sessions/s-web/memories", nil)
	request = request.WithContext(context.WithValue(request.Context(), ParamsKey, Params{{Key: "id", Value: "s-web"}}))
	server.handleSessionMemories(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	var recall memory.MemoryRecall
	if err := json.Unmarshal(recorder.Body.Bytes(), &recall); err != nil {
		t.Fatal(err)
	}
	if len(recall.Recalled) != 0 || len(recall.Cited) != 0 || recall.Counts.Recalled != 0 || recall.Counts.CitedPercent != 0 {
		t.Fatalf("empty recall expected: %+v", recall)
	}
}

// TestSessionMemoriesForeignSessionIs404 keeps the per-session reads' rule: an
// unknown or foreign id is 404, never an empty answer that reads as "nothing
// recalled".
func TestSessionMemoriesForeignSessionIs404(t *testing.T) {
	server, _ := newSessionMemoriesServer(t)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/chat/sessions/ghost/memories", nil)
	request = request.WithContext(context.WithValue(request.Context(), ParamsKey, Params{{Key: "id", Value: "ghost"}}))
	server.handleSessionMemories(recorder, request)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
	}
}
