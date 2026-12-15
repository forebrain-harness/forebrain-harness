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

// qoder.go discovers a Qoder home — Qoder CN's ~/.qoder-cn (or
// $QODERCN_CONFIG_DIR) and the international ~/.qoder (or $QODER_CONFIG_DIR).
// Everything below is read-only.
//
// This header is the only reference the next reader gets for a layout that is
// Claude Code's line format inside a product that keeps everything else its own
// way, measured against Qoder CN 0.6.9 (agent 1.1.107-hotfix.5) and the
// international Qoder 1.1.86-hotfix.4 on 2026-12-14:
//
// Transcripts — projects/<encoded cwd>/<session uuid>.jsonl, Claude Code's
// line format (uuid / parentUuid / timestamp RFC3339 / cwd / sessionId /
// userType / isSidechain) and nothing else alike, so parse.go's decoder reads
// them through a dialect (sourceDialect) rather than a second parser. The same
// file also carries records Claude Code does not write: active-leaf (a numeric
// millisecond timestamp) and runtime-config, plus attachment,
// file-history-snapshot, last-prompt, workspace-directories. A numeric
// timestamp fails the decoder, so those two record kinds take the bad-line
// path and are skipped — silent, and they carry no conversation. The encoded
// directory name replaces '_' with '-' as well as '/', so decoding it is lossy:
// a real path comes from the index's cwd or from the transcript's own cwd.
//
// toolUseResult is sometimes a list of content blocks or a plain string
// instead of the object Claude Code writes (mcp_call results, error text); the
// decoder keeps the row and takes the block body beside it as the result
// (parse.go). A large output is spilled to <root>/tmp/<encoded cwd>/
// tool-outputs/session-<uuid>/<id>.output and referenced from
// toolUseResult.persistedOutput.path (note the spelling: Claude Code writes
// persistedOutputPath) — inlined only from inside the source's own tree.
//
// Images — a user row's image blocks carry source.type "url" pointing at a
// signed, expiring address; the bytes live in the Electron app's data
// directory, mapped by message uuid (see the index below).
//
// Subagent transcripts — <session uuid>/subagents/agent-a<type>-<hex>.jsonl
// with a same-named .meta.json, Claude Code's layout; the sidecar's
// description is the child's title, and the child's lines carry the PARENT's
// sessionId (identity always comes from the import unit).
//
// Index and chat images — <appData>/<dataDirectoryName>/main.sqlite, a SQLite
// database the Electron app owns (product.json: appId com.qodercn.app /
// com.qoder.app, dataDirectoryName com.qodercn.app.stable / com.qoder.app.stable).
// chat_sessions keys a conversation by session_id with title, cwd, integer-
// MILLISECOND created_at/updated_at and a deleted_at (non-NULL = gone from the
// product's UI). chat_message_attachment_assets maps a message uuid to an
// asset_id, and the bytes are <appData>/<dataDirectoryName>/
// chat-attachment-assets/v1/<asset_id>.bin. There is no input-history table.
// A missing or unreadable database is not an error: titles then come from the
// transcripts, cwds from the transcripts, and image blocks are dropped with
// their message's text kept.
//
// Memories — <root>/memory.md (the runtime's global memory file), the mirror
// directories memories/db/memory.db binds to its scopes, projects/<encoded>/
// memory/*.md, and memory.db's long_term_memory rows. memory.db's timestamps
// are UNIX SECONDS (only the Electron index above counts milliseconds).
// memory_scope_binding's scope is a free string ("the scope this memory is
// visible in": a workspace path, 'user', 'default'); its anchor's type says
// which — DIR anchors a project path, anything else is global. The CN table
// also has file_name (a path inside the bound mirror, empty = not mirrored)
// and hash, which the international build does not.
//
// Skills — <root>/skills/<name>/SKILL.md only. A plugin's skills are not the
// user's own (owner decision 2026-12-14: plugins are never touched).
//
// MCP — the only three valid targets: <root>/settings.json,
// <cwd>/.qoder/settings.json and <cwd>/.qoder/settings.local.json, each with a
// top-level mcpServers map, plus settings*.json's own
// mcp.disabledProjectMcpServers[]. The engine does NOT read .mcp.json,
// mcp.json or ~/.claude.json.
//
// Plans — <root>/plans/<slug>.md; the only link to a conversation is the file
// name appearing in that conversation's transcript.
//
// User instructions — <root>/AGENTS.md, hot-loaded by the runtime.
//
// Deliberately not read: plugins (their skills and MCP servers), .agents/skills
// (forebrain discovers it natively), short_term_memory, forge/roles/*.md,
// tasks/<uuid>/N.json (todo sidecars), file-history, .models, logs, state.json
// and compression-v2 (encrypted state), location.v1.json (a Windows data-dir
// move), QODERCN_CONFIG_DIR_NAME and QODERCN_CLI_HOME (rare root overrides),
// canary/dev channel directories, and the language servers, which belong to
// Qoder's IDE and are declared nowhere in the agent's data.
//
// Tool names are rendered as they are (mcp_call / mcp_get / mcp_list /
// SearchWorkspace / Skill / TaskStop included): toolmap.go's rules already
// turn an unmapped name into a plain tool card, exactly as Claude's Grep and
// Glob are handled, and mapping the Qoder-only names is a decision nobody made.
type qoderData struct {
	Root  string
	Brand qoderBrand

	Projects []claudeProject
	// ProjectRoots maps an encoded project directory to the working directory
	// it stands for (index cwd, else a session's cwd, else the dashes read as
	// separators when that reading exists on disk).
	ProjectRoots map[string]string
	// Index is main.sqlite's chat_sessions by session id. A missing or
	// unreadable database leaves it empty.
	Index map[string]qoderSessionRow
	// Images maps a user row's uuid to its attached assets, in the order the
	// index records them (created_at, then attachment id).
	Images map[string][]qoderImage

	UserMCP            map[string]rawMCPServer
	UserMCPDisabled    map[string]bool
	ProjectMCP         map[string]map[string]rawMCPServer
	ProjectMCPDisabled map[string]map[string]bool

	Memories   []memoryEntry
	UserSkills []claudePluginSkill
	Plans      []claudePlan
	// GlobalInstructionsPath is <root>/AGENTS.md when it exists and holds
	// text; the runtime hot-loads that file as user instructions.
	GlobalInstructionsPath string
}

