// zcode_parse.go maps a ZCode conversation onto forebrain rows.
//
// A ZCode conversation is not a file: it is the message and part rows of the
// session database (zcode.go describes the shape). One message becomes one
// row for a user turn, and several rows for an assistant turn — one per text,
// reasoning and tool part — because an incremental import de-duplicates by
// message id and every row needs one of its own.
//
// The visibility model is the import's semantics (owner decision 2026-12-15):
// what the model saw is what is imported. A message the product sends to the
// model but does not show becomes a meta user row; a reply the product
// cancelled is imported like any other; a timeline event is not a turn and is
// left out.
package migrate

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// zcodeSemantics is the visibility model a ZCode message carries.
type zcodeSemantics struct {
	Origin               string `json:"origin"`
	Kind                 string `json:"kind"`
	UIVisibility         string `json:"uiVisibility"`
	ProviderVisibility   string `json:"providerVisibility"`
	TranscriptVisibility string `json:"transcriptVisibility"`
}

// zcodeMessageInfo is the part of a message's data this importer reads.
type zcodeMessageInfo struct {
	Role string `json:"role"`
	Time struct {
		Created   int64 `json:"created"`
		Completed int64 `json:"completed"`
	} `json:"time"`
	ModelID string `json:"modelId"`
	Model   *struct {
		ProviderID string `json:"providerId"`
		ModelID    string `json:"modelId"`
	} `json:"model"`
	Synthetic  bool   `json:"synthetic"`
	Visibility string `json:"visibility"`
	Summary    *struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	} `json:"summary"`
	Tokens *struct {
		Total, Input, Output, Reasoning int
		Cache                           struct{ Read, Write int } `json:"cache"`
	} `json:"tokens"`
	ContextSnapshot *struct {
		EnvInfo struct {
			Cwd       string `json:"cwd"`
			GitBranch string `json:"gitBranch"`
		} `json:"envInfo"`
	} `json:"contextSnapshot"`
	Semantics *zcodeSemantics `json:"semantics"`
}

// zcodeToolState is the state a tool part carries.
type zcodeToolState struct {
	Status string          `json:"status"`
	Input  json.RawMessage `json:"input"`
	Output string          `json:"output"`
	Error  string          `json:"error"`
	Time   struct {
		Start int64 `json:"start"`
		End   int64 `json:"end"`
	} `json:"time"`
}

// zcodePart is the part of a part's data this importer reads.
type zcodePart struct {
	Type string `json:"type"`
	// ID is the part's row id, which the query supplies.
	ID        string          `json:"-"`
	Text      string          `json:"text"`
	CallID    string          `json:"callID"`
	CallIDAlt string          `json:"callId"`
	Tool      string          `json:"tool"`
	State     *zcodeToolState `json:"state"`
	MIME      string          `json:"mime"`
	URL       string          `json:"url"`
	Source    *struct {
		Path string `json:"path"`
	} `json:"source"`
	Metadata *struct {
		OriginalURL string `json:"originalUrl"`
	} `json:"metadata"`
	Trigger         string `json:"trigger"`
	CompactReason   string `json:"compactReason"`
	TimelineStatus  string `json:"timelineStatus"`
	CompactBoundary *struct {
		PreservedSegment *struct {
			AnchorMessageID string `json:"anchorMessageId"`
			HeadMessageID   string `json:"headMessageId"`
			TailMessageID   string `json:"tailMessageId"`
		} `json:"preservedSegment"`
	} `json:"compactBoundary"`
}

// zcodeParser parses one conversation out of the session database.
func zcodeParser(data *zcodeData) sessionParser {
	return func(ctx context.Context, _ string, sessionID string, onBadLine func()) (*parsedSession, error) {
		return parseZCodeSession(ctx, data, sessionID, onBadLine)
	}
}

