package memory

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/testkit"
)

func TestListAndSearchSkipHiddenFilesAndSymlinks(t *testing.T) {
	root := filepath.Join(t.TempDir(), "memories")
	outside := filepath.Join(t.TempDir(), "outside")
	for _, dir := range []string{
		filepath.Join(root, "rollout_summaries"), filepath.Join(root, "context"), filepath.Join(root, "skills", "demo"), outside,
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fixtures := map[string]string{
		filepath.Join(root, "MEMORY.md"):                 padded("visible needle\n"),
		filepath.Join(root, ".hidden.md"):                padded("hidden needle\n"),
		filepath.Join(root, "rollout_summaries", "z.md"): padded("nested needle\n"),
		filepath.Join(outside, "secret.md"):              padded("outside needle\n"),
		// What a memory root also carries without being memory: a context-save
		// checkpoint, a consolidation working file and a skill proposal are
		// neither listed nor searched.
		filepath.Join(root, "context", "checkpoint.md"):   padded("checkpoint needle\n"),
		filepath.Join(root, "raw_memories.md"):            padded("raw needle\n"),
		filepath.Join(root, "skills", "demo", "SKILL.md"): padded("skill needle\n"),
	}
	for path, content := range fixtures {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	testkit.SymlinkOrSkip(t, outside, filepath.Join(root, "rollout_summaries", "linked"))

	backend := New(root).WithSearchIndex(testSearchIndexDB(t))
	listed, err := backend.List(ListRequest{MaxResults: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Entries) != 2 || listed.Entries[0].Path != "MEMORY.md" || listed.Entries[1].Path != "rollout_summaries" {
		t.Fatalf("entries = %#v", listed.Entries)
	}
	searched, err := backend.Search(SearchRequest{
		Queries: []string{"needle"}, TopK: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Both memory files, and nothing from the hidden file, the symlinked tree
	// or the non-memory artifacts. The order is the engine's: SQLite's bm25
	// scores two lines of equal length alike, while MySQL's relevance counts
	// n-grams and separates them, so the set is what this test holds every
	// engine to.
	if len(searched.Matches) != 2 {
		t.Fatalf("matches = %#v", searched.Matches)
	}
	paths := []string{searched.Matches[0].Path, searched.Matches[1].Path}
	sort.Strings(paths)
	if paths[0] != "MEMORY.md" || paths[1] != "rollout_summaries/z.md" {
		t.Fatalf("matches = %#v", searched.Matches)
	}
}

func TestReadUsesOneIndexedLines(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte("first\nsecond\nthird\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	one := 1
	response, err := New(root).Read(ReadRequest{Path: "MEMORY.md", LineOffset: 2, MaxLines: &one})
	if err != nil {
		t.Fatal(err)
	}
	if response.Content != "second\n" || response.StartLineNumber != 2 || !response.Truncated {
		t.Fatalf("response = %#v", response)
	}
}

func TestReadTruncatesOnLineBoundariesByApproximateTokenBudget(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte("example output"), 0o644); err != nil {
		t.Fatal(err)
	}
	response, err := New(root).Read(ReadRequest{Path: "MEMORY.md", LineOffset: 1, MaxTokens: 1})
	if err != nil {
		t.Fatal(err)
	}
	if response.Content != "…line 1 omitted…\n" || !response.Truncated || response.StartLineNumber != 1 {
		t.Fatalf("response = %#v", response)
	}
}

// TestReadTruncatedLinesStayWhole pins the line-aligned cut: every line the
// model is shown is a whole file line, the marker stands as a line of its own
// naming the range it hides, and the visible tail resumes at the file line it
// really is.
func TestReadTruncatedLinesStayWhole(t *testing.T) {
	root := t.TempDir()
	fileLines := make([]string, 0, 400)
	for i := 1; i <= 400; i++ {
		fileLines = append(fileLines, fmt.Sprintf("realfileline_%d", i))
	}
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte(strings.Join(fileLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	response, err := New(root).Read(ReadRequest{Path: "MEMORY.md", LineOffset: 1, MaxTokens: 600})
	if err != nil {
		t.Fatal(err)
	}
	if !response.Truncated || response.StartLineNumber != 1 {
		t.Fatalf("response = %#v", response)
	}
	want := append(append(append([]string{}, fileLines[:75]...), "…lines 76-330 omitted…"), fileLines[330:]...)
	got := textLines(response.Content)
	if len(got) != len(want) {
		t.Fatalf("content has %d lines, want %d: %q", len(got), len(want), response.Content)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("content line %d = %q, want %q", i+1, got[i], want[i])
		}
	}
}

func TestSearchUsesTextLineSemanticsForCRLF(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte("alpha\r\nneedle\r\n"+strings.Repeat(filler, 25)), 0o644); err != nil {
		t.Fatal(err)
	}
	response, err := New(root).WithSearchIndex(testSearchIndexDB(t)).Search(SearchRequest{
		Queries: []string{"needle"}, TopK: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Matches) != 1 || !strings.HasPrefix(response.Matches[0].Content, "alpha\nneedle") ||
		strings.Contains(response.Matches[0].Content, "\r") {
		t.Fatalf("matches = %#v", response.Matches)
	}
}

func TestTextLinesPreservesUnterminatedCarriageReturn(t *testing.T) {
	lines := textLines("first\r\nlast\r")
	if len(lines) != 2 || lines[0] != "first" || lines[1] != "last\r" {
		t.Fatalf("lines = %#v", lines)
	}
}

func TestAddAdHocNoteCreatesOnlyNewValidatedFile(t *testing.T) {
	root := filepath.Join(t.TempDir(), "memories")
	backend := New(root).WithSearchIndex(testSearchIndexDB(t))
	filename := "2026-05-26T13-42-08-review-style.md"
	relative, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, "Keep review comments concise.")
	if err != nil {
		t.Fatal(err)
	}
	if relative != AdHocNotesDir+"/"+filename {
		t.Fatalf("relative = %q", relative)
	}
	path := filepath.Join(root, "extensions", "ad_hoc", "notes", filename)
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "Keep review comments concise." {
		t.Fatalf("content = %q", content)
	}
	// A colliding name with a different body never overwrites the file
	// already there: it takes the next -N suffix instead
	// (TestAdHocNoteSameNameCollisionTakesNextSuffix).
	replacement, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, "replacement")
	if err != nil {
		t.Fatal(err)
	}
	if want := AdHocNotesDir + "/2026-05-26T13-42-08-review-style-2.md"; replacement != want {
		t.Fatalf("colliding note path = %q, want %q", replacement, want)
	}
	if kept, err := os.ReadFile(path); err != nil || string(kept) != "Keep review comments concise." {
		t.Fatalf("original note = %q, err = %v", kept, err)
	}
	if _, err := backend.AddAdHocNote(AdHocNoteScopeProject, "../"+filename, "bad"); err == nil {
		t.Fatal("path-like filename accepted")
	}
}

func TestBackendRejectsInvalidSignedRequestValues(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte("alpha\nneedle\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	backend := New(root).WithSearchIndex(testSearchIndexDB(t))
	negative := -1
	for name, call := range map[string]func() error{
		"list max results": func() error { _, err := backend.List(ListRequest{MaxResults: -1}); return err },
		"read line offset": func() error { _, err := backend.Read(ReadRequest{Path: "MEMORY.md", LineOffset: -1}); return err },
		"read max lines": func() error {
			_, err := backend.Read(ReadRequest{Path: "MEMORY.md", LineOffset: 1, MaxLines: &negative})
			return err
		},
		"read max tokens": func() error {
			_, err := backend.Read(ReadRequest{Path: "MEMORY.md", LineOffset: 1, MaxTokens: -1})
			return err
		},
		"search top k": func() error {
			_, err := backend.Search(SearchRequest{Queries: []string{"needle"}, TopK: -1})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := call(); err == nil {
				t.Fatal("invalid signed value accepted")
			}
		})
	}
}

func TestBlankCursorStartsAtTheFirstPage(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte(padded("alpha\nneedle\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	backend := New(root).WithSearchIndex(testSearchIndexDB(t))
	for _, cursor := range []string{"", "  "} {
		listed, err := backend.List(ListRequest{Cursor: &cursor, MaxResults: 10})
		if err != nil {
			t.Fatalf("list with cursor %q: %v", cursor, err)
		}
		if len(listed.Entries) != 1 || listed.Entries[0].Path != "MEMORY.md" {
			t.Fatalf("list with cursor %q entries = %#v", cursor, listed.Entries)
		}
	}
	invalid := "not-a-number"
	if _, err := backend.List(ListRequest{Cursor: &invalid, MaxResults: 10}); err == nil {
		t.Fatal("non-numeric cursor accepted")
	}
}

func TestHiddenAndEscapingPathsAreRejected(t *testing.T) {
	backend := New(t.TempDir()).WithSearchIndex(testSearchIndexDB(t))
	for _, path := range []string{"../outside.md", ".git/config", "a/.hidden"} {
		if _, err := backend.Read(ReadRequest{Path: path, LineOffset: 1}); err == nil {
			t.Fatalf("path %q accepted", path)
		}
	}
}

// A ".." past a component that does not exist used to be collapsed by
// filepath.Join instead of refused, so `zzz/../../../<other scope>/MEMORY.md`
// named another project's memory. The root below is shaped like a real
// per-project scope so the traversal lands where it would in production.
func TestTraversalBelowAMissingComponentStaysInsideTheRoot(t *testing.T) {
	base := t.TempDir()
	mine := filepath.Join(base, "memories", "projects", "-Scope-A")
	theirs := filepath.Join(base, "memories", "projects", "-Scope-B")
	for dir, body := range map[string]string{mine: "my memory\n", theirs: "OTHER SCOPE SECRET\n"} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "MEMORY.md"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	backend := New(mine).WithSearchIndex(testSearchIndexDB(t))
	for _, path := range []string{
		"zzz/../../../projects/-Scope-B/MEMORY.md",
		"missing/../MEMORY.md",
		"a/b/c/../../../../projects/-Scope-B/MEMORY.md",
	} {
		read, err := backend.Read(ReadRequest{Path: path, LineOffset: 1})
		if err == nil {
			t.Fatalf("read %q accepted, content = %q", path, read.Content)
		}
		if strings.Contains(read.Content, "OTHER SCOPE SECRET") {
			t.Fatalf("read %q returned another scope's memory: %q", path, read.Content)
		}
		for _, call := range []struct {
			name string
			run  func() (string, error)
		}{
			{"list", func() (string, error) {
				response, err := backend.List(ListRequest{Path: &path, MaxResults: 10})
				return fmt.Sprint(response.Entries), err
			}},
			{"search", func() (string, error) {
				response, err := backend.Search(SearchRequest{Queries: []string{"SECRET"}, Path: &path, TopK: 5})
				return fmt.Sprint(response.Matches), err
			}},
		} {
			got, err := call.run()
			if err == nil {
				t.Fatalf("%s %q accepted: %s", call.name, path, got)
			}
			if strings.Contains(got, "OTHER SCOPE SECRET") {
				t.Fatalf("%s %q leaked: %s", call.name, path, got)
			}
		}
	}
}

func TestScopedBackendReadsListsAndSearchesTheGlobalMount(t *testing.T) {
	projectRoot := filepath.Join(t.TempDir(), "project")
	globalRoot := filepath.Join(t.TempDir(), "global")
	if err := os.MkdirAll(projectRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, "MEMORY.md"), []byte(padded("project needle\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(globalRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(globalRoot, "MEMORY.md"), []byte(padded("global needle\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	backend := NewScoped(projectRoot, globalRoot).WithSearchIndex(testSearchIndexDB(t))

	root, err := backend.List(ListRequest{MaxResults: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(root.Entries) != 2 || root.Entries[0].Path != "MEMORY.md" || root.Entries[1].Path != "global" || root.Entries[1].EntryType != EntryDirectory {
		t.Fatalf("root entries = %#v", root.Entries)
	}

	globalListing, err := backend.List(ListRequest{Path: strPtr("global"), MaxResults: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(globalListing.Entries) != 1 || globalListing.Entries[0].Path != "global/MEMORY.md" {
		t.Fatalf("global listing = %#v", globalListing.Entries)
	}

	globalRead, err := backend.Read(ReadRequest{Path: "global/MEMORY.md", LineOffset: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(globalRead.Content, "global needle\n") || globalRead.Path != "global/MEMORY.md" {
		t.Fatalf("global read = %#v", globalRead)
	}

	// An unscoped search only covers the project root: reaching the global
	// scope always requires the explicit "global" path.
	projectSearch, err := backend.Search(SearchRequest{Queries: []string{"needle"}, TopK: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(projectSearch.Matches) != 1 || projectSearch.Matches[0].Path != "MEMORY.md" {
		t.Fatalf("project search = %#v", projectSearch.Matches)
	}

	globalSearch, err := backend.Search(SearchRequest{
		Queries: []string{"needle"}, Path: strPtr("global"), TopK: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(globalSearch.Matches) != 1 || globalSearch.Matches[0].Path != "global/MEMORY.md" {
		t.Fatalf("global search = %#v", globalSearch.Matches)
	}
}

func TestScopedBackendRoutesAdHocNotesByScope(t *testing.T) {
	projectRoot := filepath.Join(t.TempDir(), "project")
	globalRoot := filepath.Join(t.TempDir(), "global")
	backend := NewScoped(projectRoot, globalRoot).WithSearchIndex(testSearchIndexDB(t))
	filename := "2026-05-26T13-42-08-review-style.md"

	projectPath, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, "project rule")
	if err != nil {
		t.Fatal(err)
	}
	if projectPath != AdHocNotesDir+"/"+filename {
		t.Fatalf("project note path = %q", projectPath)
	}
	if _, err := os.Stat(filepath.Join(projectRoot, AdHocNotesDir, filename)); err != nil {
		t.Fatalf("project note not on the project root: %v", err)
	}

	globalPath, err := backend.AddAdHocNote(AdHocNoteScopeGlobal, filename, "global rule")
	if err != nil {
		t.Fatal(err)
	}
	if globalPath != "global/"+AdHocNotesDir+"/"+filename {
		t.Fatalf("global note path = %q", globalPath)
	}
	if _, err := os.Stat(filepath.Join(globalRoot, AdHocNotesDir, filename)); err != nil {
		t.Fatalf("global note not on the global root: %v", err)
	}

	read, err := backend.Read(ReadRequest{Path: globalPath, LineOffset: 1})
	if err != nil {
		t.Fatal(err)
	}
	if read.Content != "global rule" {
		t.Fatalf("read back global note = %#v", read)
	}
}

func TestScopelessProjectRootRejectsProjectScopedNotes(t *testing.T) {
	globalRoot := t.TempDir()
	backend := NewScoped("", globalRoot).WithSearchIndex(testSearchIndexDB(t))
	filename := "2026-05-26T13-42-08-review-style.md"
	if _, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, "note"); err == nil {
		t.Fatal("project-scope note accepted for a session with no project identity")
	}
	if _, err := backend.AddAdHocNote(AdHocNoteScopeGlobal, filename, "note"); err != nil {
		t.Fatalf("global note should still succeed: %v", err)
	}
}

func strPtr(s string) *string { return &s }

// MatchRanges is what a surface uses to mark the text that recalled a memory,
// so it has to find a term wherever the line spells it. Index terms come back
// folded and the line may not be, which is why case is folded here too.
//
// What it must never mark is a word the line does not contain: the search
// compares whole terms, and a mark on the "read" inside "read_file" tells the
// reader a line answered a word that is not written anywhere in it.
func TestMatchRangesLocateTheTermsThatRecalledAMemory(t *testing.T) {
	for _, test := range []struct {
		name  string
		text  string
		terms []string
		want  []string
	}{
		{name: "case folded", text: "Deploy and deploy", terms: []string{"deploy"}, want: []string{"Deploy", "deploy"}},
		{name: "term folded", text: "Deploy once", terms: []string{"DEPLOY"}, want: []string{"Deploy"}},
		{name: "overlapping terms merge", text: "走审批准入流程", terms: []string{"审批", "批准"}, want: []string{"审批准"}},
		{name: "wide runes", text: "计划审批走 exit_plan_mode 流程", terms: []string{"审批"}, want: []string{"审批"}},
		{name: "no hit", text: "nothing here", terms: []string{"deploy"}},
		{name: "not part of an identifier", text: "不要按假想文件名 read_file。", terms: []string{"read"}},
		{name: "not part of a hyphenated word", text: "mounted read-only here", terms: []string{"read"}},
		{name: "compound marked whole", text: "mounted read-only here", terms: []string{"read-only"}, want: []string{"read-only"}},
		{name: "identifier marked whole", text: "call read_file next", terms: []string{"read_file"}, want: []string{"read_file"}},
		{name: "a later occurrence still stands alone", text: "read_file, then read", terms: []string{"read"}, want: []string{"read"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ranges := MatchRanges(test.text, test.terms)
			got := make([]string, 0, len(ranges))
			for _, span := range ranges {
				got = append(got, test.text[span[0]:span[1]])
			}
			if len(got) != len(test.want) {
				t.Fatalf("ranges=%v want %v", got, test.want)
			}
			for index, want := range test.want {
				if got[index] != want {
					t.Fatalf("range %d = %q want %q", index, got[index], want)
				}
			}
		})
	}
}

// A match always comes back with the file around it, and never with a page of
// it.
//
// The window is the search's own, so there is no argument that could bring back
// a bare line — a line out of a memory file is usually the label of the record
// and not the record — or bring back the document.
func TestSearchAlwaysReturnsAWindowAroundTheMatch(t *testing.T) {
	b := indexedBackend(t, map[string]string{
		"extensions/ad_hoc/notes/notes.md": padded("one\ntwo\nthree\nneedle\nfive\nsix\nseven\n"),
	})
	response, err := b.Search(SearchRequest{Queries: []string{"needle"}, TopK: MaxSearchResults})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(response.Matches) != 1 {
		t.Fatalf("matches = %d, want 1", len(response.Matches))
	}
	match := response.Matches[0]
	if match.ContentStartLineNumber != 1 {
		t.Fatalf("content starts at line %d, want 1", match.ContentStartLineNumber)
	}
	if want := "one\ntwo\nthree\nneedle\nfive\nsix\nseven"; match.Content != want {
		t.Fatalf("content = %q, want %q", match.Content, want)
	}
}

// The window stops at the sides of the match, so a hit deep in a long file
// comes back with its surroundings rather than with the rest of the memory.
func TestSearchWindowStopsAtTheSidesOfTheMatch(t *testing.T) {
	b := indexedBackend(t, map[string]string{
		"extensions/ad_hoc/notes/notes.md": padded(strings.Repeat("filler line\n", 30) + "needle\n" + strings.Repeat("tail line\n", 30)),
	})
	response, err := b.Search(SearchRequest{Queries: []string{"needle"}, TopK: MaxSearchResults})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(response.Matches) != 1 {
		t.Fatalf("matches = %d, want 1", len(response.Matches))
	}
	match := response.Matches[0]
	if want := 2*searchContextLines + 1; strings.Count(match.Content, "\n")+1 != want {
		t.Fatalf("content = %q, want the %d lines of a ±%d window", match.Content, want, searchContextLines)
	}
	if want := match.MatchLineNumber - searchContextLines; match.ContentStartLineNumber != want {
		t.Fatalf("content starts at line %d, want %d", match.ContentStartLineNumber, want)
	}
}

// The memory instructions tell the model an absolute path inside either base
// path resolves, so a path copied verbatim out of the layout has to land on
// the mounted global root instead of being refused as outside the primary
// root.
func TestScopedBackendRoutesAbsoluteMountPaths(t *testing.T) {
	projectRoot := filepath.Join(t.TempDir(), "project")
	globalRoot := filepath.Join(t.TempDir(), "global")
	for _, dir := range []string{
		projectRoot,
		filepath.Join(globalRoot, "extensions", "ad_hoc", "notes"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(projectRoot, "MEMORY.md"), []byte(padded("project needle\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(globalRoot, "MEMORY.md"), []byte(padded("global needle\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(globalRoot, "extensions", "ad_hoc", "notes", "g.md"), []byte(padded("global note needle\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	backend := NewScoped(projectRoot, globalRoot).WithSearchIndex(testSearchIndexDB(t))

	read, err := backend.Read(ReadRequest{Path: filepath.Join(globalRoot, "MEMORY.md"), LineOffset: 1})
	if err != nil {
		t.Fatalf("read by absolute global path: %v", err)
	}
	if !strings.HasPrefix(read.Content, "global needle\n") || read.Path != "global/MEMORY.md" {
		t.Fatalf("absolute global read = %#v", read)
	}
	relativeRead, err := backend.Read(ReadRequest{Path: "global/MEMORY.md", LineOffset: 1})
	if err != nil || relativeRead.Path != read.Path || relativeRead.Content != read.Content {
		t.Fatalf("relative global read = %#v, err = %v", relativeRead, err)
	}
	projectRead, err := backend.Read(ReadRequest{Path: filepath.Join(projectRoot, "MEMORY.md"), LineOffset: 1})
	if err != nil || !strings.HasPrefix(projectRead.Content, "project needle\n") {
		t.Fatalf("absolute project read = %#v, err = %v", projectRead, err)
	}

	listed, err := backend.List(ListRequest{Path: &globalRoot, MaxResults: 10})
	if err != nil {
		t.Fatalf("list by absolute global root: %v", err)
	}
	if len(listed.Entries) != 2 || listed.Entries[0].Path != "global/MEMORY.md" || listed.Entries[1].Path != "global/extensions" {
		t.Fatalf("absolute global listing = %#v", listed.Entries)
	}
	subdir := filepath.Join(globalRoot, "extensions")
	sub, err := backend.List(ListRequest{Path: &subdir, MaxResults: 10})
	if err != nil {
		t.Fatalf("list by absolute global subdirectory: %v", err)
	}
	if len(sub.Entries) != 1 || sub.Entries[0].Path != "global/extensions/ad_hoc" {
		t.Fatalf("absolute global subdirectory listing = %#v", sub.Entries)
	}

	absGlobalFile := filepath.Join(globalRoot, "MEMORY.md")
	byFile, err := backend.Search(SearchRequest{Queries: []string{"needle"}, Path: &absGlobalFile, TopK: 10})
	if err != nil {
		t.Fatalf("search by absolute global file: %v", err)
	}
	if len(byFile.Matches) != 1 || byFile.Matches[0].Path != "global/MEMORY.md" {
		t.Fatalf("absolute global file search = %#v", byFile.Matches)
	}
	byRoot, err := backend.Search(SearchRequest{Queries: []string{"needle"}, Path: &globalRoot, TopK: 10})
	if err != nil {
		t.Fatalf("search by absolute global root: %v", err)
	}
	foundPaths := make([]string, 0, len(byRoot.Matches))
	for _, match := range byRoot.Matches {
		foundPaths = append(foundPaths, match.Path)
	}
	sort.Strings(foundPaths)
	if strings.Join(foundPaths, ",") != "global/MEMORY.md,global/extensions/ad_hoc/notes/g.md" {
		t.Fatalf("absolute global root search = %v", foundPaths)
	}

	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.MkdirAll(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(elsewhere, "MEMORY.md"), []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Read(ReadRequest{Path: filepath.Join(elsewhere, "MEMORY.md"), LineOffset: 1}); err == nil {
		t.Fatal("absolute path outside every root accepted")
	}
}

func TestScopelessBackendRoutesAbsoluteMountPaths(t *testing.T) {
	globalRoot := filepath.Join(t.TempDir(), "global")
	if err := os.MkdirAll(globalRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(globalRoot, "MEMORY.md"), []byte(padded("global needle\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	backend := NewScoped("", globalRoot).WithSearchIndex(testSearchIndexDB(t))
	absGlobal := filepath.Join(globalRoot, "MEMORY.md")
	read, err := backend.Read(ReadRequest{Path: absGlobal, LineOffset: 1})
	if err != nil {
		t.Fatalf("scope-less read by absolute global path: %v", err)
	}
	if !strings.HasPrefix(read.Content, "global needle\n") || read.Path != "global/MEMORY.md" {
		t.Fatalf("scope-less absolute global read = %#v", read)
	}
	listed, err := backend.List(ListRequest{Path: &globalRoot, MaxResults: 10})
	if err != nil {
		t.Fatalf("scope-less list by absolute global root: %v", err)
	}
	if len(listed.Entries) != 1 || listed.Entries[0].Path != "global/MEMORY.md" {
		t.Fatalf("scope-less absolute global listing = %#v", listed.Entries)
	}
	searched, err := backend.Search(SearchRequest{Queries: []string{"needle"}, Path: &absGlobal, TopK: 10})
	if err != nil {
		t.Fatalf("scope-less search by absolute global path: %v", err)
	}
	if len(searched.Matches) != 1 || searched.Matches[0].Path != "global/MEMORY.md" {
		t.Fatalf("scope-less absolute global search = %#v", searched.Matches)
	}
	if _, err := backend.Read(ReadRequest{Path: filepath.Join(t.TempDir(), "elsewhere.md"), LineOffset: 1}); err == nil {
		t.Fatal("absolute path outside every root accepted")
	}
	if _, err := backend.List(ListRequest{MaxResults: 10}); err == nil {
		t.Fatal("scope-less backend listed a primary root")
	}
}

// The global mount is a directory of the primary root, so it belongs to the
// root's own listing inside max_results and the cursor's pages, not stitched
// on after a page was cut where it exceeds max_results and repeats on every
// page.
func TestListPagesSyntheticGlobalMountWithinMaxResults(t *testing.T) {
	projectRoot := filepath.Join(t.TempDir(), "project")
	globalRoot := filepath.Join(t.TempDir(), "global")
	if err := os.MkdirAll(filepath.Join(projectRoot, "extensions", "ad_hoc", "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(globalRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, "MEMORY.md"), []byte("project\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(globalRoot, "MEMORY.md"), []byte("global\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	backend := NewScoped(projectRoot, globalRoot)

	collected := make([]string, 0, 3)
	cursor := ""
	pages := 0
	for {
		var cursorPtr *string
		if cursor != "" {
			cursorPtr = &cursor
		}
		page, err := backend.List(ListRequest{Cursor: cursorPtr, MaxResults: 1})
		if err != nil {
			t.Fatalf("page %d: %v", pages+1, err)
		}
		if len(page.Entries) > 1 {
			t.Fatalf("page %d returned %d entries for max_results 1: %#v", pages+1, len(page.Entries), page.Entries)
		}
		for _, entry := range page.Entries {
			collected = append(collected, entry.Path)
		}
		pages++
		if page.NextCursor == nil {
			if page.Truncated {
				t.Fatalf("last page truncated without a next cursor: %#v", page)
			}
			break
		}
		if !page.Truncated {
			t.Fatalf("page %d has a next cursor but is not truncated: %#v", pages, page)
		}
		if pages > 5 {
			t.Fatalf("pages did not end: %v", collected)
		}
		cursor = *page.NextCursor
	}
	want := "MEMORY.md,extensions,global"
	if strings.Join(collected, ",") != want {
		t.Fatalf("paged entries = %v, want %s", collected, want)
	}
	extensions := "extensions"
	sub, err := backend.List(ListRequest{Path: &extensions, MaxResults: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(sub.Entries) != 1 || sub.Entries[0].Path != "extensions/ad_hoc" {
		t.Fatalf("subdirectory listing = %#v", sub.Entries)
	}
}

// On a case-insensitive filesystem resolve finds a file in whatever case the
// caller spelled it, while the walk reports the on-disk spelling; a scope
// built from the caller's spelling used to filter every match out and answer
// with an empty result instead of the file.
func TestSearchScopeMatchesCallerCaseOnCaseInsensitiveVolumes(t *testing.T) {
	root := filepath.Join(t.TempDir(), "memories")
	if err := os.MkdirAll(filepath.Join(root, "extensions", "ad_hoc", "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte(padded("needle in memory\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "extensions", "ad_hoc", "notes", "note.md"), []byte(padded("note needle\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	_, caseErr := os.Stat(filepath.Join(root, "memory.md"))
	caseInsensitive := caseErr == nil
	backend := New(root).WithSearchIndex(testSearchIndexDB(t))

	exact, err := backend.Search(SearchRequest{Queries: []string{"needle"}, Path: strPtr("MEMORY.md"), TopK: 10})
	if err != nil || len(exact.Matches) != 1 || exact.Matches[0].Path != "MEMORY.md" {
		t.Fatalf("exact path search = %#v, err = %v", exact.Matches, err)
	}
	lowerFile := "memory.md"
	if !caseInsensitive {
		if _, err := backend.Search(SearchRequest{Queries: []string{"needle"}, Path: &lowerFile, TopK: 10}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("wrong-case path on a case-sensitive volume: err = %v, want ErrNotFound", err)
		}
		return
	}
	found, err := backend.Search(SearchRequest{Queries: []string{"needle"}, Path: &lowerFile, TopK: 10})
	if err != nil {
		t.Fatalf("wrong-case file path search: %v", err)
	}
	if len(found.Matches) != 1 || found.Matches[0].Path != "MEMORY.md" {
		t.Fatalf("wrong-case file path search = %#v", found.Matches)
	}
	lowerDir := "EXTENSIONS/AD_HOC/NOTES/NOTE.MD"
	inDir, err := backend.Search(SearchRequest{Queries: []string{"needle"}, Path: &lowerDir, TopK: 10})
	if err != nil {
		t.Fatalf("wrong-case nested path search: %v", err)
	}
	if len(inDir.Matches) != 1 || inDir.Matches[0].Path != "extensions/ad_hoc/notes/note.md" {
		t.Fatalf("wrong-case nested path search = %#v", inDir.Matches)
	}
}

// Two different notes written in the same second under the same slug used to
// collide on O_EXCL and lose the second one with an error. The store's own
// note names already take a -2, -3, ... suffix; a different note takes the
// same suffix and never overwrites the file already there.
func TestAdHocNoteSameNameCollisionTakesNextSuffix(t *testing.T) {
	root := filepath.Join(t.TempDir(), "memories")
	backend := New(root)
	filename := "2026-05-26T13-42-08-review-style.md"
	first, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, "first body")
	if err != nil {
		t.Fatal(err)
	}
	if first != AdHocNotesDir+"/"+filename {
		t.Fatalf("first path = %q", first)
	}
	second, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, "second body")
	if err != nil {
		t.Fatal(err)
	}
	secondName := "2026-05-26T13-42-08-review-style-2.md"
	if second != AdHocNotesDir+"/"+secondName {
		t.Fatalf("second path = %q, want %q", second, AdHocNotesDir+"/"+secondName)
	}
	third, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, "third body")
	if err != nil {
		t.Fatal(err)
	}
	thirdName := "2026-05-26T13-42-08-review-style-3.md"
	if third != AdHocNotesDir+"/"+thirdName {
		t.Fatalf("third path = %q, want %q", third, AdHocNotesDir+"/"+thirdName)
	}
	for name, want := range map[string]string{filename: "first body", secondName: "second body", thirdName: "third body"} {
		content, err := os.ReadFile(filepath.Join(root, "extensions", "ad_hoc", "notes", name))
		if err != nil {
			t.Fatal(err)
		}
		if string(content) != want {
			t.Fatalf("%s content = %q, want %q", name, content, want)
		}
	}
	longSlug := strings.Repeat("a", 77) + "-bc"
	longName := "2026-05-26T13-42-08-" + longSlug + ".md"
	longBackend := New(filepath.Join(t.TempDir(), "memories"))
	if _, err := longBackend.AddAdHocNote(AdHocNoteScopeProject, longName, "long first"); err != nil {
		t.Fatal(err)
	}
	longSecond, err := longBackend.AddAdHocNote(AdHocNoteScopeProject, longName, "long second")
	if err != nil {
		t.Fatal(err)
	}
	wantLong := AdHocNotesDir + "/2026-05-26T13-42-08-" + strings.Repeat("a", 77) + "-2.md"
	if longSecond != wantLong {
		t.Fatalf("long slug second path = %q, want %q", longSecond, wantLong)
	}
}

// The same note written again under the same name is a retry, not a second
// note: the store keeps the refusal it always gave, so a re-imported note is
// skipped instead of landing as another copy, and the file on disk is the one
// that was already there.
func TestAdHocNoteIdenticalCollisionReturnsAlreadyExists(t *testing.T) {
	root := filepath.Join(t.TempDir(), "memories")
	backend := New(root)
	filename := "2026-05-26T13-42-08-review-style.md"
	first, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, "same body")
	if err != nil {
		t.Fatal(err)
	}
	if first != AdHocNotesDir+"/"+filename {
		t.Fatalf("first path = %q", first)
	}
	_, err = backend.AddAdHocNote(AdHocNoteScopeProject, filename, "same body")
	if want := "ad-hoc note '" + filename + "' already exists"; err == nil || err.Error() != want {
		t.Fatalf("identical note error = %v, want %q", err, want)
	}
	entries, err := os.ReadDir(filepath.Join(root, "extensions", "ad_hoc", "notes"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filename {
		t.Fatalf("notes on disk = %v, want only %s", entries, filename)
	}
	// The same rule holds once the name has moved to -2: a retry of the
	// second note is refused there too rather than taking a -3.
	second, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, "different body")
	if err != nil {
		t.Fatal(err)
	}
	secondName := "2026-05-26T13-42-08-review-style-2.md"
	if second != AdHocNotesDir+"/"+secondName {
		t.Fatalf("second path = %q, want %q", second, AdHocNotesDir+"/"+secondName)
	}
	_, err = backend.AddAdHocNote(AdHocNoteScopeProject, filename, "different body")
	if want := "ad-hoc note '" + secondName + "' already exists"; err == nil || err.Error() != want {
		t.Fatalf("-2 identical note error = %v, want %q", err, want)
	}
	entries, err = os.ReadDir(filepath.Join(root, "extensions", "ad_hoc", "notes"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("notes on disk = %d, want 2", len(entries))
	}
}

// A directory where every suffixed name is taken still fails with an error
// instead of looping forever, and the note is never overwritten.
func TestAdHocNoteCollisionLimitReturnsError(t *testing.T) {
	root := filepath.Join(t.TempDir(), "memories")
	backend := New(root)
	filename := "2026-05-26T13-42-08-review-style.md"
	seen := make(map[string]bool)
	for attempt := 1; attempt <= 100; attempt++ {
		path, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, fmt.Sprintf("body %d", attempt))
		if err != nil {
			t.Fatalf("attempt %d: %v", attempt, err)
		}
		if seen[path] {
			t.Fatalf("attempt %d reused path %q", attempt, path)
		}
		seen[path] = true
	}
	_, err := backend.AddAdHocNote(AdHocNoteScopeProject, filename, "over the limit")
	if err == nil {
		t.Fatal("a name past the collision limit was accepted")
	}
	if !strings.Contains(err.Error(), "ad-hoc note") {
		t.Fatalf("collision limit error = %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(root, "extensions", "ad_hoc", "notes"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 100 {
		t.Fatalf("notes on disk = %d, want 100", len(entries))
	}
	tenth, err := os.ReadFile(filepath.Join(root, "extensions", "ad_hoc", "notes", "2026-05-26T13-42-08-review-style-10.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(tenth) != "body 10" {
		t.Fatalf("tenth note content = %q", tenth)
	}
}

// A trailing newline ends the last line rather than starting an empty one:
// reading the line after it must fail like any other out-of-range offset
// instead of returning an empty body that claims the file has that line.
func TestReadRejectsTheLineAfterATrailingNewline(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte("only-line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	backend := New(root)
	first, err := backend.Read(ReadRequest{Path: "MEMORY.md", LineOffset: 1})
	if err != nil {
		t.Fatal(err)
	}
	if first.Content != "only-line\n" || first.Truncated {
		t.Fatalf("first line = %#v", first)
	}
	if _, err := backend.Read(ReadRequest{Path: "MEMORY.md", LineOffset: 2}); err == nil ||
		!strings.Contains(err.Error(), "line_offset exceeds file length") {
		t.Fatalf("line after the trailing newline: err = %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte("first\nsecond\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	last, err := backend.Read(ReadRequest{Path: "MEMORY.md", LineOffset: 2})
	if err != nil {
		t.Fatal(err)
	}
	if last.Content != "second\n" {
		t.Fatalf("last line = %#v", last)
	}
	if _, err := backend.Read(ReadRequest{Path: "MEMORY.md", LineOffset: 3}); err == nil ||
		!strings.Contains(err.Error(), "line_offset exceeds file length") {
		t.Fatalf("line past the last line: err = %v", err)
	}
}

// An empty result set is an empty JSON array, not null: a client told matches
// is null has to special-case a missing list where [] reads as what it is,
// "nothing matched".
func TestEmptyListAndSearchEncodeAsEmptyArrays(t *testing.T) {
	backend := New(t.TempDir()).WithSearchIndex(testSearchIndexDB(t))
	listed, err := backend.List(ListRequest{MaxResults: 10})
	if err != nil {
		t.Fatal(err)
	}
	encodedList, err := json.Marshal(listed)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encodedList), `"entries":[]`) {
		t.Fatalf("empty list encoded = %s, want entries as []", encodedList)
	}
	searched, err := backend.Search(SearchRequest{Queries: []string{"needle"}, TopK: 10})
	if err != nil {
		t.Fatal(err)
	}
	encodedSearch, err := json.Marshal(searched)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encodedSearch), `"matches":[]`) {
		t.Fatalf("empty search encoded = %s, want matches as []", encodedSearch)
	}
}

// TestReadReportsTheOmittedLineRange holds the response's own account of a
// cut: the omitted range names the whole lines the budget hid, a read with no
// cut carries no range at all, and a line-window cut that hid nothing reports
// truncation without inventing one.
func TestReadReportsTheOmittedLineRange(t *testing.T) {
	root := t.TempDir()
	fileLines := make([]string, 0, 400)
	for i := 1; i <= 400; i++ {
		fileLines = append(fileLines, fmt.Sprintf("realfileline_%d", i))
	}
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte(strings.Join(fileLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	backend := New(root)
	cut, err := backend.Read(ReadRequest{Path: "MEMORY.md", LineOffset: 1, MaxTokens: 600})
	if err != nil {
		t.Fatal(err)
	}
	if cut.OmittedFromLine != 76 || cut.OmittedToLine != 330 {
		t.Fatalf("omitted range = %d-%d, want 76-330", cut.OmittedFromLine, cut.OmittedToLine)
	}
	encoded, err := json.Marshal(cut)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"omitted_from_line":76,"omitted_to_line":330`) {
		t.Fatalf("wire payload = %s", encoded)
	}
	full, err := backend.Read(ReadRequest{Path: "MEMORY.md", LineOffset: 1, MaxTokens: 100000})
	if err != nil {
		t.Fatal(err)
	}
	if full.Truncated || full.OmittedFromLine != 0 || full.OmittedToLine != 0 {
		t.Fatalf("full = %#v", full)
	}
	if full.Content != strings.Join(fileLines, "\n")+"\n" {
		t.Fatalf("an uncut read must return the file byte for byte: %q", full.Content)
	}
	encoded, err = json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "omitted") {
		t.Fatalf("an uncut read named an omitted range: %s", encoded)
	}
	two := 2
	window, err := backend.Read(ReadRequest{Path: "MEMORY.md", LineOffset: 1, MaxLines: &two})
	if err != nil {
		t.Fatal(err)
	}
	if !window.Truncated || window.Content != "realfileline_1\nrealfileline_2\n" || window.OmittedFromLine != 0 {
		t.Fatalf("line-window read = %#v", window)
	}
}

// A match may only report the terms the line it returns really carries.
//
// The index recalls a line; the line is what the reader is shown, and a
// surface marks MatchedTerms in it. When the index describes a version of the
// file that is no longer on disk, the term it reports is not in the text at
// all: the line comes back as an answer to a word nobody can find in it.
func TestSearchMatchClaimsOnlyTermsTheLineCarries(t *testing.T) {
	// A signal is a claim about a line: it reports two terms, and the live
	// line carries one of them.
	live := "the carried word stands alone\n"
	signals := fileSignals{
		1: &lineSignal{terms: map[int][]string{0: {"stale"}, 1: {"carried"}}, score: -3},
	}
	matches := searchFile("rollout_summaries/note.md", live, []string{"stale", "carried"}, signals)
	if len(matches) != 1 {
		t.Fatalf("matches=%d, want the one line that carries a term: %+v", len(matches), matches)
	}
	match := matches[0]
	if got := match.MatchedTerms; len(got) != 1 || got[0] != "carried" {
		t.Fatalf("matched terms = %q, want only the word the line carries", got)
	}
	if got := match.MatchedQueries; len(got) != 1 || got[0] != "carried" {
		t.Fatalf("matched queries = %q, want only the query the line answers", got)
	}
	ghost := fileSignals{1: &lineSignal{terms: map[int][]string{0: {"stale"}}, score: -3}}
	if got := searchFile("rollout_summaries/note.md", live, []string{"stale"}, ghost); len(got) != 0 {
		t.Fatalf("matches=%+v, want none: the line carries no term the signal reports", got)
	}
	// The term has to be a whole word of the line, not a piece of one: a line
	// that writes read_file does not answer a request for read, and a match
	// claiming it would name a word no surface can mark there.
	compound := "read_file only\n"
	substring := fileSignals{1: &lineSignal{terms: map[int][]string{0: {"read"}}, score: -3}}
	if got := searchFile("rollout_summaries/note.md", compound, []string{"read"}, substring); len(got) != 0 {
		t.Fatalf("matches=%+v, want none: read is a piece of read_file, not a word of the line", got)
	}

	// The same defect through the real index: a file rewritten to the same
	// length inside the same second leaves rows for the version it used to be.
	b := indexedBackend(t, map[string]string{"MEMORY.md": padded("stale alpha token\n")})
	path := filepath.Join(b.Root, "MEMORY.md")
	before := time.Unix(1_700_000_000, 100_000_000)
	if err := os.Chtimes(path, before, before); err != nil {
		t.Fatal(err)
	}
	if got := len(searchAll(t, b, "stale").Matches); got != 1 {
		t.Fatalf("matches=%d, want the line before the rewrite", got)
	}
	if err := os.WriteFile(path, []byte(padded("fresh omega token\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	after := time.Unix(1_700_000_000, 900_000_000)
	if err := os.Chtimes(path, after, after); err != nil {
		t.Fatal(err)
	}
	for _, match := range searchAll(t, b, "stale").Matches {
		if len(MatchRanges(match.Content, match.MatchedTerms)) == 0 {
			t.Fatalf("match at line %d claims terms %q the text it returns does not carry: %q",
				match.MatchLineNumber, match.MatchedTerms, match.Content)
		}
	}
}