// qoderSessionRow is one row of main.sqlite's chat_sessions, in the columns the
// import reads.
type qoderSessionRow struct {
	Cwd   string
	Title string
	// CreatedAt and UpdatedAt are milliseconds (the Electron index's unit).
	CreatedAt int64
	UpdatedAt int64
	// Deleted reports a non-NULL deleted_at: the product no longer shows the
	// conversation, so it is not a candidate.
	Deleted bool
}

// qoderImage is one chat image a user row carries. An empty Path means the
// asset file the index names is not on disk, and nothing is embedded.
type qoderImage struct {
	Path string
	MIME string
}

// qoderBrand is one Qoder edition: the two differ in nothing an import reads
// except where they keep it.
type qoderBrand struct {
	kind Kind
	// label spells the source in the notes an import writes — a memory
	// note's trailing attribution line and the global-instruction note's name
	// ("qoder-cn", "qoder"). The migration ledger does not use it: its source
	// column carries the kind, see RunQoder's newUnitLedger call.
	label string
	// display names it in the picker, the preview and the report.
	display string
	// configDir is the home directory's name under the user's home
	// (".qoder-cn", ".qoder"); configDirEnv overrides it.
	configDir    string
	configDirEnv string
	// appDataDir is the Electron data directory's name under the platform's
	// app-data root ("com.qodercn.app.stable", "com.qoder.app.stable").
	appDataDir string
}

var qoderBrands = []qoderBrand{
	{
		kind: KindQoderCN, label: "qoder-cn", display: "Qoder CN",
		configDir: ".qoder-cn", configDirEnv: "QODERCN_CONFIG_DIR", appDataDir: "com.qodercn.app.stable",
	},
	{
		kind: KindQoder, label: "qoder", display: "Qoder",
		configDir: ".qoder", configDirEnv: "QODER_CONFIG_DIR", appDataDir: "com.qoder.app.stable",
	},
}

// qoderBrandFor resolves an edition by kind.
func qoderBrandFor(kind Kind) (qoderBrand, bool) {
	for _, brand := range qoderBrands {
		if brand.kind == kind {
			return brand, true
		}
	}
	return qoderBrand{}, false
}

// qoderAppDataOverride lets tests point the Electron data directory at a
// fixture.
var qoderAppDataOverride string