// zcodeSessionParser holds the state one conversation's pass needs.
type zcodeSessionParser struct {
	data    *zcodeData
	session *parsedSession
	// rows and rowMessageID run in step: the second names the ZCode message
	// each row came from, which is how a compaction's preserved segment is
	// found.
	rows          []parsedRow
	rowMessageID  []string
	firstUserText string
	lastTs        int64
	// artifacts caches the artifact files of each session, read once.
	artifacts map[string][]string
}

// parseZCodeSession reads one conversation's messages and parts and maps them
// onto forebrain rows.
func parseZCodeSession(ctx context.Context, data *zcodeData, sessionID string, onBadLine func()) (*parsedSession, error) {
	parsed := &parsedSession{SessionID: sessionID, byUUID: map[string]int{}}
	parser := &zcodeSessionParser{
		data:    data,
		session: parsed,
	}
	parsed.toolCalls = map[string]toolCallIdent{}
	if data.DB == nil {
		return parsed, nil
	}
	rows, err := data.DB.QueryContext(ctx, "SELECT m.id, m.time_created, m.data, p.id, p.data FROM message m LEFT JOIN part p ON p.message_id = m.id WHERE m.session_id = ? ORDER BY COALESCE(m.sequence, 0), m.time_created, m.id, p.sequence, p.time_created, p.id", sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var currentID string
	var currentInfo zcodeMessageInfo
	var currentParts []zcodePart
	var currentCreated int64
	var currentValid bool

	flush := func() {
		if currentID == "" || !currentValid {
			return
		}
		parser.message(currentID, &currentInfo, currentParts, currentCreated)
	}
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var messageID string
		var created sql.NullInt64
		var messageData sql.NullString
		var partID sql.NullString
		var partData sql.NullString
		if err := rows.Scan(&messageID, &created, &messageData, &partID, &partData); err != nil {
			return nil, err
		}
		if messageID != currentID {
			flush()
			currentID = messageID
			currentParts = nil
			currentValid = false
			currentCreated = 0
			if created.Valid {
				currentCreated = created.Int64
			}
			if !messageData.Valid || strings.TrimSpace(messageData.String) == "" {
				if onBadLine != nil {
					onBadLine()
				}
				continue
			}
			var info zcodeMessageInfo
			if err := json.Unmarshal([]byte(messageData.String), &info); err != nil {
				if onBadLine != nil {
					onBadLine()
				}
				continue
			}
			currentInfo = info
			currentValid = true
		}
		if !partID.Valid {
			continue
		}
		if !partData.Valid || strings.TrimSpace(partData.String) == "" {
			if onBadLine != nil {
				onBadLine()
			}
			continue
		}
		var part zcodePart
		if err := json.Unmarshal([]byte(partData.String), &part); err != nil {
			if onBadLine != nil {
				onBadLine()
			}
			continue
		}
		part.ID = partID.String
		currentParts = append(currentParts, part)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	flush()
	parsed.Rows = parser.rows

	parsed.finalizeInvariants()
	parsed.rebuildIndexes()
	parsed.applyWindows()
	if strings.TrimSpace(parsed.Title) == "" {
		parsed.Title = fallbackTitle(parser.firstUserText, sessionID)
	}
	return parsed, nil
}

// message maps one ZCode message onto rows.
func (p *zcodeSessionParser) message(id string, info *zcodeMessageInfo, parts []zcodePart, created int64) {
	ts := p.timestamp(created)
	if ts > 0 {
		if p.session.FirstSeen == 0 || ts < p.session.FirstSeen {
			p.session.FirstSeen = ts
		}
		if ts > p.session.LastSeen {
			p.session.LastSeen = ts
		}
	}
	switch strings.TrimSpace(info.Role) {
	case "user":
		p.userMessage(id, info, parts, ts)
	case "assistant":
		p.assistantMessage(id, info, parts, ts)
	}
}

// timestamp converts a millisecond stamp to seconds, keeping the row order
// monotonic when the product wrote no time at all.
func (p *zcodeSessionParser) timestamp(ms int64) int64 {
	ts := ms / 1000
	if ts <= 0 {
		ts = p.lastTs + 1
	}
	if ts > p.lastTs {
		p.lastTs = ts
	}
	return ts
}

// userMessage maps a user message: a real turn, a context the model saw but
// the product did not show, a compaction boundary, or nothing at all.
func (p *zcodeSessionParser) userMessage(id string, info *zcodeMessageInfo, parts []zcodePart, ts int64) {
	kind := ""
	origin := ""
	providerVisible := false
	if info.Semantics != nil {
		kind = strings.TrimSpace(info.Semantics.Kind)
		origin = strings.TrimSpace(info.Semantics.Origin)
		providerVisible = strings.TrimSpace(info.Semantics.ProviderVisibility) == "visible"
	}
	switch {
	case info.Summary != nil || kind == "compact_summary":
		p.boundaryMessage(id, info, parts, ts)
		return
	case kind == "timeline_event" || kind == "fork_notice":
		// A timeline event is not a turn.
		return
	}
	if info.ContextSnapshot != nil {
		if branch := strings.TrimSpace(info.ContextSnapshot.EnvInfo.GitBranch); branch != "" && p.session.GitBranch == "" {
			p.session.GitBranch = branch
		}
	}
	realUser := origin == "real_user"
	if origin == "" {
		realUser = true
	}
	modelOnly := strings.TrimSpace(info.Visibility) == "model-only"
	switch {
	case realUser && !info.Synthetic && !modelOnly:
		p.userRow(id, info, parts, ts, false)
	case modelOnly || providerVisible:
		p.userRow(id, info, parts, ts, true)
	}
}

// userRow maps a user message to one row: its text, and the images its file
// parts carry.
func (p *zcodeSessionParser) userRow(id string, info *zcodeMessageInfo, parts []zcodePart, ts int64, meta bool) {
	var texts []string
	var images []llm.ContentPart
	for _, part := range parts {
		switch part.Type {
		case "text":
			if text := strings.TrimSpace(part.Text); text != "" {
				texts = append(texts, part.Text)
			}
		case "file":
			if image, ok := p.imagePart(part); ok {
				images = append(images, image)
			}
		}
	}
	if len(texts) == 0 && len(images) == 0 {
		return
	}
	content := strings.Join(texts, "\n")
	msg := llm.UserMessage()
	if len(texts) > 0 {
		msg.Parts = append(msg.Parts, llm.Text(content))
	}
	msg.Parts = append(msg.Parts, images...)
	msg.IsMeta = meta
	p.appendRow(parsedRow{
		Role: llm.RoleUser, Content: content, MessageID: id, SourceUUID: id,
		PartsJSON: state.MessagePartsJSON(msg, content), CreatedAt: ts,
	}, id)
	if !meta && p.firstUserText == "" {
		p.firstUserText = content
	}
}

// assistantMessage maps an assistant message: its reasoning, its text and
// its tool calls, one row each.
func (p *zcodeSessionParser) assistantMessage(id string, info *zcodeMessageInfo, parts []zcodePart, ts int64) {
	if info.Semantics != nil && strings.TrimSpace(info.Semantics.Kind) == "timeline_event" {
		return
	}
	model := strings.TrimSpace(info.ModelID)
	if model == "" && info.Model != nil {
		model = strings.TrimSpace(info.Model.ModelID)
	}
	usage := p.usageJSON(info)
	for _, part := range parts {
		switch part.Type {
		case "text":
			text := strings.TrimSpace(part.Text)
			if text == "" {
				continue
			}
			msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(text)})
			p.appendRow(parsedRow{
				Role: llm.RoleAssistant, Content: text, MessageID: part.ID, SourceUUID: part.ID,
				PartsJSON: state.MessagePartsJSON(msg, text),
				Model:     model, UsageJSON: usage, CreatedAt: ts,
			}, id)
		case "reasoning":
			text := strings.TrimSpace(part.Text)
			if text == "" {
				continue
			}
			msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(text)})
			p.appendRow(parsedRow{
				Role: "reasoning", Content: text, MessageID: part.ID, SourceUUID: part.ID,
				PartsJSON: state.MessagePartsJSON(msg, text),
				Model:     model, UsageJSON: usage, CreatedAt: ts,
			}, id)
		case "tool":
			p.toolRows(part, model, usage, ts, id)
		}
	}
}

