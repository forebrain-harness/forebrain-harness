package gateway

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// workspaceFileMaxBytes is the largest text file the workbench's editor reads
// or writes. The editor is for text; anything larger is not something to open
// in a browser textarea, so the read refuses it rather than truncating.
const workspaceFileMaxBytes = 1 << 20

// errSkillDirManaged is the refusal a whole-skill-directory delete or rename
// meets on the file endpoints: a skill directory carries versions and a toggle
// state, so it is the skills list's to remove, not a tree row's.
var errSkillDirManaged = errors.New("删除技能请在技能列表里操作")

// handleWorkspaceFileRead answers GET /api/workspace/file: the text of one
// file inside the conversation's file view. The root is whatever filesRoot
// resolves (the session's project, or a workshop task's skills directory), and
// the path must stay inside it.
func (s *Server) handleWorkspaceFileRead(w http.ResponseWriter, r *http.Request) {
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
	root, full, err := s.resolveFilesPath(r.Context(), q.Get("session_id"), q.Get("project_id"), rel)
	if err != nil {
		writeWorkspacePathError(w, err)
		return
	}
	_ = root
	st, statErr := os.Lstat(full)
	if statErr != nil {
		http.Error(w, statErr.Error(), http.StatusNotFound)
		return
	}
	if st.IsDir() {
		http.Error(w, "not a file", http.StatusBadRequest)
		return
	}
	if st.Size() > workspaceFileMaxBytes {
		http.Error(w, "file exceeds the 1 MiB read limit", http.StatusRequestEntityTooLarge)
		return
	}
	raw, readErr := os.ReadFile(full)
	if readErr != nil {
		http.Error(w, readErr.Error(), http.StatusNotFound)
		return
	}
	writeJSON(w, map[string]any{"path": rel, "content": string(raw)})
}

// workspaceFileRawMaxBytes bounds the image the raw endpoint serves: the
// largest a single read_file image part may be (llm.DefaultMaxImageBytes) times
// two, the headroom the encoder keeps between a source image and its scaled
// form. A larger file is refused rather than streamed — a thumbnail is a
// preview, and the file's own summary in the transcript is the way to read it.
const workspaceFileRawMaxBytes = 2 * llm.DefaultMaxImageBytes

