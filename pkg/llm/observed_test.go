package llm

import "testing"

func resetObserved() {
	ResetObservedForTest()
}

func TestSuccessProvesLowerBoundAndProjectsEstimate(t *testing.T) {
	resetObserved()
	// Local estimator said 100k; the provider actually counted 150k.
	RecordSuccess("openai", "gpt-5", 150_000, 100_000)
	if got := Project("openai", "gpt-5", 100_000); got != 150_000 {
		t.Fatalf("projected=%d want 150000", got)
	}
	// Catalog under-reports; a proven larger prompt wins.
	if got := EffectiveWindow("openai", "gpt-5", 128_000); got != 150_000 {
		t.Fatalf("window=%d want 150000", got)
	}
}

func TestOverflowCapsWindowBelowRejectedSize(t *testing.T) {
	resetObserved()
	// Catalog claims 1M, provider rejected a 400k prompt.
	RecordOverflow("openai", "gpt-5", 400_000, 0)
	if got := EffectiveWindow("openai", "gpt-5", 1_000_000); got != 399_999 {
		t.Fatalf("window=%d want 399999", got)
	}
}

func TestOverflowWithoutUsageFallsBackToEstimate(t *testing.T) {
	resetObserved()
	// The reported case: the error carries no numbers and no usage.
	RecordOverflow("openai", "gpt-5", 0, 250_000)
	obs, ok := Get("openai", "gpt-5")
	if !ok || obs.RejectedInput != 250_000 {
		t.Fatalf("obs=%+v ok=%v", obs, ok)
	}
	if got := EffectiveWindow("openai", "gpt-5", 900_000); got != 249_999 {
		t.Fatalf("window=%d want 249999", got)
	}
}

func TestLaterSuccessClearsStaleRejection(t *testing.T) {
	resetObserved()
	RecordOverflow("anthropic", "claude", 200_000, 0)
	// Model switched to a larger window: a bigger prompt now succeeds.
	RecordSuccess("anthropic", "claude", 500_000, 400_000)
	obs, _ := Get("anthropic", "claude")
	if obs.RejectedInput != 0 {
		t.Fatalf("stale rejection kept: %+v", obs)
	}
	if got := EffectiveWindow("anthropic", "claude", 200_000); got != 500_000 {
		t.Fatalf("window=%d want 500000", got)
	}
}

func TestRejectionOutranksStaleProvenValue(t *testing.T) {
	resetObserved()
	RecordSuccess("openai", "gpt-5", 800_000, 800_000)
	RecordOverflow("openai", "gpt-5", 300_000, 0)
	if got := EffectiveWindow("openai", "gpt-5", 1_000_000); got != 299_999 {
		t.Fatalf("window=%d want 299999", got)
	}
}

// The overhead is the LATEST signed gap, in both directions (plan 452): a
// projection that over-counted comes back down on the next response, and one
// that under-counted goes up. A max-only ratchet pinned a single over-count
// onto every later request of the run.
func TestProjectionFollowsTheLatestObservationBothWays(t *testing.T) {
	resetObserved()
	// The estimator over-counted: the provider counted 50k where it said 100k.
	RecordSuccess("openai", "gpt-5", 50_000, 100_000)
	if got := Project("openai", "gpt-5", 100_000); got != 50_000 {
		t.Fatalf("projected = %d, want 50000: the projection must come down", got)
	}
	// The next response under-counted: the projection follows the new gap.
	RecordSuccess("openai", "gpt-5", 130_000, 100_000)
	if got := Project("openai", "gpt-5", 100_000); got != 130_000 {
		t.Fatalf("projected = %d, want 130000: the projection must follow the new gap", got)
	}
	// A projection never reads as "nothing was sent".
	RecordSuccess("openai", "gpt-5", 1, 100_000)
	if got := Project("openai", "gpt-5", 100_000); got != 1 {
		t.Fatalf("projected = %d, want the floor 1", got)
	}
}

