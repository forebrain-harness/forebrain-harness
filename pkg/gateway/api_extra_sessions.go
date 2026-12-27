package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/assembly"
	"github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// createSessionResult is what both session-create endpoints answer with: the
// new conversation's id and title, plus — when it was opened into a project —
// the project row and whether opening it also created the project.
type createSessionResult struct {
	ID      string         `json:"id"`
	Title   string         `json:"title"`
	Project map[string]any `json:"project,omitempty"`
	Created bool           `json:"created,omitempty"`
}

// errSessionsDisabled reports a create request reaching a server with neither
// a turn service nor a session store wired.
var errSessionsDisabled = errors.New("sessions disabled")

// createSessionWithBirth opens a conversation born into one project: its
// directory is the project root and its project binding is fixed at birth, so
// the memory pipeline and the runner pool agree about where it runs from its
// first turn. It is the single path both create endpoints take, project space
// and new-chat page alike, so a session's identity never depends on which
// route opened it.
func (s *Server) createSessionWithBirth(ctx context.Context, title string, p state.Project, source string) (createSessionResult, error) {
	birth := state.SessionBirth{
		Cwd:       p.Root,
		GitBranch: memory.GitBranch(p.Root),
		ProjectID: p.ID,
		Source:    source,
	}
	var res createSessionResult
	switch {
	case s.Core != nil:
		out, err := s.Core.CreateSessionAt(ctx, title, birth)
		if err != nil {
			return res, err
		}
		res.ID, res.Title = out.ID, out.Title
	case s.Sessions != nil:
		id := state.NewID("web")
		stored := title
		if stored == "" {
			stored = id
		}
		if err := s.Sessions.EnsureAt(ctx, id, stored, birth); err != nil {
			return res, err
		}
		res.ID, res.Title = id, title
	default:
		return res, errSessionsDisabled
	}
	if err := s.bindSessionToProject(ctx, res.ID, p); err != nil {
		return res, err
	}
	return res, nil
}

func (s *Server) handleChatSessionCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Title     string `json:"title"`
		Source    string `json:"source"`
		ProjectID string `json:"project_id"`
		Folder    string `json:"folder"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body)
	// The session-purpose whitelist stays here, at the API edge; the store
	// writes whatever it is handed.
	source := strings.TrimSpace(body.Source)
	switch source {
	case state.SessionSourceConversation, state.SessionSourceWorkshop:
	default:
		http.Error(w, "source must be empty or workshop", http.StatusBadRequest)
		return
	}

	// The conversation must belong to a project: one named by id, or one for a
	// folder the caller chose (created from the folder when none exists). A
	// primary-agent-level skill-workshop task is the one exception.
	projectID := strings.TrimSpace(body.ProjectID)
	folder := strings.TrimSpace(body.Folder)
	var project state.Project
	var created bool
	haveProject := false
	switch {
	case projectID != "" && folder != "":
		http.Error(w, "project_id and folder are mutually exclusive", http.StatusBadRequest)
		return
	case projectID != "":
		store := s.projectStore()
		if store == nil {
			http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
			return
		}
		p, err := store.Get(r.Context(), projectID)
		if err != nil {
			http.Error(w, "project not found", http.StatusNotFound)
			return
		}
		if !hostDirExists(p.Root) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "session_directory_missing"})
			return
		}
		project, haveProject = p, true
	case folder != "":
		store := s.projectStore()
		if store == nil {
			http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
			return
		}
		root, err := state.ValidateProjectRoot(s.Home, folder)
		if err != nil {
			if errors.Is(err, state.ErrProjectRootMissing) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "session_directory_missing"})
				return
			}
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		p, wasCreated, err := store.FindOrCreateByRoot(r.Context(), root, state.CreateProjectInput{})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		project, created, haveProject = p, wasCreated, true
	default:
		if source != state.SessionSourceWorkshop {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "project_required"})
			return
		}
	}

	if haveProject {
		if project.ProjectType == state.ProjectTypeBatch {
			// A batch project's conversations are task executions, and only
			// the project-sessions endpoint creates those: it makes the task
			// and the execution the conversation belongs to. A conversation
			// opened here would be one with no task to run.
			writeJSONStatus(w, http.StatusConflict, map[string]any{"error": "batch_project_uses_tasks"})
			return
		}
		res, err := s.createSessionWithBirth(r.Context(), body.Title, project, source)
		if err != nil {
			if errors.Is(err, errSessionsDisabled) {
				http.Error(w, "sessions disabled", http.StatusServiceUnavailable)
				return
			}
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		res.Project = s.projectRow(project)
		res.Created = created
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(res)
		return
	}

	// No project: the primary-agent-level skill-workshop task, whose session
	// carries no directory of its own.
	if s.Core != nil {
		res, err := s.Core.CreateSession(r.Context(), body.Title)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if source != "" {
			if s.Sessions == nil {
				http.Error(w, "session source unavailable", http.StatusServiceUnavailable)
				return
			}
			if err := s.Sessions.SetSessionSource(r.Context(), res.ID, source); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(res)
		return
	}
	if s.Sessions == nil {
		http.Error(w, "sessions disabled", http.StatusServiceUnavailable)
		return
	}
	res, err := turn.New(turn.WithSessionStore(s.Sessions)).CreateSession(r.Context(), body.Title)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if source != "" {
		if err := s.Sessions.SetSessionSource(r.Context(), res.ID, source); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(res)
}

func (s *Server) handleChatSessionTitle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	var body struct {
		Title string `json:"title"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, "json", http.StatusBadRequest)
		return
	}
	if s.Core != nil {
		if err := s.Core.RenameSession(r.Context(), sid, body.Title); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	} else if s.Sessions != nil {
		if err := turn.New(turn.WithSessionStore(s.Sessions)).RenameSession(r.Context(), sid, body.Title); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	} else {
		http.Error(w, "sessions disabled", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "id": sid, "title": strings.TrimSpace(body.Title)})
}

// handleChatSessions serves the two chat session lists the web reads. The
// drawer's (an empty source) is every conversation the agent may reopen —
// ordinary conversations across every project plus the primary agent's
// project-less skill-workshop tasks, with the project-less ordinary rows of
// pre-project versions left out — searched and paged on the server the way
// every list endpoint is. The workshop page's list (source=workshop) stays
// the primary agent's own tasks, served exactly as it always was: whole,
// unpaged, unsearched.
func (s *Server) handleChatSessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	// The session-purpose whitelist stays here, at the API edge, the same
	// one the create endpoint applies.
	source := strings.TrimSpace(r.URL.Query().Get("source"))
	switch source {
	case state.SessionSourceConversation, state.SessionSourceWorkshop:
	default:
		http.Error(w, "source must be empty or workshop", http.StatusBadRequest)
		return
	}
	if s.Sessions == nil || s.Sessions.DB() == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"records": []any{}})
		return
	}
	if source == state.SessionSourceWorkshop {
		summaries, err := s.Sessions.ListSessionsOfSource(r.Context(), source, 200)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// The workshop list's answer keeps the shape it always had; its rows
		// are project-less by definition, so they carry no project name.
		type workshopRow struct {
			ID         string `json:"id"`
			Title      string `json:"title"`
			CreateTime string `json:"create_time"`
			UpdateTime string `json:"update_time"`
			Source     string `json:"source,omitempty"`
		}
		out := make([]workshopRow, 0, len(summaries))
		for _, sum := range summaries {
			t := time.Unix(sum.UpdatedAt, 0).UTC().Format(time.RFC3339)
			out = append(out, workshopRow{ID: sum.ID, Title: sessionDisplayTitle(sum), CreateTime: t, UpdateTime: t, Source: sum.Source})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"records": out})
		return
	}
	// The drawer's list: paged only when the request carries "page", the
	// list contract every table endpoint follows; without it the answer
	// keeps the shape it always gave, one window of the newest 100 rows.
	q := readListQuery(r)
	limit, page := 100, 1
	if q.Paged {
		limit, page = q.PageSize, q.Page
	}
	// project_id narrows the drawer to one project's conversations; the
	// filter is the server's, so the count and the pages follow it.
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	summaries, total, err := s.Sessions.ListConversationsPage(r.Context(), q.Q, projectID, limit, (page-1)*limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	names, err := s.projectNamesFor(r.Context(), summaries)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	type row struct {
		ID          string `json:"id"`
		Title       string `json:"title"`
		CreateTime  string `json:"create_time"`
		UpdateTime  string `json:"update_time"`
		Source      string `json:"source,omitempty"`
		ProjectName string `json:"project_name"`
	}
	out := make([]row, 0, len(summaries))
	for _, sum := range summaries {
		t := time.Unix(sum.UpdatedAt, 0).UTC().Format(time.RFC3339)
		out = append(out, row{ID: sum.ID, Title: sessionDisplayTitle(sum), CreateTime: t, UpdateTime: t, Source: sum.Source, ProjectName: names[sum.ProjectID]})
	}
	if !q.Paged {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"records": out})
		return
	}
	// The store read the last page when the request asked past it; the answer
	// names the page it actually served.
	servedPage := min(q.Page, max((total+q.PageSize-1)/q.PageSize, 1))
	writeListPage(w, "records", out, total, servedPage, q, nil)
}

