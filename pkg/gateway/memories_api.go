package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
)

type memoriesSettingsRequest struct {
	FeatureEnabled *bool  `json:"feature_enabled"`
	ThreadID       string `json:"thread_id"`
}

func (s *Server) handleMemoriesSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if s == nil || s.Env == nil || s.Env.SQL == nil {
			http.Error(w, "memory settings unavailable", http.StatusServiceUnavailable)
			return
		}
		// The answer reports what is stored — the same value a write answers
		// with — not the switch the running process still holds: the next
		// turn's configuration sync adopts a stored change.
		stored, err := s.persistedConfig(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeMemoriesSettings(w, memory.SettingsFromConfig(&stored))
	case http.MethodPost:
		if s == nil || s.Env == nil || s.Env.SQL == nil {
			http.Error(w, "memory settings unavailable", http.StatusServiceUnavailable)
			return
		}
		var req memoriesSettingsRequest
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var trailing any
		if err := decoder.Decode(&trailing); err != io.EOF {
			http.Error(w, "trailing JSON content", http.StatusBadRequest)
			return
		}
		// A conversation's mode is the switch's value, so a request naming a
		// conversation carries the switch it means to store: without it there
		// is nothing to derive, and answering "saved" would be a lie.
		threadID := strings.TrimSpace(req.ThreadID)
		if threadID != "" && req.FeatureEnabled == nil {
			http.Error(w, "feature_enabled is required when thread_id is given", http.StatusBadRequest)
			return
		}
		if threadID != "" && (s.MemoryStore == nil || s.MemoryStore.DB == nil) {
			http.Error(w, "memory settings unavailable", http.StatusServiceUnavailable)
			return
		}
		// The switch is stored in features.memories (plan 188 W10, one switch
		// since plan 205): the change lands on the next turn's configuration
		// sync; nothing reloads here. What the section held before is kept so
		// a refusal of the conversation half can put it back.
		var previous *bool
		if req.FeatureEnabled != nil {
			if err := s.withConfigSection(r.Context(), "features", func(cfg *appcfg.Root) error {
				if cfg.Features.Memories != nil {
					was := *cfg.Features.Memories
					previous = &was
				}
				value := *req.FeatureEnabled
				cfg.Features.Memories = &value
				return nil
			}); err != nil {
				failConfigSection(w, err)
				return
			}
		}
		if threadID != "" {
			mode := memory.ThreadMemoryDisabled
			if *req.FeatureEnabled {
				mode = memory.ThreadMemoryEnabled
			}
			if err := s.MemoryStore.SetThreadMemoryMode(r.Context(), threadID, mode); err != nil {
				// The switch and the conversation are written one after the
				// other, so a refused or failed conversation half puts the
				// switch back — but only while the switch still holds the
				// value this request stored: a concurrent save that already
				// landed a newer value keeps it. Putting it back runs on a
				// context the caller's cancellation cannot reach, so an
				// aborted request does not decide whether the switch goes
				// back.
				if restoreErr := s.withConfigSection(context.WithoutCancel(r.Context()), "features", func(cfg *appcfg.Root) error {
					if cfg.Features.Memories != nil && *cfg.Features.Memories == *req.FeatureEnabled {
						cfg.Features.Memories = previous
					}
					return nil
				}); restoreErr != nil {
					msg := fmt.Sprintf("%s; the memory switch could not be put back: %s", err.Error(), restoreErr.Error())
					http.Error(w, msg, http.StatusInternalServerError)
					return
				}
				http.Error(w, err.Error(), threadMemoryModeStatus(err))
				return
			}
		}
		// The answer reports what was stored, not what the running process
		// still holds: the next turn adopts it.
		stored, err := s.persistedConfig(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeMemoriesSettings(w, memory.SettingsFromConfig(&stored))
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

// threadMemoryModeStatus is the answer a refused conversation switch gets: a
// thread id no conversation answers to is not found, the batch rule is a
// conflict with what the conversation may do, and anything else is the server's
// own failure.
func threadMemoryModeStatus(err error) int {
	switch {
	case errors.Is(err, memory.ErrThreadNotFound):
		return http.StatusNotFound
	case errors.Is(err, memory.ErrBatchProjectUsesNoMemory):
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}

func writeMemoriesSettings(w http.ResponseWriter, settings memory.Settings) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"settings": settings})
}

