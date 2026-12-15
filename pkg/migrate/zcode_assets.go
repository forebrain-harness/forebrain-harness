package migrate

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
)

// zcode_assets.go imports the ZCode-side assets: the import units
// (conversations and their child transcripts), memories, skills, plan files
// and MCP entries. The discovery it reads is zcode.go's.

// zcodeUnits expands the discovered conversations into import units, parents
// before children. A child transcript is bound to the conversation that
// spawned it and runs where that conversation ran.
func zcodeUnits(data *zcodeData, opts *Options) []sessionUnit {
	units := []sessionUnit{}
	directories := map[string]string{}
	for _, session := range data.Sessions {
		directories[session.ID] = session.Directory
	}
	for _, session := range data.Sessions {
		unit := sessionUnit{
			// The database holds every conversation: the path names it, so a
			// failure report can say which one failed.
			Path:      filepath.Join(data.Root, "cli", "db", "db.sqlite") + "#" + session.ID,
			TargetID:  claudeSessionTarget(session.ID),
			Bytes:     data.Sizes[session.ID],
			MtimeMs:   session.UpdatedAt,
			Title:     session.Title,
			Cwd:       session.Directory,
			FirstSeen: session.CreatedAt / 1000,
			LastSeen:  session.UpdatedAt / 1000,
		}
		if session.ParentID != "" {
			unit.ParentID = claudeSessionTarget(session.ParentID)
			unit.IsChild = true
			if cwd := directories[session.ParentID]; cwd != "" {
				unit.Cwd = cwd
			}
		}
		units = append(units, unit)
	}
	return scopeUnitsToProject(units, opts)
}

// importZCodeMemories writes the source's memory notes: the project memory
// files, each in the project its hash names.
func importZCodeMemories(ctx context.Context, data *zcodeData, opts *Options, progress func(Progress)) ([]MemoryOutcome, error) {
	return importMemoryEntries(ctx, data.Root, data.Memories, "zcode", opts, progress)
}

// importZCodeGlobalInstructions writes the source's user instruction file
// (AGENTS.md at the home root, which the engine hot-loads) as a global-scope
// note — the same branch the other sources implement (§4.7).
func importZCodeGlobalInstructions(data *zcodeData, opts *Options) MemoryOutcome {
	outcome := MemoryOutcome{ProjectDir: "AGENTS.md", Scope: "global"}
	body, err := os.ReadFile(data.GlobalInstructionsPath)
	if err != nil || strings.TrimSpace(string(body)) == "" {
		outcome.Reason = "empty or absent at the source"
		return outcome
	}
	filename, note := globalInstructionsNote("zcode", "AGENTS.md", data.Root, string(body), opts.now())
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

// importZCodeSkills copies the user's own skills and those of the plugins the
// user enabled from a marketplace ZCode does not ship. The skills forebrain
// already discovers on its own are listed, not copied.
func importZCodeSkills(data *zcodeData, opts *Options, progress func(Progress)) []SkillOutcome {
	candidates := append([]claudePluginSkill{}, data.UserSkills...)
	candidates = append(candidates, data.PluginSkills...)
	return importSkillsFrom(candidates, opts, progress, zcodeSkillNotes)
}

// zcodeSkillNotes lists the skill directories forebrain already discovers on
// its own: the shared agents directory, which ZCode reads as well.
func zcodeSkillNotes(opts *Options) []SkillOutcome {
	return nativeSkillNotesIn(opts, ".agents")
}

// importZCodePlans copies the source's plan files into forebrain's plan
// store, attributed by the conversation they were written for.
func importZCodePlans(data *zcodeData, opts *Options, progress func(Progress)) []PlanOutcome {
	return copyPlanFiles(data.Plans, data.PlanOwners, opts, progress)
}

// importZCodeUserMCP appends the user-level MCP entries — the home's own
// configuration and the enabled plugins' entries — to forebrain.yaml's global
// list. An entry that still names a placeholder forebrain does not provide is
// reported and left out.
func importZCodeUserMCP(data *zcodeData, opts *Options) ([]MCPOutcome, []string, error) {
	out := []MCPOutcome{}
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
		pluginNames := make([]string, 0, len(plugin.Servers))
		for name := range plugin.Servers {
			pluginNames = append(pluginNames, name)
		}
		sort.Strings(pluginNames)
		for _, name := range pluginNames {
			server := plugin.Servers[name]
			if plugin.InstallPath != "" {
				server = expandZCodePluginRoot(server, plugin.InstallPath, zcodePluginDataDir(data.Root, plugin))
			}
			if marker := zcodeForeignPlaceholder(server); marker != "" {
				out = append(out, MCPOutcome{
					Name: name, Scope: "global", Status: "skipped",
					Detail: "uses " + marker + ", which forebrain does not provide",
				})
				continue
			}
			candidates = append(candidates, mcpCandidate{name: name, server: server})
		}
	}
	written, notices, err := appendUserMCP(candidates, opts)
	return append(out, written...), notices, err
}