// Two conversations on one row keep their own overhead (plan 452): a thin
// request in one must not lower the other's projection, and a session with
// nothing learned projects its own estimate.
func TestOverheadIsPerSession(t *testing.T) {
	resetObserved()
	RecordSuccessForRow("row-a", "zai", "glm-5.3", "est", "session-fat", 150_000, 100_000)
	if got := ProjectForRow("row-a", "zai", "glm-5.3", "est", "session-fat", 200_000); got != 250_000 {
		t.Fatalf("fat session projection = %d, want 250000", got)
	}
	// A thin request in another session teaches a negative gap of its own.
	RecordSuccessForRow("row-a", "zai", "glm-5.3", "est", "session-thin", 40_000, 100_000)
	if got := ProjectForRow("row-a", "zai", "glm-5.3", "est", "session-thin", 100_000); got != 40_000 {
		t.Fatalf("thin session projection = %d, want 40000", got)
	}
	// The other session's projection is untouched by it.
	if got := ProjectForRow("row-a", "zai", "glm-5.3", "est", "session-fat", 200_000); got != 250_000 {
		t.Fatalf("fat session projection = %d, want 250000 unchanged", got)
	}
	if got := ProjectForRow("row-a", "zai", "glm-5.3", "est", "session-new", 200_000); got != 200_000 {
		t.Fatalf("new session projection = %d, want the estimate unchanged", got)
	}
}

// A row repointed at another provider/model must not inherit the previous
// model's refusal bound or its overhead (plan 452).
func TestObservationKeySeparatesModelsBehindOneRow(t *testing.T) {
	resetObserved()
	RecordOverflowForRow("row-a", "zai", "glm-5.3", 300_000, 0)
	RecordSuccessForRow("row-a", "zai", "glm-5.3", "est", "", 150_000, 100_000)

	if got := EffectiveWindowForRow("row-a", "zai", "glm-5.4", 1_000_000); got != 1_000_000 {
		t.Fatalf("new model window = %d, want the catalog's 1000000", got)
	}
	if got := ProjectForRow("row-a", "zai", "glm-5.4", "est", "", 100_000); got != 100_000 {
		t.Fatalf("new model projection = %d, want the estimate unchanged", got)
	}
	if got := EffectiveWindowForRow("row-a", "zai", "glm-5.3", 1_000_000); got != 299_999 {
		t.Fatalf("old model window = %d, want its own cap 299999", got)
	}
	if got := ProjectForRow("row-a", "zai", "glm-5.3", "est", "", 100_000); got != 150_000 {
		t.Fatalf("old model projection = %d, want 150000", got)
	}
}

// The overhead the estimate misses is a fixed block of prefix, so it must be
// added back, never multiplied in.
//
// Every request in a session carries the same invisible prefix: the skills
// catalogue, the memory instruction and the mode reminders are prepended below
// the layer that takes the estimate, and are frozen for the session so the
// prompt cache can hit. Read as a ratio, the first and smallest request of a
// session (a ~14k prefix behind an ~8k estimate) says "multiply everything by
// 2.6", and a 300k conversation then projects as 800k+: the 90% threshold fires
// at a third of the real window, compaction rewrites history, and the next turn
// crosses it again.
func TestOverheadIsAddedNotScaled(t *testing.T) {
	resetObserved()
	// First call of a session: a 14k invisible prefix behind an 8k estimate.
	RecordSuccess("deepseek", "deepseek-v4-flash", 22_000, 8_000)

	if got := Project("deepseek", "deepseek-v4-flash", 8_000); got != 22_000 {
		t.Fatalf("projected=%d want 22000 for the request the overhead was measured on", got)
	}
	// Same session, 300k in. The prefix has not grown, so neither may the
	// correction: a ratio would have projected 825_000 here.
	if got := Project("deepseek", "deepseek-v4-flash", 300_000); got != 314_000 {
		t.Fatalf("projected=%d want 314000; a %dx scale factor would read %d", got, 22_000/8_000, 300_000*22_000/8_000)
	}
	// A later measurement replaces the gap; it never compounds.
	RecordSuccess("deepseek", "deepseek-v4-flash", 348_000, 300_000)
	if got := Project("deepseek", "deepseek-v4-flash", 300_000); got != 348_000 {
		t.Fatalf("projected=%d want 348000", got)
	}
}

