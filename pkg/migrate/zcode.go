// zcode.go discovers what a ZCode home holds.
//
// # The format (as of ZCode 4.2.0 / runtime 0.16–0.18)
//
// A0. The data root is ~/.zcode; the environment variable ZCODE_STORAGE_DIR
//
//	replaces the whole root. Under it: cli/ (the agent runtime: db/db.sqlite,
//	memories/, config.json, plugins/, artifacts/, exec/, image-cache/,
//	agents/, rollout/, log/), v2/ (the desktop app: setting.json,
//	provider_config.json, credentials.json, tasks-index.sqlite) and
//	workspace/. Only cli/ and v2/setting.json are read here.
//
// A1. The conversations live in one SQLite database, cli/db/db.sqlite, in the
//
//	OpenCode shape: session(id, project_id, parent_id, directory, title,
//	title_source, task_type, time_created/updated, time_archived,
//	time_deleted, permission, version), message(id, session_id,
//	time_created/updated, data, sequence) and part(id, message_id, session_id,
//	time_created/updated, data, sequence). The times are milliseconds.
//
//	Deletion is two-staged: a soft delete stamps session.time_deleted, and
//	the purge queue holds the session_id in session_purge; a live session is
//	one with time_deleted IS NULL and no purge row.
//
//	A message's data holds role, time{created,completed}, synthetic,
//	source, visibility ('user-visible' | 'model-only'), semantics{origin,
//	kind, uiVisibility, providerVisibility, transcriptVisibility} and, for
//	an assistant, modelId/providerId/model, path{cwd,root},
//	tokens{total,input,output,reasoning,cache{read,write}}, finish and
//	error. A user message adds contextSnapshot.envInfo{cwd,gitBranch},
//	metadata and summary{title,body}.
//
//	The runtime's own classification (its nw() function) is the one this
//	importer follows: a compact_summary (or any message with a summary) is
//	provider context only; a timeline_event that is not hidden is timeline
//	only; a real_user message that is not synthetic and not model-only is
//	real user input; an assistant reply whose ui and transcript visibility
//	are both visible is a visible assistant; anything else the provider
//	still sees is provider context only; and a fork notice or a hidden
//	synthetic message is neither.
//
//	A part's data holds text{text}, reasoning{text}, file{mime,filename,url,
//	source{path},metadata{originalUrl}}, tool{callID,declarationIndex,tool,
//	state{status,input,output,error,title,metadata,time{start,end}}},
//	step-start, step-finish, snapshot, patch, compaction{auto,trigger,phase,
//	compactReason,replace,timelineStatus,boundaryId,summaryMessageId,
//	tail_start_id,compactBoundary{boundaryId,preservedSegment{anchorMessageId,
//	headMessageId,tailMessageId}}}, timeline{timelineType}, subagent, agent
//	and retry. The tool call id is spelled callID in the library and callId
//	in the runtime protocol: both spellings are read.
//
//	A part is updated in place while a turn runs: its content grows, and
//	the same row changes again. An incremental import de-duplicates by
//	message id, so it cannot repair a half-written part — which is why a
//	running session is left out of this import entirely.
//
//	A compaction is a pair: an assistant timeline_event message carrying a
//	compaction part (boundaryId, summaryMessageId, replace:true) and the
//	user compact_summary message after it, whose summary.body holds the
//	summary and whose compaction part names the preserved segment
//	(anchorMessageId, headMessageId, tailMessageId).
//
// A2. A user image is a file part whose url is zcode-artifact://<session>/<id>.
//
//	The bytes live in cli/artifacts/<session>/ under a file name that
//	contains the id, and the file holds a data:<mime>;base64,… URL. A tool
//	output too large to inline is written to cli/exec/<session>/<callId>-
//	stdout.log and the tool output keeps a <persisted-output> preview that
//	names the file.
//
// A3. The memories are cli/memories/projects/<slug>-<16 hex>/memory/*.md plus
//
//	a MEMORY.md index. The directory name is the lowercased project name and
//	the first sixteen hex digits of the sha256 of the project path, so a
//	project that is no longer on disk still resolves. MEMORY.md is an index
//	and is not imported.
//
// A4. The skills are ~/.zcode/skills/*/SKILL.md and, with the roots
//
//	cli/config.json#skills.roots[] names, <root>/*/SKILL.md. The plugins
//	live in cli/plugins/cache/<marketplace>/<plugin>/<version>/, and the
//	plugin's own switches are cli/config.json#plugins (enabled, and
//	enabledPlugins{"<name>@<marketplace>": true}). The marketplace ZCode
//	ships itself is listed in cli/plugins/marketplaces/zcode-plugins-official/
//	bundled-marketplace.json#manifest.plugins[]: those plugins are excluded
//	whole.
//
// A5. The user-level MCP servers are cli/config.json#mcp.servers{<name>:…};
//
//	~/.agents/mcp.json#mcpServers is read only when that file names no
//	server at all. A project's own servers are <cwd>/.zcode/config.json#
//	mcp.servers, then <cwd>/zcode.json#mcp.servers, then <cwd>/.agents/
//	mcp.json#mcpServers — the first file that names a server wins.
//
// A6. The plan files are <cwd>/.zcode/plans/plan-<session id>.md, one per
//
//	session.
//
// A7. The input history is the input_history table: kind 'prompt' for a turn
//
//	the user started and 'steered_input' for one added mid-turn, both typed
//	by the user.
//
// Deliberately not read: v2/tasks-index.sqlite (the desktop task list),
// v2/provider_config.json and v2/credentials.json (providers and keys),
// cli/agents, cli/exec (except the spilled output a tool result names),
// cli/image-cache, cli/rollout, cli/log, backup/ and workspace/. The language
// servers ZCode registers for its plugins are not executed by it and are not
// imported either.
package migrate

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// zcodeSession is one conversation the product's database holds.
type zcodeSession struct {
	ID        string
	ParentID  string
	Directory string
	Title     string
	TaskType  string
	CreatedAt int64 // milliseconds
	UpdatedAt int64 // milliseconds
}

