package skill

import (
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

type Loader struct {
	Roots []string
	// StateRoot is the per-agent state root (a workspace root) onto which the
	// skill-toggle store joins "state". Must match the root the writer
	// (skilllifecycle) uses, or disabled skills won't be filtered out here.
	StateRoot string
}

type RegistrationFailure struct {
	Name  string
	Path  string
	Stage string
	Err   error
}

type RegistrationError struct {
	Discovered int
	Failures   []RegistrationFailure
}

// DiscoveredSkill is one skill found on disk: its name and where its files
// live. It is described in the prompt catalog and read from disk on demand.
type DiscoveredSkill struct {
	Name        string
	Description string
	RootDir     string
	SkillFile   string
}

// Discover returns the enabled skills under the loader's roots.
//
// Skills are described in the prompt catalog (see RenderCatalog) and read from
// disk on demand, so discovery is all the runtime needs from a skill root.
func (l Loader) Discover() ([]DiscoveredSkill, error) {
	parser := newMergedSkillParser(l.Roots, l.StateRoot)
	entries, err := parser.collect()
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, nil
	}
	out := make([]DiscoveredSkill, 0, len(entries))
	for _, entry := range entries {
		name := strings.TrimSpace(entry.name)
		if name == "" {
			continue
		}
		root := canonicalSkillPath(entry.rootPath)
		out = append(out, DiscoveredSkill{
			Name:        name,
			Description: strings.TrimSpace(entry.description),
			RootDir:     root,
			SkillFile:   filepath.Join(root, "SKILL.md"),
		})
	}
	return out, nil
}

var skillAbs = filepath.Abs

type mergedSkillParser struct {
	roots []string
	// stateRoot is the per-agent workspace root onto which the skill-toggle
	// store joins "state"; used to filter disabled skills consistently with the
	// writer. Empty means no toggle filtering.
	stateRoot string
}

type mergedSkillEntry struct {
	dir         string
	rootPath    string
	name        string
	description string
	body        string
	metadata    map[string]any
	// compatibility and license are the frontmatter's environment
	// requirements and license, carried so the load can tell the model what
	// the file declared.
	compatibility string
	license       string
	// allowedTools is the declared tool set, carried only to be reported in the
	// load's context — nothing enforces it (see skillActivationContext).
	allowedTools []string
	// modelInvocation carries the skill's `model-invocation` frontmatter flag
	// with nil already resolved to yes, since the entry only ever exists to be
	// rendered.
	modelInvocation bool
}

func newMergedSkillParser(roots []string, stateRoot string) *mergedSkillParser {
	return &mergedSkillParser{roots: append([]string(nil), roots...), stateRoot: strings.TrimSpace(stateRoot)}
}

// loggedSkillIssues remembers which (path, issue) pairs this process already
// logged, so a malformed skill is one Warn line per issue per process however
// many listings run.
var loggedSkillIssues sync.Map

// logSkillIssueOnce writes one Warn line per (path, issue) per process.
func logSkillIssueOnce(event, path, issue string, attrs ...any) {
	if _, loaded := loggedSkillIssues.LoadOrStore(path+"\x00"+issue, struct{}{}); loaded {
		return
	}
	slog.Warn(event, append([]any{"path", path, "issue", issue}, attrs...)...)
}

func (p *mergedSkillParser) collect() ([]mergedSkillEntry, error) {
	if p == nil {
		return nil, nil
	}
	// One state read for the whole walk: the toggle store is a file, and asking
	// it per skill turned a listing into one read per skill on disk.
	disabled := loadDisabledSkills(p.stateRoot)
	seenDirs := make(map[string]struct{})
	seenNames := make(map[string]struct{})
	entries := make([]mergedSkillEntry, 0)
	foundSkills, skipped := scanSkillRootsWithSkips(p.roots)
	for _, skippedDir := range skipped {
		logSkillIssueOnce("skill skipped", skippedDir.Path, skippedDir.Reason)
	}
	for _, found := range foundSkills {
		if disabled[NormalizeSkillPath(found.Dir)] {
			continue
		}
		// A skill is identified by where it sits under its root and by its
		// name: the first root that offers either wins, so a higher-priority
		// root shadows a lower one instead of listing the skill twice.
		dirKey := strings.ToLower(strings.TrimSpace(found.Rel))
		if dirKey == "" {
			continue
		}
		if _, ok := seenDirs[dirKey]; ok {
			continue
		}
		nameKey := strings.ToLower(found.Name)
		if _, ok := seenNames[nameKey]; ok {
			continue
		}
		// The guide's one explicit read-path rule: a frontmatter name that
		// differs from the directory leaf is warned about, not dropped.
		if frontName := strings.TrimSpace(found.Skill.Name); frontName != "" && filepath.Base(found.Dir) != frontName {
			found.Warnings = append(found.Warnings, "name does not match its directory")
		}
		seenDirs[dirKey] = struct{}{}
		seenNames[nameKey] = struct{}{}
		entries = append(entries, mergedSkillEntry{
			dir:           found.Rel,
			rootPath:      found.Dir,
			name:          found.Name,
			description:   strings.TrimSpace(found.Skill.Description),
			body:          strings.TrimSpace(found.Skill.Body),
			metadata:      found.Skill.Metadata,
			compatibility: strings.TrimSpace(found.Skill.Compatibility),
			license:       strings.TrimSpace(found.Skill.License),
			allowedTools:  found.Skill.AllowedTools,
			modelInvocation: found.Skill.ModelInvocation == nil ||
				*found.Skill.ModelInvocation,
		})
		for _, warning := range found.Warnings {
			logSkillIssueOnce("skill does not follow the Agent Skills spec", found.Dir, warning, "skill", found.Name)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		return strings.ToLower(entries[i].name) < strings.ToLower(entries[j].name)
	})
	return entries, nil
}

func canonicalSkillPath(path string) string {
	return CanonicalSkillPath(path)
}