// toolRows maps one tool part: the call, and the result the product wrote
// next to it. A call the product never answered gets no result row here —
// the invariant pass answers it.
func (p *zcodeSessionParser) toolRows(part zcodePart, model, usage string, ts int64, messageID string) {
	if part.State == nil {
		return
	}
	stepID := firstNonEmptyStr(part.CallID, part.CallIDAlt)
	if stepID == "" {
		return
	}
	meta, canonical := buildToolMeta(part.Tool, part.State.Input, "")
	if strings.TrimSpace(part.State.Status) == "error" {
		meta.Status = "failed"
	}
	callTS := ts
	if part.State.Time.Start > 0 {
		callTS = part.State.Time.Start / 1000
	}
	call := llm.ToolCall{
		ID: stepID, Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: mapToolName(part.Tool), Arguments: canonical},
	}
	msg := llm.AssistantMessage(nil, call)
	ident := toolCallIdent{Name: part.Tool, Arguments: part.State.Input}
	p.session.toolCalls[stepID] = ident
	p.appendRow(parsedRow{
		Role: llm.RoleAssistant, Content: "", MessageID: part.ID, SourceUUID: part.ID,
		PartsJSON:    state.MessagePartsJSON(msg, ""),
		Model:        model,
		UsageJSON:    usage,
		ToolStepID:   stepID,
		ToolMetaJSON: marshalToolMeta(meta),
		CreatedAt:    callTS,
		toolIdent:    ident,
	}, messageID)

	status := strings.TrimSpace(part.State.Status)
	if status != "completed" && status != "error" {
		return
	}
	preview := part.State.Output
	if strings.TrimSpace(preview) == "" {
		preview = part.State.Error
	}
	body := preview
	if path := workbuddyPersistedPath(body); path != "" {
		if under := spilledUnder(path, p.data.Root); under != "" {
			if content, err := os.ReadFile(under); err == nil {
				body = string(content)
			}
		}
	}
	resultTS := callTS
	if part.State.Time.End > 0 {
		resultTS = part.State.Time.End / 1000
	}
	result := llm.ToolResultMessage(stepID, llm.Text(body))
	result.ToolDisplay = &llm.ToolDisplayState{
		Body: preview, Summary: firstLine(preview), ToolMetaJSON: marshalToolMeta(meta),
		FactsJSON: string(tool.CardFactsJSONFromMeta(meta, true)),
	}
	p.appendRow(parsedRow{
		Role: llm.RoleTool, Content: body, MessageID: part.ID + "-result", SourceUUID: part.ID + "-result",
		PartsJSON:    state.MessagePartsJSON(result, body),
		ToolStepID:   stepID,
		ToolMetaJSON: marshalToolMeta(meta),
		CreatedAt:    resultTS,
	}, messageID)
}

