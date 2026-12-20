package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseAndLookup(t *testing.T) {
	data := []byte(`{
		"anthropic/claude-opus-4-5": {"id":"anthropic/claude-opus-4-5","limit":{"context":200000,"output":64000}},
		"openai/gpt-5.5": {"id":"openai/gpt-5.5","limit":{"context":1050000,"input":922000,"output":128000}},
		"foo/dup": {"id":"foo/dup","limit":{"context":1}},
		"bar/dup": {"id":"bar/dup","limit":{"context":2}}
	}`)
	c, err := Parse(data)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if c.Len() != 4 {
		t.Fatalf("len=%d want 4", c.Len())
	}

	// Exact id.
	lim, ok := c.Lookup("openai/gpt-5.5")
	if !ok || lim.Context != 1050000 || lim.Input != 922000 || lim.Output != 128000 {
		t.Fatalf("gpt-5.5 lookup: %+v ok=%v", lim, ok)
	}
	if got := lim.EffectiveInputLimit(); got != 922000 {
		t.Fatalf("input limit=%d want 922000", got)
	}

	// Short name fallback (unambiguous).
	lim, ok = c.Lookup("claude-opus-4-5")
	if !ok || lim.Context != 200000 {
		t.Fatalf("short-name lookup: %+v ok=%v", lim, ok)
	}
	// No explicit input -> context window compatibility fallback.
	if got := lim.EffectiveOutputReserve(); got != 64000 {
		t.Fatalf("output reserve=%d want 64000", got)
	}
	if got := lim.EffectiveInputLimit(); got != 200000 {
		t.Fatalf("input fallback=%d want %d", got, 200000)
	}
	m, ok := c.LookupModel("openai/gpt-5.5")
	if !ok || m.InputTokenLimit != 922000 || m.Limits().EffectiveInputLimit() != 922000 {
		t.Fatalf("model input limit not preserved: %+v ok=%v", m, ok)
	}

	// Ambiguous short name "dup" must not resolve.
	if _, ok := c.Lookup("dup"); ok {
		t.Fatalf("ambiguous short name should not resolve")
	}

	// Unknown / nil safety.
	if _, ok := c.Lookup("nope"); ok {
		t.Fatalf("unknown should not resolve")
	}
	var nilCat *Catalog
	if _, ok := nilCat.Lookup("anything"); ok {
		t.Fatalf("nil catalog must return false")
	}
}

func TestEffectiveOutputReserveFallback(t *testing.T) {
	l := Limits{Context: 120000}
	if got := l.EffectiveOutputReserve(); got != 20000 {
		t.Fatalf("reserve=%d want 20000", got)
	}
}

func TestLookupPreservesInputLimit(t *testing.T) {
	data := []byte(`{"openai/gpt-5.6-sol":{"id":"openai/gpt-5.6-sol","limit":{"context":1050000,"input":922000,"output":128000}}}`)
	c, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	oldGlobal := globalCat
	globalCat = c
	t.Cleanup(func() { globalCat = oldGlobal })
	hit, ok := Lookup("openai", "gpt-5.6-sol")
	if !ok || hit.ContextWindow != 1050000 || hit.InputTokenLimit != 922000 || hit.DefaultMaxTokens != 128000 {
		t.Fatalf("hit=%+v ok=%v", hit, ok)
	}
	if got := hit.Limits().EffectiveInputLimit(); got != 922000 {
		t.Fatalf("effective input=%d want 922000", got)
	}
}

// The image modality is its own answer: attachment:true with no "image" in
// modalities.input keeps the attachment gate but shows no images anywhere the
// input modalities are read (plan 443).
func TestCatalogImageModalityIsItsOwnField(t *testing.T) {
	data := []byte(`{
		"vendor/attach-only": {"id":"vendor/attach-only","attachment":true,
			"modalities":{"input":["text","pdf"]},"limit":{"context":1000}},
		"vendor/image-model": {"id":"vendor/image-model","attachment":true,
			"modalities":{"input":["text","image"]},"limit":{"context":1000}}
	}`)
	c, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	oldGlobal := globalCat
	globalCat = c
	t.Cleanup(func() { globalCat = oldGlobal })

	attach, ok := Lookup("vendor", "attach-only")
	if !ok {
		t.Fatal("attach-only must be found")
	}
	if !attach.SupportsAttachments || !attach.SupportsPDF {
		t.Fatalf("attach-only = %+v, want SupportsAttachments and SupportsPDF true", attach)
	}
	if attach.SupportsImage {
		t.Fatalf("attach-only = %+v, want SupportsImage false", attach)
	}
	image, ok := Lookup("vendor", "image-model")
	if !ok {
		t.Fatal("image-model must be found")
	}
	if !image.SupportsAttachments || !image.SupportsImage {
		t.Fatalf("image-model = %+v, want SupportsAttachments and SupportsImage true", image)
	}
}

// The helpers below were production functions that only the tests in this
// package ever called. They live here so the production files carry no
// unused code while the tests keep exercising the live code underneath.

// Limits reconstructs the catalog Limits view for this model entry.
func (m Model) Limits() Limits {
	return Limits{Context: int(m.ContextWindow), Input: int(m.InputTokenLimit), Output: int(m.DefaultMaxTokens)}
}

// Len reports the number of models in the catalog.
func (c *Catalog) Len() int {
	if c == nil {
		return 0
	}
	return len(c.byID)
}

// A catalog entry carries the upstream model type and its reasoning_options,
// and an absent reasoning_options field is not the same data as an empty one:
// the first says nothing, the second says "reasons with nothing to pick".
func TestParseCarriesKindAndReasoningOptions(t *testing.T) {
	data := []byte(`{
		"openai/gpt-5": {"id":"openai/gpt-5","reasoning":true,"limit":{"context":400000},
			"reasoning_options":[{"type":"effort","values":["minimal","low"]},{"type":"toggle"}]},
		"openai/gpt-4": {"id":"openai/gpt-4","reasoning":false,"limit":{"context":8192}},
		"zhipuai/glm-4.5": {"id":"zhipuai/glm-4.5","reasoning":true,"reasoning_options":[{"type":"toggle"}]},
		"openai/whisper-large-v3": {"id":"openai/whisper-large-v3","type":"transcription"}
	}`)
	c, err := Parse(data)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	gpt5, ok := c.LookupModel("openai/gpt-5")
	if !ok {
		t.Fatal("openai/gpt-5 missing")
	}
	if !gpt5.Chat() {
		t.Fatalf("openai/gpt-5 Kind=%q, want a chat model", gpt5.Kind)
	}
	if !gpt5.ReasoningKnown {
		t.Fatal("openai/gpt-5 must report its reasoning_options as known")
	}
	if levels, _ := gpt5.ReasoningEfforts(); !reflect.DeepEqual(levels, []string{"none", "minimal", "low"}) {
		t.Fatalf("openai/gpt-5 levels = %v, want [none minimal low]", levels)
	}

	whisper, ok := c.LookupModel("openai/whisper-large-v3")
	if !ok {
		t.Fatal("openai/whisper-large-v3 missing")
	}
	if whisper.Chat() {
		t.Fatalf("whisper Kind=%q must not be a chat model", whisper.Kind)
	}
	if whisper.ReasoningKnown {
		t.Fatal("an entry with no reasoning_options must report known=false")
	}

	// Toggle only: known, and no level to pick.
	glm, _ := c.LookupModel("zhipuai/glm-4.5")
	if levels, known := glm.ReasoningEfforts(); !known || len(levels) != 0 {
		t.Fatalf("glm-4.5 = %v, known=%v; want known with no levels", levels, known)
	}

	// A level outside the closed set — an edit to the file, or an upstream
	// value this build cannot send — is dropped, not offered.
	edited := []byte(`{"a/b":{"id":"a/b","reasoning_options":[{"type":"effort","values":["low","ultra","high","low"]}]}}`)
	editedCat, err := Parse(edited)
	if err != nil {
		t.Fatalf("parse edited: %v", err)
	}
	m, _ := editedCat.LookupModel("a/b")
	if levels, _ := m.ReasoningEfforts(); !reflect.DeepEqual(levels, []string{"low", "high"}) {
		t.Fatalf("hand-edited levels = %v, want [low high]", levels)
	}
}

// Several effort descriptions on one model merge in file order and
// de-duplicate; the other description types contribute nothing.
func TestReasoningEffortsMergesEffortsInOrder(t *testing.T) {
	data := []byte(`{"alibaba/qwen3.8-max":{"id":"alibaba/qwen3.8-max","reasoning":true,"reasoning_options":[
		{"type":"toggle"},
		{"type":"effort","values":["low","medium"]},
		{"type":"budget_tokens","min":0,"max":262144},
		{"type":"effort","values":["xhigh","low"]}
	]}}`)
	c, err := Parse(data)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	m, _ := c.LookupModel("alibaba/qwen3.8-max")
	if levels, known := m.ReasoningEfforts(); !known || !reflect.DeepEqual(levels, []string{"none", "low", "medium", "xhigh"}) {
		t.Fatalf("levels = %v, known=%v; want [none low medium xhigh]", levels, known)
	}
}

