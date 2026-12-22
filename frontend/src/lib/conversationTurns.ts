/**
 * The conversation turn projection (plan 563): one real user prompt owns one
 * conversation turn, and everything the turn did — thinking, intermediate
 * prose, tools, subagents, peer letters and delivery notes, process exits,
 * compaction, goals, errors, plan/progress cards, notices and the turn's own
 * diff — is an activity of that turn. Only the settled turn's last assistant
 * answer and its delivery group remain in the main column.
 *
 * The projection is pure and shared: the web page and the VS Code panel both
 * render `ConversationTurn.vue` from the entries this module emits, so neither
 * surface decides for itself what folds into what.
 */
import {
  stepHoldsNoCard,
  stoppedCardSaysNothing,
  timelineBlockKey,
  type ChatMessage,
  type PlanBlock,
  type PlanUpdateData,
  type TimelineBlock,
} from '@/composables/useChatStream'
import { foldTurnSegments, groupActivityRuns, type TurnSegment } from '@/lib/activityRuns'
import {
  artifactsOfPresentFiles,
  displayPathOf,
  planArtifactOf,
  turnDeliverables,
  turnDiffTotals,
  type ArtifactView,
} from '@/lib/artifacts'

/**
 * One piece of a turn as the projection types it (plan 563). Every activity
 * hangs on the turn's one activity line; a wrapped timeline block keeps the
 * source message it came from so its card can still read that message's gates,
 * timing and events.
 */
export type TurnActivity =
  | { kind: 'block'; key: string; message: ChatMessage; block: TimelineBlock }
  | { kind: 'peer'; key: string; message: ChatMessage }
  | { kind: 'peer-delivery'; key: string; message: ChatMessage }
  | { kind: 'process-exit'; key: string; message: ChatMessage }
  /** A UI-only notice line: a slash command's reply, a picker, or the quiet
   *  lifecycle line a cancelled run's placeholder content becomes. */
  | { kind: 'notice'; key: string; message: ChatMessage; text: string }
  | { kind: 'image-refusal'; key: string; message: ChatMessage }
  | { kind: 'turn-diff'; key: string; message: ChatMessage }
  | { kind: 'plan-update'; key: string; message: ChatMessage; plan: PlanUpdateData }
  | { kind: 'execution-plan'; key: string; message: ChatMessage; plan: PlanBlock }

/** One conversation turn: its source rows, typed activities and fold segments. */
export interface ConversationTurn {
  /** Stable identity: rightmost run id, else prompt row/id, else rightmost
   *  message row/id, else the index. Survives prepending an earlier page. */
  key: string
  /** The activity rows that make up the turn, in order. */
  messages: ChatMessage[]
  activities: TurnActivity[]
  segments: TurnSegment<TurnActivity>[]
  /** Only the latest turn can be live; a live turn promotes no answer. */
  live: boolean
  /** True only on the turn owning the current exit-plan gate / last answer. */
  planPendingForTurn: boolean
  /** The turn's latest assistant message: the owner of its worked line. */
  answerOwner?: ChatMessage
  /** The latest run failed or was cancelled: nothing is promoted or delivered. */
  failed: boolean
  /** Rightmost durable run id the turn carries; '' for a legacy runless turn. */
  runId: string
}

export interface ConversationPromptEntry {
  kind: 'prompt'
  key: string
  message: ChatMessage
}

export interface ConversationTurnEntry {
  kind: 'turn'
  key: string
  turn: ConversationTurn
}

export type ConversationEntry = ConversationPromptEntry | ConversationTurnEntry

export interface ProjectConversationOptions {
  /** The page's own stream is streaming. */
  isStreaming?: boolean
  /** The run the conversation is observing right now, when any. */
  activeRunId?: string
  /** The conversation's exit-plan approval is waiting on the reader. */
  planPending?: boolean
}

export interface ConversationTurnProjector {
  project(messages: ChatMessage[], options?: ProjectConversationOptions): ConversationEntry[]
}

/** The block kinds the fold's step tally counts. */
const STEP_KINDS = new Set(['thinking', 'tool', 'subagent', 'plan'])

/**
 * isActivityMessage reports whether a row is a turn's own activity rather than
 * a prompt the reader (or the scheduler) sent: an assistant row, a notice, or
 * a peer letter, delivery note or process exit note.
 */
export function isActivityMessage(message: ChatMessage): boolean {
  if (message.role === 'assistant' || message.role === 'notice') return true
  if (message.role !== 'user') return false
  const origin = String(message.origin ?? '').trim()
  return origin === 'peer' || origin === 'peer_status' || origin === 'process'
}