// boundaryMessage maps a compaction: the summary becomes the boundary row's
// replacement history, and the messages the product kept after the
// compaction are replayed into it.
func (p *zcodeSessionParser) boundaryMessage(id string, info *zcodeMessageInfo, parts []zcodePart, ts int64) {
	trigger := ""
	reason := ""
	head := ""
	tail := ""
	sawBoundary := false
	for _, part := range parts {
		if part.Type != "compaction" {
			continue
		}
		if trigger == "" {
			trigger = strings.TrimSpace(part.Trigger)
		}
		if reason == "" {
			reason = strings.TrimSpace(part.CompactReason)
		}
		if part.CompactBoundary == nil {
			continue
		}
		sawBoundary = true
		if part.CompactBoundary.PreservedSegment == nil {
			continue
		}
		if head == "" {
			head = strings.TrimSpace(part.CompactBoundary.PreservedSegment.HeadMessageID)
		}
		if tail == "" {
			tail = strings.TrimSpace(part.CompactBoundary.PreservedSegment.TailMessageID)
		}
	}
	if !sawBoundary {
		// A compaction the product interrupted leaves no boundary: there is
		// nothing to import.
		return
	}
	summary := ""
	if info.Summary != nil {
		summary = strings.TrimSpace(info.Summary.Body)
	}
	history := []llm.Message{}
	if summary != "" {
		history = append(history, llm.UserMessage(llm.Text(state.CompactSummaryPrefix+"\n\n"+summary)))
	}
	history = append(history, p.preservedRows(head, tail)...)
	detail := zcodeBoundaryDetail(trigger, reason)
	row := parsedRow{
		Role: llm.RoleSystem, Content: detail, MessageID: id, SourceUUID: id,
		CreatedAt: ts, IsBoundary: true,
	}
	row.boundary = state.CompactBoundaryPart{
		Trigger:            trigger,
		Strategy:           "migrated",
		SummarySource:      "migrated",
		ReplacementHistory: history,
	}
	row.PartsJSON = state.PartsJSONWithCompactPart(row.Content, state.EncodeCompactBoundaryPart(row.boundary))
	p.appendRow(row, id)
}

