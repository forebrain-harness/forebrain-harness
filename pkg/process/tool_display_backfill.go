// The one-shot tool-display facts backfill (plan 521D): Open starts one
// worker per Environment that walks the stored tool rows in fixed keyset
// batches and writes the card facts a row written before plan 521A never
// stored. It runs in the background — Open never waits on it — holds no lock
// across the walk, rewrites a row only when its parts still hold the bytes the
// facts were derived from, and records its completion marker only after the
// whole walk finished with no store error.
package process

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

const (
	// displayBackfillCallTimeout bounds one database call of the backfill: a
	// batch read, a compare-and-swap, a marker check. A call that cannot
	// finish in it fails the walk without a marker, so the next start retries.
	displayBackfillCallTimeout = 10 * time.Second
	// displayBackfillCloseWait bounds how long Environment.Close waits for the
	// worker to return after cancelling it. A worker still inside a call when
	// the wait runs out is reported and notices its cancelled context — never
	// waited on for ever.
	displayBackfillCloseWait = 5 * time.Second
	// displayBackfillConflictRetries is how many times one row is re-read and
	// reclassified after a compare-and-swap lost a race with another writer
	// before the row is left for the next run.
	displayBackfillConflictRetries = 3
)

// toolDisplayBackfill is one Environment's at-most-one worker for the
// one-shot tool-display facts backfill.
type toolDisplayBackfill struct {
	env    *Environment
	cancel context.CancelFunc
	done   chan struct{}
	// beforeBatch is the test seam the Open tests install: it runs before
	// every batch query so a test can hold the worker mid-walk while Open
	// returns and Close cancels. Nil in production.
	beforeBatch func(ctx context.Context) error

	// Counters for the completion log and the tests: batches read, rows
	// updated with facts, rows that already carried them, rows left untouched
	// (unreadable legacy display), rows whose swap lost the race past the
	// retry bound.
	batches     atomic.Int64
	updated     atomic.Int64
	skipped     atomic.Int64
	unsupported atomic.Int64
	conflicts   atomic.Int64
}

// startToolDisplayBackfill starts the environment's one display-facts
// backfill worker and returns at once. It is called at the very end of Open,
// after every failure path: an Open that returns an error never leaves a
// worker behind.
func (env *Environment) startToolDisplayBackfill(beforeBatch func(context.Context) error) {
	if env == nil || env.SQL == nil || env.displayBackfill != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &toolDisplayBackfill{env: env, cancel: cancel, done: make(chan struct{}), beforeBatch: beforeBatch}
	env.displayBackfill = w
	go w.run(ctx)
}

// stopToolDisplayBackfill cancels the environment's backfill worker and waits
// a bounded moment for it to return. A worker that misses the bound is
// reported as an error; its context is already cancelled, so it writes no
// completion marker.
func (env *Environment) stopToolDisplayBackfill() {
	if env == nil || env.displayBackfill == nil {
		return
	}
	w := env.displayBackfill
	w.cancel()
	select {
	case <-w.done:
	case <-time.After(displayBackfillCloseWait):
		slog.Error("tool display facts backfill did not stop in time", "wait", displayBackfillCloseWait)
	}
}

