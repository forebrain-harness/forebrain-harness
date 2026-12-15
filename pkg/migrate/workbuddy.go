package migrate

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// workbuddy.go discovers a WorkBuddy home (~/.workbuddy, or
// $WORKBUDDY_CONFIG_DIR). Everything below is read-only.
//
// This header is the only reference the next reader gets for a layout that is
// close to Claude Code's but whose transcript lines are a different format
// entirely (so workbuddy_parse.go cannot reuse parse.go's decoder), measured
// against WorkBuddy 5.11.3 on 2026-12-01:
//
// Index — workbuddy.db, a SQLite WAL database (Drizzle-managed). Its sessions
// table keys a conversation by uuid, the same uuid that names the transcript
// file, and records cwd, title/custom_title, status, integer-millisecond
// created_at/updated_at/deleted_at and model/mode metadata. A session with a
// non-NULL deleted_at is gone from the product's UI: it is not imported. A
// session with no transcript file was opened but never prompted: nothing to
// read.
//
// Transcripts — projects/<encoded cwd>/<session uuid>.jsonl, encoded the way
// Claude Code encodes it ('/' → '-'). One JSON object per line, flat, in the
// shape of an OpenAI Responses stream:
//
//	session-meta          periodic metadata rewrite (~every 200 lines): skip
//	message               role user|assistant; content[] blocks are
//	                      input_text / output_text / image_blob_ref only
//	reasoning             rawContent[] {type:"reasoning_text",text}
//	function_call         name, arguments (a JSON *string*), callId
//	function_call_result  name, callId, output{type:"text",text}|[{...}],
//	                      providerData.toolResult{content,title,renderer,
//	                      rawResponse,subAgent,error}, status
//	ai-title              aiTitle: the conversation's title (one per file)
//	file-history-snapshot, credit-usage: skip
//
// Every timestamp is a JSON integer of milliseconds (forebrain stores
// seconds). A user message's first input_text carries a ~2 KB
// <system-reminder …>…</system-reminder> wrapper plus <user_query>…</user_query>;
// owner decision 2026-12-01 keeps that text verbatim. Images are
// image_blob_ref{blob_path} pointing into ~/.workbuddy/blobs/<2hex>/<sha256>,
// never inline base64. A compaction is a role:user message whose
// providerData.isCompacted is true, id "cmp_<uuid>", body starting with
// <cb_summary>; there is no preserved segment. providerData.isMeta marks
// error-recovery system messages. Large tool outputs are spilled into
// <session>/tool-results/<callId>.txt and referenced from the result body
// (<persisted-output> … Full output saved to: <absolute path>).
//
// Subagent transcripts — projects/<encoded cwd>/<session uuid>/subagents/
// agent-<uuid>.jsonl, same line format, no .meta.json sidecar. The only edge
// from parent to child is the parent's Agent call: its
// function_call.arguments.description is the child's title and the matching
// function_call_result.providerData.toolResult.subAgent.sessionId is
// "agent-<uuid>". The child's lines carry their own sessionId; session
// identity always comes from the import unit instead.
//
// Memories — three places: memory/<uid>_memory.md (user profile, body in the
// RAW_JSON_START … RAW_JSON_END machine block), memories/global/*.md and
// <cwd>/.workbuddy/memory/YYYY-MM-DD.md (work logs), plus the Claude-shaped
// projects/<encoded>/memory/MEMORY.md.
//
// Skills — skills/<name>/SKILL.md (user skills), and the skills of enabled
// plugins. Plugins are laid out like Claude Code's
// (plugins/known_marketplaces.json, plugins/installed_plugins.json,
// plugins/cache/<marketplace>/<plugin>/<version>/) and their on/off switch is
// settings.json's enabledPlugins, the same key. Only markets without
// isBuiltIn:true count: a built-in plugin's skills run on WorkBuddy's own
// runtime and are not the user's to move.
//
// MCP — mcp.json (user, the desktop panel's file), .codebuddy.json (JSONC:
// mcpServers, disabledMcpServers[], per-project projects{}), <cwd>/.mcp.json
// or <cwd>/mcp.json (a project's file, first one present), and
// <plugin>/.mcp.json or <plugin>/mcp.json (plugin entries; their command,
// args and env may reference ${CODEBUDDY_PLUGIN_ROOT}).
//
// Plans — plans/*.md, named randomly; the only link to a conversation is the
// plan's file name appearing in that conversation's transcript.
//
// Deliberately not read: settings.json's sandbox rules (a per-path
// read/write/delete model with no forebrain counterpart),
// user-<uid>-personal/{BOOTSTRAP,IDENTITY,SOUL,USER}.md (product templates),
// workspace/sessions, file-history, traces, audit-log, tasks/ (ACP todos) and
// mcp-tool-list.json (a UI cache, not configuration).
type workbuddyData struct {
	Root     string
	Projects []workbuddyProject
	// Index is workbuddy.db's sessions table by session uuid. A missing or
	// unreadable database leaves it empty: titles then come from the
	// transcripts and project paths from the encoded directories.
	Index map[string]workbuddySessionRow

	UserSkills   []claudePluginSkill
	PluginSkills []claudePluginSkill
	PluginMCP    []workbuddyPluginMCP

	UserMCP            map[string]rawMCPServer
	UserMCPDisabled    map[string]bool
	ProjectMCP         map[string]map[string]rawMCPServer
	ProjectMCPDisabled map[string]map[string]bool

	Memories []memoryEntry
	Plans    []claudePlan
	// GlobalInstructionsPath is <root>/AGENTS.md when it exists and holds
	// text; WorkBuddy's engine hot-loads that file as user instructions.
	GlobalInstructionsPath string
}

