// The turn-end deliverable top-up: the engine's guarantee that every tracked
// change a coding turn made — inside the project directory or outside it
// (owner 2026-12-15) — is registered as that turn's deliverable, whatever
// the model did or forgot to present.
//
// The prompt-driven mandate (the office/batch pattern, extended to coding by
// CodingDeliveryPrompt) is the model's half; this file is the engine's. At
// each terminal branch of Submit the turn's tracked write set — the
// file-change ledger plus the changed paths every shell step reported,
// including failed and cancelled commands — is diffed against what the
// conversation already holds, and every path whose bytes are not yet
// delivered is registered as a fallback artifact. No synthetic tool step is
// emitted and the transcript is untouched: the surfaces read the rows the
// way they read any others.
//
// Only a coding conversation is topped up (owner, 2026-11-21): the work is
// the deliverable there, and the model's presentation is the title and the
// description rather than the set. Office keeps the model's set alone — a
// helper script is not a deliverable — and batch keeps its own outputs scan.
package turn

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// turnDeliverableTimeout bounds one top-up: it runs under the session lock
// at the turn's very end, so it may add at most this much to the wait, and a
// path that cannot be finished in time is left to the next turn's comparison
// rather than to an unbounded hold. A var only so the tests can widen it —
// a machine with every other package's suite churning the disk at the same
// time can stall one SQLite read for seconds, and the top-up's own promise
// (best effort, never fails the turn) is what the bound protects.
var turnDeliverableTimeout = 10 * time.Second

// turnDeliverablePathLimit caps how many paths one top-up registers, the same
// ceiling the batch outputs scan carries: past it the claim the list makes
// ("this turn's work") would stop being readable. The candidates are sorted
// first, so the truncated set is the same on every run of it.
const turnDeliverablePathLimit = 200

// deliverableScopeSource is the optional slice of the session store the
// top-up resolves its scope through. *state.SessionStore satisfies it; a
// service whose session store does not (a test double) resolves no root and
// the top-up is a no-op.
type deliverableScopeSource interface {
	SessionProjectScope(ctx context.Context, sessionID string) (projectType, projectRoot string, err error)
}

// deliverableChangeSource is the optional slice the tracked write set is read
// through: the file-change ledger scoped to the turn (the run tree, plus what
// the conversation recorded since the run began), and the runs of that turn
// whose shell steps are read.
type deliverableChangeSource interface {
	FileChangesForRunTree(ctx context.Context, sessionID, runID string) ([]state.FileChangeRow, error)
	RunTreeIDs(ctx context.Context, sessionID, runID string) ([]string, error)
}

// deliverableSessionListSource is the optional slice the concurrency probe uses
// to list recently updated primary sessions of this store's agent.
type deliverableSessionListSource interface {
	ListSessionsRecent(ctx context.Context, limit int) ([]state.SessionSummary, error)
}

// deliverableSessionRunsSource is the optional slice read off the run store to
// inspect one candidate session's recent primary runs.
type deliverableSessionRunsSource interface {
	ListRunsBySession(ctx context.Context, sessionID string, limit int) ([]state.Run, error)
}

// deliverableSessionLedgerSource is the optional slice the top-up reads the
// conversation's whole ledger through: a file_tool row from any turn is exact
// authorship evidence, a shell_contested row a shell claim it already abstained
// from.
type deliverableSessionLedgerSource interface {
	AllFileChanges(ctx context.Context, sessionID string) ([]state.FileChangeRow, error)
}

// deliverableContestedMarker is the optional slice the top-up marks the shell
// rows it abstains from.
type deliverableContestedMarker interface {
	MarkShellContested(ctx context.Context, sessionID, path string) error
}

const (
	// deliverableConcurrentSessionScan caps how many recent sessions the
	// concurrency probe inspects (ListSessionsRecent orders by updated_at DESC).
	deliverableConcurrentSessionScan = 50
	// deliverableSessionRunScan caps how many recent runs per candidate session
	// the probe reads. Subagent runs share the primary's session_id and are
	// updated more recently, so the primary run can sit behind many of them.
	deliverableSessionRunScan = 500
)

