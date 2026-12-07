package llm

import (
	"container/list"
	"strings"
	"sync"
)

// The catalog (models.json) is a static, frequently-stale description of a
// model's context window. The provider itself reports the only authoritative
// numbers Forebrain Harness ever sees:
//
//   - a successful response carries the real prompt size it accepted
//     (input_tokens + cached input tokens), which proves a lower bound on the
//     window: that many tokens fit.
//   - a context-overflow rejection proves an upper bound: whatever was sent
//     did not fit.
//
// Overflow errors in practice do not carry the limit as a number, so the limit
// is learned from these two bounds instead of parsed out of the message text.
// Observations also correct the local token estimate, which structurally
// undercounts: the occupancy check runs in the outermost LLM wrapper, above the
// wrappers that prepend the skills catalogue, the memory instruction and the
// mode reminders, and above the provider client's own request framing. None of
// that is visible to the estimate, yet all of it is billed as input.
//
// Unit contract (plan 452): a rejection bound and an occupancy number are the
// same quantity — what the provider counts for a request. A refusal whose error
// carried usage records that usage; a refusal whose error carried none records
// the size the request projects to (estimate plus learned overhead), floored at
// the last size the provider itself reported accepting. A bare local estimate
// is a different quantity, and using one to cap the window put the firing point
// below the size the same request is measured against.
//
// The correction is an ADDITIVE overhead, never a scale factor. What the
// estimate misses is a block of prefix that is frozen for the life of a session
// (it has to be, or the prompt cache would miss on every turn), so the shortfall
// is roughly a constant number of tokens, not a constant fraction. Modelling it
// as a ratio reads that constant off the smallest request of the session -- the
// first one, where a ~14k prefix sits behind an ~8k estimate -- and then
// multiplies it into every later request: a 300k conversation projects as 800k+
// and the 90% proactive threshold fires at barely a third of the real window,
// over and over, each time starting a fresh prompt-cache generation. An
// overhead in tokens cannot do that: it is re-measured on every response and
// stays the size of the thing it stands for.
//
// The overhead is the LATEST signed gap, not a maximum (plan 452, owner
// 2026-12-06). A max-only ratchet cannot come back down: one response where the
// provider counted far more than the estimate — a first request carrying a
// prefix the estimate could not see, a retried request, a tool table that has
// since been trimmed — pinned that gap onto every later request of the run and
// compacted early for the rest of it. The next response measures the gap again,
// and what it measures is what the projection uses. The gap may be negative:
// the estimate can also over-count, and a projection that never comes down
// keeps firing a threshold the real window is nowhere near.
//
// The overhead is kept per estimator AND per agent session, while the window
// bounds are not. Per estimator because the overhead is "provider count minus
// local estimate" and the estimate depends on the estimator: one process can
// count a model first with the default tokenizer or rune/4 (its own tokenizer
// not yet downloaded) and later with its own, or switch on a config reload. A
// gap learned under one estimator is not the same quantity under another. Per
// session because the invisible prefix is the session's own: a thin request in
// one conversation would otherwise teach a negative gap that lowers every other
// conversation's projection on the same row, and that projection caps the
// window through RejectedInput — one session's quiet turn would move another
// session's compaction threshold. A caller with no session id keeps the
// process-level bucket, which is what it had.
//
// Safety net: a projection that under-counts is caught by the provider, which
// refuses the request; the reactive compaction recovers from it and
// RejectedInput caps the window so the same size does not fire again. A new
// session with no overhead learned yet therefore starts out under-counting and
// is bounded by that, rather than by a stale gap from another conversation.

// Observation is the learned state for one provider/model pair.
type Observation struct {
	// ProvenInput is the largest prompt size the provider has accepted.
	ProvenInput int
	// RejectedInput is the smallest prompt size the provider has rejected as
	// too large. Zero when no overflow has been observed.
	//
	// It is stated in the unit occupancy is stated in: the size the provider
	// counted when the error carried usage, and the size the request projects
	// to when it did not (plan 452). A bare local estimate is a different
	// unit, and capping the window with one moved the firing point below the
	// size the same request is measured against.
	RejectedInput int
	// LastRealInput is the most recent prompt size the provider itself
	// reported for a request it accepted. A rejection observed without usage
	// is never recorded below it: the provider has demonstrably accepted that
	// much, so a smaller bound would cap the window under a size that fit.
	LastRealInput int
	// Overhead is the gap last measured under the unnamed estimator
	// (RecordSuccess): the provider's own prompt count minus the local estimate
	// of the same request, which may be negative. The overhead under a named
	// one is read with ProjectFor.
	Overhead int
}

// overheadCap bounds the learned overheads. One entry per row/model, estimator
// and agent session; a long-lived process would otherwise grow one entry per
// conversation it ever served. It is the same order as the compaction run
// guard's own cap, and dropping the least recently used entry only costs that
// session its learned gap until its next response re-measures it.
const overheadCap = 64