// qoderAppDataDir is the platform's app-data root: what Electron calls
// app.getPath("appData") and Go calls os.UserConfigDir — macOS
// ~/Library/Application Support, Windows %APPDATA%, Linux $XDG_CONFIG_HOME or
// ~/.config.
func qoderAppDataDir() string {
	if qoderAppDataOverride != "" {
		return qoderAppDataOverride
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return dir
}

// qoderUserDataDir is one edition's Electron data directory.
func qoderUserDataDir(brand qoderBrand) string {
	appData := qoderAppDataDir()
	if appData == "" {
		return ""
	}
	return filepath.Join(appData, brand.appDataDir)
}

// qoderCNSourceCounts counts what an import of a Qoder CN home would read.
func qoderCNSourceCounts(root string) (sourceCounts, error) {
	brand, _ := qoderBrandFor(KindQoderCN)
	return qoderSourceCountsAt(brand, root)
}

// qoderSourceCounts counts what an import of the international Qoder home would
// read.
func qoderSourceCounts(root string) (sourceCounts, error) {
	brand, _ := qoderBrandFor(KindQoder)
	return qoderSourceCountsAt(brand, root)
}

// qoderSourceCountsAt counts one edition's home the way every other source's
// counts are taken: conversations the product still shows, their subagent
// transcripts, the memories an import would write, and the MCP entries of the
// user level plus the projects'. A source with no input history counts none.
func qoderSourceCountsAt(brand qoderBrand, root string) (sourceCounts, error) {
	data, err := discoverQoder(brand, root)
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
	for _, servers := range data.ProjectMCP {
		counts.MCPServers += len(servers)
	}
	return counts, nil
}

// discoverQoder walks one edition's layout once. Everything is sorted so two
// runs over the same data produce the same order and the same report.
func discoverQoder(brand qoderBrand, root string) (*qoderData, error) {
	data := &qoderData{
		Root:               root,
		Brand:              brand,
		ProjectRoots:       map[string]string{},
		Index:              map[string]qoderSessionRow{},
		Images:             map[string][]qoderImage{},
		UserMCP:            map[string]rawMCPServer{},
		UserMCPDisabled:    map[string]bool{},
		ProjectMCP:         map[string]map[string]rawMCPServer{},
		ProjectMCPDisabled: map[string]map[string]bool{},
	}
	projectsDir := filepath.Join(root, "projects")
	if entries, err := os.ReadDir(projectsDir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			dir := filepath.Join(projectsDir, entry.Name())
			project := claudeProject{Dir: dir, Encoded: entry.Name()}
			if files, err := os.ReadDir(dir); err == nil {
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
		}
	}
	sort.Slice(data.Projects, func(i, j int) bool { return data.Projects[i].Encoded < data.Projects[j].Encoded })

	data.Index, data.Images = readQoderIndex(brand)

	// The real path of an encoded project directory: the index knows it for
	// every conversation it lists, a transcript head knows it for every file,
	// and reading the dashes back is the last resort (after checking that
	// reading against the filesystem, because a real path may contain dashes
	// too).
	for _, project := range data.Projects {
		if real := qoderProjectPath(project, data.Index); real != "" {
			data.ProjectRoots[project.Dir] = real
		}
	}

	data.UserSkills = userSkillsIn(root)
	mcpServersFromFile(filepath.Join(root, "settings.json"), data.UserMCP, data.UserMCPDisabled)
	readQoderProjectMCP(data)
	data.Memories = readQoderMemories(root, data, readQoderBindings(root))
	data.Plans = discoverPlans(root)
	if body, err := os.ReadFile(filepath.Join(root, "AGENTS.md")); err == nil && strings.TrimSpace(string(body)) != "" {
		data.GlobalInstructionsPath = filepath.Join(root, "AGENTS.md")
	}
	return data, nil
}

// qoderProjectPath resolves an encoded directory back to the working directory
// it stands for, in the order the import trusts: the index, then the
// transcripts' own cwd, then the dashes read as separators.
func qoderProjectPath(project claudeProject, index map[string]qoderSessionRow) string {
	for _, session := range project.Sessions {
		if row, ok := index[session.SessionID]; ok && strings.TrimSpace(row.Cwd) != "" {
			return strings.TrimSpace(row.Cwd)
		}
	}
	for _, session := range project.Sessions {
		if strings.TrimSpace(session.Cwd) != "" {
			return strings.TrimSpace(session.Cwd)
		}
	}
	if candidate := existingDashCandidate(project.Encoded); candidate != "" {
		return candidate
	}
	return ""
}

// readQoderIndex reads the Electron application's index: chat_sessions (the
// conversation titles, cwds and deleted state) and the message-to-image
// mapping. A database that is absent, unreadable or shaped differently is not
// an error: the import still runs, with titles from the transcripts and image
// blocks dropped.
//
// The statements are spelled portably (COALESCE rather than SQLite's IFNULL) so
// they need no dialect arm: the file they read is the product's own SQLite
// store, opened read-only from a snapshot, and never this install's state
// database.
func readQoderIndex(brand qoderBrand) (map[string]qoderSessionRow, map[string][]qoderImage) {
	index := map[string]qoderSessionRow{}
	images := map[string][]qoderImage{}
	userData := qoderUserDataDir(brand)
	if userData == "" {
		return index, images
	}
	db, cleanup, err := openSQLiteSnapshot(filepath.Join(userData, "main.sqlite"), "qoder-index")
	if err != nil {
		return index, images
	}
	defer cleanup()
	defer db.Close()
	if rows, err := db.Query(`SELECT session_id, COALESCE(cwd,''), COALESCE(title,''), COALESCE(created_at,0), COALESCE(updated_at,0), deleted_at FROM chat_sessions`); err == nil {
		for rows.Next() {
			var id string
			var row qoderSessionRow
			var deletedAt sql.NullInt64
			if err := rows.Scan(&id, &row.Cwd, &row.Title, &row.CreatedAt, &row.UpdatedAt, &deletedAt); err != nil {
				continue
			}
			row.Deleted = deletedAt.Valid
			if strings.TrimSpace(id) != "" {
				index[id] = row
			}
		}
		_ = rows.Close()
	}
	assetsDir := filepath.Join(userData, "chat-attachment-assets", "v1")
	rows, err := db.Query(`SELECT m.message_id, a.asset_id, COALESCE(a.mime_type,'') FROM chat_message_attachment_assets m JOIN chat_attachment_assets a ON a.asset_id = m.asset_id ORDER BY m.message_id, m.created_at, m.attachment_id`)
	if err != nil {
		return index, images
	}
	defer rows.Close()
	for rows.Next() {
		var messageID, assetID, mime string
		if err := rows.Scan(&messageID, &assetID, &mime); err != nil {
			continue
		}
		messageID = strings.TrimSpace(messageID)
		assetID = strings.TrimSpace(assetID)
		// The asset id names the file; anything that is not a plain name is
		// not a file this import will read.
		if messageID == "" || assetID == "" || filepath.Base(assetID) != assetID {
			continue
		}
		image := qoderImage{MIME: strings.TrimSpace(mime)}
		path := filepath.Join(assetsDir, assetID+".bin")
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			image.Path = path
		}
		images[messageID] = append(images[messageID], image)
	}
	return index, images
}

