// Transcript assembly: session builder, image rehydration, and previews.
package run

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

const promptCacheEnvironmentPrefix = "<forebrain_environment_context>\n"

// projectInstructionsMessage wraps one project's frozen instructions as a
// meta user message placed immediately after the system prompt.
func projectInstructionsMessage(body string) llm.Message {
	msg := llm.UserMessage(llm.Text(projectInstructionsPrefix + "\n" + strings.TrimSpace(body) + "\n</forebrain_project_instructions>"))
	msg.IsMeta = true
	return msg
}

// projectInstructionsPrefix marks the message so tooling can recognize it and
// so it can never be confused with a user turn.
const projectInstructionsPrefix = "<forebrain_project_instructions>"

func promptCacheEnvironmentMessage(addendum string, cleared bool) llm.Message {
	body := strings.TrimSpace(addendum)
	if body == "" && cleared {
		body = "(cleared)"
	}
	msg := llm.UserMessage(llm.Text(promptCacheEnvironmentPrefix + body + "\n</forebrain_environment_context>"))
	msg.IsMeta = true
	return msg
}

func isPromptCacheEnvironmentMessage(message llm.Message) bool {
	return message.IsMeta && strings.HasPrefix(message.TextContent(), promptCacheEnvironmentPrefix)
}

func latestPromptCacheEnvironmentMessage(messages []llm.Message) (llm.Message, bool) {
	for i := len(messages) - 1; i >= 0; i-- {
		if isPromptCacheEnvironmentMessage(messages[i]) {
			return messages[i], true
		}
	}
	return llm.Message{}, false
}

func latestPromptCacheEnvironment(messages []llm.Message) (string, bool) {
	message, found := latestPromptCacheEnvironmentMessage(messages)
	if !found {
		return "", false
	}
	return message.TextContent(), true
}

func changedPromptCacheEnvironment(messages []llm.Message, addendum string) (llm.Message, bool) {
	current, found := latestPromptCacheEnvironment(messages)
	if strings.TrimSpace(addendum) == "" {
		cleared := promptCacheEnvironmentMessage("", true)
		return cleared, found && current != cleared.TextContent()
	}
	desired := promptCacheEnvironmentMessage(addendum, false)
	return desired, !found || current != desired.TextContent()
}

// transcriptSession assembles what a request of the conversation carries. A
// turn is its head, its stored history and the turn's input; a compaction's
// summary request is the same head and history with the summary instruction
// in place of the input, which is what lets it reuse the conversation's
// cached prompt prefix. Both are built here so the two can never disagree
// about what precedes the input.
type transcriptSession struct {
	store               *state.SessionStore
	systemPrompt        string
	resolver            FileReferenceResolver
	projectInstructions func(sessionID string) string
	// nativeMedia answers what the conversation's model takes directly. It is
	// read per request rather than captured: /model switches the answer, and a
	// message replayed after the switch must carry what the new model takes.
	// Nil means none — a builder assembled without one (tests, a surface with
	// no capability data) replays every attachment as the text it always was.
	nativeMedia func(ctx context.Context) llm.NativeMediaKinds
	// pageCount sizes a PDF attachment by its pages as the request is built
	// (Deps.PageCount). Nil — a builder assembled without one — leaves the
	// history's and the live input's PDFs to the conservative bound.
	pageCount func(path string, data []byte) (int, error)
}

// mediaKindsFor answers what the conversation's model takes directly, but only
// when this history actually carries a file: most requests of most
// conversations carry none, and the answer costs a capability lookup (a store
// read for a session model) that would then buy nothing on every step of every
// tool loop.
func (t transcriptSession) mediaKindsFor(ctx context.Context, entries []state.TranscriptEntry) llm.NativeMediaKinds {
	if t.nativeMedia == nil || !transcriptCarriesFileReference(entries) {
		return llm.NativeMediaKinds{}
	}
	return t.nativeMedia(ctx)
}

