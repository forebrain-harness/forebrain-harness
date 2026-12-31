package agentws

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// HTTP fs endpoint relative paths under FSPrefix(). Both Java calls carry a
// Bearer token header; neither is mounted anonymously.
const (
	fsUploadRel   = "/api/workspace/fs/upload"
	fsDownloadRel = "/api/workspace/fs/download"
)

// uploadByteLimit defaults to the 1 GiB contract cap (plans/048:179-189);
// a var so boundary tests exercise streaming without 1 GiB allocations.
var uploadByteLimit int64 = MaxUploadBytes

func fsError(reason, msg string, extra map[string]any) *ErrorBody {
	d := map[string]any{"type": "workspace_fs"}
	if reason != "" {
		d["reason"] = reason
	}
	for k, v := range extra {
		d[k] = v
	}
	return Errf(CodeInvalidRequest, msg, d)
}

func fsIOError(msg string) *ErrorBody {
	return Errf(CodeUnavailable, msg, nil)
}

// resolveFSPath resolves rel inside root (workspace-relative, "." is root)
// with both lexical containment and deepest-existing-ancestor realpath
// (EvalSymlinks) containment, returning the canonical target path and its
// workspace-relative slash form. Symlinks escaping root and ".." escapes are
// both refused with reason outside_workspace.
func resolveFSPath(root, rel string) (target, relSlash string, rpcErr *ErrorBody) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", "", fsIOError("agent workspace root unavailable")
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", "", fsIOError("invalid workspace root")
	}
	rootReal := rootAbs
	if r, e := filepath.EvalSymlinks(rootAbs); e == nil {
		rootReal = r
	}
	p := strings.TrimSpace(rel)
	if p == "" {
		p = "."
	}
	candidate := p
	if !filepath.IsAbs(p) {
		candidate = filepath.Join(rootAbs, filepath.FromSlash(p))
	} else {
		candidate = filepath.Clean(p)
	}
	if !pathInsideRoot(rootAbs, candidate) && !pathInsideRoot(rootReal, candidate) {
		return "", "", fsError(ReasonOutsideWorkspace, "path is outside the workspace", map[string]any{"path": rel})
	}
	resolved, err := evalExistingWithSuffix(candidate)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return "", "", fsError(ReasonOutsideWorkspace, "symlink loop in workspace path", map[string]any{"path": rel})
		}
		return "", "", fsIOError("failed to resolve workspace path")
	}
	if !pathInsideRoot(rootReal, resolved) {
		return "", "", fsError(ReasonOutsideWorkspace, "path resolves outside the workspace", map[string]any{"path": rel})
	}
	r, rerr := filepath.Rel(rootReal, resolved)
	if rerr != nil {
		return "", "", fsIOError("failed to compute workspace-relative path")
	}
	return resolved, filepath.ToSlash(r), nil
}

