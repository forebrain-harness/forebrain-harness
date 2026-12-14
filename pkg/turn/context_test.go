package turn

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// The gauge reads the configured row when the caller names it: two rows may
// share a provider/model and carry different windows, and each surface reports
// the row the conversation actually runs on (owner 2026-11-10, plan 283 Part E).
func TestContextGaugeOfUsesTheRowsOwnWindow(t *testing.T) {
	wide, narrow := int64(64000), int64(32000)
	llm.SetModelOverrides(
		map[string]llm.ModelOverride{
			"row-wide":   {ContextWindow: &wide},
			"row-narrow": {ContextWindow: &narrow},
		},
		map[string]string{
			"row-wide":   "deepseek/deepseek-v4",
			"row-narrow": "deepseek/deepseek-v4",
		},
	)
	t.Cleanup(func() { llm.SetModelOverrides(nil, nil) })
	opts := state.TokenBudgetOptions{AutoCompactPercent: 80}

	if got := ContextGaugeOf("row-narrow", "deepseek", "deepseek-v4", 0, opts); got.WindowTokens != 32000 {
		t.Fatalf("narrow row window = %d, want 32000", got.WindowTokens)
	}
	if got := ContextGaugeOf("row-wide", "deepseek", "deepseek-v4", 0, opts); got.WindowTokens != 64000 {
		t.Fatalf("wide row window = %d, want 64000", got.WindowTokens)
	}
}

// The composer footer reads the home file's row over what a sign-in's listing
// stored on the model row (owner 2026-12-13). The Start Plan's listing wrote a
// 500000 window on its GLM-5.4 row and filed the row under zhipuai; the row the
// person added to <home>/models.json under the model's own name says 1000000,
// and the footer used to show 500K.
func TestContextGaugeOfReadsTheHomeRowOverTheListingCaps(t *testing.T) {
	dir := t.TempDir()
	shipped, home := filepath.Join(dir, "shipped", "models.json"), filepath.Join(dir, "home", "models.json")
	for path, body := range map[string]string{
		shipped: `{"zhipuai/glm-5.4":{"id":"zhipuai/glm-5.4","limit":{"context":1000000,"output":131072}}}`,
		home:    `{"zcode-start-plan-global/GLM-5.4":{"id":"zcode-start-plan-global/GLM-5.4","limit":{"context":1000000,"output":131072}}}`,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	cat, err := llm.LoadWithSupplement(shipped, home)
	if err != nil {
		t.Fatalf("load model data: %v", err)
	}
	repoData, err := llm.RepoModelsJSONForTest()
	if err != nil {
		t.Fatalf("read repo model data: %v", err)
	}
	repoCatalog, err := llm.Parse(repoData)
	if err != nil {
		t.Fatalf("parse repo model data: %v", err)
	}
	llm.SetGlobalCatalogForTest(cat)
	t.Cleanup(func() { llm.SetGlobalCatalogForTest(repoCatalog) })

	window := int64(500000)
	llm.SetModelOverrides(
		map[string]llm.ModelOverride{"row": {ContextWindow: &window, CatalogKey: "zhipuai/glm-5.4"}},
		map[string]string{"row": "zcode-start-plan-global/GLM-5.4"},
	)
	t.Cleanup(func() { llm.SetModelOverrides(nil, nil) })

	got := ContextGaugeOf("row", "zcode-start-plan-global", "GLM-5.4", 0, state.TokenBudgetOptions{AutoCompactPercent: 80})
	if got.WindowTokens != 1000000 {
		t.Fatalf("footer window = %d, want 1000000 from the home row", got.WindowTokens)
	}
}