// workbuddyProject is one encoded directory under projects/.
type workbuddyProject struct {
	Dir string // absolute path of the encoded directory
	// Encoded is the directory base name; RealPath is the working directory
	// it stands for.
	Encoded  string
	RealPath string
	Sessions []claudeSession
	Memories []string // absolute memory .md paths of the project's memory dir
}

// workbuddySessionRow is one row of workbuddy.db's sessions table, in the
// columns the import reads.
type workbuddySessionRow struct {
	Cwd         string
	Title       string
	CustomTitle string
	CreatedAt   int64 // milliseconds
	UpdatedAt   int64 // milliseconds
	DeletedAt   int64 // milliseconds; non-zero means deleted
	Deleted     bool
}

// memoryEntry is one source memory to import, whatever its shape: a file under
// the source's home (Path), or a note whose text comes from the source's own
// store (Body, with Path empty). Scope is "global" or "project"; ProjectRoot
// names the project a project-scoped note belongs to.
//
// Two providers feed it — WorkBuddy's memory files and Qoder's memory files,
// mirror directories and memory.db rows — so the note-store write path, its
// skip rules and its report lines are one implementation.
type memoryEntry struct {
	Path        string
	ProjectRoot string
	Scope       string
	// Label names the entry in the progress line the import reports.
	Label string
	// Body, NoteName and NoteTime describe a note whose text was assembled
	// from the source's store instead of read from a file.
	Body     string
	NoteName string
	NoteTime time.Time
	// Unreadable marks an entry whose text was readable at discovery and is
	// not any more: it is reported skipped, never silently dropped.
	Unreadable bool
}

// workbuddyPluginMCP is one enabled, non-built-in plugin's MCP entries.
// InstallPath is the plugin's cached version directory, which is what
// ${CODEBUDDY_PLUGIN_ROOT} expands to.
type workbuddyPluginMCP struct {
	Plugin      string
	InstallPath string
	Servers     map[string]rawMCPServer
}

// workbuddySourceCounts counts what an import of a WorkBuddy home would read.
func workbuddySourceCounts(root string) (sourceCounts, error) {
	data, err := discoverWorkbuddy(root)
	if err != nil {
		return sourceCounts{}, err
	}
	counts := sourceCounts{Memories: len(data.Memories)}
	for _, project := range data.Projects {
		for _, session := range project.Sessions {
			if row, ok := data.Index[session.SessionID]; ok && row.Deleted {
				continue
			}
			counts.Sessions++
			counts.Subagents += len(session.Subagents)
		}
	}
	counts.MCPServers = len(data.UserMCP)
	for _, plugin := range data.PluginMCP {
		counts.MCPServers += len(plugin.Servers)
	}
	for _, servers := range data.ProjectMCP {
		counts.MCPServers += len(servers)
	}
	return counts, nil
}

