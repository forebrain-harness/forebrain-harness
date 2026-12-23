package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

func (s *Server) handleWorkspaceTree(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	root, full, err := s.resolveFilesPath(r.Context(), q.Get("session_id"), q.Get("project_id"), strings.TrimSpace(q.Get("path")))
	if err != nil {
		if errors.Is(err, tool.ErrPathNotAllowed) {
			http.Error(w, "path is outside the workspace", http.StatusBadRequest)
			return
		}
		writeFilesRootError(w, err)
		return
	}
	st, statErr := os.Stat(full)
	if statErr != nil {
		http.Error(w, statErr.Error(), http.StatusNotFound)
		return
	}
	if !st.IsDir() {
		http.Error(w, "not a directory", http.StatusBadRequest)
		return
	}
	entries, readErr := os.ReadDir(full)
	if readErr != nil {
		http.Error(w, readErr.Error(), http.StatusInternalServerError)
		return
	}
	type row struct {
		Name  string `json:"name"`
		Path  string `json:"path"`
		IsDir bool   `json:"is_dir"`
	}
	out := make([]row, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		// The version store's history is not workspace content: it never
		// shows in the tree, exactly like .git.
		if name == ".git" || name == ".versions" {
			continue
		}
		entryPath := filepath.Join(full, name)
		info, infoErr := os.Stat(entryPath)
		if infoErr != nil {
			// Broken link or unreadable entry: not something the tree can
			// open, so it is not listed.
			continue
		}
		resolved, resolveErr := tool.ResolveWithinRoots(entryPath, []string{root})
		if resolveErr != nil {
			continue
		}
		rel, relErr := filepath.Rel(root, resolved)
		if relErr != nil {
			continue
		}
		out = append(out, row{Name: name, Path: filepath.ToSlash(rel), IsDir: info.IsDir()})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		li, lj := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if li != lj {
			return li < lj
		}
		return out[i].Name < out[j].Name
	})
	relRoot, relErr := filepath.Rel(root, full)
	if relErr != nil {
		http.Error(w, relErr.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"path":    filepath.ToSlash(relRoot),
		"records": out,
	})
}

// modelsDiscoveryTimeout bounds one ChatGPT model discovery inside a /models
// request. The listing is one HTTP call on already-loaded credentials; a
// stuck upstream must not hold the HTTP request open with it.
const modelsDiscoveryTimeout = 10 * time.Second

func (s *Server) handleModelsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	limit := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	q := turn.ModelCatalogQuery{
		Query:    strings.TrimSpace(r.URL.Query().Get("q")),
		Provider: strings.TrimSpace(r.URL.Query().Get("provider")),
		Limit:    limit,
	}
	ctx, cancel := context.WithTimeout(r.Context(), modelsDiscoveryTimeout)
	defer cancel()
	var listing turn.ModelCatalogListing
	if s != nil && s.Core != nil {
		listing = s.Core.ListModelCatalogLive(ctx, q)
	} else {
		listing = turn.ListModelCatalogLive(ctx, nil, q)
	}
	if listing.Records == nil {
		listing.Records = []turn.ModelRecord{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"records": listing.Records,
		"status":  listing.Status,
		// The endpoint each provider defaults to. It rides with the catalog
		// because it is catalog metadata, not a per-provider setting: a form
		// offering the providers fills the base URL in from here instead of
		// keeping its own copy of the table.
		"provider_base_urls": providerBaseURLDefaults(),
	})
}

// providerBaseURLDefault is one provider's default endpoint, as the listing
// reports it.
type providerBaseURLDefault struct {
	Provider string `json:"provider"`
	BaseURL  string `json:"base_url"`
}

// providerBaseURLDefaults lists the table in provider order. A list rather
// than an object: a client that camel-cases response keys would rewrite an
// object's keys, and a provider id is data — arcee-ai must not arrive as
// arceeAi.
func providerBaseURLDefaults() []providerBaseURLDefault {
	table := config.ProviderDefaultBaseURLTable()
	providers := make([]string, 0, len(table))
	for provider := range table {
		providers = append(providers, provider)
	}
	sort.Strings(providers)
	out := make([]providerBaseURLDefault, 0, len(providers))
	for _, provider := range providers {
		out = append(out, providerBaseURLDefault{Provider: provider, BaseURL: table[provider]})
	}
	return out
}

