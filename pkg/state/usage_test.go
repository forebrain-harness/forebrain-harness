package state

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

// fixedEstimator counts one token per byte, so a test can hand-compute the
// occupancy it should produce and see that the estimator actually passed in
// decided the number (not the process-wide default).
type fixedEstimator struct{}

func (fixedEstimator) Count(text string) int { return len(text) }
func (fixedEstimator) Name() string          { return "fixed" }

// TokenCountWithEstimationFor counts with the estimator it is given; the
// no-argument TokenCountWithEstimation stays on the default. Both matter: the
// occupancy the compaction card reports and the threshold it compares against
// must come from the session model's own tokenizer.
func TestTokenCountWithEstimationForUsesGivenEstimator(t *testing.T) {
	turns := []Message{
		{Role: "user", Content: "hello"},
		{Role: "assistant", Content: "world!"},
	}
	got := TokenCountWithEstimationFor(turns, fixedEstimator{})
	// Each row projects to one text message: byte length + 4 framing tokens.
	want := (len("hello") + 4) + (len("world!") + 4)
	if got != want {
		t.Fatalf("TokenCountWithEstimationFor=%d want %d", got, want)
	}
	if def := TokenCountWithEstimation(turns); def == got {
		t.Fatalf("the given estimator did not change the count: both %d", def)
	}
}

// A tool row is persisted with a tool_display part that the request builder
// drops. Occupancy must reflect the request, not the stored row: charging the
// display block read the conversation several times larger than it is, which
// tripped the pre-turn compaction checkpoint long before the mid-turn one
// could ever be reached.
func TestEstimateMessageIgnoresDisplayOnlyParts(t *testing.T) {
	output := stringsOfLen(4000)
	msg := llm.ToolResultMessage("call-1", llm.Text(output))
	msg.ToolDisplay = &llm.ToolDisplayState{
		Body:         stringsOfLen(12000),
		Summary:      "ran a command",
		ToolMetaJSON: `{"name":"run_shell_command"}`,
	}
	row := Message{Role: "tool", Content: output, PartsJSON: MessagePartsJSON(msg, output)}
	if !strings.Contains(row.PartsJSON, PartTypeToolDisplay) {
		t.Fatalf("test row is missing the display part it is meant to exercise")
	}

	got := TokenCountWithEstimation([]Message{row})
	want := llm.EstimateMessages(messagesFromStoredRows([]storedMessage{{
		Role: row.Role, Content: row.Content, PartsJSON: row.PartsJSON,
	}}))
	if got != want {
		t.Fatalf("stored-row occupancy=%d, request occupancy=%d: the two compaction checkpoints must measure the same conversation", got, want)
	}
}

// A compact boundary is a marker row, never part of a request.
func TestEstimateMessageSkipsCompactBoundaryRow(t *testing.T) {
	row := Message{Role: "system", Content: "", PartsJSON: PartsJSONWithCompactPart("", EncodeCompactBoundaryPart(CompactBoundaryPart{
		WindowID: "b-1", WindowNumber: 1,
	}))}
	if got := TokenCountWithEstimation([]Message{row}); got != 0 {
		t.Fatalf("boundary row occupancy=%d, want 0", got)
	}
}

// importedUsage is the usage row a Claude Code migration writes: it measured
// Claude Code's own request — its system prompt, tools, preserved thinking
// blocks and tokenizer — none of which forebrain's next request carries.
const importedUsage = `{"input_tokens":2,"cache_read_input_tokens":898076,"cache_creation_input_tokens":608,"output_tokens":1403}`

// A row with no run was imported from another harness; its usage must not
// anchor forebrain's occupancy. Estimating it like a plain row is what keeps a
// migrated session from compacting on its first message.
func TestImportedUsageIsNotAnAnchor(t *testing.T) {
	turns := []Message{
		{Role: "user", Content: "migrated question"},
		{Role: "assistant", Content: "imported answer", UsageJSON: importedUsage},
		{Role: "user", Content: "continue"},
	}
	if got := TokenCountFromLastAPIResponse(turns); got != 0 {
		t.Fatalf("imported usage anchored the gauge: TokenCountFromLastAPIResponse=%d want 0", got)
	}
	withoutUsage := []Message{
		{Role: "user", Content: "migrated question"},
		{Role: "assistant", Content: "imported answer"},
		{Role: "user", Content: "continue"},
	}
	if got, want := TokenCountWithEstimation(turns), estimateTurnsWith(llm.DefaultEstimator(), withoutUsage); got != want {
		t.Fatalf("imported row was not estimated like a plain row: got %d want %d", got, want)
	}
	if got := TokenCountWithEstimation(turns); got >= 900089 {
		t.Fatalf("imported usage leaked into the estimate: %d", got)
	}
}