// qoderBinding is one memory_scope_binding row joined with its anchor: the
// mirror directory a scope's memories are written to as .md files, and what the
// anchor says the scope is.
type qoderBinding struct {
	Mirror string
	// AnchorType is the anchor's type: "DIR" anchors a project path, every
	// other type (AGENT, URL, …) is a global scope.
	AnchorType  string
	AnchorValue string
}

// readQoderBindings reads memories/db/memory.db's scope bindings from a
// read-only snapshot. A database that is absent or unreadable yields nothing:
// the mirror directories and memory.md are still imported.
func readQoderBindings(root string) map[string]qoderBinding {
	bindings := map[string]qoderBinding{}
	db, cleanup, err := openSQLiteSnapshot(filepath.Join(root, "memories", "db", "memory.db"), "qoder-memory")
	if err != nil {
		return bindings
	}
	defer cleanup()
	defer db.Close()
	rows, err := db.Query(`SELECT b.scope, COALESCE(b.mirror_path,''), COALESCE(a.type,''), COALESCE(a.value,'') FROM memory_scope_binding b LEFT JOIN memory_anchor a ON a.anchor_id = b.anchor_id`)
	if err != nil {
		return bindings
	}
	defer rows.Close()
	for rows.Next() {
		var scope string
		var binding qoderBinding
		if err := rows.Scan(&scope, &binding.Mirror, &binding.AnchorType, &binding.AnchorValue); err != nil {
			continue
		}
		if strings.TrimSpace(scope) == "" {
			continue
		}
		bindings[scope] = binding
	}
	return bindings
}

