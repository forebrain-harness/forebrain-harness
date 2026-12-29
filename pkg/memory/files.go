package memory

// files.go is the memory library's file side, shared by every management
// surface: the gateway's HTTP file endpoints, the TUI /memories panel and the
// Web/VS Code management pages all list, read, write and delete memory files
// through this one service, so the safety rules are stated once and cannot
// drift between surfaces. Clearing a whole scope stays with each surface (the
// file side of a reset is memory.Clear); storing recall rows is the store's.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/home"
)

// coreMemoryFiles are the memory file core names, one fact with the
// instruction layer: these two are the files consolidation owns. They may be
// edited or cleared but never deleted one at a time.
var coreMemoryFiles = map[string]bool{
	"MEMORY.md":         true,
	"memory_summary.md": true,
}

// IsCoreFile reports whether a memories-root-relative path is one of a scope's
// core files.
func IsCoreFile(rel string) bool {
	return coreMemoryFiles[rel]
}

const (
	// MemoryFileMaxBytes is one memory file's read and write ceiling.
	MemoryFileMaxBytes = 2 << 20
	// MemoryListMaxPage caps the listing's page size.
	MemoryListMaxPage = 50
	// MemoryListDefaultPage is the listing's page size when the caller names
	// none: a table of files reads 20 at a time.
	MemoryListDefaultPage = 20
	// MemoryFilePreviewRunes is how much of a memory file's first line a
	// table cell shows; anything longer is cut with an ellipsis.
	MemoryFilePreviewRunes = 160
	// MemoryDeleteMaxPath caps one batch delete.
	MemoryDeleteMaxPath = 100
)

// The service's refusals, each carrying the human message every surface
// shows. A surface maps them onto its own transport (the gateway picks a
// status code, a panel prints the text); anything else is an I/O failure the
// surface reports verbatim.
var (
	ErrMemoryFilePath          = errors.New("path must stay inside the memory root")
	ErrMemoryFileNotFound      = errors.New("file not found")
	ErrMemoryFileNotRegular    = errors.New("not a regular file")
	ErrMemoryFileTooLarge      = errors.New("file exceeds the 2 MiB read limit")
	ErrMemoryFileCore          = errors.New("core memory files can be edited or cleared, not deleted")
	ErrMemoryFileWriteTooLarge = errors.New("content exceeds the 2 MiB write limit")
	ErrMemoryFileExtension     = errors.New("new memory files must be .md, .txt or .json")
)

// memoryEditableExtensions is the new-file whitelist: the memory root holds
// prose the model reads and the consolidation pipeline writes, not an
// arbitrary file library.
var memoryEditableExtensions = map[string]bool{
	".md":   true,
	".txt":  true,
	".json": true,
}

// FileService is the memory library's file side. It is stateless: every call
// names the scope it touches, so one value serves every agent and scope.
type FileService struct{}

// FileScope is one resolved memory scope: the root every file operation is
// confined to, and the name the surfaces display for it.
type FileScope struct {
	Root Root
	// Name is "project" or "global".
	Name string
}

// FileRow is one memory file as a listing shows it.
type FileRow struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"size_bytes"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
	Core      bool   `json:"core"`
	// Preview is the first non-empty line of the file, cut to a table cell:
	// the file table draws one line of what a memory says without asking for
	// the file again. Only the rows of the served page carry one — the list
	// never reads a whole scope's worth of bodies.
	Preview string `json:"preview,omitempty"`
}

// FileListQuery is one listing's keyword, order and page.
type FileListQuery struct {
	Q        string
	Page     int
	PageSize int
	// Sort is "created" or anything else, which means "updated".
	Sort string
	Desc bool
}

// FilePage is one listing's answer: the served page, the total it serves
// from, and the page and size it was served at.
type FilePage struct {
	Files    []FileRow
	Total    int
	Page     int
	PageSize int
}