// preservedRows collects the rows between the head and the tail message of a
// compaction's preserved segment, as the messages the model saw after it.
//
// The head and the tail are message ids, and one ZCode message becomes
// several rows: the segment therefore runs from the head message's first
// row to the tail message's last row. A segment whose head and tail are the
// same assistant message keeps the whole of it — its reasoning, its text and
// its tool calls and their results.
func (p *zcodeSessionParser) preservedRows(head, tail string) []llm.Message {
	start, end := -1, -1
	for i := range p.rows {
		if head != "" && p.rowMessageID[i] == head && start < 0 {
			start = i
		}
		if tail != "" && p.rowMessageID[i] == tail {
			end = i
		}
	}
	if start < 0 || end < 0 || end < start {
		return nil
	}
	out := make([]llm.Message, 0, end-start+1)
	for i := start; i <= end; i++ {
		row := p.rows[i]
		if row.IsBoundary || row.Role == llm.RoleSystem {
			continue
		}
		role := row.Role
		// A reasoning row replays as an assistant message inside the
		// checkpoint: the model-context rebuild parses user, assistant and
		// tool rows, and native sessions carry thinking to the model as
		// assistant text.
		if role == "reasoning" {
			role = llm.RoleAssistant
		}
		msg, ok := state.ParseMessage(role, row.Content, row.PartsJSON)
		if !ok {
			continue
		}
		out = append(out, msg)
	}
	return out
}

// zcodeBoundaryDetail renders the boundary row's visible body.
func zcodeBoundaryDetail(trigger, reason string) string {
	detail := "compact boundary (migrated)"
	if trigger != "" {
		detail += " trigger " + trigger
	}
	if reason != "" {
		detail += " reason " + reason
	}
	return detail
}

// imagePart resolves a file part to an image: the artifact the product wrote
// beside the conversation first, then the file the part names.
func (p *zcodeSessionParser) imagePart(part zcodePart) (llm.ContentPart, bool) {
	mime := strings.TrimSpace(part.MIME)
	if mime != "" && !strings.HasPrefix(strings.ToLower(mime), "image/") {
		return llm.ContentPart{}, false
	}
	if session, id, ok := zcodeArtifactRef(part.URL); ok {
		if body, err := p.readArtifact(session, id); err == nil {
			if payload, artifactMIME, ok := zcodeDataURL(body); ok {
				if artifactMIME != "" {
					mime = artifactMIME
				}
				return llm.ImageBase64(mime, payload), true
			}
		}
	}
	path := ""
	if part.Source != nil {
		path = strings.TrimSpace(part.Source.Path)
	}
	if path == "" && part.Metadata != nil {
		path = strings.TrimSpace(part.Metadata.OriginalURL)
	}
	if path == "" {
		return llm.ContentPart{}, false
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return llm.ContentPart{}, false
	}
	if mime == "" {
		mime = "image/png"
	}
	return llm.ImageBase64(mime, base64.StdEncoding.EncodeToString(body)), true
}