// transcriptCarriesFileReference reports whether any stored row carries a
// file_reference typed as something other than an image. It reads the parsed
// references, never the files.
//
// A reference stored without a type does not count: the only way to store one
// that way is an image attached by bare path, so every untyped reference in
// practice is a picture, and counting them would pay for a capability lookup and
// a file read on every request of every conversation that ever pasted a
// screenshot.
func transcriptCarriesFileReference(entries []state.TranscriptEntry) bool {
	for _, entry := range entries {
		for _, ref := range entry.FileRefs {
			mime := strings.TrimSpace(ref.MIMEType)
			if mime != "" && !strings.HasPrefix(mime, "image/") {
				return true
			}
		}
	}
	return false
}

// head is the byte-stable start of every request: the system prompt and the
// session's project instructions. Project instructions are the one piece of
// dynamic context allowed this early: they ride as a meta message directly
// after the system prompt, so the tools and system bytes ahead of them never
// move, and the composition root freezes the string for the session's
// lifetime — an edit mid-session lands in the next session.
func (t transcriptSession) head(ctx context.Context) []llm.Message {
	// Keep the instruction prefix byte-stable. Dynamic project/rules
	// context is appended as a meta input, instead of rewriting the system prompt.
	messages := []llm.Message{llm.SystemMessage(t.systemPrompt)}
	if t.projectInstructions != nil {
		sessionID := strings.TrimSpace(llm.AgentSessionIDFromContext(ctx))
		if body := strings.TrimSpace(t.projectInstructions(sessionID)); body != "" {
			messages = append(messages, projectInstructionsMessage(body))
		}
	}
	return messages
}

// history is the stored conversation as the next request carries it.
//
// The persisted transcript is healed before it is read. A resume (approval
// flow) reaches this without going through dispatchUserTurnContent, so without
// this the store's orphan/duplicate tool-result rows left by a divergent resume
// snapshot would be sent verbatim and rejected with "Messages with role 'tool'
// must be a response to a preceding message with 'tool_calls'".
//
// A repair that cannot be written — a store busy with the surface's own writes
// at a turn's end, say — must not abort the turn, and must not be sent on
// either: the next request was carrying the dangling row unrepaired, and every
// strict endpoint refused it (MiniMax: "tool call result does not follow tool
// call (2013)"), the prompt suggestion silently. So the read falls back to the
// copy a side question reads: each call no result answers gets a placeholder in
// this request alone, and the store keeps its row for the next repair. The
// failure is logged, because a transcript that stays unrepaired is a store to
// look at.
//
// During a tool-approval resume turn, the repair is skipped: the dangling
// tool_calls row left by persistRequiresActionSnapshot must survive so the
// resume caller can fill it with the replayed tool result after the run
// completes. The loaded transcript is overridden by the ToolApprovalResumeState
// snapshot inside the orchestration LLM, so any transient dangling rows never
// reach the LLM during the resume itself.
func (t transcriptSession) history(ctx context.Context, sessionID string) ([]llm.Message, error) {
	unrepaired := false
	if tool.ToolApprovalResumeFromContext(ctx) == nil {
		if _, err := t.store.RepairDanglingToolResults(ctx, sessionID); err != nil {
			unrepaired = true
			slog.WarnContext(ctx, "transcript repair failed; the request carries a placeholder for each unanswered call",
				"session", sessionID, "err", err)
		}
	}
	entries, err := t.store.ListTranscriptMessagesWithRefs(ctx, sessionID, 5000)
	if err != nil {
		return nil, err
	}
	transcript := rehydrateImageReferences(ctx, t.resolver, entries, t.mediaKindsFor(ctx, entries), t.pageCount)
	if unrepaired {
		transcript = withPendingToolResults(transcript, historyPendingResult)
	}
	if len(transcript) == 0 {
		transcript = []llm.Message{}
	}
	return transcript, nil
}

// historyPendingResult stands in, for one request, for the result of a call the
// transcript holds no result for, when the repair that would have settled the
// row could not be written. It says what the record shows — nothing was
// recorded — rather than guessing why.
const historyPendingResult = "[No result was recorded for this call]"

