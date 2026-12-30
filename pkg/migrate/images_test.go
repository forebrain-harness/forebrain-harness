package migrate

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color/palette"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

func testPNGBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func textPartBlock(t *testing.T, text string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"type": "text", "text": text})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func base64ImageBlock(mediaType, b64Data string) string {
	b, _ := json.Marshal(map[string]any{
		"type": "image",
		"source": map[string]any{
			"type":       "base64",
			"media_type": mediaType,
			"data":       b64Data,
		},
	})
	return string(b)
}

func partsJSONOf(t *testing.T, blocks ...string) string {
	t.Helper()
	raw := make([]json.RawMessage, 0, len(blocks))
	for _, b := range blocks {
		raw = append(raw, json.RawMessage(b))
	}
	out, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func writeClaudeSourceFixture(t *testing.T, sid string, contentBlocks []string) string {
	t.Helper()
	projDir := t.TempDir()
	srcRoot := t.TempDir()
	dir := filepath.Join(srcRoot, "projects", encodeProjectPath(projDir))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := make([]json.RawMessage, 0, len(contentBlocks))
	for _, b := range contentBlocks {
		content = append(content, json.RawMessage(b))
	}
	lineBytes, err := json.Marshal(map[string]any{
		"type":      "user",
		"uuid":      sid + "-u1",
		"timestamp": "2026-09-01T10:00:00Z",
		"cwd":       projDir,
		"gitBranch": "main",
		"sessionId": sid,
		"message":   map[string]any{"role": "user", "content": content},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, sid+".jsonl")
	if err := os.WriteFile(path, append(lineBytes, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	return srcRoot
}

func newImageImportOptions(t *testing.T, srcRoot string, dryRun bool) *Options {
	t.Helper()
	fixture := buildFixtureHome(t)
	opts := fixture.options(t, dryRun)
	opts.SourceRoot = srcRoot
	opts.Only = []string{"sessions"}
	opts.CurrentProjectRoot = ""
	return opts
}

func importedTargetID(t *testing.T, report *Report) string {
	t.Helper()
	if len(report.Sessions) != 1 || report.Sessions[0].TargetID == "" {
		t.Fatalf("expected one imported session outcome, got %+v", report.Sessions)
	}
	return report.Sessions[0].TargetID
}

func readSessionParts(t *testing.T, opts *Options, targetID string) string {
	t.Helper()
	ctx := context.Background()
	var n int
	if err := opts.DB.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(opts.DB), `SELECT COUNT(*) FROM fb_messages WHERE session_id=?`), targetID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expected 1 message row for session %s, got %d", targetID, n)
	}
	var parts string
	if err := opts.DB.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(opts.DB), `SELECT parts FROM fb_messages WHERE session_id=?`), targetID).Scan(&parts); err != nil {
		t.Fatal(err)
	}
	return parts
}

func sessionCwdOf(t *testing.T, opts *Options, targetID string) string {
	t.Helper()
	var cwd string
	if err := opts.DB.QueryRowContext(context.Background(), dbx.Rebind(dbx.DialectOf(opts.DB), `SELECT cwd FROM fb_sessions WHERE id=?`), targetID).Scan(&cwd); err != nil {
		t.Fatal(err)
	}
	return cwd
}

func TestRunClaudeExternalizesTheImagesItImports(t *testing.T) {
	ctx := context.Background()
	pngBytes := testPNGBytes(t)
	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	textBlock := textPartBlock(t, "look at this")
	srcRoot := writeClaudeSourceFixture(t, "s-img-e2e", []string{textBlock, base64ImageBlock("image/png", b64)})
	opts := newImageImportOptions(t, srcRoot, false)

	report, err := RunSource(ctx, "claude", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	targetID := importedTargetID(t, report)
	partsJSON := readSessionParts(t, opts, targetID)
	refs := state.ExtractFileRefInfos(partsJSON)
	if len(refs) != 1 || strings.Contains(partsJSON, `"type":"image"`) {
		t.Fatalf("claude import left inline image instead of one file_reference: refs=%d parts=%s", len(refs), partsJSON)
	}
	ref := refs[0]
	sessCwd := sessionCwdOf(t, opts, targetID)
	expectedDir := filepath.Join(sessCwd, ".forebrain", "attachments", "migrated", targetID)
	if ref.MIMEType != "image/png" || ref.Label == "" || filepath.Base(ref.FileID) != ref.Label || !filepath.IsAbs(ref.FileID) {
		t.Fatalf("unexpected file_reference fields: %+v", ref)
	}
	if filepath.Clean(filepath.Dir(ref.FileID)) != filepath.Clean(expectedDir) {
		t.Fatalf("file_reference path = %q, want under %q", ref.FileID, expectedDir)
	}
	body, err := os.ReadFile(ref.FileID)
	if err != nil || !bytes.Equal(body, pngBytes) {
		t.Fatalf("attachment bytes mismatch: err=%v got=%d want=%d", err, len(body), len(pngBytes))
	}
	entries, err := os.ReadDir(expectedDir)
	if err != nil || len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".png") {
		t.Fatalf("expected exactly one .png attachment in %s: entries=%v err=%v", expectedDir, entries, err)
	}
	var rawParts []json.RawMessage
	if err := json.Unmarshal([]byte(partsJSON), &rawParts); err != nil || len(rawParts) != 2 {
		t.Fatalf("parts array shape changed: len=%d err=%v raw=%s", len(rawParts), err, partsJSON)
	}
	if string(rawParts[0]) != textBlock {
		t.Fatalf("text part changed: %s want %s", rawParts[0], textBlock)
	}
	var refMap map[string]any
	if err := json.Unmarshal(rawParts[1], &refMap); err != nil {
		t.Fatal(err)
	}
	if refMap["type"] != "file_reference" || refMap["file_id"] != ref.FileID || refMap["label"] != ref.Label || refMap["mime_type"] != "image/png" {
		t.Fatalf("file_reference json fields mismatch: %s", rawParts[1])
	}
	parsedParts, _, _, _ := state.ParseMessageParts(partsJSON, "")
	wantPlaceholder := "[attachment] " + ref.Label + " (image/png)"
	if len(parsedParts) != 2 || parsedParts[0].Text != "look at this" || parsedParts[1].Text != wantPlaceholder {
		t.Fatalf("ParseMessageParts placeholder mismatch: %+v want second text %q", parsedParts, wantPlaceholder)
	}
	if !strings.Contains(strings.Join(report.Notices, "\n"), "migrated images: externalized 1, kept inline 0") {
		t.Fatalf("report notices missing externalized image summary: %v", report.Notices)
	}
	if _, err := RunSource(ctx, "claude", opts, nil); err != nil {
		t.Fatal(err)
	}
	if again := readSessionParts(t, opts, targetID); again != partsJSON {
		t.Fatalf("second RunSource changed externalized parts:\nbefore=%s\nafter=%s", partsJSON, again)
	}
	againBody, err := os.ReadFile(ref.FileID)
	if err != nil || !bytes.Equal(againBody, pngBytes) {
		t.Fatalf("second RunSource changed attachment bytes: err=%v", err)
	}

	// RunClaude has no post-import backfill, so it pins import-time externalization alone.
	srcRoot2 := writeClaudeSourceFixture(t, "s-img-direct", []string{textBlock, base64ImageBlock("image/png", b64)})
	directOpts := newImageImportOptions(t, srcRoot2, false)
	directReport, err := RunClaude(ctx, directOpts, nil)
	if err != nil {
		t.Fatal(err)
	}
	directTarget := importedTargetID(t, directReport)
	directParts := readSessionParts(t, directOpts, directTarget)
	directRefs := state.ExtractFileRefInfos(directParts)
	if len(directRefs) != 1 || strings.Contains(directParts, `"type":"image"`) {
		t.Fatalf("RunClaude import-time externalization missing: refs=%d parts=%s", len(directRefs), directParts)
	}
	directBody, err := os.ReadFile(directRefs[0].FileID)
	if err != nil || !bytes.Equal(directBody, pngBytes) {
		t.Fatalf("RunClaude attachment bytes mismatch: err=%v", err)
	}
}

