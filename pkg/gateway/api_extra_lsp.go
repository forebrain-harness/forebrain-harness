package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// lspControlFor resolves the session's Runner the way the MCP endpoints do
// and answers its language-server control plane. A gateway or session without
// one answers false; the caller writes the 503.
func (s *Server) lspControlFor(r *http.Request, sessionID string) (tool.CodeIntelControl, bool) {
	runner := s.Runner
	if id := strings.TrimSpace(sessionID); id != "" {
		if resolved := s.runnerFor(r.Context(), id); resolved != nil {
			runner = resolved
		}
	}
	if runner == nil || runner.CodeIntelControl == nil {
		return nil, false
	}
	return runner.CodeIntelControl, true
}

// lspServerPage is one page of the settings page's language-server table: the
// snapshot's own fields (the project, the switches, the notes) stay on top and
// its servers become the page — the same answer, cut, so a surface that reads
// the whole snapshot still finds everything it read before.
type lspServerPage struct {
	event.LSPSnapshot
	Servers  []event.LSPServerStatus `json:"servers"`
	Total    int                     `json:"total"`
	Page     int                     `json:"page"`
	PageSize int                     `json:"page_size"`
}

// handleLSPSnapshot answers GET /api/v1/lsp?session_id=… with the same
// snapshot the terminal's /lsp panel and the web chat's text fallback render.
// A request carrying "page" answers one page of the servers, searched over the
// id and the languages the table lists.
func (s *Server) handleLSPSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	ctl, ok := s.lspControlFor(r, r.URL.Query().Get("session_id"))
	if !ok {
		http.Error(w, "language servers are not available", http.StatusServiceUnavailable)
		return
	}
	snap := ctl.Snapshot()
	q := readListQuery(r)
	if !q.Paged {
		writeJSON(w, snap)
		return
	}
	needle := strings.ToLower(q.Q)
	matched := make([]event.LSPServerStatus, 0, len(snap.Servers))
	for _, server := range snap.Servers {
		if q.Q != "" && !lspServerMatches(server, needle) {
			continue
		}
		matched = append(matched, server)
	}
	page, servedPage := pageOf(matched, q)
	writeJSON(w, lspServerPage{
		LSPSnapshot: snap,
		Servers:     page,
		Total:       len(matched),
		Page:        servedPage,
		PageSize:    q.PageSize,
	})
}

// lspServerMatches reports whether the search term is in the two columns the
// language-server table searches: the id and the languages it serves.
func lspServerMatches(server event.LSPServerStatus, needle string) bool {
	if strings.Contains(strings.ToLower(server.ID), needle) {
		return true
	}
	for _, language := range server.Languages {
		if strings.Contains(strings.ToLower(language), needle) {
			return true
		}
	}
	return false
}

// handleLSPServerEnable clears the server's disabled mark.
// POST /api/v1/lsp/servers/enable with {"id": "gopls", "session_id": "…"}.
func (s *Server) handleLSPServerEnable(w http.ResponseWriter, r *http.Request) {
	s.handleLSPServerAction(w, r, true)
}

// handleLSPServerDisable records the server as disabled; its instances in
// this project stop, the same action the terminal panel runs.
func (s *Server) handleLSPServerDisable(w http.ResponseWriter, r *http.Request) {
	s.handleLSPServerAction(w, r, false)
}

