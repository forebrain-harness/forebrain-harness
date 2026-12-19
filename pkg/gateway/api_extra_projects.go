package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/forebrain-harness/forebrain-harness/pkg/assembly"
	"github.com/forebrain-harness/forebrain-harness/pkg/channel"
	"github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

type projectPayload struct {
	Name           string `json:"name"`
	Icon           string `json:"icon"`
	Description    string `json:"description"`
	Instructions   string `json:"instructions"`
	Root           string `json:"root"`
	Trust          bool   `json:"trust"`
	MemoryScope    string `json:"memory_scope"`
	ResourceAccess *bool  `json:"resource_access"`
	Pinned         *bool  `json:"pinned"`
	ProjectType    string `json:"project_type"`
	// TaskNotify replaces the batch project's end-of-execution notification
	// targets. A pointer, so "not in this request" and "make it empty" are
	// different requests (plan 151).
	TaskNotify *[]state.TaskNotifyTarget `json:"task_notify"`
	// BatchSandbox sets the batch project's sandbox switch (plans/216). A
	// pointer for the same reason as TaskNotify; unset means "leave it as the
	// project has it", and a request that switches the project to batch with
	// the switch unset takes the install's default.
	BatchSandbox *bool `json:"batch_sandbox"`
}

// projectIsTrusted reads the persisted trust decision for one project root —
// the same record the launch prompt writes and the skill/MCP gates read.
func projectIsTrusted(home string, root string) bool {
	home = strings.TrimSpace(home)
	root = strings.TrimSpace(root)
	if home == "" || root == "" {
		return false
	}
	project, err := safety.ResolveRegisteredProject(root)
	if err != nil {
		return false
	}
	trusted, err := safety.IsTrusted(home, project)
	return err == nil && trusted
}

// batchSandboxDefault is the install's batch.sandbox_default: the sandbox
// switch a new batch project starts with, and the one a project takes when it
// becomes a batch project (plans/216). A build with no configuration loaded
// answers with the setting's own default, which is what an unset setting means.
func (s *Server) batchSandboxDefault() bool {
	if cfg := s.liveCfg(); cfg != nil { // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
		return cfg.Batch.EffectiveSandboxDefault()
	}
	return config.BatchSection{}.EffectiveSandboxDefault()
}

func (s *Server) projectRow(p state.Project) map[string]any {
	// Always an array: a project that notifies nobody says so with [], never
	// with null.
	taskNotify := p.TaskNotify
	if taskNotify == nil {
		taskNotify = []state.TaskNotifyTarget{}
	}
	return map[string]any{
		"id":              p.ID,
		"name":            p.Name,
		"icon":            p.Icon,
		"description":     p.Description,
		"instructions":    p.Instructions,
		"root":            p.Root,
		"project_key":     p.ProjectKey,
		"memory_scope":    p.MemoryScope,
		"resource_access": p.ResourceAccess,
		"pinned":          p.Pinned,
		"last_attach_dir": p.LastAttachDir,
		"project_type":    state.NormalizeProjectType(p.ProjectType),
		"task_notify":     taskNotify,
		"batch_sandbox":   p.BatchSandbox,
		"created_at":      p.CreatedAt,
		"updated_at":      p.UpdatedAt,
		// trust_level: a root nobody has judged yet asks for the trust prompt
		// before it can be used. missing: the root is no longer a directory —
		// the lists leave such a project out (visibleProjects), and a single
		// read still reports the fact.
		"trust_level": projectTrustLevel(s.Home, p.Root),
		"missing":     !hostDirExists(p.Root),
	}
}

// projectRows answers a project page's rows: the stored project, the facts a
// table draws beside it (a trust decision, a missing root) and the count of
// the project's conversations — one grouped query for the whole page, not one
// per row.
func (s *Server) projectRows(ctx context.Context, projects []state.Project) ([]map[string]any, error) {
	ids := make([]string, 0, len(projects))
	for _, p := range projects {
		ids = append(ids, p.ID)
	}
	counts := map[string]int{}
	if s.Sessions != nil {
		var err error
		if counts, err = s.Sessions.ConversationCountsByProject(ctx, ids); err != nil {
			return nil, err
		}
	}
	rows := make([]map[string]any, 0, len(projects))
	for _, p := range projects {
		row := s.projectRow(p)
		row["session_count"] = counts[p.ID]
		rows = append(rows, row)
	}
	return rows, nil
}

