package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writePlanFile writes one plan file into dir with a chosen modification time,
// creating the directory: the plan-list tests need mtimes they control.
func writePlanFile(t *testing.T, dir, name, content string, mt time.Time) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatalf("chtimes %s: %v", p, err)
	}
}

// The browse list is what it always was — every .md in the directory, newest
// first — because the directory is now the project's own plans/ directory.
func TestPlansForProjectListsEveryMarkdownNewestFirst(t *testing.T) {
	root := t.TempDir()
	t0 := time.Now().Add(-time.Hour)
	dir := filepath.Join(root, "plans")

	writePlanFile(t, dir, "first-version.md", "# First\n", t0)
	writePlanFile(t, dir, "second-version.md", "# Second\n", t0.Add(time.Minute))
	writePlanFile(t, dir, "README.md", "# Index\n", t0.Add(2*time.Minute))

	plans, err := PlansForProject(root, t.TempDir())
	if err != nil {
		t.Fatalf("PlansForProject: %v", err)
	}
	if len(plans) != 3 {
		t.Fatalf("got %d plans, want 3: %+v", len(plans), plans)
	}
	wantNames := []string{"README.md", "second-version.md", "first-version.md"}
	for i, want := range wantNames {
		if plans[i].Name != want {
			t.Errorf("plans[%d].Name=%q want %q", i, plans[i].Name, want)
		}
		if got, wantPath := plans[i].Path, filepath.Join(dir, want); got != wantPath {
			t.Errorf("plans[%d].Path=%q want %q", i, got, wantPath)
		}
		if plans[i].UpdatedAt.IsZero() {
			t.Errorf("plans[%d].UpdatedAt is zero", i)
		}
	}
	if plans[1].Markdown != "# Second" {
		t.Errorf("plans[1].Markdown=%q want %q", plans[1].Markdown, "# Second")
	}
}

// Ties on modification time order by name so a list never reorders itself
// between two reads of the same directory.
func TestPlansForProjectSameMtimeOrdersByName(t *testing.T) {
	root := t.TempDir()
	mt := time.Now().Add(-time.Hour)
	dir := filepath.Join(root, "plans")

	writePlanFile(t, dir, "b-plan.md", "# B\n", mt)
	writePlanFile(t, dir, "a-plan.md", "# A\n", mt)

	plans, err := PlansForProject(root, t.TempDir())
	if err != nil {
		t.Fatalf("PlansForProject: %v", err)
	}
	if len(plans) != 2 || plans[0].Name != "a-plan.md" || plans[1].Name != "b-plan.md" {
		t.Fatalf("plans=%+v want [a-plan.md b-plan.md]", plans)
	}
}

// A plan list is the .md files and nothing else: isPlanMarkdown is the one
// definition, so the browse list and the ownership filter can never disagree
// about what counts.
func TestPlansForProjectSkipsHiddenAndNonMarkdown(t *testing.T) {
	root := t.TempDir()
	now := time.Now().Add(-time.Hour)
	dir := filepath.Join(root, "plans")

	writePlanFile(t, dir, "real-plan.md", "# Real\n", now)
	writePlanFile(t, dir, ".draft.md", "# Draft\n", now.Add(time.Minute))
	writePlanFile(t, dir, "notes.txt", "not a plan", now.Add(2*time.Minute))
	if err := os.MkdirAll(filepath.Join(dir, "archive.md"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	plans, err := PlansForProject(root, t.TempDir())
	if err != nil {
		t.Fatalf("PlansForProject: %v", err)
	}
	if len(plans) != 1 || plans[0].Name != "real-plan.md" {
		t.Fatalf("plans=%+v want exactly real-plan.md", plans)
	}
}

// A plan too large to belong in a list still appears, without text: dropping
// it would hide that the conversation planned, and carrying it would put a
// huge body in one JSON response.
func TestPlansForProjectOversizedPlanArrivesWithoutText(t *testing.T) {
	root := t.TempDir()
	now := time.Now().Add(-time.Hour)
	dir := filepath.Join(root, "plans")

	writePlanFile(t, dir, "small.md", "# Small\n", now)
	huge := strings.Repeat("x", maxListedPlanBytes+1)
	writePlanFile(t, dir, "huge.md", huge, now.Add(time.Minute))

	plans, err := PlansForProject(root, t.TempDir())
	if err != nil {
		t.Fatalf("PlansForProject: %v", err)
	}
	if len(plans) != 2 {
		t.Fatalf("got %d plans, want 2", len(plans))
	}
	if plans[0].Name != "huge.md" || plans[0].Markdown != "" {
		t.Errorf("oversized plan=%q markdown len=%d, want huge.md with empty text", plans[0].Name, len(plans[0].Markdown))
	}
	if plans[1].Markdown != "# Small" {
		t.Errorf("small plan markdown=%q want %q", plans[1].Markdown, "# Small")
	}
}

// TestHasImplementationRecord pins the heading match that closes the loop: a
// heading line counts at any case and with surrounding space, a mention in prose
// does not.
func TestHasImplementationRecord(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		want    bool
	}{
		{name: "heading", content: "# Plan\n\n" + ImplementationHeading + "\n\nLanded.\n", want: true},
		{name: "heading with spaces", content: "# Plan\n\n   " + ImplementationHeading + "   \n", want: true},
		{name: "heading in lower case", content: "## implementation status\n", want: true},
		{name: "mentioned in prose", content: "Append a ## Implementation Status section when done.\n", want: false},
		{name: "no record", content: "# Plan\n\n- [ ] do it\n", want: false},
	} {
		if got := HasImplementationRecord(tc.content); got != tc.want {
			t.Errorf("%s: HasImplementationRecord=%v want %v", tc.name, got, tc.want)
		}
	}
}