func TestBackfillSessionsRewritesAnAlreadyImportedRow(t *testing.T) {
	ctx := context.Background()
	pngBytes := testPNGBytes(t)
	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	textBlock := textPartBlock(t, "look at this")
	imgBlock := base64ImageBlock("image/png", b64)
	inlineParts := partsJSONOf(t, textBlock, imgBlock)
	srcRoot := writeClaudeSourceFixture(t, "s-backfill-legacy", []string{textBlock, imgBlock})
	opts := newImageImportOptions(t, srcRoot, false)

	first, err := RunSource(ctx, "claude", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	targetID := importedTargetID(t, first)
	if _, err := opts.DB.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(opts.DB), `UPDATE fb_messages SET parts=? WHERE session_id=?`), inlineParts, targetID); err != nil {
		t.Fatal(err)
	}
	migratedRoot := filepath.Join(sessionCwdOf(t, opts, targetID), ".forebrain", "attachments", "migrated")
	if err := os.RemoveAll(migratedRoot); err != nil {
		t.Fatal(err)
	}

	second, err := RunSource(ctx, "claude", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Sessions) != 1 || second.Sessions[0].Status != StatusSkipped {
		t.Fatalf("second RunSource did not skip via ledger: %+v", second.Sessions)
	}
	partsAfter := readSessionParts(t, opts, targetID)
	refs := state.ExtractFileRefInfos(partsAfter)
	if len(refs) != 1 || strings.Contains(partsAfter, `"type":"image"`) {
		t.Fatalf("backfill left legacy inline image unexternalized: refs=%d parts=%s", len(refs), partsAfter)
	}
	body, err := os.ReadFile(refs[0].FileID)
	if err != nil || !bytes.Equal(body, pngBytes) {
		t.Fatalf("backfilled attachment bytes mismatch: err=%v", err)
	}
	if !strings.Contains(strings.Join(second.Notices, "\n"), "migrated images: externalized 1, kept inline 0") {
		t.Fatalf("second RunSource backfill notice mismatch: %v", second.Notices)
	}
}

func urlImageBlock(u string) string {
	b, _ := json.Marshal(map[string]any{
		"type":   "image",
		"source": map[string]any{"type": "url", "url": u},
	})
	return string(b)
}

func filesUnderDir(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		body, rerr := os.ReadFile(p)
		if rerr == nil {
			rel, _ := filepath.Rel(dir, p)
			out[rel] = string(body)
		}
		return nil
	})
	return out
}

func sameFileMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