func TestUnknownModelPassesEstimateAndCatalogThrough(t *testing.T) {
	resetObserved()
	if got := Project("x", "y", 1234); got != 1234 {
		t.Fatalf("projected=%d", got)
	}
	if got := EffectiveWindow("x", "y", 4321); got != 4321 {
		t.Fatalf("window=%d", got)
	}
}

// An observation belongs to one model, and a caller that names none has stated
// nothing about any of them.
//
// While a blank provider and model shared a key, every caller that could not
// name its model wrote into one bucket and read every other such caller's
// findings back: one runtime's refusal capped an unrelated runtime's window,
// and one provider's token accounting rescaled another's estimates. In tests
// the same bucket carried a rejection from one case into the next, which is how
// a compaction that should have waited for a tool result fired on the first
// message instead.
func TestObservationsAreNotSharedByCallersThatNameNoModel(t *testing.T) {
	ResetObservedForTest()
	t.Cleanup(ResetObservedForTest)

	// A refusal reported without a model must not become everyone's refusal.
	RecordOverflow("", "", 9_000, 9_000)
	if _, ok := Get("", ""); ok {
		t.Fatal("an unnamed model must carry no observation")
	}
	if got := EffectiveWindow("", "", 200_000); got != 200_000 {
		t.Fatalf("window = %d, want the catalog's %d: an unnamed refusal capped it", got, 200_000)
	}
	if got := Project("", "", 100); got != 100 {
		t.Fatalf("estimate = %d, want it unchanged by another caller's overhead", got)
	}

	// A named model still learns, and only for itself.
	RecordSuccess("openai", "gpt-x", 300, 100)
	if _, ok := Get("openai", "gpt-x"); !ok {
		t.Fatal("a named model must carry its own observation")
	}
	if _, ok := Get("openai", "gpt-y"); ok {
		t.Fatal("one model's observation must not answer for another's")
	}
	if got := Project("openai", "gpt-x", 100); got != 300 {
		t.Fatalf("projected = %d, want 300 from the overhead this model itself demonstrated", got)
	}
}

// The overhead is "provider count minus local estimate", so it belongs to the
// estimator that made the estimate: a gap learned while the model was counted
// with one estimator is not added to another's estimate. The window bounds are
// facts about the model and are shared.
func TestOverheadIsPerEstimator(t *testing.T) {
	resetObserved()
	RecordSuccessFor("zai", "glm-5.3", "rune_div4", 150_000, 100_000) // a 50k gap
	RecordSuccessFor("zai", "glm-5.3", "glm-5", 104_000, 100_000)     // a 4k gap

	if got := ProjectFor("zai", "glm-5.3", "rune_div4", 200_000); got != 250_000 {
		t.Fatalf("rune_div4 projection = %d, want 250000", got)
	}
	if got := ProjectFor("zai", "glm-5.3", "glm-5", 200_000); got != 204_000 {
		t.Fatalf("glm-5 projection = %d, want 204000 (its own overhead only)", got)
	}
	if got := ProjectFor("zai", "glm-5.3", "kimi-k3", 200_000); got != 200_000 {
		t.Fatalf("projection for an estimator with no observation = %d, want the estimate unchanged", got)
	}
	if got := Project("zai", "glm-5.3", 200_000); got != 200_000 {
		t.Fatalf("unnamed-estimator projection = %d, want the estimate unchanged", got)
	}
	if obs, ok := Get("zai", "glm-5.3"); !ok || obs.Overhead != 0 {
		t.Fatalf("Get = %+v, %v; want an observation whose unnamed-estimator overhead is 0", obs, ok)
	}

	// ProvenInput is shared across estimators: either accepted size proves the
	// window, and the larger one wins.
	if got := EffectiveWindow("zai", "glm-5.3", 128_000); got != 150_000 {
		t.Fatalf("window = %d, want 150000 proven under rune_div4", got)
	}
	RecordSuccessFor("zai", "glm-5.3", "glm-5", 180_000, 170_000)
	if got := EffectiveWindow("zai", "glm-5.3", 128_000); got != 180_000 {
		t.Fatalf("window = %d, want 180000 proven under glm-5", got)
	}
	// glm-5's latest measurement replaced its gap with 10k; rune_div4's is untouched.
	if got := ProjectFor("zai", "glm-5.3", "glm-5", 200_000); got != 210_000 {
		t.Fatalf("glm-5 projection = %d, want 210000", got)
	}
	if got := ProjectFor("zai", "glm-5.3", "rune_div4", 200_000); got != 250_000 {
		t.Fatalf("rune_div4 projection = %d, want 250000", got)
	}

	ResetObservedForTest()
	if got := ProjectFor("zai", "glm-5.3", "rune_div4", 200_000); got != 200_000 {
		t.Fatalf("projection after ResetObservedForTest = %d, want the estimate unchanged", got)
	}
}