func (s *Server) handleProjectsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	q := readListQuery(r)
	// require_dir narrows the answer to projects the composer can open: its
	// project picker offers a directory that is gone to nobody (owner
	// 2026-11-28). Every other reader — the project table, the chat drawer's
	// filter, the folder dialog — keeps those rows: a project whose directory
	// is gone still owns its conversations, and they stay readable.
	requireDir, _ := strconv.ParseBool(strings.TrimSpace(r.URL.Query().Get("require_dir")))
	if !q.Paged {
		// The chat project picker and the folder dialog read this list whole,
		// windowed by their own limit/offset: only a table pages it.
		query := r.URL.Query()
		limit := intFromQuery(query.Get("limit"), 50)
		offset := intFromQuery(query.Get("offset"), 0)
		opts := state.ListProjectsOptions{
			Search: strings.TrimSpace(query.Get("search")),
			Sort:   strings.TrimSpace(query.Get("sort")),
		}
		projects := []state.Project{}
		if requireDir {
			visible, err := visibleProjects(r.Context(), store, opts)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if offset < len(visible) {
				projects = visible[offset:min(offset+limit, len(visible))]
			}
		} else {
			listed, err := store.ListProjects(r.Context(), opts, limit, offset)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			projects = listed
		}
		rows, err := s.projectRows(r.Context(), projects)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"projects": rows})
		return
	}
	// "q" is the table's search box; "search" is the picker's, and a request
	// carrying only that must still filter.
	search := q.Q
	if search == "" {
		search = strings.TrimSpace(r.URL.Query().Get("search"))
	}
	opts := state.ListProjectsOptions{Search: search, Sort: q.Sort}
	if q.Order != "" {
		desc := q.Order == "desc"
		opts.Desc = &desc
	}
	var projects []state.Project
	var total, servedPage int
	if requireDir {
		visible, err := visibleProjects(r.Context(), store, opts)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// The page and its total both count what the caller may open, not what
		// the table holds.
		projects, servedPage = pageOf(visible, q)
		total = len(visible)
	} else {
		listed, count, err := store.ListProjectsPage(r.Context(), opts, q.PageSize, (q.Page-1)*q.PageSize)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		projects, total = listed, count
		// The store read the last page when the request asked past it; the
		// answer names the page it actually served.
		servedPage = min(q.Page, max((total+q.PageSize-1)/q.PageSize, 1))
	}
	rows, err := s.projectRows(r.Context(), projects)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeListPage(w, "projects", rows, total, servedPage, q, nil)
}

// projectScanWindow is how many rows one read of the store's own project
// windows takes. The store clamps a read to this same ceiling.
const projectScanWindow = 500

// visibleProjects reads the projects matching opts and drops the ones whose
// root is no longer a directory on this host — the answer a composer's project
// picker asks for with require_dir, because such a project cannot be opened.
// Whether a root exists is a host fact no database can answer, so this walks
// the store's windows (in its own order) and filters here; an install keeps
// tens of projects, and only a request that asks pays the walk.
func visibleProjects(ctx context.Context, store *state.ProjectStore, opts state.ListProjectsOptions) ([]state.Project, error) {
	visible := make([]state.Project, 0, 16)
	for offset := 0; ; offset += projectScanWindow {
		page, err := store.ListProjects(ctx, opts, projectScanWindow, offset)
		if err != nil {
			return nil, err
		}
		for _, project := range page {
			if hostDirExists(project.Root) {
				visible = append(visible, project)
			}
		}
		if len(page) < projectScanWindow {
			return visible, nil
		}
	}
}

// handleProjectDefaultType answers the type a folder would get if it were
// registered as a project right now — the new-project dialog's preselected
// value. It only reads filesystem markers: no project row is created and no
// trust decision is written. "source" says why the type is what it is, so the
// dialog can explain the default instead of just showing it.
func (s *Server) handleProjectDefaultType(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	root := strings.TrimSpace(r.URL.Query().Get("root"))
	if root == "" {
		http.Error(w, "root is required", http.StatusBadRequest)
		return
	}
	root, err := state.ValidateProjectRoot(s.Home, root)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	projectType, err := state.DefaultProjectTypeForRoot(root)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	source := "non_git"
	if projectType == state.ProjectTypeCoding {
		source = "git_worktree"
	}
	writeJSON(w, map[string]any{"project_type": projectType, "source": source})
}