func (s *Server) handleSlashCommands(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	surface, err := slashDiscoverySurfaceForChannel(r.URL.Query().Get("surface"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	opts := turn.DiscoveryOptions{
		DuringRun:        parseBoolQuery(r, "during_run"),
		SideConversation: parseBoolQuery(r, "side"),
		// The list a subagent's own view offers: the commands that act on the
		// conversation are dropped (plan 007's D4 classification).
		SubagentView: strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("view")), "subagent"),
	}
	type slashOptionsPayload struct {
		DuringRun        bool `json:"during_run"`
		SideConversation bool `json:"side_conversation"`
	}
	var records []turn.SlashCommandRecord
	if s != nil && s.Core != nil {
		records = s.Core.ListSlashCommands(surface, query, opts)
	} else {
		records = turn.ListSlashCommands(surface, query, opts)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"surface": surface,
		"query":   query,
		"options": slashOptionsPayload{
			DuringRun:        opts.DuringRun,
			SideConversation: opts.SideConversation,
		},
		"records": records,
	})
}

func (s *Server) handleWorkspaceSnippet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	rel := strings.TrimSpace(q.Get("path"))
	if rel == "" {
		http.Error(w, "path required", http.StatusBadRequest)
		return
	}
	_, full, resolveErr := s.resolveFilesPath(r.Context(), q.Get("session_id"), q.Get("project_id"), rel)
	if resolveErr != nil {
		if errors.Is(resolveErr, tool.ErrPathNotAllowed) {
			http.Error(w, "path is outside the workspace", http.StatusBadRequest)
			return
		}
		writeFilesRootError(w, resolveErr)
		return
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	start, _ := strconv.Atoi(r.URL.Query().Get("start"))
	end, _ := strconv.Atoi(r.URL.Query().Get("end"))
	if start <= 0 {
		start = 1
	}
	if end <= 0 || end > len(lines) {
		end = minInt(len(lines), start+200)
	}
	if start > end {
		start = 1
	}
	sel := lines[start-1 : end]
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"path":    rel,
		"start":   start,
		"end":     end,
		"content": strings.Join(sel, "\n"),
	})
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func parseBoolQuery(r *http.Request, key string) bool {
	raw := strings.TrimSpace(strings.ToLower(r.URL.Query().Get(key)))
	switch raw {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// toolMetas is the tool table the active primary agent's runtime exposes, or
// nothing when there is no runtime to read it from.
func (s *Server) toolMetas() []event.ToolMeta {
	if s.Runner == nil || s.Env.Tools() == nil {
		return []event.ToolMeta{}
	}
	return s.Env.Tools().ToolMetas()
}

// toolMetaMatches is the tool table's search box: it reads the tool's own name
// and the description the model is given.
func toolMetaMatches(meta event.ToolMeta, q string) bool {
	needle := strings.ToLower(q)
	return strings.Contains(strings.ToLower(meta.Name), needle) ||
		strings.Contains(strings.ToLower(meta.Description), needle)
}

func (s *Server) handleToolsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	metas := s.toolMetas()
	q := readListQuery(r)
	if !q.Paged {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(metas)
		return
	}
	// The category dropdown offers every category the runtime exposes, not
	// only the ones the current filters leave: a filter that could hide the
	// choice that undoes it would be a trap.
	categories := []string{}
	seen := map[string]bool{}
	for _, meta := range metas {
		category := strings.TrimSpace(meta.Category)
		if category == "" || seen[category] {
			continue
		}
		seen[category] = true
		categories = append(categories, category)
	}
	sort.Strings(categories)
	categoryFilter := strings.TrimSpace(r.URL.Query().Get("category"))
	typeFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("type")))
	matched := make([]event.ToolMeta, 0, len(metas))
	for _, meta := range metas {
		if categoryFilter != "" && !strings.EqualFold(strings.TrimSpace(meta.Category), categoryFilter) {
			continue
		}
		switch typeFilter {
		case "readonly":
			if !meta.ReadOnly {
				continue
			}
		case "write":
			if meta.ReadOnly {
				continue
			}
		}
		if q.Q != "" && !toolMetaMatches(meta, q.Q) {
			continue
		}
		matched = append(matched, meta)
	}
	sort.SliceStable(matched, func(i, j int) bool {
		return strings.ToLower(matched[i].Name) < strings.ToLower(matched[j].Name)
	})
	page, servedPage := pageOf(matched, q)
	writeListPage(w, "tools", page, len(matched), servedPage, q, map[string]any{"categories": categories})
}