func pathInsideRoot(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func evalExistingWithSuffix(candidate string) (string, error) {
	cur := candidate
	var suffix []string
	for {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			out := real
			for i := len(suffix) - 1; i >= 0; i-- {
				out = filepath.Join(out, suffix[i])
			}
			return out, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
	}
}

// fsPrepare checks agentId existence after DB config sync and resolves the
// tenant's workspace root.
func (h *Handler) fsPrepare(agentID string) (string, *ErrorBody) {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return "", fsError("", "agentId is required", nil)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := h.syncConfig(ctx); err != nil {
		return "", fsIOError("config sync failed: " + err.Error())
	}
	if !h.agentExists(agentID) {
		// Exact fs signature Java's isAgentMissingSignature matches
		// (`agent "<id>" not found`) so it rebuilds agent and retries once.
		return "", Errf(CodeInvalidRequest, "agent \""+agentID+"\" not found", nil)
	}
	ws := strings.TrimSpace(h.tenantWorkspace(agentID))
	if ws == "" {
		return "", fsIOError("agent workspace unavailable")
	}
	if err := os.MkdirAll(ws, 0o755); err != nil {
		return "", fsIOError("agent workspace not creatable")
	}
	return ws, nil
}

func fsDispatch(h *Handler, method string, rawParams json.RawMessage) (any, *ErrorBody) {
	switch method {
	case "workspace.fs.ls":
		var p struct {
			AgentID    string `json:"agentId"`
			Path       string `json:"path"`
			HideHidden bool   `json:"hideHidden"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, Errf(CodeInvalidRequest, "invalid ls params", nil)
		}
		ws, perr := h.fsPrepare(p.AgentID)
		if perr != nil {
			return nil, perr
		}
		target, rel, perr := resolveFSPath(ws, p.Path)
		if perr != nil {
			return nil, perr
		}
		entries, err := os.ReadDir(target)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, fsError(ReasonNotFound, "workspace path not found", map[string]any{"path": p.Path})
			}
			return nil, fsIOError("failed to list workspace directory")
		}
		stRoot, serr := os.Stat(target)
		if serr != nil || !stRoot.IsDir() {
			return nil, fsIOError("workspace path is not a directory")
		}
		type fileRow struct {
			Name  string `json:"name"`
			IsDir bool   `json:"isDir"`
			Size  int64  `json:"size"`
			Mtime int64  `json:"mtime"`
		}
		rows := make([]fileRow, 0, len(entries))
		for _, e := range entries {
			if p.HideHidden && strings.HasPrefix(e.Name(), ".") {
				continue
			}
			row := fileRow{Name: e.Name(), IsDir: e.IsDir()}
			if info, ierr := os.Stat(filepath.Join(target, e.Name())); ierr == nil {
				if !info.IsDir() {
					row.Size = info.Size()
				}
				row.Mtime = info.ModTime().UnixMilli()
			}
			rows = append(rows, row)
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
		return map[string]any{"path": rel, "files": rows}, nil

	case "workspace.fs.mkdir":
		var p struct {
			AgentID string `json:"agentId"`
			Path    string `json:"path"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, Errf(CodeInvalidRequest, "invalid mkdir params", nil)
		}
		ws, perr := h.fsPrepare(p.AgentID)
		if perr != nil {
			return nil, perr
		}
		target, rel, perr := resolveFSPath(ws, p.Path)
		if perr != nil {
			return nil, perr
		}
		if st, err := os.Stat(target); err == nil {
			if st.IsDir() {
				return map[string]any{"path": rel, "message": "directory already exists"}, nil
			}
			return nil, fsError(ReasonAlreadyExists, "workspace path is an existing file", map[string]any{"path": p.Path})
		}
		if err := os.MkdirAll(target, 0o755); err != nil {
			return nil, fsIOError("failed to create workspace directory")
		}
		return map[string]any{"path": rel, "message": "created"}, nil

	case "workspace.fs.rmdir":
		var p struct {
			AgentID string `json:"agentId"`
			Path    string `json:"path"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, Errf(CodeInvalidRequest, "invalid rmdir params", nil)
		}
		ws, perr := h.fsPrepare(p.AgentID)
		if perr != nil {
			return nil, perr
		}
		target, rel, perr := resolveFSPath(ws, p.Path)
		if perr != nil {
			return nil, perr
		}
		st, err := os.Lstat(target)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, fsError(ReasonNotFound, "workspace directory not found", map[string]any{"path": p.Path})
			}
			return nil, fsIOError("failed to remove workspace directory")
		}
		if !st.IsDir() {
			return nil, fsIOError("workspace path is not a directory")
		}
		if err := os.Remove(target); err != nil {
			if os.IsNotExist(err) {
				return nil, fsError(ReasonNotFound, "workspace directory not found", map[string]any{"path": p.Path})
			}
			return nil, fsIOError("failed to remove workspace directory")
		}
		return map[string]any{"path": rel, "message": "removed"}, nil

	case "workspace.fs.rmfile":
		var p struct {
			AgentID string `json:"agentId"`
			Path    string `json:"path"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, Errf(CodeInvalidRequest, "invalid rmfile params", nil)
		}
		ws, perr := h.fsPrepare(p.AgentID)
		if perr != nil {
			return nil, perr
		}
		target, rel, perr := resolveFSPath(ws, p.Path)
		if perr != nil {
			return nil, perr
		}
		st, err := os.Lstat(target)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, fsError(ReasonNotFound, "workspace file not found", map[string]any{"path": p.Path})
			}
			return nil, fsIOError("failed to remove workspace file")
		}
		if st.IsDir() {
			return nil, fsIOError("workspace path is a directory")
		}
		if err := os.Remove(target); err != nil {
			return nil, fsIOError("failed to remove workspace file")
		}
		return map[string]any{"path": rel, "message": "removed"}, nil

	case "workspace.fs.mv", "workspace.fs.cp":
		var p struct {
			AgentID string `json:"agentId"`
			From    string `json:"from"`
			To      string `json:"to"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, Errf(CodeInvalidRequest, "invalid move/copy params", nil)
		}
		ws, perr := h.fsPrepare(p.AgentID)
		if perr != nil {
			return nil, perr
		}
		from, _, perr := resolveFSPath(ws, p.From)
		if perr != nil {
			return nil, perr
		}
		to, relTo, perr := resolveFSPath(ws, p.To)
		if perr != nil {
			return nil, perr
		}
		if _, err := os.Stat(from); err != nil {
			if os.IsNotExist(err) {
				return nil, fsError(ReasonNotFound, "workspace source not found", map[string]any{"path": p.From})
			}
			return nil, fsIOError("workspace source not readable")
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return nil, fsIOError("failed to create destination directory")
		}
		if method == "workspace.fs.mv" {
			if err := os.Rename(from, to); err != nil {
				return nil, fsIOError("failed to move workspace path")
			}
			return map[string]any{"path": relTo, "message": "moved"}, nil
		}
		if err := copyFSPath(from, to); err != nil {
			return nil, fsIOError("failed to copy workspace path")
		}
		return map[string]any{"path": relTo, "message": "copied"}, nil

	case "workspace.fs.rename":
		var p struct {
			AgentID string `json:"agentId"`
			Path    string `json:"path"`
			NewName string `json:"newName"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, Errf(CodeInvalidRequest, "invalid rename params", nil)
		}
		if p.NewName == "" || strings.ContainsAny(p.NewName, "/\\") || p.NewName == "." || p.NewName == ".." {
			return nil, fsError(ReasonOutsideWorkspace, "newName must be a file name", map[string]any{"path": p.Path})
		}
		ws, perr := h.fsPrepare(p.AgentID)
		if perr != nil {
			return nil, perr
		}
		target, relSrc, perr := resolveFSPath(ws, p.Path)
		if perr != nil {
			return nil, perr
		}
		if relSrc == "." {
			return nil, fsError(ReasonOutsideWorkspace, "cannot rename workspace root", nil)
		}
		if _, err := os.Stat(target); err != nil {
			if os.IsNotExist(err) {
				return nil, fsError(ReasonNotFound, "workspace path not found", map[string]any{"path": p.Path})
			}
			return nil, fsIOError("workspace path not readable")
		}
		to := filepath.Join(filepath.Dir(target), p.NewName)
		if err := os.Rename(target, to); err != nil {
			return nil, fsIOError("failed to rename workspace path")
		}
		relTo := filepath.ToSlash(filepath.Join(filepath.Dir(relSrc), p.NewName))
		return map[string]any{"path": relTo, "message": "renamed"}, nil

	default:
		return nil, Errf(CodeInvalidRequest, "unsupported workspace.fs method: "+method, nil)
	}
}

