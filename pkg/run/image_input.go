package run

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// ImageInputRefusedCode is the stable wire code of a turn refused because the
// session model cannot take an image the request would carry. A surface that
// renders the refusal in the viewer's language keys off it.
const ImageInputRefusedCode = "image_input_unsupported"

// ImageRejectedCode is the wire code of a turn refused because this
// conversation's model already refused an image on it — the provider's own
// rejection, remembered, rather than a catalog lookup. The two say different
// things to the reader and the same thing about the way out (/model).
const ImageRejectedCode = "image_rejected_by_provider"

// ImageInputRefusedError is a turn refusal: the session model (Provider/Model)
// does not accept image input — because the catalog says so, or because it
// already refused one in this conversation — and the request would carry an
// image. The message it refused is kept; only the request is withheld.
//
// Observed marks the second case: nothing was looked up, a provider rejection on
// this same model was remembered, and Reason is the sentence it gave. Both cases
// end in the same recovery, which is why this is one type.
type ImageInputRefusedError struct {
	Provider string
	Model    string
	Reason   string
	Observed bool
}

func (e *ImageInputRefusedError) Error() string {
	name := e.Model
	if e.Provider != "" {
		name = e.Provider + "/" + e.Model
	}
	sentence := fmt.Sprintf("the session model %s does not accept image input and this conversation contains images; the message is kept, switch model with /model and continue", name)
	if e.Observed {
		sentence = fmt.Sprintf("the session model %s already refused an image in this conversation and this request would carry one; the message is kept, switch model with /model and continue", name)
	}
	if reason := strings.TrimSpace(e.Reason); reason != "" {
		sentence += fmt.Sprintf(" (provider said: %s)", reason)
	}
	return sentence
}

// Code is the stable wire code of this refusal: the catalog answer and the
// remembered rejection are different facts, so a surface can say either in the
// viewer's own language.
func (e *ImageInputRefusedError) Code() string {
	if e == nil || !e.Observed {
		return ImageInputRefusedCode
	}
	return ImageRejectedCode
}

// ImageInputRefusal returns the reason this session's model may not be handed
// an image, or "" when it may.
//
// The gate exists so a genuinely text-only model answers with an actionable
// sentence instead of the provider rejecting the request with a 400 after the
// pixels are already on the wire. It is deliberately fail-open: a model the
// catalog does not know (a custom base_url with a custom model name) is
// allowed, because a stale or absent catalog entry cannot be told from a
// correct "no", and refusing an endpoint that actually accepts images is worse
// than sending one request it rejects.
//
// The catalog is a static table that can lag a provider, so when the reason to
// refuse is wrong the fix is the data (assets/models.json), never this
// predicate; the refusal itself is written to be one step recoverable (it
// names the model and points at /model).
func (r *Runner) ImageInputRefusal(ctx context.Context) string {
	provider, model, refused := imageInputRefusedModel(ctx, r)
	if !refused {
		return ""
	}
	name := model
	if provider != "" {
		name = provider + "/" + model
	}
	return fmt.Sprintf("the session model %s does not accept image input; switch model with /model, then read the image again", name)
}

