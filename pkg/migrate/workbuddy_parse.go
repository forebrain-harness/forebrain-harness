package migrate

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// workbuddy_parse.go maps a WorkBuddy transcript onto forebrain rows. The
// line format is described once, in workbuddy.go's file header; it is not
// Claude Code's format, so the Claude decoder cannot read it (its timestamps
// are integers, its records are flat, and its content blocks are
// input_text/output_text/image_blob_ref rather than text/thinking/tool_use).
// The resume invariants the written rows must satisfy are shared: they run in
// finalizeInvariants, exactly as they do for the other two sources.

// workbuddyRecord is the union of record shapes a transcript line may take.
// Unknown types are skipped by the parser; unknown fields are ignored.
type workbuddyRecord struct {
	Type            string `json:"type"`
	ID              string `json:"id"`
	ParentID        string `json:"parentId"`
	LogicalParentID string `json:"logicalParentId"`
	// Timestamp is milliseconds. Zero means the line recorded none.
	Timestamp int64  `json:"timestamp"`
	Cwd       string `json:"cwd"`
	SessionID string `json:"sessionId"`
	Role      string `json:"role"`
	Name      string `json:"name"`
	CallID    string `json:"callId"`
	// Arguments is a JSON document encoded as a string.
	Arguments string           `json:"arguments"`
	Status    string           `json:"status"`
	Content   []workbuddyBlock `json:"content"`
	// RawContent is the reasoning record's text, in reasoning_text blocks.
	RawContent []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"rawContent"`
	AITitle string `json:"aiTitle"`
	// Output is a tool result's body: {"type":"text","text":…} or an array of
	// blocks.
	Output  json.RawMessage `json:"output"`
	Message *struct {
		Model string       `json:"model"`
		Usage *claudeUsage `json:"usage"`
	} `json:"message"`
	ProviderData *workbuddyProviderData `json:"providerData"`
}

// workbuddyBlock is one entry of a message's content array.
type workbuddyBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	BlobPath string `json:"blob_path"`
	MIME     string `json:"mime"`
	BlobID   string `json:"blob_id"`
}

// workbuddyProviderData is the per-line metadata the format carries: the model
// and message identity, the reasoning text the assistant produced before a
// tool call, and — on a tool result — the product's own render state,
// including the subagent a dispatch produced.
type workbuddyProviderData struct {
	MessageID string `json:"messageId"`
	Model     string `json:"model"`
	// Reasoning is the assistant's thinking for the turn this call belongs
	// to. It repeats on every call of the turn; MessageID keys the
	// deduplication so one turn's thinking becomes one reasoning row.
	Reasoning         string `json:"reasoning"`
	IsMeta            bool   `json:"isMeta"`
	IsCompacted       bool   `json:"isCompacted"`
	CompactionTrigger string `json:"compactionTrigger"`
	ToolResult        *struct {
		Content  json.RawMessage `json:"content"`
		Title    string          `json:"title"`
		SubAgent *struct {
			SessionID string `json:"sessionId"`
		} `json:"subAgent"`
	} `json:"toolResult"`
}

// parseWorkBuddyTranscript streams one WorkBuddy transcript into a
// parsedSession. Rows follow file line order, the order forebrain replays by
// row id. Bad lines are counted and skipped rather than failing the session.
func parseWorkBuddyTranscript(ctx context.Context, path, sessionID string, onBadLine func()) (*parsedSession, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	parsed := &parsedSession{SessionID: sessionID, byUUID: map[string]int{}}
	parser := &workbuddyParser{session: parsed, reasoningSeen: map[string]bool{}}
	reader := bufio.NewReaderSize(file, 1<<20)
	lastTs := int64(0)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			var record workbuddyRecord
			if decodeErr := json.Unmarshal(line, &record); decodeErr != nil || strings.TrimSpace(record.Type) == "" {
				if onBadLine != nil {
					onBadLine()
				}
			} else {
				ts := parser.record(&record, lastTs)
				if ts > 0 {
					lastTs = ts
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}
	}
	parser.finish()
	parser.session.finalizeInvariants()
	parsed.rebuildIndexes()
	parsed.applyWindows()
	return parsed, nil
}

// workbuddyParser holds the state one pass needs: the session's messageId keys
// already turned into a reasoning row, and the first user text the fallback
// title comes from.
type workbuddyParser struct {
	session *parsedSession
	// reasoningSeen holds providerData.messageId values whose reasoning text
	// already became a row: every call of one turn carries the same text.
	reasoningSeen map[string]bool
	firstUserText string
}

// record folds one decoded line into rows and returns its unix timestamp
// (after the monotonic fix-up) so the caller can carry the clock forward for
// lines without one.
func (p *workbuddyParser) record(record *workbuddyRecord, lastTs int64) int64 {
	ts := record.Timestamp / 1000
	if ts <= 0 {
		ts = lastTs + 1
	}
	p.observeAggregate(record, ts)
	switch strings.TrimSpace(record.Type) {
	case "ai-title":
		if title := strings.TrimSpace(record.AITitle); title != "" {
			p.session.Title = title
		}
	case "message":
		p.messageRecord(record, ts)
	case "reasoning":
		if text := workbuddyReasoningText(record); text != "" {
			p.appendReasoning(record.ID, text, record, ts)
			p.markReasoningSeen(record.ProviderData)
		}
	case "function_call":
		p.functionCallRecord(record, ts)
	case "function_call_result":
		p.functionResultRecord(record, ts)
	default:
		// session-meta, file-history-snapshot, credit-usage and anything this
		// build of WorkBuddy adds later: no transcript meaning. A format drift
		// therefore shows up as fewer conversation rows, never as an error.
	}
	return ts
}

func (p *workbuddyParser) observeAggregate(record *workbuddyRecord, ts int64) {
	agg := &p.session.Aggregates
	if agg.FirstSeen == 0 || (ts > 0 && ts < agg.FirstSeen) {
		agg.FirstSeen = ts
	}
	if ts > agg.LastSeen {
		agg.LastSeen = ts
	}
	if cwd := strings.TrimSpace(record.Cwd); cwd != "" {
		agg.Cwd = cwd
	}
	if record.Message != nil {
		if usage := record.Message.Usage; usage != nil {
			agg.PromptTok += usage.InputTokens + usage.CacheCreationInputTokens + usage.CacheReadInputTokens
			agg.CompletionTok += usage.OutputTokens
		}
	}
}

// messageRecord maps a message: a compaction boundary when the line says it is
// one, otherwise a user or assistant row. A compaction carries its summary
// inline (the <cb_summary> body is the line's own text), so the boundary row
// is finished on the spot — there is no following summary row to wait for.
func (p *workbuddyParser) messageRecord(record *workbuddyRecord, ts int64) {
	if record.ProviderData != nil && record.ProviderData.IsCompacted {
		trigger := strings.TrimSpace(record.ProviderData.CompactionTrigger)
		summary := strings.TrimSpace(workbuddyTextOf(record.Content))
		row := parsedRow{
			Role: llm.RoleSystem, Content: workbuddyBoundaryDetail(trigger),
			MessageID: record.ID, SourceUUID: record.ID, CreatedAt: ts, IsBoundary: true,
		}
		var history []llm.Message
		if summary != "" {
			history = append(history, llm.UserMessage(llm.Text(state.CompactSummaryPrefix+"\n\n"+summary)))
		}
		row.boundary = state.CompactBoundaryPart{
			Trigger:            trigger,
			Strategy:           "migrated",
			SummarySource:      "migrated",
			ReplacementHistory: history,
		}
		row.PartsJSON = state.PartsJSONWithCompactPart(row.Content, state.EncodeCompactBoundaryPart(row.boundary))
		p.session.Rows = append(p.session.Rows, row)
		return
	}
	switch strings.TrimSpace(record.Role) {
	case "user":
		p.userRecord(record, ts)
	case "assistant":
		p.assistantRecord(record, ts)
	}
}

// userRecord maps a user message. Owner decision 2026-12-01: the text is kept
// verbatim, <system-reminder> wrapper and <user_query> tags included, so the
// imported context is what the source model actually saw. Images are read out
// of the blob store the reference points at, because the transcript carries no
// bytes of its own.
func (p *workbuddyParser) userRecord(record *workbuddyRecord, ts int64) {
	msg := llm.UserMessage()
	if record.ProviderData != nil {
		msg.IsMeta = record.ProviderData.IsMeta
	}
	for _, block := range record.Content {
		switch block.Type {
		case "input_text":
			if block.Text != "" {
				msg.Parts = append(msg.Parts, llm.Text(block.Text))
			}
		case "image_blob_ref":
			path := strings.TrimSpace(block.BlobPath)
			if path == "" {
				continue
			}
			body, err := os.ReadFile(path)
			if err != nil {
				// A blob the product pruned is not a failed import: the row
				// keeps its text.
				continue
			}
			msg.Parts = append(msg.Parts, llm.ImageBase64(strings.TrimSpace(block.MIME), base64.StdEncoding.EncodeToString(body)))
		}
	}
	if len(msg.Parts) == 0 {
		return
	}
	content := msg.TextContent()
	if p.firstUserText == "" && strings.TrimSpace(content) != "" {
		p.firstUserText = content
	}
	p.session.Rows = append(p.session.Rows, parsedRow{
		Role: llm.RoleUser, Content: content, MessageID: record.ID, SourceUUID: record.ID,
		PartsJSON: state.MessagePartsJSON(msg, content), CreatedAt: ts,
	})
}

// assistantRecord maps the text blocks of an assistant message. One line may
// carry several blocks; each becomes its own row, and every row needs a
// message id of its own because appendSessionDelta deduplicates an incremental
// import by message_id.
func (p *workbuddyParser) assistantRecord(record *workbuddyRecord, ts int64) {
	for i, block := range record.Content {
		if block.Type != "output_text" {
			continue
		}
		text := strings.TrimSpace(block.Text)
		if text == "" {
			continue
		}
		messageID := record.ID
		if i > 0 {
			messageID = record.ID + "-" + strconv.Itoa(i)
		}
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(text)})
		p.session.Rows = append(p.session.Rows, parsedRow{
			Role: llm.RoleAssistant, Content: text, MessageID: messageID, SourceUUID: messageID,
			PartsJSON: state.MessagePartsJSON(msg, text),
			Model:     p.modelOf(record), UsageJSON: p.usageOf(record), CreatedAt: ts,
		})
	}
}

// functionCallRecord maps one tool call, and first emits the turn's thinking
// when this call is the line that carries it. Every call of a turn repeats the
// same providerData.reasoning under the same providerData.messageId, so the
// messageId — not the call — is the deduplication key.
func (p *workbuddyParser) functionCallRecord(record *workbuddyRecord, ts int64) {
	if record.ProviderData != nil {
		if reasoning := strings.TrimSpace(record.ProviderData.Reasoning); reasoning != "" && !p.reasoningSeen[strings.TrimSpace(record.ProviderData.MessageID)] {
			p.appendReasoning(record.ID+"-reasoning", reasoning, record, ts)
			p.markReasoningSeen(record.ProviderData)
		}
	}
	name := strings.TrimSpace(record.Name)
	stepID := strings.TrimSpace(record.CallID)
	if name == "" || stepID == "" {
		return
	}
	arguments := json.RawMessage(record.Arguments)
	if p.session.toolCalls == nil {
		p.session.toolCalls = map[string]toolCallIdent{}
	}
	p.session.toolCalls[stepID] = toolCallIdent{Name: name, Arguments: arguments}
	meta, canonicalArgs := buildToolMeta(name, arguments, "")
	msg := llm.AssistantMessage(nil, llm.ToolCall{
		ID: stepID, Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: mapToolName(name), Arguments: canonicalArgs},
	})
	p.session.Rows = append(p.session.Rows, parsedRow{
		Role: llm.RoleAssistant, Content: "", MessageID: record.ID, SourceUUID: record.ID,
		PartsJSON:    state.MessagePartsJSON(msg, ""),
		Model:        p.modelOf(record),
		UsageJSON:    p.usageOf(record),
		ToolStepID:   stepID,
		ToolMetaJSON: marshalToolMeta(meta),
		CreatedAt:    ts,
		toolIdent:    toolCallIdent{Name: name, Arguments: arguments},
	})
}

// functionResultRecord maps one tool result. Its body is the output text, with
// the file the product spilled a large output into inlined in its place — the
// same meaning Claude Code's tool-results sidecar has. The product's own
// render text wins for the display card when it recorded one.
func (p *workbuddyParser) functionResultRecord(record *workbuddyRecord, ts int64) {
	stepID := strings.TrimSpace(record.CallID)
	if stepID == "" {
		return
	}
	body := workbuddyOutputText(record.Output)
	if path := workbuddyPersistedPath(body); path != "" {
		if content, err := os.ReadFile(path); err == nil {
			body = string(content)
		}
	}
	display := body
	if record.ProviderData != nil && record.ProviderData.ToolResult != nil {
		if content := strings.TrimSpace(plainOrListText(record.ProviderData.ToolResult.Content)); content != "" {
			display = content
		}
	}
	ident, seen := p.session.toolCalls[stepID]
	if !seen {
		// The call row is missing from the file (a truncated transcript). The
		// result still names its tool, so the card keeps a tool identity.
		ident = toolCallIdent{Name: strings.TrimSpace(record.Name)}
	}
	meta, _ := buildToolMeta(ident.Name, ident.Arguments, "")
	msg := llm.ToolResultMessage(stepID, llm.Text(body))
	msg.ToolDisplay = &llm.ToolDisplayState{
		Body: display, Summary: firstLine(display), ToolMetaJSON: marshalToolMeta(meta),
		FactsJSON: string(tool.CardFactsJSONFromMeta(meta, true)),
	}
	p.session.Rows = append(p.session.Rows, parsedRow{
		Role: llm.RoleTool, Content: body, MessageID: record.ID, SourceUUID: record.ID,
		PartsJSON:    state.MessagePartsJSON(msg, body),
		ToolStepID:   stepID,
		ToolMetaJSON: marshalToolMeta(meta),
		CreatedAt:    ts,
	})
}

func (p *workbuddyParser) appendReasoning(messageID, text string, record *workbuddyRecord, ts int64) {
	msg := llm.AssistantMessage([]llm.ContentPart{llm.Text(text)})
	p.session.Rows = append(p.session.Rows, parsedRow{
		Role: "reasoning", Content: text, MessageID: messageID, SourceUUID: messageID,
		PartsJSON: state.MessagePartsJSON(msg, text),
		Model:     p.modelOf(record), UsageJSON: p.usageOf(record), CreatedAt: ts,
	})
}

func (p *workbuddyParser) markReasoningSeen(data *workbuddyProviderData) {
	if data == nil {
		return
	}
	if key := strings.TrimSpace(data.MessageID); key != "" {
		p.reasoningSeen[key] = true
	}
}

func (p *workbuddyParser) modelOf(record *workbuddyRecord) string {
	var providerModel, messageModel string
	if record.ProviderData != nil {
		providerModel = record.ProviderData.Model
	}
	if record.Message != nil {
		messageModel = record.Message.Model
	}
	return firstNonEmptyStr(providerModel, messageModel)
}

func (p *workbuddyParser) usageOf(record *workbuddyRecord) string {
	if record.Message == nil {
		return ""
	}
	return usageJSON(record.Message.Usage)
}

// finish falls back to the transcript's own first user text when no ai-title
// line recorded one. The first user message of a WorkBuddy conversation is a
// ~2 KB carriage: the title comes from inside <user_query> when that tag is
// there, and the stored body keeps the whole text regardless.
func (p *workbuddyParser) finish() {
	if strings.TrimSpace(p.session.Title) == "" {
		p.session.Title = fallbackTitle(workbuddyQueryText(p.firstUserText), p.session.SessionID)
	}
}

// workbuddyReasoningText joins a reasoning record's reasoning_text blocks.
func workbuddyReasoningText(record *workbuddyRecord) string {
	parts := make([]string, 0, len(record.RawContent))
	for _, block := range record.RawContent {
		if strings.TrimSpace(block.Text) == "" {
			continue
		}
		parts = append(parts, block.Text)
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

// workbuddyTextOf joins a content array's text blocks, verbatim.
func workbuddyTextOf(blocks []workbuddyBlock) string {
	parts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if block.Type == "input_text" && block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// workbuddyBoundaryDetail renders the boundary row's visible body, the way the
// Claude side renders its own.
func workbuddyBoundaryDetail(trigger string) string {
	detail := "compact boundary (migrated)"
	if trigger != "" {
		detail += " trigger " + trigger
	}
	return detail
}

// workbuddyQueryText extracts the user's own words from the wrapped first
// message: the <user_query> body when the wrapper is there, the whole text
// otherwise.
func workbuddyQueryText(text string) string {
	text = strings.TrimSpace(text)
	const open, close = "<user_query>", "</user_query>"
	start := strings.Index(text, open)
	if start < 0 {
		return text
	}
	rest := text[start+len(open):]
	end := strings.Index(rest, close)
	if end < 0 {
		return text
	}
	return strings.TrimSpace(rest[:end])
}

// workbuddyOutputText renders a tool result's output: the {"type":"text",
// "text":…} shape, or an array of blocks whose texts are joined.
func workbuddyOutputText(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var single struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &single); err == nil {
		return single.Text
	}
	var blocks []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return ""
	}
	parts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// workbuddyPersistedPath extracts the absolute path a spilled tool output was
// saved to ("… Full output saved to: <path>"); empty when the body carries no
// such reference.
func workbuddyPersistedPath(text string) string {
	const marker = "Full output saved to:"
	idx := strings.Index(text, marker)
	if idx < 0 {
		return ""
	}
	rest := text[idx+len(marker):]
	if end := strings.IndexByte(rest, '\n'); end >= 0 {
		rest = rest[:end]
	}
	path := strings.TrimSpace(rest)
	if !strings.HasPrefix(path, "/") {
		return ""
	}
	return path
}
