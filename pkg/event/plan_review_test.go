package event

import "testing"

// The conclusion line a review is reported by is the reviewer's verdict line
// as written: English or Chinese, plain or bold, and found even when a
// preamble precedes it. A review with no marker falls back to its opening
// line.
func TestPlanReviewVerdictLine(t *testing.T) {
	for name, tc := range map[string]struct{ text, want string }{
		"plain":                 {"Verdict: approve — the two fixes hold.\n\n## Notes\n1. None.", "Verdict: approve — the two fixes hold."},
		"bold":                  {"**Verdict: rework** — the mechanism claim is falsified.\n\nStep 3 cannot read it.", "**Verdict: rework** — the mechanism claim is falsified."},
		"chinese":               {"\n\n**结论：approve** — 三处问题都已修正。\n\n细节略。", "**结论：approve** — 三处问题都已修正。"},
		"preamble then verdict": {"正文在前面。\n\nVerdict: approve — 上轮发现全部修订到位。\n\n细节。", "Verdict: approve — 上轮发现全部修订到位。"},
		"heading verdict":       {"Intro.\n\n## Verdict: approve with changes — one sentence.\n\nBody.", "## Verdict: approve with changes — one sentence."},
		"no marker":             {"Just a free-form review.\n\nMore.", "Just a free-form review."},
		"empty":                 {" \n\t\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := PlanReviewVerdictLine(tc.text); got != tc.want {
				t.Fatalf("PlanReviewVerdictLine = %q, want %q", got, tc.want)
			}
		})
	}
}