// build is the agent's session builder: the head, the history and the turn's
// input.
//
// A resume past an approval gate has no input of its own: every surface submits
// it with the gated run's input so it reads like a turn, and those words are
// already a row of the history. Appending them again put a second copy behind
// the parked row — where the orchestration had to find and drop it before the
// replayed result, since nothing may sit between a tool_use and its result —
// and a resume that failed before consuming its snapshot would have persisted
// the copy to the transcript. The environment message is still read for
// freshness, as it is for any turn.
func (t transcriptSession) build(ctx context.Context, parts []llm.ContentPart) ([]llm.Message, int, error) {
	messages, n, err := t.buildMessages(ctx, parts)
	if err != nil {
		return nil, 0, err
	}
	extra := strings.TrimSpace(ExtraSystemPromptFromContext(ctx))
	if extra == "" {
		// Baseline byte-for-byte unchanged when no per-turn instruction was seeded.
		return messages, n, nil
	}
	// Per-request transient system instruction (OpenClaw extraSystemPrompt):
	// prepended as a system message to THIS request's message slice only.
	// It is never written to the transcript store, never added to fb_session_prompt_state
	// (which is first-write-wins), and therefore never enters compacted history.
	// Each build constructs a fresh slice so retries never append duplicates.
	msg := llm.Message{Role: llm.RoleSystem, Parts: []llm.ContentPart{llm.Text(extra)}}
	out := make([]llm.Message, 0, len(messages)+1)
	out = append(out, msg)
	out = append(out, messages...)
	return out, n + 1, nil
}

func (t transcriptSession) buildMessages(ctx context.Context, parts []llm.ContentPart) ([]llm.Message, int, error) {
	messages := t.head(ctx)
	if tool.ToolApprovalResumeFromContext(ctx) != nil {
		parts = nil
	}
	// The turn's own attachments are sized here, once, for every branch
	// below: a surface hands over the parts it built, and the first request
	// of the turn then estimates a PDF by the same page count every later
	// replay of its row does.
	parts = t.withFilePartEstimates(ctx, parts)
	addendum := strings.TrimSpace(tool.SystemAddendumFromContext(ctx))
	activations, _ := explicitSkillActivationsFromContext(ctx)
	// One activation message per explicitly selected skill, in load order,
	// ahead of this turn's user message.
	appendActivations := func() {
		for _, activation := range activations {
			messages = append(messages, explicitSkillActivationMessage(activation))
		}
	}
	if t.store == nil {
		if len(parts) > 0 {
			appendActivations()
		}
		if len(parts) > 0 {
			messages = append(messages, llm.UserMessage(parts...))
		}
		if addendum != "" {
			messages = append(messages, promptCacheEnvironmentMessage(addendum, false))
		}
		return messages, len(messages) - maxOne(len(parts)), nil
	}
	sessionID := strings.TrimSpace(llm.AgentSessionIDFromContext(ctx))
	if sessionID == "" {
		if len(parts) > 0 {
			appendActivations()
		}
		if len(parts) > 0 {
			messages = append(messages, llm.UserMessage(parts...))
		}
		return messages, len(messages) - maxOne(len(parts)), nil
	}
	transcript, err := t.history(ctx, sessionID)
	if err != nil {
		return nil, 0, err
	}
	messages = append(messages, transcript...)
	if len(parts) == 0 {
		if environment, changed := changedPromptCacheEnvironment(transcript, addendum); changed {
			messages = append(messages, environment)
		}
		return messages, len(messages), nil
	}
	currentUser := llm.UserMessage(parts...)
	currentUser.IsMeta = goalContinuationInputFromContext(ctx)
	if len(transcript) > 0 && transcript[len(transcript)-1].Role == llm.RoleUser {
		// The pre-pipeline write in dispatchUserTurnContent already stored a
		// plain user message. Replace it with the pipeline-enriched version
		// rather than appending a duplicate.
		//
		// Pipeline annotations can change the literal content, so check
		// whether the enriched text contains the stored raw text. When it
		// does, they represent the same user turn and the enriched version
		// replaces the raw one.
		last := transcript[len(transcript)-1]
		lastText := llm.TextContent(last.Parts...)
		curText := llm.TextContent(currentUser.Parts...)
		if lastText != "" && strings.Contains(curText, lastText) {
			messages = messages[:len(messages)-1]
			appendActivations()
			// The stored row already carries the identity the surface gave
			// it — meta for a peer message or a process exit note, which
			// nobody at this terminal typed. The enriched copy keeps it so
			// the run's message aligns with the stored row (transcript
			// reconciliation sees the same message and does not append a
			// second, plain copy) and the first request reads it the way
			// every later reload does.
			if last.IsMeta {
				currentUser.IsMeta = true
			}
			messages = append(messages, currentUser)
		} else {
			appendActivations()
			messages = append(messages, currentUser)
		}
	} else {
		appendActivations()
		messages = append(messages, currentUser)
	}
	if environment, changed := changedPromptCacheEnvironment(transcript, addendum); changed {
		messages = append(messages, environment)
	}
	return messages, len(messages), nil
}

