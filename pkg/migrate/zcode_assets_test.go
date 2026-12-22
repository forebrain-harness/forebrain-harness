package migrate

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	"github.com/forebrain-harness/forebrain-harness/pkg/testutil"
)

// options returns the importer's options pointed at this fixture home.
func (f *fixtureZCodeHome) options(t *testing.T, dryRun bool) *Options {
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
		Source:             KindZCode,
		SourceRoot:         f.root,
		InputHistoryPath:   filepath.Join(workspace, "state", "cli-input-history.txt"),
		CurrentProjectRoot: f.proj,
		Now:                fixedClock,
	}
}

// stubZCodeRoot redirects the package's ZCode resolution at the fixture.
func stubZCodeRoot(t *testing.T, f *fixtureZCodeHome) {
	t.Helper()
	previous := zcodeRootOverride
	zcodeRootOverride = f.root
	t.Cleanup(func() { zcodeRootOverride = previous })
}

// TestZCodeUnitsParentsFirstDeletedExcludedAndScoped checks the units: the
// product's ids under forebrain's cli- prefix, the title the product shows,
// the fingerprint of the conversation's own content, the child transcripts
// bound to the conversation that spawned them, and the deleted, purged and
// never-prompted conversations left out.
func TestZCodeUnitsParentsFirstDeletedExcludedAndScoped(t *testing.T) {
	fixture := buildFixtureZCodeHome(t)
	testutil.SetUserHome(t, fixture.home)
	data, err := discoverZCode(fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	defer data.close()
	units := zcodeUnits(data, &Options{})
	var got []string
	for _, unit := range units {
		got = append(got, unit.TargetID)
	}
	want := []string{"cli-sess-a", "cli-sess-b", "cli-sess-d", "cli-sess-e", "cli-sess-orphan"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("units = %v, want %v", got, want)
	}
	parent := units[0]
	if parent.Title != "修复面板布局" {
		t.Fatalf("parent title = %q", parent.Title)
	}
	if parent.Cwd != fixture.proj {
		t.Fatalf("parent cwd = %q", parent.Cwd)
	}
	if parent.Bytes != data.Sizes["sess-a"] {
		t.Fatalf("parent bytes = %d, want the conversation's fingerprint %d", parent.Bytes, data.Sizes["sess-a"])
	}
	if parent.MtimeMs != data.Sessions[0].UpdatedAt {
		t.Fatalf("parent mtime = %d", parent.MtimeMs)
	}
	if parent.FirstSeen != 1700000000 || parent.LastSeen != 1700000060 {
		t.Fatalf("parent clock = %d/%d", parent.FirstSeen, parent.LastSeen)
	}
	for _, child := range units[2:4] {
		if child.ParentID != "cli-sess-a" || !child.IsChild {
			t.Fatalf("child = %+v", child)
		}
		if child.Cwd != fixture.proj {
			t.Fatalf("child cwd = %q", child.Cwd)
		}
	}
	// The child of a conversation the product no longer holds is a
	// conversation of its own: a parent that never lands would leave
	// parent_session_id pointing at nothing.
	orphan := units[4]
	if orphan.TargetID != "cli-sess-orphan" || orphan.ParentID != "" || orphan.IsChild {
		t.Fatalf("orphan unit = %+v", orphan)
	}

	// A project-scoped import keeps the launch project's units only.
	scoped := zcodeUnits(data, &Options{OnlyProject: true, CurrentProjectRoot: fixture.proj})
	if len(scoped) != 3 {
		t.Fatalf("scoped units = %+v", scoped)
	}
	for _, unit := range scoped {
		if unit.ParentID != "" && unit.ParentID != "cli-sess-a" {
			t.Fatalf("scoped unit = %+v", unit)
		}
	}
}

// TestImportZCodeMemoriesWritesProjectNotesAndSkipsTheIndex checks the
// memories: a note of a project lands in that project, a note of a project
// that is gone lands in the global scope with the reason said, and the
// directory's index is not imported at all.
func TestImportZCodeMemoriesWritesProjectNotesAndSkipsTheIndex(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureZCodeHome(t)
	testutil.SetUserHome(t, fixture.home)
	data, err := discoverZCode(fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	defer data.close()

	dry := fixture.options(t, true)
	outcomes, err := importZCodeMemories(ctx, data, dry, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(outcomes) != 3 {
		t.Fatalf("dry run outcomes = %+v", outcomes)
	}
	for _, outcome := range outcomes {
		if len(outcome.Written) != 1 {
			t.Fatalf("dry run outcome = %+v", outcome)
		}
	}

	opts := fixture.options(t, false)
	outcomes, err = importZCodeMemories(ctx, data, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(outcomes) != 3 {
		t.Fatalf("outcomes = %+v", outcomes)
	}
	byDir := map[string]MemoryOutcome{}
	for _, outcome := range outcomes {
		byDir[outcome.ProjectDir] = outcome
	}
	if _, ok := byDir["MEMORY.md"]; ok {
		t.Fatalf("the index was imported: %+v", outcomes)
	}
	global := byDir["cli/memories/projects/unknown-0123456789abcdef/memory/x.md"]
	if !strings.Contains(global.Reason, "project path unresolved") {
		t.Fatalf("unresolved note = %+v", global)
	}
	// A second run writes nothing new.
	again, err := importZCodeMemories(ctx, data, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, outcome := range again {
		if len(outcome.Written) != 0 {
			t.Fatalf("second run wrote %+v", outcome)
		}
	}
}

// TestImportZCodeSkillsCopiesUserRootsAndExternalPluginsOnly checks the
// skills: the user's own, the ones an extra root names, and the ones an
// enabled plugin from an external marketplace carries — and neither the
// bundled plugin's nor the plugin that was never enabled.
func TestImportZCodeSkillsCopiesUserRootsAndExternalPluginsOnly(t *testing.T) {
	fixture := buildFixtureZCodeHome(t)
	testutil.SetUserHome(t, fixture.home)
	data, err := discoverZCode(fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	defer data.close()
	opts := fixture.options(t, false)
	outcomes := importZCodeSkills(data, opts, nil)
	var installed []string
	for _, outcome := range outcomes {
		if outcome.Status == "installed" {
			installed = append(installed, outcome.Name)
		}
	}
	for _, want := range []string{"zskill", "xskill", "s1", "gh"} {
		if !containsString(installed, want) {
			t.Fatalf("installed = %v, want %q among them", installed, want)
		}
	}
	for _, unwanted := range []string{"s9", "s2"} {
		if containsString(installed, unwanted) {
			t.Fatalf("installed = %v, want no %q", installed, unwanted)
		}
	}
	// The skills forebrain already discovers are listed, not copied.
	var native []string
	for _, outcome := range outcomes {
		if outcome.Status == "native" {
			native = append(native, outcome.Name)
		}
	}
	if len(native) != 0 {
		t.Fatalf("native skills = %v, want none in this fixture", native)
	}
	agents := filepath.Join(fixture.home, ".agents", "skills", "n1")
	if err := os.MkdirAll(agents, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agents, "SKILL.md"), []byte("---\nname: n1\ndescription: native\n---\n\nNative.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outcomes = importZCodeSkills(data, opts, nil)
	native = nil
	for _, outcome := range outcomes {
		if outcome.Status == "native" {
			native = append(native, outcome.Name)
		}
	}
	if len(native) != 1 || native[0] != "n1" {
		t.Fatalf("native skills = %v, want n1", native)
	}
}

// containsString reports whether a list holds a value.
func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// TestImportZCodePlansAttributeToTheirSessionOrProject checks the plan
// files: the one of a conversation lands in that conversation's project and
// names it, and the one of a conversation that is not here lands in its
// project alone.
func TestImportZCodePlansAttributeToTheirSessionOrProject(t *testing.T) {
	fixture := buildFixtureZCodeHome(t)
	testutil.SetUserHome(t, fixture.home)
	data, err := discoverZCode(fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	defer data.close()
	opts := fixture.options(t, false)
	outcomes := importZCodePlans(data, opts, nil)
	if len(outcomes) != 2 {
		t.Fatalf("plan outcomes = %+v", outcomes)
	}
	byName := map[string]PlanOutcome{}
	for _, outcome := range outcomes {
		byName[outcome.Name] = outcome
	}
	owned := byName["plan-sess-a"]
	if owned.Status != "installed" || owned.SessionID != "cli-sess-a" {
		t.Fatalf("plan of a conversation = %+v", owned)
	}
	if owned.ProjectKey != memory.ProjectKey(fixture.proj) {
		t.Fatalf("plan project = %+v, want %q", owned, memory.ProjectKey(fixture.proj))
	}
	orphan := byName["plan-sess-zz"]
	if orphan.Status != "installed" || orphan.SessionID != "" {
		t.Fatalf("plan of an unknown conversation = %+v", orphan)
	}
	// A second run finds both plans where they are.
	again := importZCodePlans(data, opts, nil)
	for _, outcome := range again {
		if outcome.Status != "up-to-date" {
			t.Fatalf("second run plan = %+v", outcome)
		}
	}
}

// TestImportZCodeMCPWritesUserPluginAndProjectEntries checks the MCP
// entries: the user's own three (one of them disabled), the plugins' own
// (with the plugin's install root resolved), and each project's own file.
func TestImportZCodeMCPWritesUserPluginAndProjectEntries(t *testing.T) {
	fixture := buildFixtureZCodeHome(t)
	testutil.SetUserHome(t, fixture.home)
	data, err := discoverZCode(fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	defer data.close()

	dry := fixture.options(t, true)
	if _, _, err := importZCodeUserMCP(data, dry); err != nil {
		t.Fatal(err)
	}
	if stored := migrateSectionRow(t, dry.DB, "agents"); strings.Contains(stored, "z_stdio") {
		t.Fatal("the dry run wrote an MCP entry")
	}

	opts := fixture.options(t, false)
	outcomes, _, err := importZCodeUserMCP(data, opts)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]MCPOutcome{}
	for _, outcome := range outcomes {
		byName[outcome.Name] = outcome
	}
	for _, name := range []string{"z_stdio", "z_http", "z_off", "p1_server", "gh_server"} {
		if _, ok := byName[name]; !ok {
			t.Fatalf("outcome for %q is missing: %+v", name, outcomes)
		}
	}
	if !strings.Contains(byName["z_off"].Detail, "disabled at the source") {
		t.Fatalf("disabled entry = %+v", byName["z_off"])
	}
	stored := migrateSectionRow(t, opts.DB, "agents")
	if !strings.Contains(stored, "z_stdio") {
		t.Fatalf("the user entry was not written:\n%s", stored)
	}
	if !strings.Contains(stored, "streamable_http") {
		t.Fatalf("the http entry was not translated:\n%s", stored)
	}
	// The plugin's own root is resolved; the placeholder is gone.
	if strings.Contains(stored, "${CLAUDE_PLUGIN_ROOT}") {
		t.Fatalf("the plugin root was not resolved:\n%s", stored)
	}
	pluginRoot := filepath.Join("ext-mk", "p1", "1.0.0")
	if !strings.Contains(stored, pluginRoot) && !strings.Contains(stored, strings.ReplaceAll(pluginRoot, `\`, `\\`)) {
		t.Fatalf("the plugin root was not written:\n%s", stored)
	}

	projectOutcomes, projects := importZCodeProjectMCP(data, opts, nil)
	if len(projects) != 2 {
		t.Fatalf("projects = %+v", projects)
	}
	names := map[string]bool{}
	for _, outcome := range projectOutcomes {
		names[outcome.Name] = true
	}
	if !names["z_proj"] || !names["z_agents"] {
		t.Fatalf("project outcomes = %+v", projectOutcomes)
	}
	for _, project := range []string{fixture.proj, fixture.other} {
		path := filepath.Join(project, ".forebrain", "mcp_servers.yaml")
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("project file %s: %v", path, err)
		}
		if !strings.Contains(string(body), "mcp_servers") {
			t.Fatalf("project file %s = %s", path, body)
		}
	}
}

// TestImportZCodeMCPSkipsPluginServersWithForeignPlaceholders checks the
// entry a plugin declares with a placeholder forebrain does not provide: it
// is reported and left out, and the other entries of the same plugin are
// written.
func TestImportZCodeMCPSkipsPluginServersWithForeignPlaceholders(t *testing.T) {
	fixture := buildFixtureZCodeHome(t)
	testutil.SetUserHome(t, fixture.home)
	data, err := discoverZCode(fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	defer data.close()
	opts := fixture.options(t, false)
	outcomes, _, err := importZCodeUserMCP(data, opts)
	if err != nil {
		t.Fatal(err)
	}
	var skipped *MCPOutcome
	for i := range outcomes {
		if outcomes[i].Name == "p1_proj" {
			skipped = &outcomes[i]
		}
	}
	if skipped == nil {
		t.Fatalf("the entry with a foreign placeholder was not reported: %+v", outcomes)
	}
	if skipped.Status != "skipped" || !strings.Contains(skipped.Detail, "${CLAUDE_PROJECT_DIR}") {
		t.Fatalf("skipped entry = %+v", skipped)
	}
	stored := migrateSectionRow(t, opts.DB, "agents")
	if strings.Contains(stored, "p1_proj") {
		t.Fatalf("the entry was written anyway:\n%s", stored)
	}
	if !strings.Contains(stored, "p1_server") {
		t.Fatalf("the other entry of the plugin was not written:\n%s", stored)
	}
}

// TestImportZCodeHistoryMergesLines checks the input history: the lines the
// user typed are merged into the shared file, a blank line is not a line, and
// a second run adds nothing.
func TestImportZCodeHistoryMergesLines(t *testing.T) {
	fixture := buildFixtureZCodeHome(t)
	testutil.SetUserHome(t, fixture.home)
	data, err := discoverZCode(fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	defer data.close()
	opts := fixture.options(t, false)
	outcome, err := importZCodeHistory(data, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Added != 3 || outcome.SourceLines != 3 {
		t.Fatalf("history = %+v", outcome)
	}
	body, err := os.ReadFile(opts.InputHistoryPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(strings.Split(strings.TrimRight(string(body), "\n"), "\n")) != 3 {
		t.Fatalf("history file = %q", body)
	}
	again, err := importZCodeHistory(data, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if again.Added != 0 || again.Skipped != 3 {
		t.Fatalf("second run = %+v", again)
	}
}

// TestRunSourceDispatchesZCode checks the dispatcher: the ZCode source is
// known, and the name a person types is read the same way as the name the
// picker holds.
func TestRunSourceDispatchesZCode(t *testing.T) {
	fixture := buildFixtureZCodeHome(t)
	stubZCodeRoot(t, fixture)
	testutil.SetUserHome(t, fixture.home)
	for _, name := range []string{"zcode", " ZCode "} {
		opts := fixture.options(t, true)
		report, err := RunSource(context.Background(), name, opts, nil)
		if err != nil {
			t.Fatalf("RunSource(%q): %v", name, err)
		}
		if report.Source != KindZCode {
			t.Fatalf("RunSource(%q) source = %q", name, report.Source)
		}
		plan, _, err := PlanSource(context.Background(), name, opts, nil)
		if err != nil {
			t.Fatalf("PlanSource(%q): %v", name, err)
		}
		if plan.Source != KindZCode {
			t.Fatalf("PlanSource(%q) source = %q", name, plan.Source)
		}
	}
}

// TestRunZCodeImportsEverythingAndIsIdempotent checks the whole run: the
// conversations, the memories, the skills, the plans, the MCP entries and the
// input history arrive; a second run adds nothing; and a conversation that
// grew gets only its new rows.
func TestRunZCodeImportsEverythingAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureZCodeHome(t)
	stubZCodeRoot(t, fixture)
	testutil.SetUserHome(t, fixture.home)

	dryOpts := fixture.options(t, true)
	dryReport, err := RunZCode(ctx, dryOpts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if dryReport.MessageRows == 0 || len(dryReport.Sessions) != 5 {
		t.Fatalf("dry run = %d sessions %d rows", len(dryReport.Sessions), dryReport.MessageRows)
	}
	var migratedRows int
	if err := dryOpts.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_sessions`).Scan(&migratedRows); err != nil {
		t.Fatal(err)
	}
	if migratedRows != 0 {
		t.Fatalf("the dry run wrote %d sessions", migratedRows)
	}
	if _, err := os.Stat(filepath.Join(dryOpts.Home, "skills")); !os.IsNotExist(err) {
		t.Fatal("the dry run installed skills")
	}
	if stored := migrateSectionRow(t, dryOpts.DB, "agents"); strings.Contains(stored, "z_stdio") {
		t.Fatal("the dry run wrote an MCP entry")
	}
	if _, err := os.Stat(state.PlanDir("", dryOpts.AgentWorkspace)); !os.IsNotExist(err) {
		t.Fatal("the dry run wrote a plan")
	}
	if _, err := os.Stat(dryOpts.InputHistoryPath); !os.IsNotExist(err) {
		t.Fatal("the dry run wrote the input history")
	}

	opts := fixture.options(t, false)
	consolidated := 0
	opts.Consolidate = func(context.Context, string) error {
		consolidated++
		return nil
	}
	report, err := RunZCode(ctx, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.SourceRoot != fixture.root || report.Source != KindZCode {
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
	if migrated != 5 || skipped != 0 {
		t.Fatalf("first run migrated=%d skipped=%d, want 5/0", migrated, skipped)
	}

	var sessions, projectless, units, messages int
	if err := opts.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_sessions WHERE origin='migrated'`).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if sessions != 5 {
		t.Fatalf("migrated sessions = %d, want 5", sessions)
	}
	if err := opts.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_sessions WHERE origin='migrated' AND project_id IS NULL`).Scan(&projectless); err != nil {
		t.Fatal(err)
	}
	if projectless != 0 {
		t.Fatalf("%d imported sessions have no project", projectless)
	}
	if err := opts.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_migration_units WHERE source='zcode'`).Scan(&units); err != nil {
		t.Fatal(err)
	}
	if units != 5 {
		t.Fatalf("ledger rows = %d, want 5", units)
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
		"cli-sess-d").Scan(&parentID); err != nil {
		t.Fatal(err)
	}
	if !parentID.Valid || parentID.String != "cli-sess-a" {
		t.Fatalf("child parent = %v", parentID)
	}
	var orphanParent sql.NullString
	if err := opts.DB.QueryRowContext(ctx,
		dbx.Rebind(dbx.DialectOf(opts.DB), `SELECT parent_session_id FROM fb_sessions WHERE id=?`),
		"cli-sess-orphan").Scan(&orphanParent); err != nil {
		t.Fatal(err)
	}
	if orphanParent.Valid {
		t.Fatalf("the orphan kept a parent that never lands: %v", orphanParent)
	}
	if consolidated != 1 {
		t.Fatalf("consolidation ran %d times, want once", consolidated)
	}
	// The conversations that are running right now are left out, and the
	// report says so.
	var running bool
	for _, notice := range report.Notices {
		if strings.Contains(notice, "2 conversations are running in ZCode right now") &&
			strings.Contains(notice, "正在跑") {
			running = true
		}
	}
	if !running {
		t.Fatalf("notices = %+v", report.Notices)
	}
	var cancelled bool
	for _, notice := range report.Notices {
		if strings.Contains(notice, "1 interrupted tool calls were answered with a cancelled result") {
			cancelled = true
		}
	}
	if !cancelled {
		t.Fatalf("notices = %+v", report.Notices)
	}

	// Idempotency: the second run takes the fast path and writes nothing.
	planFilesBefore := countPlanFiles(t, opts.AgentWorkspace)
	second, err := RunZCode(ctx, opts, nil)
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
	}
	if after := countPlanFiles(t, opts.AgentWorkspace); after != planFilesBefore {
		t.Fatalf("plan files %d → %d", planFilesBefore, after)
	}
	if second.Consolidation != "not run — no new notes" {
		t.Fatalf("second run consolidation = %q", second.Consolidation)
	}

	// A grown conversation appends only what is new.
	source, err := sql.Open("sqlite3", fixture.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.ExecContext(ctx,
		`INSERT INTO message (id, session_id, time_created, time_updated, data, sequence) VALUES (?,?,?,?,?,?)`,
		"msg-b2", "sess-b", 1700000090000, 1700000090000,
		`{"role":"user","time":{"created":1700000090000},"semantics":{"origin":"real_user","kind":"user_prompt","uiVisibility":"visible","providerVisibility":"visible","transcriptVisibility":"visible"}}`,
		9); err != nil {
		t.Fatal(err)
	}
	if _, err := source.ExecContext(ctx,
		`INSERT INTO part (id, message_id, session_id, time_created, time_updated, data, sequence) VALUES (?,?,?,?,?,?,?)`,
		"msg-b2-p1", "msg-b2", "sess-b", 1700000090000, 1700000090000,
		`{"type":"text","text":"后来又说了一句"}`, 1); err != nil {
		t.Fatal(err)
	}
	source.Close()
	third, err := RunZCode(ctx, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	var updated *SessionOutcome
	for i := range third.Sessions {
		if third.Sessions[i].TargetID == "cli-sess-b" {
			updated = &third.Sessions[i]
		} else if third.Sessions[i].Status != StatusSkipped || third.Sessions[i].Reason != reasonUnchangedSinceLastRun {
			t.Fatalf("untouched conversation was reparsed: %+v", third.Sessions[i])
		}
	}
	if updated == nil || updated.Status != StatusUpdated {
		t.Fatalf("grown conversation not updated: %+v", third.Sessions)
	}
	if updated.Messages != 1 || third.MessageRows != 1 {
		t.Fatalf("appended %d rows (report %d), want the one new message", updated.Messages, third.MessageRows)
	}
}

// TestRunZCodeReportMentionsOnlyImported checks the report and the preview
// say nothing about anything this source does not import: no bundled plugin,
// no plugin that was never enabled, no language servers, no memory index and
// no dropped MCP field.
func TestRunZCodeReportMentionsOnlyImported(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureZCodeHome(t)
	stubZCodeRoot(t, fixture)
	testutil.SetUserHome(t, fixture.home)
	// Bare words that cannot be part of a path, plus the rendered shape of a
	// skill line: a two-character needle would also match a temporary
	// directory name (514's correction).
	forbidden := []string{"Language servers", "MEMORY.md", "oauth", "timeout"}
	forbiddenLines := []string{"s9 — ", "s2 — ", "docx — "}

	opts := fixture.options(t, false)
	opts.Consolidate = func(context.Context, string) error { return nil }
	report, err := RunZCode(ctx, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report.Text(), "Migrated from ZCode") {
		t.Fatalf("report head:\n%s", report.Text())
	}
	for _, banned := range forbiddenLines {
		if strings.Contains(report.Text(), banned) {
			t.Fatalf("the report lists %q:\n%s", banned, report.Text())
		}
	}
	for _, banned := range forbidden {
		if strings.Contains(report.Text(), banned) {
			t.Fatalf("the report mentions %q:\n%s", banned, report.Text())
		}
	}
	// The preview says the same.
	plan, _, err := PlanZCode(ctx, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range forbiddenLines {
		if strings.Contains(plan.Text(), banned) {
			t.Fatalf("the preview lists %q:\n%s", banned, plan.Text())
		}
	}
	for _, banned := range forbidden {
		if strings.Contains(plan.Text(), banned) {
			t.Fatalf("the preview mentions %q:\n%s", banned, plan.Text())
		}
	}
}

// TestRunZCodeProjectFilesNoteOmitsPermissionRules checks the project-files
// note: ZCode's project configuration carries MCP servers only, so the note
// must not promise permission rules.
func TestRunZCodeProjectFilesNoteOmitsPermissionRules(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureZCodeHome(t)
	stubZCodeRoot(t, fixture)
	testutil.SetUserHome(t, fixture.home)
	opts := fixture.options(t, false)
	opts.Consolidate = func(context.Context, string) error { return nil }
	plan, _, err := PlanZCode(ctx, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.Text(), "ZCode's MCP servers would be copied into a .forebrain folder") {
		t.Fatalf("preview:\n%s", plan.Text())
	}
	if strings.Contains(plan.Text(), "permission rules") {
		t.Fatalf("preview promises permission rules:\n%s", plan.Text())
	}
	report, err := RunZCode(ctx, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report.Text(), "ZCode's MCP servers are copied into a .forebrain folder") {
		t.Fatalf("report:\n%s", report.Text())
	}
	if strings.Contains(report.Text(), "permission rules") {
		t.Fatalf("report promises permission rules:\n%s", report.Text())
	}
}