// readQoderProjectMCP folds each project's own MCP files — <cwd>/.qoder/
// settings.json, then settings.local.json replacing it entry by entry — into
// the discovery. Only working directories the source names are considered, and
// one that no longer exists on disk is skipped: its project is not importable
// anyway.
func readQoderProjectMCP(data *qoderData) {
	seen := map[string]bool{}
	var cwds []string
	for _, row := range data.Index {
		cwd := strings.TrimSpace(row.Cwd)
		if cwd == "" || seen[cwd] {
			continue
		}
		seen[cwd] = true
		cwds = append(cwds, cwd)
	}
	for _, project := range data.Projects {
		for _, session := range project.Sessions {
			cwd := strings.TrimSpace(session.Cwd)
			if cwd == "" || seen[cwd] {
				continue
			}
			seen[cwd] = true
			cwds = append(cwds, cwd)
		}
	}
	sort.Strings(cwds)
	for _, cwd := range cwds {
		cwd = filepath.Clean(cwd)
		if !dirExists(cwd) {
			continue
		}
		servers := map[string]rawMCPServer{}
		disabled := map[string]bool{}
		for _, name := range []string{"settings.json", "settings.local.json"} {
			fileServers, fileDisabled, ok := qoderProjectSettings(filepath.Join(cwd, ".qoder", name))
			if !ok {
				continue
			}
			for serverName, server := range fileServers {
				// The local file replaces the shared entry whole, its
				// disabled state included.
				servers[serverName] = server
				if fileDisabled[serverName] {
					disabled[serverName] = true
				} else {
					delete(disabled, serverName)
				}
			}
		}
		if len(servers) == 0 {
			continue
		}
		data.ProjectMCP[cwd] = servers
		if len(disabled) > 0 {
			data.ProjectMCPDisabled[cwd] = disabled
		}
	}
}

