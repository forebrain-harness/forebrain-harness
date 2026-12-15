package migrate

import (
	"context"
	"os"
	"sort"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
)

// qoder_assets.go imports the Qoder-side assets: the import units
// (conversations and their subagent transcripts), memories, skills, plan files
// and MCP entries. The discovery it reads is qoder.go's.

// qoderUnits expands the discovered projects into import units, parents before
// children. A conversation the product deleted is not a candidate at all: its
// transcript may still be on disk, but the source no longer shows it.
func qoderUnits(data *qoderData, opts *Options) []sessionUnit {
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
				// The index's title is authoritative.
				Title: row.Title,
				Cwd:   firstNonEmptyStr(row.Cwd, session.Cwd, data.ProjectRoots[project.Dir]),
				// The index's clock is milliseconds.
				FirstSeen: row.CreatedAt / 1000,
				LastSeen:  row.UpdatedAt / 1000,
			}
			units = append(units, parent)
			for _, sub := range session.Subagents {
				// The sidecar's description is the title of the dispatch that
				// spawned the child.
				title, _ := subagentMeta(sub)
				units = append(units, sessionUnit{
					Path:     sub.Path,
					TargetID: claudeSubagentTarget(session.SessionID, sub.AgentID),
					ParentID: parent.TargetID,
					IsChild:  true,
					Bytes:    sub.Bytes,
					MtimeMs:  sub.MtimeMs,
					Title:    title,
					// The child ran where its parent ran, so it binds to the
					// same project.
					Cwd: parent.Cwd,
				})
			}
		}
	}
	return scopeUnitsToProject(units, opts)
}

// qoderParser parses one transcript with Qoder's dialect of the Claude line
// format: image blocks resolve to the Electron app's asset files, and a spilled
// tool output is inlined from inside the source's own tree.
func qoderParser(data *qoderData) sessionParser {
	dialect := sourceDialect{images: qoderImageResolver(data.Images), spillRoot: data.Root}
	return func(ctx context.Context, path, sessionID string, onBadLine func()) (*parsedSession, error) {
		return parseTranscript(ctx, path, sessionID, onBadLine, dialect)
	}
}

// qoderImageResolver maps a user row's image blocks to the asset files the
// Electron index ties to that message. A message whose block count and asset
// count disagree embeds nothing: the pairing is positional, so an unequal count
// means the position no longer identifies the image (owner decision
// 2026-12-14: rather nothing than the wrong picture).
func qoderImageResolver(images map[string][]qoderImage) imageResolver {
	return func(messageUUID string, index, total int) (string, string) {
		assets := images[messageUUID]
		if total == 0 || total != len(assets) || index < 0 || index >= len(assets) {
			return "", ""
		}
		return assets[index].Path, assets[index].MIME
	}
}

// importQoderMemories writes the source's memory notes: the global memory file,
// the mirror directories, the projects' own memory directories and the store's
// long-term rows.
func importQoderMemories(ctx context.Context, data *qoderData, opts *Options, progress func(Progress)) ([]MemoryOutcome, error) {
	return importMemoryEntries(ctx, data.Root, data.Memories, data.Brand.label, opts, progress)
}

// importQoderGlobalInstructions writes the source's user instruction file
// (AGENTS.md at the home root, which the runtime hot-loads) as a global-scope
// note — the same branch the other sources implement (§4.7).
func importQoderGlobalInstructions(data *qoderData, opts *Options) MemoryOutcome {
	outcome := MemoryOutcome{ProjectDir: "AGENTS.md", Scope: "global"}
	body, err := os.ReadFile(data.GlobalInstructionsPath)
	if err != nil || strings.TrimSpace(string(body)) == "" {
		outcome.Reason = "empty or absent at the source"
		return outcome
	}
	filename, note := globalInstructionsNote(data.Brand.label, "AGENTS.md", data.Root, string(body), opts.now())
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

// importQoderSkills copies the user's own skills. A plugin's skills are not a
// candidate: owner decision 2026-12-14 keeps every plugin where it is.
func importQoderSkills(data *qoderData, opts *Options, progress func(Progress)) []SkillOutcome {
	return importSkillsFrom(data.UserSkills, opts, progress, nil)
}

// importQoderPlans copies the source's plan files into forebrain's plan store,
// attributed by the transcripts that mention them.
func importQoderPlans(data *qoderData, opts *Options, progress func(Progress)) []PlanOutcome {
	return copyPlanFiles(data.Plans, qoderPlanOwners(data), opts, progress)
}

// qoderPlanOwners maps each plan's name to the conversation whose transcript
// mentions its file, scanning each transcript once.
func qoderPlanOwners(data *qoderData) map[string]planOwner {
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
			cwd := firstNonEmptyStr(row.Cwd, session.Cwd, data.ProjectRoots[project.Dir])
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

// importQoderUserMCP appends the user-level MCP entries (<root>/settings.json's
// mcpServers) to forebrain.yaml's global list.
func importQoderUserMCP(data *qoderData, opts *Options) ([]MCPOutcome, []string, error) {
	names := make([]string, 0, len(data.UserMCP))
	for name := range data.UserMCP {
		names = append(names, name)
	}
	sort.Strings(names)
	candidates := make([]mcpCandidate, 0, len(names))
	for _, name := range names {
		candidates = append(candidates, mcpCandidate{name: name, server: data.UserMCP[name], disabled: data.UserMCPDisabled[name]})
	}
	return appendUserMCP(candidates, opts)
}

// importQoderProjectMCP migrates each project's own MCP entries into that
// project's .forebrain/mcp_servers.yaml.
func importQoderProjectMCP(data *qoderData, opts *Options, progress func(Progress)) ([]MCPOutcome, []ProjectWrite) {
	return importProjectMCPServers(data.ProjectMCP, data.ProjectMCPDisabled, opts, progress)
}