// discoverWorkbuddy walks the source layout once. Everything is sorted so two
// runs over the same data produce the same order and the same report.
func discoverWorkbuddy(root string) (*workbuddyData, error) {
	data := &workbuddyData{
		Root:               root,
		Index:              readWorkBuddyIndex(root),
		UserMCP:            map[string]rawMCPServer{},
		UserMCPDisabled:    map[string]bool{},
		ProjectMCP:         map[string]map[string]rawMCPServer{},
		ProjectMCPDisabled: map[string]map[string]bool{},
	}
	projectsDir := filepath.Join(root, "projects")
	entries, err := os.ReadDir(projectsDir)
	if err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			dir := filepath.Join(projectsDir, entry.Name())
			project := workbuddyProject{Dir: dir, Encoded: entry.Name()}
			files, err := os.ReadDir(dir)
			if err == nil {
				for _, file := range files {
					if file.IsDir() || !strings.HasSuffix(file.Name(), ".jsonl") {
						continue
					}
					info, err := file.Info()
					if err != nil {
						continue
					}
					stem := strings.TrimSuffix(file.Name(), ".jsonl")
					if stem == "" {
						continue
					}
					session := claudeSession{
						Path:      filepath.Join(dir, file.Name()),
						SessionID: stem,
						Bytes:     info.Size(),
						MtimeMs:   info.ModTime().UnixMilli(),
					}
					session.Cwd, session.Slug = scanSessionHead(session.Path)
					session.Subagents = discoverSubagents(dir, stem)
					project.Sessions = append(project.Sessions, session)
				}
			}
			sort.Slice(project.Sessions, func(i, j int) bool {
				return project.Sessions[i].SessionID < project.Sessions[j].SessionID
			})
			project.RealPath = workbuddyProjectPath(project, data.Index)
			memDir := filepath.Join(dir, "memory")
			if mems, err := os.ReadDir(memDir); err == nil {
				for _, mem := range mems {
					if mem.IsDir() || !strings.HasSuffix(mem.Name(), ".md") {
						continue
					}
					project.Memories = append(project.Memories, filepath.Join(memDir, mem.Name()))
				}
				sort.Strings(project.Memories)
			}
			if len(project.Sessions) > 0 || len(project.Memories) > 0 {
				data.Projects = append(data.Projects, project)
			}
			for _, mem := range project.Memories {
				// The auto-memory file beside a session belongs to that
				// session's project.
				data.Memories = append(data.Memories, memoryEntry{Path: mem, ProjectRoot: project.RealPath, Scope: "project"})
			}
		}
	}
	sort.Slice(data.Projects, func(i, j int) bool { return data.Projects[i].Encoded < data.Projects[j].Encoded })

	readWorkBuddyUserConfig(root, data)
	data.UserSkills, data.PluginSkills, data.PluginMCP = discoverWorkBuddySkillsAndPlugins(root)
	data.Memories = append(data.Memories, readWorkBuddyMemories(root, data.Index)...)
	data.Plans = discoverPlans(root)
	if body, err := os.ReadFile(filepath.Join(root, "AGENTS.md")); err == nil && strings.TrimSpace(string(body)) != "" {
		data.GlobalInstructionsPath = filepath.Join(root, "AGENTS.md")
	}
	return data, nil
}

// workbuddyProjectPath resolves an encoded directory back to the working
// directory it stands for: the index records it verbatim for every session it
// knows, and a directory the index does not cover falls back to reading the
// dashes as separators (after checking that reading against the filesystem,
// because a real path may contain dashes too).
func workbuddyProjectPath(project workbuddyProject, index map[string]workbuddySessionRow) string {
	for _, session := range project.Sessions {
		if row, ok := index[session.SessionID]; ok && strings.TrimSpace(row.Cwd) != "" {
			return strings.TrimSpace(row.Cwd)
		}
	}
	if candidate := existingDashCandidate(project.Encoded); candidate != "" {
		return candidate
	}
	return "/" + strings.ReplaceAll(project.Encoded, "-", "/")
}

