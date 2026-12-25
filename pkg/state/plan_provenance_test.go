package state

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWritePlanProvenanceInsertsAfterTheTitle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "001-plan.md")
	body := "# Plan 001: ship it\n\n## Status\n\n- **Priority**: P1\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	prov := PlanProvenance{
		Model:             "zhipuai/glm-5.3@high",
		ReviewRounds:      2,
		LastReviewVerdict: "Verdict: approve with changes — pin the test.",
	}
	if err := WritePlanProvenance(path, prov); err != nil {
		t.Fatalf("WritePlanProvenance: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "# Plan 001: ship it\n\n" + strings.Join(prov.Lines(), "\n") + "\n\n## Status\n\n- **Priority**: P1\n"
	if string(got) != want {
		t.Fatalf("plan file:\n%s\nwant:\n%s", got, want)
	}
}

func TestWritePlanProvenanceReplacesItsOwnBulletsInPlace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "001-plan.md")
	body := "# Plan 001\n\nProse before.\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	first := PlanProvenance{Model: "openai/gpt-5.1", ReviewRounds: 0}
	if err := WritePlanProvenance(path, first); err != nil {
		t.Fatal(err)
	}
	second := PlanProvenance{
		Model:             "zhipuai/glm-5.3@max",
		ReviewRounds:      3,
		LastReviewVerdict: "Verdict: approve — all fixed.",
	}
	if err := WritePlanProvenance(path, second); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(got), planProvenanceModelPrefix) != 1 {
		t.Fatalf("provenance block duplicated:\n%s", got)
	}
	want := "# Plan 001\n\n" + strings.Join(second.Lines(), "\n") + "\n\nProse before.\n"
	if string(got) != want {
		t.Fatalf("plan file:\n%s\nwant:\n%s", got, want)
	}
	if strings.Contains(string(got), "openai/gpt-5.1") {
		t.Fatalf("old provenance stayed behind:\n%s", got)
	}
}

func TestWritePlanProvenanceDropsStrayBulletsAndInsertsAFreshBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "001-plan.md")
	body := "# Plan 001\n\n" + planProvenanceModelPrefix + "stale-model\n\n## Steps\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	prov := PlanProvenance{Model: "openai/gpt-5.1"}
	if err := WritePlanProvenance(path, prov); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "stale-model") {
		t.Fatalf("stray provenance line stayed behind:\n%s", got)
	}
	if !strings.Contains(string(got), strings.Join(prov.Lines(), "\n")) {
		t.Fatalf("fresh provenance block missing:\n%s", got)
	}
}

func TestWritePlanProvenanceWithoutATitleStartsAtTheTop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.md")
	if err := os.WriteFile(path, []byte("just body\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	prov := PlanProvenance{Model: "openai/gpt-5.1"}
	if err := WritePlanProvenance(path, prov); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join(prov.Lines(), "\n") + "\n\njust body\n"
	if string(got) != want {
		t.Fatalf("plan file:\n%s\nwant:\n%s", got, want)
	}
}

func TestWritePlanProvenanceMissingFileIsANoOp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "absent.md")
	if err := WritePlanProvenance(path, PlanProvenance{Model: "openai/gpt-5.1"}); err != nil {
		t.Fatalf("WritePlanProvenance: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("missing plan file was created: %v", err)
	}
}

// The stamp rewrites the user's own plan file, so it keeps whatever
// permissions that file had instead of forcing it to 0644.
func TestWritePlanProvenanceKeepsTheFilesOwnPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no unix permission bits to preserve")
	}
	path := filepath.Join(t.TempDir(), "001-plan.md")
	if err := os.WriteFile(path, []byte("# Plan 001\n\nBody.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatalf("chmod plan file: %v", err)
	}
	if err := WritePlanProvenance(path, PlanProvenance{Model: "openai/gpt-5.1"}); err != nil {
		t.Fatalf("WritePlanProvenance: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("plan file mode = %04o, want 0600 (its own)", got)
	}
}

func TestPlanProvenanceLinesNameTheAbsentFacts(t *testing.T) {
	got := strings.Join(PlanProvenance{}.Lines(), "\n")
	if !strings.Contains(got, planProvenanceModelPrefix+"unknown") ||
		!strings.Contains(got, planProvenanceRoundsPrefix+"0") ||
		!strings.Contains(got, planProvenanceVerdictPrefix+"none") {
		t.Fatalf("empty provenance block:\n%s", got)
	}
}