func copyFSPath(src, dst string) error {
	st, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		link, err := os.Readlink(src)
		if err != nil {
			return err
		}
		_ = os.Remove(dst)
		return os.Symlink(link, dst)
	}
	if st.IsDir() {
		if err := os.MkdirAll(dst, st.Mode().Perm()); err != nil {
			return err
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := copyFSPath(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
				return err
			}
		}
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, st.Mode().Perm())
	if err != nil {
		return err
	}
	_, cpErr := io.Copy(out, in)
	clErr := out.Close()
	if cpErr != nil {
		return cpErr
	}
	return clErr
}

// ---- HTTP upload / download handlers ----

func (h *Handler) authorizedHTTPToken(r *http.Request) bool {
	if h == nil || h.Config == nil {
		return false
	}
	cfg := h.Config()
	if cfg == nil {
		return false
	}
	expected := strings.TrimSpace(cfg.Gateway.Auth.Token)
	if expected == "" {
		return false
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	token := ""
	if len(auth) >= 7 && strings.EqualFold(auth[:7], "bearer ") {
		token = strings.TrimSpace(auth[7:])
	}
	if len(token) != len(expected) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(expected)) == 1
}

func writeFSHTTPErr(w http.ResponseWriter, status int, rpcErr *ErrorBody) {
	if rpcErr == nil {
		rpcErr = Errf(CodeInvalidRequest, "request failed", nil)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": rpcErr})
}

// ServeUpload handles POST {prefix}/api/workspace/fs/upload?agentId=&path=.
// Streams body into a temp file in the destination directory and atomically
// renames into place on the same directory (NAS single-writer guarantee);
// never buffers the whole body as a string and never uses cross-directory
// rename or a process-local cross-replica lock.
func (h *Handler) ServeUpload(w http.ResponseWriter, r *http.Request) {
	if !h.Enabled() {
		http.NotFound(w, r)
		return
	}
	if !h.authorizedHTTPToken(r) {
		writeFSHTTPErr(w, http.StatusUnauthorized, Errf(CodeForbidden, "unauthorized", nil))
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeFSHTTPErr(w, http.StatusMethodNotAllowed, Errf(CodeInvalidRequest, "POST required", nil))
		return
	}
	agentID := r.URL.Query().Get("agentId")
	relPath := r.URL.Query().Get("path")
	ws, perr := h.fsPrepare(agentID)
	if perr != nil {
		writeFSHTTPErr(w, http.StatusBadRequest, perr)
		return
	}
	target, rel, perr := resolveFSPath(ws, relPath)
	if perr != nil {
		status := http.StatusBadRequest
		writeFSHTTPErr(w, status, perr)
		return
	}
	if st, err := os.Stat(target); err == nil && st.IsDir() {
		writeFSHTTPErr(w, http.StatusBadRequest, fsError(ReasonInvalidContent, "destination path is a directory", map[string]any{"path": rel}))
		return
	}
	if r.ContentLength > uploadByteLimit {
		writeFSHTTPErr(w, http.StatusRequestEntityTooLarge, fsError(ReasonTooLarge, "upload exceeds 1GiB limit", map[string]any{"limit": uploadByteLimit}))
		return
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeFSHTTPErr(w, http.StatusInternalServerError, fsIOError("failed to create destination directory"))
		return
	}
	tmp, err := os.CreateTemp(dir, ".agentws-upload-*")
	if err != nil {
		writeFSHTTPErr(w, http.StatusInternalServerError, fsIOError("failed to create temporary upload file"))
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after successful rename
	_ = tmp.Chmod(0o644)

	body := http.MaxBytesReader(w, r.Body, uploadByteLimit)
	n, copyErr := io.Copy(tmp, body)
	closeErr := tmp.Close()
	if copyErr != nil {
		var mbe *http.MaxBytesError
		if errors.As(copyErr, &mbe) {
			writeFSHTTPErr(w, http.StatusRequestEntityTooLarge, fsError(ReasonTooLarge, "upload exceeds 1GiB limit", map[string]any{"limit": uploadByteLimit}))
		} else {
			writeFSHTTPErr(w, http.StatusInternalServerError, fsIOError("failed to write upload body"))
		}
		return
	}
	if closeErr != nil {
		writeFSHTTPErr(w, http.StatusInternalServerError, fsIOError("failed to finalize upload"))
		return
	}
	// Same-directory atomic rename (the single-writer commit point on NAS).
	if err := os.Rename(tmpName, target); err != nil {
		writeFSHTTPErr(w, http.StatusInternalServerError, fsIOError("failed to place uploaded file"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok": true,
		"payload": map[string]any{
			"destinationPath": rel,
			"size":            n,
		},
	})
}

// ServeDownload handles GET {prefix}/api/workspace/fs/download?agentId=&path=
// and streams raw bytes directly (no base64/WS envelope).
func (h *Handler) ServeDownload(w http.ResponseWriter, r *http.Request) {
	if !h.Enabled() {
		http.NotFound(w, r)
		return
	}
	if !h.authorizedHTTPToken(r) {
		writeFSHTTPErr(w, http.StatusUnauthorized, Errf(CodeForbidden, "unauthorized", nil))
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeFSHTTPErr(w, http.StatusMethodNotAllowed, Errf(CodeInvalidRequest, "GET required", nil))
		return
	}
	agentID := r.URL.Query().Get("agentId")
	relPath := r.URL.Query().Get("path")
	ws, perr := h.fsPrepare(agentID)
	if perr != nil {
		writeFSHTTPErr(w, http.StatusBadRequest, perr)
		return
	}
	target, _, perr := resolveFSPath(ws, relPath)
	if perr != nil {
		writeFSHTTPErr(w, http.StatusBadRequest, perr)
		return
	}
	st, err := os.Stat(target)
	if err != nil {
		if os.IsNotExist(err) {
			writeFSHTTPErr(w, http.StatusNotFound, fsError(ReasonNotFound, "workspace file not found", map[string]any{"path": relPath}))
		} else {
			writeFSHTTPErr(w, http.StatusInternalServerError, fsIOError("failed to stat download path"))
		}
		return
	}
	if !st.Mode().IsRegular() {
		writeFSHTTPErr(w, http.StatusBadRequest, fsError(ReasonInvalidContent, "path is not a regular file", nil))
		return
	}
	if st.Size() > uploadByteLimit {
		writeFSHTTPErr(w, http.StatusRequestEntityTooLarge, fsError(ReasonTooLarge, "file exceeds 1GiB limit", map[string]any{"limit": uploadByteLimit}))
		return
	}
	f, err := os.Open(target)
	if err != nil {
		writeFSHTTPErr(w, http.StatusInternalServerError, fsIOError("failed to open file"))
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

// IsWorkspaceFSMethod reports whether method is one of the workspace.fs RPCs.
func IsWorkspaceFSMethod(method string) bool {
	switch method {
	case "workspace.fs.ls", "workspace.fs.mkdir", "workspace.fs.rmdir", "workspace.fs.rmfile",
		"workspace.fs.mv", "workspace.fs.cp", "workspace.fs.rename":
		return true
	default:
		return false
	}
}

// HandleFSRequest is the exported entrypoint used by Handler.handleRequest.
func (h *Handler) HandleFSRequest(id json.RawMessage, c *Conn, method string, params json.RawMessage) {
	payload, rpcErr := fsDispatch(h, method, params)
	if rpcErr != nil {
		_ = c.SendError(id, rpcErr)
		return
	}
	_ = c.SendResponse(id, payload)
}
