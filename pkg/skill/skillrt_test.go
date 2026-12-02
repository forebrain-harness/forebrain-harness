package skill

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Discover finds every enabled skill under the roots. Skills are described in
// the prompt catalog and read from disk on demand; they are not registered as
// tools, so nothing here asserts anything about a tool table.
func TestDiscoverFindsSkillsAcrossRoots(t *testing.T) {
	home := t.TempDir()
	workspaceRoot := filepath.Join(home, "workspaces", "review")
	workspaceSkills := filepath.Join(workspaceRoot, "skills")
	sharedSkills := filepath.Join(home, "skills")
	writeSkillFile(t, filepath.Join(workspaceSkills, "workspace-review", "SKILL.md"), "workspace-review", "Private review workflow", "Workspace body")
	writeSkillFile(t, filepath.Join(sharedSkills, "shared-review", "SKILL.md"), "shared-review", "Shared review workflow", "Shared body")

	found, err := (Loader{Roots: []string{workspaceSkills, sharedSkills}, StateRoot: workspaceRoot}).Discover()
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(found) != 2 {
		t.Fatalf("discovered %d skills, want 2: %+v", len(found), found)
	}
	byName := map[string]DiscoveredSkill{}
	for _, item := range found {
		byName[item.Name] = item
	}
	ws, ok := byName["workspace-review"]
	if !ok {
		t.Fatalf("workspace skill missing: %+v", found)
	}
	if ws.Description != "Private review workflow" {
		t.Fatalf("description = %q, want the SKILL.md description", ws.Description)
	}
	if !strings.HasSuffix(filepath.ToSlash(ws.SkillFile), "/workspace-review/SKILL.md") {
		t.Fatalf("skill file = %q, want the SKILL.md path the model will read", ws.SkillFile)
	}
}

// Nested namespace directories are discovered, and the earliest root wins for
// a duplicated skill name.
func TestDiscoverNamespacesAndRootPrecedence(t *testing.T) {
	root := t.TempDir()
	writeSkillFile(t, filepath.Join(root, "superpowers", "using-superpowers", "SKILL.md"), "using-superpowers", "Bootstrap skill workflow", "Bootstrap body")
	writeSkillFile(t, filepath.Join(root, "superpowers", "test-driven-development", "SKILL.md"), "test-driven-development", "TDD workflow", "TDD body")
	found, err := (Loader{Roots: []string{root}}).Discover()
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(found) != 2 {
		t.Fatalf("discovered %d namespace skills, want 2: %+v", len(found), found)
	}

	first, second := t.TempDir(), t.TempDir()
	writeSkillFile(t, filepath.Join(first, "shared", "SKILL.md"), "shared", "First desc", "First body")
	writeSkillFile(t, filepath.Join(second, "shared", "SKILL.md"), "shared", "Second desc", "Second body")
	found, err = (Loader{Roots: []string{first, second}}).Discover()
	if err != nil {
		t.Fatalf("Discover(precedence): %v", err)
	}
	if len(found) != 1 || found[0].Description != "First desc" {
		t.Fatalf("precedence = %+v, want only the first root's skill", found)
	}
}

func TestDiscoverNoRoots(t *testing.T) {
	found, err := (Loader{}).Discover()
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(found) != 0 {
		t.Fatalf("discovered %+v, want nothing", found)
	}
}

func writeSkillFile(t *testing.T, path, name, desc, body string) {
	t.Helper()
	frontmatter := ""
	if name != "" {
		frontmatter += "name: " + name + "\n"
	}
	if desc != "" {
		frontmatter += "description: " + desc + "\n"
	}
	writeSkillFileWithFrontmatter(t, path, strings.TrimSuffix(frontmatter, "\n"), body)
}

func writeSkillFileWithFrontmatter(t *testing.T, path, frontmatter, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir skill: %v", err)
	}
	if err := os.WriteFile(path, []byte(skillMarkdownWithFrontmatter(frontmatter, body)), 0o644); err != nil {
		t.Fatalf("write skill: %v", err)
	}
}

