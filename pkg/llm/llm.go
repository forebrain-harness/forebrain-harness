// Copyright 2026 Simone Vellei
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package llm

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// ContentType identifies the kind of content within a ContentPart.
type ContentType string

const (
	// ContentTypeText is a plain-text content part.
	ContentTypeText ContentType = "text"
	// ContentTypeImageURL is an image referenced by URL.
	ContentTypeImageURL ContentType = "image_url"
	// ContentTypeImageBase64 is an image provided as raw base64-encoded bytes.
	// Use ImageBase64 or ImageFile to create parts of this type.
	ContentTypeImageBase64 ContentType = "image_base64"
	// ContentTypeFileBase64 carries a non-image file (PDF, audio, video) as raw
	// base64 bytes for a model that takes it natively. MIMEType says which.
	// Use FileBase64 or FileFromPath to create parts of this type.
	ContentTypeFileBase64 ContentType = "file_base64"
)

// ContentPart is a single piece of content within a message — either text or an image.
type ContentPart struct {
	// Type identifies the kind of content.
	Type ContentType
	// Text holds the text content when Type is ContentTypeText.
	Text string
	// ImageURL holds the image URL when Type is ContentTypeImageURL.
	ImageURL string
	// ImageBase64 holds the base64-encoded image bytes when Type is ContentTypeImageBase64.
	ImageBase64 string
	// FileBase64 holds the base64-encoded bytes of a non-image file when Type
	// is ContentTypeFileBase64. A protocol that can carry that kind of file
	// natively sends these bytes; nothing else ever reads them, and no reader
	// puts them in a log, a row or a note.
	FileBase64 string
	// FileName names the file the FileBase64 bytes came from — the base name
	// only. A protocol that labels an inline file (OpenAI's `file` part) sends
	// it, so the model can tell one attachment from another.
	FileName string
	// MIMEType is the MIME type of the image (e.g. "image/png") when Type is ContentTypeImageBase64.
	MIMEType string
	// SourcePath names the file whose bytes this image part was built from, when
	// there is one. It is metadata for persistence: a part that knows its source
	// is stored as a file_reference to that path instead of as base64, and a
	// reload re-derives the exact same part from the file. It never reaches a
	// provider — every projection switches on Type and ignores it.
	SourcePath string
	// EstimatedTokens is what the local occupancy estimator counts this part
	// as, when the reader that built it already knows: a PDF's page count ×
	// ImageTokens, taken where its bytes were read. It is for the local
	// estimator only — never serialized to a provider, and never part of a
	// row: the row carries it as a file_reference's est_tokens, and a replay
	// recomputes it from the same bytes. Zero means the estimator's own rule
	// applies.
	EstimatedTokens int `json:"-"`
}

// CompactionState is an opaque server-generated Responses API compaction item.
// EncryptedContent must be replayed verbatim on subsequent requests.
type CompactionState struct {
	// Type is the provider wire item type. Older checkpoints omit it and should
	// replay as the standard "compaction" item.
	Type             string `json:"type,omitempty"`
	ID               string `json:"id,omitempty"`
	EncryptedContent string `json:"encrypted_content"`
}

// Text returns a ContentPart containing the given plain text.
func Text(s string) ContentPart {
	return ContentPart{Type: ContentTypeText, Text: s}
}

// ImageURL returns a ContentPart referencing an image at the given URL.
func ImageURL(url string) ContentPart {
	return ContentPart{Type: ContentTypeImageURL, ImageURL: url}
}

// ImageBase64 returns a ContentPart carrying a base64-encoded image.
//
// mimeType must be one of: "image/jpeg", "image/png", "image/gif", "image/webp".
// data must be the standard base64 encoding of the raw image bytes.
func ImageBase64(mimeType, data string) ContentPart {
	return ContentPart{Type: ContentTypeImageBase64, MIMEType: mimeType, ImageBase64: data}
}