// zcodeArtifactRef splits a zcode-artifact://<session>/<id> reference.
func zcodeArtifactRef(url string) (session, id string, ok bool) {
	const scheme = "zcode-artifact://"
	trimmed := strings.TrimSpace(url)
	if !strings.HasPrefix(trimmed, scheme) {
		return "", "", false
	}
	rest := strings.TrimPrefix(trimmed, scheme)
	cut := strings.Index(rest, "/")
	if cut <= 0 || cut+1 >= len(rest) {
		return "", "", false
	}
	return rest[:cut], rest[cut+1:], true
}

// zcodeArtifactSegment is the directory the product writes a conversation's
// artifacts into: the session id with every character outside the safe set
// replaced, truncated to a hundred and twenty characters.
func zcodeArtifactSegment(sessionID string) string {
	var b strings.Builder
	for _, r := range sessionID {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	out := b.String()
	runes := []rune(out)
	if len(runes) > 120 {
		out = string(runes[:120])
	}
	return out
}

// readArtifact finds the artifact file the product wrote for an id: the file
// under the conversation's artifact directory whose name carries the id.
func (p *zcodeSessionParser) readArtifact(sessionID, id string) (string, error) {
	if p.artifacts == nil {
		p.artifacts = map[string][]string{}
	}
	names, cached := p.artifacts[sessionID]
	if !cached {
		dir := filepath.Join(p.data.Root, "cli", "artifacts", zcodeArtifactSegment(sessionID))
		entries, err := os.ReadDir(dir)
		if err != nil {
			p.artifacts[sessionID] = nil
			return "", err
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			names = append(names, entry.Name())
		}
		p.artifacts[sessionID] = names
	}
	for _, name := range names {
		if !strings.Contains(name, id) {
			continue
		}
		body, err := os.ReadFile(filepath.Join(p.data.Root, "cli", "artifacts", zcodeArtifactSegment(sessionID), name))
		if err != nil {
			continue
		}
		return string(body), nil
	}
	return "", os.ErrNotExist
}

// zcodeDataURL reads a data URL: its mime type and its base64 payload.
func zcodeDataURL(body string) (payload, mime string, ok bool) {
	trimmed := strings.TrimSpace(body)
	if !strings.HasPrefix(trimmed, "data:") {
		return "", "", false
	}
	comma := strings.Index(trimmed, ",")
	if comma < 0 {
		return "", "", false
	}
	header := trimmed[len("data:"):comma]
	payload = trimmed[comma+1:]
	if strings.HasSuffix(header, ";base64") {
		mime = strings.TrimSuffix(header, ";base64")
	} else {
		mime = header
	}
	if mime == "" {
		return "", "", false
	}
	return payload, mime, true
}

// appendRow adds one mapped row and remembers the ZCode message it came
// from.
func (p *zcodeSessionParser) appendRow(row parsedRow, messageID string) {
	p.rows = append(p.rows, row)
	p.rowMessageID = append(p.rowMessageID, messageID)
}

// usageJSON renders the token counters of an assistant message.
func (p *zcodeSessionParser) usageJSON(info *zcodeMessageInfo) string {
	if info.Tokens == nil {
		return ""
	}
	usage := &claudeUsage{
		InputTokens:              int64(info.Tokens.Input),
		OutputTokens:             int64(info.Tokens.Output),
		CacheCreationInputTokens: int64(info.Tokens.Cache.Write),
		CacheReadInputTokens:     int64(info.Tokens.Cache.Read),
	}
	return usageJSON(usage)
}