// qoderProjectSettings decodes one of Qoder's own settings files: its
// mcpServers map, with entries marked disabled either on the entry itself or by
// name in the file's mcp.disabledProjectMcpServers. It reports whether the file
// existed and parsed.
func qoderProjectSettings(path string) (map[string]rawMCPServer, map[string]bool, bool) {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, false
	}
	var doc struct {
		MCPServers map[string]struct {
			rawMCPServer
			Disabled *bool `json:"disabled"`
		} `json:"mcpServers"`
		MCP *struct {
			DisabledProjectMcpServers []string `json:"disabledProjectMcpServers"`
		} `json:"mcp"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return nil, nil, false
	}
	servers := map[string]rawMCPServer{}
	disabled := map[string]bool{}
	for name, entry := range doc.MCPServers {
		if strings.TrimSpace(name) == "" {
			continue
		}
		servers[name] = entry.rawMCPServer
		if entry.Disabled != nil && *entry.Disabled {
			disabled[name] = true
		}
	}
	if doc.MCP != nil {
		for _, name := range doc.MCP.DisabledProjectMcpServers {
			if name = strings.TrimSpace(name); name != "" {
				disabled[name] = true
			}
		}
	}
	return servers, disabled, true
}

// readQoderMemories collects every memory an import would write, once per file:
// the global memory file, the mirror directories the scope bindings name, the
// projects' own memory directories, and the store's long-term rows that no
// mirror file covers.
func readQoderMemories(root string, data *qoderData, bindings map[string]qoderBinding) []memoryEntry {
	var out []memoryEntry
	seenPaths := map[string]bool{}
	addFile := func(path, scope, projectRoot, label string) {
		path = filepath.Clean(path)
		if seenPaths[path] {
			return
		}
		seenPaths[path] = true
		out = append(out, memoryEntry{Path: path, Scope: scope, ProjectRoot: projectRoot, Label: label})
	}
	addDir := func(dir, scope, projectRoot string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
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
			path := filepath.Join(dir, name)
			if body, err := os.ReadFile(path); err != nil || strings.TrimSpace(string(body)) == "" {
				continue
			}
			addFile(path, scope, projectRoot, memoryEntryLabel(root, memoryEntry{Path: path}))
		}
	}

	// The runtime's own global memory file.
	if path := filepath.Join(root, "memory.md"); fileHasText(path) {
		addFile(path, "global", "", "memory.md")
	}

	// The mirror directories, each once, in path order.
	mirrors := make([]string, 0, len(bindings))
	for _, binding := range bindings {
		if strings.TrimSpace(binding.Mirror) != "" {
			mirrors = append(mirrors, binding.Mirror)
		}
	}
	sort.Strings(mirrors)
	for _, mirror := range mirrors {
		if !dirExists(mirror) {
			continue
		}
		scope, projectRoot := "global", ""
		for _, binding := range bindings {
			if binding.Mirror == mirror && binding.AnchorType == "DIR" {
				scope, projectRoot = "project", strings.TrimSpace(binding.AnchorValue)
				break
			}
		}
		addDir(mirror, scope, projectRoot)
	}

	// Each project's own memory directory, once per working directory.
	for _, project := range data.Projects {
		if len(project.Memories) == 0 {
			continue
		}
		scope, projectRoot := "project", data.ProjectRoots[project.Dir]
		if strings.TrimSpace(projectRoot) == "" {
			scope = "global"
		}
		dir := filepath.Dir(project.Memories[0])
		addDir(dir, scope, projectRoot)
	}

	out = append(out, readQoderMemoryRows(data, bindings, seenPaths)...)
	return out
}

// readQoderMemoryRows turns the store's long-term rows into notes, skipping the
// ones a mirror file already carries (the row is the same memory the mirror
// directory holds as .md) and the ones the product archived.
func readQoderMemoryRows(data *qoderData, bindings map[string]qoderBinding, seenPaths map[string]bool) []memoryEntry {
	var out []memoryEntry
	db, cleanup, err := openSQLiteSnapshot(filepath.Join(data.Root, "memories", "db", "memory.db"), "qoder-memory")
	if err != nil {
		return out
	}
	defer cleanup()
	defer db.Close()
	rows, err := db.Query(`SELECT * FROM long_term_memory WHERE status = 'active' AND TRIM(content) <> '' ORDER BY updated_at, id`)
	if err != nil {
		return out
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return out
	}
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			continue
		}
		row := make(map[string]any, len(columns))
		for i, column := range columns {
			row[strings.ToLower(column)] = values[i]
		}
		content := qoderColumnText(row, "content")
		if strings.TrimSpace(content) == "" {
			continue
		}
		scope := qoderColumnText(row, "scope")
		id := qoderColumnText(row, "id")
		title := qoderColumnText(row, "title")
		if fileName := qoderColumnText(row, "file_name"); fileName != "" {
			// The international build has no file_name column at all, so this
			// is a CN-store check: a row the mirror already wrote as a file is
			// not listed twice.
			if binding, ok := bindings[scope]; ok && strings.TrimSpace(binding.Mirror) != "" {
				if seenPaths[filepath.Clean(filepath.Join(binding.Mirror, fileName))] {
					continue
				}
			}
		}
		entryScope, projectRoot := "global", ""
		if binding, ok := bindings[scope]; ok {
			if binding.AnchorType == "DIR" {
				entryScope = "project"
				projectRoot = strings.TrimSpace(binding.AnchorValue)
			}
		} else if filepath.IsAbs(strings.TrimSpace(scope)) {
			// A scope the store never bound is still a working directory when
			// it is spelled as one.
			entryScope = "project"
			projectRoot = filepath.Clean(scope)
		}
		noteName := title
		if strings.TrimSpace(noteName) == "" {
			noteName = fallbackTitle(content, id)
		}
		out = append(out, memoryEntry{
			Scope:       entryScope,
			ProjectRoot: projectRoot,
			Label:       strings.TrimSpace("memory.db " + title),
			Body: "# Qoder memory: " + title + "\n\n" + strings.TrimSpace(content) +
				"\n\n---\norigin: " + data.Brand.label + " memory " + id + "\n",
			NoteName: noteName,
			// The store's clock is unix seconds.
			NoteTime: time.Unix(qoderColumnInt64(row, "updated_at"), 0),
		})
	}
	return out
}

// qoderColumnText reads one scanned column as text, tolerating the numeric
// columns sqlite3 returns for an INTEGER column.
func qoderColumnText(row map[string]any, column string) string {
	switch value := row[column].(type) {
	case nil:
		return ""
	case string:
		return value
	case []byte:
		return string(value)
	default:
		return ""
	}
}

// qoderColumnInt64 reads one scanned column as an integer.
func qoderColumnInt64(row map[string]any, column string) int64 {
	switch value := row[column].(type) {
	case int64:
		return value
	case float64:
		return int64(value)
	default:
		return 0
	}
}

// fileHasText reports whether path is a file holding something other than
// whitespace.
func fileHasText(path string) bool {
	body, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(body)) != ""
}