// ImageSourceNote is the line that follows an image a user sent, naming where
// it is stored — "[Image: source: <path>]", the line Claude Code writes — so
// the model can open the file itself: crop or enlarge it with a script when
// the picture as sent is too small to read. Every path that sends a user's
// image writes it from the same source, so a turn and its replay match.
func ImageSourceNote(source string) string {
	return imageSourceNotePrefix + strings.TrimSpace(source) + "]"
}

const imageSourceNotePrefix = "[Image: source: "

// IsImageSourceNote reports whether part is an ImageSourceNote line.
func IsImageSourceNote(part ContentPart) bool {
	text := part.Text
	return part.Type == ContentTypeText && strings.HasPrefix(text, imageSourceNotePrefix) &&
		strings.HasSuffix(text, "]") && !strings.Contains(text, "\n")
}

// ImageFileNamedInText reports whether a message's own text names the file an
// image is stored in. The note exists so the model can open that file; when the
// text already says where it is, a second line would only say it again.
//
// The mention must be the whole path: the bytes on either side of it cannot
// continue a path, so a text that names "/tmp/a.png.bak" does not count as
// having named "/tmp/a.png".
func ImageFileNamedInText(text, source string) bool {
	source = strings.TrimSpace(source)
	if source == "" || text == "" {
		return false
	}
	for at := strings.Index(text, source); at >= 0; {
		end := at + len(source)
		if (at == 0 || !isPathChar(text[at-1])) && (end == len(text) || !isPathChar(text[end])) {
			return true
		}
		next := strings.Index(text[end:], source)
		if next < 0 {
			return false
		}
		at = end + next
	}
	return false
}

// isPathChar reports a byte that continues a filesystem path.
func isPathChar(b byte) bool {
	if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' {
		return true
	}
	return strings.IndexByte("/\\._-~+@%:", b) >= 0
}

// WithoutImageSourceNotes drops the ImageSourceNote lines that follow images.
// The line belongs to the request only: it is derived from the image every
// time a message is sent or replayed, so a stored message never holds it — a
// stored copy would show in the transcript and be followed by a second line on
// replay.
func WithoutImageSourceNotes(parts []ContentPart) []ContentPart {
	var out []ContentPart
	for i, part := range parts {
		note := i > 0 && IsImageSourceNote(part) &&
			(parts[i-1].Type == ContentTypeImageBase64 || parts[i-1].Type == ContentTypeImageURL)
		if note && out == nil {
			out = append(make([]ContentPart, 0, len(parts)), parts[:i]...)
		}
		if out != nil && !note {
			out = append(out, part)
		}
	}
	if out == nil {
		return parts
	}
	return out
}

// TextWithoutImageSourceNotes is parts' own text as a reader sees it: the text
// parts joined, with the request-only line naming each image's file left out.
// Anything that draws or measures a message from its parts uses it — the
// subagent's delivered card, a queue preview — because that line belongs to
// the request, not to the person.
func TextWithoutImageSourceNotes(parts []ContentPart) string {
	return TextContent(WithoutImageSourceNotes(parts)...)
}

// ImageOnlyUserText is what a message that attached images and said no words
// sends the model, on every surface: a turn, a steer, a message to a subagent.
const ImageOnlyUserText = "Please analyze the attached image."

// CarriesOnlyImages reports whether parts is a message that carries images and
// nothing the person typed: no text part but the line naming each image's file
// (ImageSourceNote). It is what tells a surface to send ImageOnlyUserText
// instead of the "[Image #N]" its queue shows.
func CarriesOnlyImages(parts []ContentPart) bool {
	hasImage := false
	for _, p := range WithoutImageSourceNotes(parts) {
		switch p.Type {
		case ContentTypeImageBase64, ContentTypeImageURL:
			hasImage = true
		case ContentTypeText:
			if strings.TrimSpace(p.Text) != "" {
				return false
			}
		}
	}
	return hasImage
}