// handleMemoriesReset is the one endpoint every memory clear goes through
// (decision D10). The request body names the scope: {"scope": "session"} (the
// default an empty body keeps answering) clears the named session's project
// scope, the session being named by the session_id query parameter or body
// field — a session reset that names no session is refused with a message
// saying which parameter is missing, never one that points at the wider "all"
// wipe. "all" wipes every scope of the calling primary agent, "global" clears
// the agent's cross-project memory, and "project" clears one registered
// project (project_id required). Store rows and files are cleared as a pair —
// either alone leaves the half-cleared state the other half remembers — so a
// failure of the file half after the store half landed is reported as exactly
// that.
func (s *Server) handleMemoriesReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s == nil || s.MemoryStore == nil || s.MemoryStore.DB == nil || s.Runner == nil {
		http.Error(w, "memory reset unavailable", http.StatusServiceUnavailable)
		return
	}
	roots, err := memory.ResolveRootsForAgent(strings.TrimSpace(s.Runner.StateRoot()))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var body struct {
		Scope     string `json:"scope"`
		ProjectID string `json:"project_id"`
		SessionID string `json:"session_id"`
	}
	// The body is measured, never cut in half: a body past this budget is
	// refused as too large instead of being read as a malformed document, and
	// an empty body keeps picking the default scope. One JSON document and
	// nothing after it, the rule the settings and memory-file endpoints keep.
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	var tooLarge *http.MaxBytesError
	if err := decoder.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "trailing JSON content", http.StatusBadRequest)
		return
	}
	scope := strings.TrimSpace(body.Scope)
	if scope == "" {
		scope = "session"
	}
	// cleanupFailure names the half-state honestly: the store rows are already
	// gone when the file half fails, and asking for the same reset again
	// converges, because both halves are idempotent.
	cleanupFailure := func(err error) error {
		return fmt.Errorf("memory store rows were reset but file cleanup failed: %w", err)
	}
	// clearScope clears one scope: its store rows first, its files second. The
	// two halves cannot share a transaction — the rows live in SQLite, the
	// files on disk — so the store goes first and a failure of the file half is
	// reported through cleanupFailure instead of as a bare I/O error.
	clearScope := func(target memory.Scope) error {
		if err := s.MemoryStore.ResetScope(r.Context(), target); err != nil {
			return err
		}
		if err := memory.Clear(roots.Scope(target)); err != nil {
			return cleanupFailure(err)
		}
		return nil
	}
	switch scope {
	case "session":
		// The session scope clears the memory of the conversation that asked,
		// which is its own project's scope. The gateway process has no launch
		// project of its own, so the key is resolved from the named session's
		// project (session_id, the gateway's usual caller-supplied parameter,
		// named in the query or in the body), never from the base runner.
		sid := strings.TrimSpace(r.URL.Query().Get("session_id"))
		if sid == "" {
			sid = strings.TrimSpace(body.SessionID)
		}
		if sid == "" {
			http.Error(w, "session memory reset requires session_id (query parameter or session_id body field)", http.StatusBadRequest)
			return
		}
		key := s.sessionProjectKey(r.Context(), sid)
		if key == "" {
			http.Error(w, "this session has no project memory scope to reset; specify scope=project with project_id or scope=global", http.StatusBadRequest)
			return
		}
		if err := clearScope(memory.Scope{Kind: memory.ScopeProject, Key: key}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	case "all":
		if err := s.MemoryStore.Reset(r.Context()); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if err := memory.Clear(roots.Scope(memory.GlobalScope())); err != nil {
			http.Error(w, cleanupFailure(err).Error(), http.StatusInternalServerError)
			return
		}
		scopes, err := roots.ListProjectScopes()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for _, projectScope := range scopes {
			if err := memory.Clear(roots.Scope(projectScope)); err != nil {
				http.Error(w, cleanupFailure(err).Error(), http.StatusInternalServerError)
				return
			}
		}
	case "global":
		if err := clearScope(memory.GlobalScope()); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	case "project":
		id := strings.TrimSpace(body.ProjectID)
		if id == "" {
			http.Error(w, "project_id required with scope=project", http.StatusBadRequest)
			return
		}
		store := s.projectStore()
		if store == nil {
			http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
			return
		}
		project, err := store.Get(r.Context(), id)
		if err != nil {
			http.Error(w, "project not found", http.StatusNotFound)
			return
		}
		target, ok := memory.ProjectScope(strings.TrimSpace(project.ProjectKey))
		if !ok {
			http.Error(w, "this project has no independent memory scope", http.StatusBadRequest)
			return
		}
		if err := clearScope(target); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	default:
		http.Error(w, "scope must be session, all, global or project", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "scope": scope})
}

func (s *Server) HandleMemoriesSlash(ctx context.Context, sessionID, channel string, args []string) (string, bool) {
	_ = ctx
	_ = sessionID
	_ = channel
	if len(args) != 0 {
		return "memories: usage /memories", true
	}
	return "Open memory settings to configure memory use and generation.", true
}