// readWorkBuddyIndex reads workbuddy.db's sessions table from a read-only
// snapshot. A database that is absent, unreadable or shaped differently is not
// an error: the picker still lists the home and the import still runs, with
// titles from the transcripts and project paths from the encoded directories.
//
// The statement is spelled portably (COALESCE rather than SQLite's IFNULL) so
// it needs no dialect arm: the file it reads is the product's own SQLite store,
// opened read-only from a snapshot, and never this install's state database.
func readWorkBuddyIndex(root string) map[string]workbuddySessionRow {
	index := map[string]workbuddySessionRow{}
	db, cleanup, err := openSQLiteSnapshot(filepath.Join(root, "workbuddy.db"), "workbuddy")
	if err != nil {
		return index
	}
	defer cleanup()
	defer db.Close()
	rows, err := db.Query(`SELECT id, COALESCE(cwd,''), COALESCE(custom_title,''), COALESCE(title,''), COALESCE(created_at,0), COALESCE(updated_at,0), COALESCE(deleted_at,0) FROM sessions`)
	if err != nil {
		return index
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var row workbuddySessionRow
		var deletedAt sql.NullInt64
		if err := rows.Scan(&id, &row.Cwd, &row.CustomTitle, &row.Title, &row.CreatedAt, &row.UpdatedAt, &deletedAt); err != nil {
			continue
		}
		if deletedAt.Valid && deletedAt.Int64 > 0 {
			row.DeletedAt = deletedAt.Int64
			row.Deleted = true
		}
		if strings.TrimSpace(id) != "" {
			index[id] = row
		}
	}
	return index
}

// readWorkBuddyUserConfig folds the user-level MCP definitions into the
// discovery: mcp.json (the desktop panel's file) and .codebuddy.json (the
// engine's, JSONC — an unparsable file is treated as absent rather than
// aborting the import).
func readWorkBuddyUserConfig(root string, data *workbuddyData) {
	mcpServersFromFile(filepath.Join(root, "mcp.json"), data.UserMCP, data.UserMCPDisabled)
	readWorkBuddyEngineConfig(filepath.Join(root, ".codebuddy.json"), data)
	// A project's own file: .mcp.json, else mcp.json, at the project root,
	// for every working directory the index knows.
	for _, row := range data.Index {
		projectPath := strings.TrimSpace(row.Cwd)
		if projectPath == "" {
			continue
		}
		servers, disabled := workbuddyProjectMCPFile(projectPath)
		if len(servers) == 0 {
			continue
		}
		if data.ProjectMCP[projectPath] == nil {
			data.ProjectMCP[projectPath] = map[string]rawMCPServer{}
		}
		for name, server := range servers {
			data.ProjectMCP[projectPath][name] = server
		}
		for name := range disabled {
			if data.ProjectMCPDisabled[projectPath] == nil {
				data.ProjectMCPDisabled[projectPath] = map[string]bool{}
			}
			data.ProjectMCPDisabled[projectPath][name] = true
		}
	}
}