// ImageFile reads path and returns it as an image ContentPart under the same
// budget the tool paths use: a file within FOREBRAIN_IMAGE_MAX_BYTES (default
// 3 MiB) is sent byte-for-byte; a larger one is downscaled by the fixed
// ladder; one over the decode ceiling is refused with an actionable error.
// Attachments are user-authored, so the ladder's verbatim-first step is what
// keeps ordinary pastes and screenshots bit-identical to before.
func ImageFile(path string) (ContentPart, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ContentPart{}, fmt.Errorf("ImageFile: read %q: %w", path, err)
	}
	mimeType := ImageMIMEType(path, data)
	if mimeType == "" {
		return ContentPart{}, fmt.Errorf("ImageFile: unsupported image type for %q; convert it to png or jpeg first", path)
	}
	part, _, err := ImagePartWithin(path, mimeType, data, 0)
	return part, err
}

// ImageMIMEType names the MIME type of image bytes by sniffing the first 512
// bytes. Only the four formats every provider accepts are named; bytes that
// are a different image type (bmp, tiff…) or not an image at all report "",
// so a caller can tell "an image we can send" from everything else. The
// sniff is authoritative — a valid file of these formats always names itself
// by its magic bytes — and the file extension is never consulted: a fallback
// could only ever relabel bytes that are not that image (text named .png, a
// truncated header), sending junk to a provider or past an image-only gate.
// path is not read; it stays in the signature for the callers that have one.
func ImageMIMEType(path string, data []byte) string {
	sniff := data
	if len(sniff) > 512 {
		sniff = sniff[:512]
	}
	switch sniffed := http.DetectContentType(sniff); sniffed {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return sniffed
	}
	return ""
}

// FileBase64 returns a ContentPart carrying a non-image file a model takes
// natively — a PDF, audio, video — as base64 bytes. name labels it for the
// protocols that carry a file name; mimeType says which kind of file it is
// (NativeMediaKindOfMIME reads it). data must be the standard base64 encoding
// of the raw bytes.
func FileBase64(name, mimeType, data string) ContentPart {
	return ContentPart{
		Type:       ContentTypeFileBase64,
		FileBase64: data,
		FileName:   strings.TrimSpace(name),
		MIMEType:   strings.TrimSpace(mimeType),
	}
}

// FileFromPath reads path and returns it as a file part for a model that takes
// it natively, or an error when it is not a kind of file this build sends that
// way (an image has ImageFile; anything else stays the text an attachment has
// always degraded to) or is larger than NativeMediaInlineLimit.
//
// The type comes from the bytes, never the extension, for the reason
// ImageMIMEType gives: an extension can only relabel bytes, and a file sent
// under the wrong type is rejected as a whole request. The part is stamped with
// path, so persistence stores the same file_reference an image does and a
// replay re-derives the identical part from the same bytes.
func FileFromPath(path string) (ContentPart, error) {
	path = strings.TrimSpace(path)
	data, err := os.ReadFile(path)
	if err != nil {
		return ContentPart{}, fmt.Errorf("FileFromPath: read %q: %w", path, err)
	}
	mimeType := NativeMediaMIMEType(path, data)
	if mimeType == "" {
		return ContentPart{}, fmt.Errorf("FileFromPath: %q is not a PDF, an audio file or a video this build sends natively", path)
	}
	if len(data) > NativeMediaInlineLimit {
		return ContentPart{}, fmt.Errorf("%w: %d MiB, and the largest one sent inline is %d MiB",
			ErrNativeMediaTooLarge, len(data)>>20, NativeMediaInlineLimit>>20)
	}
	part := FileBase64(filepath.Base(path), mimeType, base64.StdEncoding.EncodeToString(data))
	part.SourcePath = path
	return part, nil
}

// FunctionCall holds the name and JSON-encoded arguments of a tool invocation.
type FunctionCall struct {
	// Name is the name of the tool being called.
	Name string
	// Arguments is the raw JSON-encoded argument object.
	Arguments string
}