// handleProjectsCreate creates a project. The trust flag must be an explicit
// operator choice: the request has to carry "trust": true to record one, and
// the response says which decision was recorded. A batch project records none:
// it needs none (owner 2026-11-25).
func (s *Server) handleProjectsCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	var body projectPayload
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	root, err := state.ValidateProjectRoot(s.Home, body.Root)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		http.Error(w, "name is required", http.StatusBadRequest)
		return
	}
	resourceAccess := true
	if body.ResourceAccess != nil {
		resourceAccess = *body.ResourceAccess
	}
	projectType, err := state.ResolveProjectTypeForRoot(body.ProjectType, root)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "project_type_invalid"})
		return
	}
	p, err := store.Create(r.Context(), state.CreateProjectInput{
		Name:           body.Name,
		Icon:           body.Icon,
		Description:    body.Description,
		Instructions:   body.Instructions,
		Root:           root,
		ProjectKey:     state.ProjectKeyForRoot(root),
		MemoryScope:    body.MemoryScope,
		ResourceAccess: resourceAccess,
		ProjectType:    projectType,
		// A batch project copies the install's default at the moment it is
		// created and owns the value from then on (plans/216).
		BatchSandbox: config.BoolPtr(s.batchSandboxDefault()),
	})
	if errors.Is(err, state.ErrProjectRootTaken) {
		// One project per (agent, root): the row the caller collided with is
		// handed back so the client can open it instead.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "project_root_taken", "project": s.projectRow(p)})
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// An explicit trust decision is the client's to record. A project created as
	// a batch project records nothing: it needs no trust record, because its
	// loaders read its type (owner 2026-11-25).
	trustRecorded := false
	if body.Trust {
		if err := safety.MarkTrusted(s.Home, safety.Project{Root: root}); err == nil {
			trustRecorded = true
		}
	}
	row := s.projectRow(p)
	row["trust_recorded"] = trustRecorded
	if !trustRecorded && body.Trust {
		row["trust_error"] = "the trust decision could not be recorded"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(row)
}

func (s *Server) handleProjectOne(w http.ResponseWriter, r *http.Request) {
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	id := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	p, err := store.Get(r.Context(), id)
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	switch r.Method {
	case http.MethodGet:
		row := s.projectRow(p)
		// The detail page's trust gate reads this: without it, a project the
		// user already trusted shows the gate again on every reload.
		row["trusted"] = projectIsTrusted(s.Home, p.Root)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(row)
	case http.MethodPatch:
		var body projectPayload
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		in := state.UpdateProjectInput{}
		if body.Name != "" {
			in.Name = &body.Name
		}
		in.Icon = &body.Icon
		in.Description = &body.Description
		in.Instructions = &body.Instructions
		if body.MemoryScope != "" {
			in.MemoryScope = &body.MemoryScope
		}
		if body.ProjectType != "" {
			typeIn, err := process.ProjectTypeInput(p.ProjectType, body.ProjectType, s.batchSandboxDefault())
			if err != nil {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "project_type_invalid"})
				return
			}
			in.ProjectType = typeIn.ProjectType
			if body.BatchSandbox == nil {
				in.BatchSandbox = typeIn.BatchSandbox
			}
		}
		if body.ResourceAccess != nil {
			in.ResourceAccess = body.ResourceAccess
		}
		if body.BatchSandbox != nil {
			in.BatchSandbox = body.BatchSandbox
		}
		if body.TaskNotify != nil {
			if err := validateTaskNotifyTargets(*body.TaskNotify); err != nil {
				writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "task_notify_invalid"})
				return
			}
			in.TaskNotify = body.TaskNotify
		}
		updated, err := store.Update(r.Context(), id, in)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// An explicit trust decision is the client's to record; a project that
		// merely became a batch project records nothing (owner 2026-11-25).
		if body.Trust {
			_ = safety.MarkTrusted(s.Home, safety.Project{Root: updated.Root})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.projectRow(updated))
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleProjectPin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Pinned bool `json:"pinned"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body)
	if err := store.SetPinned(r.Context(), strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")), body.Pinned); err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "pinned": body.Pinned})
}

// validateTaskNotifyTargets refuses a notification target list the gateway
// cannot deliver to: every entry names a channel this build can build and a
// recipient on it. pkg/state only trims and deduplicates — the channel kinds
// are known here (plan 151).
func validateTaskNotifyTargets(targets []state.TaskNotifyTarget) error {
	for _, target := range targets {
		kind := strings.ToLower(strings.TrimSpace(target.Channel))
		if kind == "" || !slices.Contains(channel.ChannelKinds, kind) {
			return fmt.Errorf("task_notify channel %q is not a channel kind", target.Channel)
		}
		if strings.TrimSpace(target.Target) == "" {
			return fmt.Errorf("task_notify target for %s is empty", kind)
		}
	}
	return nil
}

// channelTarget is one (channel, target) pair a project's tasks can be
// notified to, with the label that helps a person recognise it.
type channelTarget struct {
	channel  string
	target   string
	label    string
	lastSeen int64
}

// handleProjectChannelTargets lists the chats this project's channels have
// spoken with, as the (channel, target) pairs a task_notify setting can name:
// the peers whose messages opened a task, and the conversations a channel
// opened in the project. A settings page offers them instead of asking a person
// to type a raw platform id (plan 151).
func (s *Server) handleProjectChannelTargets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	ctx := r.Context()
	projectID := pathParam(r, "id")
	project, err := store.Get(ctx, projectID)
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	seen := map[channelTarget]bool{}
	items := make([]channelTarget, 0, 8)
	add := func(item channelTarget) {
		item.channel = strings.ToLower(strings.TrimSpace(item.channel))
		item.target = strings.TrimSpace(item.target)
		if item.channel == "" || item.target == "" {
			return
		}
		key := channelTarget{channel: item.channel, target: item.target}
		if seen[key] {
			return
		}
		seen[key] = true
		items = append(items, item)
	}
	// The peers whose messages opened tasks: origin_ref is the channel's own
	// record of who spoke, and unwrapping it is how the wrapped conversation
	// id becomes the recipient id the channel delivers to.
	if rows, _, err := store.ListTasksPage(ctx, project.ID, state.ListTasksOptions{Origin: state.TaskOriginChannel}, 200, 0); err != nil {
		slog.Warn("channel targets: tasks", "project", project.ID, "err", err)
	} else {
		for _, row := range rows {
			ref, ok := parseChannelTaskRef(row.OriginRef)
			if !ok {
				continue
			}
			_, target := state.UnwrapProjectChannelSession(ref.Channel, ref.Session)
			add(channelTarget{channel: ref.Channel, target: target, label: row.Title, lastSeen: row.CreatedAt})
		}
	}
	// The conversations the project's channels opened, whether or not their
	// message became a task: a channel that has been talked to at all is one a
	// person may want notifications on.
	if s.Sessions != nil {
		kinds := s.projectChannelKinds(ctx, project.ID)
		if sessions, err := s.Sessions.ProjectChannelSessions(ctx, project.ID, 0); err != nil {
			slog.Warn("channel targets: sessions", "project", project.ID, "err", err)
		} else {
			for _, session := range sessions {
				for _, kind := range kinds {
					owner, target := state.UnwrapProjectChannelSession(kind, session.ID)
					if owner != project.ID || target == "" || target == session.ID {
						continue
					}
					add(channelTarget{channel: kind, target: target, label: session.Title, lastSeen: session.UpdatedAt})
				}
			}
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].lastSeen != items[j].lastSeen {
			return items[i].lastSeen > items[j].lastSeen
		}
		if items[i].channel != items[j].channel {
			return items[i].channel < items[j].channel
		}
		return items[i].target < items[j].target
	})
	if len(items) > channelTargetsLimit {
		items = items[:channelTargetsLimit]
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		out = append(out, map[string]any{
			"channel":   item.channel,
			"target":    item.target,
			"label":     item.label,
			"last_seen": item.lastSeen,
		})
	}
	writeJSON(w, map[string]any{"items": out})
}

// channelTargetsLimit bounds the list a settings page is offered: past this,
// the search box is what narrows it, not scrolling.
const channelTargetsLimit = 100

// projectChannelKinds names the channel kinds the project actually runs. A
// project's conversation ids carry the channel's prefix and the project's
// stamp, so these are the only kinds that can have opened one (plan 151).
func (s *Server) projectChannelKinds(ctx context.Context, projectID string) []string {
	store := s.projectStore()
	if store == nil {
		return nil
	}
	channels := s.projectChannelStore(store.AgentID())
	if channels == nil {
		return nil
	}
	rows, err := channels.List(ctx, projectID)
	if err != nil {
		slog.Warn("channel targets: project channels", "project", projectID, "err", err)
		return nil
	}
	kinds := make([]string, 0, len(rows))
	for _, row := range rows {
		if kind := strings.TrimSpace(row.Kind); kind != "" {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

func (s *Server) handleProjectDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	err := store.Delete(r.Context(), strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")))
	switch {
	case errors.Is(err, state.ErrProjectBusy):
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "project_busy"})
		return
	case err != nil:
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	if s.Env != nil {
		if pool := s.Env.RunnerPool(); pool != nil {
			pool.RebindAgent(s.Runner.AgentName)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

// handleProjectDeletePreview reports what deleting a project would take with
// it, so a confirmation dialog can show the counts before the user commits.
func (s *Server) handleProjectDeletePreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	sessions, cronJobs, running, err := store.DeletePreview(r.Context(), strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")))
	if errors.Is(err, state.ErrProjectNotFound) {
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"sessions": sessions, "cron_jobs": cronJobs, "running": running})
}

// handleProjectSessionsCreate opens a new session inside one project: the
// session's cwd is the project root and its project binding decides which
// pooled runner serves it. That identity is given to the session at birth;
// it never goes through the store's process-wide defaults.
func (s *Server) handleProjectSessionsCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	p, err := store.Get(r.Context(), strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")))
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	var body struct {
		Title string `json:"title"`
		// TaskID names an existing task of this project: the call opens one
		// more execution of it instead of a new task. Empty means "a new
		// task", whose first message is its input.
		TaskID string `json:"task_id"`
		// ExternalRef is the caller's own handle for the task, echoed back on
		// every read so an integrating system can correlate.
		ExternalRef string `json:"external_ref"`
		// Origin says which door the task came in by (api | web), default api.
		Origin string `json:"origin"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body)
	// No title leaves the session unnamed, so its first message names it.
	title := strings.TrimSpace(body.Title)
	taskID := strings.TrimSpace(body.TaskID)
	if p.ProjectType != state.ProjectTypeBatch {
		if taskID != "" {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "task_id_requires_batch_project"})
			return
		}
		res, err := s.createSessionWithBirth(r.Context(), title, p, state.SessionSourceConversation)
		if err != nil {
			if errors.Is(err, errSessionsDisabled) {
				http.Error(w, "sessions disabled", http.StatusServiceUnavailable)
				return
			}
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		res.Project = s.projectRow(p)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(res)
		return
	}
	s.handleBatchProjectSessionCreate(w, r, store, p, title, taskID, body.ExternalRef, body.Origin)
}

