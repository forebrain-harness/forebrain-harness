package memory

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/home"
	"github.com/stretchr/testify/require"
)

// memoryFilesScope builds a scope root with the layout one real scope has.
func memoryFilesScope(t *testing.T) FileScope {
	t.Helper()
	root := Root{MemoryRoot: t.TempDir(), StateRoot: t.TempDir()}
	require.NoError(t, os.MkdirAll(root.MemoryRoot, 0o755))
	return FileScope{Root: root, Name: "global"}
}

func memoryFilesWrite(t *testing.T, scope FileScope, rel, content string) {
	t.Helper()
	path := filepath.Join(scope.Root.MemoryRoot, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func TestMemoryFileServiceListSortsPagesAndSearches(t *testing.T) {
	scope := memoryFilesScope(t)
	base := time.Now().Add(-time.Hour)
	write := func(rel, content string, at time.Time) {
		writeMemoryFileAt(t, scope, rel, content, at)
	}
	write("MEMORY.md", "# core", base)
	write("notes/older.md", "older", base.Add(time.Minute))
	write("notes/newest.md", "newest", base.Add(2*time.Minute))

	svc := FileService{}
	page, err := svc.List(scope, FileListQuery{Page: 1, PageSize: 2, Desc: true})
	require.NoError(t, err)
	require.Equal(t, 3, page.Total)
	require.Equal(t, 1, page.Page)
	require.Equal(t, 2, page.PageSize)
	require.Len(t, page.Files, 2)
	// Default order: updated desc — the newest two fill the first page, and
	// the second page carries what the first left out.
	require.Equal(t, "notes/newest.md", page.Files[0].Path)
	require.Equal(t, "notes/older.md", page.Files[1].Path)
	// Only the served page carries a preview.
	require.NotEmpty(t, page.Files[0].Preview)
	require.Equal(t, "newest", page.Files[0].Preview)

	page, err = svc.List(scope, FileListQuery{Page: 2, PageSize: 2, Desc: true})
	require.NoError(t, err)
	require.Len(t, page.Files, 1)
	require.Equal(t, "MEMORY.md", page.Files[0].Path)
	require.True(t, page.Files[0].Core)
	require.Equal(t, int64(6), page.Files[0].SizeBytes)

	// Ascending: the oldest two fill page one and the newest carries over.
	page, err = svc.List(scope, FileListQuery{Page: 1, PageSize: 2, Sort: "updated"})
	require.NoError(t, err)
	require.Equal(t, "MEMORY.md", page.Files[0].Path)
	require.Equal(t, "notes/older.md", page.Files[1].Path)

	// A keyword that only appears in a file's own name still finds the file;
	// a keyword in a body finds that body's file and not the others.
	page, err = svc.List(scope, FileListQuery{Q: "xylophone-unique-prose", Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Len(t, page.Files, 0)
	write("notes/in-body.md", "nothing special here except xylophone-unique-prose", time.Time{})
	page, err = svc.List(scope, FileListQuery{Q: "xylophone-unique-prose", Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Len(t, page.Files, 1)
	require.Equal(t, "notes/in-body.md", page.Files[0].Path)
	page, err = svc.List(scope, FileListQuery{Q: "in-body", Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Len(t, page.Files, 1)

	// Defaults: no page size named reads 20; the ceiling is 50.
	page, err = svc.List(scope, FileListQuery{})
	require.NoError(t, err)
	require.Equal(t, MemoryListDefaultPage, page.PageSize)
	for i := 0; i < 55; i++ {
		write := filepath.Join(scope.Root.MemoryRoot, "many", "f"+strconv.Itoa(i)+".md")
		require.NoError(t, os.MkdirAll(filepath.Dir(write), 0o755))
		require.NoError(t, os.WriteFile(write, []byte("x"), 0o644))
	}
	page, err = svc.List(scope, FileListQuery{Page: 1})
	require.NoError(t, err)
	require.Equal(t, MemoryListDefaultPage, page.PageSize)
	page, err = svc.List(scope, FileListQuery{Page: 1, PageSize: 500})
	require.NoError(t, err)
	require.Equal(t, MemoryListMaxPage, page.PageSize)
}

func writeMemoryFileAt(t *testing.T, scope FileScope, rel, content string, at time.Time) {
	t.Helper()
	path := filepath.Join(scope.Root.MemoryRoot, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	if !at.IsZero() {
		require.NoError(t, os.Chtimes(path, at, at))
	}
}

func TestMemoryFileServiceReadGuards(t *testing.T) {
	scope := memoryFilesScope(t)
	writeMemoryFileAt(t, scope, "MEMORY.md", "# core content", time.Time{})
	outside := filepath.Join(t.TempDir(), "secret.md")
	require.NoError(t, os.WriteFile(outside, []byte("x"), 0o644))
	require.NoError(t, os.Symlink(outside, filepath.Join(scope.Root.MemoryRoot, "linked.md")))
	writeMemoryFileAt(t, scope, ".git/config", "[core]", time.Time{})

	svc := FileService{}
	content, err := svc.Read(scope, "MEMORY.md")
	require.NoError(t, err)
	require.Equal(t, "# core content", content.Content)
	require.Equal(t, "MEMORY.md", content.Path)
	require.True(t, content.Core)

	for _, rel := range []string{"../../secret.md", "linked.md", ".git/config", "/abs.md"} {
		_, err = svc.Read(scope, rel)
		require.ErrorIs(t, err, ErrMemoryFilePath, rel)
	}

	_, err = svc.Read(scope, "notes/gone.md")
	require.ErrorIs(t, err, ErrMemoryFileNotFound)

	writeMemoryFileAt(t, scope, "big.md", strings.Repeat("x", MemoryFileMaxBytes+1), time.Time{})
	_, err = svc.Read(scope, "big.md")
	require.ErrorIs(t, err, ErrMemoryFileTooLarge)
}

func TestMemoryFileServiceWriteRejectsTraversalHiddenSymlink(t *testing.T) {
	scope := memoryFilesScope(t)
	outside := filepath.Join(t.TempDir(), "secret.md")
	require.NoError(t, os.WriteFile(outside, []byte("x"), 0o644))
	require.NoError(t, os.Symlink(outside, filepath.Join(scope.Root.MemoryRoot, "linked.md")))
	svc := FileService{}

	for _, rel := range []string{"../escape.md", ".hidden/new.md", "linked.md", "/abs.md", "sub/../../out.md"} {
		err := svc.Write(scope, rel, []byte("x"))
		require.ErrorIs(t, err, ErrMemoryFilePath, rel)
	}
}

func TestMemoryFileServiceWriteRejectsOversizedAndBadExtension(t *testing.T) {
	scope := memoryFilesScope(t)
	svc := FileService{}
	err := svc.Write(scope, "notes/run.sh", []byte("#!/bin/sh"))
	require.ErrorIs(t, err, ErrMemoryFileExtension)
	require.NoFileExists(t, filepath.Join(scope.Root.MemoryRoot, "notes", "run.sh"))

	err = svc.Write(scope, "notes/big.md", []byte(strings.Repeat("x", MemoryFileMaxBytes+1)))
	require.ErrorIs(t, err, ErrMemoryFileWriteTooLarge)

	// Overwriting an existing file needs no whitelist — it is already memory.
	writeMemoryFileAt(t, scope, "MEMORY.md", "# before", time.Time{})
	require.NoError(t, svc.Write(scope, "MEMORY.md", []byte("# after")))
	raw, err := os.ReadFile(filepath.Join(scope.Root.MemoryRoot, "MEMORY.md"))
	require.NoError(t, err)
	require.Equal(t, "# after", string(raw))
}

// TestMemoryFileServiceWriteRejectsMalformedNoteName pins the one rule the
// gateway never had: a new file under the notes directory must carry the
// store's own stamped name shape, because anything else is listed but never
// injected or consolidated.
func TestMemoryFileServiceWriteRejectsMalformedNoteName(t *testing.T) {
	scope := memoryFilesScope(t)
	svc := FileService{}
	for _, rel := range []string{
		AdHocNotePath("y.md"),
		AdHocNotePath("my-note.md"),
		AdHocNotePath("2026-12-27-short.md"),
	} {
		err := svc.Write(scope, rel, []byte("x"))
		require.ErrorIs(t, err, ErrMemoryFilePath, rel)
		require.NoFileExists(t, filepath.Join(scope.Root.MemoryRoot, filepath.FromSlash(rel)))
	}
	// A store-stamped name writes fine.
	stamped, err := StampNoteFilename("freeze.md", time.Date(2026, 12, 27, 10, 14, 0, 0, time.UTC))
	require.NoError(t, err)
	require.NoError(t, svc.Write(scope, AdHocNotePath(stamped), []byte("kept")))
	// And overwriting an existing malformed name stays allowed: it is
	// already in the library.
	writeMemoryFileAt(t, scope, AdHocNotePath("y.md"), "old", time.Time{})
	require.NoError(t, svc.Write(scope, AdHocNotePath("y.md"), []byte("updated")))
	raw, err := os.ReadFile(filepath.Join(scope.Root.MemoryRoot, "extensions", "ad_hoc", "notes", "y.md"))
	require.NoError(t, err)
	require.Equal(t, "updated", string(raw))
}

func TestMemoryFileServiceWritePreservesModeAndWritesAtomically(t *testing.T) {
	scope := memoryFilesScope(t)
	path := filepath.Join(scope.Root.MemoryRoot, "notes", "keep-mode.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("old"), 0o600))
	svc := FileService{}
	require.NoError(t, svc.Write(scope, "notes/keep-mode.md", []byte("new")))
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "new", string(raw))

	// No temporary litter is left behind, whatever the write's fate.
	entries, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

func TestMemoryFileServiceDeleteRefusesCoreFile(t *testing.T) {
	scope := memoryFilesScope(t)
	writeMemoryFileAt(t, scope, "MEMORY.md", "# core", time.Time{})
	writeMemoryFileAt(t, scope, "notes/disposable.md", "bye", time.Time{})
	svc := FileService{}

	require.ErrorIs(t, svc.Delete(scope, "MEMORY.md"), ErrMemoryFileCore)
	require.FileExists(t, filepath.Join(scope.Root.MemoryRoot, "MEMORY.md"))
	// A hard link to the core file is the same file, so it is refused too.
	require.NoError(t, os.Link(
		filepath.Join(scope.Root.MemoryRoot, "MEMORY.md"),
		filepath.Join(scope.Root.MemoryRoot, "alias.md")))
	require.ErrorIs(t, svc.Delete(scope, "alias.md"), ErrMemoryFileCore)
	// A "./" spelling is refused as a path, before identity is asked.
	require.ErrorIs(t, svc.Delete(scope, "./MEMORY.md"), ErrMemoryFilePath)

	require.NoError(t, svc.Delete(scope, "notes/disposable.md"))
	require.NoFileExists(t, filepath.Join(scope.Root.MemoryRoot, "notes", "disposable.md"))

	require.ErrorIs(t, svc.Delete(scope, "notes/gone.md"), ErrMemoryFileNotFound)
	require.ErrorIs(t, svc.Delete(scope, "../escape.md"), ErrMemoryFilePath)
	require.ErrorIs(t, svc.Delete(scope, "notes"), ErrMemoryFileNotRegular)
}

// TestMemoryFileServiceListSkipsHiddenEntries pins the rule that a memory
// root's hidden entries — its own .git bookkeeping above all — are not memory:
// they are neither listed nor readable, writable or deletable through the
// service.
func TestMemoryFileServiceListSkipsHiddenEntries(t *testing.T) {
	scope := memoryFilesScope(t)
	writeMemoryFileAt(t, scope, "MEMORY.md", "# core", time.Time{})
	writeMemoryFileAt(t, scope, "notes/x.md", "note body", time.Time{})
	writeMemoryFileAt(t, scope, "extensions/ad_hoc/notes/y.md", "adhoc", time.Time{})
	writeMemoryFileAt(t, scope, ".git/config", "[core]\n\trepositoryformatversion = 0", time.Time{})

	svc := FileService{}
	page, err := svc.List(scope, FileListQuery{Page: 1, PageSize: MemoryListMaxPage})
	require.NoError(t, err)
	require.Equal(t, 3, page.Total)
	for _, row := range page.Files {
		require.NotContains(t, row.Path, ".git")
	}
	for _, rel := range []string{".git/config"} {
		_, err = svc.Read(scope, rel)
		require.ErrorIs(t, err, ErrMemoryFilePath, rel)
		require.ErrorIs(t, svc.Write(scope, rel, []byte("x")), ErrMemoryFilePath, rel)
		require.ErrorIs(t, svc.Delete(scope, rel), ErrMemoryFilePath, rel)
	}
	// Ordinary memory files are unaffected.
	_, err = svc.Read(scope, "notes/x.md")
	require.NoError(t, err)
}

// TestMemoryFileServiceRefusesNestedHiddenPaths pins the hidden rule at every
// depth: a dot-prefixed segment under a memory subtree is as hidden as the
// root's own .git, so the listing skips it and Read, Write and Delete refuse
// it without touching the file.
func TestMemoryFileServiceRefusesNestedHiddenPaths(t *testing.T) {
	scope := memoryFilesScope(t)
	writeMemoryFileAt(t, scope, "MEMORY.md", "# core", time.Time{})
	writeMemoryFileAt(t, scope, "extensions/ad_hoc/notes/normal.md", "normal note", time.Time{})
	hidden := []string{
		"extensions/.secret/hidden.md",
		"extensions/ad_hoc/notes/.dot-note.md",
		"extensions/subrepo/.git/config",
	}
	for _, rel := range hidden {
		writeMemoryFileAt(t, scope, rel, "hidden body", time.Time{})
	}

	svc := FileService{}
	page, err := svc.List(scope, FileListQuery{Page: 1, PageSize: MemoryListMaxPage})
	require.NoError(t, err)
	require.Equal(t, 2, page.Total)
	for _, row := range page.Files {
		for _, rel := range hidden {
			require.NotEqual(t, rel, row.Path)
		}
	}
	for _, rel := range hidden {
		_, err = svc.Read(scope, rel)
		require.ErrorIs(t, err, ErrMemoryFilePath, rel)
		require.ErrorIs(t, svc.Write(scope, rel, []byte("overwritten")), ErrMemoryFilePath, rel)
		require.ErrorIs(t, svc.Delete(scope, rel), ErrMemoryFilePath, rel)
		raw, readErr := os.ReadFile(filepath.Join(scope.Root.MemoryRoot, filepath.FromSlash(rel)))
		require.NoError(t, readErr, rel)
		require.Equal(t, "hidden body", string(raw), rel)
	}
	// Ordinary memory files under the same subtrees keep working.
	content, err := svc.Read(scope, "extensions/ad_hoc/notes/normal.md")
	require.NoError(t, err)
	require.Equal(t, "normal note", content.Content)
	require.NoError(t, svc.Write(scope, "extensions/ad_hoc/notes/normal.md", []byte("updated note")))
	require.NoError(t, svc.Delete(scope, "extensions/ad_hoc/notes/normal.md"))
	require.NoFileExists(t, filepath.Join(scope.Root.MemoryRoot, "extensions", "ad_hoc", "notes", "normal.md"))

	// A single "." below the first segment is the current-directory no-op that
	// path cleaning folds away, not a hidden name: the write lands on the
	// cleaned file the gateway echoes back (notes/./dot.md → notes/dot.md),
	// while a leading "./" spelling is still refused as a path.
	require.NoError(t, svc.Write(scope, "notes/./dot.md", []byte("dotted")))
	readBack, err := svc.Read(scope, "notes/./dot.md")
	require.NoError(t, err)
	require.Equal(t, "notes/dot.md", readBack.Path)
	require.Equal(t, "dotted", readBack.Content)
	raw, readErr := os.ReadFile(filepath.Join(scope.Root.MemoryRoot, "notes", "dot.md"))
	require.NoError(t, readErr)
	require.Equal(t, "dotted", string(raw))
	_, err = svc.Read(scope, "./MEMORY.md")
	require.ErrorIs(t, err, ErrMemoryFilePath)
	require.ErrorIs(t, svc.Write(scope, "./MEMORY.md", []byte("x")), ErrMemoryFilePath)
}

// TestMemoryHiddenEntryCoversEverySegment pins the one hidden predicate and
// the memory-file predicate built on it: a dot-prefixed segment anywhere in a
// memory path is hidden, so the recall path map refuses it and a generic
// read_file of it never enters the ledger. The Windows backslash spelling of
// the same path is judged the same way, while a lone "." below the first
// segment is the current-directory no-op path cleaning folds away.
func TestMemoryHiddenEntryCoversEverySegment(t *testing.T) {
	for _, rel := range []string{
		".git",
		".git/config",
		"extensions/.secret/hidden.md",
		"extensions/ad_hoc/notes/.dot-note.md",
		"extensions/subrepo/.git/config",
		"./MEMORY.md",
		"extensions\\.secret\\hidden.md",
		"extensions\\.git\\config",
	} {
		require.True(t, memoryHiddenEntry(rel), rel)
		require.False(t, isMemoryFile(rel), rel)
	}
	for _, rel := range []string{
		"MEMORY.md",
		"memory_summary.md",
		"extensions/ad_hoc/notes/normal.md",
		"rollout_summaries/2026-12-27-session.md",
	} {
		require.False(t, memoryHiddenEntry(rel), rel)
		require.True(t, isMemoryFile(rel), rel)
	}
	// A lone "." below the first segment is the current-directory no-op that
	// path cleaning folds away, so it is not a hidden name: the gateway echoes
	// the cleaned path its write landed on (notes/./dot.md → notes/dot.md).
	// Only the memory-file whitelist decides whether such a path is memory —
	// extensions/./ad_hoc/notes/normal.md is, notes/./dot.md is not.
	for _, rel := range []string{
		"notes/./dot.md",
		"extensions/./ad_hoc/notes/normal.md",
	} {
		require.False(t, memoryHiddenEntry(rel), rel)
	}
	require.True(t, isMemoryFile("extensions/./ad_hoc/notes/normal.md"))
	require.False(t, isMemoryFile("notes/./dot.md"))

	roots, err := ResolveRootsForAgent(t.TempDir())
	require.NoError(t, err)
	projectKey := ProjectKey(t.TempDir())
	scope, path, ok := NormalizeMemoryPath(roots, projectKey, "extensions/.secret/x.md")
	require.False(t, ok)
	require.Empty(t, scope)
	require.Empty(t, path)
}

func TestMemoryFileServiceNewNoteRelPathVectors(t *testing.T) {
	scope := memoryFilesScope(t)
	svc := FileService{}
	now := time.Date(2026, 12, 27, 10, 14, 0, 0, time.UTC)
	stamp := "2026-12-27T10-14-00"
	for _, tc := range []struct{ title, slug string }{
		{"Deploy freeze", "deploy-freeze"},
		{"Queue & drain!", "queue-drain"},
		{"部署冻结", "note"},
		{"A/B", "a-b"},
	} {
		rel, err := svc.NewNoteRelPath(scope, tc.title, now)
		require.NoError(t, err, tc.title)
		require.Equal(t, AdHocNotePath(stamp+"-"+tc.slug+".md"), rel, tc.title)
	}

	// A 100-character ASCII title truncates to an 80-byte slug that does not
	// end in a hyphen.
	long := strings.ToLower(strings.Repeat("a", 50) + "-" + strings.Repeat("b", 49) + "c")
	rel, err := svc.NewNoteRelPath(scope, long, now)
	require.NoError(t, err)
	slug := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(rel), stamp+"-"), ".md")
	require.Len(t, slug, 80)
	require.NotEqual(t, "-", slug[len(slug)-1:])

	// A collision takes -2, the slug shrinking so its part stays within the
	// ceiling.
	rel, err = svc.NewNoteRelPath(scope, "Deploy freeze", now)
	require.NoError(t, err)
	require.NoError(t, svc.Write(scope, rel, []byte("first")))
	rel2, err := svc.NewNoteRelPath(scope, "Deploy freeze", now)
	require.NoError(t, err)
	require.Equal(t, AdHocNotePath(stamp+"-deploy-freeze-2.md"), rel2)
	// A slug long enough that the suffix no longer fits shrinks first.
	relLong, err := svc.NewNoteRelPath(scope, strings.Repeat("z", 80), now)
	require.NoError(t, err)
	require.NoError(t, svc.Write(scope, relLong, []byte("first")))
	relLong2, err := svc.NewNoteRelPath(scope, strings.Repeat("z", 80), now)
	require.NoError(t, err)
	slug2 := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(relLong2), stamp+"-"), ".md")
	require.Contains(t, slug2, "-2")
	require.Len(t, slug2, 80)
	require.NoError(t, validateNoteFilename(filepath.Base(relLong2)))

	// Every returned path passes the service's own path validation.
	for _, returned := range []string{rel, rel2, relLong, relLong2} {
		_, err = home.ResolveWithinRoots(
			filepath.Join(scope.Root.MemoryRoot, filepath.FromSlash(returned)),
			[]string{scope.Root.MemoryRoot})
		require.NoError(t, err, returned)
	}
}

// TestMemoryFileServiceListCoreMatchesFileIdentity pins one core rule across
// every surface: a file is core by file identity, so a hard link to MEMORY.md
// is flagged core in the listing exactly as it is in a read and refused a
// delete the way the file it links to is.
func TestMemoryFileServiceListCoreMatchesFileIdentity(t *testing.T) {
	scope := memoryFilesScope(t)
	writeMemoryFileAt(t, scope, "MEMORY.md", "# core", time.Time{})
	writeMemoryFileAt(t, scope, "notes/plain.md", "plain", time.Time{})
	require.NoError(t, os.Link(
		filepath.Join(scope.Root.MemoryRoot, "MEMORY.md"),
		filepath.Join(scope.Root.MemoryRoot, "alias.md")))

	svc := FileService{}
	page, err := svc.List(scope, FileListQuery{Page: 1, PageSize: MemoryListMaxPage})
	require.NoError(t, err)
	cores := map[string]bool{}
	for _, row := range page.Files {
		cores[row.Path] = row.Core
	}
	require.Equal(t, map[string]bool{"MEMORY.md": true, "alias.md": true, "notes/plain.md": false}, cores)

	content, err := svc.Read(scope, "alias.md")
	require.NoError(t, err)
	require.True(t, content.Core)
	require.ErrorIs(t, svc.Delete(scope, "alias.md"), ErrMemoryFileCore)
}