// zcodeData is what one ZCode home offers to import.
type zcodeData struct {
	Root string
	// DB is the read-only snapshot of the session database; nil when the
	// home holds none or it could not be opened.
	DB      *sql.DB
	cleanup func()
	// Degraded says what could not be read, one sentence each.
	Degraded []string
	// Sessions are the live conversations with messages, parents before
	// their children, in creation order.
	Sessions []zcodeSession
	// SkippedRunning are the conversations that are running right now, and
	// their children: their parts are written in place while the turn
	// runs, so a half-written part would never be corrected.
	SkippedRunning []zcodeSession
	// Sizes is each session's fingerprint: the characters its messages and
	// parts hold. It grows with the conversation, so it tells an
	// incremental import that the session changed.
	Sizes map[string]int64

	UserSkills   []claudePluginSkill
	PluginSkills []claudePluginSkill
	PluginMCP    []workbuddyPluginMCP

	UserMCP            map[string]rawMCPServer
	UserMCPDisabled    map[string]bool
	ProjectMCP         map[string]map[string]rawMCPServer
	ProjectMCPDisabled map[string]map[string]bool

	Memories []memoryEntry
	Plans    []claudePlan
	// PlanOwners maps a plan's name to the conversation that wrote it; a
	// plan whose session is unknown belongs to its project only.
	PlanOwners map[string]planOwner

	History      []claudeHistoryEntry
	HistoryLines int

	// GlobalInstructionsPath is <root>/AGENTS.md when it exists and holds
	// text.
	GlobalInstructionsPath string
}

// close releases the database snapshot and the temporary copy of it.
func (d *zcodeData) close() {
	if d == nil {
		return
	}
	if d.DB != nil {
		_ = d.DB.Close()
		d.DB = nil
	}
	if d.cleanup != nil {
		d.cleanup()
		d.cleanup = nil
	}
}

