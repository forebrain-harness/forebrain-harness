// Deliverables: the present_files tool, the file classification every
// artifact surface shares, and the card formatting for the tool's steps.
//
// A deliverable exists when the model says so: present_files registers each
// presented file in fb_artifacts when the model judges the work complete and
// hands it over, and every surface that shows what a conversation delivered —
// the web card, the run's end frame, a batch task's integrator — reads that
// table. Intermediate scripts and scratch files are never artifacts because
// the model never presents them. Two harness rules sit on top. Batch
// conversations (an integration surface, not an end user): at each execution
// end the engine also registers the not-yet-delivered files left in the
// protocol folder outputs/ (pkg/turn/batch.go). Coding conversations (owner
// 2026-11-21): the work is the deliverable, so at each turn's end the engine
// also registers every file the turn's file tools wrote — inside the project
// directory or outside it (owner 2026-12-15) — that the model did not
// present (pkg/turn/deliverables.go) — there a presentation adds the title
// and description rather than the entry.
//
// What counts as a deliverable is also the project type's own rule, so the
// tool's description and the sentence its result carries are chosen per type
// (presentFilesCopyFor): a coding conversation is asked for the files the
// turn changed — inside the project directory or outside it (owner
// 2026-12-15) — an office one for the finished documents it produced and a
// batch task for what it left in outputs/ — one contract, three sets of
// words. Only a coding conversation may present a path outside the project
// directory; the other two still refuse it.
package tool

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// presentFilesToolName is the one deliverable action. It is registered for
// every project type (the runner passes the session's project type), and
// only the primary agent may call it.
const presentFilesToolName = "present_files"

// The tool's contract with the model, one set of words per project type
// (presentFilesCopyFor): each description leads with that type's delivery
// rule — the first rule the type's prompt states — and closes with the
// mechanics all three share. Teaching the model when to deliver is prompt
// work; what the tool does is this text. Each is frozen verbatim in
// testdata/present_files_description_<type>.golden.
const presentFilesToolDescriptionCoding = "When the user's message names the files to deliver, present exactly those — no others and none missing — even if this turn changed more. Otherwise, in this project the work itself is the deliverable: every file this turn created or modified — inside the project directory or outside it — source code, scripts, configuration, data, documents, images, audio or video, archives; no kind of file is excluded. Do not present a file this turn did not change, a deleted file, or a file created only to have something to present. Call it once, after the files are final, listing every deliverable; each one gets a download and preview card. Paths are relative to the project directory, or absolute for a file outside it. Presenting the same path again later records a new version."
const presentFilesToolDescriptionOffice = "When the user's message names the files to deliver, present exactly those — no others and none missing. Otherwise the deliverables are the finished work this turn produced: documents, spreadsheets, slides, PDFs, images, audio or video, HTML or Markdown pages, archives. Do not present helper scripts, intermediate data or scratch files (they belong in the project's .work/ folder) unless the user explicitly asked for them, or anything you have not finished. Call it once, after the files are final, listing every deliverable; each one gets a download and preview card. Paths must be inside the project directory — save or copy a deliverable there first if it was written elsewhere. Presenting the same path again later records a new version."
const presentFilesToolDescriptionBatch = "When the task message names the files to deliver, present exactly those — no others and none missing. Otherwise the deliverables are the files in this execution's outputs/ folder (the task workspace), which the calling system reads as the task's result. Never present helper scripts or intermediate data from .work/, and never a file that is not final. Call it once, after the files are final, listing every deliverable; each one gets a download and preview card. Paths must be inside the project directory — save or copy a deliverable there first if it was written elsewhere. Presenting the same path again later records a new version."

// artifactClass is one row of the classification table below.
type artifactClass struct {
	kind    string
	mime    string
	preview string
}

