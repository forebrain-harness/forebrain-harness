package run

import (
	"context"
	"encoding/base64"
	"log/slog"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// pageCount is the composition root's page counter (Deps.PageCount), or nil
// on a Runner assembled without one: its PDF attachments are then estimated
// by the conservative bound.
func (r *Runner) pageCount() func(path string, data []byte) (int, error) {
	if r == nil || r.Deps == nil {
		return nil
	}
	return r.Deps.PageCount
}

// stampFilePartEstimate records on part what the file it carries costs the
// model — its page count × llm.ImageTokens — so the occupancy estimate reads
// a PDF by its pages the way a provider bills it, not by its bytes. The count
// is taken on the part's own bytes, the same bytes a stored reference
// replays, so a live attachment and every later replay of it estimate alike.
//
// A nil counter, a file that is not a PDF, or a PDF the counter cannot open
// (encrypted, damaged) leaves the part alone, and llm.FilePartTokens then
// answers the conservative bound: a PDF nobody can count is over-read once
// rather than under-read until the provider overflows.
func stampFilePartEstimate(ctx context.Context, part *llm.ContentPart, pageCount func(path string, data []byte) (int, error)) {
	if pageCount == nil || part.Type != llm.ContentTypeFileBase64 || part.EstimatedTokens > 0 {
		return
	}
	if llm.NativeMediaKindOfMIME(part.MIMEType) != llm.MediaKindPDF {
		return
	}
	data, err := base64.StdEncoding.DecodeString(part.FileBase64)
	if err != nil {
		slog.DebugContext(ctx, "estimate: a file part's bytes do not decode; estimating by size", "path", part.SourcePath, "err", err)
		return
	}
	pages, err := pageCount(part.SourcePath, data)
	if err != nil {
		slog.DebugContext(ctx, "estimate: page count failed; estimating by size", "path", part.SourcePath, "err", err)
		return
	}
	part.EstimatedTokens = max(pages, 1) * llm.ImageTokens
}
