package agentws

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/google/uuid"
	"go.yaml.in/yaml/v3"
)

const (
	skillChunkMaxBytes = 8 << 20 // Java sends 3 MiB chunks; cap generously above it.
	uploadMetaFile     = "meta.json"
	uploadDataFile     = "data.bin"
)

type skillUploadMeta struct {
	Slug      string `json:"slug"`
	SizeBytes int64  `json:"sizeBytes"`
	SHA256    string `json:"sha256"`
	CreatedAt int64  `json:"createdAt"`
}

// skillUploadLocks serializes chunk append / commit for the same uploadId
// inside this process; cross-replica truth lives in the spool files on shared
// home (size check + atomic rename), never in a process-local lock alone.
var skillUploadLocks sync.Map // map[string]*sync.Mutex

func uploadLockFor(id string) *sync.Mutex {
	m, _ := skillUploadLocks.LoadOrStore(id, &sync.Mutex{})
	return m.(*sync.Mutex)
}

func (h *Handler) homeDir() string {
	if strings.TrimSpace(h.Home) != "" {
		return strings.TrimSpace(h.Home)
	}
	if h.Deps.Env != nil {
		return h.Deps.Env.Root
	}
	return ""
}

func validSlug(s string) bool {
	s = strings.TrimSpace(s)
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\")
}

func uploadIDSafe(id string) bool {
	return strings.TrimSpace(id) != "" && !strings.ContainsAny(id, "/\\") && id != "." && id != ".."
}

func (h *Handler) uploadDir(uploadID string) string {
	return filepath.Join(h.homeDir(), "state", "agentws-uploads", uploadID)
}

func (h *Handler) skillsRootDir() string {
	return filepath.Join(h.homeDir(), "skills")
}

// IsSkillOrCompactMethod reports methods served by skills.go.
func IsSkillOrCompactMethod(method string) bool {
	switch method {
	case "skills.status", "skills.market.upload.begin", "skills.market.upload.chunk",
		"skills.market.upload.commit", "skills.uninstall", "sessions.compact":
		return true
	default:
		return false
	}
}

func (h *Handler) handleSkillOrCompact(c *Conn, f Frame) {
	payload, rpcErr := h.skillOrCompactDispatch(c, f.Method, f.Params)
	if rpcErr != nil {
		_ = c.SendError(f.ID, rpcErr)
		return
	}
	_ = c.SendResponse(f.ID, payload)
}