// readWorkBuddyEngineConfig folds the engine's own file — mcpServers,
// disabledMcpServers[] and the per-project projects{} map — into the
// discovery. The file is JSONC; one that does not parse as JSON is treated as
// absent rather than aborting the import.
func readWorkBuddyEngineConfig(path string, data *workbuddyData) {
	body, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var doc struct {
		MCPServers map[string]struct {
			rawMCPServer
			Disabled *bool `json:"disabled"`
		} `json:"mcpServers"`
		DisabledMCPServers []string `json:"disabledMcpServers"`
		Projects           map[string]struct {
			MCPServers map[string]struct {
				rawMCPServer
				Disabled *bool `json:"disabled"`
			} `json:"mcpServers"`
			DisabledMCPServers []string `json:"disabledMcpServers"`
		} `json:"projects"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return
	}
	for name, entry := range doc.MCPServers {
		if strings.TrimSpace(name) == "" {
			continue
		}
		data.UserMCP[name] = entry.rawMCPServer
		if entry.Disabled != nil && *entry.Disabled {
			data.UserMCPDisabled[name] = true
		}
	}
	for _, name := range doc.DisabledMCPServers {
		if name = strings.TrimSpace(name); name != "" {
			data.UserMCPDisabled[name] = true
		}
	}
	for projectPath, project := range doc.Projects {
		if projectPath = strings.TrimSpace(projectPath); projectPath == "" {
			continue
		}
		for name, entry := range project.MCPServers {
			if strings.TrimSpace(name) == "" {
				continue
			}
			if data.ProjectMCP[projectPath] == nil {
				data.ProjectMCP[projectPath] = map[string]rawMCPServer{}
			}
			data.ProjectMCP[projectPath][name] = entry.rawMCPServer
			if entry.Disabled != nil && *entry.Disabled {
				if data.ProjectMCPDisabled[projectPath] == nil {
					data.ProjectMCPDisabled[projectPath] = map[string]bool{}
				}
				data.ProjectMCPDisabled[projectPath][name] = true
			}
		}
		for _, name := range project.DisabledMCPServers {
			if name = strings.TrimSpace(name); name == "" {
				continue
			}
			if data.ProjectMCPDisabled[projectPath] == nil {
				data.ProjectMCPDisabled[projectPath] = map[string]bool{}
			}
			data.ProjectMCPDisabled[projectPath][name] = true
		}
	}
}

// workbuddyProjectMCPFile reads a project's own MCP file, .mcp.json first and
// mcp.json second — the order the engine resolves them in.
func workbuddyProjectMCPFile(projectPath string) (map[string]rawMCPServer, map[string]bool) {
	servers := map[string]rawMCPServer{}
	disabled := map[string]bool{}
	for _, name := range []string{".mcp.json", "mcp.json"} {
		path := filepath.Join(projectPath, name)
		read := map[string]rawMCPServer{}
		off := map[string]bool{}
		if !mcpServersFromFile(path, read, off) {
			continue
		}
		for key, server := range read {
			servers[key] = server
		}
		for key := range off {
			disabled[key] = true
		}
		break
	}
	return servers, disabled
}

// mcpServersFromFile decodes one {"mcpServers":{…}} file into servers and
// the names it marks disabled:true. It reports whether the file existed and
// parsed. rawMCPServer has no disabled/timeout/cwd fields, so those keys are
// dropped by decoding (owner decision 2026-12-01: timeout is not carried, the
// disabled state is).
func mcpServersFromFile(path string, servers map[string]rawMCPServer, disabled map[string]bool) bool {
	body, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var doc struct {
		MCPServers map[string]struct {
			rawMCPServer
			Disabled *bool `json:"disabled"`
		} `json:"mcpServers"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return false
	}
	for name, entry := range doc.MCPServers {
		if strings.TrimSpace(name) == "" {
			continue
		}
		servers[name] = entry.rawMCPServer
		if entry.Disabled != nil && *entry.Disabled {
			disabled[name] = true
		}
	}
	return true
}