// discoverZCode reads a ZCode home: the conversations, the memories, the
// skills, the plugins, the MCP entries, the plan files and the input history.
// A home whose session database is missing still offers its assets.
func discoverZCode(root string) (*zcodeData, error) {
	data := &zcodeData{
		Root:               root,
		Sizes:              map[string]int64{},
		UserMCP:            map[string]rawMCPServer{},
		UserMCPDisabled:    map[string]bool{},
		ProjectMCP:         map[string]map[string]rawMCPServer{},
		ProjectMCPDisabled: map[string]map[string]bool{},
		PlanOwners:         map[string]planOwner{},
	}
	dbPath := filepath.Join(root, "cli", "db", "db.sqlite")
	db, cleanup, err := openSQLiteSnapshot(dbPath, "zcode")
	if err != nil {
		data.Degraded = append(data.Degraded,
			"session database unavailable ("+filepath.Base(dbPath)+": "+err.Error()+"); no conversations imported")
	} else {
		data.DB, data.cleanup = db, cleanup
		if err := readZCodeSessions(data); err != nil {
			data.close()
			return nil, err
		}
	}
	projects := zcodeProjectCandidates(data)
	data.Memories = zcodeMemories(root, projects)
	data.UserSkills = zcodeUserSkills(root)
	data.PluginSkills, data.PluginMCP = zcodePluginSkillsAndMCP(root)
	zcodeUserMCP(root, data)
	zcodeProjectMCP(projects, data)
	data.Plans, data.PlanOwners = zcodePlans(projects, data)
	if body, err := os.ReadFile(filepath.Join(root, "AGENTS.md")); err == nil && strings.TrimSpace(string(body)) != "" {
		data.GlobalInstructionsPath = filepath.Join(root, "AGENTS.md")
	}
	return data, nil
}

