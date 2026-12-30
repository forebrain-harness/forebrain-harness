package migrate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

var (
	migratedInlineImageRowsSelectSQL = dbx.SQL{
		SQLite:   `SELECT m.id, m.session_id, m.message_id, m.parts, s.cwd FROM fb_messages m JOIN fb_sessions s ON s.id = m.session_id WHERE s.agent_id=? AND s.origin='migrated' AND m.parts LIKE '%"type":"image"%' AND m.id>? ORDER BY m.id LIMIT 200`,
		MySQL:    `SELECT m.id, m.session_id, m.message_id, m.parts, s.cwd FROM fb_messages m JOIN fb_sessions s ON s.id = m.session_id WHERE s.agent_id=? AND s.origin='migrated' AND m.parts LIKE '%"type":"image"%' AND m.id>? ORDER BY m.id LIMIT 200`,
		Postgres: `SELECT m.id, m.session_id, m.message_id, m.parts, s.cwd FROM fb_messages m JOIN fb_sessions s ON s.id = m.session_id WHERE s.agent_id=$1 AND s.origin='migrated' AND m.parts LIKE '%"type":"image"%' AND m.id>$2 ORDER BY m.id LIMIT 200`,
	}
	migratedSessionCwdSelectSQL = dbx.SQL{
		SQLite:   `SELECT cwd FROM fb_sessions WHERE id=? AND agent_id=?`,
		MySQL:    `SELECT cwd FROM fb_sessions WHERE id=? AND agent_id=?`,
		Postgres: `SELECT cwd FROM fb_sessions WHERE id=$1 AND agent_id=$2`,
	}
)

// Page size for keyset-scanned backfill batches; must match the SQL page limit.
const backfillPageSize = 200

// safeSegment keeps one ASCII path segment with no separators and no leading dots.
func safeSegment(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	s := strings.TrimLeft(b.String(), ".")
	if len(s) > 64 {
		s = s[:64]
	}
	if s == "" {
		return "msg"
	}
	return s
}

func stringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

// externalizeRowImages rewrites base64 image parts to file_reference parts in
// place on row. Every failure keeps that block inline and counts it in kept;
// url parts and non-image parts are neither touched nor counted. Sniffed bytes
// decide extension and stored MIME type; media_type only has to be image/*.
func externalizeRowImages(root, targetID string, row *parsedRow, dryRun bool) (written, kept int) {
	var parts []json.RawMessage
	if err := json.Unmarshal([]byte(row.PartsJSON), &parts); err != nil {
		return 0, 0
	}
	root = strings.TrimSpace(root)
	relDir := filepath.Join(".forebrain", "attachments", "migrated", safeSegment(targetID))
	var rroot *os.Root
	defer func() {
		if rroot != nil {
			_ = rroot.Close()
		}
	}()
	dirTried, dirOK := false, false
	ensureDir := func() bool {
		if dirTried {
			return dirOK
		}
		dirTried = true
		if root == "" || !filepath.IsAbs(root) {
			return false
		}
		st, err := os.Stat(root)
		if err != nil || !st.IsDir() {
			return false
		}
		r, err := os.OpenRoot(root)
		if err != nil {
			return false
		}
		if !dryRun {
			if err := r.MkdirAll(relDir, 0o755); err != nil {
				_ = r.Close()
				return false
			}
		}
		rroot, dirOK = r, true
		return true
	}
	changed := false
	for i, raw := range parts {
		var block map[string]any
		if json.Unmarshal(raw, &block) != nil || strings.TrimSpace(stringField(block, "type")) != "image" {
			continue
		}
		source, _ := block["source"].(map[string]any)
		if strings.TrimSpace(stringField(source, "type")) != "base64" {
			continue
		}
		data, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(stringField(source, "data")))
		mime := llm.ImageMIMEType("", data)
		mediaType := strings.ToLower(strings.TrimSpace(stringField(source, "media_type")))
		if derr != nil || len(data) == 0 || mime == "" || !strings.HasPrefix(mediaType, "image/") || !ensureDir() {
			kept++
			continue
		}
		ext := map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/gif": "gif", "image/webp": "webp"}[mime]
		sum := sha256.Sum256(data)
		name := safeSegment(row.MessageID) + "-" + strconv.Itoa(i) + "-" + hex.EncodeToString(sum[:4]) + "." + ext
		if dryRun {
			written++
			continue
		}
		relFile := filepath.Join(relDir, name)
		chosen := ""
		for attempt := 0; attempt < 16; attempt++ {
			cand := relFile
			if attempt > 0 {
				cand = strings.TrimSuffix(relFile, "."+ext) + "-" + strconv.Itoa(attempt) + "." + ext
			}
			existing, rerr := rroot.ReadFile(cand)
			if rerr == nil {
				if bytes.Equal(existing, data) {
					chosen = cand
					break
				}
				continue
			}
			if !os.IsNotExist(rerr) {
				break
			}
			tmpRel := cand + "." + strconv.Itoa(os.Getpid()) + ".tmp"
			if werr := rroot.WriteFile(tmpRel, data, 0o600); werr != nil {
				break
			}
			if merr := rroot.Rename(tmpRel, cand); merr != nil {
				_ = rroot.Remove(tmpRel)
				break
			}
			chosen = cand
			break
		}
		if chosen == "" {
			kept++
			continue
		}
		parts[i] = json.RawMessage(state.FileReferencePartJSON(filepath.Join(root, chosen), filepath.Base(chosen), mime))
		written++
		changed = true
	}
	if !changed || dryRun {
		return written, kept
	}
	body, err := json.Marshal(parts)
	if err != nil {
		return 0, written + kept
	}
	row.PartsJSON = string(body)
	return written, kept
}

