package migrate

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/testutil"
)

// fixtureZCodeHome is a ZCode home built from scratch: a session database with
// nine conversations (one of them running, with a child of its own), the
// memory directories of two projects and one unknown project, the user's own
// skills, a bundled and two external plugins, the user-level and project-level
// MCP files, two plan files and the user instruction file.
type fixtureZCodeHome struct {
	root    string // the ZCode home
	home    string // a fake home directory, so ~/.agents lookups stay in the test
	proj    string // the working directory of the first conversation
	other   string // the working directory of the second conversation
	dbPath  string // the session database
	picture string
	spill   string
}

// zcodePNG is a one-pixel PNG: the bytes the fixture's images carry.
var zcodePNG = []byte{
	0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d,
	'I', 'H', 'D', 'R', 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89, 0x00, 0x00, 0x00,
	0x0a, 'I', 'D', 'A', 'T', 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00, 0x00, 0x00, 0x00, 'I',
	'E', 'N', 'D', 0xae, 0x42, 0x60, 0x82,
}

// buildFixtureZCodeHome assembles the home the ZCode tests import from.
func buildFixtureZCodeHome(t *testing.T) *fixtureZCodeHome {
	t.Helper()
	tmp := t.TempDir()
	f := &fixtureZCodeHome{
		root:    filepath.Join(tmp, "zcode-home"),
		home:    filepath.Join(tmp, "home"),
		proj:    filepath.Join(tmp, "proj"),
		other:   filepath.Join(tmp, "other"),
		dbPath:  filepath.Join(tmp, "zcode-home", "cli", "db", "db.sqlite"),
		picture: filepath.Join(tmp, "picture.png"),
		spill:   filepath.Join(tmp, "zcode-home", "cli", "exec", "sess-a", "call_1-stdout.log"),
	}
	for _, dir := range []string{f.root, f.home, f.proj, f.other, filepath.Dir(f.dbPath)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(f.picture, zcodePNG, 0o644); err != nil {
		t.Fatal(err)
	}
	// The spilled output of the Bash call: sixty lines under the data root.
	spill := strings.Builder{}
	for i := 0; i < 60; i++ {
		spill.WriteString("line ")
		spill.WriteString(strings.Repeat("x", 10))
		spill.WriteString("\n")
	}
	write(f.spill, spill.String())

	// The user's own skills, and the extra root the configuration names.
	write(filepath.Join(f.root, "skills", "zskill", "SKILL.md"),
		"---\nname: zskill\ndescription: the user's own ZCode skill\n---\n\nDo the ZCode thing.\n")
	write(filepath.Join(f.root, "extra-skills", "xskill", "SKILL.md"),
		"---\nname: xskill\ndescription: a skill from an extra root\n---\n\nDo the extra thing.\n")

	// The configuration: the user-level MCP servers, the plugin switches and
	// the extra skill root.
	write(filepath.Join(f.root, "cli", "config.json"), `{
  "mcp": {"servers": {
    "z_stdio": {"type": "stdio", "command": "/bin/echo", "args": ["hi"], "env": {"A": "1"}, "cwd": "/tmp"},
    "z_http": {"type": "http", "url": "https://example.test/mcp", "headers": {"X-A": "1"}},
    "z_off": {"type": "stdio", "command": "/bin/off", "enabled": false}
  }},
  "plugins": {"enabledPlugins": {"p1@ext-mk": true, "github@zcode-plugins-official": true}},
  "skills": {"roots": ["`+filepath.ToSlash(f.root)+`/extra-skills"]}
}`)

	// The plugins: a bundled one, an enabled external one whose MCP entries
	// live in a .mcp.json, an enabled one whose MCP entries live in its
	// manifest, and one that was never enabled.
	write(filepath.Join(f.root, "cli", "plugins", "marketplaces", zcodeBundledMarketplace, "bundled-marketplace.json"),
		`{"manifest": {"plugins": [{"name": "docx"}, {"name": "pdf"}]}}`)
	write(filepath.Join(f.root, "cli", "plugins", "cache", zcodeBundledMarketplace, "docx", "9.0.0", "skills", "s9", "SKILL.md"),
		"---\nname: s9\ndescription: a bundled plugin's skill\n---\n\nNever imported.\n")
	write(filepath.Join(f.root, "cli", "plugins", "cache", zcodeBundledMarketplace, "github", "0.1.4", "skills", "gh", "SKILL.md"),
		"---\nname: gh\ndescription: an enabled plugin's skill\n---\n\nDo the GitHub thing.\n")
	write(filepath.Join(f.root, "cli", "plugins", "cache", zcodeBundledMarketplace, "github", "0.1.4", ".zcode-plugin", "plugin.json"),
		`{"name": "github", "mcpServers": {"gh_server": {"type": "stdio", "command": "gh"}}}`)
	write(filepath.Join(f.root, "cli", "plugins", "cache", "ext-mk", "p1", "1.0.0", ".mcp.json"),
		`{"mcpServers": {
  "p1_server": {"type": "stdio", "command": "${CLAUDE_PLUGIN_ROOT}/bin/run", "args": ["--root", "${CLAUDE_PLUGIN_ROOT}"], "env": {"PLUGIN_ROOT": "${CLAUDE_PLUGIN_ROOT}", "PLUGIN_DATA": "${CLAUDE_PLUGIN_DATA}"}},
  "p1_proj": {"type": "stdio", "command": "${CLAUDE_PROJECT_DIR}/bin/run"}
}}`)
	write(filepath.Join(f.root, "cli", "plugins", "cache", "ext-mk", "p1", "1.0.0", "skills", "s1", "SKILL.md"),
		"---\nname: s1\ndescription: the external plugin's skill\n---\n\nDo the plugin thing.\n")
	write(filepath.Join(f.root, "cli", "plugins", "cache", "ext-mk", "p2", "1.1.0", "skills", "s2", "SKILL.md"),
		"---\nname: s2\ndescription: a plugin that was never enabled\n---\n\nNever imported.\n")

	// The memories: one project, another project, and a project whose path
	// is not on the machine any more.
	write(filepath.Join(f.root, "cli", "memories", "projects", "proj-"+zcodeProjectHash(f.proj), "memory", "MEMORY.md"),
		"# Index\n\n- [note.md](note.md)\n")
	write(filepath.Join(f.root, "cli", "memories", "projects", "proj-"+zcodeProjectHash(f.proj), "memory", "note.md"),
		"---\nname: note\ndescription: the first project's note\n---\n\nKeep the button blue.\n")
	write(filepath.Join(f.root, "cli", "memories", "projects", "other-"+zcodeProjectHash(f.other), "memory", "n.md"),
		"---\nname: n\ndescription: the second project's note\n---\n\nThe other project remembers this.\n")
	write(filepath.Join(f.root, "cli", "memories", "projects", "unknown-0123456789abcdef", "memory", "x.md"),
		"---\nname: x\ndescription: a note of a project that is gone\n---\n\nNobody knows this project.\n")

	// The project's own files: MCP servers, a plan file, and the shared
	// agents file the second project falls back to.
	write(filepath.Join(f.proj, ".zcode", "config.json"),
		`{"mcp": {"servers": {"z_proj": {"type": "stdio", "command": "/bin/proj-tool"}}}}`)
	write(filepath.Join(f.other, ".agents", "mcp.json"),
		`{"mcpServers": {"z_agents": {"type": "stdio", "command": "/bin/agents-tool"}}}`)
	write(filepath.Join(f.proj, ".zcode", "plans", "plan-sess-a.md"), "# Plan\n\nDo the work in three steps.\n")
	write(filepath.Join(f.other, ".zcode", "plans", "plan-sess-zz.md"), "# Plan\n\nA plan of a conversation that is not here.\n")

	write(filepath.Join(f.root, "AGENTS.md"), "# User instructions\n\nPrefer root-cause fixes.\n")

	// The artifact of the first image: a data URL in a file whose name
	// carries the artifact id.
	write(filepath.Join(f.root, "cli", "artifacts", "sess-a", "attachment-1-tool-result-art-1.txt"),
		"data:image/png;base64,"+base64.StdEncoding.EncodeToString(zcodePNG))

	writeZCodeSessionDB(t, f)
	return f
}

// writeZCodeSessionDB creates the seven tables the product's library holds
// and fills them with the fixture's conversations.
func writeZCodeSessionDB(t *testing.T, f *fixtureZCodeHome) {
	t.Helper()
	db, err := sql.Open("sqlite3", f.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	statements := []string{
		`CREATE TABLE session (
  id TEXT PRIMARY KEY,
  project_id TEXT,
  parent_id TEXT,
  directory TEXT NOT NULL,
  title TEXT NOT NULL,
  title_source TEXT,
  task_type TEXT DEFAULT 'interactive',
  time_created INTEGER,
  time_updated INTEGER,
  time_archived INTEGER,
  time_deleted INTEGER,
  permission TEXT,
  version INTEGER
)`,
		`CREATE TABLE message (
  id TEXT PRIMARY KEY,
  session_id TEXT,
  time_created INTEGER,
  time_updated INTEGER,
  data TEXT,
  sequence INTEGER
)`,
		`CREATE TABLE part (
  id TEXT PRIMARY KEY,
  message_id TEXT,
  session_id TEXT,
  time_created INTEGER,
  time_updated INTEGER,
  data TEXT,
  sequence INTEGER
)`,
		`CREATE TABLE input_history (
  id TEXT PRIMARY KEY,
  project_id TEXT,
  session_id TEXT,
  text TEXT NOT NULL,
  kind TEXT,
  time_created INTEGER,
  attachments TEXT
)`,
		`CREATE TABLE session_purge (session_id TEXT PRIMARY KEY, state TEXT, time_created INTEGER)`,
		`CREATE TABLE turn_usage (session_id TEXT, turn_id TEXT, status TEXT)`,
		`CREATE TABLE session_runtime_presence (session_id TEXT, owner_id TEXT, process_id TEXT)`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	type sessionRow struct {
		id, parent, directory, title, taskType string
		created, updated                       int64
		deleted                                sql.NullInt64
	}
	sessions := []sessionRow{
		{"sess-a", "", f.proj, "修复面板布局", "interactive", 1700000000000, 1700000060000, sql.NullInt64{}},
		{"sess-b", "", f.other, "第二个会话", "interactive", 1700000010000, 1700000020000, sql.NullInt64{}},
		{"sess-c", "", f.proj, "已删除", "interactive", 1700000030000, 1700000030000, sql.NullInt64{Int64: 1700000090000, Valid: true}},
		{"sess-d", "sess-a", f.proj, "You are the executor of the plan.", "subagent_child", 1700000040000, 1700000045000, sql.NullInt64{}},
		{"sess-e", "sess-a", f.proj, "Selection side chat", "selection_side_chat", 1700000050000, 1700000055000, sql.NullInt64{}},
		{"sess-f", "", f.proj, "已清理", "interactive", 1700000060000, 1700000060000, sql.NullInt64{}},
		{"sess-empty", "", f.proj, "空会话", "interactive", 1700000070000, 1700000070000, sql.NullInt64{}},
		{"sess-run", "", f.proj, "正在跑", "interactive", 1700000080000, 1700000085000, sql.NullInt64{}},
		{"sess-run-child", "sess-run", f.proj, "子代理的转录", "subagent_child", 1700000086000, 1700000086000, sql.NullInt64{}},
		// A child of a conversation the product no longer holds: it stands
		// on its own.
		{"sess-orphan", "sess-gone", f.other, "父会话已删", "subagent_child", 1700000090000, 1700000090000, sql.NullInt64{}},
	}
	for _, row := range sessions {
		if _, err := db.Exec(`INSERT INTO session (id, project_id, parent_id, directory, title, title_source, task_type, time_created, time_updated, time_deleted) VALUES (?,?,?,?,?,?,?,?,?,?)`,
			row.id, "proj-1", row.parent, row.directory, row.title, "first_input", row.taskType, row.created, row.updated, row.deleted); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO session_purge (session_id, state, time_created) VALUES (?,?,?)`,
		"sess-f", "deleted", 1700000090000); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO turn_usage (session_id, turn_id, status) VALUES (?,?,?)`,
		"sess-run", "turn-1", "running"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO session_runtime_presence (session_id, owner_id, process_id) VALUES (?,?,?)`,
		"sess-run-child", "owner-1", 4242); err != nil {
		t.Fatal(err)
	}

	// The input history: two prompts, one steer, one blank line.
	history := []struct {
		text string
		kind string
		at   int64
	}{
		{"第一条输入", "prompt", 1700000100000},
		{"第二条输入", "prompt", 1700000101000},
		{"第三条输入", "steered_input", 1700000102000},
		{"   ", "prompt", 1700000103000},
	}
	for i, entry := range history {
		if _, err := db.Exec(`INSERT INTO input_history (id, project_id, session_id, text, kind, time_created) VALUES (?,?,?,?,?,?)`,
			"ih-"+string(rune('a'+i)), "proj-1", "sess-a", entry.text, entry.kind, entry.at); err != nil {
			t.Fatal(err)
		}
	}
	writeZCodeSessionAMessages(t, db, f)
	writeZCodeShortSession(t, db, "sess-b", f.other, "第二个会话的提示")
	writeZCodeSummaryOnlyCompaction(t, db, "sess-b")
	writeZCodeShortSession(t, db, "sess-c", f.proj, "已删除会话的提示")
	writeZCodeShortSession(t, db, "sess-f", f.proj, "已清理会话的提示")
	writeZCodeShortSession(t, db, "sess-run", f.proj, "正在跑的提示")
	writeZCodeShortSession(t, db, "sess-run-child", f.proj, "子代理的提示")
	writeZCodeSubagentSession(t, db, "sess-d", f.proj, "子代理的提示", "子代理的答复")
	writeZCodeUserOnlySession(t, db, "sess-orphan", "父会话已删的转录")
	writeZCodeSelectionSession(t, db, "sess-e", f.proj)
}

// writeZCodeSessionAMessages writes the first conversation: a user turn with
// two images, an assistant turn with a reasoning, two tool calls and two step
// markers, a model-only system reminder, a cancelled assistant reply, two
// timeline events, a compaction, and the turn that follows it.
func writeZCodeSessionAMessages(t *testing.T, db *sql.DB, f *fixtureZCodeHome) {
	t.Helper()
	spillPreview := "<persisted-output>\nOutput too large (12.3 KB). Full output saved to: " +
		f.spill + "\n\nPreview…"
	type messageSpec struct {
		id      string
		created int64
		data    map[string]any
		parts   []map[string]any
	}
	messages := []messageSpec{
		{
			id: "msg-a1", created: 1700000001000,
			data: map[string]any{
				"role": "user",
				"time": map[string]any{"created": 1700000001000},
				"semantics": map[string]any{
					"origin": "real_user", "kind": "user_prompt",
					"uiVisibility": "visible", "providerVisibility": "visible", "transcriptVisibility": "visible",
				},
				"contextSnapshot": map[string]any{
					"envInfo": map[string]any{"cwd": f.proj, "gitBranch": "dev"},
				},
			},
			parts: []map[string]any{
				{"type": "text", "text": "把这个按钮改成蓝色"},
				{"type": "file", "mime": "image/png", "url": "zcode-artifact://sess-a/art-1"},
				{"type": "file", "mime": "image/png", "url": "zcode-artifact://sess-a/art-missing",
					"source": map[string]any{"path": f.picture}},
			},
		},
		{
			id: "msg-a2", created: 1700000002000,
			data: map[string]any{
				"role":    "assistant",
				"time":    map[string]any{"created": 1700000002000, "completed": 1700000003500},
				"modelId": "GLM-5.3-Flash",
				"model":   map[string]any{"providerId": "zhipu", "modelId": "GLM-5.3-Flash"},
				"tokens": map[string]any{
					"total": 45, "input": 10, "output": 20, "reasoning": 5,
					"cache": map[string]any{"read": 7, "write": 3},
				},
				"path": map[string]any{"cwd": f.proj},
			},
			parts: []map[string]any{
				{"type": "reasoning", "text": "想想"},
				{"type": "text", "text": "好的"},
				{"type": "tool", "callID": "call_1", "tool": "Bash", "state": map[string]any{
					"status": "completed", "input": map[string]any{"command": "ls -la"},
					"output": spillPreview,
					"time":   map[string]any{"start": 1700000002100, "end": 1700000002500},
				}},
				{"type": "tool", "callID": "call_2", "tool": "Read", "state": map[string]any{
					"status": "error", "input": map[string]any{"path": "missing.txt"},
					"error": "ENOENT",
					"time":  map[string]any{"start": 1700000002600, "end": 1700000002700},
				}},
				{"type": "step-start"},
				{"type": "step-finish", "reason": "stop"},
			},
		},
		{
			id: "msg-a3", created: 1700000004000,
			data: map[string]any{
				"role":       "user",
				"time":       map[string]any{"created": 1700000004000},
				"synthetic":  true,
				"visibility": "model-only",
				"semantics": map[string]any{
					"origin": "system", "kind": "system_reminder",
					"uiVisibility": "hidden", "providerVisibility": "visible", "transcriptVisibility": "hidden",
				},
			},
			parts: []map[string]any{
				{"type": "text", "text": "<system-reminder>任务列表已更新</system-reminder>"},
			},
		},
		{
			id: "msg-a4", created: 1700000005000,
			data: map[string]any{
				"role":       "assistant",
				"time":       map[string]any{"created": 1700000005000},
				"visibility": "model-only",
				"error":      map[string]any{"message": "aborted"},
			},
			parts: []map[string]any{
				{"type": "text", "text": "半截"},
			},
		},
		{
			id: "msg-a5", created: 1700000006000,
			data: map[string]any{
				"role": "assistant",
				"time": map[string]any{"created": 1700000006000},
				"semantics": map[string]any{
					"origin": "agent_runtime", "kind": "timeline_event",
					"uiVisibility": "visible", "providerVisibility": "hidden", "transcriptVisibility": "hidden",
				},
			},
			parts: []map[string]any{
				{"type": "timeline", "timelineType": "goal_verification"},
			},
		},
		{
			id: "msg-a6", created: 1700000007000,
			data: map[string]any{
				"role": "assistant",
				"time": map[string]any{"created": 1700000007000},
				"semantics": map[string]any{
					"origin": "agent_runtime", "kind": "timeline_event",
					"uiVisibility": "visible", "providerVisibility": "hidden", "transcriptVisibility": "hidden",
				},
			},
			parts: []map[string]any{
				{"type": "compaction", "auto": true, "trigger": "auto", "phase": "start",
					"compactReason": "context_limit", "replace": true,
					"timelineStatus": "interrupted", "boundaryId": "bnd-1"},
			},
		},
		{
			id: "msg-a7", created: 1700000008000,
			data: map[string]any{
				"role":    "user",
				"time":    map[string]any{"created": 1700000008000},
				"summary": map[string]any{"title": "Summary", "body": "Summary…"},
				"semantics": map[string]any{
					"origin": "system", "kind": "compact_summary",
					"uiVisibility": "hidden", "providerVisibility": "visible", "transcriptVisibility": "hidden",
				},
			},
			parts: []map[string]any{
				{"type": "compaction", "auto": true, "trigger": "auto", "phase": "end",
					"compactReason": "context_limit", "replace": true,
					"timelineStatus": "completed", "boundaryId": "bnd-1", "summaryMessageId": "msg-a7",
					"compactBoundary": map[string]any{
						"boundaryId": "bnd-1",
						"preservedSegment": map[string]any{
							"anchorMessageId": "msg-a2",
							"headMessageId":   "msg-a2",
							"tailMessageId":   "msg-a3",
						},
					}},
			},
		},
		{
			id: "msg-a8", created: 1700000009000,
			data: map[string]any{
				"role": "user",
				"time": map[string]any{"created": 1700000009000},
				"semantics": map[string]any{
					"origin": "real_user", "kind": "user_prompt",
					"uiVisibility": "visible", "providerVisibility": "visible", "transcriptVisibility": "visible",
				},
			},
			parts: []map[string]any{
				{"type": "text", "text": "继续"},
			},
		},
		{
			id: "msg-a9", created: 1700000010000,
			data: map[string]any{
				"role":    "assistant",
				"time":    map[string]any{"created": 1700000010000},
				"modelId": "GLM-5.3-Flash",
			},
			parts: []map[string]any{
				{"type": "text", "text": "继续完成"},
				{"type": "tool", "callId": "call_3", "tool": "Bash", "state": map[string]any{
					"status": "running", "input": map[string]any{"command": "sleep 100"},
					"time": map[string]any{"start": 1700000010100},
				}},
			},
		},
	}
	sequence := 0
	for _, message := range messages {
		sequence++
		body, err := json.Marshal(message.data)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO message (id, session_id, time_created, time_updated, data, sequence) VALUES (?,?,?,?,?,?)`,
			message.id, "sess-a", message.created, message.created, string(body), sequence); err != nil {
			t.Fatal(err)
		}
		partSequence := 0
		for _, part := range message.parts {
			partSequence++
			partBody, err := json.Marshal(part)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`INSERT INTO part (id, message_id, session_id, time_created, time_updated, data, sequence) VALUES (?,?,?,?,?,?,?)`,
				message.id+"-p"+string(rune('a'+partSequence-1)), message.id, "sess-a",
				message.created, message.created, string(partBody), partSequence); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// writeZCodeShortSession writes a conversation with one user turn and one
// assistant reply.
func writeZCodeShortSession(t *testing.T, db *sql.DB, id, directory, prompt string) {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"role": "user",
		"time": map[string]any{"created": 1700000001000},
		"semantics": map[string]any{
			"origin": "real_user", "kind": "user_prompt",
			"uiVisibility": "visible", "providerVisibility": "visible", "transcriptVisibility": "visible",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO message (id, session_id, time_created, time_updated, data, sequence) VALUES (?,?,?,?,?,?)`,
		id+"-m1", id, 1700000001000, 1700000001000, string(body), 1); err != nil {
		t.Fatal(err)
	}
	part, err := json.Marshal(map[string]any{"type": "text", "text": prompt})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO part (id, message_id, session_id, time_created, time_updated, data, sequence) VALUES (?,?,?,?,?,?,?)`,
		id+"-m1-p1", id+"-m1", id, 1700000001000, 1700000001000, string(part), 1); err != nil {
		t.Fatal(err)
	}
	answer, err := json.Marshal(map[string]any{
		"role": "assistant",
		"time": map[string]any{"created": 1700000002000},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO message (id, session_id, time_created, time_updated, data, sequence) VALUES (?,?,?,?,?,?)`,
		id+"-m2", id, 1700000002000, 1700000002000, string(answer), 2); err != nil {
		t.Fatal(err)
	}
	reply, err := json.Marshal(map[string]any{"type": "text", "text": "答复"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO part (id, message_id, session_id, time_created, time_updated, data, sequence) VALUES (?,?,?,?,?,?,?)`,
		id+"-m2-p1", id+"-m2", id, 1700000002000, 1700000002000, string(reply), 1); err != nil {
		t.Fatal(err)
	}
}

// writeZCodeSubagentSession writes a child conversation: one user turn and
// one assistant reply.
func writeZCodeSubagentSession(t *testing.T, db *sql.DB, id, directory, prompt, answer string) {
	t.Helper()
	writeZCodeShortSession(t, db, id, directory, prompt)
}

// writeZCodeUserOnlySession writes a conversation with one user turn and
// nothing else.
func writeZCodeUserOnlySession(t *testing.T, db *sql.DB, id, prompt string) {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"role": "user",
		"time": map[string]any{"created": 1700000001000},
		"semantics": map[string]any{
			"origin": "real_user", "kind": "user_prompt",
			"uiVisibility": "visible", "providerVisibility": "visible", "transcriptVisibility": "visible",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO message (id, session_id, time_created, time_updated, data, sequence) VALUES (?,?,?,?,?,?)`,
		id+"-m1", id, 1700000001000, 1700000001000, string(body), 1); err != nil {
		t.Fatal(err)
	}
	part, err := json.Marshal(map[string]any{"type": "text", "text": prompt})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO part (id, message_id, session_id, time_created, time_updated, data, sequence) VALUES (?,?,?,?,?,?,?)`,
		id+"-m1-p1", id+"-m1", id, 1700000001000, 1700000001000, string(part), 1); err != nil {
		t.Fatal(err)
	}
}

// writeZCodeSummaryOnlyCompaction writes the compaction whose boundary names
// no preserved segment: the summary is there, the messages the product kept
// are not.
func writeZCodeSummaryOnlyCompaction(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"role": "user",
		"time": map[string]any{"created": 1700000005000},
		"summary": map[string]any{
			"title": "Summary",
			"body":  "只有摘要的压缩…",
		},
		"semantics": map[string]any{
			"origin": "system", "kind": "compact_summary",
			"uiVisibility": "hidden", "providerVisibility": "visible", "transcriptVisibility": "hidden",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO message (id, session_id, time_created, time_updated, data, sequence) VALUES (?,?,?,?,?,?)`,
		id+"-m3", id, 1700000005000, 1700000005000, string(body), 3); err != nil {
		t.Fatal(err)
	}
	part, err := json.Marshal(map[string]any{
		"type": "compaction", "auto": true, "trigger": "auto", "phase": "end",
		"compactReason": "context_limit", "replace": true,
		"timelineStatus": "completed", "boundaryId": "bnd-b1",
		"compactBoundary": map[string]any{"boundaryId": "bnd-b1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO part (id, message_id, session_id, time_created, time_updated, data, sequence) VALUES (?,?,?,?,?,?,?)`,
		id+"-m3-p1", id+"-m3", id, 1700000005000, 1700000005000, string(part), 1); err != nil {
		t.Fatal(err)
	}
}

// writeZCodeSelectionSession writes the side chat: a user turn whose file
// part points at an artifact that is not there and at no path.
func writeZCodeSelectionSession(t *testing.T, db *sql.DB, id, directory string) {
	t.Helper()
	writeZCodeShortSession(t, db, id, directory, "选区里的提问")
	body, err := json.Marshal(map[string]any{"type": "file", "mime": "image/png", "url": "zcode-artifact://sess-e/art-none"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO part (id, message_id, session_id, time_created, time_updated, data, sequence) VALUES (?,?,?,?,?,?,?)`,
		id+"-m1-p2", id+"-m1", id, 1700000001000, 1700000001000, string(body), 2); err != nil {
		t.Fatal(err)
	}
}

// TestZCodeRootAtPrefersOverrideAndEnv checks the resolution order: an
// explicit directory wins, then the test override, then $ZCODE_STORAGE_DIR,
// then ~/.zcode. An environment variable that names a directory that is not
// there resolves to nothing at all — it does not fall through to the default.
func TestZCodeRootAtPrefersOverrideAndEnv(t *testing.T) {
	dir := t.TempDir()
	explicit := filepath.Join(dir, "explicit")
	override := filepath.Join(dir, "override")
	env := filepath.Join(dir, "env")
	for _, path := range []string{explicit, override, env} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	previous := zcodeRootOverride
	t.Cleanup(func() { zcodeRootOverride = previous })

	zcodeRootOverride = override
	t.Setenv("ZCODE_STORAGE_DIR", env)
	if root := zcodeRootAt(explicit); root != explicit {
		t.Fatalf("explicit root = %q, want %q", root, explicit)
	}
	if root := zcodeRootAt(""); root != override {
		t.Fatalf("override root = %q, want %q", root, override)
	}
	zcodeRootOverride = ""
	if root := zcodeRootAt(""); root != env {
		t.Fatalf("environment root = %q, want %q", root, env)
	}
	t.Setenv("ZCODE_STORAGE_DIR", filepath.Join(dir, "missing"))
	if root := zcodeRootAt(""); root != "" {
		t.Fatalf("missing environment root = %q, want no root at all", root)
	}
	if root := zcodeRootAt(filepath.Join(dir, "missing")); root != "" {
		t.Fatalf("missing explicit root = %q, want no root at all", root)
	}
}

// TestValidateSourceRootZCode checks the markers of a ZCode home: a
// directory holding the session database is accepted, and an empty one is
// refused by the ZCode name.
func TestValidateSourceRootZCode(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "zcode-home")
	if err := os.MkdirAll(filepath.Join(home, "cli", "db"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "cli", "db", "db.sqlite"), []byte{}, 0o644); err != nil {
		t.Fatal(err)
	}
	if root, err := ValidateSourceRoot(KindZCode, home); err != nil || root != home {
		t.Fatalf("zcode root = %q err = %v", root, err)
	}
	empty := t.TempDir()
	_, err := ValidateSourceRoot(KindZCode, empty)
	if err == nil || !strings.Contains(err.Error(), "holds none of the markers of a ZCode install") {
		t.Fatalf("markerless zcode home = %v", err)
	}
}

// TestSourceRootPromptZCode pins the picker's question for the ZCode source:
// its label names the environment variable and its prefill is the default
// directory.
func TestSourceRootPromptZCode(t *testing.T) {
	t.Setenv("ZCODE_STORAGE_DIR", "")
	label, def := SourceRootPrompt(KindZCode)
	if !strings.Contains(label, "ZCode home") || !strings.Contains(label, "ZCODE_STORAGE_DIR") {
		t.Fatalf("label = %q", label)
	}
	if strings.TrimSpace(def) == "" || def != DefaultSourceRoot(KindZCode) {
		t.Fatalf("default = %q", def)
	}
}

// TestDiscoverZCodeReadsSessionsMemoriesPluginsAndMCP pins the discovery: the
// live conversations with messages, the deleted, purged and never-prompted
// ones left out, the running ones set aside, the memories of two projects
// and of a project that is not on the machine, the user's own skills and the
// enabled plugins' skills, the plugin MCP entries, the user-level and
// project-level servers, the plan files and the user instruction file.
func TestDiscoverZCodeReadsSessionsMemoriesPluginsAndMCP(t *testing.T) {
	fixture := buildFixtureZCodeHome(t)
	testutil.SetUserHome(t, fixture.home)
	data, err := discoverZCode(fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	defer data.close()

	var ids []string
	for _, session := range data.Sessions {
		ids = append(ids, session.ID)
	}
	want := []string{"sess-a", "sess-b", "sess-d", "sess-e", "sess-orphan"}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("sessions = %v, want %v", ids, want)
	}
	// A child of a conversation the product no longer holds stands on its
	// own: a parent that is never imported would leave a dangling link.
	orphan := data.Sessions[4]
	if orphan.ID != "sess-orphan" || orphan.ParentID != "" {
		t.Fatalf("orphan session = %+v", orphan)
	}
	if data.Sessions[0].Title != "修复面板布局" || data.Sessions[0].Directory != fixture.proj {
		t.Fatalf("first session = %+v", data.Sessions[0])
	}
	if data.Sessions[2].ParentID != "sess-a" || data.Sessions[2].TaskType != "subagent_child" {
		t.Fatalf("child session = %+v", data.Sessions[2])
	}
	if data.Sizes["sess-a"] == 0 || data.Sizes["sess-b"] == 0 {
		t.Fatalf("sizes = %+v", data.Sizes)
	}
	var running []string
	for _, session := range data.SkippedRunning {
		running = append(running, session.ID)
	}
	if strings.Join(running, ",") != "sess-run,sess-run-child" {
		t.Fatalf("skipped running = %v", running)
	}

	if len(data.History) != 3 || data.HistoryLines != 3 {
		t.Fatalf("history = %+v lines = %d", data.History, data.HistoryLines)
	}
	if data.History[0].Display != "第一条输入" {
		t.Fatalf("first history line = %q", data.History[0].Display)
	}

	if len(data.Memories) != 3 {
		t.Fatalf("memories = %+v", data.Memories)
	}
	byLabel := map[string]memoryEntry{}
	for _, memory := range data.Memories {
		byLabel[filepath.Base(memory.Path)] = memory
	}
	if _, ok := byLabel["MEMORY.md"]; ok {
		t.Fatalf("the memory index was imported: %+v", data.Memories)
	}
	if byLabel["note.md"].ProjectRoot != fixture.proj {
		t.Fatalf("note.md project = %q, want %q", byLabel["note.md"].ProjectRoot, fixture.proj)
	}
	if byLabel["n.md"].ProjectRoot != fixture.other {
		t.Fatalf("n.md project = %q, want %q", byLabel["n.md"].ProjectRoot, fixture.other)
	}
	if byLabel["x.md"].ProjectRoot != "" {
		t.Fatalf("x.md project = %q, want no project", byLabel["x.md"].ProjectRoot)
	}

	var skillNames []string
	for _, skill := range data.UserSkills {
		skillNames = append(skillNames, skill.Name)
	}
	if strings.Join(skillNames, ",") != "xskill,zskill" {
		t.Fatalf("user skills = %v", skillNames)
	}
	var pluginSkillNames []string
	for _, skill := range data.PluginSkills {
		pluginSkillNames = append(pluginSkillNames, skill.Name)
	}
	if strings.Join(pluginSkillNames, ",") != "gh,s1" {
		t.Fatalf("plugin skills = %v", pluginSkillNames)
	}
	if len(data.PluginMCP) != 2 {
		t.Fatalf("plugin mcp = %+v", data.PluginMCP)
	}
	pluginServers := map[string]int{}
	for _, plugin := range data.PluginMCP {
		pluginServers[plugin.Plugin] = len(plugin.Servers)
	}
	if pluginServers["p1"] != 2 || pluginServers["github"] != 1 {
		t.Fatalf("plugin servers = %+v", pluginServers)
	}

	if len(data.UserMCP) != 3 {
		t.Fatalf("user mcp = %+v", data.UserMCP)
	}
	if !data.UserMCPDisabled["z_off"] {
		t.Fatalf("z_off is not marked disabled: %+v", data.UserMCPDisabled)
	}
	if len(data.ProjectMCP[fixture.proj]) != 1 || len(data.ProjectMCP[fixture.other]) != 1 {
		t.Fatalf("project mcp = %+v", data.ProjectMCP)
	}
	if _, ok := data.ProjectMCP[fixture.proj]["z_proj"]; !ok {
		t.Fatalf("project mcp = %+v", data.ProjectMCP[fixture.proj])
	}
	if _, ok := data.ProjectMCP[fixture.other]["z_agents"]; !ok {
		t.Fatalf("project mcp = %+v", data.ProjectMCP[fixture.other])
	}

	if len(data.Plans) != 2 {
		t.Fatalf("plans = %+v", data.Plans)
	}
	if data.PlanOwners["plan-sess-a"].TargetID != "cli-sess-a" {
		t.Fatalf("plan owner = %+v", data.PlanOwners["plan-sess-a"])
	}
	if data.PlanOwners["plan-sess-zz"].TargetID != "" || data.PlanOwners["plan-sess-zz"].Cwd != fixture.other {
		t.Fatalf("plan owner = %+v", data.PlanOwners["plan-sess-zz"])
	}
	if data.GlobalInstructionsPath != filepath.Join(fixture.root, "AGENTS.md") {
		t.Fatalf("global instructions = %q", data.GlobalInstructionsPath)
	}
}

// TestDiscoverZCodeWithoutDatabaseStillListsAssets checks the fallback: a
// home whose session database is missing still offers its skills, its MCP
// entries and its memories, and says what it could not read.
func TestDiscoverZCodeWithoutDatabaseStillListsAssets(t *testing.T) {
	fixture := buildFixtureZCodeHome(t)
	testutil.SetUserHome(t, fixture.home)
	if err := os.Remove(fixture.dbPath); err != nil {
		t.Fatal(err)
	}
	data, err := discoverZCode(fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	defer data.close()
	if data.DB != nil {
		t.Fatalf("the database was opened: %v", data.DB)
	}
	if len(data.Degraded) == 0 {
		t.Fatalf("degraded = %+v", data.Degraded)
	}
	if len(data.Sessions) != 0 {
		t.Fatalf("sessions = %+v", data.Sessions)
	}
	if len(data.UserSkills) == 0 || len(data.UserMCP) == 0 || len(data.Memories) == 0 {
		t.Fatalf("assets = %+v / %+v / %+v", data.UserSkills, data.UserMCP, data.Memories)
	}
}

// TestZCodeRunningSessionsReturnOnceZCodeIsIdle checks the rule that keeps a
// half-written conversation out: while a turn runs, the conversation and its
// children are left out — and they come back when the product lets go.
func TestZCodeRunningSessionsReturnOnceZCodeIsIdle(t *testing.T) {
	fixture := buildFixtureZCodeHome(t)
	testutil.SetUserHome(t, fixture.home)
	data, err := discoverZCode(fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	data.close()
	units := zcodeUnits(data, &Options{})
	for _, unit := range units {
		if unit.TargetID == "cli-sess-run" || unit.TargetID == "cli-sess-run-child" {
			t.Fatalf("a running conversation became a unit: %+v", unit)
		}
	}

	db, err := sql.Open("sqlite3", fixture.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE turn_usage SET status = 'completed' WHERE session_id = 'sess-run'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM session_runtime_presence WHERE session_id = 'sess-run-child'`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	data, err = discoverZCode(fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	defer data.close()
	if len(data.SkippedRunning) != 0 {
		t.Fatalf("skipped running = %+v", data.SkippedRunning)
	}
	units = zcodeUnits(data, &Options{})
	var found, child bool
	for _, unit := range units {
		if unit.TargetID == "cli-sess-run" {
			found = true
		}
		if unit.TargetID == "cli-sess-run-child" {
			child = true
			if unit.ParentID != "cli-sess-run" {
				t.Fatalf("child unit = %+v", unit)
			}
		}
	}
	if !found || !child {
		t.Fatalf("units = %+v", units)
	}
}

// TestZCodeUserMCPFallsBackToAgentsFileOnlyWhenZCodeHasNone checks the rule
// the product follows: the shared agents file is read only when the home's
// own configuration names no server at all.
func TestZCodeUserMCPFallsBackToAgentsFileOnlyWhenZCodeHasNone(t *testing.T) {
	fixture := buildFixtureZCodeHome(t)
	testutil.SetUserHome(t, fixture.home)
	agents := filepath.Join(fixture.home, ".agents", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(agents), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agents, []byte(`{"mcpServers": {"agents_tool": {"type": "stdio", "command": "/bin/agents-tool"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	data, err := discoverZCode(fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	data.close()
	if _, ok := data.UserMCP["agents_tool"]; ok {
		t.Fatalf("the agents file was read beside the configuration: %+v", data.UserMCP)
	}

	config := filepath.Join(fixture.root, "cli", "config.json")
	body, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	trimmed := strings.Replace(string(body), `"mcp": {"servers": {`, `"unused": {`, 1)
	if err := os.WriteFile(config, []byte(trimmed), 0o644); err != nil {
		t.Fatal(err)
	}
	data, err = discoverZCode(fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	defer data.close()
	if _, ok := data.UserMCP["agents_tool"]; !ok {
		t.Fatalf("the agents file was not read: %+v", data.UserMCP)
	}
}

// TestZCodeSourceCountsMatchesFixture checks the picker's counts describe
// this home: two conversations, two subagent transcripts, the memory files,
// the input history lines and the MCP entries a run would read.
func TestZCodeSourceCountsMatchesFixture(t *testing.T) {
	fixture := buildFixtureZCodeHome(t)
	testutil.SetUserHome(t, fixture.home)
	counts, err := zcodeSourceCounts(fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	if counts.Sessions != 3 || counts.Subagents != 2 {
		t.Fatalf("counts = %+v", counts)
	}
	if counts.Memories != 3 {
		t.Fatalf("memories = %d", counts.Memories)
	}
	if counts.HistoryLines != 3 {
		t.Fatalf("history lines = %d", counts.HistoryLines)
	}
	if counts.MCPServers != 8 {
		t.Fatalf("mcp servers = %d", counts.MCPServers)
	}
}