func TestExternalizeRowImagesWritesReferenceAndPreservesOtherParts(t *testing.T) {
	root := t.TempDir()
	pngBytes := testPNGBytes(t)
	textA := textPartBlock(t, "alpha")
	textB := textPartBlock(t, "omega")
	row := parsedRow{MessageID: "m-ref-1", PartsJSON: partsJSONOf(t, textA, base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(pngBytes)), textB)}
	orig := row.PartsJSON

	w, k := externalizeRowImages(root, "sess-1", &row, false)
	if w != 1 || k != 0 || row.PartsJSON == orig {
		t.Fatalf("w=%d k=%d changed=%v, want 1/0/true", w, k, row.PartsJSON != orig)
	}
	var raw []json.RawMessage
	if err := json.Unmarshal([]byte(row.PartsJSON), &raw); err != nil || len(raw) != 3 {
		t.Fatalf("parts len=%d err=%v", len(raw), err)
	}
	if string(raw[0]) != textA || string(raw[2]) != textB {
		t.Fatalf("non-image parts changed: %s / %s", raw[0], raw[2])
	}
	refs := state.ExtractFileRefInfos(row.PartsJSON)
	if len(refs) != 1 {
		t.Fatalf("refs=%d want 1", len(refs))
	}
	wantDir := filepath.Join(root, ".forebrain", "attachments", "migrated", "sess-1")
	if refs[0].MIMEType != "image/png" || filepath.Dir(refs[0].FileID) != wantDir || filepath.Base(refs[0].FileID) != refs[0].Label {
		t.Fatalf("unexpected ref: %+v want dir %s", refs[0], wantDir)
	}
	body, err := os.ReadFile(refs[0].FileID)
	if err != nil || !bytes.Equal(body, pngBytes) {
		t.Fatalf("file bytes mismatch err=%v", err)
	}
	parsedParts, _, _, _ := state.ParseMessageParts(row.PartsJSON, "")
	wantPlaceholder := "[attachment] " + refs[0].Label + " (image/png)"
	if len(parsedParts) != 3 || parsedParts[0].Text != "alpha" || parsedParts[1].Text != wantPlaceholder || parsedParts[2].Text != "omega" {
		t.Fatalf("rehydrated placeholder sequence mismatch: %+v", parsedParts)
	}
}

func TestExternalizeRowImagesSniffsSupportedFormatsAndExtensions(t *testing.T) {
	pngBytes := testPNGBytes(t)
	var jbuf bytes.Buffer
	if err := jpeg.Encode(&jbuf, image.NewRGBA(image.Rect(0, 0, 4, 4)), nil); err != nil {
		t.Fatal(err)
	}
	var gbuf bytes.Buffer
	if err := gif.Encode(&gbuf, image.NewPaletted(image.Rect(0, 0, 2, 2), palette.Plan9), nil); err != nil {
		t.Fatal(err)
	}
	webpBytes := append([]byte("RIFF"), 0x24, 0x00, 0x00, 0x00)
	webpBytes = append(webpBytes, []byte("WEBPVP8 ")...)

	cases := []struct {
		name, media, wantMIME, ext string
		data                       []byte
	}{
		{"png", "image/png", "image/png", ".png", pngBytes},
		{"jpeg", "image/jpeg", "image/jpeg", ".jpg", jbuf.Bytes()},
		{"gif", "image/gif", "image/gif", ".gif", gbuf.Bytes()},
		{"webp", "image/webp", "image/webp", ".webp", webpBytes},
		{"sniff overrides declared png for jpeg bytes", "image/png", "image/jpeg", ".jpg", jbuf.Bytes()},
	}
	for _, tc := range cases {
		root := t.TempDir()
		row := parsedRow{MessageID: "m-fmt", PartsJSON: partsJSONOf(t, base64ImageBlock(tc.media, base64.StdEncoding.EncodeToString(tc.data)))}
		w, k := externalizeRowImages(root, "s-fmt", &row, false)
		if w != 1 || k != 0 {
			t.Errorf("%s: w=%d k=%d, want 1/0", tc.name, w, k)
			continue
		}
		refs := state.ExtractFileRefInfos(row.PartsJSON)
		if len(refs) != 1 || refs[0].MIMEType != tc.wantMIME || !strings.HasSuffix(refs[0].FileID, tc.ext) || !strings.HasSuffix(refs[0].Label, tc.ext) {
			t.Errorf("%s: unexpected refs %+v want mime %s ext %s", tc.name, refs, tc.wantMIME, tc.ext)
			continue
		}
		body, err := os.ReadFile(refs[0].FileID)
		if err != nil || !bytes.Equal(body, tc.data) {
			t.Errorf("%s: file bytes mismatch err=%v", tc.name, err)
		}
	}

	root := t.TempDir()
	row := parsedRow{MessageID: "m-nonimg", PartsJSON: partsJSONOf(t, base64ImageBlock("application/pdf", base64.StdEncoding.EncodeToString(pngBytes)))}
	orig := row.PartsJSON
	w, k := externalizeRowImages(root, "s-fmt", &row, false)
	if w != 0 || k != 1 || row.PartsJSON != orig {
		t.Fatalf("non-image media_type must stay inline: w=%d k=%d", w, k)
	}
	if _, err := os.Stat(filepath.Join(root, ".forebrain")); !os.IsNotExist(err) {
		t.Fatalf(".forebrain created for non-image media_type: err=%v", err)
	}
}

func TestExternalizeRowImagesKeepsInvalidBase64InlineWithoutCreatingDir(t *testing.T) {
	badData := []string{"aGk=", "!!!not-base64!!!"}
	for _, d := range badData {
		root := t.TempDir()
		row := parsedRow{MessageID: "m-bad", PartsJSON: partsJSONOf(t, base64ImageBlock("image/png", d))}
		orig := row.PartsJSON
		w, k := externalizeRowImages(root, "s-bad", &row, false)
		if w != 0 || k != 1 || row.PartsJSON != orig {
			t.Fatalf("data=%q: want kept inline 0/1, got w=%d k=%d", d, w, k)
		}
		if _, err := os.Stat(filepath.Join(root, ".forebrain")); !os.IsNotExist(err) {
			t.Fatalf("data=%q: .forebrain created for bad-only row: err=%v", d, err)
		}
	}

	root := t.TempDir()
	badBlock := base64ImageBlock("image/png", "aGk=")
	row := parsedRow{MessageID: "m-mixed", PartsJSON: partsJSONOf(t, badBlock, base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(testPNGBytes(t))))}
	w, k := externalizeRowImages(root, "s-bad", &row, false)
	if w != 1 || k != 1 || !strings.Contains(row.PartsJSON, `"data":"aGk="`) || len(state.ExtractFileRefInfos(row.PartsJSON)) != 1 {
		t.Fatalf("mixed row: w=%d k=%d parts=%s", w, k, row.PartsJSON)
	}
}

