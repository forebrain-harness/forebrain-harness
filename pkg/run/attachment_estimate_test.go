package run

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/pdf"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/stretchr/testify/require"
)

// pagesPDF builds a minimal, valid PDF of the given length — a catalog, a
// page tree and that many empty pages: enough for a parser to count, nothing
// to render.
func pagesPDF(pages int) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, 0, pages+2)
	offsets = append(offsets, b.Len())
	b.WriteString("1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n")
	kids := make([]string, pages)
	for i := range kids {
		kids[i] = fmt.Sprintf("%d 0 R", i+3)
	}
	offsets = append(offsets, b.Len())
	fmt.Fprintf(&b, "2 0 obj\n<< /Type /Pages /Kids [%s] /Count %d >>\nendobj\n", strings.Join(kids, " "), pages)
	for i := 0; i < pages; i++ {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] >>\nendobj\n", i+3)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", pages+3)
	for _, offset := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", pages+3, xref)
	return b.Bytes()
}

func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, data, 0o600))
	return path
}

// pdfAttachmentRow is what a stored user row carrying one PDF looks like to
// the history reader: the message ParseMessageParts builds from its parts
// JSON, with the reference the row was stored under.
func pdfAttachmentRow(t *testing.T, path string) state.TranscriptEntry {
	t.Helper()
	const text = "summarise this"
	partsJSON := state.MessagePartsJSON(llm.UserMessage(llm.Text(text)), text)
	partsJSON = state.AppendRawPartJSON(partsJSON, state.FileReferencePartJSON(path, filepath.Base(path), "application/pdf"))
	parts, _, _, _ := state.ParseMessageParts(partsJSON, "")
	return state.TranscriptEntry{
		Message:  llm.UserMessage(parts...),
		FileRefs: state.ExtractFileRefInfos(partsJSON),
	}
}

// replayedPDFPart replays one stored PDF row the way a request builds its
// history, and returns the file part it was rebuilt as.
func replayedPDFPart(t *testing.T, entry state.TranscriptEntry, pageCount func(string, []byte) (int, error)) llm.ContentPart {
	t.Helper()
	msgs := rehydrateImageReferences(context.Background(), PathResolver{}, []state.TranscriptEntry{entry}, llm.NativeMediaKinds{PDF: true}, pageCount)
	require.Len(t, msgs, 1)
	for _, part := range msgs[0].Parts {
		if part.Type == llm.ContentTypeFileBase64 {
			return part
		}
	}
	t.Fatalf("the row replayed without a file part: %#v", msgs[0].Parts)
	return llm.ContentPart{}
}

