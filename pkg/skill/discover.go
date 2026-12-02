package skill

import (
	"bytes"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// discoveredSkill is one directory the scanner accepted as a skill: the parsed
// SKILL.md plus where it was found.
type discoveredSkill struct {
	// Skill is the parsed frontmatter and body, with RootPath set to Dir.
	Skill Skill
	// Name is the display name: the frontmatter name, or the directory leaf
	// when the frontmatter does not carry one.
	Name string
	// Dir is the absolute skill directory, and Rel is that directory relative
	// to Root ("caveman/caveman-commit" for a skill inside a bundle).
	Dir  string
	Rel  string
	Root string
	// Warnings are the spec rules this kept skill departs from. They are
	// reported, never enforced: the skill still loads.
	Warnings []string
}

// scanSkillRoots walks roots in order and returns every skill directory under
// them, in the order the roots were given.
//
// This is the only place that decides what counts as a skill on disk. The
// prompt catalog, the loaded-skill catalog the file tools read through, the
// management listing and the /skills picker all come through here, so a rule
// about what a skill is cannot hold in one listing and quietly not in another.
// Callers still apply their own dedup, ordering and annotation: which of two
// skills sharing a name wins, and what "enabled" means, are their questions,
// not this one's.
//
// The rules:
//   - Only directories, and never a dot-directory. The built-in skills live
//     in one ($FOREBRAIN_HOME/skills/.system), and they are reached as a root
//     of their own — the lowest-priority one — never from the shared root
//     above it, so a skill the user installed always outranks a built-in one
//     of the same name.
//   - A directory with a parseable SKILL.md is a skill. A directory without one
//     is a bundle, and is descended into exactly one level, so a bundle's
//     skills are found while the layout stays predictable.
//   - A skill with no description is ignored entirely: it is not loaded, not
//     enabled and not listed anywhere. The description is the whole of how a
//     skill reaches the model — the catalog lists name, description and path,
//     and the model decides from the description alone whether a skill applies
//     — so a skill without one could never be chosen, and listing it would only
//     offer the user a toggle that changes nothing.
func scanSkillRoots(roots []string) []discoveredSkill {
	found, _ := scanSkillRootsWithSkips(roots)
	return found
}

// skippedSkill is one directory the scanner rejected, with the reason. The
// listing keeps the reason so a diagnostics pass can say why a skill the user
// installed is not there.
type skippedSkill struct {
	Path   string
	Reason string
}

func scanSkillRootsWithSkips(roots []string) ([]discoveredSkill, []skippedSkill) {
	out := make([]discoveredSkill, 0, len(roots))
	skipped := make([]skippedSkill, 0)
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		absRoot := scanRootKey(root)
		scanSkillDir(absRoot, absRoot, "", 0, &out, &skipped)
	}
	return out, skipped
}

// maxSkillNestingDepth is how far below a root a skill may live: a bundle
// directory and the skill inside it, and no further.
const maxSkillNestingDepth = 1

func scanSkillDir(root, dir, rel string, depth int, out *[]discoveredSkill, skipped *[]skippedSkill) {
	items, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, item := range items {
		if !item.IsDir() {
			continue
		}
		leaf := strings.TrimSpace(item.Name())
		if leaf == "" || strings.HasPrefix(leaf, ".") {
			continue
		}
		skillDir := filepath.Join(dir, leaf)
		skillRel := leaf
		if strings.TrimSpace(rel) != "" {
			skillRel = filepath.Join(rel, leaf)
		}
		raw, err := os.ReadFile(filepath.Join(skillDir, skillFileName))
		if err != nil || len(raw) == 0 {
			// A directory with no SKILL.md is a bundle and is descended into;
			// one whose SKILL.md is there but unreadable or empty is a skill
			// the user cannot use, so the scan says why it is missing.
			if err == nil || !os.IsNotExist(err) {
				*skipped = append(*skipped, skippedSkill{Path: skillDir, Reason: "SKILL.md is empty or unreadable"})
			}
			if depth < maxSkillNestingDepth {
				scanSkillDir(root, skillDir, skillRel, depth+1, out, skipped)
			}
			continue
		}
		parsed, err := Parse(bytes.NewReader(raw))
		if err != nil || parsed == nil {
			reason := "SKILL.md does not parse"
			if err != nil {
				reason += ": " + err.Error()
			}
			*skipped = append(*skipped, skippedSkill{Path: skillDir, Reason: reason})
			continue
		}
		if strings.TrimSpace(parsed.Description) == "" {
			*skipped = append(*skipped, skippedSkill{Path: skillDir, Reason: ErrMissingDescription.Error()})
			continue
		}
		absDir, err := skillAbs(skillDir)
		if err != nil {
			absDir = filepath.Clean(skillDir)
		}
		parsed.RootPath = absDir
		name := strings.TrimSpace(parsed.Name)
		if name == "" {
			name = leaf
		}
		*out = append(*out, discoveredSkill{
			Skill:    *parsed,
			Name:     name,
			Dir:      absDir,
			Rel:      skillRel,
			Root:     root,
			Warnings: specWarnings(parsed),
		})
	}
}