func TestExternalizeRowImagesLeavesURLImagesUntouchedAndUncounted(t *testing.T) {
	root := t.TempDir()
	u := urlImageBlock("https://example.com/pic.png")
	onlyURL := parsedRow{MessageID: "m-url", PartsJSON: partsJSONOf(t, u)}
	w, k := externalizeRowImages(root, "s-url", &onlyURL, false)
	if w != 0 || k != 0 || onlyURL.PartsJSON != partsJSONOf(t, u) {
		t.Fatalf("url-only row must be untouched and uncounted: w=%d k=%d parts=%s", w, k, onlyURL.PartsJSON)
	}
	if _, err := os.Stat(filepath.Join(root, ".forebrain")); !os.IsNotExist(err) {
		t.Fatalf("url-only row created .forebrain: err=%v", err)
	}

	mixed := parsedRow{MessageID: "m-url2", PartsJSON: partsJSONOf(t, u, base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(testPNGBytes(t))))}
	w, k = externalizeRowImages(root, "s-url", &mixed, false)
	var raw []json.RawMessage
	if err := json.Unmarshal([]byte(mixed.PartsJSON), &raw); err != nil || len(raw) != 2 {
		t.Fatalf("mixed url parts unmarshal failed: err=%v", err)
	}
	if w != 1 || k != 0 || string(raw[0]) != u {
		t.Fatalf("url part must stay byte-identical and uncounted: w=%d k=%d first=%s", w, k, raw[0])
	}
}

func TestExternalizeRowImagesIsIdempotentOnSecondCall(t *testing.T) {
	root := t.TempDir()
	row := parsedRow{MessageID: "m-idem", PartsJSON: partsJSONOf(t, base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(testPNGBytes(t))))}
	w1, k1 := externalizeRowImages(root, "s-idem", &row, false)
	if w1 != 1 || k1 != 0 {
		t.Fatalf("first call w=%d k=%d", w1, k1)
	}
	parts1 := row.PartsJSON
	refs := state.ExtractFileRefInfos(parts1)
	st1, err := os.Stat(refs[0].FileID)
	if err != nil {
		t.Fatal(err)
	}
	w2, k2 := externalizeRowImages(root, "s-idem", &row, false)
	st2, err := os.Stat(refs[0].FileID)
	if err != nil {
		t.Fatal(err)
	}
	if w2 != 0 || k2 != 0 || row.PartsJSON != parts1 || !st1.ModTime().Equal(st2.ModTime()) {
		t.Fatalf("second call not idempotent: w=%d k=%d mtimeChanged=%v", w2, k2, !st1.ModTime().Equal(st2.ModTime()))
	}
}

func TestExternalizeRowImagesSanitizesTraversalIDsInsideRoot(t *testing.T) {
	pngBytes := testPNGBytes(t)
	for i, targetID := range []string{"../evil", "..", "a/b\\c"} {
		base := t.TempDir()
		root := filepath.Join(base, "proj")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		row := parsedRow{MessageID: "../../.ssh/authorized_keys", PartsJSON: partsJSONOf(t, base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(pngBytes)))}
		w, k := externalizeRowImages(root, targetID, &row, false)
		if w != 1 || k != 0 {
			t.Fatalf("case %d: w=%d k=%d", i, w, k)
		}
		refs := state.ExtractFileRefInfos(row.PartsJSON)
		rel, err := filepath.Rel(root, refs[0].FileID)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			t.Fatalf("case %d: path escaped root: rel=%q err=%v", i, rel, err)
		}
		migPrefix := filepath.Join(".forebrain", "attachments", "migrated") + string(filepath.Separator)
		if !strings.HasPrefix(rel, migPrefix) {
			t.Fatalf("case %d: path outside migrated dir: rel=%q", i, rel)
		}
		body, err := os.ReadFile(refs[0].FileID)
		if err != nil || !bytes.Equal(body, pngBytes) {
			t.Fatalf("case %d: file bytes mismatch err=%v", i, err)
		}
		if _, err := os.Stat(filepath.Join(base, "evil")); !os.IsNotExist(err) {
			t.Fatalf("case %d: evil path created outside root: err=%v", i, err)
		}
	}
}

func TestExternalizeRowImagesDoesNotCreateNonexistentRoot(t *testing.T) {
	pngBlock := base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(testPNGBytes(t)))
	base := t.TempDir()
	missingRoot := filepath.Join(base, "missing", "nested")
	for _, root := range []string{missingRoot, "", filepath.Join("rel-nonexistent", "proj")} {
		row := parsedRow{MessageID: "m-noroot", PartsJSON: partsJSONOf(t, pngBlock)}
		orig := row.PartsJSON
		w, k := externalizeRowImages(root, "s-noroot", &row, false)
		if w != 0 || k != 1 || row.PartsJSON != orig {
			t.Fatalf("root=%q: w=%d k=%d, want 0/1 unchanged", root, w, k)
		}
	}
	if _, err := os.Stat(filepath.Join(base, "missing")); !os.IsNotExist(err) {
		t.Fatalf("nonexistent root parent was created: err=%v", err)
	}
	if _, err := os.Stat("rel-nonexistent"); !os.IsNotExist(err) {
		t.Fatalf("relative root was created in cwd: err=%v", err)
	}
}

