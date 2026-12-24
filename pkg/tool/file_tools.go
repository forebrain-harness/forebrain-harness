// File tools: read, write, edit, patching, locking, and edit style.
package tool

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/pdf"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

var blockedReadDevicePaths = map[string]struct{}{
	"/dev/zero":    {},
	"/dev/random":  {},
	"/dev/urandom": {},
	"/dev/full":    {},
	"/dev/stdin":   {},
	"/dev/tty":     {},
	"/dev/console": {},
	"/dev/stdout":  {},
	"/dev/stderr":  {},
	"/dev/fd/0":    {},
	"/dev/fd/1":    {},
	"/dev/fd/2":    {},
}

const (
	// ReadFileMaxResultTokens is the ceiling on one read_file result. It is a
	// token budget rather than a byte one because what it protects is the
	// model's context, and 4 bytes of English and 1.5 bytes of Chinese cost
	// the same there; the number matches the platform's other read tools.
	ReadFileMaxResultTokens = 25000
	// ReadFileMaxLineChars caps one line inside a result. Without it a
	// minified JSON or a bundle on a single line can never fit any window,
	// and "use offset/limit to read less" would be advice that cannot work.
	ReadFileMaxLineChars = 2000
)

// Offset and Limit are optional: resolveReadFileRange treats zero as "not
// given" (start of file / DefaultPageLimit). Tagging them `omitempty` keeps the
// schema honest about that instead of forcing the model to invent a page window
// for a file whose length it has not seen. Pages is the PDF analogue: "" means
// the first DefaultMaxPages pages, and parsePDFPages rejects anything the model
// could not correct in one step.
type FileReadInput struct {
	FilePath string `json:"file_path,omitempty" jsonschema_description:"Absolute or workspace-relative file path. Required unless paths is given."`
	Offset   int    `json:"offset,omitempty" jsonschema:"minimum=0" jsonschema_description:"Text: 0-based start line; omit for the first line. Past the end returns no content and names the file's line count."`
	Limit    int    `json:"limit,omitempty" jsonschema:"minimum=1" jsonschema_description:"Text: max lines, at most 200; a window past the end returns through the last line; a window over the read budget is shortened to what fits. Ignored for PDFs - use pages."`
	Pages    string `json:"pages,omitempty" jsonschema_description:"PDF only: 1-based page or range (\"7\", \"9-11\"), at most 5 pages per call; an end past the last page returns through the last page, a start past it returns no pages and names the document's page count. Omit for the first 5 pages."`
	// Paths reads several images in one call: the shape a search hit list
	// needs. Images only — a text path here is refused with a line pointing at
	// file_path, because a text read owns the read-baseline ledger and this
	// branch must not touch it. Order is the model's order; duplicates collapse.
	Paths []string `json:"paths,omitempty" jsonschema_description:"Several images in one call (images only, at most 5). Omit file_path when using paths; for text use file_path."`
}

func NewFileReadTool(st *State) (*llm.Tool, error) {
	return llm.NewTool(
		"read_file",
		"Use when you need a file's contents, or before any write/edit (required first). Read a text file with a 0-based offset and limit, or an image (png/jpeg/gif/webp) as an image, or a PDF as page images. Read the smallest useful span; a window over the one-read budget comes back shortened, with the offset the rest starts at.",
		func(ctx context.Context, in *FileReadInput) (any, error) {
			if st == nil {
				return "", fmt.Errorf("nil state")
			}
			if in == nil {
				in = &FileReadInput{}
			}
			if len(in.Paths) > 0 {
				// The nil on the error path is untyped on purpose: the
				// handler's result is an any, and a typed nil slice would
				// read as a returned (empty) part list.
				parts, err := readImageList(ctx, st, in.Paths)
				if err != nil {
					return nil, err
				}
				return parts, nil
			}
			resolution, err := authorizeRead(ctx, st, "read_file", in.FilePath)
			if err != nil {
				return "", err
			}
			abs := resolution.Abs
			skill, skillPath, skillRead := st.LoadedSkillMainFile(abs)
			skillName := strings.TrimSpace(skill.Name)
			// Preserve the skill identity even when the read itself fails. The
			// completion event then has enough information to render this as the
			// dedicated Skill card instead of falling back to a read_file card.
			if skillRead {
				CaptureToolOutput(ctx, skillReadOutput(skillName, skillPath))
			}
			raw, err := os.ReadFile(abs)
			if err != nil {
				return "", missingSkillFileError(st, in.FilePath, err)
			}
			// An image is not text: it has its own channel — the pixels go
			// straight to the model and the text carries a one-line note. An
			// image is never entered in the read ledger nor handed to the read
			// observers (those back "you can now edit this text" and the
			// language-server index). A session model that cannot take image
			// input is refused here, before the pixels are sent (see Step 4's
			// State.ImageInputRefusal); when no gate is installed this returns
			// "" and the read proceeds.
			imageByName := isImageFileExtension(strings.ToLower(filepath.Ext(abs)))
			if mime := llm.ImageMIMEType(abs, raw); mime != "" || imageByName {
				if refusal := st.ImageInputRefusal(ctx); refusal != "" {
					return nil, errors.New(refusal)
				}
			}
			// 0 = DefaultMaxImageBytes + $FOREBRAIN_IMAGE_MAX_BYTES, the
			// documented operator knob (llm.resolveImageBudget), not a
			// frozen constant.
			part, res, err := imageReadPart(abs, raw, 0)
			if err != nil {
				return nil, err
			}
			if res.MIMEType != "" {
				CaptureToolOutput(ctx, ImageReadOutput(abs, in.FilePath, res))
				return []llm.ContentPart{llm.Text(imageReadNote(abs, res)), part}, nil
			}
			// A PDF is not text either. Its pages are rendered to images and
			// handed back the way a read image is: a note naming the document and
			// the pages shown, then one pixel part per rendered page. The page
			// PNGs are written beside the other tool-result spills so a surface
			// can fetch them by path (the raw endpoint serves images only, and a
			// rendered page lives only in memory). A session model that cannot
			// take image input is refused here, before anything is rendered — the
			// same gate the image branch above consults.
			if strings.EqualFold(filepath.Ext(abs), ".pdf") {
				if refusal := st.ImageInputRefusal(ctx); refusal != "" {
					return nil, fmt.Errorf("read_file cannot read PDF %q: %s", abs, refusal)
				}
				// The input cap is judged before anything is parsed: PDFium keeps
				// its own parse copy beside these bytes, so an oversized document
				// would cost multiples of its size before the 5-page cap limits
				// anything. The renderer consumes the bytes we already read —
				// the file is not read a second time.
				if err := pdfInputLimitError(len(raw)); err != nil {
					return nil, err
				}
				// The pages argument picks where rendering starts. The cap is
				// applied BEFORE anything else — pages="1-1000" is the first 5
				// pages, not the whole document — and only then does the
				// renderer clamp the range's end into the document. reqStart and
				// reqEnd keep the model's own request: the note says "capped"
				// only when the request actually exceeded the cap, which the
				// post-cap range can no longer tell.
				start, end, err := parsePDFPages(in.Pages)
				if err != nil {
					return nil, err
				}
				reqStart, reqEnd := start, end
				if end == 0 {
					end = start + pdf.DefaultMaxPages - 1
				}
				if end-start+1 > pdf.DefaultMaxPages {
					end = start + pdf.DefaultMaxPages - 1
				}
				// The fonts PDFium falls back to for an unembedded CJK font are
				// seeded under this tool's own home; passing the home explicitly
				// keeps the default and a --home override both working, which
				// reading FOREBRAIN_HOME from the environment would not.
				res, err := pdf.RenderFile(abs, raw, start, end-start+1, pdf.Options{FontDirs: pdf.FontDirs(st.PrimaryHome())})
				if err != nil {
					return nil, err
				}
				if len(res.Pages) == 0 {
					// A start past the last page reads nothing, the way a text
					// offset past EOF does: a note naming the document's real
					// length, no pixels, and a completion map with no image
					// preview keys (there is no image to fetch).
					note := pdfReadNote(abs, reqStart, reqEnd, res)
					CaptureToolOutput(ctx, pdfEmptyReadOutput(in.FilePath, note, res))
					return []llm.ContentPart{llm.Text(note)}, nil
				}
				pagePaths, err := storePDFPages(ctx, st, res.Pages)
				if err != nil {
					return nil, err
				}
				parts := make([]llm.ContentPart, 0, len(res.Pages)+1)
				parts = append(parts, llm.Text(pdfReadNote(abs, reqStart, reqEnd, res)))
				for i := range res.Pages {
					parts = appendPDFPagePart(parts, pagePaths[i], res.Pages[i])
				}
				CaptureToolOutput(ctx, pdfReadOutput(in.FilePath, res, pagePaths[0], len(raw)))
				return parts, nil
			}
			// res.MIMEType == "": not an image, continue down the unchanged
			// text path.
			if err := validateTextReadableFile(abs, raw); err != nil {
				return "", err
			}
			fi, err := statFile(abs)
			if err == nil {
				if err := st.RememberReadForSession(ctx, abs, fi.ModTime(), fi.Size(), raw); err != nil {
					return "", err
				}
			}
			if observer := st.ReadObserver(); observer != nil {
				observer(ctx, abs, raw)
			}
			totalLines, err := countLinesBytes(ctx, raw)
			if err != nil {
				return "", err
			}
			// Resolve offset/limit against the file's actual line count.
			// Out-of-range values are clamped so reads never error.
			// The limit is always capped at DefaultPageLimit (200) — no
			// exceptions based on file size.
			offset, limit, autoPaged := resolveReadFileRange(totalLines, in.Offset, in.Limit)
			var out string
			var lineCount int
			if offset >= totalLines {
				// Offset is at or beyond end of file: return a friendly
				// message instead of an "offset out of range" error.
				out = fmt.Sprintf("No content at offset %d: file has %d line(s).", in.Offset, totalLines)
				lineCount = 0
			} else {
				out, lineCount, err = sliceWithLineNumbersBytes(ctx, raw, offset, limit)
				if err != nil {
					return "", err
				}
			}
			// The window the model asked for is what it gets, whole — unless
			// the window itself does not fit the budget. Budget it here,
			// after the per-line truncation inside the slicer, so one
			// oversized line cannot make every window unsatisfiable. A
			// window over budget is shortened to the part that fits, never
			// refused: the refusal loses the file, while the head of it plus
			// the offset the rest starts at keeps the read moving. The
			// default window is no exception — 200 lines of a dense file are
			// twice the budget, so a read that names no offset and no limit
			// would fail on exactly the files it is most needed for. The
			// generic spill path is disabled for read_file
			// (pkg/run/orchestration_llm.go), so this check is the only
			// guard on a read's size.
			tokens := llm.EstimateText(out)
			budgetCut := false
			if tokens > ReadFileMaxResultTokens {
				windowTokens := tokens
				fitted, fittedLines := fitReadToTokenBudget(out, ReadFileMaxResultTokens-readNoteTokenAllowance)
				if fittedLines < lineCount {
					out = fitted
					lineCount = fittedLines
					budgetCut = true
					out = readBudgetNote(offset, lineCount, limit, windowTokens, totalLines) + "\n\n" + out
				}
			}
			if note := skillPathRepairNote(resolution); note != "" {
				out = note + "\n\n" + out
			}
			outMap := map[string]any{
				"abs_path":      abs,
				"file_path":     in.FilePath,
				"output_bytes":  len(out),
				"preview_text":  out,
				"preview_kind":  "file",
				"source_length": len(out),
				"result_lines":  lineCount,
				"offset":        offset,
				"total_lines":   totalLines,
			}
			if skillRead {
				for key, value := range skillReadOutput(skillName, skillPath) {
					outMap[key] = value
				}
			}
			if limit > 0 {
				outMap["limit"] = limit
			}
			if resolution.RepairedFrom != "" {
				outMap["repaired_from"] = resolution.RepairedFrom
			}
			if autoPaged || budgetCut {
				outMap["auto_paged"] = true
				nextOffset := offset + lineCount
				if nextOffset < totalLines {
					outMap["next_offset"] = nextOffset
				}
			}
			if budgetCut {
				outMap["budget_truncated"] = true
			}
			CaptureToolOutput(ctx, outMap)
			return out, nil
		},
	)
}