// handleBatchProjectSessionCreate opens a task or one more execution of one.
// Every conversation of a batch project is an execution from the moment it
// exists, so this is the only door that creates one: a batch conversation
// without an execution row would have nothing to run.
func (s *Server) handleBatchProjectSessionCreate(w http.ResponseWriter, r *http.Request, store *state.ProjectStore, p state.Project, title, taskID, externalRef, origin string) {
	ctx := r.Context()
	switch origin = strings.TrimSpace(origin); origin {
	case "":
		origin = state.TaskOriginAPI
	case state.TaskOriginAPI, state.TaskOriginWeb:
	default:
		writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "task_origin_invalid"})
		return
	}
	var task state.Task
	var err error
	newTask := taskID == ""
	if newTask {
		task, err = store.CreateTask(ctx, state.Task{
			ProjectID:   p.ID,
			Title:       title,
			ExternalRef: externalRef,
			Origin:      origin,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	} else {
		task, err = store.GetTask(ctx, taskID)
		if err != nil || task.ProjectID != p.ID {
			writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "task_not_found"})
			return
		}
	}
	// A new task's first conversation carries the task's own first message as
	// its title (empty names it later, from that message). A new execution is
	// named after the task and its sequence number, which only exists once the
	// execution does.
	sessionTitle := title
	if !newTask {
		sessionTitle = task.Title
	}
	res, err := s.createSessionWithBirth(ctx, sessionTitle, p, state.SessionSourceConversation)
	if err != nil {
		if errors.Is(err, errSessionsDisabled) {
			http.Error(w, "sessions disabled", http.StatusServiceUnavailable)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	exec, err := store.AddTaskExecution(ctx, task.ID, res.ID, p.Root)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !newTask {
		// Now that the sequence is known the conversation can say which
		// execution of the task it is; writing it earlier would have meant
		// guessing.
		_ = s.Sessions.SetTitle(ctx, res.ID, fmt.Sprintf("%s #%d", task.Title, exec.Seq))
		res.Title = fmt.Sprintf("%s #%d", task.Title, exec.Seq)
	}
	execDirs := []string{"inputs", "outputs", ".work"}
	for _, dir := range execDirs {
		if err := os.MkdirAll(filepath.Join(exec.Workspace, dir), 0o755); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if exec.Seq > 1 {
		// A re-run starts with the inputs the previous execution was given:
		// the task's content did not change, so neither did what it was handed.
		previous := state.TaskWorkspaceDir(p.Root, task.ID, exec.Seq-1)
		if err := copyTaskInputs(filepath.Join(previous, "inputs"), filepath.Join(exec.Workspace, "inputs")); err != nil {
			// The execution is unusable with half its inputs, so its directory
			// goes. The rows stay: the execution is pending and readable, which
			// is how the caller sees what happened.
			_ = os.RemoveAll(exec.Workspace)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	workspaceRel := exec.Workspace
	if rel, relErr := filepath.Rel(p.Root, exec.Workspace); relErr == nil {
		workspaceRel = filepath.ToSlash(rel)
	}
	writeJSONStatus(w, http.StatusCreated, map[string]any{
		"id":      res.ID,
		"title":   res.Title,
		"project": s.projectRow(p),
		"task": map[string]any{
			"id":           task.ID,
			"title":        task.Title,
			"external_ref": task.ExternalRef,
			"origin":       task.Origin,
		},
		"execution": map[string]any{
			"seq":           exec.Seq,
			"status":        exec.Status,
			"workspace":     exec.Workspace,
			"workspace_rel": workspaceRel,
		},
	})
}

// bindSessionToProject ties a session to one project: the project store's
// binding, which lists the session under the project, and the runner pool's,
// which decides which pooled runner serves it. A project session a page opens
// and a fire of a project's job take the same path, so the fire's conversation
// runs with the project's tools and instructions from its first turn.
func (s *Server) bindSessionToProject(ctx context.Context, sessionID string, p state.Project) error {
	if err := s.projectStore().BindSession(ctx, sessionID, p.ID); err != nil {
		return err
	}
	if s.Env != nil {
		s.Env.EnsureRunnerPool()
		if pool := s.Env.RunnerPool(); pool != nil {
			// Pre-building the runner here means the first message in the
			// session does not pay for it. A failure is not fatal:
			// the first turn resolves lazily instead.
			_ = pool.BindSession(ctx, sessionID, p.ID)
		}
	}
	return nil
}

func (s *Server) handleProjectSessionsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	if s.Sessions == nil {
		http.Error(w, "sessions disabled", http.StatusServiceUnavailable)
		return
	}
	q := readListQuery(r)
	if !q.Paged {
		query := r.URL.Query()
		sessions, err := s.Sessions.ListSessionsForProject(r.Context(), strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")), intFromQuery(query.Get("limit"), 50), intFromQuery(query.Get("offset"), 0))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		rows := make([]map[string]any, 0, len(sessions))
		for _, item := range sessions {
			rows = append(rows, map[string]any{"id": item.ID, "title": sessionDisplayTitle(item), "updated_at": item.UpdatedAt})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"sessions": rows})
		return
	}
	projectID := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	sessions, total, err := s.Sessions.ListSessionsForProjectPage(r.Context(), projectID, state.ProjectSessionsQuery{
		Search: q.Q,
		Sort:   q.Sort,
		Desc:   q.desc(true),
	}, q.PageSize, (q.Page-1)*q.PageSize)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// Every heartbeat of the agent is read once for the whole page: a project's
	// conversations are a handful, and one query beats one per row.
	beats := s.activeHeartbeatRows(r.Context())
	rows := make([]map[string]any, 0, len(sessions))
	for _, item := range sessions {
		row := map[string]any{
			"id":         item.ID,
			"title":      sessionTitleOrEmpty(item.ID, item.Title),
			"created_at": item.CreatedAt,
			"updated_at": item.UpdatedAt,
			// A session that never pinned a model answers an empty name — never
			// the agent's default — and the table draws its own placeholder.
			"model":         item.Model,
			"message_count": item.MessageCount,
			// The type this conversation froze at birth — the project's
			// current type may have moved on since.
			"project_type": item.ProjectType,
		}
		if beat, ok := beats[item.ID]; ok {
			row["heartbeat"] = beat
		}
		rows = append(rows, row)
	}
	servedPage := min(q.Page, max((total+q.PageSize-1)/q.PageSize, 1))
	writeListPage(w, "sessions", rows, total, servedPage, q, nil)
}

// activeHeartbeatRows reads every heartbeat on the active primary agent's
// conversations once, keyed by session, so a conversation table can draw its
// heartbeat column without a lookup per row. A missing cron service or primary
// agent answers an empty map: the column is then simply not drawn, and the list
// still answers. It never writes to the response — a caller that cannot read
// heartbeats must still get its rows.
func (s *Server) activeHeartbeatRows(ctx context.Context) map[string]map[string]any {
	beats := map[string]map[string]any{}
	svc := s.cron()
	if svc == nil {
		return beats
	}
	active, err := s.activePrimarySummary()
	if err != nil {
		return beats
	}
	list, err := svc.ListHeartbeats(ctx, active.ID)
	if err != nil {
		return beats
	}
	for i := range list {
		full := heartbeatResponse(&list[i])
		beats[list[i].SessionID] = map[string]any{
			"interval_seconds": full["interval_seconds"],
			"paused":           full["paused"],
		}
	}
	return beats
}

// The cron schedule preview: a pure function over the engine's own parser, so
// the builder a web user fills in and the scheduler that later fires the job
// can never disagree about what an expression means.

// cronPreviewNext is how many upcoming fire times a preview shows. Three is
// enough to see the shape of a schedule without paging.
const cronPreviewNext = 3

func (s *Server) handleCronPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Schedule string `json:"schedule"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	raw := strings.TrimSpace(body.Schedule)
	response := map[string]any{"raw": raw, "valid": false}
	if raw != "" {
		schedule, err := turn.ParseSchedule(raw, time.Now())
		if err != nil {
			// A preview of a not-yet-valid expression is the endpoint's
			// normal job, not an error condition: the builder shows the
			// engine's own message while the user is still typing.
			response["error"] = err.Error()
		} else {
			response["valid"] = true
			response["kind"] = string(schedule.ScheduleKind)
			next := make([]string, 0, cronPreviewNext)
			after := time.Now()
			for len(next) < cronPreviewNext {
				at, ok := schedule.Next(after)
				if !ok {
					break
				}
				next = append(next, at.Format(time.RFC3339))
				after = at
			}
			response["next"] = next
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(response)
}

// agentRuleFiles is the primary agent's instruction-file whitelist. It
// mirrors pkg/home's orderedBootstrapFiles (AGENTS.md/SOUL.md/USER.md): the
// files the workspace bootstrap seeds are the files this surface may create
// and edit. A change in what the assembler reads must be made there first,
// then mirrored here.
var agentRuleFiles = []string{"AGENTS.md", "SOUL.md", "USER.md"}

// projectRuleFile is the only instruction file a project layer carries.
const projectRuleFile = "FOREBRAIN.md"

// ruleFileBudgetRunes is the per-file instruction budget the assembler applies
// to this install: the configured total divided by ten, clamped to
// [2048, 12000] — the same rule pkg/assembly builds the rules body with, so
// the editor's warning and the assembler's cut can never disagree.
func (s *Server) ruleFileBudgetRunes(ctx context.Context) int {
	total := 120_000
	if s != nil && s.Env != nil {
		if cfg, err := s.Env.ComposedPersistedConfig(ctx); err == nil {
			total = cfg.Agents.Defaults.ContextInject.MaxPreHookRulesCharsOr(120_000)
		}
	}
	return assembly.PerFileRulesBudget(total)
}

const rulesBodyLimit = 64 << 10

func isAgentRuleFile(name string) bool {
	for _, candidate := range agentRuleFiles {
		if candidate == name {
			return true
		}
	}
	return false
}

type ruleFileRow struct {
	Name      string `json:"name"`
	Exists    bool   `json:"exists"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	UpdatedAt int64  `json:"updated_at,omitempty"`
}

func (s *Server) handleAgentRuleFiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	root := s.activeWorkspaceRoot()
	rows := make([]ruleFileRow, 0, len(agentRuleFiles))
	for _, name := range agentRuleFiles {
		row := ruleFileRow{Name: name}
		if info, err := os.Stat(filepath.Join(root, name)); err == nil {
			row.Exists = true
			row.SizeBytes = info.Size()
			row.UpdatedAt = info.ModTime().Unix()
		}
		rows = append(rows, row)
	}
	q := readListQuery(r)
	if !q.Paged {
		writeJSON(w, map[string]any{"files": rows})
		return
	}
	// The purpose column is a locale string the page derives from the file
	// name, so the name is the only text the server holds to search.
	matched := make([]ruleFileRow, 0, len(rows))
	for _, row := range rows {
		if q.Q != "" && !strings.Contains(strings.ToLower(row.Name), strings.ToLower(q.Q)) {
			continue
		}
		matched = append(matched, row)
	}
	page, servedPage := pageOf(matched, q)
	writeListPage(w, "files", page, len(matched), servedPage, q, nil)
}

func (s *Server) handleAgentRuleFile(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(pathParam(r, "name"))
	if !isAgentRuleFile(name) {
		http.Error(w, "unsupported rule file", http.StatusBadRequest)
		return
	}
	root := s.activeWorkspaceRoot()
	full := filepath.Join(root, name)
	switch r.Method {
	case http.MethodGet:
		content, exists, err := readRuleFile(full)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"name": name, "exists": exists, "content": content})
	case http.MethodPut:
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, rulesBodyLimit))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := os.WriteFile(full, body, 0o644); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		budget := s.ruleFileBudgetRunes(r.Context())
		answer := map[string]any{"name": name, "bytes": len(body), "budget": budget}
		if utf8.RuneCountInString(string(body)) > budget {
			answer["warning"] = "exceeds_assembly_budget"
		}
		writeJSON(w, answer)
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

