package run

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// stampPlanProvenance writes the plan's delivery record — the model that
// generated and delivered it, the completed plan-review rounds, and the last
// review's conclusion — into the plan files the conversation is submitting
// for approval. It runs as the exit_plan_mode approval is created, before the
// action exists, so the plan on disk, the approval card and the reviewer all
// see the same record. A plan set's README index is the shared backlog and is
// never stamped; each phase file is.
func (r *Runner) stampPlanProvenance(ctx context.Context, sessionID string) {
	if r == nil || r.Deps == nil {
		return
	}
	if strings.TrimSpace(r.Home) == "" && strings.TrimSpace(r.WorkspaceRoot) == "" {
		return
	}
	planSID := strings.TrimSpace(tool.PlanSessionIDFromContext(ctx))
	if planSID == "" {
		planSID = strings.TrimSpace(sessionID)
	}
	if planSID == "" {
		return
	}
	planSet := state.PlanSetForSession(tool.ProjectRootFromContext(ctx), r.workspaceRoot(), planSID)
	paths := planProvenancePaths(planSet)
	if len(paths) == 0 {
		return
	}
	prov := r.planProvenanceFor(ctx, strings.TrimSpace(sessionID))
	for _, path := range paths {
		if err := state.WritePlanProvenance(path, prov); err != nil {
			slog.WarnContext(ctx, "plan provenance write failed", "path", path, "err", err)
			continue
		}
		r.refreshPlanWriteBaseline(path)
	}
}

// stampPlanProvenanceFile is the tool state's plan-write hook for plans
// written outside plan mode — the audit skill writes plans directly with the
// file tools, with no exit_plan_mode delivery to stamp them.
func (r *Runner) stampPlanProvenanceFile(ctx context.Context, absPath string) {
	if r == nil || strings.TrimSpace(absPath) == "" {
		return
	}
	sessionID := strings.TrimSpace(tool.ConversationSessionIDFromContext(ctx))
	if sessionID == "" {
		return
	}
	if err := state.WritePlanProvenance(absPath, r.planProvenanceFor(ctx, sessionID)); err != nil {
		slog.WarnContext(ctx, "plan provenance write failed", "path", absPath, "err", err)
	}
}

// planProvenanceFor gathers the delivery record of the conversation's current
// plan: its model, its completed plan reviews, and the newest conclusion.
func (r *Runner) planProvenanceFor(ctx context.Context, sessionID string) state.PlanProvenance {
	rounds, verdict := r.planReviewTally(ctx, sessionID)
	return state.PlanProvenance{
		Model:             r.planDeliveryModel(ctx),
		ReviewRounds:      rounds,
		LastReviewVerdict: verdict,
	}
}

// refreshPlanWriteBaseline records the stamped file as this process's own
// write, so the planning model's next write_file/edit_file on it is checked
// against the bytes now on disk instead of the pre-stamp ones.
func (r *Runner) refreshPlanWriteBaseline(path string) {
	if r == nil || r.tools == nil {
		return
	}
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	r.tools.RememberWrite(path, fi.ModTime(), fi.Size(), raw)
}

// planProvenancePaths names the plan files one plan set covers: the phase
// files of a set, or the single plan file. A conversation with no plan file
// of its own yields none.
func planProvenancePaths(planSet state.PlanSet) []string {
	if planSet.IsSet() {
		paths := make([]string, 0, len(planSet.Phases))
		for _, phase := range planSet.Phases {
			if path := strings.TrimSpace(phase.Path); path != "" {
				paths = append(paths, path)
			}
		}
		return paths
	}
	if strings.TrimSpace(planSet.Entry.Markdown) == "" {
		return nil
	}
	if path := strings.TrimSpace(planSet.Entry.Path); path != "" {
		return []string{path}
	}
	return nil
}

// planDeliveryModel names the model the conversation is running on now — the
// one that produced and is delivering this plan: the run's carried selection
// first (with its catalog provider and reasoning effort), then the runner's
// effective model.
func (r *Runner) planDeliveryModel(ctx context.Context) string {
	if sel, ok := SessionModelSelectionFromContext(ctx); ok && strings.TrimSpace(sel.Model) != "" {
		display := llm.FormatRowModelDisplay(sel.Provider, sel.Model, sel.CatalogProvider)
		if effort := strings.TrimSpace(sel.Effort); effort != "" {
			display += "@" + effort
		}
		return display
	}
	provider, model := r.effectiveModelFor(ctx)
	if strings.TrimSpace(model) == "" {
		return ""
	}
	return llm.FormatProviderModelDisplay(provider, model)
}

// planReviewTally counts the conversation's completed plan reviews (outcome
// "done") and returns the verdict line of the newest one — the same line the
// approval panel shows. Reviews that failed, stopped or timed out are reports
// on their own cards, not concluded rounds.
func (r *Runner) planReviewTally(ctx context.Context, sessionID string) (int, string) {
	if r == nil || r.Deps == nil || r.Deps.RunRT == nil || sessionID == "" {
		return 0, ""
	}
	records, err := r.Deps.RunRT.ListSessionEventsOfType(ctx, sessionID, event.RunEventPlanReviewed, 0)
	if err != nil {
		return 0, ""
	}
	rounds := 0
	verdict := ""
	for i := len(records) - 1; i >= 0; i-- {
		var payload event.PlanReviewedPayload
		if json.Unmarshal(records[i].Payload, &payload) != nil {
			continue
		}
		if strings.TrimSpace(payload.Outcome) != event.PlanReviewOutcomeDone {
			continue
		}
		rounds++
		if verdict == "" {
			verdict = event.PlanReviewVerdictLine(payload.Text)
		}
	}
	return rounds, verdict
}