// handleWorkspaceFileRaw answers GET /api/workspace/file/raw: the bytes of one
// image, for a surface thumbnail. It is the pixel channel a surface uses — no
// event or JSON response ever carries base64 — and it serves only images, so it
// never becomes a general file dump.
//
// It serves images from TWO legitimate roots, because an image the model read
// can live in either: the conversation's file view (the project root) and the
// primary agent workspace (where tool output such as an MCP screenshot is
// written). Both are resolved through the single containment primitive
// tool.ResolveWithinRoots; the root that applies to a relative path is still
// the file view (relative paths join to it as everywhere else), and an absolute
// path — which is what a tool step records — is matched against both.
func (s *Server) handleWorkspaceFileRaw(w http.ResponseWriter, r *http.Request) {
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
	full, err := s.resolveRawImagePath(r.Context(), q.Get("session_id"), q.Get("project_id"), rel)
	if err != nil {
		writeWorkspacePathError(w, err)
		return
	}
	st, statErr := os.Lstat(full)
	if statErr != nil {
		http.Error(w, statErr.Error(), http.StatusNotFound)
		return
	}
	if st.IsDir() {
		http.Error(w, "not a file", http.StatusBadRequest)
		return
	}
	if st.Size() > workspaceFileRawMaxBytes {
		http.Error(w, "image exceeds the raw preview limit; read the file's summary in the transcript instead", http.StatusRequestEntityTooLarge)
		return
	}
	raw, readErr := os.ReadFile(full)
	if readErr != nil {
		http.Error(w, readErr.Error(), http.StatusNotFound)
		return
	}
	mime := llm.ImageMIMEType(full, raw)
	switch mime {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
	default:
		http.Error(w, "not an image", http.StatusUnsupportedMediaType)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "private, max-age=60")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

// resolveRawImagePath pins a thumbnail request to the image it names, which may
// live in the conversation's file view (the project root) or in the primary
// agent workspace (an MCP result or another tool artifact). Both roots are
// handed to tool.ResolveWithinRoots in ONE call, so containment is checked by
// the same primitive everywhere. A named session must be this agent's own
// before any root is named: a foreign session id is refused here rather than
// widening into the agent workspace.
//
// A relative path is joined to the file view root, exactly as the other file
// endpoints join it; a session with no file view at all (no project) has no
// root to join to and refuses a relative path, but still serves an absolute
// path — the shape a tool step records — from the agent workspace.
func (s *Server) resolveRawImagePath(ctx context.Context, sessionID, projectID, rel string) (string, error) {
	// A named session must be this agent's own before any root is resolved.
	// Every other file endpoint refuses a foreign session inside filesRoot;
	// this endpoint must refuse it too, not let the same errFilesNotFound
	// widen into the agent workspace the way a project-less session of our
	// own legitimately does.
	if sessionID = strings.TrimSpace(sessionID); sessionID != "" {
		owned, err := s.sessionOwned(ctx, sessionID)
		if err != nil {
			return "", err
		}
		if !owned {
			return "", errFilesNotFound
		}
	}
	var fileViewRoot string
	if root, err := s.filesRoot(ctx, sessionID, projectID); err == nil {
		fileViewRoot = strings.TrimSpace(root)
	} else if !errors.Is(err, errFilesNotFound) {
		return "", err
	}
	var roots []string
	for _, root := range []string{fileViewRoot, strings.TrimSpace(s.activeWorkspaceRoot())} {
		if root != "" {
			roots = append(roots, root)
		}
	}
	if len(roots) == 0 {
		return "", errFilesNotFound
	}
	target := filepath.FromSlash(rel)
	if !filepath.IsAbs(target) {
		if fileViewRoot == "" {
			return "", errFilesNotFound
		}
		target = filepath.Join(fileViewRoot, target)
	}
	return tool.ResolveWithinRoots(target, roots)
}

// handleWorkspaceFileWrite answers PUT /api/workspace/file: it writes a file
// (create=false, overwriting a save) or creates a new one (create=true, which
// refuses an existing path). A path inside a versioned skill's formal
// directory is redirected into that skill's draft first, so a tree edit never
// lands on the published copy. The parent directories of a new path are
// created under the root.
func (s *Server) handleWorkspaceFileWrite(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	rel := strings.TrimSpace(q.Get("path"))
	create := parseBoolQuery(r, "create")
	var body struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		Create  bool   `json:"create"`
	}
	// The wire body is the JSON encoding of the content: an encoder that
	// escapes non-ASCII text spells a 3-byte rune as 6 ASCII bytes ("\u4e2d"),
	// and one that escapes ASCII too spends the same 6 bytes on a single byte,
	// so 6 wire bytes per content byte is the worst case. The wire budget is
	// the content ceiling at that ratio; the content ceiling itself is still
	// checked below, on the decoded length, with the answer it has always
	// given.
	limit := int64(6*workspaceFileMaxBytes + (1 << 16))
	if err := decodeJSONBody(w, r, limit, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
	if trimmed := strings.TrimSpace(body.Path); trimmed != "" {
		rel = trimmed
	}
	if rel == "" {
		http.Error(w, "path required", http.StatusBadRequest)
		return
	}
	create = create || body.Create
	if len(body.Content) > workspaceFileMaxBytes {
		http.Error(w, "content exceeds the 1 MiB write limit", http.StatusRequestEntityTooLarge)
		return
	}
	if err := workspaceReservedSegment(rel); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	root, full, err := s.resolveFilesPath(r.Context(), q.Get("session_id"), q.Get("project_id"), rel)
	if err != nil {
		writeWorkspacePathError(w, err)
		return
	}
	if filepath.Clean(full) == filepath.Clean(root) {
		http.Error(w, "path names the root", http.StatusBadRequest)
		return
	}
	target, redirectErr := s.skillRedirect(root, full)
	if redirectErr != nil {
		writeWorkspacePathError(w, redirectErr)
		return
	}
	mode := os.FileMode(0o644)
	if info, statErr := os.Lstat(target); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			http.Error(w, "path is a symbolic link", http.StatusBadRequest)
			return
		}
		if create {
			http.Error(w, "file already exists", http.StatusConflict)
			return
		}
		if info.IsDir() {
			http.Error(w, "not a file", http.StatusBadRequest)
			return
		}
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(statErr) {
		http.Error(w, statErr.Error(), http.StatusInternalServerError)
		return
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := writeWorkspaceFileAtomic(target, []byte(body.Content), mode); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "path": rel})
}

// writeWorkspaceFileAtomic writes content to a temporary file beside target and
// renames it over target, so an overwrite never writes through a symlink (nor
// through a hard link's shared inode) and never leaves a half-written file.
func writeWorkspaceFileAtomic(target string, content []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(target), ".workspace-write-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, target)
}

