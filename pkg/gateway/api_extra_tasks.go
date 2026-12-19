package gateway

import (
	"context"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// taskPageWindow reads the paging a task read was asked for. Anything
// nonsensical reads the first page, the contract every list endpoint follows.
func taskPageWindow(r *http.Request) (page, limit int) {
	page, limit = 1, 50
	query := r.URL.Query()
	if n, err := strconv.Atoi(strings.TrimSpace(query.Get("page"))); err == nil && n > 0 {
		page = n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(query.Get("limit"))); err == nil && n > 0 {
		limit = n
	}
	return page, limit
}

// taskRowMap is one task as the read endpoints publish it: what the task is,
// and the execution that speaks for it.
func (s *Server) taskRowMap(ctx context.Context, row state.TaskRow) map[string]any {
	out := map[string]any{
		"id":           row.ID,
		"project_id":   row.ProjectID,
		"title":        row.Title,
		"external_ref": row.ExternalRef,
		"origin":       row.Origin,
		"origin_ref":   row.OriginRef,
		"input_set":    row.InputSet,
		"created_at":   row.CreatedAt,
		"updated_at":   row.UpdatedAt,
		"latest": map[string]any{
			"seq":         row.Latest.Seq,
			"session_id":  row.Latest.SessionID,
			"status":      row.Latest.Status,
			"started_at":  row.Latest.StartedAt,
			"finished_at": row.Latest.FinishedAt,
			"error_code":  row.Latest.ErrorCode,
		},
		"executions": row.Executions,
		"artifacts":  s.countSessionArtifacts(ctx, row.Latest.SessionID),
	}
	return out
}

// countSessionArtifacts is how many deliverables one execution's conversation
// holds; a gateway without a session store counts none.
func (s *Server) countSessionArtifacts(ctx context.Context, sessionID string) int {
	if s == nil || s.Sessions == nil || strings.TrimSpace(sessionID) == "" {
		return 0
	}
	_, total, err := s.Sessions.ListArtifactsPage(ctx, sessionID, 1, 0)
	if err != nil {
		return 0
	}
	return total
}

// handleProjectTasksList draws one page of a batch project's tasks.
func (s *Server) handleProjectTasksList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "tasks unavailable", http.StatusServiceUnavailable)
		return
	}
	projectID := pathParam(r, "id")
	if _, err := store.Get(r.Context(), projectID); err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	page, limit := taskPageWindow(r)
	rows, total, err := store.ListTasksPage(r.Context(), projectID, state.ListTasksOptions{
		Search: strings.TrimSpace(r.URL.Query().Get("q")),
		Status: strings.TrimSpace(r.URL.Query().Get("status")),
	}, limit, (page-1)*limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		items = append(items, s.taskRowMap(r.Context(), row))
	}
	writeJSON(w, map[string]any{"items": items, "total": total})
}

// handleTaskOne draws one task with its execution history.
func (s *Server) handleTaskOne(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	store := s.projectStore()
	if store == nil {
		http.Error(w, "tasks unavailable", http.StatusServiceUnavailable)
		return
	}
	task, err := store.GetTask(r.Context(), pathParam(r, "task_id"))
	if err != nil {
		writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "task_not_found"})
		return
	}
	root := ""
	if project, pErr := store.Get(r.Context(), task.ProjectID); pErr == nil {
		root = project.Root
	}
	page, limit := taskPageWindow(r)
	executions, total, err := store.ListTaskExecutionsPage(r.Context(), task.ID, limit, (page-1)*limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	items := make([]map[string]any, 0, len(executions))
	for _, exec := range executions {
		rel := exec.Workspace
		if root != "" {
			if r, relErr := filepath.Rel(root, exec.Workspace); relErr == nil {
				rel = filepath.ToSlash(r)
			}
		}
		items = append(items, map[string]any{
			"seq":           exec.Seq,
			"session_id":    exec.SessionID,
			"status":        exec.Status,
			"workspace_rel": rel,
			"started_at":    exec.StartedAt,
			"finished_at":   exec.FinishedAt,
			"error_code":    exec.ErrorCode,
			"error_text":    exec.ErrorText,
			"artifacts":     s.countSessionArtifacts(r.Context(), exec.SessionID),
		})
	}
	writeJSON(w, map[string]any{
		"task": map[string]any{
			"id":           task.ID,
			"project_id":   task.ProjectID,
			"title":        task.Title,
			"external_ref": task.ExternalRef,
			"origin":       task.Origin,
			"origin_ref":   task.OriginRef,
			"input_set":    task.InputSet,
			"created_at":   task.CreatedAt,
			"updated_at":   task.UpdatedAt,
		},
		"executions": map[string]any{"items": items, "total": total},
	})
}