// artifactClasses maps a lowercase file extension to what the file is and how
// a surface may show it. ClassifyArtifact is the single source: the web card,
// the gateway's content serving and the integration docs all read these
// values, so a new format means one new row here plus its test — never a
// per-surface table.
var artifactClasses = map[string]artifactClass{
	// Documents.
	"docx": {kind: "document", mime: "application/vnd.openxmlformats-officedocument.wordprocessingml.document", preview: "docx"},
	"doc":  {kind: "document", mime: "application/msword", preview: "office_pdf"},
	"odt":  {kind: "document", mime: "application/vnd.oasis.opendocument.text", preview: "office_pdf"},
	"rtf":  {kind: "document", mime: "application/rtf", preview: "office_pdf"},
	// Spreadsheets.
	"xlsx": {kind: "spreadsheet", mime: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", preview: "sheet"},
	"xlsm": {kind: "spreadsheet", mime: "application/vnd.ms-excel.sheet.macroEnabled.12", preview: "sheet"},
	"xls":  {kind: "spreadsheet", mime: "application/vnd.ms-excel", preview: "sheet"},
	"ods":  {kind: "spreadsheet", mime: "application/vnd.oasis.opendocument.spreadsheet", preview: "sheet"},
	"csv":  {kind: "spreadsheet", mime: "text/csv", preview: "text"},
	"tsv":  {kind: "spreadsheet", mime: "text/tab-separated-values", preview: "text"},
	// Presentations.
	"pptx": {kind: "presentation", mime: "application/vnd.openxmlformats-officedocument.presentationml.presentation", preview: "office_pdf"},
	"ppt":  {kind: "presentation", mime: "application/vnd.ms-powerpoint", preview: "office_pdf"},
	"odp":  {kind: "presentation", mime: "application/vnd.oasis.opendocument.presentation", preview: "office_pdf"},
	// PDF renders itself.
	"pdf": {kind: "pdf", mime: "application/pdf", preview: "pdf"},
	// Images.
	"png":  {kind: "image", mime: "image/png", preview: "image"},
	"jpg":  {kind: "image", mime: "image/jpeg", preview: "image"},
	"jpeg": {kind: "image", mime: "image/jpeg", preview: "image"},
	"gif":  {kind: "image", mime: "image/gif", preview: "image"},
	"webp": {kind: "image", mime: "image/webp", preview: "image"},
	"bmp":  {kind: "image", mime: "image/bmp", preview: "image"},
	"svg":  {kind: "image", mime: "image/svg+xml", preview: "image"},
	// Audiovisual.
	"mp4":  {kind: "video", mime: "video/mp4", preview: "video"},
	"m4v":  {kind: "video", mime: "video/mp4", preview: "video"},
	"webm": {kind: "video", mime: "video/webm", preview: "video"},
	"mov":  {kind: "video", mime: "video/quicktime", preview: "video"},
	"mp3":  {kind: "audio", mime: "audio/mpeg", preview: "audio"},
	"wav":  {kind: "audio", mime: "audio/wav", preview: "audio"},
	"m4a":  {kind: "audio", mime: "audio/mp4", preview: "audio"},
	"aac":  {kind: "audio", mime: "audio/aac", preview: "audio"},
	"ogg":  {kind: "audio", mime: "audio/ogg", preview: "audio"},
	"oga":  {kind: "audio", mime: "audio/ogg", preview: "audio"},
	"flac": {kind: "audio", mime: "audio/flac", preview: "audio"},
	// Pages.
	"html":     {kind: "html", mime: "text/html", preview: "html"},
	"htm":      {kind: "html", mime: "text/html", preview: "html"},
	"md":       {kind: "markdown", mime: "text/markdown", preview: "markdown"},
	"markdown": {kind: "markdown", mime: "text/markdown", preview: "markdown"},
	// Plain text: the browser renders it, never interprets it.
	"txt":  {kind: "text", mime: "text/plain", preview: "text"},
	"log":  {kind: "text", mime: "text/plain", preview: "text"},
	"json": {kind: "text", mime: "application/json", preview: "text"},
	"yaml": {kind: "text", mime: "text/plain", preview: "text"},
	"yml":  {kind: "text", mime: "text/plain", preview: "text"},
	"xml":  {kind: "text", mime: "text/plain", preview: "text"},
	"sql":  {kind: "text", mime: "text/plain", preview: "text"},
	"py":   {kind: "text", mime: "text/plain", preview: "text"},
	"js":   {kind: "text", mime: "text/plain", preview: "text"},
	"ts":   {kind: "text", mime: "text/plain", preview: "text"},
	"go":   {kind: "text", mime: "text/plain", preview: "text"},
	"java": {kind: "text", mime: "text/plain", preview: "text"},
	"c":    {kind: "text", mime: "text/plain", preview: "text"},
	"h":    {kind: "text", mime: "text/plain", preview: "text"},
	"cpp":  {kind: "text", mime: "text/plain", preview: "text"},
	"sh":   {kind: "text", mime: "text/plain", preview: "text"},
	"css":  {kind: "text", mime: "text/plain", preview: "text"},
	// Archives: zip and tar list their entries; the rest only download.
	"zip": {kind: "archive", mime: "application/zip", preview: "archive"},
	"tar": {kind: "archive", mime: "application/x-tar", preview: "archive"},
	"tgz": {kind: "archive", mime: "application/gzip", preview: "archive"},
	"7z":  {kind: "archive", mime: "application/x-7z-compressed", preview: ""},
	"rar": {kind: "archive", mime: "application/vnd.rar", preview: ""},
	// Design sources.
	"psd":    {kind: "design", mime: "image/vnd.adobe.photoshop", preview: ""},
	"ai":     {kind: "design", mime: "application/octet-stream", preview: ""},
	"sketch": {kind: "design", mime: "application/octet-stream", preview: ""},
	"fig":    {kind: "design", mime: "application/octet-stream", preview: ""},
	"xd":     {kind: "design", mime: "application/octet-stream", preview: ""},
	"rp":     {kind: "design", mime: "application/octet-stream", preview: ""},
	// CAD drawings.
	"dwg": {kind: "cad", mime: "application/acad", preview: ""},
	"dxf": {kind: "cad", mime: "application/dxf", preview: ""},
}

// ClassifyArtifact names what a delivered file is, for people and for the
// systems that integrate with forebrain: document, spreadsheet, presentation,
// pdf, image, video, audio, html, markdown, text, archive, design, cad or
// other. ArtifactPreview names how a surface may show it in place: image,
// video, audio, pdf, html, markdown, text, docx, sheet, office_pdf (converted
// to PDF by LibreOffice), archive, or "" (download only).
//
// The lowercase extension decides; head is only the fallback for a file with
// no extension, via http.DetectContentType. Signature checks (a renamed
// image, a fake PDF) are the gateway's job when it serves the bytes.
func ClassifyArtifact(name string, head []byte) (kind, mimeType, preview string) {
	lower := strings.ToLower(filepath.Base(strings.TrimSpace(name)))
	if strings.HasSuffix(lower, ".tar.gz") {
		return "archive", "application/gzip", "archive"
	}
	ext := strings.TrimPrefix(filepath.Ext(lower), ".")
	if c, ok := artifactClasses[ext]; ok {
		return c.kind, c.mime, c.preview
	}
	if ext == "" && len(head) > 0 {
		if detected := strings.TrimSpace(http.DetectContentType(head)); detected != "" && detected != "application/octet-stream" {
			return classifyDetected(detected)
		}
	}
	mimeType = ""
	if ext != "" {
		mimeType = mime.TypeByExtension("." + ext)
	}
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	return "other", mimeType, ""
}

// classifyDetected maps a sniffed content type onto the class a file with
// that content is: the extension-less branch of ClassifyArtifact.
func classifyDetected(contentType string) (kind, mimeType, preview string) {
	base := contentType
	if i := strings.Index(base, ";"); i >= 0 {
		base = strings.TrimSpace(base[:i])
	}
	switch {
	case base == "application/pdf":
		return "pdf", base, "pdf"
	case base == "application/zip":
		return "archive", base, "archive"
	case strings.HasPrefix(base, "image/"):
		return "image", base, "image"
	case strings.HasPrefix(base, "video/"):
		return "video", base, "video"
	case strings.HasPrefix(base, "audio/"):
		return "audio", base, "audio"
	case strings.HasPrefix(base, "text/"):
		return "text", base, "text"
	}
	return "other", base, ""
}

type presentFileInput struct {
	Path        string `json:"path" jsonschema_description:"The file, relative to the project directory or an absolute path."`
	Title       string `json:"title,omitempty" jsonschema_description:"A short human title for the card, e.g. 2026 Q3 operating review. Defaults to the file name."`
	Description string `json:"description,omitempty" jsonschema_description:"One sentence on what the file is and what it is for."`
}

type presentFilesInput struct {
	Files []presentFileInput `json:"files" jsonschema:"minItems=1" jsonschema_description:"Every final deliverable of this task, in the order the user should see them."`
}

// The one sentence the tool answers with, per receiver: a person reading the
// conversation, or the calling system that handed a batch task over. The card
// is drawn from the rows it wrote, not from this text.
const presentFilesToolNoteUser = "The user now sees a download and preview card for each file."
const presentFilesToolNoteBatch = "The calling system receives the task's result, with a download and preview card for each file."

// presentFilesCopyFor is one project type's model-visible wording: the tool's
// description and the sentence its result carries. The behaviour behind the
// words is one contract in all three. The value arrives normalized
// (pkg/run/runner.go ProjectType), so the comparison matches batchProject's;
// keep the wording in step with agent.CodingDeliveryPrompt /
// agent.OfficeWorkPrompt / agent.BatchTaskPrompt — those prompts name this
// tool, and a mismatch is the defect this selector exists to remove.
func presentFilesCopyFor(projectType string) (description, note string) {
	switch projectType {
	case state.ProjectTypeOffice:
		return presentFilesToolDescriptionOffice, presentFilesToolNoteUser
	case state.ProjectTypeBatch:
		return presentFilesToolDescriptionBatch, presentFilesToolNoteBatch
	default:
		return presentFilesToolDescriptionCoding, presentFilesToolNoteUser
	}
}

// newPresentFilesTool builds the deliverable tool. It needs the session
// store (artifacts live in the state database) and is wired up for every
// project type: the words are that type's, the behaviour is one contract.
func newPresentFilesTool(st *State, rt *AgentToolRuntime) (*llm.Tool, error) {
	desc, note := presentFilesCopyFor(rt.ProjectType)
	return llm.NewTool(
		presentFilesToolName,
		desc,
		func(ctx context.Context, in *presentFilesInput) (string, error) {
			if rt == nil || rt.Sess == nil {
				return "", fmt.Errorf("present_files unavailable")
			}
			if IsSubagentRunFromContext(ctx) {
				return "", fmt.Errorf("present_files is only available to the primary agent; report the files back and let it present them")
			}
			if in == nil || len(in.Files) == 0 {
				return "", fmt.Errorf("present_files needs at least one file")
			}
			root, err := WorkingDir(ctx)
			if err != nil {
				return "", err
			}
			// A coding conversation's deliverable is every file the turn
			// changed, wherever it lives (owner 2026-12-15); an office or
			// batch one still delivers only inside the project directory.
			coding := state.NormalizeProjectType(rt.ProjectType) == state.ProjectTypeCoding
			// Validate everything before writing anything: a rejected path
			// must leave the conversation with no half-delivered set.
			type stagedFile struct {
				input    presentFileInput
				resolved string
				size     int64
				mtimeNS  int64
			}
			staged := make([]stagedFile, 0, len(in.Files))
			for _, f := range in.Files {
				p := strings.TrimSpace(f.Path)
				if p == "" {
					return "", fmt.Errorf("present_files needs a path for every file")
				}
				abs, err := ResolvePath(ctx, p)
				if err != nil {
					return "", err
				}
				resolved := abs
				if !coding {
					resolved, err = ResolveWithinRoots(abs, []string{root})
					if err != nil {
						return "", fmt.Errorf("%s is outside the project directory %s; save or copy it into the project first", p, root)
					}
				}
				info, err := os.Stat(resolved)
				if err != nil {
					return "", fmt.Errorf("%s: %w", p, err)
				}
				if info.IsDir() {
					return "", fmt.Errorf("%s is a directory; present the files it holds, not the folder", p)
				}
				staged = append(staged, stagedFile{input: f, resolved: resolved, size: info.Size(), mtimeNS: info.ModTime().UnixNano()})
			}
			// The rows are the card: one structured result, captured for the
			// surfaces and serialized for the model. It is built by one
			// closure so both readers see the same facts, and it is captured
			// on the way out of every exit — a call that registered some rows
			// and then failed still delivered those, and the card must say so
			// (the failure's own words ride evt.Error, never this payload).
			rows := make([]any, 0, len(staged))
			payload := func() map[string]any {
				return map[string]any{"presented": rows, "note": note}
			}
			for _, s := range staged {
				sum, kind, mimeType, preview, err := hashAndClassifyFile(s.resolved)
				if err != nil {
					CaptureToolOutput(ctx, payload())
					return "", err
				}
				name := filepath.Base(s.resolved)
				title := strings.TrimSpace(s.input.Title)
				if title == "" {
					title = name
				}
				rel := filepath.ToSlash(s.resolved)
				if r, err := filepath.Rel(root, s.resolved); err == nil && r != ".." &&
					!strings.HasPrefix(r, ".."+string(filepath.Separator)) && !filepath.IsAbs(r) {
					rel = filepath.ToSlash(r)
				}
				row, err := rt.Sess.AddArtifact(ctx, state.Artifact{
					SessionID:   ConversationSessionIDFromContext(ctx),
					RunID:       RunIDFromContext(ctx),
					ToolCallID:  ToolUseIDFromContext(ctx),
					Path:        s.resolved,
					RelPath:     rel,
					Name:        name,
					Title:       title,
					Description: strings.TrimSpace(s.input.Description),
					MIME:        mimeType,
					Kind:        kind,
					Preview:     preview,
					Size:        s.size,
					MTimeNS:     s.mtimeNS,
					SHA256:      sum,
					Origin:      state.ArtifactOriginModel,
				})
				if err != nil {
					CaptureToolOutput(ctx, payload())
					return "", err
				}
				rows = append(rows, map[string]any{
					"id": row.ID, "name": row.Name, "rel_path": row.RelPath, "title": row.Title,
					"kind": row.Kind, "preview": row.Preview, "size": row.Size,
				})
			}
			CaptureToolOutput(ctx, payload())
			out, err := json.Marshal(payload())
			if err != nil {
				return "", err
			}
			return string(out), nil
		})
}

// Deliverable is one file a present_files call registered, in the shape a
// card needs it: what to call it, what it is, where it lives in the project and how
// many bytes it is. It is the structured half of the call's result, so every
// surface that lists what a conversation delivered — the turn's deliverables
// group, a batch task's end notification — draws from these rows instead of
// re-reading the JSON the model was handed. The call's own card lists none:
// it is its head alone (ToolStepHeadOnly).
type Deliverable struct {
	// ID is the artifact row's id: the identity of this version of the file,
	// not of the file. A turn's deliverables group keys by the path it draws
	// — present_files records a new row each time a path is presented, so one
	// file delivered twice carries two ids — and the id travels with the row
	// as the version it holds. Empty on rows a transcript predating the id
	// carried (replayed legacy cards).
	ID      string `json:"id,omitempty"`
	Title   string `json:"title,omitempty"`
	Name    string `json:"name,omitempty"`
	Kind    string `json:"kind,omitempty"`
	RelPath string `json:"rel_path,omitempty"`
	Size    int64  `json:"size,omitempty"`
}

// DeliverablesFrom reads the rows out of a present_files result. The existence
// of a row is the whole criterion for "this call delivered files": a step
// recorded before the tool reported them carries the old text envelope and
// yields nothing, so an old session keeps exactly the card it always had. Title
// and path fall back to the file name, because a row without them still names
// a file the user received.
func DeliverablesFrom(output map[string]any) []Deliverable {
	items, _ := output["presented"].([]any)
	if len(items) == 0 {
		return nil
	}
	out := make([]Deliverable, 0, len(items))
	for _, item := range items {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		d := Deliverable{
			ID:      strings.TrimSpace(stringFromAny(row["id"])),
			Title:   strings.TrimSpace(stringFromAny(row["title"])),
			Name:    strings.TrimSpace(stringFromAny(row["name"])),
			Kind:    strings.TrimSpace(stringFromAny(row["kind"])),
			RelPath: strings.TrimSpace(stringFromAny(row["rel_path"])),
			// The live capture keeps the int64 AddArtifact returned; a row read
			// back out of JSON is a float64. One reader for both.
			Size: int64(intFromAny(row["size"])),
		}
		if d.Title == "" {
			d.Title = d.Name
		}
		if d.RelPath == "" {
			d.RelPath = d.Name
		}
		if d.Title == "" && d.RelPath == "" {
			continue
		}
		out = append(out, d)
	}
	return out
}

// artifactKindGlyphs is one glyph per artifact class. A row's glyph says what
// the file is at a glance, and the table is keyed by the same kinds
// artifactClasses produces, so a new format adds its class row and its glyph
// here — TestArtifactKindGlyphsCoverEveryClass keeps the two in step.
var artifactKindGlyphs = map[string]string{
	"document":     "▥",
	"spreadsheet":  "▦",
	"presentation": "▧",
	"pdf":          "▨",
	"image":        "▩",
	"video":        "▶",
	"audio":        "♪",
	"html":         "◈",
	"markdown":     "¶",
	"text":         "≡",
	"archive":      "⊞",
	"design":       "✎",
	"cad":          "⌗",
	"other":        "◇",
}

// ArtifactKindGlyph is the glyph a deliverable of this class leads with. An
// unknown class reads as ◇ — the same shape ArtifactKindGlyphs gives a file
// nothing recognized. It lives here, beside the classification table, because
// the class is the engine's fact and every surface must draw it the same way;
// the terminal keeps a test that the glyphs stay clear of its own markers.
func ArtifactKindGlyph(kind string) string {
	if glyph, ok := artifactKindGlyphs[strings.ToLower(strings.TrimSpace(kind))]; ok {
		return glyph
	}
	return "◇"
}

// hashAndClassifyFile reads a delivered file once: the first bytes classify
// it and the whole stream feeds the sha256 that identifies this version.
func hashAndClassifyFile(path string) (sum, kind, mimeType, preview string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", "", "", err
	}
	defer f.Close()
	head := make([]byte, 512)
	n, err := io.ReadFull(f, head)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return "", "", "", "", err
	}
	head = head[:n]
	kind, mimeType, preview = ClassifyArtifact(path, head)
	h := sha256.New()
	if _, err := h.Write(head); err != nil {
		return "", "", "", "", err
	}
	if _, err := io.Copy(h, f); err != nil {
		return "", "", "", "", err
	}
	return hex.EncodeToString(h.Sum(nil)), kind, mimeType, preview, nil
}

