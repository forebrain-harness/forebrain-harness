/**
 * The activity line's grouping (owner 2026-10-25): the action cards of a turn
 * that follow one another — the agent's words, its thinking, its calls, a
 * subagent dispatch, the todo card, a settled approval line — share one
 * vertical line. Anything else (a user message, a compaction card, a goal
 * line, an error block) breaks the line: a run starts where the reader's own
 * words or the lifecycle's own cards say it does.
 */

/** One run of consecutive on-line blocks, or one block that stands alone. */
export type ActivityRun<T> = { line: true; items: T[] } | { line: false; item: T }

/**
 * groupActivityRuns folds a block list into runs. `onLine` names the kinds
 * that hang on the line; everything else passes through untouched, in place.
 */
export function groupActivityRuns<T extends { kind: string }>(
  blocks: T[],
  onLine: (block: T) => boolean,
): ActivityRun<T>[] {
  const out: ActivityRun<T>[] = []
  let run: T[] = []
  const flush = () => {
    if (run.length) out.push({ line: true, items: run })
    run = []
  }
  for (const block of blocks) {
    if (onLine(block)) {
      run.push(block)
      continue
    }
    flush()
    out.push({ line: false, item: block })
  }
  flush()
  return out
}

/** The kinds that hang on the activity line. */
const ON_LINE_KINDS = new Set(['assistant', 'thinking', 'tool', 'subagent', 'plan', 'approval'])

/**
 * blockOnActivityLine reports whether a timeline block hangs on the activity
 * line. A settled approval's one-line confirmation does (with no node of its
 * own); a live gate does not — it is the question the reader must answer, not
 * a step of the run.
 */
export function blockOnActivityLine(block: { kind: string }): boolean {
  return ON_LINE_KINDS.has(block.kind)
}

/**
 * One piece of a turn as the reader meets it (owner 2026-11-28): the work
 * folded behind one header, the answer the turn ends on, or a card the
 * lifecycle owns and keeps in its own place.
 *
 * The fold carries the runs untouched — the answer block is named, not
 * removed, so every block keeps the index its persisted fold state was
 * written under. A surface skips `fold.answer` while drawing the runs.
 */
export type TurnSegment<T> =
  | { kind: 'fold'; runs: Extract<ActivityRun<T>, { line: true }>[]; steps: number; answer: T | null }
  | { kind: 'answer'; block: T }
  | { kind: 'card'; run: Extract<ActivityRun<T>, { line: false }> }

/** The kinds that count as a step of work on the fold's tally. */
const STEP_KINDS = new Set(['thinking', 'tool', 'subagent', 'plan'])

export interface TurnFoldRules<T> {
  /** Which block is the turn's answer. The last one wins. */
  isAnswer?: (block: T) => boolean
  /** Which blocks the fold's step tally counts. */
  isStep?: (block: T) => boolean
}

/**
 * foldTurnSegments turns a turn's activity runs into what the reader meets:
 * one fold per stretch of consecutive on-line runs, the turn's last answer
 * block lifted out of the fold, and every off-line card left where it was.
 *
 * A turn with no work at all yields no fold — a plain answer is just the
 * answer. A turn with work but no answer block yields a fold and nothing
 * else, which is what a stopped or cancelled turn looks like.
 */
export function foldTurnSegments<T extends { kind: string }>(
  runs: ActivityRun<T>[],
  rules: TurnFoldRules<T> = {},
): TurnSegment<T>[] {
  const isAnswer = rules.isAnswer ?? ((block: T) => block.kind === 'assistant')
  const isStep = rules.isStep ?? ((block: T) => STEP_KINDS.has(block.kind))

  let answer: T | null = null
  for (const run of runs) {
    if (!run.line) continue
    for (const block of run.items) if (isAnswer(block)) answer = block
  }

  const out: TurnSegment<T>[] = []
  let pending: Extract<ActivityRun<T>, { line: true }>[] = []
  let steps = 0
  const flush = () => {
    if (!pending.length) return
    // A stretch whose only block is the answer is not work: it has no fold.
    if (steps > 0 || pending.some((run) => run.line && run.items.some((b) => b !== answer))) {
      out.push({ kind: 'fold', runs: pending, steps, answer })
    }
    pending = []
    steps = 0
  }
  for (const run of runs) {
    if (!run.line) {
      flush()
      out.push({ kind: 'card', run })
      continue
    }
    pending.push(run)
    for (const block of run.items) {
      if (block === answer) continue
      if (isStep(block)) steps++
    }
  }
  flush()
  if (answer) out.push({ kind: 'answer', block: answer })
  return out
}