// importZCodeProjectMCP migrates each project's own MCP entries into that
// project's .forebrain/mcp_servers.yaml.
func importZCodeProjectMCP(data *zcodeData, opts *Options, progress func(Progress)) ([]MCPOutcome, []ProjectWrite) {
	return importProjectMCPServers(data.ProjectMCP, data.ProjectMCPDisabled, opts, progress)
}

// importZCodeHistory merges the lines the user typed into the shared input
// history file.
func importZCodeHistory(data *zcodeData, opts *Options, progress func(Progress)) (HistoryOutcome, error) {
	return mergeHistoryEntries(data.History, data.HistoryLines, opts, progress)
}

// expandZCodePluginRoot resolves the two placeholders a ZCode plugin's MCP
// entry may use: ${CLAUDE_PLUGIN_ROOT} is the plugin's own install root and
// ${CLAUDE_PLUGIN_DATA} its data directory.
func expandZCodePluginRoot(server rawMCPServer, installPath, dataDir string) rawMCPServer {
	server.Command = zcodeExpandPlaceholders(server.Command, installPath, dataDir)
	if len(server.Args) > 0 {
		args := make([]string, len(server.Args))
		for i, arg := range server.Args {
			args[i] = zcodeExpandPlaceholders(arg, installPath, dataDir)
		}
		server.Args = args
	}
	if len(server.Env) > 0 {
		env := make(map[string]string, len(server.Env))
		for key, value := range server.Env {
			env[key] = zcodeExpandPlaceholders(value, installPath, dataDir)
		}
		server.Env = env
	}
	return server
}

// zcodeExpandPlaceholders replaces the two plugin placeholders in one value.
func zcodeExpandPlaceholders(value, installPath, dataDir string) string {
	value = strings.ReplaceAll(value, "${CLAUDE_PLUGIN_ROOT}", installPath)
	return strings.ReplaceAll(value, "${CLAUDE_PLUGIN_DATA}", dataDir)
}

// zcodePluginDataDir is the data directory of a plugin: the one the product
// hands a plugin as ${CLAUDE_PLUGIN_DATA}.
func zcodePluginDataDir(root string, plugin workbuddyPluginMCP) string {
	marketplace := ""
	if plugin.InstallPath != "" {
		marketplace = filepath.Base(filepath.Dir(filepath.Dir(plugin.InstallPath)))
	}
	return filepath.Join(root, "cli", "plugins", "data", plugin.Plugin+"@"+marketplace)
}

// zcodeForeignPlaceholder names the first placeholder in an MCP entry that
// forebrain does not provide, or "" when the entry names none.
func zcodeForeignPlaceholder(server rawMCPServer) string {
	values := []string{server.Command, server.URL}
	values = append(values, server.Args...)
	for _, value := range server.Headers {
		values = append(values, value)
	}
	for _, value := range server.Env {
		values = append(values, value)
	}
	for _, value := range values {
		start := strings.Index(value, "${")
		if start < 0 {
			continue
		}
		end := strings.Index(value[start:], "}")
		if end < 0 {
			continue
		}
		return value[start : start+end+1]
	}
	return ""
}