// deliverableEventSource is the optional slice the raw shell-step payloads
// are read through — the uncapped per-type reader the replay path uses, not
// the capped general list.
type deliverableEventSource interface {
	ListRunEventsOfTypes(ctx context.Context, runID string, types ...string) ([]state.SessionEvent, error)
}

// deliverableArtifactStore is the artifact store the top-up writes through —
// BatchArtifactStore plus the two reads that keep a version from being
// delivered twice and find the versions no surface drew.
type deliverableArtifactStore interface {
	AddArtifact(ctx context.Context, a state.Artifact) (state.Artifact, error)
	HasDeliveredVersion(ctx context.Context, sessionID, path, sha256, runID string) (bool, error)
	UndeliveredTrackedPaths(ctx context.Context, sessionID string) ([]string, error)
}

// deliverableScope resolves the conversation's delivery scope: the project
// type it froze at birth and the root of the project it belongs to. A
// conversation without a project, or a service whose session store cannot
// say, resolves no root — the top-up has nothing to anchor containment to
// and stays silent, leaving delivery to the prompt's half.
func (s *Service) deliverableScope(ctx context.Context, sessionID string) (projectType, projectRoot string) {
	scope, ok := s.sessionStore.(deliverableScopeSource)
	if !ok || scope == nil {
		return "", ""
	}
	projectType, projectRoot, err := scope.SessionProjectScope(ctx, sessionID)
	if err != nil {
		slog.WarnContext(ctx, "turn deliverable scope not resolved", "session", sessionID, "err", err)
		return "", ""
	}
	return projectType, projectRoot
}

// canonicalDeliverablePath resolves one spelling of a path the way the
// comparison needs it: the physical location, because the ledger's tool
// paths and the shell diff's git paths can spell one file differently (a
// symlinked directory component). A path that cannot be resolved is cleaned
// and compared as-is — the containment test still rejects what falls outside
// the project.
func canonicalDeliverablePath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}

// deliverablePathExcluded reports whether a path is not the conversation's to
// deliver: the engine's own plumbing stays out of the deliverables, so nothing
// under git metadata is one. A path inside the project is judged by its
// project-relative spelling, one outside by its absolute spelling — in both,
// a ".git" component excludes it.
func deliverablePathExcluded(path string) bool {
	if path == "" {
		return true
	}
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == ".git" {
			return true
		}
	}
	return false
}

