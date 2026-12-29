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

// memoriesSettingsServer builds the settings surface over one state database
// holding the given forebrain.yaml document: the file is on disk, its sections
// are seeded into the state database, and the memory store is bound to that
// same database for the primary agent "main". The runtime configuration the
// server holds is the empty root — the switch a fresh process starts on — so a
// read of the stored value can be told apart from a read of the running one.
func memoriesSettingsServer(t *testing.T, document string) (*Server, *memory.Store) {
	t.Helper()
	home := t.TempDir()
	configPath := filepath.Join(home, "forebrain.yaml")
	if err := os.WriteFile(configPath, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	seedConfigDocument(t, db, document)
	env := (&process.Environment{Deps: &run.Deps{}, Root: home, ConfigPath: configPath, SQL: db}).WithDepsConfig(&appcfg.Root{})
	store := memory.NewStore(db, "main")
	return &Server{Home: home, Env: env, MemoryStore: store}, store
}

func memoriesSettingsAnswer(t *testing.T, recorder *httptest.ResponseRecorder) memory.Settings {
	t.Helper()
	var answer struct {
		Settings memory.Settings `json:"settings"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
		t.Fatalf("body=%q: %v", recorder.Body.String(), err)
	}
	return answer.Settings
}

// TestMemoriesSettingsGetAnswersStoredSwitchNotRuntime pins what the settings
// page draws its toggle from: the stored switch, the same value a write
// answers with, never the switch the running process still holds. A process
// started with memory on would otherwise keep answering "on" for its whole
// life, whatever the settings page saved.
func TestMemoriesSettingsGetAnswersStoredSwitchNotRuntime(t *testing.T) {
	server, _ := memoriesSettingsServer(t, "features:\n  memories: false\n")
	recorder := httptest.NewRecorder()
	server.handleMemoriesSettings(recorder, httptest.NewRequest(http.MethodGet, "/memories/settings", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	if settings := memoriesSettingsAnswer(t, recorder); settings.Enabled {
		t.Fatalf("GET answered the running process's switch (enabled=%v) body=%q", settings.Enabled, recorder.Body.String())
	}
}

// TestMemoriesSettingsWriteIsVisibleToTheNextRead pins that the write and the
// read answer with one value: a save followed by a read must not show the
// switch it replaced.
func TestMemoriesSettingsWriteIsVisibleToTheNextRead(t *testing.T) {
	server, _ := memoriesSettingsServer(t, "features:\n  memories: true\n")
	write := httptest.NewRecorder()
	server.handleMemoriesSettings(write, httptest.NewRequest(http.MethodPost, "/memories/settings", strings.NewReader(`{"feature_enabled":false}`)))
	if write.Code != http.StatusOK {
		t.Fatalf("write status=%d body=%q", write.Code, write.Body.String())
	}
	read := httptest.NewRecorder()
	server.handleMemoriesSettings(read, httptest.NewRequest(http.MethodGet, "/memories/settings", nil))
	if read.Code != http.StatusOK {
		t.Fatalf("read status=%d body=%q", read.Code, read.Body.String())
	}
	if read.Body.String() != write.Body.String() {
		t.Fatalf("the read answered %q after the write answered %q", read.Body.String(), write.Body.String())
	}
	if settings := memoriesSettingsAnswer(t, read); settings.Enabled {
		t.Fatalf("the saved switch reads as enabled=%v body=%q", settings.Enabled, read.Body.String())
	}
}

// TestMemoriesSettingsGetNeedsAStateDatabase pins the one precondition a
// settings read has: with no state database there is nothing to read the
// switch from, and an empty answer must not be passed off as "memory off".
func TestMemoriesSettingsGetNeedsAStateDatabase(t *testing.T) {
	server := &Server{Home: t.TempDir()}
	recorder := httptest.NewRecorder()
	server.handleMemoriesSettings(recorder, httptest.NewRequest(http.MethodGet, "/memories/settings", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	if got := strings.TrimSpace(recorder.Body.String()); got != "memory settings unavailable" {
		t.Fatalf("body=%q, want the unavailable message", got)
	}
}

// TestMemoriesSettingsUnknownThreadChangesNothing pins the answer a thread id
// no conversation of this agent owns gets: refused, and neither half of the
// save landed.
func TestMemoriesSettingsUnknownThreadChangesNothing(t *testing.T) {
	server, store := memoriesSettingsServer(t, "features:\n  memories: true\nmemories:\n  max_unused_days: 30\n")
	recorder := httptest.NewRecorder()
	server.handleMemoriesSettings(recorder, httptest.NewRequest(http.MethodPost, "/memories/settings", strings.NewReader(`{"feature_enabled":false,"thread_id":"missing-thread"}`)))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	if got := strings.TrimSpace(recorder.Body.String()); got != "会话不存在" {
		t.Fatalf("body=%q, want the not-found message", got)
	}
	stored, err := server.Env.ComposedPersistedConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !stored.EffectiveFeatures().Memories {
		t.Fatal("a refused save turned the memory switch off")
	}
	if row := configSectionRow(t, store.DB, "features"); !strings.Contains(row, `"memories":true`) {
		t.Fatalf("stored features section changed by a refused save: %s", row)
	}
	if row := configSectionRow(t, store.DB, "memories"); !strings.Contains(row, `"max_unused_days":30`) {
		t.Fatalf("stored section changed by a refused save: %s", row)
	}
}

// TestMemoriesSettingsBatchThreadRefusalLeavesSwitchUnchanged pins the batch
// rule on the settings surface: a batch project's conversation is refused, and
// the switch stored a moment earlier is put back, so the refusal leaves the
// switch as it was.
func TestMemoriesSettingsBatchThreadRefusalLeavesSwitchUnchanged(t *testing.T) {
	server, store := memoriesSettingsServer(t, "features:\n  memories: false\n")
	ctx := context.Background()
	project, err := state.NewProjectStore(store.DB, "main").Create(ctx, state.CreateProjectInput{Name: "batch", Root: t.TempDir(), ProjectType: state.ProjectTypeBatch})
	require.NoError(t, err)
	require.NoError(t, state.NewSessionStore(store.DB, "main").EnsureAt(ctx, "batch-run", "batch-run", state.SessionBirth{ProjectID: project.ID}))
	recorder := httptest.NewRecorder()
	server.handleMemoriesSettings(recorder, httptest.NewRequest(http.MethodPost, "/memories/settings", strings.NewReader(`{"feature_enabled":true,"thread_id":"batch-run"}`)))
	if recorder.Code != http.StatusConflict {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	if got := strings.TrimSpace(recorder.Body.String()); got != "后台跑批项目不使用记忆" {
		t.Fatalf("body=%q, want the batch rule's message", got)
	}
	stored, err := server.Env.ComposedPersistedConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stored.EffectiveFeatures().Memories {
		t.Fatal("a refused thread switch left the memory switch on")
	}
	var mode string
	if err := store.DB.QueryRowContext(ctx, `SELECT memory_mode FROM fb_sessions WHERE id='batch-run'`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != memory.ThreadMemoryDisabled {
		t.Fatalf("memory_mode=%q, want %q", mode, memory.ThreadMemoryDisabled)
	}
}

// TestMemoriesSettingsThreadIDNeedsTheSwitch pins what a request naming a
// conversation but no switch means: no mode can be derived for the
// conversation, so it is refused instead of answered as a save that did
// nothing.
func TestMemoriesSettingsThreadIDNeedsTheSwitch(t *testing.T) {
	server, store := memoriesSettingsServer(t, "features:\n  memories: true\n")
	ctx := context.Background()
	require.NoError(t, state.NewSessionStore(store.DB, "main").Ensure(ctx, "s-thread", "s-thread"))
	modeOf := func() string {
		t.Helper()
		var mode string
		if err := store.DB.QueryRowContext(ctx, `SELECT memory_mode FROM fb_sessions WHERE id='s-thread'`).Scan(&mode); err != nil {
			t.Fatal(err)
		}
		return mode
	}
	before := modeOf()
	recorder := httptest.NewRecorder()
	server.handleMemoriesSettings(recorder, httptest.NewRequest(http.MethodPost, "/memories/settings", strings.NewReader(`{"thread_id":"s-thread"}`)))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	if got := strings.TrimSpace(recorder.Body.String()); got != "feature_enabled is required when thread_id is given" {
		t.Fatalf("body=%q, want the switch-required message", got)
	}
	if after := modeOf(); after != before {
		t.Fatalf("memory_mode=%q after the refused request, want %q", after, before)
	}
}

// TestMemoriesSettingsStoreFailureWritesNothing pins that a failure on the
// conversation half of a save leaves the switch as it was stored: either both
// halves land or neither does.
func TestMemoriesSettingsStoreFailureWritesNothing(t *testing.T) {
	server, store := memoriesSettingsServer(t, "features:\n  memories: true\n")
	ctx := context.Background()
	closed, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "closed.sqlite"))
	require.NoError(t, err)
	require.NoError(t, closed.Close())
	server.MemoryStore = memory.NewStore(closed, "main")
	recorder := httptest.NewRecorder()
	server.handleMemoriesSettings(recorder, httptest.NewRequest(http.MethodPost, "/memories/settings", strings.NewReader(`{"feature_enabled":false,"thread_id":"s-thread"}`)))
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	stored, err := server.Env.ComposedPersistedConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !stored.EffectiveFeatures().Memories {
		t.Fatal("a failed save turned the memory switch off")
	}
	if row := configSectionRow(t, store.DB, "features"); !strings.Contains(row, `"memories":true`) {
		t.Fatalf("stored features section changed by a failed save: %s", row)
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

// F15 (plan 610): a session-scoped reset names its session, in the query
// parameter the gateway has always taken or in the body field the endpoint
// now accepts, and a reset that names no session is refused with a message
// saying which parameter is missing — never one that points the caller at the
// wider all-scope wipe.
func TestMemoriesResetSessionScopeNeedsSessionID(t *testing.T) {
	s, globalRoot, _, _ := memoriesFilesServer(t)
	ctx := context.Background()
	sessionRoot := t.TempDir()
	project, err := s.Projects.Create(ctx, state.CreateProjectInput{Name: "memreset", Root: sessionRoot})
	require.NoError(t, err)
	require.NoError(t, state.NewSessionStore(s.MemoryStore.DB, "main").Ensure(ctx, "s-mem", "s-mem"))
	require.NoError(t, s.Projects.BindSession(ctx, "s-mem", project.ID))
	roots, err := memory.ResolveRootsForAgent(s.Runner.StateRoot())
	require.NoError(t, err)
	sessionScope := roots.Scope(memory.Scope{Kind: memory.ScopeProject, Key: state.ProjectKeyForRoot(sessionRoot)})

	reset := func(target, body string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		s.handleMemoriesReset(rr, httptest.NewRequest(http.MethodPost, target, strings.NewReader(body)))
		return rr
	}

	// No session named at all: an empty body, an empty object, or a bare
	// session scope all get the same refusal, and it names the parameter that
	// is missing without offering the all-scope wipe as the way out.
	const needsSession = "session memory reset requires session_id (query parameter or session_id body field)"
	for _, body := range []string{"", "{}", `{"scope":"session"}`} {
		rr := reset("/api/memories/reset", body)
		require.Equal(t, http.StatusBadRequest, rr.Code, body)
		require.Equal(t, needsSession, strings.TrimSpace(rr.Body.String()), body)
		require.NotContains(t, rr.Body.String(), "all")
		require.NotContains(t, rr.Body.String(), "{")
	}

	// The body stays strict JSON: an unknown field is refused, not ignored.
	rr := reset("/api/memories/reset", `{"scope":"session","session_id":"s-mem","extra":1}`)
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), `unknown field "extra"`)

	// The body field names the session and clears that session's own project
	// scope, leaving the agent's global memory alone.
	writeMemoryFile(t, sessionScope, "MEMORY.md", "# session", time.Time{})
	writeMemoryFile(t, globalRoot, "MEMORY.md", "# global", time.Time{})
	rr = reset("/api/memories/reset", `{"scope":"session","session_id":"s-mem"}`)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), `"scope":"session"`)
	entries, err := os.ReadDir(sessionScope.MemoryRoot)
	require.NoError(t, err)
	require.Empty(t, entries)
	require.FileExists(t, filepath.Join(globalRoot.MemoryRoot, "MEMORY.md"))

	// The query parameter the endpoint has always taken still names it too.
	writeMemoryFile(t, sessionScope, "MEMORY.md", "# session again", time.Time{})
	rr = reset("/api/memories/reset?session_id=s-mem", "")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	entries, err = os.ReadDir(sessionScope.MemoryRoot)
	require.NoError(t, err)
	require.Empty(t, entries)
	require.FileExists(t, filepath.Join(globalRoot.MemoryRoot, "MEMORY.md"))
}

// A session that carries no project — bound to none, or unknown to this agent —
// has nothing to reset in the session scope, and the refusal names the scopes
// that can be asked for instead, never the all-scope wipe.
func TestMemoriesResetSessionWithoutProjectNamesScope(t *testing.T) {
	s, _, _, _ := memoriesFilesServer(t)
	ctx := context.Background()
	require.NoError(t, state.NewSessionStore(s.MemoryStore.DB, "main").Ensure(ctx, "s-orphan", "s-orphan"))
	const noProject = "this session has no project memory scope to reset; specify scope=project with project_id or scope=global"
	for _, ask := range []struct{ target, body string }{
		{"/api/memories/reset?session_id=s-orphan", ""},
		{"/api/memories/reset", `{"scope":"session","session_id":"s-orphan"}`},
		{"/api/memories/reset?session_id=never-seen", ""},
	} {
		rr := httptest.NewRecorder()
		s.handleMemoriesReset(rr, httptest.NewRequest(http.MethodPost, ask.target, strings.NewReader(ask.body)))
		require.Equal(t, http.StatusBadRequest, rr.Code, ask.target+" "+ask.body)
		require.Equal(t, noProject, strings.TrimSpace(rr.Body.String()), ask.target+" "+ask.body)
		require.NotContains(t, rr.Body.String(), "all")
	}
}

// The explicit all-scope wipe is not hurt by any of the above: it still clears
// every scope of the agent in one call.
func TestMemoriesResetAllScopeWipesEveryScope(t *testing.T) {
	s, globalRoot, projectRoot, _ := memoriesFilesServer(t)
	writeMemoryFile(t, globalRoot, "MEMORY.md", "# global", time.Time{})
	writeMemoryFile(t, projectRoot, "MEMORY.md", "# project", time.Time{})

	rr := httptest.NewRecorder()
	s.handleMemoriesReset(rr, httptest.NewRequest(http.MethodPost, "/api/memories/reset", strings.NewReader(`{"scope":"all"}`)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), `"scope":"all"`)
	for _, root := range []memory.Root{globalRoot, projectRoot} {
		entries, err := os.ReadDir(root.MemoryRoot)
		require.NoError(t, err)
		require.Empty(t, entries)
	}
}

// F15 (plan 610): the store half and the file half of a reset cannot be one
// transaction, so when the rows are already gone and the file cleanup then
// fails the answer says exactly that instead of a bare I/O error — and asking
// for the same reset again converges once the file half can run.
func TestMemoriesResetReportsHalfClearedOnFileFailure(t *testing.T) {
	s, globalRoot, projectRoot, projectID := memoriesFilesServer(t)
	writeMemoryFile(t, globalRoot, "MEMORY.md", "# global", time.Time{})
	writeMemoryFile(t, projectRoot, "MEMORY.md", "# project", time.Time{})
	const halfCleared = "memory store rows were reset but file cleanup failed: "

	// A symlinked memory root is what memory.Clear refuses; the store rows are
	// already deleted by then.
	saved := filepath.Join(t.TempDir(), "saved-project")
	require.NoError(t, os.Rename(projectRoot.MemoryRoot, saved))
	require.NoError(t, os.Symlink(saved, projectRoot.MemoryRoot))
	scopeAsk := `{"scope":"project","project_id":"` + projectID + `"}`
	rr := httptest.NewRecorder()
	s.handleMemoriesReset(rr, httptest.NewRequest(http.MethodPost, "/api/memories/reset", strings.NewReader(scopeAsk)))
	require.Equal(t, http.StatusInternalServerError, rr.Code, rr.Body.String())
	require.True(t, strings.HasPrefix(strings.TrimSpace(rr.Body.String()), halfCleared), rr.Body.String())

	// Restoring the root and repeating the very same request finishes the job.
	require.NoError(t, os.Remove(projectRoot.MemoryRoot))
	require.NoError(t, os.Rename(saved, projectRoot.MemoryRoot))
	rr = httptest.NewRecorder()
	s.handleMemoriesReset(rr, httptest.NewRequest(http.MethodPost, "/api/memories/reset", strings.NewReader(scopeAsk)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	entries, err := os.ReadDir(projectRoot.MemoryRoot)
	require.NoError(t, err)
	require.Empty(t, entries)

	// The all-scope wipe reports the same half-state the same way.
	savedGlobal := filepath.Join(t.TempDir(), "saved-global")
	require.NoError(t, os.Rename(globalRoot.MemoryRoot, savedGlobal))
	require.NoError(t, os.Symlink(savedGlobal, globalRoot.MemoryRoot))
	rr = httptest.NewRecorder()
	s.handleMemoriesReset(rr, httptest.NewRequest(http.MethodPost, "/api/memories/reset", strings.NewReader(`{"scope":"all"}`)))
	require.Equal(t, http.StatusInternalServerError, rr.Code, rr.Body.String())
	require.True(t, strings.HasPrefix(strings.TrimSpace(rr.Body.String()), halfCleared), rr.Body.String())
}

// F16 (plan 610): the write ceiling is the decoded content size, so a memory
// file that fits it is accepted however its JSON spelled the text — one
// escaped rune costs 6 wire bytes where the rune itself is 3.
func TestMemoriesFileWriteAcceptsEscapedNonASCIIContent(t *testing.T) {
	s, global, _, _ := memoriesFilesServer(t)
	const runes = 400000
	escaped := `{"content":"` + strings.Repeat(`\u4e2d`, runes) + `"}`
	// The 1.2 MB of UTF-8 the escapes spell fits the 2 MiB ceiling; the 2.4 MB
	// of JSON that spells it is what the old wire limit refused.
	require.Less(t, 3*runes, memory.MemoryFileMaxBytes)
	require.Greater(t, len(escaped), memory.MemoryFileMaxBytes+1<<16)

	rr := memoriesFilePut(t, s, "/api/memories/file?scope=global&path=notes/zh.md", escaped)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	raw, err := os.ReadFile(filepath.Join(global.MemoryRoot, "notes", "zh.md"))
	require.NoError(t, err)
	require.Len(t, raw, 3*runes)
	require.Equal(t, runes, strings.Count(string(raw), "中"))

	// A small Chinese note still round-trips as itself.
	rr = memoriesFilePut(t, s, "/api/memories/file?scope=global&path=notes/small.md", `{"content":"你好，记忆"}`)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	raw, err = os.ReadFile(filepath.Join(global.MemoryRoot, "notes", "small.md"))
	require.NoError(t, err)
	require.Equal(t, "你好，记忆", string(raw))

	// The content ceiling itself is unchanged: decoded content over 2 MiB gets
	// the answer it has always got, and nothing lands on disk.
	rr = memoriesFilePut(t, s, "/api/memories/file?scope=global&path=notes/big.md", `{"content":"`+strings.Repeat("x", memory.MemoryFileMaxBytes+1)+`"}`)
	require.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "content exceeds the 2 MiB write limit")
	require.NoFileExists(t, filepath.Join(global.MemoryRoot, "notes", "big.md"))

	// A wire body past the escaped budget is refused as too large rather than
	// as malformed JSON.
	rr = memoriesFilePut(t, s, "/api/memories/file?scope=global&path=notes/huge.md", `{"content":"`+strings.Repeat(`\u4e2d`, 2200000)+`"}`)
	require.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "request body too large")
	require.NoFileExists(t, filepath.Join(global.MemoryRoot, "notes", "huge.md"))
}

// F16 (plan 610): the write endpoint reads one JSON document and nothing
// after it, the rule the settings endpoint has always kept; trailing content
// is refused instead of silently dropped.
func TestMemoriesFileWriteRefusesTrailingJSON(t *testing.T) {
	s, global, _, _ := memoriesFilesServer(t)
	for _, body := range []string{
		`{"content":"first"}{"content":"second"}`,
		`{"content":"first"} {}`,
		`{"content":"first"} tail`,
	} {
		rr := memoriesFilePut(t, s, "/api/memories/file?scope=global&path=notes/two.md", body)
		require.Equal(t, http.StatusBadRequest, rr.Code, body)
		require.Equal(t, "trailing JSON content", strings.TrimSpace(rr.Body.String()), body)
		require.NoFileExists(t, filepath.Join(global.MemoryRoot, "notes", "two.md"), body)
	}
	// Trailing whitespace is not a second document.
	rr := memoriesFilePut(t, s, "/api/memories/file?scope=global&path=notes/two.md", "{\"content\":\"kept\"}\n")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	raw, err := os.ReadFile(filepath.Join(global.MemoryRoot, "notes", "two.md"))
	require.NoError(t, err)
	require.Equal(t, "kept", string(raw))
}

// F16 (plan 610): the path the write answer echoes is the cleaned relative
// path the file actually landed at, not the spelling the caller happened to
// send.
func TestMemoriesFileWriteEchoesCleanedPath(t *testing.T) {
	s, global, _, _ := memoriesFilesServer(t)
	for _, ask := range []struct{ requested, echoed string }{
		{"notes//double.md", "notes/double.md"},
		{"notes/./dot.md", "notes/dot.md"},
		{"notes/plain.md", "notes/plain.md"},
	} {
		rr := memoriesFilePut(t, s, "/api/memories/file?scope=global&path="+ask.requested, `{"content":"x"}`)
		require.Equal(t, http.StatusOK, rr.Code, ask.requested+" "+rr.Body.String())
		var answer struct {
			OK   bool   `json:"ok"`
			Path string `json:"path"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &answer))
		require.Equal(t, ask.echoed, answer.Path, ask.requested)
		// The echoed path is where the file really is: the read endpoint finds
		// it at that spelling.
		read := memoriesFileGet(t, s, "/api/memories/file?scope=global&path="+answer.Path)
		require.Equal(t, http.StatusOK, read.Code, answer.Path)
		require.FileExists(t, filepath.Join(global.MemoryRoot, filepath.FromSlash(ask.echoed)))
	}
}