func TestExternalizeRowImagesRejectsSymlinkEscapeOutsideRoot(t *testing.T) {
	subs := []string{
		filepath.Join(".forebrain", "attachments", "migrated"),
		filepath.Join(".forebrain", "attachments"),
		".forebrain",
	}
	for _, sub := range subs {
		root := t.TempDir()
		outside := t.TempDir()
		linkPath := filepath.Join(root, sub)
		if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if serr := os.Symlink(outside, linkPath); serr != nil {
			if errors.Is(serr, os.ErrPermission) {
				t.Skipf("symlink privilege error: %v", serr)
			}
			t.Fatalf("os.Symlink(%q): %v", sub, serr)
		}
		orig := partsJSONOf(t, base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(testPNGBytes(t))))
		row := parsedRow{MessageID: "m-sym", PartsJSON: orig}
		w, k := externalizeRowImages(root, "s-sym", &row, false)
		if w != 0 || k != 1 || row.PartsJSON != orig {
			t.Fatalf("sub=%s symlink escape not rejected: w=%d k=%d", sub, w, k)
		}
		if got := filesUnderDir(t, outside); len(got) != 0 {
			t.Fatalf("sub=%s wrote %d files outside root", sub, len(got))
		}
	}
}

func TestExternalizeRowImagesKeepsInlineWhenTargetDirIsReadOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root bypasses directory mode bits")
	}
	root := t.TempDir()
	dir := filepath.Join(root, ".forebrain", "attachments", "migrated", safeSegment("s-ro"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	defer func() { _ = os.Chmod(dir, 0o755) }()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	orig := partsJSONOf(t, base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(testPNGBytes(t))))
	row := parsedRow{MessageID: "m-ro", PartsJSON: orig}
	w, k := externalizeRowImages(root, "s-ro", &row, false)
	if w != 0 || k != 1 || row.PartsJSON != orig {
		t.Fatalf("read-only dir must keep inline: w=%d k=%d", w, k)
	}
	if got := filesUnderDir(t, dir); len(got) != 0 {
		t.Fatalf("read-only dir gained files: %d", len(got))
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestExternalizeRowImagesHandlesSameSizeDifferentBytesCollisionSafely(t *testing.T) {
	png1 := testPNGBytes(t)
	png2 := append([]byte(nil), png1...)
	png2[len(png2)-1] ^= 0xff
	if len(png1) != len(png2) || bytes.Equal(png1, png2) || llm.ImageMIMEType("", png2) != "image/png" {
		t.Fatalf("test fixture bytes not same-size different-bytes valid PNG")
	}

	probeRoot := t.TempDir()
	probeRow := parsedRow{MessageID: "m-coll", PartsJSON: partsJSONOf(t, base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(png2)))}
	if w, k := externalizeRowImages(probeRoot, "s-coll", &probeRow, false); w != 1 || k != 0 {
		t.Fatalf("probe externalize failed: %d/%d", w, k)
	}
	probeRefs := state.ExtractFileRefInfos(probeRow.PartsJSON)
	candName := probeRefs[0].Label

	root := t.TempDir()
	plantedDir := filepath.Join(root, ".forebrain", "attachments", "migrated", "s-coll")
	if err := os.MkdirAll(plantedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	plantedPath := filepath.Join(plantedDir, candName)
	if err := os.WriteFile(plantedPath, png1, 0o600); err != nil {
		t.Fatal(err)
	}
	row := parsedRow{MessageID: "m-coll", PartsJSON: partsJSONOf(t, base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(png2)))}
	w, k := externalizeRowImages(root, "s-coll", &row, false)
	if w != 1 || k != 0 {
		t.Fatalf("collision case w=%d k=%d, want 1/0", w, k)
	}
	gotPlanted, err := os.ReadFile(plantedPath)
	if err != nil || !bytes.Equal(gotPlanted, png1) {
		t.Fatalf("pre-existing different-bytes file was modified: err=%v", err)
	}
	refs := state.ExtractFileRefInfos(row.PartsJSON)
	if len(refs) != 1 || refs[0].FileID == plantedPath {
		t.Fatalf("collision did not disambiguate path: refs=%+v planted=%s", refs, plantedPath)
	}
	gotNew, err := os.ReadFile(refs[0].FileID)
	if err != nil || !bytes.Equal(gotNew, png2) {
		t.Fatalf("new row reference does not point to new bytes: err=%v", err)
	}

	// Same bytes at the same candidate path reuse the existing file without writing another.
	probeRow2 := parsedRow{MessageID: "m-coll", PartsJSON: partsJSONOf(t, base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(png2)))}
	if w, k := externalizeRowImages(probeRoot, "s-coll", &probeRow2, false); w != 1 || k != 0 {
		t.Fatalf("identical bytes reuse w=%d k=%d", w, k)
	}
	refs2 := state.ExtractFileRefInfos(probeRow2.PartsJSON)
	if len(refs2) != 1 || refs2[0].FileID != probeRefs[0].FileID || len(filesUnderDir(t, filepath.Join(probeRoot, ".forebrain"))) != 1 {
		t.Fatalf("identical bytes not reused cleanly: %+v", refs2)
	}
}

