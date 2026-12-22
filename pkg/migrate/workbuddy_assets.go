package migrate

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
)

// workbuddy_assets.go imports the WorkBuddy-side assets: the import units
// (conversations and their subagent transcripts), memories, plugin skills,
// plan files and MCP entries. The discovery it reads is workbuddy.go's.

// workbuddyUnits expands the discovered projects into import units, parents
// before children. A session the product deleted is not a candidate at all: its
// transcript may still be on disk, but the source no longer shows it, so
// importing it would resurrect a conversation the user removed.
func workbuddyUnits(data *workbuddyData, opts *Options) []sessionUnit {
	units := []sessionUnit{}
	for _, project := range data.Projects {
		for _, session := range project.Sessions {
			row := data.Index[session.SessionID]
			if row.Deleted {
				continue
			}
			parent := sessionUnit{
				Path:     session.Path,
				TargetID: claudeSessionTarget(session.SessionID),
				Bytes:    session.Bytes,
				MtimeMs:  session.MtimeMs,
				// The index's title is authoritative; custom_title is the
				// user's own renaming and wins over the generated one.
				Title: firstNonEmptyStr(row.CustomTitle, row.Title),
				Cwd:   firstNonEmptyStr(row.Cwd, session.Cwd, project.RealPath),
				// The index's clock is milliseconds.
				FirstSeen: row.CreatedAt / 1000,
				LastSeen:  row.UpdatedAt / 1000,
			}
			units = append(units, parent)
			if len(session.Subagents) == 0 {
				continue
			}
			// A subagent's title is the description of the dispatch that
			// spawned it; the product writes no sidecar to hold it.
			titles := agentDescriptions(session.Path)
			for _, sub := range session.Subagents {
				units = append(units, sessionUnit{
					Path:     sub.Path,
					TargetID: claudeSubagentTarget(session.SessionID, sub.AgentID),
					ParentID: parent.TargetID,
					IsChild:  true,
					Bytes:    sub.Bytes,
					MtimeMs:  sub.MtimeMs,
					Title:    titles[sub.AgentID],
					// The child ran where its parent ran, so it binds to the
					// same project.
					Cwd: parent.Cwd,
				})
			}
		}
	}
	return scopeUnitsToProject(units, opts)
}

// scopeUnitsToProject narrows units to the project the import was launched
// from, and heals the parent links the filter can cut: a dangling
// parent_session_id would point at a row that never lands.
func scopeUnitsToProject(units []sessionUnit, opts *Options) []sessionUnit {
	if opts.OnlyProject && strings.TrimSpace(opts.CurrentProjectRoot) != "" {
		filtered := units[:0]
		for _, unit := range units {
			if unit.Cwd == "" || !strings.EqualFold(memory.ProjectRoot(unit.Cwd), memory.ProjectRoot(opts.CurrentProjectRoot)) {
				continue
			}
			filtered = append(filtered, unit)
		}
		units = filtered
		present := make(map[string]bool, len(units))
		for _, unit := range units {
			present[unit.TargetID] = true
		}
		for i := range units {
			if units[i].ParentID != "" && !present[units[i].ParentID] {
				units[i].ParentID = ""
				units[i].IsChild = false
			}
		}
	}
	return orderUnitsParentsFirst(units)
}

// agentDescriptions maps a subagent's file stem ("agent-<uuid>") to the
// description of the Agent call that spawned it. The pairing is the only
// parent-to-child edge the format carries: the call's own arguments hold the
// description, and the call's result names the agent transcript.
func agentDescriptions(path string) map[string]string {
	out := map[string]string{}
	file, err := os.Open(path)
	if err != nil {
		return out
	}
	defer file.Close()
	descriptions := map[string]string{}
	reader := bufio.NewReaderSize(file, 1<<20)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			var record workbuddyRecord
			if json.Unmarshal(line, &record) == nil {
				callID := strings.TrimSpace(record.CallID)
				switch strings.TrimSpace(record.Type) {
				case "function_call":
					if strings.TrimSpace(record.Name) == "Agent" {
						var args struct {
							Description string `json:"description"`
						}
						if json.Unmarshal([]byte(record.Arguments), &args) == nil {
							if description := strings.TrimSpace(args.Description); description != "" {
								descriptions[callID] = description
							}
						}
					}
				case "function_call_result":
					if record.ProviderData == nil || record.ProviderData.ToolResult == nil || record.ProviderData.ToolResult.SubAgent == nil {
						continue
					}
					agent := strings.TrimSpace(record.ProviderData.ToolResult.SubAgent.SessionID)
					description := descriptions[callID]
					if agent != "" && description != "" {
						out[agent] = description
					}
				}
			}
		}
		if err != nil {
			break
		}
	}
	return out
}