// shellChangedPaths reads the changed paths a run's shell steps reported
// since the turn began, from the raw completion payloads the diff rides in.
// ChangedFiles — not the diff's file records — is the source: binary and
// large files appear only there. The turn_diff_updated companion carries even
// less and is never consulted.
//
// The clock matters for a run the turn continued rather than spawned
// (subagent_continue keeps the run id of the turn that dispatched it): its
// steps from before this turn are another turn's, whatever it went on to do
// in this one, and are left out here.
func shellChangedPaths(ctx context.Context, events deliverableEventSource, runID string, since time.Time) []string {
	rows, err := events.ListRunEventsOfTypes(ctx, runID, event.RunEventToolCompleted)
	if err != nil {
		slog.WarnContext(ctx, "turn deliverable shell steps not read", "run_id", runID, "err", err)
		return nil
	}
	var out []string
	for _, row := range rows {
		if row.CreatedAt.Before(since) {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal(row.Payload, &payload); err != nil {
			continue
		}
		output, ok := payload["output"].(map[string]any)
		if !ok {
			continue
		}
		diff, ok := tool.DecodeShellEditDiff(output["shell_edit_diff"])
		if !ok {
			continue
		}
		out = append(out, diff.ChangedFiles...)
	}
	return out
}

// hasConcurrentProjectRun reports whether another primary session bound to the
// same project root holds a primary run whose lifetime overlaps
// [sinceSec, nowSec]. It reuses only existing store queries (no new SQL): recent
// sessions from ListSessionsRecent, their recent runs from ListRunsBySession,
// and the session's birth project root from SessionProjectScope.
//
// A missing optional interface or a failed read returns false (fail open: the
// turn's deliverability is not broken by a failed concurrency probe). A running
// run is treated as ending at nowSec rather than at its last status write, so a
// long in-flight turn is never missed by a stale updated_at. A run parked on an
// approval is writing nothing: it ends at its parking time (SetStatus stamps
// updated_at then), so a parked peer does not silence other sessions for as
// long as the approval waits.
func (s *Service) hasConcurrentProjectRun(ctx context.Context, sid, root string, sinceSec, nowSec int64) bool {
	sessions, ok := s.sessionStore.(deliverableSessionListSource)
	if !ok || sessions == nil {
		return false
	}
	runs, ok := s.runEventStore.(deliverableSessionRunsSource)
	if !ok || runs == nil {
		return false
	}
	scope, ok := s.sessionStore.(deliverableScopeSource)
	if !ok || scope == nil {
		return false
	}
	summaries, err := sessions.ListSessionsRecent(ctx, deliverableConcurrentSessionScan)
	if err != nil {
		slog.WarnContext(ctx, "concurrent deliverable session scan not read", "session", sid, "err", err)
		return false
	}
	for _, sum := range summaries {
		peerID := strings.TrimSpace(sum.ID)
		if peerID == "" || peerID == sid {
			continue
		}
		peerRuns, err := runs.ListRunsBySession(ctx, peerID, deliverableSessionRunScan)
		if err != nil {
			slog.WarnContext(ctx, "concurrent deliverable run scan not read", "session", sid, "peer", peerID, "err", err)
			return false
		}
		for _, pr := range peerRuns {
			if strings.TrimSpace(pr.ParentRunID) != "" {
				continue
			}
			endSec := pr.UpdatedAt
			if pr.Status == state.RunStatusRunning {
				endSec = nowSec
			}
			if pr.CreatedAt > nowSec || endSec < sinceSec {
				continue
			}
			// A session's project root is fixed at birth, so the first
			// overlapping primary run decides for the whole session.
			_, peerRoot, err := scope.SessionProjectScope(ctx, peerID)
			if err == nil && strings.TrimSpace(peerRoot) != "" && canonicalDeliverablePath(peerRoot) == root {
				return true
			}
			break
		}
	}
	return false
}

// CollectRunDeliverables settles one run's coding deliverables now: the turn-end
// top-up, callable by a surface that writes a run's terminal frame itself.
// Idempotent — the same bytes are never registered twice. It takes no session
// lock: the caller may be a surface goroutine settling a parked run.
func (s *Service) CollectRunDeliverables(ctx context.Context, sessionID, runID string) {
	if s == nil {
		return
	}
	// Only a conversation's own run settles here. A subagent's writes ride its
	// parent's turn-end settle (the turn-scoped read covers them — a subagent
	// spawned by the turn through the run tree, one the turn continued
	// through the turn's clock), and a child settling first would make the
	// parent skip them: the version check is session-level by path, so the
	// same bytes already delivered under the child read as delivered for the
	// parent's frame. The recovery paths cannot tell the two apart from
	// memory — FindRunByAction returns the wait's own run, which a subagent's
	// gate wrote — so the guard lives here, not at the call.
	// Fail closed: without the run store the parent/child question cannot be
	// answered, and settling unguarded is the very failure this guard exists for.
	if s.runEventStore == nil {
		return
	}
	if run, err := s.runEventStore.GetRun(ctx, runID); err != nil || run == nil ||
		strings.TrimSpace(run.ParentRunID) != "" {
		return
	}
	pt, root := s.deliverableScope(ctx, sessionID)
	if root == "" {
		return
	}
	// The runs a surface settles itself ended without a turn end of their own
	// — cancelled, failed, a gate that expired — and deliver nothing, so they
	// top up no earlier version either: that is the next turn that ends
	// normally.
	s.collectTurnDeliverables(ctx, sessionID, runID, pt, root, false)
}

// collectTurnDeliverables is the turn-end top-up itself: every tracked change
// the turn made that the conversation does not already hold as this version is
// registered as a fallback deliverable of the run — except shell-snapshot-only
// paths while another session's run overlaps this one in the same project
// root, which are left to the model's present_files rather than guessed by
// snapshot, and whose shell rows are marked so a later sweep never claims them.
// The turn is more than the
// run's tree: a subagent the turn continued (subagent_continue) keeps the run
// id and the parent of the turn that dispatched it, so it is found by the
// clock instead — what the conversation recorded since the run began is the
// turn's, whatever run it was recorded under (owner 2026-12-05: a review turn
// that had the executor finish the work delivered only the plan file).
//
// endedNormally is the turn that ends done, and only such a turn also settles
// what the stopped turns before it left unshown (owner 2026-12-05): a failed or
// cancelled turn delivers nothing on any surface, so the versions it wrote are
// topped up by the next turn that does, after its own writes and under the
// same cap. A version counts as shown when a row of its bytes hangs under a
// turn that ended done; a file the conversation tracked whose current bytes no
// such row holds is owed, whoever wrote them last. It never returns an error
// and never changes the turn's outcome — a file that cannot be read, hashed or
// compared is logged and skipped, and the next turn's comparison still sees
// it.
func (s *Service) collectTurnDeliverables(ctx context.Context, sessionID, runID, projectType, projectRoot string, endedNormally bool) {
	sid := strings.TrimSpace(sessionID)
	runID = strings.TrimSpace(runID)
	root := strings.TrimSpace(projectRoot)
	if s == nil || sid == "" || runID == "" || root == "" {
		return
	}
	// Only a coding conversation is guaranteed its turn's files (owner
	// 2026-11-21): the work itself is the deliverable there, and the model's
	// presentation is the title and description, not the set. Office keeps the
	// model's set alone (a helper script is not a deliverable) and batch keeps
	// its own outputs/ scan.
	if projectType != state.ProjectTypeCoding {
		return
	}
	changes, ok := s.sessionStore.(deliverableChangeSource)
	if !ok || changes == nil {
		return
	}
	artifacts, ok := s.batchArtifacts.(deliverableArtifactStore)
	if !ok || artifacts == nil {
		return
	}
	events, ok := s.runEventStore.(deliverableEventSource)
	if !ok || events == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			slog.ErrorContext(ctx, "turn deliverable top-up panicked", "session", sid, "run_id", runID, "panic", r)
		}
	}()
	// The top-up outlives the turn's own cancellation: a cancelled turn's
	// writes already landed and are still the user's to receive, and the
	// bound keeps the session lock this runs under from holding forever.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), turnDeliverableTimeout)
	defer cancel()

	// The turn's clock is the run row's creation. A run the store cannot
	// name has no tree either, so there is nothing left to settle.
	run, err := s.runEventStore.GetRun(ctx, runID)
	if err != nil || run == nil {
		slog.WarnContext(ctx, "turn deliverable run not read", "session", sid, "run_id", runID, "err", err)
		return
	}
	since := time.Unix(run.CreatedAt, 0)

	root = canonicalDeliverablePath(root)
	home := ""
	if s.workspaceRoot != "" {
		home = canonicalDeliverablePath(s.workspaceRoot)
	}

	// The tracked write set, keyed by canonical path: the ledger first, then
	// the shell steps of every run of the turn (a failed or cancelled
	// command's writes ride the same payload a successful one's do). Both
	// reads cover the run's tree and, by the clock, what was recorded since
	// the run began. The raw spellings are kept beside the key — the ledger
	// records the path the tool resolved (symlinks unevaluated) while the
	// shell diff records the physical one, and the version comparison below
	// must recognize a delivered row under either.
	paths := make(map[string][]string)
	addPath := func(path string) {
		if strings.TrimSpace(path) == "" {
			return
		}
		key := canonicalDeliverablePath(path)
		for _, have := range paths[key] {
			if have == path {
				return
			}
		}
		paths[key] = append(paths[key], path)
	}
	// The conversation's whole ledger classifies every path the top-up may
	// touch: a file_tool row from any turn is exact authorship evidence (owner
	// 2026-12-05: a stopped turn's file-tool writes are topped up by the next
	// turn that ends done), a shell_contested row a shell claim the top-up
	// already abstained from. session_id on these rows is this conversation's
	// own (subagents stamp the conversation id), so a file_tool row can only
	// be ours.
	oursFileTool := make(map[string]struct{})
	abstained := make(map[string]struct{})
	if ledger, ok := s.sessionStore.(deliverableSessionLedgerSource); ok && ledger != nil {
		if all, err := ledger.AllFileChanges(ctx, sid); err != nil {
			slog.WarnContext(ctx, "turn deliverable ledger origins not read", "session", sid, "run_id", runID, "err", err)
		} else {
			for _, row := range all {
				if row.Deleted {
					continue
				}
				key := canonicalDeliverablePath(row.Path)
				switch row.Origin {
				case "file_tool":
					oursFileTool[key] = struct{}{}
					delete(abstained, key)
				case state.ShellContestedOrigin:
					if _, exact := oursFileTool[key]; !exact {
						abstained[key] = struct{}{}
					}
				}
			}
		}
	}
	// This turn's shell evidence: ledger rows and shell-step reports whose path
	// has no file_tool row anywhere. RecordFileChanges normalizes an empty
	// Origin to "file_tool", so a stored origin is "file_tool", "shell" or
	// shell_contested. A fresh shell row clears an older abstention: the path
	// is judged again by this turn's concurrency.
	var ledgerRows []state.FileChangeRow
	if rows, err := changes.FileChangesForRunTree(ctx, sid, runID); err != nil {
		slog.WarnContext(ctx, "turn deliverable ledger not read", "session", sid, "run_id", runID, "err", err)
	} else {
		ledgerRows = rows
	}
	turnShell := make(map[string]string)
	for _, row := range ledgerRows {
		if row.Deleted || row.Origin != "shell" {
			continue
		}
		key := canonicalDeliverablePath(row.Path)
		if _, exact := oursFileTool[key]; !exact {
			turnShell[key] = row.Path
			delete(abstained, key)
		}
	}
	runIDs, err := changes.RunTreeIDs(ctx, sid, runID)
	if err != nil {
		slog.WarnContext(ctx, "turn deliverable run tree not read", "session", sid, "run_id", runID, "err", err)
	}
	var shellSteps []string
	for _, id := range runIDs {
		shellSteps = append(shellSteps, shellChangedPaths(ctx, events, id, since)...)
	}
	shellOnlySteps := make([]string, 0, len(shellSteps))
	for _, path := range shellSteps {
		if _, exact := oursFileTool[canonicalDeliverablePath(path)]; !exact {
			shellOnlySteps = append(shellOnlySteps, path)
		}
	}
	// Shell-only evidence comes from whole-tree snapshot pairs that cannot tell
	// our command's writes from a concurrent session's. While another session's
	// run overlaps this turn in the same project root the top-up abstains from
	// it — on every turn outcome, since the ledger rows outlive the turn — and
	// marks the shell rows, so the sweep a later done turn makes never claims
	// them either. A path our own file tool writes later is exact again.
	if (len(turnShell) > 0 || len(shellOnlySteps) > 0) &&
		s.hasConcurrentProjectRun(ctx, sid, root, since.Unix(), time.Now().Unix()) {
		marker, _ := s.sessionStore.(deliverableContestedMarker)
		for key, spelling := range turnShell {
			// Abstain in memory first: a row this turn cannot mark is still
			// not delivered by this turn; only the mark outlives it.
			abstained[key] = struct{}{}
			if marker == nil {
				continue
			}
			if err := marker.MarkShellContested(ctx, sid, spelling); err != nil {
				slog.WarnContext(ctx, "turn deliverable contested row not marked", "session", sid, "path", spelling, "err", err)
			}
		}
		for _, path := range shellOnlySteps {
			abstained[canonicalDeliverablePath(path)] = struct{}{}
		}
	}
	for _, row := range ledgerRows {
		if row.Deleted {
			continue
		}
		if _, skip := abstained[canonicalDeliverablePath(row.Path)]; skip {
			continue
		}
		addPath(row.Path)
	}
	for _, path := range shellSteps {
		if _, skip := abstained[canonicalDeliverablePath(path)]; skip {
			continue
		}
		addPath(path)
	}

	// Sorted, so the cap below keeps the same paths on every run of it: a map
	// walk would deliver whichever 200 the runtime happened to visit first.
	candidates := make([]string, 0, len(paths))
	for path := range paths {
		candidates = append(candidates, path)
	}
	sort.Strings(candidates)

	registered := 0
	// settle registers path unless the conversation already holds this
	// version. It reports whether the top-up may go on: the cap and the clock
	// are what end it.
	settle := func(path string, spellings []string) bool {
		if registered >= turnDeliverablePathLimit {
			slog.WarnContext(ctx, "turn deliverable top-up truncated", "limit", turnDeliverablePathLimit)
			return false
		}
		if ctx.Err() != nil {
			slog.WarnContext(ctx, "turn deliverable top-up timed out", "session", sid, "run_id", runID, "registered", registered)
			slog.WarnContext(ctx, "turn deliverable top-up incomplete", "registered", registered)
			return false
		}
		if !filepath.IsAbs(path) {
			return true
		}
		// The path the row is compared and stored by is the physical one: a
		// spelling through a symlinked directory (the macOS temp root) would
		// otherwise read as outside the project and be delivered twice.
		canonical := canonicalDeliverablePath(path)
		rel, err := filepath.Rel(root, canonical)
		inside := err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
		label := canonical
		if inside {
			label = rel
		}
		if deliverablePathExcluded(label) {
			return true
		}
		if home != "" {
			if homeRel, err := filepath.Rel(home, canonical); err == nil && (homeRel == "." || (homeRel != ".." && !strings.HasPrefix(homeRel, ".."+string(filepath.Separator)) && !filepath.IsAbs(homeRel))) {
				return true
			}
		}
		if _, err := os.Stat(canonical); err != nil {
			// Gone again — deleted since it was written, or a path the
			// command only touched. Nothing to deliver.
			return true
		}
		sum, kind, mimeType, preview, size, mtimeNS, err := hashArtifactFile(canonical)
		if err != nil {
			slog.WarnContext(ctx, "turn deliverable not hashed", "session", sid, "path", canonical, "err", err)
			return true
		}
		// The version comparison recognizes a delivered row under either
		// spelling the file was recorded as: the model presented one, the
		// ledger wrote another, the canonical path is a third.
		delivered := false
		seen := map[string]bool{}
		for _, candidate := range append([]string{canonical, path}, spellings...) {
			if seen[candidate] {
				continue
			}
			seen[candidate] = true
			shown, err := artifacts.HasDeliveredVersion(ctx, sid, candidate, sum, runID)
			if err != nil {
				slog.WarnContext(ctx, "turn deliverable version not read", "session", sid, "path", candidate, "err", err)
				continue
			}
			if shown {
				// This version is already delivered — presented by the
				// model, or topped up by an earlier turn that ended done.
				delivered = true
				break
			}
		}
		if delivered {
			return true
		}
		name := filepath.Base(canonical)
		if _, err := artifacts.AddArtifact(ctx, state.Artifact{
			SessionID: sid,
			RunID:     runID,
			Path:      canonical,
			RelPath:   filepath.ToSlash(label),
			Name:      name,
			Title:     name,
			MIME:      mimeType,
			Kind:      kind,
			Preview:   preview,
			Size:      size,
			MTimeNS:   mtimeNS,
			SHA256:    sum,
			Origin:    state.ArtifactOriginFallback,
		}); err != nil {
			slog.WarnContext(ctx, "turn deliverable not recorded", "session", sid, "path", path, "err", err)
			return true
		}
		registered++
		return true
	}
	for _, path := range candidates {
		if !settle(path, paths[path]) {
			return
		}
	}

	// Then, for a turn that ends done, what the stopped turns before it left
	// unshown: the paths the conversation tracked and never drew this version
	// of — a failed or cancelled turn's writes, a subagent's writes under a
	// turn that was stopped — are topped up here, the turn's own writes first.
	// A path the turn set just settled is not visited twice.
	if endedNormally {
		earlier, err := artifacts.UndeliveredTrackedPaths(ctx, sid)
		if err != nil {
			slog.WarnContext(ctx, "turn deliverable earlier paths not read", "session", sid, "run_id", runID, "err", err)
		} else {
			sort.Strings(earlier)
			for _, path := range earlier {
				key := canonicalDeliverablePath(path)
				if _, inTurn := paths[key]; inTurn {
					continue
				}
				if _, skip := abstained[key]; skip {
					// A shell claim the top-up abstained from stays abstained,
					// whatever the concurrency looks like now.
					continue
				}
				if !settle(path, nil) {
					return
				}
			}
		}
	}
	if registered > 0 {
		slog.InfoContext(ctx, "turn deliverables topped up", "session", sid, "run_id", runID, "count", registered)
	}
}
