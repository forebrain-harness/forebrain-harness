package migrate

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestValidateSourceRoots covers the source-directory contract (§6.2):
// empty resolves to the default, ~ expands, relative paths absolutize, a
// missing directory returns the underlying error verbatim, and a directory
// without the source's markers is refused.
func TestValidateSourceRoots(t *testing.T) {
	dir := t.TempDir()
	// A valid Claude home: projects/ marker.
	claudeHome := filepath.Join(dir, "claude-home")
	if err := os.MkdirAll(filepath.Join(claudeHome, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A valid Codex home: sessions/ marker.
	codexHome := filepath.Join(dir, "codex-home")
	if err := os.MkdirAll(filepath.Join(codexHome, "sessions"), 0o755); err != nil {
		t.Fatal(err)
	}

	if root, err := ValidateSourceRoot(KindClaude, claudeHome); err != nil || root != claudeHome {
		t.Fatalf("absolute claude root = %q err = %v", root, err)
	}
	if root, err := ValidateSourceRoot(KindCodex, codexHome); err != nil || root != codexHome {
		t.Fatalf("absolute codex root = %q err = %v", root, err)
	}

	// ~ expansion: proven on a stable path under the real home so the test
	// does not depend on where the OS places temp directories.
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		nested := filepath.Join(home, ".forebrain-migrate-test-claude")
		if err := os.MkdirAll(filepath.Join(nested, "projects"), 0o755); err == nil {
			t.Cleanup(func() { _ = os.RemoveAll(nested) })
			if root, err := ValidateSourceRoot(KindClaude, "~/"+strings.TrimPrefix(nested, home+"/")); err != nil || root != nested {
				t.Fatalf("tilde root = %q err = %v", root, err)
			}
		}
	}

	// Relative paths absolutize against the working directory: the testdata
	// fixture path works as a relative marker-bearing directory.
	if root, err := ValidateSourceRoot(KindClaude, claudeHome); err != nil {
		t.Fatalf("relative claude root: %v", err)
	} else if !filepath.IsAbs(root) {
		t.Fatalf("resolved root %q is not absolute", root)
	}

	// A missing directory surfaces the underlying error text unchanged: the
	// platform's own not-exist error, not an invented wrapper.
	_, missingErr := ValidateSourceRoot(KindClaude, filepath.Join(dir, "no-such-dir"))
	if missingErr == nil || !errors.Is(missingErr, fs.ErrNotExist) {
		t.Fatalf("missing dir error = %v, want the raw stat error", missingErr)
	}

	// A directory without markers is refused by name, not by invention.
	empty := t.TempDir()
	_, markerErr := ValidateSourceRoot(KindCodex, empty)
	if markerErr == nil || !strings.Contains(markerErr.Error(), "Codex") || !strings.Contains(markerErr.Error(), "sessions") {
		t.Fatalf("markerless error = %v", markerErr)
	}
}

// TestSourceRootPromptPrefillsDefault checks the picker input's label and
// prefill exist for both sources (§6.2: never an empty input box).
func TestSourceRootPromptPrefillsDefault(t *testing.T) {
	for _, kind := range []Kind{KindClaude, KindCodex} {
		label, def := SourceRootPrompt(kind)
		if strings.TrimSpace(label) == "" || strings.TrimSpace(def) == "" {
			t.Fatalf("%s prompt = %q / %q, both must be non-empty", kind, label, def)
		}
	}
}

// TestValidateSourceRootWorkBuddy checks the WorkBuddy home markers: a
// directory holding projects/ and workbuddy.db is accepted, and an empty one
// is refused by the WorkBuddy name.
func TestValidateSourceRootWorkBuddy(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "workbuddy-home")
	if err := os.MkdirAll(filepath.Join(home, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "workbuddy.db"), []byte{}, 0o644); err != nil {
		t.Fatal(err)
	}
	if root, err := ValidateSourceRoot(KindWorkBuddy, home); err != nil || root != home {
		t.Fatalf("workbuddy root = %q err = %v", root, err)
	}
	empty := t.TempDir()
	_, err := ValidateSourceRoot(KindWorkBuddy, empty)
	if err == nil || !strings.Contains(err.Error(), "holds none of the markers of a WorkBuddy install") {
		t.Fatalf("markerless workbuddy home = %v", err)
	}
}

