package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

func (s *Server) handleSkillsList(w http.ResponseWriter, r *http.Request) {
	s.handleSkillsListWith(agentSkillScope(), "", w, r)
}

// handleSkillsListWith serves the skill listing both the global and the
// project routes use. projectID is empty for the global route and names the
// route project otherwise; it only decides which download URLs the rows
// carry.
func (s *Server) handleSkillsListWith(launch safety.ProjectContext, projectID string, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	svc, err := s.skillLifecycleService(launch)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	overview, err := svc.Overview()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	installed := s.decorateSkillList(r.Context(), launch, projectID, svc, overview.Installed)
	q := readListQuery(r)
	if !q.Paged {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"installed": installed,
			"actions":   overview.Actions,
		})
		return
	}
	// origin is the layer filter: one layer, or several as a comma-separated
	// list (the shared library page asks for "shared,builtin"). A row's layer
	// is what the listing already classified it as, never a second rule.
	origins := map[string]bool{}
	for _, part := range strings.Split(r.URL.Query().Get("origin"), ",") {
		if layer := strings.ToLower(strings.TrimSpace(part)); layer != "" {
			origins[layer] = true
		}
	}
	matched := make([]skillListEntry, 0, len(installed))
	for _, row := range installed {
		if len(origins) > 0 && !origins[string(row.Origin)] {
			continue
		}
		if q.Q != "" && !strings.Contains(strings.ToLower(row.Name+" "+row.Description), strings.ToLower(q.Q)) {
			continue
		}
		matched = append(matched, row)
	}
	page, servedPage := pageOf(matched, q)
	writeListPage(w, "installed", page, len(matched), servedPage, q, map[string]any{"actions": overview.Actions})
}

func (s *Server) handleSkillsCreate(w http.ResponseWriter, r *http.Request) {
	s.handleSkillsCreateWith(agentSkillScope(), w, r)
}

func (s *Server) handleSkillsCreateWith(launch safety.ProjectContext, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Name    string `json:"name"`
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	svc, err := s.skillLifecycleService(launch)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	item, err := svc.Create(skill.CreateRequest{
		Name:    body.Name,
		Content: body.Content,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.publishSkillLifecycleNotify("", "created", strings.TrimSpace(body.Name), map[string]any{"path": item.Path})
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "skill": item})
}

func (s *Server) handleSkillsUpdate(w http.ResponseWriter, r *http.Request) {
	s.handleSkillsUpdateWith(agentSkillScope(), w, r)
}

func (s *Server) handleSkillsUpdateWith(launch safety.ProjectContext, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	name := ParamsFromContext(r.Context()).ByName("name")
	if strings.TrimSpace(name) == "" {
		http.NotFound(w, r)
		return
	}
	var body struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	svc, err := s.skillLifecycleService(launch)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	item, err := svc.Update(skill.UpdateRequest{
		Name:    name,
		Content: body.Content,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.publishSkillLifecycleNotify("", "updated", strings.TrimSpace(name), map[string]any{"path": item.Path})
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "skill": item})
}

func (s *Server) handleSkillGet(w http.ResponseWriter, r *http.Request) {
	s.handleSkillGetWith(agentSkillScope(), w, r)
}