func maxOne(n int) int {
	if n > 0 {
		return 1
	}
	return 0
}

// withFilePartEstimates returns parts with each PDF file part carrying what
// it costs the model, on a copy: the parts are the surface's. A builder
// without a page counter returns them as they are.
func (t transcriptSession) withFilePartEstimates(ctx context.Context, parts []llm.ContentPart) []llm.ContentPart {
	if t.pageCount == nil {
		return parts
	}
	out := append([]llm.ContentPart(nil), parts...)
	for i := range out {
		stampFilePartEstimate(ctx, &out[i], t.pageCount)
	}
	return out
}

// FileReferenceResolver maps a file_id (from a persisted file_reference part)
// to an absolute filesystem path. The file_id may be:
//   - An absolute path already (TUI attachments)
//   - An upload ID that needs resolution via a file service (gateway uploads)
//
// Implementations are expected to be safe for concurrent use.
type FileReferenceResolver interface {
	ResolveFilePath(ctx context.Context, fileID string) (absPath string, ok bool)
}

// PathResolver treats file_id as an absolute filesystem path and returns it
// unchanged. It resolves what BuildSurfaceUserPartsJSON writes: a surface
// attachment is persisted by path rather than by copying its bytes into the
// transcript, so the recorded file_id is the path itself. Existence is not
// checked here — the caller reads the file next and falls back to the text
// placeholder when that fails.
type PathResolver struct{}

func (PathResolver) ResolveFilePath(_ context.Context, fileID string) (string, bool) {
	abs := strings.TrimSpace(fileID)
	if abs == "" || !filepath.IsAbs(abs) {
		return "", false
	}
	return abs, true
}

// ChainResolver tries each resolver in order and takes the first that
// resolves. It exists because the two surfaces write file_ids in two different
// namespaces — the gateway records an upload ID, a terminal attachment records
// an absolute path — while a process serves both from one Runner. Installing a
// single namespace's resolver silently drops the other surface's images: the
// reference resolves to nothing and rehydration leaves the text placeholder
// the model cannot see.
type ChainResolver []FileReferenceResolver

func (c ChainResolver) ResolveFilePath(ctx context.Context, fileID string) (string, bool) {
	for _, r := range c {
		if r == nil {
			continue
		}
		if abs, ok := r.ResolveFilePath(ctx, fileID); ok {
			return abs, true
		}
	}
	return "", false
}

// runnerFileResolver resolves through the resolver the runner holds when a
// request is built, not the one it held at Load. The composition root wires
// FileResolver after the first Load (process.Environment.wireRunner), so a
// copy taken at Load is nil for the life of the process and every stored image
// — an attachment, an upload, an image a tool read — replays to the model as
// its name only.
type runnerFileResolver struct{ r *Runner }

func (l runnerFileResolver) ResolveFilePath(ctx context.Context, fileID string) (string, bool) {
	if l.r == nil || l.r.FileResolver == nil {
		return "", false
	}
	return l.r.FileResolver.ResolveFilePath(ctx, fileID)
}