// handleLSPServerAction runs Enable/Disable through the control plane; a
// refusal (an unknown server, a store that cannot be written) answers 409
// with its own text.
func (s *Server) handleLSPServerAction(w http.ResponseWriter, r *http.Request, enable bool) {
	id, ctl, ok := s.lspServerActionInput(w, r)
	if !ok {
		return
	}
	if err := ctl.SetEnabled(id, enable); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// handleLSPServerRestart restarts the server's instances in this project.
func (s *Server) handleLSPServerRestart(w http.ResponseWriter, r *http.Request) {
	id, ctl, ok := s.lspServerActionInput(w, r)
	if !ok {
		return
	}
	if err := ctl.Restart(id); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// handleLSPServerInstall starts the server's install recipe and answers 202
// at once: progress and outcome are read from the snapshot. The install must
// survive the request that started it (§6.5: the user's explicit action, not
// a connection's lifetime), hence WithoutCancel.
func (s *Server) handleLSPServerInstall(w http.ResponseWriter, r *http.Request) {
	id, ctl, ok := s.lspServerActionInput(w, r)
	if !ok {
		return
	}
	go func() { _ = ctl.Install(context.WithoutCancel(r.Context()), id, nil) }()
	w.WriteHeader(http.StatusAccepted)
	writeJSON(w, map[string]any{"ok": true, "started": true})
}

// handleLSPRecommendationsReset turns language-server recommendations back
// on for this agent.
func (s *Server) handleLSPRecommendationsReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	ctl, ok := s.lspControlFor(r, in.SessionID)
	if !ok {
		http.Error(w, "language servers are not available", http.StatusServiceUnavailable)
		return
	}
	if err := ctl.ResetRecommendations(); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// handleLSPRecommendationDecision applies the user's answer to one
// recommendation. POST /api/v1/lsp/recommendations/:id/decision with
// {"choice": "enable", "session_id": "…"}. The web card's answer and the
// terminal modal's run the same control plane.
func (s *Server) handleLSPRecommendationDecision(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Choice    string `json:"choice"`
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid choice", http.StatusBadRequest)
		return
	}
	choice := event.LSPRecommendationChoice(strings.TrimSpace(in.Choice))
	if !choice.Valid() {
		http.Error(w, "invalid choice", http.StatusBadRequest)
		return
	}
	ctl, ok := s.lspControlFor(r, in.SessionID)
	if !ok {
		http.Error(w, "language servers are not available", http.StatusServiceUnavailable)
		return
	}
	if err := ctl.DecideRecommendation(pathParam(r, "id"), choice); err != nil {
		if errors.Is(err, tool.ErrUnknownLSPRecommendation) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// lspServerActionInput decodes the shared {"id", "session_id"} body and
// resolves the control plane, answering the request itself on refusal.
func (s *Server) lspServerActionInput(w http.ResponseWriter, r *http.Request) (string, tool.CodeIntelControl, bool) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return "", nil, false
	}
	var in struct {
		ID        string `json:"id"`
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return "", nil, false
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return "", nil, false
	}
	ctl, ok := s.lspControlFor(r, in.SessionID)
	if !ok {
		http.Error(w, "language servers are not available", http.StatusServiceUnavailable)
		return "", nil, false
	}
	return id, ctl, true
}

// handleProjectLSPPreview resolves the project-level language-server view for
// a project without a session: which entries the project file declares, which
// await confirmation, which were allowed or denied, and why anything was
// ignored. The web project page uses it so the confirmation entry can stand
// on its own; the data comes from pkg/process because the gateway does not
// import the lsp runtime.
func (s *Server) handleProjectLSPPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	p, err := store.Get(r.Context(), pathParam(r, "id"))
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	launch, err := process.ProjectLaunchContext(s.Home, p)
	if err != nil {
		http.Error(w, "project could not be resolved", http.StatusBadRequest)
		return
	}
	workspace := ""
	if s.Runner != nil {
		workspace = s.Runner.WorkspaceRoot
	}
	trusted, pending, allowed, denied, notes := process.InspectProjectLSP(workspace, launch)
	q := readListQuery(r)
	if !q.Paged {
		rows := make([]map[string]string, 0, len(pending))
		for _, item := range pending {
			rows = append(rows, map[string]string{"id": item.ID, "summary": item.Summary})
		}
		writeJSON(w, map[string]any{
			"trusted": trusted,
			"pending": rows,
			"allowed": allowed,
			"denied":  denied,
			"notes":   notes,
			// The project page's "always allow" switch reads the same answer
			// both paged and unpaged, so the toolbar toggle never guesses.
			"auto_allow": process.ProjectServersAutoAllowed(workspace, launch),
		})
		return
	}
	// The table is one list of entries: the ones awaiting confirmation first,
	// then the allowed ones, then the denied ones — each group in the order its
	// own reader gives. Only a pending entry carries a summary: the consent store
	// records the others by id alone. Every row carries the entry's current
	// fingerprint from one shared read, so the per-row decision the page sends
	// back can be bound to exactly the entry that was shown (all three groups
	// from the same map keeps the wording consistent).
	fps := process.ProjectLSPFingerprints(workspace, launch)
	type lspRow struct {
		ID          string `json:"id"`
		Summary     string `json:"summary"`
		Status      string `json:"status"`
		Fingerprint string `json:"fingerprint"`
	}
	all := make([]lspRow, 0, len(pending)+len(allowed)+len(denied))
	for _, item := range pending {
		all = append(all, lspRow{ID: item.ID, Summary: item.Summary, Status: lspStatusPending, Fingerprint: fps[item.ID]})
	}
	for _, id := range allowed {
		all = append(all, lspRow{ID: id, Status: lspStatusAllowed, Fingerprint: fps[id]})
	}
	for _, id := range denied {
		all = append(all, lspRow{ID: id, Status: lspStatusDenied, Fingerprint: fps[id]})
	}
	needle := strings.ToLower(q.Q)
	matched := make([]lspRow, 0, len(all))
	for _, row := range all {
		if q.Q != "" &&
			!strings.Contains(strings.ToLower(row.ID), needle) &&
			!strings.Contains(strings.ToLower(row.Summary), needle) {
			continue
		}
		matched = append(matched, row)
	}
	page, servedPage := pageOf(matched, q)
	writeListPage(w, "rows", page, len(matched), servedPage, q, map[string]any{
		"trusted":    trusted,
		"notes":      notes,
		"auto_allow": process.ProjectServersAutoAllowed(workspace, launch),
	})
}