// readRuleFile reads one instruction file for the editor. A file that does
// not exist yet is an empty, not-yet-created file — the same answer shape as
// one that does, so the editor never has to tell content from a status reply.
func readRuleFile(full string) (content string, exists bool, err error) {
	body, err := os.ReadFile(full)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, err
	}
	return string(body), true, nil
}

// projectRuleLayers lists the directories a project's FOREBRAIN.md chain is
// kept in: the root ("") and its first-level subdirectories, sorted. A
// symlinked directory is not a layer of this project — it may lead anywhere —
// and .git is the repository's own machinery. ReadDir reports a link as a
// link rather than as what it points to, so IsDir leaves links out.
func projectRuleLayers(projectRoot string) []string {
	layers := []string{""}
	entries, err := os.ReadDir(projectRoot)
	if err != nil {
		return layers
	}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == ".git" {
			continue
		}
		layers = append(layers, entry.Name())
	}
	sort.Strings(layers[1:])
	return layers
}

// projectRuleCreateLimit caps the create dropdown: a project with more
// first-level directories than this is curated from the file system, not a
// dropdown. Existing files are listed and editable whatever the count.
const projectRuleCreateLimit = 50

func (s *Server) projectForRules(w http.ResponseWriter, r *http.Request) (root string, ok bool) {
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return "", false
	}
	p, err := store.Get(r.Context(), pathParam(r, "projectId"))
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return "", false
	}
	return p.Root, true
}