// FilertResolver wraps a file-service resolution function that maps a file_id
// (upload ID) to an absolute filesystem path. It is used by the gateway to
// resolve uploaded file references.
type FilertResolver struct {
	Resolve func(ctx context.Context, fileID string) (absPath string, ok bool)
}

func (r FilertResolver) ResolveFilePath(ctx context.Context, fileID string) (string, bool) {
	if r.Resolve == nil {
		return "", false
	}
	return r.Resolve(ctx, fileID)
}

// rehydrateImageReferences scans transcript entries and replaces image-typed
// file_reference text placeholders with real ImageBase64 parts. The file_id
// from each reference is resolved via the given resolver; a user row's image is
// read and sent as-is, while a tool row's image is re-derived through the
// ImagePartWithin ladder so the reload is byte-identical to the live turn.
//
// Rehydration is best-effort: any failure (missing resolver, unresolved path,
// unreadable file, unsupported format) leaves the original text placeholder
// intact. The function never returns an error.
//
// pageCount sizes a rebuilt PDF by its pages (Deps.PageCount); nil leaves it
// to the conservative bound.
func rehydrateImageReferences(ctx context.Context, resolver FileReferenceResolver, entries []state.TranscriptEntry, media llm.NativeMediaKinds, pageCount func(path string, data []byte) (int, error)) []llm.Message {
	out := make([]llm.Message, len(entries))
	for i, e := range entries {
		out[i] = rehydrateMessageMedia(ctx, resolver, e.Message, e.FileRefs, media, pageCount)
	}
	return out
}

// UserInputParts is what the model is sent for a user message stored as
// partsJSON: parsed, its images rehydrated and each followed by the line
// naming its file, exactly as the conversation's history is. A surface that builds a turn's input from the row it stores for
// it sends the same message now as every later request replays, so the
// request's prefix stays cached and the turn's own message is never written
// to the transcript a second time.
//
// The parts are the turn's live input and reach the request through the
// session builder, which sizes their PDFs when it assembles the request
// (transcriptSession.build); nothing is counted here.
func UserInputParts(ctx context.Context, resolver FileReferenceResolver, partsJSON string, media llm.NativeMediaKinds) []llm.ContentPart {
	parts, _, _, _ := state.ParseMessageParts(partsJSON, "")
	return rehydrateMessageMedia(ctx, resolver, llm.UserMessage(parts...), state.ExtractFileRefInfos(partsJSON), media, nil).Parts
}

// rehydrateMessageMedia replaces the text placeholder ParseMessageParts
// leaves for each image-typed file_reference with the image itself, read
// through resolver. User rows send the file's bytes as-is; tool rows re-run
// the ImagePartWithin ladder, because a tool image was budgeted and possibly
// downscaled when the live turn sent it.
//
// A reference typed as something else is a PDF, an audio clip or a video: media
// says whether this conversation's model takes that kind directly, and one it
// does not take keeps the placeholder it has always replayed as.
//
// A user row's images are then each followed by the line naming the file they
// are stored in (withImageSourceNotes), so the model can open it itself.
func rehydrateMessageMedia(ctx context.Context, resolver FileReferenceResolver, msg llm.Message, refs []state.FileRefInfo, media llm.NativeMediaKinds, pageCount func(path string, data []byte) (int, error)) llm.Message {
	msg = rehydrateMessageFileMedia(ctx, resolver, msg, refs, media, pageCount)
	if msg.Role == llm.RoleUser {
		msg.Parts = withImageSourceNotes(msg.Parts)
	}
	return msg
}

