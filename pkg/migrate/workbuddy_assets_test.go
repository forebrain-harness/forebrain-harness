package migrate

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

// fixtureWorkBuddyHome is a WorkBuddy home built around the static fixtures:
// two encoded project directories with three transcripts and one subagent
// transcript, a workbuddy.db index (one titled session, one renamed by the
// user, one deleted, one never prompted), a user skill, an enabled plugin from
// an external marketplace and an enabled built-in one, user and project MCP
// files, the three memory places and a plan file.
type fixtureWorkBuddyHome struct {
	root        string // the WorkBuddy home
	projectPath string // the working directory of the first two sessions
	otherPath   string // the working directory of the deleted session
}

// buildFixtureWorkBuddyHome assembles the home the asset tests import from.
func buildFixtureWorkBuddyHome(t *testing.T) *fixtureWorkBuddyHome {
	t.Helper()
	root, project, other := copyWorkBuddyFixture(t)
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// The index. sid-0001 (titled), sid-0002 (renamed by the user), sid-0003
	// (deleted, transcript still on disk), sid-0004 (opened, never prompted).
	writeWorkBuddyIndex(t, filepath.Join(root, "workbuddy.db"), project, other)

	write(filepath.Join(root, "skills", "improve", "SKILL.md"),
		"---\nname: improve\ndescription: survey a codebase and hand off plans\n---\n\nSurvey, then write plans.\n")
	write(filepath.Join(root, "memory", "af97cc1f_memory.md"),
		"# User Memory Profile\n> Last updated: 2026-12-01T14:54:06.027Z\n> Version: 1\n\n## Memory Block\n\nPrefer root-cause fixes.\n\n---\n\n<!-- RAW_JSON_START\n{\n  \"uid\": \"af97cc1f\",\n  \"memoryBlock\": \"Prefer root-cause fixes.\",\n  \"updatedAt\": \"2026-12-01T14:54:06.027Z\"\n}\nRAW_JSON_END -->\n")
	write(filepath.Join(root, "memory", "af97cc1f_memory.md.bak"), "stale copy that must not be read\n")
	write(filepath.Join(root, "memories", "global", "g.md"), "---\nname: global-note\n---\n\nApplies to every project.\n")
	write(filepath.Join(project, ".workbuddy", "memory", "2026-12-01.md"), "# 2026-12-01\n\n- 修了导入来源的标题\n")

	write(filepath.Join(root, "mcp.json"), `{"mcpServers":{
  "wb_stdio":{"type":"stdio","command":"/bin/echo","args":["hi"],"env":{"A":"1"},"timeout":30,"cwd":"/tmp"},
  "wb_sse":{"type":"sse","url":"https://example.test/sse","headers":{"X-A":"1"}},
  "wb_off":{"type":"stdio","command":"/bin/off","disabled":true}
}}`)
	write(filepath.Join(project, ".mcp.json"), `{"mcpServers":{"proj_tool":{"type":"stdio","command":"/bin/proj-tool"}}}`)

	write(filepath.Join(root, "plugins", "known_marketplaces.json"),
		`{"wb-builtin":{"type":"internal","isBuiltIn":true},"ext-mk":{"type":"git","source":"https://example.test/mk"}}`)
	write(filepath.Join(root, "settings.json"),
		`{"enabledPlugins":{"p1@ext-mk":true,"docx@wb-builtin":true}}`)
	write(filepath.Join(root, "plugins", "cache", "ext-mk", "p1", "1.0.0", ".mcp.json"),
		`{"mcpServers":{"p1_server":{"type":"stdio","command":"${CODEBUDDY_PLUGIN_ROOT}/bin/run","args":["--root","${CODEBUDDY_PLUGIN_ROOT}"],"env":{"PLUGIN_ROOT":"${CODEBUDDY_PLUGIN_ROOT}"}}}}`)
	write(filepath.Join(root, "plugins", "cache", "ext-mk", "p1", "1.0.0", "skills", "s1", "SKILL.md"),
		"---\nname: s1\ndescription: the external plugin's skill\n---\n\nDo the plugin thing.\n")
	write(filepath.Join(root, "plugins", "cache", "wb-builtin", "docx", "9.0.0", "skills", "s9", "SKILL.md"),
		"---\nname: s9\ndescription: a built-in plugin's skill\n---\n\nNever imported.\n")
	return &fixtureWorkBuddyHome{root: root, projectPath: project, otherPath: other}
}