// Two configured rows may name one provider/model and be served by different
// endpoints: what one row's provider refused or accepted is that row's fact, so
// the other row's window and overhead are untouched, and a caller that knows no
// row keeps its own pair bucket beside them (owner 2026-11-10, plan 283 Part F).
func TestObservationsStayWithTheirRow(t *testing.T) {
	ResetObservedForTest()
	t.Cleanup(ResetObservedForTest)

	RecordOverflowForRow("row-a", "deepseek", "deepseek-v4", 300000, 0)
	RecordSuccessForRow("row-a", "deepseek", "deepseek-v4", "estimate", "", 120000, 100000)

	if got := EffectiveWindowForRow("row-a", "deepseek", "deepseek-v4", 200000); got != 299999 && got != 200000 {
		t.Fatalf("row-a window = %d, want its own cap", got)
	}
	if got := EffectiveWindowForRow("row-b", "deepseek", "deepseek-v4", 200000); got != 200000 {
		t.Fatalf("row-b window = %d, want its catalog window untouched", got)
	}
	if got := ProjectForRow("row-b", "deepseek", "deepseek-v4", "estimate", "", 1000); got != 1000 {
		t.Fatalf("row-b projection = %d, want the estimate unchanged", got)
	}
	if got := ProjectForRow("row-a", "deepseek", "deepseek-v4", "estimate", "", 1000); got != 21000 {
		t.Fatalf("row-a projection = %d, want its own overhead added", got)
	}
	// The pair bucket is a separate caller's: it neither sees the row's
	// observations nor changes them.
	if _, ok := Get("deepseek", "deepseek-v4"); ok {
		t.Fatal("the pair bucket must not read a row's observation")
	}
	if got := EffectiveWindow("deepseek", "deepseek-v4", 200000); got != 200000 {
		t.Fatalf("pair window = %d, want the catalog window", got)
	}
	RecordOverflow("deepseek", "deepseek-v4", 90000, 0)
	if got := EffectiveWindowForRow("row-a", "deepseek", "deepseek-v4", 200000); got == 89999 {
		t.Fatal("a pair refusal capped a row's window")
	}
	if got := EffectiveWindow("deepseek", "deepseek-v4", 200000); got != 89999 {
		t.Fatalf("pair window = %d, want the pair refusal's cap", got)
	}
	ResetObservedForTest()
	if _, ok := GetForRow("row-a", "deepseek", "deepseek-v4"); ok {
		t.Fatal("ResetObservedForTest must clear the row buckets too")
	}
}
