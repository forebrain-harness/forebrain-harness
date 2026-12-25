package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

type gatewayMcpPKCE struct {
	ServerName   string
	CodeVerifier string
	ExpiresUnix  int64
}

// mcpPKCEStateCap caps how many pending authorizations the gateway keeps. Most
// of them are abandoned — the browser tab is closed, the user walks away — and
// an abandoned entry is never taken, so without a bound the table would grow
// for the life of the process. 128 is far more than the handful a person starts
// at once, so eviction never reaches a flow still waiting for its callback.
const mcpPKCEStateCap = 128

func (s *Server) mcpPKCEPut(state string, e gatewayMcpPKCE) {
	if s == nil {
		return
	}
	s.mcpOAuthPKCEMu.Lock()
	defer s.mcpOAuthPKCEMu.Unlock()
	if s.mcpOAuthPKCE == nil {
		s.mcpOAuthPKCE = make(map[string]gatewayMcpPKCE)
	}
	// A pending authorization expires (the flow allows 15 minutes); once it
	// has, no callback can complete it, so it is dropped before the new entry
	// goes in.
	now := time.Now().Unix()
	for k, v := range s.mcpOAuthPKCE {
		if v.ExpiresUnix > 0 && v.ExpiresUnix < now {
			delete(s.mcpOAuthPKCE, k)
		}
	}
	s.mcpOAuthPKCE[state] = e
	// Whatever outlived its expiry by a second still cannot exceed the cap:
	// the entry closest to expiring goes first.
	for len(s.mcpOAuthPKCE) > mcpPKCEStateCap {
		var oldest string
		var oldestAt int64
		first := true
		for k, v := range s.mcpOAuthPKCE {
			if first || v.ExpiresUnix < oldestAt {
				oldest, oldestAt, first = k, v.ExpiresUnix, false
			}
		}
		delete(s.mcpOAuthPKCE, oldest)
	}
}

func (s *Server) mcpPKCETake(state string) (gatewayMcpPKCE, bool) {
	if s == nil {
		return gatewayMcpPKCE{}, false
	}
	s.mcpOAuthPKCEMu.Lock()
	defer s.mcpOAuthPKCEMu.Unlock()
	if s.mcpOAuthPKCE == nil {
		return gatewayMcpPKCE{}, false
	}
	e, ok := s.mcpOAuthPKCE[state]
	if ok {
		delete(s.mcpOAuthPKCE, state)
	}
	return e, ok
}

// resolvedBaseMCPLayers answers with the layers the base runner used to freeze
// before it stopped hosting servers: the shared list plus this primary agent's
// own, resolved against no launch project. Nil lists mean "no config to read" —
// callers fall back to whatever they hold.
func (s *Server) resolvedBaseMCPLayers() (running, kept []appcfg.MCPServerConfig) {
	lc := s.liveCfg() // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
	if lc == nil || s.Runner == nil {
		return nil, nil
	}
	res := process.ResolveSessionMCP(s.Home, s.Runner.WorkspaceRoot, lc.Agents, s.Runner.AgentName, safety.ProjectContext{})
	return res.Servers, res.Disabled
}

func (s *Server) findMCPServerMerged(name string) (appcfg.MCPServerConfig, error) {
	if s == nil {
		return appcfg.MCPServerConfig{}, fmt.Errorf("nil server")
	}
	lc := s.liveCfg() // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
	if lc == nil {
		return appcfg.MCPServerConfig{}, fmt.Errorf("config unavailable")
	}
	nm := strings.TrimSpace(name)
	// A server the disable store kept out of this session can still be
	// authenticated for the next one.
	//
	// The base runner holds no MCP list any more: the entry is found by
	// resolving what a launch with no project resolves — the shared list plus
	// this primary agent's own, the very layers the base runner used to hold.
	// Servers and kept-out entries both answer, so a disabled entry can still
	// be authenticated ahead of the session that will load it.
	list := lc.Agents.Defaults.MCPServers
	if s.Runner != nil {
		servers, disabled := s.resolvedBaseMCPLayers()
		list = append(append([]appcfg.MCPServerConfig(nil), servers...), disabled...)
	}
	for _, srv := range list {
		if mcp.SameServerName(srv.Name, nm) {
			return mcp.MergeMCPServerOAuth(s.Home, srv), nil
		}
	}
	return appcfg.MCPServerConfig{}, fmt.Errorf("mcp server %q not found", name)
}