var (
	observedMu sync.RWMutex
	observed   = map[string]*Observation{}
	// overheads holds the learned overhead per observation key, estimator name
	// and agent session (see overheadKey); guarded by observedMu and bounded by
	// overheadOrder, which holds the same keys oldest first.
	overheads     = map[string]int{}
	overheadOrder = list.New()
	overheadElems = map[string]*list.Element{}
)

// ResetObservedForTest clears all recorded observations. Tests that record
// observations must call this at the start so they don't pollute each other.
func ResetObservedForTest() {
	observedMu.Lock()
	observed = map[string]*Observation{}
	overheads = map[string]int{}
	overheadOrder = list.New()
	overheadElems = map[string]*list.Element{}
	observedMu.Unlock()
}

// setOverheadLocked records the gap last measured for k, evicting the least
// recently used entries past overheadCap. The caller holds observedMu.
func setOverheadLocked(k string, gap int) {
	if el, ok := overheadElems[k]; ok {
		overheads[k] = gap
		overheadOrder.MoveToBack(el)
		return
	}
	overheadElems[k] = overheadOrder.PushBack(k)
	overheads[k] = gap
	for overheadOrder.Len() > overheadCap {
		oldest := overheadOrder.Front()
		if oldest == nil {
			break
		}
		overheadOrder.Remove(oldest)
		key := oldest.Value.(string)
		delete(overheads, key)
		delete(overheadElems, key)
	}
}

// overheadKey identifies the overhead learned for one provider/model pair (its
// observationKey) under one estimator, for one agent session. An empty session
// is the process-level bucket.
func overheadKey(key, estimator, sessionID string) string {
	return key + "\x00" + estimator + "\x00" + sessionID
}

// observationKey identifies the configured row — or, for a caller that knows no
// row, the provider/model pair — an observation belongs to. ok is false when
// neither names anything.
//
// An observation is a fact about one model: how its provider counts tokens, and
// how large a prompt it has accepted or refused. A caller that names no model
// has stated no such fact, and filing it under a shared blank key attributes it
// to every other caller that named none either — so one runtime's refusal caps
// an unrelated runtime's window, and one provider's token accounting rescales
// another's estimates. There is no bucket for "some model"; callers that cannot
// name one simply learn nothing, which is what they actually know.
//
// The row is the identity when it is known (owner 2026-11-10): two rows may name
// the same provider/model and be served by different endpoints, so one row's
// refusal must not cap the other's window. A pair observation and a row
// observation are separate buckets — a caller that knows no row neither learns
// from nor pollutes what the rows learned.
func observationKey(rowID, provider, model string) (string, bool) {
	pair := strings.ToLower(strings.TrimSpace(provider)) + "/" + strings.ToLower(strings.TrimSpace(model))
	if row := strings.ToLower(strings.TrimSpace(rowID)); row != "" {
		// The pair joins the row (plan 452): a row that is repointed at another
		// provider/model must not inherit the previous model's refusal bound or
		// its learned overhead.
		return "row:" + row + "\x00" + pair, true
	}
	if pair == "/" {
		return "", false
	}
	return "pair:" + pair, true
}

// RecordSuccess records that the provider accepted a prompt of realInput
// tokens, which an unnamed local estimator had sized at estimated tokens. It is
// for callers that have no estimator name; production callers use the For
// variants (RecordSuccessFor, ProjectFor).
func RecordSuccess(provider, model string, realInput, estimated int) {
	RecordSuccessFor(provider, model, "", realInput, estimated)
}

// RecordSuccessFor records that the provider accepted a prompt of realInput
// tokens, which the local estimator named estimator (Estimator.Name) had sized
// at estimated tokens. The accepted size is a fact about the model; the
// overhead is learned for that estimator only.
func RecordSuccessFor(provider, model, estimator string, realInput, estimated int) {
	RecordSuccessForRow("", provider, model, estimator, "", realInput, estimated)
}

// RecordSuccessForRow is RecordSuccessFor for a caller that knows the configured
// row the request went to (owner 2026-11-10) and the agent session it belongs
// to (plan 452). sessionID "" is the process-level bucket.
func RecordSuccessForRow(rowID, provider, model, estimator, sessionID string, realInput, estimated int) {
	if realInput <= 0 {
		return
	}
	key, ok := observationKey(rowID, provider, model)
	if !ok {
		return
	}
	observedMu.Lock()
	defer observedMu.Unlock()
	obs := observed[key]
	if obs == nil {
		obs = &Observation{}
		observed[key] = obs
	}
	if realInput > obs.ProvenInput {
		obs.ProvenInput = realInput
	}
	obs.LastRealInput = realInput
	// A prompt that was accepted cannot also be over the limit. This matters
	// when the model is switched to a larger window mid-session, or when an
	// earlier rejection was caused by output reservation rather than input size.
	// RejectedInput is stated in the unit occupancy is stated in (see
	// Observation), and so is realInput: both are what the provider counted.
	if obs.RejectedInput > 0 && realInput >= obs.RejectedInput {
		obs.RejectedInput = 0
	}
	if estimated > 0 {
		// The latest measurement wins, in both directions: an estimate that
		// over-counted once must not pin its gap onto every later request.
		setOverheadLocked(overheadKey(key, estimator, sessionID), realInput-estimated)
	}
}