// authorizeRead settles whether toolName may read filePath, the same way for
// every reading tool: path resolution against the readable roots, blocking
// device paths, the FOREBRAIN_HOME approval, and deny rules.
func authorizeRead(ctx context.Context, st *State, toolName, filePath string) (readPathResolution, error) {
	resolution, err := resolveReadFilePath(ctx, st, filePath)
	if err != nil {
		if errors.Is(err, ErrPathNotAllowed) {
			CaptureToolError(ctx, err)
		}
		return readPathResolution{}, err
	}
	abs := resolution.Abs
	if isBlockedReadDevicePath(abs) {
		return readPathResolution{}, fmt.Errorf("refusing to read blocking or infinite device path")
	}
	// Deny rules settle before the FOREBRAIN_HOME question does: a path the
	// session may not read is refused, never asked about — an approval could not
	// grant it. That is also what keeps a batch task from putting a question to
	// nobody: its boundary denies the home outright (plans/216), and
	// ReadPathDeniedIn already lets the loaded skill roots through.
	if st.ReadPathDeniedIn(ctx, abs) && !st.PathUnderLoadedSkillRoot(abs) {
		CaptureToolError(ctx, ErrPathReadDenied)
		return readPathResolution{}, fmt.Errorf("%w: %s", ErrPathReadDenied, abs)
	}
	// FOREBRAIN_HOME is asked about rather than refused -- unless the user
	// has already approved a write to this very file, in which case the
	// question was asked and answered. An embedder with no approval hook
	// has nobody to ask, so there the read stays a refusal instead of
	// happening unattended.
	if reason := st.ProtectedReadReason(abs); reason != "" && ApprovedActionIDFromContext(ctx) == "" {
		hook := st.ActionHook()
		if hook == nil {
			err := fmt.Errorf("%w: %s is inside FOREBRAIN_HOME and there is no approval path to ask about it", ErrPathNotAllowed, abs)
			CaptureToolError(ctx, err)
			return readPathResolution{}, err
		}
		payload := map[string]any{"file_path": filePath, "resolved_file_path": abs}
		markProtectedApproval(payload, reason)
		id, pending, err := hook(ctx, toolName, payload)
		if err != nil {
			return readPathResolution{}, err
		}
		if pending && id != "" {
			CaptureToolRequiresAction(ctx, id, toolName, map[string]any{"requires_action": true})
			return readPathResolution{}, &RequiresActionError{ActionID: id, ActionKind: toolName, ToolName: toolName, ToolInput: payload}
		}
	}
	return resolution, nil
}

func skillReadOutput(name, path string) map[string]any {
	return map[string]any{
		"preview_kind": "skill",
		"skill_name":   strings.TrimSpace(name),
		"skill_path":   filepath.Clean(path),
	}
}

// skillPathRepairNote tells the model which file it actually got. A repair the
// model is never told about leaves it believing the path it invented exists, so
// every later reference to that skill — a relative reference resolved against
// the wrong directory, a shell command, the path it quotes back to the user —
// repeats the same mistake somewhere nothing repairs it.
func skillPathRepairNote(resolution readPathResolution) string {
	if resolution.RepairedFrom == "" {
		return ""
	}
	return fmt.Sprintf("note: %s does not exist, so the %q skill's file at %s was read instead — that skill's files all live under %s.",
		resolution.RepairedFrom, resolution.Skill.Name, resolution.Abs, resolution.Skill.RootDir)
}

// missingSkillFileError says where a skill actually lives when the path that
// was not there was reaching for one. The catalog is the only reason the model
// knows these paths at all, so a bare "no such file" about a skill file is a
// dead end it cannot act on, while the skill's real root is a path it can read
// on the next call.
func missingSkillFileError(st *State, requested string, err error) error {
	if err == nil || !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	item, ok := st.loadedSkillForMissingPath(requested)
	if !ok {
		return err
	}
	return fmt.Errorf("%w (the %q skill's files live under %s)", err, item.Name, item.RootDir)
}

func isBlockedReadDevicePath(filePath string) bool {
	if _, ok := blockedReadDevicePaths[filePath]; ok {
		return true
	}
	if strings.HasPrefix(filePath, "/proc/") && (strings.HasSuffix(filePath, "/fd/0") || strings.HasSuffix(filePath, "/fd/1") || strings.HasSuffix(filePath, "/fd/2")) {
		return true
	}
	return false
}

func validateTextReadableFile(abs string, raw []byte) error {
	ext := strings.ToLower(filepath.Ext(abs))
	// Images are handled upstream (see NewFileReadTool): a supported one
	// becomes a pixel part, an unsupported one an actionable error. By the
	// time a text read reaches here the file is known not to be an image, so
	// there is no image branch left to take.
	if isBinaryFileExtension(ext) || looksLikeBinaryContent(raw) {
		if ext == "" {
			return fmt.Errorf("read_file cannot read binary files")
		}
		return fmt.Errorf("read_file cannot read binary %s files", ext)
	}
	return nil
}

// maxReadImagePaths caps how many images one `paths` call may name. It is the
// count the PDF branch already renders (pdf.DefaultMaxPages), so a list read
// cannot cost more context than a single document read does. A cost knob, not
// a correctness one: over the cap the call is refused with the number, never
// silently truncated.
const maxReadImagePaths = 5

// readImageList reads several images in one call — the "I just searched and
// found five screenshots" shape — and answers the way a single read does: one
// text part of per-file notes, then one pixel part per image, in the model's
// order.
//
// It is images only. A text path gets a line pointing at file_path, because a
// text read owns the read-baseline ledger (RememberReadForSession, consumed by
// readStateForEdit for write_file/edit_file) and this branch must not enter a
// text file there.
//
// Two rules it shares with the single-path branch, because they are the whole
// safety story: every path is settled by authorizeRead (a list must not be a
// way around the workspace boundary), and a session whose model takes no image
// input is refused before any file is opened. One rule is its own: a path that
// cannot be read or encoded degrades to a line naming it and the reason, so one
// bad image never costs the batch the others — the same rule
// extractResultImageParts applies to MCP blocks. An approval request is the one
// exception: it is returned unchanged.
func readImageList(ctx context.Context, st *State, paths []string) ([]llm.ContentPart, error) {
	if refusal := st.ImageInputRefusal(ctx); refusal != "" {
		return nil, errors.New(refusal)
	}
	distinct := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		distinct = append(distinct, p)
	}
	if len(distinct) > maxReadImagePaths {
		return nil, fmt.Errorf("read_file reads at most %d images per call; call again with the rest (%d distinct paths given)", maxReadImagePaths, len(distinct))
	}
	var lines []string
	var parts []llm.ContentPart
	var surfaceAbs, surfacePath string
	var surfaceRes llm.ImageReadResult
	for _, p := range distinct {
		resolution, err := authorizeRead(ctx, st, "read_file", p)
		if err != nil {
			var req *RequiresActionError
			if errors.As(err, &req) {
				// An approval, not a degrade: folding this into a text line
				// would delete the question the user has to answer.
				return nil, err
			}
			lines = append(lines, fmt.Sprintf("%s: %v", p, err))
			continue
		}
		abs := resolution.Abs
		raw, err := os.ReadFile(abs)
		if err != nil {
			lines = append(lines, fmt.Sprintf("%s: %v", p, err))
			continue
		}
		if llm.ImageMIMEType(abs, raw) == "" && !isImageFileExtension(strings.ToLower(filepath.Ext(abs))) {
			lines = append(lines, fmt.Sprintf("%s: not an image; read it with file_path", p))
			continue
		}
		// 0 = DefaultMaxImageBytes + $FOREBRAIN_IMAGE_MAX_BYTES, the same budget
		// every other image read follows.
		part, res, err := imageReadPart(abs, raw, 0)
		if err != nil {
			lines = append(lines, fmt.Sprintf("%s: %v", p, err))
			continue
		}
		lines = append(lines, imageReadNote(abs, res))
		parts = append(parts, part)
		if surfaceAbs == "" {
			surfaceAbs, surfacePath, surfaceRes = abs, p, res
		}
	}
	if len(parts) == 0 {
		// Nothing readable is an error, not an empty part list: the model asked
		// for pixels and must be told, in the same call, why it got none.
		if len(lines) == 0 {
			lines = append(lines, "no path given")
		}
		return nil, fmt.Errorf("read_file read no image from paths: %s", strings.Join(lines, "\n"))
	}
	// Captured after the loop so it is the step's last word: authorizeRead
	// captures an error whenever it refuses a path, and the step must not stay
	// marked failed while the call returns pixels. One thumbnail — the first
	// image — is what a surface draws, the same rule extractResultImageParts
	// follows.
	CaptureToolOutput(ctx, ImageReadOutput(surfaceAbs, surfacePath, surfaceRes))
	out := make([]llm.ContentPart, 0, len(parts)+1)
	out = append(out, llm.Text(strings.Join(lines, "\n")))
	out = append(out, parts...)
	return out, nil
}

// imageReadPart decides what read_file does with a file that might be an image.
//
//   - a supported image (png/jpeg/gif/webp) is encoded within budget by
//     llm.ImagePartWithin, whose error is returned as-is; budget follows that
//     function's resolution — production callers pass 0 for the default plus
//     $FOREBRAIN_IMAGE_MAX_BYTES override;
//   - an image extension whose bytes are another image type (bmp/tiff/heic/…)
//     yields an actionable "convert it" error, never a fall-back to reading it
//     as text;
//   - an image extension whose bytes are not an image at all names the real
//     problem — the file is misnamed or corrupted — rather than a conversion
//     hint those bytes cannot take;
//   - anything else returns the zero ImageReadResult (MIMEType == ""), the
//     signal that this is not an image and the text path should run.
func imageReadPart(abs string, raw []byte, budget int) (llm.ContentPart, llm.ImageReadResult, error) {
	mime := llm.ImageMIMEType(abs, raw)
	switch mime {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return llm.ImagePartWithin(abs, mime, raw, budget)
	}
	if ext := strings.ToLower(filepath.Ext(abs)); isImageFileExtension(ext) {
		// The extension promised an image and the bytes did not hold one the
		// providers take. Which refusal fits depends on what the bytes are:
		// another image type can be converted; bytes that are not an image
		// at all mean the file is misnamed or corrupted.
		if sniffedIsImage(raw) {
			return llm.ContentPart{}, llm.ImageReadResult{SourceBytes: len(raw)}, fmt.Errorf(
				"read_file cannot decode %s images; convert it to png or jpeg first (macOS: sips -s format png <path>)",
				strings.TrimPrefix(ext, "."))
		}
		return llm.ContentPart{}, llm.ImageReadResult{SourceBytes: len(raw)}, fmt.Errorf(
			"read_file cannot send %s: the bytes are not a %s image the providers accept; the file may be misnamed or corrupted",
			abs, strings.TrimPrefix(ext, "."))
	}
	return llm.ContentPart{}, llm.ImageReadResult{}, nil
}

// sniffedIsImage reports whether the same 512-byte window llm.ImageMIMEType
// judges names any image type at all — the line between "an image format we
// cannot send" (convert it) and "not an image" (misnamed or corrupted).
func sniffedIsImage(raw []byte) bool {
	sniff := raw
	if len(sniff) > 512 {
		sniff = sniff[:512]
	}
	return strings.HasPrefix(http.DetectContentType(sniff), "image/")
}

// imageReadNote is the one line the model reads in place of the pixels. It
// names the absolute path and the pixel dimensions so the model can reason
// about coordinates, and says when the image was downscaled to fit.
func imageReadNote(abs string, res llm.ImageReadResult) string {
	note := fmt.Sprintf("%s\nimage %dx%d", abs, res.Width, res.Height)
	if res.Scaled {
		note += fmt.Sprintf(" (scaled 1/%d to fit %s)", res.Scale, formatBytes(res.SentBytes))
	}
	return note
}

// ImageReadOutput is the surface-facing map for an image read. It never
// carries base64: a surface fetches the pixels by path (the same root
// resolution as every file view). Output must stay JSON-serializable because
// it becomes the tool step event. MCP results reuse it so an image from an MCP
// tool carries the same shape as one read by read_file.
func ImageReadOutput(abs, filePath string, res llm.ImageReadResult) map[string]any {
	return map[string]any{
		"preview_kind":       "image",
		"preview_text":       "",
		"abs_path":           abs,
		"file_path":          filePath,
		"image_mime":         res.MIMEType,
		"image_bytes":        res.SentBytes,
		"image_source_bytes": res.SourceBytes,
		"image_width":        res.Width,
		"image_height":       res.Height,
		"image_scaled":       res.Scaled,
		"result_lines":       0,
	}
}

// ImageFileOutput is the surface-facing map for an image file that was saved
// but not sent as a part: a refused or degraded block. It states file facts
// only — the on-disk size and the header dimensions when they parsed — and
// claims neither a send nor a scale. The keys are the surface contract
// (event → gateway → TUI/web all read them); the values are what is honest:
// image_bytes/image_source_bytes are the saved file's size, image_scaled is
// false because no downscale ran, and dimensions are (0, 0) when the header
// did not parse (a surface omits them rather than showing 0×0).
func ImageFileOutput(abs, filePath, mime string, width, height, size int) map[string]any {
	return map[string]any{
		"preview_kind":       "image",
		"preview_text":       "",
		"abs_path":           abs,
		"file_path":          filePath,
		"image_mime":         mime,
		"image_bytes":        size,
		"image_source_bytes": size,
		"image_width":        width,
		"image_height":       height,
		"image_scaled":       false,
		"result_lines":       0,
	}
}