// importWorkBuddyMemories writes the source's memory notes through the scoped
// note store: the user profile, the global memory directory, the per-project
// work logs, and the Claude-shaped project memory files. A note the store
// already holds is reported as skipped, never overwritten.
//
// The user profile is a file with no front matter of its own, so its note body
// is assembled here: the product's machine block is the authoritative text.
func importWorkBuddyMemories(ctx context.Context, data *workbuddyData, opts *Options, progress func(Progress)) ([]MemoryOutcome, error) {
	entries := make([]memoryEntry, 0, len(data.Memories))
	profileDir := filepath.Join(data.Root, "memory")
	for _, memory := range data.Memories {
		entry := memoryEntry{
			Path: memory.Path, ProjectRoot: memory.ProjectRoot, Scope: memory.Scope,
			Label: filepath.Base(memory.Path),
		}
		if filepath.Dir(memory.Path) == profileDir {
			entry.NoteName = "workbuddy user memory"
			entry.NoteTime = opts.now()
			if info, err := os.Stat(memory.Path); err == nil {
				entry.NoteTime = info.ModTime()
			}
			body, err := os.ReadFile(memory.Path)
			if err != nil {
				entry.Unreadable = true
			} else {
				entry.Body = "# WorkBuddy user memory\n\n" + strings.TrimSpace(workbuddyMemoryBlock(string(body))) +
					"\n\n---\norigin: workbuddy memory " + filepath.Base(memory.Path) + "\n"
			}
		}
		entries = append(entries, entry)
	}
	return importMemoryEntries(ctx, data.Root, entries, "workbuddy", opts, progress)
}

