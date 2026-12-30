package state

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

func (s *SessionStore) AppendMessageSequence(ctx context.Context, sessionID string, messages []llm.Message, model string, usageJSON string) error {
	return s.AppendMessageSequenceForRun(ctx, sessionID, "", messages, model, usageJSON)
}

// AppendMessageSequenceForRun writes the part of a run's message list the
// transcript does not have yet.
//
// A run's list always starts with the history it loaded from this store, so the
// stored transcript is a prefix of it and the only question is where that prefix
// ends. That boundary is found from the tail: the last stored row the run still
// carries marks it, and everything the run produced after that row is new.
//
// It is deliberately not found from the head. Comparing the two sequences
// forward and stopping at the first difference made any single divergence
// re-append the whole remaining conversation, and divergences are normal: a
// partial writer (an approval gate, a cancelled turn) stores an assistant row
// before the tool calls it was still executing were known, a mid-turn
// compaction replaces the head of the list outright, a repair rewrites a row,
// and out-of-band writers (the plan-mode reminder) add rows the run never sees.
// Each of those duplicated the entire tail, and because the duplicate then sat
// in the stored transcript forever, every later turn re-appended the tail again
// - which is how a session ends up with the same user message and the same
// answer replayed several times over.
func (s *SessionStore) AppendMessageSequenceForRun(ctx context.Context, sessionID, runID string, messages []llm.Message, model string, usageJSON string) error {
	if s == nil || s.db == nil {
		return nil
	}
	sessionID = strings.TrimSpace(sessionID)
	canonical := stripUnpersistedMessages(messages)
	if sessionID == "" || len(canonical) == 0 {
		return nil
	}
	// Reading the stored tail, planning the append, and writing it happen in
	// one IMMEDIATE transaction: two concurrent writers reconciling the same
	// run would otherwise both compute the same suffix and append it twice.
	tx, err := dbx.BeginTx(ctx, s.db, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := s.listTranscriptStoredMessages(ctx, tx, sessionID, 5000)
	if err != nil {
		return err
	}
	plan := planTranscriptAppend(storedTranscriptMessages(rows), canonical)
	for _, completion := range plan.completions {
		text := storedContent(completion.message)
		if err := s.UpdateMessageContentAndParts(ctx, tx, completion.rowID, text, MessagePartsJSON(withReasoningModel(completion.message, model), text)); err != nil {
			return err
		}
	}
	for i := plan.start; i < len(canonical); i++ {
		if err := s.appendMessage(ctx, tx, sessionID, runID, canonical[i], model, usageJSON); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// AppendNewMessages writes messages the caller knows the transcript does not
// have: a replayed tool result, a mode reminder. They are not a continuation of
// the conversation the store holds - a reminder is the same text every time
// plan mode is entered, a replayed result answers a call stored earlier - so
// reconciling them against it would either drop them or attach them to the
// wrong row. The caller owns that decision, and this writes what it hands over.
func (s *SessionStore) AppendNewMessages(ctx context.Context, sessionID, runID string, messages []llm.Message, model string, usageJSON string) error {
	if s == nil || s.db == nil {
		return nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	tx, err := dbx.BeginTx(ctx, s.db, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, msg := range stripUnpersistedMessages(messages) {
		if err := s.appendMessage(ctx, tx, sessionID, runID, msg, model, usageJSON); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// storedContent is what a message row's content column gets: the message's own
// text, trimmed, and repaired of the bytes MySQL and PostgreSQL refuse
// (ValidText). It is the one place a transcript row's text is decided, so the
// append and the in-place completion of a row cannot disagree about it. The
// parts JSON built from the same text is repaired by MessagePartsJSON.
func storedContent(msg llm.Message) string {
	if strings.TrimSpace(msg.Role) == llm.RoleUser {
		if display := strings.TrimSpace(msg.DisplayText); display != "" {
			return dbx.ValidText(display)
		}
	}
	return dbx.ValidText(strings.TrimSpace(llm.TextContent(storedParts(msg)...)))
}

// storedParts is what of a message's parts a row keeps: a user message's
// image source lines (llm.ImageSourceNote) are the request's, never stored.
func storedParts(msg llm.Message) []llm.ContentPart {
	if strings.TrimSpace(msg.Role) == llm.RoleUser {
		return llm.WithoutImageSourceNotes(msg.Parts)
	}
	return msg.Parts
}

func (s *SessionStore) appendMessage(ctx context.Context, q dbtx, sessionID, runID string, msg llm.Message, model string, usageJSON string) error {
	role := strings.TrimSpace(msg.Role)
	if role == "" || role == llm.RoleSystem {
		return nil
	}
	// Ephemeral injections are rebuilt per request and must never be stored.
	if msg.Ephemeral {
		return nil
	}
	// A compaction handoff summary only ever belongs inside a checkpoint's
	// ReplacementHistory (persisted as a boundary part). Writing it as a
	// standalone transcript row is always the symptom of a compacted prefix
	// leaking into the append path; if that ever happens the summary would be
	// re-read by the projection and stack on top of the boundary's own summary.
	// Refuse it at the source so summaries can never accumulate.
	if IsCompactSummaryMessage(msg) {
		return nil
	}
	content := storedContent(msg)
	switch role {
	case llm.RoleUser, llm.RoleAssistant, llm.RoleTool, "reasoning":
	default:
		return nil
	}
	var exec messageExecTiming
	toolStepID := ""
	if role == llm.RoleTool {
		toolStepID = strings.TrimSpace(msg.ToolCallID)
		if toolStepID == "" {
			return nil
		}
		exec = toolMessageExecutionTiming(msg)
	}
	_, err := s.appendRowInTx(
		ctx,
		q,
		messageRow{
			SessionID:  sessionID,
			RunID:      strings.TrimSpace(runID),
			Role:       role,
			Visibility: messageVisible,
			Content:    content,
			PartsJSON:  MessagePartsJSON(withReasoningModel(msg, model), content),
			Model:      strings.TrimSpace(model),
			UsageJSON:  strings.TrimSpace(usageJSON),
			ToolStepID: toolStepID,
			CreatedAt:  time.Now().Unix(),
			Exec:       exec,
		},
	)
	return err
}

// withReasoningModel stamps the row's model on reasoning a message carries
// without naming the model that wrote it, so a later turn sends it back to that
// model only.
func withReasoningModel(msg llm.Message, model string) llm.Message {
	if strings.HasPrefix(msg.Name, llm.Prefix) && strings.TrimSpace(msg.ReasoningModel) == "" {
		msg.ReasoningModel = strings.TrimSpace(model)
	}
	return msg
}

// toolMessageExecutionTiming reads a tool result's own execution window into
// the row's exec_* columns.
func toolMessageExecutionTiming(msg llm.Message) messageExecTiming {
	if msg.ToolExecutionTiming == nil || !msg.ToolExecutionTiming.Valid() {
		return messageExecTiming{}
	}
	return messageExecTiming{
		StartedAtMs:  msg.ToolExecutionTiming.StartedAt.UnixMilli(),
		FinishedAtMs: msg.ToolExecutionTiming.CompletedAt.UnixMilli(),
		DurationMs:   msg.ToolExecutionTiming.Duration.Milliseconds(),
	}
}

// storedTranscriptMessage is one persisted row paired with the row id needed to
// finish it in place.
type storedTranscriptMessage struct {
	rowID   int64
	message llm.Message
}

// transcriptRowReachesModel reports whether a stored row is part of the
// conversation a request actually carries. System rows (compact-boundary
// markers and their detail log) are dropped because a run's message list
// carries no system message either; rows ParseMessage cannot read (reasoning
// blocks are the ones that show up here) never leave the transcript. Comparing
// two sides on different alphabets is what an alignment must never do — and a
// repair that judged one of these rows would be judging a message no provider
// will ever see.
func transcriptRowReachesModel(row storedMessage) bool {
	if strings.TrimSpace(row.Role) == llm.RoleSystem {
		return false
	}
	if _, isBoundary := ParseCompactBoundaryPart(row.PartsJSON); isBoundary {
		return false
	}
	_, ok := ParseMessage(row.Role, row.Content, row.PartsJSON)
	return ok
}

// storedTranscriptMessages parses the rows the model context is built from.
func storedTranscriptMessages(rows []storedMessage) []storedTranscriptMessage {
	out := make([]storedTranscriptMessage, 0, len(rows))
	for _, row := range rows {
		if !transcriptRowReachesModel(row) {
			continue
		}
		message, _ := ParseMessage(row.Role, row.Content, row.PartsJSON)
		out = append(out, storedTranscriptMessage{rowID: row.ID, message: message})
	}
	return out
}

// transcriptAppendPlan is the reconciliation of one run's message list with the
// stored transcript: where the new messages start, and which already-stored
// rows the run has since completed.
type transcriptAppendPlan struct {
	start       int
	completions []transcriptCompletion
}

// transcriptCompletion is a stored row that holds an earlier, partial capture of
// a message the run has now finished. The row is rewritten in place instead of
// the finished message being appended, because appending it would show the same
// assistant text twice on replay and leave the model context with a tool result
// that answers no visible call.
type transcriptCompletion struct {
	rowID   int64
	message llm.Message
}

func planTranscriptAppend(stored []storedTranscriptMessage, canonical []llm.Message) transcriptAppendPlan {
	if len(stored) == 0 || len(canonical) == 0 {
		return transcriptAppendPlan{}
	}
	index := newCanonicalMessageIndex(canonical)
	storedIdx, canonicalIdx := -1, -1
	for i := len(stored) - 1; i >= 0; i-- {
		if pos, ok := index.lastMatch(stored[i].message); ok {
			storedIdx, canonicalIdx = i, pos
			break
		}
	}
	// The run carries none of the stored conversation: it is an anchor written
	// after a context clear, or the first turn of a session. All of it is new.
	if storedIdx < 0 {
		return transcriptAppendPlan{}
	}
	plan := transcriptAppendPlan{start: canonicalIdx + 1}
	for storedIdx >= 0 && canonicalIdx >= 0 {
		row := stored[storedIdx]
		message := canonical[canonicalIdx]
		if messagesAlign(row.message, message) {
			if row.rowID > 0 && assistantRowNeedsCompletion(row.message, message) {
				plan.completions = append(plan.completions, transcriptCompletion{rowID: row.rowID, message: message})
			}
			storedIdx--
			canonicalIdx--
			continue
		}
		// A row the run never had: an out-of-band writer put it between two of
		// the run's own messages. Step over it and keep aligning.
		if _, ok := index.lastMatch(row.message); !ok {
			storedIdx--
			continue
		}
		break
	}
	return plan
}

// assistantRowNeedsCompletion reports an assistant row stored before the
// response it belongs to was finished - the shape every partial writer
// produces: the row may predate the calls the finished message made (all of
// them or a prefix), carry the same calls with less body text, or predate the
// memory citation merge that rides the finished response.
func assistantRowNeedsCompletion(stored, finished llm.Message) bool {
	if strings.TrimSpace(stored.Role) != llm.RoleAssistant {
		return false
	}
	if len(stored.ToolCalls) == 0 && len(finished.ToolCalls) > 0 {
		return true
	}
	if toolCallIDsArePrefix(stored.ToolCalls, finished.ToolCalls) && len(stored.ToolCalls) < len(finished.ToolCalls) {
		return true
	}
	if sameToolCallIDs(stored.ToolCalls, finished.ToolCalls) && messageText(stored) != messageText(finished) {
		return true
	}
	// The citation merge lands after a partial writer may already have stored
	// the row; without this check later flushes skip the row forever and the
	// memory_citation part never reaches the transcript.
	if !memoryCitationEqual(stored.MemoryCitation, finished.MemoryCitation) {
		return true
	}
	// A row written when the response's first call started holds the calls
	// and the text, but not the reasoning, which the finished message alone
	// carries for the model.
	if strings.HasPrefix(finished.Name, llm.Prefix) && stored.Name != dbx.ValidText(finished.Name) {
		return true
	}
	return false
}

func memoryCitationEqual(a, b *llm.MemoryCitation) bool {
	if a == nil || b == nil {
		return a == b
	}
	return slices.Equal(a.Entries, b.Entries) && slices.Equal(a.RolloutIDs, b.RolloutIDs)
}

// toolCallIDsArePrefix reports whether want's call IDs read, in order, as the
// first ones of have's.
func toolCallIDsArePrefix(want, have []llm.ToolCall) bool {
	if len(want) > len(have) {
		return false
	}
	for i := range want {
		if strings.TrimSpace(want[i].ID) != strings.TrimSpace(have[i].ID) {
			return false
		}
	}
	return true
}

func sameToolCallIDs(a, b []llm.ToolCall) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if strings.TrimSpace(a[i].ID) != strings.TrimSpace(b[i].ID) {
			return false
		}
	}
	return true
}

// messagesAlign reports whether a stored row and a message in a run's list are
// the same message, matched on what cannot change once written: the tool call a
// result answers, the id of the call an assistant message made, otherwise the
// text. Identity, not equality: a row stored by a partial writer is never an
// identical copy of the message the finished run reports.
func messagesAlign(stored, message llm.Message) bool {
	// An opaque remote-compaction checkpoint item: it carries no role, no text
	// and no tool call, so the branches below have nothing to compare and the
	// row reads as a message the run never had. Its checkpoint id is the one
	// thing that identifies it.
	if stored.Compaction != nil && message.Compaction != nil {
		return strings.TrimSpace(stored.Compaction.ID) == strings.TrimSpace(message.Compaction.ID)
	}
	role := strings.TrimSpace(stored.Role)
	if role != strings.TrimSpace(message.Role) {
		return false
	}
	switch role {
	case llm.RoleTool:
		id := strings.TrimSpace(stored.ToolCallID)
		return id != "" && id == strings.TrimSpace(message.ToolCallID)
	case llm.RoleAssistant:
		if len(stored.ToolCalls) > 0 && len(message.ToolCalls) > 0 {
			return strings.TrimSpace(stored.ToolCalls[0].ID) == strings.TrimSpace(message.ToolCalls[0].ID)
		}
		text := messageText(stored)
		return text != "" && text == messageText(message)
	case llm.RoleUser:
		if stored.IsMeta != message.IsMeta {
			return false
		}
		text := messageText(stored)
		if text != "" && text == messageText(message) {
			return true
		}
		return fuzzyUserMatch(stored, message)
	default:
		text := messageText(stored)
		return text != "" && text == messageText(message)
	}
}

// messageText is a message's body text in the form the store persists, so a
// stored row and the message that produced it are compared repaired-to-repaired:
// the row carries the repaired text (the store repairs every column it writes),
// the run's canonical message still carries the bytes a tool or a person handed
// over, and comparing those two directly never matches.
func messageText(msg llm.Message) string {
	return dbx.ValidText(strings.TrimSpace(llm.TextContent(storedParts(msg)...)))
}

// canonicalMessageIndex finds a stored row's counterpart in a run's message
// list. Later occurrences win: the transcript is append-only, so when a message
// repeats, the boundary between what is stored and what is new is the last one.
type canonicalMessageIndex struct {
	byKey     map[string]int
	canonical []llm.Message
}

func newCanonicalMessageIndex(canonical []llm.Message) canonicalMessageIndex {
	index := canonicalMessageIndex{byKey: make(map[string]int, len(canonical)*2), canonical: canonical}
	for i, msg := range canonical {
		for _, key := range messageMatchKeys(msg) {
			index.byKey[key] = i
		}
	}
	return index
}

func (c canonicalMessageIndex) lastMatch(stored llm.Message) (int, bool) {
	for _, key := range messageMatchKeys(stored) {
		if i, ok := c.byKey[key]; ok && messagesAlign(stored, c.canonical[i]) {
			return i, true
		}
	}
	// A user row is stored as the user typed it while the run carries the
	// pipeline-enriched copy, so the two are equivalent without being equal.
	// Only an unambiguous candidate can anchor the tail: with several canonical
	// messages containing the stored text, taking the last one would push the
	// append start past rows the transcript never stored, and those rows would
	// be dropped in silence. An ambiguous row falls back to exact identity,
	// which the key lookup above already tried.
	if strings.TrimSpace(stored.Role) != llm.RoleUser {
		return 0, false
	}
	match, candidates := -1, 0
	for i := range c.canonical {
		if fuzzyUserMatch(stored, c.canonical[i]) {
			match, candidates = i, candidates+1
		}
	}
	if candidates != 1 {
		return 0, false
	}
	return match, true
}

// messageMatchKeys lists the identities a message can be recognised by, most
// specific first. An assistant message that made tool calls also answers to its
// text, which is how the partial row a gate stored - text, no calls yet - finds
// the finished message it became.
func messageMatchKeys(msg llm.Message) []string {
	// A stored compaction row parses to a message with no role at all, so no
	// role branch below can give it an identity - without one it can never
	// anchor the reconciliation and the run's tail reads as new.
	if msg.Compaction != nil {
		return []string{"compaction:" + msg.Compaction.ID}
	}
	role := strings.TrimSpace(msg.Role)
	text := messageText(msg)
	switch role {
	case llm.RoleTool:
		if id := strings.TrimSpace(msg.ToolCallID); id != "" {
			return []string{"tool:" + id}
		}
		return nil
	case llm.RoleAssistant:
		keys := make([]string, 0, 2)
		if len(msg.ToolCalls) > 0 {
			if id := strings.TrimSpace(msg.ToolCalls[0].ID); id != "" {
				keys = append(keys, "call:"+id)
			}
		}
		if text != "" {
			keys = append(keys, "assistant:"+text)
		}
		return keys
	default:
		if text == "" {
			return nil
		}
		return []string{role + ":" + text}
	}
}

// fuzzyUserMatch detects equivalent user messages when one copy also contains
// pipeline annotations such as attachment metadata. This prevents duplicate
// persistence when the stored and in-flight representations differ slightly.
// Meta context messages and real user input never match each other, and the
// shared text must sit on a line-block boundary so a short typed line ("go")
// never anchors onto an unrelated message that merely contains those letters.
func fuzzyUserMatch(a, b llm.Message) bool {
	if strings.TrimSpace(a.Role) != llm.RoleUser || strings.TrimSpace(b.Role) != llm.RoleUser {
		return false
	}
	if a.IsMeta != b.IsMeta {
		return false
	}
	aText := messageText(a)
	bText := messageText(b)
	if aText == "" || bText == "" {
		return false
	}
	if aText == bText {
		return true
	}
	return containsTextBlock(bText, aText) || containsTextBlock(aText, bText)
}

// containsTextBlock reports whether inner occurs in outer bounded by start/end
// of string or '\n'. TextContent joins text parts with '\n', so pipeline
// annotations carried as their own text parts still leave the typed text on a
// block boundary, whereas a mid-word or mid-line substring never matches.
func containsTextBlock(outer, inner string) bool {
	if outer == "" || inner == "" {
		return false
	}
	for at := strings.Index(outer, inner); at >= 0; {
		end := at + len(inner)
		if (at == 0 || outer[at-1] == '\n') && (end == len(outer) || outer[end] == '\n') {
			return true
		}
		next := strings.Index(outer[at+1:], inner)
		if next < 0 {
			return false
		}
		at += 1 + next
	}
	return false
}

// stripUnpersistedMessages removes every message that never reaches the
// transcript: system rows and per-request ephemeral injections.
func stripUnpersistedMessages(messages []llm.Message) []llm.Message {
	if len(messages) == 0 {
		return nil
	}
	out := make([]llm.Message, 0, len(messages))
	for _, msg := range messages {
		if strings.TrimSpace(msg.Role) == llm.RoleSystem || msg.Ephemeral {
			continue
		}
		out = append(out, msg)
	}
	return out
}