// permissionRuleRow is one rule as the permission pages list it.
type permissionRuleRow struct {
	Source      safety.PermissionSource   `json:"source"`
	Behavior    safety.PermissionBehavior `json:"behavior"`
	ToolName    string                    `json:"tool_name"`
	RuleContent string                    `json:"rule_content,omitempty"`
	// Rule is the rule exactly as stored. RuleContent is its display text,
	// which for a command prefix or a literal command is not a field of the
	// rule at all, so removing a listed rule sends this back, never the text.
	Rule safety.PermissionRuleValue `json:"rule"`
}

// permissionRuleRows flattens a snapshot's rules into listing rows, filtered
// by source and behavior (empty matches all) and in one stable order.
func permissionRuleRows(snap safety.Snapshot, srcFilter, behaviorFilter string) []permissionRuleRow {
	rules := make([]permissionRuleRow, 0, 64)
	for src, byBehavior := range snap.Rules {
		if srcFilter != "" && !strings.EqualFold(string(src), srcFilter) {
			continue
		}
		for behavior, list := range byBehavior {
			if behaviorFilter != "" && !strings.EqualFold(string(behavior), behaviorFilter) {
				continue
			}
			for _, it := range list {
				rules = append(rules, permissionRuleRow{
					Source:   src,
					Behavior: behavior,
					ToolName: it.ToolName,
					// A rule's text can live in any of three fields; the engine
					// owns which one names it, so a prefix or a literal command
					// is not shown as a bare tool name here.
					RuleContent: safety.RuleContentDisplay(it),
					Rule:        it,
				})
			}
		}
	}
	sort.SliceStable(rules, func(i, j int) bool {
		if rules[i].Source != rules[j].Source {
			return rules[i].Source < rules[j].Source
		}
		if rules[i].Behavior != rules[j].Behavior {
			return rules[i].Behavior < rules[j].Behavior
		}
		if !strings.EqualFold(rules[i].ToolName, rules[j].ToolName) {
			return strings.ToLower(rules[i].ToolName) < strings.ToLower(rules[j].ToolName)
		}
		return rules[i].RuleContent < rules[j].RuleContent
	})
	return rules
}

func (s *Server) handlePermissionRules(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	srcFilter := strings.TrimSpace(r.URL.Query().Get("source"))
	behaviorFilter := strings.TrimSpace(r.URL.Query().Get("behavior"))
	var snap safety.Snapshot
	if sid := strings.TrimSpace(r.URL.Query().Get("session_id")); sid != "" {
		runner := s.runnerFor(r.Context(), sid)
		if runner == nil {
			http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
			return
		}
		snap = runner.PermissionSnapshotForSession(sid)
	} else {
		scope, ok := s.agentPermissionScope()
		if !ok {
			http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
			return
		}
		snap = scope.rt.Snapshot(scope.cfg)
	}
	rules := permissionRuleRows(snap, srcFilter, behaviorFilter)
	q := readListQuery(r)
	if !q.Paged {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"mode":  snap.Mode,
			"rules": rules,
		})
		return
	}
	// The search box reads the tool the rule names and the rule's own text.
	needle := strings.ToLower(q.Q)
	matched := make([]permissionRuleRow, 0, len(rules))
	for _, rule := range rules {
		if q.Q != "" &&
			!strings.Contains(strings.ToLower(rule.ToolName), needle) &&
			!strings.Contains(strings.ToLower(rule.RuleContent), needle) {
			continue
		}
		matched = append(matched, rule)
	}
	page, servedPage := pageOf(matched, q)
	writeListPage(w, "rules", page, len(matched), servedPage, q, map[string]any{"mode": snap.Mode})
}

// fullAccessInForce is "this configuration runs with full access": the
// environment flag forced it, or the preset it derives is full access. The
// project-scoped permission endpoints have no conversation to ask, so the
// configuration is the whole answer — a conversation-scoped call goes through
// its runner instead, which knows the session's own preset.
func fullAccessInForce(cfg *config.Root) bool {
	return safety.RuntimeYOLOEnabled() || (cfg != nil && cfg.DangerFullAccessEnabled())
}

func (s *Server) handlePermissionEvaluate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ToolName  string `json:"tool_name"`
		Input     string `json:"input"`
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, "json", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(body.ToolName) == "" {
		http.Error(w, "tool_name required", http.StatusBadRequest)
		return
	}
	var d safety.Decision
	if sid := strings.TrimSpace(body.SessionID); sid != "" {
		runner := s.runnerFor(r.Context(), sid)
		if runner == nil {
			http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
			return
		}
		d = runner.EvaluatePermissionForSession(sid, body.ToolName, body.Input)
	} else {
		scope, ok := s.agentPermissionScope()
		if !ok {
			http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
			return
		}
		d = scope.rt.Evaluate("", body.ToolName, body.Input, scope.cfg, fullAccessInForce(scope.cfg))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(d)
}