func TestReasoningEffortsToggleIsTheOffSwitch(t *testing.T) {
	installCatalogForOverrideTest(t, `{
		"acme/switchable": {"id":"acme/switchable","reasoning":true,
			"reasoning_options":[{"type":"toggle"},{"type":"effort","values":["low","high"]}]},
		"acme/toggle-only": {"id":"acme/toggle-only","reasoning":true,
			"reasoning_options":[{"type":"toggle"}]},
		"acme/levels-only": {"id":"acme/levels-only","reasoning":true,
			"reasoning_options":[{"type":"effort","values":["low","high"]}]}
	}`)
	levels, known := ReasoningEfforts("acme", "switchable")
	if !known || !reflect.DeepEqual(levels, []string{"none", "low", "high"}) {
		t.Fatalf("toggle + levels: levels = %v known=%v; want [none low high]", levels, known)
	}
	// A toggle with nothing to switch between is still "known, no levels" (plan 444).
	if levels, known := ReasoningEfforts("acme", "toggle-only"); !known || len(levels) != 0 {
		t.Fatalf("toggle only: levels = %v known=%v; want no levels, known", levels, known)
	}
	if levels, known := ReasoningEfforts("acme", "levels-only"); !known || !reflect.DeepEqual(levels, []string{"low", "high"}) {
		t.Fatalf("levels only: levels = %v known=%v; want [low high]", levels, known)
	}
}

// writeShippedCatalog writes a catalog beside a binary — the one place the
// runtime reads — and points the lookup at it.
func writeShippedCatalog(t *testing.T, content []byte) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "models.json"), content, 0o644); err != nil {
		t.Fatalf("write shipped models.json: %v", err)
	}
	t.Setenv(AssetsDirEnv, dir)
	return filepath.Join(dir, "models.json")
}