/** The execution plans a message carries, the page's old fallback rule. */
export function executionPlansOf(message: Pick<ChatMessage, 'plan' | 'planBlocks'>): PlanBlock[] {
  if (message.planBlocks && message.planBlocks.length > 0) return message.planBlocks
  if (message.plan) return [{ plan: message.plan as PlanBlock['plan'] }]
  return []
}

/** Whether a message's own run ended in failure or was cancelled. */
function messageFailed(message: ChatMessage): boolean {
  if (message.completedNormally === false) return true
  return (message.blocks ?? []).some((block) => block.kind === 'error')
}

function lastAssistantMessage(messages: readonly ChatMessage[]): ChatMessage | undefined {
  for (let i = messages.length - 1; i >= 0; i--) {
    if (messages[i]?.role === 'assistant') return messages[i]
  }
  return undefined
}

/** The rightmost message of the turn that names a run. */
function latestRunMessage(messages: readonly ChatMessage[]): ChatMessage | undefined {
  for (let i = messages.length - 1; i >= 0; i--) {
    if (String(messages[i]?.runId ?? '').trim()) return messages[i]
  }
  return undefined
}

/** A run has ended when it carried a finish stamp or a completion flag. */
function runClosed(message: ChatMessage | undefined): boolean {
  if (!message) return false
  return Boolean(message.runFinishedAt) || message.completedNormally !== undefined
}

function promptKey(message: ChatMessage, index: number): string {
  if (message.rowId) return `prompt-row:${message.rowId}`
  if (message.id) return `prompt-msg:${message.id}`
  return `prompt-at:${index}`
}

function turnKeyOf(messages: readonly ChatMessage[], prompt: ChatMessage | undefined, index: number): string {
  const runId = String(latestRunMessage(messages)?.runId ?? '').trim()
  if (runId) return `turn-run:${runId}`
  if (prompt?.rowId) return `turn-prompt-row:${prompt.rowId}`
  if (prompt?.id) return `turn-prompt-msg:${prompt.id}`
  for (let i = messages.length - 1; i >= 0; i--) {
    const message = messages[i]
    if (message.rowId) return `turn-row:${message.rowId}`
    if (message.id) return `turn-msg:${message.id}`
  }
  return `turn-at:${index}`
}

interface TurnBucket {
  kind: 'turn'
  messages: ChatMessage[]
  prompt?: ChatMessage
  index: number
}

type Bucket = { kind: 'prompt'; message: ChatMessage; index: number } | TurnBucket

interface TurnCacheEntry {
  messages: ChatMessage[]
  live: boolean
  planPendingForTurn: boolean
  turn: ConversationTurn
}

/**
 * createConversationTurnProjector builds the cached, surface-neutral projector.
 *
 * Per-message activities live in a WeakMap keyed by the message object, so an
 * unchanged row projects once; unchanged turns return the same turn object
 * (and so the same fold components) across renders, while a streaming delta
 * rebuilds only the message and turn it touched.
 */