// ToolCall represents a single tool invocation requested by the model.
type ToolCall struct {
	// ID is the opaque identifier assigned by the model to correlate this call with its result.
	ID string
	// Type is the tool type (always ToolTypeFunction for function tools).
	Type string
	// Function holds the name and arguments for this call.
	Function FunctionCall
}

// Message is a single turn in a conversation between a user, assistant, or tool.
type Message struct {
	// Role is the participant role: one of RoleSystem, RoleUser, RoleAssistant, RoleTool.
	Role string
	// Parts holds the multimodal content of the message.
	// For simple text messages this will be a single ContentPart with Type ContentTypeText.
	Parts []ContentPart
	// ToolCalls holds tool invocations requested by the assistant.
	// Only populated on assistant messages.
	ToolCalls []ToolCall
	// ToolCallID is the ID of the ToolCall this message is a response to.
	// Only set on tool-result messages (Role == RoleTool).
	ToolCallID string
	// Name is an optional participant name, used by some providers.
	Name string
	// ReasoningModel is the model that produced the reasoning an assistant
	// message carries in Name (the Prefix carry). An adapter replays that
	// reasoning only to the same model: another model never wrote it, and a
	// provider that does not accept the field refuses the whole request.
	// Empty is a carry recorded before this field existed, replayed as it
	// always was.
	ReasoningModel string `json:"reasoning_model,omitempty"`
	// Origin names who wrote this message on the person's behalf — a heartbeat,
	// a scheduled task, a peer session (state.MessageOrigin*). It is
	// persistence metadata only: the turn's user row keeps it so a surface can
	// say where the message came from, and no provider adapter may read it or
	// serialize it into a request. The model is sent exactly what the same text
	// typed by hand would send.
	Origin string `json:"origin,omitempty"`
	// DisplayText is what the person typed, when it differs from the text the
	// model reads — a skill command's line against the request it expanded
	// into. It is persistence metadata only, like Origin: the user row's
	// content column carries it so a replay shows the command the person
	// entered, while PartsJSON keeps the model's parts. No provider adapter
	// may read it or serialize it into a request.
	DisplayText string `json:"display_text,omitempty"`
	// IsMeta marks a user-role message as a meta/attachment message (e.g.
	// plan-mode reminders, project-context addenda) rather than genuine user
	// input. Meta messages are persisted to the transcript and treated as context, but are not
	// real user turns. LLM adapters serialize meta messages as ordinary user
	// messages - IsMeta is an internal-only marker that never reaches the API.
	IsMeta bool
	// Ephemeral marks a message that is re-derived for every request and must
	// never be written to the session transcript. It is sent to the model but
	// excluded from persistence, so a turn that is retried (or fails and is
	// re-sent) cannot accumulate copies of it in the stored history. Used for
	// per-turn injections such as the explicit skill activation block, which is
	// rebuilt from the slash-command context on each request.
	Ephemeral bool
	// Compaction is set instead of Role/Parts for an opaque remote-compaction
	// checkpoint item. Providers that do not support remote compaction ignore it.
	Compaction *CompactionState `json:"compaction,omitempty"`
	// AgentMessage preserves a Responses API multi-agent message as a native
	// input item across remote compaction and checkpoint resume.
	AgentMessage *AgentMessageState `json:"agent_message,omitempty"`
	// ToolExecutionTiming is internal metadata for tool-result messages. Provider
	// adapters project only model-visible fields and must not serialize it into
	// model requests.
	ToolExecutionTiming *ExecutionTiming `json:"tool_execution_timing,omitempty"`
	// ToolDisplay preserves the exact user-visible completion card separately
	// from the model-facing tool result. Write tools, for example, return only
	// "ok" to the model while their live card contains a diff. Session
	// persistence stores this metadata in PartsJSON; providers must never see it.
	ToolDisplay *ToolDisplayState `json:"-"`
	// MemoryCitation preserves provider-invisible provenance parsed from hidden
	// assistant citation markup. Provider adapters must never serialize it.
	MemoryCitation *MemoryCitation `json:"-"`
}