// parsePDFPages parses the pages argument: "" (default first pages), "7" (one
// page) or "9-11" (inclusive range), all 1-based. It returns the requested
// range unchanged — capping and clamping are the caller's job. A malformed
// value returns an actionable error naming the syntax; the model must be able
// to correct a typo in one step, not guess why nothing rendered.
func parsePDFPages(spec string) (start, end int, err error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return 0, 0, nil
	}
	lo, hi, hasDash := strings.Cut(spec, "-")
	if !hasDash {
		hi = lo
	}
	if !isPDFPageNumber(lo) || !isPDFPageNumber(hi) {
		return 0, 0, badPDFPagesError(spec)
	}
	start, err = strconv.Atoi(lo)
	if err != nil {
		return 0, 0, badPDFPagesError(spec)
	}
	end, err = strconv.Atoi(hi)
	if err != nil {
		return 0, 0, badPDFPagesError(spec)
	}
	if start < 1 || end < start {
		return 0, 0, badPDFPagesError(spec)
	}
	return start, end, nil
}

func isPDFPageNumber(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func badPDFPagesError(spec string) error {
	return fmt.Errorf("read_file pages must be %q or %q (1-based), got %q", "N", "N-M", spec)
}

// pdfReadNote is the one line the model reads beside a PDF's page images — or
// alone, when no page was rendered. It names the document, its page count and
// the pages actually rendered (never the request: the renderer owns where the
// range really ended). When the cap or the document cut the request short, it
// says so and points at the page range that continues the read, the way the
// text path's next_offset does.
func pdfReadNote(abs string, reqStart, reqEnd int, res pdf.RenderResult) string {
	if len(res.Pages) == 0 {
		return fmt.Sprintf("pdf %s: no pages at %d-%d (the document has %d pages)",
			abs, reqStart, reqEnd, res.PageCount)
	}
	first := res.Pages[0].Number
	last := res.Pages[len(res.Pages)-1].Number
	note := fmt.Sprintf("pdf %s: %d pages, rendered pages %d-%d at %d dpi",
		abs, res.PageCount, first, last, int(pdf.DefaultDPI))
	continueAt := fmt.Sprintf(`pass pages="%d-%d" to continue`, last+1, last+pdf.DefaultMaxPages)
	switch {
	case reqStart == 0:
		// Default read (no pages argument): the 054 wording, plus the range
		// that continues the read.
		if missing := res.PageCount - len(res.Pages); missing > 0 {
			note += fmt.Sprintf(" (%d not rendered; %s)", missing, continueAt)
		}
	case reqEnd-reqStart+1 > pdf.DefaultMaxPages && last < res.PageCount:
		// The request itself exceeded the cap. No "N not rendered" here: for
		// a range request N is ambiguous (rest of the document, or rest of
		// the request?), and the continuation range already says what to do
		// next. When the renderer instead clamped the end into the document
		// (last == PageCount), the model has seen through the final page and
		// nothing continues.
		note += fmt.Sprintf(" (capped at %d pages per call; %s)", pdf.DefaultMaxPages, continueAt)
	}
	return note
}

// pdfEmptyReadOutput is the surface-facing map for a PDF read that rendered no
// pages (a start past the last page). There is no image to fetch, so it
// carries none of the image preview keys — surfaces draw no image marker for
// it — and the note text is the body. pdf_page_count still names the
// document's true length, mirroring the text path's empty read.
func pdfEmptyReadOutput(filePath, note string, res pdf.RenderResult) map[string]any {
	return map[string]any{
		"file_path":      filePath,
		"preview_text":   note,
		"pdf_page_count": res.PageCount,
		"pdf_rendered":   0,
		"pdf_pages":      []int{},
		"result_lines":   0,
	}
}

// pdfReadOutput is the surface-facing map for a PDF read. It reuses the image
// read's shape — preview_kind=image, the pixels fetched by path, never base64 —
// and adds the document's page facts, so the same card draws a PDF read without
// a second render path. previewPath is the FIRST page's PNG: the file a surface
// fetches and the marker describes. The note beside the pixels (pdfReadNote)
// still names the PDF; sourceBytes is the document's own size.
func pdfReadOutput(filePath string, res pdf.RenderResult, previewPath string, sourceBytes int) map[string]any {
	first := res.Pages[0]
	out := ImageReadOutput(previewPath, filePath, llm.ImageReadResult{
		MIMEType:    "image/png",
		SourceBytes: sourceBytes,
		SentBytes:   len(first.PNG),
		Width:       first.Width,
		Height:      first.Height,
	})
	pages := make([]int, len(res.Pages))
	for i := range res.Pages {
		pages[i] = res.Pages[i].Number
	}
	out["pdf_page_count"] = res.PageCount
	out["pdf_rendered"] = len(res.Pages)
	out["pdf_pages"] = pages
	return out
}

// pdfInputLimitError reports the actionable refusal for a PDF whose byte size
// exceeds pdf.MaxPDFInputBytes — PDFium keeps its own parse copy beside the
// caller's bytes, so an unbounded input costs multiples of the file size
// before the page cap limits anything — or nil when the size is fine. It is a
// function of the size alone so the boundary is testable without building a
// 128 MiB document.
func pdfInputLimitError(size int) error {
	if size <= pdf.MaxPDFInputBytes {
		return nil
	}
	return fmt.Errorf(
		"PDF is %d MiB; the input limit is %d MiB — split it or extract the pages you need",
		size>>20, pdf.MaxPDFInputBytes>>20)
}

// appendPDFPagePart appends page's image part, or — when the part cannot be
// sent — a text line naming the stored PNG and the reason, so one bad page
// never costs the note or the pages that did encode. The page's PNG is
// already on disk by the time this runs (storePDFPages wrote it), so the
// degraded line points at a retrievable file, not an orphan.
func appendPDFPagePart(parts []llm.ContentPart, path string, page pdf.Page) []llm.ContentPart {
	// 0 = DefaultMaxImageBytes + $FOREBRAIN_IMAGE_MAX_BYTES (see imageReadPart).
	part, _, err := llm.ImagePartWithin(path, "image/png", page.PNG, 0)
	if err != nil {
		return append(parts, llm.Text(fmt.Sprintf("Page %d was rendered to %s but was not sent as an image: %v.", page.Number, path, err)))
	}
	return append(parts, part)
}

// storePDFPages writes each rendered page's PNG beside the other tool-result
// spills and returns their paths. It is the same directory web_fetch pages its
// own output into (st.ToolResultDir). A surface fetches a page's pixels by
// path, and the endpoint that serves them accepts images only, so the page is
// written rather than the PDF being pointed at. With no result directory there
// is no preview we could honestly offer, so it is an error, not a marker.
func storePDFPages(ctx context.Context, st *State, pages []pdf.Page) ([]string, error) {
	dir := strings.TrimSpace(st.ToolResultDir())
	if dir == "" {
		return nil, errors.New("read_file cannot show PDF pages: no tool result directory is configured")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("read_file cannot show PDF pages: %w", err)
	}
	callID := sanitize(strings.TrimSpace(ToolUseIDFromContext(ctx)))
	stamp := time.Now().UnixMilli()
	paths := make([]string, len(pages))
	for i := range pages {
		path := filepath.Join(dir, fmt.Sprintf("pdf-%s-%d-p%d.png", callID, stamp, pages[i].Number))
		if err := os.WriteFile(path, pages[i].PNG, 0o644); err != nil {
			return nil, fmt.Errorf("read_file cannot show PDF pages: %w", err)
		}
		paths[i] = path
	}
	return paths, nil
}

func isImageFileExtension(ext string) bool {
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".ico", ".tiff", ".tif", ".heic", ".avif":
		return true
	default:
		return false
	}
}

func isBinaryFileExtension(ext string) bool {
	switch ext {
	case ".zip", ".gz", ".tgz", ".bz2", ".xz", ".7z", ".rar",
		".tar", ".jar", ".war", ".class", ".wasm",
		".exe", ".dll", ".dylib", ".so", ".a", ".o",
		".bin", ".dat", ".sqlite", ".db",
		".mp3", ".mp4", ".mov", ".avi", ".mkv", ".webm", ".wav",
		".ttf", ".otf", ".woff", ".woff2":
		return true
	default:
		return false
	}
}

func looksLikeBinaryContent(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	limit := len(raw)
	if limit > 8192 {
		limit = 8192
	}
	return bytes.IndexByte(raw[:limit], 0) >= 0
}

func sliceWithLineNumbersBytes(ctx context.Context, raw []byte, offset, limit int) (string, int, error) {
	if len(raw) == 0 {
		return "File is empty.", 1, nil
	}
	out, _, err := sliceWithLineNumbersFromReader(ctx, bytes.NewReader(raw), offset, limit)
	if err != nil {
		return "", 0, err
	}
	lineCount := 0
	if strings.TrimSpace(out) != "" {
		lineCount = strings.Count(strings.TrimRight(out, "\n"), "\n") + 1
	}
	return out, lineCount, nil
}

func countLinesBytes(ctx context.Context, raw []byte) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	totalLines := CountLinesBytes(raw)
	if totalLines == 0 {
		return 1, nil
	}
	return totalLines, nil
}

// resolveReadFileRange normalizes the raw offset/limit inputs against the
// file's actual line count, returning the effective values to use for reading.
//
//   - A negative or too-large offset is clamped to [0, totalLines].
//   - A negative limit is treated as 0 (no limit provided).
//   - When no limit is provided (limit == 0), the default of
//     tool.DefaultPageLimit (200) is applied unconditionally.
//   - Any explicit limit greater than tool.DefaultPageLimit is also
//     capped at DefaultPageLimit — the hard 200-line ceiling applies to
//     every read, regardless of file size.
//   - The resolved limit is further reduced so it never runs past EOF.
//   - autoPaged is true when the resolved window does not reach EOF, signaling
//     the caller that more content follows at next_offset.
func resolveReadFileRange(totalLines, inOffset, inLimit int) (offset, limit int, autoPaged bool) {
	offset = inOffset
	if offset < 0 {
		offset = 0
	}
	if offset > totalLines {
		offset = totalLines
	}

	limit = inLimit
	if limit < 0 {
		limit = 0
	}
	// Always apply DefaultPageLimit: as the default when none was given, and
	// as a hard ceiling when the caller requests more.
	if limit <= 0 || limit > DefaultPageLimit {
		limit = DefaultPageLimit
	}
	if limit > 0 && offset+limit > totalLines {
		limit = totalLines - offset
		if limit < 0 {
			limit = 0
		}
	}

	if offset+limit < totalLines {
		autoPaged = true
	}
	return offset, limit, autoPaged
}

// readNoteTokenAllowance is the room the note about a shortened read keeps for
// itself, so the note never pushes a window that was fitted to the budget
// back over it.
const readNoteTokenAllowance = 128