// handleWorkspaceRename answers POST /api/workspace/rename: it renames a file
// or a directory within the file view, refusing an existing target, the root
// itself, a move of a directory into itself, and any whole skill directory.
func (s *Server) handleWorkspaceRename(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	var body struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := decodeJSONBody(w, r, jsonBodyLimitSmall, &body); err != nil {
		writeJSONBodyError(w, err, "")
		return
	}
	from := strings.TrimSpace(body.From)
	to := strings.TrimSpace(body.To)
	if from == "" || to == "" {
		http.Error(w, "from and to are required", http.StatusBadRequest)
		return
	}
	if err := workspaceReservedSegment(from); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := workspaceReservedSegment(to); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	root, fromFull, err := s.resolveFilesPath(r.Context(), q.Get("session_id"), q.Get("project_id"), from)
	if err != nil {
		writeWorkspacePathError(w, err)
		return
	}
	if filepath.Clean(fromFull) == filepath.Clean(root) {
		http.Error(w, "path names the root", http.StatusBadRequest)
		return
	}
	_, toFull, err := s.resolveFilesPath(r.Context(), q.Get("session_id"), q.Get("project_id"), to)
	if err != nil {
		writeWorkspacePathError(w, err)
		return
	}
	if filepath.Clean(toFull) == filepath.Clean(root) {
		http.Error(w, "path names the root", http.StatusBadRequest)
		return
	}
	fromTarget, err := s.skillRedirect(root, fromFull)
	if err != nil {
		writeWorkspacePathError(w, err)
		return
	}
	toTarget, err := s.skillRedirect(root, toFull)
	if err != nil {
		writeWorkspacePathError(w, err)
		return
	}
	// Moving a directory inside itself would detach the subtree.
	if fromTarget != toTarget && pathWithin(fromTarget, toTarget) {
		http.Error(w, "cannot move a directory into itself", http.StatusBadRequest)
		return
	}
	if _, statErr := os.Lstat(fromTarget); statErr != nil {
		http.Error(w, statErr.Error(), http.StatusNotFound)
		return
	}
	if _, statErr := os.Lstat(toTarget); statErr == nil {
		http.Error(w, "target already exists", http.StatusConflict)
		return
	} else if !os.IsNotExist(statErr) {
		http.Error(w, statErr.Error(), http.StatusInternalServerError)
		return
	}
	if err := os.MkdirAll(filepath.Dir(toTarget), 0o755); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := os.Rename(fromTarget, toTarget); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "path": to})
}

// handleWorkspaceEntryDelete answers DELETE /api/workspace/entry: it removes
// one file, or one directory and everything under it, inside the file view. It
// refuses the root itself and any whole skill directory.
func (s *Server) handleWorkspaceEntryDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	rel := strings.TrimSpace(q.Get("path"))
	if rel == "" {
		http.Error(w, "path required", http.StatusBadRequest)
		return
	}
	if err := workspaceReservedSegment(rel); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	root, full, err := s.resolveFilesPath(r.Context(), q.Get("session_id"), q.Get("project_id"), rel)
	if err != nil {
		writeWorkspacePathError(w, err)
		return
	}
	if filepath.Clean(full) == filepath.Clean(root) {
		http.Error(w, "path names the root", http.StatusBadRequest)
		return
	}
	target, redirectErr := s.skillRedirect(root, full)
	if redirectErr != nil {
		writeWorkspacePathError(w, redirectErr)
		return
	}
	if _, statErr := os.Lstat(target); statErr != nil {
		http.Error(w, statErr.Error(), http.StatusNotFound)
		return
	}
	if err := os.RemoveAll(target); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// workspaceReservedSegment refuses a path that names .git (or something inside
// it) or the version store .versions, before any root is resolved.
func workspaceReservedSegment(rel string) error {
	clean := strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/")
	for _, seg := range strings.Split(clean, "/") {
		if seg == ".git" {
			return errors.New("path is inside .git")
		}
		if seg == ".versions" {
			return errors.New("路径指向版本库，不能修改")
		}
	}
	return nil
}

// skillRedirect sends a write aimed at a versioned skill's formal directory
// into that skill's draft, through the same resolver the skill file endpoints
// use. An ordinary path (nobody's skill) is returned unchanged; a refusal
// (the version store, or the skill directory itself) is returned as-is.
func (s *Server) skillRedirect(root, abs string) (string, error) {
	roots := skill.VersionedSkillRoots(s.Home, s.activeWorkspaceRoot(), root)
	target, handled, err := skill.ResolveDraftTarget(roots, abs)
	if err != nil {
		return "", err
	}
	if !handled {
		return abs, nil
	}
	return target.Target, nil
}