// FileContent is one memory file's body as a read answers it.
type FileContent struct {
	Path    string
	Content string
	Core    bool
}

// memoryHiddenEntry reports whether a memory-root-relative path names a hidden
// entry — a path segment beginning with a dot, at any depth.
//
// A memory root is a git repository by design (pkg/memory/workspace.go), so its
// `.git` bookkeeping lives inside the root yet is not memory, and a memory
// subtree can hold a dot-named file or directory of its own. The agent-side
// walker in pkg/memory/backend.go skips every dot-prefixed entry under the
// root; the rule is stated once here so every surface's listing and path
// resolution cannot drift from it. Every segment is examined: one hidden
// segment makes the whole path hidden, and a leading "." segment (the
// "./MEMORY.md" spelling the file service has always refused) is hidden too. A
// lone "." below the first segment is the current-directory no-op that path
// cleaning folds away — the gateway echoes the cleaned path — so only a real
// dot-prefixed name (".git", ".secret", "..") is hidden. A backslash is
// treated as a separator the way pkg/home's path guard treats it on every
// platform, so the Windows spelling of a hidden path
// (extensions\.git\config) is judged like the slash one.
func memoryHiddenEntry(rel string) bool {
	for index, segment := range strings.Split(strings.ReplaceAll(rel, "\\", "/"), "/") {
		if !strings.HasPrefix(segment, ".") {
			continue
		}
		if segment == "." && index > 0 {
			continue
		}
		return true
	}
	return false
}

// isMemoryFile reports whether a memory-root-relative path names a memory
// file — the only thing memory search and the recall ledger count: the
// summary, the registry, an extension input (ad-hoc notes and their
// instructions included) or a rollout recap.
//
// A memory root also carries things that are not memory: authored skill
// proposals (skills/), context-save checkpoints (context/), the consolidation
// pipeline's working files (raw_memories.md, *_candidates.md,
// phase2_workspace_diff.md) and hidden entries (.git, see memoryHiddenEntry).
// None of them is a memory file, so the search walk, the listing and the
// recall path map all ask this one predicate and cannot drift apart.
func isMemoryFile(rel string) bool {
	if rel == "" || memoryHiddenEntry(rel) {
		return false
	}
	switch {
	case rel == "MEMORY.md" || rel == "memory_summary.md":
		return true
	case strings.HasPrefix(rel, extensionsDir+"/"):
		return true
	case strings.HasPrefix(rel, rolloutSummariesDir+"/"):
		return true
	default:
		return false
	}
}

// isMemoryDir reports whether a memory-root-relative directory ("" is the root
// itself) can hold a memory file, so a walk skips a whole non-memory subtree
// instead of descending into it.
func isMemoryDir(rel string) bool {
	return rel == "" || rel == extensionsDir || strings.HasPrefix(rel, extensionsDir+"/") ||
		rel == rolloutSummariesDir || strings.HasPrefix(rel, rolloutSummariesDir+"/")
}

// resolveMemoryFilePath pins one relative memory-file path inside its scope's
// root: cleaned, non-absolute, traversal-free, not a hidden entry, not a
// symlink, and resolved within the root.
func (FileService) resolveMemoryFilePath(root Root, rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if err := home.ValidateArchiveRelPath(rel); err != nil {
		return "", ErrMemoryFilePath
	}
	if memoryHiddenEntry(rel) {
		return "", ErrMemoryFilePath
	}
	target := filepath.Join(root.MemoryRoot, filepath.FromSlash(rel))
	resolved, err := home.ResolveWithinRoots(target, []string{root.MemoryRoot})
	if err != nil {
		return "", ErrMemoryFilePath
	}
	if info, err := os.Lstat(resolved); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", ErrMemoryFilePath
	}
	return resolved, nil
}