// importMemoryEntries writes memory entries through the scoped note store, the
// one path every source's memories share: an entry is placed in the global or
// the project scope, a note the store already holds is reported skipped and
// never overwritten, and a dry run counts exactly what a real run would write.
// root is the source home the entries came from (their labels are relative to
// it); origin names the source in each note's trailing attribution line.
func importMemoryEntries(ctx context.Context, root string, entries []memoryEntry, origin string, opts *Options, progress func(Progress)) ([]MemoryOutcome, error) {
	out := []MemoryOutcome{}
	roots, rootsErr := memory.ResolveRootsForAgent(opts.AgentWorkspace)
	globalRoot := memory.Root{}
	if rootsErr == nil {
		globalRoot = roots.Scope(memory.GlobalScope())
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if opts.OnlyProject && entry.Scope == "project" &&
			!strings.EqualFold(memory.ProjectRoot(entry.ProjectRoot), memory.ProjectRoot(opts.CurrentProjectRoot)) {
			continue
		}
		label := memoryEntryLabel(root, entry)
		if progress != nil {
			progress(Progress{Stage: "memories", Detail: entry.Label})
		}
		outcome := MemoryOutcome{ProjectDir: label, Scope: entry.Scope}
		// A note assembled from the source's store has no file to name; its
		// note-store filename is the closest thing it has.
		sourceName := func() string {
			if entry.NoteName != "" {
				return memoryNoteName(entry.NoteTime, entry.NoteName)
			}
			return filepath.Base(entry.Path)
		}
		if rootsErr != nil {
			outcome.Reason = "agent workspace unavailable; notes not written"
			// A file-backed entry is named by its source file, as it always
			// was; only a note assembled from the source's store has no file
			// and falls back to its note-store name.
			name := filepath.Base(entry.Path)
			if entry.Path == "" {
				name = sourceName()
			}
			outcome.Skipped = append(outcome.Skipped, name)
			out = append(out, outcome)
			continue
		}
		scope := memory.AdHocNoteScopeGlobal
		backend := memory.NewScoped("", globalRoot.MemoryRoot)
		targetDir := globalRoot.MemoryRoot
		resolved := ""
		if entry.Scope == "project" {
			projectScope, ok := memory.ProjectScope(memory.ProjectKey(entry.ProjectRoot))
			if !ok {
				outcome.Reason = "project path unresolved; note written to the global scope — move it from there if you can place the project"
				entry.Scope = "global"
			} else {
				root := roots.Scope(projectScope)
				backend = memory.NewScoped(root.MemoryRoot, globalRoot.MemoryRoot)
				scope = memory.AdHocNoteScopeProject
				targetDir = root.MemoryRoot
				resolved = memory.ProjectRoot(entry.ProjectRoot)
				outcome.ResolvedPath = resolved
			}
		}
		fromStore := entry.NoteName != ""
		var filename string
		if fromStore {
			filename = memoryNoteName(entry.NoteTime, entry.NoteName)
		} else {
			filename, _ = planMemoryNote(roots, globalRoot, resolved, entry.Path, opts.now())
		}
		if entry.Unreadable {
			outcome.Skipped = append(outcome.Skipped, filename)
			out = append(out, outcome)
			continue
		}
		if _, err := os.Stat(filepath.Join(targetDir, "extensions", "ad_hoc", "notes", filename)); err == nil {
			outcome.Skipped = append(outcome.Skipped, filename)
			out = append(out, outcome)
			continue
		}
		if opts.DryRun {
			outcome.Written = append(outcome.Written, filename)
			out = append(out, outcome)
			continue
		}
		if fromStore {
			if _, err := backend.AddAdHocNote(scope, filename, entry.Body); err != nil {
				outcome.Skipped = append(outcome.Skipped, filename)
				out = append(out, outcome)
				continue
			}
			outcome.Written = append(outcome.Written, filename)
			out = append(out, outcome)
			continue
		}
		name, err := importMemoryNote(backend, scope, entry.Path, origin, opts.now())
		if err != nil {
			outcome.Skipped = append(outcome.Skipped, name)
			out = append(out, outcome)
			continue
		}
		outcome.Written = append(outcome.Written, name)
		out = append(out, outcome)
	}
	return out, nil
}

// importWorkBuddyGlobalInstructions writes the source's user instruction file
// (AGENTS.md at the home root, which the engine hot-loads) as a global-scope
// note — the same branch the other two sources implement (§4.7).
func importWorkBuddyGlobalInstructions(data *workbuddyData, opts *Options) MemoryOutcome {
	outcome := MemoryOutcome{ProjectDir: "AGENTS.md", Scope: "global"}
	body, err := os.ReadFile(data.GlobalInstructionsPath)
	if err != nil || strings.TrimSpace(string(body)) == "" {
		outcome.Reason = "empty or absent at the source"
		return outcome
	}
	filename, note := globalInstructionsNote("workbuddy", "AGENTS.md", data.Root, string(body), opts.now())
	outcome.ResolvedPath = "global scope"
	if opts.DryRun {
		outcome.Written = append(outcome.Written, filename)
		return outcome
	}
	roots, rootsErr := memory.ResolveRootsForAgent(opts.AgentWorkspace)
	if rootsErr != nil {
		outcome.Reason = "agent workspace unavailable; note not written"
		return outcome
	}
	globalRoot := roots.Scope(memory.GlobalScope())
	backend := memory.NewScoped(globalRoot.MemoryRoot, globalRoot.MemoryRoot)
	if _, err := backend.AddAdHocNote(memory.AdHocNoteScopeGlobal, filename, note); err != nil {
		outcome.Reason = err.Error()
		return outcome
	}
	outcome.Written = append(outcome.Written, filename)
	return outcome
}

// memoryEntryLabel names one source memory in the report: its path under the
// source home when it has one, else its path in the project.
func memoryEntryLabel(root string, entry memoryEntry) string {
	if entry.Path == "" {
		if entry.Label != "" {
			return entry.Label
		}
		return entry.NoteName
	}
	if rel, err := filepath.Rel(root, entry.Path); err == nil && !strings.HasPrefix(rel, "..") {
		// The label is report text, not an OS path: keep the source file's
		// slash convention so the render and its tests read the same on every
		// platform.
		return filepath.ToSlash(rel)
	}
	return entry.Path
}