// A native usage row after imported ones anchors again: the criterion is
// whether forebrain sent the request, not whether the model is the same.
func TestNativeUsageAnchorsAfterImportedRows(t *testing.T) {
	turns := []Message{
		{Role: "user", Content: "migrated question"},
		{Role: "assistant", Content: "imported answer", UsageJSON: importedUsage},
		{Role: "user", Content: "continue"},
		{Role: "assistant", Content: "native answer", RunID: "run-1", UsageJSON: `{"input_tokens":5000,"output_tokens":100}`},
	}
	if got := TokenCountFromLastAPIResponse(turns); got != 5100 {
		t.Fatalf("native row after an imported one must anchor: got %d want 5100", got)
	}
	if got := TokenCountWithEstimation(turns); got < 5100 {
		t.Fatalf("native anchor lost to the imported row: TokenCountWithEstimation=%d want >= 5100", got)
	}
}

// EffectiveInputWindow is the single denominator the compaction threshold and
// the context-pressure warning share, so its three sources are pinned here:
// the model's input limit wins, then its context window, then the configured
// window, and only then the built-in default.
func TestEffectiveInputWindowSources(t *testing.T) {
	for _, tc := range []struct {
		name     string
		limits   llm.Limits
		fallback int
		want     int
	}{
		{name: "input limit", limits: llm.Limits{Context: 200000, Input: 180000}, fallback: 128000, want: 180000},
		{name: "context window", limits: llm.Limits{Context: 200000}, fallback: 128000, want: 200000},
		{name: "configured window", limits: llm.Limits{}, fallback: 128000, want: 128000},
		{name: "built-in default", limits: llm.Limits{}, want: 200000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := EffectiveInputWindow(tc.limits, tc.fallback); got != tc.want {
				t.Fatalf("window = %d, want %d", got, tc.want)
			}
		})
	}
}

// The threshold is a percentage of that window. The configured percent is
// clamped to the range the setting accepts, and an unset one selects the
// default.
func TestAutoCompactThresholdIsAPercentOfTheWindow(t *testing.T) {
	limits := llm.Hit{ContextWindow: 1000}
	for _, tc := range []struct {
		percent int
		want    int
	}{
		{percent: 50, want: 500},
		{percent: 90, want: 900},
		{percent: 95, want: 900},
		{percent: 30, want: 500},
		{percent: 0, want: 900},
	} {
		got := CalculateTokenBudgetWithOptions(0, "test-model", limits, TokenBudgetOptions{AutoCompactPercent: tc.percent})
		if got.AutoCompactThreshold != tc.want {
			t.Fatalf("percent %d: threshold = %d, want %d", tc.percent, got.AutoCompactThreshold, tc.want)
		}
		if got.EffectiveContextWindow != 1000 {
			t.Fatalf("percent %d: effective window = %d, want 1000", tc.percent, got.EffectiveContextWindow)
		}
	}
}

// A model the catalog does not know is measured against the configured context
// window rather than a hardcoded 200000 — the same number hook.go warns on.
func TestUncataloguedModelUsesTheConfiguredWindow(t *testing.T) {
	got := CalculateTokenBudgetWithOptions(0, "uncatalogued", llm.Hit{}, TokenBudgetOptions{
		AutoCompactPercent:    50,
		FallbackContextTokens: 128000,
	})
	if got.EffectiveContextWindow != 128000 || got.ContextWindow != 128000 {
		t.Fatalf("window = %d/%d, want the configured 128000", got.ContextWindow, got.EffectiveContextWindow)
	}
	if got.AutoCompactThreshold != 64000 {
		t.Fatalf("threshold = %d, want 64000", got.AutoCompactThreshold)
	}
}

// TokenBudgetOptions.EffectiveWindow is the window the caller already resolved
// for the row the request actually goes to. When it is set it wins over the
// catalog-derived one, so the gauge and every checkpoint can be handed one
// size (plan 452).
func TestEffectiveWindowOptionOverridesTheCatalogWindow(t *testing.T) {
	limits := llm.Hit{ContextWindow: 1000}
	got := CalculateTokenBudgetWithOptions(0, "test-model", limits, TokenBudgetOptions{
		AutoCompactPercent: 50,
		EffectiveWindow:    400,
	})
	if got.EffectiveContextWindow != 400 {
		t.Fatalf("effective window = %d, want the caller's 400", got.EffectiveContextWindow)
	}
	if got.AutoCompactThreshold != 200 {
		t.Fatalf("threshold = %d, want 200 (50%% of 400)", got.AutoCompactThreshold)
	}
}