// ValidateSkillContent reports whether a SKILL.md may enter forebrain at all. It
// is the entry gate the scanner's rules are stated as: what discovery silently
// skips on disk, this refuses at the moment a skill is created or installed, so
// a skill never lands in a skills directory only to be invisible everywhere.
func ValidateSkillContent(raw []byte) error {
	parsed, err := Parse(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	if parsed == nil || strings.TrimSpace(parsed.Description) == "" {
		return ErrMissingDescription
	}
	return nil
}

// ValidateSkillDir applies ValidateSkillContent to a directory's SKILL.md.
func ValidateSkillDir(dir string) error {
	raw, err := os.ReadFile(filepath.Join(strings.TrimSpace(dir), skillFileName))
	if err != nil {
		return err
	}
	return ValidateSkillContent(raw)
}

const (
	// specNameMax is the spec's cap on the name field.
	specNameMax = 64
	// specDescriptionMax is the spec's cap on the description field.
	specDescriptionMax = 1024
	// specCompatibilityMax is the spec's cap on compatibility.
	specCompatibilityMax = 500
	// specBodyLineCap is the spec's "keep SKILL.md under 500 lines"
	// recommendation, already applied to promoted skills.
	specBodyLineCap = maxPromotedSkillLines
)

// specSkillNamePattern is the Agent Skills name grammar: lowercase letters,
// digits and single hyphens, with no leading, trailing or doubled hyphen. It
// is the one name rule every gate shares; promotion used to accept "a--b" and
// "a-", which the spec (and the Python validator the skill-workshop skill
// ships) does not.
var specSkillNamePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// specSkillName reports whether name is a spec-conforming skill name.
func specSkillName(name string) bool {
	return len(name) <= specNameMax && specSkillNamePattern.MatchString(name)
}

// specIssue is one departure from the spec; String() is the line the log
// carries.
type specIssue struct {
	field string
	rule  string
}

func (i specIssue) String() string {
	return i.field + " " + i.rule
}

// ValidateSpecWrite refuses content that could not be published as a
// spec-conforming skill. It is the gate for content forebrain itself writes:
// the /skills forms, a publish, and a model's write of a SKILL.md.
//
// It is deliberately stricter than ValidateSkillContent, which stays the
// lenient gate for what already exists on disk and for third-party packages —
// the official client guide asks clients to load a non-conforming skill and
// warn, never to drop it.
func ValidateSpecWrite(raw []byte) error {
	parsed, err := Parse(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	return validateSpecFields(parsed)
}

// validateSpecFields is the Agent Skills rule set every write gate shares.
func validateSpecFields(parsed *Skill) error {
	name := strings.TrimSpace(parsed.Name)
	if name == "" {
		return ErrMissingSkillName
	}
	if !specSkillName(name) {
		return fmt.Errorf("%q %w", name, ErrInvalidSkillName)
	}
	if strings.TrimSpace(parsed.Description) == "" {
		return ErrMissingDescription
	}
	if utf8.RuneCountInString(parsed.Description) > specDescriptionMax {
		return ErrDescriptionTooLong
	}
	if utf8.RuneCountInString(parsed.Compatibility) > specCompatibilityMax {
		return ErrCompatibilityTooLong
	}
	return nil
}

// ValidateSpecEdit is the gate for a SKILL.md that already exists on disk.
// Forebrain refuses what an edit makes worse, not what the file inherited:
// third-party skills arrive under names a strict client rejects and with
// over-long descriptions, and refusing every edit to them would leave a skill
// forebrain loads but the model can never fix. Every rule ValidateSpecWrite
// applies applies here too — except on a field the edit left exactly as it
// found it. A description is required on every write: an edit that drops it
// takes the skill out of every listing. A prior file that does not parse gets
// the full creation gate.
func ValidateSpecEdit(current, next []byte) error {
	parsed, err := Parse(bytes.NewReader(next))
	if err != nil {
		return err
	}
	if strings.TrimSpace(parsed.Description) == "" {
		return ErrMissingDescription
	}
	prior, err := Parse(bytes.NewReader(current))
	if err != nil || prior == nil {
		return validateSpecFields(parsed)
	}
	name := strings.TrimSpace(parsed.Name)
	if name != strings.TrimSpace(prior.Name) {
		if name == "" {
			return ErrMissingSkillName
		}
		if !specSkillName(name) {
			return fmt.Errorf("%q %w", name, ErrInvalidSkillName)
		}
	}
	if parsed.Description != prior.Description && utf8.RuneCountInString(parsed.Description) > specDescriptionMax {
		return ErrDescriptionTooLong
	}
	if parsed.Compatibility != prior.Compatibility && utf8.RuneCountInString(parsed.Compatibility) > specCompatibilityMax {
		return ErrCompatibilityTooLong
	}
	return nil
}

// SpecWarnings lists the spec rules content breaks without being refused:
// the 500-line recommendation, metadata values that are not strings, and an
// over-long description, compatibility or off-spec name on a skill that
// already exists on disk.
func SpecWarnings(raw []byte) []string {
	parsed, err := Parse(bytes.NewReader(raw))
	if err != nil || parsed == nil {
		return nil
	}
	return specWarnings(parsed)
}

// specWarnings lists the spec rules a parsed skill breaks without being
// refused; the scan calls it with the skill it just parsed, so a kept skill
// is parsed once per scan, not twice.
func specWarnings(parsed *Skill) []string {
	issues := make([]specIssue, 0, 5)
	for _, value := range parsed.Metadata {
		if _, ok := value.(string); !ok {
			issues = append(issues, specIssue{
				field: "metadata values",
				rule:  `should be strings (quote numbers such as "1.0")`,
			})
			break
		}
	}
	if strings.Count(parsed.Body, "\n")+1 > specBodyLineCap {
		issues = append(issues, specIssue{field: "SKILL.md", rule: "is over the recommended 500 lines"})
	}
	if utf8.RuneCountInString(parsed.Description) > specDescriptionMax {
		issues = append(issues, specIssue{field: "description", rule: "is over the Agent Skills limit of 1024 characters"})
	}
	if utf8.RuneCountInString(parsed.Compatibility) > specCompatibilityMax {
		issues = append(issues, specIssue{field: "compatibility", rule: "is over the Agent Skills limit of 500 characters"})
	}
	if name := strings.TrimSpace(parsed.Name); name != "" && !specSkillName(name) {
		issues = append(issues, specIssue{field: "name", rule: "is not a valid Agent Skills name"})
	}
	out := make([]string, 0, len(issues))
	for _, issue := range issues {
		out = append(out, issue.String())
	}
	return out
}

// logSpecWarnings reports the spec rules a skill forebrain is about to install
// or pull departs from, without refusing it: the official client guide asks
// clients to load a non-conforming skill and warn.
func logSpecWarnings(action, name, dir string) {
	raw, err := os.ReadFile(filepath.Join(strings.TrimSpace(dir), skillFileName))
	if err != nil {
		return
	}
	for _, warning := range SpecWarnings(raw) {
		slog.Warn("skill does not follow the Agent Skills spec", "action", action, "skill", name, "path", dir, "issue", warning)
	}
}