func rehydrateMessageFileMedia(ctx context.Context, resolver FileReferenceResolver, msg llm.Message, refs []state.FileRefInfo, media llm.NativeMediaKinds, pageCount func(path string, data []byte) (int, error)) llm.Message {
	if resolver == nil || len(refs) == 0 || (msg.Role != llm.RoleUser && msg.Role != llm.RoleTool) {
		return msg
	}
	// Clone the parts slice so we can replace in place.
	parts := make([]llm.ContentPart, len(msg.Parts))
	copy(parts, msg.Parts)
	for _, ref := range refs {
		// A reference stored without its type is still an image when its
		// bytes say so: an image the terminal attached with @ was recorded by
		// bare path before the type was, and dropping it here would replay
		// that message to the model as a name with no picture.
		mime := strings.TrimSpace(ref.MIMEType)
		if mime != "" && !strings.HasPrefix(mime, "image/") {
			// Not an image: a PDF, an audio clip or a video is rebuilt as a
			// file part when this conversation's model takes that kind
			// directly; every other file keeps the placeholder it has always
			// replayed as, byte for byte.
			if media.Any() {
				rehydrateNativeMediaReference(ctx, resolver, &parts, ref, media, pageCount)
			}
			continue
		}
		if mime == "" && media.Any() && rehydrateNativeMediaReference(ctx, resolver, &parts, ref, media, pageCount) {
			// A reference stored without its type is still a PDF, an audio clip
			// or a video when its bytes say so — the same rule an image follows
			// below, asked first because only one of the two can send it.
			continue
		}
		absPath, ok := resolver.ResolveFilePath(ctx, ref.FileID)
		if !ok {
			slog.DebugContext(ctx, "rehydrate: cannot resolve file_id", "file_id", ref.FileID, "mime", mime)
			continue
		}
		var imgPart llm.ContentPart
		var err error
		if msg.Role == llm.RoleTool {
			// A tool row's image was budgeted and possibly downscaled when it
			// was sent; re-derive the identical part from the file instead of
			// sending the raw bytes (deterministic ladder => byte-identical to
			// the live turn, so the replayed prefix stays the cached one).
			data, rerr := os.ReadFile(absPath)
			if rerr != nil {
				err = rerr
			} else {
				if mime == "" {
					mime = llm.ImageMIMEType(absPath, data)
				}
				imgPart, _, err = llm.ImagePartWithin(absPath, mime, data, 0)
			}
		} else {
			imgPart, err = llm.ImageFile(absPath)
		}
		if err != nil {
			slog.DebugContext(ctx, "rehydrate: image file read failed", "path", absPath, "err", err)
			// Live turns degrade an unsendable attachment to this exact sentence
			// (llm.UnsendableImageNote), so the replayed message — and the web
			// turn, whose live input IS this function — says what the terminal
			// said. The handler is told why the picture is missing and the
			// cached prefix does not fork at that message.
			label := strings.TrimSpace(ref.Label)
			if label == "" {
				label = ref.FileID
			}
			note := llm.UnsendableImageNote(label, mime, err.Error())
			placeholder := fileReferencePlaceholder(ref)
			replaced := false
			for j := range parts {
				if parts[j].Type == llm.ContentTypeText && strings.TrimSpace(parts[j].Text) == placeholder {
					parts[j] = llm.Text(note)
					replaced = true
					break
				}
			}
			if !replaced {
				slog.DebugContext(ctx, "rehydrate: placeholder not found for unsendable image", "placeholder", placeholder)
			}
			continue
		}
		// Find and replace the text placeholder that ParseMessageParts
		// would have produced for this file_reference.
		placeholder := fileReferencePlaceholder(ref)
		replaced := false
		for j := range parts {
			if parts[j].Type == llm.ContentTypeText && strings.TrimSpace(parts[j].Text) == placeholder {
				parts[j] = imgPart
				replaced = true
				break
			}
		}
		if !replaced {
			slog.DebugContext(ctx, "rehydrate: placeholder not found in message parts", "placeholder", placeholder)
		}
	}
	msg.Parts = parts
	return msg
}

// fileReferencePlaceholder reconstructs the text that ParseMessageParts
// produces for a file_reference part. This must match exactly the format used
// in message_parts.go:234-247.
func fileReferencePlaceholder(ref state.FileRefInfo) string {
	text := strings.TrimSpace(ref.Label)
	if text == "" {
		text = ref.FileID
	}
	if mime := strings.TrimSpace(ref.MIMEType); mime != "" {
		text = strings.TrimSpace(text + " (" + mime + ")")
	}
	if text != "" {
		text = "[attachment] " + text
	}
	return text
}

