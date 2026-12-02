package skill

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeDiscoverySkill(t *testing.T, dir, frontmatter, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\n"+frontmatter+"\n---\n\n"+body+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestDiscoveryIgnoresSkillsWithoutADescription pins the rule in the one place
// every listing now comes through: a SKILL.md with no description is not a
// skill. The description is how a skill reaches the model at all — the catalog
// lists name, description and path, and the model decides from the description
// alone — so a skill without one could never be chosen, and listing it would
// only offer a toggle that changes nothing.
func TestDiscoveryIgnoresSkillsWithoutADescription(t *testing.T) {
	root := t.TempDir()
	writeDiscoverySkill(t, filepath.Join(root, "described"), "name: described\ndescription: Does a thing", "body")
	writeDiscoverySkill(t, filepath.Join(root, "bare"), "name: bare", "body")
	writeDiscoverySkill(t, filepath.Join(root, "blank"), "name: blank\ndescription: \"   \"", "body")

	found := scanSkillRoots([]string{root})
	if len(found) != 1 || found[0].Name != "described" {
		names := make([]string, 0, len(found))
		for _, item := range found {
			names = append(names, item.Name)
		}
		t.Fatalf("scanner returned %v, want only the described skill", names)
	}

	// Every listing is built on that scan, so none of them may disagree.
	discovered, err := (Loader{Roots: []string{root}}).Discover()
	if err != nil {
		t.Fatal(err)
	}
	if len(discovered) != 1 || discovered[0].Name != "described" {
		t.Fatalf("runtime discovery returned %+v", discovered)
	}
	managed, err := (&Hub{Layers: []Root{{Path: root}}}).ListManaged()
	if err != nil {
		t.Fatal(err)
	}
	if len(managed) != 1 || managed[0].Name != "described" {
		t.Fatalf("management listing returned %+v", managed)
	}
	catalog, err := Catalog([]string{root}, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(catalog, "bare") || strings.Contains(catalog, "blank") {
		t.Fatalf("prompt catalog describes a skill with no description:\n%s", catalog)
	}
}

// A skill whose allowed-tools uses the YAML list spelling — the one Claude
// Code skills ship — used to fail frontmatter parsing and vanish from every
// listing at once. The scan is the one place that decides what counts as a
// skill, so this pins the spelling at that gate and at the management view
// built on it.
func TestDiscoveryAcceptsListSpelledAllowedTools(t *testing.T) {
	root := t.TempDir()
	writeDiscoverySkill(t, filepath.Join(root, "humanizer-zh"),
		"name: humanizer-zh\ndescription: 去除文本中的 AI 生成痕迹。\nallowed-tools:\n  - Read\n  - Write\n  - Edit",
		"body")

	found := scanSkillRoots([]string{root})
	if len(found) != 1 || found[0].Name != "humanizer-zh" {
		t.Fatalf("scanner returned %+v, want the humanizer-zh skill", found)
	}
	got := found[0].Skill.AllowedTools
	if len(got) != 3 || got[0] != "Read" || got[1] != "Write" || got[2] != "Edit" {
		t.Fatalf("AllowedTools=%#v, want [Read Write Edit]", got)
	}
	managed, err := (&Hub{Layers: []Root{{Path: root}}}).ListManaged()
	if err != nil {
		t.Fatal(err)
	}
	if len(managed) != 1 || managed[0].Name != "humanizer-zh" {
		t.Fatalf("management listing returned %+v", managed)
	}
	if want := "Read, Write, Edit"; managed[0].AllowedTools != want {
		t.Fatalf("display AllowedTools=%q, want %q", managed[0].AllowedTools, want)
	}
}

// TestDiscoveryRepairsAnUnquotedColonDescription pins the repair at the one
// gate that decides what counts as a skill: the official client guide's most
// common malformed-YAML example used to make the scan return nothing at all —
// not an error, not a listing, no trace.
func TestDiscoveryRepairsAnUnquotedColonDescription(t *testing.T) {
	root := t.TempDir()
	writeDiscoverySkill(t, filepath.Join(root, "pdf-processing"),
		"name: pdf-processing\ndescription: Use this skill when: the user asks about PDFs",
		"body")

	found := scanSkillRoots([]string{root})
	if len(found) != 1 {
		names := make([]string, 0, len(found))
		for _, item := range found {
			names = append(names, item.Name)
		}
		t.Fatalf("scanner returned %v, want the pdf-processing skill", names)
	}
	if found[0].Name != "pdf-processing" {
		t.Fatalf("Name: expected %q, got %q", "pdf-processing", found[0].Name)
	}
	if found[0].Skill.Description != "Use this skill when: the user asks about PDFs" {
		t.Fatalf("Description: expected %q, got %q", "Use this skill when: the user asks about PDFs", found[0].Skill.Description)
	}
}

// TestDiscoveryFindsSkillsInsideABundleOnce covers the layout the built-in
// skills ship in — a bundle directory holding several skills — and pins the
// depth the scan stops at.
func TestDiscoveryFindsSkillsInsideABundleOnce(t *testing.T) {
	root := t.TempDir()
	writeDiscoverySkill(t, filepath.Join(root, ".system", "caveman", "caveman-commit"), "name: caveman-commit\ndescription: Writes commits", "body")
	writeDiscoverySkill(t, filepath.Join(root, ".system", "caveman", "caveman-review"), "name: caveman-review\ndescription: Reviews changes", "body")
	// One level deeper than a bundle is out of reach, deliberately.
	writeDiscoverySkill(t, filepath.Join(root, ".system", "caveman", "extra", "too-deep"), "name: too-deep\ndescription: Too deep", "body")

	found := scanSkillRoots([]string{filepath.Join(root, ".system")})
	names := make([]string, 0, len(found))
	for _, item := range found {
		names = append(names, item.Name)
	}
	want := map[string]bool{"caveman-commit": true, "caveman-review": true}
	for _, name := range names {
		if !want[name] {
			t.Fatalf("scanner returned %v, want only the bundle's own skills", names)
		}
		delete(want, name)
	}
	if len(want) != 0 {
		t.Fatalf("scanner returned %v, missing %v", names, want)
	}
	// The skill's real directory is what the catalog hands the model, bundle
	// directory and all.
	for _, item := range found {
		if filepath.Base(filepath.Dir(item.Dir)) != "caveman" {
			t.Fatalf("skill %q resolved to %q, losing the bundle directory", item.Name, item.Dir)
		}
	}
}

func TestValidateSkillContentRequiresADescription(t *testing.T) {
	if err := ValidateSkillContent([]byte("---\nname: demo\ndescription: Does a thing\n---\n\nbody\n")); err != nil {
		t.Fatalf("a complete skill was refused: %v", err)
	}
	if err := ValidateSkillContent([]byte("---\nname: demo\n---\n\nbody\n")); err == nil {
		t.Fatal("a skill with no description was accepted")
	}
	if err := ValidateSkillContent([]byte("no frontmatter at all")); err == nil {
		t.Fatal("a file that is not a skill was accepted")
	}
}

// TestInstallRefusesASkillWithoutADescription pins the entry gate at the one
// boundary every install path crosses: a directory that discovery would refuse
// to load must not land in a skills directory in the first place, where it
// would sit as a skill the user installed and can never use.
func TestInstallRefusesASkillWithoutADescription(t *testing.T) {
	source := filepath.Join(t.TempDir(), "demo")
	writeDiscoverySkill(t, source, "name: demo", "body")
	dest := t.TempDir()

	err := installSkillDirWithLock("", source, dest, "demo", LockEntry{})
	if err == nil {
		t.Fatal("a skill with no description was installed")
	}
	if !errors.Is(err, ErrMissingDescription) {
		t.Fatalf("install error = %v, want the missing-description refusal", err)
	}
	if _, statErr := os.Stat(filepath.Join(dest, "demo")); !os.IsNotExist(statErr) {
		t.Fatal("the refused skill was copied into the destination anyway")
	}
}

// A package's install picker offers what can actually be installed.
func TestDiscoverSkillDirsSkipsSkillsWithoutADescription(t *testing.T) {
	repo := t.TempDir()
	writeDiscoverySkill(t, filepath.Join(repo, "good"), "name: good\ndescription: Installable", "body")
	writeDiscoverySkill(t, filepath.Join(repo, "bare"), "name: bare", "body")

	found, err := discoverSkillDirs(repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].Name != "good" {
		t.Fatalf("package discovery returned %+v", found)
	}
}

// Creating or updating a skill goes through the same gate: an update that drops
// the description would take the skill out of every listing without saying so.
func TestCreateAndUpdateRefuseASkillWithoutADescription(t *testing.T) {
	svc := &Service{Home: t.TempDir()}
	bare := "---\nname: demo\n---\n\nbody\n"
	if _, err := svc.Create(CreateRequest{Name: "demo", Content: bare}); !errors.Is(err, ErrMissingDescription) {
		t.Fatalf("create error = %v, want the missing-description refusal", err)
	}
	if _, err := svc.Update(UpdateRequest{Name: "demo", Content: bare}); !errors.Is(err, ErrMissingDescription) {
		t.Fatalf("update error = %v, want the missing-description refusal", err)
	}
}

// The scan is the one place that decides what counts as a skill, so it also
// reports why it dropped a directory: a diagnostics pass can then say what is
// missing rather than leaving the user to wonder where the skill went.
func TestScanReportsWhyASkillWasSkipped(t *testing.T) {
	root := t.TempDir()
	writeDiscoverySkill(t, filepath.Join(root, "good"), "name: good\ndescription: Does a thing", "body")
	writeDiscoverySkill(t, filepath.Join(root, "bare"), "name: bare", "body")
	writeDiscoverySkill(t, filepath.Join(root, "broken"), "name: [unclosed", "body")

	found, skipped := scanSkillRootsWithSkips([]string{root})
	if len(found) != 1 || found[0].Name != "good" {
		t.Fatalf("scanner returned %+v, want only the good skill", found)
	}
	if len(skipped) != 2 {
		t.Fatalf("skipped = %+v, want two directories", skipped)
	}
	byReason := make(map[string]bool, len(skipped))
	for _, item := range skipped {
		byReason[item.Reason] = true
	}
	if !byReason[ErrMissingDescription.Error()] {
		t.Fatalf("skipped reasons = %+v, want the missing-description refusal", byReason)
	}
	sawParse := false
	for reason := range byReason {
		if strings.Contains(reason, "does not parse") {
			sawParse = true
		}
	}
	if !sawParse {
		t.Fatalf("skipped reasons = %+v, want a parse failure", byReason)
	}
}

// A kept skill that departs from the spec is not dropped: the scan carries the
// departures so the read path can report them while still loading the skill.
func TestScanCarriesSpecWarningsForAKeptSkill(t *testing.T) {
	root := t.TempDir()
	writeDiscoverySkill(t, filepath.Join(root, "pdf-processing"),
		"name: PDF--Processing\ndescription: "+strings.Repeat("x", 1100), "body")

	found, skipped := scanSkillRootsWithSkips([]string{root})
	if len(skipped) != 0 {
		t.Fatalf("a skill with a description was skipped: %+v", skipped)
	}
	if len(found) != 1 {
		t.Fatalf("scanner returned %+v, want the off-spec skill kept", found)
	}
	if len(found[0].Warnings) != 2 {
		t.Fatalf("warnings = %v, want the name and description departures", found[0].Warnings)
	}
}

// An edit is refused for what it worsens and allowed to carry what it found:
// the off-spec name and the over-long description an installed skill arrived
// with do not block a fix, a rename that stays off-spec or a description that
// grows past the limit do, and dropping the description always does.
func TestValidateSpecEditRefusesOnlyWhatTheEditWorsens(t *testing.T) {
	long := strings.Repeat("x", 1100)
	inherited := "---\nname: deep_research\ndescription: " + long + "\n---\n\nbody\n"
	cases := []struct {
		name    string
		current string
		next    string
		want    error // nil means allowed
	}{
		{"inherited name and description, body fixed", inherited,
			"---\nname: deep_research\ndescription: " + long + "\n---\n\nbody, fixed\n", nil},
		{"rename that stays off-spec", inherited,
			"---\nname: Deep_Research\ndescription: short\n---\n\nbody\n", ErrInvalidSkillName},
		{"rename that removes the name", inherited,
			"---\ndescription: short\n---\n\nbody\n", ErrMissingSkillName},
		{"description grows past the limit", "---\nname: deep_research\ndescription: short\n---\n\nbody\n",
			"---\nname: deep_research\ndescription: " + long + "\n---\n\nbody\n", ErrDescriptionTooLong},
		{"description removed", inherited,
			"---\nname: deep_research\n---\n\nbody\n", ErrMissingDescription},
		{"prior file does not parse gets the creation gate", "not frontmatter",
			"---\nname: deep_research\ndescription: short\n---\n\nbody\n", ErrInvalidSkillName},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateSpecEdit([]byte(tc.current), []byte(tc.next))
			if tc.want == nil {
				if err != nil {
					t.Fatalf("an edit that inherits the file's own departures was refused: %v", err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
		})
	}
	// A conforming rename is allowed by the field gate; whether the new name
	// matches the directory is the write guard's rule, not this one's.
	if err := ValidateSpecEdit([]byte(inherited), []byte("---\nname: deep-research\ndescription: short\n---\n\nbody\n")); err != nil {
		t.Fatalf("a conforming rename was refused: %v", err)
	}
}
