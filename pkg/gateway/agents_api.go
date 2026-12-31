package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	"github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

type primaryAgentsResponse struct {
	ActiveID string           `json:"active_id"`
	Records  []config.Summary `json:"records"`
}

// slashedPrimaryAgents is the listing as the web reads it: its paths travel
// with forward slashes, the spelling the API's clients join and display them
// by. The resolver's own spelling — the platform's separator — stays internal
// to the process.
func slashedPrimaryAgents(records []config.Summary) []config.Summary {
	out := make([]config.Summary, len(records))
	for i, rec := range records {
		rec.WorkspaceRoot = filepath.ToSlash(rec.WorkspaceRoot)
		rec.PrivateSkillsRoot = filepath.ToSlash(rec.PrivateSkillsRoot)
		roots := make([]string, len(rec.SharedSkillsRoots))
		for j, root := range rec.SharedSkillsRoots {
			roots[j] = filepath.ToSlash(root)
		}
		rec.SharedSkillsRoots = roots
		out[i] = rec
	}
	return out
}

func (s *Server) primaryAgentResolver() (*config.Resolver, error) {
	cfg, err := s.persistedConfig(context.Background())
	if err != nil {
		return nil, err
	}
	// persistedConfig: management read (plan 217)
	return config.NewResolver(strings.TrimSpace(s.Home), &cfg)
}

func (s *Server) activePrimarySummary() (config.Summary, error) {
	resolver, err := s.primaryAgentResolver()
	if err != nil {
		return config.Summary{}, err
	}
	return resolver.Active()
}

func (s *Server) activeWorkspaceRoot() string {
	if s == nil {
		return ""
	}
	if active, err := s.activePrimarySummary(); err == nil && strings.TrimSpace(active.WorkspaceRoot) != "" {
		return active.WorkspaceRoot
	}
	return filepath.Join(strings.TrimSpace(s.Home), "workspace")
}

func (s *Server) handlePrimaryAgents(w http.ResponseWriter, r *http.Request) {
	resolver, err := s.primaryAgentResolver()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	active, err := resolver.Active()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeAgentsJSON(w, primaryAgentsResponse{ActiveID: active.ID, Records: slashedPrimaryAgents(resolver.All())})
}

func (s *Server) handlePrimaryAgentSwitch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AgentID string `json:"agent_id"`
	}
	if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &req); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
	resolver, err := s.primaryAgentResolver()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	active, err := resolver.Switch(req.AgentID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// A failed rebind means the new agent's isolation boundary was never
	// established, so the request fails instead of serving turns against a
	// half-switched runtime.
	if err := s.applyPrimaryAgent(active); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeAgentsJSON(w, primaryAgentsResponse{ActiveID: active.ID, Records: slashedPrimaryAgents(resolver.All())})
}

// rosterRow is one roster row as the subagents page reads it: the row itself
// plus the title of the session it names, so the page can label the
// conversation without a second request per row.
type rosterRow struct {
	config.RosterRow
	SessionTitle string `json:"session_title"`
}

// rosterRowMatches is the subagent page's search box: it reads the subagent's
// label and the short name of what it was dispatched to do.
func rosterRowMatches(row config.RosterRow, q string) bool {
	needle := strings.ToLower(q)
	return strings.Contains(strings.ToLower(row.Label), needle) ||
		strings.Contains(strings.ToLower(row.Title), needle)
}