// fitReadToTokenBudget returns the longest prefix of the lines of out whose
// token count stays within maxTokens, with that prefix's line count. A read
// that cannot fit is cut, never refused: the refusal loses the file, while the
// head of it plus the offset the rest starts at keeps the read moving.
func fitReadToTokenBudget(out string, maxTokens int) (string, int) {
	if out == "" {
		return out, 0
	}
	lines := strings.SplitAfter(out, "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	// The per-line counts bound the search: they are summed in one pass, so
	// the exact counts the search measures are only asked of prefixes that
	// already fit.
	budget := 0
	fits := 0
	for i, line := range lines {
		budget += llm.EstimateText(line)
		if budget > maxTokens {
			break
		}
		fits = i + 1
	}
	// The token count of the whole prefix is not the sum of its lines (a
	// tokenizer merges across a line break), so the candidate is measured
	// against the text itself. The count grows with the prefix, which makes
	// the search a binary one.
	lo, hi := 0, fits
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if llm.EstimateText(strings.Join(lines[:mid], "")) <= maxTokens {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	if lo == 0 {
		// One line alone is over the budget. The per-line cap keeps that out
		// of reach, but a read still has to answer with something.
		lo = 1
	}
	fitted := strings.Join(lines[:lo], "")
	return fitted, lo
}

// readBudgetNote states that a read was shortened to the one-read budget: what
// it shows, and the offset the rest of the window starts at. The model asked
// for a file's contents; a note that says what it got and where the rest
// begins keeps the read usable, where a bare refusal does not.
func readBudgetNote(offset, shown, requested, windowTokens, totalLines int) string {
	next := offset + shown
	if next < totalLines {
		return fmt.Sprintf(
			"note: this read was shortened to the %d-token budget for one read "+
				"(the window asked for is %d tokens): lines %d-%d are shown, %d of the %d lines asked for; "+
				"the rest starts at offset %d.",
			ReadFileMaxResultTokens, windowTokens, offset+1, next, shown, requested, next)
	}
	return fmt.Sprintf(
		"note: this read was shortened to the %d-token budget for one read "+
			"(the window asked for is %d tokens): lines %d-%d are shown, %d of the %d lines asked for.",
		ReadFileMaxResultTokens, windowTokens, offset+1, next, shown, requested)
}

func sliceWithLineNumbersFromReader(ctx context.Context, r io.Reader, offset, limit int) (out string, totalLines int, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if offset < 0 {
		return "", 0, fmt.Errorf("offset must be >= 0")
	}
	if limit < 0 {
		return "", 0, fmt.Errorf("limit must be >= 0")
	}
	var b strings.Builder
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	line := 0
	wrote := 0
	for sc.Scan() {
		line++
		if err := ctx.Err(); err != nil {
			return "", line, err
		}
		if line <= offset {
			continue
		}
		if limit > 0 && wrote >= limit {
			continue
		}
		fmt.Fprintf(&b, "%d|%s\n", line, truncateReadFileLine(sc.Text()))
		wrote++
	}
	if err := sc.Err(); err != nil {
		return "", line, err
	}
	totalLines = line
	if totalLines == 0 {
		return "File is empty.", 0, nil
	}
	s := b.String()
	if s == "" {
		// Offset is at or beyond end of file (all lines were skipped).
		// Return an empty result rather than erroring so callers can rely on
		// clamped ranges alone.
		return "", totalLines, nil
	}
	return strings.TrimRight(s, "\n"), totalLines, nil
}

// truncateReadFileLine caps one line of a read_file result. A line never
// contains a newline (the scanner strips it), so cutting by rune keeps every
// character whole and the marker names exactly how much of the line is gone —
// the model can still tell what it is looking at and narrow its next read.
func truncateReadFileLine(line string) string {
	if len(line) <= ReadFileMaxLineChars {
		return line
	}
	runes := []rune(line)
	if len(runes) <= ReadFileMaxLineChars {
		return line
	}
	return string(runes[:ReadFileMaxLineChars]) +
		fmt.Sprintf("[… %d chars omitted from this line]", len(runes)-ReadFileMaxLineChars)
}

// codeIntelOf returns the language-server runtime a tool should report edits
// and reads to; nil when this runner has none.
func codeIntelOf(rt *AgentToolRuntime) CodeIntelligence {
	if rt == nil {
		return nil
	}
	return rt.CodeIntel
}

// reportEditDiagnostics asks the language-server runtime what an edit
// introduced (spec §8.3) and returns the text to append to the tool result.
// It records the summary on output for the surfaces. A nil runtime, or an
// edit nothing covers, returns "".
func reportEditDiagnostics(ctx context.Context, ci CodeIntelligence, output map[string]any, changes []FileChange) string {
	if ci == nil || len(changes) == 0 {
		return ""
	}
	delta := ci.DidWrite(ctx, llm.AgentSessionIDFromContext(ctx), changes)
	if delta.Empty() {
		return ""
	}
	if output != nil {
		output["lsp_diagnostics"] = delta.Summary
	}
	return delta.Text
}

type FileWriteInput struct {
	FilePath string `json:"file_path" jsonschema:"description=Absolute or workspace-relative file path."`
	Content  string `json:"content" jsonschema:"description=New full content of the file."`
}

func NewFileWriteTool(st *State, rt *AgentToolRuntime) (*llm.Tool, error) {
	return llm.NewTool(
		"write_file",
		"Use when creating a new file or fully replacing one's contents (writes atomically). For a targeted change prefer edit_file. Overwriting an existing file reads it automatically first if this conversation has not read it.",
		func(ctx context.Context, in *FileWriteInput) (string, error) {
			if st == nil {
				return "", fmt.Errorf("nil state")
			}
			if in == nil {
				in = &FileWriteInput{}
			}
			// GuardTool still runs (it carries the typed-subagent read-only
			// guard); in plan mode it now passes write_file through and defers
			// the write-path decision to GuardWrite below.
			if err := st.GuardTool(ctx, "write_file"); err != nil {
				return "", err
			}
			// In plan mode the only writable path is the session plan file,
			// which lives outside the workspace roots, and the ActionHook is
			// skipped for it. Every other path is settled here, including the
			// protected ones: those raise the approval below rather than fail.
			res, err := resolveGuardedWritePath(ctx, st, in.FilePath)
			if err != nil {
				CaptureToolError(ctx, err)
				return "", err
			}
			abs, planWrite, protected := res.Abs, res.PlanWrite, res.Protected
			grantCWD, _ := WorkingDir(ctx)
			if hook := st.ActionHook(); hook != nil && !planWrite {
				if ApprovedActionIDFromContext(ctx) == "" && (protected != "" || (!PolicyApprovedFromContext(ctx) && !st.PathGranted(abs, safety.FileSystemAccessWrite, ConversationSessionIDFromContext(ctx), RunIDFromContext(ctx), grantCWD))) {
					payload := map[string]any{"file_path": in.FilePath, "resolved_file_path": abs, "content": in.Content}
					// What the overwrite replaces. The approval card asks "may I write this file?",
					// and the answer differs a lot between creating a file and replacing four
					// hundred lines of one; the payload carried only the new content, so the card
					// could not say which it was asking. Only the line count crosses the boundary —
					// never the old content.
					if before, err := os.ReadFile(abs); err == nil {
						payload["existing_lines"] = CountLinesBytes(before)
					} else {
						payload["existing_lines"] = 0
					}
					markProtectedApproval(payload, protected)
					id, ok, err := hook(ctx, "write_file", payload)
					if err != nil {
						return "", err
					}
					if ok && id != "" {
						CaptureToolRequiresAction(ctx, id, "write_file", map[string]any{"requires_action": true})
						return "", &RequiresActionError{ActionID: id, ActionKind: "write_file", ToolName: "write_file", ToolInput: payload}
					}
				}
			}
			// Past the gate the write is authorized, even if the read it still
			// owes has not happened yet. Record it so that read is not a second
			// question about a change the user has already agreed to.
			if protected != "" {
				st.RememberApprovedWrite(abs)
			}
			if err := st.preflightDestructive(ctx, "write_file", in.Content, abs, "write_file", in); err != nil {
				return "", err
			}
			unlock := lockFileWrite(abs)
			defer unlock()
			var before []byte
			existed := false
			if fi, err := statFile(abs); err == nil && fi != nil {
				// Overwriting a file this process read, or one the conversation
				// read before a /resume put it here: a candidate baseline whose
				// stat and content hash still have to match. A conversation with
				// no baseline at all owes no round trip: the read the overwrite
				// was going to do anyway becomes the baseline, under the same
				// lock the write holds.
				rs, ok, rsErr := st.readStateForEdit(ctx, abs)
				if rsErr != nil {
					return "", rsErr
				}
				mapped := false
				if !ok {
					if mappedRS, mappedOK := st.draftRedirectReadState(res, abs); mappedOK {
						// The model read the formal file; the draft holds those
						// very bytes, so the read it owes is satisfied by
						// content, not by a matching mtime between two copies
						// of one file.
						rs, ok, mapped = mappedRS, true, true
					}
				}
				prev, err := os.ReadFile(abs)
				if err != nil {
					return "", err
				}
				if !ok {
					if err := st.RememberReadForSession(ctx, abs, fi.ModTime(), fi.Size(), prev); err != nil {
						return "", err
					}
				} else {
					if !mapped && (fi.ModTime().After(rs.ModTime) || fi.Size() != rs.Size) {
						return "", fmt.Errorf("file changed since last read")
					}
					if !readStateMatchesContent(rs, prev) {
						return "", fmt.Errorf("file changed since last read")
					}
				}
				before = append([]byte(nil), prev...)
				existed = true
			}
			beforeMode := beforeRegularFileMode(abs, existed)
			snapshotPath := ""
			if st.savepointEnabled(ctx) {
				var err error
				snapshotPath, err = st.SnapshotBeforeWrite(ctx, abs, before, existed)
				if err != nil {
					return "", err
				}
			}
			if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
				return "", err
			}
			if err := atomicWrite(abs, []byte(in.Content), 0o644); err != nil {
				return "", err
			}
			st.recordFileChange(ctx, state.FileChange{
				Path:           abs,
				ExistedBefore:  existed,
				BeforeSnapshot: snapshotPath,
				AfterSHA256:    sha256Hex([]byte(in.Content)),
				BeforeMode:     beforeMode,
				Origin:         "file_tool",
			})
			st.RecordPlanWrite(ctx, abs)
			fi, err := statFile(abs)
			if err == nil && fi != nil {
				st.RememberWrite(abs, fi.ModTime(), fi.Size(), []byte(in.Content))
			}
			st.StampPlanProvenance(ctx, abs)
			output := map[string]any{
				"status":   "ok",
				"abs_path": abs,
			}
			if res.RepairedFrom != "" {
				output["repaired_from"] = res.RepairedFrom
			}
			if res.Draft != nil {
				output["skill_draft"] = map[string]any{
					"skill":      res.Draft.SkillName,
					"draft_path": res.Draft.Target,
					// The draft directory itself, not the file the write
					// landed in: a sub-file write's path names that file, so
					// only this fact addresses the draft a publish releases.
					"draft_dir": filepath.Join(res.Draft.Root, ".drafts", res.Draft.SkillName),
				}
			}
			attachTurnDiff(output, abs, before, []byte(in.Content))
			// The write lands either way; the note that another agent edited
			// this same file in the last half hour rides on the model's result,
			// never on the card (plan 198 §3.4).
			peerNote := notePeerWrite(ctx, peersOf(rt), abs)
			// Diagnostics are collected only after the write landed, so the wait
			// window can never fail or delay the write itself (spec §8.3.5).
			diag := reportEditDiagnostics(ctx, codeIntelOf(rt), output, []FileChange{{AbsPath: abs, Before: before, After: []byte(in.Content)}})
			CaptureToolOutput(ctx, output)
			result := "ok"
			if note := skillWritePathRepairNote(res); note != "" {
				result = note + "\n\n" + result
			}
			if note := skillDraftWriteNote(res); note != "" {
				result = note + "\n\n" + result
			}
			if diag != "" {
				result += "\n\n" + diag
			}
			if peerNote != "" {
				result += "\n\n" + peerNote
			}
			return result, nil
		},
	)
}

func atomicWrite(target string, content []byte, mode os.FileMode) error {
	if info, err := os.Stat(target); err == nil {
		mode = info.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir := filepath.Dir(target)
	tmp := fmt.Sprintf("%s.tmp.%d", filepath.Base(target), time.Now().UnixNano())
	tmpPath := filepath.Join(dir, tmp)
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, werr := f.Write(content)
	cerr := f.Close()
	if werr != nil {
		_ = os.Remove(tmpPath)
		return werr
	}
	if cerr != nil {
		_ = os.Remove(tmpPath)
		return cerr
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

var ErrOldStringNotFound = errors.New("old_string not found")

type FileEditInput struct {
	FilePath   string `json:"file_path" jsonschema:"description=Absolute or workspace-relative file path."`
	OldString  string `json:"old_string" jsonschema:"description=Exact text to replace. Must match file content."`
	NewString  string `json:"new_string" jsonschema:"description=Replacement text."`
	ReplaceAll bool   `json:"replace_all,omitempty" jsonschema:"description=Replace all occurrences if true."`
}

type FileEditOptions struct {
	PrepareLocked func(absPath string, current []byte, in *FileEditInput) error
	// CodeIntel receives the edit for after-edit diagnostics (spec §8.3). The
	// edit tool is built without a runtime, so the language-server runtime is
	// handed in here instead.
	CodeIntel CodeIntelligence
	// Peers is the identity ledger this edit announces itself to and reads the
	// other agents' writes back from (plan 198), handed in for the same reason.
	Peers PeerWorkTree
}

func NewFileEditTool(st *State) (*llm.Tool, error) {
	return NewFileEditToolWithOptions(st, FileEditOptions{})
}

func NewFileEditToolWithOptions(st *State, opts FileEditOptions) (*llm.Tool, error) {
	return llm.NewTool(
		"edit_file",
		"Use when making a targeted change to an existing file: replaces an exact, unique string (set replace_all for repeated text). If this conversation has not read the file yet, edit_file reads it automatically before matching. Copy old_string from read_file output: the only differences tolerated are curly vs straight quotes, tabs vs spaces, trailing whitespace on a line and CRLF vs LF, and only while the match stays unique.",
		func(ctx context.Context, in *FileEditInput) (string, error) {
			if st == nil {
				return "", fmt.Errorf("nil state")
			}
			if in == nil {
				in = &FileEditInput{}
			}
			// GuardTool still runs (it carries the typed-subagent read-only
			// guard); in plan mode it now passes edit_file through and defers
			// the write-path decision to GuardWrite below.
			if err := st.GuardTool(ctx, "edit_file"); err != nil {
				return "", err
			}
			// In plan mode the only writable path is the session plan file,
			// which lives outside the workspace roots, and the ActionHook is
			// skipped for it. Every other path is settled here, including the
			// protected ones: those raise the approval below rather than fail.
			res, err := resolveGuardedWritePath(ctx, st, in.FilePath)
			if err != nil {
				CaptureToolError(ctx, err)
				return "", err
			}
			abs, planWrite, protected := res.Abs, res.PlanWrite, res.Protected
			grantCWD, _ := WorkingDir(ctx)
			if hook := st.ActionHook(); hook != nil && !planWrite {
				if ApprovedActionIDFromContext(ctx) == "" && (protected != "" || (!PolicyApprovedFromContext(ctx) && !st.PathGranted(abs, safety.FileSystemAccessWrite, ConversationSessionIDFromContext(ctx), RunIDFromContext(ctx), grantCWD))) {
					payload := map[string]any{
						"file_path":          in.FilePath,
						"resolved_file_path": abs,
						"old_string":         in.OldString,
						"new_string":         in.NewString,
						"replace_all":        in.ReplaceAll,
					}
					// The card shows one hunk and the engine's own line counts,
					// so no surface has to invent a diff from the two texts —
					// the terminal draws this same summary (pkg/tui/overlays.go)
					// and the two must not describe one edit differently. Only
					// the first hunk travels: a payload is stored verbatim in
					// fb_actions.payload_json, and a card draws forty rows.
					if summary, derr := event.Build(filepath.Base(abs), []byte(in.OldString), []byte(in.NewString)); derr == nil {
						payload["added_lines"] = summary.Added
						payload["removed_lines"] = summary.Deleted
						if hunk := event.FirstHunk(summary.UnifiedDiff, 40); hunk != "" {
							payload["unified_diff"] = hunk
						}
					}
					markProtectedApproval(payload, protected)
					id, ok, err := hook(ctx, "edit_file", payload)
					if err != nil {
						return "", err
					}
					if ok && id != "" {
						CaptureToolRequiresAction(ctx, id, "edit_file", map[string]any{"requires_action": true})
						return "", &RequiresActionError{ActionID: id, ActionKind: "edit_file", ToolName: "edit_file", ToolInput: payload}
					}
				}
			}
			// Past the gate the edit is authorized, even if the read it still
			// owes has not happened yet. Record it so that read is not a second
			// question about a change the user has already agreed to.
			if protected != "" {
				st.RememberApprovedWrite(abs)
			}
			if err := st.preflightDestructive(ctx, "edit_file", in.OldString+"\n"+in.NewString, abs, "edit_file", in); err != nil {
				return "", err
			}
			unlock := lockFileWrite(abs)
			defer unlock()
			// The baseline may be this process's own read, or the one the
			// conversation took before a /resume put it in this one. Either
			// way it is only a candidate: the stat and the content hash below
			// decide. A conversation with no baseline at all owes no round
			// trip: the read below this edit was going to do anyway becomes
			// the baseline, taken under the same lock the write holds.
			rs, ok, err := st.readStateForEdit(ctx, abs)
			if err != nil {
				return "", err
			}
			mapped := false
			if !ok {
				// A redirected edit still owes the read it would have owed on
				// the formal path: a read of the formal file counts when the
				// draft still holds exactly those bytes. The mtime check
				// below is skipped for it — the draft's clock is a copy's
				// clock, and the content check is the real one.
				if mappedRS, mappedOK := st.draftRedirectReadState(res, abs); mappedOK {
					rs, ok, mapped = mappedRS, true, true
				}
			}
			fi, err := statFile(abs)
			if err != nil {
				return "", err
			}
			raw, err := os.ReadFile(abs)
			if err != nil {
				return "", err
			}
			if !ok {
				if err := st.RememberReadForSession(ctx, abs, fi.ModTime(), fi.Size(), raw); err != nil {
					return "", err
				}
			} else {
				if !mapped && (fi.ModTime().After(rs.ModTime) || fi.Size() != rs.Size) {
					return "", fmt.Errorf("file changed since last read")
				}
				if !readStateMatchesContent(rs, raw) {
					return "", fmt.Errorf("file changed since last read")
				}
			}
			if opts.PrepareLocked != nil {
				if err := opts.PrepareLocked(abs, raw, in); err != nil {
					return "", err
				}
			}
			if strings.TrimSpace(in.OldString) == "" {
				return "", fmt.Errorf("old_string required")
			}
			src := string(raw)
			matches := findEditStringMatches(src, in.OldString)
			if len(matches) == 0 {
				return "", fmt.Errorf("%w: the current file content has no such text, and no changes were written. Re-read the lines you meant to change and copy them from that output verbatim.", ErrOldStringNotFound)
			}
			if len(matches) > 1 && !in.ReplaceAll {
				if strings.Contains(src, in.OldString) {
					return "", fmt.Errorf("old_string is not unique; set replace_all or include more context")
				}
				return "", fmt.Errorf("old_string is not unique after normalization (%d matches); no changes were written. Include more surrounding context so it matches once, or set replace_all", len(matches))
			}
			out, err := applyEditStringMatches(src, matches, in.OldString, in.NewString)
			if err != nil {
				return "", err
			}
			beforeMode := beforeRegularFileMode(abs, true)
			snapshotPath := ""
			if st.savepointEnabled(ctx) {
				var err error
				snapshotPath, err = st.SnapshotBeforeWrite(ctx, abs, raw, true)
				if err != nil {
					return "", err
				}
			}
			cnt := len(matches)
			if err := atomicWrite(abs, []byte(out), 0o644); err != nil {
				return "", err
			}
			st.recordFileChange(ctx, state.FileChange{
				Path:           abs,
				ExistedBefore:  true,
				BeforeSnapshot: snapshotPath,
				AfterSHA256:    sha256Hex([]byte(out)),
				BeforeMode:     beforeMode,
				Origin:         "file_tool",
			})
			st.RecordPlanWrite(ctx, abs)
			fi2, err := statFile(abs)
			if err == nil && fi2 != nil {
				st.RememberWrite(abs, fi2.ModTime(), fi2.Size(), []byte(out))
			}
			st.StampPlanProvenance(ctx, abs)
			output := map[string]any{
				"status":   "ok",
				"abs_path": abs,
				"replaced": cnt,
			}
			if res.RepairedFrom != "" {
				output["repaired_from"] = res.RepairedFrom
			}
			if res.Draft != nil {
				output["skill_draft"] = map[string]any{
					"skill":      res.Draft.SkillName,
					"draft_path": res.Draft.Target,
					// The draft directory itself, not the file the write
					// landed in: a sub-file write's path names that file, so
					// only this fact addresses the draft a publish releases.
					"draft_dir": filepath.Join(res.Draft.Root, ".drafts", res.Draft.SkillName),
				}
			}
			attachTurnDiff(output, abs, raw, []byte(out))
			// What another agent did to this file in the last half hour travels
			// with the result the model reads, not with the card (plan 198 §3.4).
			peerNote := notePeerWrite(ctx, opts.Peers, abs)
			// Diagnostics are collected only after the write landed, so the wait
			// window can never fail or delay the write itself (spec §8.3.5).
			diag := reportEditDiagnostics(ctx, opts.CodeIntel, output, []FileChange{{AbsPath: abs, Before: raw, After: []byte(out)}})
			CaptureToolOutput(ctx, output)
			result := "ok"
			if note := skillWritePathRepairNote(res); note != "" {
				result = note + "\n\n" + result
			}
			if note := skillDraftWriteNote(res); note != "" {
				result = note + "\n\n" + result
			}
			if diag != "" {
				result += "\n\n" + diag
			}
			if peerNote != "" {
				result += "\n\n" + peerNote
			}
			return result, nil
		},
	)
}

type applyPatchOpKind string

const (
	applyPatchUpdate applyPatchOpKind = "update"
	applyPatchAdd    applyPatchOpKind = "add"
	applyPatchDelete applyPatchOpKind = "delete"
)

type applyPatchOperation struct {
	Kind     applyPatchOpKind
	Path     string
	MovePath string
	Hunks    []applyPatchHunk
	Body     string
}

type applyPatchHunk struct {
	Lines []applyPatchLine
}

type applyPatchLine struct {
	Kind byte
	Text string
}

type applyPatchFilePlan struct {
	AbsPath    string
	OpPath     string
	MoveAbs    string
	MoveOpPath string
	MoveBefore []byte
	Kind       applyPatchOpKind
	Before     []byte
	After      []byte
	Delete     bool
}

func maybeHandleApplyPatchCommand(ctx context.Context, st *State, rt *AgentToolRuntime, cmd string) (bool, string, error) {
	patch, ok, err := extractApplyPatchBody(cmd)
	if !ok || err != nil {
		return ok, "", err
	}
	ops, err := parseApplyPatch(patch)
	if err != nil {
		return true, "", err
	}
	out, err := applyPatchOperations(ctx, st, rt, patch, ops)
	return true, out, err
}

// ShellCommandIsApplyPatch reports whether command is a complete standalone
// apply_patch invocation. It uses the same parser as execution so approval
// routing cannot disagree with the command that will run.
func ShellCommandIsApplyPatch(command string) bool {
	patch, ok, err := extractApplyPatchBody(command)
	if !ok || err != nil {
		return false
	}
	_, err = parseApplyPatch(patch)
	return err == nil
}

// ApplyPatchWrite is one file an apply_patch would write, with the content the
// write would produce.
type ApplyPatchWrite struct {
	// Path is the absolute path the patch writes to, and OpPath the path the
	// patch spelled.
	Path   string
	OpPath string
	// Content is the file's content after the patch. Delete marks a removal,
	// which has no content to inspect.
	Content []byte
	Delete  bool
}

// PreviewApplyPatchWrites reports what an apply_patch command would write,
// without writing anything. It is the read-only counterpart of the apply path:
// both parse the same patch and resolve paths the same way, so a caller that
// has to judge the resulting content — the skill write guard, which refuses a
// SKILL.md that would land invisible — sees exactly what execution would
// produce. A patch that does not parse, or whose hunks do not apply, returns
// an error; the caller lets the real tool report its own failure in that case.
func PreviewApplyPatchWrites(ctx context.Context, st *State, command string) ([]ApplyPatchWrite, error) {
	patch, ok, err := extractApplyPatchBody(command)
	if !ok || err != nil {
		return nil, fmt.Errorf("not an apply_patch command")
	}
	ops, err := parseApplyPatch(patch)
	if err != nil {
		return nil, err
	}
	out := make([]ApplyPatchWrite, 0, len(ops))
	after := make(map[string][]byte, len(ops))
	for _, op := range ops {
		res, err := resolveApplyPatchPath(ctx, st, op.Path)
		if err != nil {
			return nil, err
		}
		write := ApplyPatchWrite{Path: res.Abs, OpPath: op.Path}
		switch op.Kind {
		case applyPatchAdd:
			write.Content = []byte(op.Body)
		case applyPatchUpdate:
			src := after[res.Abs]
			if src == nil {
				if raw, readErr := os.ReadFile(res.Abs); readErr == nil {
					src = raw
				}
			}
			next, applyErr := applyPatchHunks(string(src), op.Hunks)
			if applyErr != nil {
				return nil, applyErr
			}
			write.Content = []byte(next)
			if op.MovePath != "" {
				moveRes, moveErr := resolveApplyPatchPath(ctx, st, op.MovePath)
				if moveErr != nil {
					return nil, moveErr
				}
				out = append(out, ApplyPatchWrite{Path: moveRes.Abs, OpPath: op.MovePath, Content: write.Content})
			}
		case applyPatchDelete:
			write.Delete = true
		}
		after[res.Abs] = write.Content
		out = append(out, write)
	}
	return out, nil
}

func extractApplyPatchBody(cmd string) (string, bool, error) {
	cmd = strings.ReplaceAll(cmd, "\r\n", "\n")
	cmd = strings.ReplaceAll(cmd, "\r", "\n")
	lines := strings.Split(cmd, "\n")
	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	if start >= len(lines) {
		return "", false, nil
	}
	first := strings.TrimSpace(lines[start])
	if !strings.HasPrefix(first, "apply_patch") {
		return "", false, nil
	}
	if len(first) > len("apply_patch") {
		next := first[len("apply_patch")]
		if next != ' ' && next != '\t' && next != '<' {
			return "", false, nil
		}
	}
	if idx := strings.Index(first, "<<"); idx >= 0 {
		delim := strings.TrimSpace(first[idx+2:])
		if strings.HasPrefix(delim, "-") {
			delim = strings.TrimSpace(delim[1:])
		}
		fields := strings.Fields(delim)
		if len(fields) == 0 {
			return "", true, fmt.Errorf("apply_patch heredoc delimiter required")
		}
		delim = strings.Trim(fields[0], "'\"")
		if delim == "" {
			return "", true, fmt.Errorf("apply_patch heredoc delimiter required")
		}
		for i := start + 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == delim {
				for j := i + 1; j < len(lines); j++ {
					if strings.TrimSpace(lines[j]) != "" {
						return "", true, fmt.Errorf("apply_patch heredoc must not contain trailing shell commands")
					}
				}
				return strings.Join(lines[start+1:i], "\n"), true, nil
			}
		}
		return "", true, fmt.Errorf("apply_patch heredoc terminator %q not found", delim)
	}
	rest := strings.Join(lines[start+1:], "\n")
	if strings.HasPrefix(strings.TrimSpace(rest), "*** Begin Patch") {
		return rest, true, nil
	}
	return "", true, fmt.Errorf("apply_patch command must use a heredoc containing a patch")
}

func parseApplyPatch(body string) ([]applyPatchOperation, error) {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	body = strings.ReplaceAll(body, "\r", "\n")
	lines := strings.Split(body, "\n")
	i := 0
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	if i >= len(lines) || strings.TrimSpace(lines[i]) != "*** Begin Patch" {
		return nil, fmt.Errorf("apply_patch: missing *** Begin Patch marker")
	}
	i++
	var ops []applyPatchOperation
	for i < len(lines) {
		line := strings.TrimSpace(lines[i])
		switch {
		case line == "":
			i++
			continue
		case line == "*** End Patch":
			if len(ops) == 0 {
				return nil, fmt.Errorf("apply_patch: patch contains no file operations")
			}
			return ops, nil
		case strings.HasPrefix(line, "*** Update File:"):
			path := strings.TrimSpace(strings.TrimPrefix(line, "*** Update File:"))
			op, next, err := parseApplyPatchUpdate(path, lines, i+1)
			if err != nil {
				return nil, err
			}
			ops = append(ops, op)
			i = next
		case strings.HasPrefix(line, "*** Add File:"):
			path := strings.TrimSpace(strings.TrimPrefix(line, "*** Add File:"))
			op, next, err := parseApplyPatchAdd(path, lines, i+1)
			if err != nil {
				return nil, err
			}
			ops = append(ops, op)
			i = next
		case strings.HasPrefix(line, "*** Delete File:"):
			path := strings.TrimSpace(strings.TrimPrefix(line, "*** Delete File:"))
			if strings.TrimSpace(path) == "" {
				return nil, fmt.Errorf("apply_patch: delete file path required")
			}
			ops = append(ops, applyPatchOperation{Kind: applyPatchDelete, Path: cleanApplyPatchPath(path)})
			i++
		default:
			return nil, fmt.Errorf("apply_patch: unsupported patch line %q", lines[i])
		}
	}
	return nil, fmt.Errorf("apply_patch: missing *** End Patch marker")
}

func parseApplyPatchUpdate(path string, lines []string, i int) (applyPatchOperation, int, error) {
	path = cleanApplyPatchPath(path)
	if path == "" {
		return applyPatchOperation{}, i, fmt.Errorf("apply_patch: update file path required")
	}
	op := applyPatchOperation{Kind: applyPatchUpdate, Path: path}
	if i < len(lines) {
		trimmed := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trimmed, "*** Move to:") {
			op.MovePath = cleanApplyPatchPath(strings.TrimSpace(strings.TrimPrefix(trimmed, "*** Move to:")))
			if op.MovePath == "" {
				return applyPatchOperation{}, i, fmt.Errorf("apply_patch: move destination path required")
			}
			i++
		}
	}
	for i < len(lines) {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "*** End Patch" || strings.HasPrefix(trimmed, "*** Update File:") || strings.HasPrefix(trimmed, "*** Add File:") || strings.HasPrefix(trimmed, "*** Delete File:") {
			break
		}
		if !strings.HasPrefix(lines[i], "@@") {
			if strings.TrimSpace(lines[i]) == "" {
				i++
				continue
			}
			return applyPatchOperation{}, i, fmt.Errorf("apply_patch: update for %s must contain @@ hunks", path)
		}
		i++
		h := applyPatchHunk{}
		for i < len(lines) {
			trimmed = strings.TrimSpace(lines[i])
			if strings.HasPrefix(lines[i], "@@") || trimmed == "*** End Patch" || strings.HasPrefix(trimmed, "*** Update File:") || strings.HasPrefix(trimmed, "*** Add File:") || strings.HasPrefix(trimmed, "*** Delete File:") {
				break
			}
			if trimmed == "*** End of File" {
				i++
				break
			}
			if strings.HasPrefix(lines[i], `\ `) {
				i++
				continue
			}
			if lines[i] == "" {
				return applyPatchOperation{}, i, fmt.Errorf("apply_patch: malformed empty hunk line for %s", path)
			}
			k := lines[i][0]
			if k != ' ' && k != '-' && k != '+' {
				return applyPatchOperation{}, i, fmt.Errorf("apply_patch: malformed hunk line for %s: %q", path, lines[i])
			}
			h.Lines = append(h.Lines, applyPatchLine{Kind: k, Text: lines[i][1:]})
			i++
		}
		if len(h.Lines) == 0 {
			return applyPatchOperation{}, i, fmt.Errorf("apply_patch: empty hunk for %s", path)
		}
		op.Hunks = append(op.Hunks, h)
	}
	if len(op.Hunks) == 0 {
		return applyPatchOperation{}, i, fmt.Errorf("apply_patch: update for %s contains no hunks", path)
	}
	return op, i, nil
}

func parseApplyPatchAdd(path string, lines []string, i int) (applyPatchOperation, int, error) {
	path = cleanApplyPatchPath(path)
	if path == "" {
		return applyPatchOperation{}, i, fmt.Errorf("apply_patch: add file path required")
	}
	var sb strings.Builder
	for i < len(lines) {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "*** End Patch" || strings.HasPrefix(trimmed, "*** Update File:") || strings.HasPrefix(trimmed, "*** Add File:") || strings.HasPrefix(trimmed, "*** Delete File:") {
			break
		}
		if strings.HasPrefix(lines[i], `\ `) {
			i++
			continue
		}
		if lines[i] == "" {
			return applyPatchOperation{}, i, fmt.Errorf("apply_patch: malformed empty add line for %s", path)
		}
		if lines[i][0] != '+' {
			return applyPatchOperation{}, i, fmt.Errorf("apply_patch: add file lines for %s must start with +", path)
		}
		sb.WriteString(lines[i][1:])
		sb.WriteByte('\n')
		i++
	}
	return applyPatchOperation{Kind: applyPatchAdd, Path: path, Body: sb.String()}, i, nil
}

func cleanApplyPatchPath(path string) string {
	path = strings.TrimSpace(path)
	path = strings.Trim(path, "'\"")
	path = filepath.Clean(path)
	path = filepath.ToSlash(path)
	if strings.HasPrefix(path, "a/") || strings.HasPrefix(path, "b/") {
		path = path[2:]
	}
	if path == "." {
		return ""
	}
	return path
}

func applyPatchOperations(ctx context.Context, st *State, rt *AgentToolRuntime, patch string, ops []applyPatchOperation) (string, error) {
	if st == nil {
		return "", fmt.Errorf("nil state")
	}
	if len(ops) == 0 {
		return "", fmt.Errorf("apply_patch: patch contains no file operations")
	}
	absByPath := make(map[string]string, len(ops))
	moveAbsByPath := make(map[string]string, len(ops))
	resolvedPaths := make([]string, 0, len(ops)*2)
	hasNonPlanWrite := false
	var protectedReasons []string
	var protectedPaths []string
	var repairNotes []string
	var peerNotes []string
	for _, op := range ops {
		toolName := "edit_file"
		if op.Kind == applyPatchAdd {
			toolName = "write_file"
		}
		if err := st.GuardTool(ctx, toolName); err != nil {
			return "", err
		}
		res, err := resolveApplyPatchPath(ctx, st, op.Path)
		if err != nil {
			CaptureToolError(ctx, err)
			return "", err
		}
		abs, planWrite, protected := res.Abs, res.PlanWrite, res.Protected
		repairNotes = appendProtectedReason(repairNotes, skillWritePathRepairNote(res))
		repairNotes = appendProtectedReason(repairNotes, skillDraftWriteNote(res))
		absByPath[op.Path] = abs
		resolvedPaths = append(resolvedPaths, abs)
		hasNonPlanWrite = hasNonPlanWrite || !planWrite
		protectedReasons = appendProtectedReason(protectedReasons, protected)
		if protected != "" {
			protectedPaths = append(protectedPaths, abs)
		}
		if err := st.GuardWrite(ctx, abs); err != nil {
			return "", err
		}
		if err := st.preflightDestructive(ctx, toolName, patch, abs, toolName, map[string]any{"file_path": op.Path, "operation": string(op.Kind), "apply_patch": true}); err != nil {
			return "", err
		}
		if op.MovePath != "" {
			moveRes, err := resolveApplyPatchPath(ctx, st, op.MovePath)
			if err != nil {
				CaptureToolError(ctx, err)
				return "", err
			}
			moveAbs, movePlanWrite, moveProtected := moveRes.Abs, moveRes.PlanWrite, moveRes.Protected
			repairNotes = appendProtectedReason(repairNotes, skillWritePathRepairNote(moveRes))
			repairNotes = appendProtectedReason(repairNotes, skillDraftWriteNote(moveRes))
			moveAbsByPath[op.Path] = moveAbs
			resolvedPaths = append(resolvedPaths, moveAbs)
			hasNonPlanWrite = hasNonPlanWrite || !movePlanWrite
			protectedReasons = appendProtectedReason(protectedReasons, moveProtected)
			if moveProtected != "" {
				protectedPaths = append(protectedPaths, moveAbs)
			}
			if err := st.GuardWrite(ctx, moveAbs); err != nil {
				return "", err
			}
			if err := st.preflightDestructive(ctx, toolName, patch, moveAbs, toolName, map[string]any{"file_path": op.MovePath, "source_file_path": op.Path, "operation": "move", "apply_patch": true}); err != nil {
				return "", err
			}
		}
	}
	if hasNonPlanWrite {
		payload := map[string]any{
			"apply_patch":    true,
			"patch":          patch,
			"resolved_paths": uniqueSortedPaths(resolvedPaths),
		}
		markProtectedApproval(payload, strings.Join(protectedReasons, " "))
		if hook := st.ActionHook(); hook != nil {
			id, pending, err := hook(ctx, "apply_patch", payload)
			if err != nil {
				return "", err
			}
			if pending && id != "" {
				CaptureToolRequiresAction(ctx, id, "apply_patch", map[string]any{"requires_action": true, "apply_patch": true})
				return "", &RequiresActionError{ActionID: id, ActionKind: "apply_patch", ToolName: "apply_patch", ToolInput: payload, OriginatingToolCallID: ToolUseIDFromContext(ctx)}
			}
		} else if ApprovedActionIDFromContext(ctx) == "" && !SandboxBypassApprovedFromContext(ctx) {
			grantCWD, _ := WorkingDir(ctx)
			for _, path := range resolvedPaths {
				if _, err := ResolveWithinRoots(path, st.AllowedRoots()); err != nil && !st.PathGranted(path, safety.FileSystemAccessWrite, ConversationSessionIDFromContext(ctx), RunIDFromContext(ctx), grantCWD) {
					return "", fmt.Errorf("%w: %s", ErrPathNotAllowed, path)
				}
			}
		}
		// Past the gate the patch is authorized. Its protected targets no longer
		// ask a second time for the reads they still owe.
		for _, path := range protectedPaths {
			st.RememberApprovedWrite(path)
		}
	}
	uniqueAbs := make([]string, 0, len(absByPath))
	seen := map[string]struct{}{}
	for _, abs := range absByPath {
		if _, ok := seen[abs]; ok {
			continue
		}
		seen[abs] = struct{}{}
		uniqueAbs = append(uniqueAbs, abs)
	}
	for _, abs := range moveAbsByPath {
		if _, ok := seen[abs]; ok {
			continue
		}
		seen[abs] = struct{}{}
		uniqueAbs = append(uniqueAbs, abs)
	}
	sort.Strings(uniqueAbs)
	unlocks := make([]func(), 0, len(uniqueAbs))
	for _, abs := range uniqueAbs {
		unlocks = append(unlocks, lockFileWrite(abs))
	}
	defer func() {
		for i := len(unlocks) - 1; i >= 0; i-- {
			unlocks[i]()
		}
	}()

	byAbs := make(map[string]*applyPatchFilePlan, len(uniqueAbs))
	for _, op := range ops {
		abs := absByPath[op.Path]
		plan := byAbs[abs]
		if plan == nil {
			plan = &applyPatchFilePlan{AbsPath: abs, OpPath: op.Path, Kind: op.Kind}
			if raw, err := os.ReadFile(abs); err == nil {
				plan.Before = append([]byte(nil), raw...)
				plan.After = append([]byte(nil), raw...)
			} else if !os.IsNotExist(err) {
				return "", err
			}
			byAbs[abs] = plan
		}
		plan.Kind = op.Kind
		switch op.Kind {
		case applyPatchAdd:
			if len(plan.Before) > 0 || fileExists(abs) {
				return "", fmt.Errorf("apply_patch: add file already exists: %s", op.Path)
			}
			plan.After = []byte(op.Body)
			plan.Delete = false
		case applyPatchUpdate:
			if plan.Delete {
				return "", fmt.Errorf("apply_patch: cannot update deleted file: %s", op.Path)
			}
			if !fileExists(abs) && len(plan.Before) == 0 {
				return "", fmt.Errorf("apply_patch: update file does not exist: %s", op.Path)
			}
			out, err := applyPatchHunks(string(plan.After), op.Hunks)
			if err != nil {
				return "", fmt.Errorf("apply_patch: %s: %w", op.Path, err)
			}
			plan.After = []byte(out)
			plan.Delete = false
			if moveAbs := moveAbsByPath[op.Path]; moveAbs != "" && moveAbs != abs {
				plan.MoveAbs = moveAbs
				plan.MoveOpPath = op.MovePath
				if raw, err := os.ReadFile(moveAbs); err == nil {
					plan.MoveBefore = append([]byte(nil), raw...)
				} else if !os.IsNotExist(err) {
					return "", err
				}
			}
		case applyPatchDelete:
			if !fileExists(abs) && len(plan.Before) == 0 {
				return "", fmt.Errorf("apply_patch: delete file does not exist: %s", op.Path)
			}
			plan.After = nil
			plan.Delete = true
		default:
			return "", fmt.Errorf("apply_patch: unsupported operation %q", op.Kind)
		}
	}

	files := make([]map[string]any, 0, len(byAbs))
	// All of one patch's files share a single diagnostics wait window (spec
	// §8.3.2): the changes are collected across the write loop and reach the
	// language-server runtime in one DidWrite call after the last write.
	var changes []FileChange
	for _, abs := range uniqueAbs {
		plan := byAbs[abs]
		if plan == nil {
			continue
		}
		// Existence is read before any write: the snapshot loop runs first, so
		// fileExists still reports the pre-write state of each path.
		absExisted := fileExists(abs)
		moveExisted := false
		if plan.MoveAbs != "" {
			moveExisted = fileExists(plan.MoveAbs)
		}
		// The pre-write modes are read before any write too, and the
		// snapshots are only taken for gated conversations: a rewind whose
		// ledger records nothing must not leave snapshots behind either.
		absBeforeMode := beforeRegularFileMode(abs, absExisted)
		moveBeforeMode := beforeRegularFileMode(plan.MoveAbs, moveExisted)
		absSnapshot := ""
		if st.savepointEnabled(ctx) {
			var snapErr error
			absSnapshot, snapErr = st.SnapshotBeforeWrite(ctx, abs, plan.Before, absExisted)
			if snapErr != nil {
				return "", snapErr
			}
		}
		moveSnapshot := ""
		if plan.MoveAbs != "" && st.savepointEnabled(ctx) {
			var snapErr error
			if moveSnapshot, snapErr = st.SnapshotBeforeWrite(ctx, plan.MoveAbs, plan.MoveBefore, moveExisted); snapErr != nil {
				return "", snapErr
			}
		}
		if plan.Delete {
			if err := os.Remove(abs); err != nil {
				return "", err
			}
			st.RememberWrite(abs, time.Now(), 0, nil)
			changes = append(changes, FileChange{AbsPath: abs, Before: plan.Before})
			st.recordFileChange(ctx, state.FileChange{
				Path:           abs,
				ExistedBefore:  absExisted,
				BeforeSnapshot: absSnapshot,
				Deleted:        true,
				BeforeMode:     absBeforeMode,
				Origin:         "file_tool",
			})
		} else {
			writePath := abs
			if plan.MoveAbs != "" {
				writePath = plan.MoveAbs
			}
			if err := os.MkdirAll(filepath.Dir(writePath), 0o755); err != nil {
				return "", err
			}
			if err := atomicWrite(writePath, plan.After, 0o644); err != nil {
				return "", err
			}
			if fi, err := statFile(writePath); err == nil && fi != nil {
				st.RememberWrite(writePath, fi.ModTime(), fi.Size(), plan.After)
			}
			// The destination of a move is what this conversation authored; a
			// deletion (above) authors nothing.
			st.RecordPlanWrite(ctx, writePath)
			st.StampPlanProvenance(ctx, writePath)
			if plan.MoveAbs != "" {
				if err := os.Remove(abs); err != nil {
					return "", err
				}
				st.RememberWrite(abs, time.Now(), 0, nil)
				// The moved-from path never reaches attachTurnDiff — the entry
				// below carries only the destination — so announce it here: a
				// concurrent shell card, in this process or another, must not
				// claim this deletion (plans 180, 186).
				noteToolFileWrite(abs, time.Now())
				// The same deletion goes into the peer identity ledger: the
				// source of a move is gone, and the other agents' guards need to
				// know who removed it (plan 198).
				notePeerFileWrite(ctx, rt, abs)
				changes = append(changes, FileChange{AbsPath: abs, Before: plan.Before})
				changes = append(changes, FileChange{AbsPath: plan.MoveAbs, Before: plan.MoveBefore, After: plan.After})
				st.recordFileChange(ctx, state.FileChange{
					Path:           abs,
					ExistedBefore:  absExisted,
					BeforeSnapshot: absSnapshot,
					Deleted:        true,
					BeforeMode:     absBeforeMode,
					Origin:         "file_tool",
				})
				st.recordFileChange(ctx, state.FileChange{
					Path:           plan.MoveAbs,
					ExistedBefore:  moveExisted,
					BeforeSnapshot: moveSnapshot,
					AfterSHA256:    sha256Hex(plan.After),
					BeforeMode:     moveBeforeMode,
					Origin:         "file_tool",
				})
			} else {
				changes = append(changes, FileChange{AbsPath: writePath, Before: plan.Before, After: plan.After})
				st.recordFileChange(ctx, state.FileChange{
					Path:           writePath,
					ExistedBefore:  absExisted,
					BeforeSnapshot: absSnapshot,
					AfterSHA256:    sha256Hex(plan.After),
					BeforeMode:     absBeforeMode,
					Origin:         "file_tool",
				})
			}
		}
		outputPath := abs
		if plan.MoveAbs != "" {
			outputPath = plan.MoveAbs
		}
		entry := map[string]any{"abs_path": outputPath, "operation": string(plan.Kind)}
		entry["display_path"] = displayPathFor(ctx, outputPath)
		if plan.MoveAbs != "" {
			entry["source_abs_path"] = abs
			entry["move_path"] = plan.MoveOpPath
			entry["source_display_path"] = displayPathFor(ctx, abs)
		}
		attachTurnDiff(entry, outputPath, plan.Before, plan.After)
		if note := notePeerWrite(ctx, peersOf(rt), outputPath); note != "" {
			peerNotes = append(peerNotes, note)
		}
		files = append(files, entry)
	}
	stdout := fmt.Sprintf("Applied patch to %d file(s).\n", len(files))
	// A repaired path is reported the same way a repaired read is: the model has
	// to learn which file it actually changed.
	if len(repairNotes) > 0 {
		stdout = strings.Join(repairNotes, "\n") + "\n\n" + stdout
	}
	// The summary rides on a temporary map so the one delta reaches both the
	// returned payload and the completion event the surfaces render from.
	diagOutput := map[string]any{}
	diag := reportEditDiagnostics(ctx, codeIntelOf(rt), diagOutput, changes)
	if diag != "" {
		stdout += "\n" + diag + "\n"
	}
	// The peer notes ride at the end of the same text, one line per path,
	// because they say what happened to a file this call wrote rather than
	// what the call did (plan 198 §3.4).
	if len(peerNotes) > 0 {
		stdout += "\n" + strings.Join(peerNotes, "\n") + "\n"
	}
	payload := map[string]any{
		"stdout":      stdout,
		"stderr":      "",
		"exit_code":   0,
		"apply_patch": true,
		"files":       files,
	}
	completionOutput := appendToolExecutionMetadata(ctx, st, map[string]any{
		"stdout":       stdout,
		"stderr":       "",
		"exit_code":    0,
		"stdout_bytes": len(stdout),
		"stderr_bytes": 0,
		"apply_patch":  true,
		"files":        files,
	}, rt, safety.ToolKindShell)
	if summary, ok := diagOutput["lsp_diagnostics"]; ok {
		payload["lsp_diagnostics"] = summary
		completionOutput["lsp_diagnostics"] = summary
	}
	if rt != nil && rt.YOLO {
		payload["yolo"] = true
		payload["approval_bypassed_by_yolo"] = true
	}
	CaptureToolCompletion(ctx, ToolCompletionPayload{
		Output: completionOutput,
	})
	b, _ := json.Marshal(payload)
	return string(b), nil
}

// resolveApplyPatchPath settles one operation's path the way
// resolveGuardedWritePath settles a write_file path: where it lands, whether it
// is the plan file, and the sentence the approval has to show when the target is
// protected. Two refusals stay hard because no approval repairs them — an
// explicit deny the operator configured, and another primary agent's workspace.
func resolveApplyPatchPath(ctx context.Context, st *State, path string) (writePathResolution, error) {
	if planPath, ok := planFileWriteTarget(ctx, path); ok {
		return writePathResolution{Abs: planPath, PlanWrite: true}, nil
	}
	if st == nil {
		return writePathResolution{}, fmt.Errorf("nil state")
	}
	// The version store answers first, for the same reasons a write_file
	// path goes through it: formal-directory writes land in the skill's
	// draft, and the version records or a whole skill directory are refused.
	if draft, handled, err := st.resolveSkillDraftWrite(path); err != nil {
		return writePathResolution{}, err
	} else if handled {
		out := draft
		if err := st.GuardWrite(ctx, out.Abs); err != nil {
			return writePathResolution{}, err
		}
		if out.Protected == "" {
			out.Protected = st.ProtectedWriteReason(ctx, out.Abs)
		}
		return out, nil
	}
	if target, item, ok := st.LoadedSkillWriteTarget(path); ok {
		out := writePathResolution{Abs: target, Protected: loadedSkillWriteReason(target, item)}
		if normalizeRootPath(path) != target {
			out.RepairedFrom, out.Skill = strings.TrimSpace(path), item
		}
		return out, nil
	}
	abs, err := ResolvePath(ctx, path)
	if err != nil {
		return writePathResolution{}, err
	}
	abs = filepath.Clean(abs)
	grantCWD, _ := WorkingDir(ctx)
	if st.PathDeniedByGrant(abs, ConversationSessionIDFromContext(ctx), RunIDFromContext(ctx), grantCWD) {
		return writePathResolution{}, fmt.Errorf("%w: denied by request_permissions grant: %s", ErrPathNotAllowed, abs)
	}
	if st.PathOverlapsSiblingPrimaryWorkspace(abs) {
		return writePathResolution{}, fmt.Errorf("%w: primary agent workspace isolation blocks %s", ErrPathNotAllowed, path)
	}
	volumeRoot := string(filepath.Separator)
	if volume := filepath.VolumeName(abs); volume != "" {
		volumeRoot = volume + string(filepath.Separator)
	}
	resolved, err := ResolveWithinRoots(abs, []string{volumeRoot})
	if err != nil {
		return writePathResolution{}, err
	}
	return writePathResolution{Abs: resolved, Protected: st.ProtectedWriteReason(ctx, resolved)}, nil
}

func uniqueSortedPaths(paths []string) []string {
	seen := make(map[string]struct{}, len(paths))
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		path = filepath.Clean(strings.TrimSpace(path))
		if path == "" {
			continue
		}
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func applyPatchHunks(src string, hunks []applyPatchHunk) (string, error) {
	out := src
	searchStart := 0
	for _, h := range hunks {
		oldChunk, newChunk := h.oldNewChunks()
		if oldChunk == "" {
			if src != "" || searchStart != 0 {
				return "", fmt.Errorf("empty-context insertion hunk is ambiguous")
			}
			out = newChunk + out
			searchStart = len(newChunk)
			continue
		}
		idx, oldLen := findPatchChunk(out, oldChunk, searchStart)
		if idx < 0 {
			return "", fmt.Errorf("hunk context not found")
		}
		out = out[:idx] + newChunk + out[idx+oldLen:]
		searchStart = idx + len(newChunk)
	}
	return out, nil
}

func (h applyPatchHunk) oldNewChunks() (string, string) {
	var oldChunk, newChunk strings.Builder
	for _, line := range h.Lines {
		switch line.Kind {
		case ' ':
			oldChunk.WriteString(line.Text)
			oldChunk.WriteByte('\n')
			newChunk.WriteString(line.Text)
			newChunk.WriteByte('\n')
		case '-':
			oldChunk.WriteString(line.Text)
			oldChunk.WriteByte('\n')
		case '+':
			newChunk.WriteString(line.Text)
			newChunk.WriteByte('\n')
		}
	}
	return oldChunk.String(), newChunk.String()
}

func findPatchChunk(src, oldChunk string, start int) (int, int) {
	if start < 0 || start > len(src) {
		start = 0
	}
	if idx := strings.Index(src[start:], oldChunk); idx >= 0 {
		return start + idx, len(oldChunk)
	}
	if strings.HasSuffix(oldChunk, "\n") {
		trimmed := strings.TrimSuffix(oldChunk, "\n")
		if trimmed != "" {
			if idx := strings.Index(src[start:], trimmed); idx >= 0 && start+idx+len(trimmed) == len(src) {
				return start + idx, len(trimmed)
			}
			if idx := strings.Index(src, trimmed); idx >= 0 && idx+len(trimmed) == len(src) {
				return idx, len(trimmed)
			}
		}
	}
	if idx := strings.Index(src, oldChunk); idx >= 0 {
		return idx, len(oldChunk)
	}
	return -1, 0
}

type fileWriteLock struct {
	mu   sync.Mutex
	refs int
}

var fileWriteLocks = struct {
	sync.Mutex
	byPath map[string]*fileWriteLock
}{
	byPath: make(map[string]*fileWriteLock),
}

func lockFileWrite(absPath string) func() {
	path := filepath.Clean(strings.TrimSpace(absPath))
	if path == "" || path == "." {
		return func() {}
	}
	fileWriteLocks.Lock()
	l := fileWriteLocks.byPath[path]
	if l == nil {
		l = &fileWriteLock{}
		fileWriteLocks.byPath[path] = l
	}
	l.refs++
	fileWriteLocks.Unlock()

	l.mu.Lock()
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Unlock()
			fileWriteLocks.Lock()
			l.refs--
			if l.refs <= 0 && fileWriteLocks.byPath[path] == l {
				delete(fileWriteLocks.byPath, path)
			}
			fileWriteLocks.Unlock()
		})
	}
}