// MemoryCitation identifies the memory excerpts and source conversations used
// by an assistant response.
type MemoryCitation struct {
	Entries    []MemoryCitationEntry `json:"entries"`
	RolloutIDs []string              `json:"rollout_ids"`
}

type MemoryCitationEntry struct {
	Path      string `json:"path"`
	LineStart int    `json:"line_start"`
	LineEnd   int    `json:"line_end"`
	Note      string `json:"note"`
}

type ToolDisplayState struct {
	ToolMetaJSON string
	// FactsJSON is the versioned structured card facts (tool.CardFacts),
	// marshaled once by the engine and stored verbatim: the only display data
	// a row carries (owner ruling 2026-12-16, plan 521E). Provider-invisible:
	// adapters never serialize it.
	FactsJSON string
}

type AgentMessageState struct {
	ID        string                `json:"id,omitempty"`
	Author    string                `json:"author"`
	Recipient string                `json:"recipient"`
	Content   []AgentMessageContent `json:"content"`
}

type AgentMessageContent struct {
	Type             string `json:"type"`
	Text             string `json:"text,omitempty"`
	EncryptedContent string `json:"encrypted_content,omitempty"`
}

// PreservedSkillLead opens the meta user message a compaction appends to keep
// the instructions of the skills the conversation activated (pkg/assembly).
// Two layers key on this exact line: the compactor recognizes its own earlier
// output by it, and the memory transcript leaves the message out by it, so
// skill instructions are never extracted as something the user said. Change it
// only with both callers in view.
const PreservedSkillLead = "These skills are active in this conversation; their instructions remain in force:"

// ExplicitSkillActivationLead opens the meta user message that carries a skill
// the person selected by name — a turn that starts with /<skill> …, or a
// steer that carries one. The runner builds that message from it (pkg/run),
// the compactor recognizes the message by it so the instructions survive a
// mid-turn compaction (pkg/assembly), and the memory transcript leaves it out
// by it so the instructions are never extracted as something the user said
// (pkg/memory) — the same three-way contract PreservedSkillLead has. The lead
// paragraph ends at the first blank line; what follows is the rendered <skill>
// block. Change it only with all three callers in view.
const ExplicitSkillActivationLead = "The user selected the `"

// TextContent returns the concatenation of all text parts in the message.
func (m Message) TextContent() string {
	return TextContent(m.Parts...)
}

// TextContent returns the concatenation of all text parts across the given ContentParts.
func TextContent(parts ...ContentPart) string {
	var sb strings.Builder
	for i, p := range parts {
		if p.Type == ContentTypeText {
			if i > 0 && sb.Len() > 0 {
				sb.WriteByte('\n')
			}
			sb.WriteString(p.Text)
		}
	}
	return sb.String()
}

// Message role constants.
const (
	// RoleSystem is the role for system (instruction) messages.
	RoleSystem = "system"
	// RoleDeveloper is the role for developer instructions. Providers that do not
	// support a developer role must map it to their closest instruction role.
	RoleDeveloper = "developer"
	// RoleUser is the role for user messages.
	RoleUser = "user"
	// RoleAssistant is the role for assistant (model) messages.
	RoleAssistant = "assistant"
	// RoleTool is the role for tool-result messages.
	RoleTool = "tool"
	// ToolTypeFunction is the tool type string for function-style tools.
	ToolTypeFunction = "function"
)

// SystemMessage constructs a system-role Message containing a single text part.
func SystemMessage(text string) Message {
	return Message{Role: RoleSystem, Parts: []ContentPart{Text(text)}}
}

// UserMessage constructs a user-role Message from the given content parts.
func UserMessage(parts ...ContentPart) Message {
	return Message{Role: RoleUser, Parts: parts}
}