func (s *Server) handleAgentRoster(w http.ResponseWriter, r *http.Request) {
	sessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))
	roster, err := s.activeAgentRoster(r.Context(), sessionID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	q := readListQuery(r)
	// The page lists the subagents at work; "running=1" is that filter on the
	// server, so a paged answer counts and pages the running ones alone.
	runningOnly := parseBoolQuery(r, "running")
	rows := make([]rosterRow, 0, len(roster.Records))
	for _, record := range roster.Records {
		if runningOnly && !strings.EqualFold(record.Status, string(state.RunStatusRunning)) {
			continue
		}
		if q.Q != "" && !rosterRowMatches(record, q.Q) {
			continue
		}
		// A subagent's row names the conversation it ran in — its dispatcher's
		// session — so the title is that session's. A primary agent has no
		// parent and keeps its own.
		titleSession := strings.TrimSpace(record.ParentSessionID)
		if titleSession == "" {
			titleSession = record.SessionID
		}
		title := ""
		if s.Sessions != nil {
			if title, err = s.Sessions.SessionTitle(r.Context(), titleSession); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		rows = append(rows, rosterRow{RosterRow: record, SessionTitle: title})
	}
	if !q.Paged {
		writeAgentsJSON(w, map[string]any{"records": rows})
		return
	}
	// Longest-running first: the subagent that started earliest has been at
	// work the longest, so its elapsed time is the biggest.
	sort.SliceStable(rows, func(i, j int) bool {
		return rows[i].ElapsedSeconds > rows[j].ElapsedSeconds
	})
	page, servedPage := pageOf(rows, q)
	writeListPage(w, "records", page, len(rows), servedPage, q, nil)
}

func (s *Server) handlePrimaryAgentCancel(w http.ResponseWriter, r *http.Request) {
	agentID := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("agentId"))
	cancelled, err := s.cancelPrimaryAgent(r.Context(), agentID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	writeAgentsJSON(w, map[string]any{"ok": true, "cancelled": cancelled})
}

func (s *Server) handleSubagentCancel(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	cancelled, err := s.cancelSubagentByUser(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	writeAgentsJSON(w, map[string]any{"ok": true, "cancelled": cancelled})
}

func (s *Server) handleAgentCancelAll(w http.ResponseWriter, r *http.Request) {
	summary, err := s.cancelAllAgents(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	writeAgentsJSON(w, map[string]any{
		"ok":        true,
		"main":      summary.Main,
		"subagents": summary.Subagents,
	})
}

// applyPrimaryAgent rebinds the gateway to a primary agent. The isolation
// boundary itself is rebuilt by the shared routine, so the terminal and the web
// cannot drift; only gateway-owned state (upload root, subscriber
// notification) is handled here. The workspace tree holds no cache to drop:
// every request lists one directory of the active agent's workspace.
func (s *Server) applyPrimaryAgent(active config.Summary) error {
	if s == nil {
		return nil
	}

	if s.Runner != nil && s.MemoryStore != nil {
		s.Runner.MemoryStore = s.MemoryStore
	}
	if err := process.ApplyAgent(s.agentSwitchDeps(), active); err != nil {
		return err
	}
	// The previous agent's bots must stop receiving before this one starts:
	// a channel that outlived the switch would deliver its owner's messages
	// into the agent that just became active.
	s.bindChannelsTo(context.Background(), active)
	// Standing work belongs to the tenant too: the previous agent's cron jobs
	// and heartbeats stop with it, and the new agent's start. A surface that
	// runs no scheduler (the per-window app server) never binds one, so a
	// switch leaves nothing running.
	if s.enableStandingWork {
		s.bindSchedulerTo(context.Background(), active)
	}

	if s.Notifier == nil {
		return nil
	}
	now := time.Now()
	s.Notifier.PublishAll(event.TaskEvent{
		EventKind: event.EventProgress,
		Task: event.Task{
			ID:        "primary-agent:" + active.ID,
			Kind:      event.KindWorkItem,
			State:     event.StateDone,
			Title:     "Primary agent switched",
			Result:    active.ID,
			CreatedAt: now,
			UpdatedAt: now,
		},
		Message: "primary agent switched: " + active.ID,
	})
	return nil
}

// agentSwitchDeps binds the gateway's runtime to the shared switch routine.
// Files.WorkspaceRoot rides along so uploads land inside the active agent's
// allowed roots, which is the gateway's own half of the same boundary.
func (s *Server) agentSwitchDeps() process.AgentDeps {
	if s == nil {
		return process.AgentDeps{}
	}
	deps := process.AgentDeps{
		Home:   strings.TrimSpace(s.Home),
		Cfg:    s.liveCfg(), // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
		Runner: s.Runner,
		Env:    s.Env,
	}
	if s.Env != nil {
		deps.Sandbox = s.Env.Sandbox
	}
	deps.OnApplied = func(active config.Summary) {
		if s.Files != nil {
			s.Files.WorkspaceRoot = strings.TrimSpace(active.WorkspaceRoot)
		}
		// Every pooled runner belongs to the previous tenant's stores and
		// consent records, so the switch tears them down; the next project
		// session builds its own under the new agent.
		if s.Env != nil {
			if pool := s.Env.RunnerPool(); pool != nil {
				pool.RebindAgent(active.ID)
			}
		}
		// F2: pointer-swap ApplyAgent already moved env.Deps stores to the new
		// active tenant's immutable instances; rewire fixed Server fields to
		// them (and to the active tenant's own base runner).
		if s.Env != nil {
			s.Sessions = s.Env.Deps.SessionStore
			s.MemoryStore = s.Env.Deps.MemoryStore
			s.Projects = s.Env.Tenant(active.ID).ProjectStore
			if s.Env.Runner != nil {
				s.Runner = s.Env.Runner
			}
		} else {
			s.Projects = nil // rebuilt lazily for the new tenant
		}
	}
	return deps
}

func (s *Server) activeAgentRoster(ctx context.Context, sessionID string) (config.Roster, error) {
	active, err := s.activePrimarySummary()
	if err != nil {
		return config.Roster{}, err
	}
	sessionID = strings.TrimSpace(sessionID)
	// The primary agent's row says whether it is working, as the terminal's
	// does, not that it is the agent in force — every row here belongs to it.
	rows := []config.RosterRow{{
		ID:        active.ID,
		Kind:      "primary",
		Label:     active.ID,
		Status:    "idle",
		SessionID: sessionID,
	}}
	if latest := s.latestPrimaryRun(ctx, sessionID); latest.ID != "" {
		rows[0].RunID = latest.ID
		// A run parked on an approval is still the agent at work.
		if latest.Status == state.RunStatusRunning || latest.Status == state.RunStatusWaitingAction {
			rows[0].Status = string(state.RunStatusRunning)
		}
		rows[0].Task = latest.InputText
		rows[0].TokenCount = latest.UsagePromptTokens + latest.UsageCompletionTokens
		rows[0].ElapsedSeconds = elapsedSeconds(latest.CreatedAt, latest.UpdatedAt)
	}

	seen := map[string]int{rosterKey(rows[0]): 0}
	// The roster lists the conversation's live agents: the primary and the
	// subagents this process is running. Child conversations (a migrated
	// subagent transcript, a fork) are sessions, not agents — their id is a
	// session id, not a view key, so listing them here painted a ghost row
	// the reader could not open. They stay reachable through /subagents.
	for _, entry := range agent.RegistryFor(s.stateRoot()).List(agent.Query{SessionID: sessionID, Limit: 200}) {
		row := subagentRosterRow(entry)
		if row.ID == "" {
			continue
		}
		rows = appendOrReplaceRosterRow(rows, seen, row, true)
	}
	return config.Roster{Records: rows}, nil
}

func (s *Server) cancelPrimaryAgent(ctx context.Context, agentID string) (bool, error) {
	active, err := s.activePrimarySummary()
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(agentID) != active.ID {
		return false, nil
	}
	run, err := s.findCancellablePrimaryRun(ctx)
	if err != nil {
		return false, err
	}
	if run.ID == "" {
		return false, nil
	}
	s.runController().Cancel(run.ID, context.Canceled)
	turn.FinalizeCancel(ctx, s.RunRT, run.ID)
	return true, nil
}

// cancelSubagent stops one subagent without attributing it to a person's manual
// stop: used by cancel-all and in-flight plan-review cleanup, where waking the
// conversation with stop news would undo the operation.
func (s *Server) cancelSubagent(id string) (bool, error) {
	return s.stopSubagent(id, false), nil
}

// cancelSubagentByUser is the web stop button on one subagent: a person's own
// stop of that subagent alone, reported to its main agent when unawaited.
func (s *Server) cancelSubagentByUser(id string) (bool, error) {
	return s.stopSubagent(id, true), nil
}

func (s *Server) stopSubagent(id string, byUser bool) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	return run.StopSubagent(s.stateRoot(), run.SubagentStopTarget{
		TaskID: id, RunID: id, AgentID: id,
	}, byUser)
}

func (s *Server) cancelAllAgents(ctx context.Context) (config.CancelSummary, error) {
	out := config.CancelSummary{}
	active, err := s.activePrimarySummary()
	if err == nil {
		if cancelled, err := s.cancelPrimaryAgent(ctx, active.ID); err != nil {
			return out, err
		} else if cancelled {
			out.Main = 1
		}
	}
	for _, entry := range agent.RegistryFor(s.stateRoot()).List(agent.Query{Limit: 500}) {
		id := entry.AgentID
		if id == "" {
			id = entry.TaskID
		}
		if id == "" {
			id = entry.RunID
		}
		if id == "" {
			continue
		}
		cancelled, err := s.cancelSubagent(id)
		if err != nil {
			return out, err
		}
		if cancelled {
			out.Subagents++
		}
	}
	return out, nil
}

func writeAgentsJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("agents API: JSON encode error: %v", err)
	}
}

