// The one-shot tool-display facts backfill's data access (plan 521D): reading
// the stored tool rows one keyset batch at a time, swapping a row's parts
// only when they still hold the bytes the facts were derived from, and the
// completion marker that says the whole walk finished. This package reads and
// returns the raw parts text and rewrites only its tool_display part; what a
// card fact is belongs to pkg/tool, which this package does not import.
package state

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

// ToolDisplayBackfillKey is the versioned marker key of the one-shot
// tool-display facts backfill: a row under this key in fb_state_backfills says
// the whole walk finished. The version is in the key so a later backfill of
// the same rows under a different contract cannot mistake this one's
// completion for its own.
const ToolDisplayBackfillKey = "tool_display_facts_v1"

// ToolDisplayBackfillBatchSize is how many rows one keyset batch reads: the
// walk never holds more than one batch of rows in memory, whatever the table
// holds.
const ToolDisplayBackfillBatchSize = 100

// The backfill's statements, one arm per engine. The CAS is the plan's own
// spelling — SQLite and MySQL share ?, PostgreSQL numbers its parameters — and
// it updates a row only while the parts still hold exactly the bytes the facts
// were derived from.
var (
	toolDisplayBackfillMarkerReadSQL = dbx.SQL{
		SQLite:   `SELECT COUNT(*) FROM fb_state_backfills WHERE key = ?`,
		MySQL:    "SELECT COUNT(*) FROM fb_state_backfills WHERE `key` = ?",
		Postgres: `SELECT COUNT(*) FROM fb_state_backfills WHERE key = $1`,
	}
	toolDisplayBackfillMarkerWriteSQL = dbx.SQL{
		SQLite:   `INSERT OR IGNORE INTO fb_state_backfills(key, completed_at_ms) VALUES(?, ?)`,
		MySQL:    "INSERT IGNORE INTO fb_state_backfills(`key`, completed_at_ms) VALUES(?, ?)",
		Postgres: `INSERT INTO fb_state_backfills(key, completed_at_ms) VALUES($1, $2) ON CONFLICT (key) DO NOTHING`,
	}
	toolDisplayBackfillSelectSQL = dbx.SQL{
		SQLite: `SELECT id, session_id, content, parts, tool_step_id, tool_meta_json, exec_duration_ms
FROM fb_messages
WHERE id > ? AND role = 'tool'
ORDER BY id ASC
LIMIT ?`,
		MySQL: `SELECT id, session_id, content, parts, tool_step_id, tool_meta_json, exec_duration_ms
FROM fb_messages
WHERE id > ? AND role = 'tool'
ORDER BY id ASC
LIMIT ?`,
		Postgres: `SELECT id, session_id, content, parts, tool_step_id, tool_meta_json, exec_duration_ms
FROM fb_messages
WHERE id > $1 AND role = 'tool'
ORDER BY id ASC
LIMIT $2`,
	}
	toolDisplayBackfillRowSQL = dbx.SQL{
		SQLite: `SELECT id, session_id, content, parts, tool_step_id, tool_meta_json, exec_duration_ms
FROM fb_messages WHERE id = ?`,
		MySQL: `SELECT id, session_id, content, parts, tool_step_id, tool_meta_json, exec_duration_ms
FROM fb_messages WHERE id = ?`,
		Postgres: `SELECT id, session_id, content, parts, tool_step_id, tool_meta_json, exec_duration_ms
FROM fb_messages WHERE id = $1`,
	}
	toolDisplayBackfillPartsCASSQL = dbx.SQL{
		SQLite:   `UPDATE fb_messages SET parts=? WHERE id=? AND parts=?`,
		MySQL:    `UPDATE fb_messages SET parts=? WHERE id=? AND parts=?`,
		Postgres: `UPDATE fb_messages SET parts=$1 WHERE id=$2 AND parts=$3`,
	}
	toolDisplayBackfillAssistantCallsSQL = dbx.SQL{
		SQLite: `SELECT parts FROM fb_messages
WHERE session_id = ? AND role = 'assistant' AND parts LIKE ?
ORDER BY id ASC`,
		MySQL: `SELECT parts FROM fb_messages
WHERE session_id = ? AND role = 'assistant' AND parts LIKE ?
ORDER BY id ASC`,
		Postgres: `SELECT parts FROM fb_messages
WHERE session_id = $1 AND role = 'assistant' AND parts LIKE $2
ORDER BY id ASC`,
	}
)