// run walks the stored tool rows once. Every exit short of a finished,
// error-free walk leaves the completion marker unwritten, so the next start
// runs the walk again: the work is idempotent because a row that already
// carries facts is skipped and a swap that loses a race is re-read.
func (w *toolDisplayBackfill) run(ctx context.Context) {
	defer close(w.done)
	defer w.cancel()
	db := w.env.SQL
	if db == nil {
		return
	}
	// Another process may have finished the walk already: the marker is the
	// first thing read and it ends this walk before a single row is touched.
	if done, err := w.markerDone(ctx); err != nil {
		w.logStop(ctx, "the tool display facts backfill could not read its completion marker", err)
		return
	} else if done {
		return
	}
	afterID := int64(0)
	for {
		if ctx.Err() != nil {
			return
		}
		// The marker is re-read before every batch: a second process that
		// finished the walk while this one was between batches ends it here,
		// with nothing written and nothing to wait for.
		done, err := w.markerDone(ctx)
		if err != nil {
			w.logStop(ctx, "the tool display facts backfill could not read its completion marker", err)
			return
		}
		if done {
			return
		}
		if w.beforeBatch != nil {
			if err := w.beforeBatch(ctx); err != nil {
				w.logStop(ctx, "the tool display facts backfill stopped before a batch", err)
				return
			}
		}
		rows, err := w.batch(ctx, afterID)
		if err != nil {
			w.logStop(ctx, "the tool display facts backfill stopped on a batch read", err)
			return
		}
		if len(rows) == 0 {
			break
		}
		w.batches.Add(1)
		for _, row := range rows {
			if ctx.Err() != nil {
				return
			}
			afterID = row.ID
			if err := w.backfillRow(ctx, row); err != nil {
				w.logStop(ctx, "the tool display facts backfill stopped on a row", err)
				return
			}
		}
		if len(rows) < state.ToolDisplayBackfillBatchSize {
			break
		}
	}
	if ctx.Err() != nil {
		return
	}
	// The whole walk finished with no store error: now — and only now — the
	// completion marker. Its write honours the worker's cancellation, so a
	// Close that cancelled the walk records no completion.
	writeCtx, cancel := context.WithTimeout(ctx, displayBackfillCallTimeout)
	defer cancel()
	if err := state.MarkToolDisplayBackfillDone(writeCtx, db, state.ToolDisplayBackfillKey, time.Now()); err != nil {
		w.logStop(ctx, "the tool display facts backfill could not record its completion", err)
		return
	}
	slog.Info("tool display facts backfill complete",
		"batches", w.batches.Load(), "updated", w.updated.Load(),
		"skipped", w.skipped.Load(), "unsupported", w.unsupported.Load(),
		"conflicts", w.conflicts.Load())
}

// logStop records why the walk stopped short of its marker after a store or
// batch error — never for a cancellation Close asked for.
func (w *toolDisplayBackfill) logStop(ctx context.Context, message string, err error) {
	if ctx.Err() != nil || err == nil {
		return
	}
	slog.Warn(message, "err", err)
}

func (w *toolDisplayBackfill) markerDone(ctx context.Context) (bool, error) {
	qctx, cancel := context.WithTimeout(ctx, displayBackfillCallTimeout)
	defer cancel()
	return state.ToolDisplayBackfillDone(qctx, w.env.SQL, state.ToolDisplayBackfillKey)
}

func (w *toolDisplayBackfill) batch(ctx context.Context, afterID int64) ([]state.ToolDisplayBackfillRow, error) {
	qctx, cancel := context.WithTimeout(ctx, displayBackfillCallTimeout)
	defer cancel()
	return state.ListToolDisplayBackfillRows(qctx, w.env.SQL, afterID, state.ToolDisplayBackfillBatchSize)
}

// backfillRow writes one row's facts. A swap that reports no row changed lost
// a race with another writer: the row is re-read and reclassified — never
// counted as updated — and only after the retry bound is it left for the next
// run.
func (w *toolDisplayBackfill) backfillRow(ctx context.Context, row state.ToolDisplayBackfillRow) error {
	for attempt := 0; ; attempt++ {
		result, err := w.classifyAndSwap(ctx, row)
		if err != nil {
			return err
		}
		if result != backfillConflict {
			return nil
		}
		if attempt >= displayBackfillConflictRetries {
			w.conflicts.Add(1)
			return nil
		}
		fresh, ok, err := w.readRow(ctx, row.ID)
		if err != nil {
			return err
		}
		if !ok {
			// The row is gone: there is nothing left to backfill.
			return nil
		}
		row = fresh
	}
}

type backfillOutcome int

const (
	backfillSkipped backfillOutcome = iota
	backfillUpdated
	backfillUnsupported
	backfillConflict
)