// AssistantMessage constructs an assistant-role Message from the given parts and optional tool calls.
func AssistantMessage(parts []ContentPart, toolCalls ...ToolCall) Message {
	return Message{Role: RoleAssistant, Parts: parts, ToolCalls: toolCalls}
}

// ToolResultMessage constructs a tool-role Message carrying the result of a tool call.
func ToolResultMessage(toolCallID string, parts ...ContentPart) Message {
	return Message{Role: RoleTool, ToolCallID: toolCallID, Parts: parts}
}

// Usage holds token consumption figures from a single LLM call.
type Usage struct {
	// InputTokens is the number of tokens in the prompt sent to the model.
	InputTokens int
	// OutputTokens is the number of tokens produced by the model.
	OutputTokens int
	// CacheCreationInputTokens is the number of input tokens written to the
	// provider prompt cache for this response.
	CacheCreationInputTokens int
	// CacheReadInputTokens is the number of input tokens read from the provider
	// prompt cache for this response.
	CacheReadInputTokens int
}

// Result represents the output of an LLM execution, including the assistant message and any tool calls.
type Result struct {
	Message *Message
	// StopReason is why the provider stopped this response, normalized:
	// StopReasonOutputLimit when the output budget ran out (the response may
	// then be a fragment), otherwise the provider's own finish reason, "" when
	// it named none. Adapters set it so the engine can tell "the model chose
	// to say nothing" apart from "the model was cut off".
	StopReason string
	// Usage holds token counts for the settled attempt of this call: the
	// request the conversation is now standing at. May be nil when the
	// provider does not return usage information. The billing view that
	// includes every retried attempt lives on the UsageAccumulator (and, for
	// a failed request, on the merged total the error carries) — not here.
	Usage *Usage
	// BilledUsage is every physical request this call made, which a
	// length-continue makes several of by re-sending the whole prompt per
	// round: the billing view of this call. Nil when it equals Usage (the
	// ordinary one-request case). Occupancy readers (the footer gauge, the
	// compaction threshold, the overhead calibration, the window bound) use
	// Usage; billing readers (the attempt ledger, run totals, the prefix
	// hit-rate) use Billed().
	BilledUsage *Usage
	// Attempts is the number of physical model requests this call took:
	// every retry of the same logical request counts as its own attempt.
	// 0 means unknown; callers that count requests treat it as 1.
	Attempts int
	// Session, when non-nil, carries the full message array accumulated by an
	// orchestration wrapper (e.g. toolOrchestrationLLM) that runs its own
	// internal tool-calling loop. The agent uses this to replace its session so
	// that intermediate tool calls and results are included in the final
	// Result.Session and persisted to the session store. When nil, callers fall
	// back to appending just Message to their session (the legacy behavior).
	Session []Message
}

// Billed returns the usage every physical request of this call was billed for:
// BilledUsage when the call made more than one, Usage otherwise. Nil-safe, and
// nil only when the call reported no usage at all.
func (r *Result) Billed() *Usage {
	if r == nil {
		return nil
	}
	if r.BilledUsage != nil {
		return r.BilledUsage
	}
	return r.Usage
}

// LLM is the minimal interface implemented by chat-model backends.
//
// Implementations are expected to accept a list of messages and return the next
// assistant message. Tools can be configured via WithTools.
type LLM interface {
	Execute(context.Context, []Message, []*Tool) (*Result, error)
}

// ProviderLLMRequest carries the configuration a registered provider plugin
// needs to construct an LLM client. The row's stored endpoint and params pass
// through verbatim; a login-backed plugin ignores the key and uses its own
// credential store.
type ProviderLLMRequest struct {
	Provider        string
	Model           string
	APIKey          string
	BaseURL         string
	APIPath         string
	MaxOutputTokens int
	ParamsJSON      []byte
}