func TestBackfillSessionsIsANoOpOnASecondRun(t *testing.T) {
	ctx := context.Background()
	textBlock := textPartBlock(t, "noop")
	imgBlock := base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(testPNGBytes(t)))
	inlineParts := partsJSONOf(t, textBlock, imgBlock)
	srcRoot := writeClaudeSourceFixture(t, "s-backfill-noop", []string{textBlock, imgBlock})
	opts := newImageImportOptions(t, srcRoot, false)

	r1, err := RunSource(ctx, "claude", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	targetID := importedTargetID(t, r1)
	migratedRoot := filepath.Join(sessionCwdOf(t, opts, targetID), ".forebrain", "attachments", "migrated")
	if _, err := opts.DB.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(opts.DB), `UPDATE fb_messages SET parts=? WHERE session_id=?`), inlineParts, targetID); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(migratedRoot); err != nil {
		t.Fatal(err)
	}
	r2, err := RunSource(ctx, "claude", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(r2.Notices, "\n"), "migrated images: externalized 1, kept inline 0") {
		t.Fatalf("backfill run notice = %v", r2.Notices)
	}
	partsAfter := readSessionParts(t, opts, targetID)
	if len(state.ExtractFileRefInfos(partsAfter)) != 1 {
		t.Fatalf("second RunSource did not backfill inline row: %s", partsAfter)
	}
	filesAfterBackfill := filesUnderDir(t, migratedRoot)
	if len(filesAfterBackfill) != 1 {
		t.Fatalf("expected 1 backfilled file, got %d", len(filesAfterBackfill))
	}
	w, k, err := backfillInlineImages(ctx, opts)
	if err != nil || w != 0 || k != 0 {
		t.Fatalf("direct backfill after externalization: w=%d k=%d err=%v", w, k, err)
	}
	r3, err := RunSource(ctx, "claude", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if again := readSessionParts(t, opts, targetID); again != partsAfter {
		t.Fatalf("third RunSource changed parts")
	}
	if afterFiles := filesUnderDir(t, migratedRoot); !sameFileMap(filesAfterBackfill, afterFiles) {
		t.Fatalf("third RunSource rewrote files")
	}
	if strings.Contains(strings.Join(r3.Notices, "\n"), "migrated images:") || strings.Contains(strings.Join(r3.Notices, "\n"), "image backfill") {
		t.Fatalf("unexpected notice on no-op run: %v", r3.Notices)
	}
}

func TestBackfillSessionsReportsNonDuplicatedImageTotals(t *testing.T) {
	ctx := context.Background()
	pngB64 := base64.StdEncoding.EncodeToString(testPNGBytes(t))
	blocks := []string{textPartBlock(t, "mixed"), base64ImageBlock("image/png", pngB64), base64ImageBlock("image/png", "aGk=")}
	srcRoot := writeClaudeSourceFixture(t, "s-counts", blocks)
	opts := newImageImportOptions(t, srcRoot, false)

	report, err := RunSource(ctx, "claude", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Sessions) != 1 {
		t.Fatalf("sessions=%d", len(report.Sessions))
	}
	outcome := report.Sessions[0]
	if outcome.ImagesWritten != 1 || outcome.ImagesKept != 1 {
		t.Fatalf("outcome ImagesWritten=%d ImagesKept=%d, want 1/1", outcome.ImagesWritten, outcome.ImagesKept)
	}
	if !strings.Contains(strings.Join(report.Notices, "\n"), "migrated images: externalized 1, kept inline 1") {
		t.Fatalf("notice not non-duplicated: %v", report.Notices)
	}
	parts := readSessionParts(t, opts, outcome.TargetID)
	if !strings.Contains(parts, `"type":"file_reference"`) || !strings.Contains(parts, `"data":"aGk="`) || strings.Contains(parts, pngB64) {
		t.Fatalf("parts storage wrong: %s", parts)
	}
}