// memoryNoteName is the note-store filename for a note that carries no front
// matter of its own (a source's user profile, one of its store's rows): named
// after the source's clock for it and the note's title, the way every other
// imported note is.
func memoryNoteName(at time.Time, name string) string {
	return at.UTC().Format("2006-01-02T15-04-05") + "-" + slugForNote(name) + ".md"
}

// importWorkBuddySkills copies the user's own skills and those of the enabled
// plugins from marketplaces WorkBuddy does not ship. Nothing is explained in
// the report: a built-in plugin is not a candidate, and an item that was
// already installed keeps the shared skipped/up-to-date semantics.
func importWorkBuddySkills(data *workbuddyData, opts *Options, progress func(Progress)) []SkillOutcome {
	candidates := append(append([]claudePluginSkill{}, data.UserSkills...), data.PluginSkills...)
	return importSkillsFrom(candidates, opts, progress, nil)
}

// planOwner is the conversation a plan file belongs to: the import unit that
// mentioned it and the working directory its project hangs off.
type planOwner struct {
	TargetID string
	// Cwd is the conversation's working directory, the project the plan
	// belongs to.
	Cwd string
}

// importWorkBuddyPlans copies the source's plan files into forebrain's plan
// store, attributed by the transcripts that mention them.
func importWorkBuddyPlans(data *workbuddyData, opts *Options, progress func(Progress)) []PlanOutcome {
	return copyPlanFiles(data.Plans, workbuddyPlanOwners(data), opts, progress)
}

// copyPlanFiles copies plan files into forebrain's plan store. A plan file's
// name is random, so attribution reads the transcripts: the first conversation
// (in project, then session order) that names the file owns it. Nothing here
// depends on a parse result, so an incremental run that fast-path-skips every
// conversation still attributes plans exactly as the first run did.
func copyPlanFiles(plans []claudePlan, owners map[string]planOwner, opts *Options, progress func(Progress)) []PlanOutcome {
	out := []PlanOutcome{}
	if len(plans) == 0 {
		return out
	}
	workspace := strings.TrimSpace(opts.AgentWorkspace)
	if workspace == "" {
		for _, plan := range plans {
			out = append(out, PlanOutcome{Name: plan.Name, Status: "skipped", Detail: "agent workspace unavailable"})
		}
		return out
	}
	for _, plan := range plans {
		if progress != nil {
			progress(Progress{Stage: "plans", Detail: plan.Name})
		}
		body, err := os.ReadFile(plan.Path)
		if err != nil {
			out = append(out, PlanOutcome{Name: plan.Name, Status: "skipped", Detail: err.Error()})
			continue
		}
		normalized := string(bytes.TrimRight(body, "\n")) + "\n"
		owner, ok := owners[plan.Name]
		if !ok {
			outcome, _ := writeExtractedPlan(workspace, "", "", "", plan.Name, normalized, opts.DryRun)
			if outcome.Status == "installed" {
				outcome.Detail += " (no conversation mentioned this plan)"
			}
			out = append(out, outcome)
			continue
		}
		outcome, _ := writeExtractedPlan(workspace, memory.ProjectRoot(owner.Cwd), memory.ProjectKey(owner.Cwd), owner.TargetID, plan.Name, normalized, opts.DryRun)
		out = append(out, outcome)
	}
	return out
}

// workbuddyPlanOwners maps each plan's name to the conversation whose
// transcript mentions its file, scanning each transcript once.
func workbuddyPlanOwners(data *workbuddyData) map[string]planOwner {
	owners := map[string]planOwner{}
	names := make([]string, 0, len(data.Plans))
	for _, plan := range data.Plans {
		names = append(names, plan.Name)
	}
	if len(names) == 0 {
		return owners
	}
	for _, project := range data.Projects {
		for _, session := range project.Sessions {
			if len(owners) == len(names) {
				return owners
			}
			row := data.Index[session.SessionID]
			if row.Deleted {
				continue
			}
			cwd := firstNonEmptyStr(row.Cwd, session.Cwd, project.RealPath)
			for _, name := range transcriptPlanMentions(session.Path, names) {
				if _, taken := owners[name]; taken {
					continue
				}
				owners[name] = planOwner{TargetID: claudeSessionTarget(session.SessionID), Cwd: cwd}
			}
		}
	}
	return owners
}