// The memory-file management endpoints: the paginated listing, single-file
// read/write, and batch delete the agent and project memory pages are built
// on. Clearing stays on POST /api/memories/reset (decision D10) — these
// endpoints never delete a whole scope.
//
// The file rules themselves — path containment, the editable-extension
// whitelist, the size ceilings, core-file protection, paging — live in
// pkg/memory's FileService, the one implementation every management surface
// shares. This layer only reads query parameters, resolves the scope, and
// writes the JSON.

// memoryFiles is the shared file service the endpoints run through. It is
// stateless: every call names its scope.
var memoryFiles memory.FileService

// memoriesScopeTarget is one resolved memory scope: the root every file
// operation is confined to, plus the scope the reset endpoints name it by.
type memoriesScopeTarget struct {
	Root  memory.Root
	Scope memory.Scope
	Label string
}

// fileScope is the target as the shared file service names it.
func (t memoriesScopeTarget) fileScope() memory.FileScope {
	return memory.FileScope{Root: t.Root, Name: t.Label}
}

// resolveMemoriesScope maps the scope query parameters onto one memory root
// of the active primary agent. scope=global is the agent's own cross-project
// memory; scope=project names a registered project, whose memory boundary is
// its project key — the same key the engine keys consolidation on.
func (s *Server) resolveMemoriesScope(w http.ResponseWriter, r *http.Request) (memoriesScopeTarget, bool) {
	if s == nil || s.Runner == nil {
		http.Error(w, "memory store unavailable", http.StatusServiceUnavailable)
		return memoriesScopeTarget{}, false
	}
	roots, err := memory.ResolveRootsForAgent(strings.TrimSpace(s.Runner.StateRoot()))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return memoriesScopeTarget{}, false
	}
	switch strings.TrimSpace(r.URL.Query().Get("scope")) {
	case "global":
		scope := memory.GlobalScope()
		return memoriesScopeTarget{Root: roots.Scope(scope), Scope: scope, Label: "global"}, true
	case "project":
		id := strings.TrimSpace(r.URL.Query().Get("project_id"))
		if id == "" {
			http.Error(w, "project_id required with scope=project", http.StatusBadRequest)
			return memoriesScopeTarget{}, false
		}
		store := s.projectStore()
		if store == nil {
			http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
			return memoriesScopeTarget{}, false
		}
		project, err := store.Get(r.Context(), id)
		if err != nil {
			http.Error(w, "project not found", http.StatusNotFound)
			return memoriesScopeTarget{}, false
		}
		scope, ok := memory.ProjectScope(strings.TrimSpace(project.ProjectKey))
		if !ok {
			http.Error(w, "this project has no independent memory scope", http.StatusBadRequest)
			return memoriesScopeTarget{}, false
		}
		return memoriesScopeTarget{Root: roots.Scope(scope), Scope: scope, Label: "project"}, true
	default:
		http.Error(w, "scope must be global or project", http.StatusBadRequest)
		return memoriesScopeTarget{}, false
	}
}

// memoryFilePreviewRunes is the served page's preview cut, shared with the
// other management surfaces through the file service.
var memoryFilePreviewRunes = memory.MemoryFilePreviewRunes

func (s *Server) handleMemoriesFilesList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	target, ok := s.resolveMemoriesScope(w, r)
	if !ok {
		return
	}
	q := readListQuery(r)
	// The file manager keeps its own page size defaults (a table of files
	// reads 20 at a time, never more than the service's page ceiling): its
	// callers have always been served a window, so it pages even without
	// "page".
	if r.URL.Query().Get("page_size") == "" {
		q.PageSize = 20
	}
	q.PageSize = min(q.PageSize, memory.MemoryListMaxPage)
	sortKey := q.Sort
	if sortKey != "created" {
		sortKey = "updated"
	}
	sortDesc := q.desc(true)
	page, err := memoryFiles.List(target.fileScope(), memory.FileListQuery{
		Q: q.Q, Page: q.Page, PageSize: q.PageSize, Sort: sortKey, Desc: sortDesc,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeListPage(w, "files", page.Files, page.Total, page.Page, q, nil)
}

func (s *Server) handleMemoriesFileRead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	target, ok := s.resolveMemoriesScope(w, r)
	if !ok {
		return
	}
	content, err := memoryFiles.Read(target.fileScope(), r.URL.Query().Get("path"))
	if err != nil {
		writeMemoryFileError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"path":    content.Path,
		"content": content.Content,
		"core":    content.Core,
	})
}