func TestBackfillSessionsLeavesOnlyUnexternalizableInlineImages(t *testing.T) {
	ctx := context.Background()
	pngB64 := base64.StdEncoding.EncodeToString(testPNGBytes(t))
	textBlock := textPartBlock(t, "t")
	pngBlock := base64ImageBlock("image/png", pngB64)
	badBlock := base64ImageBlock("image/png", "aGk=")

	src1 := writeClaudeSourceFixture(t, "s-mig-1", []string{textBlock, pngBlock})
	opts := newImageImportOptions(t, src1, false)
	r1, err := RunSource(ctx, "claude", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	tid1 := importedTargetID(t, r1)

	src2 := writeClaudeSourceFixture(t, "s-nat-2", []string{textBlock, pngBlock})
	opts.SourceRoot = src2
	r2, err := RunSource(ctx, "claude", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	var tid2 string
	for _, s := range r2.Sessions {
		if s.SourcePath != "" && strings.Contains(s.SourcePath, "s-nat-2.jsonl") {
			tid2 = s.TargetID
		}
	}
	if tid2 == "" || tid2 == tid1 {
		t.Fatalf("could not locate second imported session: %+v", r2.Sessions)
	}

	inlineMig := partsJSONOf(t, textBlock, pngBlock, badBlock)
	inlineNative := partsJSONOf(t, textBlock, pngBlock)
	if _, err := opts.DB.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(opts.DB), `UPDATE fb_messages SET parts=? WHERE session_id=?`), inlineMig, tid1); err != nil {
		t.Fatal(err)
	}
	if _, err := opts.DB.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(opts.DB), `UPDATE fb_messages SET parts=? WHERE session_id=?`), inlineNative, tid2); err != nil {
		t.Fatal(err)
	}
	if _, err := opts.DB.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(opts.DB), `UPDATE fb_sessions SET origin='native' WHERE id=?`), tid2); err != nil {
		t.Fatal(err)
	}

	w, k, err := backfillInlineImages(ctx, opts)
	if err != nil || w != 1 || k != 1 {
		t.Fatalf("backfillInlineImages w=%d k=%d err=%v, want 1/1/nil", w, k, err)
	}
	migParts := readSessionParts(t, opts, tid1)
	if !strings.Contains(migParts, `"type":"file_reference"`) || !strings.Contains(migParts, `"data":"aGk="`) || strings.Contains(migParts, pngB64) {
		t.Fatalf("migrated row not externalized as expected: %s", migParts)
	}
	nativeParts := readSessionParts(t, opts, tid2)
	if nativeParts != inlineNative || !strings.Contains(nativeParts, pngB64) {
		t.Fatalf("native row was touched: %s", nativeParts)
	}

	rows, err := opts.DB.QueryContext(ctx, dbx.Rebind(dbx.DialectOf(opts.DB), `SELECT m.parts FROM fb_messages m JOIN fb_sessions s ON s.id=m.session_id WHERE s.origin='migrated' AND s.agent_id=?`), strings.TrimSpace(opts.AgentID))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	remainingInline := 0
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatal(err)
		}
		var parts []map[string]any
		if err := json.Unmarshal([]byte(p), &parts); err != nil {
			t.Fatal(err)
		}
		for _, b := range parts {
			bt, _ := b["type"].(string)
			if strings.TrimSpace(bt) != "image" {
				continue
			}
			src, _ := b["source"].(map[string]any)
			st, _ := src["type"].(string)
			if strings.TrimSpace(st) != "base64" {
				continue
			}
			d, _ := src["data"].(string)
			data, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(d))
			if mime := llm.ImageMIMEType("", data); mime != "" {
				t.Fatalf("externalizable inline image (%s) still left in migrated parts: %s", mime, p)
			}
			remainingInline++
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if remainingInline != 1 {
		t.Fatalf("expected exactly the 1 unexternalizable aGk= block left inline, got %d", remainingInline)
	}

	// Page-boundary check: 200 unexternalizable inline rows on page 1 and 5 valid PNG rows on page 2.
	sidP := "s-page-boundary"
	keepTextP := textPartBlock(t, "page-kept")
	valTextP := textPartBlock(t, "page-valid")
	srcP := writeClaudeSourceFixture(t, sidP, []string{keepTextP, badBlock})
	optsP := newImageImportOptions(t, srcP, false)
	globP, gerrP := filepath.Glob(filepath.Join(srcP, "projects", "*", sidP+".jsonl"))
	if gerrP != nil || len(globP) != 1 {
		t.Fatalf("page source jsonl glob: n=%d err=%v", len(globP), gerrP)
	}
	rawFirstP, rfErrP := os.ReadFile(globP[0])
	if rfErrP != nil {
		t.Fatal(rfErrP)
	}
	var tmplP map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(rawFirstP), &tmplP); err != nil {
		t.Fatal(err)
	}
	var bufP bytes.Buffer
	for i := 0; i < 205; i++ {
		tb := keepTextP
		if i >= 200 {
			tb = valTextP
		}
		content := []json.RawMessage{json.RawMessage(tb), json.RawMessage(badBlock)}
		rec := map[string]any{
			"type":      "user",
			"uuid":      fmt.Sprintf("%s-u%d", sidP, i),
			"timestamp": fmt.Sprintf("2026-09-01T10:%02d:%02dZ", i/60, i%60),
			"cwd":       tmplP["cwd"],
			"gitBranch": "main",
			"sessionId": sidP,
			"message":   map[string]any{"role": "user", "content": content},
		}
		lb, merr := json.Marshal(rec)
		if merr != nil {
			t.Fatal(merr)
		}
		bufP.Write(lb)
		bufP.WriteByte('\n')
	}
	if err := os.WriteFile(globP[0], bufP.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	repP, impErrP := RunClaude(ctx, optsP, nil)
	if impErrP != nil {
		t.Fatal(impErrP)
	}
	targetP := importedTargetID(t, repP)
	var totalRowsP int
	if err := optsP.DB.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(optsP.DB), `SELECT COUNT(*) FROM fb_messages WHERE session_id=?`), targetP).Scan(&totalRowsP); err != nil || totalRowsP != 205 {
		t.Fatalf("expected 205 imported rows for page session, got %d err=%v", totalRowsP, err)
	}
	validPartsP := partsJSONOf(t, valTextP, pngBlock)
	upResP, upErrP := optsP.DB.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(optsP.DB), `UPDATE fb_messages SET parts=? WHERE session_id=? AND parts LIKE '%page-valid%'`), validPartsP, targetP)
	if upErrP != nil {
		t.Fatal(upErrP)
	}
	if nUp, rerr := upResP.RowsAffected(); rerr != nil || nUp != 5 {
		t.Fatalf("expected to seed 5 valid rows on page 2, affected=%d err=%v", nUp, rerr)
	}
	wP, kP, bErrP := backfillInlineImages(ctx, optsP)
	if bErrP != nil || wP != 5 || kP != 200 {
		t.Fatalf("page-boundary backfill w=%d k=%d err=%v, want 5/200/nil", wP, kP, bErrP)
	}
	var inlineLeftP int
	if err := optsP.DB.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(optsP.DB), `SELECT COUNT(*) FROM fb_messages WHERE session_id=? AND parts LIKE '%"type":"image"%'`), targetP).Scan(&inlineLeftP); err != nil || inlineLeftP != 200 {
		t.Fatalf("expected 200 inline rows left after page backfill, got %d err=%v", inlineLeftP, err)
	}
	w2P, k2P, bErr2P := backfillInlineImages(ctx, optsP)
	if bErr2P != nil || w2P != 0 || k2P != 200 {
		t.Fatalf("second page backfill w=%d k=%d err=%v, want 0/200/nil", w2P, k2P, bErr2P)
	}

	// Delta externalization check: RunClaude has no post-import backfill, so delta ImagesWritten pins S4.
	sidD := "s-claude-delta-cover"
	textD := textPartBlock(t, "delta-first")
	srcD := writeClaudeSourceFixture(t, sidD, []string{textD})
	optsD := newImageImportOptions(t, srcD, false)
	repD1, errD1 := RunClaude(ctx, optsD, nil)
	if errD1 != nil {
		t.Fatal(errD1)
	}
	targetD := importedTargetID(t, repD1)
	beforePartsD := readSessionParts(t, optsD, targetD)
	globD, gerrD := filepath.Glob(filepath.Join(srcD, "projects", "*", sidD+".jsonl"))
	if gerrD != nil || len(globD) != 1 {
		t.Fatalf("delta jsonl glob: n=%d err=%v", len(globD), gerrD)
	}
	rec2D := map[string]any{
		"type":      "user",
		"uuid":      sidD + "-u2",
		"timestamp": "2026-09-01T10:05:00Z",
		"cwd":       tmplP["cwd"],
		"gitBranch": "main",
		"sessionId": sidD,
		"message": map[string]any{
			"role": "user",
			"content": []json.RawMessage{
				json.RawMessage(textPartBlock(t, "delta-second")),
				json.RawMessage(pngBlock),
			},
		},
	}
	line2D, mErrD := json.Marshal(rec2D)
	if mErrD != nil {
		t.Fatal(mErrD)
	}
	fD, oErrD := os.OpenFile(globD[0], os.O_APPEND|os.O_WRONLY, 0o644)
	if oErrD != nil {
		t.Fatal(oErrD)
	}
	if _, wErrD := fD.Write(append(line2D, '\n')); wErrD != nil {
		_ = fD.Close()
		t.Fatal(wErrD)
	}
	if cErrD := fD.Close(); cErrD != nil {
		t.Fatal(cErrD)
	}
	repD2, errD2 := RunClaude(ctx, optsD, nil)
	if errD2 != nil {
		t.Fatal(errD2)
	}
	foundD := false
	for _, outD := range repD2.Sessions {
		if outD.TargetID == targetD {
			foundD = true
			if outD.Status != StatusUpdated || outD.Messages != 1 || outD.ImagesWritten != 1 {
				t.Fatalf("delta outcome = %+v, want StatusUpdated Messages=1 ImagesWritten=1", outD)
			}
		}
	}
	if !foundD {
		t.Fatalf("delta RunClaude returned no outcome for %s: %+v", targetD, repD2.Sessions)
	}
	rowsD, qErrD := optsD.DB.QueryContext(ctx, dbx.Rebind(dbx.DialectOf(optsD.DB), `SELECT parts FROM fb_messages WHERE session_id=?`), targetD)
	if qErrD != nil {
		t.Fatal(qErrD)
	}
	var partsListD []string
	for rowsD.Next() {
		var s string
		if err := rowsD.Scan(&s); err != nil {
			_ = rowsD.Close()
			t.Fatal(err)
		}
		partsListD = append(partsListD, s)
	}
	rowsErrD := rowsD.Err()
	_ = rowsD.Close()
	if rowsErrD != nil || len(partsListD) != 2 {
		t.Fatalf("expected 2 message rows after delta, got %d err=%v", len(partsListD), rowsErrD)
	}
	pngBytesD := testPNGBytes(t)
	sawOldD, sawNewD := false, false
	for _, p := range partsListD {
		if p == beforePartsD {
			sawOldD = true
			continue
		}
		if strings.Contains(p, `"type":"image"`) {
			t.Fatalf("delta row still has inline image after RunClaude: %s", p)
		}
		refsD := state.ExtractFileRefInfos(p)
		if len(refsD) != 1 {
			t.Fatalf("delta row file_reference count = %d, want 1: %s", len(refsD), p)
		}
		bodyD, bErrD := os.ReadFile(refsD[0].FileID)
		if bErrD != nil || !bytes.Equal(bodyD, pngBytesD) {
			t.Fatalf("delta attachment bytes mismatch: err=%v", bErrD)
		}
		sawNewD = true
	}
	if !sawOldD || !sawNewD {
		t.Fatalf("delta rows missing unchanged first row or externalized new row: sawOld=%v sawNew=%v", sawOldD, sawNewD)
	}
}