// An unset or non-positive EffectiveWindow leaves the catalog-derived window in
// force: a caller that resolved nothing still gets the model's own window.
func TestEffectiveWindowOptionFallsBackToTheCatalogWindow(t *testing.T) {
	limits := llm.Hit{ContextWindow: 1000}
	for _, opts := range []TokenBudgetOptions{
		{AutoCompactPercent: 50},
		{AutoCompactPercent: 50, EffectiveWindow: 0},
		{AutoCompactPercent: 50, EffectiveWindow: -1},
	} {
		got := CalculateTokenBudgetWithOptions(0, "test-model", limits, opts)
		if got.EffectiveContextWindow != 1000 || got.AutoCompactThreshold != 500 {
			t.Fatalf("opts %+v: window = %d, threshold = %d; want 1000/500", opts, got.EffectiveContextWindow, got.AutoCompactThreshold)
		}
	}
}

// ResolveEffectiveWindow is the one resolution: the row's catalog entry, its
// effective input limit, the configured fallback — and what the provider has
// demonstrated for that row, which caps a catalog window the provider refused.
func TestResolveEffectiveWindowAppliesWhatTheProviderDemonstrated(t *testing.T) {
	llm.ResetObservedForTest()
	t.Cleanup(llm.ResetObservedForTest)

	hit := llm.Hit{ContextWindow: 1_000_000}
	if got := ResolveEffectiveWindow("row-a", "zhipuai", "glm-5.3", hit, 128000); got != 1_000_000 {
		t.Fatalf("uncorrected window = %d, want the catalog's 1000000", got)
	}
	llm.RecordOverflowForRow("row-a", "zhipuai", "glm-5.3", 300_000, 0)
	if got := ResolveEffectiveWindow("row-a", "zhipuai", "glm-5.3", hit, 128000); got != 299_999 {
		t.Fatalf("capped window = %d, want 299999", got)
	}
	// Another row naming the same pair keeps its own catalog window.
	if got := ResolveEffectiveWindow("row-b", "zhipuai", "glm-5.3", hit, 128000); got != 1_000_000 {
		t.Fatalf("row-b window = %d, want the catalog's 1000000", got)
	}
	// A model the catalog does not know falls back to the configured window.
	if got := ResolveEffectiveWindow("", "", "uncatalogued", llm.Hit{}, 128000); got != 128000 {
		t.Fatalf("uncatalogued window = %d, want the configured 128000", got)
	}
}

// TestContentPartsFallbackIsRepairedLikeContent pins plan 258: a row whose parts
// come from the fallback text (a compaction or an imported boundary) carries
// the same repaired text the content column does — one U+FFFD per run of
// invalid bytes, not one per byte.
func TestContentPartsFallbackIsRepairedLikeContent(t *testing.T) {
	raw := "a\xff\xfeb"
	var blocks []map[string]any
	if err := json.Unmarshal([]byte(ContentPartsJSON(nil, raw)), &blocks); err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 1 {
		t.Fatalf("blocks = %#v, want the one fallback text block", blocks)
	}
	got, _ := blocks[0]["text"].(string)
	if want := dbx.ValidText(raw); got != want {
		t.Fatalf("fallback text = %q, want %q (the content column's repair)", got, want)
	}
	clean := "plain text 中文"
	if err := json.Unmarshal([]byte(ContentPartsJSON(nil, clean)), &blocks); err != nil {
		t.Fatal(err)
	}
	if got, _ := blocks[0]["text"].(string); got != clean {
		t.Fatalf("clean fallback = %q, want it unchanged", got)
	}
}

// A stored file_reference carries the estimate its part was given where its
// bytes were read — a 20-page PDF's 40,000 — and the row's message reads it
// back on the [attachment] line the model would see, so the pre-turn
// occupancy estimate and the mid-turn one, which recounts the replayed
// bytes, read one number. A reference stored without an estimate carries no
// est_tokens at all rather than a number nobody took.
func TestFileReferenceRowCarriesItsEstimate(t *testing.T) {
	pdf := llm.FileBase64("demo.pdf", "application/pdf", "AAAA")
	pdf.SourcePath = "/tmp/demo.pdf"
	pdf.EstimatedTokens = 20 * llm.ImageTokens
	const text = "summarise this"

	var blocks []map[string]any
	if err := json.Unmarshal([]byte(ContentPartsJSON([]llm.ContentPart{llm.Text(text), pdf}, "")), &blocks); err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 2 || blocks[1]["est_tokens"] != float64(20*llm.ImageTokens) {
		t.Fatalf("blocks = %#v, want the reference carrying est_tokens %d", blocks, 20*llm.ImageTokens)
	}

	unestimated := pdf
	unestimated.EstimatedTokens = 0
	if stored := ContentPartsJSON([]llm.ContentPart{unestimated}, ""); strings.Contains(stored, "est_tokens") {
		t.Fatalf("a reference without an estimate carries one: %s", stored)
	}

	msg, ok := ParseMessage("user", text, ContentPartsJSON([]llm.ContentPart{llm.Text(text), pdf}, ""))
	if !ok {
		t.Fatal("ParseMessage rejected a user row")
	}
	if len(msg.Parts) != 2 || msg.Parts[1].Text != "[attachment] demo.pdf (application/pdf)" || msg.Parts[1].EstimatedTokens != 20*llm.ImageTokens {
		t.Fatalf("parts = %#v, want the [attachment] line carrying the estimate", msg.Parts)
	}
}