// transcriptPlanMentions reports which of the named plan files a transcript
// names, in the order they first appear. The name is what the product records
// (a plan-mode call's path, or a command that reads the file), so a byte
// search over the transcript lines is the honest test.
func transcriptPlanMentions(path string, names []string) []string {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	needles := make([]string, len(names))
	for i, name := range names {
		needles[i] = name + ".md"
	}
	found := make([]bool, len(names))
	var hits []string
	reader := bufio.NewReaderSize(file, 1<<20)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			for i, needle := range needles {
				if found[i] || !bytes.Contains(line, []byte(needle)) {
					continue
				}
				found[i] = true
				hits = append(hits, names[i])
			}
		}
		if err != nil {
			break
		}
	}
	return hits
}

// mcpCandidate is one user-level MCP entry an import offers to forebrain.yaml:
// its name, its source shape, and whether the source disabled it.
type mcpCandidate struct {
	name     string
	server   rawMCPServer
	disabled bool
}

// importWorkBuddyUserMCP appends the user-level MCP entries — mcp.json,
// .codebuddy.json and the enabled non-built-in plugins' own files — to
// forebrain.yaml's global list.
func importWorkBuddyUserMCP(data *workbuddyData, opts *Options) ([]MCPOutcome, []string, error) {
	var candidates []mcpCandidate
	names := make([]string, 0, len(data.UserMCP))
	for name := range data.UserMCP {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		candidates = append(candidates, mcpCandidate{name: name, server: data.UserMCP[name], disabled: data.UserMCPDisabled[name]})
	}
	for _, plugin := range data.PluginMCP {
		names := make([]string, 0, len(plugin.Servers))
		for name := range plugin.Servers {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			// A plugin's entry is written with its own install root in place
			// of ${CODEBUDDY_PLUGIN_ROOT} (owner decision 2026-12-01). A
			// plugin the source recorded without an install path keeps the
			// marker: replacing it with "" would rewrite the command.
			server := plugin.Servers[name]
			if plugin.InstallPath != "" {
				server = expandWorkbuddyPluginRoot(server, plugin.InstallPath)
			}
			candidates = append(candidates, mcpCandidate{name: name, server: server})
		}
	}
	return appendUserMCP(candidates, opts)
}

// appendUserMCP appends the candidates to forebrain.yaml's global MCP list:
// append-only, same-name entries skipped, an entry the source disabled written
// disabled. The user-level servers are the agents section's shared list,
// stored in the state database like every configuration write (plan 188 W11);
// the file is not touched.
func appendUserMCP(candidates []mcpCandidate, opts *Options) ([]MCPOutcome, []string, error) {
	out := []MCPOutcome{}
	notices := []string{}
	if len(candidates) == 0 {
		return out, notices, nil
	}
	changed := false
	ctx := context.Background()
	handled := map[string]bool{}
	appendServers := func(servers *[]appcfg.MCPServerConfig) {
		for _, entry := range candidates {
			if handled[entry.name] {
				// The same name from two places (a user file and a plugin)
				// is one entry; the first one seen is the source's own.
				continue
			}
			handled[entry.name] = true
			exists := false
			for _, existing := range *servers {
				if mcp.SameServerName(existing.Name, entry.name) {
					exists = true
					break
				}
			}
			if exists {
				out = append(out, MCPOutcome{Name: entry.name, Scope: "global", Status: "skipped", Detail: "an entry with this name is already configured; not overwritten"})
				continue
			}
			cfg := convertMCPServer(entry.name, entry.server)
			detail := describeMCPServer(entry.server)
			if entry.disabled {
				off := false
				cfg.Enabled = &off
				detail += " (disabled at the source)"
			}
			*servers = append(*servers, cfg)
			changed = true
			out = append(out, MCPOutcome{Name: entry.name, Scope: "global", Status: "written", Detail: detail})
		}
	}
	if opts.DryRun {
		if err := sectionDryRun(ctx, opts, "agents", func(cur *appcfg.AgentsSection) error {
			appendServers(&cur.Defaults.MCPServers)
			return nil
		}); err != nil {
			return out, notices, err
		}
		if changed {
			notices = append(notices, "written MCP entries take effect for new sessions only")
		}
		return out, notices, nil
	}
	if err := updateConfigSection(ctx, opts, "agents", func(cur *appcfg.AgentsSection) error {
		appendServers(&cur.Defaults.MCPServers)
		return nil
	}); err != nil {
		return out, notices, err
	}
	if changed {
		notices = append(notices, "written MCP entries take effect for new sessions only")
	}
	return out, notices, nil
}