func TestBackfillSessionsDryRunNeverWritesFilesOrDB(t *testing.T) {
	ctx := context.Background()
	textBlock := textPartBlock(t, "dry")
	imgBlock := base64ImageBlock("image/png", base64.StdEncoding.EncodeToString(testPNGBytes(t)))
	inlineParts := partsJSONOf(t, textBlock, imgBlock)
	srcRoot := writeClaudeSourceFixture(t, "s-dry-run", []string{textBlock, imgBlock})
	opts := newImageImportOptions(t, srcRoot, false)

	r, err := RunSource(ctx, "claude", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	targetID := importedTargetID(t, r)
	sessCwd := sessionCwdOf(t, opts, targetID)
	if _, err := opts.DB.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(opts.DB), `UPDATE fb_messages SET parts=? WHERE session_id=?`), inlineParts, targetID); err != nil {
		t.Fatal(err)
	}
	migratedRoot := filepath.Join(sessCwd, ".forebrain", "attachments", "migrated")
	beforeFiles := filesUnderDir(t, migratedRoot)
	beforeDBParts := readSessionParts(t, opts, targetID)

	dryOpts := *opts
	dryOpts.DryRun = true
	dryReport, err := RunSource(ctx, "claude", &dryOpts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if after := readSessionParts(t, opts, targetID); after != beforeDBParts {
		t.Fatalf("dry run mutated DB parts: %s", after)
	}
	if afterFiles := filesUnderDir(t, migratedRoot); !sameFileMap(beforeFiles, afterFiles) {
		t.Fatalf("dry run changed attachment files: before=%d after=%d", len(beforeFiles), len(afterFiles))
	}
	joined := strings.Join(dryReport.Notices, "\n")
	if strings.Contains(joined, "migrated images:") || strings.Contains(joined, "image backfill") {
		t.Fatalf("dry run ran backfill or externalization summary: notices=%v", dryReport.Notices)
	}

	helperRow := parsedRow{MessageID: "dry-row", PartsJSON: inlineParts}
	hw, hk := externalizeRowImages(sessCwd, targetID, &helperRow, true)
	if hw != 1 || hk != 0 || helperRow.PartsJSON != inlineParts {
		t.Fatalf("helper dry run mutated row or miscounted: hw=%d hk=%d", hw, hk)
	}
	if afterFiles := filesUnderDir(t, migratedRoot); !sameFileMap(beforeFiles, afterFiles) {
		t.Fatalf("helper dry run wrote files")
	}
}