// pathWithin reports whether child is at or under parent (both cleaned
// absolute paths).
func pathWithin(parent, child string) bool {
	parent = filepath.Clean(parent)
	child = filepath.Clean(child)
	if parent == child {
		return true
	}
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// writeWorkspacePathError maps a write endpoint's path/root failure onto a
// status: a path outside the root is a 400, the skill-scope refusals are 400s
// too, and everything else goes through writeFilesRootError.
func writeWorkspacePathError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, tool.ErrPathNotAllowed):
		http.Error(w, "path is outside the workspace", http.StatusBadRequest)
	case errors.Is(err, skill.ErrSkillDirDeletion):
		http.Error(w, errSkillDirManaged.Error(), http.StatusBadRequest)
	case errors.Is(err, skill.ErrVersionStoreReadOnly):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		writeFilesRootError(w, err)
	}
}

// inlineAttachmentTypes are the only types a page may be handed for display
// in place: the ones a browser draws without running anything. Every other
// type — whatever its stored media type claims — is a download, so an
// uploaded file can never execute as a page of the gateway's own origin.
var inlineAttachmentTypes = map[string]bool{
	"image/png":       true,
	"image/jpeg":      true,
	"image/gif":       true,
	"image/webp":      true,
	"application/pdf": true,
}

// attachmentContentType names the type a file is served as: its own bytes
// decide for the inline-able kinds (a PDF by its header, an image by its
// signature), the extension for the rest, and what nothing recognises is a
// plain octet stream.
func attachmentContentType(name string, head []byte) string {
	if len(head) >= 5 && string(head[:5]) == "%PDF-" {
		return "application/pdf"
	}
	if sniffed := http.DetectContentType(head); inlineAttachmentTypes[sniffed] {
		return sniffed
	}
	if byExt := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); byExt != "" {
		// The extension never earns an inline type the bytes did not show.
		if base, _, err := mime.ParseMediaType(byExt); err == nil && !inlineAttachmentTypes[base] {
			return byExt
		}
	}
	return "application/octet-stream"
}

// serveAttachmentFile writes one attachment: a download by default, drawn in
// place only when the page asked for it (inline) and the file is one of the
// kinds a browser can show safely.
func serveAttachmentFile(w http.ResponseWriter, r *http.Request, f *os.File, name string, inline bool) {
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	ctype := attachmentContentType(name, head)
	disposition := "attachment"
	if inline && inlineAttachmentTypes[ctype] {
		disposition = "inline"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
	w.Header().Set("Cache-Control", "private, max-age=60")
	http.ServeContent(w, r, name, st.ModTime(), f)
}

// attachmentWantsInline reads the page's `disposition` ask.
func attachmentWantsInline(r *http.Request) bool {
	return strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("disposition")), "inline")
}

// handleChatMessageAttachment answers GET
// /api/chat/sessions/:id/messages/:row/attachments/:n — the bytes of the n-th
// thing one user message attached, for a file the page cannot name by an upload
// id: the terminal saves a pasted screenshot into the project and records its
// path, which the page never sees. The attachment is addressed by the message
// that holds it, so this is not a way to read an arbitrary path: the row must
// be this conversation's own user message, and the file it recorded is still
// held inside the conversation's file view by the same containment every other
// file read applies.
func (s *Server) handleChatMessageAttachment(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if s.Sessions == nil {
		http.Error(w, "session store unavailable", http.StatusServiceUnavailable)
		return
	}
	sid := pathParam(r, "id")
	rowID, rowErr := strconv.ParseInt(pathParam(r, "row"), 10, 64)
	index, indexErr := strconv.Atoi(pathParam(r, "n"))
	if sid == "" || rowErr != nil || indexErr != nil || rowID <= 0 || index < 0 {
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
	refs, found, err := s.Sessions.UserMessageAttachments(r.Context(), sid, rowID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !found || index >= len(refs) || !filepath.IsAbs(refs[index].FileID) {
		// An upload is read by its own id (/api/files/:id/download); only a
		// recorded path is served here.
		http.NotFound(w, r)
		return
	}
	full, err := s.resolveRawImagePath(r.Context(), sid, "", refs[index].FileID)
	if err != nil {
		writeWorkspacePathError(w, err)
		return
	}
	f, err := os.Open(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer f.Close()
	name := strings.TrimSpace(refs[index].Label)
	if name == "" {
		name = filepath.Base(full)
	}
	serveAttachmentFile(w, r, f, filepath.Base(name), attachmentWantsInline(r))
}