// projectNamesFor names the projects one page of drawer rows belongs to, one
// lookup per distinct project on the page (at most the page size). The
// project store draws the agent boundary the session store does, so a row
// the agent cannot name — another tenant's project — shows no project line.
func (s *Server) projectNamesFor(ctx context.Context, summaries []state.SessionSummary) (map[string]string, error) {
	names := make(map[string]string, len(summaries))
	store := s.projectStore()
	if store == nil {
		return names, nil
	}
	for _, sum := range summaries {
		if sum.ProjectID == "" {
			continue
		}
		if _, seen := names[sum.ProjectID]; seen {
			continue
		}
		p, err := store.Get(ctx, sum.ProjectID)
		if errors.Is(err, state.ErrProjectNotFound) {
			names[sum.ProjectID] = ""
			continue
		}
		if err != nil {
			return nil, err
		}
		names[sum.ProjectID] = p.Name
	}
	return names, nil
}

// handleChatSession names one conversation for the page that has it open:
// its title and the project it belongs to. The page reads this rather than
// looking itself up in the drawer's list — a drawer row carries only id,
// title, times and project name, and a scheduled task's fire, for one, is
// never in it.
func (s *Server) handleChatSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	owned, err := s.sessionOwned(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	title, err := s.Sessions.SessionTitle(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The lookup is the agent's project store, so another tenant's session
	// reads as belonging to no project.
	var project map[string]any
	projectType := state.ProjectTypeCoding
	savepointSupported := false
	if store := s.projectStore(); store != nil {
		t, err := store.SessionProjectType(r.Context(), sid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		projectType = t
		p, ok, err := store.ProjectForSession(r.Context(), sid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if ok {
			// Root and missing say whether the conversation can still run: a
			// directory that is gone leaves the page its read-only notice.
			// project_type is the project's current kind — different from the
			// session's frozen one when the project was edited afterwards, so
			// the page can say "the project changed type; this conversation
			// keeps the one it was born with".
			project = map[string]any{"id": p.ID, "name": p.Name, "root": p.Root, "missing": !hostDirExists(p.Root), "last_attach_dir": p.LastAttachDir, "project_type": state.NormalizeProjectType(p.ProjectType)}
			savepointSupported = p.Root != "" && hostDirExists(p.Root) && state.SavepointScopeSupported(projectType, p.Root)
		}
	}
	writeJSON(w, map[string]any{"id": sid, "title": title, "project_type": projectType, "project": project, "savepoint_supported": savepointSupported})
}

// sessionModelOption is one model this conversation's primary agent is
// configured with, as the session's model chip offers it: the configured row's
// id and endpoint, plus the reasoning levels and the input modalities the
// shared catalog reports for it. The id is what tells twin rows of one
// provider/model apart; the endpoint is what a picker has to show to tell them
// apart.
type sessionModelOption struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	// ProviderName is the provider a person reads this row by: the service's
	// name, or — for a custom row that names the provider whose data
	// describes its model — that provider's. Provider stays the wire id a
	// pick stores (owner 2026-12-14).
	ProviderName string `json:"provider_name,omitempty"`
	Model        string `json:"model"`
	// ModelName is the vendor listing's readable name for Model, the wire id
	// when the listing named none — the name-only half of Label, mirroring
	// provider/provider_name. Identity and writes keep Model.
	ModelName string   `json:"model_name"`
	Label     string   `json:"label"`
	BaseURL   string   `json:"base_url,omitempty"`
	APIPath   string   `json:"api_path,omitempty"`
	Efforts   []string `json:"efforts"`
	// DefaultEffort is the effort a switch to this row pins when the request
	// names none: the row's configured effort ("" when it configures none).
	DefaultEffort string `json:"default_effort"`
	// The four input modalities a picker marks, read from the catalog entry
	// with the row's own switches laid over it (turn.ModelChoices): images
	// keep their older answer here, the record's, when a listing gave one.
	SupportsImages bool `json:"supports_images"`
	SupportsPDF    bool `json:"supports_pdf"`
	SupportsVideo  bool `json:"supports_video"`
	SupportsAudio  bool `json:"supports_audio"`
}

// sessionModelEfforts names the reasoning levels one model offers: the
// levels the shared model catalog — the same listing /api/models serves —
// reported for it when it reported any, else the levels the configured
// choice itself carries (turn.ModelReasoningEfforts, which reads both the
// catalog and this repository's OpenCode tables), and none at all for a model
// with nothing to pick. The catalog is the single source: no list is invented
// here. Whichever source answers, the list comes back in the one order every
// picker draws, so the web's menu, /model and the exit gate cannot list the same
// model differently (plan 318 F5).
func sessionModelEfforts(records []turn.ModelRecord, fallback []string, provider, model string) []string {
	model = strings.TrimSpace(model)
	for _, rec := range records {
		if strings.EqualFold(strings.TrimSpace(rec.Provider), strings.TrimSpace(provider)) && strings.TrimSpace(rec.APIModel) == model {
			out := make([]string, 0, len(rec.ReasoningEfforts))
			for _, effort := range rec.ReasoningEfforts {
				if effort = strings.TrimSpace(effort); effort != "" {
					out = append(out, effort)
				}
			}
			if len(out) > 0 {
				return turn.OrderedEfforts(out)
			}
		}
	}
	return turn.OrderedEfforts(fallback)
}

// sessionModelSupportsImages reports whether one configured option accepts
// image input: the shared catalog listing's record for it when there is one
// (models.json, or the ChatGPT account's input modalities), else the
// configured choice's own catalog entry.
func sessionModelSupportsImages(records []turn.ModelRecord, choice turn.ModelChoice) bool {
	model := strings.TrimSpace(choice.Model)
	for _, rec := range records {
		if strings.EqualFold(strings.TrimSpace(rec.Provider), strings.TrimSpace(choice.Provider)) && strings.TrimSpace(rec.APIModel) == model {
			return rec.Modalities.Supports(llm.ModalityImage)
		}
	}
	return choice.SupportsImages
}

// sessionModelOptions lists the models this conversation's agent is configured
// with — the same list /model offers — each carrying its reasoning levels.
func (s *Server) sessionModelOptions(r *http.Request, cfg *config.Root, agentName string) []sessionModelOption {
	var records []turn.ModelRecord
	if s != nil && s.Core != nil {
		records = s.Core.ListModelCatalog(turn.ModelCatalogQuery{})
	}
	choices := turn.ModelChoices(cfg, agentName)
	options := make([]sessionModelOption, 0, len(choices))
	for _, choice := range choices {
		providerName, _ := llmRowProviderName(r, choice.Provider, choice.CatalogProvider)
		options = append(options, sessionModelOption{
			ID:             choice.ID,
			Provider:       choice.Provider,
			ProviderName:   providerName,
			Model:          choice.Model,
			ModelName:      choice.ModelName,
			Label:          choice.Label,
			BaseURL:        choice.BaseURL,
			APIPath:        choice.APIPath,
			Efforts:        sessionModelEfforts(records, choice.ReasoningEfforts, choice.Provider, choice.Model),
			DefaultEffort:  choice.ConfiguredEffort,
			SupportsImages: sessionModelSupportsImages(records, choice),
			SupportsPDF:    choice.SupportsPDF,
			SupportsVideo:  choice.SupportsVideo,
			SupportsAudio:  choice.SupportsAudio,
		})
	}
	return options
}

// handleChatSessionModelGet serves one conversation's effective model choice
// and the options it may be switched to. The marker is the same resolution
// /model draws (stored row validated against the session's runner, falling
// back to the runner's published selection), so both surfaces agree about
// which model a conversation runs on.
func (s *Server) handleChatSessionModelGet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	runner := s.runnerFor(r.Context(), sid)
	if runner == nil {
		http.Error(w, "no runner is bound to this session", http.StatusServiceUnavailable)
		return
	}
	cfg := s.liveCfg() // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
	if cfg == nil {
		http.Error(w, "no configuration is bound", http.StatusServiceUnavailable)
		return
	}
	agentName := "main"
	if name := strings.TrimSpace(runner.AgentName); name != "" {
		agentName = name
	}
	sel := s.sessionModelSelection(runner, sid)
	writeJSON(w, map[string]any{
		"model_id": sel.ModelID,
		"provider": sel.Provider,
		"model":    sel.Model,
		"effort":   sel.Effort,
		"options":  s.sessionModelOptions(r, cfg, agentName),
	})
}

// handleChatModelDefault answers the model read for a conversation that has
// not been opened yet: the agent's published selection and the options it may
// be switched to, in the shape handleChatSessionModelGet answers. Nothing is
// written — the page holds the choice until its first message opens the
// session, and then writes it as that session's own.
//
// Naming the conversation the new chat was opened from (`from`) answers that
// conversation's live model instead — the same LiveSelection /new inherits
// through ModelSlashHandler (owner 2026-12-18), so both surfaces pin the same
// choice. The answer marks the source (`inherited_from`) only when it really
// inherited: a conversation that is not this agent's, or has nothing live,
// leaves the derived default below in charge.
func (s *Server) handleChatModelDefault(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	runner := s.runnerFor(r.Context(), "")
	if runner == nil {
		http.Error(w, "no runner is bound", http.StatusServiceUnavailable)
		return
	}
	cfg := s.liveCfg() // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
	if cfg == nil {
		http.Error(w, "no configuration is bound", http.StatusServiceUnavailable)
		return
	}
	agentName := "main"
	if name := strings.TrimSpace(runner.AgentName); name != "" {
		agentName = name
	}
	// The reading every fresh conversation follows (owner 2026-10-23): the
	// agent's most recently used model — the newest session row — with the
	// runner's published selection as the fallback when no row resolves (a
	// fresh install, or a newest row the config no longer offers).
	sel := run.NewSessionModel(runner, runnerSessionStore(runner))
	if !sel.Set {
		sel = run.PrimaryModelSelection(runner)
	}
	inheritedFrom := ""
	if from := strings.TrimSpace(r.URL.Query().Get("from")); from != "" {
		// HasSession is the agent boundary as well as the existence check:
		// only this agent's conversations exist as far as the store is
		// concerned, so another agent's model can never be inherited into
		// a chat this agent will run.
		if has, err := s.Sessions.HasSession(r.Context(), from); err == nil && has {
			if settings, err := s.ModelSettings(from); err == nil && settings.LiveSelection.Set {
				live := settings.LiveSelection
				sel = run.PrimaryModelState{ModelID: live.ModelID, Provider: live.Provider, Model: live.Model, Effort: live.Effort, Set: true}
				inheritedFrom = from
			}
		}
	}
	payload := map[string]any{
		"model_id": sel.ModelID,
		"provider": sel.Provider,
		"model":    sel.Model,
		"effort":   sel.Effort,
		"options":  s.sessionModelOptions(r, cfg, agentName),
	}
	if inheritedFrom != "" {
		payload["inherited_from"] = inheritedFrom
	}
	writeJSON(w, payload)
}

// runnerSessionStore is the runner's session store, nil when this server was
// assembled without one.
func runnerSessionStore(runner *run.Runner) *state.SessionStore {
	if runner == nil || runner.Deps == nil {
		return nil
	}
	return runner.Deps.SessionStore
}

// handleChatSessionModelPut records this conversation's own model choice,
// session-scoped: the runner's published default stays untouched and the
// session's next turn resolves the row into its run context, so a mid-run
// change lands on the next turn exactly as /model's does. A pair or an effort
// the agent's options do not offer is refused here, before anything is
// written. An empty effort is the explicit "model default" choice — the row
// pins no level and the provider applies its own. An omitted effort derives
// and pins the row's configured effort, which is what a model switch means.
func (s *Server) handleChatSessionModelPut(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	var body struct {
		ModelID  string  `json:"model_id"`
		Provider string  `json:"provider"`
		Model    string  `json:"model"`
		Effort   *string `json:"effort"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	runner := s.runnerFor(r.Context(), sid)
	if runner == nil {
		http.Error(w, "no runner is bound to this session", http.StatusServiceUnavailable)
		return
	}
	cfg := s.liveCfg() // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
	if cfg == nil {
		http.Error(w, "no configuration is bound", http.StatusServiceUnavailable)
		return
	}
	agentName := "main"
	if name := strings.TrimSpace(runner.AgentName); name != "" {
		agentName = name
	}
	provider := strings.TrimSpace(body.Provider)
	model := strings.TrimSpace(body.Model)
	options := s.sessionModelOptions(r, cfg, agentName)
	var chosen turn.ModelChoice
	// chosenEfforts is the level list of the row this request addresses, never of
	// a twin that happens to name the same provider and model: two rows of one
	// pair are two endpoints with their own capabilities, so validating against
	// the first one's levels validated against the wrong row (plan 318 F6).
	var chosenEfforts []string
	if modelID := strings.TrimSpace(body.ModelID); modelID != "" {
		// The id is the row the user picked: a row that is not offered cannot
		// be reached, and a twin of the same pair is a different row.
		for _, option := range options {
			if option.ID == modelID {
				chosen = turn.ModelChoice{ID: option.ID, Label: option.Label, Provider: option.Provider, Model: option.Model}
				chosenEfforts = option.Efforts
				break
			}
		}
	} else {
		// A client that sends only the pair: one option answers, several mean
		// the pair alone cannot name the row, so nothing is written.
		matches := 0
		for _, option := range options {
			if !strings.EqualFold(option.Provider, provider) || !strings.EqualFold(option.Model, model) {
				continue
			}
			matches++
			if matches == 1 {
				chosen = turn.ModelChoice{ID: option.ID, Label: option.Label, Provider: option.Provider, Model: option.Model}
				chosenEfforts = option.Efforts
			}
		}
		if matches > 1 {
			http.Error(w, "several models match this provider and model; send model_id", http.StatusBadRequest)
			return
		}
	}
	if chosen.Model == "" {
		http.Error(w, "model is not offered for this agent", http.StatusBadRequest)
		return
	}
	// A request that names no effort is a model switch: the runner derives
	// the row's configured effort once and pins it, exactly as /model does.
	// One that names an effort — including "" — pins that value.
	var effort *string
	if body.Effort != nil {
		pinned := strings.TrimSpace(*body.Effort)
		if pinned != "" && !slices.Contains(chosenEfforts, pinned) {
			http.Error(w, "reasoning effort is not offered for this model", http.StatusBadRequest)
			return
		}
		effort = &pinned
	}
	if err := s.SelectModel(r.Context(), sid, chosen, effort); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	sel := s.sessionModelSelection(runner, sid)
	writeJSON(w, map[string]any{
		"model_id": sel.ModelID,
		"provider": sel.Provider,
		"model":    sel.Model,
		"effort":   sel.Effort,
	})
}

// sessionDisplayTitle is the title a web list shows. An unnamed session is
// stored titled with its own id; that is not a name, so it reads as none and
// the client draws its own placeholder, the way the store's SessionTitle does.
func sessionDisplayTitle(sum state.SessionSummary) string {
	return sessionTitleOrEmpty(sum.ID, sum.Title)
}

// sessionTitleOrEmpty is the rule sessionDisplayTitle applies, for the lists
// whose rows are not a SessionSummary.
func sessionTitleOrEmpty(id, title string) string {
	if title := strings.TrimSpace(title); title != strings.TrimSpace(id) {
		return title
	}
	return ""
}

func (s *Server) handleChatMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Core == nil && s.Sessions == nil {
		_ = json.NewEncoder(w).Encode([]any{})
		return
	}
	sid := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(sid) == "" {
		http.NotFound(w, r)
		return
	}
	limit := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, parseErr := strconv.Atoi(raw); parseErr == nil && n >= 0 {
			limit = n
		}
	}
	before := int64(0)
	if raw := strings.TrimSpace(r.URL.Query().Get("before")); raw != "" {
		if v, parseErr := strconv.ParseInt(raw, 10, 64); parseErr == nil && v > 0 {
			before = v
		}
	}
	// The paging contract (plan 173): no parameters is the whole
	// conversation — the subagent worker view and any external consumer rely
	// on it — while a limit or a before cursor asks for one page, 200 rows
	// by default and 1000 at most: the newest visible rows strictly below
	// the cursor. The cursor is a row id, so a session still being written
	// cannot shift what the next page returns. hasMore rides along with the
	// page but stays on the server: the response remains the plain array the
	// contract froze, and the client reads exhaustion off the page's own
	// length. A limit on the store-less Core fallback keeps its old meaning
	// below — the last N projected rows — because that store has no keyset.
	paged := s.Sessions != nil && (before > 0 || limit > 0)
	if paged {
		if limit <= 0 {
			limit = 200
		}
		if limit > 1000 {
			limit = 1000
		}
	} else if limit > 5000 {
		limit = 5000
	}
	var (
		turns []state.Message
		err   error
	)
	// Work activity is stored structurally in the transcript (assistant tool
	// call + tool result), so load enough preceding context before applying the
	// response limit. Otherwise a limit boundary that starts at the final
	// assistant row would lose its Worked-for eligibility.
	const historyLimit = 5000
	if paged {
		turns, _, err = s.Sessions.ListMessagesBefore(r.Context(), sid, before, limit)
	} else if s.Sessions != nil {
		turns, err = s.Sessions.ListAllMessages(r.Context(), sid, 0)
	} else if s.Core != nil {
		turns, err = s.Core.ListSessionMessages(r.Context(), sid, historyLimit)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// Each finished compaction is a row of its own, at the position the live
	// conversation drew it — the rule the terminal's replay uses too.
	var compactionEvents []event.RunEvent
	if s.RunRT != nil {
		events, cerr := s.sessionCompactionEvents(r.Context(), sid)
		if cerr != nil {
			http.Error(w, cerr.Error(), http.StatusInternalServerError)
			return
		}
		compactionEvents = events
	}
	// A goal's lines, at the positions the terminal's replay draws them.
	var goalEvents []event.RunEvent
	if s.RunRT != nil {
		events, gerr := s.sessionEventsOfTypes(r.Context(), sid, event.RunEventGoalStarted, event.RunEventGoalRoundStarted, event.RunEventGoalCompleted)
		if gerr != nil {
			http.Error(w, gerr.Error(), http.StatusInternalServerError)
			return
		}
		goalEvents = events
	}
	type msg struct {
		ID             string              `json:"id,omitempty"`
		RowID          int64               `json:"row_id,omitempty"`
		Role           string              `json:"role"`
		Content        string              `json:"content"`
		MemoryCitation *llm.MemoryCitation `json:"memory_citation,omitempty"`
		RunStartedAt   string              `json:"run_started_at,omitempty"`
		RunFinishedAt  string              `json:"run_finished_at,omitempty"`
		WorkedMs       int64               `json:"worked_duration_ms,omitempty"`
		// The run's first-token wait, on its "worked" row (plan 015). Absent
		// for a run that never measured it.
		FirstTokenMs int64              `json:"first_token_ms,omitempty"`
		PlanDone     int                `json:"plan_done,omitempty"`
		PlanTotal    int                `json:"plan_total,omitempty"`
		Compaction   *chatCompactionRow `json:"compaction,omitempty"`
		Goal         *chatGoalRow       `json:"goal,omitempty"`
		PartsJSON    string             `json:"parts_json,omitempty"`
		ToolStepID   string             `json:"tool_step_id,omitempty"`
		ToolMetaJSON string             `json:"tool_meta_json,omitempty"`
		CreatedAt    int64              `json:"created_at,omitempty"`
		RunID        string             `json:"run_id,omitempty"`
		Origin       string             `json:"origin,omitempty"`
		Attachments  []chatAttachment   `json:"attachments,omitempty"`
		// CardFacts is a tool row's versioned card facts (tool.CardFacts),
		// read back from the row's own display part and carried as the JSON
		// object the engine built — the same document the live step carries
		// under card_facts, and the only card data the page reads (plan 521E).
		CardFacts json.RawMessage `json:"card_facts,omitempty"`
		// Error is a failed tool row's raw reason, carried in the facts as
		// error_text. Absent on every other row.
		Error string `json:"error,omitempty"`
		// SubagentCall is a tool row's card facts: what the subagent_* call
		// it answered was about, derived once by the engine so the reloaded
		// card says what the live one said. Transport only; the derivation
		// lives in pkg/turn.
		SubagentCall *event.SubagentCall `json:"subagent_call,omitempty"`
		// The peer half of a message row (plan 200 §3). A row another session
		// sent carries the sender's name and the body the envelope held, plus
		// the identity block's two characters and tone, all derived here so a
		// surface never parses an envelope or hashes a name itself. A delivery
		// note carries the receipt rows instead, read back from the note this
		// process wrote. Both are absent for every other origin.
		PeerFromName string           `json:"peer_from_name,omitempty"`
		PeerBody     string           `json:"peer_body,omitempty"`
		PeerMark     string           `json:"peer_mark,omitempty"`
		PeerTone     int              `json:"peer_tone,omitempty"`
		PeerReceipts []peerReceiptRow `json:"peer_receipts,omitempty"`
		// The process-exit half of a message row (plan 518): a background
		// process's exit note carries the card body and exit facts the engine
		// read out of the note, so the page never parses the wrapper itself.
		// Absent for every other origin.
		ProcessExitBody   string `json:"process_exit_body,omitempty"`
		ProcessExitFailed bool   `json:"process_exit_failed,omitempty"`
		ProcessExitCode   int    `json:"process_exit_code,omitempty"`
		ProcessExitSignal int    `json:"process_exit_signal,omitempty"`
	}
	// The card facts of every subagent_* call the transcript answered, keyed
	// by tool call id, from the same derivation the live path applied.
	subagentCalls := turn.SubagentCallsInTranscript(turns)
	visibleIndexes := make([]int, 0, len(turns))
	for i, turn := range turns {
		if strings.EqualFold(strings.TrimSpace(turn.Role), "system") {
			continue
		}
		// Runtime-authored rows - the environment context block, the plan-mode
		// reminder, and the context-clear anchor's copy of the gated assistant
		// message - were never shown to anyone. The terminal drops them from its
		// replay for that reason; sending them here put them on screen as though
		// the user had typed them, and split the turn they sit inside in two.
		// IsMeta is a structural part, never inferred from text, because a user
		// may legitimately type the same tags. The marker is role-blind: it
		// means "no surface drew this row", whichever role carries it.
		//
		// A peer message is the one exception: it is meta for the model and a
		// letter for the person, so it is drawn here and replayed by the
		// terminal as its own card (plans 199, 200). That rule lives in state,
		// beside the marker it qualifies, so the two surfaces cannot drift
		// apart and lose the letter on one of them.
		if !state.MessageDrawnOnSurface(turn.PartsJSON) {
			continue
		}
		visibleIndexes = append(visibleIndexes, i)
	}
	if limit > 0 && !paged && len(visibleIndexes) > limit {
		visibleIndexes = visibleIndexes[len(visibleIndexes)-limit:]
	}
	visible := make(map[int]struct{}, len(visibleIndexes))
	for _, i := range visibleIndexes {
		visible[i] = struct{}{}
	}
	out := make([]msg, 0, len(visibleIndexes))
	firstVisible := len(turns)
	if len(visibleIndexes) > 0 {
		firstVisible = visibleIndexes[0]
	}
	// Display rows place by row id (plan 173): an index into turns only
	// means something on the page that computed it, while a row id names
	// the same row on every page. An event the positioner anchors before the
	// page's first visible row belongs to an older page — it is that page's
	// tail — and on a paged request an event anchored at index 0 hangs off a
	// row below the page entirely; the page is not widened by one row to go
	// find that anchor, so both stay unplaced here.
	compactionsBefore := map[int64][]chatCompactionRow{}
	compactionsTail := []chatCompactionRow{}
	goalsBefore := map[int64][]chatGoalRow{}
	goalsTail := []chatGoalRow{}
	// anchorRow resolves "drawn before index pos" to the visible row that
	// carries the event — the first visible row at or after pos, because an
	// anchor on a hidden row shows ahead of the next row a surface draws —
	// or to the page's tail when no visible row follows.
	anchorRow := func(pos int) (int, bool, bool) {
		if pos < firstVisible || (paged && pos == 0) {
			return 0, false, false
		}
		for _, i := range visibleIndexes {
			if i >= pos {
				return i, true, false
			}
		}
		return 0, false, true
	}
	for _, evt := range compactionEvents {
		pos, placed := turn.CompactionPosition(turns, evt)
		if !placed {
			continue
		}
		row, ok := chatCompactionRowFromEvent(evt)
		if !ok {
			continue
		}
		if i, onRow, atTail := anchorRow(pos); onRow {
			key := turns[i].RowID
			compactionsBefore[key] = append(compactionsBefore[key], row)
		} else if atTail {
			compactionsTail = append(compactionsTail, row)
		}
	}
	for _, evt := range goalEvents {
		pos, placed := turn.GoalPosition(turns, evt)
		if !placed {
			continue
		}
		row, ok := chatGoalRowFromEvent(evt)
		if !ok {
			continue
		}
		if i, onRow, atTail := anchorRow(pos); onRow {
			key := turns[i].RowID
			goalsBefore[key] = append(goalsBefore[key], row)
		} else if atTail {
			goalsTail = append(goalsTail, row)
		}
	}
	// Every run closes with its "Worked for" line after the last row it wrote
	// — finished, failed or stopped, whether or not it said anything — by the
	// rule the terminal's replay closes it with. The line is a row of its own,
	// carrying the run's clock and its checklist facts, read from that run's
	// plan events so replay and live agree by construction.
	workedLines := turn.RunWorkedLines(turns)
	for i, t := range turns {
		for _, row := range compactionsBefore[t.RowID] {
			out = append(out, msg{Role: "compaction", Compaction: &row})
		}
		for _, row := range goalsBefore[t.RowID] {
			out = append(out, msg{Role: "goal", Goal: &row})
		}
		if _, ok := visible[i]; ok {
			// A row's own execution window — a tool call, a `!cmd` — is its
			// timing; the run's clock belongs to the worked row below.
			runStartedAt, runFinishedAt, workedMs := "", "", int64(0)
			if t.ExecStartedAtMs != 0 {
				runStartedAt = time.UnixMilli(t.ExecStartedAtMs).UTC().Format(time.RFC3339Nano)
				runFinishedAt = time.UnixMilli(t.ExecFinishedAtMs).UTC().Format(time.RFC3339Nano)
				workedMs = t.ExecDurationMs
			}
			m := msg{
				ID:            t.MessageID,
				RowID:         t.RowID,
				Role:          t.Role,
				RunStartedAt:  runStartedAt,
				RunFinishedAt: runFinishedAt,
				WorkedMs:      workedMs,
				PartsJSON:     t.PartsJSON,
				ToolStepID:    t.ToolStepID,
				ToolMetaJSON:  t.ToolMetaJSON,
				CreatedAt:     t.CreatedAt,
				RunID:         strings.TrimSpace(t.RunID),
			}
			// Attachments are what a user row attached. A tool row's image
			// file_reference is the pixels the model was sent, not something the
			// composer pinned, so it must not surface as an attachment.
			if strings.EqualFold(strings.TrimSpace(t.Role), "user") {
				for _, ref := range state.MessageAttachments(t.PartsJSON) {
					m.Attachments = append(m.Attachments, chatAttachmentOf(ref))
				}
			}
			switch strings.ToLower(strings.TrimSpace(t.Role)) {
			case "tool":
				m.CardFacts = storedToolCardFacts(t.PartsJSON)
				toolMeta := storedToolRowMeta(t.PartsJSON, t.ToolMetaJSON)
				if strings.EqualFold(strings.TrimSpace(toolMeta.Status), "failed") {
					if facts, ok := tool.ParseCardFacts(m.CardFacts); ok {
						m.Error = strings.TrimSpace(facts.ErrorText)
					}
				}
			}
			// A tool row's Content is the model-facing result — for a shell,
			// the JSON map with its stdout — and the page draws that row from
			// parts_json and shell_card instead. Sending it here repeated the
			// same bytes a second and third time, so the history DTO carries the
			// display copy only.
			if !strings.EqualFold(strings.TrimSpace(t.Role), "tool") {
				m.Content = t.Content
			}
			m.Origin = state.MessageOrigin(t.PartsJSON)
			// A peer message's sender and body, and a delivery note's rows, are
			// read here rather than by the page (plan 200 §1): the envelope and
			// the receipt summary are both this process's own formats, and the
			// identity block's mark and tone are one derivation every surface
			// shares.
			switch m.Origin {
			case state.MessageOriginPeer:
				// Read through the display reader: a peer message from a build
				// with attributes this one does not know still reaches the page
				// as its sender and body, never as the element it travelled in
				// (plan 246 §3.2).
				if fromName, body, ok := process.PeerEnvelopeDisplay(m.Content); ok {
					m.PeerFromName = fromName
					m.PeerBody = body
					m.PeerMark, m.PeerTone = process.PeerMark(fromName, "")
				} else if forwarded, _, ok := process.PeerForwardedNoteDisplay(m.Content); ok {
					// The notice that a message for a finished subagent was
					// forwarded here carries no sender: the page draws the
					// sentence and the letter that follows it says who wrote
					// (plan 420).
					m.PeerBody = forwarded
				}
			case state.MessageOriginPeerStatus:
				if rows := process.ParsePeerReceiptSummary(m.Content); len(rows) > 0 {
					m.PeerReceipts = make([]peerReceiptRow, 0, len(rows))
					for _, row := range rows {
						mark, tone := process.PeerMark(row.Name, "")
						m.PeerReceipts = append(m.PeerReceipts, peerReceiptRow{
							Name:   row.Name,
							Status: row.Status,
							Reason: row.Reason,
							Mark:   mark,
							Tone:   tone,
						})
					}
				}
			case state.MessageOriginProcess:
				// A background process's exit note: read once, here, through
				// the note's one human reader (plan 518).
				if note, ok := process.ProcessExitNoteDisplay(m.Content); ok {
					m.ProcessExitBody = note.Body
					m.ProcessExitFailed = note.Failed
					m.ProcessExitCode = note.ExitCode
					m.ProcessExitSignal = note.ExitSignal
				}
			}
			if citation, found := state.ParseMemoryCitationPart(t.PartsJSON); found {
				m.MemoryCitation = citation
			}
			if call, answered := subagentCalls[strings.TrimSpace(t.ToolStepID)]; answered {
				m.SubagentCall = &call
			}
			out = append(out, m)
		}
		// On a paged request below the newest page (before > 0), a run whose
		// last in-page row is the page's newest row runs on past the page
		// boundary: its ending — and the Worked row that closes it — is on
		// the newer page above, the only page that holds the run's actual
		// last row. The newest page has nothing above it, so its top run
		// really does end there.
		if line, ok := workedLines[i]; ok && i >= firstVisible && !(paged && before > 0 && i == len(turns)-1) {
			worked := msg{
				ID:            "worked-" + line.RunID,
				Role:          "worked",
				RunID:         line.RunID,
				RunStartedAt:  line.StartedAt.UTC().Format(time.RFC3339Nano),
				RunFinishedAt: line.FinishedAt.UTC().Format(time.RFC3339Nano),
				WorkedMs:      line.Worked.Milliseconds(),
				FirstTokenMs:  line.FirstToken.Milliseconds(),
			}
			if s.RunRT != nil {
				progress := lastPlanProgressOfRun(r.Context(), s.RunRT, line.RunID)
				worked.PlanDone, worked.PlanTotal = progress.Done, progress.Total
			}
			out = append(out, worked)
		}
	}
	for _, row := range compactionsTail {
		out = append(out, msg{Role: "compaction", Compaction: &row})
	}
	for _, row := range goalsTail {
		out = append(out, msg{Role: "goal", Goal: &row})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// ---- peers on this machine (plan 200 §3) ----

// peerReceiptRow is one recipient's answer to a message this process sent, as
// the delivery card reads it.
type peerReceiptRow struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	Mark   string `json:"mark"`
	Tone   int    `json:"tone"`
}

// peerHeldRow is one peer message waiting for the person's decision.
type peerHeldRow struct {
	MsgID    string `json:"msg_id"`
	From     string `json:"from,omitempty"`
	FromName string `json:"from_name,omitempty"`
	Preview  string `json:"preview,omitempty"`
	// Body is the message itself; Preview is the envelope's opening, which is
	// what the terminal's picker row shows.
	Body     string `json:"peer_body,omitempty"`
	Cause    string `json:"cause"`
	HeldAtMs int64  `json:"held_at_ms"`
	Mark     string `json:"mark"`
	Tone     int    `json:"tone"`
}

// peerAgentRow is one agent another process hosts, as the drawer lists it.
type peerAgentRow struct {
	Name   string `json:"name"`
	Kind   string `json:"kind,omitempty"`
	Status string `json:"status,omitempty"`
	Task   string `json:"task,omitempty"`
	Cwd    string `json:"cwd,omitempty"`
	Mark   string `json:"mark"`
	Tone   int    `json:"tone"`
	Self   bool   `json:"self"`
}

// peerFileAgent is one agent writing one of the directory's files.
type peerFileAgent struct {
	Name string `json:"name"`
	Mark string `json:"mark"`
	Tone int    `json:"tone"`
	Self bool   `json:"self"`
}

// peerFileRow is one file being edited under the conversation's directory: who
// is editing it, and when the newest of those writes landed.
type peerFileRow struct {
	Dir    string          `json:"dir"`
	Name   string          `json:"name"`
	Agents []peerFileAgent `json:"agents"`
	LastMs int64           `json:"last_ms"`
	Clash  bool            `json:"clash"`
}

// peerDirectoryPayload is GET /api/peers: everything the peer drawer draws.
// same_tree and other are the agents in this directory tree and everywhere
// else; only other is paged, because it is the one that can be long.
type peerDirectoryPayload struct {
	Held       []peerHeldRow  `json:"held"`
	Files      []peerFileRow  `json:"files"`
	SameTree   []peerAgentRow `json:"same_tree"`
	Other      []peerAgentRow `json:"other"`
	OtherTotal int            `json:"other_total"`
}

// peerPageSize bounds the drawer's "other directories" page.
const (
	peerPageSizeDefault = 20
	peerPageSizeMax     = 100
)

// handlePeersDirectory serves GET /api/peers?session_id=&page=&page_size=. The
// session is the reader's own: it names the directory the file list is read
// under and the conversation the held messages belong to.
func (s *Server) handlePeersDirectory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(r.URL.Query().Get("session_id"))
	if sid == "" {
		http.Error(w, "session_id is required", http.StatusBadRequest)
		return
	}
	owned, err := s.sessionOwned(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	page := positiveQueryInt(r, "page", 1)
	pageSize := positiveQueryInt(r, "page_size", peerPageSizeDefault)
	if pageSize > peerPageSizeMax {
		pageSize = peerPageSizeMax
	}
	sameTree, other, total := s.peerAgentRows(r.Context(), sid, page, pageSize)
	writeAgentsJSON(w, peerDirectoryPayload{
		Held:       s.peerHeldRows(sid),
		Files:      s.peerFileRows(r.Context(), sid),
		SameTree:   sameTree,
		Other:      other,
		OtherTotal: total,
	})
}

// positiveQueryInt reads a 1-based count from the query, falling back to def.
func positiveQueryInt(r *http.Request, key string, def int) int {
	value, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get(key)))
	if err != nil || value < 1 {
		return def
	}
	return value
}

// peerHeldRows is the conversation's held messages as the banner and the drawer
// draw them. The identity block's mark and tone come from the sender's name, so
// a held message and the letter it becomes carry the same block.
func (s *Server) peerHeldRows(sessionID string) []peerHeldRow {
	if s == nil || s.Env == nil {
		return nil
	}
	held := s.Env.HeldPeerMessages(sessionID)
	rows := make([]peerHeldRow, 0, len(held))
	for _, message := range held {
		mark, tone := process.PeerMark(message.FromName, "")
		rows = append(rows, peerHeldRow{
			MsgID:    message.MsgID,
			From:     message.From,
			FromName: message.FromName,
			Preview:  message.Preview,
			Body:     message.Body,
			Cause:    message.Cause,
			HeldAtMs: message.HeldAtMs,
			Mark:     mark,
			Tone:     tone,
		})
	}
	return rows
}

// peerFileRows groups the ledger's writes under the conversation's directory
// into one row per file, newest write first inside each directory.
func (s *Server) peerFileRows(ctx context.Context, sessionID string) []peerFileRow {
	if s == nil || s.Env == nil {
		return nil
	}
	root := s.sessionDisplayRoot(ctx, sessionID)
	type agentWrite struct {
		agent peerFileAgent
		at    int64
	}
	type fileWrites struct {
		dir    string
		name   string
		agents map[string]agentWrite
		lastMs int64
	}
	files := map[string]*fileWrites{}
	for _, touch := range s.Env.RecentPeerFileTouches(root) {
		dir, name := "", touch.Path
		if index := strings.LastIndex(touch.Path, "/"); index >= 0 {
			dir, name = touch.Path[:index], touch.Path[index+1:]
		}
		if name == "" {
			continue
		}
		key := dir + "\x00" + name
		entry := files[key]
		if entry == nil {
			entry = &fileWrites{dir: dir, name: name, agents: map[string]agentWrite{}}
			files[key] = entry
		}
		at := touch.At.UnixMilli()
		mark, tone := process.PeerMark(touch.AgentName, "")
		// A write of this conversation's own — its primary agent or one of its
		// subagents — is the reader's, and the row says so.
		id := strings.TrimSpace(touch.AgentID)
		self := id == sessionID || strings.HasPrefix(id, sessionID+"/")
		agentKey := id
		if agentKey == "" {
			agentKey = strings.TrimSpace(touch.AgentName)
		}
		if seen, ok := entry.agents[agentKey]; !ok || seen.at < at {
			entry.agents[agentKey] = agentWrite{agent: peerFileAgent{
				Name: strings.TrimSpace(touch.AgentName),
				Mark: mark,
				Tone: tone,
				Self: self,
			}, at: at}
		}
		if at > entry.lastMs {
			entry.lastMs = at
		}
	}
	rows := make([]peerFileRow, 0, len(files))
	for _, entry := range files {
		row := peerFileRow{Dir: entry.dir, Name: entry.name, LastMs: entry.lastMs}
		for _, write := range entry.agents {
			row.Agents = append(row.Agents, write.agent)
			if write.agent.Self {
				row.Clash = true
			}
		}
		// "Both of us" needs somebody else too: a file only this conversation
		// writes is not a clash, however many of its agents wrote it.
		others := false
		for _, agent := range row.Agents {
			if !agent.Self {
				others = true
			}
		}
		row.Clash = row.Clash && others
		slices.SortFunc(row.Agents, func(a, b peerFileAgent) int { return strings.Compare(a.Name, b.Name) })
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b peerFileRow) int {
		if c := strings.Compare(a.Dir, b.Dir); c != 0 {
			return c
		}
		if a.LastMs != b.LastMs {
			if b.LastMs > a.LastMs {
				return 1
			}
			return -1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return rows
}

// peerAgentRows lists the agents other processes host, split by whether they
// work in this conversation's directory tree. The first half is read the way
// the terminal's footer reads it — WorkTreePeers under the conversation's own
// root, which answers with or without a running registration — so the count a
// surface shows and the rows it lists cannot disagree; it is not paged,
// because a directory tree holds few agents. The second half is the rest of
// what a running registration can reach, paged, minus the names already above.
func (s *Server) peerAgentRows(ctx context.Context, sessionID string, page, pageSize int) (sameTree, other []peerAgentRow, otherTotal int) {
	if s == nil || s.Env == nil || s.Env.Deps.Peers == nil {
		return nil, nil, 0
	}
	root := s.sessionDisplayRoot(ctx, sessionID)
	if root != string(filepath.Separator) {
		for _, peer := range s.Env.Deps.Peers.WorkTreePeers(ctx, root) {
			mark, tone := process.PeerMark(peer.Name, "")
			sameTree = append(sameTree, peerAgentRow{
				Name:   peer.Name,
				Kind:   peer.Kind,
				Status: peer.Status,
				Task:   peer.Task,
				Mark:   mark,
				Tone:   tone,
			})
		}
	}
	listing, err := s.Env.Deps.Peers.List(ctx, run.PeerCaller{SessionID: sessionID})
	if err != nil {
		return sameTree, nil, 0
	}
	listed := make(map[string]bool, len(sameTree))
	for _, row := range sameTree {
		listed[row.Name] = true
	}
	for _, peer := range listing.Peers {
		if peer.SameTree || listed[peer.Name] {
			continue
		}
		mark, tone := process.PeerMark(peer.Name, "")
		row := peerAgentRow{
			Name:   peer.Name,
			Kind:   peer.Kind,
			Status: peer.Status,
			Task:   peer.Task,
			Cwd:    peer.Cwd,
			Mark:   mark,
			Tone:   tone,
		}
		otherTotal++
		if len(other) >= pageSize {
			continue
		}
		if otherTotal <= (page-1)*pageSize {
			continue
		}
		other = append(other, row)
	}
	return sameTree, other, otherTotal
}

// handleSessionPeersHeld serves GET /api/chat/sessions/{id}/peers/held: the
// held messages a freshly bound page should already be showing, the same way
// the binding's snapshot carries the pending continuations.
func (s *Server) handleSessionPeersHeld(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.Error(w, "session_id is required", http.StatusBadRequest)
		return
	}
	owned, err := s.sessionOwned(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	writeAgentsJSON(w, map[string]any{"session_id": sid, "held": s.peerHeldRows(sid)})
}

// handlePeerHeldRelease and handlePeerHeldDeny are the person's answer to one
// held message. The engine owns the answer — it delivers the message or sends
// the refusal, and publishes the outcome to every page watching.
func (s *Server) handlePeerHeldRelease(w http.ResponseWriter, r *http.Request) {
	s.settlePeerHeld(w, r, true)
}

func (s *Server) handlePeerHeldDeny(w http.ResponseWriter, r *http.Request) {
	s.settlePeerHeld(w, r, false)
}

func (s *Server) settlePeerHeld(w http.ResponseWriter, r *http.Request, release bool) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	msgID := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("msgID"))
	if msgID == "" {
		http.Error(w, "msg_id is required", http.StatusBadRequest)
		return
	}
	if s == nil || s.Env == nil {
		http.Error(w, "peer messaging is not available", http.StatusServiceUnavailable)
		return
	}
	var err error
	if release {
		err = s.Env.ReleasePeerMessage(msgID)
	} else {
		err = s.Env.DenyPeerMessage(msgID)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	writeAgentsJSON(w, map[string]any{"msg_id": msgID, "released": release})
}

func (s *Server) handleChatSessionEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" || s.RunRT == nil || s.Sessions == nil {
		http.NotFound(w, r)
		return
	}
	owned, err := s.Sessions.HasSession(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	parseCursor := func(name string) int64 {
		value, _ := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get(name)), 10, 64)
		return value
	}
	limit := 500
	if raw := parseCursor("limit"); raw > 0 && raw <= 5000 {
		limit = int(raw)
	}
	page, err := s.RunRT.ListSessionEvents(r.Context(), sid, parseCursor("cursor"), parseCursor("high_water"), limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	page.Events = s.withoutSupersededAbandonedErrors(r.Context(), page.Events)
	// A tool call's card reads with the terminal's header wording, paths
	// relative to the conversation's directory.
	root := sync.OnceValue(func() string { return s.sessionDisplayRoot(r.Context(), sid) })
	for i := range page.Events {
		if t := page.Events[i].Type; t == event.RunEventToolStarted || t == event.RunEventToolCompleted || t == event.RunEventToolOutputDelta {
			page.Events[i].Payload = toolEventPayloadWithHeader(root(), t, page.Events[i].Payload)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(page)
}

// withoutSupersededAbandonedErrors drops the "process stopped" error of a run
// that also has a real turn_error. A run reaped as abandoned while its process
// was alive (a machine that slept past the lease) goes on to report how it
// really ended; the page keys a run's error block by run id and keeps the first
// one, so the reap's guess would hide the real error. The real one is looked up
// in the store, not the page, because the two can land on different pages.
func (s *Server) withoutSupersededAbandonedErrors(ctx context.Context, events []state.SessionEvent) []state.SessionEvent {
	out := events[:0:0]
	for _, evt := range events {
		if evt.Type == event.RunEventTurnError && strings.TrimSpace(evt.RunID) != "" && isAbandonedTurnError(evt.Payload) {
			if s.runHasRealTurnError(ctx, evt.RunID) {
				continue
			}
		}
		out = append(out, evt)
	}
	return out
}

func isAbandonedTurnError(payload json.RawMessage) bool {
	var p event.TurnErrorPayload
	return json.Unmarshal(payload, &p) == nil && p.Detail != nil && p.Detail.Code == "run_abandoned"
}

func (s *Server) runHasRealTurnError(ctx context.Context, runID string) bool {
	records, err := s.RunRT.ListRunEventsOfTypes(ctx, runID, event.RunEventTurnError)
	if err != nil {
		return false
	}
	for _, rec := range records {
		if !isAbandonedTurnError(rec.Payload) {
			return true
		}
	}
	return false
}

// chatCompactionRow is one finished compaction as the web history shows it:
// how it ended, and the record of what it did.
type chatCompactionRow struct {
	Status string `json:"status"`
	event.ContextCompactedPayload
	Error string `json:"error,omitempty"`
}

// chatAttachment is one thing a user message attached, as its bubble names
// it: an upload by its file id, which the page can open, or a workspace image
// by the path it was picked at.
type chatAttachment struct {
	FileID    string `json:"file_id,omitempty"`
	Path      string `json:"path,omitempty"`
	Name      string `json:"name"`
	MediaType string `json:"media_type,omitempty"`
}

// chatAttachmentOf reads an attachment back from its stored reference. A
// workspace image is stored by its absolute path, which the page never sees:
// it is named by the path it was picked at.
func chatAttachmentOf(ref state.FileRefInfo) chatAttachment {
	out := chatAttachment{Name: firstNonBlank(ref.Label, ref.FileID), MediaType: ref.MIMEType}
	if filepath.IsAbs(ref.FileID) {
		out.Path = out.Name
		out.Name = filepath.Base(out.Name)
		return out
	}
	out.FileID = ref.FileID
	return out
}

// chatGoalRow is one line of a /goal in the chat history: how it opened
// (phase "started"), a continuation round ("round"), or how it ended
// ("completed").
type chatGoalRow struct {
	Phase        string `json:"phase"`
	Objective    string `json:"objective,omitempty"`
	Round        int    `json:"round,omitempty"`
	Why          string `json:"why,omitempty"`
	Status       string `json:"status,omitempty"`
	Rounds       int    `json:"rounds,omitempty"`
	DurationMs   int64  `json:"duration_ms,omitempty"`
	CheckAgentID string `json:"check_agent_id,omitempty"`
}

func chatGoalRowFromEvent(evt event.RunEvent) (chatGoalRow, bool) {
	switch evt.Type {
	case event.RunEventGoalStarted:
		var p event.GoalStartedPayload
		if json.Unmarshal(evt.Payload, &p) != nil {
			return chatGoalRow{}, false
		}
		return chatGoalRow{Phase: "started", Objective: p.Objective}, true
	case event.RunEventGoalRoundStarted:
		var p event.GoalRoundStartedPayload
		if json.Unmarshal(evt.Payload, &p) != nil {
			return chatGoalRow{}, false
		}
		return chatGoalRow{Phase: "round", Round: p.Round, Why: p.Why, CheckAgentID: p.CheckAgentID}, true
	case event.RunEventGoalCompleted:
		var p event.GoalCompletedPayload
		if json.Unmarshal(evt.Payload, &p) != nil {
			return chatGoalRow{}, false
		}
		return chatGoalRow{Phase: "completed", Objective: p.Objective, Status: p.Status, Why: p.Why, Rounds: p.Rounds, DurationMs: p.DurationMs, CheckAgentID: p.CheckAgentID}, true
	default:
		return chatGoalRow{}, false
	}
}

// sessionCompactionEvents reads every finished compaction of the conversation
// from its event log, in the order they ended.
func (s *Server) sessionCompactionEvents(ctx context.Context, sessionID string) ([]event.RunEvent, error) {
	return s.sessionEventsOfTypes(ctx, sessionID, event.RunEventContextCompacted, event.RunEventContextCompactError)
}

// sessionEventsOfTypes reads the conversation's events of the given types
// from its event log, in the order they were recorded.
func (s *Server) sessionEventsOfTypes(ctx context.Context, sessionID string, eventTypes ...string) ([]event.RunEvent, error) {
	var out []event.RunEvent
	for _, eventType := range eventTypes {
		records, err := s.RunRT.ListSessionEventsOfType(ctx, sessionID, eventType, 5000)
		if err != nil {
			return nil, err
		}
		for _, record := range records {
			out = append(out, turn.RunEventFromRecord(record))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Sequence < out[j].Sequence })
	return out, nil
}

func chatCompactionRowFromEvent(evt event.RunEvent) (chatCompactionRow, bool) {
	switch evt.Type {
	case event.RunEventContextCompacted:
		var payload event.ContextCompactedPayload
		if json.Unmarshal(evt.Payload, &payload) != nil {
			return chatCompactionRow{}, false
		}
		return chatCompactionRow{Status: "done", ContextCompactedPayload: payload.Canonicalized()}, true
	case event.RunEventContextCompactError:
		var payload event.ContextCompactFailedPayload
		if json.Unmarshal(evt.Payload, &payload) != nil {
			return chatCompactionRow{}, false
		}
		row := chatCompactionRow{Status: "failed", Error: payload.Error, ContextCompactedPayload: event.ContextCompactedPayload{
			CompactionID: payload.CompactionID, AgentID: payload.AgentID, Trigger: payload.Trigger,
		}}
		if payload.Cancelled {
			row.Status = "cancelled"
		}
		return row, true
	default:
		return chatCompactionRow{}, false
	}
}

func (s *Server) handleSessionTodos(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(sid) == "" {
		http.NotFound(w, r)
		return
	}
	l, err := state.Load(s.stateRoot(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(l)
}

func (s *Server) handleSessionPlanMarkdown(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := ParamsFromContext(r.Context()).ByName("id")
	if strings.TrimSpace(sid) == "" {
		http.NotFound(w, r)
		return
	}
	// A conversation's plans are only its owner's to read: an unknown or
	// foreign id is 404, like every other per-session read here, never an
	// empty answer that looks like "this session planned nothing".
	if s.Sessions != nil {
		owned, err := s.Sessions.HasSession(r.Context(), sid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !owned {
			http.NotFound(w, r)
			return
		}
	}
	// Resolved by ownership, like every other plan read: the plans/ directory
	// is shared with the improve skill and with other conversations, so
	// plan-md returns the document of exactly the session in the URL — never
	// another writer's newer file.
	p := state.PlanSetForSession(s.sessionProjectRoot(r.Context(), sid), s.stateRoot(), sid).Document()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"markdown": p})
}

// handleSessionPlans serves a conversation's plan history: the plan files it
// wrote or updated, newest first, each with its text. The project's plans/
// directory is shared with other conversations and the improve skill, so the
// list is resolved by this session's ownership record (State.PlanFiles) —
// never by reading the directory — and README.md, the shared index, never
// appears.
func (s *Server) handleSessionPlans(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	// Whole plans go out here, so the ownership guard is not optional: an
	// unknown or foreign id is 404, never another conversation's documents.
	if s.Sessions != nil {
		owned, err := s.Sessions.HasSession(r.Context(), sid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !owned {
			http.NotFound(w, r)
			return
		}
	}
	root := s.stateRoot()
	projectRoot := s.sessionProjectRoot(r.Context(), sid)
	planSet := state.PlanSetForSession(projectRoot, root, sid)
	plans := planSet.Phases
	if len(plans) == 0 && planSet.Entry.Name != "" {
		plans = []state.PlanFile{planSet.Entry}
	}
	sort.SliceStable(plans, func(i, j int) bool {
		if plans[i].UpdatedAt.Equal(plans[j].UpdatedAt) {
			return plans[i].Name < plans[j].Name
		}
		return plans[i].UpdatedAt.After(plans[j].UpdatedAt)
	})
	type planListRow struct {
		Name string `json:"name"`
		// Path is relative to the session's project root — "plans/NNN-x.md",
		// the same shape the workbench shows — so the user's home directory
		// never reaches the browser.
		Path      string `json:"path"`
		UpdatedAt int64  `json:"updated_at"`
		Markdown  string `json:"markdown"`
	}
	rows := make([]planListRow, 0, len(plans))
	// The browser sees a path relative to the project whose plans these are;
	// a conversation with no project is relative to the state root, which is
	// where its plans live.
	base := strings.TrimSpace(projectRoot)
	if base == "" {
		base = root
	}
	for _, p := range plans {
		rel, _ := filepath.Rel(base, p.Path)
		rows = append(rows, planListRow{
			Name:      p.Name,
			Path:      filepath.ToSlash(rel),
			UpdatedAt: p.UpdatedAt.Unix(),
			Markdown:  p.Markdown,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"plans": rows})
}

// handleSessionMemories serves one conversation's memory-recall view: what
// memory entered its model context, what the model cited from it, and the
// counts between. The numbers come from the shared pkg/memory collector —
// the same one the TUI calls — over persisted rows alone, so a surface never
// recomputes (and never drifts from) them, and a memory file is never read
// live to answer a question about what a past session saw.
func (s *Server) handleSessionMemories(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	if s.Sessions == nil {
		http.Error(w, "session memories unavailable", http.StatusServiceUnavailable)
		return
	}
	// An unknown or foreign id is 404, like every other per-session read
	// here: an empty recall would read as "this session recalled nothing".
	owned, err := s.Sessions.HasSession(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	roots, err := memory.ResolveRootsForAgent(s.stateRoot())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	collector, err := memory.NewRecallCollector(s.Sessions, roots)
	if err != nil {
		http.Error(w, "session memories unavailable", http.StatusServiceUnavailable)
		return
	}
	recall, err := collector.Collect(r.Context(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(recall)
}

// handleChatToolOutput serves a shell call's full spooled output — the whole
// text a truncated card's "open the output" drawer shows — for the
// conversation that ran it. Another conversation's output is not this
// reader's, and reads as not found.
func (s *Server) handleChatToolOutput(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	if s.Sessions != nil {
		owned, err := s.Sessions.HasSession(r.Context(), sid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !owned {
			http.NotFound(w, r)
			return
		}
	}
	s.serveToolOutput(w, r, s.runnerFor(r.Context(), sid), ParamsFromContext(r.Context()).ByName("retrieve"), sid)
}

// serveToolOutput answers one spooled output read: the retrieval id from the
// URL, the runner whose state root holds the spool, and the session the entry
// must belong to — a spool recorded by another session is never served here.
func (s *Server) serveToolOutput(w http.ResponseWriter, r *http.Request, runner *run.Runner, retrieve, sessionID string) {
	id, err := strconv.ParseInt(strings.TrimSpace(retrieve), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "retrieve id", http.StatusBadRequest)
		return
	}
	if runner == nil {
		http.NotFound(w, r)
		return
	}
	entry, err := tool.CompressorFor(runner.StateRoot(), runner.SessionStore.DB()).Store().Get(id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if strings.TrimSpace(entry.SessionID) != strings.TrimSpace(sessionID) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"command":             entry.Command,
		"text":                entry.OriginalOutput,
		"spool_omitted_bytes": entry.SpoolOmittedBytes,
	})
}

// handleSubagentToolOutput is serveToolOutput from a subagent's own view: the
// spool belongs to the subagent's worker session, so that is the session the
// entry must name.
func (s *Server) handleSubagentToolOutput(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid, agentKey, ok := s.subagentRoute(w, r)
	if !ok {
		return
	}
	runner := s.subagentRunner(r.Context(), sid)
	if runner == nil {
		http.Error(w, "context unavailable", http.StatusServiceUnavailable)
		return
	}
	workerSessionID, _, _, _, _, _, err := run.SubagentContextGauge(r.Context(), runner, sid, agentKey)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.serveToolOutput(w, r, runner, ParamsFromContext(r.Context()).ByName("retrieve"), workerSessionID)
}

func (s *Server) handleSessionMode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	st, err := state.Get(s.stateRoot(), sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if st.Mode == "" {
		st.Mode = state.ModeAgent
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"mode":       string(st.Mode),
		"phase":      st.Phase,
		"updated_at": st.UpdatedAt,
	})
}

func (s *Server) handleSessionCompact(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s == nil || s.Sessions == nil {
		http.Error(w, "session store unavailable", http.StatusServiceUnavailable)
		return
	}
	sid := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	if sid == "" {
		http.NotFound(w, r)
		return
	}
	svc := run.CompactionService(s.runnerFor(r.Context(), sid), s.Sessions)
	res, err := svc.ManualCompactSession(r.Context(), sid, "manual")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(compactResultBody(res))
}

// compactResultBody is the JSON a finished manual compaction answers with,
// shared by the conversation's /compact and a subagent's, so both read the
// same.
func compactResultBody(res assembly.Result) map[string]any {
	payload := assembly.CompactResultPayload(res)
	body := map[string]any{
		"session_id": res.SessionID, "trigger": payload.Trigger, "strategy": payload.Strategy,
		"reason": payload.Reason, "summary_source": payload.SummarySource, "summary": payload.Summary,
		"boundary_id": payload.BoundaryID, "replaced_items": payload.ReplacedItems,
		"window_number": payload.WindowNumber, "tokens_before": payload.TokensBefore,
		"tokens_after": payload.TokensAfter, "duration_ms": res.Duration.Milliseconds(),
		"banner": assembly.FormatCompactBanner(payload, res.Duration),
	}
	if res.Strategy == "local" {
		body["warning"] = assembly.WarningMessage
	}
	return body
}
