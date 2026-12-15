package migrate

import (
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// fixtureQoderHome is a Qoder home built around the static fixtures: two
// encoded project directories with four transcripts (one in the index as
// deleted) and one subagent transcript, one edition's Electron data directory
// (a chat_sessions index with three live rows and one never prompted, plus the
// chat image assets), a memories/db/memory.db with the CN or the international
// column set, the four memory places, one user skill, one enabled plugin's
// skill (never a candidate), user and project MCP files, and one plan file.
type fixtureQoderHome struct {
	root    string // the edition's home
	appData string // the platform app-data root the fixtures hang off
	brand   qoderBrand
	project string // the working directory of sid-0001 and sid-0002
	other   string // the working directory of sid-0004
	outside string // a directory outside the home (the spill escape)
}

// qoderFixturePNG is a 1×1 PNG: the byte string an embedded chat image decodes
// to.
const qoderFixturePNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII="

func buildFixtureQoderHome(t *testing.T, brand qoderBrand) *fixtureQoderHome {
	t.Helper()
	root := filepath.Join(t.TempDir(), brand.configDir)
	copyTree(t, filepath.Join("testdata", "qoder"), root)
	project := filepath.Join(t.TempDir(), "qoder-proj")
	other := filepath.Join(t.TempDir(), "qoder-other")
	for _, dir := range []string{project, other} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A file outside the home that the transcript points a spilled output at:
	// the importer must not follow it.
	outside := filepath.Join(filepath.Dir(root), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside spill body that must not be inlined\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	replaceQoderPlaceholders(t, root, map[string]string{
		"__ROOT__":    escapeJSONPath(t, root),
		"__PROJ__":    escapeJSONPath(t, project),
		"__OTHER__":   escapeJSONPath(t, other),
		"__OUTSIDE__": escapeJSONPath(t, filepath.Dir(outside)),
	})
	// The project's own MCP files: the local one replaces the shared entry
	// whole, its disabled state included.
	writeQoderFile(t, filepath.Join(project, ".qoder", "settings.json"),
		`{"mcpServers":{"proj_a":{"type":"stdio","command":"/bin/proj-a"},"proj_b":{"type":"stdio","command":"/bin/proj-b"},"proj_c":{"type":"stdio","command":"/bin/proj-c","disabled":true}},"mcp":{"disabledProjectMcpServers":["proj_b"]}}`)
	writeQoderFile(t, filepath.Join(project, ".qoder", "settings.local.json"),
		`{"mcpServers":{"proj_c":{"type":"sse","url":"https://mcp.example.test/local"}}}`)

	appData := t.TempDir()
	userData := filepath.Join(appData, brand.appDataDir)
	if err := os.MkdirAll(userData, 0o755); err != nil {
		t.Fatal(err)
	}
	writeQoderIndex(t, filepath.Join(userData, "main.sqlite"), project)
	assetsDir := filepath.Join(userData, "chat-attachment-assets", "v1")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	png, err := base64.StdEncoding.DecodeString(qoderFixturePNG)
	if err != nil {
		t.Fatal(err)
	}
	// asset-3a is deliberately left out: its row exists and its file does not.
	for _, asset := range []string{"asset-1a", "asset-2a", "asset-3b"} {
		if err := os.WriteFile(filepath.Join(assetsDir, asset+".bin"), png, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeQoderMemoryDB(t, filepath.Join(root, "memories", "db", "memory.db"), brand, root, project)

	previousAppData := qoderAppDataOverride
	qoderAppDataOverride = appData
	t.Cleanup(func() { qoderAppDataOverride = previousAppData })
	return &fixtureQoderHome{
		root: root, appData: appData, brand: brand,
		project: project, other: other, outside: filepath.Dir(outside),
	}
}

// stubQoderRoots points both editions' discovery at the fixture, so a test that
// only names one edition does not pick up the other's real home.
func stubQoderRoots(t *testing.T, fixture *fixtureQoderHome) {
	t.Helper()
	previous := map[Kind]string{}
	for _, brand := range qoderBrands {
		previous[brand.kind] = qoderRootOverrides[brand.kind]
	}
	qoderRootOverrides[fixture.brand.kind] = fixture.root
	for _, brand := range qoderBrands {
		if brand.kind == fixture.brand.kind {
			continue
		}
		qoderRootOverrides[brand.kind] = ""
	}
	t.Cleanup(func() {
		for kind, root := range previous {
			if root == "" {
				delete(qoderRootOverrides, kind)
				continue
			}
			qoderRootOverrides[kind] = root
		}
	})
}

func writeQoderFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// replaceQoderPlaceholders rewrites the copied fixture: the static tree carries
// placeholders where a test's temporary paths belong.
func replaceQoderPlaceholders(t *testing.T, root string, replacements map[string]string) {
	t.Helper()
	keys := make([]string, 0, len(replacements))
	for key := range replacements {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		fixed := string(body)
		for _, key := range keys {
			fixed = strings.ReplaceAll(fixed, key, replacements[key])
		}
		if fixed == string(body) {
			return nil
		}
		return os.WriteFile(path, []byte(fixed), 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// writeQoderIndex creates main.sqlite's three tables and the fixture's rows.
func writeQoderIndex(t *testing.T, path, project string) {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range []string{
		`CREATE TABLE chat_sessions (
  session_id TEXT PRIMARY KEY,
  session_kind TEXT NOT NULL DEFAULT 'standard',
  owner_session_id TEXT,
  title TEXT NOT NULL,
  cwd TEXT NOT NULL,
  model TEXT,
  permission_mode TEXT,
  git_branch TEXT,
  workspace_id TEXT,
  extra_json TEXT NOT NULL DEFAULT '{}',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  archived INTEGER NOT NULL DEFAULT 0,
  deleted_at INTEGER
)`,
		`CREATE TABLE chat_attachment_assets (
  asset_id TEXT PRIMARY KEY,
  file_name TEXT NOT NULL,
  mime_type TEXT NOT NULL,
  byte_length INTEGER NOT NULL CHECK (byte_length > 0),
  created_at INTEGER NOT NULL,
  last_used_run TEXT
)`,
		`CREATE TABLE chat_message_attachment_assets (
  session_id TEXT NOT NULL,
  message_id TEXT NOT NULL,
  attachment_id TEXT NOT NULL,
  asset_id TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (session_id, message_id, attachment_id)
)`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	sessions := []struct {
		id, cwd, title string
		created        int64
		deleted        sql.NullInt64
	}{
		{"sid-0001", project, "audit the repo", 1700000000000, sql.NullInt64{}},
		{"sid-0002", project, "fix the subagent view", 1700000010000, sql.NullInt64{}},
		{"sid-0003", project, "a conversation the product deleted", 1700000020000, sql.NullInt64{Int64: 1700000030000, Valid: true}},
		{"sid-0009", project, "opened but never prompted", 1700000040000, sql.NullInt64{}},
	}
	for _, row := range sessions {
		if _, err := db.Exec(`INSERT INTO chat_sessions (session_id, title, cwd, created_at, updated_at, deleted_at) VALUES (?,?,?,?,?,?)`,
			row.id, row.title, row.cwd, row.created, row.created+20000, row.deleted); err != nil {
			t.Fatal(err)
		}
	}
	assets := []struct {
		id, mime string
		created  int64
	}{
		{"asset-1a", "image/png", 100},
		{"asset-2a", "image/png", 200},
		// The missing file is the earlier of img-3's two assets, so the order
		// assertion below also proves the created_at sort is applied.
		{"asset-3a", "image/png", 300},
		{"asset-3b", "image/png", 310},
	}
	for _, asset := range assets {
		if _, err := db.Exec(`INSERT INTO chat_attachment_assets (asset_id, file_name, mime_type, byte_length, created_at) VALUES (?,?,?,?,?)`,
			asset.id, asset.id+".png", asset.mime, 67, asset.created); err != nil {
			t.Fatal(err)
		}
	}
	mapping := []struct {
		message, attachment, asset string
		created                    int64
	}{
		{"img-1", "att-1", "asset-1a", 100},
		// Two image blocks, one asset: the counts disagree, so nothing is
		// embedded for that message.
		{"img-2", "att-2a", "asset-2a", 200},
		// Two blocks, two assets, the first of them without a file on disk:
		// the paired block is skipped and the other one is embedded.
		{"img-3", "att-3a", "asset-3a", 300},
		{"img-3", "att-3b", "asset-3b", 310},
	}
	for _, row := range mapping {
		if _, err := db.Exec(`INSERT INTO chat_message_attachment_assets (session_id, message_id, attachment_id, asset_id, created_at) VALUES (?,?,?,?,?)`,
			"sid-0001", row.message, row.attachment, row.asset, row.created); err != nil {
			t.Fatal(err)
		}
	}
}

// writeQoderMemoryDB creates memories/db/memory.db with the fixture's scopes,
// bindings and long-term rows. The column set is the edition's own: the CN
// store carries file_name and hash, the international one does not.
func writeQoderMemoryDB(t *testing.T, path string, brand qoderBrand, root, project string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	columns := `id TEXT PRIMARY KEY,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  title TEXT NOT NULL DEFAULT '',
  content TEXT NOT NULL,
  keywords TEXT DEFAULT '',
  category TEXT DEFAULT '',
  source TEXT DEFAULT 'auto',
  scope TEXT NOT NULL DEFAULT '',
  status TEXT DEFAULT 'active',
  quality_score REAL DEFAULT 3.0,
  usage_scenario TEXT DEFAULT '[]',
  timeliness TEXT DEFAULT 'CAN_FORGET',
  timeliness_time INTEGER DEFAULT 0,
  retention_score REAL DEFAULT 1.0,
  forget_count INTEGER DEFAULT 0,
  content_updated_at INTEGER DEFAULT 0`
	if brand.kind == KindQoderCN {
		columns += `,
  file_name TEXT NOT NULL DEFAULT '',
  hash TEXT DEFAULT ''`
	}
	for _, statement := range []string{
		`CREATE TABLE long_term_memory (` + columns + `)`,
		`CREATE TABLE memory_anchor (
  anchor_id TEXT NOT NULL PRIMARY KEY,
  type TEXT NOT NULL CHECK (type IN ('AGENT', 'DIR', 'URL', 'GROUP_CHAT', 'DISCUSSION', 'MEETING')),
  value TEXT NOT NULL CHECK (length(trim(value)) > 0),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  UNIQUE (type, value)
)`,
		`CREATE TABLE memory_scope_binding (
  agent_id TEXT NOT NULL,
  anchor_id TEXT NOT NULL,
  scope TEXT NOT NULL UNIQUE,
  mirror_path TEXT,
  read_enabled INTEGER NOT NULL DEFAULT 1,
  write_enabled INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (agent_id, anchor_id)
)`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []struct{ id, kind, value string }{
		{"anchor-agent", "AGENT", "QODER"},
		{"anchor-dir", "DIR", project},
		{"anchor-url", "URL", "https://git.example.test/repo"},
	} {
		if _, err := db.Exec(`INSERT INTO memory_anchor (anchor_id, type, value, created_at, updated_at) VALUES (?,?,?,?,?)`,
			row.id, row.kind, row.value, 1796900000, 1796900000); err != nil {
			t.Fatal(err)
		}
	}
	bindings := []struct {
		anchor, scope string
		mirror        sql.NullString
	}{
		// The agent's own scope mirrors <root>/memory, which also holds the
		// fixture's g.md.
		{"anchor-agent", "scope-agent", sql.NullString{String: filepath.Join(root, "memory"), Valid: true}},
		// The project's scope mirrors the same directory the project's own
		// memory files live in, so the path appears once.
		{"anchor-dir", "scope-dir", sql.NullString{String: filepath.Join(root, "projects", "Users-tmp-proj", "memory"), Valid: true}},
		{"anchor-url", "scope-url", sql.NullString{}},
	}
	for _, row := range bindings {
		if _, err := db.Exec(`INSERT INTO memory_scope_binding (agent_id, anchor_id, scope, mirror_path, read_enabled, write_enabled, created_at, updated_at) VALUES (?,?,?,?,1,1,?,?)`,
			"QODER", row.anchor, row.scope, row.mirror, 1796900000, 1796900000); err != nil {
			t.Fatal(err)
		}
	}
	rows := []struct {
		id, title, content, scope, status, fileName string
		updated                                     int64
	}{
		{"m1", "Agent memory", "Remembered for the fixture.", "scope-agent", "active", "", 1796900001},
		{"m2", "User memory", "Also remembered.", "user", "active", "", 1796900002},
		{"m3", "Project memory row", "Bound to the project.", "scope-dir", "active", "", 1796900003},
		{"m4", "Unbound path row", "Scoped by a path the store never bound.", project, "active", "", 1796900004},
		{"m5", "Archived note", "The product archived this one.", "user", "archived", "", 1796900005},
		{"m6", "Mirrored note", "Already a file in the mirror directory.", "scope-agent", "active", "g.md", 1796900006},
	}
	for _, row := range rows {
		if brand.kind == KindQoderCN {
			if _, err := db.Exec(`INSERT INTO long_term_memory (id, created_at, updated_at, title, content, scope, status, file_name) VALUES (?,?,?,?,?,?,?,?)`,
				row.id, 1796900000, row.updated, row.title, row.content, row.scope, row.status, row.fileName); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if row.fileName != "" {
			// The international store has no file_name column, so a mirrored
			// row cannot exist there.
			continue
		}
		if _, err := db.Exec(`INSERT INTO long_term_memory (id, created_at, updated_at, title, content, scope, status) VALUES (?,?,?,?,?,?,?)`,
			row.id, 1796900000, row.updated, row.title, row.content, row.scope, row.status); err != nil {
			t.Fatal(err)
		}
	}
}

// TestQoderRootAtPrefersOverrideAndEnv pins the precedence both editions share:
// an explicit directory, then the test override, then the edition's environment
// variable, and an environment variable naming a directory that is not there
// resolves to nothing.
func TestQoderRootAtPrefersOverrideAndEnv(t *testing.T) {
	for _, brand := range qoderBrands {
		previous := qoderRootOverrides[brand.kind]
		t.Cleanup(func() {
			if previous == "" {
				delete(qoderRootOverrides, brand.kind)
				return
			}
			qoderRootOverrides[brand.kind] = previous
		})
		dir := t.TempDir()
		explicit := filepath.Join(dir, "explicit")
		override := filepath.Join(dir, "override")
		fromEnv := filepath.Join(dir, "env")
		for _, path := range []string{explicit, override, fromEnv} {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		delete(qoderRootOverrides, brand.kind)
		t.Setenv(brand.configDirEnv, fromEnv)
		if root := qoderRootAt(brand.kind, explicit); root != explicit {
			t.Fatalf("%s explicit root = %q", brand.display, root)
		}
		qoderRootOverrides[brand.kind] = override
		if root := qoderRootAt(brand.kind, ""); root != override {
			t.Fatalf("%s override root = %q", brand.display, root)
		}
		delete(qoderRootOverrides, brand.kind)
		if root := qoderRootAt(brand.kind, ""); root != fromEnv {
			t.Fatalf("%s env root = %q", brand.display, root)
		}
		t.Setenv(brand.configDirEnv, filepath.Join(dir, "missing"))
		if root := qoderRootAt(brand.kind, ""); root != "" {
			t.Fatalf("%s missing env root = %q, want empty", brand.display, root)
		}
	}
}

// TestValidateSourceRootQoder checks both editions' home markers and the name
// the refusal carries.
func TestValidateSourceRootQoder(t *testing.T) {
	dir := t.TempDir()
	for _, brand := range qoderBrands {
		home := filepath.Join(dir, brand.label)
		if err := os.MkdirAll(filepath.Join(home, "projects"), 0o755); err != nil {
			t.Fatal(err)
		}
		if root, err := ValidateSourceRoot(brand.kind, home); err != nil || root != home {
			t.Fatalf("%s root = %q err = %v", brand.display, root, err)
		}
		empty := filepath.Join(dir, brand.label+"-empty")
		if err := os.MkdirAll(empty, 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := ValidateSourceRoot(brand.kind, empty)
		want := "holds none of the markers of a " + brand.display + " install"
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s markerless home = %v", brand.display, err)
		}
	}
}

// TestSourceRootPromptQoder pins the picker's question for both editions: the
// label names the environment variable and the prefill is the default
// directory.
func TestSourceRootPromptQoder(t *testing.T) {
	for _, brand := range qoderBrands {
		t.Setenv(brand.configDirEnv, "")
		label, def := SourceRootPrompt(brand.kind)
		if !strings.Contains(label, brand.display+" home") || !strings.Contains(label, brand.configDirEnv) {
			t.Fatalf("%s label = %q", brand.display, label)
		}
		if strings.TrimSpace(def) == "" || def != DefaultSourceRoot(brand.kind) {
			t.Fatalf("%s default = %q", brand.display, def)
		}
	}
}

// TestQoderEditionsAppearInPickerOrder pins the picker's five rows and their
// order once every source is installed: the two Qoder editions come last, after
// the three sources that were there before them.
func TestQoderEditionsAppearInPickerOrder(t *testing.T) {
	dir := t.TempDir()
	previousClaude, previousCodex, previousWorkBuddy := claudeRootOverride, codexRootOverride, workbuddyRootOverride
	claudeRootOverride, codexRootOverride, workbuddyRootOverride = "", "", ""
	t.Cleanup(func() {
		claudeRootOverride, codexRootOverride, workbuddyRootOverride = previousClaude, previousCodex, previousWorkBuddy
	})
	fixture := buildFixtureQoderHome(t, qoderBrands[0])
	others := map[string]string{
		"CLAUDE_HOME":          filepath.Join(dir, "no-claude"),
		"CODEX_HOME":           filepath.Join(dir, "no-codex"),
		"WORKBUDDY_CONFIG_DIR": filepath.Join(dir, "no-workbuddy"),
		"QODERCN_CONFIG_DIR":   filepath.Join(dir, "no-qoder-cn"),
		"QODER_CONFIG_DIR":     filepath.Join(dir, "no-qoder"),
	}
	roots := map[string]string{}
	for name, missing := range others {
		t.Setenv(name, missing)
		roots[name] = filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Join(roots[name], "projects"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	sources := DetectSources(roots["CLAUDE_HOME"], roots["CODEX_HOME"], roots["WORKBUDDY_CONFIG_DIR"], fixture.root, roots["QODER_CONFIG_DIR"], filepath.Join(t.TempDir(), "no-zcode"))
	if len(sources) != 5 {
		t.Fatalf("sources = %+v", sources)
	}
	want := []Kind{KindClaude, KindCodex, KindWorkBuddy, KindQoderCN, KindQoder}
	for i, kind := range want {
		if sources[i].Kind != kind {
			t.Fatalf("row %d = %s, want %s", i, sources[i].Kind, kind)
		}
	}
	if sources[3].Title != "Qoder CN" || sources[4].Title != "Qoder" {
		t.Fatalf("qoder titles = %q / %q", sources[3].Title, sources[4].Title)
	}
}

// TestDiscoverQoderReadsIndexImagesAndUserLevelConfig pins the discovery: the
// Electron index (titles, cwds, the deleted row), the message-to-image mapping
// in created_at order with a missing file left out, the user-level MCP entries
// and their disabled state, the project's own files with the local one
// replacing the shared entry whole, the user's own skill only, the plan file,
// the user instruction file, and the four memory places de-duplicated by path.
func TestDiscoverQoderReadsIndexImagesAndUserLevelConfig(t *testing.T) {
	for _, brand := range qoderBrands {
		t.Run(brand.label, func(t *testing.T) {
			fixture := buildFixtureQoderHome(t, brand)
			stubQoderRoots(t, fixture)
			data, err := discoverQoder(brand, fixture.root)
			if err != nil {
				t.Fatal(err)
			}
			if len(data.Index) != 4 {
				t.Fatalf("index rows = %d", len(data.Index))
			}
			row := data.Index["sid-0001"]
			if row.Title != "audit the repo" || row.Cwd != fixture.project || row.CreatedAt == 0 || row.UpdatedAt == 0 {
				t.Fatalf("sid-0001 row = %+v", row)
			}
			if !data.Index["sid-0003"].Deleted {
				t.Fatal("sid-0003 is not marked deleted")
			}
			if data.Index["sid-0001"].Deleted || data.Index["sid-0002"].Deleted {
				t.Fatal("a live row is marked deleted")
			}

			if got := len(data.Images["img-1"]); got != 1 || data.Images["img-1"][0].Path == "" || data.Images["img-1"][0].MIME != "image/png" {
				t.Fatalf("img-1 images = %+v", data.Images["img-1"])
			}
			if len(data.Images["img-2"]) != 1 {
				t.Fatalf("img-2 images = %+v", data.Images["img-2"])
			}
			three := data.Images["img-3"]
			if len(three) != 2 {
				t.Fatalf("img-3 images = %+v", three)
			}
			if three[0].Path != "" {
				t.Fatalf("img-3 order = %+v, want the missing file first", three)
			}
			if three[1].Path == "" || !strings.HasSuffix(three[1].Path, "asset-3b.bin") {
				t.Fatalf("img-3 order = %+v", three)
			}
			if len(data.ProjectRoots) == 0 || data.ProjectRoots[filepath.Join(fixture.root, "projects", "Users-tmp-proj")] != fixture.project {
				t.Fatalf("project roots = %+v", data.ProjectRoots)
			}

			if len(data.UserMCP) != 3 || !data.UserMCPDisabled["qoder_off"] {
				t.Fatalf("user MCP = %+v disabled %+v", data.UserMCP, data.UserMCPDisabled)
			}
			if data.UserMCPDisabled["qoder_echo"] || data.UserMCPDisabled["qoder_remote"] {
				t.Fatalf("an enabled entry is marked disabled: %+v", data.UserMCPDisabled)
			}
			projectServers := data.ProjectMCP[fixture.project]
			if len(projectServers) != 3 {
				t.Fatalf("project MCP = %+v", projectServers)
			}
			if projectServers["proj_c"].Type != "sse" || projectServers["proj_c"].URL == "" {
				t.Fatalf("proj_c = %+v, want the local file's entry", projectServers["proj_c"])
			}
			if !data.ProjectMCPDisabled[fixture.project]["proj_b"] {
				t.Fatalf("proj_b disabled list missing: %+v", data.ProjectMCPDisabled)
			}
			if data.ProjectMCPDisabled[fixture.project]["proj_c"] {
				t.Fatal("the local file's entry kept the shared entry's disabled state")
			}

			if len(data.UserSkills) != 1 || data.UserSkills[0].Name != "qskill" {
				t.Fatalf("user skills = %+v", data.UserSkills)
			}
			if data.GlobalInstructionsPath != filepath.Join(fixture.root, "AGENTS.md") {
				t.Fatalf("global instructions = %q", data.GlobalInstructionsPath)
			}
			if len(data.Plans) != 1 || data.Plans[0].Name != "toasty-forging-babbage-Ab12Cd_E" {
				t.Fatalf("plans = %+v", data.Plans)
			}

			var labels []string
			scopes := map[string]memoryEntry{}
			for _, entry := range data.Memories {
				labels = append(labels, entry.Label)
				scopes[entry.Label] = entry
			}
			files := []string{"memory.md", "memory/g.md", "projects/Users-tmp-proj/memory/MEMORY.md"}
			for _, file := range files {
				entry, ok := scopes[file]
				if !ok {
					t.Fatalf("memory %q missing from %v", file, labels)
				}
				if entry.Path == "" {
					t.Fatalf("memory %q has no path", file)
				}
			}
			if entry := scopes["projects/Users-tmp-proj/memory/MEMORY.md"]; entry.Scope != "project" || entry.ProjectRoot != fixture.project {
				t.Fatalf("project memory scope = %+v", entry)
			}
			if entry := scopes["memory/g.md"]; entry.Scope != "global" {
				t.Fatalf("mirror memory scope = %+v", entry)
			}
			// Four store rows survive: the archived one and the one the
			// mirror directory already holds as a file are not candidates.
			wantRows := map[string]string{
				"memory.db Agent memory":       "global",
				"memory.db User memory":        "global",
				"memory.db Project memory row": "project",
				"memory.db Unbound path row":   "project",
			}
			rows := 0
			for label, entry := range scopes {
				if !strings.HasPrefix(label, "memory.db ") {
					continue
				}
				rows++
				if want := wantRows[label]; want == "" || entry.Scope != want {
					t.Fatalf("store row %q = %+v", label, entry)
				}
				if !strings.Contains(entry.Body, "origin: "+brand.label+" memory") {
					t.Fatalf("store row %q body = %q", label, entry.Body)
				}
			}
			if rows != len(wantRows) {
				t.Fatalf("store rows = %d (%v), want %d", rows, labels, len(wantRows))
			}
			// Three files plus four store rows: a directory reached twice is
			// one entry, and neither the archived row nor the mirrored one is
			// listed.
			if len(data.Memories) != 7 {
				t.Fatalf("memories = %d (%v)", len(data.Memories), labels)
			}
		})
	}
}

// TestQoderSourceCountsMatchesFixture pins the picker line's numbers: three live
// conversations (the deleted one is not a candidate), one subagent transcript,
// seven memories and six MCP entries.
func TestQoderSourceCountsMatchesFixture(t *testing.T) {
	for _, brand := range qoderBrands {
		t.Run(brand.label, func(t *testing.T) {
			fixture := buildFixtureQoderHome(t, brand)
			stubQoderRoots(t, fixture)
			counts, err := qoderSourceCountsAt(brand, fixture.root)
			if err != nil {
				t.Fatal(err)
			}
			if counts.Sessions != 3 || counts.Subagents != 1 || counts.Memories != 7 || counts.MCPServers != 6 || counts.HistoryLines != 0 {
				t.Fatalf("%s counts = %+v", brand.display, counts)
			}
		})
	}
}
