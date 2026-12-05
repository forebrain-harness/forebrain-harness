// Checklist progress, shared by every surface.
package event

// PlanProgress is the checklist state of a run as the worked line reports it:
// how many items are done out of how many.
type PlanProgress struct {
	Done  int
	Total int
}

// Facts is the progress as a run-end payload carries it.
func (p PlanProgress) Facts() RunPlanFacts {
	return RunPlanFacts{PlanDone: p.Done, PlanTotal: p.Total}
}

// PlanProgressOf folds one plan update into the facts the worked line needs.
// Done and Total come from the payload's own counters; a negative counter — a
// malformed payload rather than a state two surfaces could disagree about —
// reads as zero.
func PlanProgressOf(completed, total int) PlanProgress {
	if completed < 0 {
		completed = 0
	}
	if total < 0 {
		total = 0
	}
	return PlanProgress{
		Done:  completed,
		Total: total,
	}
}