// ImageTurnRefusal is the image-input gate for a whole user turn. It returns
// *ImageInputRefusedError when this session's model does not accept image
// input and the request would carry an image — one the message attaches, or
// one already in the conversation, whether the user attached it or a tool read
// it — and nil when the turn may proceed.
//
// The image is never dropped to let a text-only model answer, and the
// refusal is not a lost message: the caller still stores the message and only
// withholds the request, so after /model the conversation continues with every
// image in it. The judgement is the same fail-open catalog check as
// ImageInputRefusal; a stored image whose file can no longer be read is not
// counted, since no request would carry it.
//
// The second half of the judgement is what this conversation already learned the
// hard way: a provider that refused an image here is remembered for the model
// that refused it (see withImageRefusalRecorder), so the same request is not
// sent again to be refused again. That record is coarse — "this conversation,
// this provider+model, cannot take pictures" — because the refusal never says
// which image it meant.
func ImageTurnRefusal(ctx context.Context, r *Runner, sessionID string, attachesImage bool) error {
	sid := strings.TrimSpace(sessionID)
	if sid != "" && strings.TrimSpace(llm.AgentSessionIDFromContext(ctx)) == "" {
		ctx = llm.WithAgentSessionID(ctx, sid)
	}
	provider, model, refused := imageInputRefusedModel(ctx, r)
	if !refused {
		// The catalog has nothing against this model; the conversation's own
		// record may still. Same precondition either way: a text-only turn is
		// never withheld, because no refusal was ever paid for it.
		provider, model = r.agentModelFor(ctx)
		provider, model = strings.TrimSpace(provider), strings.TrimSpace(model)
		if reason, recorded, err := recordedImageRefusal(ctx, r, sid, provider, model); err == nil && recorded {
			if attachesImage || sessionHistoryCarriesImage(ctx, r, sid) {
				return &ImageInputRefusedError{Provider: provider, Model: model, Reason: reason, Observed: true}
			}
		}
		return nil
	}
	if !attachesImage && !sessionHistoryCarriesImage(ctx, r, sid) {
		return nil
	}
	return &ImageInputRefusedError{Provider: provider, Model: model}
}

// recordedImageRefusal reads what this conversation recorded about the exact
// provider+model in force. A read error is not a refusal: the record is an
// optimization, and a missing one costs one request, never a turn.
func recordedImageRefusal(ctx context.Context, r *Runner, sessionID, provider, model string) (string, bool, error) {
	if r == nil || r.Deps == nil || r.SessionStore == nil || sessionID == "" || provider == "" || model == "" {
		return "", false, nil
	}
	return r.SessionStore.MediaRefusal(ctx, sessionID, provider, model, mediaKindImage)
}

// withImageRefusalRecorder installs the one observer the run layer needs: a
// refusal the heal ladder met is (a) remembered for this conversation and the
// model that produced it, and (b) published once as this run's image_rejected
// event, so a surface can say what happened instead of leaving the reader to
// wonder why the picture was ignored. Without it a conversation carrying one
// unsendable image pays for that refusal on every turn and nobody is told.
//
// Both halves are best-effort: a lost row costs one request and a lost event
// costs one line — never a turn. The observer runs before the degraded retry, so
// the note the surfaces draw arrives before the answer it explains.
func withImageRefusalRecorder(ctx context.Context, r *Runner, sessionID string) context.Context {
	if ctx == nil || r == nil || sessionID == "" {
		return ctx
	}
	// Resolved once, here, where the turn's model selection is already in the
	// context: the same call the gate makes, so the row and the lookup that
	// reads it back cannot disagree about which model it is about. A
	// subagent's requests go to its own model (a reviewer the user picked, a
	// typed subagent's chain), so its refusal is that model's, never the
	// conversation's.
	provider, model := r.agentModelFor(ctx)
	provider, model = strings.TrimSpace(provider), strings.TrimSpace(model)
	runID := strings.TrimSpace(tool.RunIDFromContext(ctx))
	return llm.WithImageRefusalObserver(ctx, func(ctx context.Context, reason string) {
		// The ledger row comes first, as everywhere else: the discarded
		// request is a physical model request this run paid for, and it is
		// the row that explains the degraded resend beside it. The ctx the
		// heal hands in is the request's own — the per-call ledger state
		// rides it, so the row lands on the right call.
		r.attemptLedger.noteDiscarded(ctx, reason)
		// The write outlives a cancelled turn on purpose: the refusal happened,
		// and the record is what stops the next turn paying for it again.
		storeCtx := context.WithoutCancel(ctx)
		if err := r.SessionStore.RecordMediaRefusal(storeCtx, sessionID, provider, model, mediaKindImage, reason); err != nil {
			// Debug, not Warn: this repeats every turn a refused image stays in
			// the conversation, and nothing the reader could do would fix it.
			slog.DebugContext(ctx, "remember a provider image refusal", "session", sessionID, "provider", provider, "model", model, "err", err)
		}
		if runID == "" {
			// No run, no event: an injected id would be a second line every
			// turn. The row above is what makes the next turn quiet anyway.
			return
		}
		// The fixed id is the whole of the idempotence: one run refuses once as
		// far as the surfaces are concerned, however many tool-loop requests it
		// takes. The store's (session_id, event_id) conflict drops the repeat,
		// and both surfaces dedupe on the id before drawing it.
		_ = r.publishSurfaceEvent(ctx, event.NewRunEvent(
			"image-rejected:"+runID, runID, sessionID, event.RunEventImageRejected,
			event.ImageRejectedPayload{
				Code:      ImageRejectedCode,
				Provider:  provider,
				Model:     model,
				ModelName: llm.ListingDisplayName(provider, model),
				// The row this request goes to is read the same way the
				// pair above is (agentModelFor / agentModelRowFor agree), so
				// the surface names a custom row by its data provider.
				CatalogProvider: r.catalogProviderForRow(r.agentModelRowFor(ctx)),
				Reason:          reason,
			},
			time.Now(),
		))
	})
}