// expandWorkbuddyPluginRoot resolves ${CODEBUDDY_PLUGIN_ROOT} — the plugin's
// own install root, which the product injects — everywhere a plugin's MCP
// entry uses it: the command, its arguments and the environment values.
func expandWorkbuddyPluginRoot(server rawMCPServer, installPath string) rawMCPServer {
	const marker = "${CODEBUDDY_PLUGIN_ROOT}"
	server.Command = strings.ReplaceAll(server.Command, marker, installPath)
	if len(server.Args) > 0 {
		args := make([]string, len(server.Args))
		for i, arg := range server.Args {
			args[i] = strings.ReplaceAll(arg, marker, installPath)
		}
		server.Args = args
	}
	if len(server.Env) > 0 {
		env := make(map[string]string, len(server.Env))
		for key, value := range server.Env {
			env[key] = strings.ReplaceAll(value, marker, installPath)
		}
		server.Env = env
	}
	return server
}

// importWorkBuddyProjectMCP migrates each project's own MCP entries into that
// project's .forebrain/mcp_servers.yaml.
func importWorkBuddyProjectMCP(data *workbuddyData, opts *Options, progress func(Progress)) ([]MCPOutcome, []ProjectWrite) {
	return importProjectMCPServers(data.ProjectMCP, data.ProjectMCPDisabled, opts, progress)
}

// importProjectMCPServers writes each project's own MCP entries into that
// project's .forebrain/mcp_servers.yaml. A project is reported only when it
// holds entries this import wrote or found already there.
func importProjectMCPServers(serversByPath map[string]map[string]rawMCPServer, disabledByPath map[string]map[string]bool, opts *Options, progress func(Progress)) ([]MCPOutcome, []ProjectWrite) {
	out := []MCPOutcome{}
	var projects []ProjectWrite
	paths := make([]string, 0, len(serversByPath))
	for path := range serversByPath {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, projectPath := range paths {
		servers := serversByPath[projectPath]
		if len(servers) == 0 || !dirExists(projectPath) {
			continue
		}
		if progress != nil {
			progress(Progress{Stage: "mcp", Detail: filepath.Base(projectPath)})
		}
		names := make([]string, 0, len(servers))
		for name := range servers {
			names = append(names, name)
		}
		sort.Strings(names)
		var outcomes []MCPOutcome
		for _, name := range names {
			entry := convertMCPServer(name, servers[name])
			disabled := disabledByPath[projectPath][name]
			if disabled {
				off := false
				entry.Enabled = &off
			}
			_, outcome := appendProjectMCPServer(projectPath, entry, opts)
			if disabled && outcome.Status == "written" {
				outcome.Detail += " (disabled at the source)"
			}
			outcomes = append(outcomes, outcome)
		}
		out = append(out, outcomes...)
		if projectEntriesPresent(outcomes) {
			projects = append(projects, ProjectWrite{
				Path:     projectPath,
				Unloaded: projectUnloaded(strings.TrimSpace(opts.Home), projectPath),
			})
		}
	}
	return out, projects
}

// projectEntriesPresent reports whether a project's outcomes include
// an entry that was written (in a dry run, would be) or found already there.
func projectEntriesPresent(outcomes []MCPOutcome) bool {
	for _, outcome := range outcomes {
		switch outcome.Status {
		case "written", "up-to-date":
			return true
		}
	}
	return false
}