export function createConversationTurnProjector(): ConversationTurnProjector {
  const activitiesByMessage = new WeakMap<ChatMessage, TurnActivity[]>()
  const turnCache = new Map<string, TurnCacheEntry>()

  function activitiesOf(message: ChatMessage): TurnActivity[] {
    const cached = activitiesByMessage.get(message)
    if (cached) return cached
    const out: TurnActivity[] = []
    const mid = String(message.id ?? '')
    if (message.role === 'assistant') {
      // The execution plan the message carries is drawn above its timeline,
      // the way every surface has always drawn it.
      executionPlansOf(message).forEach((plan, index) => {
        out.push({ kind: 'execution-plan', key: `exec:${mid}:${index}`, message, plan })
      })
      // One checklist card per message: the latest update is the list now.
      const updates = message.planUpdates ?? []
      if (updates.length) {
        out.push({ kind: 'plan-update', key: `plan:${mid}`, message, plan: updates[updates.length - 1] })
      }
      const blocks = (message.blocks ?? []).filter((block) =>
        !(block.kind === 'tool' && (stepHoldsNoCard(block.step) || stoppedCardSaysNothing(block.step))))
      blocks.forEach((block, index) => {
        out.push({ kind: 'block', key: `block:${mid}:${timelineBlockKey(block, index)}`, message, block })
      })
      // Prose that only lives on the row's content becomes the one assistant
      // block the timeline renders. A failed or cancelled run's content is its
      // quiet lifecycle line instead — never the turn's answer.
      const spoken = blocks.some((block) => block.kind === 'assistant' && String(block.text ?? '').trim() !== '')
      const content = String(message.content ?? '')
      if (!spoken && content.trim()) {
        if (message.completedNormally === false) {
          out.push({ kind: 'notice', key: `lifecycle:${mid}`, message, text: content })
        } else {
          out.push({
            kind: 'block',
            key: `content:${mid}`,
            message,
            block: { kind: 'assistant', text: content, open: false },
          })
        }
      }
      if (message.turnDiffs?.length) out.push({ kind: 'turn-diff', key: `diff:${mid}`, message })
    } else if (message.role === 'notice') {
      if (message.imageRefusal) out.push({ kind: 'image-refusal', key: `refusal:${mid}`, message })
      else out.push({ kind: 'notice', key: `notice:${mid}`, message, text: String(message.content ?? '') })
    } else {
      const origin = String(message.origin ?? '').trim()
      if (origin === 'peer') out.push({ kind: 'peer', key: `peer:${mid}`, message })
      else if (origin === 'peer_status') out.push({ kind: 'peer-delivery', key: `peer-delivery:${mid}`, message })
      else if (origin === 'process') out.push({ kind: 'process-exit', key: `process:${mid}`, message })
    }
    activitiesByMessage.set(message, out)
    return out
  }

  function buildTurn(
    key: string,
    messages: ChatMessage[],
    live: boolean,
    planPendingForTurn: boolean,
  ): ConversationTurn {
    const activities = messages.flatMap((message) => activitiesOf(message))
    const failed = !live && messages.some(messageFailed)
    // Only a settled turn whose latest run completed normally promotes an
    // answer; live, awaiting, failed and cancelled turns keep every word on
    // the line.
    const canPromote = !live && !planPendingForTurn && !failed
    const runs = groupActivityRuns(activities, () => true)
    const segments = foldTurnSegments(runs, {
      isAnswer: (activity) => canPromote && activity.kind === 'block' && activity.block.kind === 'assistant',
      isStep: (activity) => activity.kind === 'block' && STEP_KINDS.has(activity.block.kind),
    })
    return {
      key,
      messages,
      activities,
      segments,
      live,
      planPendingForTurn,
      ...(lastAssistantMessage(messages) ? { answerOwner: lastAssistantMessage(messages) } : {}),
      failed,
      runId: String(latestRunMessage(messages)?.runId ?? '').trim(),
    }
  }

  function turnIsLive(
    messages: ChatMessage[],
    isLatest: boolean,
    planPendingForTurn: boolean,
    options: ProjectConversationOptions,
  ): boolean {
    if (!isLatest) return false
    if (planPendingForTurn) return true
    const latest = latestRunMessage(messages)
    if (runClosed(latest)) return false
    if (options.isStreaming) return true
    const runId = String(latest?.runId ?? '').trim()
    return runId !== '' && runId === String(options.activeRunId ?? '').trim()
  }

  function sameMessages(a: readonly ChatMessage[], b: readonly ChatMessage[]): boolean {
    if (a.length !== b.length) return false
    for (let i = 0; i < a.length; i++) if (a[i] !== b[i]) return false
    return true
  }

  function project(messages: ChatMessage[], options: ProjectConversationOptions = {}): ConversationEntry[] {
    const buckets: Bucket[] = []
    let open: TurnBucket | null = null
    let lastPrompt: ChatMessage | undefined
    messages.forEach((message, index) => {
      if (!isActivityMessage(message)) {
        lastPrompt = message
        open = null
        buckets.push({ kind: 'prompt', message, index })
        return
      }
      // An activity row opens a new implicit turn only when its structural
      // boundary says so; leading activity forms a turn of its own.
      if (!open || message.beginsConversationTurn === true) {
        // turn_started can create an empty assistant host before an idle peer's
        // input_delivered says the run opens a new implicit turn. Move that
        // host with the boundary: leaving it in the old bucket would give both
        // buckets the same rightmost run key and create a ghost turn.
        const carried: ChatMessage[] = []
        if (open && message.beginsConversationTurn === true) {
          const runId = String(message.runId ?? '').trim()
          while (open.messages.length) {
            const candidate = open.messages[open.messages.length - 1]
            if (candidate.role !== 'assistant'
              || String(candidate.runId ?? '').trim() !== runId
              || activitiesOf(candidate).length) break
            carried.unshift(open.messages.pop()!)
          }
          if (!open.messages.length) {
            const at = buckets.lastIndexOf(open)
            if (at >= 0) buckets.splice(at, 1)
            if (open.prompt) lastPrompt = open.prompt
          }
        }
        const prompt = lastPrompt
        lastPrompt = undefined
        open = { kind: 'turn', messages: [...carried, message], ...(prompt ? { prompt } : {}), index: buckets.length }
        buckets.push(open)
        return
      }
      open.messages.push(message)
    })

    // The last assistant message owns the pending exit-plan gate.
    const planOwner = options.planPending ? lastAssistantMessage(messages) : undefined
    let latestTurn: TurnBucket | undefined
    for (let i = buckets.length - 1; i >= 0; i--) {
      const bucket = buckets[i]
      if (bucket.kind === 'turn') {
        latestTurn = bucket
        break
      }
    }

    const seen = new Set<string>()
    const entries = buckets.map((bucket): ConversationEntry => {
      if (bucket.kind === 'prompt') {
        return { kind: 'prompt', key: promptKey(bucket.message, bucket.index), message: bucket.message }
      }
      const key = turnKeyOf(bucket.messages, bucket.prompt, bucket.index)
      const planPendingForTurn = Boolean(planOwner) && bucket.messages.includes(planOwner!)
      const live = turnIsLive(bucket.messages, bucket === latestTurn, planPendingForTurn, options)
      seen.add(key)
      const cached = turnCache.get(key)
      if (cached
        && cached.live === live
        && cached.planPendingForTurn === planPendingForTurn
        && sameMessages(cached.messages, bucket.messages)) {
        return { kind: 'turn', key, turn: cached.turn }
      }
      const turn = buildTurn(key, bucket.messages, live, planPendingForTurn)
      turnCache.set(key, { messages: bucket.messages, live, planPendingForTurn, turn })
      return { kind: 'turn', key, turn }
    })
    for (const key of [...turnCache.keys()]) {
      if (!seen.has(key)) turnCache.delete(key)
    }
    return entries
  }

  return { project }
}