// writeWorkBuddyIndex creates the sessions table the product's Drizzle schema
// describes, with the four rows the fixture needs.
func writeWorkBuddyIndex(t *testing.T, path, project, other string) {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE sessions (
  id TEXT PRIMARY KEY,
  cwd TEXT,
  title TEXT,
  custom_title TEXT,
  status TEXT,
  created_at INTEGER,
  updated_at INTEGER,
  last_activity_at INTEGER,
  deleted_at INTEGER
)`); err != nil {
		t.Fatal(err)
	}
	rows := []struct {
		id, cwd, title, customTitle, status string
		created, updated, deleted           int64
		deletedAt                           sql.NullInt64
	}{
		{"sid-0001", project, "修复面板布局", "", "completed", 1700000000000, 1700000020000, 0, sql.NullInt64{}},
		{"sid-0002", project, "第二个会话", "用户改的标题", "completed", 1700000000000, 1700000010000, 0, sql.NullInt64{}},
		{"sid-0003", other, "已删除", "", "completed", 1700000000000, 1700000010000, 0, sql.NullInt64{Int64: 1700000030000, Valid: true}},
		{"sid-0004", project, "", "", "active", 1700000000000, 1700000000000, 0, sql.NullInt64{}},
	}
	for _, row := range rows {
		if _, err := db.Exec(`INSERT INTO sessions (id, cwd, title, custom_title, status, created_at, updated_at, last_activity_at, deleted_at) VALUES (?,?,?,?,?,?,?,?,?)`,
			row.id, row.cwd, row.title, row.customTitle, row.status, row.created, row.updated, row.updated, row.deletedAt); err != nil {
			t.Fatal(err)
		}
	}
}

// options returns the importer's options pointed at this fixture home.
func (f *fixtureWorkBuddyHome) options(t *testing.T, dryRun bool) *Options {
	t.Helper()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	workspace := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(filepath.Join(workspace, "state"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "forebrain.yaml")
	const cfgDoc = "agents:\n  defaults:\n    mcp_servers:\n      - name: existing\n        transport: stdio\n        command: /bin/true\n"
	if err := os.WriteFile(cfgPath, []byte(cfgDoc), 0o600); err != nil {
		t.Fatal(err)
	}
	// The configuration the importer reads and writes is the stored one; the
	// seeded file copy stays as the untouched-file evidence (plan 188 W11).
	if root, perr := appcfg.ParseRootYAML([]byte(cfgDoc)); perr == nil {
		seedMigrateSections(t, db, root)
	}
	return &Options{
		DryRun:             dryRun,
		Home:               filepath.Join(t.TempDir(), "forebrain-home"),
		AgentID:            "main",
		AgentWorkspace:     workspace,
		ConfigPath:         cfgPath,
		DB:                 db,
		Source:             KindWorkBuddy,
		SourceRoot:         f.root,
		InputHistoryPath:   filepath.Join(workspace, "state", "cli-input-history.txt"),
		CurrentProjectRoot: f.projectPath,
		Now:                fixedClock,
	}
}

// stubWorkBuddyRoot redirects the package's WorkBuddy resolution at the
// fixture.
func stubWorkBuddyRoot(t *testing.T, f *fixtureWorkBuddyHome) {
	t.Helper()
	previous := workbuddyRootOverride
	workbuddyRootOverride = f.root
	t.Cleanup(func() { workbuddyRootOverride = previous })
}

// TestWorkBuddyUnitsParentsFirstAndDeletedExcluded checks the units: parents
// before children, the product's ids under forebrain's cli- prefix, the
// user's renaming winning over the generated title, a subagent titled after
// the dispatch that spawned it, and the deleted and never-prompted sessions
// left out.
func TestWorkBuddyUnitsParentsFirstAndDeletedExcluded(t *testing.T) {
	fixture := buildFixtureWorkBuddyHome(t)
	data, err := discoverWorkbuddy(fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	units := workbuddyUnits(data, &Options{})
	var got []string
	for _, unit := range units {
		got = append(got, unit.TargetID)
	}
	want := []string{"cli-sid-0001", "cli-sid-0001-agent-aaaa", "cli-sid-0002"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("units = %v, want %v", got, want)
	}
	parent, child := units[0], units[1]
	if child.ParentID != parent.TargetID || !child.IsChild {
		t.Fatalf("child = %+v", child)
	}
	if child.Title != "调研对话面板布局" {
		t.Fatalf("subagent title = %q, want its Agent call's description", child.Title)
	}
	if child.Cwd != parent.Cwd || parent.Cwd != fixture.projectPath {
		t.Fatalf("cwds = %q / %q", parent.Cwd, child.Cwd)
	}
	if parent.Title != "修复面板布局" {
		t.Fatalf("parent title = %q", parent.Title)
	}
	if units[2].Title != "用户改的标题" {
		t.Fatalf("renamed session title = %q, want custom_title", units[2].Title)
	}
	if parent.FirstSeen != 1700000000 || parent.LastSeen != 1700000020 {
		t.Fatalf("parent clock = %d/%d, want the index's milliseconds in seconds", parent.FirstSeen, parent.LastSeen)
	}

	// A project-scoped import keeps the launch project's units only.
	scoped := workbuddyUnits(data, &Options{OnlyProject: true, CurrentProjectRoot: fixture.projectPath})
	if len(scoped) != 3 {
		t.Fatalf("scoped units = %d", len(scoped))
	}
	foreign := workbuddyUnits(data, &Options{OnlyProject: true, CurrentProjectRoot: fixture.otherPath})
	if len(foreign) != 0 {
		t.Fatalf("foreign project units = %+v", foreign)
	}
}

// TestWorkBuddySourceCountsMatchesFixture checks the picker's counts describe
// this home: two importable conversations, one subagent transcript, the
// memory files, no input history, and the MCP entries a run would read.
func TestWorkBuddySourceCountsMatchesFixture(t *testing.T) {
	fixture := buildFixtureWorkBuddyHome(t)
	counts, err := workbuddySourceCounts(fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	if counts.Sessions != 2 {
		t.Fatalf("sessions = %d, want the two sessions that are not deleted and have a transcript", counts.Sessions)
	}
	if counts.Subagents != 1 {
		t.Fatalf("subagents = %d", counts.Subagents)
	}
	// The profile, the global note, the Claude-shaped project memory and the
	// project's work log.
	if counts.Memories != 4 {
		t.Fatalf("memories = %d, want 4", counts.Memories)
	}
	if counts.HistoryLines != 0 {
		t.Fatalf("input history lines = %d, want 0 (the source has none)", counts.HistoryLines)
	}
	// Three user entries, one plugin entry and one project entry.
	if counts.MCPServers != 5 {
		t.Fatalf("mcp servers = %d, want 5", counts.MCPServers)
	}
}

// TestImportWorkBuddyUserMCPExpandsPluginRootAndKeepsDisabled checks the
// user-level MCP import: the plugin's ${CODEBUDDY_PLUGIN_ROOT} resolves to its
// install path, an entry the source disabled is written disabled, a dry run
// writes nothing, and the fields with no forebrain counterpart are dropped.
func TestImportWorkBuddyUserMCPExpandsPluginRootAndKeepsDisabled(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureWorkBuddyHome(t)
	dryOpts := fixture.options(t, true)
	_, report, err := PlanWorkBuddy(ctx, dryOpts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.MCP) == 0 {
		t.Fatal("the dry run reported no MCP entries; it must report what a run would write")
	}
	if stored := migrateSectionRow(t, dryOpts.DB, "agents"); strings.Contains(stored, "wb_stdio") {
		t.Fatal("dry run wrote an MCP entry")
	}

	opts := fixture.options(t, false)
	if _, err := RunWorkBuddy(ctx, opts, nil); err != nil {
		t.Fatal(err)
	}
	stored := migrateSectionRow(t, opts.DB, "agents")
	for _, banned := range []string{"timeout", "\"cwd\""} {
		if strings.Contains(stored, banned) {
			t.Fatalf("stored agents section carries %q, which has no forebrain counterpart: %s", banned, stored)
		}
	}
	var agents struct {
		Defaults struct {
			MCPServers []appcfg.MCPServerConfig `json:"mcp_servers"`
		} `json:"defaults"`
	}
	if err := json.Unmarshal([]byte(stored), &agents); err != nil {
		t.Fatal(err)
	}
	byName := map[string]appcfg.MCPServerConfig{}
	for _, server := range agents.Defaults.MCPServers {
		byName[server.Name] = server
	}
	installPath := filepath.Join(fixture.root, "plugins", "cache", "ext-mk", "p1", "1.0.0")
	pluginServer, ok := byName["p1_server"]
	if !ok {
		t.Fatalf("plugin entry missing: %s", stored)
	}
	if pluginServer.Command != installPath+"/bin/run" {
		t.Fatalf("plugin command = %q, want the install path expanded", pluginServer.Command)
	}
	if len(pluginServer.Args) != 2 || pluginServer.Args[1] != installPath {
		t.Fatalf("plugin args = %v", pluginServer.Args)
	}
	if pluginServer.Env["PLUGIN_ROOT"] != installPath {
		t.Fatalf("plugin env = %v", pluginServer.Env)
	}
	if sse, ok := byName["wb_sse"]; !ok || sse.Transport != "sse" || sse.URL == "" {
		t.Fatalf("sse entry = %+v", sse)
	}
	off, ok := byName["wb_off"]
	if !ok || off.Enabled == nil || *off.Enabled {
		t.Fatalf("disabled entry = %+v, want written with enabled=false", off)
	}
	// The seeded entry stays where it was and is not duplicated.
	if len(byName) != 5 {
		t.Fatalf("entries = %d (%v), want the seeded one plus four imported", len(byName), byName)
	}
}

// TestImportWorkBuddyMemoriesWritesGlobalAndProjectNotes checks the three
// memory places: the profile and the global note land in the global scope, the
// project's memory files land in the project's scope, the attribution line
// names WorkBuddy, and a dry run writes nothing while still counting.
func TestImportWorkBuddyMemoriesWritesGlobalAndProjectNotes(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureWorkBuddyHome(t)
	dryOpts := fixture.options(t, true)
	_, dryReport, err := PlanWorkBuddy(ctx, dryOpts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if dryReport.Memories == nil && len(dryReport.Memories) == 0 {
		t.Fatalf("dry run reported no memories")
	}
	if entries, err := os.ReadDir(filepath.Join(dryOpts.AgentWorkspace, "memories")); err == nil && len(entries) > 0 {
		t.Fatalf("dry run created memory notes: %v", entries)
	}

	opts := fixture.options(t, false)
	report, err := RunWorkBuddy(ctx, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	var globalNotes, projectNotes, written int
	for _, outcome := range report.Memories {
		written += len(outcome.Written)
		switch outcome.Scope {
		case "global":
			globalNotes += len(outcome.Written)
		case "project":
			projectNotes += len(outcome.Written)
		}
	}
	if written == 0 || globalNotes != 2 || projectNotes != 2 {
		t.Fatalf("notes written: global=%d project=%d of %+v", globalNotes, projectNotes, report.Memories)
	}
	var bodies []string
	for _, root := range []string{opts.AgentWorkspace} {
		err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".md") {
				return err
			}
			if !strings.Contains(path, filepath.Join("extensions", "ad_hoc", "notes")) {
				return nil
			}
			body, readErr := os.ReadFile(path)
			if readErr == nil {
				bodies = append(bodies, string(body))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(bodies) != 4 {
		t.Fatalf("note files = %d, want 4: %v", len(bodies), bodies)
	}
	for _, body := range bodies {
		if !strings.Contains(body, "origin: workbuddy") {
			t.Fatalf("note attribution = %q", body)
		}
	}
	var profileImported bool
	for _, body := range bodies {
		if strings.Contains(body, "# WorkBuddy user memory") && strings.Contains(body, "Prefer root-cause fixes.") {
			profileImported = true
		}
		if strings.Contains(body, "stale copy") {
			t.Fatal("the .bak file was imported")
		}
	}
	if !profileImported {
		t.Fatal("the user profile was not imported from its machine block")
	}
}

// TestImportWorkBuddySkillsCopiesUserAndExternalPluginOnly checks the skill
// candidates: the user's own skill and the enabled external plugin's skill are
// copied, and the enabled built-in plugin's skill is not a candidate at all.
func TestImportWorkBuddySkillsCopiesUserAndExternalPluginOnly(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureWorkBuddyHome(t)
	opts := fixture.options(t, false)
	report, err := RunWorkBuddy(ctx, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"improve", "s1"} {
		if _, err := os.Stat(filepath.Join(opts.Home, "skills", name)); err != nil {
			t.Fatalf("skill %s not installed: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(opts.Home, "skills", "s9")); !os.IsNotExist(err) {
		t.Fatal("a built-in plugin's skill was installed")
	}
	for _, outcome := range report.Skills {
		if strings.Contains(outcome.Name, "docx") || outcome.Name == "s9" {
			t.Fatalf("built-in plugin mentioned in the report: %+v", outcome)
		}
	}
}

// TestImportWorkBuddyPlansAttributeByTranscriptMention checks a plan's
// attribution comes from the transcript that names its file, that a plan no
// conversation mentions goes to the unscoped root, and that a second run
// reports both as up to date without writing anything new.
func TestImportWorkBuddyPlansAttributeByTranscriptMention(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureWorkBuddyHome(t)
	unattributed := filepath.Join(fixture.root, "plans", "quiet-planting-turing-Zz99.md")
	if err := os.WriteFile(unattributed, []byte("# 没人提到的计划\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts := fixture.options(t, false)
	report, err := RunWorkBuddy(ctx, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]PlanOutcome{}
	for _, outcome := range report.Plans {
		byName[outcome.Name] = outcome
	}
	attributed, ok := byName["toasty-forging-babbage-Ab12Cd_E"]
	if !ok || attributed.Status != "installed" || attributed.SessionID != "cli-sid-0001" {
		t.Fatalf("attributed plan = %+v (all: %+v)", attributed, report.Plans)
	}
	if _, ok := byName["quiet-planting-turing-Zz99"]; !ok {
		t.Fatalf("unattributed plan missing: %+v", report.Plans)
	}
	if _, err := os.Stat(filepath.Join(state.PlanDir("", opts.AgentWorkspace), "quiet-planting-turing-Zz99.md")); err != nil {
		t.Fatalf("unattributed plan not in the unscoped root: %v", err)
	}
	countPlans := func() int {
		t.Helper()
		n := 0
		err := filepath.WalkDir(state.PlanDir("", opts.AgentWorkspace), func(path string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".md") {
				return err
			}
			n++
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := countPlans()

	again := fixture.options(t, false)
	// The same home and workspace, so the second run sees the first run's
	// notes and plans.
	again.AgentWorkspace = opts.AgentWorkspace
	again.Home = opts.Home
	second, err := RunWorkBuddy(ctx, again, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, outcome := range second.Plans {
		if outcome.Status != "up-to-date" {
			t.Fatalf("second run plan = %+v, want up-to-date", outcome)
		}
	}
	for _, outcome := range second.Plans {
		if outcome.Name == "toasty-forging-babbage-Ab12Cd_E" && outcome.SessionID != "cli-sid-0001" {
			t.Fatalf("second run lost the attribution: %+v", outcome)
		}
	}
	if after := countPlans(); after != before {
		t.Fatalf("plan files changed on the second run: %d → %d", before, after)
	}
}

// TestImportWorkBuddyProjectMCPWritesProjectFile checks a project's own MCP
// file lands in that project's .forebrain/mcp_servers.yaml, is reported once,
// and is not written at all by a dry run.
func TestImportWorkBuddyProjectMCPWritesProjectFile(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureWorkBuddyHome(t)
	projectFile := filepath.Join(fixture.projectPath, ".forebrain", "mcp_servers.yaml")

	dryOpts := fixture.options(t, true)
	_, dryReport, err := PlanWorkBuddy(ctx, dryOpts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(dryReport.Projects) != 1 || dryReport.Projects[0].Path != fixture.projectPath {
		t.Fatalf("dry-run projects = %+v", dryReport.Projects)
	}
	if _, err := os.Stat(projectFile); !os.IsNotExist(err) {
		t.Fatal("dry run wrote the project MCP file")
	}

	opts := fixture.options(t, false)
	report, err := RunWorkBuddy(ctx, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Projects) != 1 || report.Projects[0].Path != fixture.projectPath {
		t.Fatalf("projects = %+v", report.Projects)
	}
	if report.Projects[0].Unloaded != projectUnloaded(opts.Home, fixture.projectPath) {
		t.Fatalf("unloaded = %q", report.Projects[0].Unloaded)
	}
	body, err := os.ReadFile(projectFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "proj_tool") {
		t.Fatalf("project file = %s", body)
	}
}

// TestRunWorkBuddyImportsEverythingAndIsIdempotent runs the whole pipeline
// over the fixture home: the dry run writes nothing, the run imports every
// conversation and its subagent, the rerun skips all of them, and a transcript
// that grew appends only its new rows.
func TestRunWorkBuddyImportsEverythingAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureWorkBuddyHome(t)
	stubWorkBuddyRoot(t, fixture)

	dryOpts := fixture.options(t, true)
	dryReport, err := RunWorkBuddy(ctx, dryOpts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if dryReport.MessageRows == 0 || len(dryReport.Sessions) != 3 {
		t.Fatalf("dry run = %d sessions %d rows", len(dryReport.Sessions), dryReport.MessageRows)
	}
	var migratedRows int
	if err := dryOpts.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_sessions`).Scan(&migratedRows); err != nil {
		t.Fatal(err)
	}
	if migratedRows != 0 {
		t.Fatalf("dry run wrote %d sessions", migratedRows)
	}
	if _, err := os.Stat(filepath.Join(dryOpts.Home, "skills")); !os.IsNotExist(err) {
		t.Fatal("dry run installed skills")
	}
	if stored := migrateSectionRow(t, dryOpts.DB, "agents"); strings.Contains(stored, "wb_stdio") {
		t.Fatal("dry run wrote an MCP entry")
	}
	if _, err := os.Stat(state.PlanDir("", dryOpts.AgentWorkspace)); !os.IsNotExist(err) {
		t.Fatal("dry run wrote a plan")
	}

	opts := fixture.options(t, false)
	opts.Consolidate = func(context.Context, string) error { return nil }
	report, err := RunWorkBuddy(ctx, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.SourceRoot != fixture.root || report.Source != KindWorkBuddy {
		t.Fatalf("report head = %q %q", report.Source, report.SourceRoot)
	}
	migrated, skipped, failed, owned := report.SessionCounts()
	if failed != 0 || owned != 0 {
		for _, outcome := range report.Sessions {
			if outcome.Status == StatusFailed || outcome.Status == StatusOwned {
				t.Errorf("%s: %s (%s)", outcome.SourcePath, outcome.Status, outcome.Reason)
			}
		}
		t.Fatalf("failed=%d owned=%d", failed, owned)
	}
	if migrated != 3 || skipped != 0 {
		t.Fatalf("first run migrated=%d skipped=%d, want 3/0", migrated, skipped)
	}

	var sessions, projectless, units, messages int
	if err := opts.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_sessions WHERE origin='migrated'`).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if sessions != 3 {
		t.Fatalf("migrated sessions = %d, want 3", sessions)
	}
	if err := opts.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_sessions WHERE origin='migrated' AND project_id IS NULL`).Scan(&projectless); err != nil {
		t.Fatal(err)
	}
	if projectless != 0 {
		t.Fatalf("%d imported sessions have no project", projectless)
	}
	if err := opts.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_migration_units WHERE source='workbuddy'`).Scan(&units); err != nil {
		t.Fatal(err)
	}
	if units != 3 {
		t.Fatalf("ledger rows = %d, want 3", units)
	}
	if err := opts.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_messages`).Scan(&messages); err != nil {
		t.Fatal(err)
	}
	if messages != report.MessageRows {
		t.Fatalf("fb_messages = %d, report rows = %d", messages, report.MessageRows)
	}
	var parentID sql.NullString
	if err := opts.DB.QueryRowContext(ctx,
		dbx.Rebind(dbx.DialectOf(opts.DB), `SELECT parent_session_id FROM fb_sessions WHERE id=?`),
		"cli-sid-0001-agent-aaaa").Scan(&parentID); err != nil {
		t.Fatal(err)
	}
	if !parentID.Valid || parentID.String != "cli-sid-0001" {
		t.Fatalf("subagent parent = %v", parentID)
	}

	// Idempotency: the second run takes the fast path and writes nothing.
	planFilesBefore := countPlanFiles(t, opts.AgentWorkspace)
	second, err := RunWorkBuddy(ctx, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, outcome := range second.Sessions {
		if outcome.Status != StatusSkipped || outcome.Reason != reasonUnchangedSinceLastRun {
			t.Fatalf("second run reparsed %s: %+v", outcome.TargetID, outcome)
		}
	}
	if second.MessageRows != 0 {
		t.Fatalf("second run reported %d new rows", second.MessageRows)
	}
	for _, outcome := range second.Plans {
		if outcome.Status != "up-to-date" {
			t.Fatalf("second run plan = %+v", outcome)
		}
		if outcome.Name == "toasty-forging-babbage-Ab12Cd_E" && outcome.SessionID != "cli-sid-0001" {
			t.Fatalf("second run moved the plan: %+v", outcome)
		}
	}
	if _, err := os.Stat(filepath.Join(state.PlanDir("", opts.AgentWorkspace), "toasty-forging-babbage-Ab12Cd_E.md")); !os.IsNotExist(err) {
		t.Fatal("the second run wrote the plan to the unscoped root")
	}
	if after := countPlanFiles(t, opts.AgentWorkspace); after != planFilesBefore {
		t.Fatalf("plan files %d → %d", planFilesBefore, after)
	}

	// A grown transcript appends only what is new.
	growth := `{"id":"u9","timestamp":1700000100000,"type":"message","role":"user","content":[{"type":"input_text","text":"<user_query>后来又说了一句</user_query>"}],"sessionId":"sid-0001","cwd":` + quoteJSON(t, fixture.projectPath) + `,"providerData":{"agent":"cli"}}`
	appendSessionRecords(t, filepath.Join(fixture.root, "projects", "Users-tmp-proj", "sid-0001.jsonl"), fixture.projectPath, []string{growth})
	third, err := RunWorkBuddy(ctx, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	var updated *SessionOutcome
	for i := range third.Sessions {
		if third.Sessions[i].TargetID == "cli-sid-0001" {
			updated = &third.Sessions[i]
		} else if third.Sessions[i].Status != StatusSkipped || third.Sessions[i].Reason != reasonUnchangedSinceLastRun {
			t.Fatalf("untouched conversation was reparsed: %+v", third.Sessions[i])
		}
	}
	if updated == nil || updated.Status != StatusUpdated {
		t.Fatalf("grown transcript not updated: %+v", third.Sessions)
	}
	if updated.Messages != 1 || third.MessageRows != 1 {
		t.Fatalf("appended %d rows (report %d), want the one new message", updated.Messages, third.MessageRows)
	}
}

// countPlanFiles counts the plan documents under a workspace's plan store.
func countPlanFiles(t *testing.T, workspace string) int {
	t.Helper()
	root := state.PlanDir("", workspace)
	n := 0
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".md") {
			return nil
		}
		n++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestRunWorkBuddyReportMentionsOnlyImported checks the report and the preview
// say nothing about anything this source does not import: no built-in plugin,
// no persona file, no sandbox rules, no dropped MCP field, no input history and
// no language servers (owner decision 2026-12-01).
func TestRunWorkBuddyReportMentionsOnlyImported(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureWorkBuddyHome(t)
	stubWorkBuddyRoot(t, fixture)
	forbidden := []string{"docx", "SOUL", "sandbox", "timeout", "permission rules", "Input history", "Language servers"}

	opts := fixture.options(t, false)
	opts.Consolidate = func(context.Context, string) error { return nil }
	report, err := RunWorkBuddy(ctx, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report.Text(), "Migrated from WorkBuddy") {
		t.Fatalf("report head:\n%s", report.Text())
	}
	// The built-in plugin's skill directory is named s9; a two-character
	// needle would also match temp directory names, so the report line is
	// what gets checked.
	if strings.Contains(report.Text(), "  s9 — ") {
		t.Fatalf("report lists the built-in plugin's skill:\n%s", report.Text())
	}
	for _, banned := range forbidden {
		if strings.Contains(report.Text(), banned) {
			t.Fatalf("report mentions %q:\n%s", banned, report.Text())
		}
	}
	for _, notice := range report.Notices {
		for _, banned := range forbidden {
			if strings.Contains(notice, banned) {
				t.Fatalf("notice %q mentions %q", notice, banned)
			}
		}
	}

	dryOpts := fixture.options(t, true)
	plan, _, err := PlanWorkBuddy(ctx, dryOpts, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range forbidden {
		if strings.Contains(plan.Text(), banned) {
			t.Fatalf("preview mentions %q:\n%s", banned, plan.Text())
		}
	}
	if !strings.Contains(plan.Text(), "Conversations: 2") {
		t.Fatalf("preview counts:\n%s", plan.Text())
	}
}

// TestRunWorkBuddyProjectFilesNoteOmitsPermissionRules checks the project-file
// paragraph names only what this source's project configuration carries: MCP
// servers, never permission rules.
func TestRunWorkBuddyProjectFilesNoteOmitsPermissionRules(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureWorkBuddyHome(t)
	stubWorkBuddyRoot(t, fixture)

	dryOpts := fixture.options(t, true)
	plan, _, err := PlanWorkBuddy(ctx, dryOpts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Projects) != 1 {
		t.Fatalf("preview projects = %+v", plan.Projects)
	}
	if !strings.Contains(plan.Text(), "WorkBuddy's MCP servers would be copied into a .forebrain folder") {
		t.Fatalf("preview notes:\n%s", plan.Text())
	}
	if strings.Contains(plan.Text(), "permission rules") {
		t.Fatalf("preview promises permission rules:\n%s", plan.Text())
	}

	opts := fixture.options(t, false)
	report, err := RunWorkBuddy(ctx, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Projects) != 1 {
		t.Fatalf("projects = %+v", report.Projects)
	}
	if !strings.Contains(report.Text(), "WorkBuddy's MCP servers are copied into a .forebrain folder") {
		t.Fatalf("report notes:\n%s", report.Text())
	}
	if strings.Contains(report.Text(), "permission rules") {
		t.Fatalf("report promises permission rules:\n%s", report.Text())
	}
}

// TestRunWorkBuddyConsolidatesOnlyWhenNotesWritten checks the consolidation
// gate: the pass runs once for the notes a run wrote, and a rerun with nothing
// new says so instead of paying for it.
func TestRunWorkBuddyConsolidatesOnlyWhenNotesWritten(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureWorkBuddyHome(t)
	stubWorkBuddyRoot(t, fixture)
	opts := fixture.options(t, false)
	calls := 0
	opts.Consolidate = func(context.Context, string) error {
		calls++
		return nil
	}
	report, err := RunWorkBuddy(ctx, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || report.Consolidation != "consolidated" {
		t.Fatalf("first run consolidation = %q, calls = %d", report.Consolidation, calls)
	}

	// Nothing new to write: the profile's block, the global note and the two
	// project memory files go away.
	for _, path := range []string{
		filepath.Join(fixture.root, "memory", "af97cc1f_memory.md"),
		filepath.Join(fixture.root, "memories", "global", "g.md"),
		filepath.Join(fixture.root, "projects", "Users-tmp-proj", "memory", "MEMORY.md"),
		filepath.Join(fixture.projectPath, ".workbuddy", "memory", "2026-12-01.md"),
	} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	second, err := RunWorkBuddy(ctx, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if second.Consolidation != "not run — no new notes" {
		t.Fatalf("second run consolidation = %q", second.Consolidation)
	}
	if calls != 1 {
		t.Fatalf("consolidation ran %d times, want 1", calls)
	}
}