const (
	leftSingleCurlyQuote  = "‘"
	rightSingleCurlyQuote = "’"
	leftDoubleCurlyQuote  = "“"
	rightDoubleCurlyQuote = "”"
)

func normalizeTextEditQuotes(s string) string {
	s = strings.ReplaceAll(s, leftSingleCurlyQuote, "'")
	s = strings.ReplaceAll(s, rightSingleCurlyQuote, "'")
	s = strings.ReplaceAll(s, leftDoubleCurlyQuote, `"`)
	s = strings.ReplaceAll(s, rightDoubleCurlyQuote, `"`)
	return s
}

// editStringMatch is one place old_string matches the file: a byte range of the
// original content, Start inclusive and End exclusive.
type editStringMatch struct {
	Start int
	End   int
}

// editNormToken is one unit of the normalized form: the byte range it occupies
// in the normalized text and the byte range it consumed in the original.
type editNormToken struct {
	NormStart int
	NormEnd   int
	OrigStart int
	OrigEnd   int
}

// editNormalizedText is one pass of the transcription tolerance over a string:
// the normalized bytes plus the token stream that maps them back. Every token
// covers a non-empty range on both sides, so a match that begins and ends on
// token boundaries maps to the smallest original span that produced it and
// never to bytes the match did not consume.
type editNormalizedText struct {
	Norm   string
	Tokens []editNormToken
}