// measuredBatchUsage is the usage one real response measured: the complete
// prompt it sent (1834 fresh tokens + 131840 read from cache) plus the 1143 it
// generated = 134817. It is the number the footer divided by the 900k
// threshold to show 85% left.
const measuredBatchUsage = `{"input_tokens":1834,"output_tokens":1143,"cache_read_input_tokens":131840}`

// The engine writes a response's usage onto the rows it appends when the
// response ends — which are the tool-result rows, not the assistant row, since
// that row is flushed (with no usage) when the response starts. The anchor is
// therefore "the newest row carrying a measurement", whatever its role: a
// role gate here makes a session with thirteen measured responses read as an
// empty one.
func TestOccupancyAnchorsOnTheNewestMeasuredRow(t *testing.T) {
	turns := []Message{
		{Role: "user", Content: "read the readme, then check the budget"},
		{Role: "assistant", Content: "calling read_file", RunID: "run-1"},
		{Role: "tool", Content: `{"ok":true}`, RunID: "run-1", UsageJSON: measuredBatchUsage},
		{Role: "tool", Content: `{"percent_left_before_auto_compact":100}`, RunID: "run-1", UsageJSON: measuredBatchUsage},
	}
	if got := TokenCountFromLastAPIResponse(turns); got != 134817 {
		t.Fatalf("TokenCountFromLastAPIResponse = %d, want the measured 134817", got)
	}
	// The tail after the anchor is estimated, so the counting variant has to
	// read strictly above the measurement it anchors on.
	turns = append(turns, Message{Role: "assistant", Content: strings.Repeat("summary of the batch", 20), RunID: "run-1"})
	if got := TokenCountWithEstimation(turns); got <= 134817 {
		t.Fatalf("TokenCountWithEstimation = %d, want more than the 134817 anchor (the tail must be estimated)", got)
	}

	// A migrated row has no run: its usage measured another harness's request
	// and must still not anchor, whatever role carries it.
	imported := []Message{
		{Role: "user", Content: "question"},
		{Role: "tool", Content: "result", UsageJSON: measuredBatchUsage},
	}
	if got := TokenCountFromLastAPIResponse(imported); got != 0 {
		t.Fatalf("imported usage anchored the gauge: TokenCountFromLastAPIResponse=%d want 0", got)
	}

	// A steered or pasted input row can be the row the response's usage lands
	// on, so the anchor is decoupled from the role entirely.
	steered := []Message{
		{Role: "assistant", Content: "answer", RunID: "run-1"},
		{Role: "user", Content: "do that too", RunID: "run-1", UsageJSON: measuredBatchUsage},
	}
	if got := TokenCountFromLastAPIResponse(steered); got != 134817 {
		t.Fatalf("a user row carrying a measurement must anchor: got %d want 134817", got)
	}
}

// A turn that ends on a tool batch — a refusal or a cancellation stops the run
// right after the tools ran — leaves a measured tool row as its last row. The
// occupancy must be that measurement, not zero: a zero there reads as an empty
// context and lets the run skip the compaction it needed.
func TestOccupancyAfterAToolBatchEndsTheTurn(t *testing.T) {
	turns := []Message{
		{Role: "user", Content: "read the readme"},
		{Role: "assistant", Content: "calling read_file", RunID: "run-1"},
		{Role: "tool", Content: `{"ok":true,"bytes":4878}`, RunID: "run-1", UsageJSON: measuredBatchUsage},
	}
	if got := TokenCountFromLastAPIResponse(turns); got != 134817 {
		t.Fatalf("occupancy after a tool batch = %d, want the measured 134817", got)
	}
	if got := TokenCountWithEstimation(turns); got < 134817 {
		t.Fatalf("estimated occupancy after a tool batch = %d, want at least the measured 134817", got)
	}
}