// A key only the home file names joins the catalog whole, a key both files
// name takes the home row's values (owner 2026-12-13: <home>/models.json is the
// file a person hand-edits to override default values; the shipped file used to
// win every value it stated, owner 2026-11-16), and the home file is left byte
// for byte alone.
func TestHomeFileOverridesShippedValuesAndAddsItsOwnKeys(t *testing.T) {
	writeShippedCatalog(t, []byte(`{"openai/gpt-5":{"id":"openai/gpt-5","attachment":false,"limit":{"context":400000}}}`))
	restoreGlobalCatalog(t)

	home := t.TempDir()
	homeCopy := []byte(`{"openai/gpt-5":{"attachment":true,"limit":{"context":1000}},"local/private-model":{"id":"local/private-model","attachment":true,"limit":{"context":8192,"output":100}}}`)
	homePath := filepath.Join(home, "models.json")
	if err := os.WriteFile(homePath, homeCopy, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := InitGlobalCatalog(home); err != nil {
		t.Fatalf("InitGlobalCatalog: %v", err)
	}

	hit, ok := Lookup("openai", "gpt-5")
	if !ok {
		t.Fatal("openai/gpt-5 missing from the shipped catalog")
	}
	if !hit.SupportsAttachments || hit.ContextWindow != 1000 {
		t.Fatalf("hit = %+v; a key both files name must take the home row's values", hit)
	}
	joined, ok := Lookup("local", "private-model")
	if !ok || joined.CatalogID != "local/private-model" || joined.ContextWindow != 8192 || joined.DefaultMaxTokens != 100 || !joined.SupportsAttachments {
		t.Fatalf("hit = %+v ok=%v; a key only the home file names must join the lookup whole", joined, ok)
	}
	got, err := os.ReadFile(homePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, homeCopy) {
		t.Fatal("the home copy was rewritten")
	}
}

// A shipped row that names a model but says nothing about its reasoning levels
// (no reasoning_options field) takes the levels the home file states for that
// same key — the home file's documented job is to give a model its thinking
// levels without a rebuild. Its window is the home row's as well (owner
// 2026-12-13); the output limit it leaves out stays the shipped row's.
func TestCatalogSupplementFillsAbsentReasoningOptions(t *testing.T) {
	writeShippedCatalog(t, []byte(`{"deepseek/deepseek-v4.1-flash":{"id":"deepseek/deepseek-v4.1-flash","reasoning":true,"limit":{"context":1000000,"output":384000}}}`))
	restoreGlobalCatalog(t)

	home := t.TempDir()
	homeCopy := []byte(`{"deepseek/deepseek-v4.1-flash":{"reasoning_options":[{"type":"toggle"},{"type":"effort","values":["low","high","max"]}],"limit":{"context":1000}}}`)
	if err := os.WriteFile(filepath.Join(home, "models.json"), homeCopy, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := InitGlobalCatalog(home); err != nil {
		t.Fatalf("InitGlobalCatalog: %v", err)
	}

	levels, known := ReasoningEfforts("deepseek", "deepseek-v4.1-flash")
	if !known {
		t.Fatal("reasoning levels are unknown; the home file's reasoning_options did not reach the shipped row")
	}
	if want := []string{"none", "low", "high", "max"}; !reflect.DeepEqual(levels, want) {
		t.Fatalf("levels = %v, want %v", levels, want)
	}
	hit, ok := Lookup("deepseek", "deepseek-v4.1-flash")
	if !ok {
		t.Fatal("deepseek/deepseek-v4.1-flash missing from the catalog")
	}
	if hit.ContextWindow != 1000 || hit.DefaultMaxTokens != 384000 {
		t.Fatalf("window/output = %d/%d, want the home row's 1000 and the shipped 384000 it leaves out", hit.ContextWindow, hit.DefaultMaxTokens)
	}
}

// The levels follow the same rule as every other value (owner 2026-12-13): a
// home row that states reasoning_options replaces the shipped row's — [max]
// over [low high], one level over an empty list — a shipped row that states
// none takes the home row's, and a row neither file states levels for stays
// unknown. The window beside them is the home row's wherever the home row
// states one.
func TestHomeRowLevelsReplaceTheShippedRows(t *testing.T) {
	cases := []struct {
		name           string
		shipped        string
		home           string
		wantKnown      bool
		wantLevels     []string
		wantAttachment bool
		wantContext    int64
	}{
		{
			name:        "home levels replace the shipped row's",
			shipped:     `{"openai/gpt-5":{"id":"openai/gpt-5","reasoning_options":[{"type":"effort","values":["low","high"]}],"limit":{"context":400000}}}`,
			home:        `{"openai/gpt-5":{"reasoning_options":[{"type":"effort","values":["max"]}]}}`,
			wantKnown:   true,
			wantLevels:  []string{"max"},
			wantContext: 400000,
		},
		{
			name:        "home levels replace an empty list",
			shipped:     `{"openai/gpt-5":{"id":"openai/gpt-5","reasoning_options":[],"limit":{"context":400000}}}`,
			home:        `{"openai/gpt-5":{"reasoning_options":[{"type":"effort","values":["low"]}]}}`,
			wantKnown:   true,
			wantLevels:  []string{"low"},
			wantContext: 400000,
		},
		{
			name:        "a stated empty list is a model with no levels",
			shipped:     `{"openai/gpt-5":{"id":"openai/gpt-5","reasoning_options":[{"type":"effort","values":["low","high"]}],"limit":{"context":400000}}}`,
			home:        `{"openai/gpt-5":{"reasoning_options":[]}}`,
			wantKnown:   true,
			wantContext: 400000,
		},
		{
			name:        "neither file states levels",
			shipped:     `{"openai/gpt-5":{"id":"openai/gpt-5","limit":{"context":400000}}}`,
			home:        `{"openai/gpt-5":{"limit":{"context":1000}}}`,
			wantKnown:   false,
			wantContext: 1000,
		},
		{
			name:           "a shipped row that states none takes the home row's",
			shipped:        `{"openai/gpt-5":{"id":"openai/gpt-5","attachment":false,"limit":{"context":400000}}}`,
			home:           `{"openai/gpt-5":{"attachment":true,"reasoning_options":[{"type":"effort","values":["low","high","max"]}],"limit":{"context":1000}}}`,
			wantKnown:      true,
			wantLevels:     []string{"low", "high", "max"},
			wantAttachment: true,
			wantContext:    1000,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writeShippedCatalog(t, []byte(tc.shipped))
			restoreGlobalCatalog(t)
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(home, "models.json"), []byte(tc.home), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := InitGlobalCatalog(home); err != nil {
				t.Fatalf("InitGlobalCatalog: %v", err)
			}
			levels, known := ReasoningEfforts("openai", "gpt-5")
			if known != tc.wantKnown {
				t.Fatalf("known = %v, want %v", known, tc.wantKnown)
			}
			if !reflect.DeepEqual(levels, tc.wantLevels) {
				t.Fatalf("levels = %v, want %v", levels, tc.wantLevels)
			}
			hit, ok := Lookup("openai", "gpt-5")
			if !ok {
				t.Fatal("openai/gpt-5 missing from the catalog")
			}
			if hit.ContextWindow != tc.wantContext {
				t.Fatalf("ContextWindow = %d, want %d", hit.ContextWindow, tc.wantContext)
			}
			if hit.SupportsAttachments != tc.wantAttachment {
				t.Fatalf("SupportsAttachments = %v, want %v; a switch the home row states is the answer", hit.SupportsAttachments, tc.wantAttachment)
			}
		})
	}
}

// The bug this pins (owner 2026-12-13): a Start Plan sign-in stored its
// listing's window (500000) on the model row, and the row's catalog provider
// pointed the lookup at zhipuai/glm-5.4 — so the row the person added to the
// home file under the model's own name, zcode-start-plan-global/GLM-5.4 at
// 1000000, was loaded and never consulted, and the footer read 500K.
//
// <home>/models.json is the file a person hand-edits to override default
// values, so its row is the top layer: over the shipped catalog and over what
// a sign-in's listing stored on the model row. The footer (LookupRow), a
// caller that knows only the pair (Lookup) and the defaults the models page
// shows (LookupCatalogFor) read the same answer.
func TestHomeRowOutranksTheListingCapsOnTheModelRow(t *testing.T) {
	writeShippedCatalog(t, []byte(`{"zhipuai/glm-5.4":{"id":"zhipuai/glm-5.4","limit":{"context":1000000,"output":131072}}}`))
	restoreGlobalCatalog(t)

	home := t.TempDir()
	homeCopy := []byte(`{"zcode-start-plan-global/GLM-5.4":{"id":"zcode-start-plan-global/GLM-5.4","attachment":true,"reasoning":true,
		"reasoning_options":[{"type":"effort","values":["low","high","max"]}],
		"modalities":{"input":["text","image","video","pdf"]},"limit":{"context":1000000,"output":131072}}}`)
	if err := os.WriteFile(filepath.Join(home, "models.json"), homeCopy, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := InitGlobalCatalog(home); err != nil {
		t.Fatalf("InitGlobalCatalog: %v", err)
	}

	// The row as the Start Plan login stored it: the listing's window and
	// output cap as its own, and zhipuai as the provider its data lives under.
	window, output := int64(500000), int64(128000)
	yes, no := true, false
	SetModelOverrides(
		map[string]ModelOverride{"row": {
			SupportsImages: &yes, SupportsPDF: &yes, SupportsVideo: &yes, SupportsAudio: &no,
			Efforts: []string{"low", "high", "max"}, ContextWindow: &window, MaxOutput: &output,
			CatalogKey: "zhipuai/glm-5.4",
		}},
		map[string]string{"row": "zcode-start-plan-global/GLM-5.4"},
	)
	t.Cleanup(func() { SetModelOverrides(nil, nil) })

	const provider, model = "zcode-start-plan-global", "GLM-5.4"
	want := Hit{ContextWindow: 1000000, DefaultMaxTokens: 131072, CanReason: true,
		SupportsAttachments: true, SupportsImage: true, SupportsPDF: true, SupportsVideo: true,
		ReasoningKnown: true, ReasoningOptions: []ReasoningOption{{Type: "effort", Values: []string{"low", "high", "max"}}}}
	for name, lookup := range map[string]func() (Hit, bool){
		"LookupRow":        func() (Hit, bool) { return LookupRow("row", provider, model) },
		"Lookup":           func() (Hit, bool) { return Lookup(provider, model) },
		"LookupCatalogFor": func() (Hit, bool) { return LookupCatalogFor(provider, model, "zhipuai/glm-5.4") },
	} {
		hit, ok := lookup()
		if !ok {
			t.Fatalf("%s: %s/%s did not resolve", name, provider, model)
		}
		hit.CatalogID = ""
		if !reflect.DeepEqual(hit, want) {
			t.Fatalf("%s = %+v; want the home row's values %+v", name, hit, want)
		}
	}
}

// HomeOverride is what a surface reads to show what is in force: the home
// rows' stated values as the override a lookup layers — the row keyed by the
// model's own pair over the one keyed by its catalog entry — and nil for
// everything the home file says nothing about (owner 2026-12-13).
func TestHomeOverrideStatesWhatTheHomeFileSays(t *testing.T) {
	writeShippedCatalog(t, []byte(`{"zhipuai/glm-5.4":{"id":"zhipuai/glm-5.4","attachment":true,"limit":{"context":1000000,"output":131072}}}`))
	restoreGlobalCatalog(t)
	home := t.TempDir()
	homeCopy := []byte(`{
		"zhipuai/glm-5.4": {"attachment": false, "reasoning_options": [{"type": "toggle"}, {"type": "effort", "values": ["low", "max"]}]},
		"zcode-start-plan-global/GLM-5.4": {"id": "zcode-start-plan-global/GLM-5.4", "attachment": true, "reasoning": true,
			"modalities": {"input": ["text", "image", "pdf"]},
			"reasoning_options": [{"type": "effort", "values": ["low", "high"]}],
			"limit": {"context": 1000000, "output": 131072}}
	}`)
	if err := os.WriteFile(filepath.Join(home, "models.json"), homeCopy, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := InitGlobalCatalog(home); err != nil {
		t.Fatalf("InitGlobalCatalog: %v", err)
	}
	yes, no := true, false
	window, output := int64(1000000), int64(131072)

	// The row's own pair over its catalog entry: everything the own-pair row
	// states, and the levels it names without the off switch the other row
	// named.
	got := HomeOverride("zcode-start-plan-global", "GLM-5.4", "zhipuai/glm-5.4")
	want := ModelOverride{
		SupportsImages: &yes, SupportsPDF: &yes, SupportsVideo: &no, SupportsAudio: &no,
		CanReason: &yes, Efforts: []string{"low", "high"},
		ContextWindow: &window, MaxOutput: &output,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("HomeOverride = %+v, want %+v", got, want)
	}

	// Only the catalog entry's row: its switch and its levels, the off switch
	// apart, and nothing about a window it does not state.
	if got := HomeOverride("some-plan", "glm-5.4", "zhipuai/glm-5.4"); got.SupportsImages == nil || *got.SupportsImages ||
		got.CanReason != nil || !reflect.DeepEqual(got.Efforts, []string{"low", "max"}) || got.ReasoningOff == nil || !*got.ReasoningOff ||
		got.ContextWindow != nil || got.MaxOutput != nil {
		t.Fatalf("HomeOverride through the catalog key = %+v; want the entry's home row alone", got)
	}

	// A model the home file does not name: nothing is overridden.
	if got := HomeOverride("openai", "gpt-5", ""); !reflect.DeepEqual(got, ModelOverride{}) {
		t.Fatalf("HomeOverride for a model the home file does not name = %+v", got)
	}
}

// A hand-edited home file that is not JSON costs the user its own rows and
// nothing else: the shipped catalog still answers, and the failure is a log
// line rather than a surface with no model data at all.
func TestCatalogIgnoresABrokenSupplement(t *testing.T) {
	writeShippedCatalog(t, []byte(`{"openai/gpt-5":{"id":"openai/gpt-5","limit":{"context":400000}}}`))
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "models.json"), []byte(`{"openai/gpt-5": [}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cat, err := ResolveFor(home)
	if err != nil {
		t.Fatalf("ResolveFor with a broken supplement: %v", err)
	}
	limits, ok := cat.Lookup("openai/gpt-5")
	if !ok || limits.Context != 400000 {
		t.Fatalf("limits = %+v ok=%v; the shipped catalog must still answer", limits, ok)
	}
}

// The cache key carries the supplement's content, so replacing the home file
// takes effect on the next resolve instead of answering from the first read.
func TestCachedCatalogRebuildsWhenTheSupplementChanges(t *testing.T) {
	writeShippedCatalog(t, []byte(`{"openai/gpt-5":{"id":"openai/gpt-5","limit":{"context":400000}}}`))
	home := t.TempDir()
	homePath := filepath.Join(home, "models.json")
	if err := os.WriteFile(homePath, []byte(`{"local/private-model":{"id":"local/private-model","limit":{"context":8192}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	first, err := ResolveFor(home)
	if err != nil {
		t.Fatalf("ResolveFor: %v", err)
	}
	if limits, ok := first.Lookup("local/private-model"); !ok || limits.Context != 8192 {
		t.Fatalf("limits = %+v ok=%v before the edit", limits, ok)
	}

	if err := os.WriteFile(homePath, []byte(`{"local/private-model":{"id":"local/private-model","limit":{"context":123456}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	second, err := ResolveFor(home)
	if err != nil {
		t.Fatalf("ResolveFor after the edit: %v", err)
	}
	if limits, ok := second.Lookup("local/private-model"); !ok || limits.Context != 123456 {
		t.Fatalf("limits = %+v ok=%v after the edit; the cache kept the old supplement", limits, ok)
	}
}

// Initializing the catalog writes nothing into a home: a fresh home stays
// exactly as it was, and the answer still comes from beside the binary. The
// first process used to seed a full copy into the home; that semantic is gone
// (owner 2026-11-09).
func TestInitGlobalCatalogDoesNotWriteHome(t *testing.T) {
	writeShippedCatalog(t, []byte(`{"deepseek/deepseek-chat":{"id":"deepseek/deepseek-chat","limit":{"context":128000,"output":8192}}}`))
	restoreGlobalCatalog(t)
	home := t.TempDir()

	if err := InitGlobalCatalog(home); err != nil {
		t.Fatalf("InitGlobalCatalog: %v", err)
	}
	hit, ok := Lookup("deepseek", "deepseek-chat")
	if !ok || hit.ContextWindow != 128000 {
		t.Fatalf("hit = %+v ok=%v", hit, ok)
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("the home gained %v; the catalog is not installed there any more", names)
	}
}

// A catalog that shipped broken reports its own path and byte; a build that
// ships no catalog at all reports the one sentence a surface may show. The
// second case used to be reached through a broken hand-edited overlay, so both
// halves stay pinned on the one file that is left.
func TestResolveReportsTheShippedCatalogPrecisely(t *testing.T) {
	restoreGlobalCatalog(t)
	path := writeShippedCatalog(t, []byte(`{"openai/gpt-5": [}`))

	_, err := Resolve()
	if err == nil {
		t.Fatal("Resolve accepted a shipped catalog that is not JSON")
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("error %q does not name the file that is broken (%s)", err, path)
	}
	if strings.Contains(err.Error(), "not found") {
		t.Fatalf("error %q reads as a missing file; the catalog is there and broken", err)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	_, err = Resolve()
	if err == nil || !strings.Contains(err.Error(), "model data not found; reinstall forebrain") {
		t.Fatalf("Resolve with no catalog = %v, want the model-data sentence", err)
	} else if strings.Contains(err.Error(), "models.json") {
		t.Fatalf("error %q names models.json: a surface never shows that file", err)
	}
}

func restoreGlobalCatalog(t *testing.T) {
	t.Helper()
	globalCatMu.RLock()
	previous := globalCat
	globalCatMu.RUnlock()
	t.Cleanup(func() { SetGlobalCatalogForTest(previous) })
}

// catalogEntry mirrors the parts of a models.json entry the capability gate
// reads: whether it takes attachments, and which input modalities it names.
type catalogEntry struct {
	Attachment bool `json:"attachment"`
	Modalities struct {
		Input []string `json:"input"`
	} `json:"modalities"`
}

func readCatalogEntry(t *testing.T, id string) catalogEntry {
	t.Helper()
	data, err := RepoModelsJSONForTest()
	if err != nil {
		t.Fatalf("read repo models.json: %v", err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("parse models.json: %v", err)
	}
	body, ok := raw[id]
	if !ok {
		t.Fatalf("models.json has no entry %q", id)
	}
	var entry catalogEntry
	if err := json.Unmarshal(body, &entry); err != nil {
		t.Fatalf("parse entry %q: %v", id, err)
	}
	return entry
}

func hasModality(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// TestCatalogMarksTheOwnerDefaultAsMultimodal pins the catalog data fix owner
// confirmed on 2026-10-14: the DeepSeek endpoint routes deepseek-v4-flash to
// deepseek-flash, which accepts image input, so this entry must be multimodal.
// The product docs and the owner's default config both treat it as such, and
// the capability gate (pkg/run.ImageInputRefusal) reads exactly this field —
// a lagging table would make reading an image refuse on the owner's own model.
func TestCatalogMarksTheOwnerDefaultAsMultimodal(t *testing.T) {
	entry := readCatalogEntry(t, "deepseek/deepseek-v4-flash")
	if !entry.Attachment {
		t.Fatalf("deepseek/deepseek-v4-flash attachment=false; owner confirmed it accepts image input")
	}
	if !hasModality(entry.Modalities.Input, "image") {
		t.Fatalf("deepseek/deepseek-v4-flash modalities.input=%v; want it to include image", entry.Modalities.Input)
	}
}

// TestCatalogKeepsTextOnlyDeepseekModelsAsTextOnly pins the same-provider,
// same-family text-only entries. The deepseek-flash family holds both a
// multimodal member (deepseek-v4-flash) and a text-only one
// (deepseek-v4-flash-0731), so capability is per model and must never be
// inferred from a family — the gate relies on these staying false.
func TestCatalogKeepsTextOnlyDeepseekModelsAsTextOnly(t *testing.T) {
	for _, id := range []string{"deepseek/deepseek-v4-pro", "deepseek/deepseek-v4-flash-0731"} {
		entry := readCatalogEntry(t, id)
		if entry.Attachment {
			t.Fatalf("%s attachment=true; owner confirmed it is a text-only model", id)
		}
		if hasModality(entry.Modalities.Input, "image") {
			t.Fatalf("%s modalities.input=%v; a text-only model must not name image", id, entry.Modalities.Input)
		}
	}
}

// TestCatalogDescribesMiniMaxDeepSeekFlash pins the locally stated catalog row
// for the model the MiniMax Code official snapshot lists but models.dev does
// not carry (OVERRIDES in scripts/update-models-asset.sh, owner 2026-12-20).
// Its capability data is the snapshot's own: 128K output, image input, the
// low..max effort levels, and the 1M context window its context_window_options
// offers (limit.context names only the 400K base tier; a range takes its
// maximum, owner 2026-12-20). Without the row the model the sign-in offers has
// no window, image gate or thinking levels.
func TestCatalogDescribesMiniMaxDeepSeekFlash(t *testing.T) {
	data, err := RepoModelsJSONForTest()
	if err != nil {
		t.Fatalf("read repo models.json: %v", err)
	}
	var raw map[string]struct {
		ID         string `json:"id"`
		Attachment bool   `json:"attachment"`
		Reasoning  bool   `json:"reasoning"`
		Modalities struct {
			Input []string `json:"input"`
		} `json:"modalities"`
		Limit struct {
			Context int `json:"context"`
			Output  int `json:"output"`
		} `json:"limit"`
		ReasoningOptions []struct {
			Type   string   `json:"type"`
			Values []string `json:"values"`
		} `json:"reasoning_options"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("parse models.json: %v", err)
	}
	entry, ok := raw["minimax/DeepSeek-Flash"]
	if !ok {
		t.Fatal("models.json has no minimax/DeepSeek-Flash entry")
	}
	if entry.ID != "minimax/DeepSeek-Flash" {
		t.Fatalf("id = %q", entry.ID)
	}
	if !entry.Attachment || !hasModality(entry.Modalities.Input, "image") {
		t.Fatalf("attachment=%v modalities.input=%v; the official snapshot declares image input", entry.Attachment, entry.Modalities.Input)
	}
	if entry.Limit.Context != 1000000 || entry.Limit.Output != 128000 {
		t.Fatalf("limit = %+v; want 1000000/128000", entry.Limit)
	}
	if !entry.Reasoning {
		t.Fatal("reasoning=false; the official snapshot forces thinking on")
	}
	if len(entry.ReasoningOptions) != 1 || entry.ReasoningOptions[0].Type != "effort" {
		t.Fatalf("reasoning_options = %+v", entry.ReasoningOptions)
	}
	want := []string{"low", "medium", "high", "xhigh", "max"}
	if !reflect.DeepEqual(entry.ReasoningOptions[0].Values, want) {
		t.Fatalf("effort levels = %v, want %v", entry.ReasoningOptions[0].Values, want)
	}
}

// installCatalogForOverrideTest points the global lookup at a small catalog and
// restores both the catalog and the override layer afterwards, so the override
// tests cannot leak into any other test in this package.
func installCatalogForOverrideTest(t *testing.T, raw string) {
	t.Helper()
	cat, err := Parse([]byte(raw))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	restoreGlobalCatalog(t)
	SetGlobalCatalogForTest(cat)
	SetModelOverrides(nil, nil)
	t.Cleanup(func() { SetModelOverrides(nil, nil) })
}

const overrideTestCatalog = `{
	"openai/gpt-4o": {"id":"openai/gpt-4o","limit":{"context":128000,"input":128000,"output":16384},"attachment":true,"reasoning":true,
		"reasoning_options":[{"type":"effort","values":["low","medium","high"]}]},
	"anthropic/claude-sonnet-5": {"id":"anthropic/claude-sonnet-5","limit":{"context":200000,"output":64000},
		"reasoning_options":[{"type":"effort","values":["low","high"]}]}
}`

// TestModelOverrideAbsentLeavesTheCatalog pins the no-override case: the
// layers above the catalog must change nothing for a row that carries no
// capabilities.
func TestModelOverrideAbsentLeavesTheCatalog(t *testing.T) {
	installCatalogForOverrideTest(t, overrideTestCatalog)
	hit, ok := Lookup("openai", "gpt-4o")
	if !ok {
		t.Fatal("openai/gpt-4o did not resolve")
	}
	want := Hit{CatalogID: "openai/gpt-4o", ContextWindow: 128000, InputTokenLimit: 128000, DefaultMaxTokens: 16384,
		CanReason: true, SupportsAttachments: true, ReasoningKnown: true,
		ReasoningOptions: []ReasoningOption{{Type: "effort", Values: []string{"low", "medium", "high"}}}}
	if !reflect.DeepEqual(hit, want) {
		t.Fatalf("hit = %+v, want %+v", hit, want)
	}
	if levels, known := ReasoningEfforts("openai", "gpt-4o"); !known || !reflect.DeepEqual(levels, []string{"low", "medium", "high"}) {
		t.Fatalf("levels = %v known=%v", levels, known)
	}
}

// TestModelOverrideReplacesCapabilities pins the row-level override of the
// fields the model dialog asks about (images, context window, output limit).
// setOverridesByPair installs overrides the way a caller that knows only the
// pair does: each key is a pair and names its only row, which is the shape a
// one-row install has (two rows naming one pair need LookupRow, and the pair
// alone gets the catalog's values — owner 2026-11-10).
func setOverridesByPair(m map[string]ModelOverride) {
	pairOf := make(map[string]string, len(m))
	for key := range m {
		pairOf[key] = key
	}
	SetModelOverrides(m, pairOf)
}

func TestModelOverrideReplacesCapabilities(t *testing.T) {
	installCatalogForOverrideTest(t, overrideTestCatalog)
	no := false
	context := int64(64000)
	output := int64(4096)
	setOverridesByPair(map[string]ModelOverride{
		"openai/gpt-4o": {SupportsImages: &no, ContextWindow: &context, MaxOutput: &output},
	})
	hit, ok := Lookup("openai", "gpt-4o")
	if !ok {
		t.Fatal("openai/gpt-4o did not resolve")
	}
	if hit.SupportsAttachments {
		t.Fatal("SupportsImages=false did not clear the catalog's attachment support")
	}
	if hit.ContextWindow != 64000 || hit.DefaultMaxTokens != 4096 {
		t.Fatalf("window/output = %d/%d, want 64000/4096", hit.ContextWindow, hit.DefaultMaxTokens)
	}
	if !hit.CanReason || !reflect.DeepEqual(hit.ReasoningOptions, []ReasoningOption{{Type: "effort", Values: []string{"low", "medium", "high"}}}) {
		t.Fatalf("a row that names no levels must keep the catalog's: %+v", hit)
	}
}

// TestModelOverrideCatalogHitKeepsTheCatalogsLevels pins the levels of a
// catalog hit: they are the catalog's alone, whatever the row stored
// (owner 2026-12-05). anthropic/claude-sonnet-5's catalog lists [low high];
// the row naming [medium] plus an off switch used to come back as
// [none low high] — a 「关闭」 the catalog never declared, prefixed onto
// levels the form no longer shows.
func TestModelOverrideCatalogHitKeepsTheCatalogsLevels(t *testing.T) {
	installCatalogForOverrideTest(t, overrideTestCatalog)
	off := true
	setOverridesByPair(map[string]ModelOverride{
		"anthropic/claude-sonnet-5": {Efforts: []string{"medium"}, ReasoningOff: &off},
	})
	if levels, known := ReasoningEfforts("anthropic", "claude-sonnet-5"); !known || !reflect.DeepEqual(levels, []string{"low", "high"}) {
		t.Fatalf("levels = %v known=%v; want the catalog's [low high]", levels, known)
	}
}

// TestModelOverrideCatalogOffSwitchIsTheCatalogs pins the off switch of a
// catalog hit, separately from the levels (installCatalogForOverrideTest
// clears the previous overrides): the row's own reasoning_off=false must not
// mute the 「关闭」 the catalog declares. custom/qwen4-max-preview's catalog
// lists [none low high xhigh]; the answer stays the catalog's, the same
// verdict the 445 terminal review reached.
func TestModelOverrideCatalogOffSwitchIsTheCatalogs(t *testing.T) {
	installCatalogForOverrideTest(t, `{
	"custom/qwen4-max-preview": {"id":"custom/qwen4-max-preview","limit":{"context":262144,"output":65536},"reasoning":true,
		"reasoning_options":[{"type":"effort","values":["none","low","high","xhigh"]}]}
}`)
	no := false
	setOverridesByPair(map[string]ModelOverride{
		"custom/qwen4-max-preview": {ReasoningOff: &no},
	})
	if levels, known := ReasoningEfforts("custom", "qwen4-max-preview"); !known || !reflect.DeepEqual(levels, []string{"none", "low", "high", "xhigh"}) {
		t.Fatalf("levels = %v known=%v; want the catalog's [none low high xhigh]", levels, known)
	}
}

// TestReasoningEffortsRowVendorLevelsWinOverStaleRowGapFiller pins the levels a
// custom model offers once the catalog knows its vendor's data. The row's
// cap_efforts_json is what the setup wizard asked when the catalog knew nothing
// about the model — a gap-filler for a picker that had nothing to offer, not a
// decision about the model. The catalog's reasoning_options are the single
// source of that answer (FOREBRAIN.md, Model data), and the web write path
// already refuses to hand-edit them ("this model's thinking levels are decided
// by its vendor"), so the read path must not let the stale gap-filler shadow
// them (owner's /model screen showed only Default/High for a model whose vendor
// data names four levels).
func TestReasoningEffortsRowVendorLevelsWinOverStaleRowGapFiller(t *testing.T) {
	installCatalogForOverrideTest(t, `{
	"custom/qwen4-max-preview": {"id":"custom/qwen4-max-preview","limit":{"context":262144,"output":65536},"reasoning":true,
		"reasoning_options":[{"type":"effort","values":["none","low","high","xhigh"]}]}
}`)
	// What the wizard wrote before the catalog carried this model.
	setOverridesByPair(map[string]ModelOverride{"custom/qwen4-max-preview": {Efforts: []string{"high"}}})
	levels, known := ReasoningEffortsRow("custom/qwen4-max-preview", "custom", "qwen4-max-preview")
	if !known || !reflect.DeepEqual(levels, []string{"none", "low", "high", "xhigh"}) {
		t.Fatalf("levels = %v known=%v; want the catalog's [none low high xhigh] — the row's [high] is a stale gap-filler", levels, known)
	}
}

// TestModelOverrideLevelsFillInOnlyWhereTheCatalogIsSilent pins the other half
// of the rule: the row's own answer is the answer only where the catalog is
// silent — a model the catalog does not name at all. A model it describes gets
// the catalog's answer as it stands: no discrete level to pick between (a
// toggle) means none offered and known; no reasoning_options field at all
// means nothing offered and not known, and the form hands such a model a
// hand-picked list (owner 2026-12-05).
func TestModelOverrideLevelsFillInOnlyWhereTheCatalogIsSilent(t *testing.T) {
	installCatalogForOverrideTest(t, `{
	"acme/toggle-reasoner": {"id":"acme/toggle-reasoner","limit":{"context":1000,"output":100},"reasoning":true,
		"reasoning_options":[]},
	"acme/quiet-model": {"id":"acme/quiet-model","limit":{"context":1000,"output":100},"reasoning":true}
}`)
	setOverridesByPair(map[string]ModelOverride{
		"custom/brand-new-model": {Efforts: []string{"low", "xhigh"}},
		"acme/toggle-reasoner":   {Efforts: []string{"medium", "max"}},
		"acme/quiet-model":       {Efforts: []string{"low", "high"}},
	})
	for _, tc := range []struct {
		provider, model string
		want            []string
		wantKnown       bool
	}{
		{"custom", "brand-new-model", []string{"low", "xhigh"}, true},
		{"acme", "toggle-reasoner", nil, true},
		{"acme", "quiet-model", nil, false},
	} {
		levels, known := ReasoningEfforts(tc.provider, tc.model)
		if known != tc.wantKnown || !reflect.DeepEqual(levels, tc.want) {
			t.Fatalf("%s/%s levels = %v known=%v; want %v known=%v", tc.provider, tc.model, levels, known, tc.want, tc.wantKnown)
		}
	}
}

// TestBuiltinTableModelIsNotACatalogHit pins what counts as a catalog hit: a
// model only the built-in model table knows is not one. The table carries
// windows and modalities for providers models.json has no rows for; it says
// nothing about thinking levels, so its hit carries the BuiltinTable mark and
// the model's row keeps answering for itself.
func TestBuiltinTableModelIsNotACatalogHit(t *testing.T) {
	installCatalogForOverrideTest(t, overrideTestCatalog)
	SetBuiltinModels("acme", []Model{{ID: "plan-model", ContextWindow: 1000, DefaultMaxTokens: 100}})
	t.Cleanup(func() { SetBuiltinModels("acme", nil) })

	hit, ok := LookupCatalog("acme", "plan-model")
	if !ok {
		t.Fatal("acme/plan-model did not resolve from the built-in table")
	}
	if !hit.BuiltinTable {
		t.Fatal("acme/plan-model resolved from the built-in table without the BuiltinTable mark")
	}
	if hit.CatalogHit() {
		t.Fatal("acme/plan-model counts as a catalog hit; the built-in table is not the catalog")
	}
	if hit.CatalogID != "plan-model" {
		t.Fatalf("CatalogID = %q; want \"plan-model\"", hit.CatalogID)
	}
	if openaiHit, ok := LookupCatalog("openai", "gpt-4o"); !ok || !openaiHit.CatalogHit() || openaiHit.BuiltinTable {
		t.Fatalf("openai/gpt-4o: ok=%v catalogHit=%v builtinTable=%v; want a plain catalog hit", ok, openaiHit.CatalogHit(), openaiHit.BuiltinTable)
	}

	SetModelOverrides(map[string]ModelOverride{"row-plan": {Efforts: []string{"low", "high"}}}, map[string]string{"row-plan": "acme/plan-model"})
	if levels, known := ReasoningEffortsRow("row-plan", "acme", "plan-model"); !known || !reflect.DeepEqual(levels, []string{"low", "high"}) {
		t.Fatalf("levels = %v known=%v; want the row's [low high]", levels, known)
	}
}

// TestModelOverrideLoginBackedLevelsStayLive pins the account exception: a
// login-backed provider's levels are the live listing after login, and
// models.json carries its rows as reference data only (windows, modalities),
// so the row's levels keep winning there (owner 2026-11-10). Only providers
// whose data IS models.json fall under the vendor-wins rule.
func TestModelOverrideLoginBackedLevelsStayLive(t *testing.T) {
	installCatalogForOverrideTest(t, `{
	"opencode-go/glm-4.6": {"id":"opencode-go/glm-4.6","limit":{"context":200000,"output":32000},"reasoning":true,
		"reasoning_options":[{"type":"effort","values":["low","medium","high"]}]}
}`)
	setOverridesByPair(map[string]ModelOverride{"opencode-go/glm-4.6": {Efforts: []string{"none", "max"}}})
	if levels, known := ReasoningEfforts("opencode-go", "glm-4.6"); !known || !reflect.DeepEqual(levels, []string{"none", "max"}) {
		t.Fatalf("levels = %v known=%v; want the account's live [none max] over the catalog's reference row", levels, known)
	}
}

// TestModelOverrideCanReasonFalseDropsLevels pins "this model does not
// reason": no levels at all, and that answer is known rather than missing —
// the row's switch outranks the catalog's levels and its own Efforts alike.
func TestModelOverrideCanReasonFalseDropsLevels(t *testing.T) {
	installCatalogForOverrideTest(t, overrideTestCatalog)
	no := false
	setOverridesByPair(map[string]ModelOverride{"anthropic/claude-sonnet-5": {CanReason: &no, Efforts: []string{"low", "high"}}})
	hit, ok := Lookup("anthropic", "claude-sonnet-5")
	if !ok {
		t.Fatal("anthropic/claude-sonnet-5 did not resolve")
	}
	if hit.CanReason || hit.ReasoningOptions != nil || !hit.ReasoningKnown {
		t.Fatalf("hit = %+v, want no reasoning and no levels", hit)
	}
	if levels, known := ReasoningEfforts("anthropic", "claude-sonnet-5"); !known || len(levels) != 0 {
		t.Fatalf("levels = %v known=%v", levels, known)
	}
}

// TestModelOverrideCustomModelBorrowsCatalogEntry pins the custom-model rule: a
// name that is itself a catalog id borrows that entry's capabilities, a name
// with no slash does not, and a row's own overrides still apply to either.
func TestModelOverrideCustomModelBorrowsCatalogEntry(t *testing.T) {
	installCatalogForOverrideTest(t, overrideTestCatalog)
	hit, ok := Lookup("custom", "openai/gpt-4o")
	if !ok {
		t.Fatal("custom/openai/gpt-4o did not borrow the catalog entry")
	}
	if hit.ContextWindow != 128000 || !hit.SupportsAttachments {
		t.Fatalf("borrowed hit = %+v", hit)
	}
	if _, ok := Lookup("custom", "my-model"); ok {
		t.Fatal("a custom model with no slash and no override must not resolve")
	}
	if _, ok := Lookup("custom", "nobody/unknown-model"); ok {
		t.Fatal("a custom model the catalog does not know must not resolve")
	}
	// An override makes a model the catalog cannot name resolve anyway.
	context := int64(8000)
	setOverridesByPair(map[string]ModelOverride{"custom/my-model": {ContextWindow: &context}})
	if hit, ok := Lookup("custom", "my-model"); !ok || hit.ContextWindow != 8000 {
		t.Fatalf("a row-level override must resolve on its own: %+v ok=%v", hit, ok)
	}
}

// TestModelOverrideClearRestoresTheCatalog pins SetModelOverrides(nil, nil): the
// process clears the layer when a configuration carries no capabilities.
func TestModelOverrideClearRestoresTheCatalog(t *testing.T) {
	installCatalogForOverrideTest(t, overrideTestCatalog)
	context := int64(1)
	setOverridesByPair(map[string]ModelOverride{"openai/gpt-4o": {ContextWindow: &context}})
	if hit, _ := Lookup("openai", "gpt-4o"); hit.ContextWindow != 1 {
		t.Fatalf("override not applied: %+v", hit)
	}
	SetModelOverrides(nil, nil)
	if hit, ok := Lookup("openai", "gpt-4o"); !ok || hit.ContextWindow != 128000 {
		t.Fatalf("cleared override left %+v ok=%v", hit, ok)
	}
	if _, ok := Lookup("custom", "my-model"); ok {
		t.Fatal("a cleared layer must not keep resolving custom names")
	}
}

// TestBuiltinModelsFillProvidersTheCatalogMisses pins SetBuiltinModels: a
// provider models.json has no rows for (volcengine, byteplus) still answers
// with the plan table, and KnownProvider accepts it.
func TestBuiltinModelsFillProvidersTheCatalogMisses(t *testing.T) {
	installCatalogForOverrideTest(t, overrideTestCatalog)
	t.Cleanup(func() { SetBuiltinModels("volcengine", nil) })
	if KnownProvider("volcengine") {
		t.Fatal("volcengine is not in this test's catalog")
	}
	SetBuiltinModels("volcengine", []Model{
		{ID: "doubao-seed-evolving", ContextWindow: 1024000, DefaultMaxTokens: 256000, SupportsAttachments: true},
	})
	if !KnownProvider("volcengine") {
		t.Fatal("an installed built-in model table must make its provider known")
	}
	hit, ok := Lookup("volcengine", "doubao-seed-evolving")
	if !ok || hit.ContextWindow != 1024000 || hit.DefaultMaxTokens != 256000 {
		t.Fatalf("hit = %+v ok=%v", hit, ok)
	}
	// The catalog still outranks the table, and a row's overrides outrank
	// both.
	if hit, ok := Lookup("openai", "gpt-4o"); !ok || hit.ContextWindow != 128000 {
		t.Fatalf("catalog lookup changed: %+v ok=%v", hit, ok)
	}
	output := int64(1024)
	setOverridesByPair(map[string]ModelOverride{"volcengine/doubao-seed-evolving": {MaxOutput: &output}})
	if hit, _ := Lookup("volcengine", "doubao-seed-evolving"); hit.DefaultMaxTokens != 1024 {
		t.Fatalf("a row override must outrank the built-in table: %+v", hit)
	}
	SetBuiltinModels("volcengine", nil)
	if KnownProvider("volcengine") {
		t.Fatal("clearing the table must make the provider unknown again")
	}
}

// TestCustomProviderIDIsTheConfigOne pins the one constant llm restates because
// it sits below pkg/config; pkg/process's TestCustomProviderIDsAgree holds the
// other side of it.
func TestCustomProviderIDIsTheConfigOne(t *testing.T) {
	if customModelProvider != "custom" {
		t.Fatalf("customModelProvider = %q", customModelProvider)
	}
	if !KnownProvider("custom") {
		t.Fatal("the custom-model provider must always be known")
	}
}

// A bare model name that several ids share resolves to the first id in sorted
// order: the capability answer a surface shows must not depend on map iteration
// order (plan A0c). The suffix LIMITS table drops ambiguous names; LookupModel
// still has to answer one, because a custom model is typed this way.
func TestLookupCatalogSuffixPickIsDeterministic(t *testing.T) {
	installCatalogForOverrideTest(t, `{
		"zeta/dup": {"id":"zeta/dup","limit":{"context":3}},
		"mid/dup": {"id":"mid/dup","limit":{"context":2}},
		"alpha/dup": {"id":"alpha/dup","limit":{"context":1}}
	}`)
	// Go randomizes map iteration on every range, so a repeated lookup would see
	// a random pick if the code still returned the first iterated entry.
	for i := 0; i < 50; i++ {
		hit, ok := LookupCatalog("custom", "dup")
		if !ok {
			t.Fatal("custom/dup did not resolve through the suffix fallback")
		}
		if hit.CatalogID != "alpha/dup" || hit.ContextWindow != 1 {
			t.Fatalf("lookup %d = %+v; want the first id in sorted order (alpha/dup)", i, hit)
		}
	}
}

// The bug this plan fixes (owner 2026-11-16): the row is a bare custom model
// whose name is the last segment of a catalog key, and only the home file names
// it. Before the fix the home file was never read, so the lookup missed and the
// 200K default stood in its place.
func TestCustomModelFindsItsHomeCatalogRow(t *testing.T) {
	writeShippedCatalog(t, []byte(`{
		"openai/gpt-5": {"id":"openai/gpt-5","limit":{"context":400000}}
	}`))
	restoreGlobalCatalog(t)
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "models.json"), []byte(`{
		"alibaba/qwen4-max-preview": {"id":"alibaba/qwen4-max-preview","limit":{"context":1000000,"output":262144}}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cat, err := ResolveFor(home)
	if err != nil {
		t.Fatalf("ResolveFor: %v", err)
	}
	SetGlobalCatalogForTest(cat)

	hit, ok := Lookup("custom", "qwen4-max-preview")
	if !ok {
		t.Fatal("custom/qwen4-max-preview missed; the home row never reached the lookup")
	}
	if hit.ContextWindow != 1000000 {
		t.Fatalf("context = %d, want 1000000 from the home row", hit.ContextWindow)
	}
}

// A custom model is a name a person typed, and models.json files the entry
// under a provider and a release suffix the person did not type:
// "qwen4-max-preview" is contained in "alibaba/qwen4-max-preview-0915" but is
// not its last segment, so neither the exact key nor the short-name rule
// answers (owner 2026-11-16, requirement 2). Only the shipped catalog is
// installed here.
func TestCustomModelMatchesTheFirstCatalogEntryContainingItsID(t *testing.T) {
	path := writeShippedCatalog(t, []byte(`{
		"alibaba/qwen4-max-preview-0915": {"id":"alibaba/qwen4-max-preview-0915","attachment":true,"reasoning":true,
			"limit":{"context":1000000,"output":262144},
			"reasoning_options":[{"type":"effort","values":["low","high"]}]},
		"openai/gpt-4o": {"id":"openai/gpt-4o","limit":{"context":128000}}
	}`))
	restoreGlobalCatalog(t)
	cat, err := Load(path)
	if err != nil {
		t.Fatalf("load shipped catalog: %v", err)
	}
	SetGlobalCatalogForTest(cat)

	hit, ok := Lookup("custom", "qwen4-max-preview")
	if !ok {
		t.Fatal("custom/qwen4-max-preview did not resolve through the containing rule")
	}
	if hit.CatalogID != "alibaba/qwen4-max-preview-0915" || hit.ContextWindow != 1000000 || hit.DefaultMaxTokens != 262144 || !hit.SupportsAttachments {
		t.Fatalf("hit = %+v; want the alibaba/qwen4-max-preview-0915 entry", hit)
	}
	if levels, known := ReasoningEfforts("custom", "qwen4-max-preview"); !known || !reflect.DeepEqual(levels, []string{"low", "high"}) {
		t.Fatalf("levels = %v known=%v; want the borrowed entry's levels", levels, known)
	}
}

// The exact key still wins over any name that merely contains it.
func TestLookupContainingPrefersTheExactKey(t *testing.T) {
	cat, err := Parse([]byte(`{
		"qwen4": {"id":"qwen4","limit":{"context":4096}},
		"alibaba/qwen4": {"id":"alibaba/qwen4","limit":{"context":1000000}}
	}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if m, ok := cat.LookupContaining("qwen4"); !ok || m.ID != "qwen4" {
		t.Fatalf("LookupContaining(qwen4) = %+v ok=%v; want the exact key", m, ok)
	}
	only, err := Parse([]byte(`{
		"qwen4": {"id":"qwen4","limit":{"context":4096}},
		"alibaba/qwen4-max": {"id":"alibaba/qwen4-max","limit":{"context":1000000}}
	}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if m, ok := only.LookupContaining("qwen4-max"); !ok || m.ID != "alibaba/qwen4-max" {
		t.Fatalf("LookupContaining(qwen4-max) = %+v ok=%v; want the only id containing it", m, ok)
	}
	if m, ok := only.LookupContaining("nothing-like-this"); ok {
		t.Fatalf("LookupContaining(nothing-like-this) = %+v; want no match", m)
	}
}

// A row that names the entry its data lives under answers from that entry, not
// from whichever id the name rule would have picked: two entries contain the
// name, and the row's key chooses the one the person meant.
func TestLookupRowAnswersFromItsCatalogKey(t *testing.T) {
	installCatalogForOverrideTest(t, `{
		"alibaba/qwen4-max-preview": {"id":"alibaba/qwen4-max-preview","limit":{"context":1000000}},
		"zeta/qwen4-max-preview": {"id":"zeta/qwen4-max-preview","limit":{"context":2000000}},
		"acme/solo-model": {"id":"acme/solo-model","limit":{"context":8192}}
	}`)
	SetModelOverrides(
		map[string]ModelOverride{
			"row-keyed": {CatalogKey: "zeta/qwen4-max-preview"},
			"row-plain": {},
		},
		map[string]string{
			"row-keyed": "custom/qwen4-max-preview",
			"row-plain": "custom/solo-model",
		},
	)

	hit, ok := LookupRow("row-keyed", "custom", "qwen4-max-preview")
	if !ok || hit.CatalogID != "zeta/qwen4-max-preview" || hit.ContextWindow != 2000000 {
		t.Fatalf("keyed row hit = %+v ok=%v; want the entry its catalog key names", hit, ok)
	}
	// A caller that knows only the pair keeps the name rule's deterministic
	// first pick.
	if hit, ok := Lookup("custom", "qwen4-max-preview"); !ok || hit.CatalogID != "alibaba/qwen4-max-preview" {
		t.Fatalf("pair hit = %+v ok=%v; want the first id in sorted order", hit, ok)
	}
	// Another row is untouched by its sibling's key: its own pair still has to
	// match something.
	if hit, ok := LookupRow("row-plain", "custom", "solo-model"); !ok || hit.ContextWindow != 8192 {
		t.Fatalf("plain row hit = %+v ok=%v; want the entry its own name matches", hit, ok)
	}
}

// The thinking levels a row offers come from the entry its catalog key names,
// the same way the windows do.
func TestReasoningLevelsFollowTheCatalogKey(t *testing.T) {
	installCatalogForOverrideTest(t, `{
		"alibaba/qwen4-max-preview": {"id":"alibaba/qwen4-max-preview","reasoning":true,
			"limit":{"context":1000000},"reasoning_options":[{"type":"effort","values":["low","high"]}]},
		"zeta/qwen4-max-preview": {"id":"zeta/qwen4-max-preview","reasoning":true,
			"limit":{"context":2000000},"reasoning_options":[{"type":"effort","values":["minimal","xhigh"]}]}
	}`)
	SetModelOverrides(
		map[string]ModelOverride{"row-keyed": {CatalogKey: "zeta/qwen4-max-preview"}},
		map[string]string{"row-keyed": "custom/qwen4-max-preview"},
	)
	if levels, known := ReasoningEffortsRow("row-keyed", "custom", "qwen4-max-preview"); !known || !reflect.DeepEqual(levels, []string{"minimal", "xhigh"}) {
		t.Fatalf("levels = %v known=%v; want the entry the catalog key names", levels, known)
	}
}

// Two configured rows may name one provider/model and carry different
// capabilities: the row id is the identity, so each row's own settings answer
// for it, and a caller that knows only the pair gets the catalog's values
// instead of one row's (owner 2026-11-10, plan 283 Part E).
func TestLookupRowKeepsSameNamedRowsApart(t *testing.T) {
	installCatalogForOverrideTest(t, overrideTestCatalog)
	t.Cleanup(func() { SetModelOverrides(nil, nil) })
	wide, narrow := int64(64000), int64(32000)
	SetModelOverrides(
		map[string]ModelOverride{
			"row-wide":   {ContextWindow: &wide},
			"row-narrow": {ContextWindow: &narrow},
		},
		map[string]string{
			"row-wide":   "openai/gpt-4o",
			"row-narrow": "openai/gpt-4o",
		},
	)

	hit, ok := LookupRow("row-wide", "openai", "gpt-4o")
	if !ok || hit.ContextWindow != 64000 {
		t.Fatalf("row-wide hit = %+v ok=%v, want its own window", hit, ok)
	}
	hit, ok = LookupRow("row-narrow", "openai", "gpt-4o")
	if !ok || hit.ContextWindow != 32000 {
		t.Fatalf("row-narrow hit = %+v ok=%v, want its own window", hit, ok)
	}
	// The pair alone has no single answer: the catalog's window stands.
	if hit, ok := Lookup("openai", "gpt-4o"); !ok || hit.ContextWindow != 128000 {
		t.Fatalf("pair hit = %+v ok=%v, want the catalog's window", hit, ok)
	}
	// A row the pair does not name has no overrides of its own to apply.
	if _, ok := LookupRow("row-unknown", "openai", "gpt-4o"); ok {
		hit, _ := LookupRow("row-unknown", "openai", "gpt-4o")
		if hit.ContextWindow != 128000 {
			t.Fatalf("unknown row = %+v, want the catalog's values", hit)
		}
	}
}

// One row naming the pair is still "the" row: a caller that knows only the pair
// keeps the behaviour it has today.
func TestLookupAppliesTheOnlyRowForItsPair(t *testing.T) {
	installCatalogForOverrideTest(t, overrideTestCatalog)
	t.Cleanup(func() { SetModelOverrides(nil, nil) })
	window := int64(64000)
	SetModelOverrides(
		map[string]ModelOverride{"row-only": {ContextWindow: &window}},
		map[string]string{"row-only": "openai/gpt-4o"},
	)
	if hit, ok := Lookup("openai", "gpt-4o"); !ok || hit.ContextWindow != 64000 {
		t.Fatalf("pair hit = %+v ok=%v, want the only row's window", hit, ok)
	}
	// A row that names no levels leaves the catalog's: the override lays over
	// the catalog, it does not replace it.
	if levels, known := ReasoningEffortsRow("row-only", "openai", "gpt-4o"); !known || !reflect.DeepEqual(levels, []string{"low", "medium", "high"}) {
		t.Fatalf("levels = %v known=%v, want the catalog's", levels, known)
	}
}

// The three non-image kinds come from the catalog's own modalities.input, and a
// configured row's switches lay over them exactly the way the image switch does.
func TestCatalogModalitiesFeedTheMediaCapabilities(t *testing.T) {
	restoreGlobalCatalog(t)
	data := []byte(`{
		"acme/reader": {"id":"acme/reader","name":"Reader","reasoning":false,"attachment":true,
			"modalities":{"input":["text","image","PDF","video","audio"]},
			"limit":{"context":1000,"output":100}},
		"acme/textual": {"id":"acme/textual","name":"Textual","reasoning":false,"attachment":false,
			"modalities":{"input":["text"]},
			"limit":{"context":1000,"output":100}}
	}`)
	cat, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	SetGlobalCatalogForTest(cat)
	SetModelOverrides(nil, nil)
	t.Cleanup(func() { SetModelOverrides(nil, nil) })

	hit, ok := LookupCatalog("acme", "reader")
	if !ok {
		t.Fatal("acme/reader must be found")
	}
	if !hit.SupportsPDF || !hit.SupportsVideo || !hit.SupportsAudio {
		t.Fatalf("hit = %+v, want pdf+video+audio from modalities.input (spelling is case-insensitive)", hit)
	}
	quiet, _ := LookupCatalog("acme", "textual")
	if quiet.SupportsPDF || quiet.SupportsVideo || quiet.SupportsAudio {
		t.Fatalf("hit = %+v, want no media kinds for a text-only entry", quiet)
	}

	// A row's own switches win over the catalog, both ways.
	off, on := false, true
	overlaid := OverlayModelOverride("acme", "reader", hit, ModelOverride{SupportsPDF: &off})
	if overlaid.SupportsPDF || !overlaid.SupportsVideo {
		t.Fatalf("overlaid = %+v, want the row to switch PDF off and leave video alone", overlaid)
	}
	overlaid = OverlayModelOverride("acme", "textual", quiet, ModelOverride{SupportsAudio: &on})
	if !overlaid.SupportsAudio || overlaid.SupportsPDF {
		t.Fatalf("overlaid = %+v, want the row to switch audio on", overlaid)
	}
}

// stubPluginLLM is the client a test factory hands back.
type stubPluginLLM struct{}

func (stubPluginLLM) Execute(context.Context, []Message, []*Tool) (*Result, error) { return nil, nil }

// A provider a local subscription plugin registered a factory for is known and
// login-backed, its capabilities are answered from SetBuiltinModels, and the
// run configuration builds its client through the factory.
func TestRegisterProviderFactoryAndBuiltinModels(t *testing.T) {
	providerFactoriesMu.Lock()
	previous := providerFactories
	providerFactories = map[string]ProviderLLMFactory{}
	providerFactoriesMu.Unlock()
	t.Cleanup(func() {
		providerFactoriesMu.Lock()
		providerFactories = previous
		providerFactoriesMu.Unlock()
	})

	// A loaded catalog keeps KnownProvider strict (it is permissive when no
	// catalog exists), so the assertions below say what a factory changes.
	globalCatMu.Lock()
	previousCat := globalCat
	globalCatMu.Unlock()
	SetGlobalCatalogForTest(loadTestCatalog(t))
	t.Cleanup(func() { SetGlobalCatalogForTest(previousCat) })

	if LoginBackedProvider("plugtest") || KnownProvider("plugtest") || HasProviderFactory("plugtest") {
		t.Fatal("an unregistered plugin provider is neither login-backed nor known")
	}

	var built []ProviderLLMRequest
	RegisterProviderFactory(" PlugTest ", func(req ProviderLLMRequest) (LLM, error) {
		built = append(built, req)
		return stubPluginLLM{}, nil
	})
	RegisterProviderFactory("", func(ProviderLLMRequest) (LLM, error) { return nil, nil }) // no-op
	RegisterProviderFactory("plugtest-nil", nil)                                           // no-op

	if !HasProviderFactory("PLUGTEST") || HasProviderFactory("plugtest-nil") {
		t.Fatal("factory registration is case-insensitive and nil is a no-op")
	}
	if !LoginBackedProvider("plugtest") || !KnownProvider("plugtest") {
		t.Fatal("a provider with a registered factory is login-backed and known")
	}

	SetBuiltinModels("plugtest", []Model{{
		ID: "pmodel", ContextWindow: 180000, DefaultMaxTokens: 32000,
		CanReason: true, ReasoningKnown: true,
		ReasoningOptions: []ReasoningOption{{Type: "effort", Values: []string{"low", "medium", "xhigh"}}},
	}})
	t.Cleanup(func() { SetBuiltinModels("plugtest", nil) })

	levels, known := ReasoningEfforts("plugtest", "pmodel")
	if !known || !reflect.DeepEqual(levels, []string{"low", "medium", "xhigh"}) {
		t.Fatalf("ReasoningEfforts = %v known=%t", levels, known)
	}

	client, ok, err := BuildProviderLLM(ProviderLLMRequest{Provider: " PlugTest ", Model: "pmodel"})
	if !ok || err != nil {
		t.Fatalf("BuildProviderLLM ok=%t err=%v", ok, err)
	}
	if _, isStub := client.(stubPluginLLM); !isStub {
		t.Fatalf("BuildProviderLLM returned %T", client)
	}
	if len(built) != 1 || built[0].Provider != "plugtest" || built[0].Model != "pmodel" {
		t.Fatalf("factory requests = %+v", built)
	}

	if _, ok, err := BuildProviderLLM(ProviderLLMRequest{Provider: "nosuch"}); ok || err != nil {
		t.Fatalf("a provider without a factory answers ok=false err=nil, got ok=%t err=%v", ok, err)
	}
}

// TestUnregisterProviderFactory pins the cleanup half of the registry: a test
// that installs a factory removes it again, so a provider is login-backed only
// for the test that says so (plan 446 — setup_test and models_test leaked
// registrations, and later tests only passed by execution order). Unknown
// providers and repeat removals are no-ops.
func TestUnregisterProviderFactory(t *testing.T) {
	providerFactoriesMu.Lock()
	previous := providerFactories
	providerFactories = map[string]ProviderLLMFactory{}
	providerFactoriesMu.Unlock()
	t.Cleanup(func() {
		providerFactoriesMu.Lock()
		providerFactories = previous
		providerFactoriesMu.Unlock()
	})

	RegisterProviderFactory("plug-tmp", func(ProviderLLMRequest) (LLM, error) { return stubPluginLLM{}, nil })
	if !HasProviderFactory("plug-tmp") || !LoginBackedProvider("plug-tmp") {
		t.Fatal("a registered provider is known and login-backed")
	}

	UnregisterProviderFactory("PLUG-TMP")
	if HasProviderFactory("plug-tmp") || LoginBackedProvider("plug-tmp") {
		t.Fatal("an unregistered provider is neither login-backed nor known")
	}

	UnregisterProviderFactory("PLUG-TMP") // already gone: no-op
	UnregisterProviderFactory("never-registered")
	if HasProviderFactory("never-registered") {
		t.Fatal("removing an unknown provider must stay a no-op")
	}
}

// TestListingDisplayName pins the one source of a vendor display name: the
// builtin table a listing installs, never the catalog. A listing that names
// its models answers with that name; one that names none (volcengine's plan
// table) answers "", and so does a pair only the catalog knows.
func TestListingDisplayName(t *testing.T) {
	installCatalogForOverrideTest(t, `{
		"openai/gpt-4o": {"id":"openai/gpt-4o","name":"GPT-4o","limit":{"context":128000,"output":16384}}
	}`)
	SetBuiltinModels("qodercn", []Model{
		{ID: "gfmodel", Name: "GLM-5.3-Flash"},
		{ID: "noname"},
		{ID: "blankname", Name: "   "},
	})
	t.Cleanup(func() { SetBuiltinModels("qodercn", nil) })
	for _, tc := range []struct {
		provider, model, want string
	}{
		{"qodercn", "gfmodel", "GLM-5.3-Flash"},
		{"QODERCN", "GFMODEL", "GLM-5.3-Flash"}, // the table matches case-insensitively
		{"qodercn", "noname", ""},
		{"qodercn", "blankname", ""},
		{"qodercn", "nosuchmodel", ""},
		{"nosuchprovider", "gfmodel", ""},
		{"openai", "gpt-4o", ""}, // the catalog's name is not a listing name
		{"", "gfmodel", ""},
		{"qodercn", "", ""},
	} {
		if got := ListingDisplayName(tc.provider, tc.model); got != tc.want {
			t.Fatalf("ListingDisplayName(%q, %q) = %q, want %q", tc.provider, tc.model, got, tc.want)
		}
	}
}

// A custom row that names the provider whose data describes its model is
// named by that provider instead of the custom placeholder (owner 2026-12-14):
// two custom rows of one model read apart in a list. Any other row, and a
// custom row naming none, keeps its own provider — and the switch is display
// only, nothing here touches what a request sends.
func TestRowDisplayProviderNamesACustomRowByItsDataProvider(t *testing.T) {
	installCatalogForOverrideTest(t, overrideTestCatalog)
	SetBuiltinModels("stepfun", []Model{{ID: "step-5", Name: "Step 5"}})
	t.Cleanup(func() { SetBuiltinModels("stepfun", nil) })
	for _, tc := range []struct {
		provider, model, catalogProvider, want string
	}{
		{"custom", "deepseek-v4.1-flash", "stepfun", "stepfun/deepseek-v4.1-flash"},
		{"custom", "deepseek-v4.1-flash", "  stepfun/ ", "stepfun/deepseek-v4.1-flash"}, // trimmed the way it is stored
		{"custom", "step-5", "stepfun", "stepfun/Step 5"},                               // that provider's listing name, as for any row
		{"custom", "deepseek-v4.1-flash", "", "custom/deepseek-v4.1-flash"},             // no data provider named: the placeholder stays
		{"openai", "gpt-4o", "stepfun", "openai/gpt-4o"},                                // a non-custom row ignores the data provider
	} {
		if got := FormatRowModelDisplay(tc.provider, tc.model, tc.catalogProvider); got != tc.want {
			t.Fatalf("FormatRowModelDisplay(%q, %q, %q) = %q, want %q", tc.provider, tc.model, tc.catalogProvider, got, tc.want)
		}
	}
}

// TestFormatProviderModelDisplay pins the human label: the vendor's display
// name when the listing carries one, the wire id otherwise — including for
// catalog rows, whose names must never reach the label (owner decision).
func TestFormatProviderModelDisplay(t *testing.T) {
	installCatalogForOverrideTest(t, `{
		"openai/gpt-4o": {"id":"openai/gpt-4o","name":"GPT-4o","limit":{"context":128000,"output":16384}}
	}`)
	SetBuiltinModels("qodercn", []Model{
		{ID: "gfmodel", Name: "GLM-5.3-Flash"},
		{ID: "noname"},
	})
	t.Cleanup(func() { SetBuiltinModels("qodercn", nil) })
	for _, tc := range []struct {
		provider, model, want string
	}{
		{"qodercn", "gfmodel", "qodercn/GLM-5.3-Flash"},
		{"qodercn", "noname", "qodercn/noname"},
		{"openai", "gpt-4o", "openai/gpt-4o"}, // catalog name stays out of the label
		{"volcengine", "glm-5.3-flash", "volcengine/glm-5.3-flash"},
		{"", "gfmodel", "gfmodel"},
		{"qodercn", "", "qodercn"},
		{"", "", ""},
	} {
		if got := FormatProviderModelDisplay(tc.provider, tc.model); got != tc.want {
			t.Fatalf("FormatProviderModelDisplay(%q, %q) = %q, want %q", tc.provider, tc.model, got, tc.want)
		}
	}
}