// findEditStringMatches reports every place requested matches src.
//
// Exact matches win outright: when the text appears verbatim, only those spans
// are returned, so the tolerance never widens a write the caller asked for
// precisely. Only when there is no exact match does the combined normalization
// run — curly/straight quotes, runs of spaces and tabs, trailing whitespace on
// a line, and CRLF vs LF, all in one pass so they can differ together — and
// every normalized candidate is returned. The caller decides whether one
// candidate is enough or replace_all covers them; picking one on the caller's
// behalf is what let an ambiguous match edit the wrong line.
func findEditStringMatches(src, requested string) []editStringMatch {
	if src == "" || requested == "" {
		return nil
	}
	var matches []editStringMatch
	for from := 0; from < len(src); {
		idx := strings.Index(src[from:], requested)
		if idx < 0 {
			break
		}
		start := from + idx
		matches = append(matches, editStringMatch{Start: start, End: start + len(requested)})
		from = start + len(requested)
	}
	if len(matches) > 0 {
		return matches
	}
	file := normalizeEditText(src)
	want := normalizeEditText(requested).Norm
	if want == "" {
		return nil
	}
	for from := 0; from+len(want) <= len(file.Norm); {
		idx := strings.Index(file.Norm[from:], want)
		if idx < 0 {
			break
		}
		normStart := from + idx
		normEnd := normStart + len(want)
		if start, end, ok := file.origSpan(normStart, normEnd); ok {
			matches = append(matches, editStringMatch{Start: start, End: end})
		}
		from = normEnd
	}
	return matches
}