func skillMarkdownWithFrontmatter(frontmatter, body string) string {
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString(strings.TrimSpace(frontmatter))
	if strings.TrimSpace(frontmatter) != "" {
		b.WriteByte('\n')
	}
	b.WriteString("---\n")
	b.WriteString(body)
	b.WriteByte('\n')
	return b.String()
}

// collect runs for every session start, catalog render and slash-command
// refresh, so one malformed skill must produce one Warn line per issue per
// process, not one per listing.
func TestCollectLogsASkillIssueOnce(t *testing.T) {
	root := t.TempDir()
	writeDiscoverySkill(t, filepath.Join(root, "bare"), "name: bare", "body")

	handler := &recordingSkillHandler{}
	previous := slog.Default()
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() { slog.SetDefault(previous) })

	parser := newMergedSkillParser([]string{root}, "")
	for i := 0; i < 2; i++ {
		if _, err := parser.collect(); err != nil {
			t.Fatalf("collect: %v", err)
		}
	}
	if got := handler.count("skill skipped"); got != 1 {
		t.Fatalf("logged %d 'skill skipped' records, want 1", got)
	}
}

type recordingSkillHandler struct {
	mu       sync.Mutex
	messages []string
}

func (h *recordingSkillHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *recordingSkillHandler) Handle(_ context.Context, record slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.messages = append(h.messages, record.Message)
	return nil
}

func (h *recordingSkillHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recordingSkillHandler) WithGroup(string) slog.Handler      { return h }

func (h *recordingSkillHandler) count(message string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, m := range h.messages {
		if m == message {
			n++
		}
	}
	return n
}

// A loaded skill tells the model what its frontmatter declared: the two
// execution-relevant fields ride in the <context> JSON, the declared tool set
// rides there as a report, and a skill declaring none of the three renders the
// exact key set it always had.
func TestLoadActivationCarriesFrontmatterDeclarations(t *testing.T) {
	cases := []struct {
		name        string
		frontmatter string
		want        []string
	}{
		{
			name:        "compatibility",
			frontmatter: "compatibility: Requires Python 3.14+ and uv",
			want:        []string{`"compatibility":"Requires Python 3.14+ and uv"`},
		},
		{
			name:        "license",
			frontmatter: "license: Apache-2.0",
			want:        []string{`"license":"Apache-2.0"`},
		},
		{
			name:        "allowed-tools",
			frontmatter: "allowed-tools: read_file bash",
			want:        []string{`"allowed_tools":["read_file","bash"]`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "SKILL.md")
			writeSkillFileWithFrontmatter(t, path, "name: declared-fields\ndescription: Declares frontmatter\n"+tc.frontmatter, "Body")
			activation, err := LoadActivation(path)
			if err != nil {
				t.Fatalf("LoadActivation: %v", err)
			}
			for _, want := range tc.want {
				if !strings.Contains(activation.Content, want) {
					t.Fatalf("loaded skill is missing %s:\n%s", want, activation.Content)
				}
			}
		})
	}

	t.Run("none of the three keeps the seven keys", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "SKILL.md")
		writeSkillFileWithFrontmatter(t, path, "name: bare\ndescription: Declares nothing", "Body")
		activation, err := LoadActivation(path)
		if err != nil {
			t.Fatalf("LoadActivation: %v", err)
		}
		raw := contextJSON(t, activation.Content)
		var got map[string]json.RawMessage
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("context is not a JSON object: %v\n%s", err, raw)
		}
		want := []string{"name", "root_dir", "skill_file", "access", "relative_paths", "directories", "files"}
		if len(got) != len(want) {
			t.Fatalf("context has %d keys, want %d: %s", len(got), len(want), raw)
		}
		for _, key := range want {
			if _, ok := got[key]; !ok {
				t.Fatalf("context is missing key %q: %s", key, raw)
			}
		}
	})
}

func contextJSON(t *testing.T, content string) []byte {
	t.Helper()
	start := strings.Index(content, "<context>")
	end := strings.Index(content, "</context>")
	if start < 0 || end < 0 || end < start {
		t.Fatalf("loaded skill has no <context> element:\n%s", content)
	}
	return []byte(content[start+len("<context>") : end])
}