func (s *Server) latestPrimaryRun(ctx context.Context, sessionID string) state.Run {
	if s == nil || s.RunRT == nil || strings.TrimSpace(sessionID) == "" {
		return state.Run{}
	}
	runs, err := s.RunRT.ListRunsBySession(ctx, sessionID, 1)
	if err != nil || len(runs) == 0 {
		return state.Run{}
	}
	return runs[0]
}

func (s *Server) findCancellablePrimaryRun(ctx context.Context) (state.Run, error) {
	if s == nil || s.RunRT == nil {
		return state.Run{}, nil
	}
	agentID := ""
	if active, err := s.activePrimarySummary(); err == nil {
		agentID = strings.TrimSpace(active.ID)
	}
	run, ok, err := s.RunRT.ActivePrimaryRun(ctx, agentID)
	if err != nil || !ok {
		return state.Run{}, err
	}
	return run, nil
}

func subagentRosterRow(entry agent.HistoryEntry) config.RosterRow {
	id := strings.TrimSpace(entry.AgentID)
	if id == "" {
		id = strings.TrimSpace(entry.TaskID)
	}
	if id == "" {
		id = strings.TrimSpace(entry.RunID)
	}
	label := strings.TrimSpace(entry.AgentType)
	if label == "" {
		label = strings.TrimSpace(entry.AgentKind)
	}
	if label == "" {
		label = id
	}
	status := string(entry.Status)
	if strings.TrimSpace(status) == "" {
		status = "running"
	}
	return config.RosterRow{
		ID:              id,
		Kind:            "subagent",
		Label:           label,
		Status:          status,
		Title:           strings.TrimSpace(entry.Title),
		Task:            strings.TrimSpace(entry.Task),
		SessionID:       strings.TrimSpace(entry.WorkerSessionID),
		ParentSessionID: strings.TrimSpace(entry.SessionID),
		RunID:           strings.TrimSpace(entry.RunID),
		ElapsedSeconds:  elapsedSeconds(entry.StartedAt, entry.UpdatedAt),
	}
}