// workbuddyBuiltinMarketplaces lists the marketplaces WorkBuddy ships itself:
// their entries run on WorkBuddy's own runtime, so their skills and MCP
// servers are not the user's to move (owner decision 2026-12-01).
func workbuddyBuiltinMarketplaces(root string) map[string]bool {
	out := map[string]bool{}
	body, err := os.ReadFile(filepath.Join(root, "plugins", "known_marketplaces.json"))
	if err != nil {
		return out
	}
	var doc map[string]struct {
		IsBuiltIn bool `json:"isBuiltIn"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return out
	}
	for name, entry := range doc {
		if entry.IsBuiltIn {
			out[name] = true
		}
	}
	return out
}

// discoverWorkBuddySkillsAndPlugins lists the user's own skills and the skills
// and MCP entries of the plugins the user enabled from a marketplace WorkBuddy
// does not ship: a built-in plugin is excluded whole.
func discoverWorkBuddySkillsAndPlugins(root string) ([]claudePluginSkill, []claudePluginSkill, []workbuddyPluginMCP) {
	user := userSkillsIn(root)
	enabled := enabledClaudePlugins(root)
	builtin := workbuddyBuiltinMarketplaces(root)
	cacheDir := filepath.Join(root, "plugins", "cache")
	keys := make([]string, 0, len(enabled))
	for key := range enabled {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var skills []claudePluginSkill
	var pluginMCP []workbuddyPluginMCP
	for _, key := range keys {
		parts := strings.SplitN(key, "@", 2)
		if len(parts) != 2 || builtin[parts[1]] {
			continue
		}
		name, marketplace := parts[0], parts[1]
		skills = append(skills, pluginSkillsFor(cacheDir, marketplace, name)...)
		dir := highestPluginVersionDir(filepath.Join(cacheDir, marketplace, name))
		if dir == "" {
			continue
		}
		servers := map[string]rawMCPServer{}
		disabled := map[string]bool{}
		for _, file := range []string{".mcp.json", "mcp.json"} {
			if mcpServersFromFile(filepath.Join(dir, file), servers, disabled) {
				break
			}
		}
		if len(servers) == 0 {
			continue
		}
		// The plugin's own disabled list is not a thing the format carries;
		// only the entry-level disabled flag counts.
		pluginMCP = append(pluginMCP, workbuddyPluginMCP{Plugin: name, InstallPath: dir, Servers: servers})
	}
	sort.Slice(skills, func(i, j int) bool { return skills[i].Name < skills[j].Name })
	sort.Slice(pluginMCP, func(i, j int) bool { return pluginMCP[i].Plugin < pluginMCP[j].Plugin })
	return user, skills, pluginMCP
}

// userSkillsIn lists a source's own skills: <root>/skills/<name>/SKILL.md.
// Plugin skills are a separate question every source answers for itself — a
// plugin the user enabled is not the user's own to move on Qoder (it is on
// WorkBuddy, where the marketplace decides).
func userSkillsIn(root string) []claudePluginSkill {
	var user []claudePluginSkill
	skillsDir := filepath.Join(root, "skills")
	if entries, err := os.ReadDir(skillsDir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			dir := filepath.Join(skillsDir, entry.Name())
			if info, err := os.Stat(filepath.Join(dir, "SKILL.md")); err != nil || info.IsDir() {
				continue
			}
			user = append(user, claudePluginSkill{Name: entry.Name(), Dir: dir})
		}
	}
	return user
}

// readWorkBuddyMemories collects the three memory places: the user profile
// (only when its machine block holds text — an empty profile is not a note),
// the global memory directory, and each project's work-log directory.
func readWorkBuddyMemories(root string, index map[string]workbuddySessionRow) []memoryEntry {
	var out []memoryEntry
	profiles, err := os.ReadDir(filepath.Join(root, "memory"))
	if err == nil {
		names := make([]string, 0, len(profiles))
		for _, entry := range profiles {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, "_memory.md") {
				continue
			}
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			path := filepath.Join(root, "memory", name)
			body, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			if strings.TrimSpace(workbuddyMemoryBlock(string(body))) == "" {
				continue
			}
			out = append(out, memoryEntry{Path: path, Scope: "global"})
		}
	}
	globalDir := filepath.Join(root, "memories", "global")
	if entries, err := os.ReadDir(globalDir); err == nil {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
				continue
			}
			names = append(names, entry.Name())
		}
		sort.Strings(names)
		for _, name := range names {
			path := filepath.Join(globalDir, name)
			if body, err := os.ReadFile(path); err != nil || strings.TrimSpace(string(body)) == "" {
				continue
			}
			out = append(out, memoryEntry{Path: path, Scope: "global"})
		}
	}
	// Each project's work logs, once per working directory.
	seen := map[string]bool{}
	var cwds []string
	for _, row := range index {
		cwd := strings.TrimSpace(row.Cwd)
		if cwd == "" || seen[cwd] {
			continue
		}
		seen[cwd] = true
		cwds = append(cwds, cwd)
	}
	sort.Strings(cwds)
	for _, cwd := range cwds {
		logDir := filepath.Join(cwd, ".workbuddy", "memory")
		entries, err := os.ReadDir(logDir)
		if err != nil {
			continue
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
				continue
			}
			names = append(names, entry.Name())
		}
		sort.Strings(names)
		for _, name := range names {
			path := filepath.Join(logDir, name)
			if body, err := os.ReadFile(path); err != nil || strings.TrimSpace(string(body)) == "" {
				continue
			}
			out = append(out, memoryEntry{Path: path, ProjectRoot: cwd, Scope: "project"})
		}
	}
	return out
}

// workbuddyMemoryBlock extracts a user profile's memory text: the machine
// block the product writes for itself (RAW_JSON_START … RAW_JSON_END) is
// authoritative, and the prose under "## Memory Block" is the fallback.
func workbuddyMemoryBlock(body string) string {
	const start, end = "RAW_JSON_START", "RAW_JSON_END"
	if i := strings.Index(body, start); i >= 0 {
		if j := strings.Index(body[i:], end); j > 0 {
			var doc struct {
				MemoryBlock string `json:"memoryBlock"`
			}
			if json.Unmarshal([]byte(body[i+len(start):i+j]), &doc) == nil {
				return doc.MemoryBlock
			}
		}
	}
	const heading = "## Memory Block"
	idx := strings.Index(body, heading)
	if idx < 0 {
		return ""
	}
	rest := body[idx+len(heading):]
	if stop := strings.Index(rest, "\n---"); stop >= 0 {
		rest = rest[:stop]
	}
	return rest
}