func InputPreview(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	return s[:max]
}

// rehydrateNativeMediaReference replaces one non-image file_reference's text
// placeholder with the file part this conversation's model takes directly.
//
// The kind comes from the type the reference recorded, and from the file's own
// bytes when the row was written before its type was kept (an attachment picked
// by path carried no type until it was an image). A kind the model does not take
// is left alone: the placeholder is what that message has always said, and
// saying anything else would rewrite history the model already read.
//
// A file whose bytes cannot be sent — unreadable, or larger than the inline
// limit — degrades to the same note the live turn wrote for it, so the message
// the model sees on this request is the message the turn sent. Nothing here
// reads a file the model does not take: a conversation that never switches to a
// model with the capability pays nothing.
//
// pageCount sizes the rebuilt PDF by its pages; nil leaves it to the
// conservative bound.
func rehydrateNativeMediaReference(ctx context.Context, resolver FileReferenceResolver, parts *[]llm.ContentPart, ref state.FileRefInfo, media llm.NativeMediaKinds, pageCount func(path string, data []byte) (int, error)) bool {
	kind := llm.NativeMediaKindOfMIME(ref.MIMEType)
	if !media.Has(kind) && kind != "" {
		return false
	}
	placeholder := fileReferencePlaceholder(ref)
	label := strings.TrimSpace(ref.Label)
	if label == "" {
		label = ref.FileID
	}
	absPath, ok := resolver.ResolveFilePath(ctx, ref.FileID)
	if !ok {
		slog.DebugContext(ctx, "rehydrate: cannot resolve file_id", "file_id", ref.FileID, "mime", ref.MIMEType)
		return false
	}
	if kind == "" {
		if kind = llm.NativeMediaKindOfMIME(llm.NativeMediaMIMETypeOfFile(absPath)); !media.Has(kind) {
			return false
		}
	}
	part, err := llm.FileFromPath(absPath)
	if err != nil {
		slog.DebugContext(ctx, "rehydrate: file part read failed", "path", absPath, "err", err)
		note := llm.UnsendableImageNote(label, strings.TrimSpace(ref.MIMEType), err.Error())
		if errors.Is(err, llm.ErrNativeMediaTooLarge) {
			note = llm.NativeMediaTooLargeNote(label, strings.TrimSpace(ref.MIMEType))
		}
		replacePlaceholder(parts, placeholder, llm.Text(note))
		return true
	}
	stampFilePartEstimate(ctx, &part, pageCount)
	replacePlaceholder(parts, placeholder, part)
	return true
}

// replacePlaceholder swaps the text ParseMessageParts wrote for a
// file_reference with what this request sends instead of it.
func replacePlaceholder(parts *[]llm.ContentPart, placeholder string, replacement llm.ContentPart) {
	if placeholder == "" {
		return
	}
	for j := range *parts {
		if (*parts)[j].Type == llm.ContentTypeText && strings.TrimSpace((*parts)[j].Text) == placeholder {
			(*parts)[j] = replacement
			return
		}
	}
	slog.Debug("rehydrate: placeholder not found for a file reference", "placeholder", placeholder)
}

type extraSystemPromptContextKey struct{}

// WithExtraSystemPrompt seeds a transient per-request system instruction on
// ctx (OpenClaw extraSystemPrompt contract: overridden per turn by passing a
// fresh ctx per request, never persisted into conversation history).
func WithExtraSystemPrompt(ctx context.Context, prompt string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, extraSystemPromptContextKey{}, strings.TrimSpace(prompt))
}

// ExtraSystemPromptFromContext reads the transient per-request system
// instruction seeded by WithExtraSystemPrompt ("" when absent).
func ExtraSystemPromptFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	s, _ := ctx.Value(extraSystemPromptContextKey{}).(string)
	return strings.TrimSpace(s)
}