// ProviderLLMFactory constructs an LLM client for one provider. Factories are
// installed by local subscription plugins (RegisterProviderFactory) and called
// by the run configuration when NewLLMFromYAML meets a provider it has no
// built-in branch for.
type ProviderLLMFactory func(req ProviderLLMRequest) (LLM, error)

var (
	providerFactoriesMu sync.RWMutex
	providerFactories   = map[string]ProviderLLMFactory{}
)

// RegisterProviderFactory installs the client constructor for a provider
// supplied by a local subscription plugin. Registering nil or an empty provider
// is a no-op; re-registering a provider replaces its factory.
func RegisterProviderFactory(provider string, factory ProviderLLMFactory) {
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == "" || factory == nil {
		return
	}
	providerFactoriesMu.Lock()
	providerFactories[p] = factory
	providerFactoriesMu.Unlock()
}

// UnregisterProviderFactory removes a provider's registered factory. A test
// that installs one restores the registry with it, so a provider is
// login-backed only for the test that says so; an unknown provider is a no-op.
func UnregisterProviderFactory(provider string) {
	p := strings.ToLower(strings.TrimSpace(provider))
	providerFactoriesMu.Lock()
	delete(providerFactories, p)
	providerFactoriesMu.Unlock()
}

// HasProviderFactory reports whether a provider has a registered factory.
func HasProviderFactory(provider string) bool {
	p := strings.ToLower(strings.TrimSpace(provider))
	providerFactoriesMu.RLock()
	_, ok := providerFactories[p]
	providerFactoriesMu.RUnlock()
	return ok
}

// BuildProviderLLM runs the provider's registered factory. The bool reports
// whether a factory existed at all, so a caller without one falls through to
// its own handling instead of mistaking that for an error.
func BuildProviderLLM(req ProviderLLMRequest) (LLM, bool, error) {
	p := strings.ToLower(strings.TrimSpace(req.Provider))
	providerFactoriesMu.RLock()
	factory, ok := providerFactories[p]
	providerFactoriesMu.RUnlock()
	if !ok {
		return nil, false, nil
	}
	req.Provider = p
	client, err := factory(req)
	return client, true, err
}

// StructuredOutputSpec requests provider-enforced JSON output matching Schema.
// Strict must be honored by implementations; an implementation that cannot
// enforce the schema must return an error instead of prompt-parsing a fallback.
type StructuredOutputSpec struct {
	Name        string
	Description string
	Schema      map[string]any
	Strict      bool
}

// StructuredOutputLLM is implemented only by providers that can enforce a JSON
// schema for the final assistant output.
type StructuredOutputLLM interface {
	ExecuteStructured(context.Context, []Message, StructuredOutputSpec) (*Result, error)
}

// CompactResult is a complete replacement history returned by a provider.
type CompactResult struct {
	Messages []Message
	Usage    *Usage
}

// ContextCompactor is implemented by providers with native context compaction.
// Callers must replace, not append to, their active history with Messages.
//
// A native checkpoint is provider-private: it holds an opaque item only the
// provider that issued it can replay. A caller that will next send the request
// to another provider must summarize locally instead.
type ContextCompactor interface {
	Compact(context.Context, []Message, []*Tool) (*CompactResult, error)
}

// LLMMiddleware wraps an LLM, decorating its Execute method with additional behavior.
//
// Use Use to compose multiple middlewares around a base LLM.
// Middleware order is preserved: Use(base, m1, m2) means m1 is the outermost layer and
// runs first, delegating to m2, which delegates to base.
type LLMMiddleware func(next LLM) LLM

// Use wraps base with the provided middlewares, returning a new LLM.
//
// Middlewares are applied in order: the first middleware listed is the outermost layer.
// For example, Use(base, logging, ratelimit) produces logging(ratelimit(base)).
func Use(base LLM, middlewares ...LLMMiddleware) LLM {
	result := base
	for i := len(middlewares) - 1; i >= 0; i-- {
		result = middlewares[i](result)
	}
	return result
}