// collectMemoryFiles walks one memory root and returns every regular file,
// never descending into a hidden entry (see memoryHiddenEntry) and never
// following a symlink out of it. A row's Core flag answers by file identity —
// the core files' identities are stat'd once before the walk — so the listing
// agrees with Read and Delete about a hard link to a core file.
func collectMemoryFiles(root Root) ([]FileRow, error) {
	coreInfos := coreFileInfos(root)
	out := []FileRow{}
	err := filepath.WalkDir(root.MemoryRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if path == root.MemoryRoot {
			return nil
		}
		if memoryHiddenEntry(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return infoErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		rel, relErr := filepath.Rel(root.MemoryRoot, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		updatedAt := info.ModTime().Unix()
		createdAt := updatedAt
		if birth, ok := MemoryFileBirthTime(info); ok {
			createdAt = birth.Unix()
		}
		core := coreMemoryFiles[rel] || isCoreFileInfo(coreInfos, info)
		out = append(out, FileRow{
			Path:      rel,
			SizeBytes: info.Size(),
			CreatedAt: createdAt,
			UpdatedAt: updatedAt,
			Core:      core,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// memoryFilePreview reads the first non-empty line of one memory file: what the
// file table's content column draws. It reads a bounded prefix (a memory body is a
// document, not a log), so one page of rows costs one small read each, and a
// file it cannot read simply previews as empty.
func memoryFilePreview(abs string) string {
	file, err := os.Open(abs)
	if err != nil {
		return ""
	}
	defer file.Close()
	head, err := io.ReadAll(io.LimitReader(file, 32<<10))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(head), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		runes := []rune(line)
		if len(runes) > MemoryFilePreviewRunes {
			return string(runes[:MemoryFilePreviewRunes]) + "…"
		}
		return line
	}
	return ""
}

// memoryFileMatches reports whether one file answers the listing's keyword:
// the keyword appears in the file's bytes or in its own name. This is a file
// manager's literal lookup, not the model's recall — the FTS recall path ranks
// lines against a relevance floor calibrated for real-scale stores, which a
// user's exact keyword must not be subject to (a small store scores every term
// above the floor and the search would answer nothing).
func memoryFileMatches(root Root, row FileRow, q string) bool {
	lower := strings.ToLower(q)
	if strings.Contains(strings.ToLower(row.Path), lower) {
		return true
	}
	if row.SizeBytes > MemoryFileMaxBytes {
		// Oversized content is not scanned for keywords; the name match
		// above still reaches it.
		return false
	}
	data, err := os.ReadFile(filepath.Join(root.MemoryRoot, filepath.FromSlash(row.Path)))
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(string(data)), lower)
}

// List answers one scope's file listing: every regular file, filtered by the
// keyword, sorted, and cut to a page — a table of files reads 20 at a time and
// never more than MemoryListMaxPage, and a page past the end serves the last
// page. Only the served page carries a preview: the table shows ten lines of
// content, so the listing reads ten bodies, never the whole scope's.
func (s FileService) List(scope FileScope, q FileListQuery) (FilePage, error) {
	files, err := collectMemoryFiles(scope.Root)
	if err != nil {
		return FilePage{}, err
	}
	if q.Q != "" {
		filtered := files[:0]
		for _, file := range files {
			if memoryFileMatches(scope.Root, file, q.Q) {
				filtered = append(filtered, file)
			}
		}
		files = filtered
	}
	sort.Slice(files, func(i, j int) bool {
		var a, b int64
		if q.Sort == "created" {
			a, b = files[i].CreatedAt, files[j].CreatedAt
		} else {
			a, b = files[i].UpdatedAt, files[j].UpdatedAt
		}
		if a == b {
			return files[i].Path < files[j].Path
		}
		if q.Desc {
			return a > b
		}
		return a < b
	})
	pageSize := q.PageSize
	if pageSize < 1 {
		pageSize = MemoryListDefaultPage
	}
	pageSize = min(pageSize, MemoryListMaxPage)
	total := len(files)
	pages := (total + pageSize - 1) / pageSize
	if pages < 1 {
		pages = 1
	}
	served := max(q.Page, 1)
	if served > pages {
		served = pages
	}
	start := (served - 1) * pageSize
	if start > total {
		start = total
	}
	page := files[start:min(start+pageSize, total)]
	// Only the served page pays for a read: the rows on the other page carry
	// no line at all.
	for i := range page {
		page[i].Preview = memoryFilePreview(filepath.Join(scope.Root.MemoryRoot, filepath.FromSlash(page[i].Path)))
	}
	return FilePage{Files: page, Total: total, Page: served, PageSize: pageSize}, nil
}

// Read answers one memory file's body: its path, content and core flag, with
// the core fact decided by file identity, not by how the request spelled the
// path — "./MEMORY.md", a case-folded name on a case-insensitive volume and a
// hard link all reach the very file consolidation owns.
func (s FileService) Read(scope FileScope, rel string) (FileContent, error) {
	abs, err := s.resolveMemoryFilePath(scope.Root, rel)
	if err != nil {
		return FileContent{}, err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return FileContent{}, ErrMemoryFileNotFound
		}
		return FileContent{}, err
	}
	if !info.Mode().IsRegular() {
		return FileContent{}, ErrMemoryFileNotRegular
	}
	if info.Size() > MemoryFileMaxBytes {
		return FileContent{}, ErrMemoryFileTooLarge
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return FileContent{}, err
	}
	result := FileContent{Content: string(data), Core: s.isCoreFile(scope.Root, info)}
	result.Path, _ = filepath.Rel(scope.Root.MemoryRoot, abs)
	result.Path = filepath.ToSlash(result.Path)
	return result, nil
}

// isCoreMemoryFile reports whether a file is one of its scope's core files.
// The answer is by file identity, not by how the request spelled the path.
func (FileService) isCoreFile(root Root, info os.FileInfo) bool {
	return isCoreFileInfo(coreFileInfos(root), info)
}

// coreFileInfos stats one scope's core files: the identities every "is this
// core" question compares against, resolved once per listing walk or call.
func coreFileInfos(root Root) []os.FileInfo {
	infos := make([]os.FileInfo, 0, len(coreMemoryFiles))
	for name := range coreMemoryFiles {
		core, err := os.Lstat(filepath.Join(root.MemoryRoot, name))
		if err == nil {
			infos = append(infos, core)
		}
	}
	return infos
}

// isCoreFileInfo reports whether info is one of the core files' identities.
func isCoreFileInfo(coreInfos []os.FileInfo, info os.FileInfo) bool {
	for _, core := range coreInfos {
		if os.SameFile(info, core) {
			return true
		}
	}
	return false
}

// Write stores one memory file's body: creating takes the editable-extension
// whitelist, an existing file is memory already and needs none, and every
// write lands atomically — the body is written to a temporary file and
// renamed over the target — so a failed write never leaves a half-written
// memory. The file's mode is preserved: an existing file keeps its own, a new
// one takes 0644.
func (s FileService) Write(scope FileScope, rel string, content []byte) error {
	if len(content) > MemoryFileMaxBytes {
		return ErrMemoryFileWriteTooLarge
	}
	abs, err := s.resolveMemoryFilePath(scope.Root, rel)
	if err != nil {
		return err
	}
	mode := fs.FileMode(0o644)
	if info, statErr := os.Lstat(abs); statErr != nil {
		if !os.IsNotExist(statErr) {
			return statErr
		}
		if !memoryEditableExtensions[strings.ToLower(filepath.Ext(abs))] {
			return ErrMemoryFileExtension
		}
		// The notes directory has one name shape — the store's own stamp —
		// so a hand-spelled name that the store would never read back is
		// refused here rather than silently written beside the real notes.
		if s.underAdHocNotes(abs, scope.Root) {
			if nameErr := validateNoteFilename(filepath.Base(abs)); nameErr != nil {
				return fmt.Errorf("%w: %v", ErrMemoryFilePath, nameErr)
			}
		}
	} else {
		mode = info.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err
	}
	return writeMemoryFileAtomic(abs, string(content), mode)
}

// writeMemoryFileAtomic writes body to a hidden temporary file beside path and
// renames it over the path, so a reader never sees a partial memory and a
// write that dies before the rename leaves no visible litter in a directory
// the walker reads. It is the file service's own variant of storage.go's
// writeFileAtomic: the mode is a parameter here, because an overwrite keeps
// the file it replaces' permissions rather than the default 0644.
func writeMemoryFileAtomic(path, body string, mode os.FileMode) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".memory-write-*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err := temp.Chmod(mode); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := temp.WriteString(body); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempPath, path)
}

// underAdHocNotes reports whether abs is the notes directory itself or a path
// inside it.
func (FileService) underAdHocNotes(abs string, root Root) bool {
	dir := filepath.Join(root.MemoryRoot, filepath.FromSlash(AdHocNotesDir))
	rel, err := filepath.Rel(dir, abs)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Delete removes one memory file. Core files are never deleted one at a time:
// they can be edited or cleared, which is the surface's own action.
func (s FileService) Delete(scope FileScope, rel string) error {
	abs, err := s.resolveMemoryFilePath(scope.Root, rel)
	if err != nil {
		return err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return ErrMemoryFileNotFound
		}
		return err
	}
	if !info.Mode().IsRegular() {
		return ErrMemoryFileNotRegular
	}
	if s.isCoreFile(scope.Root, info) {
		return ErrMemoryFileCore
	}
	return os.Remove(abs)
}

// noteTitleSlug turns a note's title into the store's slug alphabet: every
// run of runes outside it becomes one hyphen, the edges are trimmed, and the
// slug is cut to noteSlugProblem's 80-byte ceiling. A title that survives as
// nothing becomes "note".
func noteTitleSlug(title string) string {
	lower := strings.ToLower(title)
	var b strings.Builder
	dashed := false
	for _, r := range lower {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dashed = false
			continue
		}
		if !dashed {
			b.WriteByte('-')
			dashed = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) > 80 {
		slug = strings.TrimRight(slug[:80], "-")
	}
	if slug == "" {
		slug = "note"
	}
	return slug
}

// NewNoteRelPath returns the memories-root-relative path a new note with this
// title is stored at, without writing anything: the store's own UTC-stamped
// name in the store's only note directory, so a note a person writes here
// reaches the model like any other. A name that already exists takes a -2,
// -3, … suffix, the slug shrinking so its part stays within the 80-byte
// ceiling.
func (s FileService) NewNoteRelPath(scope FileScope, title string, now time.Time) (string, error) {
	slug := noteTitleSlug(title)
	stamped, err := StampNoteFilename(slug+".md", now)
	if err != nil {
		return "", err
	}
	stem := strings.TrimSuffix(stamped, ".md")
	for n := 1; ; n++ {
		candidate := stem
		if n > 1 {
			suffix := "-" + strconv.Itoa(n)
			// The slug part is everything after the 20-byte stamp; shrink it
			// so stamp + slug + suffix stays within the ceiling.
			room := 80 - len(suffix)
			slugPart := slug
			if len(slugPart) > room {
				slugPart = strings.TrimRight(slugPart[:room], "-")
			}
			candidate = stamped[:20] + slugPart + suffix
		}
		rel := AdHocNotePath(candidate + ".md")
		abs := filepath.Join(scope.Root.MemoryRoot, filepath.FromSlash(rel))
		if _, statErr := os.Lstat(abs); os.IsNotExist(statErr) {
			if _, err := s.resolveMemoryFilePath(scope.Root, rel); err != nil {
				return "", err
			}
			return rel, nil
		}
	}
}