// origSpan maps a normalized byte range onto the smallest original byte range
// that produced it. Both ends must land on token boundaries: a match starting
// or ending inside a token cannot be attributed to whole original bytes, so it
// is not a candidate. The exclusive end is the original end of the last token
// the match consumed — not the start of the next one, which would swallow the
// whitespace or carriage return that follows.
func (n *editNormalizedText) origSpan(normStart, normEnd int) (int, int, bool) {
	if normStart < 0 || normStart >= normEnd || normEnd > len(n.Norm) {
		return 0, 0, false
	}
	first := sort.Search(len(n.Tokens), func(i int) bool { return n.Tokens[i].NormEnd > normStart })
	if first >= len(n.Tokens) || n.Tokens[first].NormStart != normStart {
		return 0, 0, false
	}
	last := sort.Search(len(n.Tokens), func(i int) bool { return n.Tokens[i].NormEnd >= normEnd })
	if last >= len(n.Tokens) || n.Tokens[last].NormEnd != normEnd {
		return 0, 0, false
	}
	return n.Tokens[first].OrigStart, n.Tokens[last].OrigEnd, true
}

// normalizeEditText produces the combined, reversible transcription tolerance
// for s. Every accepted difference is folded into this one pass so quotes and
// whitespace can differ at the same time and still line up:
//   - curly single and double quotes fold onto their straight counterparts;
//   - a run of spaces and tabs folds onto one space, and is dropped when it
//     ends the line or the file, so "x   " matches "x";
//   - CRLF folds onto LF and is one token covering both bytes;
//   - a standalone CR is dropped, as it always was.
//
// Nothing semantic is folded. A leading "> " or "+", an escape sequence or a
// stale sentence stays in the normalized text, so text copied from a quoted
// view or a diff still fails to match instead of being guessed at.
func normalizeEditText(s string) editNormalizedText {
	var b strings.Builder
	b.Grow(len(s))
	n := editNormalizedText{Tokens: make([]editNormToken, 0, len(s))}
	appendToken := func(emitted string, origStart, origEnd int) {
		normStart := b.Len()
		b.WriteString(emitted)
		n.Tokens = append(n.Tokens, editNormToken{NormStart: normStart, NormEnd: b.Len(), OrigStart: origStart, OrigEnd: origEnd})
	}
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\r' && i+1 < len(s) && s[i+1] == '\n':
			appendToken("\n", i, i+2)
			i += 2
		case c == '\r':
			i++
		case c == ' ' || c == '\t':
			j := i
			for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
				j++
			}
			// A run that ends the line — before CRLF, before LF or at the end
			// of the file — is dropped, so trailing whitespace cannot make an
			// otherwise identical line fail to match.
			endsLine := j >= len(s) || s[j] == '\n' || (s[j] == '\r' && j+1 < len(s) && s[j+1] == '\n')
			if !endsLine {
				appendToken(" ", i, j)
			}
			i = j
		default:
			r, size := utf8.DecodeRuneInString(s[i:])
			raw := s[i : i+size]
			if r < utf8.RuneSelf {
				appendToken(raw, i, i+size)
			} else if folded := normalizeTextEditQuotes(raw); folded != raw {
				appendToken(folded, i, i+size)
			} else {
				appendToken(raw, i, i+size)
			}
			i += size
		}
	}
	n.Norm = b.String()
	return n
}