// classifyAndSwap derives one row's facts and swaps them in. Unreadable rows
// are counted and left byte-identical: the legacy display body is their
// fallback and nothing is invented over it.
func (w *toolDisplayBackfill) classifyAndSwap(ctx context.Context, row state.ToolDisplayBackfillRow) (backfillOutcome, error) {
	part, ok := state.ReadToolDisplayBackfillPart(row.PartsJSON)
	if !ok || part.Malformed {
		w.unsupported.Add(1)
		return backfillUnsupported, nil
	}
	if part.Found && strings.TrimSpace(part.FactsJSON) != "" {
		// A row that already carries facts is never rewritten: the backfill
		// only adds them where they are missing, so a rerun is a no-op.
		w.skipped.Add(1)
		return backfillSkipped, nil
	}
	var write state.ToolDisplayBackfillFacts
	if part.Found {
		metaJSON := part.ToolMetaJSON
		if strings.TrimSpace(metaJSON) == "" {
			metaJSON = row.ToolMetaJSON
		}
		facts, ok := tool.LegacyCardFactsFromBody(tool.LegacyDisplay{
			Body:         part.Body,
			Summary:      part.Summary,
			ToolMetaJSON: metaJSON,
			DurationMs:   row.ExecDurationMs,
		})
		if !ok {
			w.unsupported.Add(1)
			return backfillUnsupported, nil
		}
		write.FactsJSON = string(facts)
	} else {
		// The row kept no display part: its facts are rebuilt from the
		// assistant call its tool_call_id answers and the result it stored.
		callID := state.ToolCallIDOf(row.PartsJSON, row.ToolStepID)
		call, found, err := w.assistantCall(ctx, row.SessionID, callID)
		if err != nil {
			return backfillSkipped, err
		}
		if !found {
			w.unsupported.Add(1)
			return backfillUnsupported, nil
		}
		rebuilt, ok := tool.LegacyCardFactsFromCall(tool.LegacyCall{
			ToolName:   call.Name,
			Arguments:  call.Arguments,
			Content:    row.Content,
			DurationMs: row.ExecDurationMs,
		})
		if !ok {
			w.unsupported.Add(1)
			return backfillUnsupported, nil
		}
		write = state.ToolDisplayBackfillFacts{
			FactsJSON:    rebuilt.FactsJSON,
			Summary:      rebuilt.Summary,
			ToolMetaJSON: rebuilt.ToolMetaJSON,
		}
	}
	newParts, err := state.WriteToolDisplayFacts(row.PartsJSON, write)
	if err != nil {
		// The parts were readable a moment ago (the reader above passed), so a
		// failure here is the store refusing the document, not a row shape.
		return backfillSkipped, fmt.Errorf("write row %d parts: %w", row.ID, err)
	}
	swapped, err := w.swapParts(ctx, row.ID, row.PartsJSON, newParts)
	if err != nil {
		return backfillSkipped, err
	}
	if !swapped {
		return backfillConflict, nil
	}
	w.updated.Add(1)
	return backfillUpdated, nil
}

func (w *toolDisplayBackfill) readRow(ctx context.Context, id int64) (state.ToolDisplayBackfillRow, bool, error) {
	qctx, cancel := context.WithTimeout(ctx, displayBackfillCallTimeout)
	defer cancel()
	return state.ToolDisplayBackfillRowByID(qctx, w.env.SQL, id)
}

func (w *toolDisplayBackfill) assistantCall(ctx context.Context, sessionID, callID string) (state.AssistantToolCall, bool, error) {
	qctx, cancel := context.WithTimeout(ctx, displayBackfillCallTimeout)
	defer cancel()
	return state.AssistantToolCallFor(qctx, w.env.SQL, sessionID, callID)
}

func (w *toolDisplayBackfill) swapParts(ctx context.Context, id int64, oldParts, newParts string) (bool, error) {
	qctx, cancel := context.WithTimeout(ctx, displayBackfillCallTimeout)
	defer cancel()
	return state.CompareAndSwapToolDisplayParts(qctx, w.env.SQL, id, oldParts, newParts)
}