// F1 (plan 641): the reset body is one JSON document inside its wire budget,
// the rule the settings and memory-file endpoints keep: trailing content is
// refused instead of dropped, and a body past the budget is refused as too
// large instead of being cut in half and answered as a malformed document.
func TestMemoriesResetReadsOneJSONDocumentWithinItsBudget(t *testing.T) {
	s, global, _, _ := memoriesFilesServer(t)
	marker := filepath.Join(global.MemoryRoot, "MEMORY.md")
	reset := func(body string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/memories/reset", strings.NewReader(body))
		s.handleMemoriesReset(rr, req)
		return rr
	}

	// Trailing content is refused, and the refusal lands before anything is
	// cleared: the marker memory file is still there.
	writeMemoryFile(t, global, "MEMORY.md", "# keep", time.Time{})
	for _, body := range []string{`{"scope":"global"}{"scope":"all"}`, `{"scope":"global"} {}`, `{"scope":"global"} tail`} {
		rr := reset(body)
		require.Equal(t, http.StatusBadRequest, rr.Code, body)
		require.Equal(t, "trailing JSON content", strings.TrimSpace(rr.Body.String()), body)
		require.FileExists(t, marker, body)
	}

	// Trailing whitespace is not a second document: the reset runs.
	rr := reset("{\"scope\":\"global\"}\n")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NoFileExists(t, marker)

	// A body past the 64 KiB wire budget is refused as too large, and clears
	// nothing.
	writeMemoryFile(t, global, "MEMORY.md", "# keep", time.Time{})
	over := `{"scope":"global","session_id":"` + strings.Repeat("x", 70<<10) + `"}`
	rr = reset(over)
	require.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "request body too large")
	require.FileExists(t, marker)
}