// RecordOverflow records that the provider rejected a prompt the local
// estimator had sized at estimated tokens. Pass realInput when the failed
// response still reported usage; pass 0 when it did not, together with the
// size the request projects to — the unit occupancy is stated in.
func RecordOverflow(provider, model string, realInput, estimated int) {
	RecordOverflowForRow("", provider, model, realInput, estimated)
}

// RecordOverflowForRow is RecordOverflow for a caller that knows the configured
// row the refused request went to (owner 2026-11-10).
func RecordOverflowForRow(rowID, provider, model string, realInput, estimated int) {
	size := realInput
	if size <= 0 {
		size = estimated
	}
	if size <= 0 {
		return
	}
	key, ok := observationKey(rowID, provider, model)
	if !ok {
		return
	}
	observedMu.Lock()
	defer observedMu.Unlock()
	obs := observed[key]
	if obs == nil {
		obs = &Observation{}
		observed[key] = obs
	}
	if realInput <= 0 && obs.LastRealInput > size {
		// Without usage on the error the projection is the only measurement,
		// and it must not put the ceiling under a size the provider has
		// already accepted for this row.
		size = obs.LastRealInput
	}
	if obs.RejectedInput == 0 || size < obs.RejectedInput {
		obs.RejectedInput = size
	}
	// The rejection is ground truth about the ceiling; a stale larger "proven"
	// value from a different model or a pre-switch window must not outrank it.
	if obs.ProvenInput >= obs.RejectedInput {
		obs.ProvenInput = 0
	}
}

// Get returns the learned observation for a provider/model pair.
func Get(provider, model string) (Observation, bool) {
	return GetForRow("", provider, model)
}

// GetForRow is Get for a caller that knows the configured row (owner
// 2026-11-10).
func GetForRow(rowID, provider, model string) (Observation, bool) {
	key, named := observationKey(rowID, provider, model)
	if !named {
		return Observation{}, false
	}
	observedMu.RLock()
	defer observedMu.RUnlock()
	obs, ok := observed[key]
	if !ok || obs == nil {
		return Observation{}, false
	}
	result := *obs
	result.Overhead = overheads[overheadKey(key, "", "")]
	return result, true
}

// Project converts an unnamed estimator's local estimate into what the
// provider will actually count for that request, by adding the overhead learned
// under that estimator. It is for callers that have no estimator name;
// production callers use ProjectFor.
func Project(provider, model string, estimated int) int {
	return ProjectFor(provider, model, "", estimated)
}

// ProjectFor converts a local estimate made by the estimator named estimator
// into what the provider will actually count for that request, by adding the
// overhead learned under that same estimator. Returns the estimate unchanged
// when nothing is known for it yet.
func ProjectFor(provider, model, estimator string, estimated int) int {
	return ProjectForRow("", provider, model, estimator, "", estimated)
}

// ProjectForRow is ProjectFor for a caller that knows the configured row the
// request goes to (owner 2026-11-10) and the agent session it belongs to (plan
// 452). sessionID "" reads the process-level bucket. The result is never below
// 1: a projection of zero would read as "nothing was sent".
func ProjectForRow(rowID, provider, model, estimator, sessionID string, estimated int) int {
	if estimated <= 0 {
		return 0
	}
	key, named := observationKey(rowID, provider, model)
	if !named {
		return estimated
	}
	observedMu.RLock()
	overhead, known := overheads[overheadKey(key, estimator, sessionID)]
	observedMu.RUnlock()
	if !known {
		return estimated
	}
	return max(1, estimated+overhead)
}

// EffectiveWindow reconciles the catalog window with what the provider has
// actually demonstrated. catalogWindow may be 0 when the model is unknown.
func EffectiveWindow(provider, model string, catalogWindow int) int {
	return EffectiveWindowForRow("", provider, model, catalogWindow)
}

// EffectiveWindowForRow is EffectiveWindow for a caller that knows the
// configured row: one row's rejection never caps another row's window, even
// when both name the same provider/model (owner 2026-11-10).
func EffectiveWindowForRow(rowID, provider, model string, catalogWindow int) int {
	obs, ok := GetForRow(rowID, provider, model)
	if !ok {
		return catalogWindow
	}
	window := catalogWindow
	// A rejection caps the window regardless of what the catalog claims.
	if obs.RejectedInput > 0 && (window <= 0 || obs.RejectedInput <= window) {
		// The rejected size is the first size known not to fit, so the usable
		// window is strictly below it.
		window = obs.RejectedInput - 1
	}
	// A larger accepted prompt proves the catalog window is too small.
	if obs.ProvenInput > window {
		window = obs.ProvenInput
	}
	return window
}