// The three decisions a project's language-server entry can be in, as the web
// table words them.
const (
	lspStatusPending = "pending"
	lspStatusAllowed = "allowed"
	lspStatusDenied  = "denied"
)

// handleProjectLSPConsent is the web confirmation entry for project-level
// language servers. Body: {"allow": [...], "decide": [...], "fingerprints":
// [{name, fingerprint}]}. decide names the entries the request decides —
// allow the ones also in allow, deny the rest — and is what the project
// page's per-row buttons send, so a row decides only itself and a denied
// entry is allowed again by deciding it once more. fingerprints carries what
// the page showed for each decided entry; any entry that no longer matches
// it fails the whole request with 409 and records nothing. Without decide
// the call is the startup prompt's batch answer: every pending entry not in
// allow is recorded as denied.
func (s *Server) handleProjectLSPConsent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return
	}
	p, err := store.Get(r.Context(), pathParam(r, "id"))
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	var body struct {
		Allow []string `json:"allow"`
		// Decide names the entries this request is a decision for. Absent
		// means the caller speaks for the whole batch, the way the startup
		// prompt does: everything not allowed is recorded as denied. An
		// empty list decides nothing.
		Decide *[]string `json:"decide"`
		// Fingerprints carries the per-entry fingerprints the page showed
		// (keyed by id in Name), and is required whenever decide is present:
		// the decision is recorded only against entries that still match
		// them.
		Fingerprints []consentFingerprint `json:"fingerprints"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	launch, err := process.ProjectLaunchContext(s.Home, p)
	if err != nil {
		http.Error(w, "project could not be resolved", http.StatusBadRequest)
		return
	}
	workspace := ""
	if s.Runner != nil {
		workspace = s.Runner.WorkspaceRoot
	}
	if body.Decide != nil {
		fps, missing, ok := consentFingerprintMap(*body.Decide, body.Fingerprints)
		if !ok {
			http.Error(w, fmt.Sprintf("fingerprint required for %q", missing), http.StatusBadRequest)
			return
		}
		err = process.DecideProjectLSPConsentsFor(workspace, launch, *body.Decide, body.Allow, fps)
	} else {
		err = process.DecideProjectLSPConsents(workspace, launch, body.Allow)
	}
	if err != nil {
		var stale interface{ StaleNames() []string }
		if errors.As(err, &stale) {
			writeStaleConsent(w, stale)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// A consent changes what a project's sessions would load, so the pooled
	// runners for it are rebuilt rather than reused.
	if s.Env != nil {
		if pool := s.Env.RunnerPool(); pool != nil {
			pool.RebindAgent(s.Runner.AgentName)
		}
	}
	writeJSON(w, map[string]any{"ok": true, "allowed": body.Allow})
}