// ToolDisplayBackfillRow is one stored tool row as the backfill reads it.
// PartsJSON is fb_messages.parts exactly as stored — the callers work on that
// text and never on a decoded copy of the whole message.
type ToolDisplayBackfillRow struct {
	ID           int64
	SessionID    string
	Content      string
	PartsJSON    string
	ToolStepID   string
	ToolMetaJSON string
	// ExecDurationMs is the row's own execution time; 0 when it recorded none.
	ExecDurationMs int64
}

// ToolDisplayBackfillDone reports whether the backfill's completion marker is
// recorded under key.
func ToolDisplayBackfillDone(ctx context.Context, db *sql.DB, key string) (bool, error) {
	var count int
	if err := db.QueryRowContext(ctx, toolDisplayBackfillMarkerReadSQL.For(dbx.DialectOf(db)), key).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

// MarkToolDisplayBackfillDone records the backfill's completion marker. It is
// idempotent: a second process that finished the same walk writes nothing new.
func MarkToolDisplayBackfillDone(ctx context.Context, db *sql.DB, key string, at time.Time) error {
	if strings.TrimSpace(key) == "" {
		return errors.New("state: backfill marker key is empty")
	}
	_, err := dbx.Exec(ctx, db, toolDisplayBackfillMarkerWriteSQL.For(dbx.DialectOf(db)), key, at.UnixMilli())
	return err
}

// ListToolDisplayBackfillRows returns up to limit stored tool rows whose id
// is greater than afterID, oldest first: one keyset batch. Every role='tool'
// row is a candidate — the caller classifies each row's parts and skips the
// ones that already carry facts — so the walk visits the whole tool history
// exactly once and holds no more than limit rows.
func ListToolDisplayBackfillRows(ctx context.Context, db *sql.DB, afterID int64, limit int) ([]ToolDisplayBackfillRow, error) {
	if limit <= 0 {
		limit = ToolDisplayBackfillBatchSize
	}
	rows, err := db.QueryContext(ctx, toolDisplayBackfillSelectSQL.For(dbx.DialectOf(db)), afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ToolDisplayBackfillRow
	for rows.Next() {
		row, err := scanToolDisplayBackfillRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// ToolDisplayBackfillRowByID re-reads one row by id: a compare-and-swap that
// matched no row means somebody changed it, and the caller reclassifies the
// row it actually finds. ok is false when the row is gone.
func ToolDisplayBackfillRowByID(ctx context.Context, db *sql.DB, id int64) (ToolDisplayBackfillRow, bool, error) {
	row, err := scanToolDisplayBackfillRow(db.QueryRowContext(ctx, toolDisplayBackfillRowSQL.For(dbx.DialectOf(db)), id))
	if errors.Is(err, sql.ErrNoRows) {
		return ToolDisplayBackfillRow{}, false, nil
	}
	if err != nil {
		return ToolDisplayBackfillRow{}, false, err
	}
	return row, true, nil
}

func scanToolDisplayBackfillRow(scanner interface{ Scan(...any) error }) (ToolDisplayBackfillRow, error) {
	var row ToolDisplayBackfillRow
	var duration sql.NullInt64
	if err := scanner.Scan(&row.ID, &row.SessionID, &row.Content, &row.PartsJSON,
		&row.ToolStepID, &row.ToolMetaJSON, &duration); err != nil {
		return ToolDisplayBackfillRow{}, err
	}
	if duration.Valid {
		row.ExecDurationMs = duration.Int64
	}
	return row, nil
}

// CompareAndSwapToolDisplayParts rewrites row id's parts to newParts only
// while the row still holds oldParts. It reports whether the row was updated:
// a false with a nil error is a concurrent write that must be re-read and
// reclassified, never counted as updated.
func CompareAndSwapToolDisplayParts(ctx context.Context, db *sql.DB, id int64, oldParts, newParts string) (bool, error) {
	res, err := dbx.Exec(ctx, db, toolDisplayBackfillPartsCASSQL.For(dbx.DialectOf(db)), newParts, id, oldParts)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected == 1, nil
}

// ToolDisplayBackfillPart is what one stored row's tool_display part says,
// read without decoding the rest of the message: the legacy display fields the
// facts are derived from and the facts document a row written since plan 521A
// already carries.
type ToolDisplayBackfillPart struct {
	// Found is true when the row's parts hold a tool_display part.
	Found bool
	// Malformed marks a tool_display part this build cannot decode: the row is
	// left exactly as it is rather than treated as a row with no display part.
	Malformed    bool
	Body         string
	Summary      string
	ToolMetaJSON string
	FactsJSON    string
}

// ReadToolDisplayBackfillPart reads the row's tool_display part out of its
// stored parts text. ok is false when the text is not a JSON array at all (a
// parts document this build cannot read, never a row with no display part);
// (Found false, ok true) is a readable parts document with no tool_display
// part. The first tool_display part is the one every reader takes, so it is
// the one read here.
func ReadToolDisplayBackfillPart(partsJSON string) (ToolDisplayBackfillPart, bool) {
	raw := strings.TrimSpace(partsJSON)
	if raw == "" {
		return ToolDisplayBackfillPart{}, true
	}
	var parts []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &parts); err != nil {
		return ToolDisplayBackfillPart{}, false
	}
	for _, item := range parts {
		var header struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(item, &header) != nil || header.Type != PartTypeToolDisplay {
			continue
		}
		var stored toolDisplayPart
		if err := json.Unmarshal(item, &stored); err != nil {
			return ToolDisplayBackfillPart{Found: true, Malformed: true}, true
		}
		return ToolDisplayBackfillPart{
			Found:        true,
			Body:         stored.Body,
			Summary:      stored.Summary,
			ToolMetaJSON: stored.ToolMetaJSON,
			FactsJSON:    stored.FactsJSON,
		}, true
	}
	return ToolDisplayBackfillPart{}, true
}

// ToolDisplayBackfillFacts is what the backfill writes into one row's parts.
type ToolDisplayBackfillFacts struct {
	// FactsJSON is the card facts document to store in the tool_display part.
	FactsJSON string
	// Summary and ToolMetaJSON are written beside the facts only when the row
	// had no tool_display part at all (a row rebuilt from the call it
	// answers). An existing part keeps its own body, summary and meta exactly:
	// the backfill adds facts and never rewrites what the row already said.
	Summary      string
	ToolMetaJSON string
}

// WriteToolDisplayFacts returns partsJSON with the facts written into the
// row's tool_display part — a row that had none gets a facts-only part
// appended — with every other part's bytes left exactly as they were. Only
// the tool_display part is re-marshaled; the parts document is never decoded
// into a map and written back as a whole.
func WriteToolDisplayFacts(partsJSON string, write ToolDisplayBackfillFacts) (string, error) {
	if strings.TrimSpace(write.FactsJSON) == "" {
		return "", errors.New("state: backfill facts are empty")
	}
	raw := strings.TrimSpace(partsJSON)
	var parts []json.RawMessage
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &parts); err != nil {
			return "", fmt.Errorf("read message parts: %w", err)
		}
	}
	replaced := false
	for i, item := range parts {
		var header struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(item, &header) != nil || header.Type != PartTypeToolDisplay {
			continue
		}
		var stored toolDisplayPart
		if err := json.Unmarshal(item, &stored); err != nil {
			return "", fmt.Errorf("read tool display part: %w", err)
		}
		stored.Type = PartTypeToolDisplay
		stored.FactsJSON = write.FactsJSON
		encoded, err := json.Marshal(stored)
		if err != nil {
			return "", fmt.Errorf("write tool display part: %w", err)
		}
		parts[i] = encoded
		replaced = true
		break
	}
	if !replaced {
		appended, err := json.Marshal(toolDisplayPart{
			Type:         PartTypeToolDisplay,
			Summary:      write.Summary,
			ToolMetaJSON: write.ToolMetaJSON,
			FactsJSON:    write.FactsJSON,
		})
		if err != nil {
			return "", fmt.Errorf("write tool display part: %w", err)
		}
		parts = append(parts, appended)
	}
	return joinMessageParts(parts), nil
}

// joinMessageParts writes the parts back one raw part at a time, so every
// part the backfill did not touch keeps the exact bytes the row stored.
func joinMessageParts(parts []json.RawMessage) string {
	var buf bytes.Buffer
	buf.WriteByte('[')
	for i, part := range parts {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.Write(part)
	}
	buf.WriteByte(']')
	return buf.String()
}

// ToolCallIDOf returns the tool call id one stored tool row answers: the
// tool_result_meta part's copy when it has one, the row's tool_step_id column
// otherwise. "" means the row does not say which call it answers.
func ToolCallIDOf(partsJSON, toolStepID string) string {
	raw := strings.TrimSpace(partsJSON)
	if raw != "" {
		var parts []json.RawMessage
		if json.Unmarshal([]byte(raw), &parts) == nil {
			for _, item := range parts {
				var header struct {
					Type string `json:"type"`
				}
				if json.Unmarshal(item, &header) != nil || header.Type != PartTypeToolResultMeta {
					continue
				}
				var meta struct {
					ToolCallID string `json:"tool_call_id"`
				}
				if json.Unmarshal(item, &meta) == nil {
					if id := strings.TrimSpace(meta.ToolCallID); id != "" {
						return id
					}
				}
			}
		}
	}
	return strings.TrimSpace(toolStepID)
}

// AssistantToolCall is one tool call an assistant row issued, as the
// assistant's own tool_calls part records it.
type AssistantToolCall struct {
	Name      string
	Arguments string
}

// AssistantToolCallFor finds the assistant tool call a stored tool row in
// sessionID answers. ok is false when no assistant row of the session issued
// that call id, or when the rows that did disagree about the call — an
// association the backfill does not guess at. Rows are prefiltered on the
// call id's text and then matched on the parsed call, so the prefilter can
// only add candidates, never invent one.
func AssistantToolCallFor(ctx context.Context, db *sql.DB, sessionID, callID string) (AssistantToolCall, bool, error) {
	sessionID = strings.TrimSpace(sessionID)
	callID = strings.TrimSpace(callID)
	if sessionID == "" || callID == "" {
		return AssistantToolCall{}, false, nil
	}
	rows, err := db.QueryContext(ctx, toolDisplayBackfillAssistantCallsSQL.For(dbx.DialectOf(db)),
		sessionID, "%"+callID+"%")
	if err != nil {
		return AssistantToolCall{}, false, err
	}
	defer rows.Close()
	var found AssistantToolCall
	seen := false
	for rows.Next() {
		var partsJSON string
		if err := rows.Scan(&partsJSON); err != nil {
			return AssistantToolCall{}, false, err
		}
		_, calls, _, _ := ParseMessageParts(partsJSON, "")
		for _, call := range calls {
			if strings.TrimSpace(call.ID) != callID {
				continue
			}
			candidate := AssistantToolCall{
				Name:      strings.TrimSpace(call.Function.Name),
				Arguments: strings.TrimSpace(call.Function.Arguments),
			}
			if candidate.Name == "" {
				continue
			}
			if seen && candidate != found {
				// Two assistant rows disagree about the call: which one the
				// tool row answered is not knowable, so it is not guessed.
				return AssistantToolCall{}, false, nil
			}
			found, seen = candidate, true
		}
	}
	if err := rows.Err(); err != nil {
		return AssistantToolCall{}, false, err
	}
	return found, seen, nil
}
