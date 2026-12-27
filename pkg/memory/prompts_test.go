package memory

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// stageOnePromptGoldenValues is the model-visible text of the first-stage
// extraction prompts, keyed exactly as the golden file is. Comparing the key
// set as well as the bytes means a prompt added without a golden entry, or a
// golden entry without a prompt, fails instead of passing by silence.
func stageOnePromptGoldenValues() map[string]any {
	return map[string]any{
		"stageOneSystem":            stageOneSystem,
		"stageOneSystemIncremental": stageOneSystemIncremental,
	}
}

// TestStageOnePromptsGolden pins both extraction system prompts byte for byte.
// They are model-visible text with no caller-supplied values in them: the
// full and the incremental prompt are separate constants precisely so each stays
// stable, and a change to either is a deliberate contract change — plan text
// first, golden in the same diff. The test never rewrites the golden.
func TestStageOnePromptsGolden(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "stage_one_prompts.golden.json"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	var golden map[string]any
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatalf("parse golden: %v", err)
	}
	want := stageOnePromptGoldenValues()
	if len(golden) != len(want) {
		t.Errorf("golden has %d keys, want %d", len(golden), len(want))
	}
	for key := range want {
		if _, ok := golden[key]; !ok {
			t.Errorf("golden is missing key %q", key)
		}
	}
	for key := range golden {
		if _, ok := want[key]; !ok {
			t.Errorf("golden has unexpected key %q", key)
		}
	}
	if !reflect.DeepEqual(golden, want) {
		for key, wantValue := range want {
			gotValue, ok := golden[key]
			if !ok {
				continue
			}
			if gotValue != wantValue {
				t.Errorf("%s differs from the golden:\ngot (%d bytes): %q\nwant (%d bytes): %q",
					key, len(gotValue.(string)), gotValue, len(wantValue.(string)), wantValue)
			}
		}
	}
}

// The consolidation templates are where the summary budgets are stated to the
// model: the pass cannot invent a measurement rule, so the wording has to name
// the same numbers summary_budget.go enforces, and the index must forbid the
// `desc:`/`learnings:` detail lines it no longer carries.
func TestConsolidationTemplatesStateTheSummaryBudgets(t *testing.T) {
	for _, want := range []string{
		"at most 60 topic lines and 400 tokens",
		"1,200 tokens",
		"<= 350 words",
		"Never write dated session",
	} {
		if !strings.Contains(consolidationProjectInstruction, want) {
			t.Errorf("project consolidation template is missing %q", want)
		}
	}
	for _, banned := range []string{"  - desc: <", "  - learnings: <"} {
		if strings.Contains(consolidationProjectInstruction, banned) {
			t.Errorf("project consolidation template still prescribes %q", banned)
		}
	}
	if !strings.Contains(consolidationGlobalInstruction, "under 600 tokens") {
		t.Error("global consolidation template is missing its 600-token core budget")
	}
	if !strings.Contains(consolidationGlobalInstruction, "not what happened in sessions") {
		t.Error("global consolidation template does not forbid dated session recaps in the profile")
	}
}