// sessionHistoryCarriesImage reports whether the next request of the session
// would replay an image. It reads the stored references and at most the head
// of each file they name — never the pictures themselves: the question is
// whether a request would carry one, and rehydrating to answer it decoded,
// downscaled and base64-encoded every image in the conversation on every
// turn that asked. transcriptCarriesFileReference is the same rule for the
// non-image half. An image stored inline in parts_json is answered from the
// parsed parts, not from a reference — there is no reference.
func sessionHistoryCarriesImage(ctx context.Context, r *Runner, sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if r == nil || r.Deps == nil || r.SessionStore == nil || sid == "" {
		return false
	}
	entries, err := r.SessionStore.ListTranscriptMessagesWithRefs(ctx, sid, 5000)
	if err != nil {
		return false
	}
	media := NativeMediaKinds(ctx, r, sid)
	for _, entry := range entries {
		// An image stored inline in parts_json replays as-is on rows whose parsed
		// parts keep image parts (ParseMessageParts image case,
		// pkg/state/message_parts.go:563-576; assistant parts kept by
		// llm.AssistantMessage, message_parts.go:396-402 and llm.go:489-491;
		// system rows are already flattened to text at message_parts.go:413-414).
		// The old gate scanned rebuilt parts on every row, so this inline scan
		// runs BEFORE the reference-only role filter below: skipping it for
		// assistant rows would under-refuse inline images there. /migrate writes
		// inline blocks (pkg/migrate/parse.go:445/:449, codex_parse.go:432,
		// workbuddy_parse.go:263, zcode_parse.go:583/:604) and so does
		// contentBlocksJSON when SourcePath is empty (pkg/state/usage.go:191),
		// and always for URL parts (usage.go:145). Inline blocks have no
		// file_reference for the loop below to see.
		for _, part := range entry.Message.Parts {
			if part.Type == llm.ContentTypeImageBase64 || part.Type == llm.ContentTypeImageURL {
				return true
			}
		}
		// References only rehydrate into parts on user and tool rows
		// (rehydrateMessageFileMedia's guard, transcript.go:447), so a reference
		// on an assistant or system row never becomes a part.
		if entry.Message.Role != llm.RoleUser && entry.Message.Role != llm.RoleTool {
			continue
		}
		for _, ref := range entry.FileRefs {
			if historyRefCarriesAnImage(ctx, r.FileResolver, ref, media) {
				return true
			}
		}
	}
	return false
}

// imageSniffBytes is what llm.ImageMIMEType and llm.NativeMediaMIMEType each
// look at. Both sniffs are documented authoritative on the head alone, so the
// gate never reads past it: it is asking whether a request would carry a
// picture, not building the picture.
const imageSniffBytes = 512