// applyEditStringMatches builds the post-edit content in one forward pass over
// spans that are already sorted and disjoint. Each span's own on-disk text is
// the style reference for its replacement, so a quote, indentation or line
// ending the caller transcribed differently cannot leak into the file.
func applyEditStringMatches(src string, matches []editStringMatch, requestedOld, requestedNew string) (string, error) {
	var b strings.Builder
	b.Grow(len(src))
	prev := 0
	for _, m := range matches {
		if m.Start < prev || m.Start >= m.End || m.End > len(src) {
			return "", fmt.Errorf("internal: invalid edit span %d..%d", m.Start, m.End)
		}
		actualOld := src[m.Start:m.End]
		replacement := preserveTextEditQuoteStyle(requestedOld, actualOld, requestedNew)
		replacement = preserveIndentationStyle(requestedOld, actualOld, replacement)
		replacement, err := preserveTextEditLineEndings(requestedOld, actualOld, replacement)
		if err != nil {
			return "", err
		}
		b.WriteString(src[prev:m.Start])
		b.WriteString(replacement)
		prev = m.End
	}
	b.WriteString(src[prev:])
	return b.String(), nil
}

// preserveTextEditLineEndings keeps the line endings the file already uses when
// the caller's old_string carried different ones: a match that only leaned on
// CRLF/LF normalization must not turn the file into a mixed-ending one.
//
// A matched region whose own text mixes CRLF and LF cannot say which style the
// replacement should follow, so a normalized edit there is refused; the caller
// can still edit it by sending the exact bytes.
func preserveTextEditLineEndings(requestedOld, actualOld, newString string) (string, error) {
	actualEOLs := editLineEndings(actualOld)
	if len(actualEOLs) == 0 {
		return newString, nil
	}
	if slices.Equal(actualEOLs, editLineEndings(requestedOld)) {
		return newString, nil
	}
	crlf := actualEOLs[0] == "\r\n"
	for _, eol := range actualEOLs[1:] {
		if (eol == "\r\n") != crlf {
			return "", fmt.Errorf("old_string matches this text only after normalizing line endings, and that text itself mixes CRLF and LF, so the replacement's line endings cannot be derived safely; no changes were written. Re-read the exact bytes and retry with old_string copied verbatim, including its line endings")
		}
	}
	unified := strings.ReplaceAll(newString, "\r\n", "\n")
	if crlf {
		return strings.ReplaceAll(unified, "\n", "\r\n"), nil
	}
	return unified, nil
}

// editLineEndings lists the line endings of s in the order they appear, each
// entry either CRLF or LF.
func editLineEndings(s string) []string {
	eols := make([]string, 0, strings.Count(s, "\n"))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\r':
			if i+1 < len(s) && s[i+1] == '\n' {
				eols = append(eols, "\r\n")
				i++
			}
		case '\n':
			eols = append(eols, "\n")
		}
	}
	return eols
}

func preserveTextEditQuoteStyle(oldString, actualOldString, newString string) string {
	if oldString == actualOldString {
		return newString
	}
	hasDouble := strings.Contains(actualOldString, leftDoubleCurlyQuote) || strings.Contains(actualOldString, rightDoubleCurlyQuote)
	hasSingle := strings.Contains(actualOldString, leftSingleCurlyQuote) || strings.Contains(actualOldString, rightSingleCurlyQuote)
	out := newString
	if hasDouble {
		out = applyCurlyDoubleQuotes(out)
	}
	if hasSingle {
		out = applyCurlySingleQuotes(out)
	}
	return out
}

// preserveIndentationStyle re-indents newString so its leading whitespace
// matches the on-disk style (actualOldString) when the caller's oldString used
// a different indentation (e.g. spaces instead of tabs). It only adjusts
// leading whitespace per line, and only when:
//   - oldString and actualOldString have the same number of lines, and
//   - newString has the same number of lines, and
//   - the new line's leading whitespace equals the caller's old leading
//     whitespace (i.e. the caller preserved the original indentation rather
//     than intentionally changing it).
//
// This keeps Go files tab-indented and other files consistent with their
// existing style without clobbering deliberate indentation changes.
func preserveIndentationStyle(oldString, actualOldString, newString string) string {
	if oldString == actualOldString {
		return newString
	}
	oldLines := strings.Split(oldString, "\n")
	actualLines := strings.Split(actualOldString, "\n")
	newLines := strings.Split(newString, "\n")
	if len(oldLines) != len(actualLines) || len(newLines) != len(oldLines) {
		return newString
	}
	changed := false
	for i := range newLines {
		oldLead := leadingWhitespace(oldLines[i])
		actualLead := leadingWhitespace(actualLines[i])
		if oldLead == actualLead {
			continue
		}
		// Only re-indent when the new line kept the caller's original indentation.
		if leadingWhitespace(newLines[i]) != oldLead {
			continue
		}
		newLines[i] = actualLead + strings.TrimLeft(newLines[i], " \t")
		changed = true
	}
	if !changed {
		return newString
	}
	return strings.Join(newLines, "\n")
}

// leadingWhitespace returns the leading run of spaces and tabs of s.
func leadingWhitespace(s string) string {
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return s[:i]
}

func applyCurlyDoubleQuotes(s string) string {
	runes := []rune(s)
	out := strings.Builder{}
	for i, r := range runes {
		if r == '"' {
			if isOpeningQuoteContext(runes, i) {
				out.WriteString(leftDoubleCurlyQuote)
			} else {
				out.WriteString(rightDoubleCurlyQuote)
			}
			continue
		}
		out.WriteRune(r)
	}
	return out.String()
}

func applyCurlySingleQuotes(s string) string {
	runes := []rune(s)
	out := strings.Builder{}
	for i, r := range runes {
		if r == '\'' {
			prevIsLetter := i > 0 && isLetter(runes[i-1])
			nextIsLetter := i < len(runes)-1 && isLetter(runes[i+1])
			if prevIsLetter && nextIsLetter {
				out.WriteString(rightSingleCurlyQuote)
			} else if isOpeningQuoteContext(runes, i) {
				out.WriteString(leftSingleCurlyQuote)
			} else {
				out.WriteString(rightSingleCurlyQuote)
			}
			continue
		}
		out.WriteRune(r)
	}
	return out.String()
}

func isOpeningQuoteContext(runes []rune, index int) bool {
	if index == 0 {
		return true
	}
	switch runes[index-1] {
	case ' ', '\t', '\n', '\r', '(', '[', '{', '—', '–':
		return true
	default:
		return false
	}
}

func isLetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= 'À' && r <= 'ɏ')
}