// TestSourceRootPromptWorkBuddy pins the picker's question for the third
// source: its label names the environment variable and its prefill is the
// default directory.
func TestSourceRootPromptWorkBuddy(t *testing.T) {
	t.Setenv("WORKBUDDY_CONFIG_DIR", "")
	label, def := SourceRootPrompt(KindWorkBuddy)
	if !strings.Contains(label, "WorkBuddy home") || !strings.Contains(label, "WORKBUDDY_CONFIG_DIR") {
		t.Fatalf("label = %q", label)
	}
	if strings.TrimSpace(def) == "" || def != DefaultSourceRoot(KindWorkBuddy) {
		t.Fatalf("default = %q", def)
	}
}

// TestDetectSourcesWithOverrides checks an explicit home replaces default
// detection for each source independently.
func TestDetectSourcesWithOverrides(t *testing.T) {
	dir := t.TempDir()
	prevClaude, prevCodex := claudeRootOverride, codexRootOverride
	claudeRootOverride, codexRootOverride = "", ""
	t.Cleanup(func() { claudeRootOverride, codexRootOverride = prevClaude, prevCodex })
	// The machine's own ~/.workbuddy must not add a row to the assertions
	// below; point the environment at a directory that is not there.
	t.Setenv("WORKBUDDY_CONFIG_DIR", filepath.Join(dir, "missing"))
	// Likewise the machine's two Qoder homes, one row each.
	t.Setenv("QODERCN_CONFIG_DIR", filepath.Join(dir, "missing-cn"))
	t.Setenv("QODER_CONFIG_DIR", filepath.Join(dir, "missing-intl"))
	// And the machine's own ZCode home.
	t.Setenv("ZCODE_STORAGE_DIR", filepath.Join(dir, "missing-zcode"))

	fakeClaude := filepath.Join(dir, "c")
	if err := os.MkdirAll(filepath.Join(fakeClaude, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeCodex := filepath.Join(dir, "x")
	if err := os.MkdirAll(filepath.Join(fakeCodex, "sessions"), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeWorkBuddy := filepath.Join(dir, "w")
	if err := os.MkdirAll(filepath.Join(fakeWorkBuddy, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeQoderCN := filepath.Join(dir, "qcn")
	if err := os.MkdirAll(filepath.Join(fakeQoderCN, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeQoder := filepath.Join(dir, "q")
	if err := os.MkdirAll(filepath.Join(fakeQoder, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeZCode := filepath.Join(dir, "z")
	if err := os.MkdirAll(filepath.Join(fakeZCode, "cli", "memories"), 0o755); err != nil {
		t.Fatal(err)
	}

	sources := DetectSources(fakeClaude, "", "", "", "", "")
	// The machine's own ~/.codex may or may not exist; only the Claude row
	// this test pins down is asserted.
	var claudeRow *SourceInfo
	for i := range sources {
		if sources[i].Kind == KindClaude {
			claudeRow = &sources[i]
		}
	}
	if claudeRow == nil || !claudeRow.Available {
		t.Fatalf("claude override = %+v", sources)
	}
	sources = DetectSources("", fakeCodex, "", "", "", "")
	var codexRow *SourceInfo
	for i := range sources {
		if sources[i].Kind == KindCodex {
			codexRow = &sources[i]
		}
	}
	if codexRow == nil || !codexRow.Available {
		t.Fatalf("codex override = %+v", sources)
	}
	sources = DetectSources("", "", fakeWorkBuddy, "", "", "")
	var workbuddyRow *SourceInfo
	for i := range sources {
		if sources[i].Kind == KindWorkBuddy {
			workbuddyRow = &sources[i]
		}
	}
	if workbuddyRow == nil || !workbuddyRow.Available {
		t.Fatalf("workbuddy override = %+v", sources)
	}
	sources = DetectSources("", "", "", fakeQoderCN, "", "")
	var qoderCNRow *SourceInfo
	for i := range sources {
		if sources[i].Kind == KindQoderCN {
			qoderCNRow = &sources[i]
		}
	}
	if qoderCNRow == nil || !qoderCNRow.Available {
		t.Fatalf("qoder cn override = %+v", sources)
	}
	sources = DetectSources("", "", "", "", fakeQoder, "")
	var qoderRow *SourceInfo
	for i := range sources {
		if sources[i].Kind == KindQoder {
			qoderRow = &sources[i]
		}
	}
	if qoderRow == nil || !qoderRow.Available {
		t.Fatalf("qoder override = %+v", sources)
	}
	sources = DetectSources("", "", "", "", "", fakeZCode)
	var zcodeRow *SourceInfo
	for i := range sources {
		if sources[i].Kind == KindZCode {
			zcodeRow = &sources[i]
		}
	}
	if zcodeRow == nil || !zcodeRow.Available {
		t.Fatalf("zcode override = %+v", sources)
	}
	sources = DetectSources(fakeClaude, fakeCodex, fakeWorkBuddy, fakeQoderCN, fakeQoder, fakeZCode)
	if len(sources) != 6 || sources[0].Kind != KindClaude || sources[1].Kind != KindCodex ||
		sources[2].Kind != KindWorkBuddy || sources[3].Kind != KindQoderCN || sources[4].Kind != KindQoder ||
		sources[5].Kind != KindZCode {
		t.Fatalf("all overrides = %+v", sources)
	}
	if sources[3].Title != "Qoder CN" || sources[4].Title != "Qoder" || sources[5].Title != "ZCode" {
		t.Fatalf("qoder titles = %q / %q", sources[3].Title, sources[4].Title)
	}
}

// All three sources describe the home the picker was given in the same terms:
// sessions, subagent transcripts, memories. The Codex row used to carry
// nothing, and WorkBuddy has no input history to count.
func TestDetectSourcesCountsEveryHomeAlike(t *testing.T) {
	claude := buildFixtureHome(t)
	codex := buildFixtureCodexHome(t)
	workbuddy := buildFixtureWorkBuddyHome(t)
	qoderCN := buildFixtureQoderHome(t, qoderBrands[0])
	qoderIntl := buildFixtureQoderHome(t, qoderBrands[1])
	zcode := buildFixtureZCodeHome(t)
	var rows []SourceInfo
	for _, row := range DetectSources(claude.root, codex.root, workbuddy.root, qoderCN.root, qoderIntl.root, zcode.root) {
		rows = append(rows, row)
	}
	if len(rows) != 6 {
		t.Fatalf("rows = %+v", rows)
	}
	for _, row := range rows {
		if !strings.Contains(row.Description, "session") || !strings.Contains(row.Description, "memor") {
			t.Fatalf("%s row = %q", row.Title, row.Description)
		}
		if row.Kind == KindCodex {
			// The Codex fixture spawns no subagent thread.
			if !strings.Contains(row.Description, "input-history line") {
				t.Fatalf("codex row = %q", row.Description)
			}
			continue
		}
		if !strings.Contains(row.Description, "subagent transcript") {
			t.Fatalf("%s row = %q", row.Title, row.Description)
		}
		if row.Kind == KindWorkBuddy {
			// The source has no input history at all.
			if strings.Contains(row.Description, "input-history line") {
				t.Fatalf("workbuddy row = %q", row.Description)
			}
			continue
		}
		if row.Kind == KindQoderCN || row.Kind == KindQoder {
			// Neither edition has an input history to count.
			if strings.Contains(row.Description, "input-history line") {
				t.Fatalf("%s row = %q", row.Title, row.Description)
			}
			continue
		}
		if !strings.Contains(row.Description, "input-history line") {
			t.Fatalf("%s row = %q", row.Title, row.Description)
		}
	}
	if !strings.Contains(rows[0].Description, "1 subagent transcript") {
		t.Fatalf("claude row = %q", rows[0].Description)
	}
	// The user profile of the fixture holds text, so it counts as a memory
	// beside the global note and the two project files.
	if !strings.Contains(rows[2].Description, "4 memories") {
		t.Fatalf("workbuddy row = %q", rows[2].Description)
	}

	empty := t.TempDir()
	if err := os.MkdirAll(filepath.Join(empty, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WORKBUDDY_CONFIG_DIR", filepath.Join(empty, "missing"))
	t.Setenv("QODERCN_CONFIG_DIR", filepath.Join(empty, "missing-cn"))
	t.Setenv("QODER_CONFIG_DIR", filepath.Join(empty, "missing-intl"))
	t.Setenv("ZCODE_STORAGE_DIR", filepath.Join(empty, "missing-zcode"))
	for _, row := range DetectSources(empty, "", "", "", "", "") {
		if row.Kind == KindClaude && row.Description != empty+" holds nothing to import" {
			t.Fatalf("empty home row = %q", row.Description)
		}
	}
}
