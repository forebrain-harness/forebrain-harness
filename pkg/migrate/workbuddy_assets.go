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
	if opts.OnlyProject && strings.TrimSpace(opts.CurrentProjectRoot) != "" {
		filtered := units[:0]
		for _, unit := range units {
			if unit.Cwd == "" || !strings.EqualFold(memory.ProjectRoot(unit.Cwd), memory.ProjectRoot(opts.CurrentProjectRoot)) {
				continue
			}
			filtered = append(filtered, unit)
		}
		units = filtered
		// A filter can drop a child's parent; a dangling parent_session_id
		// would point at a row that never lands.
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
func importWorkBuddyMemories(ctx context.Context, data *workbuddyData, opts *Options, progress func(Progress)) ([]MemoryOutcome, error) {
	out := []MemoryOutcome{}
	roots, rootsErr := memory.ResolveRootsForAgent(opts.AgentWorkspace)
	globalRoot := memory.Root{}
	if rootsErr == nil {
		globalRoot = roots.Scope(memory.GlobalScope())
	}
	for _, entry := range data.Memories {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if opts.OnlyProject && entry.Scope == "project" &&
			!strings.EqualFold(memory.ProjectRoot(entry.ProjectRoot), memory.ProjectRoot(opts.CurrentProjectRoot)) {
			continue
		}
		label := workbuddyMemoryLabel(data, entry)
		if progress != nil {
			progress(Progress{Stage: "memories", Detail: filepath.Base(entry.Path)})
		}
		outcome := MemoryOutcome{ProjectDir: label, Scope: entry.Scope}
		if rootsErr != nil {
			outcome.Reason = "agent workspace unavailable; notes not written"
			outcome.Skipped = append(outcome.Skipped, filepath.Base(entry.Path))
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
		profile := filepath.Dir(entry.Path) == filepath.Join(data.Root, "memory")
		var filename string
		if profile {
			filename = workbuddyMemoryNoteName(entry.Path, "workbuddy user memory", opts.now())
		} else {
			filename, _ = planMemoryNote(roots, globalRoot, resolved, entry.Path, opts.now())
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
		if profile {
			body, err := os.ReadFile(entry.Path)
			if err != nil {
				outcome.Skipped = append(outcome.Skipped, filename)
				out = append(out, outcome)
				continue
			}
			note := "# WorkBuddy user memory\n\n" + strings.TrimSpace(workbuddyMemoryBlock(string(body))) +
				"\n\n---\norigin: workbuddy memory " + filepath.Base(entry.Path) + "\n"
			if _, err := backend.AddAdHocNote(scope, filename, note); err != nil {
				outcome.Skipped = append(outcome.Skipped, filename)
				out = append(out, outcome)
				continue
			}
			outcome.Written = append(outcome.Written, filename)
			out = append(out, outcome)
			continue
		}
		name, err := importMemoryNote(backend, scope, entry.Path, "workbuddy", opts.now())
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

// workbuddyMemoryLabel names one source memory file in the report: its path
// under the home when it has one, else its path in the project.
func workbuddyMemoryLabel(data *workbuddyData, entry workbuddyMemory) string {
	if rel, err := filepath.Rel(data.Root, entry.Path); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return entry.Path
}

// workbuddyMemoryNoteName is the note-store filename for a memory file that
// carries no front matter of its own (the user profile): named after the
// file's own modification time and the note's title, the way every other
// imported note is.
func workbuddyMemoryNoteName(path, name string, now time.Time) string {
	at := now
	if info, err := os.Stat(path); err == nil {
		at = info.ModTime()
	}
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

// workbuddyPlan is one plan file and the conversation that mentioned it.
type workbuddyPlanOwner struct {
	TargetID string
	// Cwd is the conversation's working directory, the project the plan
	// belongs to.
	Cwd string
}

// importWorkBuddyPlans copies the source's plan files into forebrain's plan
// store. A plan file's name is random, so attribution reads the transcripts:
// the first conversation (in project, then session order) that names the file
// owns it. Nothing here depends on a parse result, so an incremental run that
// fast-path-skips every conversation still attributes plans exactly as the
// first run did.
func importWorkBuddyPlans(data *workbuddyData, opts *Options, progress func(Progress)) []PlanOutcome {
	out := []PlanOutcome{}
	if len(data.Plans) == 0 {
		return out
	}
	workspace := strings.TrimSpace(opts.AgentWorkspace)
	if workspace == "" {
		for _, plan := range data.Plans {
			out = append(out, PlanOutcome{Name: plan.Name, Status: "skipped", Detail: "agent workspace unavailable"})
		}
		return out
	}
	owners := workbuddyPlanOwners(data)
	for _, plan := range data.Plans {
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
func workbuddyPlanOwners(data *workbuddyData) map[string]workbuddyPlanOwner {
	owners := map[string]workbuddyPlanOwner{}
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
			for _, name := range workbuddyPlanMentions(session.Path, names) {
				if _, taken := owners[name]; taken {
					continue
				}
				owners[name] = workbuddyPlanOwner{TargetID: claudeSessionTarget(session.SessionID), Cwd: cwd}
			}
		}
	}
	return owners
}

// workbuddyPlanMentions reports which of the named plan files a transcript
// names, in the order they first appear. The name is what the product records
// (a plan-mode call's path, or a command that reads the file), so a byte
// search over the transcript lines is the honest test.
func workbuddyPlanMentions(path string, names []string) []string {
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

// importWorkBuddyUserMCP appends the user-level MCP entries — mcp.json,
// .codebuddy.json and the enabled non-built-in plugins' own files — to
// forebrain.yaml's global list: append-only, same-name entries skipped, an
// entry the source disabled written disabled, and ${CODEBUDDY_PLUGIN_ROOT}
// expanded to the plugin's install path (owner decision 2026-12-01).
func importWorkBuddyUserMCP(data *workbuddyData, opts *Options) ([]MCPOutcome, []string, error) {
	out := []MCPOutcome{}
	notices := []string{}
	type candidate struct {
		name        string
		server      rawMCPServer
		disabled    bool
		installPath string
	}
	var candidates []candidate
	names := make([]string, 0, len(data.UserMCP))
	for name := range data.UserMCP {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		candidates = append(candidates, candidate{name: name, server: data.UserMCP[name], disabled: data.UserMCPDisabled[name]})
	}
	for _, plugin := range data.PluginMCP {
		names := make([]string, 0, len(plugin.Servers))
		for name := range plugin.Servers {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			candidates = append(candidates, candidate{name: name, server: plugin.Servers[name], installPath: plugin.InstallPath})
		}
	}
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
			server := entry.server
			if entry.installPath != "" {
				server = expandWorkbuddyPluginRoot(server, entry.installPath)
			}
			cfg := convertMCPServer(entry.name, server)
			detail := describeMCPServer(server)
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
	// The user-level servers are the agents section's shared list, stored in
	// the state database like every configuration write (plan 188 W11); the
	// file is not touched.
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
// project's .forebrain/mcp_servers.yaml. A project is reported only when it
// holds entries this import wrote or found already there.
func importWorkBuddyProjectMCP(data *workbuddyData, opts *Options, progress func(Progress)) ([]MCPOutcome, []ProjectWrite) {
	out := []MCPOutcome{}
	var projects []ProjectWrite
	paths := make([]string, 0, len(data.ProjectMCP))
	for path := range data.ProjectMCP {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, projectPath := range paths {
		servers := data.ProjectMCP[projectPath]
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
			disabled := data.ProjectMCPDisabled[projectPath][name]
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
		if workbuddyProjectEntriesPresent(outcomes) {
			projects = append(projects, ProjectWrite{
				Path:     projectPath,
				Unloaded: projectUnloaded(strings.TrimSpace(opts.Home), projectPath),
			})
		}
	}
	return out, projects
}

// workbuddyProjectEntriesPresent reports whether a project's outcomes include
// an entry that was written (in a dry run, would be) or found already there.
func workbuddyProjectEntriesPresent(outcomes []MCPOutcome) bool {
	for _, outcome := range outcomes {
		switch outcome.Status {
		case "written", "up-to-date":
			return true
		}
	}
	return false
}