// F16 (plan 638): the batch delete reads one JSON document and nothing after
// it, like every write endpoint beside it; trailing content is refused
// instead of silently dropped, and a body past the wire budget is answered as
// too large rather than as truncated JSON.
func TestMemoriesFilesDeleteRefusesTrailingAndOversizedBody(t *testing.T) {
	s, global, _, _ := memoriesFilesServer(t)
	for _, body := range []string{
		`{"paths":["notes/one.md"]}{"paths":[]}`,
		`{"paths":["notes/one.md"]} {}`,
		`{"paths":["notes/one.md"]} tail`,
	} {
		writeMemoryFile(t, global, "notes/one.md", "bye", time.Time{})
		rec := memoriesFilesDelete(t, s, "/api/memories/files/delete?scope=global", body)
		require.Equal(t, http.StatusBadRequest, rec.Code, body)
		require.Equal(t, "trailing JSON content", strings.TrimSpace(rec.Body.String()), body)
		require.FileExists(t, filepath.Join(global.MemoryRoot, "notes", "one.md"), body)
	}

	// Trailing whitespace is not a second document: the batch lands.
	writeMemoryFile(t, global, "notes/one.md", "bye", time.Time{})
	rec := memoriesFilesDelete(t, s, "/api/memories/files/delete?scope=global", `{"paths":["notes/one.md"]}`+"\n")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoFileExists(t, filepath.Join(global.MemoryRoot, "notes", "one.md"))

	// A batch past the wire budget is refused as too large, and the paths it
	// names are left alone: the whole batch is refused before any deletion.
	writeMemoryFile(t, global, "notes/one.md", "kept", time.Time{})
	long := "notes/" + strings.Repeat("a", 1200) + ".md"
	paths := []string{"notes/one.md"}
	for i := 0; i < 60; i++ {
		paths = append(paths, long)
	}
	padded, err := json.Marshal(map[string]any{"paths": paths})
	require.NoError(t, err)
	require.Greater(t, len(padded), 1<<16)
	rec = memoriesFilesDelete(t, s, "/api/memories/files/delete?scope=global", string(padded))
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "request body too large")
	require.FileExists(t, filepath.Join(global.MemoryRoot, "notes", "one.md"))
}
