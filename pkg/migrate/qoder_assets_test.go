package migrate

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

// options builds an import over the fixture: a fresh state database, an agent
// workspace, a forebrain.yaml whose stored configuration carries one seeded MCP
// entry, and the fixture as the source root.
func (f *fixtureQoderHome) options(t *testing.T, dryRun bool) *Options {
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
		Source:             f.brand.kind,
		SourceRoot:         f.root,
		InputHistoryPath:   filepath.Join(workspace, "state", "cli-input-history.txt"),
		CurrentProjectRoot: f.project,
		Now:                fixedClock,
	}
}

// TestQoderUnitsParentsFirstDeletedExcludedAndScoped checks the units: parents
// before children, ids under forebrain's cli- prefix, the index's title, the
// subagent titled after its own sidecar, the deleted conversation left out, and
// the project filter keeping one project and healing a cut parent link.
func TestQoderUnitsParentsFirstDeletedExcludedAndScoped(t *testing.T) {
	fixture := buildFixtureQoderHome(t, qoderBrands[0])
	stubQoderRoots(t, fixture)
	data, err := discoverQoder(fixture.brand, fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	units := qoderUnits(data, &Options{})
	var got []string
	for _, unit := range units {
		got = append(got, unit.TargetID)
	}
	// Projects are ordered by their encoded directory name, so the other
	// workspace's conversation comes first; a parent always precedes its
	// children.
	want := []string{"cli-sid-0004", "cli-sid-0001", "cli-sid-0001-agent-aExplore-aaaa", "cli-sid-0002"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("units = %v, want %v", got, want)
	}
	parent, child := units[1], units[2]
	if child.ParentID != parent.TargetID || !child.IsChild {
		t.Fatalf("child = %+v", child)
	}
	if child.Title != "Map the repo" {
		t.Fatalf("subagent title = %q, want its sidecar's description", child.Title)
	}
	if child.Cwd != parent.Cwd || parent.Cwd != fixture.project {
		t.Fatalf("cwds = %q / %q", parent.Cwd, child.Cwd)
	}
	if parent.Title != "audit the repo" {
		t.Fatalf("parent title = %q, want the index's title", parent.Title)
	}
	for _, unit := range units {
		if strings.Contains(unit.TargetID, "sid-0003") {
			t.Fatalf("the deleted conversation is a unit: %+v", unit)
		}
	}
	// The index's clock is milliseconds; a unit carries seconds.
	if parent.FirstSeen != 1700000000 || parent.LastSeen != 1700000020 {
		t.Fatalf("parent clock = %d/%d", parent.FirstSeen, parent.LastSeen)
	}

	scoped := qoderUnits(data, &Options{OnlyProject: true, CurrentProjectRoot: fixture.project})
	var scopedIDs []string
	for _, unit := range scoped {
		scopedIDs = append(scopedIDs, unit.TargetID)
		if unit.ParentID != "" {
			found := false
			for _, other := range scoped {
				if other.TargetID == unit.ParentID {
					found = true
				}
			}
			if !found {
				t.Fatalf("scoped unit %s points at a parent that is not there", unit.TargetID)
			}
		}
	}
	if strings.Join(scopedIDs, ",") != "cli-sid-0001,cli-sid-0001-agent-aExplore-aaaa,cli-sid-0002" {
		t.Fatalf("scoped units = %v", scopedIDs)
	}
	foreign := qoderUnits(data, &Options{OnlyProject: true, CurrentProjectRoot: fixture.other})
	if len(foreign) != 1 || foreign[0].TargetID != "cli-sid-0004" {
		t.Fatalf("other project units = %+v", foreign)
	}
}

// TestParseQoderTranscriptMapsRowsAndEmbedsWhatTheIndexResolves pins the parse:
// the two record kinds with a numeric timestamp take the bad-line path, the
// list-shaped toolUseResult keeps its result, a spilled output is inlined from
// inside the source (and only from there), the boundary keeps its summary, a
// chat image is embedded when the index resolves it and dropped when the counts
// disagree, and a subagent transcript opens on its own first user row.
func TestParseQoderTranscriptMapsRowsAndEmbedsWhatTheIndexResolves(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureQoderHome(t, qoderBrands[0])
	stubQoderRoots(t, fixture)
	data, err := discoverQoder(fixture.brand, fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(fixture.root, "projects", "Users-tmp-proj", "sid-0001.jsonl")
	badLines := 0
	parsed, err := qoderParser(data)(ctx, path, "sid-0001", func() { badLines++ })
	if err != nil {
		t.Fatal(err)
	}
	if badLines != 2 {
		t.Fatalf("bad lines = %d, want the two records with a numeric timestamp", badLines)
	}
	var roles []string
	for _, row := range parsed.Rows {
		roles = append(roles, row.Role)
	}
	want := []string{
		"user",      // the opening question
		"reasoning", // thinking
		"assistant", // text
		"assistant", // tool_use call_a
		"tool",      // call_a's result
		"assistant", // tool_use call_b
		"tool",      // call_b's result
		"assistant", // tool_use call_c
		"tool",      // call_c's result
		"system",    // the compact boundary
		"user",      // img-1
		"user",      // img-2
		"user",      // img-3
	}
	if strings.Join(roles, ",") != strings.Join(want, ",") {
		t.Fatalf("roles = %v\nwant     %v", roles, want)
	}
	byStep := map[string]string{}
	for _, row := range parsed.Rows {
		if row.Role == "tool" {
			byStep[strings.TrimSpace(row.ToolStepID)] = row.Content
		}
	}
	if byStep["call_a"] != "# README\n\nhello" {
		t.Fatalf("call_a result = %q, want the block body beside a list-shaped toolUseResult", byStep["call_a"])
	}
	spill, err := os.ReadFile(filepath.Join(fixture.root, "tmp", "Users-tmp-proj", "tool-outputs", "session-sid-0001", "call_b.output"))
	if err != nil {
		t.Fatal(err)
	}
	if byStep["call_b"] != string(spill) {
		t.Fatalf("call_b result = %q, want the spilled file inlined", byStep["call_b"])
	}
	if byStep["call_c"] != "the escaped spill preview" {
		t.Fatalf("call_c result = %q, want the block body: a path outside the source is not read", byStep["call_c"])
	}

	var boundaries int
	var sawSummary bool
	for _, row := range parsed.Rows {
		if !row.IsBoundary {
			continue
		}
		boundaries++
		if len(row.boundary.ReplacementHistory) > 0 && strings.Contains(row.boundary.ReplacementHistory[0].TextContent(), state.CompactSummaryPrefix) {
			sawSummary = true
		}
	}
	if boundaries != 1 || !sawSummary {
		t.Fatalf("boundaries = %d, summary folded = %v", boundaries, sawSummary)
	}

	png, err := base64.StdEncoding.DecodeString(qoderFixturePNG)
	if err != nil {
		t.Fatal(err)
	}
	imageRows := map[string]string{}
	for _, row := range parsed.Rows {
		if !strings.Contains(row.PartsJSON, "image") {
			continue
		}
		imageRows[strings.TrimSpace(row.SourceUUID)] = row.PartsJSON
	}
	if len(imageRows) != 2 {
		t.Fatalf("rows with an image part = %d (%v), want img-1 and img-3", len(imageRows), imageRows)
	}
	parts := imageRows["img-1"]
	var decoded []struct {
		Type   string `json:"type"`
		Source struct {
			Type      string `json:"type"`
			Data      string `json:"data"`
			MediaType string `json:"media_type"`
		} `json:"source"`
	}
	if err := json.Unmarshal([]byte(parts), &decoded); err != nil {
		t.Fatalf("img-1 parts = %q: %v", parts, err)
	}
	found := false
	for _, part := range decoded {
		if part.Type != "image" {
			continue
		}
		if part.Source.MediaType != "image/png" {
			t.Fatalf("image part media type = %q", part.Source.MediaType)
		}
		body, err := base64.StdEncoding.DecodeString(part.Source.Data)
		if err != nil {
			t.Fatalf("image part data: %v", err)
		}
		if string(body) != string(png) {
			t.Fatalf("embedded image bytes differ from the asset file")
		}
		found = true
	}
	if !found {
		t.Fatalf("img-1 carries no image part: %q", parts)
	}
	for _, row := range parsed.Rows {
		if strings.TrimSpace(row.SourceUUID) != "img-2" {
			continue
		}
		if strings.Contains(row.PartsJSON, `"type":"image"`) {
			t.Fatalf("img-2 embedded an image whose block count the index does not match: %q", row.PartsJSON)
		}
		if !strings.Contains(row.Content, "two more screenshots") {
			t.Fatalf("img-2 lost its text: %q", row.Content)
		}
	}
	if got := strings.Count(imageRows["img-3"], `"type":"image"`); got != 1 {
		t.Fatalf("img-3 embedded %d images, want only the asset that has a file: %q", got, imageRows["img-3"])
	}

	subPath := filepath.Join(fixture.root, "projects", "Users-tmp-proj", "sid-0001", "subagents", "agent-aExplore-aaaa.jsonl")
	sub, err := qoderParser(data)(ctx, subPath, "sid-0001", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(sub.Rows) == 0 || sub.Rows[0].Role != "user" {
		t.Fatalf("subagent rows = %+v", sub.Rows)
	}
	if sub.SessionID != "sid-0001" {
		t.Fatalf("subagent session id = %q, want the unit's", sub.SessionID)
	}
}

// TestQoderWithoutIndexFallsBackToTranscriptTitlesAndDropsImages checks the
// silent fallback: no Electron index means no titles, no image mapping and no
// deleted-row exclusion, and a corrupt index degrades the same way instead of
// failing the import.
func TestQoderWithoutIndexFallsBackToTranscriptTitlesAndDropsImages(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureQoderHome(t, qoderBrands[0])
	stubQoderRoots(t, fixture)
	empty := t.TempDir()
	previous := qoderAppDataOverride
	qoderAppDataOverride = empty
	t.Cleanup(func() { qoderAppDataOverride = previous })

	data, err := discoverQoder(fixture.brand, fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Index) != 0 || len(data.Images) != 0 {
		t.Fatalf("index = %+v images = %+v", data.Index, data.Images)
	}
	units := qoderUnits(data, &Options{})
	var got []string
	for _, unit := range units {
		got = append(got, unit.TargetID)
	}
	want := "cli-sid-0004,cli-sid-0001,cli-sid-0001-agent-aExplore-aaaa,cli-sid-0002,cli-sid-0003"
	if strings.Join(got, ",") != want {
		t.Fatalf("units = %v, want %s", got, want)
	}
	if units[1].TargetID != "cli-sid-0001" || units[1].Title != "" {
		t.Fatalf("units[1] = %+v, want an untitled sid-0001", units[1])
	}
	parsed, err := qoderParser(data)(ctx, units[1].Path, "sid-0001", nil)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Title != "audit this repository" {
		t.Fatalf("fallback title = %q, want the first user message", parsed.Title)
	}
	for _, row := range parsed.Rows {
		if strings.Contains(row.PartsJSON, `"type":"image"`) {
			t.Fatalf("an image was embedded without the index: %q", row.PartsJSON)
		}
	}

	// A corrupt database is the same story, not an error.
	userData := filepath.Join(empty, fixture.brand.appDataDir)
	if err := os.MkdirAll(userData, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userData, "main.sqlite"), []byte("not a database at all"), 0o644); err != nil {
		t.Fatal(err)
	}
	broken, err := discoverQoder(fixture.brand, fixture.root)
	if err != nil {
		t.Fatalf("a corrupt index failed the discovery: %v", err)
	}
	if len(broken.Index) != 0 || len(broken.Images) != 0 {
		t.Fatalf("corrupt index = %+v", broken.Index)
	}
}

// countQoderNotes walks an agent workspace for the imported note bodies.
func qoderNoteBodies(t *testing.T, workspace string) []string {
	t.Helper()
	var bodies []string
	err := filepath.WalkDir(workspace, func(path string, entry os.DirEntry, err error) error {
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
	return bodies
}

// TestImportQoderMemoriesWritesGlobalProjectAndRowNotes checks the four memory
// places: the global memory file and the agent's mirror go to the global scope,
// each project's own memory directory and its mirror go to the project's scope
// once, the store's rows become notes with their own attribution, the archived
// row and the row a mirror file already holds are not candidates, a dry run
// writes nothing, and a rerun reports everything as skipped.
func TestImportQoderMemoriesWritesGlobalProjectAndRowNotes(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureQoderHome(t, qoderBrands[0])
	stubQoderRoots(t, fixture)

	dryOpts := fixture.options(t, true)
	_, dryReport, err := PlanQoder(ctx, fixture.brand.kind, dryOpts, nil)
	if err != nil {
		t.Fatal(err)
	}
	var dryWritten int
	for _, outcome := range dryReport.Memories {
		dryWritten += len(outcome.Written)
	}
	if dryWritten == 0 {
		t.Fatalf("the dry run reported no memories: %+v", dryReport.Memories)
	}
	if bodies := qoderNoteBodies(t, dryOpts.AgentWorkspace); len(bodies) > 0 {
		t.Fatalf("dry run wrote notes: %v", bodies)
	}

	opts := fixture.options(t, false)
	opts.Consolidate = func(context.Context, string) error { return nil }
	report, err := RunQoder(ctx, fixture.brand.kind, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	global, project := 0, 0
	for _, outcome := range report.Memories {
		switch outcome.Scope {
		case "global":
			global += len(outcome.Written)
		case "project":
			project += len(outcome.Written)
		}
	}
	if global != 5 || project != 3 {
		t.Fatalf("notes written: global=%d project=%d of %+v", global, project, report.Memories)
	}
	bodies := qoderNoteBodies(t, opts.AgentWorkspace)
	if len(bodies) != 8 {
		t.Fatalf("note files = %d, want 8: %v", len(bodies), bodies)
	}
	var sawInstructions bool
	for _, body := range bodies {
		if strings.Contains(body, "# qoder-cn global instructions") {
			sawInstructions = true
		}
		if strings.Contains(body, "The product archived this one") {
			t.Fatal("the archived row was imported")
		}
		if strings.Contains(body, "Already a file in the mirror directory") {
			t.Fatal("a row the mirror directory already holds was imported twice")
		}
	}
	// One note per store row, each with its own attribution line.
	for _, id := range []string{"m1", "m2", "m3", "m4"} {
		needle := "origin: qoder-cn memory " + id + "\n"
		found := 0
		for _, body := range bodies {
			if strings.Contains(body, needle) {
				found++
			}
		}
		if found != 1 {
			t.Fatalf("notes attributed to %s = %d, want 1", id, found)
		}
	}
	if !sawInstructions {
		t.Fatal("AGENTS.md was not imported as a global note")
	}

	again := fixture.options(t, false)
	again.AgentWorkspace = opts.AgentWorkspace
	again.Home = opts.Home
	second, err := RunQoder(ctx, fixture.brand.kind, again, nil)
	if err != nil {
		t.Fatal(err)
	}
	var rewritten int
	for _, outcome := range second.Memories {
		rewritten += len(outcome.Written)
	}
	if rewritten != 0 {
		t.Fatalf("the second run rewrote %d notes: %+v", rewritten, second.Memories)
	}
	if second.Consolidation != "not run — no new notes" {
		t.Fatalf("second run consolidation = %q", second.Consolidation)
	}
}

// TestImportQoderSkillsCopiesOnlyUserSkills checks the skill candidates: the
// user's own skill is installed, and the enabled plugin's skill is not a
// candidate and not mentioned.
func TestImportQoderSkillsCopiesOnlyUserSkills(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureQoderHome(t, qoderBrands[0])
	stubQoderRoots(t, fixture)
	opts := fixture.options(t, false)
	opts.Consolidate = func(context.Context, string) error { return nil }
	report, err := RunQoder(ctx, fixture.brand.kind, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(opts.Home, "skills", "qskill")); err != nil {
		t.Fatalf("the user's skill was not installed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(opts.Home, "skills", "s1")); !os.IsNotExist(err) {
		t.Fatal("a plugin's skill was installed")
	}
	// The plugin's own directory, named the way the source lays it out: a
	// report that touched the plugin would have to spell one of these.
	pluginSkill := filepath.Join(fixture.root, "plugins", "cache", "ext-mk", "p1", "1.0.0", "skills", "s1")
	for _, outcome := range report.Skills {
		if outcome.Name == "s1" || strings.Contains(outcome.Source, filepath.Join("plugins", "cache")) {
			t.Fatalf("the report mentions a plugin skill: %+v", outcome)
		}
	}
	// The bare names "s1" and "p1" are not safe needles: the report carries
	// this test's own temporary path, where "Skills" can be followed by a
	// random number beginning with 1. These spellings are the renderer's.
	for _, needle := range []string{"s1 —", "ext-mk", pluginSkill} {
		if strings.Contains(report.Text(), needle) {
			t.Fatalf("report mentions the plugin (%q):\n%s", needle, report.Text())
		}
	}
}

// TestImportQoderPlansAttributeByTranscriptMention checks a plan's attribution
// comes from the transcript that names its file, and that a second run reports
// it up to date in the same place.
func TestImportQoderPlansAttributeByTranscriptMention(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureQoderHome(t, qoderBrands[0])
	stubQoderRoots(t, fixture)
	opts := fixture.options(t, false)
	opts.Consolidate = func(context.Context, string) error { return nil }
	report, err := RunQoder(ctx, fixture.brand.kind, opts, nil)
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
	if _, err := os.Stat(filepath.Join(state.PlanDir(fixture.project, opts.AgentWorkspace), "toasty-forging-babbage-Ab12Cd_E.md")); err != nil {
		t.Fatalf("the plan did not land in its project: %v", err)
	}
	before := countPlanFiles(t, opts.AgentWorkspace)

	again := fixture.options(t, false)
	again.AgentWorkspace = opts.AgentWorkspace
	again.Home = opts.Home
	second, err := RunQoder(ctx, fixture.brand.kind, again, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, outcome := range second.Plans {
		if outcome.Status != "up-to-date" {
			t.Fatalf("second run plan = %+v, want up-to-date", outcome)
		}
		if outcome.Name == "toasty-forging-babbage-Ab12Cd_E" && outcome.SessionID != "cli-sid-0001" {
			t.Fatalf("second run lost the attribution: %+v", outcome)
		}
	}
	if after := countPlanFiles(t, opts.AgentWorkspace); after != before {
		t.Fatalf("plan files changed on the second run: %d → %d", before, after)
	}
}

// TestImportQoderMCPWritesUserAndProjectEntries checks the MCP import: the
// user-level entries keep their transports and disabled state, the project's
// own entries land in that project's .forebrain/mcp_servers.yaml with the local
// file's replacement applied, and a dry run writes nothing.
func TestImportQoderMCPWritesUserAndProjectEntries(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureQoderHome(t, qoderBrands[0])
	stubQoderRoots(t, fixture)
	projectFile := filepath.Join(fixture.project, ".forebrain", "mcp_servers.yaml")

	dryOpts := fixture.options(t, true)
	_, dryReport, err := PlanQoder(ctx, fixture.brand.kind, dryOpts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(dryReport.Projects) != 1 || dryReport.Projects[0].Path != fixture.project {
		t.Fatalf("dry-run projects = %+v", dryReport.Projects)
	}
	if stored := migrateSectionRow(t, dryOpts.DB, "agents"); strings.Contains(stored, "qoder_echo") {
		t.Fatal("dry run wrote a user-level MCP entry")
	}
	if _, err := os.Stat(projectFile); !os.IsNotExist(err) {
		t.Fatal("dry run wrote the project MCP file")
	}

	opts := fixture.options(t, false)
	opts.Consolidate = func(context.Context, string) error { return nil }
	report, err := RunQoder(ctx, fixture.brand.kind, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	var agents struct {
		Defaults struct {
			MCPServers []appcfg.MCPServerConfig `json:"mcp_servers"` //nolint:revive
		} `json:"defaults"`
	}
	if err := json.Unmarshal([]byte(migrateSectionRow(t, opts.DB, "agents")), &agents); err != nil {
		t.Fatal(err)
	}
	byName := map[string]appcfg.MCPServerConfig{}
	for _, server := range agents.Defaults.MCPServers {
		byName[server.Name] = server
	}
	sse, ok := byName["qoder_remote"]
	if !ok || sse.Transport != "sse" || sse.URL == "" {
		t.Fatalf("sse entry = %+v", sse)
	}
	if echo, ok := byName["qoder_echo"]; !ok || echo.Transport != "stdio" {
		t.Fatalf("stdio entry = %+v", echo)
	}
	off, ok := byName["qoder_off"]
	if !ok || off.Enabled == nil || *off.Enabled {
		t.Fatalf("disabled entry = %+v, want written with enabled=false", off)
	}
	// The seeded entry stays, and the three imported ones join it.
	if len(byName) != 4 {
		t.Fatalf("entries = %d (%v)", len(byName), byName)
	}

	if len(report.Projects) != 1 || report.Projects[0].Path != fixture.project {
		t.Fatalf("projects = %+v", report.Projects)
	}
	body, err := os.ReadFile(projectFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"proj_a", "proj_b", "proj_c"} {
		if !strings.Contains(string(body), name) {
			t.Fatalf("project file misses %q:\n%s", name, body)
		}
	}
	if !strings.Contains(string(body), "https://mcp.example.test/local") {
		t.Fatalf("the local file's entry did not replace the shared one:\n%s", body)
	}
	for _, outcome := range report.MCP {
		if outcome.Name == "proj_b" && !strings.Contains(outcome.Detail, "(disabled at the source)") {
			t.Fatalf("proj_b detail = %q", outcome.Detail)
		}
		if outcome.Name == "proj_c" && outcome.Status == "written" && strings.Contains(outcome.Detail, "disabled") {
			t.Fatalf("proj_c kept the shared entry's disabled state: %+v", outcome)
		}
	}
}

// TestRunSourceDispatchesQoder checks the dispatcher routes both editions (and
// a padded, mixed-case spelling) to the Qoder implementation, and that the
// edition comes from the kind rather than from Options.Source.
func TestRunSourceDispatchesQoder(t *testing.T) {
	ctx := context.Background()
	for _, brand := range qoderBrands {
		fixture := buildFixtureQoderHome(t, brand)
		stubQoderRoots(t, fixture)
		for _, spelling := range []string{string(brand.kind), " " + strings.ToUpper(string(brand.kind)) + " "} {
			opts := fixture.options(t, true)
			opts.Source = ""
			report, err := RunSource(ctx, spelling, opts, nil)
			if err != nil {
				t.Fatalf("%s: %v", spelling, err)
			}
			if report.Source != brand.kind {
				t.Fatalf("%s: report source = %q", spelling, report.Source)
			}
			plan, _, err := PlanSource(ctx, spelling, opts, nil)
			if err != nil {
				t.Fatalf("%s: %v", spelling, err)
			}
			if plan.Source != brand.kind || plan.Sessions != 3 {
				t.Fatalf("%s: plan = %+v", spelling, plan)
			}
		}
	}
}

// TestRunQoderImportsEverythingAndIsIdempotent runs the whole pipeline over the
// fixture home: the dry run writes nothing, the run imports every conversation
// and its subagent under the edition's ledger source, the rerun skips all of
// them, and a transcript that grew appends only its new rows.
func TestRunQoderImportsEverythingAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	for _, brand := range qoderBrands {
		t.Run(brand.label, func(t *testing.T) {
			fixture := buildFixtureQoderHome(t, brand)
			stubQoderRoots(t, fixture)

			dryOpts := fixture.options(t, true)
			dryReport, err := RunQoder(ctx, brand.kind, dryOpts, nil)
			if err != nil {
				t.Fatal(err)
			}
			if dryReport.MessageRows == 0 || len(dryReport.Sessions) != 4 {
				t.Fatalf("dry run = %d sessions %d rows", len(dryReport.Sessions), dryReport.MessageRows)
			}
			var drySessions int
			if err := dryOpts.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_sessions`).Scan(&drySessions); err != nil {
				t.Fatal(err)
			}
			if drySessions != 0 {
				t.Fatalf("dry run wrote %d sessions", drySessions)
			}
			if _, err := os.Stat(filepath.Join(dryOpts.Home, "skills")); !os.IsNotExist(err) {
				t.Fatal("dry run installed skills")
			}
			if stored := migrateSectionRow(t, dryOpts.DB, "agents"); strings.Contains(stored, "qoder_echo") {
				t.Fatal("dry run wrote an MCP entry")
			}
			if _, err := os.Stat(state.PlanDir("", dryOpts.AgentWorkspace)); !os.IsNotExist(err) {
				t.Fatal("dry run wrote a plan")
			}

			opts := fixture.options(t, false)
			opts.Consolidate = func(context.Context, string) error { return nil }
			report, err := RunQoder(ctx, brand.kind, opts, nil)
			if err != nil {
				t.Fatal(err)
			}
			if report.Source != brand.kind || report.SourceRoot != fixture.root {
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
			if migrated != 4 || skipped != 0 {
				t.Fatalf("first run migrated=%d skipped=%d, want 4/0", migrated, skipped)
			}

			var sessions, projectless, units, messages int
			for query, target := range map[string]*int{
				`SELECT COUNT(*) FROM fb_sessions WHERE origin='migrated'`:                        &sessions,
				`SELECT COUNT(*) FROM fb_sessions WHERE origin='migrated' AND project_id IS NULL`: &projectless,
				`SELECT COUNT(*) FROM fb_messages`:                                                &messages,
			} {
				if err := opts.DB.QueryRowContext(ctx, query).Scan(target); err != nil {
					t.Fatal(err)
				}
			}
			if err := opts.DB.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(opts.DB), `SELECT COUNT(*) FROM fb_migration_units WHERE source=?`), string(brand.kind)).Scan(&units); err != nil {
				t.Fatal(err)
			}
			if sessions != 4 {
				t.Fatalf("migrated sessions = %d, want 4", sessions)
			}
			if projectless != 0 {
				t.Fatalf("%d imported sessions have no project", projectless)
			}
			if units != 4 {
				t.Fatalf("ledger rows = %d, want 4", units)
			}
			if messages != report.MessageRows {
				t.Fatalf("fb_messages = %d, report rows = %d", messages, report.MessageRows)
			}
			var parentID sql.NullString
			if err := opts.DB.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(opts.DB), `SELECT parent_session_id FROM fb_sessions WHERE id=?`),
				"cli-sid-0001-agent-aExplore-aaaa").Scan(&parentID); err != nil {
				t.Fatal(err)
			}
			if !parentID.Valid || parentID.String != "cli-sid-0001" {
				t.Fatalf("subagent parent = %v", parentID)
			}

			// Idempotency: the second run takes the fast path and writes nothing.
			planFilesBefore := countPlanFiles(t, opts.AgentWorkspace)
			second, err := RunQoder(ctx, brand.kind, opts, nil)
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

			// A grown transcript appends only what is new.
			growth := `{"type":"user","uuid":"v-9","timestamp":"2026-12-14T13:00:00Z","cwd":` + quoteJSON(t, fixture.project) +
				`,"sessionId":"sid-0002","message":{"role":"user","content":"a later question"}}`
			appendSessionRecords(t, filepath.Join(fixture.root, "projects", "Users-tmp-proj", "sid-0002.jsonl"), fixture.project, []string{growth})
			third, err := RunQoder(ctx, brand.kind, opts, nil)
			if err != nil {
				t.Fatal(err)
			}
			var updated *SessionOutcome
			for i := range third.Sessions {
				if third.Sessions[i].TargetID == "cli-sid-0002" {
					updated = &third.Sessions[i]
					continue
				}
				if third.Sessions[i].Status != StatusSkipped || third.Sessions[i].Reason != reasonUnchangedSinceLastRun {
					t.Fatalf("untouched conversation was reparsed: %+v", third.Sessions[i])
				}
			}
			if updated == nil || updated.Status != StatusUpdated || updated.Messages != 1 {
				t.Fatalf("grown transcript not updated: %+v", third.Sessions)
			}
			if third.MessageRows != 1 {
				t.Fatalf("appended rows = %d, want the one new message", third.MessageRows)
			}
		})
	}
}

// TestRunQoderReportMentionsOnlyImported checks the report and the preview say
// nothing about anything this source does not import: no plugin, no input
// history, no language servers, and no permission rules.
func TestRunQoderReportMentionsOnlyImported(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureQoderHome(t, qoderBrands[0])
	stubQoderRoots(t, fixture)
	forbidden := []string{"Input history", "Language servers", "plugin", "permission rules", "docx"}

	opts := fixture.options(t, false)
	opts.Consolidate = func(context.Context, string) error { return nil }
	report, err := RunQoder(ctx, fixture.brand.kind, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report.Text(), "Migrated from Qoder CN") {
		t.Fatalf("report head:\n%s", report.Text())
	}
	for _, banned := range forbidden {
		if strings.Contains(report.Text(), banned) {
			t.Fatalf("report mentions %q:\n%s", banned, report.Text())
		}
	}
	for _, notice := range report.Notices {
		if notice != "written MCP entries take effect for new sessions only" {
			t.Fatalf("unexpected notice %q", notice)
		}
	}

	dryOpts := fixture.options(t, true)
	plan, _, err := PlanQoder(ctx, fixture.brand.kind, dryOpts, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The plugin, spelled the only ways a preview could name it. A bare "s1"
	// or "p1" would also match this test's own temporary path ("Skills" plus
	// a random number that may start with 1).
	pluginSkill := filepath.Join(fixture.root, "plugins", "cache", "ext-mk", "p1", "1.0.0", "skills", "s1")
	banned := append(append([]string{}, forbidden...), "s1 —", "ext-mk", "p1@", "/p1/1.0.0/", pluginSkill)
	for _, needle := range banned {
		if strings.Contains(plan.Text(), needle) {
			t.Fatalf("preview mentions %q:\n%s", needle, plan.Text())
		}
	}
	if !strings.Contains(plan.Text(), "Conversations: 3, plus 1 subagent transcripts") {
		t.Fatalf("preview counts:\n%s", plan.Text())
	}
}

// TestRunQoderProjectFilesNoteOmitsPermissionRules checks the project-file
// paragraph names only what this source's project configuration carries: MCP
// servers, never permission rules.
func TestRunQoderProjectFilesNoteOmitsPermissionRules(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureQoderHome(t, qoderBrands[0])
	stubQoderRoots(t, fixture)

	dryOpts := fixture.options(t, true)
	plan, _, err := PlanQoder(ctx, fixture.brand.kind, dryOpts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Projects) != 1 {
		t.Fatalf("preview projects = %+v", plan.Projects)
	}
	if !strings.Contains(plan.Text(), "Qoder CN's MCP servers would be copied into a .forebrain folder") {
		t.Fatalf("preview notes:\n%s", plan.Text())
	}
	if strings.Contains(plan.Text(), "permission rules") {
		t.Fatalf("preview promises permission rules:\n%s", plan.Text())
	}

	opts := fixture.options(t, false)
	opts.Consolidate = func(context.Context, string) error { return nil }
	report, err := RunQoder(ctx, fixture.brand.kind, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report.Text(), "Qoder CN's MCP servers are copied into a .forebrain folder") {
		t.Fatalf("report notes:\n%s", report.Text())
	}
	if strings.Contains(report.Text(), "permission rules") {
		t.Fatalf("report promises permission rules:\n%s", report.Text())
	}
}

// TestRunQoderConsolidatesOnlyWhenNotesWritten checks the consolidation gate:
// the pass runs once for the notes a run wrote, and a rerun with nothing new
// says so instead of paying for it.
func TestRunQoderConsolidatesOnlyWhenNotesWritten(t *testing.T) {
	ctx := context.Background()
	fixture := buildFixtureQoderHome(t, qoderBrands[0])
	stubQoderRoots(t, fixture)
	opts := fixture.options(t, false)
	calls := 0
	opts.Consolidate = func(context.Context, string) error {
		calls++
		return nil
	}
	report, err := RunQoder(ctx, fixture.brand.kind, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || report.Consolidation != "consolidated" {
		t.Fatalf("first run consolidation = %q, calls = %d", report.Consolidation, calls)
	}
	for _, path := range []string{
		filepath.Join(fixture.root, "memory.md"),
		filepath.Join(fixture.root, "memory", "g.md"),
		filepath.Join(fixture.root, "projects", "Users-tmp-proj", "memory", "MEMORY.md"),
		filepath.Join(fixture.root, "AGENTS.md"),
	} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	// The store's rows are gone too: the database's content is emptied, which
	// leaves the bindings (and therefore no mirror files) in place.
	dropQoderMemoryRows(t, filepath.Join(fixture.root, "memories", "db", "memory.db"))
	second, err := RunQoder(ctx, fixture.brand.kind, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if second.Consolidation != "not run — no new notes" {
		t.Fatalf("second run consolidation = %q (%+v)", second.Consolidation, second.Memories)
	}
	if calls != 1 {
		t.Fatalf("consolidation ran %d times, want 1", calls)
	}
}

// dropQoderMemoryRows empties the fixture's long-term memory table.
func dropQoderMemoryRows(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`DELETE FROM long_term_memory`); err != nil {
		t.Fatal(err)
	}
}