// readZCodeSessions reads the conversations, their sizes, the ones that are
// running right now and the input history.
func readZCodeSessions(data *zcodeData) error {
	ctx := context.Background()
	rows, err := data.DB.QueryContext(ctx, "SELECT s.id, COALESCE(s.parent_id,''), COALESCE(s.directory,''), COALESCE(s.title,''), COALESCE(s.task_type,'interactive'), COALESCE(s.time_created,0), COALESCE(s.time_updated,0) FROM session s WHERE s.time_deleted IS NULL AND NOT EXISTS (SELECT 1 FROM session_purge p WHERE p.session_id = s.id) ORDER BY s.time_created, s.id")
	if err != nil {
		return err
	}
	var all []zcodeSession
	for rows.Next() {
		var session zcodeSession
		if err := rows.Scan(&session.ID, &session.ParentID, &session.Directory, &session.Title,
			&session.TaskType, &session.CreatedAt, &session.UpdatedAt); err != nil {
			rows.Close()
			return err
		}
		all = append(all, session)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	// A conversation with no message was opened and never used: it is not a
	// candidate.
	spoken := map[string]bool{}
	messageRows, err := data.DB.QueryContext(ctx, "SELECT session_id, COALESCE(SUM(LENGTH(data)),0) FROM message GROUP BY session_id")
	if err != nil {
		return err
	}
	for messageRows.Next() {
		var id string
		var size int64
		if err := messageRows.Scan(&id, &size); err != nil {
			messageRows.Close()
			return err
		}
		spoken[id] = true
		data.Sizes[id] += size
	}
	if err := messageRows.Err(); err != nil {
		messageRows.Close()
		return err
	}
	messageRows.Close()
	partRows, err := data.DB.QueryContext(ctx, "SELECT session_id, COALESCE(SUM(LENGTH(data)),0) FROM part GROUP BY session_id")
	if err != nil {
		return err
	}
	for partRows.Next() {
		var id string
		var size int64
		if err := partRows.Scan(&id, &size); err != nil {
			partRows.Close()
			return err
		}
		data.Sizes[id] += size
	}
	if err := partRows.Err(); err != nil {
		partRows.Close()
		return err
	}
	partRows.Close()

	running := zcodeRunningSessions(data)

	// A child of a deleted conversation stands on its own.
	live := map[string]bool{}
	for _, session := range all {
		live[session.ID] = true
	}
	skipping := map[string]bool{}
	for i := range all {
		if all[i].ParentID != "" && !live[all[i].ParentID] {
			all[i].ParentID = ""
		}
	}
	for _, session := range all {
		if !spoken[session.ID] {
			continue
		}
		// A running conversation is left out, and so is every child of it:
		// their parts are written in place while the turn runs.
		if running[session.ID] || running[session.ParentID] || skipping[session.ParentID] {
			skipping[session.ID] = true
			data.SkippedRunning = append(data.SkippedRunning, session)
			continue
		}
		data.Sessions = append(data.Sessions, session)
	}
	return zcodeInputHistory(data)
}

// zcodeRunningSessions names the conversations a runtime holds right now: a
// turn in flight, or the session opened by a runtime. An older library has no
// such tables, and then nothing is running.
func zcodeRunningSessions(data *zcodeData) map[string]bool {
	out := map[string]bool{}
	ctx := context.Background()
	turnRows, err := data.DB.QueryContext(ctx, "SELECT DISTINCT session_id FROM turn_usage WHERE status = 'running'")
	if err != nil {
		if !strings.Contains(err.Error(), "no such table") {
			data.Degraded = append(data.Degraded, "turn_usage unreadable: "+err.Error())
		}
	} else {
		for turnRows.Next() {
			var id string
			if err := turnRows.Scan(&id); err == nil && id != "" {
				out[id] = true
			}
		}
		turnRows.Close()
	}
	presenceRows, err := data.DB.QueryContext(ctx, "SELECT DISTINCT session_id FROM session_runtime_presence")
	if err != nil {
		if !strings.Contains(err.Error(), "no such table") {
			data.Degraded = append(data.Degraded, "session_runtime_presence unreadable: "+err.Error())
		}
	} else {
		for presenceRows.Next() {
			var id string
			if err := presenceRows.Scan(&id); err == nil && id != "" {
				out[id] = true
			}
		}
		presenceRows.Close()
	}
	return out
}

// zcodeInputHistory reads the lines the user typed.
func zcodeInputHistory(data *zcodeData) error {
	ctx := context.Background()
	rows, err := data.DB.QueryContext(ctx, "SELECT COALESCE(text,''), COALESCE(time_created,0) FROM input_history ORDER BY time_created, id")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var text string
		var at int64
		if err := rows.Scan(&text, &at); err != nil {
			return err
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		data.History = append(data.History, claudeHistoryEntry{Display: text, Timestamp: at / 1000})
		data.HistoryLines++
	}
	return rows.Err()
}

// zcodeProjectCandidates lists the directories the conversations ran in and
// the ones the desktop app remembers, whether or not they are still on disk:
// a project that is gone still identifies its memories by its hash.
func zcodeProjectCandidates(data *zcodeData) []string {
	seen := map[string]bool{}
	var out []string
	add := func(path string) {
		path = strings.TrimSpace(path)
		if path == "" || seen[path] {
			return
		}
		seen[path] = true
		out = append(out, path)
	}
	for _, session := range data.Sessions {
		add(session.Directory)
	}
	for _, session := range data.SkippedRunning {
		add(session.Directory)
	}
	body, err := os.ReadFile(filepath.Join(data.Root, "v2", "setting.json"))
	if err != nil {
		sort.Strings(out)
		return out
	}
	var settings struct {
		RecentProjects []string `json:"recentProjects"`
		LastWorkspace  []struct {
			WorkspacePath string `json:"workspacePath"`
		} `json:"lastWorkspaceSession"`
	}
	if json.Unmarshal(body, &settings) == nil {
		for _, path := range settings.RecentProjects {
			add(path)
		}
		for _, entry := range settings.LastWorkspace {
			add(entry.WorkspacePath)
		}
	}
	sort.Strings(out)
	return out
}

// zcodeProjectHash is the runtime's identity of a project: the first sixteen
// hex digits of the sha256 of its path. On Windows the path is lowercased
// first, as the runtime does.
func zcodeProjectHash(path string) string {
	clean := filepath.Clean(strings.TrimSpace(path))
	if runtime.GOOS == "windows" {
		clean = strings.ToLower(clean)
	}
	sum := sha256.Sum256([]byte(clean))
	return hex.EncodeToString(sum[:])[:16]
}

// zcodeProjectSlug is the runtime's name of a project: its lowercased base
// name, truncated to forty-eight characters.
func zcodeProjectSlug(path string) string {
	base := strings.ToLower(filepath.Base(filepath.Clean(strings.TrimSpace(path))))
	runes := []rune(base)
	if len(runes) > 48 {
		base = string(runes[:48])
	}
	return base
}

// zcodeMemories reads the project memory directories. MEMORY.md is the
// directory's index and is not imported.
func zcodeMemories(root string, projects []string) []memoryEntry {
	out := []memoryEntry{}
	base := filepath.Join(root, "cli", "memories", "projects")
	dirs, err := os.ReadDir(base)
	if err != nil {
		return out
	}
	names := make([]string, 0, len(dirs))
	for _, entry := range dirs {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		slug, hash, ok := splitZCodeMemoryDir(name)
		if !ok {
			continue
		}
		memoryDir := filepath.Join(base, name, "memory")
		files, err := os.ReadDir(memoryDir)
		if err != nil {
			continue
		}
		noteNames := make([]string, 0, len(files))
		for _, file := range files {
			if file.IsDir() || !strings.HasSuffix(file.Name(), ".md") || file.Name() == "MEMORY.md" {
				continue
			}
			noteNames = append(noteNames, file.Name())
		}
		sort.Strings(noteNames)
		project := ""
		for _, candidate := range projects {
			if zcodeProjectHash(candidate) == hash && zcodeProjectSlug(candidate) == slug {
				project = candidate
				break
			}
		}
		for _, note := range noteNames {
			path := filepath.Join(memoryDir, note)
			label := filepath.Join("cli", "memories", "projects", name, "memory", note)
			out = append(out, memoryEntry{
				Path:        path,
				ProjectRoot: project,
				Scope:       "project",
				Label:       label,
			})
		}
	}
	return out
}

// splitZCodeMemoryDir splits a memory directory's name into the project name
// and the project's hash.
func splitZCodeMemoryDir(name string) (slug, hash string, ok bool) {
	cut := strings.LastIndex(name, "-")
	if cut <= 0 || cut+1 >= len(name) {
		return "", "", false
	}
	slug, hash = name[:cut], name[cut+1:]
	if len(hash) != 16 {
		return "", "", false
	}
	for _, r := range hash {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return "", "", false
		}
	}
	return slug, hash, true
}