func (h *Handler) skillOrCompactDispatch(c *Conn, method string, raw json.RawMessage) (any, *ErrorBody) {
	switch method {
	case "skills.status":
		return h.skillsStatus(), nil

	case "skills.market.upload.begin":
		var p struct {
			Kind      string `json:"kind"`
			Slug      string `json:"slug"`
			SizeBytes int64  `json:"sizeBytes"`
			SHA256    string `json:"sha256"`
			Force     bool   `json:"force"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, Errf(CodeInvalidRequest, "invalid upload begin params", nil)
		}
		if p.Kind != "" && p.Kind != "skill-archive" {
			return nil, Errf(CodeInvalidRequest, "kind must be skill-archive", nil)
		}
		if !validSlug(p.Slug) {
			return nil, Errf(CodeInvalidRequest, "invalid skill slug", map[string]any{"reason": ReasonInvalidContent})
		}
		if p.SizeBytes < 0 || p.SizeBytes > skill.MaxOfflineUploadBytes {
			return nil, Errf(CodeInvalidRequest, "skill archive exceeds upload size limit", map[string]any{"reason": ReasonTooLarge})
		}
		home := h.homeDir()
		if home == "" {
			return nil, Errf(CodeUnavailable, "home unavailable", nil)
		}
		uploadID := uuid.NewString()
		dir := h.uploadDir(uploadID)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, Errf(CodeUnavailable, "failed to allocate upload spool", nil)
		}
		meta := skillUploadMeta{Slug: strings.TrimSpace(p.Slug), SizeBytes: p.SizeBytes, SHA256: strings.ToLower(strings.TrimSpace(p.SHA256)), CreatedAt: time.Now().UnixMilli()}
		if err := writeUploadMetaAtomic(dir, meta); err != nil {
			_ = os.RemoveAll(dir)
			return nil, Errf(CodeUnavailable, "failed to write upload metadata", nil)
		}
		f, err := os.OpenFile(filepath.Join(dir, uploadDataFile), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			_ = os.RemoveAll(dir)
			return nil, Errf(CodeUnavailable, "failed to create upload spool file", nil)
		}
		_ = f.Close()
		return map[string]any{"uploadId": uploadID}, nil

	case "skills.market.upload.chunk":
		var p struct {
			UploadID   string `json:"uploadId"`
			Offset     int64  `json:"offset"`
			DataBase64 string `json:"dataBase64"`
		}
		if err := json.Unmarshal(raw, &p); err != nil || !uploadIDSafe(p.UploadID) {
			return nil, Errf(CodeInvalidRequest, "invalid upload chunk params", nil)
		}
		mu := uploadLockFor(p.UploadID)
		mu.Lock()
		defer mu.Unlock()

		dir := h.uploadDir(p.UploadID)
		if _, err := os.Stat(filepath.Join(dir, uploadMetaFile)); err != nil {
			return nil, Errf(CodeInvalidRequest, "unknown uploadId", map[string]any{"reason": ReasonNotFound})
		}
		data, err := base64.StdEncoding.DecodeString(p.DataBase64)
		if err != nil {
			return nil, Errf(CodeInvalidRequest, "chunk dataBase64 invalid", map[string]any{"reason": ReasonInvalidContent})
		}
		if len(data) > skillChunkMaxBytes {
			return nil, Errf(CodeInvalidRequest, "chunk exceeds size limit", map[string]any{"reason": ReasonTooLarge})
		}
		dataPath := filepath.Join(dir, uploadDataFile)
		st, err := os.Stat(dataPath)
		if err != nil {
			return nil, Errf(CodeUnavailable, "upload spool missing", nil)
		}
		if p.Offset < 0 || p.Offset != st.Size() {
			return nil, Errf(CodeInvalidRequest, "chunk offset mismatch", map[string]any{"reason": ReasonInvalidContent, "expectedOffset": st.Size()})
		}
		if st.Size()+int64(len(data)) > skill.MaxOfflineUploadBytes {
			return nil, Errf(CodeInvalidRequest, "archive exceeds size limit", map[string]any{"reason": ReasonTooLarge})
		}
		f, err := os.OpenFile(dataPath, os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return nil, Errf(CodeUnavailable, "failed to open upload spool", nil)
		}
		_, werr := f.Write(data)
		cerr := f.Close()
		if werr != nil || cerr != nil {
			return nil, Errf(CodeUnavailable, "failed to append upload chunk", nil)
		}
		return map[string]any{"ok": true, "offset": p.Offset + int64(len(data))}, nil

	case "skills.market.upload.commit":
		var p struct {
			UploadID string `json:"uploadId"`
			SHA256   string `json:"sha256"`
		}
		if err := json.Unmarshal(raw, &p); err != nil || !uploadIDSafe(p.UploadID) {
			return nil, Errf(CodeInvalidRequest, "invalid upload commit params", nil)
		}
		mu := uploadLockFor(p.UploadID)
		mu.Lock()
		defer mu.Unlock()
		defer skillUploadLocks.Delete(p.UploadID)

		dir := h.uploadDir(p.UploadID)
		metaRaw, err := os.ReadFile(filepath.Join(dir, uploadMetaFile))
		if err != nil {
			return nil, Errf(CodeInvalidRequest, "unknown uploadId", map[string]any{"reason": ReasonNotFound})
		}
		var meta skillUploadMeta
		if err := json.Unmarshal(metaRaw, &meta); err != nil || !validSlug(meta.Slug) {
			return nil, Errf(CodeInvalidRequest, "corrupt upload metadata", map[string]any{"reason": ReasonInvalidContent})
		}
		dataPath := filepath.Join(dir, uploadDataFile)
		st, err := os.Stat(dataPath)
		if err != nil {
			return nil, Errf(CodeInvalidRequest, "upload spool missing", map[string]any{"reason": ReasonNotFound})
		}
		if st.Size() > skill.MaxOfflineUploadBytes {
			return nil, Errf(CodeInvalidRequest, "archive exceeds size limit", map[string]any{"reason": ReasonTooLarge})
		}
		if meta.SizeBytes > 0 && st.Size() != meta.SizeBytes {
			return nil, Errf(CodeInvalidRequest, "archive size does not match begin sizeBytes", map[string]any{"reason": ReasonInvalidContent})
		}
		data, err := os.ReadFile(dataPath)
		if err != nil {
			return nil, Errf(CodeUnavailable, "failed to read upload spool", nil)
		}
		sum := sha256.Sum256(data)
		gotSHA := hex.EncodeToString(sum[:])
		wantSHA := strings.ToLower(strings.TrimSpace(p.SHA256))
		if wantSHA == "" {
			wantSHA = meta.SHA256
		}
		if meta.SHA256 != "" && !strings.EqualFold(meta.SHA256, gotSHA) {
			_ = os.RemoveAll(dir) // reject deterministically; bound spool retention.
			return nil, Errf(CodeInvalidRequest, "sha256 mismatch with begin metadata", map[string]any{"reason": ReasonInvalidContent})
		}
		if wantSHA != "" && !strings.EqualFold(wantSHA, gotSHA) {
			_ = os.RemoveAll(dir)
			return nil, Errf(CodeInvalidRequest, "sha256 mismatch on commit", map[string]any{"reason": ReasonInvalidContent})
		}

		// Unpack+validate via the repository's offline installer into an isolated
		// hidden staging area under skills/, then atomically rename the unpacked
		// directory to skills/<slug>. Placement uses exact slug as directory name
		// (skillKey == slug), independent of SKILL.md frontmatter name, so Java's
		// slug==skillKey||name poll always matches within 5s. Concurrent commits
		// converge on the last atomic rename (force=true overwrite), never
		// exposing a half-written directory.
		stagingHome := filepath.Join(h.skillsRootDir(), ".incoming-"+uuid.NewString())
		if err := os.MkdirAll(stagingHome, 0o755); err != nil {
			return nil, Errf(CodeUnavailable, "failed to create staging directory", nil)
		}
		defer os.RemoveAll(stagingHome)
		svc := skill.NewServiceForWorkspace(stagingHome, "")
		names, ierr := svc.InstallOfflineArchive(meta.Slug+".zip", data, skill.ScopeGlobal)
		if ierr != nil || len(names) == 0 {
			if ierr == nil {
				ierr = errors.New("archive contained no skill")
			}
			return nil, Errf(CodeInvalidRequest, "skill archive install failed: "+ierr.Error(), map[string]any{"reason": ReasonInvalidContent})
		}
		unpacked := filepath.Join(stagingHome, "skills", names[0])
		dst := filepath.Join(h.skillsRootDir(), meta.Slug)
		placed := false
		var placeErr error
		for attempt := 0; attempt < 8 && !placed; attempt++ {
			trash := filepath.Join(stagingHome, fmt.Sprintf("old-%d", attempt))
			if _, serr := os.Stat(dst); serr == nil {
				_ = os.Rename(dst, trash)
			}
			placeErr = os.Rename(unpacked, dst)
			if placeErr == nil {
				placed = true
				_ = os.RemoveAll(trash)
				break
			}
			// Restore or retry on concurrent placement race.
			if _, serr := os.Stat(dst); os.IsNotExist(serr) {
				_ = os.Rename(trash, dst)
			}
			time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
		}
		if !placed {
			return nil, Errf(CodeUnavailable, "failed to place skill directory: "+errString(placeErr), nil)
		}
		_ = os.RemoveAll(dir) // spool cleanup on commit
		return map[string]any{"ok": true}, nil

	case "skills.uninstall":
		var p struct {
			Slug string `json:"slug"`
		}
		if err := json.Unmarshal(raw, &p); err != nil || !validSlug(p.Slug) {
			return nil, Errf(CodeInvalidRequest, "invalid skill slug", nil)
		}
		root := h.skillsRootDir()
		target := filepath.Join(root, strings.TrimSpace(p.Slug))
		// Containment: target parent is exactly skills root.
		if filepath.Dir(target) != filepath.Clean(root) {
			return nil, Errf(CodeInvalidRequest, "invalid skill slug", map[string]any{"reason": ReasonOutsideWorkspace})
		}
		if err := os.RemoveAll(target); err != nil {
			return nil, Errf(CodeUnavailable, "failed to uninstall skill", nil)
		}
		return map[string]any{"removed": true}, nil

	case "sessions.compact":
		return h.handleSessionsCompact(c, raw)

	default:
		return nil, Errf(CodeInvalidRequest, "unsupported method: "+method, nil)
	}
}

func writeUploadMetaAtomic(dir string, meta skillUploadMeta) error {
	b, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, ".meta.json.tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, uploadMetaFile))
}

func (h *Handler) skillsStatus() map[string]any {
	root := h.skillsRootDir()
	rows := make([]map[string]any, 0, 16)
	entries, err := os.ReadDir(root)
	if err != nil {
		return map[string]any{"skills": rows}
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		skillMD := filepath.Join(root, e.Name(), "SKILL.md")
		st, serr := os.Stat(skillMD)
		if serr != nil || st.IsDir() {
			continue
		}
		name, desc := readSkillFrontmatter(skillMD)
		if name == "" {
			name = e.Name()
		}
		rows = append(rows, map[string]any{
			"bundled": true, "skillKey": e.Name(), "name": name, "description": desc,
		})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i]["skillKey"].(string) < rows[j]["skillKey"].(string) })
	return map[string]any{"skills": rows}
}

func readSkillFrontmatter(path string) (name, desc string) {
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	buf := make([]byte, 64*1024)
	n, _ := f.Read(buf)
	text := string(buf[:n])
	if !strings.HasPrefix(text, "---") {
		return "", ""
	}
	rest := text[3:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return "", ""
	}
	var m struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal([]byte(rest[:end]), &m); err != nil {
		return "", ""
	}
	return strings.TrimSpace(m.Name), strings.TrimSpace(m.Description)
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// ---- sessions.compact ----

func (h *Handler) handleSessionsCompact(c *Conn, raw json.RawMessage) (any, *ErrorBody) {
	var p struct {
		Key     string `json:"key"`
		AgentID string `json:"agentId"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, Errf(CodeInvalidRequest, "invalid sessions.compact params", nil)
	}
	key := strings.TrimSpace(p.Key)
	if key == "" {
		return nil, Errf(CodeInvalidRequest, "key is required", nil)
	}
	// Entrance config sync (B3).
	if err := h.syncConfig(context.WithoutCancel(context.Background())); err != nil {
		slog.Warn("agentws compact config sync failed", "err", err)
	}
	keyAgent, _ := agentIDFromSessionKey(key)
	if p.AgentID != "" && keyAgent != "" && strings.TrimSpace(p.AgentID) != keyAgent {
		return nil, Errf(CodeInvalidRequest, "agentId does not match key agent segment", map[string]any{"reason": "tenant_mismatch"})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	// Tenant gate (same rule as agent): session's agent_id == key agent segment.
	if h.Deps.SessionAgentID != nil || h.Deps.Env != nil {
		ownerAgent, err := h.sessionAgentID(ctx, key)
		if err != nil {
			return nil, Errf(CodeUnavailable, "session ownership read failed", nil)
		}
		if ownerAgent == "" {
			return map[string]any{"ok": false, "compacted": false, "reason": "session not found"}, nil
		}
		if keyAgent != "" && ownerAgent != keyAgent {
			return nil, Errf(CodeInvalidRequest, "session belongs to a different primary agent", map[string]any{"reason": "tenant_mismatch"})
		}
	}

	// Cross-replica owner forwarding by SESSION (LiveRunPeer via relayPeerForSession,
	// NOT runId route param shape). If another replica owns the session's live
	// run it executes compact there and returns its JSON body.
	if h.Deps.ForwardInternalOp != nil {
		fwd, status, body, ferr := h.Deps.ForwardInternalOp(ctx, "", key, "agentws_compact", map[string]any{"key": key})
		if ferr != nil {
			return map[string]any{"ok": false, "compacted": false, "reason": ferr.Error()}, nil
		}
		if fwd {
			if status >= 200 && status < 300 {
				var m map[string]any
				if json.Unmarshal(body, &m) == nil {
					return m, nil
				}
			}
			return map[string]any{"ok": false, "compacted": false, "reason": "owner compact failed"}, nil
		}
	}

	return h.runLocalCompact(ctx, key)
}

func (h *Handler) runLocalCompact(ctx context.Context, sessionID string) (map[string]any, *ErrorBody) {
	if h.Deps.CompactLocalSession == nil {
		return map[string]any{"ok": false, "compacted": false, "reason": "compact unavailable"}, nil
	}
	compacted, reason, err := h.Deps.CompactLocalSession(ctx, sessionID)
	if err != nil {
		return map[string]any{"ok": false, "compacted": false, "reason": err.Error()}, nil
	}
	return map[string]any{"ok": true, "compacted": compacted, "reason": reason}, nil
}