// projectRulePath maps the ?dir= layer onto its FOREBRAIN.md. Only a layer
// projectRuleLayers lists is accepted, so the editor can neither reach past
// the first level, nor into .git, nor through a symlinked directory.
func projectRulePath(projectRoot, dir string) (string, bool) {
	dir = strings.TrimSpace(dir)
	for _, layer := range projectRuleLayers(projectRoot) {
		if layer == dir {
			return filepath.Join(projectRoot, dir, projectRuleFile), true
		}
	}
	return "", false
}

func (s *Server) handleProjectRuleFiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	projectRoot, ok := s.projectForRules(w, r)
	if !ok {
		return
	}
	type row struct {
		Dir       string `json:"dir"`
		Exists    bool   `json:"exists"`
		SizeBytes int64  `json:"size_bytes,omitempty"`
		UpdatedAt int64  `json:"updated_at,omitempty"`
	}
	// The file list is the chain as it stands — the root, always, and every
	// layer that holds a FOREBRAIN.md; the create dropdown offers the
	// subdirectory layers that do not yet (the root row is already listed,
	// so opening it is how its file is created).
	rows := []row{}
	creatable := []string{}
	for _, dir := range projectRuleLayers(projectRoot) {
		item := row{Dir: dir}
		if info, err := os.Stat(filepath.Join(projectRoot, dir, projectRuleFile)); err == nil {
			item.Exists = true
			item.SizeBytes = info.Size()
			item.UpdatedAt = info.ModTime().Unix()
		}
		if item.Exists || dir == "" {
			rows = append(rows, item)
		}
		if !item.Exists && dir != "" && len(creatable) < projectRuleCreateLimit {
			creatable = append(creatable, dir)
		}
	}
	q := readListQuery(r)
	if !q.Paged {
		writeJSON(w, map[string]any{"files": rows, "create": creatable})
		return
	}
	// The file column reads `dir/FOREBRAIN.md`, and the name is the same for
	// every row, so the directory is the only text worth searching.
	needle := strings.ToLower(q.Q)
	matched := make([]row, 0, len(rows))
	for _, item := range rows {
		if q.Q != "" && !strings.Contains(strings.ToLower(item.Dir), needle) {
			continue
		}
		matched = append(matched, item)
	}
	page, servedPage := pageOf(matched, q)
	// The layers with no file yet are not a list the table pages through: they
	// are what the create dialog offers, and they stay whole whatever the search
	// leaves.
	writeListPage(w, "files", page, len(matched), servedPage, q, map[string]any{"create": creatable})
}

func (s *Server) handleProjectRuleFile(w http.ResponseWriter, r *http.Request) {
	projectRoot, ok := s.projectForRules(w, r)
	if !ok {
		return
	}
	full, valid := projectRulePath(projectRoot, r.URL.Query().Get("dir"))
	if !valid {
		http.Error(w, "unsupported directory", http.StatusBadRequest)
		return
	}
	switch r.Method {
	case http.MethodGet:
		content, exists, err := readRuleFile(full)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"dir": strings.TrimSpace(r.URL.Query().Get("dir")), "exists": exists, "content": content})
	case http.MethodPut:
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, rulesBodyLimit))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if err := os.WriteFile(full, body, 0o644); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		budget := s.ruleFileBudgetRunes(r.Context())
		answer := map[string]any{"bytes": len(body), "budget": budget}
		if utf8.RuneCountInString(string(body)) > budget {
			answer["warning"] = "exceeds_assembly_budget"
		}
		writeJSON(w, answer)
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}