func (s *Server) handlePermissionExplain(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	toolName := strings.TrimSpace(r.URL.Query().Get("tool_name"))
	input := strings.TrimSpace(r.URL.Query().Get("input"))
	sessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))
	if toolName == "" {
		http.Error(w, "tool_name required", http.StatusBadRequest)
		return
	}
	var ex safety.ExplainResult
	if sessionID != "" {
		runner := s.runnerFor(r.Context(), sessionID)
		if runner == nil {
			http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
			return
		}
		ex = runner.ExplainPermissionForSession(sessionID, toolName, input)
	} else {
		scope, ok := s.agentPermissionScope()
		if !ok {
			http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
			return
		}
		ex = scope.rt.Explain("", toolName, input, scope.cfg, fullAccessInForce(scope.cfg))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(ex)
}

// handlePermissionUpdate changes either one conversation's own permissions —
// in the runner that conversation runs on — or the active primary agent's
// local rules, which every live runner of the agent then holds too. A
// project's rules are the project space's to change
// (handleProjectPermissionUpdate); this endpoint is not bound to any project,
// least of all the one the gateway process was launched in.
func (s *Server) handlePermissionUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var u safety.PermissionUpdate
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&u); err != nil {
		http.Error(w, "json", http.StatusBadRequest)
		return
	}
	if u.Type == "" {
		http.Error(w, "type required", http.StatusBadRequest)
		return
	}
	if u.Destination == "" {
		u.Destination = safety.DestinationSession
	}
	// Refuse an update that would never take effect instead of reporting
	// success for a rule the store will drop.
	if refusal := safety.ExplainRefusedUpdate(u.Destination, u.Behavior); refusal != "" {
		http.Error(w, refusal, http.StatusBadRequest)
		return
	}
	switch u.Destination {
	case safety.DestinationSession:
		sid := strings.TrimSpace(u.SessionID)
		if sid == "" {
			http.Error(w, "session_id required for session destination", http.StatusBadRequest)
			return
		}
		// The rule lands in the permission store of the conversation it
		// names, so that conversation must be this agent's own: another
		// agent's is answered as missing and its store is never written.
		owned, err := s.sessionOwned(r.Context(), sid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !owned {
			http.NotFound(w, r)
			return
		}
		runner := s.runnerFor(r.Context(), sid)
		if runner == nil {
			http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
			return
		}
		runner.ApplyPermissionUpdate(u)
	case safety.DestinationLocalSettings, safety.DestinationOperatorRules:
		switch u.Type {
		case safety.UpdateAddRules, safety.UpdateReplaceRules, safety.UpdateRemoveRules:
		default:
			http.Error(w, "type must be addRules, replaceRules or removeRules", http.StatusBadRequest)
			return
		}
		scope, ok := s.agentPermissionScope()
		if !ok {
			http.Error(w, "permissions unavailable", http.StatusServiceUnavailable)
			return
		}
		scope.rt.ApplyUpdate(u, scope.cfg, scope.paths)
		for _, runner := range s.liveRunners() {
			runner.ApplyPermissionUpdate(u)
		}
	case safety.DestinationProjectSettings:
		http.Error(w, "project rules are changed in the project's own space", http.StatusBadRequest)
		return
	default:
		http.Error(w, "unsupported destination", http.StatusBadRequest)
		return
	}
	if s.Env != nil {
		s.Env.RefreshSandboxRuntime()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

// permissionScope is a permission runtime loaded from exactly the files one
// scope's sessions read: the active primary agent's local settings, plus a
// project's own settings when the scope is a project.
type permissionScope struct {
	paths safety.Paths
	cfg   *config.Root
	rt    *safety.Runtime
}

func (s *Server) loadPermissionScope(projectRoot, projectType string) (permissionScope, bool) {
	cfg := s.liveCfg() // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
	if cfg == nil {
		return permissionScope{}, false
	}
	paths := safety.Paths{
		Home: strings.TrimSpace(s.Home), WorkspaceRoot: s.activeWorkspaceRoot(), ProjectRoot: projectRoot,
		// The caller's row decides: a batch project's rules file is readable
		// with no trust record (owner 2026-11-25).
		ProjectTrusted: state.NormalizeProjectType(projectType) == state.ProjectTypeBatch,
	}
	rt := safety.NewRuntime()
	rt.LoadFromDisk(cfg, paths)
	return permissionScope{paths: paths, cfg: cfg, rt: rt}, true
}

// agentPermissionScope is the active primary agent's own permission state:
// its local rules and the configuration, with no project in it. An
// agent-level answer never comes from the runner of whichever project the
// gateway process happened to be launched in.
func (s *Server) agentPermissionScope() (permissionScope, bool) {
	return s.loadPermissionScope("", "")
}

// liveRunners is every runner the agent's conversations run on: the gateway's
// own and each project runner in the pool.
func (s *Server) liveRunners() []*run.Runner {
	var runners []*run.Runner
	if s.Runner != nil {
		runners = append(runners, s.Runner)
	}
	if s.Env != nil {
		if pool := s.Env.RunnerPool(); pool != nil {
			runners = append(runners, pool.Runners()...)
		}
	}
	return runners
}

func (s *Server) handleFiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Files == nil {
		http.Error(w, "files disabled", http.StatusServiceUnavailable)
		return
	}
	maxBytes := s.Files.Cfg.MaxUploadBytes
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	if err := r.ParseMultipartForm(maxBytes); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// A file belongs to one of this agent's conversations: the row references
	// the session, and every read of it is filtered by the session's tenant.
	sessionID := strings.TrimSpace(r.FormValue("session_id"))
	if sessionID == "" {
		http.Error(w, "session_id is required to upload a file", http.StatusBadRequest)
		return
	}
	owned, ownershipErr := s.sessionOwned(r.Context(), sessionID)
	if ownershipErr != nil {
		http.Error(w, ownershipErr.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	fh, _, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "file required", http.StatusBadRequest)
		return
	}
	defer fh.Close()
	filename := "upload.bin"
	if mf := r.MultipartForm; mf != nil && mf.File != nil {
		if arr := mf.File["file"]; len(arr) > 0 && arr[0] != nil && strings.TrimSpace(arr[0].Filename) != "" {
			filename = arr[0].Filename
		}
	}
	mediaType := ""
	if mf := r.MultipartForm; mf != nil && mf.File != nil {
		if arr := mf.File["file"]; len(arr) > 0 && arr[0] != nil {
			mediaType = strings.TrimSpace(arr[0].Header.Get("Content-Type"))
		}
	}
	rec, err := s.createUpload(r.Context(), sessionID, r.FormValue("dir"), filename, fh, mediaType, uploadOptions{
		createDir:   formBool(r, "create_dir", false),
		rememberDir: formBool(r, "remember_dir", true),
	})
	if err != nil {
		writeUploadError(w, err)
		return
	}
	savedName := strings.TrimSpace(rec.OriginalName)
	if rec.ProjectPath != "" {
		savedName = filepath.Base(rec.ProjectPath)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{"file_id": rec.ID, "name": savedName})
}

// uploadOptions are the per-upload choices the form carries beyond the file:
// creating the named project directory (a clipboard paste lands in
// .forebrain/attachments without a "save to" dialog) and leaving the dialog's
// remembered directory alone.
type uploadOptions struct {
	createDir   bool
	rememberDir bool
}

// formBool reads a boolean form field, falling back when the field is absent
// or unrecognized.
func formBool(r *http.Request, name string, fallback bool) bool {
	switch strings.ToLower(strings.TrimSpace(r.FormValue(name))) {
	case "1", "true", "on", "yes":
		return true
	case "0", "false", "off", "no":
		return false
	}
	return fallback
}

// createUpload saves one upload for a session. On the local backend the file is
// written into the directory dir named under the session's project root (an
// empty dir is the root itself, which must exist — the new-folder endpoint is
// what makes a directory, so an upload never creates one implicitly) and the
// project remembers dir as its last attach directory. The S3 backend has no
// project path: it ignores dir and keeps its workspace-backed behaviour.
func (s *Server) createUpload(ctx context.Context, sessionID, dir, filename string, body io.Reader, mediaType string, opts uploadOptions) (*state.File, error) {
	if s.Files == nil {
		return nil, fmt.Errorf("files disabled")
	}
	if s.Files.Cfg.DefaultStorageBackend == state.StorageBackendS3 {
		return s.Files.CreateFromReader(ctx, sessionID, filename, body, 0, mediaType)
	}
	store := s.projectStore()
	if store == nil {
		return nil, errProjectRequired
	}
	project, ok, err := store.ProjectForSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if !ok {
		// A conversation with no project — a primary-agent workshop task —
		// has nowhere in a project to save an attachment to.
		return nil, errProjectRequired
	}
	root, err := existingFilesRoot(project.Root)
	if err != nil {
		return nil, err
	}
	rel, abs, err := projectDir(root, dir)
	if err != nil {
		return nil, err
	}
	if st, statErr := os.Stat(abs); statErr != nil || !st.IsDir() {
		if !opts.createDir {
			return nil, errUploadDirMissing
		}
		if mkErr := os.MkdirAll(abs, 0o755); mkErr != nil {
			return nil, mkErr
		}
	}
	rec, err := s.Files.CreateInProject(ctx, sessionID, root, rel, filename, body, 0, mediaType)
	if err != nil {
		return nil, err
	}
	// The dialog reopens here. A failure to remember is not worth failing the
	// upload over: the file is already saved. A clipboard paste names its own
	// folder and leaves the dialog's remembered directory alone.
	if opts.rememberDir {
		_ = store.SetLastAttachDir(ctx, project.ID, rel)
	}
	return rec, nil
}

// writeUploadError maps an upload's failure onto a status: a conversation with
// no project is the session-create refusal, a directory outside the project or
// missing is a 400, and anything else keeps the 400 the endpoint has always
// answered a bad upload with.
func writeUploadError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errProjectRequired):
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "project_required"})
	case errors.Is(err, errUploadDirOutside), errors.Is(err, errUploadDirMissing):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		http.Error(w, err.Error(), http.StatusBadRequest)
	}
}