func appendOrReplaceRosterRow(rows []config.RosterRow, seen map[string]int, row config.RosterRow, replace bool) []config.RosterRow {
	key := rosterKey(row)
	if key == "" {
		return rows
	}
	if idx, ok := seen[key]; ok {
		if replace {
			rows[idx] = row
		}
		return rows
	}
	seen[key] = len(rows)
	return append(rows, row)
}

func rosterKey(row config.RosterRow) string {
	switch {
	case row.RunID != "":
		return "run:" + row.RunID
	case row.SessionID != "":
		return "session:" + row.SessionID
	case row.ID != "":
		return row.Kind + ":" + row.ID
	default:
		return ""
	}
}

func elapsedSeconds(start, updated int64) int {
	if start <= 0 {
		return 0
	}
	if updated <= 0 {
		updated = time.Now().Unix()
	}
	if updated < start {
		return 0
	}
	return int(updated - start)
}

// --- Primary agent CRUD -----------------------------------------------------
//
// The primary agent is the tenant: its ID keys the state database rows, the
// workspace directory and the skill state paths. The ID is therefore
// immutable after creation — "edit" changes a display name and a description
// only — and deletion removes the definition from forebrain.yaml without
// touching the directories or history it owns on disk.

type primaryAgentWriteRequest struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Description   string `json:"description"`
	WorkspaceRoot string `json:"workspace_root"`
	// The unified definition's role decision and the subagent body (P3):
	// Primary absent means a primary agent — every caller before the unified
	// form sent none. The body fields belong to the subagent role alone; a
	// create that names them beside primary:true is refused, and an update
	// judges them by the definition's stored role.
	Primary         *bool    `json:"primary"`
	SystemPrompt    string   `json:"system_prompt"`
	Model           string   `json:"model"`
	ReasoningEffort string   `json:"reasoning_effort"`
	Tools           string   `json:"tools"`
	AllowedTools    []string `json:"allowed_tools"`
}