// readFileHead opens path and returns its first n bytes. ok is false when the
// file cannot be opened at all — the same fact that makes
// rehydrateMessageFileMedia substitute an unsendable note, and the one the
// gate's "a stored image whose file is gone is not counted" rule rests on.
func readFileHead(path string, n int) ([]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	head := make([]byte, n)
	read, _ := f.Read(head)
	return head[:read], true
}

// historyRefCarriesAnImage answers, from a stored reference alone, whether
// rehydrateMessageFileMedia would put an image part where that reference's
// placeholder sits. It mirrors the rehydrator's branch order —
// transcript.go:446-542 — and reads at most the first 512 bytes of the file,
// because both MIME sniffs are authoritative on the head.
//
// Where it is coarser than the rehydrator it errs one way only — over-counting
// (false positive), never under-counting: it does not run the encoding ladder
// (so a header-valid image over llm.MaxImageDecodeBytes, an over-budget or
// oversized webp, an image over the pixel ceiling, or bytes corrupt past the
// header are counted where the rehydrator substitutes an
// llm.UnsendableImageNote), it does not re-check placeholder presence, and on
// tool rows it sniffs bytes where the rehydrator feeds a stored non-four
// image/* MIME straight to ImagePartWithin. All three disagreements refuse a
// turn in a conversation that is already refusing, with the sentence that
// says how out; under-counting would send pixels to a model that cannot take
// them and pay a provider 400. An empty ImageMIMEType on the 512-byte head is
// decisive the safe way: llm.ImageFile names no type then (llm.go:228-231) and
// ImagePartWithin either refuses the stored MIME or fails decode
// (image_scale.go:94-145), so an empty sniff never hides a real image part.
func historyRefCarriesAnImage(ctx context.Context, resolver FileReferenceResolver, ref state.FileRefInfo, media llm.NativeMediaKinds) bool {
	mime := strings.TrimSpace(ref.MIMEType)
	if mime != "" && !strings.HasPrefix(mime, "image/") {
		// A PDF, an audio clip or a video replays as a file part when the
		// model takes that kind, and as the placeholder it has always been
		// otherwise. Neither is an image (transcript.go:459-468).
		return false
	}
	if resolver == nil {
		return false
	}
	absPath, ok := resolver.ResolveFilePath(ctx, ref.FileID)
	if !ok {
		// An unresolved reference keeps its placeholder (transcript.go:475-479).
		return false
	}
	head, ok := readFileHead(absPath, imageSniffBytes)
	if !ok {
		return false
	}
	if mime == "" && media.Any() {
		// An untyped reference is asked which of the two it is, native media
		// first, exactly as the rehydrator asks it (transcript.go:469 and
		// :604-608).
		if kind := llm.NativeMediaKindOfMIME(llm.NativeMediaMIMEType(absPath, head)); media.Has(kind) {
			return false
		}
	}
	// llm.ImageFile names no type for bytes that are not one of the four
	// formats it sends, and llm.ImagePartWithin refuses the same four's
	// complement — so an empty sniff here is the rehydrator's own "not an
	// image part" (llm.go:229-231, image_scale.go:94-103).
	return llm.ImageMIMEType(absPath, head) != ""
}

// imageInputRefusedModel names this session's model when the catalog says it
// does not accept image input, and reports refused=false when it does, when
// the catalog does not know it, or when there is no model to judge.
func imageInputRefusedModel(ctx context.Context, r *Runner) (provider, model string, refused bool) {
	if r == nil {
		return "", "", false
	}
	// The turn carries the conversation's own model choice; outside a turn the
	// session's stored row decides (a web session may run on a model other
	// than the runner's default), then the runner's current selection. A
	// subagent is judged by the model its requests go to.
	provider, model = r.agentModelFor(ctx)
	provider, model = strings.TrimSpace(provider), strings.TrimSpace(model)
	if model == "" {
		return "", "", false
	}
	hit, ok := r.modelHitFor(ctx)
	if !ok || hit.SupportsAttachments {
		// Unknown model: fail open.
		return "", "", false
	}
	return provider, model, true
}