func (s *Server) handleFileOne(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Files == nil {
		http.Error(w, "files disabled", http.StatusServiceUnavailable)
		return
	}
	id := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(id) == "" {
		http.NotFound(w, r)
		return
	}
	f, err := s.Files.Get(r.Context(), s.Sessions.AgentID(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(f)
}

func (s *Server) handleFileDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Files == nil {
		http.Error(w, "files disabled", http.StatusServiceUnavailable)
		return
	}
	id := ParamsFromContext(r.Context()).ByName("id")
	f, err := s.Files.Get(r.Context(), s.Sessions.AgentID(), id)
	if err != nil || f == nil {
		http.NotFound(w, r)
		return
	}
	p, ok := s.Files.OriginalPath(r.Context(), f)
	if ok && attachmentWantsInline(r) {
		// A page drawing the file in place asks for it; the file is shown only
		// when it is a kind a browser can draw safely, a download otherwise.
		if file, openErr := os.Open(p); openErr == nil {
			defer file.Close()
			serveAttachmentFile(w, r, file, f.OriginalName, true)
			return
		}
	}
	if !ok {
		if strings.EqualFold(f.StorageBackend, string(state.StorageBackendS3)) && strings.TrimSpace(f.StorageKey) != "" {
			rc, ct, _, _, err := s.Files.GetOriginalObject(r.Context(), f.StorageBucket, f.StorageKey)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			defer rc.Close()
			w.Header().Set("Content-Type", ct)
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", f.OriginalName))
			_, _ = io.Copy(w, rc)
			return
		}
		http.Error(w, "download not available for this storage backend", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", f.MediaType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", f.OriginalName))
	http.ServeFile(w, r, p)
}

func (s *Server) handleFileParse(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Files == nil {
		http.Error(w, "files disabled", http.StatusServiceUnavailable)
		return
	}
	id := ParamsFromContext(r.Context()).ByName("id")
	agentID := s.Sessions.AgentID()
	f, err := s.Files.Get(r.Context(), agentID, id)
	if err != nil || f == nil {
		http.NotFound(w, r)
		return
	}
	txt, parser, err := s.Files.EnsureParsedText(r.Context(), agentID, id)
	if err != nil {
		_ = s.Files.UpdateParseFailed(r.Context(), id, err.Error())
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "parser": parser, "text_bytes": len(txt)})
}

func (s *Server) handleFileText(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Files == nil {
		http.Error(w, "files disabled", http.StatusServiceUnavailable)
		return
	}
	id := ParamsFromContext(r.Context()).ByName("id")
	f, err := s.Files.Get(r.Context(), s.Sessions.AgentID(), id)
	if err != nil || f == nil {
		http.NotFound(w, r)
		return
	}
	p, ok := s.Files.ParsedTextLocalPath(f)
	if !ok {
		http.Error(w, "text not ready", http.StatusNotFound)
		return
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		http.Error(w, "text not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write(raw)
}
