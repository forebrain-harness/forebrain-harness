package state

import (
	"os"
	"strconv"
	"strings"
)

// Plan provenance is the harness's own delivery record, written into every
// plan file as the conversation submits it for approval: the model that
// generated and delivered the plan, how many plan reviews completed, and the
// conclusion line of the last one. The values come from the harness — the
// conversation's model choice and its plan_reviewed events — so they never
// depend on the planning model knowing or stating its own name.
//
// The block is three plain bullets with fixed labels, so every markdown
// surface renders it (no HTML comments a text renderer would show literally)
// and a resubmission updates the same lines in place.
const (
	planProvenanceModelPrefix   = "- **Generated and delivered by**: "
	planProvenanceRoundsPrefix  = "- **Review rounds**: "
	planProvenanceVerdictPrefix = "- **Last review conclusion**: "
)

// PlanProvenance is the delivery record of one plan.
type PlanProvenance struct {
	// Model names the model that generated and delivered the plan, as the
	// product displays a model row (provider/model, and @effort when the
	// conversation runs with one).
	Model string
	// ReviewRounds is the number of completed plan reviews.
	ReviewRounds int
	// LastReviewVerdict is the verdict line of the newest completed review,
	// verbatim; empty when no review completed.
	LastReviewVerdict string
}

// Lines renders the provenance block as markdown lines.
func (p PlanProvenance) Lines() []string {
	model := strings.TrimSpace(p.Model)
	if model == "" {
		model = "unknown"
	}
	verdict := strings.TrimSpace(p.LastReviewVerdict)
	if verdict == "" {
		verdict = "none"
	}
	return []string{
		planProvenanceModelPrefix + model,
		planProvenanceRoundsPrefix + strconv.Itoa(p.ReviewRounds),
		planProvenanceVerdictPrefix + verdict,
	}
}

// WritePlanProvenance writes the provenance block into the plan file at path:
// an existing block is replaced in place, otherwise the block is inserted
// right after the plan's title heading. A missing file is a no-op — there is
// no plan to stamp.
func WritePlanProvenance(path string, p PlanProvenance) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	content := string(raw)
	updated := upsertPlanProvenance(content, p.Lines())
	if updated == content {
		return nil
	}
	// Stamp the file without taking away the permissions it already had: this
	// is the user's (or the model's) plan file, not a state file we own.
	perm := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}
	return writeFileAtomic(path, []byte(updated), perm)
}

func upsertPlanProvenance(content string, block []string) string {
	lines := strings.Split(content, "\n")
	if start, end := provenanceSpan(lines); start >= 0 {
		updated := make([]string, 0, len(lines))
		updated = append(updated, lines[:start]...)
		updated = append(updated, block...)
		updated = append(updated, lines[end:]...)
		return strings.Join(updated, "\n")
	}
	// No intact block: drop stray provenance bullets the model may have left
	// while editing, then insert the fresh block after the title.
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if isPlanProvenanceBullet(line) {
			continue
		}
		kept = append(kept, line)
	}
	return insertPlanProvenance(strings.Join(kept, "\n"), strings.Join(block, "\n"))
}

// provenanceSpan reports the line range of the three provenance bullets when
// they sit together in order, and -1 when they do not.
func provenanceSpan(lines []string) (int, int) {
	prefixes := []string{planProvenanceModelPrefix, planProvenanceRoundsPrefix, planProvenanceVerdictPrefix}
	for i := 0; i+len(prefixes) <= len(lines); i++ {
		ok := true
		for k, prefix := range prefixes {
			if !strings.HasPrefix(strings.TrimSpace(lines[i+k]), prefix) {
				ok = false
				break
			}
		}
		if ok {
			return i, i + len(prefixes)
		}
	}
	return -1, -1
}

func isPlanProvenanceBullet(line string) bool {
	trimmed := strings.TrimSpace(line)
	for _, prefix := range []string{planProvenanceModelPrefix, planProvenanceRoundsPrefix, planProvenanceVerdictPrefix} {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}

// insertPlanProvenance puts the block right after the first level-one heading,
// blank-lined from the text around it; a document with no such heading gets
// the block at the top.
func insertPlanProvenance(content, block string) string {
	lines := strings.Split(content, "\n")
	at := -1
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "# ") {
			at = i + 1
			break
		}
	}
	if at < 0 {
		if strings.TrimSpace(content) == "" {
			return block + "\n"
		}
		return block + "\n\n" + strings.TrimLeft(content, "\n")
	}
	head := strings.Join(lines[:at], "\n")
	tail := strings.TrimLeft(strings.Join(lines[at:], "\n"), "\n")
	if tail == "" {
		return head + "\n\n" + block + "\n"
	}
	return head + "\n\n" + block + "\n\n" + tail
}