// writeMemoryFileError maps the file service's refusals onto the answers the
// endpoints have always given; anything else is I/O and reports verbatim.
func writeMemoryFileError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, memory.ErrMemoryFilePath):
		http.Error(w, "path must stay inside the memory root", http.StatusBadRequest)
	case errors.Is(err, memory.ErrMemoryFileNotFound):
		http.Error(w, "file not found", http.StatusNotFound)
	case errors.Is(err, memory.ErrMemoryFileNotRegular):
		http.Error(w, "not a regular file", http.StatusBadRequest)
	case errors.Is(err, memory.ErrMemoryFileTooLarge):
		http.Error(w, "file exceeds the 2 MiB read limit", http.StatusRequestEntityTooLarge)
	case errors.Is(err, memory.ErrMemoryFileWriteTooLarge):
		http.Error(w, "content exceeds the 2 MiB write limit", http.StatusRequestEntityTooLarge)
	case errors.Is(err, memory.ErrMemoryFileExtension):
		http.Error(w, "new memory files must be .md, .txt or .json", http.StatusBadRequest)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *Server) handleMemoriesFileWrite(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	target, ok := s.resolveMemoriesScope(w, r)
	if !ok {
		return
	}
	var body struct {
		Content string `json:"content"`
	}
	// The wire body is the JSON encoding of the content: an encoder that
	// escapes non-ASCII text spells a 3-byte rune as 6 ASCII bytes ("\u4e2d"),
	// and one that escapes ASCII too spends the same 6 bytes on a single byte,
	// so 6 wire bytes per content byte is the worst case. The wire budget is
	// the content ceiling at that ratio; the content ceiling itself is still
	// checked below, on the decoded length, with the answer it has always
	// given.
	limit := int64(6*memory.MemoryFileMaxBytes + (1 << 16))
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	var tooLarge *http.MaxBytesError
	if err := decoder.Decode(&body); err != nil {
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// One JSON document and nothing after it, the rule the settings endpoint
	// keeps: trailing content is refused instead of silently dropped.
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "trailing JSON content", http.StatusBadRequest)
		return
	}
	if len(body.Content) > memory.MemoryFileMaxBytes {
		http.Error(w, "content exceeds the 2 MiB write limit", http.StatusRequestEntityTooLarge)
		return
	}
	rel := strings.TrimSpace(r.URL.Query().Get("path"))
	if err := memoryFiles.Write(target.fileScope(), rel, []byte(body.Content)); err != nil {
		writeMemoryFileError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":   true,
		"path": filepath.ToSlash(filepath.Clean(rel)),
	})
}

func (s *Server) handleMemoriesFilesDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	target, ok := s.resolveMemoriesScope(w, r)
	if !ok {
		return
	}
	var body struct {
		Paths []string `json:"paths"`
	}
	// The body is a batch of paths, at most MemoryDeleteMaxPath of them
	// (refused below), and the wire JSON of a path can cost 6 bytes per byte,
	// so 64 KiB of wire is about 109 escaped runes for every path of a full
	// batch: the ceiling this handler has always read with, now enforced on
	// the reader so a body past it is answered as too large instead of as
	// truncated JSON.
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	var tooLarge *http.MaxBytesError
	if err := decoder.Decode(&body); err != nil {
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// One JSON document and nothing after it, the rule every write endpoint
	// keeps: trailing content is refused instead of silently dropped.
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "trailing JSON content", http.StatusBadRequest)
		return
	}
	if len(body.Paths) == 0 {
		http.Error(w, "paths required", http.StatusBadRequest)
		return
	}
	if len(body.Paths) > memory.MemoryDeleteMaxPath {
		http.Error(w, "at most 100 paths per delete", http.StatusBadRequest)
		return
	}
	type deleteResult struct {
		Path  string `json:"path"`
		OK    bool   `json:"ok"`
		Error string `json:"error,omitempty"`
	}
	results := make([]deleteResult, 0, len(body.Paths))
	deleted := 0
	for _, raw := range body.Paths {
		rel := strings.TrimSpace(raw)
		result := deleteResult{Path: rel, OK: false}
		if err := memoryFiles.Delete(target.fileScope(), rel); err != nil {
			switch {
			case errors.Is(err, memory.ErrMemoryFilePath):
				result.Error = "path must stay inside the memory root"
			case errors.Is(err, memory.ErrMemoryFileNotFound):
				result.Error = "file not found"
			case errors.Is(err, memory.ErrMemoryFileNotRegular):
				result.Error = "not a regular file"
			case errors.Is(err, memory.ErrMemoryFileCore):
				result.Error = "core memory files can be edited or cleared, not deleted"
			default:
				result.Error = err.Error()
			}
		} else {
			result.OK = true
			deleted++
		}
		results = append(results, result)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":      true,
		"deleted": deleted,
		"results": results,
	})
}