func (s *Server) handleSkillGetWith(launch safety.ProjectContext, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	name := ParamsFromContext(r.Context()).ByName("name")
	if strings.TrimSpace(name) == "" {
		http.NotFound(w, r)
		return
	}
	svc, err := s.skillLifecycleService(launch)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	item, err := svc.Inspect(name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	content := ""
	if mdPath := strings.TrimSpace(item.Path); mdPath != "" {
		if raw, readErr := os.ReadFile(filepath.Join(mdPath, "SKILL.md")); readErr == nil {
			content = string(raw)
		} else if raw, readErr := os.ReadFile(mdPath); readErr == nil {
			content = string(raw)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"skill":   item,
		"content": content,
	})
}

func (s *Server) handleSkillsToggle(w http.ResponseWriter, r *http.Request) {
	s.handleSkillsToggleWith(agentSkillScope(), "", w, r)
}

// handleSkillsToggleWith takes the listing's project context so the refreshed
// rows it answers with carry the same origin/download fields the page loaded.
func (s *Server) handleSkillsToggleWith(launch safety.ProjectContext, projectID string, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		EnabledPaths []string `json:"enabled_paths"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	svc, err := s.skillLifecycleService(launch)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if err := svc.SetEnabledPaths(body.EnabledPaths); err != nil {
		// A toggle on a never-published skill is the caller's mistake, not
		// the server's: the engine's refusal reaches the page as a 400.
		writeSkillDraftNotPublished(w, err, http.StatusInternalServerError)
		return
	}
	updated, err := s.decoratedSkillList(r.Context(), launch, projectID, svc)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.publishSkillLifecycleNotify("", "updated", "skills", map[string]any{
		"kind":          "toggle",
		"enabled_paths": body.EnabledPaths,
	})
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "ok",
		"skills": updated,
	})
}

func (s *Server) handleSkillsInstall(w http.ResponseWriter, r *http.Request) {
	s.handleSkillsInstallWith(agentSkillScope(), w, r)
}

func (s *Server) handleSkillsInstallWith(launch safety.ProjectContext, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		SourceRef string `json:"source_ref"`
		Skill     string `json:"skill"`
		Ref       string `json:"ref"`
		Dest      string `json:"dest"`
		Name      string `json:"name"`
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req := skill.InstallRequest{
		SourceRef: body.SourceRef,
		Skill:     body.Skill,
		Name:      body.Name,
		Ref:       body.Ref,
		DestScope: skill.ScopeGlobal,
	}
	if strings.EqualFold(strings.TrimSpace(body.Dest), "project") {
		req.DestScope = skill.ScopeProject
	} else if strings.EqualFold(strings.TrimSpace(body.Dest), "workspace") {
		req.DestScope = skill.ScopeWorkspace
	}
	if strings.TrimSpace(body.SourceRef) == "" {
		http.Error(w, "source_ref required", http.StatusBadRequest)
		return
	}
	notifySid := strings.TrimSpace(body.SessionID)
	if notifySid == "" {
		notifySid = strings.TrimSpace(r.Header.Get("X-Forebrain-Notify-Session"))
	}
	if notifySid == "" {
		notifySid = "default"
	}
	progressDetail := map[string]any{
		"source_ref": strings.TrimSpace(body.SourceRef),
		"dest":       strings.TrimSpace(body.Dest),
		"skill":      strings.TrimSpace(body.Skill),
		"name":       strings.TrimSpace(body.Name),
		"dest_scope": req.DestScope,
	}
	taskID := s.beginSkillLifecycleTask(notifySid, "skills install started", map[string]any{
		"phase":       "starting",
		"phase_label": "Preparing",
		"progress":    0.05,
		"session_id":  notifySid,
		"kind":        "install",
		"task_id":     "",
	})
	svc, err := s.skillLifecycleService(launch)
	if err != nil {
		s.publishSkillLifecycleFailedWithTaskID(notifySid, taskID, err.Error(), map[string]any{
			"phase":       "failed",
			"phase_label": "Failed",
			"source_ref":  strings.TrimSpace(body.SourceRef),
			"dest_scope":  req.DestScope,
			"skill":       strings.TrimSpace(body.Skill),
			"name":        strings.TrimSpace(body.Name),
		})
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	svc.OnInstallProgress = func(progress skill.InstallProgress) {
		detail := cloneJSONMap(progressDetail)
		detail["phase"] = strings.TrimSpace(progress.Phase)
		detail["phase_label"] = strings.TrimSpace(progress.PhaseLabel)
		detail["progress"] = progress.Progress
		if progress.DestScope != "" {
			detail["dest_scope"] = progress.DestScope
		}
		if strings.TrimSpace(progress.Skill) != "" {
			detail["skill"] = strings.TrimSpace(progress.Skill)
		}
		if strings.TrimSpace(progress.Name) != "" {
			detail["name"] = strings.TrimSpace(progress.Name)
		}
		if progress.Count > 0 {
			detail["count"] = progress.Count
		}
		if len(progress.InstalledNames) > 0 {
			detail["installed_names"] = append([]string(nil), progress.InstalledNames...)
		}
		s.publishSkillLifecycleProgressWithTaskID(notifySid, taskID, progress.Progress, skillLifecyclePhaseMessage(progress), detail)
	}
	installed, err := svc.Install(r.Context(), req)
	if err != nil {
		s.publishSkillLifecycleFailedWithTaskID(notifySid, taskID, err.Error(), map[string]any{
			"phase":       "failed",
			"phase_label": "Failed",
			"source_ref":  strings.TrimSpace(body.SourceRef),
			"dest_scope":  req.DestScope,
			"skill":       strings.TrimSpace(body.Skill),
			"name":        strings.TrimSpace(body.Name),
		})
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	notifyName := strings.TrimSpace(installed.Name)
	if len(installed.Installed) > 1 {
		notifyName = fmt.Sprintf("%d skills", len(installed.Installed))
	}
	notifyDetail := map[string]any{
		"phase":       "completed",
		"phase_label": "Completed",
		"progress":    1,
		"task_id":     taskID,
		"source":      installed.Source,
		"source_ref":  installed.SourceRef,
		"dest_scope":  installed.DestScope,
		"skill":       installed.Skill,
		"count":       installed.Count,
		"installed":   installed.Installed,
	}
	s.publishSkillLifecycleNotifyWithTaskID(notifySid, taskID, "installed", notifyName, notifyDetail)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":     "ok",
		"task_id":    taskID,
		"session_id": notifySid,
		"installed":  installed,
	})
}

func (s *Server) skillLifecycleService(launch safety.ProjectContext) (*skill.Service, error) {
	if s == nil || strings.TrimSpace(s.Home) == "" {
		return nil, fmt.Errorf("skill lifecycle home unavailable")
	}
	active, err := s.activePrimarySummary()
	if err != nil {
		return nil, err
	}
	// The launch context is the resolved project trust decision for the route:
	// its root owns every project-scope read and write here, and an empty root
	// means this surface has no project, so writes say so instead of guessing
	// one from the process.
	svc := skill.NewServiceForWorkspace(s.Home, active.WorkspaceRoot)
	svc.ProjectRoot = strings.TrimSpace(launch.Project.Root)
	// The route already resolved whether this project is trusted — a batch
	// project is, by its type (owner 2026-11-25) — so the service reads that
	// answer instead of the trust store.
	svc.ProjectTrusted = launch.IsTrusted()
	// What a page lists and what the running gateway loads are separate
	// facts. The skill commands the runtime answers are one registry for this
	// process, built for the gateway's own launch project; a page working in
	// another context (the agent's own layers, a project space) changes files,
	// and the registry is rebuilt for the runtime it serves, never replaced by
	// that page's listing.
	runtimeLaunch := s.gatewayLaunchProject()
	svc.OnRefresh = func() error { return turn.RefreshSkills(svc.Home, svc.Workspace(), runtimeLaunch) }
	svc.IsBuiltin = turn.IsBuiltinName
	return svc, nil
}

// agentSkillScope is the project context the primary agent's own skill
// routes work in: none. The agent's page manages its own layer and shows the
// shared, built-in and cross-tool layers it inherits; a project's skills are
// listed and managed in that project's space. The gateway's launch project is
// a project too, and listing it here would put a project's skills on the
// agent's page and make the agent's toggles answer for them.
func agentSkillScope() safety.ProjectContext {
	return safety.ProjectContext{}
}

// gatewayLaunchProject is the launch project this gateway process was started
// in, frozen with its runtime: the context the base runner loads skills for,
// and so the one its skill command registry and a web conversation's explicit
// skill selection answer for.
func (s *Server) gatewayLaunchProject() safety.ProjectContext {
	if s == nil {
		return safety.ProjectContext{}
	}
	if s.Runner != nil {
		return s.Runner.LaunchProject
	}
	if s.Env != nil {
		return s.Env.LaunchProject
	}
	return s.LaunchProject
}

// projectSkillLaunch resolves the route's :id project into its frozen launch
// context, the same resolution the project MCP routes perform.
func (s *Server) projectSkillLaunch(w http.ResponseWriter, r *http.Request) (safety.ProjectContext, bool) {
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return safety.ProjectContext{}, false
	}
	p, err := store.Get(r.Context(), strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")))
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return safety.ProjectContext{}, false
	}
	// A registered project's boundary is the path the user drew; resolving it
	// as a launch directory would walk up to an enclosing .git and relocate
	// this project's space onto the whole checkout.
	launch, err := process.ProjectLaunchContext(s.Home, p)
	if err != nil {
		http.Error(w, "project could not be resolved", http.StatusBadRequest)
		return safety.ProjectContext{}, false
	}
	return launch, true
}

// The project-scoped skill lifecycle: every route under /projects/:id/skills
// resolves the route project and serves the same operation its global
// counterpart serves, scoped to that project.
func (s *Server) handleProjectSkillsList(w http.ResponseWriter, r *http.Request) {
	launch, ok := s.projectSkillLaunch(w, r)
	if !ok {
		return
	}
	s.handleSkillsListWith(launch, strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")), w, r)
}

func (s *Server) handleProjectSkillsCreate(w http.ResponseWriter, r *http.Request) {
	launch, ok := s.projectSkillLaunch(w, r)
	if !ok {
		return
	}
	s.handleSkillsCreateWith(launch, w, r)
}

func (s *Server) handleProjectSkillGet(w http.ResponseWriter, r *http.Request) {
	launch, ok := s.projectSkillLaunch(w, r)
	if !ok {
		return
	}
	s.handleSkillGetWith(launch, w, r)
}

func (s *Server) handleProjectSkillsUpdate(w http.ResponseWriter, r *http.Request) {
	launch, ok := s.projectSkillLaunch(w, r)
	if !ok {
		return
	}
	s.handleSkillsUpdateWith(launch, w, r)
}

func (s *Server) handleProjectSkillsToggle(w http.ResponseWriter, r *http.Request) {
	launch, ok := s.projectSkillLaunch(w, r)
	if !ok {
		return
	}
	s.handleSkillsToggleWith(launch, strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")), w, r)
}

func (s *Server) handleProjectSkillsInstall(w http.ResponseWriter, r *http.Request) {
	launch, ok := s.projectSkillLaunch(w, r)
	if !ok {
		return
	}
	s.handleSkillsInstallWith(launch, w, r)
}

func (s *Server) handleProjectSkillsInstallUpload(w http.ResponseWriter, r *http.Request) {
	launch, ok := s.projectSkillLaunch(w, r)
	if !ok {
		return
	}
	s.handleSkillsInstallUploadWith(launch, strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")), w, r)
}

func (s *Server) handleProjectSkillsDownload(w http.ResponseWriter, r *http.Request) {
	launch, ok := s.projectSkillLaunch(w, r)
	if !ok {
		return
	}
	s.handleSkillDownloadWith(launch, w, r)
}

func (s *Server) handleProjectSkillsDownloadBatch(w http.ResponseWriter, r *http.Request) {
	launch, ok := s.projectSkillLaunch(w, r)
	if !ok {
		return
	}
	s.handleSkillsDownloadBatchWith(launch, w, r)
}

func (s *Server) handleProjectSkillsDelete(w http.ResponseWriter, r *http.Request) {
	launch, ok := s.projectSkillLaunch(w, r)
	if !ok {
		return
	}
	s.handleSkillDeleteWith(launch, strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")), w, r)
}

func (s *Server) publishSkillLifecycleNotify(sessionID, action, name string, detail map[string]any) {
	s.publishSkillLifecycleNotifyWithTaskID(sessionID, "", action, name, detail)
}

func (s *Server) publishSkillLifecycleNotifyWithTaskID(sessionID, taskID, action, name string, detail map[string]any) {
	if s == nil || s.Notifier == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = "default"
	}
	now := time.Now()
	// A skill reaches the model as a tool, and the tool table sits in the prompt
	// prefix, so no lifecycle operation touches the running agent. Say so on
	// every event rather than letting a client assume the change is already live.
	if detail == nil {
		detail = map[string]any{}
	}
	detail["applies_to"] = "next_session"
	b, _ := json.Marshal(detail)
	msg := strings.TrimSpace(action)
	if strings.TrimSpace(name) != "" {
		msg += ": " + strings.TrimSpace(name)
	}
	s.Notifier.Publish(sid, event.TaskEvent{
		EventKind: event.EventDone,
		Message:   msg,
		Task: event.Task{
			ID:        skillLifecycleTaskID(taskID, now),
			Kind:      event.KindWorkItem,
			State:     event.StateDone,
			SessionID: sid,
			Title:     "Skill lifecycle",
			Result:    strings.TrimSpace(string(b)),
			CreatedAt: now,
			UpdatedAt: now,
		},
	})
}

func (s *Server) beginSkillLifecycleTask(sessionID, message string, detail map[string]any) string {
	return s.publishSkillLifecycleProgressWithTaskID(sessionID, "", 0.05, message, detail)
}

func (s *Server) publishSkillLifecycleProgressWithTaskID(sessionID, taskID string, progress float64, message string, detail map[string]any) string {
	if s == nil || s.Notifier == nil {
		return ""
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = "default"
	}
	now := time.Now()
	b, _ := json.Marshal(detail)
	taskID = skillLifecycleTaskID(taskID, now)
	s.Notifier.Publish(sid, event.TaskEvent{
		EventKind: event.EventProgress,
		Message:   strings.TrimSpace(message),
		Task: event.Task{
			ID:        taskID,
			Kind:      event.KindWorkItem,
			State:     event.StateRunning,
			SessionID: sid,
			Title:     "Skill lifecycle",
			Result:    strings.TrimSpace(string(b)),
			Progress:  progress,
			CreatedAt: now,
			UpdatedAt: now,
		},
	})
	return taskID
}

func (s *Server) publishSkillLifecycleFailedWithTaskID(sessionID, taskID, errText string, detail map[string]any) {
	if s == nil || s.Notifier == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = "default"
	}
	now := time.Now()
	b, _ := json.Marshal(detail)
	s.Notifier.Publish(sid, event.TaskEvent{
		EventKind: event.EventFailed,
		Message:   strings.TrimSpace(errText),
		Task: event.Task{
			ID:        skillLifecycleTaskID(taskID, now),
			Kind:      event.KindWorkItem,
			State:     event.StateFailed,
			SessionID: sid,
			Title:     "Skill lifecycle",
			Result:    strings.TrimSpace(string(b)),
			Error:     strings.TrimSpace(errText),
			CreatedAt: now,
			UpdatedAt: now,
		},
	})
}

func skillLifecycleTaskID(taskID string, now time.Time) string {
	taskID = strings.TrimSpace(taskID)
	if taskID != "" {
		return taskID
	}
	return "skill-lifecycle-" + strconv.FormatInt(now.UnixNano(), 10)
}

func cloneJSONMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// skillLifecyclePhaseMessage speaks the shared install vocabulary so the web
// surface reports a phase in the same words the terminal does.
func skillLifecyclePhaseMessage(progress skill.InstallProgress) string {
	return "skills: " + progress.Describe()
}