/**
 * createTurnDeliverablesCache memoizes a turn's delivery rows by the turn
 * object and the context it was computed against: an unchanged turn renders
 * with the same `deliverables` array reference, so a streaming delta does not
 * re-render every settled turn's delivery group.
 */
export function createTurnDeliverablesCache(): (turn: ConversationTurn, context: DeliverablesContext) => ArtifactView[] {
  const cache = new WeakMap<ConversationTurn, { deps: unknown[]; rows: ArtifactView[] }>()
  return (turn, context) => {
    const deps = [context.sessionId, context.projectRoot, context.projectType, context.artifactsByRun]
    const hit = cache.get(turn)
    if (hit && hit.deps.length === deps.length && hit.deps.every((dep, index) => dep === deps[index])) return hit.rows
    const rows = deliverablesForConversationTurn(turn.messages, context)
    cache.set(turn, { deps, rows })
    return rows
  }
}

/** What a turn's delivery group needs to locate and count its files. */
export interface DeliverablesContext {
  sessionId?: string | null
  projectRoot?: string
  projectType?: string
  /** The conversation's artifact rows, grouped by the run that delivered them. */
  artifactsByRun?: ReadonlyMap<string, ArtifactView[]>
}

/**
 * deliverablesForConversationTurn collects one turn's delivered files across
 * its source runs — presented files, a kept plan, each successful run's end
 * frame, and the conversation's artifact rows for that run — and decorates
 * them with the turn's diff counts and the root-relative display path.
 *
 * A run that failed or was cancelled (`completedNormally === false`)
 * contributes no delivery and no counts; an earlier successful run of the same
 * turn remains delivered.
 */
export function deliverablesForConversationTurn(messages: readonly ChatMessage[], context: DeliverablesContext = {}): ArtifactView[] {
  const sid = String(context.sessionId ?? '').trim()
  const root = String(context.projectRoot ?? '').trim()
  const projectType = String(context.projectType ?? '').trim()
  const presented: ArtifactView[] = []
  const plan: ArtifactView[] = []
  const frame: ArtifactView[] = []
  const fallback: ArtifactView[] = []
  const diffs: NonNullable<ChatMessage['turnDiffs']> = []
  for (const message of messages) {
    if (message.role !== 'assistant') continue
    if (message.completedNormally === false) continue
    for (const block of message.blocks ?? []) {
      if (block.kind !== 'tool') continue
      const name = String(block.step.toolName ?? '').trim()
      if (name === 'present_files') {
        presented.push(...artifactsOfPresentFiles(block.step.result, sid))
        continue
      }
      if (name === 'exit_plan_mode') {
        const kept = planArtifactOf(block.step.result, sid)
        if (kept) plan.push(kept)
      }
    }
    frame.push(...(message.artifacts ?? []))
    const runId = String(message.runId ?? '').trim()
    if (runId && context.artifactsByRun) fallback.push(...(context.artifactsByRun.get(runId) ?? []))
    diffs.push(...(message.turnDiffs ?? []))
  }
  const totals = turnDiffTotals(diffs, root)
  return turnDeliverables({ presented, plan, frame, fallback }, root, projectType).map((row) => {
    const displayPath = displayPathOf(row, root)
    const counts = totals.get(displayPath)
    return {
      ...row,
      displayPath,
      ...(counts ? { added: counts.added, deleted: counts.deleted } : {}),
    }
  })
}