// A stored PDF is replayed as a file part carrying what it costs the model:
// its real page count × llm.ImageTokens, taken on the bytes the part carries
// by the composition root's counter, pdf.PageCount. A PDF nobody can count —
// a damaged one here; an encrypted one fails the counter the same way — or a
// Runner without the counter carries no estimate, which hands the part to
// llm.FilePartTokens' conservative bound (TestFilePartTokensUsesTheCarriedEstimate).
func TestAttachmentEstimateUsesTheRealPageCount(t *testing.T) {
	twenty := pagesPDF(20)
	part := replayedPDFPart(t, pdfAttachmentRow(t, writeFile(t, "twenty.pdf", twenty)), pdf.PageCount)
	require.Equal(t, "application/pdf", part.MIMEType)
	require.Equal(t, 20*llm.ImageTokens, part.EstimatedTokens)

	for name, tc := range map[string]struct {
		data []byte
		hook func(string, []byte) (int, error)
	}{
		"damaged PDF": {[]byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n%%EOF\n"), pdf.PageCount},
		"no counter":  {twenty, nil},
	} {
		part := replayedPDFPart(t, pdfAttachmentRow(t, writeFile(t, "doc.pdf", tc.data)), tc.hook)
		require.Zero(t, part.EstimatedTokens, "%s: the part carries an estimate nobody took", name)
	}
}

// The turn's own attachment is sized by the session builder when it
// assembles the request — the same counter on the same bytes — so the first
// request of a turn estimates a PDF exactly as every later replay of its row
// does. The surface's parts are left as they were.
func TestLiveAttachmentIsSizedByTheSessionBuilder(t *testing.T) {
	twenty := writeFile(t, "twenty.pdf", pagesPDF(20))
	live, err := llm.FileFromPath(twenty)
	require.NoError(t, err)

	msgs, _, err := transcriptSession{systemPrompt: "sys", pageCount: pdf.PageCount}.
		build(context.Background(), []llm.ContentPart{llm.Text("summarise this"), live})
	require.NoError(t, err)

	var sent llm.ContentPart
	for _, msg := range msgs {
		for _, part := range msg.Parts {
			if part.Type == llm.ContentTypeFileBase64 {
				sent = part
			}
		}
	}
	require.Equal(t, llm.ContentTypeFileBase64, sent.Type, "the live attachment did not reach the request")
	require.Equal(t, replayedPDFPart(t, pdfAttachmentRow(t, twenty), pdf.PageCount).EstimatedTokens, sent.EstimatedTokens)
	require.Equal(t, 20*llm.ImageTokens, sent.EstimatedTokens)
	require.Zero(t, live.EstimatedTokens, "the surface's own part was modified")
}

// Only a PDF is counted: an audio clip or a video is estimated at
// llm.ImageTokens whatever its bytes, and never reaches the counter.
func TestOnlyAPDFReachesThePageCounter(t *testing.T) {
	calls := 0
	counter := func(string, []byte) (int, error) { calls++; return 7, nil }

	audio := llm.FileBase64("clip.mp3", "audio/mpeg", base64.StdEncoding.EncodeToString([]byte("ID3")))
	stampFilePartEstimate(context.Background(), &audio, counter)
	require.Zero(t, calls)
	require.Zero(t, audio.EstimatedTokens)

	doc := llm.FileBase64("doc.pdf", "application/pdf", base64.StdEncoding.EncodeToString([]byte("%PDF-1.7")))
	stampFilePartEstimate(context.Background(), &doc, counter)
	require.Equal(t, 1, calls)
	require.Equal(t, 7*llm.ImageTokens, doc.EstimatedTokens)
}

// The two compaction checkpoints read one number for the same PDF. The row
// is written from the live part — its estimate travels as the reference's
// est_tokens — and the pre-turn checkpoint parses that row, where the
// [attachment] line stands in for the file; the mid-turn checkpoint replays
// the row from disk and counts the pages again on the same bytes. The
// attachment adds exactly the stored estimate to either message.
func TestStoredEstimateMatchesTheRehydratedOne(t *testing.T) {
	ctx := context.Background()
	const text = "summarise this"
	twenty := writeFile(t, "twenty.pdf", pagesPDF(20))
	live, err := llm.FileFromPath(twenty)
	require.NoError(t, err)
	stampFilePartEstimate(ctx, &live, pdf.PageCount)
	want := 20 * llm.ImageTokens
	require.Equal(t, want, live.EstimatedTokens)

	// Written the way a user row is.
	row := state.Message{Role: llm.RoleUser, Content: text, PartsJSON: state.ContentPartsJSON([]llm.ContentPart{llm.Text(text), live}, text)}
	var blocks []map[string]any
	require.NoError(t, json.Unmarshal([]byte(row.PartsJSON), &blocks))
	require.Equal(t, float64(want), blocks[1]["est_tokens"], "the row's reference: %#v", blocks[1])

	// Read back the way each checkpoint reads it.
	preTurn, ok := state.ParseMessage(row.Role, row.Content, row.PartsJSON)
	require.True(t, ok)
	parts, _, _, _ := state.ParseMessageParts(row.PartsJSON, "")
	entry := state.TranscriptEntry{Message: llm.UserMessage(parts...), FileRefs: state.ExtractFileRefInfos(row.PartsJSON)}
	replayed := replayedPDFPart(t, entry, pdf.PageCount)
	require.Equal(t, want, replayed.EstimatedTokens, "the replay recounted another number")
	require.Equal(t, want, llm.FilePartTokens(replayed))
	midTurn := llm.UserMessage(llm.Text(text), replayed)

	est := llm.DefaultEstimator()
	of := func(parts ...llm.ContentPart) int { return llm.EstimateMessageWith(est, llm.UserMessage(parts...)) }
	require.Equal(t, of(llm.Text(text))+want, of(midTurn.Parts...), "mid-turn: the attachment must add exactly the stored estimate")
	placeholder := llm.Text("[attachment] twenty.pdf (application/pdf)")
	require.Equal(t, of(llm.Text(text), placeholder)+want, of(preTurn.Parts...), "pre-turn: the attachment must add exactly the stored estimate")
}