// zcodeUserSkills lists the user's own skills: the skills directory of the
// home and every root the configuration names.
func zcodeUserSkills(root string) []claudePluginSkill {
	out := append([]claudePluginSkill{}, userSkillsIn(root)...)
	for _, extra := range zcodeSkillRoots(root) {
		entries, err := os.ReadDir(extra)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			dir := filepath.Join(extra, entry.Name())
			if info, err := os.Stat(filepath.Join(dir, "SKILL.md")); err != nil || info.IsDir() {
				continue
			}
			out = append(out, claudePluginSkill{Name: entry.Name(), Dir: dir})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// zcodeSkillRoots reads the extra skill roots the configuration names.
func zcodeSkillRoots(root string) []string {
	body, err := os.ReadFile(filepath.Join(root, "cli", "config.json"))
	if err != nil {
		return nil
	}
	var doc struct {
		Skills struct {
			Roots []string `json:"roots"`
		} `json:"skills"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return nil
	}
	var out []string
	for _, path := range doc.Skills.Roots {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		if !dirExists(path) {
			continue
		}
		out = append(out, path)
	}
	return out
}

// zcodePluginSkillsAndMCP lists the skills and the MCP entries of the plugins
// the user enabled from a marketplace ZCode does not ship. A bundled plugin is
// excluded whole, and a plugin that was never enabled is not a candidate.
func zcodePluginSkillsAndMCP(root string) ([]claudePluginSkill, []workbuddyPluginMCP) {
	var skills []claudePluginSkill
	var pluginMCP []workbuddyPluginMCP
	enabled := zcodeEnabledPlugins(root)
	if len(enabled) == 0 {
		return skills, pluginMCP
	}
	bundled := zcodeBundledPlugins(root)
	cacheDir := filepath.Join(root, "cli", "plugins", "cache")
	marketplaces, err := os.ReadDir(cacheDir)
	if err != nil {
		return skills, pluginMCP
	}
	names := make([]string, 0, len(marketplaces))
	for _, entry := range marketplaces {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	for _, marketplace := range names {
		plugins, err := os.ReadDir(filepath.Join(cacheDir, marketplace))
		if err != nil {
			continue
		}
		pluginNames := make([]string, 0, len(plugins))
		for _, entry := range plugins {
			if entry.IsDir() {
				pluginNames = append(pluginNames, entry.Name())
			}
		}
		sort.Strings(pluginNames)
		for _, plugin := range pluginNames {
			if bundled[plugin] && marketplace == zcodeBundledMarketplace {
				// A plugin ZCode ships itself runs on its own runtime:
				// its skills and its MCP entries are not the user's to
				// move.
				continue
			}
			if !enabled[plugin+"@"+marketplace] {
				continue
			}
			skills = append(skills, pluginSkillsFor(cacheDir, marketplace, plugin)...)
			dir := highestPluginVersionDir(filepath.Join(cacheDir, marketplace, plugin))
			if dir == "" {
				continue
			}
			servers := map[string]rawMCPServer{}
			disabled := map[string]bool{}
			if !mcpServersFromFile(filepath.Join(dir, ".mcp.json"), servers, disabled) {
				for _, manifest := range []string{
					filepath.Join(dir, ".zcode-plugin", "plugin.json"),
					filepath.Join(dir, ".claude-plugin", "plugin.json"),
				} {
					if mcpServersFromFile(manifest, servers, disabled) {
						break
					}
				}
			}
			if len(servers) == 0 {
				continue
			}
			pluginMCP = append(pluginMCP, workbuddyPluginMCP{Plugin: plugin, InstallPath: dir, Servers: servers})
		}
	}
	sort.Slice(skills, func(i, j int) bool { return skills[i].Name < skills[j].Name })
	sort.Slice(pluginMCP, func(i, j int) bool { return pluginMCP[i].Plugin < pluginMCP[j].Plugin })
	return skills, pluginMCP
}

// zcodeBundledMarketplace is the marketplace ZCode ships its own plugins from.
const zcodeBundledMarketplace = "zcode-plugins-official"

// zcodeEnabledPlugins reads the plugin switches: plugins.enabled (true unless
// it says otherwise) and plugins.enabledPlugins{"<name>@<marketplace>": true}.
func zcodeEnabledPlugins(root string) map[string]bool {
	out := map[string]bool{}
	body, err := os.ReadFile(filepath.Join(root, "cli", "config.json"))
	if err != nil {
		return out
	}
	var doc struct {
		Plugins struct {
			Enabled        *bool           `json:"enabled"`
			EnabledPlugins map[string]bool `json:"enabledPlugins"`
		} `json:"plugins"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return out
	}
	if doc.Plugins.Enabled != nil && !*doc.Plugins.Enabled {
		return out
	}
	for key, on := range doc.Plugins.EnabledPlugins {
		if on {
			out[key] = true
		}
	}
	return out
}

// zcodeBundledPlugins names the plugins ZCode ships itself.
func zcodeBundledPlugins(root string) map[string]bool {
	out := map[string]bool{}
	body, err := os.ReadFile(filepath.Join(root, "cli", "plugins", "marketplaces", zcodeBundledMarketplace, "bundled-marketplace.json"))
	if err != nil {
		return out
	}
	var doc struct {
		Manifest struct {
			Plugins []struct {
				Name string `json:"name"`
			} `json:"plugins"`
		} `json:"manifest"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return out
	}
	for _, plugin := range doc.Manifest.Plugins {
		if name := strings.TrimSpace(plugin.Name); name != "" {
			out[name] = true
		}
	}
	return out
}

// zcodeUserMCP reads the user-level MCP servers: the home's configuration
// first, and the shared agents file only when the configuration names none.
func zcodeUserMCP(root string, data *zcodeData) {
	count, _ := zcodeMCPServersInto(filepath.Join(root, "cli", "config.json"), data.UserMCP, data.UserMCPDisabled)
	if count > 0 {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return
	}
	mcpServersFromFile(filepath.Join(home, ".agents", "mcp.json"), data.UserMCP, data.UserMCPDisabled)
}

// zcodeMCPServersInto decodes one configuration file's mcp.servers block into
// servers and the names it disables. It reports how many servers the file
// named and whether the file could be read at all.
func zcodeMCPServersInto(path string, servers map[string]rawMCPServer, disabled map[string]bool) (int, bool) {
	body, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	var doc struct {
		MCP struct {
			Servers map[string]struct {
				Type    string            `json:"type"`
				Command string            `json:"command"`
				Args    []string          `json:"args"`
				Env     map[string]string `json:"env"`
				URL     string            `json:"url"`
				Headers map[string]string `json:"headers"`
				Enabled *bool             `json:"enabled"`
			} `json:"servers"`
		} `json:"mcp"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return 0, false
	}
	count := 0
	for name, entry := range doc.MCP.Servers {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		server := rawMCPServer{
			Type:    strings.TrimSpace(entry.Type),
			Command: entry.Command,
			Args:    entry.Args,
			Env:     entry.Env,
			URL:     entry.URL,
			Headers: entry.Headers,
		}
		if server.Type == "" {
			switch {
			case server.URL != "":
				server.Type = "http"
			case server.Command != "":
				server.Type = "stdio"
			}
		}
		servers[name] = server
		if entry.Enabled != nil && !*entry.Enabled {
			disabled[name] = true
		}
		count++
	}
	return count, true
}

// zcodeProjectMCP reads each project's own MCP servers: the first file that
// names a server wins.
func zcodeProjectMCP(projects []string, data *zcodeData) {
	for _, cwd := range projects {
		if !dirExists(cwd) {
			continue
		}
		servers := map[string]rawMCPServer{}
		disabled := map[string]bool{}
		found := false
		for _, candidate := range []string{
			filepath.Join(cwd, ".zcode", "config.json"),
			filepath.Join(cwd, "zcode.json"),
		} {
			count, ok := zcodeMCPServersInto(candidate, servers, disabled)
			if ok && count > 0 {
				found = true
				break
			}
		}
		if !found {
			agents := map[string]rawMCPServer{}
			agentsOff := map[string]bool{}
			if mcpServersFromFile(filepath.Join(cwd, ".agents", "mcp.json"), agents, agentsOff) && len(agents) > 0 {
				servers, disabled = agents, agentsOff
				found = true
			}
		}
		if !found {
			continue
		}
		data.ProjectMCP[cwd] = servers
		data.ProjectMCPDisabled[cwd] = disabled
	}
}

// zcodePlans reads the plan files each project holds. A plan belongs to the
// conversation it was written for; one whose conversation is unknown belongs
// to its project alone.
func zcodePlans(projects []string, data *zcodeData) ([]claudePlan, map[string]planOwner) {
	plans := []claudePlan{}
	owners := map[string]planOwner{}
	sessions := map[string]bool{}
	for _, session := range data.Sessions {
		sessions[session.ID] = true
	}
	for _, cwd := range projects {
		if !dirExists(cwd) {
			continue
		}
		dir := filepath.Join(cwd, ".zcode", "plans")
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasPrefix(entry.Name(), "plan-") && strings.HasSuffix(entry.Name(), ".md") {
				names = append(names, entry.Name())
			}
		}
		sort.Strings(names)
		for _, file := range names {
			name := strings.TrimSuffix(file, ".md")
			plans = append(plans, claudePlan{Name: name, Path: filepath.Join(dir, file)})
			owner := planOwner{Cwd: cwd}
			if session := strings.TrimPrefix(name, "plan-"); sessions[session] {
				owner.TargetID = claudeSessionTarget(session)
			}
			owners[name] = owner
		}
	}
	return plans, owners
}

// zcodeSourceCounts counts what an import of a ZCode home would read, in the
// terms every other source uses.
func zcodeSourceCounts(root string) (sourceCounts, error) {
	data, err := discoverZCode(root)
	if err != nil {
		return sourceCounts{}, err
	}
	defer data.close()
	counts := sourceCounts{Memories: len(data.Memories), HistoryLines: data.HistoryLines}
	for _, session := range data.Sessions {
		if session.ParentID == "" {
			counts.Sessions++
			continue
		}
		counts.Subagents++
	}
	counts.MCPServers += len(data.UserMCP)
	for _, servers := range data.ProjectMCP {
		counts.MCPServers += len(servers)
	}
	for _, plugin := range data.PluginMCP {
		counts.MCPServers += len(plugin.Servers)
	}
	return counts, nil
}