// handleMCPServersV1 reports the configured servers and, with them, what each
// one is doing right now.
//
// The runtime half answers a UI's question — "why are this server's tools
// missing" — and can only come from a Runner that actually started servers.
// The base runner hosts none, so a caller that names no session (or whose
// session rides the base runner) gets runtime_scope "none": a runner that
// could never have started anything reports nothing. A session that named a
// project runner reports the servers its own generation started, and the
// response says which of the two answered rather than leaving the client to
// guess.
func (s *Server) handleMCPServersV1(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s == nil {
		http.Error(w, "nil", http.StatusInternalServerError)
		return
	}
	persisted, err := s.persistedConfig(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	lc := &persisted
	// persistedConfig: management read (plan 217)
	var rows []map[string]any
	// The runtime source is the session's Runner when the caller named one
	// and it is not the base runner; anything else reports no runtime. A
	// session name that resolves to no worker (a channel session, a stale
	// id) or to the base runner is "none": its state would describe servers
	// that were never started.
	sessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))
	var runtimeRunner *run.Runner
	runtimeScope := "none"
	if sessionID != "" {
		if resolved := s.runnerFor(r.Context(), sessionID); resolved != nil && resolved != s.Runner {
			runtimeRunner = resolved
			runtimeScope = "session"
		}
	}
	var runtime *turn.MCPRuntimeView
	if runtimeRunner != nil {
		snapshot := runtimeRunner.MCPStartup().Snapshot()
		if len(snapshot.Servers) > 0 {
			runtime = &turn.MCPRuntimeView{
				Servers:    snapshot.Servers,
				Generation: snapshot.Generation,
				Pending:    snapshot.Pending,
			}
		}
	}
	// The rows are the /mcp inventory both surfaces share: the session's
	// frozen list and the servers its agent's disable store kept out of it.
	// Only a Server assembled without any Runner falls back to the config
	// file's list, with no runtime to report.
	rc := s.mcpRowsContext(lc, runtimeRunner)
	// ?scope=global|agent lists one configuration layer as a client edits it,
	// which is not the same question as "what is running": an entry a higher
	// layer shadows is still configured and still editable.
	if scope := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("scope"))); scope == appcfg.MCPServerScopeGlobal || scope == appcfg.MCPServerScopeAgent {
		s.handleMCPLayerList(w, r, lc, rc, scope)
		return
	}
	// ?view=agent is the menu bar's MCP page: the primary agent's own layer on
	// top of the shared one, the agent's rows first and a same-named shared
	// entry hidden behind it. It is neither "what is running" (that is this
	// listing) nor one layer alone (that is ?scope).
	if view := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("view"))); view == "agent" {
		s.handleMCPAgentView(w, r, lc, rc)
		return
	}
	configs := map[string]appcfg.MCPServerConfig{}
	if runtimeRunner != nil {
		for _, list := range [][]appcfg.MCPServerConfig{runtimeRunner.MCPServers, runtimeRunner.MCPDisabled} {
			for _, srv := range list {
				configs[strings.ToLower(strings.TrimSpace(srv.Name))] = srv
			}
		}
	} else {
		for _, srv := range lc.Agents.Defaults.MCPServers {
			configs[strings.ToLower(strings.TrimSpace(srv.Name))] = srv
		}
	}
	for _, group := range rc.inv.Groups {
		for i := range group.Entries {
			entry := group.Entries[i]
			srv := configs[strings.ToLower(entry.Name)]
			rows = append(rows, s.mcpServerRow(rc, srv, entry.Scope, entry.Source, entry.Running, &entry))
		}
	}
	projectBlock := map[string]any{}
	if runtimeRunner != nil {
		summary := runtimeRunner.MCPProjectStatus()
		if len(summary.OverriddenGlobal) > 0 || len(summary.NotApplied) > 0 || summary.PendingReload {
			projectBlock["project_root"] = summary.ProjectRoot
			projectBlock["pending_reload"] = summary.PendingReload
			if len(summary.OverriddenGlobal) > 0 {
				projectBlock["overridden_global"] = summary.OverriddenGlobal
			}
			if len(summary.NotApplied) > 0 {
				items := make([]map[string]string, 0, len(summary.NotApplied))
				for _, item := range summary.NotApplied {
					items = append(items, map[string]string{"name": item.Name, "reason": item.Reason})
				}
				projectBlock["not_applied"] = items
			}
		}
	}
	body := map[string]any{"servers": rows, "project": projectBlock}
	// Which Runner answered, so a client can tell a session\'s own servers from the
	// primary\'s rather than assuming either.
	body["runtime_scope"] = runtimeScope
	body["runtime_available"] = runtime != nil
	if runtime != nil {
		body["generation"] = runtime.Generation
		body["pending"] = runtime.Pending
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func (s *Server) handleMCPOAuthPKCEStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ServerName string `json:"server_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	srv, err := s.findMCPServerMerged(body.ServerName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	o := srv.OAuth
	if strings.TrimSpace(o.AuthorizationURL) == "" || strings.TrimSpace(o.TokenURL) == "" || strings.TrimSpace(o.ClientID) == "" || strings.TrimSpace(o.RedirectURL) == "" {
		http.Error(w, "server oauth missing authorization_url token_url client_id redirect_url", http.StatusBadRequest)
		return
	}
	verifier, err := mcp.PKCEVerifier()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	challenge := mcp.PKCEChallengeS256(verifier)
	state, err := mcp.PKCEVerifier()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.mcpPKCEPut(state, gatewayMcpPKCE{
		ServerName:   strings.TrimSpace(srv.Name),
		CodeVerifier: verifier,
		ExpiresUnix:  time.Now().Unix() + 900,
	})
	authURL, err := mcp.OAuthAuthorizeURL(o, state, challenge)
	if err != nil {
		_, _ = s.mcpPKCETake(state)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"server_name":        srv.Name,
		"state":              state,
		"authorize_url":      authURL,
		"expires_in_seconds": 900,
	})
}

func (s *Server) handleMCPOAuthPKCEFinish(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ServerName string `json:"server_name"`
		State      string `json:"state"`
		Code       string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ent, ok := s.mcpPKCETake(strings.TrimSpace(body.State))
	if !ok || time.Now().Unix() > ent.ExpiresUnix {
		http.Error(w, "invalid or expired state", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(ent.ServerName) != strings.TrimSpace(body.ServerName) {
		http.Error(w, "server_name mismatch", http.StatusBadRequest)
		return
	}
	srv, err := s.findMCPServerMerged(body.ServerName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	tok, err := mcp.ExchangeOAuthAuthCode(ctx, srv.OAuth, strings.TrimSpace(body.Code), ent.CodeVerifier)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	delta := appcfg.MCPOAuthConfig{
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		TokenType:    tok.TokenType,
	}
	if strings.TrimSpace(tok.RefreshToken) != "" {
		delta.Mode = "refresh"
	} else {
		delta.Mode = "static"
	}
	if err := mcp.SaveOAuthOverlayMerge(s.Home, mcp.OverlayProjectKey(srv), srv.Name, delta); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyRuntimeHook(r.Context(), tool.NotificationRequest{
		Key:     "mcp-connectivity",
		Message: "MCP OAuth completed for " + strings.TrimSpace(srv.Name),
		Title:   "MCP OAuth",
		Channel: "gateway",
	})
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "server_name": srv.Name})
}

// handleProjectMCPPreview resolves the project-level MCP view for a project
// without a session: which servers would load, which are pending consent, which
// higher-layer entries they override, and what each effective entry is. The web
// MCP view uses it so the confirmation entry can stand on its own, and each row
// carries the whole entry (secrets masked) so the same row can be opened in the
// edit modal.
func (s *Server) handleProjectMCPPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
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
	launch, err := process.ProjectLaunchContext(s.Home, p)
	if err != nil {
		http.Error(w, "project could not be resolved", http.StatusBadRequest)
		return
	}
	workspace := ""
	agents := appcfg.AgentsSection{}
	agentName := ""
	// This page lists what the configuration holds — the shared layer and the
	// agent's own — so it reads the persisted config every other management
	// read (handleMCPServersV1) uses. The runtime snapshot is composed once at
	// startup, so a layer written after it (the shared list or the agent's
	// servers, both written from this same page) never appears in it, and the
	// tab would list the project's entries alone.
	persisted, err := s.persistedConfig(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	agents = persisted.Agents
	if s.Runner != nil {
		workspace = s.Runner.WorkspaceRoot
		agentName = s.Runner.AgentName
	}
	res := process.ResolveSessionMCP(s.Home, workspace, agents, agentName, launch)
	servers := make([]map[string]any, 0, len(res.Servers))
	for _, srv := range res.Servers {
		servers = append(servers, mcpPreviewRow(srv))
	}
	notApplied := make([]map[string]string, 0, len(res.Summary.NotApplied))
	for _, item := range res.Summary.NotApplied {
		notApplied = append(notApplied, map[string]string{"name": item.Name, "reason": item.Reason})
	}
	pending := process.PendingProjectMCPConsents(workspace, launch)
	pendingRows := make([]map[string]string, 0, len(pending))
	for _, item := range pending {
		pendingRows = append(pendingRows, map[string]string{"name": item.Name, "summary": item.Summary})
	}
	// A declined entry does not load, but it is still on record and can be
	// allowed again, so the paged view lists it as a row of its own.
	declined := process.DeclinedProjectMCPConsents(workspace, launch)
	// The three notes above ride every answer: they say what the project's file
	// asks for and did not get, which is the same question whether or not the
	// caller is paging a table. not_applied repeats neither the pending nor the
	// declined entries: a paged answer lists those as rows, and the note under
	// the table says what the table cannot show.
	listed := make(map[string]struct{}, len(pending)+len(declined))
	for _, item := range pending {
		listed[strings.ToLower(strings.TrimSpace(item.Name))] = struct{}{}
	}
	for _, item := range declined {
		listed[strings.ToLower(strings.TrimSpace(item.Name))] = struct{}{}
	}
	unlisted := make([]map[string]string, 0, len(notApplied))
	for _, item := range notApplied {
		if _, ok := listed[strings.ToLower(strings.TrimSpace(item["name"]))]; ok {
			continue
		}
		unlisted = append(unlisted, item)
	}
	extra := map[string]any{
		"overridden_global": res.Summary.OverriddenGlobal,
		"not_applied":       unlisted,
		"pending_consent":   pendingRows,
		// The project page's "always allow" switch reads the same answer both
		// paged and unpaged, so the toolbar toggle never guesses.
		"auto_allow": process.ProjectServersAutoAllowed(workspace, launch),
	}
	if q := readListQuery(r); q.Paged {
		// A table's order is its own, and it follows the project entry's own
		// lifecycle: the entries this page still has to decide (the
		// unconfirmed ones first, so the decisions sit at the top), then the
		// ones it allowed, then the ones it turned down and can take back.
		// The unconfirmed and declined entries are rows here — the table is
		// where "允许 / 拒绝" is offered — while the unpaged answer keeps them
		// in pending_consent alone.
		rows := make([]map[string]any, 0, len(res.Servers)+len(pending)+len(declined))
		lc := s.liveCfg() // liveCfg: runtime snapshot (plan 217) — must not be persistedConfig
		// The live half of these rows is this project's own runner, never the
		// base one (it hosts no servers): a project with no live runner shows
		// rows with no runtime state, which the page renders as "not started".
		var projectRunner *run.Runner
		if s.Env != nil {
			if pool := s.Env.RunnerPool(); pool != nil {
				if r, ok := pool.LatestRunnerForProject(p.ID); ok {
					projectRunner = r
				}
			}
		}
		rc := s.mcpRowsContext(lc, projectRunner)
		source := turn.GlobalMCPSource(lc)
		for _, row := range mcpConsentPreviewRows(pending, launch, "pending") {
			rows = append(rows, row)
		}
		for _, srv := range res.Servers {
			if mcpServerScopeOf(srv) != appcfg.MCPServerScopeProject {
				continue
			}
			row := mcpPreviewRow(srv)
			row["allowed"] = true
			// The allowed rows carry their fingerprint for the same reason the
			// pending and declined ones do: a row-level allow/deny is only ever
			// recorded against the entry the operator was shown.
			row["fingerprint"] = mcp.ServerFingerprint(srv)
			rows = append(rows, row)
		}
		rows = append(rows, mcpConsentPreviewRows(declined, launch, "declined")...)
		for _, scope := range []string{appcfg.MCPServerScopeAgent, appcfg.MCPServerScopeGlobal} {
			for _, srv := range res.Servers {
				if mcpServerScopeOf(srv) != scope {
					continue
				}
				entry := mcpLayerEntry(rc, srv, scope)
				rows = append(rows, s.mcpServerRow(rc, srv, scope, source, entry != nil, entry))
			}
		}
		writeMCPRows(w, q, mcpLayerFilter(r.URL.Query().Get("source")), rows, extra)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"servers":           servers,
		"overridden_global": res.Summary.OverriddenGlobal,
		"not_applied":       notApplied,
		"pending_consent":   pendingRows,
		"auto_allow":        process.ProjectServersAutoAllowed(workspace, launch),
	})
}

// mcpPreviewRow renders one entry of a project view's effective list: the whole
// entry as a client edits it, plus the layer it resolved from. Being in this
// list means a session would load it.
func mcpPreviewRow(srv appcfg.MCPServerConfig) map[string]any {
	row := readMCPServerWrite(srv)
	row["scope"] = mcpServerScopeOf(srv)
	row["url_set"] = strings.TrimSpace(srv.URL) != ""
	row["running"] = true
	return row
}

// mcpConsentPreviewRows renders the project entries that are configured but
// not allowed, as table rows: the entry's own fields from the project's file
// (secrets masked, the same rendering every other row uses) and the one-line
// summary the confirmation prompt shows. flag names the state the rows are in
// — "pending" for an entry no one decided yet, "declined" for one that was
// turned down and can still be allowed. An entry the file no longer parses is
// still a row — it is listed by name, because something is asking to load it.
func mcpConsentPreviewRows(items []mcp.PendingProjectConsent, launch safety.ProjectContext, flag string) []map[string]any {
	entries, _ := mcp.LoadProjectMCPServers(strings.TrimSpace(launch.Project.Root))
	byName := make(map[string]appcfg.MCPServerConfig, len(entries))
	for _, srv := range entries {
		byName[strings.ToLower(strings.TrimSpace(srv.Name))] = srv
	}
	rows := make([]map[string]any, 0, len(items))
	for _, item := range items {
		srv, ok := byName[strings.ToLower(strings.TrimSpace(item.Name))]
		var row map[string]any
		if ok {
			row = mcpPreviewRow(srv)
		} else {
			row = map[string]any{"name": strings.TrimSpace(item.Name)}
		}
		// An entry read straight from the project's file carries no layer
		// stamp (the merge stamps what it resolves), and it is this project's
		// own entry either way.
		row["scope"] = appcfg.MCPServerScopeProject
		row[flag] = true
		row["running"] = false
		row["summary"] = item.Summary
		// The fingerprint the row was rendered from travels with the row, so
		// the per-entry decision the page sends back can be bound to exactly
		// this entry (see handleProjectMCPConsent).
		row["fingerprint"] = item.Fingerprint
		rows = append(rows, row)
	}
	return rows
}

// consentFingerprint is one {name, fingerprint} pair a per-entry consent
// request carries: the fingerprint of the entry exactly as the surface showed
// it.
type consentFingerprint struct {
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
}

// consentFingerprintMap normalises the pairs into the map the per-entry
// decide functions verify — keys lowercased and trimmed, the same
// normalisation the decided names go through. Every decided name must arrive
// with a non-empty fingerprint: a decision is only ever recorded for an entry
// the operator was shown. When one is missing, ok is false and missing names
// the first offender from decide. An empty decide needs no fingerprints.
func consentFingerprintMap(decide []string, pairs []consentFingerprint) (fps map[string]string, missing string, ok bool) {
	fps = make(map[string]string, len(pairs))
	for _, pair := range pairs {
		fps[strings.ToLower(strings.TrimSpace(pair.Name))] = strings.TrimSpace(pair.Fingerprint)
	}
	for _, name := range decide {
		if fps[strings.ToLower(strings.TrimSpace(name))] == "" {
			return nil, name, false
		}
	}
	return fps, "", true
}

// writeStaleConsent answers a per-entry decision whose entry is no longer
// what the operator was shown: nothing was recorded, and the surface is
// expected to reload its rows and ask again.
func writeStaleConsent(w http.ResponseWriter, stale interface{ StaleNames() []string }) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": "项目文件已变化，请核对后重新确认 / The project file changed; review and confirm again",
		"code":  "consent_stale",
		"stale": stale.StaleNames(),
	})
}

// handleProjectMCPConsent is the web confirmation entry for project-level MCP
// servers. Body: {"allow": [...], "decide": [...], "fingerprints": [{name,
// fingerprint}]}. decide names the entries the request decides — allow the
// ones also in allow, deny the rest — and is what the project page's per-row
// buttons send, so a row decides only itself and a declined entry is allowed
// again by deciding it once more. fingerprints carries what the page showed
// for each decided entry; any entry that no longer matches it fails the whole
// request with 409 and records nothing. Without decide the call is the
// startup prompt's batch answer: every pending entry not in allow is
// recorded as declined.
func (s *Server) handleProjectMCPConsent(w http.ResponseWriter, r *http.Request) {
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
		Allow []string `json:"allow"`
		// Decide names the entries this request is a decision for. Absent
		// means the caller speaks for the whole batch, the way the startup
		// prompt does: everything not allowed is recorded as declined. An
		// empty list decides nothing.
		Decide *[]string `json:"decide"`
		// Fingerprints carries the per-entry fingerprints the page showed,
		// and is required whenever decide is present: the decision is
		// recorded only against entries that still match them.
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
	// A table row decides its own entry, and a declined entry is allowed
	// again by deciding it once more; the startup prompt's batch semantics
	// stay behind the callers that send no decide.
	if body.Decide != nil {
		fps, missing, ok := consentFingerprintMap(*body.Decide, body.Fingerprints)
		if !ok {
			http.Error(w, fmt.Sprintf("fingerprint required for %q", missing), http.StatusBadRequest)
			return
		}
		err = process.DecideProjectMCPConsentsFor(workspace, launch, *body.Decide, body.Allow, fps)
	} else {
		err = process.DecideProjectMCPConsents(workspace, launch, body.Allow)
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
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "allowed": body.Allow})
}

// handleMCPServerDisableV1 marks a server disabled from the next session.
// POST /api/v1/mcp/servers/disable with {"name": "...", "session_id": "..."}.
func (s *Server) handleMCPServerDisableV1(w http.ResponseWriter, r *http.Request) {
	s.handleMCPServerToggle(w, r, true)
}

// handleMCPServerEnableV1 clears a server's disabled mark.
// POST /api/v1/mcp/servers/enable with {"name": "...", "session_id": "..."}.
func (s *Server) handleMCPServerEnableV1(w http.ResponseWriter, r *http.Request) {
	s.handleMCPServerToggle(w, r, false)
}

// handleMCPServerToggle runs the same Disable/Enable action as the terminal's
// /mcp panel, in the serving Runner's agent store. The user's YAML is never
// rewritten, so a project consent fingerprint cannot rotate, and the running
// session's servers and tool table do not move. A refusal (a required server,
// an unknown name) is reported with its own text.
func (s *Server) handleMCPServerToggle(w http.ResponseWriter, r *http.Request, disable bool) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Name      string `json:"name"`
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		http.Error(w, "name required", http.StatusBadRequest)
		return
	}
	runner := s.Runner
	if id := strings.TrimSpace(in.SessionID); id != "" {
		if resolved := s.runnerFor(r.Context(), id); resolved != nil {
			runner = resolved
		}
	}
	if runner == nil {
		http.Error(w, "no runner", http.StatusServiceUnavailable)
		return
	}
	// A session's toggle touches its own runner's frozen lists. The base
	// runner hosts no servers, so a session-less toggle validates names
	// against the resolved layers instead — the lists it used to freeze.
	running, kept := runner.MCPServers, runner.MCPDisabled
	if runner == s.Runner {
		if servers, disabled := s.resolvedBaseMCPLayers(); servers != nil || disabled != nil {
			running, kept = servers, disabled
		}
	}
	reply, err := turn.SetMCPServerDisabled(runner.WorkspaceRoot, running, kept, name, disable)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "reply": reply})
}

// projectServerChoice is one row of the session consent dialog's answer: the
// entry as the dialog showed it — an MCP server name or a language-server id,
// with the fingerprint it had — and whether it was left checked.
type projectServerChoice struct {
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
	Allow       bool   `json:"allow"`
}

// handleProjectServersPending is the one-screen confirmation the web session
// view opens: the project's undecided MCP and language-server entries in two
// groups, plus the project's "always allow" switch. A dialog that gets two
// empty groups has nothing to ask and stays closed.
func (s *Server) handleProjectServersPending(w http.ResponseWriter, r *http.Request) {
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
	mcpRows := make([]map[string]string, 0)
	for _, item := range process.PendingProjectMCPConsents(workspace, launch) {
		mcpRows = append(mcpRows, map[string]string{
			"name": item.Name, "detail": item.Detail, "fingerprint": item.Fingerprint,
		})
	}
	lspRows := make([]map[string]string, 0)
	for _, item := range process.PendingProjectLSPConsents(workspace, launch) {
		// The dialog names a language server by its id; it is the same name
		// the consent answer has to send back.
		lspRows = append(lspRows, map[string]string{
			"name": item.ID, "detail": item.Detail, "fingerprint": item.Fingerprint,
		})
	}
	writeJSON(w, map[string]any{
		"mcp":        mcpRows,
		"lsp":        lspRows,
		"auto_allow": process.ProjectServersAutoAllowed(workspace, launch),
	})
}

// handleProjectServersConsent records the session dialog's answer: every entry
// it lists is decided — checked means allow, unchecked means deny — and
// always_allow turns the project's switch on as well. Each choice carries the
// fingerprint the dialog showed, so a project file that moved under the
// operator is refused whole with 409 and nothing recorded; the surface reloads
// and asks again about what is still pending.
func (s *Server) handleProjectServersConsent(w http.ResponseWriter, r *http.Request) {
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
		MCP []projectServerChoice `json:"mcp"`
		LSP []projectServerChoice `json:"lsp"`
		// AlwaysAllow turns the project's "always allow" switch on once both
		// kinds of the same answer were recorded.
		AlwaysAllow bool `json:"always_allow"`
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
	if err := process.DecideProjectServers(workspace, launch, process.ProjectServersDecision{
		MCP:         projectServerChoices(body.MCP),
		LSP:         projectServerChoices(body.LSP),
		AlwaysAllow: body.AlwaysAllow,
	}); err != nil {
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
	writeJSON(w, map[string]any{"ok": true})
}

// handleProjectServersAutoAllow turns the project's "always allow" switch: the
// project page's toolbar toggle. On, undecided entries load without asking;
// off, new and changed entries ask again.
func (s *Server) handleProjectServersAutoAllow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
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
		On bool `json:"on"`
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
	if err := process.SetProjectServersAutoAllow(workspace, launch, body.On); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The switch changes what a project's sessions would load, so the pooled
	// runners for it are rebuilt rather than reused.
	if s.Env != nil {
		if pool := s.Env.RunnerPool(); pool != nil {
			pool.RebindAgent(s.Runner.AgentName)
		}
	}
	writeJSON(w, map[string]any{"ok": true, "on": body.On})
}

// projectServerChoices re-words one kind's rows into the process package's own
// choice type. A row without a name carries no entry to bind a decision to and
// is dropped by the process layer, not here.
func projectServerChoices(rows []projectServerChoice) []process.ProjectServerChoice {
	choices := make([]process.ProjectServerChoice, 0, len(rows))
	for _, row := range rows {
		choices = append(choices, process.ProjectServerChoice{
			Name:        row.Name,
			Fingerprint: row.Fingerprint,
			Allow:       row.Allow,
		})
	}
	return choices
}