func externalizeSessionImages(root, targetID string, rows []parsedRow, dryRun bool) (written, kept int) {
	for i := range rows {
		w, k := externalizeRowImages(root, targetID, &rows[i], dryRun)
		written += w
		kept += k
	}
	return written, kept
}

// backfillInlineImages scans migrated rows that still hold base64 image blocks
// with keyset paging (so rows that stay inline never loop forever) and rewrites
// each changed row with a compare-and-swap outside any write transaction.
func backfillInlineImages(ctx context.Context, opts *Options) (written, kept int, err error) {
	type bfRow struct {
		id                   int64
		sid, mid, parts, cwd string
	}
	store := state.NewSessionStore(opts.DB, opts.AgentID)
	dialect := dbx.DialectOf(opts.DB)
	agentID := strings.TrimSpace(opts.AgentID)
	var lastID int64
	var firstErr error
	for {
		if ctx.Err() != nil {
			return written, kept, ctx.Err()
		}
		rows, qerr := opts.DB.QueryContext(ctx, migratedInlineImageRowsSelectSQL.For(dialect), agentID, lastID)
		if qerr != nil {
			return written, kept, qerr
		}
		var batch []bfRow
		for rows.Next() {
			var r bfRow
			if serr := rows.Scan(&r.id, &r.sid, &r.mid, &r.parts, &r.cwd); serr != nil {
				_ = rows.Close()
				return written, kept, serr
			}
			batch = append(batch, r)
		}
		rerr := rows.Err()
		_ = rows.Close()
		if rerr != nil {
			return written, kept, rerr
		}
		for _, r := range batch {
			lastID = r.id
			pr := parsedRow{MessageID: r.mid, PartsJSON: r.parts}
			w, k := externalizeRowImages(r.cwd, r.sid, &pr, opts.DryRun)
			if opts.DryRun {
				written += w
				kept += k
				continue
			}
			if pr.PartsJSON == r.parts || w == 0 {
				kept += k
				continue
			}
			ok, uerr := store.UpdateMessagePartsIfUnchanged(ctx, opts.DB, r.id, pr.PartsJSON, r.parts)
			if uerr != nil || !ok {
				kept += w + k
				if uerr != nil && firstErr == nil {
					firstErr = uerr
				}
				continue
			}
			written += w
			kept += k
		}
		if len(batch) < backfillPageSize {
			return written, kept, firstErr
		}
	}
}