// PrimaryOnlyToolName reports whether a tool may never run inside a subagent:
// the deliverable action speaks for the conversation, and a subagent's files
// are the primary agent's to present; publishing a skill writes into the user's
// own skill tree, and the approval it needs is the user's — a subagent's
// approval surface is its parent agent, which cannot give one.
func PrimaryOnlyToolName(name string) bool {
	switch strings.TrimSpace(name) {
	case presentFilesToolName, "skill_publish":
		return true
	default:
		return false
	}
}

// formatPresentFilesStep draws the deliverable card's body: one line per
// presented file. Output the tool did not shape that way still gets a line
// of prose — never the raw JSON. No surface draws it (ToolStepHeadOnly: the
// card is its head alone); it is what the step records as its display body.
func formatPresentFilesStep(evt StepEvent, maxBytes int) (string, bool) {
	items, _ := evt.Output["presented"].([]any)
	lines := make([]string, 0, len(items))
	for _, item := range items {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := row["name"].(string)
		title, _ := row["title"].(string)
		kind, _ := row["kind"].(string)
		rel, _ := row["rel_path"].(string)
		size := int64(intFromAny(row["size"]))
		label := title
		if label == "" || label == name {
			label = name
		}
		if label == "" || rel == "" {
			continue
		}
		lines = append(lines, fmt.Sprintf("- **%s** %s %s `%s`", label, kind, HumanSize(size), rel))
	}
	if len(lines) == 0 {
		return "Presented files.", false
	}
	return strings.Join(lines, "\n"), false
}

// HumanSize renders a byte count the way a card reads it: one decimal, the
// unit a person expects. It is exported because a surface that lists
// deliverables outside the card — a batch task's end notification, for one —
// must read a size the same way the card does (plan 151).
func HumanSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// presentFilesHeaderTarget names the card's subject: the file itself, or the
// first file plus how many follow it.
func presentFilesHeaderTarget(input map[string]any) string {
	files, _ := input["files"].([]any)
	first := ""
	for _, item := range files {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if p, _ := row["path"].(string); strings.TrimSpace(p) != "" {
			first = filepath.Base(strings.TrimSpace(p))
			break
		}
	}
	if first == "" {
		return ""
	}
	if extra := len(files) - 1; extra > 0 {
		return fmt.Sprintf("%s +%d", first, extra)
	}
	return first
}