// carriesSubagentBody reports whether the request carries any field of the
// subagent role, which is what a write refuses when the role is the primary's.
func (req *primaryAgentWriteRequest) carriesSubagentBody() bool {
	return strings.TrimSpace(req.SystemPrompt) != "" ||
		strings.TrimSpace(req.Model) != "" ||
		strings.TrimSpace(req.ReasoningEffort) != "" ||
		strings.TrimSpace(req.Tools) != "" ||
		len(req.AllowedTools) > 0
}

func decodePrimaryAgentBody(w http.ResponseWriter, r *http.Request, req *primaryAgentWriteRequest) bool {
	if err := decodeJSONBody(w, r, jsonBodyLimitSmall, req, jsonBodyStrict()); err != nil {
		writeJSONBodyError(w, err, "")
		return false
	}
	return true
}

func (s *Server) handlePrimaryAgentCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var req primaryAgentWriteRequest
	if !decodePrimaryAgentBody(w, r, &req) {
		return
	}
	id := strings.TrimSpace(req.ID)
	if !config.ValidPrimaryAgentID(id) {
		http.Error(w, "invalid agent id", http.StatusBadRequest)
		return
	}
	// A key naming a built-in subagent type is that type's install-wide default
	// definition, which IsEffectivePrimaryAgent never treats as a primary agent
	// however it is flagged — so creating one here would land a row that is not
	// the agent the caller asked for. The six reserved keys are refused for both
	// roles, by the one rule the shared registry's create uses (P3 ruling #8);
	// the /config panel's creation flow refuses them too (plan 313).
	if config.IsReservedDefinitionID(id) {
		http.Error(w, fmt.Sprintf("%q names a built-in subagent type; choose a different id", id), http.StatusBadRequest)
		return
	}
	// The role is the create's one decision (P3): absent or true is a primary
	// agent — every caller before the unified form sent none — and false is an
	// install-wide subagent definition, which carries the body it runs on and
	// none of a primary agent's workspace.
	primary := req.Primary == nil || *req.Primary
	if primary && req.carriesSubagentBody() {
		http.Error(w, "a primary agent carries no subagent body; create it as a subagent definition instead", http.StatusBadRequest)
		return
	}
	if !primary {
		if strings.TrimSpace(req.SystemPrompt) == "" {
			http.Error(w, fmt.Sprintf("agents.definitions.%s: system_prompt required", id), http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(req.WorkspaceRoot) != "" {
			http.Error(w, "a subagent definition has no workspace root of its own", http.StatusBadRequest)
			return
		}
	}
	// The write runs as one agents-section read-modify-write in the state
	// database (plan 188 W6); written carries the section as stored, so the
	// answer can show the agent the request created even though the running
	// process adopts the change on its next turn.
	var written config.Root
	err := s.withConfigSection(r.Context(), "agents", func(cfg *config.Root) error {
		if cfg.Agents.Definitions == nil {
			cfg.Agents.Definitions = map[string]config.AgentDefinition{}
		}
		if _, exists := cfg.Agents.Definitions[id]; exists {
			return configConflict("agent id already exists")
		}
		definition := config.AgentDefinition{
			DisplayName: strings.TrimSpace(req.Name),
			Description: strings.TrimSpace(req.Description),
		}
		if primary {
			definition.Primary = true
		} else {
			// The subagent role's body (P3 ruling #16): what the subagent
			// runs on. The model is stored as the row id it names when one
			// resolves, and left for the loader's verdict otherwise — the
			// same treatment every stored reference gets.
			definition.SystemPrompt = strings.TrimSpace(req.SystemPrompt)
			definition.ReasoningEffort = strings.TrimSpace(req.ReasoningEffort)
			definition.Tools = strings.TrimSpace(req.Tools)
			if definition.Tools == config.SubagentToolsPick {
				definition.AllowedTools = req.AllowedTools
			}
			if ref := strings.TrimSpace(req.Model); ref != "" {
				if persisted, err := s.persistedConfig(r.Context()); err == nil {
					if row, ok := config.ResolveModelRef(&persisted, "main", ref); ok {
						ref = strings.TrimSpace(row.ID)
					}
				}
				definition.Model = ref
			}
		}
		cfg.Agents.Definitions[id] = definition
		if err := s.validateLoadedRootForAgents(r.Context(), cfg); err != nil {
			return configBadRequest("%v", err)
		}
		// The workspace root is derived from the tenant key (<home>/workspaces/
		// <id>, or <home>/workspace for main); the config schema has no override
		// for it. A caller may pass the root it expects to have that expectation
		// checked against the derived one — a different path is a mismatch, not
		// a relocation, and is refused before anything is written.
		if expected := strings.TrimSpace(req.WorkspaceRoot); expected != "" {
			derived, err := derivedWorkspaceRoot(s.Home, cfg, id)
			if err != nil {
				return configBadRequest("%v", err)
			}
			if !sameWorkspaceRoot(expected, derived) {
				return configBadRequest("workspace_root is derived from the agent id: %s", derived)
			}
		}
		written = *cfg
		return nil
	})
	if err != nil {
		failConfigSection(w, err)
		return
	}
	resolver, err := config.NewResolver(s.Home, &written)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The workspace subdirectories (skills, shared roots) are materialised on
	// demand exactly as a switch would.
	for _, sum := range resolver.All() {
		if sum.ID == id {
			_ = config.EnsurePrimaryAgentDirs(sum)
			break
		}
	}
	// The row is persisted; the process still runs on its own snapshot until a
	// reload. Adopt the write before answering, so the agent this response
	// announces exists for the next call — a create is followed by a switch in
	// the same breath (plan 079), and that switch reads the running config.
	if err := s.adoptAgentWrite(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writePrimaryAgentsListing(w, resolver)
}

// derivedWorkspaceRoot is the workspace root the resolver assigns id under
// cfg — the one place that convention lives.
// adoptAgentWrite makes a primary-agent write visible to the running process.
// The section goes to the state database; the runners keep the snapshot they
// loaded until a reload composes it again, and a create/update/delete that is
// not adopted answers 200 while the very next call still reports the agent as
// unknown. A failure here is the request's failure: answering success would
// describe configuration the process cannot use.
func (s *Server) adoptAgentWrite(ctx context.Context, id string) error {
	if s == nil || s.Env == nil {
		return nil
	}
	if err := s.Env.SyncConfigFromDB(ctx); err != nil {
		return fmt.Errorf("apply agent %q: %w", id, err)
	}
	return nil
}

func derivedWorkspaceRoot(home string, cfg *config.Root, id string) (string, error) {
	resolver, err := config.NewResolver(strings.TrimSpace(home), cfg)
	if err != nil {
		return "", err
	}
	for _, sum := range resolver.All() {
		if sum.ID == id {
			return sum.WorkspaceRoot, nil
		}
	}
	return "", fmt.Errorf("agent %q did not resolve", id)
}

// sameWorkspaceRoot compares two spellings of a workspace root. The derived
// root need not exist yet, so the comparison resolves the deepest existing
// ancestor of each side rather than requiring the whole path.
func sameWorkspaceRoot(a, b string) bool {
	return skill.CanonicalSkillPath(a) == skill.CanonicalSkillPath(b)
}

// writePrimaryAgentsListing answers a primary-agent write with the listing
// the read endpoint serves — the active agent included, since a create, edit
// or delete never moves it.
func writePrimaryAgentsListing(w http.ResponseWriter, resolver *config.Resolver) {
	active, err := resolver.Active()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeAgentsJSON(w, primaryAgentsResponse{ActiveID: active.ID, Records: slashedPrimaryAgents(resolver.All())})
}

// validateLoadedRootForAgents applies the loader's own validation to the
// about-to-be-written root, so a config the CLI would reject never lands.
//
// A section write hands the validator a root holding that one section, so the
// install-wide model table — one row per model in its own table, not a section
// — is absent from it. A global subagent row that names a model-table row id
// must still resolve (owner 2026-11-19: creating an agent failed with
// "must be provider/model" whenever a row pointed at the table), while a
// reference naming nothing stays refused. The table is therefore borrowed from
// the persisted configuration before validating.
func (s *Server) validateLoadedRootForAgents(ctx context.Context, cfg *config.Root) error {
	if cfg != nil && len(cfg.LLMModels) == 0 && s != nil && s.Env != nil {
		if stored, err := s.Env.ComposedPersistedConfig(ctx); err == nil {
			cfg.LLMModels = stored.LLMModels
		}
	}
	return config.ValidateAgentRoot(cfg)
}

func (s *Server) handlePrimaryAgentUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	var req primaryAgentWriteRequest
	if !decodePrimaryAgentBody(w, r, &req) {
		return
	}
	var written config.Root
	err := s.withConfigSection(r.Context(), "agents", func(cfg *config.Root) error {
		def, exists := cfg.Agents.Definitions[id]
		if !exists {
			return &configSectionError{status: http.StatusNotFound, msg: "agent not found"}
		}
		// The ID is the tenant key and never moves, and neither does the role
		// (P3): Primary was the create's decision, so this write judges the
		// request by the role the stored definition plays. A primary keeps
		// today's presentation-only edit; a subagent definition takes its
		// body whole — the same shape the shared routes write — and keeps its
		// display name, order and role.
		if def.Primary {
			if req.carriesSubagentBody() {
				return configBadRequest("a primary agent carries no subagent body; its definition is not a subagent definition")
			}
			def.DisplayName = strings.TrimSpace(req.Name)
			def.Description = strings.TrimSpace(req.Description)
		} else {
			def.Description = strings.TrimSpace(req.Description)
			def.SystemPrompt = strings.TrimSpace(req.SystemPrompt)
			def.ReasoningEffort = strings.TrimSpace(req.ReasoningEffort)
			def.Tools = strings.TrimSpace(req.Tools)
			if def.Tools == config.SubagentToolsPick {
				def.AllowedTools = req.AllowedTools
			} else {
				def.AllowedTools = nil
			}
			if ref := strings.TrimSpace(req.Model); ref != "" {
				if persisted, err := s.persistedConfig(r.Context()); err == nil {
					if row, ok := config.ResolveModelRef(&persisted, "main", ref); ok {
						ref = strings.TrimSpace(row.ID)
					}
				}
				def.Model = ref
			} else {
				def.Model = ""
			}
		}
		cfg.Agents.Definitions[id] = def
		if err := s.validateLoadedRootForAgents(r.Context(), cfg); err != nil {
			return configBadRequest("%v", err)
		}
		written = *cfg
		return nil
	})
	if err != nil {
		failConfigSection(w, err)
		return
	}
	resolver, err := config.NewResolver(s.Home, &written)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := s.adoptAgentWrite(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writePrimaryAgentsListing(w, resolver)
}

func (s *Server) handlePrimaryAgentDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	active, err := s.activePrimarySummary()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var written config.Root
	err = s.withConfigSection(r.Context(), "agents", func(cfg *config.Root) error {
		if _, exists := cfg.Agents.Definitions[id]; !exists {
			return &configSectionError{status: http.StatusNotFound, msg: "agent not found"}
		}
		if id == active.ID {
			return configConflict("cannot delete the active primary agent")
		}
		if id == "main" {
			return configConflict("cannot delete the default primary agent")
		}
		delete(cfg.Agents.Definitions, id)
		written = *cfg
		return nil
	})
	if err != nil {
		failConfigSection(w, err)
		return
	}
	if err := s.adoptAgentWrite(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	resolver, err := config.NewResolver(s.Home, &written)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeAgentsJSON(w, primaryAgentsResponse{ActiveID: active.ID, Records: slashedPrimaryAgents(resolver.All())})
}
